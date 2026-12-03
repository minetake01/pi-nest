import type {
  PermissionOptionKind,
  PermissionPayload,
  PermissionRequestedNotification,
} from "@pi-nest/shared";
import { evaluatePermissionCommand, type ApprovalPolicy } from "@pi-nest/guard";
import type { AcpPermissionPrompt } from "./acp-client.js";

interface PendingHumanApproval {
  sessionId: string;
  resolve: (decision: PermissionOptionKind | "cancelled") => void;
}

export interface ApprovalGateOptions {
  policy: () => ApprovalPolicy;
  notifyUi: (req: PermissionRequestedNotification) => void;
  recordDecision: (
    sessionId: string,
    payload: PermissionPayload,
  ) => Promise<void>;
}

/**
 * Node-side approval gate for ACP `session/request_permission`.
 * Safe commands are resolved locally by policy; ambiguous or supervised
 * requests are escalated to the UI over PiNest's internal protocol and wait
 * until a human responds (or the session cancels).
 */
export class ApprovalGate {
  private readonly options: ApprovalGateOptions;
  private readonly pending = new Map<string, PendingHumanApproval>();

  constructor(options: ApprovalGateOptions) {
    this.options = options;
  }

  async handle(
    sessionId: string,
    prompt: AcpPermissionPrompt,
  ): Promise<PermissionOptionKind | "cancelled"> {
    const verdict = evaluatePermissionCommand(
      prompt.command,
      this.options.policy(),
    );

    if (verdict.decision === "allow") {
      await this.options.recordDecision(sessionId, {
        request_id: prompt.request_id,
        tool_name: prompt.tool_name,
        title: prompt.title,
        ...(prompt.command === undefined ? {} : { command: prompt.command }),
        decision: "allow",
        decided_by: "gate",
        reason: verdict.reason,
      });
      return "allow_once";
    }

    if (verdict.decision === "reject") {
      await this.options.recordDecision(sessionId, {
        request_id: prompt.request_id,
        tool_name: prompt.tool_name,
        title: prompt.title,
        ...(prompt.command === undefined ? {} : { command: prompt.command }),
        decision: "reject",
        decided_by: "gate",
        reason: verdict.reason,
      });
      return "reject_once";
    }

    const key = `${sessionId}:${prompt.request_id}`;
    this.options.notifyUi({
      session_id: sessionId,
      request_id: prompt.request_id,
      tool_name: prompt.tool_name,
      title: prompt.title,
      ...(prompt.description === undefined
        ? {}
        : { description: prompt.description }),
      ...(prompt.command === undefined ? {} : { command: prompt.command }),
      options: prompt.options,
    });

    const userDecision = await new Promise<PermissionOptionKind | "cancelled">(
      (resolve) => {
        this.pending.set(key, { sessionId, resolve });
      },
    );

    await this.options.recordDecision(sessionId, {
      request_id: prompt.request_id,
      tool_name: prompt.tool_name,
      title: prompt.title,
      ...(prompt.command === undefined ? {} : { command: prompt.command }),
      decision:
        userDecision === "cancelled"
          ? "cancelled"
          : userDecision.startsWith("allow")
            ? "allow"
            : "reject",
      decided_by: "user",
    });
    return userDecision;
  }

  respond(
    sessionId: string,
    requestId: string,
    decision: PermissionOptionKind,
  ): boolean {
    const key = `${sessionId}:${requestId}`;
    const entry = this.pending.get(key);
    if (entry === undefined) return false;
    this.pending.delete(key);
    entry.resolve(decision);
    return true;
  }

  cancelSession(sessionId: string): void {
    for (const [key, entry] of this.pending) {
      if (entry.sessionId === sessionId) {
        this.pending.delete(key);
        entry.resolve("cancelled");
      }
    }
  }
}

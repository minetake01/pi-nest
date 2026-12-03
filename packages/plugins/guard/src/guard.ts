import { classifyCommand, type GuardClassification } from "./classify.js";
import type { ApprovalPolicy } from "./policy.js";

export type GateVerdict =
  | { decision: "allow"; reason: string }
  | { decision: "reject"; reason: string; action?: string }
  | { decision: "ask"; reason: string; action?: string };

export function describeGuardBlock(
  decision: Extract<GuardClassification, { kind: "block" | "unverifiable" }>,
): string {
  if (decision.kind === "unverifiable") {
    return `PiNest approval gate blocked unverifiable command: ${decision.detail}.`;
  }
  return `PiNest approval gate blocked ${decision.action}: ${decision.detail}.`;
}

/**
 * Evaluates a `session/request_permission` command request from an ACP agent
 * against the node's approval policy.
 *
 * - `allow_all`: auto-approves everything.
 * - `supervised`: escalates every request to the human UI (still rejecting
 *   explicitly blocked release commands unless allowlisted).
 * - `auto_safe`: auto-approves safe commands, rejects release/unverifiable
 *   commands unless allowlisted, and asks the human for ambiguous requests.
 */
export function evaluatePermissionCommand(
  command: string | undefined,
  policy: ApprovalPolicy,
): GateVerdict {
  if (policy.mode === "allow_all") {
    return { decision: "allow", reason: "approval_mode=allow_all" };
  }
  if (command !== undefined && command.trim().length > 0) {
    const classification = classifyCommand(command);
    if (classification.kind === "block") {
      if (policy.allow.includes(classification.action)) {
        return policy.mode === "auto_safe"
          ? {
              decision: "allow",
              reason: `allowlisted action ${classification.action}`,
            }
          : {
              decision: "ask",
              reason: `supervised mode (${classification.action})`,
              action: classification.action,
            };
      }
      return {
        decision: "reject",
        reason: describeGuardBlock(classification),
        action: classification.action,
      };
    }
    if (classification.kind === "unverifiable") {
      return {
        decision: "ask",
        reason: describeGuardBlock(classification),
      };
    }
    if (policy.mode === "auto_safe") {
      return { decision: "allow", reason: "safe command in auto_safe mode" };
    }
  }
  if (policy.mode === "auto_safe" && command === undefined) {
    return { decision: "allow", reason: "non-shell permission in auto_safe mode" };
  }
  return { decision: "ask", reason: "requires human approval" };
}

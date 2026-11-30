import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import type { GuardDecisionPayload, GuardDecisionSink } from "@pi-nest/shared";
import { classifyCommand, type GuardClassification } from "./classify.js";
import type { GuardPolicy } from "./policy.js";

export interface GuardExtensionOptions extends GuardPolicy {
  /**
   * Where a block or a shadow judgment is recorded. Without a sink the guard
   * still enforces policy but nothing durable survives, which is why the host
   * always supplies one.
   */
  sink?: GuardDecisionSink;
  logger?: (message: string) => void;
}

function commandOf(input: unknown): string | undefined {
  if (typeof input !== "object" || input === null) {
    return undefined;
  }
  const command = (input as { command?: unknown }).command;
  return typeof command === "string" ? command : undefined;
}

function toolCallIdOf(input: unknown): string | undefined {
  if (typeof input !== "object" || input === null) {
    return undefined;
  }
  const record = input as { toolCallId?: unknown; id?: unknown };
  const id =
    typeof record.toolCallId === "string"
      ? record.toolCallId
      : typeof record.id === "string"
        ? record.id
        : undefined;
  return id;
}

const MAX_RECORDED_COMMAND = 2000;

export function describeGuardDecision(
  decision: Extract<GuardClassification, { kind: "block" | "unverifiable" }>,
): string {
  if (decision.kind === "unverifiable") {
    return `PiNest guard blocked the command: ${decision.detail}. Run it as a direct command or outside the agent.`;
  }
  return `PiNest guard blocked ${decision.action}: ${decision.detail}. If this is intended, add ${decision.action} to PI_NEST_NODE_GUARD_ALLOW on the node.`;
}

function decisionPayload(
  options: GuardExtensionOptions,
  toolName: string,
  input: unknown,
  command: string,
  decision: Extract<GuardClassification, { kind: "block" | "unverifiable" }>,
  outcome: GuardDecisionPayload["outcome"],
): GuardDecisionPayload {
  const toolCallId = toolCallIdOf(input);
  return {
    mode: options.mode,
    outcome,
    ...(decision.kind === "block" ? { action: decision.action } : {}),
    detail: decision.detail,
    tool_name: toolName,
    ...(toolCallId === undefined ? {} : { tool_call_id: toolCallId }),
    command:
      command.length <= MAX_RECORDED_COMMAND
        ? command
        : `${command.slice(0, MAX_RECORDED_COMMAND)}…`,
  };
}

async function record(
  options: GuardExtensionOptions,
  payload: GuardDecisionPayload,
): Promise<void> {
  const sink = options.sink;
  if (sink === undefined) {
    return;
  }
  try {
    await sink.appendGuardDecision(payload);
  } catch (error) {
    // The refusal is the safety property; losing its record must not turn a
    // blocked command into an executed one, so this stays fail-open on logging.
    options.logger?.(
      `[guard] failed to record decision: ${error instanceof Error ? error.message : String(error)}`,
    );
  }
}

/**
 * The pre-execution guard. It is composed before every other harness plugin so
 * no later `tool_call` handler can observe a call that policy already rejected.
 */
export function createGuardExtension(
  options: GuardExtensionOptions,
): ExtensionFactory {
  return (pi) => {
    pi.on("tool_call", async (event) => {
      if (event.toolName !== "bash" && event.toolName !== "powershell") {
        return undefined;
      }
      const command = commandOf(event.input);
      if (command === undefined) {
        return undefined;
      }
      const decision = classifyCommand(command);
      if (decision.kind === "allow") {
        return undefined;
      }
      if (
        decision.kind === "block" &&
        options.allow.includes(decision.action)
      ) {
        return undefined;
      }
      if (options.mode === "shadow") {
        await record(
          options,
          decisionPayload(
            options,
            event.toolName,
            event.input,
            command,
            decision,
            "would_block",
          ),
        );
        options.logger?.(
          `[guard] would block ${decision.kind === "block" ? decision.action : "unverifiable command"}: ${command}`,
        );
        return undefined;
      }
      await record(
        options,
        decisionPayload(
          options,
          event.toolName,
          event.input,
          command,
          decision,
          "block",
        ),
      );
      return { block: true, reason: describeGuardDecision(decision) };
    });
  };
}

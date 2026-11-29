import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import { classifyCommand, type GuardClassification } from "./classify.js";
import type { GuardPolicy } from "./policy.js";

export interface GuardExtensionOptions extends GuardPolicy {
  logger?: (message: string) => void;
}

function commandOf(input: unknown): string | undefined {
  if (typeof input !== "object" || input === null) {
    return undefined;
  }
  const command = (input as { command?: unknown }).command;
  return typeof command === "string" ? command : undefined;
}

export function describeGuardDecision(
  decision: Extract<GuardClassification, { kind: "block" | "unverifiable" }>,
): string {
  if (decision.kind === "unverifiable") {
    return `PiNest guard blocked the command: ${decision.detail}. Run it as a direct command or outside the agent.`;
  }
  return `PiNest guard blocked ${decision.action}: ${decision.detail}. If this is intended, add ${decision.action} to PI_NEST_NODE_GUARD_ALLOW on the node.`;
}

/**
 * The pre-execution guard. It is composed before every other harness plugin so
 * no later `tool_call` handler can observe a call that policy already rejected.
 */
export function createGuardExtension(
  options: GuardExtensionOptions,
): ExtensionFactory {
  return (pi) => {
    pi.on("tool_call", (event) => {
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
        options.logger?.(
          `[guard] would block ${decision.kind === "block" ? decision.action : "unverifiable command"}: ${command}`,
        );
        return undefined;
      }
      return { block: true, reason: describeGuardDecision(decision) };
    });
  };
}

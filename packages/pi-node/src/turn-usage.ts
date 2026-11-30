import type {
  ExtensionFactory,
  TurnEndEvent,
} from "@earendil-works/pi-coding-agent";
import type { TurnUsagePayload } from "@pi-nest/shared";
import type { EventRecorder } from "./recorder.js";

type AssistantMessage = Extract<
  TurnEndEvent["message"],
  { role: "assistant" }
>;
type Usage = AssistantMessage["usage"];

function turnUsagePayload(
  message: AssistantMessage,
  turn: number,
  usage: Usage,
): TurnUsagePayload {
  return {
    model: message.model,
    input_tokens: usage.input,
    output_tokens: usage.output,
    cache_read_tokens: usage.cacheRead,
    cache_write_tokens: usage.cacheWrite,
    reasoning_tokens: usage.reasoning ?? null,
    total_tokens: usage.totalTokens,
    cost_usd: usage.cost.total,
    // Absent `totalFromProvider` means the total is a catalog estimate.
    cost_from_provider: usage.cost.totalFromProvider === true,
    turn,
  };
}

/**
 * Records what each finished turn spent. The hook lives beside the recorder,
 * not in a harness plugin, because usage is host accounting: a revision must
 * not be able to change how the session's cost is reported.
 */
export function createTurnUsageExtension(
  recorder: EventRecorder,
  sessionId: string,
): ExtensionFactory {
  return (pi) => {
    pi.on("turn_end", async (event) => {
      const message = event.message;
      if (message.role !== "assistant") {
        return;
      }
      // The SDK declares `usage` required on AssistantMessage, but providers
      // without token accounting omit it at runtime. Absent usage is absent
      // data, not a failed turn, so nothing is recorded.
      const usage: Usage | undefined = message.usage;
      if (usage === undefined) {
        return;
      }
      await recorder.appendTurnUsage({
        session_id: sessionId,
        ...turnUsagePayload(message, event.turnIndex, usage),
      });
    });
  };
}

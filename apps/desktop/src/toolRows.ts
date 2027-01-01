import type { CanonicalEvent } from "./hub";

/** A tool call and the things the log records around it, read as one line. */
export type ToolItem = {
  kind: "tool";
  id: string;
  call: CanonicalEvent;
  result?: CanonicalEvent;
  /** The decision that let the call run; the row draws it as a mark. */
  approval?: CanonicalEvent;
  /** The ask a person answered; the approval says how it ended. */
  request?: CanonicalEvent;
};

export type Item = { kind: "event"; id: string; event: CanonicalEvent } | ToolItem;

/** What only the statistics show. */
const MEASURES = new Set(["turn_usage", "side_usage"]);

/**
 * Groups the log into rows: a call owns its ask, its approval and its result,
 * wherever in the log the Hub recorded them.
 */
export function items(events: CanonicalEvent[]): Item[] {
  const out: Item[] = [];
  const calls = new Map<string, ToolItem>();
  for (const event of events) {
    if (MEASURES.has(event.kind)) continue;
    if (event.kind === "tool_call") {
      const item: ToolItem = { kind: "tool", id: event.event_id, call: event };
      calls.set(event.payload.tool_call_id, item);
      out.push(item);
      continue;
    }
    const call = calls.get(event.payload.request_id ?? event.payload.tool_call_id);
    if (event.kind === "tool_result" && call) {
      call.result = event;
    } else if (event.kind === "permission_requested" && call) {
      call.request = event;
    } else if (event.kind === "permission" && event.payload.decision === "allow" && call) {
      call.approval = event;
    } else {
      out.push({ kind: "event", id: event.event_id, event });
    }
  }
  return out;
}

/** What only comes with the next response of the model, or between two of them. */
const NEXT_RESPONSE = new Set(["user_message", "thought", "assistant_message", "retry", "compaction"]);

/**
 * The messages that answer the user, by their event ids: those whose response
 * called no tool. The calls of a response are recorded after its message and its
 * usage, so the last message is open while the session runs. It then stays what
 * it was in `before`, as a new turn does not take an answer back.
 */
export function answers(events: CanonicalEvent[], running: boolean, before: ReadonlySet<string> = new Set()): Set<string> {
  const found = new Set<string>();
  let message: string | undefined;
  let measured = false;
  for (const { event_id, kind } of events) {
    if (message !== undefined) {
      if (kind === "tool_call") message = undefined;
      else if (NEXT_RESPONSE.has(kind) || (kind === "turn_usage" && measured)) {
        found.add(message);
        message = undefined;
      } else if (kind === "turn_usage") measured = true;
    }
    if (kind === "assistant_message") {
      message = event_id;
      measured = false;
    }
  }
  if (message !== undefined && (!running || before.has(message))) found.add(message);
  return found;
}

/** Every event a row stands for; a search hit on any of them marks the row. */
export function itemEvents(item: Item): string[] {
  if (item.kind === "event") return [item.id];
  return [item.call, item.request, item.approval, item.result]
    .filter((event): event is CanonicalEvent => event !== undefined)
    .map((event) => event.event_id);
}

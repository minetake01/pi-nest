import {
  parseProxyDecisionPayload,
  type CanonicalEvent,
  type HubReader,
} from "@pi-nest/shared";

export interface ObserverSessionState {
  consecutiveSteers: number;
  injectedKeys: Set<string>;
  /** True once a needs_human has been issued since the latest human input. */
  needsHumanIssued: boolean;
}

const PAGE_SIZE = 5000;

export async function readAllSessionEvents(
  reader: HubReader,
  sessionId: string,
): Promise<CanonicalEvent[]> {
  const events: CanonicalEvent[] = [];
  let after: string | undefined;
  for (;;) {
    const page = await reader.readEvents({
      session_id: sessionId,
      ...(after === undefined ? {} : { after_event_id: after }),
      limit: PAGE_SIZE,
    });
    events.push(...page);
    if (page.length < PAGE_SIZE) {
      return events;
    }
    after = page[page.length - 1]!.event_id;
  }
}

export function isHumanInput(event: CanonicalEvent): boolean {
  return (
    event.actor === "user" &&
    (event.kind === "entry" || event.kind === "steer")
  );
}

export function forkKey(summary: string): string {
  const normalized = summary
    .normalize("NFKC")
    .replace(/\s+/gu, " ")
    .trim()
    .toLowerCase();
  return `fork:${normalized}`;
}

function addEvidenceKeys(keys: Set<string>, evidence: unknown): void {
  if (!Array.isArray(evidence)) {
    return;
  }
  for (const item of evidence) {
    if (
      typeof item === "object" &&
      item !== null &&
      typeof (item as { event_id?: unknown }).event_id === "string"
    ) {
      keys.add(`event:${(item as { event_id: string }).event_id}`);
    }
  }
}

/**
 * Rebuild the anti-loop state from the canonical log so a session handed to
 * another node or resumed later keeps the same steer budget and dedupe set.
 * Only delivered (`steer` actor proxy) events consume the budget; a failed
 * steer never produces one.
 */
export function reconstructObserverState(
  events: readonly CanonicalEvent[],
): { state: ObserverSessionState; errors: string[] } {
  const state: ObserverSessionState = {
    consecutiveSteers: 0,
    injectedKeys: new Set(),
    needsHumanIssued: false,
  };
  const errors: string[] = [];

  for (const event of events) {
    if (isHumanInput(event)) {
      state.consecutiveSteers = 0;
      state.injectedKeys.clear();
      state.needsHumanIssued = false;
      continue;
    }
    if (event.kind === "needs_human") {
      state.needsHumanIssued = true;
      continue;
    }
    if (event.kind === "proxy_decision") {
      try {
        const payload = parseProxyDecisionPayload(event.payload);
        if (payload.decision === "steer") {
          for (const unitId of payload.unit_ids) {
            state.injectedKeys.add(`unit:${unitId}`);
          }
          addEvidenceKeys(state.injectedKeys, payload.evidence);
          // Only a delivered `steer` event consumes the budget. Shadow
          // decisions add to the dedupe set so a restart does not repeat the
          // same would-be steer, but they must not consume the active budget.
        }
        if (payload.decision === "needs_human") {
          state.needsHumanIssued = true;
          if (payload.summary !== undefined) {
            state.injectedKeys.add(forkKey(payload.summary));
          }
        }
      } catch (error) {
        errors.push(
          `proxy_decision ${event.event_id}: ${
            error instanceof Error ? error.message : String(error)
          }`,
        );
      }
      continue;
    }
    if (event.kind === "steer" && event.actor === "proxy") {
      state.consecutiveSteers += 1;
      if (
        typeof event.payload === "object" &&
        event.payload !== null &&
        "evidence" in event.payload
      ) {
        addEvidenceKeys(
          state.injectedKeys,
          (event.payload as { evidence: unknown }).evidence,
        );
      }
    }
  }

  return { state, errors };
}

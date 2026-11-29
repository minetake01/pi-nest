import {
  extractEventText,
  type CanonicalEvent,
  type HubReader,
  type MemoryProvider,
  type SteeringEvidence,
} from "@pi-nest/shared";

export class SteeringEvidenceError extends Error {
  readonly eventId: string;

  constructor(eventId: string, message: string) {
    super(message);
    this.name = "SteeringEvidenceError";
    this.eventId = eventId;
  }
}

/**
 * Fail-Fast evidence check used before a steer is queued. A citation must name
 * an existing event and its quote must occur in the exact text projection that
 * Phase 3 uses for memory verification.
 */
export async function verifySteeringEvidence(
  reader: Pick<HubReader, "getEvent">,
  evidence: readonly SteeringEvidence[],
): Promise<void> {
  for (const item of evidence) {
    const event = await reader.getEvent(item.event_id);
    if (event === null) {
      throw new SteeringEvidenceError(
        item.event_id,
        `Evidence event ${item.event_id} does not exist`,
      );
    }
    if (!extractEventText(event).includes(item.quote)) {
      throw new SteeringEvidenceError(
        item.event_id,
        `Evidence quote is not present in event ${item.event_id}`,
      );
    }
  }
}

export function summarizeEvent(event: CanonicalEvent): Record<string, unknown> {
  const payload =
    typeof event.payload === "object" && event.payload !== null
      ? (event.payload as Record<string, unknown>)
      : {};
  return {
    event_id: event.event_id,
    session_id: event.session_id,
    parent_session_id: event.parent_session_id,
    ts: event.ts,
    actor: event.actor,
    kind: event.kind,
    ...(typeof payload["entry_id"] === "string"
      ? { entry_id: payload["entry_id"] }
      : {}),
    ...(typeof payload["entry_type"] === "string"
      ? { entry_type: payload["entry_type"] }
      : {}),
    text: extractEventText(event),
  };
}

export interface HubSyncDependencies {
  reader: HubReader;
  /** Phase 3 replaces the empty provider; the boundary exists now. */
  memory?: MemoryProvider;
}

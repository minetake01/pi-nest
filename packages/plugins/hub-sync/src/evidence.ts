import {
  EvidenceError,
  extractEventText,
  verifyEvidence,
  type CanonicalEvent,
  type HubReader,
  type SteeringEvidence,
} from "@pi-nest/shared";

export { EvidenceError as SteeringEvidenceError };

/**
 * Fail-Fast evidence check used before a steer is queued. A citation must name
 * an existing event and its quote must occur in the exact text projection the
 * memory provider verifies against; the shared `verifyEvidence` carries both
 * checks, this wrapper only adds the Hub read.
 */
export async function verifySteeringEvidence(
  reader: Pick<HubReader, "getEvent">,
  evidence: readonly SteeringEvidence[],
): Promise<void> {
  for (const item of evidence) {
    verifyEvidence(await reader.getEvent(item.event_id), item);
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
}

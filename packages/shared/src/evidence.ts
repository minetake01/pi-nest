import { extractEventText } from "./payloads.js";
import {
  expectArray,
  expectNonBlankText,
  expectRecord,
  expectString,
} from "./validation.js";

/**
 * A pinpoint citation into the canonical event log. Steering, memory and run
 * records share the one shape so an observer can cite one piece of evidence
 * everywhere; a record that needs more (memory's `stated_at`, a run's session)
 * extends this one.
 */
export interface SteeringEvidence {
  event_id: string;
  quote: string;
}

export function parseSteeringEvidence(
  value: unknown,
  path = "evidence",
): SteeringEvidence {
  const record = expectRecord(value, path);
  return {
    event_id: expectString(record["event_id"], `${path}.event_id`),
    quote: expectNonBlankText(record["quote"], `${path}.quote`),
  };
}

export function parseSteeringEvidenceArray(
  value: unknown,
  path = "evidence",
): SteeringEvidence[] {
  return expectArray(value, path).map((item, index) =>
    parseSteeringEvidence(item, `${path}[${index}]`),
  );
}

/**
 * The citation checks every consumer of the canonical log shares: the named
 * event exists and the quote occurs in its text projection. The projection
 * itself lives in entries.ts and stays the single place that knows payload
 * shapes.
 */
export function verifyEvidence(
  event: { kind: string; payload: unknown } | null | undefined,
  evidence: SteeringEvidence,
): void {
  if (event === null || event === undefined) {
    throw new EvidenceError(
      evidence.event_id,
      `Evidence event ${evidence.event_id} does not exist`,
    );
  }
  if (!extractEventText(event).includes(evidence.quote)) {
    throw new EvidenceError(
      evidence.event_id,
      `Evidence quote is not present in event ${evidence.event_id}`,
    );
  }
}

/**
 * A failed citation. Consumers add their own context (steer, memory scope,
 * run record) on top of this; the shared fact is which event failed.
 */
export class EvidenceError extends Error {
  readonly eventId: string;

  constructor(eventId: string, message: string) {
    super(message);
    this.name = "EvidenceError";
    this.eventId = eventId;
  }
}

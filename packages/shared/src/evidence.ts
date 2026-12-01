import {
  expectArray,
  expectNonBlankText,
  expectRecord,
  expectString,
} from "./validation.js";

/**
 * A pinpoint citation into the canonical event log. Steering and memory share
 * the same shape so an observer can cite one piece of evidence everywhere.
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

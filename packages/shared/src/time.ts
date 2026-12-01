import { ValidationError } from "./errors.js";

const RFC3339_PATTERN =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

export function isRfc3339Timestamp(value: string): boolean {
  if (!RFC3339_PATTERN.test(value)) {
    return false;
  }
  return Number.isFinite(Date.parse(value));
}

/**
 * The one timestamp parser for wire payloads. Parsers report failures as
 * `ValidationError` so the Hub can answer 400 with the offending path; the
 * boolean form above stays for checks that branch instead of throw.
 */
export function expectRfc3339Timestamp(
  value: unknown,
  path: string,
): string {
  const timestamp =
    typeof value === "string" ? value : String(value);
  if (!isRfc3339Timestamp(timestamp)) {
    throw new ValidationError(path, "must be an RFC3339 timestamp");
  }
  return timestamp;
}

export function nowRfc3339(now: Date = new Date()): string {
  return now.toISOString();
}

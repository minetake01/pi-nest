const RFC3339_PATTERN =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

export function isRfc3339Timestamp(value: string): boolean {
  if (!RFC3339_PATTERN.test(value)) {
    return false;
  }
  return Number.isFinite(Date.parse(value));
}

export function assertRfc3339Timestamp(value: string, label: string): void {
  if (!isRfc3339Timestamp(value)) {
    throw new RangeError(`${label} must be an RFC3339 timestamp: ${value}`);
  }
}

export function nowRfc3339(now: Date = new Date()): string {
  return now.toISOString();
}

/** How numbers, times and failures read, the same on every screen. */

const short = (value: number) => String(Number(value.toFixed(value < 100 ? 1 : 0)));

export function tokenCount(value: number): string {
  if (value >= 999_500) return `${short(value / 1_000_000)}M`;
  return value >= 1000 ? `${short(value / 1000)}K` : String(value);
}

/** "33分34秒"; tenths while they still matter. */
export function duration(ms: number): string {
  const seconds = ms / 1000;
  if (seconds < 10) return `${Math.round(seconds * 10) / 10}秒`;
  const whole = Math.round(seconds);
  if (whole < 60) return `${whole}秒`;
  if (whole < 3600) return `${Math.floor(whole / 60)}分${whole % 60}秒`;
  return `${Math.floor(whole / 3600)}時間${Math.floor((whole % 3600) / 60)}分`;
}

/** "2026-12-31 21:39", on the clock of this PC. */
export function dateTime(ts: string): string {
  const at = new Date(ts);
  const two = (value: number) => String(value).padStart(2, "0");
  return `${at.getFullYear()}-${two(at.getMonth() + 1)}-${two(at.getDate())} ${two(at.getHours())}:${two(at.getMinutes())}`;
}

/** A single call often costs less than a cent. */
export const dollars = (value: number) => `$${value.toFixed(value > 0 && value < 0.1 ? 4 : 2)}`;

export const fileSize = (bytes: number) => (bytes >= 1e9 ? `${(bytes / 1e9).toFixed(1)}GB` : `${Math.round(bytes / 1e6)}MB`);

/** What a failure says to a person. */
export const reasonOf = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));

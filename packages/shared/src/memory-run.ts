import { ValidationError } from "./errors.js";
import { parseMemoryScope, type MemoryScope } from "./memory.js";
import { expectRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectOptionalString,
  expectRecord,
  expectString,
} from "./validation.js";

export const MEMORY_RUN_STATUSES = ["completed", "failed"] as const;
export type MemoryRunStatus = (typeof MEMORY_RUN_STATUSES)[number];

export interface MemoryRunTurn {
  model: string;
  total_tokens: number;
  tools: Record<string, number>;
}

/**
 * One Memory Runner execution. The memory changes caused by the run live in the
 * memory scopes' applied-patch history and point back with `run_id`; this record
 * only retains which input range was processed and how the turn ended.
 */
export interface MemoryRunPayload {
  run_id: string;
  status: MemoryRunStatus;
  from_seq: number;
  to_seq: number;
  from_event_id: string;
  from_session_id: string;
  to_event_id: string;
  event_count: number;
  session_count: number;
  started_at: string;
  finished_at: string;
  turn?: MemoryRunTurn;
  error?: string;
}

export interface MemoryRunRecord extends MemoryRunPayload {
  seq: number;
}

export interface MemoryChangeRecord {
  scope: MemoryScope;
  patch_id: string;
  applied_at: string;
  run_id: string;
  ops: unknown[];
}

function parseTurn(value: unknown, path: string): MemoryRunTurn {
  const record = expectRecord(value, path);
  const tools = expectRecord(record["tools"], `${path}.tools`);
  return {
    model: expectString(record["model"], `${path}.model`),
    total_tokens: expectInteger(
      record["total_tokens"],
      `${path}.total_tokens`,
      { min: 0 },
    ),
    tools: Object.fromEntries(
      Object.entries(tools).map(([name, count]) => [
        name,
        expectInteger(count, `${path}.tools.${name}`, { min: 0 }),
      ]),
    ),
  };
}

export function parseMemoryRunPayload(
  value: unknown,
  path = "run",
): MemoryRunPayload {
  const record = expectRecord(value, path);
  const error = expectOptionalString(record["error"], `${path}.error`);
  if (record["status"] === "failed" && error === undefined) {
    throw new ValidationError(
      `${path}.error`,
      "a failed run must record why it failed",
    );
  }
  return {
    run_id: expectString(record["run_id"], `${path}.run_id`),
    status: expectEnum(
      record["status"],
      `${path}.status`,
      MEMORY_RUN_STATUSES,
    ),
    from_seq: expectInteger(record["from_seq"], `${path}.from_seq`, {
      min: 0,
    }),
    to_seq: expectInteger(record["to_seq"], `${path}.to_seq`, { min: 0 }),
    from_event_id: expectString(
      record["from_event_id"],
      `${path}.from_event_id`,
    ),
    from_session_id: expectString(
      record["from_session_id"],
      `${path}.from_session_id`,
    ),
    to_event_id: expectString(record["to_event_id"], `${path}.to_event_id`),
    event_count: expectInteger(
      record["event_count"],
      `${path}.event_count`,
      { min: 0 },
    ),
    session_count: expectInteger(
      record["session_count"],
      `${path}.session_count`,
      { min: 0 },
    ),
    started_at: expectRfc3339Timestamp(
      record["started_at"],
      `${path}.started_at`,
    ),
    finished_at: expectRfc3339Timestamp(
      record["finished_at"],
      `${path}.finished_at`,
    ),
    ...(record["turn"] === undefined
      ? {}
      : { turn: parseTurn(record["turn"], `${path}.turn`) }),
    ...(error === undefined ? {} : { error }),
  };
}

export function parseMemoryRunRecord(
  value: unknown,
  path = "run",
): MemoryRunRecord {
  const record = expectRecord(value, path);
  return {
    ...parseMemoryRunPayload(value, path),
    seq: expectInteger(record["seq"], `${path}.seq`, { min: 1 }),
  };
}

export function parseMemoryChangeRecord(
  value: unknown,
  path = "change",
): MemoryChangeRecord {
  const record = expectRecord(value, path);
  return {
    scope: parseMemoryScope(record["scope"], `${path}.scope`),
    patch_id: expectString(record["patch_id"], `${path}.patch_id`),
    applied_at: expectRfc3339Timestamp(
      record["applied_at"],
      `${path}.applied_at`,
    ),
    run_id: expectString(record["run_id"], `${path}.run_id`),
    ops: expectArray(record["ops"], `${path}.ops`),
  };
}

export function parseMemoryChanges(value: unknown): MemoryChangeRecord[] {
  return expectArray(value, "changes").map((item, index) =>
    parseMemoryChangeRecord(item, `changes[${index}]`),
  );
}

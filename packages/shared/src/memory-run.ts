import { ValidationError } from "./errors.js";
import { ACTORS, type Actor } from "./events.js";
import {
  parseMemoryScope,
  type MemoryEvidence,
  type MemoryScope,
} from "./memory.js";
import { expectRfc3339Timestamp } from "./time.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectNonBlankText,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
} from "./validation.js";

/**
 * The pseudo-session that holds the Memory Runner's own history. It is a record
 * stream, not a conversation, so the Hub keeps it out of the session list.
 */
export const MEMORY_RUN_SESSION = "memory/runner";

export const MEMORY_RUN_STATUSES = ["completed", "failed"] as const;
export type MemoryRunStatus = (typeof MEMORY_RUN_STATUSES)[number];

export interface MemoryRunSource extends MemoryEvidence {
  session_id: string;
  actor: Actor;
}

export type MemoryRunOp =
  | {
      op: "put";
      id: string;
      scope: MemoryScope;
      supersedes: string[];
      sources: MemoryRunSource[];
    }
  | { op: "retire"; id: string; reason: string };

export interface MemoryRunTurn {
  harness: string;
  model: string;
  total_tokens: number;
  tools: Record<string, number>;
}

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
  memory_ops: MemoryRunOp[];
  turn?: MemoryRunTurn;
  error?: string;
}

function parseMemorySource(value: unknown, path: string): MemoryRunSource {
  const record = expectRecord(value, path);
  return {
    event_id: expectString(record["event_id"], `${path}.event_id`),
    session_id: expectString(record["session_id"], `${path}.session_id`),
    actor: expectEnum(record["actor"], `${path}.actor`, ACTORS),
    stated_at: expectRfc3339Timestamp(
      record["stated_at"],
      `${path}.stated_at`,
    ),
    quote: expectNonBlankText(record["quote"], `${path}.quote`),
  };
}

function parseMemoryOp(value: unknown, path: string): MemoryRunOp {
  const record = expectRecord(value, path);
  const op = expectEnum(record["op"], `${path}.op`, ["put", "retire"] as const);
  if (op === "retire") {
    return {
      op,
      id: expectString(record["id"], `${path}.id`),
      reason: expectString(record["reason"], `${path}.reason`),
    };
  }
  return {
    op,
    id: expectString(record["id"], `${path}.id`),
    scope: parseMemoryScope(record["scope"], `${path}.scope`),
    supersedes: expectStringArray(record["supersedes"], `${path}.supersedes`),
    sources: expectArray(record["sources"], `${path}.sources`).map(
      (source, index) => parseMemorySource(source, `${path}.sources[${index}]`),
    ),
  };
}

function parseTurn(value: unknown, path: string): MemoryRunTurn {
  const record = expectRecord(value, path);
  const tools = expectRecord(record["tools"], `${path}.tools`);
  return {
    harness: expectString(record["harness"] ?? "pi", `${path}.harness`),
    model: expectString(record["model"], `${path}.model`),
    total_tokens: expectInteger(record["total_tokens"], `${path}.total_tokens`, {
      min: 0,
    }),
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
  path = "payload",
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
    status: expectEnum(record["status"], `${path}.status`, MEMORY_RUN_STATUSES),
    from_seq: expectInteger(record["from_seq"], `${path}.from_seq`, { min: 0 }),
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
    started_at: expectString(record["started_at"], `${path}.started_at`),
    finished_at: expectString(record["finished_at"], `${path}.finished_at`),
    memory_ops: expectArray(record["memory_ops"], `${path}.memory_ops`).map(
      (op, index) => parseMemoryOp(op, `${path}.memory_ops[${index}]`),
    ),
    ...(record["turn"] === undefined
      ? {}
      : { turn: parseTurn(record["turn"], `${path}.turn`) }),
    ...(error === undefined ? {} : { error }),
  };
}

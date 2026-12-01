import {
  parseEntryEventPayload,
  parseSessionMetaPayload,
  parseSessionWorkspacePayload,
} from "./entries.js";
import { parseGuardDecisionPayload } from "./guard.js";
import { parseMetaRunPayload } from "./meta.js";
import { parseProxyDecisionPayload, parseProxyNeedsHumanPayload } from "./proxy.js";
import { newUuidv7 } from "./ids.js";
import { isRfc3339Timestamp, nowRfc3339 } from "./time.js";
import {
  expectBoolean,
  expectEnum,
  expectInteger,
  expectJsonValue,
  expectNullableString,
  expectOptionalInteger,
  expectRecord,
  expectString,
  isRecord,
} from "./validation.js";
import { ValidationError } from "./errors.js";

export const ACTORS = ["user", "agent", "proxy", "guard", "system"] as const;
export type Actor = (typeof ACTORS)[number];

export const EVENT_KINDS = [
  "entry",
  "steer",
  "prompt",
  "thinking",
  "text",
  "tool_call",
  "tool_result",
  "compaction",
  "branch",
  "proxy_decision",
  "needs_human",
  "guard_decision",
  "meta_run",
  "turn_usage",
  "session_meta",
  "session_workspace",
  "session_end",
] as const;
export type EventKind = (typeof EVENT_KINDS)[number];

export const HOST_OSES = ["windows", "macos", "linux"] as const;
export type HostOs = (typeof HOST_OSES)[number];

export interface EventMeta {
  node_id: string;
  host_os: HostOs;
  project_id: string | null;
  git_head: string | null;
  /**
   * Session ownership generation. The Hub rejects writes carrying an older
   * generation, so a node that was replaced cannot append to the session.
   */
  generation: number;
}

export interface CanonicalEvent<T = unknown> {
  event_id: string;
  session_id: string;
  parent_session_id: string | null;
  ts: string;
  actor: Actor;
  kind: EventKind;
  payload: T;
  meta: EventMeta;
  /**
   * Hub append order. Assigned by the store when an event is read; callers
   * never supply it on append. It is the deterministic tie-breaker when two
   * events carry the same `ts`, which is common for restored entries.
   */
  seq?: number;
}

export interface EventReadQuery {
  session_id?: string;
  project_id?: string;
  /** Exclusive Hub append-order cursor for forward scans across sessions. */
  after_seq?: number;
  after_event_id?: string;
  kinds?: EventKind[];
  actors?: Actor[];
  limit?: number;
}

export const SESSION_END_REASONS = [
  "closed",
  "shutdown",
  "offline",
  "crashed",
] as const;
export type SessionEndReason = (typeof SESSION_END_REASONS)[number];

export interface SessionEndPayload {
  reason: SessionEndReason;
}

/**
 * Token and cost accounting for one finished turn. It is recorded next to the
 * turn's entries because only the assistant message's `usage` carries the
 * provider's billed cost; deriving totals from stored entries would make the
 * GUI reproduce provider pricing instead of reading what was billed.
 *
 * `reasoning_tokens` is a subset of `output_tokens` (providers that report the
 * breakdown include reasoning in output), so summing the columns would
 * double-count it.
 */
export interface TurnUsagePayload {
  /** Model id that produced the turn; null when the turn reported none. */
  model: string | null;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  reasoning_tokens: number | null;
  total_tokens: number;
  cost_usd: number;
  /** True when the provider billed the cost rather than a catalog estimate. */
  cost_from_provider: boolean;
  turn: number | null;
}

export interface EventSearchQuery {
  query: string;
  session_id?: string;
  project_id?: string;
  limit?: number;
}

export const SESSION_STATUSES = [
  "idle",
  "active",
  "needs_human",
  "closed",
] as const;
export type SessionStatus = (typeof SESSION_STATUSES)[number];

export interface SessionSummary {
  session_id: string;
  parent_session_id: string | null;
  project_id: string | null;
  node_id: string;
  status: SessionStatus;
  needs_human: boolean;
  updated_at: string;
  cwd: string | null;
  title: string | null;
}

export function parseActor(value: unknown, path = "actor"): Actor {
  return expectEnum(value, path, ACTORS);
}

export function parseEventKind(value: unknown, path = "kind"): EventKind {
  return expectEnum(value, path, EVENT_KINDS);
}

export function parseSessionEndPayload(
  value: unknown,
  path = "payload",
): SessionEndPayload {
  const record = expectRecord(value, path);
  return {
    reason: expectEnum(record["reason"], `${path}.reason`, SESSION_END_REASONS),
  };
}

function expectCost(value: unknown, path: string): number {
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0) {
    throw new ValidationError(path, "expected a finite number >= 0");
  }
  return value;
}

export function parseTurnUsagePayload(
  value: unknown,
  path = "payload",
): TurnUsagePayload {
  const record = expectRecord(value, path);
  const model = record["model"];
  const reasoning = record["reasoning_tokens"];
  const turn = record["turn"];
  return {
    model:
      model === undefined || model === null
        ? null
        : expectString(model, `${path}.model`),
    input_tokens: expectInteger(record["input_tokens"], `${path}.input_tokens`, {
      min: 0,
    }),
    output_tokens: expectInteger(
      record["output_tokens"],
      `${path}.output_tokens`,
      { min: 0 },
    ),
    cache_read_tokens: expectInteger(
      record["cache_read_tokens"],
      `${path}.cache_read_tokens`,
      { min: 0 },
    ),
    cache_write_tokens: expectInteger(
      record["cache_write_tokens"],
      `${path}.cache_write_tokens`,
      { min: 0 },
    ),
    reasoning_tokens:
      reasoning === undefined || reasoning === null
        ? null
        : expectInteger(reasoning, `${path}.reasoning_tokens`, { min: 0 }),
    total_tokens: expectInteger(
      record["total_tokens"],
      `${path}.total_tokens`,
      { min: 0 },
    ),
    cost_usd: expectCost(record["cost_usd"], `${path}.cost_usd`),
    cost_from_provider: expectBoolean(
      record["cost_from_provider"],
      `${path}.cost_from_provider`,
    ),
    turn:
      turn === undefined || turn === null
        ? null
        : expectInteger(turn, `${path}.turn`, { min: 0 }),
  };
}

export function parseEventMeta(value: unknown, path = "meta"): EventMeta {
  const record = expectRecord(value, path);
  return {
    node_id: expectString(record["node_id"], `${path}.node_id`),
    host_os: expectEnum(record["host_os"], `${path}.host_os`, HOST_OSES),
    project_id: expectNullableString(
      record["project_id"],
      `${path}.project_id`,
    ),
    git_head: expectNullableString(record["git_head"], `${path}.git_head`),
    generation: expectInteger(record["generation"], `${path}.generation`, {
      min: 1,
    }),
  };
}

export function parseCanonicalEvent<T = unknown>(
  value: unknown,
  parsePayload?: (payload: unknown, path: string) => T,
): CanonicalEvent<T> {
  const record = expectRecord(value, "event");
  const payloadPath = "event.payload";
  const kind = parseEventKind(record["kind"], "event.kind");
  let payload: T;
  if (parsePayload) {
    payload = parsePayload(record["payload"], payloadPath);
  } else {
    expectJsonValue(record["payload"], payloadPath);
    if (kind === "entry" || kind === "steer") {
      payload = parseEntryEventPayload(record["payload"], payloadPath) as T;
    } else if (kind === "session_meta") {
      payload = parseSessionMetaPayload(record["payload"], payloadPath) as T;
    } else if (kind === "session_workspace") {
      payload = parseSessionWorkspacePayload(
        record["payload"],
        payloadPath,
      ) as T;
    } else if (kind === "session_end") {
      payload = parseSessionEndPayload(record["payload"], payloadPath) as T;
    } else if (kind === "guard_decision") {
      payload = parseGuardDecisionPayload(record["payload"], payloadPath) as T;
    } else if (kind === "meta_run") {
      payload = parseMetaRunPayload(record["payload"], payloadPath) as T;
    } else if (kind === "turn_usage") {
      payload = parseTurnUsagePayload(record["payload"], payloadPath) as T;
    } else if (kind === "proxy_decision") {
      payload = parseProxyDecisionPayload(record["payload"], payloadPath) as T;
    } else if (kind === "needs_human") {
      payload = parseProxyNeedsHumanPayload(record["payload"], payloadPath) as T;
    } else {
      payload = record["payload"] as T;
    }
  }

  const ts = expectString(record["ts"], "event.ts");
  if (!isRfc3339Timestamp(ts)) {
    throw new ValidationError("event.ts", "must be an RFC3339 timestamp");
  }

  const event: CanonicalEvent<T> = {
    event_id: expectString(record["event_id"], "event.event_id"),
    session_id: expectString(record["session_id"], "event.session_id"),
    parent_session_id: expectNullableString(
      record["parent_session_id"],
      "event.parent_session_id",
    ),
    ts,
    actor: parseActor(record["actor"], "event.actor"),
    kind,
    payload,
    meta: parseEventMeta(record["meta"], "event.meta"),
    ...(record["seq"] === undefined
      ? {}
      : {
          seq: expectInteger(record["seq"], "event.seq", {
            min: 0,
          }),
        }),
  };

  return event;
}

export interface CreateCanonicalEventInput<T> {
  session_id: string;
  parent_session_id?: string | null;
  actor: Actor;
  kind: EventKind;
  payload: T;
  meta: Omit<EventMeta, "generation"> & { generation?: number };
  event_id?: string;
  ts?: string;
}

export function createCanonicalEvent<T>(
  input: CreateCanonicalEventInput<T>,
): CanonicalEvent<T> {
  const event: CanonicalEvent<T> = {
    event_id: input.event_id ?? newUuidv7(),
    session_id: input.session_id,
    parent_session_id: input.parent_session_id ?? null,
    ts: input.ts ?? nowRfc3339(),
    actor: input.actor,
    kind: input.kind,
    payload: input.payload,
    meta: {
      ...input.meta,
      generation: input.meta.generation ?? 1,
    },
  };

  return parseCanonicalEvent(event);
}

export function parseEventSearchQuery(
  value: unknown,
  path = "query",
): EventSearchQuery {
  const record = expectRecord(value, path);
  const query = expectString(record["query"], `${path}.query`);
  const sessionId = record["session_id"];
  const projectId = record["project_id"];
  const limit = expectOptionalInteger(record["limit"], `${path}.limit`, {
    min: 1,
    max: 500,
  });

  return {
    query,
    ...(sessionId === undefined
      ? {}
      : { session_id: expectString(sessionId, `${path}.session_id`) }),
    ...(projectId === undefined
      ? {}
      : { project_id: expectString(projectId, `${path}.project_id`) }),
    ...(limit === undefined ? {} : { limit }),
  };
}

export function isCanonicalEvent(value: unknown): value is CanonicalEvent {
  try {
    parseCanonicalEvent(value);
    return true;
  } catch (error) {
    if (error instanceof ValidationError) {
      return false;
    }
    throw error;
  }
}

export function assertEventPayloadRecord(
  event: CanonicalEvent,
): Record<string, unknown> {
  if (!isRecord(event.payload)) {
    throw new ValidationError("event.payload", "expected an object");
  }
  return event.payload;
}

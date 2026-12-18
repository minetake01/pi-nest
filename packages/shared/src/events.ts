import {
  parseAssistantMessagePayload,
  parseCompactionPayload,
  parseObserverNotePayload,
  parsePermissionPayload,
  parseSessionMetaPayload,
  parseSessionWorkspacePayload,
  parseThoughtPayload,
  parseToolCallPayload,
  parseToolResultPayload,
  parseUserMessagePayload,
  type HarnessId,
} from "./payloads.js";
import { parseMemoryRunPayload } from "./memory-run.js";
import { newUuidv7 } from "./ids.js";
import { expectRfc3339Timestamp, nowRfc3339 } from "./time.js";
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

export const ACTORS = ["user", "agent", "observer", "gate", "system"] as const;
export type Actor = (typeof ACTORS)[number];

/**
 * Canonical event kinds. Pi session updates project onto this single normalized
 * vocabulary so the Hub, Memory, Observer, Memory Runner, Session Monitor,
 * and GUI never depend on Pi's internal session format.
 */
export const EVENT_KINDS = [
  "user_message",
  "thought",
  "assistant_message",
  "tool_call",
  "tool_result",
  "permission",
  "observer_note",
  "turn_usage",
  "compaction",
  "session_meta",
  "session_workspace",
  "memory_run",
] as const;
export type EventKind = (typeof EVENT_KINDS)[number];

export const HOST_OSES = ["windows", "macos", "linux"] as const;
export type HostOs = (typeof HOST_OSES)[number];

export interface EventMeta {
  node_id: string;
  host_os: HostOs;
  project_id: string | null;
  git_head: string | null;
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
  /** Hub append order assigned on read. */
  seq?: number;
}

export interface EventReadQuery {
  session_id?: string;
  project_id?: string;
  after_seq?: number;
  /**
   * Read backwards from this sequence: the closest `limit` events before it,
   * returned in append order. Cannot be combined with after_seq or
   * after_event_id.
   */
  before_seq?: number;
  after_event_id?: string;
  kinds?: EventKind[];
  actors?: Actor[];
  limit?: number;
}

export interface TurnUsagePayload {
  model: string | null;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  reasoning_tokens: number | null;
  total_tokens: number;
  cost_usd: number;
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
  "awaiting_approval",
] as const;
export type SessionStatus = (typeof SESSION_STATUSES)[number];

export interface SessionSummary {
  session_id: string;
  parent_session_id: string | null;
  project_id: string | null;
  node_id: string;
  harness: HarnessId;
  status: SessionStatus;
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
    switch (kind) {
      case "user_message":
        payload = parseUserMessagePayload(record["payload"], payloadPath) as T;
        break;
      case "thought":
        payload = parseThoughtPayload(record["payload"], payloadPath) as T;
        break;
      case "assistant_message":
        payload = parseAssistantMessagePayload(
          record["payload"],
          payloadPath,
        ) as T;
        break;
      case "tool_call":
        payload = parseToolCallPayload(record["payload"], payloadPath) as T;
        break;
      case "tool_result":
        payload = parseToolResultPayload(record["payload"], payloadPath) as T;
        break;
      case "permission":
        payload = parsePermissionPayload(record["payload"], payloadPath) as T;
        break;
      case "observer_note":
        payload = parseObserverNotePayload(record["payload"], payloadPath) as T;
        break;
      case "turn_usage":
        payload = parseTurnUsagePayload(record["payload"], payloadPath) as T;
        break;
      case "compaction":
        payload = parseCompactionPayload(record["payload"], payloadPath) as T;
        break;
      case "session_meta":
        payload = parseSessionMetaPayload(record["payload"], payloadPath) as T;
        break;
      case "session_workspace":
        payload = parseSessionWorkspacePayload(
          record["payload"],
          payloadPath,
        ) as T;
        break;
      case "memory_run":
        payload = parseMemoryRunPayload(record["payload"], payloadPath) as T;
        break;
    }
  }

  const ts = expectRfc3339Timestamp(record["ts"], "event.ts");

  return {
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

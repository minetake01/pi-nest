import { newUuidv7 } from "./ids.js";
import { isRfc3339Timestamp, nowRfc3339 } from "./time.js";
import {
  expectEnum,
  expectJsonValue,
  expectNullableString,
  expectOptionalInteger,
  expectRecord,
  expectString,
  isRecord,
} from "./validation.js";
import { ValidationError } from "./errors.js";

export const ACTORS = ["user", "agent", "proxy", "system"] as const;
export type Actor = (typeof ACTORS)[number];

export const EVENT_KINDS = [
  "prompt",
  "thinking",
  "text",
  "tool_call",
  "tool_result",
  "steer",
  "compaction",
  "branch",
  "proxy_decision",
  "needs_human",
  "session_meta",
] as const;
export type EventKind = (typeof EVENT_KINDS)[number];

export const HOST_OSES = ["windows", "macos", "linux"] as const;
export type HostOs = (typeof HOST_OSES)[number];

export interface EventMeta {
  node_id: string;
  host_os: HostOs;
  project_id: string | null;
  git_head: string | null;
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
}

export interface EventReadQuery {
  session_id?: string;
  project_id?: string;
  after_event_id?: string;
  limit?: number;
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
}

export function parseActor(value: unknown, path = "actor"): Actor {
  return expectEnum(value, path, ACTORS);
}

export function parseEventKind(value: unknown, path = "kind"): EventKind {
  return expectEnum(value, path, EVENT_KINDS);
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
  };
}

export function parseCanonicalEvent<T = unknown>(
  value: unknown,
  parsePayload?: (payload: unknown, path: string) => T,
): CanonicalEvent<T> {
  const record = expectRecord(value, "event");
  const payloadPath = "event.payload";
  let payload: T;
  if (parsePayload) {
    payload = parsePayload(record["payload"], payloadPath);
  } else {
    expectJsonValue(record["payload"], payloadPath);
    payload = record["payload"] as T;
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
    kind: parseEventKind(record["kind"], "event.kind"),
    payload,
    meta: parseEventMeta(record["meta"], "event.meta"),
  };

  return event;
}

export interface CreateCanonicalEventInput<T> {
  session_id: string;
  parent_session_id?: string | null;
  actor: Actor;
  kind: EventKind;
  payload: T;
  meta: EventMeta;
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
    meta: input.meta,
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

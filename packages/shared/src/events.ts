import {
  parseEntryEventPayload,
  parseSessionMetaPayload,
} from "./entries.js";
import { parseGuardDecisionPayload } from "./guard.js";
import { parseMetaRunPayload } from "./meta.js";
import { parseProxyDecisionPayload, parseProxyNeedsHumanPayload } from "./proxy.js";
import { newUuidv7 } from "./ids.js";
import { isRfc3339Timestamp, nowRfc3339 } from "./time.js";
import {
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
  "session_meta",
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
    } else if (kind === "session_end") {
      payload = parseSessionEndPayload(record["payload"], payloadPath) as T;
    } else if (kind === "guard_decision") {
      payload = parseGuardDecisionPayload(record["payload"], payloadPath) as T;
    } else if (kind === "meta_run") {
      payload = parseMetaRunPayload(record["payload"], payloadPath) as T;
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

import { ValidationError } from "./errors.js";
import {
  parseSteeringEvidenceArray,
  type SteeringEvidence,
} from "./evidence.js";
import {
  expectArray,
  expectEnum,
  expectInteger,
  expectJsonValue,
  expectNonBlankText,
  expectNullableString,
  expectOptionalInteger,
  expectOptionalString,
  expectRecord,
  expectString,
  expectStringArray,
  isRecord,
} from "./validation.js";

export const HARNESS_IDS = ["pi"] as const;
export type HarnessId = (typeof HARNESS_IDS)[number];

export const TOOL_KINDS = [
  "read",
  "edit",
  "execute",
  "search",
  "fetch",
  "think",
  "other",
] as const;
export type ToolKind = (typeof TOOL_KINDS)[number];

export const TOOL_RESULT_STATUSES = [
  "completed",
  "failed",
  "cancelled",
] as const;
export type ToolResultStatus = (typeof TOOL_RESULT_STATUSES)[number];

export const PERMISSION_DECISIONS = ["allow", "reject", "cancelled"] as const;
export type PermissionDecision = (typeof PERMISSION_DECISIONS)[number];

export const PERMISSION_DECIDERS = ["gate", "user"] as const;
export type PermissionDecider = (typeof PERMISSION_DECIDERS)[number];

export const POLICY_MODES = ["shadow", "active"] as const;
export type PolicyMode = (typeof POLICY_MODES)[number];

export const OBSERVER_DELIVERIES = ["steer", "ui_only", "shadow"] as const;
export type ObserverDelivery = (typeof OBSERVER_DELIVERIES)[number];

export const USER_MESSAGE_SOURCES = ["user", "observer_steer"] as const;
export type UserMessageSource = (typeof USER_MESSAGE_SOURCES)[number];

export interface EventBlobDigest {
  key: string;
  sha256: string;
  size: number;
  content_type?: string;
}

export interface PromptAttachment {
  name: string;
  mime_type: string;
  kind: "text" | "image";
  size: number;
}

export interface UserMessagePayload {
  text: string;
  source: UserMessageSource;
  attachments?: PromptAttachment[];
  evidence?: SteeringEvidence[];
}

export interface ThoughtPayload {
  text: string;
}

export interface AssistantMessagePayload {
  text: string;
  blob?: EventBlobDigest | null;
}

export interface ToolCallPayload {
  tool_call_id: string;
  name: string;
  kind: ToolKind;
  title?: string;
  input?: unknown;
  blob?: EventBlobDigest | null;
}

export interface ToolResultPayload {
  tool_call_id: string;
  name?: string;
  status: ToolResultStatus;
  text: string;
  blob?: EventBlobDigest | null;
}

export interface PermissionPayload {
  request_id: string;
  tool_name: string;
  title: string;
  command?: string;
  decision: PermissionDecision;
  decided_by: PermissionDecider;
  reason?: string;
}

export interface ObserverNotePayload {
  mode: PolicyMode;
  delivered: ObserverDelivery;
  content: string;
  unit_ids: string[];
  evidence: SteeringEvidence[];
  target_event_id?: string;
  duration_ms?: number;
  /** Present when the Session Monitor, rather than tool-time recall, produced the note. */
  session_monitor?: SessionMonitorNoteMeta;
}

export interface SessionMonitorNoteMeta {
  phase: "initial" | "periodic";
  model_type: "llm" | "decision";
  model: string;
  confidence?: number;
}

export interface CompactionPayload {
  summary: string;
}

export interface SessionMetaPayload {
  cwd: string;
  title: string | null;
  harness: HarnessId;
  model?: string | null;
  git_branch?: string | null;
  generation: number;
}

export interface SessionWorkspacePayload {
  cwd: string;
  previous_cwd: string;
  project_id: string;
  previous_project_id: string | null;
}

const SHA256_RE = /^[a-f0-9]{64}$/;

export function parseEventBlobDigest(
  value: unknown,
  path = "blob",
): EventBlobDigest {
  const record = expectRecord(value, path);
  const sha256 = expectString(record["sha256"], `${path}.sha256`);
  if (!SHA256_RE.test(sha256)) {
    throw new ValidationError(`${path}.sha256`, "expected 64 lowercase hex chars");
  }
  return {
    key: expectString(record["key"], `${path}.key`),
    sha256,
    size: expectInteger(record["size"], `${path}.size`, { min: 0 }),
  };
}

function parseOptionalBlob(
  value: unknown,
  path: string,
): EventBlobDigest | null | undefined {
  if (value === undefined) return undefined;
  if (value === null) return null;
  return parseEventBlobDigest(value, path);
}

function parseAttachment(value: unknown, path: string): PromptAttachment {
  const record = expectRecord(value, path);
  return {
    name: expectString(record["name"], `${path}.name`),
    mime_type: expectString(record["mime_type"], `${path}.mime_type`),
    kind: expectEnum(record["kind"], `${path}.kind`, ["text", "image"] as const),
    size: expectInteger(record["size"], `${path}.size`, { min: 0 }),
  };
}

export function parseUserMessagePayload(
  value: unknown,
  path = "payload",
): UserMessagePayload {
  const record = expectRecord(value, path);
  const source = expectEnum(
    record["source"] ?? "user",
    `${path}.source`,
    USER_MESSAGE_SOURCES,
  );
  const attachments =
    record["attachments"] === undefined
      ? undefined
      : expectArray(record["attachments"], `${path}.attachments`).map(
          (item, idx) => parseAttachment(item, `${path}.attachments[${idx}]`),
        );
  const evidence =
    record["evidence"] === undefined
      ? undefined
      : parseSteeringEvidenceArray(record["evidence"], `${path}.evidence`);
  return {
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
    source,
    ...(attachments === undefined ? {} : { attachments }),
    ...(evidence === undefined ? {} : { evidence }),
  };
}

export function parseThoughtPayload(
  value: unknown,
  path = "payload",
): ThoughtPayload {
  const record = expectRecord(value, path);
  return {
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
  };
}

export function parseAssistantMessagePayload(
  value: unknown,
  path = "payload",
): AssistantMessagePayload {
  const record = expectRecord(value, path);
  const blob = parseOptionalBlob(record["blob"], `${path}.blob`);
  return {
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
    ...(blob === undefined ? {} : { blob }),
  };
}

export function parseToolCallPayload(
  value: unknown,
  path = "payload",
): ToolCallPayload {
  const record = expectRecord(value, path);
  const title = expectOptionalString(record["title"], `${path}.title`);
  const blob = parseOptionalBlob(record["blob"], `${path}.blob`);
  if (record["input"] !== undefined) {
    expectJsonValue(record["input"], `${path}.input`);
  }
  return {
    tool_call_id: expectString(record["tool_call_id"], `${path}.tool_call_id`),
    name: expectString(record["name"], `${path}.name`),
    kind: expectEnum(record["kind"] ?? "other", `${path}.kind`, TOOL_KINDS),
    ...(title === undefined ? {} : { title }),
    ...(record["input"] === undefined ? {} : { input: record["input"] }),
    ...(blob === undefined ? {} : { blob }),
  };
}

export function parseToolResultPayload(
  value: unknown,
  path = "payload",
): ToolResultPayload {
  const record = expectRecord(value, path);
  const name = expectOptionalString(record["name"], `${path}.name`);
  const blob = parseOptionalBlob(record["blob"], `${path}.blob`);
  return {
    tool_call_id: expectString(record["tool_call_id"], `${path}.tool_call_id`),
    ...(name === undefined ? {} : { name }),
    status: expectEnum(
      record["status"] ?? "completed",
      `${path}.status`,
      TOOL_RESULT_STATUSES,
    ),
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
    ...(blob === undefined ? {} : { blob }),
  };
}

export function parsePermissionPayload(
  value: unknown,
  path = "payload",
): PermissionPayload {
  const record = expectRecord(value, path);
  const command = expectOptionalString(record["command"], `${path}.command`);
  const reason = expectOptionalString(record["reason"], `${path}.reason`);
  return {
    request_id: expectString(record["request_id"], `${path}.request_id`),
    tool_name: expectString(record["tool_name"], `${path}.tool_name`),
    title: expectString(record["title"], `${path}.title`),
    ...(command === undefined ? {} : { command }),
    decision: expectEnum(
      record["decision"],
      `${path}.decision`,
      PERMISSION_DECISIONS,
    ),
    decided_by: expectEnum(
      record["decided_by"],
      `${path}.decided_by`,
      PERMISSION_DECIDERS,
    ),
    ...(reason === undefined ? {} : { reason }),
  };
}

export function parseObserverNotePayload(
  value: unknown,
  path = "payload",
): ObserverNotePayload {
  const record = expectRecord(value, path);
  const targetEventId = expectOptionalString(
    record["target_event_id"],
    `${path}.target_event_id`,
  );
  const durationMs = expectOptionalInteger(
    record["duration_ms"],
    `${path}.duration_ms`,
    { min: 0 },
  );
  const monitor = record["session_monitor"];
  let sessionMonitor: SessionMonitorNoteMeta | undefined;
  if (monitor !== undefined) {
    const meta = expectRecord(monitor, `${path}.session_monitor`);
    const confidence = meta["confidence"];
    if (
      confidence !== undefined &&
      (typeof confidence !== "number" ||
        !Number.isFinite(confidence) ||
        confidence < 0 ||
        confidence > 1)
    ) {
      throw new ValidationError(
        `${path}.session_monitor.confidence`,
        "expected a finite number between 0 and 1",
      );
    }
    sessionMonitor = {
      phase: expectEnum(meta["phase"], `${path}.session_monitor.phase`, [
        "initial",
        "periodic",
      ] as const),
      model_type: expectEnum(
        meta["model_type"],
        `${path}.session_monitor.model_type`,
        ["llm", "decision"] as const,
      ),
      model: expectString(meta["model"], `${path}.session_monitor.model`),
      ...(confidence === undefined ? {} : { confidence }),
    };
  }
  return {
    mode: expectEnum(record["mode"], `${path}.mode`, POLICY_MODES),
    delivered: expectEnum(
      record["delivered"],
      `${path}.delivered`,
      OBSERVER_DELIVERIES,
    ),
    content: expectNonBlankText(record["content"], `${path}.content`),
    unit_ids: expectStringArray(record["unit_ids"], `${path}.unit_ids`),
    evidence: parseSteeringEvidenceArray(
      record["evidence"],
      `${path}.evidence`,
    ),
    ...(targetEventId === undefined ? {} : { target_event_id: targetEventId }),
    ...(durationMs === undefined ? {} : { duration_ms: durationMs }),
    ...(sessionMonitor === undefined ? {} : { session_monitor: sessionMonitor }),
  };
}

export function parseCompactionPayload(
  value: unknown,
  path = "payload",
): CompactionPayload {
  const record = expectRecord(value, path);
  return {
    summary: expectString(record["summary"], `${path}.summary`, {
      allowEmpty: true,
      trim: false,
    }),
  };
}

export function parseSessionMetaPayload(
  value: unknown,
  path = "payload",
): SessionMetaPayload {
  const record = expectRecord(value, path);
  const model = record["model"];
  const gitBranch = record["git_branch"];
  return {
    cwd: expectString(record["cwd"], `${path}.cwd`),
    title: expectNullableString(record["title"], `${path}.title`),
    harness: expectEnum(
      record["harness"] ?? "pi",
      `${path}.harness`,
      HARNESS_IDS,
    ),
    ...(model === undefined
      ? {}
      : { model: expectNullableString(model, `${path}.model`) }),
    ...(gitBranch === undefined
      ? {}
      : { git_branch: expectNullableString(gitBranch, `${path}.git_branch`) }),
    generation: expectInteger(record["generation"] ?? 1, `${path}.generation`, {
      min: 1,
    }),
  };
}

export function parseSessionWorkspacePayload(
  value: unknown,
  path = "payload",
): SessionWorkspacePayload {
  const record = expectRecord(value, path);
  return {
    cwd: expectString(record["cwd"], `${path}.cwd`),
    previous_cwd: expectString(record["previous_cwd"], `${path}.previous_cwd`),
    project_id: expectString(record["project_id"], `${path}.project_id`),
    previous_project_id: expectNullableString(
      record["previous_project_id"],
      `${path}.previous_project_id`,
    ),
  };
}

/**
 * The single pure text projection over normalized canonical events. Memory
 * citation checks, observer matching, and session search all use this function.
 */
export function extractEventText(event: {
  kind: string;
  payload: unknown;
}): string {
  if (!isRecord(event.payload)) {
    return "";
  }
  const payload = event.payload;
  switch (event.kind) {
    case "user_message":
    case "thought":
    case "assistant_message":
    case "tool_result":
      return typeof payload["text"] === "string" ? payload["text"] : "";
    case "tool_call": {
      const parts: string[] = [];
      if (typeof payload["name"] === "string") parts.push(payload["name"]);
      if (typeof payload["title"] === "string") parts.push(payload["title"]);
      return parts.join(" ");
    }
    case "observer_note":
      return typeof payload["content"] === "string" ? payload["content"] : "";
    case "permission": {
      const parts: string[] = [];
      if (typeof payload["title"] === "string") parts.push(payload["title"]);
      if (typeof payload["command"] === "string") parts.push(payload["command"]);
      if (typeof payload["reason"] === "string") parts.push(payload["reason"]);
      return parts.join("\n");
    }
    case "compaction":
      return typeof payload["summary"] === "string" ? payload["summary"] : "";
    case "session_meta":
      return typeof payload["title"] === "string" ? payload["title"] : "";
    default:
      if (typeof payload["text"] === "string") return payload["text"];
      if (typeof payload["content"] === "string") return payload["content"];
      if (typeof payload["summary"] === "string") return payload["summary"];
      return "";
  }
}

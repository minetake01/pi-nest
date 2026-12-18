import { ValidationError } from "./errors.js";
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
  attachments?: PromptAttachment[];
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

export interface SessionMonitorNotePayload {
  phase: "initial" | "periodic";
  model_type: "llm" | "decision";
  model: string;
  content: string;
  unit_ids: string[];
  target_event_id?: string;
  duration_ms: number;
  confidence?: number;
}

export interface CompactionPayload {
  summary: string;
}

export interface SessionMetaPayload {
  cwd: string;
  model?: string | null;
  git_branch?: string | null;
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
  const attachments =
    record["attachments"] === undefined
      ? undefined
      : expectArray(record["attachments"], `${path}.attachments`).map(
          (item, idx) => parseAttachment(item, `${path}.attachments[${idx}]`),
        );
  return {
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
    ...(attachments === undefined ? {} : { attachments }),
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

export function parseSessionMonitorNotePayload(
  value: unknown,
  path = "payload",
): SessionMonitorNotePayload {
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
  if (durationMs === undefined) {
    throw new ValidationError(`${path}.duration_ms`, "is required");
  }
  const confidence = record["confidence"];
  if (
    confidence !== undefined &&
    (typeof confidence !== "number" ||
      !Number.isFinite(confidence) ||
      confidence < 0 ||
      confidence > 1)
  ) {
    throw new ValidationError(
      `${path}.confidence`,
      "expected a finite number between 0 and 1",
    );
  }
  return {
    phase: expectEnum(record["phase"], `${path}.phase`, [
      "initial",
      "periodic",
    ] as const),
    model_type: expectEnum(
      record["model_type"],
      `${path}.model_type`,
      ["llm", "decision"] as const,
    ),
    model: expectString(record["model"], `${path}.model`),
    content: expectNonBlankText(record["content"], `${path}.content`),
    unit_ids: expectStringArray(record["unit_ids"], `${path}.unit_ids`),
    ...(targetEventId === undefined ? {} : { target_event_id: targetEventId }),
    duration_ms: durationMs,
    ...(confidence === undefined ? {} : { confidence }),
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
    ...(model === undefined
      ? {}
      : { model: expectNullableString(model, `${path}.model`) }),
    ...(gitBranch === undefined
      ? {}
      : { git_branch: expectNullableString(gitBranch, `${path}.git_branch`) }),
  };
}

/**
 * The single pure text projection over normalized canonical events. Memory
 * memory citation checks and session search use this function.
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
    case "session_monitor_note":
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
    default:
      if (typeof payload["text"] === "string") return payload["text"];
      if (typeof payload["content"] === "string") return payload["content"];
      if (typeof payload["summary"] === "string") return payload["summary"];
      return "";
  }
}

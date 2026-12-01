import { ValidationError } from "./errors.js";
import {
  parseSteeringEvidenceArray,
  type SteeringEvidence,
} from "./evidence.js";
import { isRfc3339Timestamp } from "./time.js";
import {
  expectInteger,
  expectNullableString,
  expectRecord,
  expectString,
  isRecord,
} from "./validation.js";

/**
 * A persisted Pi session entry. This is deliberately structural rather than a
 * copy of Pi's union: the canonical log must be able to carry every current and
 * future entry type without the Hub taking a dependency on the Pi SDK.
 */
export interface PiSessionEntry {
  type: string;
  id: string;
  parentId: string | null;
  timestamp: string;
  [key: string]: unknown;
}

/**
 * Content-addressed reference to a payload that was too large to inline.
 * `sha256` is over the exact bytes stored under `key`.
 */
export interface EventBlobDigest {
  key: string;
  sha256: string;
  size: number;
  content_type: string;
}

/**
 * Payload for `entry` and `steer` events. At least one of `entry` and `blob` is
 * present. `text` is the extraction used by memory quote verification, so it is
 * always available without fetching the blob.
 */
export interface EntryEventPayload {
  entry: PiSessionEntry | null;
  blob: EventBlobDigest | null;
  text: string;
  entry_id: string;
  entry_type: string;
  parent_id: string | null;
  timestamp: string;
  evidence: SteeringEvidence[];
}

export interface SessionMetaPayload {
  cwd: string;
  title: string | null;
  git_branch: string | null;
  generation: number;
}

/**
 * A workspace change a session recorded about itself. `project_id` is null for
 * the scratch workspace an unattached start minted; the Hub's project read
 * treats those pre-bind events as part of whatever project the session later
 * joined.
 */
export interface SessionWorkspacePayload {
  cwd: string;
  project_id: string | null;
  git_branch: string | null;
  generation: number;
}

const SHA256_PATTERN = /^[0-9a-f]{64}$/;

export function parsePiSessionEntry(
  value: unknown,
  path = "entry",
): PiSessionEntry {
  const record = expectRecord(value, path);
  const timestamp = expectString(record["timestamp"], `${path}.timestamp`);
  if (!isRfc3339Timestamp(timestamp)) {
    throw new ValidationError(
      `${path}.timestamp`,
      "must be an RFC3339 timestamp",
    );
  }
  return {
    ...record,
    type: expectString(record["type"], `${path}.type`),
    id: expectString(record["id"], `${path}.id`),
    parentId: expectNullableString(record["parentId"], `${path}.parentId`),
    timestamp,
  };
}

export function parseEventBlobDigest(
  value: unknown,
  path = "blob",
): EventBlobDigest {
  const record = expectRecord(value, path);
  const sha256 = expectString(record["sha256"], `${path}.sha256`);
  if (!SHA256_PATTERN.test(sha256)) {
    throw new ValidationError(
      `${path}.sha256`,
      "must be a lowercase hexadecimal SHA-256 digest",
    );
  }
  return {
    key: expectString(record["key"], `${path}.key`),
    sha256,
    size: expectInteger(record["size"], `${path}.size`, { min: 0 }),
    content_type: expectString(
      record["content_type"],
      `${path}.content_type`,
    ),
  };
}

export function parseEntryEventPayload(
  value: unknown,
  path = "payload",
): EntryEventPayload {
  const record = expectRecord(value, path);
  const entryValue = record["entry"];
  const blobValue = record["blob"];
  if ((entryValue === null || entryValue === undefined) ===
    (blobValue === null || blobValue === undefined)) {
    throw new ValidationError(
      path,
      "exactly one of entry or blob is required",
    );
  }

  const entry =
    entryValue === null || entryValue === undefined
      ? null
      : parsePiSessionEntry(entryValue, `${path}.entry`);
  const blob =
    blobValue === null || blobValue === undefined
      ? null
      : parseEventBlobDigest(blobValue, `${path}.blob`);

  const entryId = expectString(record["entry_id"], `${path}.entry_id`);
  const entryType = expectString(
    record["entry_type"],
    `${path}.entry_type`,
  );
  const parentId = expectNullableString(
    record["parent_id"],
    `${path}.parent_id`,
  );
  const timestamp = expectString(record["timestamp"], `${path}.timestamp`);
  if (!isRfc3339Timestamp(timestamp)) {
    throw new ValidationError(
      `${path}.timestamp`,
      "must be an RFC3339 timestamp",
    );
  }

  if (entry !== null) {
    if (
      entry.id !== entryId ||
      entry.type !== entryType ||
      entry.parentId !== parentId ||
      entry.timestamp !== timestamp
    ) {
      throw new ValidationError(
        path,
        "entry identity fields must match the envelope",
      );
    }
  }

  const evidenceValue = record["evidence"];
  const evidence =
    evidenceValue === undefined
      ? []
      : parseSteeringEvidenceArray(evidenceValue, `${path}.evidence`);

  return {
    entry,
    blob,
    text: expectString(record["text"], `${path}.text`, {
      allowEmpty: true,
      trim: false,
    }),
    entry_id: entryId,
    entry_type: entryType,
    parent_id: parentId,
    timestamp,
    evidence,
  };
}

export function parseSessionMetaPayload(
  value: unknown,
  path = "payload",
): SessionMetaPayload {
  const record = expectRecord(value, path);
  const title = record["title"];
  const gitBranch = record["git_branch"];
  return {
    cwd: expectString(record["cwd"], `${path}.cwd`),
    title:
      title === undefined
        ? null
        : expectNullableString(title, `${path}.title`),
    git_branch:
      gitBranch === undefined
        ? null
        : expectNullableString(gitBranch, `${path}.git_branch`),
    generation: expectInteger(record["generation"], `${path}.generation`, {
      min: 1,
    }),
  };
}

export function parseSessionWorkspacePayload(
  value: unknown,
  path = "payload",
): SessionWorkspacePayload {
  const record = expectRecord(value, path);
  const gitBranch = record["git_branch"];
  return {
    cwd: expectString(record["cwd"], `${path}.cwd`),
    project_id: expectNullableString(
      record["project_id"],
      `${path}.project_id`,
    ),
    git_branch:
      gitBranch === undefined
        ? null
        : expectNullableString(gitBranch, `${path}.git_branch`),
    generation: expectInteger(record["generation"], `${path}.generation`, {
      min: 1,
    }),
  };
}

function collectText(value: unknown, output: string[]): void {
  if (typeof value === "string") {
    if (value.length > 0) {
      output.push(value);
    }
    return;
  }
  if (Array.isArray(value)) {
    for (const item of value) {
      collectText(item, output);
    }
    return;
  }
  if (!isRecord(value)) {
    return;
  }

  const text = value["text"];
  if (typeof text === "string" && text.length > 0) {
    output.push(text);
  }
  const thinking = value["thinking"];
  if (typeof thinking === "string" && thinking.length > 0) {
    output.push(thinking);
  }
  // Tool-call arguments and images are intentionally excluded: arguments can
  // contain whole files, and neither is prose a memory unit should quote.
}

function joinText(parts: readonly string[]): string {
  return parts.filter((part) => part.length > 0).join("\n");
}

function extractEntryText(entry: Record<string, unknown>): string {
  const type = entry["type"];

  switch (type) {
    case "message": {
      const message = entry["message"];
      if (!isRecord(message)) {
        return "";
      }
      const parts: string[] = [];
      collectText(message["content"], parts);
      return joinText(parts);
    }
    case "custom_message": {
      const parts: string[] = [];
      collectText(entry["content"], parts);
      return joinText(parts);
    }
    case "compaction":
    case "branch_summary": {
      const summary = entry["summary"];
      return typeof summary === "string" ? summary : "";
    }
    case "session_info": {
      const name = entry["name"];
      return typeof name === "string" ? name : "";
    }
    default:
      return "";
  }
}

function extractPayloadText(payload: Record<string, unknown>): string {
  for (const key of ["text", "content", "summary", "message"]) {
    const value = payload[key];
    if (typeof value === "string" && value.length > 0) {
      return value;
    }
    if (Array.isArray(value)) {
      const parts: string[] = [];
      collectText(value, parts);
      const text = joinText(parts);
      if (text.length > 0) {
        return text;
      }
    }
  }
  return "";
}

/**
 * The single, pure projection from a canonical event to its prose. The Hub and
 * Pi never participate, so Phase 3 can verify `MemoryEvidence.quote` against
 * exactly the same text the recorder observed.
 *
 * `entry`/`steer` events carry the extraction directly when the raw entry was
 * offloaded to a blob; other event kinds fall back to their known text fields.
 */
export function extractEventText(event: {
  kind: string;
  payload: unknown;
}): string {
  if (!isRecord(event.payload)) {
    return "";
  }
  const entry = event.payload["entry"];
  if (isRecord(entry)) {
    return extractEntryText(entry);
  }
  const text = event.payload["text"];
  if (typeof text === "string") {
    return text;
  }
  return extractPayloadText(event.payload);
}

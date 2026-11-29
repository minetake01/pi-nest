import { createHash } from "node:crypto";
import {
  parsePiSessionEntry,
  type CanonicalEvent,
  type EntryEventPayload,
  type HubBlobStore,
  type HubReader,
  type SessionMetaPayload,
} from "@pi-nest/shared";
import {
  CURRENT_SESSION_VERSION,
  type FileEntry,
  type SessionEntry,
  type SessionHeader,
} from "@earendil-works/pi-coding-agent";

export interface RestoredSession {
  header: SessionHeader;
  entries: FileEntry[];
  meta: SessionMetaPayload | null;
  events: CanonicalEvent[];
}

async function readAllEvents(
  reader: HubReader,
  sessionId: string,
): Promise<CanonicalEvent[]> {
  const events: CanonicalEvent[] = [];
  let after: string | undefined;
  for (;;) {
    const page = await reader.readEvents({
      session_id: sessionId,
      ...(after === undefined ? {} : { after_event_id: after }),
      limit: 5000,
    });
    events.push(...page);
    if (page.length < 5000) {
      return events;
    }
    after = page[page.length - 1]!.event_id;
  }
}

async function resolveEntry(
  payload: EntryEventPayload,
  blobs: HubBlobStore,
): Promise<SessionEntry> {
  if (payload.entry !== null) {
    return payload.entry as unknown as SessionEntry;
  }
  if (payload.blob === null) {
    throw new Error(`Entry ${payload.entry_id} has neither an entry nor a blob`);
  }
  const bytes = await blobs.getBlob(payload.blob.key);
  const digest = createHash("sha256").update(bytes).digest("hex");
  if (digest !== payload.blob.sha256) {
    throw new Error(
      `Blob ${payload.blob.key} digest mismatch: expected ${payload.blob.sha256}, got ${digest}`,
    );
  }
  const parsed = parsePiSessionEntry(
    JSON.parse(Buffer.from(bytes).toString("utf8")) as unknown,
  ) as unknown as SessionEntry;
  if (parsed.id !== payload.entry_id) {
    throw new Error(
      `Blob ${payload.blob.key} contains entry ${parsed.id}, expected ${payload.entry_id}`,
    );
  }
  return parsed;
}

/**
 * Restores assume the log is a single append-only branch. A missing parent
 * silently truncates Pi's context on load, so a structural defect is fatal
 * instead of being repaired by guesswork.
 */
function validateEntries(
  entries: readonly SessionEntry[],
  sessionId: string,
): void {
  const seen = new Set<string>();
  for (const entry of entries) {
    if (seen.has(entry.id)) {
      throw new Error(
        `Session ${sessionId} contains duplicate entry id ${entry.id}`,
      );
    }
    if (entry.parentId !== null && !seen.has(entry.parentId)) {
      throw new Error(
        `Session ${sessionId} entry ${entry.id} references parent ${entry.parentId} before it exists`,
      );
    }
    if (entry.type === "compaction") {
      const kept = entry.firstKeptEntryId;
      // Self-retaining compaction points at itself; everything else must be an
      // entry that precedes the compaction.
      if (
        typeof kept !== "string" ||
        (kept !== entry.id && !seen.has(kept))
      ) {
        throw new Error(
          `Session ${sessionId} compaction ${entry.id} references firstKeptEntryId ${String(kept)} before it exists`,
        );
      }
    }
    seen.add(entry.id);
  }
}

/**
 * Rebuilds the exact `FileEntry[]` that Pi's in-memory SessionManager expects.
 * Raw entries are the restore source; no message-level re-synthesis happens.
 */
export async function restoreSession(
  reader: HubReader,
  blobs: HubBlobStore,
  sessionId: string,
  cwd: string,
): Promise<RestoredSession> {
  const events = await readAllEvents(reader, sessionId);
  const entries: ScriptEntry[] = [];
  let meta: SessionMetaPayload | null = null;

  for (const event of events) {
    if (event.kind === "session_meta") {
      meta = event.payload as SessionMetaPayload;
      continue;
    }
    if (event.kind !== "entry" && event.kind !== "steer") {
      continue;
    }
    const payload = event.payload as EntryEventPayload;
    entries.push({
      event,
      entry: await resolveEntry(payload, blobs),
    });
  }

  validateEntries(
    entries.map((item) => item.entry),
    sessionId,
  );

  const firstTimestamp = events[0]?.ts ?? new Date().toISOString();
  const header: SessionHeader = {
    type: "session",
    version: CURRENT_SESSION_VERSION,
    id: sessionId,
    timestamp: firstTimestamp,
    cwd,
  };

  return {
    header,
    entries: [header, ...entries.map((item) => item.entry)],
    meta,
    events,
  };
}

interface ScriptEntry {
  event: CanonicalEvent;
  entry: SessionEntry;
}

type Notify = (update: unknown) => Promise<void>;

function textBlocks(value: unknown): Array<Record<string, unknown>> {
  if (typeof value === "string") {
    return value.length === 0 ? [] : [{ type: "text", text: value }];
  }
  if (!Array.isArray(value)) {
    return [];
  }
  const blocks: Array<Record<string, unknown>> = [];
  for (const item of value) {
    if (typeof item !== "object" || item === null) {
      continue;
    }
    const block = item as Record<string, unknown>;
    if (block["type"] === "text" && typeof block["text"] === "string") {
      blocks.push({ type: "text", text: block["text"] });
    } else if (
      block["type"] === "image" &&
      typeof block["data"] === "string" &&
      typeof block["mimeType"] === "string"
    ) {
      blocks.push({
        type: "image",
        data: block["data"],
        mimeType: block["mimeType"],
      });
    }
  }
  return blocks;
}

function toolKind(name: string): string {
  switch (name) {
    case "read":
    case "ls":
      return "read";
    case "grep":
    case "find":
      return "search";
    case "write":
    case "edit":
      return "edit";
    case "bash":
    case "powershell":
      return "execute";
    default:
      return "other";
  }
}

/**
 * ACP replay for `session/load`. The same entry source that restores Pi feeds
 * the client-visible transcript, so the two cannot drift.
 */
export async function replayEntries(
  entries: readonly FileEntry[],
  notify: Notify,
): Promise<void> {
  for (const item of entries) {
    if (item.type === "session") {
      continue;
    }
    const entry = item;
    if (entry.type === "message") {
      const message = entry.message;
      if (message.role === "user") {
        for (const block of textBlocks(message.content)) {
          await notify({
            sessionUpdate: "user_message_chunk",
            messageId: entry.id,
            content: block,
          });
        }
        continue;
      }
      if (message.role === "assistant") {
        for (const block of message.content) {
          if (block.type === "thinking") {
            if (block.redacted === true || block.thinking.length === 0) {
              continue;
            }
            await notify({
              sessionUpdate: "agent_thought_chunk",
              messageId: entry.id,
              content: { type: "text", text: block.thinking },
            });
          } else if (block.type === "text") {
            await notify({
              sessionUpdate: "agent_message_chunk",
              messageId: entry.id,
              content: { type: "text", text: block.text },
            });
          } else if (block.type === "toolCall") {
            await notify({
              sessionUpdate: "tool_call",
              toolCallId: block.id,
              title: block.name,
              name: block.name,
              kind: toolKind(block.name),
              status: "completed",
              rawInput: block.arguments,
            });
          }
        }
        continue;
      }
      if (message.role === "toolResult") {
        const content = textBlocks(message.content);
        await notify({
          sessionUpdate: "tool_call_update",
          toolCallId: message.toolCallId,
          status: message.isError ? "failed" : "completed",
          content: content.map((block) => ({
            type: "content",
            content: block,
          })),
          rawOutput: message.content,
        });
        continue;
      }
    }

    if (entry.type === "custom_message") {
      for (const block of textBlocks(entry.content)) {
        await notify({
          sessionUpdate: "user_message_chunk",
          messageId: entry.id,
          content: block,
        });
      }
      continue;
    }

    if (entry.type === "compaction" || entry.type === "branch_summary") {
      if (entry.summary.length > 0) {
        await notify({
          sessionUpdate: "agent_message_chunk",
          messageId: entry.id,
          content: { type: "text", text: entry.summary },
          // A summary is not an assistant utterance; clients that care can
          // render it differently while clients that do not still get text.
          _meta: { "pi-nest/entry_type": entry.type },
        });
      }
    }
  }
}

export { readAllEvents, resolveEntry, type Notify };

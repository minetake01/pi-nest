import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  type CanonicalEvent,
  type EventBlobDigest,
  type HubBlobStore,
  type HubReader,
  type PiSessionEntry,
} from "@pi-nest/shared";
import { replayEntries, restoreSession } from "../src/restore.js";

const assistant: PiSessionEntry = {
  type: "message",
  id: "entry-2",
  parentId: "entry-1",
  timestamp: "2026-01-01T00:00:02.000Z",
  message: {
    role: "assistant",
    content: [
      { type: "text", text: "checking" },
      {
        type: "toolCall",
        id: "call-1",
        name: "read",
        arguments: { path: "a.ts" },
      },
    ],
    api: "openai-completions",
    provider: "openai",
    model: "test",
    usage: {
      input: 1,
      output: 1,
      cacheRead: 0,
      cacheWrite: 0,
      totalTokens: 2,
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
    },
    stopReason: "toolUse",
    timestamp: 1,
  },
};

const toolResult: PiSessionEntry = {
  type: "message",
  id: "entry-3",
  parentId: "entry-2",
  timestamp: "2026-01-01T00:00:03.000Z",
  message: {
    role: "toolResult",
    toolCallId: "call-1",
    toolName: "read",
    content: [{ type: "text", text: "file contents" }],
    isError: false,
    timestamp: 2,
  },
};

function entryEvent(entry: PiSessionEntry): CanonicalEvent {
  return createCanonicalEvent({
    session_id: "session-1",
    actor: "agent",
    kind: "entry",
    payload: {
      entry,
      blob: null,
      text: "",
      entry_id: entry.id,
      entry_type: entry.type,
      parent_id: entry.parentId,
      timestamp: entry.timestamp,
      evidence: [],
    },
    meta: {
      node_id: "node-1",
      host_os: "linux",
      project_id: "p1",
      git_head: null,
      generation: 1,
    },
    ts: entry.timestamp,
  });
}

class Reader implements HubReader {
  constructor(private readonly events: CanonicalEvent[]) {}
  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    return this.events.find((event) => event.event_id === eventId) ?? null;
  }
  async readEvents(query: { after_event_id?: string }): Promise<CanonicalEvent[]> {
    if (query.after_event_id !== undefined) {
      return [];
    }
    return this.events;
  }
  async searchEvents(): Promise<CanonicalEvent[]> {
    return this.events;
  }
  async listSessions() {
    return [];
  }
}

const blobs: HubBlobStore = {
  async putBlob(): Promise<EventBlobDigest> {
    throw new Error("not used");
  },
  async getBlob(): Promise<Uint8Array> {
    throw new Error("not used");
  },
};

describe("restore and replay", () => {
  it("rebuilds the FileEntry list from raw entry events", async () => {
    const events = [
      createCanonicalEvent({
        session_id: "session-1",
        actor: "system",
        kind: "session_meta",
        payload: {
          cwd: "/old",
          title: "demo",
          git_branch: "main",
          generation: 1,
        },
        meta: {
          node_id: "node-1",
          host_os: "linux",
          project_id: "p1",
          git_head: null,
          generation: 1,
        },
        ts: "2026-01-01T00:00:00.000Z",
      }),
      entryEvent(assistant),
      entryEvent(toolResult),
    ];
    const restored = await restoreSession(
      new Reader(events),
      blobs,
      "session-1",
      "/new",
    );

    expect(restored.header).toMatchObject({
      type: "session",
      id: "session-1",
      cwd: "/new",
    });
    expect(restored.entries.map((entry) => entry.type)).toEqual([
      "session",
      "message",
      "message",
    ]);
    expect(restored.meta).toMatchObject({ cwd: "/old", title: "demo" });
  });

  it("replays assistant text and tool calls as ACP updates", async () => {
    const restored = await restoreSession(
      new Reader([entryEvent(assistant), entryEvent(toolResult)]),
      blobs,
      "session-1",
      "/work",
    );
    const updates: Array<Record<string, unknown>> = [];
    await replayEntries(restored.entries, async (update) => {
      updates.push(update as Record<string, unknown>);
    });

    expect(updates[0]).toMatchObject({
      sessionUpdate: "agent_message_chunk",
      content: { type: "text", text: "checking" },
    });
    expect(updates[1]).toMatchObject({
      sessionUpdate: "tool_call",
      toolCallId: "call-1",
      status: "completed",
    });
    expect(updates[2]).toMatchObject({
      sessionUpdate: "tool_call_update",
      toolCallId: "call-1",
      status: "completed",
    });
  });

  it("fetches and verifies offloaded entries", async () => {
    const payload = Buffer.from(JSON.stringify(assistant), "utf8");
    const digest = createHash("sha256").update(payload).digest("hex");
    const event = createCanonicalEvent({
      session_id: "session-1",
      actor: "agent",
      kind: "entry",
      payload: {
        entry: null,
        blob: {
          key: "events/session-1/entry.json",
          sha256: digest,
          size: payload.byteLength,
          content_type: "application/json",
        },
        text: "checking",
        entry_id: assistant.id,
        entry_type: assistant.type,
        parent_id: assistant.parentId,
        timestamp: assistant.timestamp,
        evidence: [],
      },
      meta: {
        node_id: "node-1",
        host_os: "linux",
        project_id: null,
        git_head: null,
        generation: 1,
      },
      ts: assistant.timestamp,
    });
    const blobStore: HubBlobStore = {
      async putBlob(): Promise<EventBlobDigest> {
        throw new Error("not used");
      },
      async getBlob(): Promise<Uint8Array> {
        return payload;
      },
    };

    const restored = await restoreSession(
      new Reader([event]),
      blobStore,
      "session-1",
      "/work",
    );
    expect(restored.entries[1]).toMatchObject({ id: assistant.id });
  });
});

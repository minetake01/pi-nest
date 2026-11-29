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

const user: PiSessionEntry = {
  type: "message",
  id: "entry-1",
  parentId: null,
  timestamp: "2026-01-01T00:00:01.000Z",
  message: {
    role: "user",
    content: [{ type: "text", text: "hello" }],
    timestamp: 1,
  },
};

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
    timestamp: 2,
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
    timestamp: 3,
  },
};

function compactionEntry(
  id: string,
  parentId: string | null,
  firstKeptEntryId: string,
  summary = "compacted",
): PiSessionEntry {
  return {
    type: "compaction",
    id,
    parentId,
    timestamp: "2026-01-01T00:00:04.000Z",
    summary,
    firstKeptEntryId,
    tokensBefore: 100,
  };
}

function branchSummaryEntry(
  id: string,
  parentId: string | null,
  fromId: string,
  summary = "branch",
): PiSessionEntry {
  return {
    type: "branch_summary",
    id,
    parentId,
    timestamp: "2026-01-01T00:00:05.000Z",
    fromId,
    summary,
  };
}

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
      entryEvent(user),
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
      "message",
    ]);
    expect(restored.meta).toMatchObject({ cwd: "/old", title: "demo" });
  });

  it("restores compaction and branch summaries in append order", async () => {
    const compaction = compactionEntry("entry-4", "entry-3", "entry-1");
    const summary = branchSummaryEntry("entry-5", "entry-4", "entry-2");
    const after = {
      ...user,
      id: "entry-6",
      parentId: "entry-5",
      message: {
        role: "user",
        content: [{ type: "text", text: "after" }],
        timestamp: 6,
      },
    } satisfies PiSessionEntry;
    const restored = await restoreSession(
      new Reader([
        entryEvent(user),
        entryEvent(assistant),
        entryEvent(toolResult),
        entryEvent(compaction),
        entryEvent(summary),
        entryEvent(after),
      ]),
      blobs,
      "session-1",
      "/work",
    );

    expect(restored.entries.map((entry) => entry.type)).toEqual([
      "session",
      "message",
      "message",
      "message",
      "compaction",
      "branch_summary",
      "message",
    ]);
    expect(restored.entries[4]).toMatchObject({
      firstKeptEntryId: "entry-1",
      summary: "compacted",
    });
  });

  it("accepts a self-retaining compaction", async () => {
    const compaction = compactionEntry("entry-4", "entry-1", "entry-4");
    const restored = await restoreSession(
      new Reader([entryEvent(user), entryEvent(compaction)]),
      blobs,
      "session-1",
      "/work",
    );
    expect(restored.entries.map((entry) => entry.type)).toEqual([
      "session",
      "message",
      "compaction",
    ]);
  });

  it("replays assistant text and tool calls as ACP updates", async () => {
    const restored = await restoreSession(
      new Reader([
        entryEvent(user),
        entryEvent(assistant),
        entryEvent(toolResult),
      ]),
      blobs,
      "session-1",
      "/work",
    );
    const updates: Array<Record<string, unknown>> = [];
    await replayEntries(restored.entries, async (update) => {
      updates.push(update as Record<string, unknown>);
    });

    expect(updates[0]).toMatchObject({
      sessionUpdate: "user_message_chunk",
      content: { type: "text", text: "hello" },
    });
    expect(updates[1]).toMatchObject({
      sessionUpdate: "agent_message_chunk",
      content: { type: "text", text: "checking" },
    });
    expect(updates[2]).toMatchObject({
      sessionUpdate: "tool_call",
      toolCallId: "call-1",
      status: "completed",
    });
    expect(updates[3]).toMatchObject({
      sessionUpdate: "tool_call_update",
      toolCallId: "call-1",
      status: "completed",
    });
  });

  it("tags replayed summaries with their entry type", async () => {
    const restored = await restoreSession(
      new Reader([
        entryEvent(user),
        entryEvent(compactionEntry("entry-2", "entry-1", "entry-1")),
        entryEvent(branchSummaryEntry("entry-3", "entry-2", "entry-1")),
      ]),
      blobs,
      "session-1",
      "/work",
    );
    const updates: Array<Record<string, unknown>> = [];
    await replayEntries(restored.entries, async (update) => {
      updates.push(update as Record<string, unknown>);
    });

    expect(updates[1]).toMatchObject({
      content: { type: "text", text: "compacted" },
      _meta: { "pi-nest/entry_type": "compaction" },
    });
    expect(updates[2]).toMatchObject({
      content: { type: "text", text: "branch" },
      _meta: { "pi-nest/entry_type": "branch_summary" },
    });
  });

  it("rejects a duplicate entry id", async () => {
    await expect(
      restoreSession(
        new Reader([entryEvent(user), entryEvent(user)]),
        blobs,
        "session-1",
        "/work",
      ),
    ).rejects.toThrow(/duplicate entry id entry-1/);
  });

  it("rejects an entry whose parent is missing", async () => {
    await expect(
      restoreSession(
        new Reader([entryEvent(assistant)]),
        blobs,
        "session-1",
        "/work",
      ),
    ).rejects.toThrow(/references parent entry-1 before it exists/);
  });

  it("rejects a compaction whose kept entry is missing", async () => {
    const compaction = compactionEntry("entry-2", "entry-1", "entry-9");
    await expect(
      restoreSession(
        new Reader([entryEvent(user), entryEvent(compaction)]),
        blobs,
        "session-1",
        "/work",
      ),
    ).rejects.toThrow(
      /references firstKeptEntryId entry-9 before it exists/,
    );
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
      new Reader([entryEvent(user), event]),
      blobStore,
      "session-1",
      "/work",
    );
    expect(restored.entries[2]).toMatchObject({ id: assistant.id });
  });
});

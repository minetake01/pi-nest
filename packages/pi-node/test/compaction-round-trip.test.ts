import { describe, expect, it } from "vitest";
import {
  SessionManager,
  type SessionEntry,
} from "@earendil-works/pi-coding-agent";
import type {
  CanonicalEvent,
  EventBlobDigest,
  HubBlobStore,
  HubEventWriter,
} from "@pi-nest/shared";
import { EventRecorder } from "../src/recorder.js";
import { SessionBinding } from "../src/binding.js";
import { restoreSession } from "../src/restore.js";

class MemoryWriter implements HubEventWriter {
  readonly events: CanonicalEvent[] = [];

  async appendEvent(event: CanonicalEvent): Promise<void> {
    this.events.push(event);
  }
}

class MemoryBlobs implements HubBlobStore {
  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    return {
      key,
      sha256: "0".repeat(64),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(): Promise<Uint8Array> {
    throw new Error("no blob expected");
  }
}

class Reader {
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

function userMessage(text: string, timestamp: number) {
  return {
    role: "user" as const,
    content: [{ type: "text" as const, text }],
    timestamp,
  };
}

function assistantMessage(text: string, timestamp: number) {
  return {
    role: "assistant" as const,
    content: [{ type: "text" as const, text }],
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
    stopReason: "stop" as const,
    timestamp,
  };
}

function recorder(writer: HubEventWriter, manager: SessionManager): EventRecorder {
  return new EventRecorder({
    writer,
    blobs: new MemoryBlobs(),
    sessionId: "session-1",
    nodeId: "node-1",
    hostOs: "linux",
    binding: new SessionBinding({
      cwd: "/work",
      projectId: "p1",
      git: { head: null, branch: null, remote: null },
    }),
    generation: 1,
    blobThresholdBytes: 1024,
    maxAttempts: 2,
    baseDelayMs: 1,
    lookupEntry: (id) => manager.getEntry(id),
  });
}

describe("compaction round trip", () => {
  it("restores a compacted branch with the same entries and summary", async () => {
    const manager = SessionManager.inMemory("/work", { id: "session-1" });
    const userId = manager.appendMessage(userMessage("hello", 1));
    manager.appendMessage(assistantMessage("checking", 2));
    const compactionId = manager.appendCompaction(
      "compacted history",
      userId,
      100,
    );
    manager.appendMessage(userMessage("after", 4));

    const branch = manager.getBranch();
    expect(branch.map((entry) => entry.type)).toEqual([
      "message",
      "message",
      "compaction",
      "message",
    ]);
    expect(branch.map((entry) => entry.id)).toEqual([
      userId,
      expect.any(String),
      compactionId,
      expect.any(String),
    ]);

    const writer = new MemoryWriter();
    const events = recorder(writer, manager);
    events.recordBranch(branch);
    await events.flush();

    expect(writer.events).toHaveLength(branch.length);
    const restored = await restoreSession(
      new Reader(writer.events),
      new MemoryBlobs(),
      "session-1",
      "/new",
    );
    expect(restored.entries.map((entry) => entry.type)).toEqual([
      "session",
      "message",
      "message",
      "compaction",
      "message",
    ]);

    const rehydrated = SessionManager.inMemory(
      "/new",
      { id: "session-1" },
      restored.entries,
    );
    expect(rehydrated.getBranch().map((entry) => entry.id)).toEqual(
      branch.map((entry) => entry.id),
    );
    const context = rehydrated.buildSessionContext();
    expect(
      context.messages.find((message) => message.role === "compactionSummary"),
    ).toMatchObject({ summary: "compacted history" });
    expect(
      context.messages.some(
        (message) =>
          message.role === "user" &&
          JSON.stringify(message.content).includes("after"),
      ),
    ).toBe(true);
  });

  it("backfills the whole chain when only the newest entry is observed", async () => {
    const manager = SessionManager.inMemory("/work", { id: "session-1" });
    const userId = manager.appendMessage(userMessage("hello", 1));
    manager.appendMessage(assistantMessage("checking", 2));
    manager.appendCompaction("compacted history", userId, 100);
    const afterId = manager.appendMessage(userMessage("after", 4));

    const writer = new MemoryWriter();
    const events = recorder(writer, manager);
    events.recordEntry(manager.getEntry(afterId) as SessionEntry);
    await events.flush();

    expect(
      writer.events.map(
        (event) =>
          (event.payload as { entry_type: string }).entry_type,
      ),
    ).toEqual(["message", "message", "compaction", "message"]);
    expect(writer.events[2]?.payload).toMatchObject({
      entry_type: "compaction",
      text: "compacted history",
    });
  });
});

import { describe, expect, it } from "vitest";
import {
  HubClientError,
  type CanonicalEvent,
  type EventBlobDigest,
  type HubBlobStore,
  type HubEventWriter,
} from "@pi-nest/shared";
import type { SessionEntry } from "@earendil-works/pi-coding-agent";
import {
  EventRecorder,
  type EventRecorderOptions,
} from "../src/recorder.js";
import { SessionBinding } from "../src/binding.js";

class MemoryWriter implements HubEventWriter {
  readonly events: CanonicalEvent[] = [];
  fail: HubClientError | null = null;

  async appendEvent(event: CanonicalEvent): Promise<void> {
    if (this.fail !== null) {
      throw this.fail;
    }
    this.events.push(event);
  }
}

class MemoryBlobs implements HubBlobStore {
  readonly objects = new Map<string, Uint8Array>();

  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    this.objects.set(key, data);
    return {
      key,
      sha256: "0".repeat(64),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(key: string): Promise<Uint8Array> {
    const data = this.objects.get(key);
    if (data === undefined) {
      throw new Error("missing blob");
    }
    return data;
  }
}

function recorder(
  writer: HubEventWriter,
  blobs: HubBlobStore,
  threshold = 1024,
  overrides: Partial<EventRecorderOptions> = {},
): EventRecorder {
  return new EventRecorder({
    writer,
    blobs,
    sessionId: "session-1",
    nodeId: "node-1",
    hostOs: "linux",
    binding: new SessionBinding({
      cwd: "/work",
      projectId: "p1",
      git: { head: null, branch: null, remote: null },
    }),
    generation: 1,
    blobThresholdBytes: threshold,
    maxAttempts: 2,
    baseDelayMs: 1,
    ...overrides,
  });
}

function userEntry(text: string): SessionEntry {
  return {
    type: "message",
    id: "entry-1",
    parentId: null,
    timestamp: "2026-01-01T00:00:01.000Z",
    message: {
      role: "user",
      content: [{ type: "text", text }],
      timestamp: 1,
    },
  } as unknown as SessionEntry;
}

function messageEntry(
  id: string,
  parentId: string | null,
  text: string,
): SessionEntry {
  return {
    type: "message",
    id,
    parentId,
    timestamp: "2026-01-01T00:00:01.000Z",
    message: {
      role: "user",
      content: [{ type: "text", text }],
      timestamp: 1,
    },
  } as unknown as SessionEntry;
}

function compaction(
  id: string,
  parentId: string,
  firstKeptEntryId: string,
): SessionEntry {
  return {
    type: "compaction",
    id,
    parentId,
    timestamp: "2026-01-01T00:00:02.000Z",
    summary: "summary",
    firstKeptEntryId,
    tokensBefore: 10,
  } as unknown as SessionEntry;
}

describe("EventRecorder", () => {
  it("records raw entries with their persisted identity", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs());
    events.recordEntry(userEntry("hello"));
    await events.flush();

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]).toMatchObject({
      session_id: "session-1",
      actor: "user",
      kind: "entry",
      payload: {
        entry_id: "entry-1",
        entry_type: "message",
        text: "hello",
        evidence: [],
      },
    });
  });

  it("merges a delivered steer into one entry event with provenance", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs());
    events.noteSteer(
      "proxy",
      [{ event_id: "e0", quote: "policy" }],
      "follow the policy",
    );
    events.recordEntry(userEntry("follow the policy"));
    await events.flush();

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]).toMatchObject({
      actor: "proxy",
      kind: "steer",
      payload: {
        evidence: [{ event_id: "e0", quote: "policy" }],
      },
    });
  });

  it("records the same persisted entry id only once", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs());
    events.recordEntry(userEntry("hello"));
    events.recordEntry(userEntry("hello"));
    await events.flush();

    expect(writer.events).toHaveLength(1);
  });

  it("offloads a large raw entry and keeps the text extraction inline", async () => {
    const writer = new MemoryWriter();
    const blobs = new MemoryBlobs();
    const events = recorder(writer, blobs, 32);
    events.recordEntry(userEntry("x".repeat(200)));
    await events.flush();

    expect(blobs.objects.size).toBe(1);
    expect(writer.events[0]?.payload).toMatchObject({
      entry: null,
      blob: { content_type: "application/json" },
      text: "x".repeat(200),
    });
  });

  it("stops the turn on a permanent append failure", async () => {
    const writer = new MemoryWriter();
    writer.fail = new HubClientError("bad event", {
      status: 400,
      retryable: false,
    });
    const events = recorder(writer, new MemoryBlobs());
    events.recordEntry(userEntry("hello"));
    await expect(events.flush()).rejects.toBeInstanceOf(HubClientError);
  });

  it("appends proxy decisions after entries already accepted", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs());
    events.recordEntry(userEntry("finished"));
    const decision = await events.appendProxyDecision({
      mode: "active",
      stage: 2,
      decision: "steer",
      hook: "turn_end",
      content: "Follow the policy.",
      evidence: [{ event_id: "event-1", quote: "policy" }],
      unit_ids: ["unit-1"],
    });
    await events.flush();

    expect(writer.events.map((event) => event.kind)).toEqual([
      "entry",
      "proxy_decision",
    ]);
    expect(decision.kind).toBe("proxy_decision");
    expect(decision.actor).toBe("proxy");
    expect(writer.events[1]?.event_id).toBe(decision.event_id);
  });

  it("returns a needs_human event from the same tail", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs());
    const event = await events.appendNeedsHuman({
      mode: "active",
      stage: 2,
      hook: "turn_end",
      summary: "Choose a database.",
      options: ["sqlite", "postgres"],
      evidence: [],
      unit_ids: [],
    });
    await events.flush();

    expect(event.kind).toBe("needs_human");
    expect(event.payload).toMatchObject({
      summary: "Choose a database.",
    });
  });

  it("rejects a proxy append when the outbox is already fatal", async () => {
    const writer = new MemoryWriter();
    writer.fail = new HubClientError("bad event", {
      status: 400,
      retryable: false,
    });
    const events = recorder(writer, new MemoryBlobs());
    events.recordEntry(userEntry("hello"));
    await expect(events.flush()).rejects.toBeInstanceOf(HubClientError);
    await expect(
      events.appendNeedsHuman({
        mode: "active",
        stage: 2,
        hook: "turn_end",
        summary: "Choose.",
        evidence: [],
        unit_ids: [],
      }),
    ).rejects.toBeInstanceOf(HubClientError);
  });

  it("backfills entries Pi does not announce before their child", async () => {
    const writer = new MemoryWriter();
    const root = messageEntry("entry-1", null, "hello");
    const compacted = compaction("entry-2", "entry-1", "entry-1");
    const after = messageEntry("entry-3", "entry-2", "after");
    const byId = new Map(
      [root, compacted, after].map((entry) => [entry.id, entry]),
    );
    const events = recorder(writer, new MemoryBlobs(), 1024, {
      lookupEntry: (id) => byId.get(id),
    });

    events.recordEntry(after);
    await events.flush();

    expect(
      writer.events.map(
        (event) =>
          (event.payload as { entry_id: string; entry_type: string })
            .entry_id,
      ),
    ).toEqual(["entry-1", "entry-2", "entry-3"]);
    expect(writer.events[1]?.payload).toMatchObject({
      entry_type: "compaction",
      text: "summary",
    });
  });

  it("does not re-append entries seeded from a restored session", async () => {
    const writer = new MemoryWriter();
    const root = messageEntry("entry-1", null, "hello");
    const compacted = compaction("entry-2", "entry-1", "entry-1");
    const after = messageEntry("entry-3", "entry-2", "after");
    const byId = new Map(
      [root, compacted, after].map((entry) => [entry.id, entry]),
    );
    const events = recorder(writer, new MemoryBlobs(), 1024, {
      lookupEntry: (id) => byId.get(id),
      knownEntryIds: ["entry-1", "entry-2"],
    });

    events.recordEntry(after);
    await events.flush();

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]?.payload).toMatchObject({
      entry_id: "entry-3",
    });
  });

  it("fails fast when a parent entry is missing", async () => {
    const writer = new MemoryWriter();
    const events = recorder(writer, new MemoryBlobs(), 1024, {
      lookupEntry: () => undefined,
    });

    events.recordEntry(messageEntry("entry-2", "missing", "after"));
    await expect(events.flush()).rejects.toThrow(
      /entry-2 references missing parent missing/,
    );
    expect(writer.events).toHaveLength(0);
  });

  it("records a trailing entry with recordBranch", async () => {
    const writer = new MemoryWriter();
    const root = messageEntry("entry-1", null, "hello");
    const compacted = compaction("entry-2", "entry-1", "entry-1");
    const byId = new Map([root, compacted].map((entry) => [entry.id, entry]));
    const events = recorder(writer, new MemoryBlobs(), 1024, {
      lookupEntry: (id) => byId.get(id),
    });

    events.recordBranch([root, compacted]);
    await events.flush();

    expect(writer.events.map((event) => event.kind)).toEqual([
      "entry",
      "entry",
    ]);
    expect(writer.events[1]?.payload).toMatchObject({
      entry_type: "compaction",
    });
  });
});

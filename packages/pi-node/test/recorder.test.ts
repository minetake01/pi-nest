import { describe, expect, it } from "vitest";
import {
  HubClientError,
  type CanonicalEvent,
  type EventBlobDigest,
  type HubBlobStore,
  type HubEventWriter,
} from "@pi-nest/shared";
import type { SessionEntry } from "@earendil-works/pi-coding-agent";
import { EventRecorder } from "../src/recorder.js";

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
): EventRecorder {
  return new EventRecorder({
    writer,
    blobs,
    sessionId: "session-1",
    nodeId: "node-1",
    hostOs: "linux",
    projectId: "p1",
    generation: 1,
    gitHead: null,
    gitBranch: null,
    blobThresholdBytes: threshold,
    maxAttempts: 2,
    baseDelayMs: 1,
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
});

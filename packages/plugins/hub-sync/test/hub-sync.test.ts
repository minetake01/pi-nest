import { describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  type CanonicalEvent,
  type HubReader,
} from "@pi-nest/shared";
import {
  SteeringEvidenceError,
  createHubSyncExtension,
  summarizeEvent,
  verifySteeringEvidence,
} from "../src/index.js";

function entryEvent(): CanonicalEvent {
  return createCanonicalEvent({
    session_id: "session-1",
    actor: "agent",
    kind: "entry",
    payload: {
      entry: {
        type: "message",
        id: "entry-1",
        parentId: null,
        timestamp: "2026-01-01T00:00:01.000Z",
        message: {
          role: "assistant",
          content: [{ type: "text", text: "the answer is 42" }],
          timestamp: 1,
        },
      },
      blob: null,
      text: "",
      entry_id: "entry-1",
      entry_type: "message",
      parent_id: null,
      timestamp: "2026-01-01T00:00:01.000Z",
      evidence: [],
    },
    meta: {
      node_id: "node-1",
      host_os: "linux",
      project_id: null,
      git_head: null,
      generation: 1,
    },
    ts: "2026-01-01T00:00:01.000Z",
  });
}

function fakeReader(event: CanonicalEvent): HubReader {
  return {
    async getEvent(eventId) {
      return eventId === event.event_id ? event : null;
    },
    async readEvents() {
      return [event];
    },
    async searchEvents() {
      return [event];
    },
    async listSessions() {
      return [];
    },
  };
}

describe("hub-sync evidence", () => {
  it("accepts an existing event when the quote is in its text", async () => {
    const event = entryEvent();
    await expect(
      verifySteeringEvidence(fakeReader(event), [
        { event_id: event.event_id, quote: "answer is 42" },
      ]),
    ).resolves.toBeUndefined();
  });

  it("rejects missing events and absent quotes", async () => {
    const event = entryEvent();
    await expect(
      verifySteeringEvidence(fakeReader(event), [
        { event_id: "missing", quote: "answer" },
      ]),
    ).rejects.toBeInstanceOf(SteeringEvidenceError);
    await expect(
      verifySteeringEvidence(fakeReader(event), [
        { event_id: event.event_id, quote: "not there" },
      ]),
    ).rejects.toBeInstanceOf(SteeringEvidenceError);
  });

  it("summarizes events without shipping offloaded blobs to the model", () => {
    const summary = summarizeEvent(entryEvent());
    expect(summary).toMatchObject({
      event_id: expect.any(String),
      entry_id: "entry-1",
      text: "the answer is 42",
    });
  });
});

describe("hub-sync tools", () => {
  it("registers the three cross-session tools", async () => {
    const tools: string[] = [];
    const factory = createHubSyncExtension({
      reader: fakeReader(entryEvent()),
    });
    await factory({
      registerTool(tool: { name: string }) {
        tools.push(tool.name);
      },
    } as never);

    expect(tools).toEqual(["session_list", "session_search", "session_read"]);
  });
});

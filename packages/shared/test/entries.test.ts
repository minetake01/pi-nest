import { describe, expect, it } from "vitest";
import {
  ValidationError,
  extractEventText,
  parseCanonicalEvent,
  type CanonicalEvent,
  type EntryEventPayload,
  type PiSessionEntry,
} from "../src/index.js";

const entry: PiSessionEntry = {
  type: "message",
  id: "entry-1",
  parentId: null,
  timestamp: "2026-01-02T03:04:05.000Z",
  message: {
    role: "assistant",
    content: [
      { type: "thinking", thinking: "check the repository" },
      { type: "text", text: "The answer is 42." },
      { type: "toolCall", id: "call-1", name: "bash", arguments: { command: "ls" } },
    ],
    timestamp: 1,
  },
};

function makeEntryEvent(payload: EntryEventPayload): CanonicalEvent {
  return {
    event_id: "0198f5a1-1111-7000-8000-000000000001",
    session_id: "session-1",
    parent_session_id: null,
    ts: entry.timestamp,
    actor: "agent",
    kind: "entry",
    payload,
    meta: {
      node_id: "node-1",
      host_os: "linux",
      project_id: null,
      git_head: null,
      generation: 1,
    },
  };
}

const inlinePayload: EntryEventPayload = {
  entry,
  blob: null,
  text: "",
  entry_id: entry.id,
  entry_type: entry.type,
  parent_id: entry.parentId,
  timestamp: entry.timestamp,
  evidence: [],
};

describe("entry events", () => {
  it("validates identity fields against the raw entry", () => {
    expect(() =>
      parseCanonicalEvent(makeEntryEvent(inlinePayload)),
    ).not.toThrow();

    expect(() =>
      parseCanonicalEvent(
        makeEntryEvent({ ...inlinePayload, entry_id: "other" }),
      ),
    ).toThrow(ValidationError);
  });

  it("requires exactly one of entry and blob", () => {
    expect(() =>
      parseCanonicalEvent(
        makeEntryEvent({ ...inlinePayload, entry: null }),
      ),
    ).toThrow(ValidationError);

    expect(() =>
      parseCanonicalEvent(
        makeEntryEvent({
          ...inlinePayload,
          blob: {
            key: "events/x",
            sha256: "a".repeat(64),
            size: 10,
            content_type: "application/json",
          },
        }),
      ),
    ).toThrow(ValidationError);
  });

  it("extracts prose from the raw entry without tool arguments", () => {
    expect(extractEventText(makeEntryEvent(inlinePayload))).toBe(
      "check the repository\nThe answer is 42.",
    );
  });

  it("uses the inline extraction for offloaded entries", () => {
    const offloaded = makeEntryEvent({
      ...inlinePayload,
      entry: null,
      text: "The answer is 42.",
      blob: {
        key: "events/session-1/entry-1.json",
        sha256: "a".repeat(64),
        size: 1024,
        content_type: "application/json",
      },
    });

    expect(extractEventText(offloaded)).toBe("The answer is 42.");
  });

  it("extracts summaries from compaction and branch entries", () => {
    const compaction: PiSessionEntry = {
      type: "compaction",
      id: "entry-2",
      parentId: "entry-1",
      timestamp: entry.timestamp,
      summary: "compacted summary",
      firstKeptEntryId: "entry-1",
      tokensBefore: 100,
    };
    const event = makeEntryEvent({
      ...inlinePayload,
      entry: compaction,
      entry_id: compaction.id,
      entry_type: compaction.type,
      parent_id: compaction.parentId,
      timestamp: compaction.timestamp,
    });

    expect(extractEventText(event)).toBe("compacted summary");
  });
});

import { describe, expect, it } from "vitest";
import {
  ValidationError,
  createCanonicalEvent,
  isUuidv7,
  parseCanonicalEvent,
} from "../src/index.js";

const validEvent = {
  event_id: "0198f5a1-1111-7000-8000-000000000001",
  session_id: "session-1",
  parent_session_id: null,
  ts: "2026-01-02T03:04:05.000Z",
  actor: "agent",
  kind: "turn_usage",
  payload: {
    model: null,
    input_tokens: 1,
    output_tokens: 1,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    reasoning_tokens: null,
    total_tokens: 2,
    cost_usd: 0,
    cost_from_provider: false,
    turn: null,
  },
  meta: {
    node_id: "node-1",
    host_os: "windows",
    project_id: "project-1",
    git_head: null,
    generation: 1,
  },
};

describe("parseCanonicalEvent", () => {
  it("accepts a well-formed event", () => {
    expect(parseCanonicalEvent(validEvent)).toEqual(validEvent);
  });

  it("rejects unknown actors and kinds", () => {
    expect(() =>
      parseCanonicalEvent({ ...validEvent, actor: "robot" }),
    ).toThrow(ValidationError);
    expect(() =>
      parseCanonicalEvent({ ...validEvent, kind: "unknown" }),
    ).toThrow(ValidationError);
  });

  it("rejects non-RFC3339 timestamps", () => {
    expect(() =>
      parseCanonicalEvent({ ...validEvent, ts: "2026-01-02 03:04:05" }),
    ).toThrow(ValidationError);
  });

  it("rejects payloads that JSON cannot represent", () => {
    const cyclic: Record<string, unknown> = {};
    cyclic["self"] = cyclic;

    for (const payload of [undefined, 1n, cyclic, new Date(), Number.NaN]) {
      expect(() => parseCanonicalEvent({ ...validEvent, payload })).toThrow(
        ValidationError,
      );
    }
  });

  it("rejects missing required meta fields", () => {
    expect(() =>
      parseCanonicalEvent({
        ...validEvent,
        meta: { node_id: "node-1", host_os: "windows" },
      }),
    ).toThrow(ValidationError);
  });

  it("accepts the hub-assigned sequence as read metadata", () => {
    expect(parseCanonicalEvent({ ...validEvent, seq: 7 }).seq).toBe(7);
    expect(() =>
      parseCanonicalEvent({ ...validEvent, seq: -1 }),
    ).toThrow(ValidationError);
  });
});

describe("createCanonicalEvent", () => {
  it("generates a UUIDv7 event id and an RFC3339 timestamp", () => {
    const event = createCanonicalEvent({
      session_id: "session-1",
      actor: "user",
      kind: "turn_usage",
      payload: {
        model: null,
        input_tokens: 1,
        output_tokens: 1,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        reasoning_tokens: null,
        total_tokens: 2,
        cost_usd: 0,
        cost_from_provider: false,
        turn: null,
      },
      meta: {
        node_id: "node-1",
        host_os: "macos",
        project_id: null,
        git_head: null,
      },
    });

    expect(isUuidv7(event.event_id)).toBe(true);
    expect(event.ts).toMatch(/^\d{4}-\d{2}-\d{2}T/);
    expect(event.parent_session_id).toBeNull();
  });
});

import { describe, expect, it } from "vitest";
import {
  parseCanonicalEvent,
  parseGuardDecisionPayload,
  parseMetaRunPayload,
  parseProxyDecisionPayload,
  parseTurnUsagePayload,
} from "../src/index.js";

describe("guard_decision payload", () => {
  it("accepts a block with its action and tool call", () => {
    expect(
      parseGuardDecisionPayload({
        mode: "active",
        outcome: "block",
        action: "git.push",
        detail: "release operations need a human",
        tool_name: "bash",
        tool_call_id: "call-1",
        command: "git push origin main",
      }),
    ).toEqual({
      mode: "active",
      outcome: "block",
      action: "git.push",
      detail: "release operations need a human",
      tool_name: "bash",
      tool_call_id: "call-1",
      command: "git push origin main",
    });
  });

  it("accepts an unverifiable shadow judgment without an action", () => {
    const payload = parseGuardDecisionPayload({
      mode: "shadow",
      outcome: "would_block",
      detail: "the command uses shell expansion that cannot be verified",
      tool_name: "bash",
    });
    expect(payload.action).toBeUndefined();
    expect(payload.outcome).toBe("would_block");
  });

  it("rejects a blank detail", () => {
    expect(() =>
      parseGuardDecisionPayload({
        mode: "active",
        outcome: "block",
        detail: "   ",
        tool_name: "bash",
      }),
    ).toThrow(/detail.*must not be blank/);
  });
});

describe("meta_run payload", () => {
  const base = {
    run_id: "meta-835-1079",
    status: "completed",
    from_seq: 835,
    to_seq: 1079,
    from_event_id: "ev-835",
    from_session_id: "s-1",
    to_event_id: "ev-1079",
    event_count: 245,
    session_count: 2,
    started_at: "2026-11-30T10:14:02Z",
    finished_at: "2026-11-30T10:19:12Z",
    memory_ops: [
      {
        op: "put",
        id: "a",
        scope: "project:p-1",
        supersedes: ["old-a"],
        sources: [
          {
            event_id: "ev-900",
            session_id: "s-1",
            actor: "user",
            stated_at: "2026-11-29T17:23:00Z",
            quote: "use tabs",
          },
        ],
      },
      { op: "retire", id: "old-a", reason: "replaced" },
    ],
    turn: {
      model: "deepseek-v4.1-flash",
      total_tokens: 1_400_000,
      tools: { session_read: 14, memory_apply_patch: 1 },
    },
    harness: "branch",
    branch: "meta/835-1079",
    commit: "7c1e0a2",
    diff: { files: 2, insertions: 18, deletions: 4 },
    test: "passed",
    test_command: "pnpm test",
    test_ms: 41_000,
    shadow: "different",
    promotion: "pending",
    report: "meta-835-1079.md",
  } as const;

  it("accepts a completed run", () => {
    const payload = parseMetaRunPayload(base);
    expect(payload.memory_ops[0]).toMatchObject({ scope: "project:p-1" });
    expect(payload.turn?.tools["session_read"]).toBe(14);
    expect(payload.branch).toBe("meta/835-1079");
  });

  it("rejects a put whose evidence names no session", () => {
    const [put] = base.memory_ops;
    expect(() =>
      parseMetaRunPayload({
        ...base,
        memory_ops: [
          { ...put, sources: [{ ...put.sources[0], session_id: undefined }] },
        ],
      }),
    ).toThrow(/memory_ops\[0\]\.sources\[0\]\.session_id/);
  });

  it("rejects a failed run with no reason", () => {
    expect(() =>
      parseMetaRunPayload({ ...base, status: "failed", error: undefined }),
    ).toThrow(/error.*must record why it failed/);
  });
});

describe("turn_usage payload", () => {
  const base = {
    model: "claude-sonnet-4-5",
    input_tokens: 1200,
    output_tokens: 340,
    cache_read_tokens: 800,
    cache_write_tokens: 0,
    reasoning_tokens: 120,
    total_tokens: 1540,
    cost_usd: 0.0123,
    cost_from_provider: true,
    turn: 3,
  } as const;

  it("accepts a provider-reported usage record", () => {
    expect(parseTurnUsagePayload(base)).toEqual(base);
  });

  it("normalizes an absent model and turn to null", () => {
    const payload = parseTurnUsagePayload({
      ...base,
      model: undefined,
      turn: undefined,
      reasoning_tokens: undefined,
    });
    expect(payload.model).toBeNull();
    expect(payload.turn).toBeNull();
    expect(payload.reasoning_tokens).toBeNull();
  });

  it("rejects a negative token count", () => {
    expect(() =>
      parseTurnUsagePayload({ ...base, input_tokens: -1 }),
    ).toThrow(/input_tokens/);
  });

  it("rejects a non-integer token count", () => {
    expect(() =>
      parseTurnUsagePayload({ ...base, output_tokens: 1.5 }),
    ).toThrow(/output_tokens/);
  });

  it("rejects a negative or non-finite cost", () => {
    expect(() => parseTurnUsagePayload({ ...base, cost_usd: -0.1 })).toThrow(
      /cost_usd/,
    );
    expect(() =>
      parseTurnUsagePayload({ ...base, cost_usd: Number.POSITIVE_INFINITY }),
    ).toThrow(/cost_usd/);
  });

  it("is validated by parseCanonicalEvent like every other kind", () => {
    const event = {
      event_id: "01a229f4-0000-7000-8000-000000000010",
      session_id: "session-1",
      parent_session_id: null,
      ts: "2026-11-30T10:00:00.000Z",
      actor: "agent",
      kind: "turn_usage",
      payload: base,
      meta: {
        node_id: "node-1",
        host_os: "linux",
        project_id: "p1",
        git_head: null,
        generation: 1,
      },
    };
    const parsed = parseCanonicalEvent(event);
    expect(parsed.kind).toBe("turn_usage");
    expect(parsed.actor).toBe("agent");
    expect(parsed.payload).toEqual(base);
    expect(() =>
      parseCanonicalEvent({
        ...event,
        payload: { ...base, total_tokens: -1 },
      }),
    ).toThrow(/total_tokens/);
  });
});

describe("proxy decision target", () => {
  it("carries the judged event and the judge latency", () => {
    const payload = parseProxyDecisionPayload({
      mode: "shadow",
      stage: 1,
      decision: "silent",
      hook: "turn_end",
      evidence: [],
      unit_ids: [],
      target_event_id: "01a229f4-0000-7000-8000-000000000001",
      duration_ms: 10432,
    });
    expect(payload.target_event_id).toBe(
      "01a229f4-0000-7000-8000-000000000001",
    );
    expect(payload.duration_ms).toBe(10432);
  });

  it("rejects a negative latency", () => {
    expect(() =>
      parseProxyDecisionPayload({
        mode: "shadow",
        stage: 1,
        decision: "silent",
        hook: "turn_end",
        evidence: [],
        unit_ids: [],
        duration_ms: -1,
      }),
    ).toThrow(/duration_ms/);
  });
});

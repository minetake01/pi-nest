import { describe, expect, it } from "vitest";
import {
  parseGuardDecisionPayload,
  parseMetaRunPayload,
  parseProxyDecisionPayload,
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
    event_count: 245,
    started_at: "2026-11-30T10:14:02Z",
    finished_at: "2026-11-30T10:19:12Z",
    memory_put_ids: ["a"],
    memory_retired_ids: [],
    harness: "branch",
    branch: "meta/835-1079",
    commit: "7c1e0a2",
    test: "passed",
    shadow: "different",
  } as const;

  it("accepts a completed run", () => {
    const payload = parseMetaRunPayload(base);
    expect(payload.memory_put_ids).toEqual(["a"]);
    expect(payload.branch).toBe("meta/835-1079");
  });

  it("rejects a failed run with no reason", () => {
    expect(() =>
      parseMetaRunPayload({ ...base, status: "failed", error: undefined }),
    ).toThrow(/error.*must record why it failed/);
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

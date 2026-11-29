import { describe, expect, it } from "vitest";
import {
  ValidationError,
  parseProxyDecisionPayload,
  parseProxyNeedsHumanPayload,
} from "../src/index.js";

const evidence = {
  event_id: "event-1",
  quote: "prefer explicit failures",
};

describe("proxy payload validators", () => {
  it("parses a silent stage-1 decision", () => {
    const payload = {
      mode: "shadow",
      stage: 1,
      decision: "silent",
      hook: "turn_end",
      signal: "hesitation",
      evidence: [],
      unit_ids: [],
    };
    expect(parseProxyDecisionPayload(payload)).toEqual(payload);
  });

  it("requires content and evidence for a steer decision", () => {
    const payload = {
      mode: "active",
      stage: 2,
      decision: "steer",
      hook: "text_end",
      content: "The policy already decides this.",
      evidence: [evidence],
      unit_ids: ["unit-1"],
    };
    expect(parseProxyDecisionPayload(payload)).toEqual(payload);
    expect(() =>
      parseProxyDecisionPayload({ ...payload, content: "   " }),
    ).toThrow(ValidationError);
    expect(() =>
      parseProxyDecisionPayload({ ...payload, evidence: [] }),
    ).toThrow(ValidationError);
  });

  it("rejects unknown stages, signals, hooks, and suppressions", () => {
    const payload = {
      mode: "active",
      stage: 2,
      decision: "silent",
      hook: "turn_end",
      evidence: [],
      unit_ids: [],
    };
    expect(() =>
      parseProxyDecisionPayload({ ...payload, stage: 0 }),
    ).toThrow(ValidationError);
    expect(() =>
      parseProxyDecisionPayload({ ...payload, signal: "boredom" }),
    ).toThrow(ValidationError);
    expect(() =>
      parseProxyDecisionPayload({ ...payload, hook: "message_update" }),
    ).toThrow(ValidationError);
    expect(() =>
      parseProxyDecisionPayload({ ...payload, suppressed: "unknown" }),
    ).toThrow(ValidationError);
  });

  it("parses a needs-human decision with a summary and options", () => {
    const payload = {
      mode: "active",
      stage: 2,
      decision: "needs_human",
      hook: "turn_end",
      evidence: [],
      unit_ids: [],
      summary: "Choose a database.",
      options: ["sqlite", "postgres"],
    };
    expect(parseProxyDecisionPayload(payload)).toEqual(payload);
    expect(
      parseProxyDecisionPayload({
        ...payload,
        reason: "the policy is silent on storage",
      }).reason,
    ).toBe("the policy is silent on storage");
  });

  it("parses a needs-human payload with optional options", () => {
    const payload = {
      mode: "active",
      stage: 2,
      hook: "turn_end",
      summary: "Choose a database.",
      options: ["sqlite", "postgres"],
      evidence: [],
      unit_ids: [],
    };
    expect(parseProxyNeedsHumanPayload(payload)).toEqual(payload);
    expect(() =>
      parseProxyNeedsHumanPayload({ ...payload, summary: "  " }),
    ).toThrow(ValidationError);
  });
});

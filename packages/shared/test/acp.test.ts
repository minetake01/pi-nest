import { describe, expect, it } from "vitest";
import {
  ValidationError,
  parseNodeRegisterParams,
  parseProxyEventNotification,
  parseProxyNeedsHumanNotification,
  parseSessionSteeringParams,
  parseSessionsCreateParams,
  parseSessionsSubscribeParams,
} from "../src/index.js";

describe("ACP extension validators", () => {
  it("parses node registration with optional sessions", () => {
    const params = {
      node_id: "node-1",
      host_os: "linux",
      epoch: 3,
      projects: [{ project_id: "p1", local_path: "/work/p1" }],
    };
    expect(parseNodeRegisterParams(params)).toEqual(params);
    expect(
      parseNodeRegisterParams({
        ...params,
        projects: [{ project_id: "p1", local_path: null }],
        sessions: [{ session_id: "s1", project_id: "p1" }],
      }),
    ).toMatchObject({ sessions: [{ session_id: "s1", project_id: "p1" }] });
  });

  it("requires exactly one of local_path and project_id for session creation", () => {
    expect(
      parseSessionsCreateParams({ node_id: "n1", local_path: "/work" }),
    ).toEqual({ node_id: "n1", local_path: "/work" });
    expect(
      parseSessionsCreateParams({ node_id: "n1", project_id: "p1" }),
    ).toEqual({ node_id: "n1", project_id: "p1" });

    for (const params of [
      { node_id: "n1" },
      { node_id: "n1", local_path: "/work", project_id: "p1" },
    ]) {
      expect(() => parseSessionsCreateParams(params)).toThrow(ValidationError);
    }
  });

  it("parses subscription parameters", () => {
    expect(
      parseSessionsSubscribeParams({
        session_id: "s1",
        after_event_id: "e1",
      }),
    ).toEqual({ session_id: "s1", after_event_id: "e1" });
    expect(parseSessionsSubscribeParams({ session_id: "s1" })).toEqual({
      session_id: "s1",
    });
  });

  it("parses steering with evidence and rejects blank content", () => {
    const params = {
      session_id: "s1",
      actor: "proxy",
      content: "Use the existing decision.",
      evidence: [{ event_id: "e1", quote: "use the existing decision" }],
    };
    expect(parseSessionSteeringParams(params)).toEqual(params);
    expect(() =>
      parseSessionSteeringParams({ ...params, content: "   " }),
    ).toThrow(ValidationError);
  });

  it("parses proxy decision and needs-human notifications", () => {
    const event = {
      event_id: "e2",
      session_id: "s1",
      mode: "active",
      decision: "steer",
      stage: 2,
      content: "The policy already covers this.",
      unit_ids: ["unit-1"],
      evidence: [{ event_id: "e1", quote: "policy" }],
    };
    expect(parseProxyEventNotification(event)).toEqual(event);
    expect(() =>
      parseProxyEventNotification({ ...event, stage: 3 }),
    ).toThrow(ValidationError);

    const needsHuman = {
      session_id: "s1",
      summary: "Choose a database.",
      options: ["sqlite", "postgres"],
    };
    expect(parseProxyNeedsHumanNotification(needsHuman)).toEqual(needsHuman);
  });
});

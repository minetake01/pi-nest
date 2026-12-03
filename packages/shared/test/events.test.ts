import { describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  extractEventText,
  parseCanonicalEvent,
  parseNodesSetAgentsMdParams,
  parsePermissionsRespondParams,
  parseSessionsCreateParams,
  PROTOCOL_METHODS,
  verifyEvidence,
} from "../src/index.js";

const BASE_META = {
  node_id: "win-main",
  host_os: "windows" as const,
  project_id: "proj-1",
  git_head: "abc123",
};

describe("normalized canonical events", () => {
  it("validates and projects text across harness-agnostic event kinds", () => {
    const userEv = createCanonicalEvent({
      session_id: "sess-1",
      actor: "user",
      kind: "user_message",
      payload: { text: "Use Fail-Fast everywhere", source: "user" },
      meta: BASE_META,
    });
    expect(extractEventText(userEv)).toBe("Use Fail-Fast everywhere");
    expect(() =>
      verifyEvidence(userEv, { event_id: userEv.event_id, quote: "Fail-Fast" }),
    ).not.toThrow();

    const thoughtEv = createCanonicalEvent({
      session_id: "sess-1",
      actor: "agent",
      kind: "thought",
      payload: { text: "Checking build target" },
      meta: BASE_META,
    });
    expect(extractEventText(thoughtEv)).toBe("Checking build target");

    const toolEv = createCanonicalEvent({
      session_id: "sess-1",
      actor: "agent",
      kind: "tool_call",
      payload: {
        tool_call_id: "tc-1",
        name: "bash",
        kind: "execute",
        title: "Run cargo test",
        input: { command: "cargo test" },
      },
      meta: BASE_META,
    });
    expect(extractEventText(toolEv)).toContain("cargo test");

    const permEv = createCanonicalEvent({
      session_id: "sess-1",
      actor: "gate",
      kind: "permission",
      payload: {
        request_id: "req-1",
        tool_name: "bash",
        title: "git push",
        command: "git push origin main",
        decision: "reject",
        decided_by: "gate",
        reason: "blocked by policy",
      },
      meta: BASE_META,
    });
    expect(parseCanonicalEvent(permEv).kind).toBe("permission");

    const noteEv = createCanonicalEvent({
      session_id: "sess-1",
      actor: "observer",
      kind: "observer_note",
      payload: {
        mode: "active",
        delivered: "steer",
        content: "Remember: target is Android in Unity.",
        unit_ids: ["u-1"],
        evidence: [{ event_id: userEv.event_id, quote: "Fail-Fast" }],
      },
      meta: BASE_META,
    });
    expect(extractEventText(noteEv)).toContain("Android");
  });

  it("parses internal snake_case protocol requests", () => {
    expect(PROTOCOL_METHODS.sessionsCreate).toBe("sessions.create");
    const created = parseSessionsCreateParams({
      node_id: "win-main",
      harness: "dsh",
      project_id: "proj-1",
    });
    expect(created.harness).toBe("dsh");

    const perm = parsePermissionsRespondParams({
      session_id: "sess-1",
      request_id: "req-1",
      decision: "allow_once",
    });
    expect(perm.decision).toBe("allow_once");

    const agentsMd = parseNodesSetAgentsMdParams({
      node_id: "win-main",
      harness: "agy",
      mode: "append_ref",
    });
    expect(agentsMd.mode).toBe("append_ref");
  });
});

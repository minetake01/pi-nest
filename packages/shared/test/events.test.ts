import { describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  extractEventText,
  parseCanonicalEvent,
  parseNodesModelsParams,
  parseNodesModelsResult,
  parseNodesSetDefaultsParams,
  parseNodesSetDefaultsResult,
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

    const monitorNote = createCanonicalEvent({
      session_id: "sess-1",
      actor: "observer",
      kind: "observer_note",
      payload: {
        mode: "active",
        delivered: "steer",
        content: "[PiNest Memory]\n- target is Android in Unity.",
        unit_ids: ["u-1"],
        evidence: [{ event_id: userEv.event_id, quote: "Fail-Fast" }],
        session_monitor: {
          phase: "periodic",
          model_type: "decision",
          model: "opencode-go/jev-1.14",
          confidence: 0.82,
        },
      },
      meta: BASE_META,
    });
    expect(
      (parseCanonicalEvent(monitorNote).payload as { session_monitor: unknown })
        .session_monitor,
    ).toMatchObject({
      phase: "periodic",
      model_type: "decision",
      confidence: 0.82,
    });
    expect(() =>
      createCanonicalEvent({
        session_id: "sess-1",
        actor: "observer",
        kind: "observer_note",
        payload: {
          mode: "active",
          delivered: "steer",
          content: "bad confidence",
          unit_ids: [],
          evidence: [],
          session_monitor: {
            phase: "periodic",
            model_type: "llm",
            model: "m",
            confidence: 1.5,
          },
        },
        meta: BASE_META,
      }),
    ).toThrow(/confidence/u);
  });

  it("parses internal snake_case protocol requests", () => {
    expect(PROTOCOL_METHODS.sessionsCreate).toBe("sessions.create");
    const created = parseSessionsCreateParams({
      node_id: "win-main",
      harness: "pi",
      project_id: "proj-1",
    });
    expect(created.harness).toBe("pi");
    expect(() =>
      parseSessionsCreateParams({
        node_id: "win-main",
        harness: "dsh",
        project_id: "proj-1",
      }),
    ).toThrow(/harness/);

    const perm = parsePermissionsRespondParams({
      session_id: "sess-1",
      request_id: "req-1",
      decision: "allow_once",
    });
    expect(perm.decision).toBe("allow_once");
  });
});

describe("node model protocol", () => {
  it("round-trips the model listing, providers, and defaults", () => {
    expect(PROTOCOL_METHODS.nodesModels).toBe("nodes.models");
    expect(PROTOCOL_METHODS.nodesSetDefaults).toBe("nodes.set_defaults");
    expect(parseNodesModelsParams({ node_id: "dev-node" })).toEqual({
      node_id: "dev-node",
    });

    const listing = parseNodesModelsResult({
      models: [
        {
          provider: "anthropic",
          id: "claude-haiku-5-5",
          name: "Claude Haiku 5.5",
          reasoning: true,
          thinking_levels: ["off", "high"],
          auth: { configured: true, source: "stored" },
        },
      ],
      providers: [
        {
          id: "anthropic",
          name: "Anthropic",
          auth: { configured: true, source: "stored" },
          login_methods: ["api_key", "oauth"],
        },
      ],
      defaults: {
        provider: "anthropic",
        model: "claude-haiku-5-5",
        thinking_level: "high",
      },
    });
    expect(listing.models[0]).toMatchObject({
      provider: "anthropic",
      thinking_levels: ["off", "high"],
    });
    expect(listing.providers[0]?.login_methods).toEqual(["api_key", "oauth"]);
    expect(listing.defaults.thinking_level).toBe("high");
    expect(() =>
      parseNodesModelsResult({
        models: [],
        providers: [],
        defaults: { provider: null, model: null, thinking_level: "turbo" },
      }),
    ).toThrow(/thinking_level/);
  });

  it("requires a provider/model reference and a known thinking level", () => {
    expect(
      parseNodesSetDefaultsParams({
        node_id: "dev-node",
        model: "anthropic/claude-haiku-5-5",
        thinking_level: "high",
      }),
    ).toEqual({
      node_id: "dev-node",
      model: "anthropic/claude-haiku-5-5",
      thinking_level: "high",
    });
    expect(() =>
      parseNodesSetDefaultsParams({ node_id: "dev-node", model: "no-provider" }),
    ).toThrow(/provider\/model-id/);
    expect(() =>
      parseNodesSetDefaultsParams({
        node_id: "dev-node",
        model: "anthropic/claude-haiku-5-5",
        thinking_level: "turbo",
      }),
    ).toThrow(/thinking_level/);
    expect(
      parseNodesSetDefaultsResult({
        provider: "anthropic",
        model: "claude-haiku-5-5",
        thinking_level: null,
      }),
    ).toEqual({
      provider: "anthropic",
      model: "claude-haiku-5-5",
      thinking_level: null,
    });
  });
});

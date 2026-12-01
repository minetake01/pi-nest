import { describe, expect, it } from "vitest";
import {
  ValidationError,
  parseNodeRegisterParams,
  parseNodesModelsParams,
  parseNodesModelsResult,
  parseNodesSetDefaultsParams,
  parseProxyEventNotification,
  parseProxyNeedsHumanNotification,
  parseSessionSteeringParams,
  parseSessionsBindParams,
  parseSessionsCreateParams,
  parseSessionsCreateResult,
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

  it("allows an unattached start and rejects conflicting location fields", () => {
    expect(
      parseSessionsCreateParams({ node_id: "n1", local_path: "/work" }),
    ).toEqual({ node_id: "n1", local_path: "/work" });
    expect(
      parseSessionsCreateParams({ node_id: "n1", project_id: "p1" }),
    ).toEqual({ node_id: "n1", project_id: "p1" });
    expect(parseSessionsCreateParams({ node_id: "n1" })).toEqual({
      node_id: "n1",
    });

    expect(() =>
      parseSessionsCreateParams({
        node_id: "n1",
        local_path: "/work",
        project_id: "p1",
      }),
    ).toThrow(ValidationError);
  });

  it("parses session bind parameters", () => {
    expect(
      parseSessionsBindParams({
        session_id: "s1",
        node_id: "n1",
        project_id: "p1",
        local_path: "/work",
      }),
    ).toEqual({
      session_id: "s1",
      node_id: "n1",
      project_id: "p1",
      local_path: "/work",
    });
    expect(() =>
      parseSessionsBindParams({
        session_id: "s1",
        node_id: "n1",
        local_path: "/work",
      }),
    ).toThrow(ValidationError);
    expect(parseSessionsCreateResult({
      session_id: "s1",
      node_id: "n1",
      project_id: null,
      cwd: "/tmp/scratch",
      generation: 1,
    })).toEqual({
      session_id: "s1",
      node_id: "n1",
      project_id: null,
      cwd: "/tmp/scratch",
      generation: 1,
    });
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

  it("parses session creation with a model and its result with config options", () => {
    expect(
      parseSessionsCreateParams({ node_id: "n1", model: "opencode-go/deepseek-v4.1" }),
    ).toEqual({
      node_id: "n1",
      model: "opencode-go/deepseek-v4.1",
    });
    expect(() =>
      parseSessionsCreateParams({ node_id: "n1", model: "no-slash" }),
    ).toThrow(ValidationError);

    const result = {
      session_id: "s1",
      node_id: "n1",
      project_id: null,
      cwd: "/tmp/scratch",
      generation: 1,
      config_options: [
        {
          id: "pi-nest/model",
          type: "select",
          category: "model",
          name: "Model",
          currentValue: "opencode-go/deepseek-v4.1",
          options: [{ value: "opencode-go/deepseek-v4.1", name: "DeepSeek" }],
        },
      ],
    };
    expect(parseSessionsCreateResult(result)).toEqual(result);
  });

  it("parses node model listings and default changes", () => {
    const params = { node_id: "n1" };
    expect(parseNodesModelsParams(params)).toEqual(params);

    const result = {
      models: [
        {
          provider: "opencode-go",
          id: "deepseek-v4.1",
          name: "DeepSeek 4.1",
          reasoning: true,
          thinking_levels: ["off", "low", "medium", "high"],
          auth: { configured: true, source: "stored" },
        },
      ],
      providers: [
        {
          id: "opencode-go",
          name: "OpenCode Go",
          auth: { configured: true, source: "stored" },
          login_methods: ["api_key"],
        },
        {
          id: "anthropic",
          name: "Anthropic",
          auth: { configured: false, source: null },
          login_methods: ["api_key", "oauth"],
        },
      ],
      defaults: {
        provider: "opencode-go",
        model: "deepseek-v4.1",
        thinking_level: null,
      },
    };
    expect(parseNodesModelsResult(result)).toEqual(result);
    expect(() =>
      parseNodesModelsResult({
        models: [],
        providers: [{ ...result.providers[0], login_methods: ["password"] }],
        defaults: result.defaults,
      }),
    ).toThrow(ValidationError);
    expect(() =>
      parseNodesModelsResult({
        models: [
          { ...result.models[0], thinking_levels: ["unheard-of"] },
        ],
        providers: [],
        defaults: result.defaults,
      }),
    ).toThrow(ValidationError);

    expect(
      parseNodesSetDefaultsParams({
        node_id: "n1",
        model: "opencode-go/deepseek-v4.1",
        thinking_level: "high",
      }),
    ).toEqual({
      node_id: "n1",
      model: "opencode-go/deepseek-v4.1",
      thinking_level: "high",
    });
    expect(() =>
      parseNodesSetDefaultsParams({
        node_id: "n1",
        model: "opencode-go/deepseek-v4.1",
        thinking_level: "loud",
      }),
    ).toThrow(ValidationError);
  });
});

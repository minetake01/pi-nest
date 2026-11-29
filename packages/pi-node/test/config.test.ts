import { describe, expect, it } from "vitest";
import { loadNodeConfig } from "../src/config.js";

function env(overrides: NodeJS.ProcessEnv = {}): NodeJS.ProcessEnv {
  return {
    PI_NEST_HUB_TOKEN: "token",
    PI_NEST_NODE_ID: "node-a",
    ...overrides,
  };
}

describe("guard configuration", () => {
  it("defaults to active with an empty allowlist", () => {
    const config = loadNodeConfig(env());
    expect(config.guardMode).toBe("active");
    expect(config.guardAllow).toEqual([]);
  });

  it("parses and deduplicates allowed actions", () => {
    const config = loadNodeConfig(
      env({
        PI_NEST_NODE_GUARD_MODE: "shadow",
        PI_NEST_NODE_GUARD_ALLOW:
          "git.push, npm.publish,git.push,, gh.pr.create",
      }),
    );
    expect(config.guardMode).toBe("shadow");
    expect(config.guardAllow).toEqual([
      "git.push",
      "npm.publish",
      "gh.pr.create",
    ]);
  });

  it("rejects an unknown mode", () => {
    expect(() =>
      loadNodeConfig(env({ PI_NEST_NODE_GUARD_MODE: "warn" })),
    ).toThrow(/PI_NEST_NODE_GUARD_MODE/);
  });

  it("rejects an unknown action", () => {
    expect(() =>
      loadNodeConfig(env({ PI_NEST_NODE_GUARD_ALLOW: "git.push,git.force" })),
    ).toThrow(/PI_NEST_NODE_GUARD_ALLOW/);
  });
});

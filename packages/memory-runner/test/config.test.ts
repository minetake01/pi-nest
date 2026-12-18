import { homedir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { loadMemoryRunnerConfig } from "../src/index.js";

describe("Memory Runner configuration", () => {
  it("uses Memory Runner environment names and defaults", () => {
    expect(() =>
      loadMemoryRunnerConfig({
        PI_NEST_META_TOKEN: "removed-name",
      }),
    ).toThrow(/PI_NEST_MEMORY_TOKEN/u);

    const config = loadMemoryRunnerConfig({
      PI_NEST_MEMORY_TOKEN: "memory-token",
      PI_NEST_MEMORY_CURSOR: "custom/global",
      PI_NEST_MEMORY_AGENT_DIR: "C:/memory/agent",
      PI_NEST_MEMORY_WORKDIR: "C:/memory/work",
    });
    expect(config).toMatchObject({
      memoryToken: "memory-token",
      cursorName: "custom/global",
      agentDir: "C:/memory/agent",
      workDir: "C:/memory/work",
    });

    const defaults = loadMemoryRunnerConfig({
      PI_NEST_MEMORY_TOKEN: "memory-token",
    });
    expect(defaults.cursorName).toBe("memory/global");
    expect(defaults.agentDir).toBe(
      join(homedir(), ".pi-nest", "memory-runner", "agent"),
    );
    expect(defaults.workDir).toBe(
      join(homedir(), ".pi-nest", "memory-runner", "workspace"),
    );
  });
});

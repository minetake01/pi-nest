import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { SessionManager } from "@earendil-works/pi-coding-agent";
import { describe, expect, it } from "vitest";
import { PiRuntime } from "../src/index.js";

describe("PiRuntime node-local resume", () => {
  it("reopens a persisted session with its selected model and thinking level", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-resume-"));
    const cwd = join(dir, "work");
    const agentDir = join(dir, "agent");
    const sessionsDir = join(dir, "sessions");
    await mkdir(cwd, { recursive: true });
    await mkdir(agentDir, { recursive: true });
    await writeFile(
      join(agentDir, "auth.json"),
      JSON.stringify({
        anthropic: { type: "api_key", key: "test-key-not-used" },
      }),
      "utf8",
    );
    const sessionId = "0197a000-0000-7000-8000-000000000001";
    const manager = SessionManager.create(cwd, sessionsDir, { id: sessionId });
    manager.appendModelChange("anthropic", "claude-haiku-5-5");
    manager.appendThinkingLevelChange("high");
    manager.appendMessage({
      role: "user",
      content: "persisted work",
      timestamp: Date.now(),
    });

    const pi = new PiRuntime({ agentDir, sessionsDir });
    let handle: Awaited<ReturnType<PiRuntime["spawnSession"]>> | null = null;
    try {
      handle = await pi.spawnSession({
        cwd,
        sessionId,
        resume: true,
        mcpServers: [],
        onUpdate: () => undefined,
        onPermissionRequest: async () => "reject_once",
      });
      const model = handle.configOptions.find(
        (option) => option.category === "model",
      );
      const thinking = handle.configOptions.find(
        (option) => option.category === "thought_level",
      );
      expect(model?.current_value).toBe("anthropic/claude-haiku-5-5");
      expect(thinking?.current_value).toBe("high");
    } finally {
      await handle?.close();
      await rm(dir, { recursive: true, force: true });
    }
  });
});

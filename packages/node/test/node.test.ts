import { describe, expect, it, vi } from "vitest";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { PROTOCOL_METHODS, type MemoryUnit } from "@pi-nest/shared";
import {
  ApprovalGate,
  NodeRuntime,
  PiRuntime,
  systemPromptForGlobalMemory,
  type NodeConfig,
} from "../src/index.js";

describe("PiRuntime", () => {
  it("is the sole built-in backend and writes no harness instruction files", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-pi-runtime-"));
    try {
      const pi = new PiRuntime({ agentDir: dir });
      const summary = await pi.inspect();
      expect(summary).toMatchObject({
        id: "pi",
        name: "Pi (Built-in)",
        available: true,
        supports_steering: true,
      });
      expect(summary).not.toHaveProperty("agents_md_mode");
      expect(summary).not.toHaveProperty("agents_md_path");
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });
});

describe("PiRuntime node model settings", () => {
  it("lists the models a provider credential enables and persists defaults", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-pi-models-"));
    const previous = process.env["ANTHROPIC_API_KEY"];
    process.env["ANTHROPIC_API_KEY"] = "test-key-not-used";
    try {
      const pi = new PiRuntime({ agentDir: dir });
      const listing = await pi.nodeModels();
      const model =
        listing.models.find((item) => item.id === "claude-haiku-5-5") ??
        listing.models[0];
      expect(model).toBeDefined();
      if (model === undefined) return;
      expect(model.provider).toBe("anthropic");
      expect(model.thinking_levels.length).toBeGreaterThan(0);
      expect(
        listing.providers.find((provider) => provider.id === "anthropic"),
      ).toMatchObject({
        auth: { configured: true, source: "environment" },
      });
      expect(listing.defaults).toEqual({
        provider: null,
        model: null,
        thinking_level: null,
      });

      const saved = await pi.setNodeDefaults({
        provider: model.provider,
        modelId: model.id,
        thinkingLevel: "high",
      });
      expect(saved).toEqual({
        provider: "anthropic",
        model: model.id,
        thinking_level: "high",
      });

      const reread = await new PiRuntime({ agentDir: dir }).nodeModels();
      expect(reread.defaults).toEqual(saved);
      await expect(
        pi.setNodeDefaults({
          provider: model.provider,
          modelId: "does-not-exist",
        }),
      ).rejects.toThrow(/Unknown model/);
    } finally {
      if (previous === undefined) {
        delete process.env["ANTHROPIC_API_KEY"];
      } else {
        process.env["ANTHROPIC_API_KEY"] = previous;
      }
      await rm(dir, { recursive: true, force: true });
    }
  });

  it("maps hub model RPCs onto the Pi runtime", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-node-models-"));
    const listing = {
      models: [],
      providers: [],
      defaults: { provider: null, model: null, thinking_level: null },
    };
    const fakePi = {
      nodeModels: vi.fn(async () => listing),
      setNodeDefaults: vi.fn(
        async (input: {
          provider: string;
          modelId: string;
          thinkingLevel?: string;
        }) => ({
          provider: input.provider,
          model: input.modelId,
          thinking_level: input.thinkingLevel ?? null,
        }),
      ),
    } as unknown as PiRuntime;
    const config: NodeConfig = {
      hubUrl: "http://hub.invalid",
      hubToken: "node-token",
      nodeId: "test-node",
      hostOs: "windows",
      stateDir: join(dir, "state"),
      agentDir: join(dir, "agent"),
      approvalMode: "auto_safe",
      guardAllow: [],
      observerMode: "shadow",
      observerModel: null,
      sessionMonitor: null,
    };
    const runtime = new NodeRuntime({
      config,
      pi: fakePi,
      logger: () => undefined,
    });
    const request = (
      runtime as unknown as {
        handleHubRequest(
          method: string,
          params: Record<string, unknown>,
        ): Promise<unknown>;
      }
    ).handleHubRequest.bind(runtime);
    try {
      await expect(
        request(PROTOCOL_METHODS.agentNodeModels, {}),
      ).resolves.toEqual(listing);
      await expect(
        request(PROTOCOL_METHODS.agentNodeSetDefaults, {
          model: "anthropic/claude-haiku-5-5",
          thinking_level: "high",
        }),
      ).resolves.toEqual({
        provider: "anthropic",
        model: "claude-haiku-5-5",
        thinking_level: "high",
      });
      expect(fakePi.setNodeDefaults).toHaveBeenCalledWith({
        provider: "anthropic",
        modelId: "claude-haiku-5-5",
        thinkingLevel: "high",
      });
      await expect(
        request(PROTOCOL_METHODS.agentNodeSetDefaults, { model: "no-slash" }),
      ).rejects.toThrow(/provider\/model-id/);
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });
});

describe("global memory injection", () => {
  it("formats Global Memory for Pi's system prompt and emits nothing when empty", () => {
    expect(systemPromptForGlobalMemory([])).toBeUndefined();
    const units: MemoryUnit[] = [
      {
        id: "fail-fast",
        scope: "global",
        content: "Prefer Fail-Fast over silent fallbacks.",
        sources: [
          {
            event_id: "ev-1",
            stated_at: "2026-01-01T00:00:00.000Z",
            quote: "Fail-Fast",
          },
        ],
        supersedes: [],
      },
    ];
    const prompt = systemPromptForGlobalMemory(units);
    expect(prompt).toHaveLength(1);
    expect(prompt?.[0]).toContain("# PiNest Global Memory");
    expect(prompt?.[0]).toContain("Prefer Fail-Fast over silent fallbacks.");
  });
});

describe("ApprovalGate", () => {
  it("auto-approves safe commands, rejects release commands, and escalates supervised prompts", async () => {
    const recorded: Array<{ decision: string; decided_by: string }> = [];
    const uiRequests: Array<{ session_id: string; request_id: string }> = [];

    const gate = new ApprovalGate({
      policy: () => ({ mode: "auto_safe", allow: [] }),
      notifyUi: (req) => uiRequests.push(req),
      recordDecision: async (_sid, p) => {
        recorded.push({ decision: p.decision, decided_by: p.decided_by });
      },
    });

    const safe = await gate.handle("s1", {
      request_id: "r1",
      tool_name: "bash",
      title: "pnpm test",
      command: "pnpm test",
      options: [],
    });
    expect(safe).toBe("allow_once");

    const blocked = await gate.handle("s1", {
      request_id: "r2",
      tool_name: "bash",
      title: "git push",
      command: "git push origin main",
      options: [],
    });
    expect(blocked).toBe("reject_once");

    const pendingPromise = gate.handle("s1", {
      request_id: "r3",
      tool_name: "bash",
      title: "sh -c 'git push'",
      command: "sh -c 'git push'",
      options: [],
    });
    expect(uiRequests).toHaveLength(1);
    gate.respond("s1", "r3", "allow_once");
    expect(await pendingPromise).toBe("allow_once");
    expect(recorded).toEqual([
      { decision: "allow", decided_by: "gate" },
      { decision: "reject", decided_by: "gate" },
      { decision: "allow", decided_by: "user" },
    ]);
  });
});

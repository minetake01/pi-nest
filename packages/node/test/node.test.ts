import { describe, expect, it } from "vitest";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { MemoryUnit } from "@pi-nest/shared";
import {
  ApprovalGate,
  PiRuntime,
  systemPromptForGlobalMemory,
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

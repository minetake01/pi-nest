import { describe, expect, it } from "vitest";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { MemoryUnit } from "@pi-nest/shared";
import { ApprovalGate, syncHarnessAgentsMd } from "../src/index.js";

const SAMPLE_UNITS: MemoryUnit[] = [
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

describe("syncHarnessAgentsMd", () => {
  it("supports manage, import_and_manage, and idempotent append_ref modes", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-agents-md-"));
    try {
      const dshPath = join(dir, "dsh-AGENTS.md");
      await writeFile(dshPath, "# Existing Manual Rule\nKeep commits small.\n", "utf8");

      const imported = await syncHarnessAgentsMd({
        harness: "dsh",
        mode: "import_and_manage",
        targetPath: dshPath,
        units: SAMPLE_UNITS,
        homeDir: dir,
      });
      expect(imported.imported_existing).toContain("Keep commits small.");
      expect(await readFile(dshPath, "utf8")).toContain("Prefer Fail-Fast");

      const claudePath = join(dir, "CLAUDE.md");
      await writeFile(claudePath, "# My Claude Rules\n", "utf8");
      await syncHarnessAgentsMd({
        harness: "claude",
        mode: "append_ref",
        targetPath: claudePath,
        units: SAMPLE_UNITS,
        homeDir: dir,
      });
      await syncHarnessAgentsMd({
        harness: "claude",
        mode: "append_ref",
        targetPath: claudePath,
        units: SAMPLE_UNITS,
        homeDir: dir,
      });
      const claudeContent = await readFile(claudePath, "utf8");
      expect(claudeContent).toContain("# My Claude Rules");
      expect(claudeContent.match(/@~\/\.pi-nest\/global-memory\.md/g)?.length).toBe(1);
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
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

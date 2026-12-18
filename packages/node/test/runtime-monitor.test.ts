import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BlobMemoryProvider } from "@pi-nest/memory";
import {
  PROTOCOL_METHODS,
  type CanonicalEvent,
  type MemoryUnit,
} from "@pi-nest/shared";
import {
  NodeRuntime,
  type NodeConfig,
  type PiSessionHandle,
  type PiRuntime,
} from "../src/index.js";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function waitFor(
  check: () => boolean,
  timeoutMs = 2_000,
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (!check()) {
    if (Date.now() >= deadline) {
      throw new Error("timed out waiting for condition");
    }
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

describe("NodeRuntime Session Monitor wiring", () => {
  it("starts after the prompt is sent and steers only verified project memory", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-runtime-monitor-"));
    await writeFile(join(dir, "README.md"), "A small test workspace.");
    let releasePrompt!: () => void;
    const pendingPrompt = new Promise<{ stopReason: string }>((resolve) => {
      releasePrompt = () => resolve({ stopReason: "stop" });
    });
    const steered: string[] = [];
    const handle: PiSessionHandle = {
      canSteer: true,
      configOptions: [],
      availableCommands: [],
      prompt: async () => pendingPrompt,
      steer: async (text) => {
        steered.push(text);
        return { accepted: true, delivered: "steer" };
      },
      cancel: async () => undefined,
      setConfigOption: async () => [],
      close: async () => undefined,
    };
    const fakePi = {
      spawnSession: vi.fn(async () => handle),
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
      sessionMonitor: {
        type: "llm",
        baseUrl: "https://monitor.test/v1",
        model: "monitor-model",
        apiKey: "monitor-key",
        intervalMs: 1_000,
      },
    };
    const runtime = new NodeRuntime({
      config,
      pi: fakePi,
      logger: () => undefined,
    });
    const recorded: CanonicalEvent[] = [];
    vi.spyOn(runtime.client, "appendEvent").mockImplementation(async (event) => {
      recorded.push(event);
    });
    const memory: MemoryUnit = {
      id: "u1",
      scope: "project:p1",
      content: "The frontend is written in Rune.",
      sources: [
        {
          event_id: "source-event",
          stated_at: "2026-12-18T00:00:00.000Z",
          quote: "The frontend is written in Rune.",
        },
      ],
      supersedes: [],
    };
    vi.spyOn(BlobMemoryProvider.prototype, "getGlobalCore").mockResolvedValue([]);
    const query = vi
      .spyOn(BlobMemoryProvider.prototype, "query")
      .mockResolvedValue([memory]);
    let sawWorkspace = false;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
        expect(String(url)).toBe("https://monitor.test/v1/chat/completions");
        const body = JSON.parse(String(init?.body)) as {
          messages: Array<{ content: string }>;
        };
        const context = JSON.parse(body.messages[1]!.content) as {
          workspace: { files: Record<string, string> } | null;
        };
        sawWorkspace =
          context.workspace?.files["README.md"] === "A small test workspace.";
        return new Response(
          JSON.stringify({
            choices: [
              {
                message: {
                  content: JSON.stringify({
                    excerpts: [
                      { unit_id: "u1", quote: "The frontend is written in Rune." },
                    ],
                  }),
                },
              },
            ],
          }),
          { status: 200, headers: { "content-type": "application/json" } },
        );
      }),
    );
    const request = (
      runtime as unknown as {
        handleHubRequest(
          method: string,
          params: Record<string, unknown>,
        ): Promise<unknown>;
      }
    ).handleHubRequest.bind(runtime);

    try {
      const created = (await request(PROTOCOL_METHODS.agentSessionCreate, {
        cwd: dir,
        project_id: "p1",
      })) as { session_id: string };
      const prompt = request(PROTOCOL_METHODS.agentSessionPrompt, {
        session_id: created.session_id,
        blocks: [{ type: "text", text: "Build the frontend." }],
      });
      await waitFor(() => steered.length === 1);
      expect(sawWorkspace).toBe(true);
      expect(query).toHaveBeenCalledWith(
        expect.objectContaining({ scopes: ["project:p1"] }),
      );
      expect(steered[0]).toContain("[PiNest Memory]");
      expect(steered[0]).toContain("- The frontend is written in Rune.");

      await waitFor(() =>
        recorded.some(
          (event) =>
            event.kind === "observer_note" &&
            (event.payload as { session_monitor?: unknown }).session_monitor !==
              undefined,
        ),
      );
      const note = recorded.find(
        (event) =>
          event.kind === "observer_note" &&
          (event.payload as { session_monitor?: unknown }).session_monitor !==
            undefined,
      )!;
      const user = recorded.find((event) => event.kind === "user_message")!;
      expect(note.payload).toMatchObject({
        mode: "active",
        delivered: "steer",
        unit_ids: ["u1"],
        evidence: [{ event_id: "source-event" }],
        target_event_id: user.event_id,
        session_monitor: {
          phase: "initial",
          model_type: "llm",
          model: "monitor-model",
        },
      });
      expect(note.actor).toBe("observer");

      releasePrompt();
      await expect(prompt).resolves.toEqual({ stop_reason: "stop" });
    } finally {
      await runtime.stop();
      await rm(dir, { recursive: true, force: true });
    }
  });
});

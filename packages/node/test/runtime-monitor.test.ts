import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BlobMemoryProvider } from "@pi-nest/memory";
import {
  PROTOCOL_METHODS,
  type CanonicalEvent,
  type MemoryUnit,
  type SessionConfigOption,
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

function timestampForTest(second: number): string {
  return new Date(Date.UTC(2026, 0, 1, 0, 0, second)).toISOString();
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
          (event) => event.kind === "session_monitor_note",
        ),
      );
      const note = recorded.find(
        (event) => event.kind === "session_monitor_note",
      )!;
      const user = recorded.find((event) => event.kind === "user_message")!;
      expect(note.payload).toMatchObject({
        phase: "initial",
        model_type: "llm",
        model: "monitor-model",
        unit_ids: ["u1"],
        target_event_id: user.event_id,
      });
      expect(note.payload).not.toHaveProperty("evidence");
      expect(note.actor).toBe("monitor");

      releasePrompt();
      await expect(prompt).resolves.toEqual({ stop_reason: "stop" });
    } finally {
      await runtime.stop();
      await rm(dir, { recursive: true, force: true });
    }
  });
  it("reopens a session owned by this node on its first prompt after restart", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-runtime-resume-"));
    const handle: PiSessionHandle = {
      canSteer: true,
      configOptions: [{ id: "model", category: "model", name: "Model", current_value: "test/model", options: [] }],
      availableCommands: [],
      prompt: async () => ({ stopReason: "stop" }),
      steer: async () => ({ accepted: true, delivered: "steer" }),
      cancel: async () => undefined,
      setConfigOption: async () => [],
      close: async () => undefined,
    };
    const spawnSession = vi.fn(async () => handle);
    const fakePi = { spawnSession } as unknown as PiRuntime;
    const config: NodeConfig = {
      hubUrl: "http://hub.invalid",
      hubToken: "node-token",
      nodeId: "test-node",
      hostOs: "windows",
      stateDir: join(dir, "state"),
      agentDir: join(dir, "agent"),
      approvalMode: "auto_safe",
      guardAllow: [],
      sessionMonitor: null,
    };
    const runtime = new NodeRuntime({ config, pi: fakePi, logger: () => undefined });
    const metadataEvent: CanonicalEvent = {
      event_id: "meta-event",
      session_id: "session-existing",
      parent_session_id: null,
      ts: timestampForTest(0),
      actor: "system",
      kind: "session_meta",
      payload: { cwd: dir, model: "test/model", git_branch: "main" },
      meta: { node_id: "test-node", host_os: "windows", project_id: "p1", git_head: null },
      seq: 1,
    };
    vi.spyOn(runtime.client, "readEvents").mockImplementation(async (query) =>
      query.kinds?.includes("user_message")
        ? [
            {
              event_id: "user-event",
              session_id: "session-existing",
              parent_session_id: null,
              ts: timestampForTest(1),
              actor: "user",
              kind: "user_message",
              payload: { text: "earlier work" },
              meta: {
                node_id: "test-node",
                host_os: "windows",
                project_id: "p1",
                git_head: null,
              },
              seq: 2,
            },
          ]
        : [metadataEvent],
    );
    const recorded: CanonicalEvent[] = [];
    vi.spyOn(runtime.client, "appendEvent").mockImplementation(async (event) => {
      recorded.push(event);
    });
    vi.spyOn(BlobMemoryProvider.prototype, "getGlobalCore").mockResolvedValue([]);
    const request = (
      runtime as unknown as {
        handleHubRequest(method: string, params: Record<string, unknown>): Promise<unknown>;
      }
    ).handleHubRequest.bind(runtime);
    try {
      await expect(
        request(PROTOCOL_METHODS.agentSessionPrompt, {
          session_id: "session-existing",
          blocks: [{ type: "text", text: "continue the work" }],
        }),
      ).resolves.toEqual({ stop_reason: "stop" });
      expect(spawnSession).toHaveBeenCalledWith(
        expect.objectContaining({
          sessionId: "session-existing",
          cwd: dir,
          resume: true,
        }),
      );
      expect(recorded.map((event) => event.kind)).toContain("user_message");
      expect(recorded.map((event) => event.kind)).not.toContain("session_meta");
    } finally {
      await runtime.stop();
      await rm(dir, { recursive: true, force: true });
    }
  });

  it("restores model and thinking chosen before the first prompt after a node restart", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-runtime-options-"));
    const makeHandle = () => {
      const configOptions: SessionConfigOption[] = [
        {
          id: "model",
          category: "model",
          name: "Model",
          current_value: "provider/initial",
          options: [],
        },
        {
          id: "thought_level",
          category: "thought_level",
          name: "Thinking",
          current_value: "medium",
          options: [],
        },
      ];
      const handle: PiSessionHandle = {
        canSteer: true,
        configOptions,
        availableCommands: [],
        prompt: async () => ({ stopReason: "stop" }),
        steer: async () => ({ accepted: true, delivered: "steer" }),
        cancel: async () => undefined,
        setConfigOption: async (id, value) => {
          const option = configOptions.find((item) => item.id === id);
          if (option !== undefined) option.current_value = value;
          return configOptions;
        },
        close: async () => undefined,
      };
      return { handle, configOptions };
    };
    const config: NodeConfig = {
      hubUrl: "http://hub.invalid",
      hubToken: "node-token",
      nodeId: "test-node",
      hostOs: "windows",
      stateDir: join(dir, "state"),
      agentDir: join(dir, "agent"),
      approvalMode: "auto_safe",
      guardAllow: [],
      sessionMonitor: null,
    };
    const firstHandle = makeHandle();
    const firstPi = {
      spawnSession: vi.fn(async () => firstHandle.handle),
    } as unknown as PiRuntime;
    const first = new NodeRuntime({ config, pi: firstPi, logger: () => undefined });
    vi.spyOn(first.client, "appendEvent").mockResolvedValue();
    vi.spyOn(BlobMemoryProvider.prototype, "getGlobalCore").mockResolvedValue([]);
    const firstRequest = (
      first as unknown as {
        handleHubRequest(method: string, params: Record<string, unknown>): Promise<unknown>;
      }
    ).handleHubRequest.bind(first);
    const created = (await firstRequest(PROTOCOL_METHODS.agentSessionCreate, {
      cwd: dir,
      project_id: "p1",
    })) as { session_id: string };
    await firstRequest(PROTOCOL_METHODS.agentSessionSetConfig, {
      session_id: created.session_id,
      config_id: "model",
      value: "provider/chosen",
    });
    await firstRequest(PROTOCOL_METHODS.agentSessionSetConfig, {
      session_id: created.session_id,
      config_id: "thought_level",
      value: "high",
    });
    await first.stop();

    const secondHandle = makeHandle();
    const secondSpawn = vi.fn(async () => secondHandle.handle);
    const secondPi = { spawnSession: secondSpawn } as unknown as PiRuntime;
    const second = new NodeRuntime({ config, pi: secondPi, logger: () => undefined });
    vi.spyOn(second.client, "appendEvent").mockResolvedValue();
    vi.spyOn(second.client, "readEvents").mockImplementation(async (query) =>
      query.kinds?.includes("user_message")
        ? []
        : [
            {
              event_id: "meta-event",
              session_id: created.session_id,
              parent_session_id: null,
              ts: timestampForTest(0),
              actor: "system",
              kind: "session_meta",
              payload: { cwd: dir },
              meta: {
                node_id: "test-node",
                host_os: "windows",
                project_id: "p1",
                git_head: null,
              },
              seq: 1,
            } as CanonicalEvent,
          ],
    );
    vi.spyOn(BlobMemoryProvider.prototype, "getGlobalCore").mockResolvedValue([]);
    const secondRequest = (
      second as unknown as {
        handleHubRequest(method: string, params: Record<string, unknown>): Promise<unknown>;
      }
    ).handleHubRequest.bind(second);
    try {
      await expect(
        secondRequest(PROTOCOL_METHODS.agentSessionPrompt, {
          session_id: created.session_id,
          blocks: [{ type: "text", text: "first prompt after restart" }],
        }),
      ).resolves.toEqual({ stop_reason: "stop" });
      expect(secondSpawn).toHaveBeenCalledWith(
        expect.objectContaining({
          sessionId: created.session_id,
          model: "provider/chosen",
          thinkingLevel: "high",
          resume: false,
        }),
      );
    } finally {
      await second.stop();
      await rm(dir, { recursive: true, force: true });
    }
  });

});

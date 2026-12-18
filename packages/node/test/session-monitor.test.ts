import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import type {
  MemoryProvider,
  MemoryQuery,
  MemoryUnit,
} from "@pi-nest/shared";
import {
  loadSessionMonitorConfig,
  type SessionMonitorConfig,
} from "../src/config.js";
import {
  renderSupplement,
  requestSupplementPlan,
  validateExtractionPlan,
  type MonitorMemoryCandidate,
  type MonitorModelContext,
} from "../src/session-monitor-model.js";
import {
  SessionMonitor,
  type SessionMonitorDelivery,
} from "../src/session-monitor.js";
import { readWorkspaceSnapshot } from "../src/workspace-read.js";

const temporary: string[] = [];

afterEach(async () => {
  await Promise.all(
    temporary.splice(0).map((path) => rm(path, { recursive: true, force: true })),
  );
});

function unit(id: string, content: string): MemoryUnit {
  return {
    id,
    scope: "project:p1",
    content,
    sources: [
      {
        event_id: `event-${id}`,
        stated_at: "2026-12-18T00:00:00.000Z",
        quote: content,
      },
    ],
    supersedes: [],
  };
}

function candidate(value: MemoryUnit): MonitorMemoryCandidate {
  return { unit_id: value.id, scope: value.scope, content: value.content };
}

function config(
  type: SessionMonitorConfig["type"],
): SessionMonitorConfig {
  return {
    type,
    baseUrl: "https://monitor.test/v1",
    model: type === "llm" ? "normal-model" : "decision-model",
    apiKey: "test-key",
    intervalMs: 15,
  };
}

function context(candidates: MonitorMemoryCandidate[]): MonitorModelContext {
  return {
    phase: "periodic",
    user_request: "Change the packaging setup.",
    thought: "The build config may not match the requested packaging.",
    recent_tools: [{ name: "read", title: "Read package.json" }],
    workspace: {
      root: "project",
      entries: ["package.json", "packages/"],
      files: { "package.json": "{\"name\":\"example\"}" },
      git_branch: "main",
      git_head: "abc123",
    },
    candidates,
  };
}

function response(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), {
    status,
    headers: { "content-type": "application/json" },
  });
}

function chatResponse(content: string): Response {
  return response({ choices: [{ message: { content } }] });
}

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

describe("Session Monitor configuration", () => {
  it("is disabled without a type and rejects a partial enabled profile", () => {
    expect(loadSessionMonitorConfig({})).toBeNull();
    expect(() =>
      loadSessionMonitorConfig({
        PI_NEST_SESSION_MONITOR_TYPE: "llm",
        PI_NEST_SESSION_MONITOR_BASE_URL: "https://example.test/v1",
      }),
    ).toThrow(/MODEL is required/u);
    expect(() =>
      loadSessionMonitorConfig({
        PI_NEST_SESSION_MONITOR_TYPE: "unknown",
      }),
    ).toThrow(/must be "llm" or "decision"/u);
  });

  it("normalizes the base URL and uses a separator-independent interval", () => {
    const loaded = loadSessionMonitorConfig({
      PI_NEST_SESSION_MONITOR_TYPE: "decision",
      PI_NEST_SESSION_MONITOR_BASE_URL: "https://example.test/v1/",
      PI_NEST_SESSION_MONITOR_MODEL: "decision-model",
      PI_NEST_SESSION_MONITOR_API_KEY: "secret",
      PI_NEST_SESSION_MONITOR_INTERVAL_MS: "5000",
    });
    expect(loaded).toEqual({
      type: "decision",
      baseUrl: "https://example.test/v1",
      model: "decision-model",
      apiKey: "secret",
      intervalMs: 5_000,
    });
  });
});

describe("Session Monitor OpenAI-compatible model interfaces", () => {
  it("uses Chat Completions and accepts only exact memory excerpts", async () => {
    const memory = candidate(
      unit("u1", "Run pnpm build before tests.\nKeep API keys out of config."),
    );
    const fetchMock = vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
      expect(String(url)).toBe("https://monitor.test/v1/chat/completions");
      expect(new Headers(init?.headers).get("authorization")).toBe(
        "Bearer test-key",
      );
      const body = JSON.parse(String(init?.body)) as {
        model: string;
        messages: Array<{ role: string; content: string }>;
      };
      expect(body.model).toBe("normal-model");
      expect(body.messages[0]?.role).toBe("system");
      expect(body.messages[0]?.content).toContain("exact");
      expect(body.messages[1]?.content).toContain("Run pnpm build before tests.");
      return chatResponse(
        JSON.stringify({
          excerpts: [
            { unit_id: "u1", quote: "Keep API keys out of config." },
          ],
        }),
      );
    });
    const plan = await requestSupplementPlan(
      config("llm"),
      context([memory]),
      { fetch: fetchMock as unknown as typeof fetch },
    );
    expect(plan.selections).toEqual([
      { unit_id: "u1", quote: "Keep API keys out of config." },
    ]);
    expect(renderSupplement(plan.selections, [memory])).toContain(
      "- Keep API keys out of config.",
    );
    expect(renderSupplement(plan.selections, [memory])).toContain(
      "Sources: u1",
    );
  });

  it("rejects a paraphrase or a quote that crosses candidate boundaries", () => {
    const candidates = [
      candidate(unit("u1", "Run pnpm build before tests.")),
      candidate(unit("u2", "Run pnpm test before release.")),
    ];
    expect(() =>
      validateExtractionPlan(
        { excerpts: [{ unit_id: "u1", quote: "Build first, then test." }] },
        candidates,
      ),
    ).toThrow(/not an exact substring/u);
    expect(() =>
      validateExtractionPlan(
        { excerpts: [{ unit_id: "u2", quote: "Run pnpm build before tests." }] },
        candidates,
      ),
    ).toThrow(/not an exact substring/u);
  });

  it("uses OpenAI Decisions as a typed choice and never asks for generated text", async () => {
    const memory = candidate(unit("u1", "The GUI uses Rune, not React."));
    const fetchMock = vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
      expect(String(url)).toBe("https://monitor.test/v1/decisions");
      expect(new Headers(init?.headers).get("authorization")).toBe(
        "Bearer test-key",
      );
      const body = JSON.parse(String(init?.body)) as {
        model: string;
        input: string;
        questions: Array<{
          type: string;
          name: string;
          choices: Array<{ value: string; description: string }>;
        }>;
      };
      expect(body.model).toBe("decision-model");
      expect(body.questions).toHaveLength(1);
      expect(body.questions[0]?.type).toBe("choice");
      expect(body.questions[0]?.choices.map((choice) => choice.value)).toEqual([
        "none",
        "m1",
      ]);
      expect(body.input).toContain("The GUI uses Rune, not React.");
      return response({
        answers: [
          {
            type: "choice",
            name: "supplement",
            choice: "m1",
            probabilities: [],
            confidence: 0.81,
          },
        ],
      });
    });
    const plan = await requestSupplementPlan(
      config("decision"),
      context([memory]),
      { fetch: fetchMock as unknown as typeof fetch },
    );
    expect(plan).toEqual({
      selections: [{ unit_id: "u1", quote: "The GUI uses Rune, not React." }],
      confidence: 0.81,
    });
  });

  it("abstains on the Decisions none option", async () => {
    const fetchMock = vi.fn(async () =>
      response({
        answers: [{ type: "choice", name: "supplement", choice: "none" }],
      }),
    );
    const plan = await requestSupplementPlan(
      config("decision"),
      context([candidate(unit("u1", "Unrelated memory."))]),
      { fetch: fetchMock as unknown as typeof fetch },
    );
    expect(plan.selections).toEqual([]);
  });
});

describe("SessionMonitor cadence and grounding", () => {
  it("runs immediately and periodically while a turn is active, never blocking the prompt", async () => {
    const units = [
      unit("u1", "Use the existing build script."),
      unit("u2", "The GUI is written in Rune."),
    ];
    let thought = "";
    let workspaceReads = 0;
    const deliveries: SessionMonitorDelivery[] = [];
    const fetchMock = vi.fn(
      async (_url: string | URL | Request, init?: RequestInit) => {
        const body = JSON.parse(String(init?.body)) as {
          messages: Array<{ content: string }>;
        };
        const view = JSON.parse(body.messages[1]!.content) as {
          candidates: MonitorMemoryCandidate[];
        };
        const first = view.candidates[0]!;
        return chatResponse(
          JSON.stringify({
            excerpts: [{ unit_id: first.unit_id, quote: first.content }],
          }),
        );
      },
    );
    const memory: MemoryProvider = {
      getGlobalCore: async () => [],
      listActive: async () => units,
      query: async (_params: MemoryQuery) => units,
      getById: async () => null,
      applyPatch: async () => ({ patch_id: "unused", applied: false }),
    };
    const monitor = new SessionMonitor({
      config: { ...config("llm"), intervalMs: 15 },
      memory,
      readProjectId: () => "p1",
      readTurn: () => ({ thought, tools: [] }),
      readWorkspace: async () => {
        workspaceReads += 1;
        return {
          root: "project",
          entries: ["package.json"],
          files: {},
          git_branch: "main",
          git_head: "abc123",
        };
      },
      deliver: async (delivery) => {
        deliveries.push(delivery);
        return true;
      },
      fetch: fetchMock as unknown as typeof fetch,
      candidateLimit: 1,
      logger: () => undefined,
    });

    const turnId = monitor.startTurn({
      prompt: "Build this project",
      userEventId: "user-event",
    });
    expect(turnId).toBe(1);
    await waitFor(() => deliveries.length === 1);
    expect(deliveries[0]).toMatchObject({
      phase: "initial",
      unit_ids: ["u1"],
      target_event_id: "user-event",
      model_type: "llm",
      model: "normal-model",
    });
    expect(deliveries[0]?.content).toContain("- Use the existing build script.");

    thought = "I need to inspect the frontend now.";
    await waitFor(() => deliveries.length === 2);
    expect(deliveries[1]).toMatchObject({ phase: "periodic", unit_ids: ["u2"] });
    expect(workspaceReads).toBeGreaterThanOrEqual(2);

    thought = "Still thinking about the same frontend.";
    await new Promise((resolve) => setTimeout(resolve, 60));
    expect(deliveries).toHaveLength(2);
    expect(fetchMock).toHaveBeenCalledTimes(2);

    monitor.endTurn();
    thought = "A new thought after the turn ended.";
    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(deliveries).toHaveLength(2);
  });

  it("does not inject a result that arrives after the turn ended", async () => {
    let release!: (value: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      release = resolve;
    });
    const fetchMock = vi.fn(async () => pending);
    const memory: MemoryProvider = {
      getGlobalCore: async () => [],
      listActive: async () => [],
      query: async () => [unit("u1", "Exact memory.")],
      getById: async () => null,
      applyPatch: async () => ({ patch_id: "unused", applied: false }),
    };
    const deliver = vi.fn(async () => true);
    const monitor = new SessionMonitor({
      config: config("llm"),
      memory,
      readProjectId: () => "p1",
      readTurn: () => ({ thought: "", tools: [] }),
      readWorkspace: async () => null,
      deliver,
      fetch: fetchMock as unknown as typeof fetch,
      logger: () => undefined,
    });
    monitor.startTurn({ prompt: "Continue" });
    await waitFor(() => fetchMock.mock.calls.length === 1);
    monitor.endTurn();
    release(
      chatResponse(
        JSON.stringify({
          excerpts: [{ unit_id: "u1", quote: "Exact memory." }],
        }),
      ),
    );
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(deliver).not.toHaveBeenCalled();
  });
});

describe("Session Monitor workspace view", () => {
  it("is bounded to directory names and a known-text allowlist", async () => {
    const cwd = await mkdtemp(join(tmpdir(), "pinest-monitor-workspace-"));
    temporary.push(cwd);
    await mkdir(join(cwd, "src"));
    await writeFile(join(cwd, "README.md"), "Visible readme text");
    await writeFile(join(cwd, "package.json"), "{\"name\":\"visible\"}");
    await writeFile(join(cwd, ".env"), "SECRET=must-not-appear");
    const snapshot = await readWorkspaceSnapshot(cwd, {
      branch: "main",
      head: "abc123",
    });
    expect(snapshot.entries).toContain("README.md");
    expect(snapshot.entries).toContain("src/");
    expect(snapshot.entries).toContain(".env");
    expect(snapshot.files).toHaveProperty("README.md", "Visible readme text");
    expect(snapshot.files).toHaveProperty("package.json");
    expect(JSON.stringify(snapshot.files)).not.toContain("SECRET");
    expect(snapshot.git_branch).toBe("main");
    expect(snapshot.git_head).toBe("abc123");
  });
});

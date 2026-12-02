import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  type CanonicalEvent,
  type PiSessionEntry,
} from "@pi-nest/shared";
import {
  Hub,
  HubServer,
  LocalFsBlobStore,
  SqliteHubDatabase,
  StaticBearerTokenVerifier,
} from "@pi-nest/hub";
import { SessionRuntime } from "../src/sessions.js";
import { selectionOf } from "../src/sessions.js";
import type { SessionHostConfig } from "../src/host-config.js";
import type { HarnessHostOptions } from "../src/health.js";

const directories: string[] = [];

afterEach(async () => {
  await Promise.all(
    directories.splice(0).map((directory) =>
      rm(directory, { recursive: true, force: true }),
    ),
  );
});

async function tempDir(prefix: string): Promise<string> {
  const directory = await mkdtemp(join(tmpdir(), prefix));
  directories.push(directory);
  return directory;
}

function thinkingChangeEntry(
  id: string,
  parentId: string | null,
  timestamp: string,
  level: string,
): PiSessionEntry {
  return {
    type: "thinking_level_change",
    id,
    parentId,
    timestamp,
    thinkingLevel: level,
  };
}

/** The latest model_change / thinking_level_change on a branch. */
describe("selectionOf", () => {
  it("returns the latest selection on the branch", () => {
    const entries = [
      thinkingChangeEntry("e1", null, "2026-01-01T00:00:00.000Z", "low"),
      {
        type: "model_change",
        id: "e2",
        parentId: "e1",
        timestamp: "2026-01-01T00:00:01.000Z",
        provider: "openai",
        modelId: "test",
      },
      thinkingChangeEntry("e3", "e2", "2026-01-01T00:00:02.000Z", "high"),
    ] as never as PiSessionEntry[];
    expect(selectionOf(entries as never)).toEqual({
      provider: "openai",
      modelId: "test",
      thinkingLevel: "high",
    });
  });

  it("returns undefined when the branch has no selection", () => {
    expect(selectionOf([])).toBeUndefined();
    expect(
      selectionOf([
        thinkingChangeEntry("e1", null, "2026-01-01T00:00:00.000Z", "low"),
      ] as never),
    ).toBeUndefined();
  });
});

describe("session model operations", () => {
  it("fails fast while a turn is running", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({
        cwd: await tempDir("pi-nest-models-"),
        projectId: null,
        generation: 1,
      });
      session.running = true;
      await expect(
        handle.runtime.setSessionConfigOption({
          sessionId: session.sessionId,
          configId: "pi-nest/thought_level",
          value: "high",
        }),
      ).rejects.toThrow(/running/);
      await handle.runtime.close(session.sessionId);
    } finally {
      await handle.stop();
    }
  });

  it("composes config options from the live session", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({
        cwd: await tempDir("pi-nest-options-"),
        projectId: null,
        generation: 1,
      });
      const options = handle.runtime.sessionConfigOptions(session.sessionId);
      const model = options.find((option) => option.id === "pi-nest/model");
      const thought = options.find(
        (option) => option.id === "pi-nest/thought_level",
      );
      expect(model).toBeDefined();
      expect(thought).toBeDefined();
      // No credentials in this fixture, so the model list is empty; the
      // thought-level list still comes from the live agent.
      expect(model?.options).toEqual([]);
      expect(thought?.options.length).toBeGreaterThan(0);
      expect(typeof thought?.currentValue).toBe("string");
      await handle.runtime.close(session.sessionId);
    } finally {
      await handle.stop();
    }
  });

  it("rejects an unknown config option", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({
        cwd: await tempDir("pi-nest-unknown-"),
        projectId: null,
        generation: 1,
      });
      await expect(
        handle.runtime.setSessionConfigOption({
          sessionId: session.sessionId,
          configId: "pi-nest/unknown",
          value: "x",
        }),
      ).rejects.toThrow(/unknown config option/);
      await handle.runtime.close(session.sessionId);
    } finally {
      await handle.stop();
    }
  });

  it("writes node defaults through the injected settings backend", async () => {
    const handle = await fixture();
    try {
      const applied = await handle.runtime.setNodeDefaults({
        provider: "opencode-go",
        modelId: "deepseek-v4.1",
        thinkingLevel: "high",
      });
      expect(applied).toEqual({
        provider: "opencode-go",
        model: "deepseek-v4.1",
        thinking_level: "high",
      });
 expect(handle.runtime.nodeDefaults()).toEqual({
        provider: "opencode-go",
        model: "deepseek-v4.1",
        thinking_level: "high",
      });
    } finally {
      await handle.stop();
    }
  });
});

interface FixtureHandle {
  runtime: SessionRuntime;
  stop(): Promise<void>;
}

async function fixture(): Promise<FixtureHandle> {
  const hubDirectory = await tempDir("pi-nest-hub-");
  const nodeDirectory = await tempDir("pi-nest-node-");
  const database = new SqliteHubDatabase(":memory:");
  const hub = await Hub.open({
    database,
    blobs: new LocalFsBlobStore(join(hubDirectory, "blobs")),
  });
  const server = new HubServer({
    hub,
    verifier: new StaticBearerTokenVerifier([
      {
        token: "node-token",
        subject: "node-a",
        scopes: ["hub:node", "hub:read", "hub:write"],
      },
    ]),
    host: "127.0.0.1",
    port: 0,
  });
  const address = await server.start();
  const baseUrl = `http://${address.host}:${address.port}`;
  const headers = { Authorization: "Bearer node-token" };

  const config: SessionHostConfig = {
    nodeId: "node-a",
    hostOs: "linux",
    agentDir: join(nodeDirectory, "agent"),
    blobThresholdBytes: 256 * 1024,
    outboxMaxAttempts: 3,
    outboxBaseDelayMs: 10,
  };
  const hostOptions: HarnessHostOptions = {
    observerMode: "shadow",
    observerGateModel: null,
    observerModel: null,
  };
  const runtime = new SessionRuntime({
    config,
    hostOptions,
    reader: {
      async readEvents(params: { session_id?: string; limit?: number }) {
        const query = new URLSearchParams();
        if (params.session_id !== undefined) {
          query.set("session_id", params.session_id);
        }
        query.set("limit", String(params.limit ?? 1000));
        const response = await fetch(`${baseUrl}/api/events?${query}`, { headers });
        const body = (await response.json()) as { events?: CanonicalEvent[] };
        return body.events ?? [];
      },
    } as never,
    writer: {
      async appendEvent(event: CanonicalEvent) {
        const response = await fetch(`${baseUrl}/api/events`, {
          method: "POST",
          headers: { ...headers, "Content-Type": "application/json" },
          body: JSON.stringify(event),
        });
        if (!response.ok && response.status !== 409) {
          throw new Error(`appendEvent: HTTP ${response.status}`);
        }
      },
    } as never,
    blobs: {
      async putBlob(key: string, bytes: Uint8Array) {
        const response = await fetch(
          `${baseUrl}/api/blobs/${encodeURIComponent(key)}`,
          {
            method: "PUT",
            headers: { ...headers, "Content-Type": "application/json" },
            body: bytes,
          },
        );
        if (!response.ok) {
          throw new Error(`putBlob: HTTP ${response.status}`);
        }
      },
      async getBlob(key: string) {
        const response = await fetch(
          `${baseUrl}/api/blobs/${encodeURIComponent(key)}`,
          { headers },
        );
        if (!response.ok) {
          throw new Error(`getBlob: HTTP ${response.status}`);
        }
        return new Uint8Array(await response.arrayBuffer());
      },
    } as never,
    projects: {
      async resolve() {
        return {
          projectId: null,
          projectName: null,
          git: { head: null, branch: null, remote: null },
        };
      },
      async projectForPath(): Promise<string | null> {
        return null;
      },
      async projectForRemote(): Promise<string | null> {
        return null;
      },
      async remember(): Promise<void> {},
      knownProjects() {
        return [];
      },
    } as never,
    // The probe path loads this factory; it registers nothing, which is fine
    // because these tests do not probe.
    pluginFactoryFor: () => (async () => undefined) as never,
    memoryForSession: () => ({
      async getGlobalCore() {
        return [];
      },
      async query() {
        return [];
      },
      async getById() {
        return null;
      },
      async applyPatch() {
        throw new Error("memory writes are not part of the model tests");
      },
    }) as never,
    notify: {
      proxyEvent: () => undefined,
      needsHuman: () => undefined,
    },
    bindSessionToProject: async () => {},
    modelRuntime: {
      getAvailableSnapshot() {
        return [];
      },
      getModel() {
        return undefined;
      },
      hasConfiguredAuth() {
        return false;
      },
    } as never,
    resolveModel: (provider, modelId) => {
      throw new Error(
        `no model runtime in this fixture: ${provider}/${modelId}`,
      );
    },
    nodeModels: async () => ({
      models: [],
      providers: [],
      defaults: { provider: null, model: null, thinking_level: null },
    }),
    nodeDefaults: () => ({ provider: null, model: null, thinking_level: null }),
    setNodeDefaults: async (input) => {
      // The fake backend remembers what was written, as settings.json would.
      saved = input.thinkingLevel === undefined
        ? { provider: input.provider, modelId: input.modelId }
        : { provider: input.provider, modelId: input.modelId, thinkingLevel: input.thinkingLevel };
      return {
        provider: input.provider,
        model: input.modelId,
        thinking_level: input.thinkingLevel ?? null,
      };
    },
    availableModels: () => [],
  });
  let saved: {
    provider: string;
    modelId: string;
    thinkingLevel?: string;
  } | null = null;
  // nodeDefaults reads the fake backend too.
  (runtime as unknown as {
    deps: { nodeDefaults: () => unknown };
  }).deps.nodeDefaults = () =>
    saved === null
      ? { provider: null, model: null, thinking_level: null }
      : {
          provider: saved.provider,
          model: saved.modelId,
          thinking_level: saved.thinkingLevel ?? null,
        };
  return {
    runtime,
    async stop() {
      await server.stop();
      await hub.close();
    },
  };
}

import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  createCanonicalEvent,
  type PiSessionEntry,
} from "@pi-nest/shared";
import { LocalFsBlobStore } from "@pi-nest/hub";
import { SqliteHubDatabase } from "@pi-nest/hub";
import { Hub } from "@pi-nest/hub";
import { HubServer, StaticBearerTokenVerifier } from "@pi-nest/hub";
import type { PiNodeConfig } from "../src/config.js";
import { PiNodeRuntime } from "../src/runtime.js";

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

describe("pi-node runtime", () => {
  it("registers, probes the harness, and records a session entry point", async () => {
    const hubDirectory = await tempDir("pi-nest-hub-");
    const nodeDirectory = await tempDir("pi-nest-node-");
    const workspace = await tempDir("pi-nest-work-");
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
          subject: "node-test",
          scopes: ["hub:node", "hub:read", "hub:write"],
          node_id: "node-test",
        },
      ]),
      host: "127.0.0.1",
      port: 0,
      heartbeatIntervalMs: 500,
      heartbeatTimeoutMs: 5000,
    });
    const address = await server.start();

    const config: PiNodeConfig = {
      hubUrl: `http://${address.host}:${address.port}`,
      wsUrl: `ws://${address.host}:${address.port}/ws`,
      token: "node-token",
      nodeId: "gui-wrong",
      epoch: 1,
      hostOs: "linux",
      stateDir: nodeDirectory,
      agentDir: join(nodeDirectory, "agent"),
      harnessDir: null,
      harnessRevision: null,
      treatTmpAsEphemeral: false,
    scratchDir: join(nodeDirectory, "workspaces"),
      heartbeatIntervalMs: 500,
      blobThresholdBytes: 256 * 1024,
      outboxMaxAttempts: 3,
      outboxBaseDelayMs: 10,
      memoryBlobPrefix: "memory/v1",
      observerMode: "shadow",
      observerMaxSteers: 3,
      observerTimeoutMs: 8000,
      observerHistoryLimit: 20,
      observerMaxUnits: 10,
      observerMaxEvents: 10,
      observerModel: null,
      guardMode: "active",
      guardAllow: [],
    };

    const runtime = await PiNodeRuntime.create({
      config,
      logger: () => undefined,
    });
    try {
      await runtime.start();
      const session = await runtime.sessions.create({
        cwd: workspace,
        projectId: null,
        generation: 1,
      });
      await session.recorder.flush();

      // The token is bound to node-test, so the configured gui-wrong id must
      // be replaced before any session or recorder is created.
      expect(runtime.config.nodeId).toBe("node-test");
      const events = await hub.readEvents({
        session_id: session.sessionId,
      });
      expect(events.length).toBeGreaterThan(0);
      expect(events[0]).toMatchObject({
        kind: "session_meta",
        meta: { node_id: "node-test", generation: 1 },
      });
      await runtime.sessions.close(session.sessionId);

      // The probe must fail when a factory replaces the composed harness and
      // therefore drops the mandatory guard.
      runtime.sessions.setPluginFactoryFor(() => (pi) => {
        pi.on("tool_call", () => undefined);
      });
      await expect(
        runtime.sessions.probe(workspace, {
          tools: [],
          hooks: [],
          expectGuardBlock: true,
        }),
      ).rejects.toThrow(/guard/);
    } finally {
      await runtime.stop();
      await server.stop();
      await hub.close();
    }
  }, 30_000);

  it("restores a session from raw canonical entries on another node", async () => {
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
          subject: "node-test",
          scopes: ["hub:node", "hub:read", "hub:write"],
        },
      ]),
      host: "127.0.0.1",
      port: 0,
    });
    const address = await server.start();
    const cwd = await tempDir("pi-nest-restore-");

    const config: PiNodeConfig = {
      hubUrl: `http://${address.host}:${address.port}`,
      wsUrl: `ws://${address.host}:${address.port}/ws`,
      token: "node-token",
      nodeId: "node-b",
      epoch: 1,
      hostOs: "linux",
      stateDir: nodeDirectory,
      agentDir: join(nodeDirectory, "agent"),
      harnessDir: null,
      harnessRevision: null,
      treatTmpAsEphemeral: false,
    scratchDir: join(nodeDirectory, "workspaces"),
      heartbeatIntervalMs: 500,
      blobThresholdBytes: 256 * 1024,
      outboxMaxAttempts: 3,
      outboxBaseDelayMs: 10,
      memoryBlobPrefix: "memory/v1",
      observerMode: "shadow",
      observerMaxSteers: 3,
      observerTimeoutMs: 8000,
      observerHistoryLimit: 20,
      observerMaxUnits: 10,
      observerMaxEvents: 10,
      observerModel: null,
      guardMode: "active",
      guardAllow: [],
    };

    hub.nodes.register({
      node_id: "node-a",
      host_os: "linux",
      epoch: 1,
      projects: [{ project_id: "p1", local_path: cwd }],
    });
    await hub.bindSession("session-restore", "node-a", "p1", 1);
    hub.nodes.markOffline("node-a", 1);

    const assistant: PiSessionEntry = {
      type: "message",
      id: "entry-1",
      parentId: null,
      timestamp: "2026-01-01T00:00:01.000Z",
      message: {
        role: "assistant",
        content: [{ type: "text", text: "restored" }],
        api: "openai-completions",
        provider: "openai",
        model: "test",
        usage: {
          input: 1,
          output: 1,
          cacheRead: 0,
          cacheWrite: 0,
          totalTokens: 2,
          cost: {
            input: 0,
            output: 0,
            cacheRead: 0,
            cacheWrite: 0,
            total: 0,
          },
        },
        stopReason: "stop",
        timestamp: 1,
      },
    };
    await hub.appendEvent(
      createCanonicalEvent({
        session_id: "session-restore",
        actor: "system",
        kind: "session_meta",
        payload: {
          cwd,
          title: "restored",
          git_branch: null,
          generation: 1,
        },
        meta: {
          node_id: "node-a",
          host_os: "linux",
          project_id: "p1",
          git_head: null,
          generation: 1,
        },
        ts: "2026-01-01T00:00:00.000Z",
      }),
    );
    await hub.appendEvent(
      createCanonicalEvent({
        session_id: "session-restore",
        actor: "agent",
        kind: "entry",
        payload: {
          entry: assistant,
          blob: null,
          text: "restored",
          entry_id: assistant.id,
          entry_type: assistant.type,
          parent_id: assistant.parentId,
          timestamp: assistant.timestamp,
          evidence: [],
        },
        meta: {
          node_id: "node-a",
          host_os: "linux",
          project_id: "p1",
          git_head: null,
          generation: 1,
        },
        ts: assistant.timestamp,
      }),
    );

    const runtime = await PiNodeRuntime.create({
      config,
      logger: () => undefined,
    });
    try {
      await runtime.start();
      const claimed = await hub.claimSession(
        "session-restore",
        "node-b",
        1,
        "p1",
      );
      const loaded = await runtime.sessions.load({
        sessionId: "session-restore",
        cwd,
        generation: claimed.generation,
        replay: false,
        notify: async () => undefined,
      });
      expect(loaded.projectId).toBe("p1");
      expect(loaded.agent.messages).toHaveLength(1);
      await runtime.sessions.close("session-restore");
    } finally {
      await runtime.stop();
      await server.stop();
      await hub.close();
    }
  }, 30_000);

  it("injects a global core once and records the custom entry", async () => {
    const hubDirectory = await tempDir("pi-nest-hub-");
    const nodeDirectory = await tempDir("pi-nest-node-");
    const workspace = await tempDir("pi-nest-work-");
    const blobs = new LocalFsBlobStore(join(hubDirectory, "blobs"));
    const database = new SqliteHubDatabase(":memory:");
    const hub = await Hub.open({ database, blobs });
    const server = new HubServer({
      hub,
      verifier: new StaticBearerTokenVerifier([
        {
          token: "node-token",
          subject: "node-test",
          scopes: ["hub:node", "hub:read", "hub:write"],
        },
      ]),
      host: "127.0.0.1",
      port: 0,
      heartbeatIntervalMs: 500,
      heartbeatTimeoutMs: 5000,
    });
    const address = await server.start();

    const statedAt = "2026-01-01T00:00:00.000Z";
    await blobs.put(
      "memory/v1/scopes/global/state.json",
      Buffer.from(
        JSON.stringify({
          version: 2,
          scope: "global",
          revision: 1,
          updated_at: statedAt,
          units: [
            {
              unit: {
                id: "core-1",
                scope: "global",
                content: "Prefer explicit failures.",
                sources: [
                  {
                    event_id: "core-evidence",
                    stated_at: statedAt,
                    quote: "explicit failures",
                  },
                ],
                supersedes: [],
              },
              unit_time: statedAt,
              seq: 0,
              created_at: statedAt,
              superseded_by: null,
            },
          ],
          tombstones: [],
          history: [],
        }),
        "utf8",
      ),
      { contentType: "application/json" },
    );

    const config: PiNodeConfig = {
      hubUrl: `http://${address.host}:${address.port}`,
      wsUrl: `ws://${address.host}:${address.port}/ws`,
      token: "node-token",
      nodeId: "node-test",
      epoch: 1,
      hostOs: "linux",
      stateDir: nodeDirectory,
      agentDir: join(nodeDirectory, "agent"),
      harnessDir: null,
      harnessRevision: null,
      treatTmpAsEphemeral: false,
    scratchDir: join(nodeDirectory, "workspaces"),
      heartbeatIntervalMs: 500,
      blobThresholdBytes: 256 * 1024,
      outboxMaxAttempts: 3,
      outboxBaseDelayMs: 10,
      memoryBlobPrefix: "memory/v1",
      observerMode: "shadow",
      observerMaxSteers: 3,
      observerTimeoutMs: 8000,
      observerHistoryLimit: 20,
      observerMaxUnits: 10,
      observerMaxEvents: 10,
      observerModel: null,
      guardMode: "active",
      guardAllow: [],
    };

    const runtime = await PiNodeRuntime.create({
      config,
      logger: () => undefined,
    });
    try {
      await runtime.start();
      const session = await runtime.sessions.create({
        cwd: workspace,
        projectId: null,
        generation: 1,
      });
      await session.recorder.flush();
      const events = await hub.readEvents({
        session_id: session.sessionId,
      });
      const core = events.find((event) => {
        if (event.kind !== "entry") {
          return false;
        }
        const payload = event.payload as {
          entry?: { type?: string; customType?: string };
        };
        return (
          payload.entry?.type === "custom_message" &&
          payload.entry.customType === "pi-nest/memory-core"
        );
      });
      expect(core).toBeDefined();
      await runtime.sessions.close(session.sessionId);
    } finally {
      await runtime.stop();
      await server.stop();
      await hub.close();
    }
  }, 30_000);
});

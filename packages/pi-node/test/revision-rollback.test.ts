import { mkdtemp, readFile, rm, writeFile, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { RevisionStore } from "../src/health.js";
import { PiNodeRuntime } from "../src/runtime.js";
import type { PiNodeConfig } from "../src/config.js";
import {
  startTestHub,
  type TestHub,
} from "../../hub/test/support/server.js";

const directories: string[] = [];
let testHub: TestHub | null = null;

afterEach(async () => {
  if (testHub !== null) {
    await testHub.close();
    testHub = null;
  }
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

async function writeRevision(
  harnessDir: string,
  revision: string,
  source: string,
): Promise<void> {
  const directory = join(harnessDir, "revisions", revision);
  await mkdir(directory, { recursive: true });
  await writeFile(join(directory, "harness.js"), source, "utf8");
}

const GOOD_REVISION = [
  "export function createHarnessExtension() {",
  "  return (pi) => {",
  "    for (const name of ['session_list', 'session_search', 'session_read', 'memory_search', 'memory_get']) {",
  "      pi.registerTool({",
  "        name,",
  "        label: name,",
  "        description: name,",
  "        parameters: { type: 'object', properties: {} },",
  "        async execute() { return { content: [], details: {} }; },",
  "      });",
  "    }",
  "    for (const hook of ['session_start', 'input', 'tool_call', 'message_update', 'turn_end']) {",
  "      pi.on(hook, async () => undefined);",
  "    }",
  "  };",
  "}",
  "",
].join("\n");

const BAD_REVISION = [
  "throw new Error('bad revision must not load');",
  "export function createHarnessExtension() { return () => undefined; }",
  "",
].join("\n");

function config(options: {
  hubUrl: string;
  wsUrl: string;
  stateDir: string;
  agentDir: string;
  harnessDir: string;
}): PiNodeConfig {
  return {
    hubUrl: options.hubUrl,
    wsUrl: options.wsUrl,
    token: "node-token",
    nodeId: "node-a",
    epoch: 1,
    hostOs: "linux",
    stateDir: options.stateDir,
    agentDir: options.agentDir,
    harnessDir: options.harnessDir,
    harnessRevision: "rev-bad",
    treatTmpAsEphemeral: false,
    scratchDir: join(options.stateDir, "workspaces"),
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
}

describe("harness revision rollback", () => {
  it("rolls back an import-time failure and keeps the decision across restart", async () => {
    testHub = await startTestHub({
      tokens: [
        {
          token: "node-token",
          subject: "node-a",
          scopes: ["hub:node", "hub:read", "hub:write"],
          node_id: "node-a",
        },
      ],
    });
    const nodeDirectory = await tempDir("pi-nest-node-");
    const harnessDir = await tempDir("pi-nest-harness-");
    await writeFile(
      join(harnessDir, "package.json"),
      JSON.stringify({ type: "module" }),
      "utf8",
    );
    await writeRevision(harnessDir, "rev-good", GOOD_REVISION);
    await writeRevision(harnessDir, "rev-bad", BAD_REVISION);

    const seeded = await RevisionStore.open(nodeDirectory, "rev-good");
    await seeded.markHealthy("rev-good");

    const nodeConfig = config({
      hubUrl: testHub.baseUrl,
      wsUrl: testHub.wsUrl,
      stateDir: nodeDirectory,
      agentDir: join(nodeDirectory, "agent"),
      harnessDir,
    });
    const first = await PiNodeRuntime.create({
      config: nodeConfig,
      logger: () => undefined,
    });
    try {
      await first.start();
    } finally {
      await first.stop();
    }

    const stateAfterRollback = JSON.parse(
      await readFile(
        join(nodeDirectory, "harness-revisions.json"),
        "utf8",
      ),
    ) as { active: string; lastKnownGood: string; failed: string[] };
    expect(stateAfterRollback).toMatchObject({
      active: "rev-good",
      lastKnownGood: "rev-good",
    });
    expect(stateAfterRollback.failed).toContain("rev-bad");

    const second = await PiNodeRuntime.create({
      config: nodeConfig,
      logger: () => undefined,
    });
    try {
      await second.start();
    } finally {
      await second.stop();
    }
    const stateAfterRestart = JSON.parse(
      await readFile(
        join(nodeDirectory, "harness-revisions.json"),
        "utf8",
      ),
    ) as { active: string; failed: string[] };
    expect(stateAfterRestart.active).toBe("rev-good");
    expect(stateAfterRestart.failed).toContain("rev-bad");
  }, 60_000);

  it("stops the transport when no rollback target exists", async () => {
    testHub = await startTestHub({
      tokens: [
        {
          token: "node-token",
          subject: "node-a",
          scopes: ["hub:node", "hub:read", "hub:write"],
          node_id: "node-a",
        },
      ],
    });
    const nodeDirectory = await tempDir("pi-nest-node-");
    const harnessDir = await tempDir("pi-nest-harness-");
    await writeFile(
      join(harnessDir, "package.json"),
      JSON.stringify({ type: "module" }),
      "utf8",
    );
    await writeRevision(harnessDir, "rev-bad", BAD_REVISION);

    const runtime = await PiNodeRuntime.create({
      config: config({
        hubUrl: testHub.baseUrl,
        wsUrl: testHub.wsUrl,
        stateDir: nodeDirectory,
        agentDir: join(nodeDirectory, "agent"),
        harnessDir,
      }),
      logger: () => undefined,
    });
    await expect(runtime.start()).rejects.toThrow(/bad revision/);
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(testHub.hub.nodes.isOnline("node-a")).toBe(false);
  }, 60_000);
});

import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { afterEach, describe, expect, it } from "vitest";
import {
  HubHttpClient,
  createCanonicalEvent,
  extractEventText,
  type CanonicalEvent,
  type MemoryScope,
  type MetaTurnSummary,
} from "@pi-nest/shared";
import { BlobMemoryProvider } from "@pi-nest/memory";
import { PiNodeRuntime } from "@pi-nest/pi-node";
import type { PiNodeConfig } from "@pi-nest/pi-node";
import {
  MetaRunner,
  type HarnessConfig,
  type MetaAgent,
  type MetaAgentInput,
  type MetaRunnerConfig,
} from "../src/index.js";
import {
  startTestHub,
  type TestHub,
} from "../../hub/test/support/server.js";

const execFileAsync = promisify(execFile);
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

async function git(cwd: string, ...args: string[]): Promise<string> {
  const result = await execFileAsync("git", ["-C", cwd, ...args], {
    windowsHide: true,
  });
  return result.stdout.trim();
}

async function createHarnessRepo(): Promise<{
  repo: string;
  testCommand: string[];
  shadowCommand: string[];
}> {
  const repo = await tempDir("pi-nest-harness-");
  await git(repo, "init", "-b", "main");
  await git(repo, "config", "user.name", "PiNest Test");
  await git(repo, "config", "user.email", "pi-nest@example.invalid");
  await writeFile(
    join(repo, "check.mjs"),
    [
      "import { existsSync } from 'node:fs';",
      "if (!existsSync('feature.txt')) process.exit(1);",
      "process.stdout.write('tests-ok\\n');",
      "",
    ].join("\n"),
    "utf8",
  );
  await writeFile(
    join(repo, "shadow.mjs"),
    [
      "import { existsSync } from 'node:fs';",
      "process.stdout.write(existsSync('feature.txt') ? 'with-feature\\n' : 'without-feature\\n');",
      "",
    ].join("\n"),
    "utf8",
  );
  await git(repo, "add", ".");
  await git(repo, "commit", "-m", "base");
  return {
    repo,
    testCommand: ["node", "check.mjs"],
    shadowCommand: ["node", "shadow.mjs"],
  };
}

function nodeConfig(options: {
  hubUrl: string;
  wsUrl: string;
  stateDir: string;
  agentDir: string;
  harnessDir?: string;
  harnessRevision?: string;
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
    harnessDir: options.harnessDir ?? null,
    harnessRevision: options.harnessRevision ?? null,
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

class FakeMetaAgent implements MetaAgent {
  calls = 0;

  constructor(
    private readonly options: {
      projectId: string;
      unitId: string;
      content: string;
    },
  ) {}

  async run(input: MetaAgentInput): Promise<MetaTurnSummary> {
    this.calls += 1;
    const source = input.events.find(
      (event) => event.kind === "entry" && event.actor === "user",
    );
    if (source === undefined) {
      throw new Error("fake meta agent found no user event to cite");
    }
    const quote = extractEventText(source);
    const scope: MemoryScope = `project:${this.options.projectId}`;
    await input.toolset.applyMemoryPatch({
      patch_id: `${input.run_id}-memory`,
      ops: [
        {
          op: "put",
          unit: {
            id: this.options.unitId,
            scope,
            content: this.options.content,
            sources: [
              {
                event_id: source.event_id,
                stated_at: source.ts,
                quote,
              },
            ],
            supersedes: [],
          },
        },
      ],
    });
    await input.toolset.writeHarnessFile(
      "feature.txt",
      "use tabs\n",
    );
    return {
      model: "fake-model",
      total_tokens: 1000,
      tools: { memory_apply_patch: 1, harness_write_file: 1 },
    };
  }
}

function canonicalUserEntry(
  sessionId: string,
  projectId: string,
  text: string,
): CanonicalEvent {
  const ts = "2026-01-01T00:00:01.000Z";
  return createCanonicalEvent({
    session_id: sessionId,
    actor: "user",
    kind: "entry",
    payload: {
      entry: {
        type: "message",
        id: "user-entry-1",
        parentId: null,
        timestamp: ts,
        message: {
          role: "user",
          content: [{ type: "text", text }],
          timestamp: Date.parse(ts),
        },
      },
      blob: null,
      text,
      entry_id: "user-entry-1",
      entry_type: "message",
      parent_id: null,
      timestamp: ts,
      evidence: [],
    },
    meta: {
      node_id: "node-a",
      host_os: "linux",
      project_id: projectId,
      git_head: null,
      generation: 1,
    },
    ts,
  });
}

describe("Phase 4 end-to-end", () => {
  it("runs session_end → cursor → idempotent memory → harness report", async () => {
    testHub = await startTestHub({
      tokens: [
        {
          token: "node-token",
          subject: "node-a",
          scopes: ["hub:node", "hub:read", "hub:write"],
          node_id: "node-a",
        },
        {
          token: "meta-token",
          subject: "meta-runner",
          scopes: ["hub:read", "hub:meta"],
        },
      ],
    });
    const nodeDirectory = await tempDir("pi-nest-node-");
    const workspace = await tempDir("pi-nest-work-");
    const metaState = await tempDir("pi-nest-meta-");
    const harness = await createHarnessRepo();
    const project = await testHub.hub.createProject({ name: "e2e" });

    const runtime = await PiNodeRuntime.create({
      config: nodeConfig({
        hubUrl: testHub.baseUrl,
        wsUrl: testHub.wsUrl,
        stateDir: nodeDirectory,
        agentDir: join(nodeDirectory, "agent"),
      }),
      logger: () => undefined,
    });
    let sessionId: string;
    try {
      await runtime.start();
      const session = await runtime.sessions.create({
        cwd: workspace,
        projectId: project.project_id,
        generation: 1,
      });
      sessionId = session.sessionId;
      await session.recorder.flush();
      await testHub.hub.appendEvent(
        canonicalUserEntry(sessionId, project.project_id, "Always use tabs."),
        { nodeId: "node-a" },
      );
      await runtime.sessions.close(sessionId);
      await testHub.hub.releaseSession(sessionId, "node-a");
    } finally {
      await runtime.stop();
    }

    const events = await testHub.hub.readEvents({
      session_id: sessionId,
    });
    expect(events.at(-1)?.kind).toBe("session_end");
    expect(
      (await testHub.hub.listSessions())[0],
    ).toMatchObject({ session_id: sessionId, status: "closed" });

    const metaConfig: MetaRunnerConfig = {
      hubUrl: testHub.baseUrl,
      token: "meta-token",
      cursorName: "meta/global",
      intervalMs: 60_000,
      batchSize: 100,
      turnTimeoutMs: 60_000,
      stateDir: metaState,
      agentDir: join(metaState, "agent"),
      memoryPrefix: "memory/v1",
      eventKinds: null,
      harness: {
        repoPath: harness.repo,
        baseBranch: "main",
        testCommand: harness.testCommand,
        shadowCommand: harness.shadowCommand,
        worktreeRoot: join(metaState, "worktrees"),
        reportDir: join(metaState, "reports"),
        commandTimeoutMs: 60_000,
      } satisfies HarnessConfig,
    };
    const hub = new HubHttpClient({
      baseUrl: metaConfig.hubUrl,
      token: metaConfig.token,
    });
    const runId = `meta-${events[0]!.seq ?? 0}-${events.at(-1)!.seq ?? 0}`;
    const memory = new BlobMemoryProvider({
      reader: hub,
      blobs: hub,
      projectId: null,
      readScopes: ["global", `project:${project.project_id}`],
    });

    // Simulate a crash after the memory write and harness commit but before
    // the cursor advanced: the retry must reuse the branch and no-op the patch.
    const failingHub = new Proxy(hub, {
      get(target, property, receiver) {
        if (property === "setCursor") {
          return async (): Promise<never> => {
            throw new Error("simulated cursor failure");
          };
        }
        const value = Reflect.get(target, property, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    }) as HubHttpClient;
    const firstAgent = new FakeMetaAgent({
      projectId: project.project_id,
      unitId: "unit-tabs",
      content: "Use tabs in this project.",
    });
    const firstRunner = new MetaRunner({
      config: metaConfig,
      hub: failingHub,
      agent: firstAgent,
    });
    await firstRunner.initialize();
    await expect(firstRunner.runOnce()).rejects.toThrow(
      "simulated cursor failure",
    );
    expect(firstAgent.calls).toBe(1);
    expect(await memory.getById("unit-tabs")).not.toBeNull();

    const report = JSON.parse(
      await readFile(join(metaState, "reports", `${runId}.json`), "utf8"),
    ) as {
      promotion: string;
      branch: string;
      tests: { exit_code: number };
      shadow: { status: string };
    };
    expect(report).toMatchObject({
      branch: `meta/${runId}`,
      promotion: "pending",
      tests: { exit_code: 0 },
      shadow: { status: "different" },
    });
    expect(await git(harness.repo, "branch", "--list", `meta/${runId}`))
      .toContain(`meta/${runId}`);
    expect(await testHub.hub.getCursor("meta/global")).toBeNull();

    const finalAgent = new FakeMetaAgent({
      projectId: project.project_id,
      unitId: "unit-tabs",
      content: "Use tabs in this project.",
    });
    const finalLogs: string[] = [];
    const finalRunner = new MetaRunner({
      config: metaConfig,
      hub,
      agent: finalAgent,
      logger: (message) => finalLogs.push(message),
    });
    const replay = await finalRunner.runOnce();
    expect(replay.processed).toBe(events.length);
    expect(replay.harness).toBeNull();
    expect(await testHub.hub.getCursor("meta/global")).toMatchObject({
      last_processed_event_id: events.at(-1)!.event_id,
    });
    expect(await memory.getById("unit-tabs")).not.toBeNull();

    const runRecords = await testHub.hub.readEvents({
      session_id: "meta/runner",
      kinds: ["meta_run"],
    });
    expect(finalLogs.filter((line) => line.includes("meta run"))).toEqual([]);
    expect(replay.run_id).toBe(runId);
    const runPayloads = runRecords.map(
      (event) => event.payload as { run_id: string },
    );
    expect(runPayloads.map((payload) => payload.run_id)).toEqual([runId]);
    expect(runPayloads[0]).toMatchObject({
      status: "completed",
      from_seq: 1,
      harness: "none",
      test: "skipped",
      promotion: "none",
    });
    // The record says what the unit is, where it lives and who said it, so
    // the ops screen can show the evidence without reading the log again.
    const source = events.find(
      (event) => event.kind === "entry" && event.actor === "user",
    )!;
    expect(runPayloads[0]).toMatchObject({
      from_event_id: events[0]!.event_id,
      from_session_id: events[0]!.session_id,
      to_event_id: events.at(-1)!.event_id,
      session_count: 1,
      turn: { model: "fake-model", tools: { memory_apply_patch: 1 } },
      memory_ops: [
        {
          op: "put",
          id: "unit-tabs",
          scope: `project:${project.project_id}`,
          supersedes: [],
          sources: [
            {
              event_id: source.event_id,
              session_id: sessionId,
              actor: "user",
              quote: "Always use tabs.",
            },
          ],
        },
      ],
    });
  }, 60_000);
});





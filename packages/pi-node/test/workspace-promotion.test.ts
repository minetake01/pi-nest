import { mkdtemp, readdir, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  HubClientError,
  memoryStateBlobKey,
  type CanonicalEvent,
  type MemoryScope,
  type MemoryUnit,
} from "@pi-nest/shared";
import { BlobMemoryProvider } from "@pi-nest/memory";
import { SessionRuntime } from "../src/sessions.js";
import type { SessionHostConfig } from "../src/host-config.js";
import type { HarnessHostOptions } from "../src/health.js";
import type {
  ProjectResolverLike,
  ResolvedProject,
} from "../src/project-resolver.js";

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

interface FixtureHandle {
  runtime: SessionRuntime;
  scratchDir: string;
  /** Events the recorder has made durable, in order. */
  events: CanonicalEvent[];
  /** The memory provider the session was composed with. */
  memory: BlobMemoryProvider;
  /** Declares `cwd` as the destination of a project promotion. */
  resolveTo(cwd: string, resolved: ResolvedProject): void;
  /** Makes one unit readable in `scope`. */
  seedMemoryUnit(scope: MemoryScope, unit: Omit<MemoryUnit, "scope">): void;
  stop(): Promise<void>;
}

async function fixture(): Promise<FixtureHandle> {
  const nodeDirectory = await tempDir("pi-nest-node-");
  const scratchDir = join(nodeDirectory, "workspaces");
  const config: SessionHostConfig = {
    nodeId: "node-a",
    hostOs: "linux",
    agentDir: join(nodeDirectory, "agent"),
    blobThresholdBytes: 256 * 1024,
    outboxMaxAttempts: 3,
    outboxBaseDelayMs: 1,
    scratchDir,
  };
  const hostOptions: HarnessHostOptions = {
    observerMode: "shadow",
    observerGateModel: null,
    observerModel: null,
  };
  const events: CanonicalEvent[] = [];
  const blobs = new Map<string, Uint8Array>();
  let memory: BlobMemoryProvider | null = null;
  const store = {
    async putBlob(key: string, data: Uint8Array) {
      blobs.set(key, data);
      return {
        key,
        sha256: "sha",
        size: data.byteLength,
        content_type: "application/json",
      };
    },
    async getBlob(key: string) {
      const stored = blobs.get(key);
      if (stored === undefined) {
        throw new HubClientError(`${key} not found`, { status: 404 });
      }
      return stored;
    },
  };
  const resolved = new Map<string, ResolvedProject>();
  const projects: ProjectResolverLike = {
    async resolve(cwd) {
      return (
        resolved.get(cwd) ?? {
          projectId: null,
          projectName: null,
          git: { head: null, branch: null, remote: null },
        }
      );
    },
    async projectForPath() {
      return null;
    },
    async projectForRemote() {
      return null;
    },
    async remember() {},
  };
  const runtime = new SessionRuntime({
    config,
    hostOptions,
    reader: {
      async readEvents() {
        return events;
      },
    } as never,
    writer: {
      async appendEvent(event: CanonicalEvent) {
        events.push(event);
      },
    },
    blobs: store,
    projects,
    // The harness is not under test here; an empty composition keeps the
    // session's canonical writes going through the recorder.
    pluginFactoryFor: () => (async () => undefined) as never,
    memoryForSession: (projectIdOf: () => string | null) => {
      memory = new BlobMemoryProvider({
        reader: {
          async readEvents() {
            return events;
          },
        } as never,
        blobs: store as never,
        projectId: projectIdOf,
      });
      return memory;
    },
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
    resolveModel: (provider: string, modelId: string) => {
      throw new Error(`no model runtime in this fixture: ${provider}/${modelId}`);
    },
    nodeModels: async () => ({
      models: [],
      providers: [],
      defaults: { provider: null, model: null, thinking_level: null },
    }),
    nodeDefaults: () => ({ provider: null, model: null, thinking_level: null }),
    setNodeDefaults: async () => {
      throw new Error("these tests do not write node defaults");
    },
    availableModels: () => [],
  });
  return {
    runtime,
    scratchDir,
    events,
    get memory() {
      if (memory === null) {
        throw new Error("no session composed a memory provider yet");
      }
      return memory;
    },
    resolveTo(cwd, project) {
      resolved.set(cwd, project);
    },
    seedMemoryUnit(scope, unit) {
      const statedAt = "2026-01-01T00:00:00.000Z";
      blobs.set(
        memoryStateBlobKey(scope),
        Buffer.from(
          JSON.stringify({
            version: 2,
            scope,
            revision: 1,
            updated_at: statedAt,
            units: [
              {
                unit: { ...unit, scope },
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
      );
    },
    async stop() {
      await runtime.shutdown();
    },
  };
}

const promoted: ResolvedProject = {
  projectId: "p1",
  projectName: "project-one",
  git: { head: "head-1", branch: "main", remote: null },
};

describe("workspace promotion", () => {
  it("starts an unattached session inside the workspace named by its id", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({ generation: 1 });
      expect(session.cwd).toBe(join(handle.scratchDir, session.sessionId));
      expect(session.projectId).toBeNull();
    } finally {
      await handle.stop();
    }
  });

  it("reports the files a promotion leaves in the scratch workspace", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({ generation: 1 });
      await session.recorder.flush();
      const scratch = session.cwd;
      await writeFile(join(scratch, "notes.md"), "scratch notes");
      const destination = await tempDir("pi-nest-project-");
      handle.resolveTo(destination, promoted);

      const outcome = await handle.runtime.setWorkspace({
        sessionId: session.sessionId,
        cwd: destination,
      });

      expect(outcome).toEqual({
        projectId: "p1",
        previousCwd: scratch,
        leftoverFiles: ["notes.md"],
      });
      expect(await readdir(join(handle.scratchDir, session.sessionId))).toEqual([
        "notes.md",
      ]);
    } finally {
      await handle.stop();
    }
  });

  it("removes an empty scratch workspace when the session promotes", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({ generation: 1 });
      await session.recorder.flush();
      const scratch = session.cwd;
      const destination = await tempDir("pi-nest-project-");
      handle.resolveTo(destination, promoted);

      const outcome = await handle.runtime.setWorkspace({
        sessionId: session.sessionId,
        cwd: destination,
      });

      expect(outcome.leftoverFiles).toEqual([]);
      await expect(stat(scratch)).rejects.toThrow(/ENOENT/);
    } finally {
      await handle.stop();
    }
  });

  it("recording follows the session into the promoted project", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({ generation: 1 });
      await session.recorder.flush();
      const destination = await tempDir("pi-nest-project-");
      handle.resolveTo(destination, promoted);

      await handle.runtime.setWorkspace({
        sessionId: session.sessionId,
        cwd: destination,
      });
      await handle.runtime.setTitle(session.sessionId, "renamed");

      const workspace = handle.events.find(
        (event) => event.kind === "session_workspace",
      );
      expect(workspace?.meta).toMatchObject({
        project_id: "p1",
        git_head: "head-1",
      });
      const renamed = handle.events
        .filter((event) => event.kind === "session_meta")
        .at(-1);
      expect(renamed?.meta).toMatchObject({
        project_id: "p1",
        git_head: "head-1",
      });
      expect(renamed?.payload).toMatchObject({ git_branch: "main" });
    } finally {
      await handle.stop();
    }
  });

  it("reads the promoted project's memory without re-composing", async () => {
    const handle = await fixture();
    try {
      const session = await handle.runtime.create({ generation: 1 });
      await session.recorder.flush();
      handle.seedMemoryUnit("project:p1", {
        id: "project-unit",
        content: "The project's own policy.",
        sources: [
          {
            event_id: "unit-evidence",
            stated_at: "2026-01-01T00:00:00.000Z",
            quote: "project policy",
          },
        ],
        supersedes: [],
      });
      expect(await handle.memory.getById("project-unit")).toBeNull();

      const destination = await tempDir("pi-nest-project-");
      handle.resolveTo(destination, promoted);
      await handle.runtime.setWorkspace({
        sessionId: session.sessionId,
        cwd: destination,
      });

      const unit = await handle.memory.getById("project-unit");
      expect(unit?.scope).toBe("project:p1");
    } finally {
      await handle.stop();
    }
  });
});

import { mkdtemp, readdir, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import type { CanonicalEvent } from "@pi-nest/shared";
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
  /** Declares `cwd` as the destination of a project promotion. */
  resolveTo(cwd: string, resolved: ResolvedProject): void;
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
    blobs: {
      async putBlob() {
        throw new Error("workspace promotion writes no blobs");
      },
      async getBlob() {
        throw new Error("workspace promotion reads no blobs");
      },
    } as never,
    projects,
    // The harness is not under test here; an empty composition keeps the
    // session's canonical writes going through the recorder.
    pluginFactoryFor: () => (async () => undefined) as never,
    memoryForSession: () =>
      ({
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
          throw new Error("memory writes are not part of these tests");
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
    resolveTo(cwd, project) {
      resolved.set(cwd, project);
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
});

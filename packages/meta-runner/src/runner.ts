import { mkdir } from "node:fs/promises";
import { BlobMemoryProvider } from "@pi-nest/memory";
import {
  SessionRuntime,
  hostOs,
  type ProjectResolverLike,
  type SessionHostConfig,
} from "@pi-nest/pi-node/host";
import {
  type CanonicalEvent,
  type HubClient,
  type MemoryProvider,
  type MemoryScope,
  type Project,
} from "@pi-nest/shared";
import { summarizeEvent } from "@pi-nest/hub-sync";
import { HarnessWorkspace } from "./harness.js";
import { MetaToolset } from "./toolset.js";
import { createMetaToolsExtension, META_TOOL_NAMES } from "./tools.js";
import type {
  MetaAgent,
  MetaAgentInput,
  MetaRunnerConfig,
  MetaRunResult,
} from "./types.js";

class StaticProjectResolver implements ProjectResolverLike {
  async resolve(): Promise<{
    projectId: string | null;
    projectName: string | null;
    git: { head: string | null; branch: string | null; remote: string | null };
  }> {
    return {
      projectId: null,
      projectName: null,
      git: { head: null, branch: null, remote: null },
    };
  }

  async projectForPath(): Promise<string | null> {
    return null;
  }

  async remember(): Promise<void> {
    // A meta run never owns a work project.
  }
}

const NOOP_WRITER = {
  async appendEvent(): Promise<void> {
    throw new Error("meta-runner does not append canonical events");
  },
};

function buildPrompt(
  runId: string,
  events: readonly CanonicalEvent[],
  projects: readonly Project[],
): string {
  const lines = [
    "<pi-nest-meta-run>",
    `Run id: ${runId}`,
    "You are the PiNest Scale 3 meta-runner. Review the events below and update durable memory and, only when justified, the harness repository.",
    "",
    "Rules:",
    "- The canonical event log is read-only. Use events_after, session_list, session_search, or session_read to inspect it; never invent event ids or quotes.",
    "- Apply memory through memory_apply_patch. Every source quote must be an exact substring of the event's text projection, and stated_at must equal event.ts.",
    "- Use a stable patch_id for this run so a cursor replay is a no-op.",
    "- Harness changes are allowed only inside the dedicated worktree via harness_write_file. The host commits, runs tests, and writes the Shadow comparison report after your turn.",
    "- If no durable change is justified, do not call any write tool.",
    "",
    `Projects: ${JSON.stringify(
      projects.map((project) => ({
        project_id: project.project_id,
        name: project.name,
      })),
    )}`,
    "",
    "Events:",
    ...events.map((event) => JSON.stringify(summarizeEvent(event))),
    "",
    "When you are done, finish the turn with a short summary of what you changed.",
    "</pi-nest-meta-run>",
  ];
  return lines.join("\n");
}

/**
 * Serial, cursor-driven meta runner. A run only advances the cursor after the
 * agent, memory patch, and harness finalization complete. The patch id and the
 * deterministic run id make a crash-after-write replay safe.
 */
export class MetaRunner {
  private readonly config: MetaRunnerConfig;
  private readonly hub: HubClient;
  private readonly agent: MetaAgent;
  private readonly logger: (message: string) => void;
  private tail: Promise<unknown> = Promise.resolve();
  private timer: NodeJS.Timeout | null = null;

  constructor(options: {
    config: MetaRunnerConfig;
    hub: HubClient;
    agent: MetaAgent;
    logger?: (message: string) => void;
  }) {
    this.config = options.config;
    this.hub = options.hub;
    this.agent = options.agent;
    this.logger = options.logger ?? (() => undefined);
  }

  async initialize(): Promise<void> {
    await mkdir(this.config.stateDir, { recursive: true });
    const projects = await this.hub.listProjects();
    const memory = this.memoryFor(projects);
    const scopes = this.scopesFor(projects);
    const hostConfig: SessionHostConfig = {
      nodeId: "meta-runner",
      hostOs: hostOs(),
      agentDir: this.config.agentDir,
      blobThresholdBytes: 256 * 1024,
      outboxMaxAttempts: 1,
      outboxBaseDelayMs: 1,
    };
    const runtime = new SessionRuntime({
      config: hostConfig,
      reader: this.hub,
      writer: NOOP_WRITER,
      blobs: this.hub,
      projects: new StaticProjectResolver(),
      pluginFactoryFor: (context) =>
        createMetaToolsExtension({
          toolset: new MetaToolset({
            reader: context.reader,
            memory: context.memory,
            scopes,
          }),
          logger: this.logger,
        }),
      memoryForSession: () => memory,
      notify: {
        proxyEvent: () => undefined,
        needsHuman: () => undefined,
      },
      tools: META_TOOL_NAMES,
      logger: this.logger,
    });
    await runtime.probe(
      this.config.harness?.repoPath ?? this.config.stateDir,
      { tools: META_TOOL_NAMES, hooks: ["session_start"] },
    );
  }

  runOnce(): Promise<MetaRunResult> {
    const run = this.tail.then(
      () => this.runOnceLocked(),
      () => this.runOnceLocked(),
    );
    this.tail = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }

  start(): void {
    if (this.timer !== null) {
      throw new Error("Meta runner is already started");
    }
    const tick = (): void => {
      void this.runOnce().catch((error: unknown) => {
        this.logger(`[meta-runner] run failed: ${String(error)}`);
      });
    };
    tick();
    this.timer = setInterval(tick, this.config.intervalMs);
  }

  stop(): void {
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  private async runOnceLocked(): Promise<MetaRunResult> {
    const cursor = await this.hub.getCursor(this.config.cursorName);
    const events = await this.hub.readEvents({
      after_seq: cursor?.seq ?? 0,
      ...(this.config.eventKinds === null
        ? {}
        : { kinds: [...this.config.eventKinds] }),
      limit: this.config.batchSize,
    });
    if (events.length === 0) {
      return {
        run_id: "none",
        processed: 0,
        cursor,
        harness: null,
      };
    }

    const first = events[0]!;
    const last = events[events.length - 1]!;
    const runId = `meta-${first.seq ?? 0}-${last.seq ?? 0}`;
    const projects = await this.hub.listProjects();
    const memory = this.memoryFor(projects);
    const scopes = this.scopesFor(projects);
    const harness =
      this.config.harness === null
        ? undefined
        : new HarnessWorkspace(this.config.harness, runId);
    const toolset = new MetaToolset({
      reader: this.hub,
      memory,
      scopes,
      ...(harness === undefined ? {} : { harness }),
    });
    const input: MetaAgentInput = {
      run_id: runId,
      events,
      projects,
      toolset,
      prompt: buildPrompt(runId, events, projects),
    };
    await this.agent.run(input);
    const harnessReport = await toolset.finalizeHarness();
    const updated = await this.hub.setCursor(
      this.config.cursorName,
      last.event_id,
      cursor?.last_processed_event_id ?? null,
    );
    return {
      run_id: runId,
      processed: events.length,
      cursor: updated,
      harness: harnessReport,
    };
  }

  private memoryFor(projects: readonly Project[]): MemoryProvider {
    return new BlobMemoryProvider({
      reader: this.hub,
      blobs: this.hub,
      projectId: null,
      prefix: this.config.memoryPrefix,
      readScopes: this.scopesFor(projects),
    });
  }

  private scopesFor(projects: readonly Project[]): MemoryScope[] {
    return [
      "global",
      ...projects.map((project) => `project:${project.project_id}` as const),
    ];
  }
}

import { mkdir } from "node:fs/promises";
import { BlobMemoryProvider } from "@pi-nest/memory";
import {
  SessionRuntime,
  hostOs,
  type ProjectResolverLike,
  type SessionHostConfig,
} from "@pi-nest/pi-node/host";
import {
  createCanonicalEvent,
  nowRfc3339,
  type CanonicalEvent,
  type HubClient,
  type MemoryPatch,
  type MemoryPatchResult,
  type MemoryProvider,
  type MemoryScope,
  type MetaRunPayload,
  type Project,
} from "@pi-nest/shared";
import { summarizeEvent } from "@pi-nest/hub-sync";
import { HarnessWorkspace, type HarnessReport } from "./harness.js";
import { MetaToolset } from "./toolset.js";
import { createMetaToolsExtension, META_TOOL_NAMES } from "./tools.js";
import type {
  MetaAgent,
  MetaAgentInput,
  MetaRunnerConfig,
  MetaRunResult,
} from "./types.js";

/** The pseudo-session that holds the runner's own history. */
const META_RUN_SESSION = "meta/runner";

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
  priorRuns: readonly CanonicalEvent[],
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
    "Previous runs (the runner's own records: context only, never a memory source):",
    ...(priorRuns.length === 0
      ? ["(none)"]
      : priorRuns.map((event) => JSON.stringify(event.payload))),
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

  // A failed run advances nothing, so the next tick replays its range; the
  // record of that failure must not be appended again for every replay.
  private readonly recordedFailures = new Set<string>();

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
    // The runner's own records sit in the same log. They are not about the
    // user, so they are not part of the range: counting them would make every
    // run the cause of the next one, and a failure record would widen the
    // replayed range and give the same failure a new run_id each time. They are
    // still handed over, apart, as what the previous runs did.
    const end = events[events.length - 1]!;
    const priorRuns = events.filter(
      (event) => event.session_id === META_RUN_SESSION,
    );
    const work = events.filter((event) => event.session_id !== META_RUN_SESSION);
    if (work.length === 0) {
      return {
        run_id: "none",
        processed: 0,
        cursor: await this.hub.setCursor(
          this.config.cursorName,
          end.event_id,
          cursor?.last_processed_event_id ?? null,
        ),
        harness: null,
      };
    }

    const startedAt = nowRfc3339();
    const first = work[0]!;
    const last = work[work.length - 1]!;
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
      events: work,
      prior_runs: priorRuns,
      projects,
      toolset,
      prompt: buildPrompt(runId, work, priorRuns, projects),
    };
    // A run that throws still happened: the cursor does not advance and the
    // batch will be replayed, but "this range failed, and why" is the one fact
    // the ops screen needs to tell a stuck runner from an idle one.
    try {
      await this.agent.run(input);
    } catch (error) {
      await this.recordFailure({
        runId,
        first,
        last,
        eventCount: work.length,
        startedAt,
        error: error instanceof Error ? error.message : String(error),
      });
      throw error;
    }
    const harnessReport = await toolset.finalizeHarness();
    const updated = await this.hub.setCursor(
      this.config.cursorName,
      end.event_id,
      cursor?.last_processed_event_id ?? null,
    );
    await this.recordRun({
      runId,
      first,
      last,
      eventCount: work.length,
      startedAt,
      patches: toolset.appliedPatches,
      report: harnessReport,
    });
    return {
      run_id: runId,
      processed: work.length,
      cursor: updated,
      harness: harnessReport,
    };
  }

  /**
   * Record what the run did. `hub:meta` may append only this kind, and a run
   * record is never valid evidence for a memory unit, so keeping its own history
   * here cannot turn the runner into a source of truth about the user.
   */
  private async recordRun(input: {
    runId: string;
    first: CanonicalEvent;
    last: CanonicalEvent;
    eventCount: number;
    startedAt: string;
    patches: ReadonlyArray<{
      patch: MemoryPatch;
      result: MemoryPatchResult;
    }>;
    report: HarnessReport | null;
  }): Promise<void> {
    const now = nowRfc3339();
    // The record describes what the run asserted, not only what changed: a
    // replay that no-ops an identical patch still claimed those units.
    const patches = input.patches;
    const payload: MetaRunPayload = {
      run_id: input.runId,
      status: "completed",
      from_seq: input.first.seq ?? 0,
      to_seq: input.last.seq ?? 0,
      event_count: input.eventCount,
      started_at: input.startedAt,
      finished_at: now,
      memory_put_ids: patches.flatMap((entry) =>
        entry.patch.ops.flatMap((op) => (op.op === "put" ? [op.unit.id] : [])),
      ),
      memory_retired_ids: patches.flatMap((entry) =>
        entry.patch.ops.flatMap((op) => (op.op === "retire" ? [op.id] : [])),
      ),
      harness: input.report === null ? "none" : "branch",
      ...(input.report === null
        ? {}
        : { branch: input.report.branch, commit: input.report.commit }),
      test:
        input.report === null || input.report.tests.timed_out
          ? "skipped"
          : input.report.tests.exit_code === 0
            ? "passed"
            : "failed",
      shadow: input.report === null ? "skipped" : input.report.shadow.status,
      promotion: input.report === null ? "none" : input.report.promotion,
    };
    const event = createCanonicalEvent({
      session_id: META_RUN_SESSION,
      actor: "system",
      kind: "meta_run",
      payload,
      meta: {
        node_id: "meta-runner",
        host_os: hostOs(),
        project_id: null,
        git_head: null,
      },
      ts: now,
    });
    try {
      await this.hub.appendEvent(event);
    } catch (error) {
      // The run's work is done and the cursor has moved. Losing its record must
      // not replay the whole batch, so it is reported and left behind.
      this.logger(
        `failed to record meta run ${input.runId}: ${
          error instanceof Error ? error.message : String(error)
        }`,
      );
    }
  }

  private async recordFailure(input: {
    runId: string;
    first: CanonicalEvent;
    last: CanonicalEvent;
    eventCount: number;
    startedAt: string;
    error: string;
  }): Promise<void> {
    if (this.recordedFailures.has(input.runId)) {
      return;
    }
    const now = nowRfc3339();
    const payload: MetaRunPayload = {
      run_id: input.runId,
      status: "failed",
      from_seq: input.first.seq ?? 0,
      to_seq: input.last.seq ?? 0,
      event_count: input.eventCount,
      started_at: input.startedAt,
      finished_at: now,
      memory_put_ids: [],
      memory_retired_ids: [],
      harness: "none",
      test: "skipped",
      shadow: "skipped",
      promotion: "none",
      error: input.error,
    };
    const event = createCanonicalEvent({
      session_id: META_RUN_SESSION,
      actor: "system",
      kind: "meta_run",
      payload,
      meta: {
        node_id: "meta-runner",
        host_os: hostOs(),
        project_id: null,
        git_head: null,
      },
      ts: now,
    });
    try {
      await this.hub.appendEvent(event);
      // Only a failure that reached the log is "recorded"; one whose append
      // failed is tried again on the next replay of the same range.
      this.recordedFailures.add(input.runId);
    } catch (appendError) {
      this.logger(
        `failed to record failed meta run ${input.runId}: ${
          appendError instanceof Error ? appendError.message : String(appendError)
        }`,
      );
    }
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



import { mkdir } from "node:fs/promises";
import { BlobMemoryProvider } from "@pi-nest/memory";
import {
  SessionRuntime,
  hostOs,
  type ProjectResolverLike,
  type SessionHostConfig,
} from "@pi-nest/pi-node/host";
import {
  META_RUN_SESSION,
  createCanonicalEvent,
  nowRfc3339,
  type CanonicalEvent,
  type HubClient,
  type MemoryPatch,
  type MemoryPatchResult,
  type MemoryProvider,
  type MemoryScope,
  type MemoryUnit,
  type MetaMemoryOp,
  type MetaRunPayload,
  type MetaTurnSummary,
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

/** The range a run covers, shared by its success and failure records. */
interface RunRange {
  runId: string;
  first: CanonicalEvent;
  last: CanonicalEvent;
  eventCount: number;
  sessionCount: number;
  startedAt: string;
}

function rangeFields(range: RunRange) {
  return {
    run_id: range.runId,
    from_seq: range.first.seq ?? 0,
    to_seq: range.last.seq ?? 0,
    from_event_id: range.first.event_id,
    from_session_id: range.first.session_id,
    to_event_id: range.last.event_id,
    event_count: range.eventCount,
    session_count: range.sessionCount,
    started_at: range.startedAt,
  };
}

/** The patches' operations as the record keeps them: each put with its scope,
 * what it replaces and where its evidence was said. */
function memoryOps(
  patches: ReadonlyArray<{ patch: MemoryPatch }>,
  sources: ReadonlyMap<string, CanonicalEvent>,
): MetaMemoryOp[] {
  return patches.flatMap(({ patch }) =>
    patch.ops.map((op): MetaMemoryOp => {
      if (op.op === "retire") {
        return { op: "retire", id: op.id, reason: op.reason };
      }
      return {
        op: "put",
        id: op.unit.id,
        scope: op.unit.scope,
        supersedes: [...op.unit.supersedes],
        sources: op.unit.sources.map((source) => {
          const event = sources.get(source.event_id)!;
          return {
            event_id: source.event_id,
            session_id: event.session_id,
            actor: event.actor,
            stated_at: source.stated_at,
            quote: source.quote,
          };
        }),
      };
    }),
  );
}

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

  async projectForRemote(): Promise<string | null> {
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

/**
 * A model runtime that owns nothing. The meta profile runs a fake agent, so
 * the type is satisfied without touching the real model files.
 */
const EMPTY_MODEL_RUNTIME = {} as never;

function isPromptRelevantEvent(event: CanonicalEvent): boolean {
  if (event.kind === "turn_usage") {
    return false;
  }
  if (event.kind === "proxy_decision") {
    const payload = event.payload as { decision?: unknown } | null;
    if (payload?.decision === "silent") {
      return false;
    }
  }
  return true;
}

function buildPrompt(
  runId: string,
  events: readonly CanonicalEvent[],
  priorRuns: readonly CanonicalEvent[],
  projects: readonly Project[],
  existingUnits: readonly MemoryUnit[],
): string {
  const existingLines =
    existingUnits.length === 0
      ? ["(none)"]
      : existingUnits.map(
          (unit) =>
            `- [${unit.scope}] ${unit.id}: ${unit.content.replace(/\s+/gu, " ").slice(0, 140)}`,
        );
  const lines = [
    "<pi-nest-meta-run>",
    `Run id: ${runId}`,
    "You are the PiNest Scale 3 meta-runner. Review the events below and update durable memory and, only when justified, the harness repository.",
    "",
    "Memory inclusion criteria (STORE ONLY higher-level intent — timeless principles, design philosophy, and overarching user preferences that future sessions can deduce concrete decisions from):",
    "- High-level product/architectural intent and non-negotiable design philosophy (Why the system is shaped this way).",
    "- Recurring user preferences and interaction style that apply across future tasks.",
    "- Fundamental boundaries or anti-goals (what the system intentionally refuses to become).",
    "- Updates to existing high-level intent (consolidate into one unit via `supersedes`).",
    "",
    "Memory exclusion criteria (DO NOT WRITE these to Memory — they belong in the Event Store, git commits, or code):",
    "- Concrete past decisions, individual feature/UI choices, or the history/flow of how a decision was reached (e.g., which branch A/B was picked on a given day, button layouts, model catalogs, or issue-specific resolutions).",
    "- Implementation details readable from the repo / README / git log (function names, struct fields, API contracts, test names, commit SHAs, file lists).",
    "- One-off test/verification logs, debug hypotheses, bug postmortems, or progress summaries.",
    "- Temporary workarounds for harness, tool, or guard bugs.",
    "- General programming literacy not specific to this user or project.",
    "",
    "Rules:",
    "- The canonical event log is read-only. Use events_after, session_list, session_search, or session_read to inspect it; never invent event ids or quotes.",
    "- Apply memory through memory_apply_patch (one scope per patch). Every source quote must be an exact substring of the event's text projection, and stated_at must equal event.ts.",
    "- Check Existing active Memory units below before writing; consolidate via `supersedes` instead of creating duplicates, and keep each unit concise (100-300 chars).",
    "- Use a stable patch_id for this run so a cursor replay is a no-op.",
    "- Harness changes are allowed only inside the dedicated worktree via harness_write_file. The host commits, runs tests, and writes the Shadow comparison report after your turn.",
    "- If nothing meets the inclusion criteria, do not call any write tool.",
    "",
    `Projects: ${JSON.stringify(
      projects.map((project) => ({
        project_id: project.project_id,
        name: project.name,
      })),
    )}`,
    "",
    "Existing active Memory units (consolidate with supersedes or retire stale ones):",
    ...existingLines,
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
      // The meta profile never starts an unattached session, so it needs no
      // scratch root; everything else comes from the node's constants.
    };
    const runtime = new SessionRuntime({
      config: hostConfig,
      // The meta profile loads no observer; the values never reach a plugin.
      hostOptions: {
        observerMode: "shadow",
        observerGateModel: null,
        observerModel: null,
      },
      // The meta profile pins its tools and runs no model of its own: the fake
      // agent answers turns, so the model surface stays empty and closed.
      modelRuntime: EMPTY_MODEL_RUNTIME,
      resolveModel: (provider, modelId) => {
        throw new Error(
          `the meta profile cannot resolve model ${provider}/${modelId}`,
        );
      },
      nodeModels: async () => ({
        models: [],
        providers: [],
        defaults: { provider: null, model: null, thinking_level: null },
      }),
      nodeDefaults: () => ({
        provider: null,
        model: null,
        thinking_level: null,
      }),
      setNodeDefaults: async () => {
        throw new Error("the meta profile has no model defaults to set");
      },
      availableModels: () => [],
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
      bindSessionToProject: async () => {
        // The meta profile has no live session to promote.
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

    const quietWindowMs = this.config.quietWindowMs ?? 0;
    if (quietWindowMs > 0) {
      const activeSessions = await this.hub.listSessions({
        status: "active",
        limit: 1,
      });
      if (activeSessions.length > 0) {
        return {
          run_id: "none",
          processed: 0,
          cursor,
          harness: null,
        };
      }
      const hasSessionEnd = work.some((event) => event.kind === "session_end");
      const lastTs = Date.parse(last.ts);
      if (
        !hasSessionEnd &&
        work.length < this.config.batchSize &&
        Number.isFinite(lastTs) &&
        Date.now() - lastTs < quietWindowMs
      ) {
        return {
          run_id: "none",
          processed: 0,
          cursor,
          harness: null,
        };
      }
    }

    const promptWork = work.filter(isPromptRelevantEvent);
    if (promptWork.length === 0) {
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

    const runId = `meta-${first.seq ?? 0}-${last.seq ?? 0}`;
    const projects = await this.hub.listProjects();
    const memory = this.memoryFor(projects);
    const scopes = this.scopesFor(projects);
    const existingUnits = await memory.listActive(scopes);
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
      events: promptWork,
      prior_runs: priorRuns,
      projects,
      toolset,
      prompt: buildPrompt(runId, promptWork, priorRuns, projects, existingUnits),
    };
    const range: RunRange = {
      runId,
      first,
      last,
      eventCount: work.length,
      sessionCount: new Set(work.map((event) => event.session_id)).size,
      startedAt,
    };
    // A run that throws still happened: the cursor does not advance and the
    // batch will be replayed, but "this range failed, and why" is the one fact
    // the ops screen needs to tell a stuck runner from an idle one.
    let turn: MetaTurnSummary;
    try {
      turn = await this.agent.run(input);
    } catch (error) {
      await this.recordFailure(
        range,
        error instanceof Error ? error.message : String(error),
      );
      throw error;
    }
    const harnessReport = await toolset.finalizeHarness();
    const updated = await this.hub.setCursor(
      this.config.cursorName,
      end.event_id,
      cursor?.last_processed_event_id ?? null,
    );
    await this.recordRun({
      ...range,
      turn,
      patches: toolset.appliedPatches,
      report: harnessReport,
      work,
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
  private async recordRun(
    input: RunRange & {
      turn: MetaTurnSummary;
      patches: ReadonlyArray<{
        patch: MemoryPatch;
        result: MemoryPatchResult;
      }>;
      report: HarnessReport | null;
      work: readonly CanonicalEvent[];
    },
  ): Promise<void> {
    const now = nowRfc3339();
    // The record describes what the run asserted, not only what changed: a
    // replay that no-ops an identical patch still claimed those units.
    const report = input.report;
    const payload: MetaRunPayload = {
      ...rangeFields(input),
      status: "completed",
      finished_at: now,
      memory_ops: memoryOps(input.patches, await this.sourceIndex(input)),
      turn: input.turn,
      harness: report === null ? "none" : "branch",
      ...(report === null
        ? {}
        : {
            branch: report.branch,
            commit: report.commit,
            diff: report.diff,
            test_command: report.tests.command.join(" "),
            test_ms: report.tests.duration_ms,
            report: `${report.run_id}.md`,
          }),
      test:
        report === null || report.tests.timed_out
          ? "skipped"
          : report.tests.exit_code === 0
            ? "passed"
            : "failed",
      shadow: report === null ? "skipped" : report.shadow.status,
      promotion: report === null ? "none" : report.promotion,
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

  private async recordFailure(input: RunRange, error: string): Promise<void> {
    if (this.recordedFailures.has(input.runId)) {
      return;
    }
    const now = nowRfc3339();
    const payload: MetaRunPayload = {
      ...rangeFields(input),
      status: "failed",
      finished_at: now,
      memory_ops: [],
      harness: "none",
      test: "skipped",
      shadow: "skipped",
      promotion: "none",
      error,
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
  /**
   * The events the run's Memory units cite, so the record can say who said it
   * and in which session. A source outside the run's range is read from the
   * Hub; one the Hub does not have fails the record, because the Memory
   * provider would not have accepted it either.
   */
  private async sourceIndex(input: {
    patches: ReadonlyArray<{ patch: MemoryPatch }>;
    work: readonly CanonicalEvent[];
  }): Promise<Map<string, CanonicalEvent>> {
    const index = new Map(input.work.map((event) => [event.event_id, event]));
    for (const { patch } of input.patches) {
      for (const op of patch.ops) {
        if (op.op !== "put") {
          continue;
        }
        for (const source of op.unit.sources) {
          if (index.has(source.event_id)) {
            continue;
          }
          const event = await this.hub.getEvent(source.event_id);
          if (event === null) {
            throw new Error(
              `Memory unit ${op.unit.id} cites ${source.event_id}, which the Hub does not have`,
            );
          }
          index.set(event.event_id, event);
        }
      }
    }
    return index;
  }

  private memoryFor(projects: readonly Project[]): MemoryProvider {
    return new BlobMemoryProvider({
      reader: this.hub,
      blobs: this.hub,
      projectId: () => null,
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



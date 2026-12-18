import { mkdir } from "node:fs/promises";
import {
  HubHttpClient,
  MEMORY_RUN_SESSION,
  createCanonicalEvent,
  extractEventText,
  newUuidv7,
  nowRfc3339,
  type CanonicalEvent,
  type EventKind,
  type MemoryRunPayload,
} from "@pi-nest/shared";
import {
  detectHostOs,
  PiRuntime,
  type McpServerSpec,
  type PiSessionHandle,
} from "@pi-nest/node";
import type { MemoryRunnerConfig } from "./config.js";

/** Only user speech enters the automatic Memory Runner context. */
const AUTO_CONTEXT_EVENT_KINDS: EventKind[] = ["user_message"];
const AUTO_CONTEXT_LIMIT = 120;

export interface MemoryRunResult {
  ran: boolean;
  skippedReason?: string;
  runId?: string;
  eventCount?: number;
  error?: string;
}

export interface MemoryRunnerOptions {
  config: MemoryRunnerConfig;
  pi?: PiRuntime;
  /** Optional hook for deterministic tests. */
  runAgent?: (input: {
    runId: string;
    prompt: string;
    mcpServer: McpServerSpec;
  }) => Promise<{ model: string; totalTokens: number; tools: Record<string, number> }>;
  logger?: (message: string) => void;
}

function buildMemoryPrompt(
  runId: string,
  events: readonly CanonicalEvent[],
): string {
  const digest = events
    .map((e) =>
      [
        `### user_message [event_id=${e.event_id} seq=${String(e.seq)} ts=${e.ts} session_id=${e.session_id} project_id=${e.meta.project_id ?? "null"}]`,
        extractEventText(e),
      ].join("\n"),
    )
    .join("\n\n");

  return [
    `You are PiNest Memory Runner (run_id: ${runId}).`,
    "Review the unprocessed user messages below and update PiNest Memory via MCP (`memory_search`, `memory_get`, `memory_apply_patch`).",
    "",
    "Context rules:",
    "- The messages below are the complete, unmodified text of `user_message` events across every project. No assistant, tool, permission, or session events are included.",
    "- Session context is fetched on demand. The PiNest MCP server also exposes `session_list`, `session_search`, `session_read`, `session_context`, `event_get`, and `events_after`.",
    "- If a message is short, ambiguous, refers to earlier work, or depends on what the assistant did, read the surrounding session before deciding. Do not fill gaps by assumption.",
    "- `session_read`, `session_search`, and `session_context` cap event text at 2000 characters; use `event_get` for one event's complete payload and text before citing it.",
    "",
    "Strict curation rules:",
    "1. Store ONLY durable higher-level user intent, standing preferences, environment/infra capabilities (SSH, tools, host paths), and project-specific invariants or pitfalls.",
    "2. Do NOT store transient implementation logs, test run counts, commit hashes, or intermediate debugging play-by-play.",
    "3. Choose the scope by reach: `global` for durable knowledge that is not specific to one project, `project:<id>` for knowledge specific to that project. Keep the two scopes strictly separated.",
    "4. Every `put` MUST cite exact `event_id`, `stated_at` (= event `ts`), and verbatim `quote` substring from the source event.",
    "5. Use `patch_id` prefixed with `${runId}:` for idempotency. If nothing durable changed, make no patch.",
    "",
    "Unprocessed user messages:",
    digest,
  ].join("\n");
}

/**
 * Memory Runner: executes a clean-profile Pi session connected solely to the
 * Hub's `/mcp` server to curate Global and Project Memory.
 */
export class MemoryRunner {
  private readonly config: MemoryRunnerConfig;
  private readonly client: HubHttpClient;
  private readonly pi: PiRuntime;
  private readonly runAgentOverride?: MemoryRunnerOptions["runAgent"];
  private readonly logger: (message: string) => void;
  private running = false;

  constructor(options: MemoryRunnerOptions) {
    this.config = options.config;
    this.logger = options.logger ?? ((m) => console.info(m));
    this.client = new HubHttpClient({
      baseUrl: this.config.hubUrl,
      token: this.config.memoryToken,
    });
    this.pi =
      options.pi ?? new PiRuntime({ agentDir: this.config.agentDir });
    if (options.runAgent !== undefined) {
      this.runAgentOverride = options.runAgent;
    }
  }

  async runOnce(): Promise<MemoryRunResult> {
    if (this.running) {
      return { ran: false, skippedReason: "already_running" };
    }
    this.running = true;
    try {
      if (this.config.onlyWhenIdle) {
        const idle = await this.isHubIdle();
        if (!idle) {
          return { ran: false, skippedReason: "hub_busy" };
        }
      }

      const cursor = await this.client.getCursor(this.config.cursorName);
      const afterSeq = cursor?.seq ?? 0;
      const expectedEventId = cursor?.last_processed_event_id ?? null;

      const events = await this.client.readEvents({
        after_seq: afterSeq,
        kinds: AUTO_CONTEXT_EVENT_KINDS,
        limit: AUTO_CONTEXT_LIMIT,
      });
      if (events.length === 0) {
        return { ran: false, skippedReason: "no_new_events" };
      }

      const first = events[0]!;
      const last = events[events.length - 1]!;
      const fromSeq = first.seq ?? afterSeq + 1;
      const toSeq = last.seq ?? fromSeq;
      const runId = `memory-${fromSeq}-${toSeq}`;
      const startedAt = nowRfc3339();
      const sessionCount = new Set(events.map((e) => e.session_id)).size;

      const mcpServer: McpServerSpec = {
        type: "http",
        name: "pi-nest-memory",
        url: `${this.client.baseUrl}/mcp`,
        headers: [
          { name: "Authorization", value: `Bearer ${this.config.memoryToken}` },
        ],
      };

      try {
        const prompt = buildMemoryPrompt(runId, events);
        const turnSummary = this.runAgentOverride
          ? await this.runAgentOverride({ runId, prompt, mcpServer })
          : await this.executePiMemoryRunTurn(runId, prompt, mcpServer);

        await this.client.setCursor(
          this.config.cursorName,
          last.event_id,
          expectedEventId,
        );

        const payload: MemoryRunPayload = {
          run_id: runId,
          status: "completed",
          from_seq: fromSeq,
          to_seq: toSeq,
          from_event_id: first.event_id,
          from_session_id: first.session_id,
          to_event_id: last.event_id,
          event_count: events.length,
          session_count: sessionCount,
          started_at: startedAt,
          finished_at: nowRfc3339(),
          memory_ops: [],
          turn: {
            harness: "pi",
            model: turnSummary.model,
            total_tokens: turnSummary.totalTokens,
            tools: turnSummary.tools,
          },
        };
        await this.recordMemoryRun(payload);
        return { ran: true, runId, eventCount: events.length };
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        const payload: MemoryRunPayload = {
          run_id: runId,
          status: "failed",
          from_seq: fromSeq,
          to_seq: toSeq,
          from_event_id: first.event_id,
          from_session_id: first.session_id,
          to_event_id: last.event_id,
          event_count: events.length,
          session_count: sessionCount,
          started_at: startedAt,
          finished_at: nowRfc3339(),
          memory_ops: [],
          error: message,
        };
        await this.recordMemoryRun(payload).catch(() => undefined);
        return { ran: true, runId, eventCount: events.length, error: message };
      }
    } finally {
      this.running = false;
    }
  }

  private async isHubIdle(): Promise<boolean> {
    try {
      const res = await fetch(`${this.client.baseUrl}/api/hub`, {
        headers: { Authorization: `Bearer ${this.config.memoryToken}` },
      });
      if (!res.ok) return true;
      const body = (await res.json()) as { idle?: boolean };
      return body.idle !== false;
    } catch {
      return true;
    }
  }

  private async executePiMemoryRunTurn(
    runId: string,
    prompt: string,
    mcpServer: McpServerSpec,
  ): Promise<{
    model: string;
    totalTokens: number;
    tools: Record<string, number>;
  }> {
    await mkdir(this.config.workDir, { recursive: true });
    const tools: Record<string, number> = {};
    let totalTokens = 0;

    const handle: PiSessionHandle = await this.pi.spawnSession({
      cwd: this.config.workDir,
      sessionId: `${runId}-${newUuidv7()}`,
      ...(this.config.model === undefined ? {} : { model: this.config.model }),
      mcpServers: [mcpServer],
      // Clean profile: disable built-in shell/fs tools on Pi; allow MCP only.
      tools: [],
      onUpdate: (ev) => {
        if (ev.kind === "tool_call") {
          tools[ev.name] = (tools[ev.name] ?? 0) + 1;
        } else if (ev.kind === "usage") {
          totalTokens += ev.total_tokens;
        }
      },
      // Reject all local side-effect permission prompts in the clean memory profile.
      onPermissionRequest: async () => "reject_once",
      logger: this.logger,
    });

    try {
      await handle.prompt([{ type: "text", text: prompt }]);
      const model =
        handle.configOptions.find((o) => o.category === "model")
          ?.current_value ??
        this.config.model ??
        "pi";
      return { model, totalTokens, tools };
    } finally {
      await handle.close();
    }
  }

  private async recordMemoryRun(payload: MemoryRunPayload): Promise<void> {
    const event = createCanonicalEvent({
      session_id: MEMORY_RUN_SESSION,
      actor: "system",
      kind: "memory_run",
      payload,
      meta: {
        node_id: "memory-runner",
        host_os: detectHostOs(),
        project_id: null,
        git_head: null,
        generation: 1,
      },
    });
    await this.client.appendEvent(event);
  }
}

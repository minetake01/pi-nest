import { mkdir } from "node:fs/promises";
import {
  HubHttpClient,
  META_RUN_SESSION,
  createCanonicalEvent,
  extractEventText,
  newUuidv7,
  nowRfc3339,
  type CanonicalEvent,
  type EventKind,
  type MetaRunPayload,
} from "@pi-nest/shared";
import type { HostOs } from "@pi-nest/shared";
import type { AcpMcpServerSpec } from "./acp-client.js";
import { HarnessRegistry } from "./adapters/registry.js";
import type { AgentSessionHandle } from "./adapters/types.js";
import type { MetaRunnerConfig } from "./config.js";

function detectHostOs(): HostOs {
  if (process.platform === "win32") return "windows";
  if (process.platform === "darwin") return "macos";
  return "linux";
}

const RELEVANT_EVENT_KINDS: EventKind[] = [
  "user_message",
  "assistant_message",
  "permission",
  "session_meta",
  "session_workspace",
];

export interface MetaRunResult {
  ran: boolean;
  skippedReason?: string;
  runId?: string;
  eventCount?: number;
  error?: string;
}

export interface MetaRunnerOptions {
  config: MetaRunnerConfig;
  registry?: HarnessRegistry;
  /** Optional hook for deterministic tests. */
  runAgent?: (input: {
    runId: string;
    prompt: string;
    mcpServer: AcpMcpServerSpec;
  }) => Promise<{ model: string; totalTokens: number; tools: Record<string, number> }>;
  logger?: (message: string) => void;
}

function buildMetaPrompt(
  runId: string,
  events: readonly CanonicalEvent[],
): string {
  const digest = events
    .slice(0, 120)
    .map((e) => {
      const text = extractEventText(e).replace(/\s+/gu, " ").slice(0, 300);
      return `- [seq=${e.seq} id=${e.event_id} session=${e.session_id} project=${e.meta.project_id ?? "global"} actor=${e.actor} kind=${e.kind} ts=${e.ts}] ${text}`;
    })
    .join("\n");

  return [
    `You are PiNest Meta (run_id: ${runId}).`,
    "Review the unprocessed events below and update PiNest Memory via MCP (`memory_search`, `memory_get`, `memory_apply_patch`).",
    "",
    "Strict curation rules:",
    "1. Store ONLY durable higher-level user intent, standing preferences, environment/infra capabilities (SSH, tools, host paths), and project-specific invariants or pitfalls.",
    "2. Do NOT store transient implementation logs, test run counts, commit hashes, or intermediate debugging play-by-play.",
    "3. Keep `global` and `project:<id>` scopes strictly separated.",
    "4. Every `put` MUST cite exact `event_id`, `stated_at` (= event `ts`), and verbatim `quote` substring from the source event.",
    "5. Use `patch_id` prefixed with `${runId}:` for idempotency. If nothing durable changed, make no patch.",
    "",
    "Unprocessed events:",
    digest,
  ].join("\n");
}

/**
 * Scale 3 (Meta) runner: executes any configured ACP harness (default: built-in
 * clean-profile Pi; swappable to `agy`, `dsh`, `claude`) connected solely to
 * the Hub's `/mcp` server to curate Global and Project Memory.
 */
export class MetaRunner {
  private readonly config: MetaRunnerConfig;
  private readonly client: HubHttpClient;
  private readonly registry: HarnessRegistry;
  private readonly runAgentOverride?: MetaRunnerOptions["runAgent"];
  private readonly logger: (message: string) => void;
  private running = false;

  constructor(options: MetaRunnerOptions) {
    this.config = options.config;
    this.logger = options.logger ?? ((m) => console.info(m));
    this.client = new HubHttpClient({
      baseUrl: this.config.hubUrl,
      token: this.config.metaToken,
    });
    this.registry =
      options.registry ??
      new HarnessRegistry({
        agentDir: this.config.agentDir,
        ...(this.config.dshPatchPath === undefined
          ? {}
          : { dshPatchPath: this.config.dshPatchPath }),
      });
    if (options.runAgent !== undefined) {
      this.runAgentOverride = options.runAgent;
    }
  }

  async runOnce(): Promise<MetaRunResult> {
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

      const rawEvents = await this.client.readEvents({
        after_seq: afterSeq,
        kinds: RELEVANT_EVENT_KINDS,
        limit: 500,
      });
      const events = rawEvents.filter((e) => e.session_id !== META_RUN_SESSION);
      if (events.length === 0) {
        return { ran: false, skippedReason: "no_new_events" };
      }

      const first = events[0]!;
      const last = events[events.length - 1]!;
      const fromSeq = first.seq ?? afterSeq + 1;
      const toSeq = last.seq ?? fromSeq;
      const runId = `meta-${fromSeq}-${toSeq}`;
      const startedAt = nowRfc3339();
      const sessionCount = new Set(events.map((e) => e.session_id)).size;

      const mcpServer: AcpMcpServerSpec = {
        type: "http",
        name: "pi-nest-meta",
        url: `${this.client.baseUrl}/mcp`,
        headers: [
          { name: "Authorization", value: `Bearer ${this.config.metaToken}` },
        ],
      };

      try {
        const prompt = buildMetaPrompt(runId, events);
        const turnSummary = this.runAgentOverride
          ? await this.runAgentOverride({ runId, prompt, mcpServer })
          : await this.executeAcpMetaTurn(runId, prompt, mcpServer);

        await this.client.setCursor(
          this.config.cursorName,
          last.event_id,
          expectedEventId,
        );

        const payload: MetaRunPayload = {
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
            harness: this.config.harness,
            model: turnSummary.model,
            total_tokens: turnSummary.totalTokens,
            tools: turnSummary.tools,
          },
        };
        await this.recordMetaRun(payload);
        return { ran: true, runId, eventCount: events.length };
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        const payload: MetaRunPayload = {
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
        await this.recordMetaRun(payload).catch(() => undefined);
        return { ran: true, runId, eventCount: events.length, error: message };
      }
    } finally {
      this.running = false;
    }
  }

  private async isHubIdle(): Promise<boolean> {
    try {
      const res = await fetch(`${this.client.baseUrl}/api/hub`, {
        headers: { Authorization: `Bearer ${this.config.metaToken}` },
      });
      if (!res.ok) return true;
      const body = (await res.json()) as { idle?: boolean };
      return body.idle !== false;
    } catch {
      return true;
    }
  }

  private async executeAcpMetaTurn(
    runId: string,
    prompt: string,
    mcpServer: AcpMcpServerSpec,
  ): Promise<{
    model: string;
    totalTokens: number;
    tools: Record<string, number>;
  }> {
    await mkdir(this.config.workDir, { recursive: true });
    const adapter = this.registry.get(this.config.harness);
    const tools: Record<string, number> = {};
    let totalTokens = 0;

    const handle: AgentSessionHandle = await adapter.spawnSession({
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
      // Reject all local side-effect permission prompts in Meta clean profile.
      onPermissionRequest: async () => "reject_once",
      logger: this.logger,
    });

    try {
      await handle.prompt([{ type: "text", text: prompt }]);
      const model =
        handle.configOptions.find((o) => o.category === "model")
          ?.current_value ??
        this.config.model ??
        this.config.harness;
      return { model, totalTokens, tools };
    } finally {
      await handle.close();
    }
  }

  private async recordMetaRun(payload: MetaRunPayload): Promise<void> {
    const event = createCanonicalEvent({
      session_id: META_RUN_SESSION,
      actor: "system",
      kind: "meta_run",
      payload,
      meta: {
        node_id: "meta-runner",
        host_os: detectHostOs(),
        project_id: null,
        git_head: null,
        generation: 1,
      },
    });
    await this.client.appendEvent(event);
  }
}

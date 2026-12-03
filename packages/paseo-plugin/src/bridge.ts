import type { PaseoApi } from "@getpaseo/client";
import type {
  PluginHookAgent,
  PluginSessionOpenRequest,
} from "@getpaseo/plugin/server";
import type {
  AgentPermissionRequest,
  AgentTimelineItem,
} from "@getpaseo/protocol/agent-types";
import { evaluatePermissionCommand } from "@pi-nest/guard";
import {
  BlobMemoryProvider,
  formatGlobalMemoryMarkdown,
} from "@pi-nest/memory";
import { MemoryRecallObserver } from "@pi-nest/observer";
import {
  HubHttpClient,
  createCanonicalEvent,
  memoryScopesForProject,
  nowRfc3339,
  type EventMeta,
  type HarnessId,
  type HubClient,
} from "@pi-nest/shared";
import { PaseoProjectResolver } from "./project.js";
import type { EffectivePinestConfig } from "./settings.js";
import {
  extractPermissionCommand,
  mapTimelineItemToEvents,
} from "./timeline-mapper.js";

function mapProviderToHarness(provider: string): HarnessId {
  const lower = provider.toLowerCase();
  if (lower.includes("dsh") || lower.includes("deepseek")) return "dsh";
  if (lower.includes("agy") || lower.includes("antigravity")) return "agy";
  if (lower.includes("claude")) return "claude";
  if (lower === "pi" || lower.includes("pi-")) return "pi";
  return "custom";
}

interface AgentRecordState {
  metaWritten: boolean;
  recordedKeys: Set<string>;
  observer: MemoryRecallObserver | null;
}

export class PinestPaseoBridge {
  private readonly getConfig: () => EffectivePinestConfig | null;
  private readonly projectResolver = new PaseoProjectResolver();
  private readonly agents = new Map<string, AgentRecordState>();
  private readonly createClient: (config: EffectivePinestConfig) => HubClient;

  constructor(
    getConfig: () => EffectivePinestConfig | null,
    createClient?: (config: EffectivePinestConfig) => HubClient,
  ) {
    this.getConfig = getConfig;
    this.createClient =
      createClient ??
      ((config) =>
        new HubHttpClient({
          baseUrl: config.hubUrl,
          token: config.hubToken,
        }));
  }

  private stateFor(agentId: string): AgentRecordState {
    let state = this.agents.get(agentId);
    if (state === undefined) {
      state = {
        metaWritten: false,
        recordedKeys: new Set(),
        observer: null,
      };
      this.agents.set(agentId, state);
    }
    return state;
  }

  private buildMeta(
    config: EffectivePinestConfig,
    projectId: string | null,
  ): EventMeta {
    return {
      node_id: config.nodeId,
      host_os: config.hostOs,
      project_id: projectId,
      git_head: null,
      generation: 1,
    };
  }

  async onAgentOpenBefore(
    request: PluginSessionOpenRequest,
  ): Promise<PluginSessionOpenRequest> {
    const config = this.getConfig();
    if (config === null || request.background || request.purpose === "history") {
      return request;
    }

    const client = this.createClient(config);
    const projectId = await this.projectResolver.resolve(request.cwd, client);
    const nextMcpServers = { ...request.mcpServers };

    if (config.injectMcp) {
      const mcpUrl =
        projectId !== null
          ? `${config.hubUrl}/mcp?project_id=${encodeURIComponent(projectId)}`
          : `${config.hubUrl}/mcp`;
      nextMcpServers["pi-nest"] = {
        type: "http",
        url: mcpUrl,
        headers: {
          Authorization: `Bearer ${config.hubToken}`,
        },
        alwaysLoad: true,
      };
    }

    let nextAppendSystemPrompt = request.appendSystemPrompt
      ? [...request.appendSystemPrompt]
      : undefined;

    if (config.injectGlobalMemory) {
      try {
        const memory = new BlobMemoryProvider({
          reader: client,
          blobs: client,
          projectId: () => projectId,
          readScopes: memoryScopesForProject(projectId),
        });
        const core = await memory.getGlobalCore();
        const markdown = formatGlobalMemoryMarkdown(core);
        if (markdown.trim().length > 0) {
          nextAppendSystemPrompt = [...(nextAppendSystemPrompt ?? []), markdown];
        }
      } catch {
        // Hub unreachable: do not block session start.
      }
    }

    return {
      ...request,
      mcpServers: nextMcpServers,
      ...(nextAppendSystemPrompt === undefined
        ? {}
        : { appendSystemPrompt: nextAppendSystemPrompt }),
    };
  }

  async onPermissionBefore(
    agent: PluginHookAgent,
    request: AgentPermissionRequest,
    paseo: PaseoApi,
  ): Promise<void> {
    const config = this.getConfig();
    if (config === null || config.approvalMode === "off" || agent.background) {
      return;
    }
    if (request.kind !== "tool") {
      return;
    }

    const command = extractPermissionCommand(request);
    const verdict = evaluatePermissionCommand(command ?? undefined, {
      mode: config.approvalMode,
      allow: config.guardAllow,
    });

    const client = this.createClient(config);
    const projectId = await this.projectResolver.resolve(agent.cwd, client);
    const meta = this.buildMeta(config, projectId);

    if (verdict.decision === "allow") {
      await paseo.agents.ref(agent.id).respondToPermission({
        requestId: request.id,
        response: { behavior: "allow" },
      });
      await this.appendSafe(
        client,
        createCanonicalEvent({
          session_id: agent.id,
          actor: "gate",
          kind: "permission",
          payload: {
            request_id: request.id,
            tool_name: request.name,
            title: request.title ?? request.name,
            ...(command === null ? {} : { command }),
            decision: "allow",
            decided_by: "gate",
            reason: verdict.reason,
          },
          meta,
          ts: nowRfc3339(),
        }),
      );
      return;
    }

    if (verdict.decision === "reject") {
      await paseo.agents.ref(agent.id).respondToPermission({
        requestId: request.id,
        response: { behavior: "deny", message: verdict.reason },
      });
      await this.appendSafe(
        client,
        createCanonicalEvent({
          session_id: agent.id,
          actor: "gate",
          kind: "permission",
          payload: {
            request_id: request.id,
            tool_name: request.name,
            title: request.title ?? request.name,
            ...(command === null ? {} : { command }),
            decision: "reject",
            decided_by: "gate",
            reason: verdict.reason,
          },
          meta,
          ts: nowRfc3339(),
        }),
      );
    }
    // verdict.decision === "ask": leave pending for human approval in Paseo UI/mobile.
  }

  async onTurnAfter(
    agent: PluginHookAgent,
    turnId: string | null,
    paseo: PaseoApi,
  ): Promise<void> {
    const config = this.getConfig();
    if (config === null || agent.background) {
      return;
    }

    const client = this.createClient(config);
    const projectId = await this.projectResolver.resolve(agent.cwd, client);
    const meta = this.buildMeta(config, projectId);
    const state = this.stateFor(agent.id);

    if (!state.metaWritten) {
      state.metaWritten = true;
      await this.appendSafe(
        client,
        createCanonicalEvent({
          session_id: agent.id,
          actor: "system",
          kind: "session_meta",
          payload: {
            cwd: agent.cwd,
            title: agent.title,
            harness: mapProviderToHarness(agent.provider),
            generation: 1,
          },
          meta,
          ts: nowRfc3339(),
        }),
      );
    }

    const page = await paseo.agents.ref(agent.id).timeline.refetch({
      direction: "tail",
      limit: 1,
      wholeTurns: true,
    });

    const entries = page.entries.filter(
      (entry) => turnId === null || entry.turnId === turnId,
    );

    const newToolCalls: Array<{ name: string; input: unknown; eventId: string }> =
      [];
    let lastThought: string | undefined;

    for (const entry of entries) {
      const item: AgentTimelineItem = entry.item;
      if (item.type === "plugin") continue;

      const dedupeKey = `${entry.seqStart}:${item.type}:${
        item.type === "tool_call" ? `${item.callId}:${item.status}` : ""
      }`;
      if (state.recordedKeys.has(dedupeKey)) {
        continue;
      }
      state.recordedKeys.add(dedupeKey);

      const ts =
        typeof entry.timestamp === "string" ? entry.timestamp : nowRfc3339();
      const events = mapTimelineItemToEvents(agent.id, item, meta, ts);
      for (const ev of events) {
        await this.appendSafe(client, ev);
        if (ev.kind === "tool_call") {
          const payload = ev.payload as { name: string; input: unknown };
          newToolCalls.push({
            name: payload.name,
            input: payload.input,
            eventId: ev.event_id,
          });
        } else if (ev.kind === "thought") {
          lastThought = (ev.payload as { text: string }).text;
        }
      }
    }

    if (config.observerMode === "off" || newToolCalls.length === 0) {
      return;
    }

    if (state.observer === null) {
      const memory = new BlobMemoryProvider({
        reader: client,
        blobs: client,
        projectId: () => projectId,
        readScopes: memoryScopesForProject(projectId),
      });
      state.observer = new MemoryRecallObserver({
        mode: config.observerMode,
        memory,
        reader: client,
      });
    }
    state.observer.resetTurnBudget();

    const latestTool = newToolCalls[newToolCalls.length - 1]!;
    const note = await state.observer.observe(
      {
        session_id: agent.id,
        project_id: projectId,
        tool_name: latestTool.name,
        tool_input: latestTool.input,
        ...(lastThought === undefined ? {} : { thought: lastThought }),
        target_event_id: latestTool.eventId,
      },
      false,
    );

    if (note === null) {
      return;
    }

    await this.appendSafe(
      client,
      createCanonicalEvent({
        session_id: agent.id,
        actor: "observer",
        kind: "observer_note",
        payload: note,
        meta,
        ts: nowRfc3339(),
      }),
    );

    if (config.observerMode === "active") {
      await paseo.agents.ref(agent.id).timeline.append({
        type: "plugin",
        id: `pi-nest-observer-${latestTool.eventId}`,
        kind: "observer_note",
        version: 1,
        data: {
          content: note.content,
          unitIds: note.unit_ids,
        },
      });
    }
  }

  private async appendSafe(
    client: HubClient,
    event: ReturnType<typeof createCanonicalEvent>,
  ): Promise<void> {
    try {
      await client.appendEvent(event);
    } catch {
      // Never crash Paseo agent turns if Hub is temporarily unreachable.
    }
  }
}

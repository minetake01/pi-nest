import { join } from "node:path";
import {
  HubHttpClient,
  PROTOCOL_METHODS,
  memoryScopesForProject,
  newUuidv7,
  parseNodeSetDefaultsParams,
  splitModelReference,
  type MemoryUnit,
  type NodeRuntimeConfig,
  type PromptBlock,
} from "@pi-nest/shared";
import {
  BlobMemoryProvider,
  formatGlobalMemoryMarkdown,
} from "@pi-nest/memory";
import { MemoryRecallObserver } from "@pi-nest/observer";
import { ApprovalGate } from "./approval-gate.js";
import { SessionBinding } from "./binding.js";
import { deriveWsUrl, type NodeConfig } from "./config.js";
import { NodeIdentityStore } from "./identity.js";
import {
  PiRuntime,
  type McpServerSpec,
  type PiSessionHandle,
  type PiUpdateEvent,
} from "./pi-runtime.js";
import { ProjectResolver, readGitInfo } from "./project-resolver.js";
import { EventRecorder } from "./recorder.js";
import { ScratchWorkspaces } from "./scratch.js";
import { SessionMonitor } from "./session-monitor.js";
import type { MonitorToolUse } from "./session-monitor-model.js";
import { readWorkspaceSnapshot } from "./workspace-read.js";
import { NodeTransport } from "./ws-client.js";

/** Global Memory enters Pi's system prompt; no harness file is written. */
export function systemPromptForGlobalMemory(
  units: readonly MemoryUnit[],
): string[] | undefined {
  return units.length === 0
    ? undefined
    : [formatGlobalMemoryMarkdown(units)];
}

interface LiveSession {
  sessionId: string;
  cwd: string;
  binding: SessionBinding;
  handle: PiSessionHandle;
  recorder: EventRecorder;
  observer: MemoryRecallObserver;
  monitor: SessionMonitor | null;
  monitorTurnId: number | null;
  turnThought: string;
  turnTools: MonitorToolUse[];
  thoughtBuf: string;
  textBuf: string;
  running: boolean;
}

export interface NodeRuntimeOptions {
  config: NodeConfig;
  pi?: PiRuntime;
  logger?: (message: string) => void;
}

/**
 * PiNest Node runtime. Connects outbound to the Hub via PiNest's internal
 * protocol, drives the in-process Pi runtime, records normalized canonical
 * events, gates Pi tool permission requests, injects Global Memory into Pi's
 * system prompt, and runs the memory-recall Observer.
 */
export class NodeRuntime {
  readonly config: NodeConfig;
  readonly client: HubHttpClient;
  readonly pi: PiRuntime;
  private identity: NodeIdentityStore | null = null;
  private readonly projects: ProjectResolver;
  private readonly scratch: ScratchWorkspaces;
  private readonly gate: ApprovalGate;
  private readonly transport: NodeTransport;
  private readonly sessions = new Map<string, LiveSession>();
  private readonly logger: (message: string) => void;

  constructor(options: NodeRuntimeOptions) {
    this.config = options.config;
    this.logger = options.logger ?? ((m) => console.info(m));
    this.client = new HubHttpClient({
      baseUrl: this.config.hubUrl,
      token: this.config.hubToken,
    });
    this.pi =
      options.pi ?? new PiRuntime({ agentDir: this.config.agentDir });

    this.projects = new ProjectResolver({
      client: this.client,
      mapPath: join(this.config.stateDir, "projects.json"),
    });
    this.scratch = new ScratchWorkspaces(
      join(this.config.stateDir, "workspaces"),
    );

    this.gate = new ApprovalGate({
      policy: () => ({
        mode: this.config.approvalMode,
        allow: this.config.guardAllow,
      }),
      notifyUi: (req) => {
        this.transport.notify(PROTOCOL_METHODS.sessionPermissionRequested, {
          ...req,
        });
      },
      recordDecision: async (sessionId, payload) => {
        const live = this.sessions.get(sessionId);
        if (live !== undefined) {
          await live.recorder.recordPermission(payload);
        }
      },
    });

    this.transport = new NodeTransport({
      wsUrl: deriveWsUrl(this.config.hubUrl),
      token: this.config.hubToken,
      nodeId: this.config.nodeId,
      hostOs: this.config.hostOs,
      heartbeatIntervalMs: 15_000,
      nextEpoch: () => this.identity?.nextEpoch() ?? 1,
      onRegistered: (epoch) => {
        this.client.setNodeEpoch(epoch);
      },
      getProjects: async () => this.projects.knownProjects(),
      getHarnesses: async () => [await this.pi.inspect()],
      getSessions: async () =>
        [...this.sessions.values()].map((s) => ({
          session_id: s.sessionId,
          project_id: s.binding.projectId,
          harness: "pi",
          generation: 1,
        })),
      getConfig: () => this.runtimeConfig(),
      onRequest: (method, params) => this.handleHubRequest(method, params),
      logger: this.logger,
    });
  }

  runtimeConfig(): NodeRuntimeConfig {
    return {
      approval_mode: this.config.approvalMode,
      observer_mode: this.config.observerMode,
      observer_model: this.config.observerModel,
      guard_allow: [...this.config.guardAllow],
    };
  }

  async start(): Promise<void> {
    this.identity = await NodeIdentityStore.open(this.config.stateDir);
    await this.transport.start();
  }

  async stop(): Promise<void> {
    for (const live of this.sessions.values()) {
      this.gate.cancelSession(live.sessionId);
      live.monitor?.close();
      await live.handle.close().catch(() => undefined);
    }
    this.sessions.clear();
    await this.transport.stop();
  }

  private mcpServerFor(projectId: string | null): McpServerSpec {
    const qs =
      projectId === null ? "" : `?project_id=${encodeURIComponent(projectId)}`;
    return {
      type: "http",
      name: "pi-nest",
      url: `${this.client.baseUrl}/mcp${qs}`,
      headers: [
        { name: "Authorization", value: `Bearer ${this.config.hubToken}` },
      ],
    };
  }

  private async handleHubRequest(
    method: string,
    params: Record<string, unknown>,
  ): Promise<unknown> {
    switch (method) {
      case PROTOCOL_METHODS.agentHarnessesInspect: {
        return { node_id: this.config.nodeId, harnesses: [await this.pi.inspect()] };
      }

      case PROTOCOL_METHODS.agentAuthLogin: {
        const res = await this.pi.login({
          ...(typeof params["api_key"] === "string"
            ? { api_key: params["api_key"] }
            : {}),
          ...(typeof params["provider"] === "string"
            ? { provider: params["provider"] }
            : {}),
        });
        await this.transport.reportStatus([await this.pi.inspect()], this.runtimeConfig());
        return res;
      }

      case PROTOCOL_METHODS.agentNodeModels: {
        return await this.pi.nodeModels();
      }

      case PROTOCOL_METHODS.agentNodeSetDefaults: {
        const input = parseNodeSetDefaultsParams(params);
        const reference = splitModelReference(input.model);
        if (reference === null) {
          throw new Error(`Model must be "provider/model-id": ${input.model}`);
        }
        return await this.pi.setNodeDefaults({
          provider: reference.provider,
          modelId: reference.id,
          ...(input.thinking_level === undefined
            ? {}
            : { thinkingLevel: input.thinking_level }),
        });
      }

      case PROTOCOL_METHODS.agentSessionCreate: {
        const requestedHarness = params["harness"];
        if (requestedHarness !== undefined && requestedHarness !== "pi") {
          throw new Error(
            `PiNest is Pi-only; unsupported harness: ${String(requestedHarness)}`,
          );
        }
        const sessionId = newUuidv7();
        const cwd =
          typeof params["cwd"] === "string" && params["cwd"].length > 0
            ? params["cwd"]
            : await this.scratch.create(sessionId);

        const resolvedProject =
          typeof params["project_id"] === "string"
            ? params["project_id"]
            : typeof params["cwd"] === "string"
              ? (await this.projects.resolve(cwd)).projectId
              : null;

        const git = await readGitInfo(cwd);
        const binding = new SessionBinding({
          cwd,
          projectId: resolvedProject,
          git,
          bound: resolvedProject !== null,
        });
        const recorder = new EventRecorder({
          writer: this.client,
          blobs: this.client,
          sessionId,
          nodeId: this.config.nodeId,
          hostOs: this.config.hostOs,
          binding,
          generation: 1,
        });

        const memory = new BlobMemoryProvider({
          reader: this.client,
          blobs: this.client,
          projectId: () => binding.projectId,
          readScopes: memoryScopesForProject(binding.projectId),
        });
        const observer = new MemoryRecallObserver({
          mode: this.config.observerMode,
          memory,
          reader: this.client,
        });

        let appendSystemPrompt: string[] | undefined;
        try {
          const globalCore = await memory.getGlobalCore();
          appendSystemPrompt = systemPromptForGlobalMemory(globalCore);
        } catch (error) {
          this.logger(
            `[node] global memory load skipped: ${error instanceof Error ? error.message : String(error)}`,
          );
        }

        let liveRef: LiveSession | null = null;

        const handle = await this.pi.spawnSession({
          cwd,
          sessionId,
          ...(typeof params["model"] === "string"
            ? { model: params["model"] }
            : {}),
          mcpServers: [this.mcpServerFor(binding.projectId)],
          ...(appendSystemPrompt === undefined ? {} : { appendSystemPrompt }),
          onUpdate: (ev) => {
            if (liveRef !== null) {
              this.handleAgentUpdate(liveRef, ev);
            }
          },
          onPermissionRequest: (req) => this.gate.handle(sessionId, req),
          logger: this.logger,
        });

        liveRef = {
          sessionId,
          cwd,
          binding,
          handle,
          recorder,
          observer,
          monitor: null,
          monitorTurnId: null,
          turnThought: "",
          turnTools: [],
          thoughtBuf: "",
          textBuf: "",
          running: false,
        };
        const liveSession: LiveSession = liveRef;
        this.sessions.set(sessionId, liveSession);
        if (this.config.sessionMonitor !== null) {
          const monitorConfig = this.config.sessionMonitor;
          liveSession.monitor = new SessionMonitor({
            config: monitorConfig,
            memory,
            readProjectId: () => liveSession.binding.projectId,
            readTurn: () => ({
              thought: liveSession.turnThought,
              tools: [...liveSession.turnTools],
            }),
            readWorkspace: () =>
              readWorkspaceSnapshot(liveSession.cwd, liveSession.binding.git),
            deliver: async (delivery) => {
              if (
                !liveSession.running ||
                liveSession.monitorTurnId !== delivery.turn_id
              ) {
                return false;
              }
              const result = await liveSession.handle
                .steer(delivery.content)
                .catch(() => ({
                  accepted: false,
                  delivered: "unsupported" as const,
                }));
              if (!result.accepted) return false;
              if (
                !liveSession.running ||
                liveSession.monitorTurnId !== delivery.turn_id
              ) {
                return false;
              }
              await liveSession.recorder.recordObserverNote({
                mode: "active",
                delivered: "steer",
                content: delivery.content,
                unit_ids: delivery.unit_ids,
                evidence: delivery.evidence,
                ...(delivery.target_event_id === undefined
                  ? {}
                  : { target_event_id: delivery.target_event_id }),
                duration_ms: delivery.duration_ms,
                session_monitor: {
                  phase: delivery.phase,
                  model_type: delivery.model_type,
                  model: delivery.model,
                  ...(delivery.confidence === undefined
                    ? {}
                    : { confidence: delivery.confidence }),
                },
              });
              return true;
            },
            logger: this.logger,
          });
        }

        await recorder.recordSessionMeta({
          cwd,
          title: null,
          harness: "pi",
          model:
            handle.configOptions.find((o) => o.category === "model")
              ?.current_value ?? null,
          git_branch: git.branch,
          generation: 1,
        });

        return {
          session_id: sessionId,
          harness: "pi",
          project_id: binding.projectId,
          cwd,
          config_options: handle.configOptions,
          available_commands: handle.availableCommands,
        };
      }

      case PROTOCOL_METHODS.agentSessionPrompt: {
        const sessionId = String(params["session_id"]);
        const blocks = params["blocks"] as PromptBlock[];
        const live = this.requireSession(sessionId);
        if (live.running) {
          throw new Error(`Session ${sessionId} already has a running turn`);
        }
        live.running = true;
        live.observer.resetTurnBudget();
        live.turnThought = "";
        live.turnTools = [];
        live.monitorTurnId = null;

        const userText = blocks
          .filter((b) => b.type === "text")
          .map((b) => b.text ?? "")
          .join("\n");
        const userEvent = await live.recorder.recordUserMessage({
          text: userText,
          source: "user",
        });

        try {
          // Start Pi's turn before arming the monitor: an immediate initial
          // supplement must be steered into a turn that already exists.
          const promptResult = live.handle.prompt(blocks);
          live.monitorTurnId =
            live.monitor?.startTurn({
              prompt: userText,
              userEventId: userEvent.event_id,
            }) ?? null;
          const result = await promptResult;
          await this.flushBuffers(live);
          await live.recorder.flush();
          return { stop_reason: result.stopReason };
        } finally {
          live.running = false;
          live.monitorTurnId = null;
          live.monitor?.endTurn();
        }
      }

      case PROTOCOL_METHODS.agentSessionSteer: {
        const sessionId = String(params["session_id"]);
        const text = String(params["text"]);
        const live = this.requireSession(sessionId);
        const res = await live.handle.steer(text);
        if (res.accepted) {
          await live.recorder.recordUserMessage({ text, source: "user" });
        }
        return res;
      }

      case PROTOCOL_METHODS.agentSessionCancel: {
        const sessionId = String(params["session_id"]);
        const live = this.requireSession(sessionId);
        this.gate.cancelSession(sessionId);
        await live.handle.cancel();
        return { ok: true };
      }

      case PROTOCOL_METHODS.agentSessionSetConfig: {
        const sessionId = String(params["session_id"]);
        const configId = String(params["config_id"]);
        const value = String(params["value"]);
        const live = this.requireSession(sessionId);
        const configOptions = await live.handle.setConfigOption(
          configId,
          value,
        );
        return { config_options: configOptions };
      }

      case PROTOCOL_METHODS.agentPermissionRespond: {
        const sessionId = String(params["session_id"]);
        const requestId = String(params["request_id"]);
        const decision = params["decision"] as
          | "allow_once"
          | "allow_always"
          | "reject_once"
          | "reject_always";
        const ok = this.gate.respond(sessionId, requestId, decision);
        return { ok };
      }

      default:
        throw new Error(`Unknown node RPC method: ${method}`);
    }
  }

  private requireSession(sessionId: string): LiveSession {
    const live = this.sessions.get(sessionId);
    if (live === undefined) {
      throw new Error(`Session ${sessionId} is not loaded on this node`);
    }
    return live;
  }

  private async flushBuffers(live: LiveSession): Promise<void> {
    if (live.thoughtBuf.trim().length > 0) {
      const text = live.thoughtBuf;
      live.thoughtBuf = "";
      await live.recorder.recordThought(text);
    }
    if (live.textBuf.trim().length > 0) {
      const text = live.textBuf;
      live.textBuf = "";
      await live.recorder.recordAssistantMessage(text);
    }
  }

  private handleAgentUpdate(live: LiveSession, ev: PiUpdateEvent): void {
    switch (ev.kind) {
      case "thought_chunk":
        live.thoughtBuf += ev.text;
        live.turnThought += ev.text;
        this.transport.notify(PROTOCOL_METHODS.sessionStream, {
          session_id: live.sessionId,
          kind: "thought",
          text: ev.text,
        });
        break;

      case "text_chunk":
        live.textBuf += ev.text;
        this.transport.notify(PROTOCOL_METHODS.sessionStream, {
          session_id: live.sessionId,
          kind: "text",
          text: ev.text,
        });
        break;

      case "tool_call": {
        live.turnTools.push({
          name: ev.name,
          ...(ev.title === undefined ? {} : { title: ev.title }),
          ...(ev.input === undefined
            ? {}
            : { input: JSON.stringify(ev.input).slice(0, 800) }),
        });
        if (live.turnTools.length > 32) {
          live.turnTools.splice(0, live.turnTools.length - 32);
        }
        void this.flushBuffers(live).then(async () => {
          const recorded = await live.recorder.recordToolCall({
            tool_call_id: ev.tool_call_id,
            name: ev.name,
            kind: ev.tool_kind,
            ...(ev.title === undefined ? {} : { title: ev.title }),
            ...(ev.input === undefined ? {} : { input: ev.input }),
          });
          this.transport.notify(PROTOCOL_METHODS.sessionStream, {
            session_id: live.sessionId,
            kind: "tool_start",
            tool_call_id: ev.tool_call_id,
            tool_name: ev.name,
          });
          void this.runRecallObserver(live, ev.name, ev.input, recorded.event_id);
        });
        break;
      }

      case "tool_result":
        void live.recorder.recordToolResult({
          tool_call_id: ev.tool_call_id,
          status: ev.status,
          text: ev.text,
        });
        this.transport.notify(PROTOCOL_METHODS.sessionStream, {
          session_id: live.sessionId,
          kind: "tool_update",
          tool_call_id: ev.tool_call_id,
          tool_status: ev.status,
        });
        break;

      case "usage":
        void live.recorder.recordTurnUsage({
          model:
            live.handle.configOptions.find((o) => o.category === "model")
              ?.current_value ?? null,
          input_tokens: ev.input_tokens,
          output_tokens: ev.output_tokens,
          cache_read_tokens: ev.cache_read_tokens,
          cache_write_tokens: ev.cache_write_tokens,
          reasoning_tokens: null,
          total_tokens: ev.total_tokens,
          cost_usd: ev.cost_usd,
          cost_from_provider: ev.cost_usd > 0,
          turn: null,
        });
        break;

      case "commands":
        this.transport.notify(PROTOCOL_METHODS.sessionStream, {
          session_id: live.sessionId,
          kind: "commands",
          commands: ev.commands,
        });
        break;

      case "config":
        this.transport.notify(PROTOCOL_METHODS.sessionStream, {
          session_id: live.sessionId,
          kind: "config",
          config_options: ev.config_options,
        });
        break;
    }
  }

  private async runRecallObserver(
    live: LiveSession,
    toolName: string,
    toolInput: unknown,
    targetEventId: string,
  ): Promise<void> {
    // Session Monitor owns automatic supplements while it is configured. The
    // tool-time recall observer must not deliver a second note for the same turn.
    if (live.monitor !== null) return;
    try {
      const note = await live.observer.observe(
        {
          session_id: live.sessionId,
          project_id: live.binding.projectId,
          tool_name: toolName,
          tool_input: toolInput,
          target_event_id: targetEventId,
        },
        live.handle.canSteer,
      );
      if (note === null) return;

      if (note.delivered === "steer" && live.running) {
        const res = await live.handle
          .steer(`[PiNest Memory]\n${note.content}`)
          .catch(() => ({ accepted: false, delivered: "unsupported" as const }));
        if (!res.accepted) {
          note.delivered = "ui_only";
        }
      }

      const recorded = await live.recorder.recordObserverNote(note);
      this.transport.notify(PROTOCOL_METHODS.sessionObserverNote, {
        session_id: live.sessionId,
        event_id: recorded.event_id,
        content: note.content,
        unit_ids: note.unit_ids,
        evidence: note.evidence,
        delivered: note.delivered,
      });
    } catch (error) {
      this.logger(
        `[observer] recall failed: ${error instanceof Error ? error.message : String(error)}`,
      );
    }
  }
}

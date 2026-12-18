import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import {
  HubHttpClient,
  PROTOCOL_METHODS,
  THINKING_LEVELS,
  memoryScopesForProject,
  newUuidv7,
  parseNodeSetDefaultsParams,
  parseSessionMetaPayload,
  splitModelReference,
  type MemoryUnit,
  type NodeRuntimeConfig,
  type PromptBlock,
  type SessionConfigOption,
  type ThinkingLevel,
} from "@pi-nest/shared";
import {
  BlobMemoryProvider,
  formatGlobalMemoryMarkdown,
} from "@pi-nest/memory";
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
import { NODE_HEARTBEAT_INTERVAL_MS } from "./defaults.js";

/** Global Memory enters Pi's system prompt; no agent instruction file is written. */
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
 * system prompt, and runs the configured Session Monitor.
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
  private readonly sessionOptionsDir: string;
  private readonly logger: (message: string) => void;

  constructor(options: NodeRuntimeOptions) {
    this.config = options.config;
    this.sessionOptionsDir = join(this.config.stateDir, "session-options");
    this.logger = options.logger ?? ((m) => console.info(m));
    this.client = new HubHttpClient({
      baseUrl: this.config.hubUrl,
      token: this.config.hubToken,
    });
    this.pi =
      options.pi ??
      new PiRuntime({
        agentDir: this.config.agentDir,
        sessionsDir: join(this.config.stateDir, "pi-sessions"),
      });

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
      heartbeatIntervalMs: NODE_HEARTBEAT_INTERVAL_MS,
      nextEpoch: () => this.identity?.nextEpoch() ?? 1,
      onRegistered: (epoch) => {
        this.client.setNodeEpoch(epoch);
      },
      getProjects: async () => this.projects.knownProjects(),
      getConfig: () => this.runtimeConfig(),
      onRequest: (method, params) => this.handleHubRequest(method, params),
      logger: this.logger,
    });
  }

  runtimeConfig(): NodeRuntimeConfig {
    return {
      approval_mode: this.config.approvalMode,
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
        const live = await this.createLiveSession({
          sessionId,
          cwd,
          projectId: resolvedProject,
          ...(typeof params["model"] === "string"
            ? { model: params["model"] }
            : {}),
          resume: false,
        });
        return {
          session_id: sessionId,
          project_id: resolvedProject,
          cwd,
          config_options: live.handle.configOptions,
          available_commands: live.handle.availableCommands,
        };
      }

      case PROTOCOL_METHODS.agentSessionPrompt: {
        const sessionId = String(params["session_id"]);
        const blocks = params["blocks"] as PromptBlock[];
        const live = await this.ensureLiveSession(sessionId);
        if (live.running) {
          throw new Error(`Session ${sessionId} already has a running turn`);
        }
        live.running = true;
        live.turnThought = "";
        live.turnTools = [];
        live.monitorTurnId = null;

        const userText = blocks
          .filter((b) => b.type === "text")
          .map((b) => b.text ?? "")
          .join("\n");
        const userEvent = await live.recorder.recordUserMessage({ text: userText });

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
        const live = await this.ensureLiveSession(sessionId);
        const res = await live.handle.steer(text);
        if (res.accepted) {
          await live.recorder.recordUserMessage({ text });
        }
        return res;
      }

      case PROTOCOL_METHODS.agentSessionCancel: {
        const sessionId = String(params["session_id"]);
        const live = await this.ensureLiveSession(sessionId);
        this.gate.cancelSession(sessionId);
        await live.handle.cancel();
        return { ok: true };
      }

      case PROTOCOL_METHODS.agentSessionSetConfig: {
        const sessionId = String(params["session_id"]);
        const configId = String(params["config_id"]);
        const value = String(params["value"]);
        const live = await this.ensureLiveSession(sessionId);
        const configOptions = await live.handle.setConfigOption(
          configId,
          value,
        );
        await this.saveSessionOptions(sessionId, configOptions);
        return { config_options: configOptions };
      }

      case PROTOCOL_METHODS.agentPermissionRespond: {
        const sessionId = String(params["session_id"]);
        const requestId = String(params["request_id"]);
        const decision = params["decision"] as
          | "allow_once"
          | "reject_once";
        const ok = this.gate.respond(sessionId, requestId, decision);
        return { ok };
      }

      default:
        throw new Error(`Unknown node RPC method: ${method}`);
    }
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
          await live.recorder.recordToolCall({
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

  private async createLiveSession(input: {
    sessionId: string;
    cwd: string;
    projectId: string | null;
    model?: string;
    thinkingLevel?: ThinkingLevel;
    resume: boolean;
  }): Promise<LiveSession> {
    const git = await readGitInfo(input.cwd);
    const binding = new SessionBinding({
      cwd: input.cwd,
      projectId: input.projectId,
      git,
    });
    const recorder = new EventRecorder({
      writer: this.client,
      blobs: this.client,
      sessionId: input.sessionId,
      nodeId: this.config.nodeId,
      hostOs: this.config.hostOs,
      binding,
    });
    const memory = new BlobMemoryProvider({
      reader: this.client,
      blobs: this.client,
      projectId: () => binding.projectId,
      readScopes: memoryScopesForProject(binding.projectId),
    });

    let appendSystemPrompt: string[] | undefined;
    try {
      appendSystemPrompt = systemPromptForGlobalMemory(
        await memory.getGlobalCore(),
      );
    } catch (error) {
      this.logger(
        `[node] global memory load skipped: ${error instanceof Error ? error.message : String(error)}`,
      );
    }

    let liveRef: LiveSession | null = null;
    const handle = await this.pi.spawnSession({
      cwd: input.cwd,
      sessionId: input.sessionId,
      ...(input.model === undefined ? {} : { model: input.model }),
      ...(input.thinkingLevel === undefined
        ? {}
        : { thinkingLevel: input.thinkingLevel }),
      resume: input.resume,
      mcpServers: [this.mcpServerFor(binding.projectId)],
      ...(appendSystemPrompt === undefined ? {} : { appendSystemPrompt }),
      onUpdate: (ev) => {
        if (liveRef !== null) {
          this.handleAgentUpdate(liveRef, ev);
        }
      },
      onPermissionRequest: (req) =>
        this.gate.handle(input.sessionId, req),
      logger: this.logger,
    });

    liveRef = {
      sessionId: input.sessionId,
      cwd: input.cwd,
      binding,
      handle,
      recorder,
      monitor: null,
      monitorTurnId: null,
      turnThought: "",
      turnTools: [],
      thoughtBuf: "",
      textBuf: "",
      running: false,
    };
    const liveSession: LiveSession = liveRef;
    this.sessions.set(input.sessionId, liveSession);
    await this.saveSessionOptions(input.sessionId, handle.configOptions);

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
          await liveSession.recorder.recordSessionMonitorNote({
            phase: delivery.phase,
            model_type: delivery.model_type,
            model: delivery.model,
            content: delivery.content,
            unit_ids: delivery.unit_ids,
            ...(delivery.target_event_id === undefined
              ? {}
              : { target_event_id: delivery.target_event_id }),
            duration_ms: delivery.duration_ms,
            ...(delivery.confidence === undefined
              ? {}
              : { confidence: delivery.confidence }),
          });
          return true;
        },
        logger: this.logger,
      });
    }

    if (!input.resume) {
      await recorder.recordSessionMeta({
        cwd: input.cwd,
        model:
          handle.configOptions.find((o) => o.category === "model")
            ?.current_value ?? null,
        git_branch: git.branch,
      });
    }
    return liveSession;
  }

  private async ensureLiveSession(sessionId: string): Promise<LiveSession> {
    const existing = this.sessions.get(sessionId);
    if (existing !== undefined) return existing;
    const events = await this.client.readEvents({
      session_id: sessionId,
      kinds: ["session_meta"],
      limit: 1,
    });
    const metadataEvent = events[0];
    if (metadataEvent === undefined) {
      throw new Error(`Session ${sessionId} has no recorded workspace`);
    }
    if (metadataEvent.meta.node_id !== this.config.nodeId) {
      throw new Error(
        `Session ${sessionId} belongs to node ${metadataEvent.meta.node_id}`,
      );
    }
    const metadata = parseSessionMetaPayload(metadataEvent.payload);
    const userMessages = await this.client.readEvents({
      session_id: sessionId,
      kinds: ["user_message"],
      limit: 1,
    });
    const resume = userMessages.length > 0;
    const savedOptions = resume
      ? null
      : await this.readSessionOptions(sessionId);
    return this.createLiveSession({
      sessionId,
      cwd: metadata.cwd,
      projectId: metadataEvent.meta.project_id,
      ...(savedOptions?.model == null ? {} : { model: savedOptions.model }),
      ...(savedOptions?.thinkingLevel == null
        ? {}
        : { thinkingLevel: savedOptions.thinkingLevel }),
      resume,
    });
  }

  private sessionOptionsPath(sessionId: string): string {
    const name = Buffer.from(sessionId, "utf8").toString("base64url");
    return join(this.sessionOptionsDir, `${name}.json`);
  }

  private async readSessionOptions(sessionId: string): Promise<{
    model: string | null;
    thinkingLevel: ThinkingLevel | null;
  } | null> {
    let text: string;
    try {
      text = await readFile(this.sessionOptionsPath(sessionId), "utf8");
    } catch (error) {
      if (
        error instanceof Error &&
        "code" in error &&
        (error as { code?: unknown }).code === "ENOENT"
      ) {
        return null;
      }
      throw error;
    }
    const parsed = JSON.parse(text) as {
      model?: unknown;
      thinking_level?: unknown;
    };
    if (
      (parsed.model !== null && typeof parsed.model !== "string") ||
      (parsed.thinking_level !== null &&
        (typeof parsed.thinking_level !== "string" ||
          !(THINKING_LEVELS as readonly string[]).includes(
            parsed.thinking_level,
          )))
    ) {
      throw new Error(`Saved session options for ${sessionId} are invalid`);
    }
    return {
      model: parsed.model,
      thinkingLevel: parsed.thinking_level as ThinkingLevel | null,
    };
  }

  private async saveSessionOptions(
    sessionId: string,
    configOptions: readonly SessionConfigOption[],
  ): Promise<void> {
    const model =
      configOptions.find((option) => option.category === "model")
        ?.current_value ?? null;
    const level =
      configOptions.find((option) => option.category === "thought_level")
        ?.current_value ?? null;
    const thinkingLevel =
      level !== null && (THINKING_LEVELS as readonly string[]).includes(level)
        ? level
        : null;
    await mkdir(this.sessionOptionsDir, { recursive: true });
    await writeFile(
      this.sessionOptionsPath(sessionId),
      JSON.stringify({ model, thinking_level: thinkingLevel }),
      "utf8",
    );
  }
}

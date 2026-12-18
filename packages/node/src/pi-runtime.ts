import { homedir } from "node:os";
import { join } from "node:path";
import {
  createAgentSession,
  DefaultResourceLoader,
  ModelRuntime,
  SessionManager,
  SettingsManager,
  type AgentSession,
  type ExtensionFactory,
} from "@earendil-works/pi-coding-agent";
import { getSupportedThinkingLevels } from "@earendil-works/pi-ai";
import type {
  AvailableSlashCommand,
  HarnessSummary,
  NodesAuthLoginResult,
  NodesModelsResult,
  NodesSetDefaultsResult,
  PermissionOption,
  PermissionOptionKind,
  PromptBlock,
  SessionConfigOption,
  ThinkingLevel,
  ToolKind,
  ToolResultStatus,
} from "@pi-nest/shared";

export interface McpServerSpec {
  type: "http" | "stdio";
  name: string;
  url?: string;
  headers?: Array<{ name: string; value: string }>;
  command?: string;
  args?: string[];
}

export interface PiPermissionPrompt {
  request_id: string;
  tool_name: string;
  title: string;
  description?: string;
  command?: string;
  options: PermissionOption[];
}

export type PiUpdateEvent =
  | { kind: "thought_chunk"; text: string }
  | { kind: "text_chunk"; text: string }
  | {
      kind: "tool_call";
      tool_call_id: string;
      name: string;
      tool_kind: ToolKind;
      title?: string;
      input?: unknown;
    }
  | {
      kind: "tool_result";
      tool_call_id: string;
      status: ToolResultStatus;
      text: string;
    }
  | {
      kind: "usage";
      input_tokens: number;
      output_tokens: number;
      cache_read_tokens: number;
      cache_write_tokens: number;
      total_tokens: number;
      cost_usd: number;
    }
  | { kind: "commands"; commands: AvailableSlashCommand[] }
  | { kind: "config"; config_options: SessionConfigOption[] };

export interface PiSpawnOptions {
  cwd: string;
  sessionId: string;
  model?: string;
  mcpServers: McpServerSpec[];
  /** Injected into Pi's system prompt; never written to a harness file. */
  appendSystemPrompt?: readonly string[];
  /** Built-in tool allowlist (empty array for the Memory Runner clean profile). */
  tools?: readonly string[];
  onUpdate: (event: PiUpdateEvent) => void;
  onPermissionRequest: (
    req: PiPermissionPrompt,
  ) => Promise<PermissionOptionKind | "cancelled">;
  logger?: (message: string) => void;
}

export interface PiSessionHandle {
  readonly canSteer: boolean;
  readonly configOptions: SessionConfigOption[];
  readonly availableCommands: AvailableSlashCommand[];
  prompt(blocks: readonly PromptBlock[]): Promise<{ stopReason: string }>;
  steer(
    text: string,
  ): Promise<{ accepted: boolean; delivered: "steer" | "unsupported" }>;
  cancel(): Promise<void>;
  setConfigOption(
    configId: string,
    value: string,
  ): Promise<SessionConfigOption[]>;
  close(): Promise<void>;
}

function piToolKind(name: string): ToolKind {
  switch (name) {
    case "read":
    case "ls":
      return "read";
    case "grep":
    case "find":
      return "search";
    case "write":
    case "edit":
      return "edit";
    case "bash":
    case "powershell":
      return "execute";
    default:
      return "other";
  }
}

async function callHttpMcp(
  server: McpServerSpec,
  method: string,
  params: Record<string, unknown>,
): Promise<unknown> {
  if (!server.url) throw new Error(`MCP server ${server.name} has no url`);
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  for (const h of server.headers ?? []) {
    headers[h.name] = h.value;
  }
  const res = await fetch(server.url, {
    method: "POST",
    headers,
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
  });
  if (!res.ok) {
    throw new Error(`MCP HTTP ${res.status}: ${await res.text()}`);
  }
  const body = (await res.json()) as {
    result?: unknown;
    error?: { message?: string };
  };
  if (body.error) {
    throw new Error(body.error.message ?? "MCP error");
  }
  return body.result;
}

/**
 * Bridges Hub HTTP MCP tools into the in-process Pi session.
 */
async function buildMcpExtensionFactory(
  mcpServers: readonly McpServerSpec[],
): Promise<ExtensionFactory[]> {
  const factories: ExtensionFactory[] = [];
  for (const server of mcpServers) {
    if (server.type !== "http" || !server.url) continue;
    let tools: Array<{
      name: string;
      description?: string;
      inputSchema?: Record<string, unknown>;
    }> = [];
    try {
      const listRes = (await callHttpMcp(server, "tools/list", {})) as {
        tools?: typeof tools;
      };
      tools = listRes.tools ?? [];
    } catch {
      continue;
    }
    if (tools.length === 0) continue;

    factories.push((pi) => {
      for (const tool of tools) {
        pi.registerTool({
          name: tool.name,
          label: tool.name,
          description: tool.description ?? tool.name,
          parameters: (tool.inputSchema ?? {
            type: "object",
            properties: {},
          }) as never,
          async execute(_callId, params) {
            const res = (await callHttpMcp(server, "tools/call", {
              name: tool.name,
              arguments: params as Record<string, unknown>,
            })) as {
              content?: Array<{ type: string; text?: string }>;
              isError?: boolean;
            };
            const text = (res.content ?? [])
              .map((c) => c.text ?? "")
              .join("\n");
            if (res.isError) {
              throw new Error(text || `Tool ${tool.name} failed`);
            }
            return {
              content: [{ type: "text", text }],
              details: {},
            };
          },
        });
      }
    });
  }
  return factories;
}

function buildConfigOptions(
  agent: AgentSession,
  runtime: ModelRuntime,
): SessionConfigOption[] {
  const currentModel = agent.model
    ? `${agent.model.provider}/${agent.model.id}`
    : "";
  const available = runtime
    .getAvailableSnapshot()
    .map((m) => ({
      value: `${m.provider}/${m.id}`,
      name: m.name || m.id,
      group: m.provider,
    }));
  const options: SessionConfigOption[] = [
    {
      id: "model",
      category: "model",
      name: "Model",
      current_value: currentModel,
      options: available,
    },
    {
      id: "thought_level",
      category: "thought_level",
      name: "Thinking",
      current_value: String(agent.thinkingLevel ?? "medium"),
      options: [
        { value: "off", name: "Off" },
        { value: "low", name: "Low" },
        { value: "medium", name: "Medium" },
        { value: "high", name: "High" },
      ],
    },
  ];
  return options;
}

export interface PiRuntimeOptions {
  agentDir?: string;
}

/**
 * PiNest's only execution backend, built directly on
 * `@earendil-works/pi-coding-agent`. It serves normal Sessions and the clean
 * Memory Runner profile without an adapter or harness-selection layer.
 */
export class PiRuntime {
  readonly id = "pi" as const;
  readonly name = "Pi (Built-in)";
  private readonly agentDir: string;
  private runtimePromise: Promise<ModelRuntime> | null = null;

  constructor(options: PiRuntimeOptions = {}) {
    this.agentDir =
      options.agentDir ?? join(homedir(), ".pi-nest", "agent");
  }

  private getRuntime(): Promise<ModelRuntime> {
    if (this.runtimePromise === null) {
      this.runtimePromise = ModelRuntime.create({
        authPath: join(this.agentDir, "auth.json"),
        modelsPath: join(this.agentDir, "models.json"),
      });
    }
    return this.runtimePromise;
  }

  async inspect(): Promise<HarnessSummary> {
    const runtime = await this.getRuntime();
    await runtime.refresh({ allowNetwork: false });
    const availableModels = runtime.getAvailableSnapshot();
    return {
      id: this.id,
      name: this.name,
      available: true,
      version: "built-in",
      supports_steering: true,
      auth: {
        authenticated: availableModels.length > 0,
        method: "api_key",
        detail: `${availableModels.length} model(s) ready`,
      },
    };
  }

  async login(input: {
    api_key?: string;
    provider?: string;
  }): Promise<NodesAuthLoginResult> {
    if (!input.provider || !input.api_key) {
      return {
        ok: false,
        message: "provider and api_key are required for Pi authentication",
      };
    }
    const runtime = await this.getRuntime();
    const apiKey = input.api_key.trim();
    await runtime.login(input.provider, "api_key", {
      prompt: async () => apiKey,
      notify: () => undefined,
    });
    await runtime.settleCredentialWrites();
    await runtime.refresh({ allowNetwork: false });
    return {
      ok: true,
      message: `Saved API key for provider ${input.provider}`,
    };
  }

  /** Every model this node can run now, and every provider it knows. */
  async nodeModels(): Promise<NodesModelsResult> {
    const runtime = await this.getRuntime();
    await runtime.refresh({ allowNetwork: false });
    const settings = SettingsManager.create(this.agentDir, this.agentDir, {
      projectTrusted: false,
    });
    return {
      models: runtime.getAvailableSnapshot().map((model) => ({
        provider: model.provider,
        id: model.id,
        name: model.name,
        reasoning: model.reasoning === true,
        thinking_levels: [...getSupportedThinkingLevels(model)],
        auth: {
          configured: runtime.hasConfiguredAuth(model.provider),
          source:
            runtime.getProviderAuthStatus(model.provider).source ?? null,
        },
      })),
      providers: runtime.getProviders().map((provider) => {
        const status = runtime.getProviderAuthStatus(provider.id);
        return {
          id: provider.id,
          name: provider.name,
          auth: {
            configured: status.configured,
            source: status.source ?? null,
          },
          login_methods: [
            ...(provider.auth.apiKey?.login === undefined
              ? []
              : (["api_key"] as const)),
            ...(provider.auth.oauth === undefined
              ? []
              : (["oauth"] as const)),
          ],
        };
      }),
      defaults: {
        provider: settings.getDefaultProvider() ?? null,
        model: settings.getDefaultModel() ?? null,
        thinking_level: settings.getDefaultThinkingLevel() ?? null,
      },
    };
  }

  /**
   * The node-wide default model a new session starts on. The settings file is
   * the one source; an existing session keeps the model it already runs.
   */
  async setNodeDefaults(input: {
    provider: string;
    modelId: string;
    thinkingLevel?: ThinkingLevel;
  }): Promise<NodesSetDefaultsResult> {
    const runtime = await this.getRuntime();
    await runtime.refresh({ allowNetwork: false });
    const model = runtime.getModel(input.provider, input.modelId);
    if (model === undefined) {
      throw new Error(`Unknown model ${input.provider}/${input.modelId}`);
    }
    if (!runtime.hasConfiguredAuth(input.provider)) {
      throw new Error(`No credentials for provider ${input.provider}`);
    }
    if (
      input.thinkingLevel !== undefined &&
      !(getSupportedThinkingLevels(model) as readonly string[]).includes(
        input.thinkingLevel,
      )
    ) {
      throw new Error(
        `Model ${input.provider}/${input.modelId} does not support thinking level ${input.thinkingLevel}`,
      );
    }
    const settings = SettingsManager.create(this.agentDir, this.agentDir, {
      projectTrusted: false,
    });
    settings.setDefaultModelAndProvider(input.provider, input.modelId);
    if (input.thinkingLevel !== undefined) {
      settings.setDefaultThinkingLevel(input.thinkingLevel);
    }
    await settings.flush();
    const errors = settings.drainErrors();
    if (errors.length > 0) {
      throw new Error(
        `Could not save node defaults: ${errors.map((error) => error.error.message).join("; ")}`,
      );
    }
    return {
      provider: input.provider,
      model: input.modelId,
      thinking_level: settings.getDefaultThinkingLevel() ?? null,
    };
  }

  async spawnSession(
    options: PiSpawnOptions,
  ): Promise<PiSessionHandle> {
    const runtime = await this.getRuntime();
    await runtime.refresh({ allowNetwork: false });
    const settingsManager = SettingsManager.create(options.cwd, this.agentDir);
    settingsManager.setProjectTrusted(false);

    const mcpFactories = await buildMcpExtensionFactory(options.mcpServers);
    const permissionFactory: ExtensionFactory = (pi) => {
      pi.on("tool_call", async (event) => {
        if (event.toolName !== "bash" && event.toolName !== "powershell") {
          return undefined;
        }
        const input = event.input as { command?: unknown } | undefined;
        const command =
          typeof input?.command === "string" ? input.command : undefined;
        const verdict = await options.onPermissionRequest({
          request_id:
            typeof event.toolCallId === "string"
              ? event.toolCallId
              : `pi-${Date.now()}`,
          tool_name: event.toolName,
          title: command ?? event.toolName,
          ...(command === undefined ? {} : { command }),
          options: [
            { option_id: "allow_once", name: "Allow", kind: "allow_once" },
            { option_id: "reject_once", name: "Reject", kind: "reject_once" },
          ],
        });
        if (verdict === "cancelled" || verdict.startsWith("reject")) {
          return { block: true, reason: "Rejected by PiNest approval gate" };
        }
        return undefined;
      });
    };

    const resourceLoader = new DefaultResourceLoader({
      cwd: options.cwd,
      agentDir: this.agentDir,
      settingsManager,
      noExtensions: true,
      noContextFiles: false,
      noThemes: true,
      extensionFactories: [permissionFactory, ...mcpFactories],
      ...(options.appendSystemPrompt === undefined
        ? {}
        : { appendSystemPrompt: [...options.appendSystemPrompt] }),
    });
    await resourceLoader.reload();

    let resolvedModel: ReturnType<ModelRuntime["getModel"]> | undefined;
    if (options.model) {
      const slash = options.model.indexOf("/");
      if (slash > 0) {
        resolvedModel = runtime.getModel(
          options.model.slice(0, slash),
          options.model.slice(slash + 1),
        );
      }
    }

    const sessionManager = SessionManager.inMemory(options.cwd, {
      id: options.sessionId,
    });
    const { session } = await createAgentSession({
      cwd: options.cwd,
      agentDir: this.agentDir,
      sessionManager,
      settingsManager,
      resourceLoader,
      modelRuntime: runtime,
      ...(options.tools === undefined ? {} : { tools: [...options.tools] }),
      ...(resolvedModel === undefined ? {} : { model: resolvedModel }),
      sessionStartEvent: { type: "session_start", reason: "startup" },
    });

    const unsub = session.subscribe((ev) => {
      if (ev.type === "message_update") {
        const ae = ev.assistantMessageEvent;
        if (ae.type === "thinking_delta" && ae.delta) {
          options.onUpdate({ kind: "thought_chunk", text: ae.delta });
        } else if (ae.type === "text_delta" && ae.delta) {
          options.onUpdate({ kind: "text_chunk", text: ae.delta });
        }
      } else if (ev.type === "tool_execution_start") {
        options.onUpdate({
          kind: "tool_call",
          tool_call_id: ev.toolCallId,
          name: ev.toolName,
          tool_kind: piToolKind(ev.toolName),
          title: ev.toolName,
          input: ev.args,
        });
      } else if (ev.type === "tool_execution_end") {
        const content = (ev.result as { content?: Array<{ text?: string }> })
          ?.content;
        const text = Array.isArray(content)
          ? content.map((c) => c.text ?? "").join("\n")
          : "";
        options.onUpdate({
          kind: "tool_result",
          tool_call_id: ev.toolCallId,
          status: ev.isError ? "failed" : "completed",
          text,
        });
      } else if (ev.type === "turn_end") {
        const msg = ev.message as {
          role?: string;
          usage?: {
            input?: number;
            output?: number;
            cacheRead?: number;
            cacheWrite?: number;
            totalTokens?: number;
            cost?: { total?: number };
          };
        };
        if (msg?.role === "assistant" && msg.usage) {
          options.onUpdate({
            kind: "usage",
            input_tokens: msg.usage.input ?? 0,
            output_tokens: msg.usage.output ?? 0,
            cache_read_tokens: msg.usage.cacheRead ?? 0,
            cache_write_tokens: msg.usage.cacheWrite ?? 0,
            total_tokens: msg.usage.totalTokens ?? 0,
            cost_usd: msg.usage.cost?.total ?? 0,
          });
        }
      }
    });

    const commands: AvailableSlashCommand[] = session.promptTemplates.map(
      (t) => ({
        name: t.name,
        description: t.description ?? "",
        source: "prompt",
      }),
    );

    const handle: PiSessionHandle = {
      canSteer: true,
      configOptions: buildConfigOptions(session, runtime),
      availableCommands: commands,
      async prompt(blocks: readonly PromptBlock[]) {
        const texts: string[] = [];
        const images: Array<{ type: "image"; data: string; mimeType: string }> =
          [];
        for (const b of blocks) {
          if (b.type === "text" && b.text !== undefined) texts.push(b.text);
          if (b.type === "image" && b.data && b.mime_type) {
            images.push({
              type: "image",
              data: b.data,
              mimeType: b.mime_type,
            });
          }
        }
        await session.prompt(
          texts.join("\n"),
          images.length > 0 ? { images } : undefined,
        );
        return { stopReason: "end_turn" };
      },
      async steer(text: string) {
        await session.steer(text);
        return { accepted: true, delivered: "steer" };
      },
      async cancel() {
        await session.abort();
      },
      async setConfigOption(configId: string, value: string) {
        if (configId === "model") {
          const slash = value.indexOf("/");
          if (slash > 0) {
            const m = runtime.getModel(
              value.slice(0, slash),
              value.slice(slash + 1),
            );
            if (m !== undefined) {
              await session.setModel(m);
            }
          }
        } else if (configId === "thought_level") {
          session.setThinkingLevel(value as never);
        }
        return buildConfigOptions(session, runtime);
      },
      async close() {
        unsub();
        await session.abort().catch(() => undefined);
      },
    };
    return handle;
  }
}

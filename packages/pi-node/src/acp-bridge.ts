import {
  agent,
  RequestError,
  type AgentConnection,
  type AgentContext,
  type AnyMessage,
  type AnyNotification,
  type AnyRequest,
  type Stream,
} from "@agentclientprotocol/sdk";
import type { AgentSession } from "@earendil-works/pi-coding-agent";
import {
  ACP_EXTENSION_METHODS,
  newUuidv7,
  parseModelReference,
  parseNodesModelsParams,
  parseNodesSetDefaultsParams,
  parseSessionSetWorkspaceParams,
  parseSessionSetTitleParams,
  parseSessionSteeringParams,
} from "@pi-nest/shared";
import type { SessionRuntime, PromptBlock } from "./sessions.js";

type Send = (message: AnyMessage) => void;
type AcpStopReason =
  | "end_turn"
  | "max_tokens"
  | "max_turn_requests"
  | "refusal"
  | "cancelled";

export interface AcpAttachment {
  push(message: AnyRequest | AnyNotification): void;
  close(): void;
}

/**
 * The ACP tool kind a Pi tool name projects to. Live updates and replay use
 * this one projection so a tool never changes kind between the two.
 */
export function toolKind(name: string): string {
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

function toolContent(result: unknown): Array<Record<string, unknown>> {
  if (
    typeof result !== "object" ||
    result === null ||
    !("content" in result) ||
    !Array.isArray((result as { content?: unknown }).content)
  ) {
    return [];
  }
  const blocks: Array<Record<string, unknown>> = [];
  for (const item of (result as { content: unknown[] }).content) {
    if (typeof item !== "object" || item === null) {
      continue;
    }
    const block = item as Record<string, unknown>;
    if (block["type"] === "text" && typeof block["text"] === "string") {
      blocks.push({
        type: "content",
        content: { type: "text", text: block["text"] },
      });
    } else if (
      block["type"] === "image" &&
      typeof block["data"] === "string" &&
      typeof block["mimeType"] === "string"
    ) {
      blocks.push({
        type: "content",
        content: {
          type: "image",
          data: block["data"],
          mimeType: block["mimeType"],
        },
      });
    }
  }
  return blocks;
}

/**
 * The slash commands the session's `prompt` accepts: extension commands,
 * prompt templates, and skills. Built-in interactive commands (/model,
 * /settings) are not included, because Pi only handles those in its terminal
 * editor and would pass them to the model here.
 */
export function sessionAvailableCommands(
  session: AgentSession,
): Array<Record<string, unknown>> {
  const extensions = session.extensionRunner
    .getRegisteredCommands()
    .map((command) => ({
      name: command.invocationName,
      description: command.description ?? "",
      source: "extension",
      sourceInfo: command.sourceInfo,
    }));
  const templates = session.promptTemplates.map((template) => ({
    name: template.name,
    description: template.description ?? "",
    source: "prompt",
    sourceInfo: template.sourceInfo,
  }));
  const skills = session.resourceLoader
    .getSkills()
    .skills.map((skill) => ({
      name: `skill:${skill.name}`,
      description: skill.description ?? "",
      source: "skill",
      sourceInfo: skill.sourceInfo,
    }));
  return [...extensions, ...templates, ...skills].map((command) => ({
    name: command.name,
    description: command.description,
    _meta: {
      "pi-nest/source": command.source,
      "pi-nest/path": command.sourceInfo.path,
    },
  }));
}

function startLiveUpdates(
  session: AgentSession,
  notify: (update: unknown) => Promise<void>,
): () => void {
  let messageId: string | null = null;
  return session.subscribe((event) => {
    if (event.type === "message_start") {
      messageId =
        event.message.role === "assistant" ? newUuidv7() : null;
      return;
    }
    if (event.type === "message_end") {
      messageId = null;
      return;
    }
    if (event.type === "message_update") {
      const assistant = event.assistantMessageEvent;
      if (assistant.type === "text_delta") {
        void notify({
          sessionUpdate: "agent_message_chunk",
          messageId,
          content: { type: "text", text: assistant.delta },
        }).catch(() => undefined);
      } else if (assistant.type === "thinking_delta") {
        void notify({
          sessionUpdate: "agent_thought_chunk",
          messageId,
          content: { type: "text", text: assistant.delta },
        }).catch(() => undefined);
      }
      return;
    }
    if (event.type === "tool_execution_start") {
      void notify({
        sessionUpdate: "tool_call",
        toolCallId: event.toolCallId,
        title: event.toolName,
        name: event.toolName,
        kind: toolKind(event.toolName),
        status: "in_progress",
        rawInput: event.args,
      }).catch(() => undefined);
      return;
    }
    if (event.type === "tool_execution_end") {
      void notify({
        sessionUpdate: "tool_call_update",
        toolCallId: event.toolCallId,
        status: event.isError ? "failed" : "completed",
        content: toolContent(event.result),
        rawOutput: event.result,
      }).catch(() => undefined);
    }
  });
}

function requestError(error: unknown): RequestError {
  if (error instanceof RequestError) {
    return error;
  }
  return new RequestError(
    -32000,
    error instanceof Error ? error.message : String(error),
  );
}

/**
 * ACP agent face of the node. The Hub is the ACP endpoint; this bridge is the
 * internal agent that answers the requests the Hub routes to it.
 */
export class AcpBridge {
  private readonly runtime: SessionRuntime;
  private readonly app = agent({ name: "PiNest pi-node" });
  private connection: AgentConnection | null = null;
  private inbound:
    | ReadableStreamDefaultController<AnyMessage>
    | null = null;

  constructor(runtime: SessionRuntime) {
    this.runtime = runtime;
    this.installHandlers();
  }

  attach(send: Send): AcpAttachment {
    this.close();
    const readable = new ReadableStream<AnyMessage>({
      start: (controller) => {
        this.inbound = controller;
      },
      cancel: () => {
        this.inbound = null;
      },
    });
    const writable = new WritableStream<AnyMessage>({
      write: (message) => {
        send(message);
      },
    });
    const stream: Stream = { readable, writable };
    const connection = this.app.connect(stream);
    this.connection = connection;
    return {
      push: (message) => {
        this.inbound?.enqueue(message);
      },
      close: () => {
        this.close();
      },
    };
  }

  close(): void {
    if (this.connection !== null) {
      this.connection.close();
      this.connection = null;
    }
    try {
      this.inbound?.close();
    } catch {
      // Already closed by the transport.
    }
    this.inbound = null;
  }

  private installHandlers(): void {
    this.app.onRequest("session/new", async (context) => {
      const params = context.params;
      if (params.mcpServers.length > 0) {
        throw RequestError.invalidParams({
          reason: "MCP servers are not supported",
        });
      }
      const meta = params._meta ?? {};
      const projectId =
        typeof meta["pi-nest/project_id"] === "string"
          ? meta["pi-nest/project_id"]
          : null;
      const generation =
        typeof meta["pi-nest/generation"] === "number"
          ? meta["pi-nest/generation"]
          : 1;
      // A model named at creation applies to the empty session, so the
      // canonical log records one selection instead of two.
      const model =
        typeof meta["pi-nest/model"] === "string"
          ? parseModelReference(meta["pi-nest/model"], "_meta[pi-nest/model]")
          : null;
      try {
        const session = await this.runtime.create({
          // ACP types `cwd` as required, but pi-nest treats an absent or empty
          // cwd as an unattached start: the node mints a scratch workspace and
          // resolves no project.
          ...(params.cwd ? { cwd: params.cwd } : {}),
          projectId,
          generation,
          ...(model === null
            ? {}
            : {
                initialModel: {
                  provider: model.provider,
                  modelId: model.modelId,
                },
              }),
        });
        return {
          sessionId: session.sessionId,
          cwd: session.cwd,
          configOptions: this.runtime.sessionConfigOptions(session.sessionId),
          availableCommands: sessionAvailableCommands(session.agent),
          _meta: {
            "pi-nest/project_id": session.projectId,
            "pi-nest/generation": session.generation,
          },
        };
      } catch (error) {
        throw requestError(error);
      }
    });

    this.app.onRequest("session/prompt", async (context) => {
      const session = this.runtime.get(context.params.sessionId);
      const notify = (update: unknown): Promise<void> =>
        context.client.notify("session/update", {
          sessionId: session.sessionId,
          update,
        });
      const unsubscribe = startLiveUpdates(
        session.agent,
        notify,
      );
      try {
        const stopReason = await this.runtime.prompt(
          session.sessionId,
          context.params.prompt as readonly PromptBlock[],
        );
        // A command such as /reload can change the list between turns; the
        // client hears the replacement while it is subscribed to this session.
        await notify({
          sessionUpdate: "available_commands_update",
          availableCommands: sessionAvailableCommands(session.agent),
        }).catch(() => undefined);
        return { stopReason: stopReason as AcpStopReason };
      } catch (error) {
        throw requestError(error);
      } finally {
        unsubscribe();
      }
    });

    this.app.onRequest(
      "_session/steering",
      parseSessionSteeringParams,
      async (context) => {
        try {
          await this.runtime.steer(
            context.params.session_id,
            context.params.actor,
            context.params.content,
            context.params.evidence,
          );
          return { accepted: true as const };
        } catch (error) {
          throw requestError(error);
        }
      },
    );

    this.app.onRequest("session/load", async (context) => {
      return this.load(context.params, true, context.client);
    });

    this.app.onRequest("session/resume", async (context) => {
      return this.load(context.params, false, context.client);
    });

    this.app.onRequest("session/close", async (context) => {
      await this.runtime.close(context.params.sessionId);
      return {};
    });

    this.app.onRequest(
      ACP_EXTENSION_METHODS.sessionSetWorkspace,
      parseSessionSetWorkspaceParams,
      async (context) => {
        try {
          const outcome = await this.runtime.setWorkspace({
            sessionId: context.params.sessionId,
            cwd: context.params.cwd,
          });
          return {
            project_id: outcome.projectId,
            cwd: context.params.cwd,
            previous_cwd: outcome.previousCwd,
            // Present only when the old scratch directory still holds files
            // the operator may want to carry into the new workspace.
            ...(outcome.leftoverFiles.length === 0
              ? {}
              : { leftover_files: outcome.leftoverFiles }),
          };
        } catch (error) {
          throw requestError(error);
        }
      },
    );

    this.app.onRequest(
      ACP_EXTENSION_METHODS.sessionSetTitle,
      parseSessionSetTitleParams,
      async (context) => {
        try {
          await this.runtime.setTitle(
            context.params.sessionId,
            context.params.title,
          );
          return { title: context.params.title };
        } catch (error) {
          throw requestError(error);
        }
      },
    );

    // Standard ACP session configuration: the model and thinking-level pickers
    // ride the protocol instead of a PiNest-only method, so any ACP client
    // sees the same selectors.
    this.app.onRequest("session/set_config_option", async (context) => {
      const params = context.params;
      if (typeof params.sessionId !== "string") {
        throw RequestError.invalidParams({ reason: "sessionId is required" });
      }
      if (typeof params.configId !== "string") {
        throw RequestError.invalidParams({ reason: "configId is required" });
      }
      if (typeof params.value !== "string") {
        throw RequestError.invalidParams({ reason: "value must be a string" });
      }
      try {
        const configOptions = await this.runtime.setSessionConfigOption({
          sessionId: params.sessionId,
          configId: params.configId,
          value: params.value,
        });
        await context.client.notify("session/update", {
          sessionId: params.sessionId,
          update: { sessionUpdate: "config_option_update", configOptions },
        });
        return { configOptions };
      } catch (error) {
        throw requestError(error);
      }
    });

    this.app.onRequest(
      ACP_EXTENSION_METHODS.nodesModels,
      parseNodesModelsParams,
      async () => {
        try {
          return await this.runtime.nodeModels();
        } catch (error) {
          throw requestError(error);
        }
      },
    );

    this.app.onRequest(
      ACP_EXTENSION_METHODS.nodesSetDefaults,
      parseNodesSetDefaultsParams,
      async (context) => {
        try {
          const reference = parseModelReference(
            context.params.model,
            "params.model",
          );
          return await this.runtime.setNodeDefaults({
            provider: reference.provider,
            modelId: reference.modelId,
            ...(context.params.thinking_level === undefined
              ? {}
              : { thinkingLevel: context.params.thinking_level }),
          });
        } catch (error) {
          throw requestError(error);
        }
      },
    );

    this.app.onNotification("session/cancel", async (context) => {
      await this.runtime.cancel(context.params.sessionId);
    });
  }

  private async load(
    params: {
      sessionId: string;
      cwd: string;
      mcpServers?: readonly unknown[];
      _meta?: Record<string, unknown> | null;
    },
    replay: boolean,
    client: AgentContext,
  ): Promise<Record<string, unknown>> {
    if ((params.mcpServers?.length ?? 0) > 0) {
      throw RequestError.invalidParams({
        reason: "MCP servers are not supported",
      });
    }
    const meta = params._meta ?? {};
    const generation =
      typeof meta["pi-nest/generation"] === "number"
        ? meta["pi-nest/generation"]
        : 1;
    try {
      const session = await this.runtime.load({
        sessionId: params.sessionId,
        cwd: params.cwd,
        generation,
        replay,
        notify: (update) =>
          client.notify("session/update", {
            sessionId: params.sessionId,
            update,
          }),
      });
      return {
        _meta: {
          "pi-nest/project_id": session.projectId,
          "pi-nest/generation": session.generation,
        },
        configOptions: this.runtime.sessionConfigOptions(session.sessionId),
        availableCommands: sessionAvailableCommands(session.agent),
      };
    } catch (error) {
      throw requestError(error);
    }
  }
}

import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { createInterface } from "node:readline";
import type {
  AvailableSlashCommand,
  PermissionOption,
  PermissionOptionKind,
  PromptBlock,
  SessionConfigOption,
  ToolKind,
  ToolResultStatus,
} from "@pi-nest/shared";

export interface AcpMcpServerSpec {
  type: "http" | "stdio";
  name: string;
  url?: string;
  headers?: Array<{ name: string; value: string }>;
  command?: string;
  args?: string[];
}

export interface AcpPermissionPrompt {
  request_id: string;
  tool_name: string;
  title: string;
  description?: string;
  command?: string;
  options: PermissionOption[];
}

export type AcpUpdateEvent =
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

export interface AcpClientOptions {
  command: string;
  args: string[];
  cwd: string;
  env?: Record<string, string>;
  onUpdate?: (event: AcpUpdateEvent) => void;
  onPermissionRequest?: (
    req: AcpPermissionPrompt,
  ) => Promise<PermissionOptionKind | "cancelled">;
  logger?: (message: string) => void;
}

interface PendingRpc {
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout | null;
}

function normalizeToolKind(raw: unknown): ToolKind {
  switch (raw) {
    case "read":
    case "edit":
    case "execute":
    case "search":
    case "fetch":
    case "think":
      return raw;
    default:
      return "other";
  }
}

function normalizeConfigOptions(raw: unknown): SessionConfigOption[] {
  if (!Array.isArray(raw)) return [];
  const out: SessionConfigOption[] = [];
  for (const item of raw) {
    if (typeof item !== "object" || item === null) continue;
    const rec = item as Record<string, unknown>;
    const id = typeof rec["id"] === "string" ? rec["id"] : "";
    if (!id) continue;
    const name = typeof rec["name"] === "string" ? rec["name"] : id;
    const cat = rec["category"];
    const category =
      cat === "model" || cat === "thought_level" || cat === "mode"
        ? cat
        : "other";
    const current_value =
      typeof rec["currentValue"] === "string" ? rec["currentValue"] : "";
    const choices: SessionConfigOption["options"] = [];
    const rawOpts = Array.isArray(rec["options"]) ? rec["options"] : [];
    for (const opt of rawOpts) {
      if (typeof opt !== "object" || opt === null) continue;
      const o = opt as Record<string, unknown>;
      if (Array.isArray(o["options"])) {
        const group = typeof o["name"] === "string" ? o["name"] : undefined;
        for (const sub of o["options"]) {
          if (typeof sub !== "object" || sub === null) continue;
          const s = sub as Record<string, unknown>;
          if (typeof s["value"] === "string") {
            choices.push({
              value: s["value"],
              name: typeof s["name"] === "string" ? s["name"] : s["value"],
              ...(group === undefined ? {} : { group }),
            });
          }
        }
      } else if (typeof o["value"] === "string") {
        choices.push({
          value: o["value"],
          name: typeof o["name"] === "string" ? o["name"] : o["value"],
        });
      }
    }
    out.push({ id, category, name, current_value, options: choices });
  }
  return out;
}

function extractTextContent(content: unknown): string {
  if (!Array.isArray(content)) return "";
  const parts: string[] = [];
  for (const item of content) {
    if (typeof item !== "object" || item === null) continue;
    const rec = item as Record<string, unknown>;
    if (rec["type"] === "text" && typeof rec["text"] === "string") {
      parts.push(rec["text"]);
    } else if (
      rec["type"] === "content" &&
      typeof rec["content"] === "object" &&
      rec["content"] !== null
    ) {
      const inner = rec["content"] as Record<string, unknown>;
      if (inner["type"] === "text" && typeof inner["text"] === "string") {
        parts.push(inner["text"]);
      }
    }
  }
  return parts.join("\n");
}

/**
 * Standard Agent Client Protocol (ACP) stdio JSON-RPC 2.0 client.
 * Negotiates ACP v2 preview when supported and falls back to ACP v1.
 */
export class AcpStdioClient {
  private readonly proc: ChildProcessWithoutNullStreams;
  private readonly pending = new Map<number, PendingRpc>();
  private readonly options: AcpClientOptions;
  private nextId = 1;
  private protocolVersion = 1;
  private supportsHttpMcp = false;
  private supportsSteeringExt = false;
  private closed = false;

  constructor(options: AcpClientOptions) {
    this.options = options;
    const isWin = process.platform === "win32";
    const useCmd =
      isWin && !options.command.toLowerCase().endsWith(".exe");
    const spawnCmd = useCmd ? "cmd.exe" : options.command;
    const spawnArgs = useCmd
      ? ["/c", options.command, ...options.args]
      : options.args;

    this.proc = spawn(spawnCmd, spawnArgs, {
      cwd: options.cwd,
      stdio: ["pipe", "pipe", "pipe"],
      env: { ...process.env, ...options.env },
      windowsHide: true,
    });

    this.proc.stderr.on("data", (chunk: Buffer) => {
      const text = chunk.toString("utf8").trim();
      if (text.length > 0) {
        this.options.logger?.(`[acp stderr] ${text.slice(0, 400)}`);
      }
    });

    this.proc.on("exit", (code) => {
      this.closed = true;
      for (const [id, entry] of this.pending) {
        this.pending.delete(id);
        if (entry.timer !== null) clearTimeout(entry.timer);
        entry.reject(new Error(`ACP process exited with code ${String(code)}`));
      }
    });

    const rl = createInterface({ input: this.proc.stdout });
    rl.on("line", (line) => {
      if (!line.trim()) return;
      let msg: Record<string, unknown>;
      try {
        msg = JSON.parse(line) as Record<string, unknown>;
      } catch {
        return;
      }
      this.handleIncoming(msg);
    });
  }

  get negotiatedVersion(): number {
    return this.protocolVersion;
  }

  get canSteer(): boolean {
    return this.protocolVersion >= 2 || this.supportsSteeringExt;
  }

  get httpMcpSupported(): boolean {
    return this.supportsHttpMcp;
  }

  async initialize(): Promise<{
    protocolVersion: number;
    agentName: string;
    agentVersion: string | null;
  }> {
    const res = (await this.request(
      "initialize",
      {
        protocolVersion: 2,
        clientCapabilities: {
          fs: { readTextFile: false, writeTextFile: false },
          terminal: false,
        },
        clientInfo: { name: "pi-nest-node", version: "0.2.0" },
      },
      30_000,
    )) as Record<string, unknown>;

    this.protocolVersion =
      typeof res["protocolVersion"] === "number" ? res["protocolVersion"] : 1;
    const caps = (res["agentCapabilities"] ?? {}) as Record<string, unknown>;
    const mcpCaps = (caps["mcpCapabilities"] ?? {}) as Record<string, unknown>;
    this.supportsHttpMcp = mcpCaps["http"] === true;

    const meta = (res["_meta"] ?? {}) as Record<string, unknown>;
    const steerMeta = (meta["steering"] ?? {}) as Record<string, unknown>;
    this.supportsSteeringExt = steerMeta["supported"] === true;

    const info = (res["agentInfo"] ?? {}) as Record<string, unknown>;
    return {
      protocolVersion: this.protocolVersion,
      agentName: typeof info["name"] === "string" ? info["name"] : "acp-agent",
      agentVersion:
        typeof info["version"] === "string" ? info["version"] : null,
    };
  }

  async newSession(
    cwd: string,
    mcpServers: AcpMcpServerSpec[] = [],
  ): Promise<{
    sessionId: string;
    configOptions: SessionConfigOption[];
  }> {
    const filteredMcp = mcpServers.filter((srv) =>
      srv.type === "http" ? this.supportsHttpMcp : true,
    );
    const res = (await this.request(
      "session/new",
      { cwd, mcpServers: filteredMcp },
      30_000,
    )) as Record<string, unknown>;

    const sessionId =
      typeof res["sessionId"] === "string" ? res["sessionId"] : "";
    if (!sessionId) {
      throw new Error("ACP session/new returned no sessionId");
    }
    return {
      sessionId,
      configOptions: normalizeConfigOptions(res["configOptions"]),
    };
  }

  async prompt(
    sessionId: string,
    blocks: readonly PromptBlock[],
  ): Promise<{ stopReason: string }> {
    const acpPrompt = blocks.map((b) =>
      b.type === "image"
        ? { type: "image", data: b.data, mimeType: b.mime_type }
        : { type: "text", text: b.text ?? "" },
    );
    const res = (await this.request(
      "session/prompt",
      { sessionId, prompt: acpPrompt },
      null,
    )) as Record<string, unknown>;
    return {
      stopReason:
        typeof res["stopReason"] === "string" ? res["stopReason"] : "end_turn",
    };
  }

  async steer(
    sessionId: string,
    text: string,
  ): Promise<{ accepted: boolean; delivered: "steer" | "unsupported" }> {
    if (this.supportsSteeringExt) {
      await this.request(
        "_session/steering",
        { sessionId, prompt: [{ type: "text", text }] },
        15_000,
      );
      return { accepted: true, delivered: "steer" };
    }
    if (this.protocolVersion >= 2) {
      await this.request(
        "session/prompt",
        { sessionId, prompt: [{ type: "text", text }] },
        15_000,
      );
      return { accepted: true, delivered: "steer" };
    }
    return { accepted: false, delivered: "unsupported" };
  }

  async cancel(sessionId: string): Promise<void> {
    this.notify("session/cancel", { sessionId });
  }

  async setConfigOption(
    sessionId: string,
    configId: string,
    value: string,
  ): Promise<SessionConfigOption[]> {
    const res = (await this.request(
      "session/set_config_option",
      { sessionId, configId, value },
      15_000,
    )) as Record<string, unknown>;
    return normalizeConfigOptions(res["configOptions"]);
  }

  close(): void {
    if (this.closed) return;
    this.closed = true;
    try {
      this.proc.stdin.end();
      this.proc.kill();
    } catch {
      // Ignore already exited processes.
    }
  }

  private request(
    method: string,
    params: Record<string, unknown>,
    timeoutMs: number | null,
  ): Promise<unknown> {
    if (this.closed) {
      return Promise.reject(new Error("ACP client is closed"));
    }
    const id = this.nextId++;
    this.proc.stdin.write(
      JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n",
    );
    return new Promise((resolve, reject) => {
      const timer =
        timeoutMs === null
          ? null
          : setTimeout(() => {
              this.pending.delete(id);
              reject(new Error(`ACP request ${method} timed out`));
            }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
    });
  }

  private notify(method: string, params: Record<string, unknown>): void {
    if (this.closed) return;
    this.proc.stdin.write(
      JSON.stringify({ jsonrpc: "2.0", method, params }) + "\n",
    );
  }

  private respond(id: unknown, result: unknown): void {
    if (this.closed) return;
    this.proc.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, result }) + "\n");
  }

  private respondError(id: unknown, code: number, message: string): void {
    if (this.closed) return;
    this.proc.stdin.write(
      JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } }) + "\n",
    );
  }

  private handleIncoming(msg: Record<string, unknown>): void {
    if (msg["id"] !== undefined && typeof msg["method"] === "string") {
      if (msg["method"] === "session/request_permission") {
        void this.handlePermissionRequest(
          msg["id"],
          (msg["params"] ?? {}) as Record<string, unknown>,
        );
      } else {
        this.respondError(
          msg["id"],
          -32601,
          `Unsupported client method: ${msg["method"]}`,
        );
      }
      return;
    }

    if (msg["id"] !== undefined) {
      const id = Number(msg["id"]);
      const entry = this.pending.get(id);
      if (entry === undefined) return;
      this.pending.delete(id);
      if (entry.timer !== null) clearTimeout(entry.timer);
      if (msg["error"] !== undefined) {
        const err = msg["error"] as { code?: number; message?: string };
        entry.reject(
          new Error(
            `ACP error ${String(err.code ?? "")}: ${err.message ?? "unknown"}`,
          ),
        );
      } else {
        entry.resolve(msg["result"]);
      }
      return;
    }

    if (msg["method"] === "session/update") {
      const params = (msg["params"] ?? {}) as Record<string, unknown>;
      const update = (params["update"] ?? {}) as Record<string, unknown>;
      this.dispatchUpdate(update);
    }
  }

  private async handlePermissionRequest(
    rpcId: unknown,
    params: Record<string, unknown>,
  ): Promise<void> {
    const rawOptions = Array.isArray(params["options"]) ? params["options"] : [];
    const options: PermissionOption[] = rawOptions
      .filter((o): o is Record<string, unknown> => typeof o === "object" && o !== null)
      .map((o) => ({
        option_id:
          typeof o["optionId"] === "string" ? o["optionId"] : String(o["kind"]),
        name: typeof o["name"] === "string" ? o["name"] : String(o["kind"]),
        kind: (typeof o["kind"] === "string"
          ? o["kind"]
          : "allow_once") as PermissionOptionKind,
      }));

    const toolCall = (params["toolCall"] ?? {}) as Record<string, unknown>;
    const subject = (params["subject"] ?? {}) as Record<string, unknown>;
    const rawInput = (toolCall["rawInput"] ?? {}) as Record<string, unknown>;
    const command =
      typeof subject["command"] === "string"
        ? subject["command"]
        : typeof rawInput["command"] === "string"
          ? rawInput["command"]
          : undefined;
    const toolName =
      typeof toolCall["title"] === "string"
        ? toolCall["title"]
        : typeof subject["toolName"] === "string"
          ? subject["toolName"]
          : "tool";
    const title =
      typeof params["title"] === "string"
        ? params["title"]
        : command ?? toolName;
    const description =
      typeof params["description"] === "string"
        ? params["description"]
        : undefined;

    if (this.options.onPermissionRequest === undefined) {
      this.respond(rpcId, { outcome: { outcome: "cancelled" } });
      return;
    }

    try {
      const verdict = await this.options.onPermissionRequest({
        request_id: String(rpcId),
        tool_name: toolName,
        title,
        ...(description === undefined ? {} : { description }),
        ...(command === undefined ? {} : { command }),
        options,
      });
      if (verdict === "cancelled") {
        this.respond(rpcId, { outcome: { outcome: "cancelled" } });
        return;
      }
      const matched =
        options.find((o) => o.kind === verdict) ??
        options.find((o) =>
          verdict.startsWith("allow")
            ? o.kind.startsWith("allow")
            : o.kind.startsWith("reject"),
        );
      if (matched !== undefined) {
        this.respond(rpcId, {
          outcome: { outcome: "selected", optionId: matched.option_id },
        });
      } else {
        this.respond(rpcId, { outcome: { outcome: "cancelled" } });
      }
    } catch {
      this.respond(rpcId, { outcome: { outcome: "cancelled" } });
    }
  }

  private dispatchUpdate(update: Record<string, unknown>): void {
    const emit = this.options.onUpdate;
    if (emit === undefined) return;
    const kind = update["sessionUpdate"];
    switch (kind) {
      case "agent_thought_chunk": {
        const content = update["content"] as { text?: string } | undefined;
        if (typeof content?.text === "string" && content.text.length > 0) {
          emit({ kind: "thought_chunk", text: content.text });
        }
        break;
      }
      case "agent_message_chunk": {
        const content = update["content"] as { text?: string } | undefined;
        if (typeof content?.text === "string" && content.text.length > 0) {
          emit({ kind: "text_chunk", text: content.text });
        }
        break;
      }
      case "tool_call": {
        const toolCallId =
          typeof update["toolCallId"] === "string" ? update["toolCallId"] : "";
        if (!toolCallId) break;
        const name =
          typeof update["title"] === "string" ? update["title"] : "tool";
        emit({
          kind: "tool_call",
          tool_call_id: toolCallId,
          name,
          tool_kind: normalizeToolKind(update["kind"]),
          title: name,
          ...(update["rawInput"] === undefined
            ? {}
            : { input: update["rawInput"] }),
        });
        break;
      }
      case "tool_call_update": {
        const toolCallId =
          typeof update["toolCallId"] === "string" ? update["toolCallId"] : "";
        const status = update["status"];
        if (
          !toolCallId ||
          (status !== "completed" &&
            status !== "failed" &&
            status !== "cancelled")
        ) {
          break;
        }
        emit({
          kind: "tool_result",
          tool_call_id: toolCallId,
          status,
          text: extractTextContent(update["content"]),
        });
        break;
      }
      case "usage_update": {
        const usage = (update["usage"] ?? update) as Record<string, unknown>;
        const input = Number(usage["inputTokens"] ?? usage["used"] ?? 0);
        const output = Number(usage["outputTokens"] ?? 0);
        const cacheRead = Number(usage["cacheReadTokens"] ?? 0);
        const cacheWrite = Number(usage["cacheWriteTokens"] ?? 0);
        const total = Number(usage["totalTokens"] ?? input + output);
        const costObj = usage["cost"] as { amount?: number } | undefined;
        emit({
          kind: "usage",
          input_tokens: Number.isFinite(input) ? input : 0,
          output_tokens: Number.isFinite(output) ? output : 0,
          cache_read_tokens: Number.isFinite(cacheRead) ? cacheRead : 0,
          cache_write_tokens: Number.isFinite(cacheWrite) ? cacheWrite : 0,
          total_tokens: Number.isFinite(total) ? total : 0,
          cost_usd:
            typeof costObj?.amount === "number" &&
            Number.isFinite(costObj.amount)
              ? costObj.amount
              : 0,
        });
        break;
      }
      case "available_commands_update": {
        const raw = Array.isArray(update["availableCommands"])
          ? update["availableCommands"]
          : [];
        const commands: AvailableSlashCommand[] = raw
          .filter(
            (c): c is Record<string, unknown> =>
              typeof c === "object" && c !== null,
          )
          .filter((c) => typeof c["name"] === "string")
          .map((c) => ({
            name: c["name"] as string,
            description:
              typeof c["description"] === "string" ? c["description"] : "",
          }));
        emit({ kind: "commands", commands });
        break;
      }
      case "config_option_update": {
        emit({
          kind: "config",
          config_options: normalizeConfigOptions(update["configOptions"]),
        });
        break;
      }
      default:
        break;
    }
  }
}

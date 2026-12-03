import { execFile } from "node:child_process";
import { promisify } from "node:util";
import type {
  AgentsMdMode,
  HarnessId,
  HarnessSummary,
  NodesAuthLoginResult,
  PromptBlock,
  SessionConfigOption,
} from "@pi-nest/shared";
import { AcpStdioClient } from "../acp-client.js";
import { defaultAgentsMdPath } from "../agents-md.js";
import type {
  AgentSessionHandle,
  HarnessAdapter,
  SpawnSessionOptions,
} from "./types.js";

const execFileAsync = promisify(execFile);

async function probeBinaryVersion(
  command: string,
  versionArgs: string[] = ["--version"],
): Promise<{ available: boolean; version: string | null; error?: string }> {
  try {
    const isWin = process.platform === "win32";
    const useCmd = isWin && !command.toLowerCase().endsWith(".exe");
    const { stdout } = await execFileAsync(
      useCmd ? "cmd.exe" : command,
      useCmd ? ["/c", command, ...versionArgs] : versionArgs,
      { timeout: 5000, windowsHide: true },
    );
    const firstLine = stdout.trim().split(/\r?\n/u)[0] ?? null;
    return { available: true, version: firstLine };
  } catch (error) {
    return {
      available: false,
      version: null,
      error: error instanceof Error ? error.message : String(error),
    };
  }
}

export interface ExternalAcpAdapterConfig {
  id: HarnessId;
  name: string;
  command: string;
  args: string[];
  env?: Record<string, string>;
  versionCommand?: string;
  versionArgs?: string[];
  loginHint: string;
  agentsMdMode?: AgentsMdMode;
  agentsMdPath?: string | null;
}

/**
 * Thin adapter over any external ACP-compliant coding agent (`dsh`, `agy`,
 * `claude-agent-acp`, or a user-configured custom ACP binary).
 */
export class ExternalAcpAdapter implements HarnessAdapter {
  readonly id: HarnessId;
  readonly name: string;
  agentsMdMode: AgentsMdMode;
  agentsMdPath: string | null;
  private readonly cfg: ExternalAcpAdapterConfig;

  constructor(cfg: ExternalAcpAdapterConfig) {
    this.cfg = cfg;
    this.id = cfg.id;
    this.name = cfg.name;
    this.agentsMdMode = cfg.agentsMdMode ?? "manage";
    this.agentsMdPath =
      cfg.agentsMdPath !== undefined
        ? cfg.agentsMdPath
        : defaultAgentsMdPath(cfg.id);
  }

  async inspect(): Promise<HarnessSummary> {
    const probe = await probeBinaryVersion(
      this.cfg.versionCommand ?? this.cfg.command,
      this.cfg.versionArgs ?? ["--version"],
    );
    return {
      id: this.id,
      name: this.name,
      available: probe.available,
      version: probe.version,
      supports_steering: this.id === "claude",
      agents_md_mode: this.agentsMdMode,
      agents_md_path: this.agentsMdPath,
      auth: {
        authenticated: probe.available,
        method: "cli",
        detail: probe.available
          ? `Managed by ${this.cfg.command} CLI`
          : this.cfg.loginHint,
      },
      ...(probe.error === undefined ? {} : { error: probe.error }),
    };
  }

  async login(): Promise<NodesAuthLoginResult> {
    return {
      ok: true,
      message: this.cfg.loginHint,
    };
  }

  async spawnSession(
    options: SpawnSessionOptions,
  ): Promise<AgentSessionHandle> {
    const client = new AcpStdioClient({
      command: this.cfg.command,
      args: this.cfg.args,
      cwd: options.cwd,
      ...(this.cfg.env === undefined ? {} : { env: this.cfg.env }),
      onUpdate: options.onUpdate,
      onPermissionRequest: options.onPermissionRequest,
      ...(options.logger === undefined ? {} : { logger: options.logger }),
    });

    await client.initialize();
    const created = await client.newSession(options.cwd, options.mcpServers);
    let configOptions: SessionConfigOption[] = created.configOptions;

    if (options.model) {
      const modelOpt = configOptions.find((o) => o.category === "model");
      if (modelOpt !== undefined) {
        try {
          configOptions = await client.setConfigOption(
            created.sessionId,
            modelOpt.id,
            options.model,
          );
        } catch {
          // Keep default model if explicit selection is rejected.
        }
      }
    }

    return {
      harness: this.id,
      canSteer: client.canSteer,
      configOptions,
      availableCommands: [],
      prompt(blocks: readonly PromptBlock[]) {
        return client.prompt(created.sessionId, blocks);
      },
      steer(text: string) {
        return client.steer(created.sessionId, text);
      },
      cancel() {
        return client.cancel(created.sessionId);
      },
      async setConfigOption(configId: string, value: string) {
        configOptions = await client.setConfigOption(
          created.sessionId,
          configId,
          value,
        );
        return configOptions;
      },
      async close() {
        client.close();
      },
    };
  }
}

export function createDshAdapter(options?: {
  patchPath?: string;
  agentsMdMode?: AgentsMdMode;
}): ExternalAcpAdapter {
  const args = ["--profile", "acp"];
  if (options?.patchPath) {
    args.push("--patch", options.patchPath);
  }
  return new ExternalAcpAdapter({
    id: "dsh",
    name: "DeepSeek Harness (dsh)",
    command: "dsh",
    args,
    loginHint: "Run `dsh` interactively or configure `~/.dsh/.credentials.yaml`.",
    ...(options?.agentsMdMode === undefined
      ? {}
      : { agentsMdMode: options.agentsMdMode }),
  });
}

export function createAgyAdapter(options?: {
  agentsMdMode?: AgentsMdMode;
}): ExternalAcpAdapter {
  return new ExternalAcpAdapter({
    id: "agy",
    name: "Antigravity (agy)",
    command: "agy",
    args: ["acp"],
    loginHint: "Run `agy acp --login` (requires agy 1.5.1+).",
    ...(options?.agentsMdMode === undefined
      ? {}
      : { agentsMdMode: options.agentsMdMode }),
  });
}

export function createClaudeAdapter(options?: {
  agentsMdMode?: AgentsMdMode;
}): ExternalAcpAdapter {
  return new ExternalAcpAdapter({
    id: "claude",
    name: "Claude Code (ACP)",
    command: "claude-agent-acp",
    args: [],
    env: { CLAUDE_AGENT_ACP_EXPERIMENTAL_V2: "1" },
    loginHint:
      "Install `@zed-industries/claude-agent-acp` and sign in via `claude auth login`.",
    ...(options?.agentsMdMode === undefined
      ? {}
      : { agentsMdMode: options.agentsMdMode }),
  });
}

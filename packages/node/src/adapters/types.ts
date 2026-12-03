import type {
  AgentsMdMode,
  AvailableSlashCommand,
  HarnessId,
  HarnessSummary,
  NodesAuthLoginResult,
  PermissionOptionKind,
  PromptBlock,
  SessionConfigOption,
} from "@pi-nest/shared";
import type {
  AcpMcpServerSpec,
  AcpPermissionPrompt,
  AcpUpdateEvent,
} from "../acp-client.js";

export interface SpawnSessionOptions {
  cwd: string;
  sessionId: string;
  model?: string;
  mcpServers: AcpMcpServerSpec[];
  /** Built-in tool allowlist (empty array for clean Meta profile on Pi). */
  tools?: readonly string[];
  onUpdate: (event: AcpUpdateEvent) => void;
  onPermissionRequest: (
    req: AcpPermissionPrompt,
  ) => Promise<PermissionOptionKind | "cancelled">;
  logger?: (message: string) => void;
}

export interface AgentSessionHandle {
  readonly harness: HarnessId;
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

export interface HarnessAdapter {
  readonly id: HarnessId;
  readonly name: string;
  agentsMdMode: AgentsMdMode;
  agentsMdPath: string | null;
  inspect(): Promise<HarnessSummary>;
  login(input: {
    api_key?: string;
    provider?: string;
  }): Promise<NodesAuthLoginResult>;
  spawnSession(options: SpawnSessionOptions): Promise<AgentSessionHandle>;
}

import type { HostOs } from "@pi-nest/shared";

/**
 * The subset of node configuration an `AgentSession` host needs. `PiNodeConfig`
 * extends it, and `meta-runner` can provide it without pretending to be a node.
 */
export interface SessionHostConfig {
  nodeId: string;
  hostOs: HostOs;
  agentDir: string;
  blobThresholdBytes: number;
  outboxMaxAttempts: number;
  outboxBaseDelayMs: number;
  /** Parent of the scratch workspaces unattached sessions start in. */
  scratchDir: string;
}

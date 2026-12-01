import type { HostOs } from "@pi-nest/shared";

/**
 * The subset of node configuration an `AgentSession` host needs. `PiNodeConfig`
 * extends it, and `meta-runner` can provide it without pretending to be a node.
 *
 * The numeric fields are optional: the host fills them with the node's
 * constants when absent, so a test or a second host only sets what it needs to
 * differ from production.
 */
export interface SessionHostConfig {
  nodeId: string;
  hostOs: HostOs;
  agentDir: string;
  blobThresholdBytes?: number;
  outboxMaxAttempts?: number;
  outboxBaseDelayMs?: number;
  /**
   * Parent of the scratch workspaces unattached sessions start in. A host that
   * never starts an unattached session omits it; such a start then fails fast
   * instead of writing into an undefined root.
   */
  scratchDir?: string;
}

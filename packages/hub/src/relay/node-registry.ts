import {
  nowRfc3339,
  type HostOs,
  type HubNodeSummary,
  type NodeProject,
  type NodeRegisterParams,
  type NodeRuntimeConfig,
} from "@pi-nest/shared";
import {
  NodeAlreadyRegisteredError,
  NodeEpochConflictError,
  NodeNotFoundError,
  NodeProjectPathUnavailableError,
} from "../errors.js";

export interface RegisteredNode {
  nodeId: string;
  hostOs: HostOs;
  epoch: number;
  online: boolean;
  projects: readonly NodeProject[];
  registeredAt: string;
  lastSeenAt: string;
}

interface NodeState {
  node_id: string;
  host_os: HostOs;
  epoch: number;
  online: boolean;
  projects: NodeProject[];
  registered_at: string;
  last_seen_at: string;
  config: NodeRuntimeConfig | null;
}

/**
 * Live node presence and routing. Durable session ownership is deliberately
 * not here: a session's node is a persistent fact, not something presence can
 * take over or forget when a process disconnects.
 */
export class NodeRegistry {
  private readonly nodes = new Map<string, NodeState>();

  register(
    params: NodeRegisterParams,
    registeredAt = nowRfc3339(),
  ): { replaced: boolean } {
    const existing = this.nodes.get(params.node_id);
    let replaced = false;
    const epoch = params.epoch ?? 0;
    if (existing !== undefined) {
      if (existing.epoch > epoch) {
        throw new NodeEpochConflictError(params.node_id, epoch);
      }
      if (existing.epoch === epoch && existing.online) {
        throw new NodeAlreadyRegisteredError(params.node_id);
      }
      replaced = existing.online;
    }

    this.nodes.set(params.node_id, {
      node_id: params.node_id,
      host_os: params.host_os,
      epoch,
      online: true,
      projects: params.projects.map((p) => ({ ...p })),
      registered_at: registeredAt,
      last_seen_at: registeredAt,
      config: params.config ?? null,
    });
    return { replaced };
  }

  markOffline(nodeId: string, epoch: number): void {
    const state = this.nodes.get(nodeId);
    if (state === undefined || state.epoch !== epoch) {
      return;
    }
    state.online = false;
    state.last_seen_at = nowRfc3339();
  }

  heartbeat(nodeId: string, epoch: number, at = nowRfc3339()): void {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    if (state.epoch !== epoch) {
      throw new NodeEpochConflictError(nodeId, epoch);
    }
    state.online = true;
    state.last_seen_at = at;
  }

  updateStatus(
    nodeId: string,
    epoch: number,
    status: { config: NodeRuntimeConfig | null; projects: NodeProject[] },
  ): void {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    if (state.epoch !== epoch) {
      throw new NodeEpochConflictError(nodeId, epoch);
    }
    state.config = status.config;
    state.projects = status.projects.map((project) => ({ ...project }));
    state.last_seen_at = nowRfc3339();
  }

  has(nodeId: string): boolean {
    return this.nodes.has(nodeId);
  }

  isOnline(nodeId: string): boolean {
    return this.nodes.get(nodeId)?.online ?? false;
  }

  epochOf(nodeId: string): number | null {
    return this.nodes.get(nodeId)?.epoch ?? null;
  }

  get(nodeId: string): RegisteredNode | null {
    const state = this.nodes.get(nodeId);
    return state === undefined ? null : toView(state);
  }

  list(): HubNodeSummary[] {
    return [...this.nodes.values()].map(toSummary);
  }

  localPathForProject(nodeId: string, projectId: string): string {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const project = state.projects.find((p) => p.project_id === projectId);
    if (project === undefined || project.local_path === null) {
      throw new NodeProjectPathUnavailableError(nodeId, projectId);
    }
    return project.local_path;
  }

  get size(): number {
    return this.nodes.size;
  }
}

function toSummary(state: NodeState): HubNodeSummary {
  return {
    node_id: state.node_id,
    host_os: state.host_os,
    online: state.online,
    projects: state.projects.map((p) => ({ ...p })),
    epoch: state.epoch,
    registered_at: state.registered_at,
    last_seen_at: state.last_seen_at,
    config: state.config,
  };
}

function toView(state: NodeState): RegisteredNode {
  return {
    nodeId: state.node_id,
    hostOs: state.host_os,
    epoch: state.epoch,
    online: state.online,
    projects: state.projects.map((p) => ({ ...p })),
    registeredAt: state.registered_at,
    lastSeenAt: state.last_seen_at,
  };
}

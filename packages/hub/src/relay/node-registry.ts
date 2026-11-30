import {
  ValidationError,
  nowRfc3339,
  type HostOs,
  type HubNodeSummary,
  type NodeProbeReport,
  type NodeProject,
  type NodeRegisterParams,
  type NodeRuntimeConfig,
} from "@pi-nest/shared";
import {
  NodeAlreadyRegisteredError,
  NodeEpochConflictError,
  NodeNotFoundError,
  NodeProjectPathUnavailableError,
  SessionBindingConflictError,
} from "../errors.js";

export interface RegisteredNode {
  nodeId: string;
  hostOs: HostOs;
  epoch: number;
  online: boolean;
  projects: readonly NodeProject[];
  sessions: readonly string[];
  registeredAt: string;
  lastSeenAt: string;
}

interface SessionState {
  project_id: string | null;
  generation: number;
}

interface NodeState {
  node_id: string;
  host_os: HostOs;
  epoch: number;
  online: boolean;
  projects: NodeProject[];
  sessions: Map<string, SessionState>;
  registered_at: string;
  last_seen_at: string;
  revision: string | null;
  probe: NodeProbeReport | null;
  config: NodeRuntimeConfig | null;
}

/**
 * Online node inventory and session ownership. A session has at most one owning
 * node; claiming it is an explicit operation with a generation bump, never a
 * last-writer-wins reassignment. Offline nodes keep their inventory so a newer
 * connection can be recognised as a takeover and old sessions remain visible.
 */
export class NodeRegistry {
  private readonly nodes = new Map<string, NodeState>();
  private readonly sessionOwners = new Map<string, string>();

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

    const sessions = params.sessions ?? [];
    const seen = new Set<string>();
    for (const session of sessions) {
      if (seen.has(session.session_id)) {
        throw new ValidationError(
          "sessions",
          `Node ${params.node_id} registered session ${session.session_id} twice`,
        );
      }
      seen.add(session.session_id);
      const owner = this.sessionOwners.get(session.session_id);
      if (owner !== undefined && owner !== params.node_id) {
        const ownerOnline = this.nodes.get(owner)?.online ?? false;
        if (ownerOnline) {
          throw new SessionBindingConflictError(
            session.session_id,
            owner,
            params.node_id,
          );
        }
      }
    }

    if (existing !== undefined) {
      for (const sessionId of existing.sessions.keys()) {
        if (!seen.has(sessionId) && this.sessionOwners.get(sessionId) === params.node_id) {
          this.sessionOwners.delete(sessionId);
        }
      }
    }

    const state: NodeState = {
      node_id: params.node_id,
      host_os: params.host_os,
      epoch,
      online: true,
      projects: params.projects.map((project) => ({ ...project })),
      sessions: new Map(),
      registered_at: registeredAt,
      last_seen_at: registeredAt,
      revision: params.revision ?? null,
      probe: params.probe ?? null,
      config: params.config ?? null,
    };

    this.nodes.set(params.node_id, state);
    for (const session of sessions) {
      state.sessions.set(session.session_id, {
        project_id: session.project_id,
        generation: session.generation ?? 1,
      });
      this.sessionOwners.set(session.session_id, params.node_id);
    }
    return { replaced };
  }

  markOffline(nodeId: string, epoch: number): string[] {
    const state = this.nodes.get(nodeId);
    if (state === undefined || state.epoch !== epoch) {
      return [];
    }
    state.online = false;
    state.last_seen_at = nowRfc3339();
    return [...state.sessions.keys()];
  }

  /**
   * A node reports the policy it actually runs after its startup probe. The
   * registry keeps the newest report so a client can tell which revision and
   * configuration are live without asking the node.
   */
  updateStatus(
    nodeId: string,
    epoch: number,
    status: {
      revision: string | null;
      probe: NodeProbeReport | null;
      config: NodeRuntimeConfig | null;
    },
  ): boolean {
    const state = this.nodes.get(nodeId);
    if (state === undefined || state.epoch !== epoch) {
      return false;
    }
    state.revision = status.revision;
    state.probe = status.probe;
    state.config = status.config;
    return true;
  }

  heartbeat(nodeId: string, epoch: number): boolean {
    const state = this.nodes.get(nodeId);
    if (state === undefined || state.epoch !== epoch || !state.online) {
      return false;
    }
    state.last_seen_at = nowRfc3339();
    return true;
  }

  isOnline(nodeId: string): boolean {
    return this.nodes.get(nodeId)?.online ?? false;
  }

  epochOf(nodeId: string): number | null {
    return this.nodes.get(nodeId)?.epoch ?? null;
  }

  unregister(nodeId: string, epoch?: number): string[] {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      return [];
    }
    if (epoch !== undefined && state.epoch !== epoch) {
      return [];
    }
    this.nodes.delete(nodeId);
    const sessions = [...state.sessions.keys()];
    for (const sessionId of sessions) {
      if (this.sessionOwners.get(sessionId) === nodeId) {
        this.sessionOwners.delete(sessionId);
      }
    }
    return sessions;
  }

  has(nodeId: string): boolean {
    return this.nodes.has(nodeId);
  }

  get(nodeId: string): RegisteredNode | null {
    const state = this.nodes.get(nodeId);
    return state === undefined ? null : toView(state);
  }

  list(): HubNodeSummary[] {
    return [...this.nodes.values()].map((state) => toSummary(state));
  }

  /** The ownership row for a session, or null when no node ever bound it. */
  ownershipOf(sessionId: string): {
    node_id: string;
    host_os: HostOs;
    generation: number;
    online: boolean;
    last_seen_at: string;
  } | null {
    const owner = this.sessionOwners.get(sessionId);
    if (owner === undefined) {
      return null;
    }
    const state = this.nodes.get(owner);
    const generation = state?.sessions.get(sessionId)?.generation ?? 1;
    return {
      node_id: owner,
      host_os: state?.host_os ?? "linux",
      generation,
      online: state?.online ?? false,
      last_seen_at: state?.last_seen_at ?? "",
    };
  }

  rememberProject(
    nodeId: string,
    projectId: string,
    localPath: string,
  ): void {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const existing = state.projects.find(
      (project) => project.project_id === projectId,
    );
    if (existing !== undefined) {
      existing.local_path = localPath;
      return;
    }
    state.projects.push({ project_id: projectId, local_path: localPath });
  }

  bindSession(
    sessionId: string,
    nodeId: string,
    projectId: string | null = null,
    generation = 1,
  ): void {    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const owner = this.sessionOwners.get(sessionId);
    if (owner !== undefined && owner !== nodeId) {
      throw new SessionBindingConflictError(sessionId, owner, nodeId);
    }
    state.sessions.set(sessionId, { project_id: projectId, generation });
    this.sessionOwners.set(sessionId, nodeId);
  }

  unbindSession(sessionId: string): void {
    const owner = this.sessionOwners.get(sessionId);
    if (owner === undefined) {
      return;
    }
    this.sessionOwners.delete(sessionId);
    this.nodes.get(owner)?.sessions.delete(sessionId);
  }

  nodeForSession(sessionId: string): string | null {
    return this.sessionOwners.get(sessionId) ?? null;
  }

  sessionsOf(nodeId: string): string[] {
    const state = this.nodes.get(nodeId);
    return state === undefined ? [] : [...state.sessions.keys()];
  }

  projectIdForSession(sessionId: string): string | null {
    const owner = this.sessionOwners.get(sessionId);
    if (owner === undefined) {
      return null;
    }
    return this.nodes.get(owner)?.sessions.get(sessionId)?.project_id ?? null;
  }

  generationForSession(sessionId: string): number | null {
    const owner = this.sessionOwners.get(sessionId);
    if (owner === undefined) {
      return null;
    }
    return this.nodes.get(owner)?.sessions.get(sessionId)?.generation ?? null;
  }

  registeredAt(nodeId: string): string | null {
    return this.nodes.get(nodeId)?.registered_at ?? null;
  }

  sessionEntries(): Array<{
    session_id: string;
    node_id: string;
    project_id: string | null;
    generation: number;
    registered_at: string;
    online: boolean;
  }> {
    const entries: Array<{
      session_id: string;
      node_id: string;
      project_id: string | null;
      generation: number;
      registered_at: string;
      online: boolean;
    }> = [];
    for (const state of this.nodes.values()) {
      for (const [sessionId, session] of state.sessions) {
        entries.push({
          session_id: sessionId,
          node_id: state.node_id,
          project_id: session.project_id,
          generation: session.generation,
          registered_at: state.registered_at,
          online: state.online,
        });
      }
    }
    return entries;
  }

  localPathForProject(nodeId: string, projectId: string): string {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const project = state.projects.find(
      (candidate) => candidate.project_id === projectId,
    );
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
    projects: state.projects.map((project) => ({ ...project })),
    epoch: state.epoch,
    registered_at: state.registered_at,
    last_seen_at: state.last_seen_at,
    revision: state.revision,
    probe: state.probe,
    config: state.config,
    sessions: [...state.sessions.keys()],
  };
}

function toView(state: NodeState): RegisteredNode {
  return {
    nodeId: state.node_id,
    hostOs: state.host_os,
    epoch: state.epoch,
    online: state.online,
    projects: state.projects.map((project) => ({ ...project })),
    sessions: [...state.sessions.keys()],
    registeredAt: state.registered_at,
    lastSeenAt: state.last_seen_at,
  };
}


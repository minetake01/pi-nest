import {
  ValidationError,
  nowRfc3339,
  type HostOs,
  type HubNodeSummary,
  type NodeProject,
  type NodeRegisterParams,
} from "@pi-nest/shared";
import {
  NodeAlreadyRegisteredError,
  NodeNotFoundError,
  NodeProjectPathUnavailableError,
  SessionBindingConflictError,
} from "../errors.js";

export interface RegisteredNode {
  nodeId: string;
  hostOs: HostOs;
  projects: readonly NodeProject[];
  sessions: readonly string[];
  registeredAt: string;
}

interface SessionState {
  project_id: string | null;
}

interface NodeState {
  node_id: string;
  host_os: HostOs;
  projects: NodeProject[];
  sessions: Map<string, SessionState>;
  registered_at: string;
}

/**
 * Online node inventory and session ownership. A session has at most one owning
 * node; claiming it from a second node is an immediate conflict rather than a
 * last-writer-wins reassignment.
 */
export class NodeRegistry {
  private readonly nodes = new Map<string, NodeState>();
  private readonly sessionOwners = new Map<string, string>();

  register(params: NodeRegisterParams, registeredAt = nowRfc3339()): void {
    if (this.nodes.has(params.node_id)) {
      throw new NodeAlreadyRegisteredError(params.node_id);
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
        throw new SessionBindingConflictError(
          session.session_id,
          owner,
          params.node_id,
        );
      }
    }

    const state: NodeState = {
      node_id: params.node_id,
      host_os: params.host_os,
      projects: params.projects.map((project) => ({ ...project })),
      sessions: new Map(),
      registered_at: registeredAt,
    };

    this.nodes.set(params.node_id, state);
    for (const session of sessions) {
      state.sessions.set(session.session_id, {
        project_id: session.project_id,
      });
      this.sessionOwners.set(session.session_id, params.node_id);
    }
  }

  unregister(nodeId: string): string[] {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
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
    return [...this.nodes.values()].map((state) => ({
      node_id: state.node_id,
      host_os: state.host_os,
      online: true,
      projects: state.projects.map((project) => ({ ...project })),
    }));
  }

  bindSession(
    sessionId: string,
    nodeId: string,
    projectId: string | null = null,
  ): void {
    const state = this.nodes.get(nodeId);
    if (state === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const owner = this.sessionOwners.get(sessionId);
    if (owner !== undefined && owner !== nodeId) {
      throw new SessionBindingConflictError(sessionId, owner, nodeId);
    }
    state.sessions.set(sessionId, { project_id: projectId });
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

  registeredAt(nodeId: string): string | null {
    return this.nodes.get(nodeId)?.registered_at ?? null;
  }

  sessionEntries(): Array<{
    session_id: string;
    node_id: string;
    project_id: string | null;
    registered_at: string;
  }> {
    const entries: Array<{
      session_id: string;
      node_id: string;
      project_id: string | null;
      registered_at: string;
    }> = [];
    for (const state of this.nodes.values()) {
      for (const [sessionId, session] of state.sessions) {
        entries.push({
          session_id: sessionId,
          node_id: state.node_id,
          project_id: session.project_id,
          registered_at: state.registered_at,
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

function toView(state: NodeState): RegisteredNode {
  return {
    nodeId: state.node_id,
    hostOs: state.host_os,
    projects: state.projects.map((project) => ({ ...project })),
    sessions: [...state.sessions.keys()],
    registeredAt: state.registered_at,
  };
}

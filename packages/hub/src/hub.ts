import {
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type HostOs,
  type NodeRegisterParams,
  type Project,
  type RunnerCursor,
  type SessionEndReason,
  type SessionSummary,
  META_RUN_SESSION,
  ValidationError,
  createCanonicalEvent,
  nowRfc3339,
  parseCanonicalEvent,
} from "@pi-nest/shared";
import type { BlobStore } from "./blob/interfaces.js";
import type {
  CreateProjectRecord,
  HubDatabase,
  SessionListQuery,
  SessionOwnerRecord,
} from "./db/interfaces.js";
import {
  NodeNotFoundError,
  SessionBindingConflictError,
  SessionClosedError,
  SessionGenerationConflictError,
  SessionOwnerOnlineError,
  StaleNodeEpochError,
  StaleSessionGenerationError,
} from "./errors.js";
import { CanonicalEventStream, type SubscriberErrorHandler } from "./relay/event-stream.js";
import { NodeRegistry } from "./relay/node-registry.js";
import { SessionWriterLock } from "./relay/writer-lock.js";

export interface HubOptions {
  database: HubDatabase;
  blobs: BlobStore;
  onSubscriberError?: SubscriberErrorHandler;
}

export interface AppendEventContext {
  /** When set, the event must carry this node id. */
  nodeId?: string | null;
  /** Connection epoch presented by the node at the transport level. */
  nodeEpoch?: number | null;
  /** When set, the event must carry this generation. */
  generation?: number;
}

const DEFAULT_SESSION_LIMIT = 100;
const MAX_SESSION_LIMIT = 1000;

/**
 * The Hub owns the domain policy: fencing on append, durable ownership, the
 * writer lease, node inventory, and what a session listing shows. It contains
 * no agent reasoning and no provider-specific policy. The transports (the HTTP
 * routes and the WebSocket relay) project requests onto these methods; the
 * relay additionally reaches into the stores for its live reads, which is what
 * makes it an internal transport layer of this Hub rather than a second Hub.
 */
export class Hub {
  readonly database: HubDatabase;
  readonly blobs: BlobStore;
  readonly nodes = new NodeRegistry();
  readonly locks = new SessionWriterLock();
  readonly stream: CanonicalEventStream;

  constructor(options: HubOptions) {
    this.database = options.database;
    this.blobs = options.blobs;
    this.stream = new CanonicalEventStream(
      options.database,
      options.onSubscriberError,
    );
  }

  static async open(options: HubOptions): Promise<Hub> {
    const hub = new Hub(options);
    try {
      await hub.database.initialize();
    } catch (error) {
      await hub.database.close().catch(() => undefined);
      throw error;
    }
    return hub;
  }

  async close(): Promise<void> {
    await this.database.close();
  }

  async appendEvent(
    value: unknown,
    context: AppendEventContext = {},
  ): Promise<CanonicalEvent> {
    const event = parseCanonicalEvent(value);
    if (
      context.nodeId !== undefined &&
      context.nodeId !== null &&
      event.meta.node_id !== context.nodeId
    ) {
      throw new ValidationError(
        "event.meta.node_id",
        `must equal the authenticated node ${context.nodeId}`,
      );
    }
    if (
      context.generation !== undefined &&
      event.meta.generation !== context.generation
    ) {
      throw new StaleSessionGenerationError(
        event.session_id,
        event.meta.generation,
      );
    }
    if (context.nodeEpoch !== undefined && context.nodeEpoch !== null) {
      const activeEpoch = this.nodes.epochOf(event.meta.node_id);
      if (activeEpoch !== null && activeEpoch !== context.nodeEpoch) {
        throw new StaleNodeEpochError(event.meta.node_id, context.nodeEpoch);
      }
    }

    const owner = await this.database.getSessionOwner(event.session_id);
    if (owner === null) {
      if (event.meta.generation !== 1) {
        throw new StaleSessionGenerationError(
          event.session_id,
          event.meta.generation,
        );
      }
      await this.database.bindSessionOwner(
        event.session_id,
        event.meta.node_id,
        event.meta.host_os,
        event.ts,
      );
    } else if (!owner.active) {
      throw new SessionClosedError(event.session_id);
    } else if (
      owner.node_id !== event.meta.node_id ||
      owner.generation !== event.meta.generation
    ) {
      throw new StaleSessionGenerationError(
        event.session_id,
        event.meta.generation,
      );
    }

    await this.stream.append(event);
    return event;
  }

  async bindSession(
    sessionId: string,
    nodeId: string,
    projectId: string | null,
    generation = 1,
  ): Promise<SessionOwnerRecord> {
    if (generation !== 1) {
      throw new ValidationError(
        "generation",
        "a newly created session starts at generation 1",
      );
    }
    const hostOs = this.hostOsOf(nodeId);
    const owner = await this.database.bindSessionOwner(
      sessionId,
      nodeId,
      hostOs,
      nowRfc3339(),
    );
    this.nodes.bindSession(sessionId, nodeId, projectId, owner.generation);
    return owner;
  }

  /**
   * A node's report that a live session joined a project (or moved inside it).
   * The report is a fact the session stated about itself, so it becomes durable
   * here: the ownership row is written (or verified) at report time, not on the
   * session's next append. The registry still holds the live routing view.
   */
  async joinProject(
    sessionId: string,
    nodeId: string,
    projectId: string,
    localPath: string,
  ): Promise<SessionOwnerRecord | null> {
    const current = this.nodes.projectIdForSession(sessionId);
    if (current !== null && current !== projectId) {
      throw new ValidationError(
        "project_id",
        `Session ${sessionId} already belongs to project ${current}; a session never changes projects`,
      );
    }
    this.nodes.rememberProject(nodeId, projectId, localPath);

    const existing = await this.database.getSessionOwner(sessionId);
    if (existing === null) {
      // The session has not appended yet; its first event will create the
      // ownership row with the node id this report came from.
      this.nodes.bindSession(sessionId, nodeId, projectId, 1);
      return null;
    }
    if (!existing.active || existing.node_id !== nodeId) {
      throw new SessionBindingConflictError(
        sessionId,
        existing.node_id,
        nodeId,
      );
    }
    this.nodes.bindSession(
      sessionId,
      nodeId,
      projectId,
      existing.generation,
    );
    return existing;
  }

  async registerNode(params: NodeRegisterParams): Promise<void> {
    const sessions: NonNullable<NodeRegisterParams["sessions"]> = [];
    for (const session of params.sessions ?? []) {
      const owner = await this.database.getSessionOwner(session.session_id);
      if (owner === null) {
        const created = await this.database.bindSessionOwner(
          session.session_id,
          params.node_id,
          params.host_os,
          nowRfc3339(),
        );
        sessions.push({
          session_id: session.session_id,
          project_id: session.project_id,
          generation: created.generation,
        });
        continue;
      }
      if (owner.node_id !== params.node_id) {
        throw new SessionBindingConflictError(
          session.session_id,
          owner.node_id,
          params.node_id,
        );
      }
      if (!owner.active) {
        throw new SessionClosedError(session.session_id);
      }
      sessions.push({
        session_id: session.session_id,
        project_id: session.project_id,
        generation: owner.generation,
      });
    }

    this.nodes.register({ ...params, sessions });
  }

  async claimSession(
    sessionId: string,
    nodeId: string,
    expectedGeneration: number,
    projectId: string | null = null,
  ): Promise<SessionOwnerRecord> {
    if (!this.nodes.has(nodeId)) {
      throw new NodeNotFoundError(nodeId);
    }
    const current = await this.database.getSessionOwner(sessionId);
    if (current !== null) {
      if (current.generation !== expectedGeneration) {
        throw new SessionGenerationConflictError(
          sessionId,
          expectedGeneration,
          current.generation,
        );
      }
      if (
        current.active &&
        current.node_id !== nodeId &&
        this.nodes.isOnline(current.node_id)
      ) {
        throw new SessionOwnerOnlineError(sessionId, current.node_id);
      }
    } else if (expectedGeneration !== 0) {
      throw new SessionGenerationConflictError(
        sessionId,
        expectedGeneration,
        0,
      );
    }

    if (this.locks.isHeld(sessionId)) {
      throw new SessionGenerationConflictError(
        sessionId,
        expectedGeneration,
        current?.generation ?? 0,
      );
    }

    const existingProject = this.nodes.projectIdForSession(sessionId);
    const claimed = await this.database.claimSessionOwner(
      sessionId,
      nodeId,
      this.hostOsOf(nodeId),
      expectedGeneration,
      nowRfc3339(),
    );
    this.nodes.unbindSession(sessionId);
    this.nodes.bindSession(
      sessionId,
      nodeId,
      projectId ?? existingProject,
      claimed.generation,
    );
    return claimed;
  }

  async releaseSession(sessionId: string, nodeId: string): Promise<void> {
    await this.database.releaseSessionOwner(sessionId, nodeId);
    const owner = this.nodes.nodeForSession(sessionId);
    if (owner === nodeId) {
      this.nodes.unbindSession(sessionId);
    }
  }

  /**
   * Ends a session on behalf of an offline owner. The owning node normally
   * records `session_end` itself before the Hub releases it; this path exists so
   * an offline close is still visible in the canonical log.
   */
  async endSession(
    sessionId: string,
    reason: SessionEndReason,
  ): Promise<CanonicalEvent | null> {
    const owner = await this.database.getSessionOwner(sessionId);
    if (owner === null || !owner.active) {
      return null;
    }
    const event = createCanonicalEvent({
      session_id: sessionId,
      parent_session_id: null,
      actor: "system",
      kind: "session_end",
      payload: { reason },
      meta: {
        node_id: owner.node_id,
        host_os: owner.host_os,
        project_id: this.nodes.projectIdForSession(sessionId),
        git_head: null,
        generation: owner.generation,
      },
    });
    await this.appendEvent(event, {
      nodeId: owner.node_id,
      generation: owner.generation,
    });
    await this.releaseSession(sessionId, owner.node_id);
    return event;
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    return this.database.getEvent(eventId);
  }

  async readEvents(query: EventReadQuery): Promise<CanonicalEvent[]> {
    return this.database.readEvents(query);
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    return this.database.searchEvents(query);
  }

  async listSessions(query: SessionListQuery = {}): Promise<SessionSummary[]> {
    const limit = query.limit ?? DEFAULT_SESSION_LIMIT;
    if (!Number.isSafeInteger(limit) || limit < 1 || limit > MAX_SESSION_LIMIT) {
      throw new ValidationError(
        "limit",
        `must be an integer between 1 and ${MAX_SESSION_LIMIT}`,
      );
    }

    const stored = await this.database.listSessions({
      ...(query.project_id === undefined
        ? {}
        : { project_id: query.project_id }),
      ...(query.needs_human === undefined
        ? {}
        : { needs_human: query.needs_human }),
    });

    const sessions = new Map<string, SessionSummary>();
    for (const summary of stored) {
      sessions.set(summary.session_id, summary);
    }

    for (const entry of this.nodes.sessionEntries()) {
      if (sessions.has(entry.session_id)) {
        continue;
      }
      if (
        query.project_id !== undefined &&
        entry.project_id !== query.project_id
      ) {
        continue;
      }
      if (query.needs_human === true) {
        continue;
      }
      sessions.set(entry.session_id, {
        session_id: entry.session_id,
        parent_session_id: null,
        project_id: entry.project_id,
        node_id: entry.node_id,
        status: this.locks.isHeld(entry.session_id) ? "active" : "idle",
        needs_human: false,
        updated_at: entry.registered_at,
        cwd:
          entry.project_id === null
            ? null
            : (this.nodes
                .get(entry.node_id)
                ?.projects.find(
                  (project) => project.project_id === entry.project_id,
                )?.local_path ?? null),
        title: null,
      });
    }

    const withRuntimeState = [...sessions.values()].map((summary) => {
      if (
        summary.status !== "closed" &&
        this.locks.isHeld(summary.session_id) &&
        !summary.needs_human
      ) {
        return { ...summary, status: "active" as const };
      }
      return summary;
    });

    const filtered = withRuntimeState.filter((summary) => {
      if (summary.session_id === META_RUN_SESSION) {
        return false;
      }
      if (
        query.status !== undefined &&
        summary.status !== query.status
      ) {
        return false;
      }
      return true;
    });

    filtered.sort((left, right) => {
      const byTime = right.updated_at.localeCompare(left.updated_at);
      return byTime !== 0
        ? byTime
        : left.session_id.localeCompare(right.session_id);
    });

    return filtered.slice(0, limit);
  }

  async createProject(input: CreateProjectRecord): Promise<Project> {
    return this.database.createProject(input);
  }

  async getProject(projectId: string): Promise<Project | null> {
    return this.database.getProject(projectId);
  }

  async findProjectByAlias(alias: string): Promise<Project | null> {
    return this.database.findProjectByAlias(alias);
  }

  async addProjectAlias(projectId: string, alias: string): Promise<Project> {
    return this.database.addProjectAlias(projectId, alias);
  }

  async listProjects(): Promise<Project[]> {
    return this.database.listProjects();
  }

  async getCursor(name: string): Promise<RunnerCursor | null> {
    return this.database.getCursor(name);
  }

  async setCursor(
    name: string,
    eventId: string,
    expectedEventId: string | null,
  ): Promise<RunnerCursor> {
    return this.database.setCursor(name, eventId, expectedEventId);
  }

  private hostOsOf(nodeId: string): HostOs {
    const node = this.nodes.get(nodeId);
    if (node === null) {
      throw new NodeNotFoundError(nodeId);
    }
    return node.hostOs;
  }
}

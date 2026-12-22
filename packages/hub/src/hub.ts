import {
  ValidationError,
  parseCanonicalEvent,
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type MemoryRunPayload,
  type MemoryRunRecord,
  type NodeRegisterParams,
  type PermissionRequestedNotification,
  type Project,
  type RunnerCursor,
  type SessionSummary,
} from "@pi-nest/shared";
import type { BlobStore } from "./blob/interfaces.js";
import type {
  CreateProjectRecord,
  HubDatabase,
  SessionRecord,
} from "./db/interfaces.js";
import {
  SessionBindingConflictError,
  SessionNotFoundError,
  StaleNodeEpochError,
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
}

const DEFAULT_SESSION_LIMIT = 100;
const MAX_SESSION_LIMIT = 1000;

/**
 * The Hub owns the domain policy: fencing on append, node ownership of durable
 * sessions, the writer lease, node inventory, and what a session listing shows.
 * It contains no agent reasoning and no provider-specific policy.
 */
export class Hub {
  readonly database: HubDatabase;
  readonly blobs: BlobStore;
  readonly nodes = new NodeRegistry();
  readonly locks = new SessionWriterLock();
  readonly stream: CanonicalEventStream;
  private readonly pendingPermissions = new Map<
    string,
    Map<string, PermissionRequestedNotification>
  >();

  notePendingPermission(req: PermissionRequestedNotification): void {
    let map = this.pendingPermissions.get(req.session_id);
    if (map === undefined) {
      map = new Map();
      this.pendingPermissions.set(req.session_id, map);
    }
    map.set(req.request_id, req);
  }

  clearPendingPermission(sessionId: string, requestId: string): void {
    const map = this.pendingPermissions.get(sessionId);
    if (map === undefined) return;
    map.delete(requestId);
    if (map.size === 0) {
      this.pendingPermissions.delete(sessionId);
    }
  }

  /** A turn that ended is no longer waiting for anyone. */
  clearPendingPermissions(sessionId: string): void {
    this.pendingPermissions.delete(sessionId);
  }

  listPendingPermissions(): PermissionRequestedNotification[] {
    return [...this.pendingPermissions.values()].flatMap((requests) => [
      ...requests.values(),
    ]);
  }

  hasPendingPermission(sessionId: string): boolean {
    const map = this.pendingPermissions.get(sessionId);
    return map !== undefined && map.size > 0;
  }

  hasAnyActiveSession(): boolean {
    return this.locks.size > 0;
  }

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
    if (context.nodeEpoch !== undefined && context.nodeEpoch !== null) {
      const activeEpoch = this.nodes.epochOf(event.meta.node_id);
      if (activeEpoch !== null && activeEpoch !== context.nodeEpoch) {
        throw new StaleNodeEpochError(event.meta.node_id, context.nodeEpoch);
      }
    }

    let session = await this.database.getSession(event.session_id);
    if (session === null) {
      const cwd =
        event.kind === "session_meta" &&
        typeof (event.payload as { cwd?: unknown }).cwd === "string"
          ? (event.payload as { cwd: string }).cwd
          : null;
      session = await this.database.ensureSession({
        session_id: event.session_id,
        node_id: event.meta.node_id,
        project_id: event.meta.project_id,
        cwd,
        created_at: event.ts,
      });
    }
    if (session.node_id !== event.meta.node_id) {
      throw new SessionBindingConflictError(
        event.session_id,
        session.node_id,
        event.meta.node_id,
      );
    }

    await this.stream.append(event);
    return event;
  }

  async registerNode(params: NodeRegisterParams): Promise<void> {
    this.nodes.register(params);
  }

  async getSession(sessionId: string): Promise<SessionRecord | null> {
    return this.database.getSession(sessionId);
  }

  async registerSession(input: {
    session_id: string;
    node_id: string;
    project_id: string | null;
    cwd: string;
    created_at: string;
  }): Promise<SessionRecord> {
    const existing = await this.database.getSession(input.session_id);
    if (existing === null) {
      return this.database.ensureSession(input);
    }
    if (existing.node_id !== input.node_id) {
      throw new SessionBindingConflictError(
        input.session_id,
        existing.node_id,
        input.node_id,
      );
    }
    return existing;
  }

  async setSessionTitle(
    sessionId: string,
    title: string,
  ): Promise<SessionRecord> {
    const session = await this.database.getSession(sessionId);
    if (session === null) {
      throw new SessionNotFoundError(sessionId);
    }
    return this.database.setSessionTitle(sessionId, title);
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

  async listSessions(
    query: {
      project_id?: string | null;
      status?: SessionSummary["status"];
      limit?: number;
    } = {},
  ): Promise<SessionSummary[]> {
    const limit = query.limit ?? DEFAULT_SESSION_LIMIT;
    if (!Number.isSafeInteger(limit) || limit < 1 || limit > MAX_SESSION_LIMIT) {
      throw new ValidationError(
        "limit",
        `must be an integer between 1 and ${MAX_SESSION_LIMIT}`,
      );
    }

    const summaries = await this.database.listSessions();
    const withRuntimeState = summaries.map((summary) => {
      if (this.hasPendingPermission(summary.session_id)) {
        return { ...summary, status: "awaiting_approval" as const };
      }
      if (this.locks.isHeld(summary.session_id)) {
        return { ...summary, status: "active" as const };
      }
      return summary;
    });

    const filtered = withRuntimeState.filter((summary) => {
      if (
        query.project_id !== undefined &&
        summary.project_id !== query.project_id
      ) {
        return false;
      }
      if (query.status !== undefined && summary.status !== query.status) {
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

  async appendMemoryRun(payload: MemoryRunPayload): Promise<MemoryRunRecord> {
    return this.database.appendMemoryRun(payload);
  }

  async getMemoryRun(runId: string): Promise<MemoryRunRecord | null> {
    return this.database.getMemoryRun(runId);
  }

  async listMemoryRuns(limit: number): Promise<MemoryRunRecord[]> {
    return this.database.listMemoryRuns(limit);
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

  async setProjectName(projectId: string, name: string): Promise<Project> {
    return this.database.setProjectName(projectId, name);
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
}

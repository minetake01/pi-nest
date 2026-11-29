import type {
  CanonicalEvent,
  EventReadQuery,
  EventSearchQuery,
  HostOs,
  Project,
  RunnerCursor,
  SessionStatus,
  SessionSummary,
} from "@pi-nest/shared";

export interface CreateProjectRecord {
  name: string;
  aliases?: string[];
}

export interface SessionListQuery {
  project_id?: string | null;
  status?: SessionStatus;
  needs_human?: boolean;
  limit?: number;
}

export interface SessionOwnerRecord {
  session_id: string;
  node_id: string;
  host_os: HostOs;
  generation: number;
  /** False after `session_end`; the row is retained so generation stays monotonic. */
  active: boolean;
  updated_at: string;
  released_at: string | null;
}

/**
 * The only write on the canonical log is append. There is deliberately no
 * update or delete method: immutability is expressed by the type, enforced by
 * database triggers, and asserted by tests.
 */
export interface EventStore {
  appendEvent(event: CanonicalEvent): Promise<void>;
  getEvent(eventId: string): Promise<CanonicalEvent | null>;
  readEvents(query: EventReadQuery): Promise<CanonicalEvent[]>;
  searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]>;
  listSessions(query?: SessionListQuery): Promise<SessionSummary[]>;
}

export interface ProjectStore {
  createProject(input: CreateProjectRecord): Promise<Project>;
  getProject(projectId: string): Promise<Project | null>;
  findProjectByAlias(alias: string): Promise<Project | null>;
  addProjectAlias(projectId: string, alias: string): Promise<Project>;
  listProjects(): Promise<Project[]>;
}

export interface CursorStore {
  getCursor(name: string): Promise<RunnerCursor | null>;
  /**
   * Compare-and-swap write. `expectedEventId` must equal the current cursor
   * event id, or be null when no cursor exists yet.
   */
  setCursor(
    name: string,
    lastProcessedEventId: string,
    expectedEventId: string | null,
  ): Promise<RunnerCursor>;
}

/**
 * Durable session ownership and generation fencing. A session can be handed to
 * another node, but never at the same generation: the new owner increments it
 * and the Hub rejects events that still carry the old generation.
 */
export interface SessionOwnershipStore {
  getSessionOwner(sessionId: string): Promise<SessionOwnerRecord | null>;
  /** Insert generation 1, or verify the existing owner matches exactly. */
  bindSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    updatedAt: string,
  ): Promise<SessionOwnerRecord>;
  /** Compare-and-swap the generation and move ownership. */
  claimSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    expectedGeneration: number,
    updatedAt: string,
  ): Promise<SessionOwnerRecord>;
  releaseSessionOwner(sessionId: string, nodeId: string): Promise<void>;
}

export interface HubDatabase
  extends EventStore,
    ProjectStore,
    CursorStore,
    SessionOwnershipStore {
  initialize(): Promise<void>;
  close(): Promise<void>;
}

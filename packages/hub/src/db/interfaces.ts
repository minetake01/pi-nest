import type {
  CanonicalEvent,
  EventReadQuery,
  EventSearchQuery,
  Project,
  RunnerCursor,
  SessionSummary,
} from "@pi-nest/shared";
import type {
  MemoryRunPayload,
  MemoryRunRecord,
} from "@pi-nest/shared";

export interface CreateProjectRecord {
  name: string;
  aliases?: string[];
}

/** A session belongs to the node that created it for its whole life. */
export interface SessionRecord {
  session_id: string;
  node_id: string;
  project_id: string | null;
  cwd: string | null;
  title: string | null;
  created_at: string;
}

export interface NewSessionRecord {
  session_id: string;
  node_id: string;
  project_id: string | null;
  cwd: string | null;
  created_at: string;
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
}

export interface SessionStore {
  getSession(sessionId: string): Promise<SessionRecord | null>;
  listSessions(): Promise<SessionSummary[]>;
  ensureSession(input: NewSessionRecord): Promise<SessionRecord>;
  setSessionTitle(sessionId: string, title: string): Promise<SessionRecord>;
}

export interface ProjectStore {
  createProject(input: CreateProjectRecord): Promise<Project>;
  getProject(projectId: string): Promise<Project | null>;
  findProjectByAlias(alias: string): Promise<Project | null>;
  addProjectAlias(projectId: string, alias: string): Promise<Project>;
  setProjectName(projectId: string, name: string): Promise<Project>;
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

export interface MemoryRunStore {
  appendMemoryRun(payload: MemoryRunPayload): Promise<MemoryRunRecord>;
  getMemoryRun(runId: string): Promise<MemoryRunRecord | null>;
  listMemoryRuns(limit: number): Promise<MemoryRunRecord[]>;
}

export interface HubDatabase
  extends EventStore,
    SessionStore,
    ProjectStore,
    CursorStore,
    MemoryRunStore {
  initialize(): Promise<void>;
  close(): Promise<void>;
}

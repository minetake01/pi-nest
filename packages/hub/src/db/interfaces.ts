import type {
  CanonicalEvent,
  EventReadQuery,
  EventSearchQuery,
  Project,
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
  getCursor(name: string): Promise<string | null>;
  setCursor(name: string, lastProcessedEventId: string): Promise<void>;
}

export interface HubDatabase extends EventStore, ProjectStore, CursorStore {
  initialize(): Promise<void>;
  close(): Promise<void>;
}

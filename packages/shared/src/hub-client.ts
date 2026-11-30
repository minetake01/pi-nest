import type {
  CanonicalEvent,
  EventReadQuery,
  EventSearchQuery,
  SessionSummary,
} from "./events.js";
import type { EventBlobDigest } from "./entries.js";
import type { CreateProjectInput, Project } from "./projects.js";

export interface RunnerCursor {
  name: string;
  last_processed_event_id: string;
  /** Hub append order of `last_processed_event_id`. */
  seq: number;
  updated_at: string;
}

/**
 * The node identity a credential is allowed to register as. `node_id` is null
 * for an unbound credential, where the node's configured id is authoritative.
 */
export interface NodeIdentity {
  node_id: string | null;
}

export interface HubCursorStore {
  getCursor(name: string): Promise<RunnerCursor | null>;
  /**
   * Compare-and-swap the cursor. `expectedEventId` must equal the current
   * value, or be null when the cursor does not exist yet.
   */
  setCursor(
    name: string,
    lastProcessedEventId: string,
    expectedEventId: string | null,
  ): Promise<RunnerCursor>;
}

export interface NodeHeartbeatParams {
  node_id: string;
  epoch: number;
}

export interface NodeHeartbeatResult {
  node_id: string;
  online: true;
  server_time: string;
}

export interface SessionClaimParams {
  session_id: string;
  node_id: string;
  expected_generation: number;
}

export interface SessionClaimResult {
  session_id: string;
  node_id: string;
  generation: number;
}

/**
 * Read surface shared by `hub-sync` tools and evidence verification. Types and
 * the pure text projection live in `shared`; the transport is injected.
 */
export interface HubReader {
  getEvent(eventId: string): Promise<CanonicalEvent | null>;
  readEvents(query: EventReadQuery): Promise<CanonicalEvent[]>;
  searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]>;
  listSessions(query?: {
    project_id?: string | null;
    status?: string;
    needs_human?: boolean;
    limit?: number;
  }): Promise<SessionSummary[]>;
}

export interface HubEventWriter {
  /** Resolves when the event is durable. A duplicate event is success. */
  appendEvent(event: CanonicalEvent): Promise<void>;
}

export interface HubBlobStore {
  putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest>;
  getBlob(key: string): Promise<Uint8Array>;
}

export interface HubProjectStore {
  findProjectByAlias(alias: string): Promise<Project | null>;
  createProject(input: CreateProjectInput): Promise<Project>;
  addProjectAlias(projectId: string, alias: string): Promise<Project>;
  listProjects(): Promise<Project[]>;
}

export interface HubControl {
  heartbeat(
    params: NodeHeartbeatParams,
  ): Promise<NodeHeartbeatResult>;
  claimSession(
    params: SessionClaimParams,
  ): Promise<SessionClaimResult>;
}

export interface HubClient
  extends HubReader,
    HubEventWriter,
    HubBlobStore,
    HubProjectStore,
    HubCursorStore {
  readonly baseUrl: string;
}

/**
 * A non-2xx Hub response or a transport failure. `retryable` is the recorder's
 * outbox policy input; permanent failures stop the turn instead of continuing
 * silently.
 */
export class HubClientError extends Error {
  readonly status: number | null;
  readonly code: string | null;
  readonly retryable: boolean;

  constructor(
    message: string,
    options: {
      status?: number | null;
      code?: string | null;
      retryable?: boolean;
      cause?: unknown;
    } = {},
  ) {
    super(message, options.cause === undefined ? undefined : {
      cause: options.cause,
    });
    this.name = "HubClientError";
    this.status = options.status ?? null;
    this.code = options.code ?? null;
    this.retryable = options.retryable ?? false;
  }
}

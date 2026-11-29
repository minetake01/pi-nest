import {
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type Project,
  type SessionSummary,
  ValidationError,
  parseCanonicalEvent,
} from "@pi-nest/shared";
import type { BlobStore } from "./blob/interfaces.js";
import type {
  CreateProjectRecord,
  HubDatabase,
  SessionListQuery,
} from "./db/interfaces.js";
import { CanonicalEventStream, type SubscriberErrorHandler } from "./relay/event-stream.js";
import { NodeRegistry } from "./relay/node-registry.js";
import { SessionWriterLock } from "./relay/writer-lock.js";

export interface HubOptions {
  database: HubDatabase;
  blobs: BlobStore;
  onSubscriberError?: SubscriberErrorHandler;
}

const DEFAULT_SESSION_LIMIT = 100;
const MAX_SESSION_LIMIT = 1000;

/**
 * Thin Hub composition root. It owns storage, blob access, node inventory,
 * writer leases, and the live event stream. It contains no agent reasoning and
 * no provider-specific policy.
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

  async appendEvent(value: unknown): Promise<CanonicalEvent> {
    const event = parseCanonicalEvent(value);
    await this.stream.append(event);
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
      limit: MAX_SESSION_LIMIT,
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
      });
    }

    const withRuntimeState = [...sessions.values()].map((summary) => {
      if (this.locks.isHeld(summary.session_id) && !summary.needs_human) {
        return { ...summary, status: "active" as const };
      }
      return summary;
    });

    const filtered = withRuntimeState.filter((summary) => {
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

  async getCursor(name: string): Promise<string | null> {
    return this.database.getCursor(name);
  }

  async setCursor(name: string, eventId: string): Promise<void> {
    return this.database.setCursor(name, eventId);
  }
}

import { mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { DatabaseSync, type SQLInputValue } from "node:sqlite";
import {
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type HostOs,
  type Project,
  type RunnerCursor,
  type SessionStatus,
  type SessionSummary,
  ValidationError,
  newUuidv7,
  normalizeGitRemoteUrl,
  nowRfc3339,
  parseCanonicalEvent,
} from "@pi-nest/shared";
import {
  CursorConflictError,
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  InvalidCursorError,
  ProjectAliasConflictError,
  ProjectNotFoundError,
  SessionGenerationConflictError,
} from "../errors.js";
import type {
  CreateProjectRecord,
  HubDatabase,
  SessionListQuery,
  SessionOwnerRecord,
} from "./interfaces.js";

const DEFAULT_READ_LIMIT = 500;
const MAX_READ_LIMIT = 5000;
const DEFAULT_SEARCH_LIMIT = 50;
const MAX_SEARCH_LIMIT = 500;
const DEFAULT_SESSION_LIMIT = 100;
const MAX_SESSION_LIMIT = 1000;

const SCHEMA = `
CREATE TABLE IF NOT EXISTS canonical_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL,
  parent_session_id TEXT,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  node_id TEXT NOT NULL,
  host_os TEXT NOT NULL,
  generation INTEGER NOT NULL,
  project_id TEXT,
  git_head TEXT
);

CREATE INDEX IF NOT EXISTS canonical_events_session_seq
  ON canonical_events(session_id, seq);
CREATE INDEX IF NOT EXISTS canonical_events_project_seq
  ON canonical_events(project_id, seq);
CREATE INDEX IF NOT EXISTS canonical_events_kind_seq
  ON canonical_events(kind, seq);

CREATE TRIGGER IF NOT EXISTS canonical_events_no_update
BEFORE UPDATE ON canonical_events
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: UPDATE is forbidden');
END;

CREATE TRIGGER IF NOT EXISTS canonical_events_no_delete
BEFORE DELETE ON canonical_events
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: DELETE is forbidden');
END;

CREATE TRIGGER IF NOT EXISTS canonical_events_no_replace
BEFORE INSERT ON canonical_events
WHEN EXISTS (
  SELECT 1 FROM canonical_events WHERE event_id = NEW.event_id
)
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: duplicate event_id');
END;

CREATE TABLE IF NOT EXISTS projects (
  project_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS project_aliases (
  alias TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS project_aliases_project_id
  ON project_aliases(project_id);

CREATE TABLE IF NOT EXISTS cursors (
  name TEXT PRIMARY KEY,
  last_processed_event_id TEXT NOT NULL
    REFERENCES canonical_events(event_id),
  updated_at TEXT NOT NULL
);

CREATE TRIGGER IF NOT EXISTS cursors_monotonic
BEFORE UPDATE OF last_processed_event_id ON cursors
WHEN (
  SELECT seq FROM canonical_events
  WHERE event_id = NEW.last_processed_event_id
) < (
  SELECT seq FROM canonical_events
  WHERE event_id = OLD.last_processed_event_id
)
BEGIN
  SELECT RAISE(ABORT, 'cursor must advance monotonically');
END;

CREATE TABLE IF NOT EXISTS session_owners (
  session_id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL,
  host_os TEXT NOT NULL,
  generation INTEGER NOT NULL,
  active INTEGER NOT NULL DEFAULT 1,
  updated_at TEXT NOT NULL,
  released_at TEXT
);
`;

function asString(value: unknown, column: string): string {
  if (typeof value !== "string") {
    throw new Error(`SQLite column ${column} is not a string`);
  }
  return value;
}

function asNumber(value: unknown, column: string): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value)) {
    throw new Error(`SQLite column ${column} is not an integer`);
  }
  return value;
}

function asNullableString(
  value: unknown,
  column: string,
): string | null {
  if (value === null) {
    return null;
  }
  return asString(value, column);
}

function isConstraintError(error: unknown): boolean {
  return (
    error instanceof Error &&
    (error.message.includes("constraint") ||
      error.message.includes("append-only"))
  );
}

function escapeLike(value: string): string {
  return value.replace(/[\\%_]/g, (character) => `\\${character}`);
}

/**
 * The WHERE fragment that selects every event of the sessions a project owns:
 * the event's own meta, plus the pre-bind (`project_id: null`) events of any
 * session whose latest non-null project is this one. Parameters are bound as
 * `project_id` twice, once per branch.
 */
function projectMembershipSql(): string {
  return `
    session_id IN (
      SELECT session_id FROM canonical_events
      WHERE project_id = :project_id
      UNION
      SELECT session_id FROM canonical_events
      WHERE project_id IS NOT NULL
      GROUP BY session_id
      HAVING MAX(CASE WHEN project_id = :project_id THEN 1 ELSE 0 END) = 1
        AND MAX(seq) = (
          SELECT MAX(inner_event.seq) FROM canonical_events inner_event
          WHERE inner_event.session_id = canonical_events.session_id
            AND inner_event.project_id IS NOT NULL
        )
    )
  `;
}

function readLimit(value: number | undefined, fallback: number, max: number): number {
  if (value === undefined) {
    return fallback;
  }
  if (!Number.isSafeInteger(value) || value < 1 || value > max) {
    throw new ValidationError("limit", `must be an integer between 1 and ${max}`);
  }
  return value;
}

/**
 * SQLite-backed canonical store. The Hub process is the only writer, so the
 * synchronous DatabaseSync API is sufficient; the public interface stays async
 * so a Postgres adapter is a drop-in replacement.
 */
export class SqliteHubDatabase implements HubDatabase {
  private readonly db: DatabaseSync;
  private initialized = false;

  constructor(path: string) {
    if (path.length === 0) {
      throw new Error("SQLite path must not be empty");
    }
    if (path !== ":memory:" && !path.startsWith("file:")) {
      mkdirSync(dirname(path), { recursive: true });
    }

    this.db = new DatabaseSync(path, {
      enableForeignKeyConstraints: true,
      timeout: 5000,
    });

    if (path !== ":memory:") {
      this.db.exec("PRAGMA journal_mode = WAL");
    }
  }

  async initialize(): Promise<void> {
    if (this.initialized) {
      return;
    }
    this.db.exec(SCHEMA);
    this.initialized = true;
  }

  async close(): Promise<void> {
    if (this.db.isOpen) {
      this.db.close();
    }
  }

  async appendEvent(rawEvent: CanonicalEvent): Promise<void> {
    const event = parseCanonicalEvent(rawEvent);
    const payloadJson = JSON.stringify(event.payload);

    try {
      this.db
        .prepare(
          `INSERT INTO canonical_events (
             event_id, session_id, parent_session_id, ts, actor, kind,
             payload_json, node_id, host_os, project_id, git_head, generation
           ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        )
        .run(
          event.event_id,
          event.session_id,
          event.parent_session_id,
          event.ts,
          event.actor,
          event.kind,
          payloadJson,
          event.meta.node_id,
          event.meta.host_os,
          event.meta.project_id,
          event.meta.git_head,
          event.meta.generation,
        );
    } catch (error) {
      if (isConstraintError(error)) {
        throw new DuplicateEventError(event.event_id);
      }
      throw error;
    }
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    const row = this.db
      .prepare(
        `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind,
                payload_json, node_id, host_os, project_id, git_head, generation
         FROM canonical_events WHERE event_id = ?`,
      )
      .get(eventId);
    return row === undefined ? null : this.toEvent(row);
  }

  async readEvents(query: EventReadQuery): Promise<CanonicalEvent[]> {
    const conditions: string[] = [];
    const parameters: SQLInputValue[] = [];

    if (query.session_id !== undefined) {
      if (typeof query.session_id !== "string" || query.session_id.length === 0) {
        throw new ValidationError("session_id", "must be a non-empty string");
      }
      conditions.push("session_id = ?");
      parameters.push(query.session_id);
    }
    if (query.project_id !== undefined) {
      if (typeof query.project_id !== "string" || query.project_id.length === 0) {
        throw new ValidationError("project_id", "must be a non-empty string");
      }
      conditions.push(
        projectMembershipSql().replaceAll(":project_id", "?"),
      );
      parameters.push(query.project_id, query.project_id);
    }
    if (query.kinds !== undefined) {
      if (query.kinds.length === 0) {
        throw new ValidationError("kinds", "must not be empty");
      }
      conditions.push(`kind IN (${query.kinds.map(() => "?").join(", ")})`);
      parameters.push(...query.kinds);
    }
    if (query.actors !== undefined) {
      if (query.actors.length === 0) {
        throw new ValidationError("actors", "must not be empty");
      }
      conditions.push(`actor IN (${query.actors.map(() => "?").join(", ")})`);
      parameters.push(...query.actors);
    }
    if (
      query.after_seq !== undefined &&
      query.after_event_id !== undefined
    ) {
      throw new ValidationError(
        "after_seq",
        "cannot be combined with after_event_id",
      );
    }
    if (query.after_seq !== undefined) {
      if (!Number.isSafeInteger(query.after_seq) || query.after_seq < 0) {
        throw new ValidationError(
          "after_seq",
          "must be a non-negative integer",
        );
      }
      conditions.push("seq > ?");
      parameters.push(query.after_seq);
    }

    if (query.after_event_id !== undefined) {
      if (query.session_id === undefined) {
        throw new ValidationError(
          "after_event_id",
          "requires session_id so the cursor is unambiguous",
        );
      }
      const cursor = this.db
        .prepare(
          `SELECT session_id, seq FROM canonical_events WHERE event_id = ?`,
        )
        .get(query.after_event_id);
      if (cursor === undefined) {
        throw new InvalidCursorError(
          query.session_id,
          query.after_event_id,
          "cursor event does not exist",
        );
      }
      const cursorSession = asString(cursor["session_id"], "session_id");
      if (cursorSession !== query.session_id) {
        throw new InvalidCursorError(
          query.session_id,
          query.after_event_id,
          "cursor event belongs to another session",
        );
      }
      conditions.push("seq > ?");
      parameters.push(asNumber(cursor["seq"], "seq"));
    }

    const limit = readLimit(query.limit, DEFAULT_READ_LIMIT, MAX_READ_LIMIT);
    const where = conditions.length === 0 ? "" : `WHERE ${conditions.join(" AND ")}`;
    const rows = this.db
      .prepare(
        `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind,
                payload_json, node_id, host_os, project_id, git_head, generation
         FROM canonical_events
         ${where}
         ORDER BY seq ASC
         LIMIT ?`,
      )
      .all(...parameters, limit);

    return rows.map((row) => this.toEvent(row));
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    if (typeof query.query !== "string" || query.query.trim().length === 0) {
      throw new ValidationError("query", "must not be blank");
    }

    const conditions: string[] = ["payload_json LIKE ? ESCAPE '\\'"];
    const parameters: SQLInputValue[] = [`%${escapeLike(query.query)}%`];

    if (query.session_id !== undefined) {
      conditions.push("session_id = ?");
      parameters.push(query.session_id);
    }
    if (query.project_id !== undefined) {
      conditions.push(
        projectMembershipSql().replaceAll(":project_id", "?"),
      );
      parameters.push(query.project_id, query.project_id);
    }

    const limit = readLimit(
      query.limit,
      DEFAULT_SEARCH_LIMIT,
      MAX_SEARCH_LIMIT,
    );
    const rows = this.db
      .prepare(
        `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind,
                payload_json, node_id, host_os, project_id, git_head, generation
         FROM canonical_events
         WHERE ${conditions.join(" AND ")}
         ORDER BY seq DESC
         LIMIT ?`,
      )
      .all(...parameters, limit);

    return rows.map((row) => this.toEvent(row));
  }

  async listSessions(query: SessionListQuery = {}): Promise<SessionSummary[]> {
    const rows = this.db
      .prepare(
        `WITH latest AS (
           SELECT session_id, MAX(seq) AS seq
           FROM canonical_events
           GROUP BY session_id
         ),
         human AS (
           SELECT session_id, MAX(seq) AS seq
           FROM canonical_events
           WHERE actor = 'user' AND kind IN ('prompt', 'entry', 'steer')
           GROUP BY session_id
         ),
         needs AS (
           SELECT session_id, MAX(seq) AS seq
           FROM canonical_events
           WHERE kind = 'needs_human'
           GROUP BY session_id
         )
         SELECT e.session_id, e.parent_session_id, e.node_id, e.kind, e.ts,
                CASE WHEN e.kind = 'session_end' THEN 1 ELSE 0 END AS closed,
                CASE
                  WHEN e.kind <> 'session_end'
                   AND needs.seq IS NOT NULL
                   AND (human.seq IS NULL OR needs.seq > human.seq)
                  THEN 1 ELSE 0
                END AS needs_human,
                (
                  SELECT p.project_id
                  FROM canonical_events p
                  WHERE p.session_id = e.session_id AND p.project_id IS NOT NULL
                  ORDER BY p.seq DESC
                  LIMIT 1
                ) AS project_id,
                (
                  SELECT json_extract(m.payload_json, '$.cwd')
                  FROM canonical_events m
                  WHERE m.session_id = e.session_id AND m.kind = 'session_meta'
                  ORDER BY m.seq DESC
                  LIMIT 1
                ) AS cwd,
                COALESCE(
                  (
                    SELECT json_extract(m.payload_json, '$.title')
                    FROM canonical_events m
                    WHERE m.session_id = e.session_id AND m.kind = 'session_meta'
                    ORDER BY m.seq DESC
                    LIMIT 1
                  ),
                  (
                    SELECT json_extract(q.payload_json, '$.text')
                    FROM canonical_events q
                    WHERE q.session_id = e.session_id
                      AND q.actor = 'user'
                      AND q.kind IN ('prompt', 'entry')
                    ORDER BY q.seq ASC
                    LIMIT 1
                  )
                ) AS title
         FROM canonical_events e
         JOIN latest l ON l.seq = e.seq
         LEFT JOIN human ON human.session_id = e.session_id
         LEFT JOIN needs ON needs.session_id = e.session_id
         ORDER BY e.seq DESC`,
      )
      .all();

    const summaries: SessionSummary[] = rows.map((row) => {
      const closed = asNumber(row["closed"], "closed") === 1;
      const needsHuman =
        !closed && asNumber(row["needs_human"], "needs_human") === 1;
      const status: SessionStatus = closed
        ? "closed"
        : needsHuman
          ? "needs_human"
          : "idle";
      return {
        session_id: asString(row["session_id"], "session_id"),
        parent_session_id: asNullableString(
          row["parent_session_id"],
          "parent_session_id",
        ),
        project_id: asNullableString(row["project_id"], "project_id"),
        node_id: asString(row["node_id"], "node_id"),
        status,
        needs_human: needsHuman,
        updated_at: asString(row["ts"], "ts"),
        cwd: asNullableString(row["cwd"], "cwd"),
        title: asNullableString(row["title"], "title"),
      };
    });

    const filtered = summaries.filter((summary) => {
      if (query.project_id !== undefined) {
        if (summary.project_id !== query.project_id) {
          return false;
        }
      }
      if (query.status !== undefined && summary.status !== query.status) {
        return false;
      }
      if (
        query.needs_human !== undefined &&
        summary.needs_human !== query.needs_human
      ) {
        return false;
      }
      return true;
    });

    if (query.limit === undefined) {
      return filtered;
    }
    return filtered.slice(
      0,
      readLimit(query.limit, DEFAULT_SESSION_LIMIT, MAX_SESSION_LIMIT),
    );
  }

  async getSessionOwner(sessionId: string): Promise<SessionOwnerRecord | null> {
    const row = this.db
      .prepare(
        `SELECT session_id, node_id, host_os, generation, active,
                updated_at, released_at
         FROM session_owners WHERE session_id = ?`,
      )
      .get(sessionId);
    return row === undefined ? null : toSessionOwner(row);
  }

  async bindSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    updatedAt: string,
  ): Promise<SessionOwnerRecord> {
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const current = this.db
        .prepare(
          `SELECT session_id, node_id, host_os, generation, active,
                  updated_at, released_at
           FROM session_owners WHERE session_id = ?`,
        )
        .get(sessionId);
      if (current !== undefined) {
        const owner = toSessionOwner(current);
        if (owner.node_id !== nodeId || owner.generation !== 1 || !owner.active) {
          throw new SessionGenerationConflictError(
            sessionId,
            1,
            owner.generation,
          );
        }
        this.db.exec("COMMIT");
        return owner;
      }

      this.db
        .prepare(
          `INSERT INTO session_owners (
             session_id, node_id, host_os, generation, active, updated_at, released_at
           ) VALUES (?, ?, ?, 1, 1, ?, NULL)`,
        )
        .run(sessionId, nodeId, hostOs, updatedAt);
      this.db.exec("COMMIT");
      return {
        session_id: sessionId,
        node_id: nodeId,
        host_os: hostOs,
        generation: 1,
        active: true,
        updated_at: updatedAt,
        released_at: null,
      };
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }
  }

  async claimSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    expectedGeneration: number,
    updatedAt: string,
  ): Promise<SessionOwnerRecord> {
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const current = this.db
        .prepare(
          `SELECT session_id, node_id, host_os, generation, active,
                  updated_at, released_at
           FROM session_owners WHERE session_id = ?`,
        )
        .get(sessionId);
      if (current === undefined) {
        if (expectedGeneration !== 0) {
          throw new SessionGenerationConflictError(
            sessionId,
            expectedGeneration,
            0,
          );
        }
        this.db
          .prepare(
            `INSERT INTO session_owners (
               session_id, node_id, host_os, generation, active, updated_at, released_at
             ) VALUES (?, ?, ?, 1, 1, ?, NULL)`,
          )
          .run(sessionId, nodeId, hostOs, updatedAt);
        this.db.exec("COMMIT");
        return {
          session_id: sessionId,
          node_id: nodeId,
          host_os: hostOs,
          generation: 1,
          active: true,
          updated_at: updatedAt,
          released_at: null,
        };
      }

      const owner = toSessionOwner(current);
      if (owner.generation !== expectedGeneration) {
        throw new SessionGenerationConflictError(
          sessionId,
          expectedGeneration,
          owner.generation,
        );
      }
      const generation = owner.generation + 1;
      this.db
        .prepare(
          `UPDATE session_owners
           SET node_id = ?, host_os = ?, generation = ?, active = 1,
               updated_at = ?, released_at = NULL
           WHERE session_id = ?`,
        )
        .run(nodeId, hostOs, generation, updatedAt, sessionId);
      this.db.exec("COMMIT");
      return {
        session_id: sessionId,
        node_id: nodeId,
        host_os: hostOs,
        generation,
        active: true,
        updated_at: updatedAt,
        released_at: null,
      };
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }
  }

  async releaseSessionOwner(sessionId: string, nodeId: string): Promise<void> {
    this.db
      .prepare(
        `UPDATE session_owners
         SET active = 0, released_at = ?, updated_at = ?
         WHERE session_id = ? AND node_id = ?`,
      )
      .run(nowRfc3339(), nowRfc3339(), sessionId, nodeId);
  }

  async createProject(input: CreateProjectRecord): Promise<Project> {    const name = input.name.trim();
    if (name.length === 0) {
      throw new ValidationError("name", "must not be empty");
    }
    const aliases = normalizeAliases(input.aliases ?? []);
    const project: Project = {
      project_id: newUuidv7(),
      name,
      aliases,
      created_at: nowRfc3339(),
    };

    this.db.exec("BEGIN IMMEDIATE");
    try {
      this.db
        .prepare(
          "INSERT INTO projects (project_id, name, created_at) VALUES (?, ?, ?)",
        )
        .run(project.project_id, project.name, project.created_at);

      const insertAlias = this.db.prepare(
        "INSERT INTO project_aliases (alias, project_id) VALUES (?, ?)",
      );
      for (const alias of aliases) {
        try {
          insertAlias.run(alias, project.project_id);
        } catch (error) {
          if (isConstraintError(error)) {
            const existing = this.db
              .prepare("SELECT project_id FROM project_aliases WHERE alias = ?")
              .get(alias);
            throw new ProjectAliasConflictError(
              alias,
              existing === undefined
                ? "unknown"
                : asString(existing["project_id"], "project_id"),
            );
          }
          throw error;
        }
      }
      this.db.exec("COMMIT");
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }

    return project;
  }

  async getProject(projectId: string): Promise<Project | null> {
    const row = this.db
      .prepare(
        "SELECT project_id, name, created_at FROM projects WHERE project_id = ?",
      )
      .get(projectId);
    return row === undefined ? null : this.toProject(row);
  }

  async findProjectByAlias(alias: string): Promise<Project | null> {
    const normalized = normalizeGitRemoteUrl(alias);
    const row = this.db
      .prepare(
        `SELECT p.project_id, p.name, p.created_at
         FROM project_aliases a
         JOIN projects p ON p.project_id = a.project_id
         WHERE a.alias = ?`,
      )
      .get(normalized);
    return row === undefined ? null : this.toProject(row);
  }

  async addProjectAlias(projectId: string, alias: string): Promise<Project> {
    const normalized = normalizeGitRemoteUrl(alias);
    const existingProject = await this.getProject(projectId);
    if (existingProject === null) {
      throw new ProjectNotFoundError(projectId);
    }

    const existingAlias = this.db
      .prepare("SELECT project_id FROM project_aliases WHERE alias = ?")
      .get(normalized);
    if (existingAlias !== undefined) {
      const owner = asString(existingAlias["project_id"], "project_id");
      if (owner !== projectId) {
        throw new ProjectAliasConflictError(normalized, owner);
      }
      return existingProject;
    }

    this.db
      .prepare("INSERT INTO project_aliases (alias, project_id) VALUES (?, ?)")
      .run(normalized, projectId);

    const project = await this.getProject(projectId);
    if (project === null) {
      throw new ProjectNotFoundError(projectId);
    }
    return project;
  }

  async listProjects(): Promise<Project[]> {
    const rows = this.db
      .prepare(
        "SELECT project_id, name, created_at FROM projects ORDER BY created_at ASC, project_id ASC",
      )
      .all();
    return rows.map((row) => this.toProject(row));
  }

  async getCursor(name: string): Promise<RunnerCursor | null> {
    validateCursorName(name);
    const row = this.db
      .prepare(
        `SELECT c.name, c.last_processed_event_id, c.updated_at, e.seq
         FROM cursors c
         JOIN canonical_events e ON e.event_id = c.last_processed_event_id
         WHERE c.name = ?`,
      )
      .get(name);
    return row === undefined ? null : toCursor(row);
  }

  async setCursor(
    name: string,
    lastProcessedEventId: string,
    expectedEventId: string | null,
  ): Promise<RunnerCursor> {
    validateCursorName(name);
    if (lastProcessedEventId.length === 0) {
      throw new ValidationError(
        "last_processed_event_id",
        "must not be empty",
      );
    }

    this.db.exec("BEGIN IMMEDIATE");
    try {
      const current = this.db
        .prepare(
          `SELECT c.name, c.last_processed_event_id, c.updated_at, e.seq
           FROM cursors c
           LEFT JOIN canonical_events e ON e.event_id = c.last_processed_event_id
           WHERE c.name = ?`,
        )
        .get(name);
      const currentCursor =
        current === undefined ? null : toCursor(current);
      if (currentCursor === null && expectedEventId !== null) {
        throw new CursorConflictError(name, expectedEventId, null);
      }
      if (
        currentCursor !== null &&
        currentCursor.last_processed_event_id !== expectedEventId
      ) {
        throw new CursorConflictError(
          name,
          expectedEventId,
          currentCursor.last_processed_event_id,
        );
      }

      const event = this.db
        .prepare("SELECT seq FROM canonical_events WHERE event_id = ?")
        .get(lastProcessedEventId);
      if (event === undefined) {
        throw new CursorEventNotFoundError(lastProcessedEventId);
      }
      const seq = asNumber(event["seq"], "seq");

      if (currentCursor !== null && seq < currentCursor.seq) {
        throw new CursorRegressionError(
          name,
          currentCursor.last_processed_event_id,
          lastProcessedEventId,
        );
      }
      if (
        currentCursor !== null &&
        currentCursor.last_processed_event_id === lastProcessedEventId
      ) {
        this.db.exec("COMMIT");
        return currentCursor;
      }

      const updatedAt = nowRfc3339();
      if (currentCursor === null) {
        this.db
          .prepare(
            `INSERT INTO cursors (name, last_processed_event_id, updated_at)
             VALUES (?, ?, ?)`,
          )
          .run(name, lastProcessedEventId, updatedAt);
      } else {
        this.db
          .prepare(
            `UPDATE cursors
             SET last_processed_event_id = ?, updated_at = ?
             WHERE name = ?`,
          )
          .run(lastProcessedEventId, updatedAt, name);
      }
      this.db.exec("COMMIT");
      return {
        name,
        last_processed_event_id: lastProcessedEventId,
        seq,
        updated_at: updatedAt,
      };
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }
  }

  private toEvent(row: Record<string, unknown>): CanonicalEvent {
    const payloadJson = asString(row["payload_json"], "payload_json");
    let payload: unknown;
    try {
      payload = JSON.parse(payloadJson) as unknown;
    } catch (error) {
      throw new Error(
        `Canonical event ${String(row["event_id"])} has invalid payload JSON`,
        { cause: error },
      );
    }

    return parseCanonicalEvent({
      event_id: asString(row["event_id"], "event_id"),
      session_id: asString(row["session_id"], "session_id"),
      parent_session_id: asNullableString(
        row["parent_session_id"],
        "parent_session_id",
      ),
      ts: asString(row["ts"], "ts"),
      actor: asString(row["actor"], "actor"),
      kind: asString(row["kind"], "kind"),
      payload,
      meta: {
        node_id: asString(row["node_id"], "node_id"),
        host_os: asString(row["host_os"], "host_os"),
        project_id: asNullableString(row["project_id"], "project_id"),
        git_head: asNullableString(row["git_head"], "git_head"),
        generation: asNumber(row["generation"], "generation"),
      },
      seq: asNumber(row["seq"], "seq"),
    });
  }

  private toProject(row: Record<string, unknown>): Project {
    const projectId = asString(row["project_id"], "project_id");
    const aliases = this.db
      .prepare(
        "SELECT alias FROM project_aliases WHERE project_id = ? ORDER BY alias ASC",
      )
      .all(projectId)
      .map((aliasRow) => asString(aliasRow["alias"], "alias"));

    return {
      project_id: projectId,
      name: asString(row["name"], "name"),
      aliases,
      created_at: asString(row["created_at"], "created_at"),
    };
  }
}

function normalizeAliases(aliases: readonly string[]): string[] {
  const normalized: string[] = [];
  const seen = new Set<string>();
  for (const alias of aliases) {
    const value = normalizeGitRemoteUrl(alias);
    if (!seen.has(value)) {
      seen.add(value);
      normalized.push(value);
    }
  }
  return normalized.sort();
}

function validateCursorName(name: string): void {
  if (typeof name !== "string" || name.trim().length === 0) {
    throw new ValidationError("cursor name", "must not be blank");
  }
}

function toSessionOwner(row: Record<string, unknown>): SessionOwnerRecord {
  return {
    session_id: asString(row["session_id"], "session_id"),
    node_id: asString(row["node_id"], "node_id"),
    host_os: asString(row["host_os"], "host_os") as HostOs,
    generation: asNumber(row["generation"], "generation"),
    active: asNumber(row["active"], "active") === 1,
    updated_at: asString(row["updated_at"], "updated_at"),
    released_at: asNullableString(row["released_at"], "released_at"),
  };
}

function toCursor(row: Record<string, unknown>): RunnerCursor {
  return {
    name: asString(row["name"], "name"),
    last_processed_event_id: asString(
      row["last_processed_event_id"],
      "last_processed_event_id",
    ),
    seq: asNumber(row["seq"], "seq"),
    updated_at: asString(row["updated_at"], "updated_at"),
  };
}

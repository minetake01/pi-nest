import type {
  CanonicalEvent,
  EventMeta,
  EventReadQuery,
  EventSearchQuery,
  HostOs,
  Project,
  RunnerCursor,
  SessionStatus,
  SessionSummary,
} from "@pi-nest/shared";
import {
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

export interface PostgresQueryResult<T = Record<string, unknown>> {
  rows: T[];
  rowCount: number | null;
}

/**
 * The Hub owns no Postgres driver dependency. Deployments inject an adapter
 * (node-postgres, postgres.js, a pool, or a test double) that satisfies this
 * tiny surface. SQL and row mapping stay in the Hub.
 */
export interface PostgresDriver {
  query<T = Record<string, unknown>>(
    sql: string,
    parameters?: readonly unknown[],
  ): Promise<PostgresQueryResult<T>>;
  withTransaction<T>(
    operation: (driver: PostgresDriver) => Promise<T>,
  ): Promise<T>;
}

const SCHEMA_STATEMENTS = [
  `CREATE TABLE IF NOT EXISTS canonical_events (
     seq BIGSERIAL PRIMARY KEY,
     event_id TEXT NOT NULL UNIQUE,
     session_id TEXT NOT NULL,
     parent_session_id TEXT,
     ts TEXT NOT NULL,
     actor TEXT NOT NULL,
     kind TEXT NOT NULL,
     payload JSONB NOT NULL,
     meta JSONB NOT NULL
   )`,
  `CREATE INDEX IF NOT EXISTS canonical_events_session_seq
     ON canonical_events(session_id, seq)`,
  `CREATE INDEX IF NOT EXISTS canonical_events_project_seq
     ON canonical_events((meta->>'project_id'), seq)`,
  `CREATE INDEX IF NOT EXISTS canonical_events_kind_seq
     ON canonical_events(kind, seq)`,
  `CREATE OR REPLACE FUNCTION pi_nest_canonical_events_immutable()
     RETURNS trigger LANGUAGE plpgsql AS $$
     BEGIN
       RAISE EXCEPTION 'canonical_events is append-only';
     END;
   $$`,
  `DROP TRIGGER IF EXISTS canonical_events_immutable ON canonical_events`,
  `CREATE TRIGGER canonical_events_immutable
     BEFORE UPDATE OR DELETE ON canonical_events
     FOR EACH ROW EXECUTE FUNCTION pi_nest_canonical_events_immutable()`,
  `CREATE TABLE IF NOT EXISTS projects (
     project_id TEXT PRIMARY KEY,
     name TEXT NOT NULL,
     created_at TEXT NOT NULL
   )`,
  `CREATE TABLE IF NOT EXISTS project_aliases (
     alias TEXT PRIMARY KEY,
     project_id TEXT NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE
   )`,
  `CREATE INDEX IF NOT EXISTS project_aliases_project_id
     ON project_aliases(project_id)`,
  `CREATE TABLE IF NOT EXISTS cursors (
     name TEXT PRIMARY KEY,
     last_processed_event_id TEXT NOT NULL REFERENCES canonical_events(event_id),
     updated_at TEXT NOT NULL
   )`,
  `CREATE TABLE IF NOT EXISTS session_owners (
     session_id TEXT PRIMARY KEY,
     node_id TEXT NOT NULL,
     host_os TEXT NOT NULL,
     generation INTEGER NOT NULL,
     active BOOLEAN NOT NULL DEFAULT TRUE,
     updated_at TEXT NOT NULL,
     released_at TEXT
   )`,
  `CREATE OR REPLACE FUNCTION pi_nest_cursors_monotonic()
     RETURNS trigger LANGUAGE plpgsql AS $$
     BEGIN
       IF (
         SELECT seq FROM canonical_events
         WHERE event_id = NEW.last_processed_event_id
       ) < (
         SELECT seq FROM canonical_events
         WHERE event_id = OLD.last_processed_event_id
       ) THEN
         RAISE EXCEPTION 'cursor must advance monotonically';
       END IF;
       RETURN NEW;
     END;
   $$`,
  `DROP TRIGGER IF EXISTS cursors_monotonic ON cursors`,
  `CREATE TRIGGER cursors_monotonic
     BEFORE UPDATE OF last_processed_event_id ON cursors
     FOR EACH ROW EXECUTE FUNCTION pi_nest_cursors_monotonic()`,
];

const DEFAULT_READ_LIMIT = 500;
const MAX_READ_LIMIT = 5000;
const DEFAULT_SEARCH_LIMIT = 50;
const MAX_SEARCH_LIMIT = 500;
const DEFAULT_SESSION_LIMIT = 100;
const MAX_SESSION_LIMIT = 1000;

/**
 * The WHERE fragment that selects every event of the sessions a project owns:
 * the event's own meta, plus the pre-bind (`project_id: null`) events of any
 * session whose latest non-null project is this one. The caller supplies the
 * parameter slot twice, once per branch.
 */
function projectMembershipSql(projectParameter: string): string {
  return `
    session_id IN (
      SELECT session_id FROM canonical_events
      WHERE meta->>'project_id' = ${projectParameter}
      UNION
      SELECT session_id FROM canonical_events
      WHERE meta->>'project_id' IS NOT NULL
      GROUP BY session_id
      HAVING MAX(CASE WHEN meta->>'project_id' = ${projectParameter} THEN 1 ELSE 0 END) = 1
        AND MAX(seq) = (
          SELECT MAX(inner_event.seq) FROM canonical_events inner_event
          WHERE inner_event.session_id = canonical_events.session_id
            AND inner_event.meta->>'project_id' IS NOT NULL
        )
    )
  `;
}

interface EventRow {
  seq: string | number | bigint;
  event_id: string;
  session_id: string;
  parent_session_id: string | null;
  ts: string;
  actor: string;
  kind: string;
  payload: unknown;
  meta: unknown;
}

interface ProjectRow {
  project_id: string;
  name: string;
  created_at: string;
}

interface CursorRow {
  name: string;
  last_processed_event_id: string;
  updated_at: string;
  seq: string | number | bigint;
}

interface SessionRow {
  session_id: string;
  parent_session_id: string | null;
  node_id: string;
  kind: string;
  ts: string;
  project_id: string | null;
  cwd: string | null;
  title: string | null;
  closed: boolean;
  needs_human: boolean;
}

interface SessionOwnerRow {
  session_id: string;
  node_id: string;
  host_os: string;
  generation: number | string;
  active: boolean;
  updated_at: string;
  released_at: string | null;
}

function isPostgresError(error: unknown, code: string): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    "code" in error &&
    (error as { code?: unknown }).code === code
  );
}

function isCursorRegression(error: unknown): boolean {
  return (
    error instanceof Error &&
    error.message.includes("cursor must advance monotonically")
  );
}

function escapeLike(value: string): string {
  return value.replace(/[\\%_]/g, (character) => `\\${character}`);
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

function toSessionOwner(row: SessionOwnerRow): SessionOwnerRecord {
  return {
    session_id: row.session_id,
    node_id: row.node_id,
    host_os: row.host_os as HostOs,
    generation:
      typeof row.generation === "string"
        ? Number.parseInt(row.generation, 10)
        : row.generation,
    active: row.active === true,
    updated_at: row.updated_at,
    released_at: row.released_at,
  };
}

function toCursor(row: CursorRow): RunnerCursor {
  const seq =
    typeof row.seq === "bigint"
      ? Number(row.seq)
      : typeof row.seq === "string"
        ? Number(row.seq)
        : row.seq;
  if (!Number.isSafeInteger(seq) || seq < 0) {
    throw new Error("Postgres cursor seq is not a safe integer");
  }
  return {
    name: row.name,
    last_processed_event_id: row.last_processed_event_id,
    seq,
    updated_at: row.updated_at,
  };
}

/**
 * Postgres implementation of the same append-only contract as SQLite. The SQL
 * is driver-agnostic; `initialize()` must be awaited before use.
 */
export class PostgresHubDatabase implements HubDatabase {
  private readonly driver: PostgresDriver;
  private initialized = false;

  constructor(driver: PostgresDriver) {
    this.driver = driver;
  }

  async initialize(): Promise<void> {
    if (this.initialized) {
      return;
    }
    for (const statement of SCHEMA_STATEMENTS) {
      await this.driver.query(statement);
    }
    this.initialized = true;
  }

  async close(): Promise<void> {
    // The injected driver owns its connection or pool lifecycle.
  }

  async appendEvent(rawEvent: CanonicalEvent): Promise<void> {
    const event = parseCanonicalEvent(rawEvent);
    try {
      await this.driver.query(
        `INSERT INTO canonical_events (
           event_id, session_id, parent_session_id, ts, actor, kind, payload, meta
         ) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb)`,
        [
          event.event_id,
          event.session_id,
          event.parent_session_id,
          event.ts,
          event.actor,
          event.kind,
          JSON.stringify(event.payload),
          JSON.stringify(event.meta),
        ],
      );
    } catch (error) {
      if (isPostgresError(error, "23505")) {
        throw new DuplicateEventError(event.event_id);
      }
      throw error;
    }
  }

  async getEvent(eventId: string): Promise<CanonicalEvent | null> {
    const result = await this.driver.query<EventRow>(
      `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind, payload, meta
       FROM canonical_events WHERE event_id = $1`,
      [eventId],
    );
    const row = result.rows[0];
    return row === undefined ? null : this.toEvent(row);
  }

  async readEvents(query: EventReadQuery): Promise<CanonicalEvent[]> {
    const conditions: string[] = [];
    const parameters: unknown[] = [];

    if (query.session_id !== undefined) {
      if (query.session_id.length === 0) {
        throw new ValidationError("session_id", "must be non-empty");
      }
      parameters.push(query.session_id);
      conditions.push(`session_id = $${parameters.length}`);
    }
    if (query.project_id !== undefined) {
      if (query.project_id.length === 0) {
        throw new ValidationError("project_id", "must be non-empty");
      }
      const firstParameter = parameters.length + 1;
      conditions.push(projectMembershipSql(`$${firstParameter}`));
      parameters.push(query.project_id, query.project_id);
    }
    if (query.kinds !== undefined) {
      if (query.kinds.length === 0) {
        throw new ValidationError("kinds", "must not be empty");
      }
      parameters.push(query.kinds);
      conditions.push(`kind = ANY($${parameters.length}::text[])`);
    }
    if (query.actors !== undefined) {
      if (query.actors.length === 0) {
        throw new ValidationError("actors", "must not be empty");
      }
      parameters.push(query.actors);
      conditions.push(`actor = ANY($${parameters.length}::text[])`);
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
      parameters.push(query.after_seq);
      conditions.push(`seq > $${parameters.length}`);
    }

    if (query.after_event_id !== undefined) {
      if (query.session_id === undefined) {
        throw new ValidationError(
          "after_event_id",
          "requires session_id so the cursor is unambiguous",
        );
      }
      const cursor = await this.driver.query<{
        session_id: string;
        seq: string;
      }>(
        `SELECT session_id, seq FROM canonical_events WHERE event_id = $1`,
        [query.after_event_id],
      );
      const cursorRow = cursor.rows[0];
      if (cursorRow === undefined) {
        throw new InvalidCursorError(
          query.session_id,
          query.after_event_id,
          "cursor event does not exist",
        );
      }
      if (cursorRow.session_id !== query.session_id) {
        throw new InvalidCursorError(
          query.session_id,
          query.after_event_id,
          "cursor event belongs to another session",
        );
      }
      parameters.push(cursorRow.seq);
      conditions.push(`seq > $${parameters.length}`);
    }

    const limit = readLimit(query.limit, DEFAULT_READ_LIMIT, MAX_READ_LIMIT);
    parameters.push(limit);
    const where = conditions.length === 0 ? "" : `WHERE ${conditions.join(" AND ")}`;

    const result = await this.driver.query<EventRow>(
      `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind, payload, meta
       FROM canonical_events
       ${where}
       ORDER BY seq ASC
       LIMIT $${parameters.length}`,
      parameters,
    );
    return result.rows.map((row) => this.toEvent(row));
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    if (query.query.trim().length === 0) {
      throw new ValidationError("query", "must not be blank");
    }

    const conditions: string[] = [
      `payload::text ILIKE $1 ESCAPE '\\'`,
    ];
    const parameters: unknown[] = [`%${escapeLike(query.query)}%`];

    if (query.session_id !== undefined) {
      parameters.push(query.session_id);
      conditions.push(`session_id = $${parameters.length}`);
    }
    if (query.project_id !== undefined) {
      const firstParameter = parameters.length + 1;
      conditions.push(projectMembershipSql(`$${firstParameter}`));
      parameters.push(query.project_id, query.project_id);
    }

    const limit = readLimit(
      query.limit,
      DEFAULT_SEARCH_LIMIT,
      MAX_SEARCH_LIMIT,
    );
    parameters.push(limit);

    const result = await this.driver.query<EventRow>(
      `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind, payload, meta
       FROM canonical_events
       WHERE ${conditions.join(" AND ")}
       ORDER BY seq DESC
       LIMIT $${parameters.length}`,
      parameters,
    );
    return result.rows.map((row) => this.toEvent(row));
  }

  async listSessions(query: SessionListQuery = {}): Promise<SessionSummary[]> {
    const result = await this.driver.query<SessionRow>(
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
       SELECT e.session_id, e.parent_session_id, e.meta->>'node_id' AS node_id,
              e.kind, e.ts,
              (e.kind = 'session_end') AS closed,
              (
                SELECT p.meta->>'project_id'
                FROM canonical_events p
                WHERE p.session_id = e.session_id
                  AND p.meta->>'project_id' IS NOT NULL
                ORDER BY p.seq DESC
                LIMIT 1
              ) AS project_id,
              (
                SELECT m.payload->>'cwd'
                FROM canonical_events m
                WHERE m.session_id = e.session_id AND m.kind = 'session_meta'
                ORDER BY m.seq DESC
                LIMIT 1
              ) AS cwd,
              COALESCE(
                (
                  SELECT m.payload->>'title'
                  FROM canonical_events m
                  WHERE m.session_id = e.session_id AND m.kind = 'session_meta'
                  ORDER BY m.seq DESC
                  LIMIT 1
                ),
                (
                  SELECT q.payload->>'text'
                  FROM canonical_events q
                  WHERE q.session_id = e.session_id
                    AND q.actor = 'user'
                    AND q.kind IN ('prompt', 'entry')
                  ORDER BY q.seq ASC
                  LIMIT 1
                )
              ) AS title,
              CASE
                WHEN e.kind = 'session_end' THEN FALSE
                WHEN needs.seq IS NOT NULL
                 AND (human.seq IS NULL OR needs.seq > human.seq)
                THEN TRUE ELSE FALSE
              END AS needs_human
       FROM canonical_events e
       JOIN latest l ON l.seq = e.seq
       LEFT JOIN human ON human.session_id = e.session_id
       LEFT JOIN needs ON needs.session_id = e.session_id
       ORDER BY e.seq DESC`,
    );

    const summaries: SessionSummary[] = result.rows.map((row) => {
      const closed = row.closed === true;
      const needsHuman = !closed && row.needs_human === true;
      const status: SessionStatus = closed
        ? "closed"
        : needsHuman
          ? "needs_human"
          : "idle";
      return {
        session_id: row.session_id,
        parent_session_id: row.parent_session_id,
        project_id: row.project_id,
        node_id: row.node_id,
        status,
        needs_human: needsHuman,
        updated_at: row.ts,
        cwd: row.cwd,
        title: row.title,
      };
    });

    const filtered = summaries.filter((summary) => {
      if (
        query.project_id !== undefined &&
        summary.project_id !== query.project_id
      ) {
        return false;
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
    const result = await this.driver.query<SessionOwnerRow>(
      `SELECT session_id, node_id, host_os, generation, active,
              updated_at, released_at
       FROM session_owners WHERE session_id = $1`,
      [sessionId],
    );
    const row = result.rows[0];
    return row === undefined ? null : toSessionOwner(row);
  }

  async bindSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    updatedAt: string,
  ): Promise<SessionOwnerRecord> {
    return this.driver.withTransaction(async (driver) => {
      const current = await driver.query<SessionOwnerRow>(
        `SELECT session_id, node_id, host_os, generation, active,
                updated_at, released_at
         FROM session_owners WHERE session_id = $1 FOR UPDATE`,
        [sessionId],
      );
      const row = current.rows[0];
      if (row !== undefined) {
        const owner = toSessionOwner(row);
        if (owner.node_id !== nodeId || owner.generation !== 1 || !owner.active) {
          throw new SessionGenerationConflictError(
            sessionId,
            1,
            owner.generation,
          );
        }
        return owner;
      }

      await driver.query(
        `INSERT INTO session_owners (
           session_id, node_id, host_os, generation, active, updated_at, released_at
         ) VALUES ($1, $2, $3, 1, TRUE, $4, NULL)`,
        [sessionId, nodeId, hostOs, updatedAt],
      );
      return {
        session_id: sessionId,
        node_id: nodeId,
        host_os: hostOs,
        generation: 1,
        active: true,
        updated_at: updatedAt,
        released_at: null,
      };
    });
  }

  async claimSessionOwner(
    sessionId: string,
    nodeId: string,
    hostOs: HostOs,
    expectedGeneration: number,
    updatedAt: string,
  ): Promise<SessionOwnerRecord> {
    return this.driver.withTransaction(async (driver) => {
      const current = await driver.query<SessionOwnerRow>(
        `SELECT session_id, node_id, host_os, generation, active,
                updated_at, released_at
         FROM session_owners WHERE session_id = $1 FOR UPDATE`,
        [sessionId],
      );
      const row = current.rows[0];
      if (row === undefined) {
        if (expectedGeneration !== 0) {
          throw new SessionGenerationConflictError(
            sessionId,
            expectedGeneration,
            0,
          );
        }
        await driver.query(
          `INSERT INTO session_owners (
             session_id, node_id, host_os, generation, active, updated_at, released_at
           ) VALUES ($1, $2, $3, 1, TRUE, $4, NULL)`,
          [sessionId, nodeId, hostOs, updatedAt],
        );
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

      const owner = toSessionOwner(row);
      if (owner.generation !== expectedGeneration) {
        throw new SessionGenerationConflictError(
          sessionId,
          expectedGeneration,
          owner.generation,
        );
      }
      const generation = owner.generation + 1;
      await driver.query(
        `UPDATE session_owners
         SET node_id = $1, host_os = $2, generation = $3, active = TRUE,
             updated_at = $4, released_at = NULL
         WHERE session_id = $5`,
        [nodeId, hostOs, generation, updatedAt, sessionId],
      );
      return {
        session_id: sessionId,
        node_id: nodeId,
        host_os: hostOs,
        generation,
        active: true,
        updated_at: updatedAt,
        released_at: null,
      };
    });
  }

  async releaseSessionOwner(sessionId: string, nodeId: string): Promise<void> {
    const now = nowRfc3339();
    await this.driver.query(
      `UPDATE session_owners
       SET active = FALSE, released_at = $1, updated_at = $1
       WHERE session_id = $2 AND node_id = $3`,
      [now, sessionId, nodeId],
    );
  }

  async createProject(input: CreateProjectRecord): Promise<Project> {
    const name = input.name.trim();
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

    await this.driver.withTransaction(async (driver) => {
      await driver.query(
        `INSERT INTO projects (project_id, name, created_at) VALUES ($1, $2, $3)`,
        [project.project_id, project.name, project.created_at],
      );
      for (const alias of aliases) {
        try {
          await driver.query(
            `INSERT INTO project_aliases (alias, project_id) VALUES ($1, $2)`,
            [alias, project.project_id],
          );
        } catch (error) {
          if (isPostgresError(error, "23505")) {
            const existing = await driver.query<{ project_id: string }>(
              `SELECT project_id FROM project_aliases WHERE alias = $1`,
              [alias],
            );
            throw new ProjectAliasConflictError(
              alias,
              existing.rows[0]?.project_id ?? "unknown",
            );
          }
          throw error;
        }
      }
    });

    return project;
  }

  async getProject(projectId: string): Promise<Project | null> {
    return this.readProject(this.driver, projectId);
  }

  async findProjectByAlias(alias: string): Promise<Project | null> {
    const normalized = normalizeGitRemoteUrl(alias);
    const result = await this.driver.query<ProjectRow>(
      `SELECT p.project_id, p.name, p.created_at
       FROM project_aliases a
       JOIN projects p ON p.project_id = a.project_id
       WHERE a.alias = $1`,
      [normalized],
    );
    const row = result.rows[0];
    return row === undefined ? null : this.toProjectWithAliases(row);
  }

  async addProjectAlias(projectId: string, alias: string): Promise<Project> {
    const normalized = normalizeGitRemoteUrl(alias);
    return this.driver.withTransaction(async (driver) => {
      const existingProject = await this.readProject(driver, projectId);
      if (existingProject === null) {
        throw new ProjectNotFoundError(projectId);
      }

      const existingAlias = await driver.query<{ project_id: string }>(
        `SELECT project_id FROM project_aliases WHERE alias = $1`,
        [normalized],
      );
      const owner = existingAlias.rows[0]?.project_id;
      if (owner !== undefined) {
        if (owner !== projectId) {
          throw new ProjectAliasConflictError(normalized, owner);
        }
        return existingProject;
      }

      await driver.query(
        `INSERT INTO project_aliases (alias, project_id) VALUES ($1, $2)`,
        [normalized, projectId],
      );

      const project = await this.readProject(driver, projectId);
      if (project === null) {
        throw new ProjectNotFoundError(projectId);
      }
      return project;
    });
  }

  async listProjects(): Promise<Project[]> {
    const result = await this.driver.query<ProjectRow>(
      `SELECT project_id, name, created_at
       FROM projects
       ORDER BY created_at ASC, project_id ASC`,
    );
    return Promise.all(
      result.rows.map((row) => this.toProjectWithAliases(row)),
    );
  }

  async getCursor(name: string): Promise<RunnerCursor | null> {
    validateCursorName(name);
    const result = await this.driver.query<CursorRow>(
      `SELECT c.name, c.last_processed_event_id, c.updated_at, e.seq
       FROM cursors c
       JOIN canonical_events e ON e.event_id = c.last_processed_event_id
       WHERE c.name = $1`,
      [name],
    );
    const row = result.rows[0];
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

    try {
      return await this.driver.withTransaction(async (driver) => {
        const current = await driver.query<CursorRow>(
          `SELECT c.name, c.last_processed_event_id, c.updated_at, e.seq
           FROM cursors c
           JOIN canonical_events e ON e.event_id = c.last_processed_event_id
           WHERE c.name = $1
           FOR UPDATE OF c`,
          [name],
        );
        const currentCursor =
          current.rows[0] === undefined ? null : toCursor(current.rows[0]);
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

        const event = await driver.query<{ seq: string }>(
          `SELECT seq FROM canonical_events WHERE event_id = $1`,
          [lastProcessedEventId],
        );
        const eventRow = event.rows[0];
        if (eventRow === undefined) {
          throw new CursorEventNotFoundError(lastProcessedEventId);
        }
        const seq = Number(eventRow.seq);
        if (!Number.isSafeInteger(seq) || seq < 0) {
          throw new Error("Postgres column seq is not a safe integer");
        }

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
          return currentCursor;
        }

        const updatedAt = nowRfc3339();
        if (currentCursor === null) {
          await driver.query(
            `INSERT INTO cursors (name, last_processed_event_id, updated_at)
             VALUES ($1, $2, $3)`,
            [name, lastProcessedEventId, updatedAt],
          );
        } else {
          await driver.query(
            `UPDATE cursors
             SET last_processed_event_id = $1, updated_at = $2
             WHERE name = $3`,
            [lastProcessedEventId, updatedAt, name],
          );
        }
        return {
          name,
          last_processed_event_id: lastProcessedEventId,
          seq,
          updated_at: updatedAt,
        };
      });
    } catch (error) {
      if (isPostgresError(error, "23505")) {
        throw new CursorConflictError(name, expectedEventId, null);
      }
      if (isCursorRegression(error)) {
        throw new CursorRegressionError(
          name,
          expectedEventId ?? "",
          lastProcessedEventId,
        );
      }
      throw error;
    }
  }

  private async readProject(
    driver: PostgresDriver,
    projectId: string,
  ): Promise<Project | null> {
    const result = await driver.query<ProjectRow>(
      `SELECT project_id, name, created_at FROM projects WHERE project_id = $1`,
      [projectId],
    );
    const row = result.rows[0];
    return row === undefined ? null : this.toProjectWithAliases(row, driver);
  }

  private async toProjectWithAliases(
    row: ProjectRow,
    driver: PostgresDriver = this.driver,
  ): Promise<Project> {
    const aliases = await driver.query<{ alias: string }>(
      `SELECT alias FROM project_aliases
       WHERE project_id = $1 ORDER BY alias ASC`,
      [row.project_id],
    );
    return {
      project_id: row.project_id,
      name: row.name,
      aliases: aliases.rows.map((aliasRow) => aliasRow.alias),
      created_at: row.created_at,
    };
  }

  private toEvent(row: EventRow): CanonicalEvent {
    const meta =
      typeof row.meta === "string"
        ? (JSON.parse(row.meta) as EventMeta)
        : (row.meta as EventMeta);
    const payload =
      typeof row.payload === "string"
        ? (JSON.parse(row.payload) as unknown)
        : row.payload;
    const seq =
      typeof row.seq === "bigint"
        ? Number(row.seq)
        : typeof row.seq === "string"
          ? Number(row.seq)
          : row.seq;
    if (!Number.isSafeInteger(seq) || seq < 0) {
      throw new Error(`Postgres column seq is not a non-negative integer`);
    }

    return parseCanonicalEvent({
      event_id: row.event_id,
      session_id: row.session_id,
      parent_session_id: row.parent_session_id,
      ts: row.ts,
      actor: row.actor,
      kind: row.kind,
      payload,
      meta,
      seq,
    });
  }
}

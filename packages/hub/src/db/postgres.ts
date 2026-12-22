import type {
  CanonicalEvent,
  EventMeta,
  EventReadQuery,
  EventSearchQuery,
  MemoryRunPayload,
  MemoryRunRecord,
  Project,
  RunnerCursor,
  SessionSummary,
} from "@pi-nest/shared";
import {
  ValidationError,
  newUuidv7,
  normalizeGitRemoteUrl,
  nowRfc3339,
  parseCanonicalEvent,
  parseMemoryRunPayload,
  parseMemoryRunRecord,
} from "@pi-nest/shared";
import {
  CursorConflictError,
  CursorEventNotFoundError,
  CursorRegressionError,
  DuplicateEventError,
  InvalidCursorError,
  ProjectAliasConflictError,
  ProjectNotFoundError,
  SessionNotFoundError,
} from "../errors.js";
import {
  DEFAULT_READ_LIMIT,
  DEFAULT_SEARCH_LIMIT,
  MAX_READ_LIMIT,
  MAX_SEARCH_LIMIT,
  checkReadQuery,
  checkSearchQuery,
  escapeLike,
  readLimit,
} from "./query.js";
import type {
  CreateProjectRecord,
  HubDatabase,
  NewSessionRecord,
  SessionRecord,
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
  `CREATE TABLE IF NOT EXISTS sessions (
     session_id TEXT PRIMARY KEY,
     node_id TEXT NOT NULL,
     project_id TEXT,
     cwd TEXT,
     title TEXT,
     created_at TEXT NOT NULL
   )`,
  `CREATE TABLE IF NOT EXISTS memory_runs (
     seq BIGSERIAL PRIMARY KEY,
     run_id TEXT NOT NULL UNIQUE,
     payload JSONB NOT NULL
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
  node_id: string;
  project_id: string | null;
  cwd: string | null;
  title: string | null;
  created_at: string;
  updated_at: string;
}

interface SessionRecordRow {
  session_id: string;
  node_id: string;
  project_id: string | null;
  cwd: string | null;
  title: string | null;
  created_at: string;
}

interface MemoryRunRow {
  seq: number | string | bigint;
  payload: unknown;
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

function toSessionRecord(row: SessionRecordRow): SessionRecord {
  return {
    session_id: row.session_id,
    node_id: row.node_id,
    project_id: row.project_id,
    cwd: row.cwd,
    title: row.title,
    created_at: row.created_at,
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
 * is driver-agnostic; `initialize()` must be awaited before use. What a query
 * means is decided in `query.ts`; this class owns the dialect and the row
 * shapes only.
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
    const legacy = await this.driver.query(
      `SELECT 1 FROM information_schema.tables
       WHERE table_schema = current_schema() AND table_name = 'session_owners'`,
    );
    if (legacy.rows.length > 0) {
      await this.migrateFromV1();
    }
    this.initialized = true;
  }

  private async migrateFromV1(): Promise<void> {
    await this.driver.withTransaction(async (tx) => {
      const oldEvents = await tx.query<{
        seq: number | string | bigint;
        session_id: string;
        ts: string;
        actor: string;
        kind: string;
        payload: unknown;
        meta: unknown;
      }>(
        `SELECT seq, session_id, ts, actor, kind, payload, meta
         FROM canonical_events ORDER BY seq ASC`,
      );
      const oldOwners = await tx.query<{
        session_id: string;
        node_id: string;
        updated_at: string;
      }>(`SELECT session_id, node_id, updated_at FROM session_owners`);
      const owners = new Map(
        oldOwners.rows.map((row) => [row.session_id, row]),
      );
      const kept = new Map<
        string,
        Array<{
          ts: string;
          node_id: string;
          project_id: string | null;
          kind: string;
          payload: Record<string, unknown>;
        }>
      >();

      for (const row of oldEvents.rows) {
        if (row.actor === "observer") continue;
        const payload =
          typeof row.payload === "string"
            ? (JSON.parse(row.payload) as Record<string, unknown>)
            : (row.payload as Record<string, unknown>);
        const meta =
          typeof row.meta === "string"
            ? (JSON.parse(row.meta) as Record<string, unknown>)
            : (row.meta as Record<string, unknown>);
        if (row.kind === "memory_run") {
          const { memory_ops: _dropped, ...run } = payload;
          if (typeof run["turn"] === "object" && run["turn"] !== null) {
            const { harness: _harness, ...turn } = run["turn"] as Record<
              string,
              unknown
            >;
            run["turn"] = turn;
          }
          if (typeof run["run_id"] !== "string" || run["run_id"].length === 0) {
            throw new Error("Legacy memory run has no run id");
          }
          await tx.query(
            `INSERT INTO memory_runs (run_id, payload)
             VALUES ($1, $2::jsonb) ON CONFLICT (run_id) DO NOTHING`,
            [run["run_id"], JSON.stringify(run)],
          );
          continue;
        }
        if (row.kind === "observer_note" || row.kind === "session_workspace") {
          continue;
        }
        if (row.session_id === "memory/runner") continue;
        const entries = kept.get(row.session_id) ?? [];
        entries.push({
          ts: row.ts,
          node_id: String(meta["node_id"]),
          project_id:
            typeof meta["project_id"] === "string"
              ? (meta["project_id"] as string)
              : null,
          kind: row.kind,
          payload,
        });
        kept.set(row.session_id, entries);
      }

      const sessionIds = new Set<string>([...kept.keys(), ...owners.keys()]);
      sessionIds.delete("memory/runner");
      for (const sessionId of sessionIds) {
        const events = kept.get(sessionId) ?? [];
        const owner = owners.get(sessionId);
        const nodeId =
          owner?.node_id ?? events[0]?.node_id ?? null;
        if (nodeId === null) continue;
        const latestMeta = [...events]
          .reverse()
          .find((event) => event.kind === "session_meta");
        const projectId =
          [...events].reverse().find((event) => event.project_id !== null)
            ?.project_id ?? null;
        const titleValue = latestMeta?.payload["title"];
        await tx.query(
          `INSERT INTO sessions (
             session_id, node_id, project_id, cwd, title, created_at
           ) VALUES ($1, $2, $3, $4, $5, $6)
           ON CONFLICT (session_id) DO NOTHING`,
          [
            sessionId,
            nodeId,
            projectId,
            typeof latestMeta?.payload["cwd"] === "string"
              ? latestMeta.payload["cwd"]
              : null,
            typeof titleValue === "string" && titleValue.trim().length > 0
              ? titleValue
              : null,
            events[0]?.ts ?? owner?.updated_at ?? nowRfc3339(),
          ],
        );
      }

      await tx.query(
        `DELETE FROM cursors WHERE last_processed_event_id IN (
           SELECT event_id FROM canonical_events
           WHERE kind IN ('memory_run', 'observer_note', 'session_workspace')
              OR actor = 'observer'
         )`,
      );
      await tx.query(
        `ALTER TABLE canonical_events DISABLE TRIGGER canonical_events_immutable`,
      );
      await tx.query(
        `UPDATE canonical_events SET meta = meta - 'generation'`,
      );
      await tx.query(
        `UPDATE canonical_events
         SET payload = payload - 'title' - 'harness' - 'generation'
         WHERE kind = 'session_meta'`,
      );
      await tx.query(
        `UPDATE canonical_events
         SET payload = payload - 'source' - 'evidence'
         WHERE kind = 'user_message'`,
      );
      await tx.query(
        `DELETE FROM canonical_events
         WHERE kind IN ('memory_run', 'observer_note', 'session_workspace')
            OR actor = 'observer'`,
      );
      await tx.query(
        `ALTER TABLE canonical_events ENABLE TRIGGER canonical_events_immutable`,
      );
      await tx.query("DROP TABLE session_owners");
    });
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
    const checked = checkReadQuery(query);
    const conditions: string[] = [];
    const parameters: unknown[] = [];

    if (checked.sessionId !== null) {
      parameters.push(checked.sessionId);
      conditions.push(`session_id = $${parameters.length}`);
    }
    if (checked.projectId !== null) {
      const firstParameter = parameters.length + 1;
      conditions.push(projectMembershipSql(`$${firstParameter}`));
      parameters.push(checked.projectId, checked.projectId);
    }
    if (checked.kinds !== null) {
      parameters.push(checked.kinds);
      conditions.push(`kind = ANY($${parameters.length}::text[])`);
    }
    if (checked.actors !== null) {
      parameters.push(checked.actors);
      conditions.push(`actor = ANY($${parameters.length}::text[])`);
    }
    if (checked.afterSeq !== null) {
      parameters.push(checked.afterSeq);
      conditions.push(`seq > $${parameters.length}`);
    }
    if (checked.beforeSeq !== null) {
      parameters.push(checked.beforeSeq);
      conditions.push(`seq < $${parameters.length}`);
    }

    if (query.after_event_id !== undefined) {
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
          checked.sessionId!,
          query.after_event_id,
          "cursor event does not exist",
        );
      }
      if (cursorRow.session_id !== checked.sessionId) {
        throw new InvalidCursorError(
          checked.sessionId!,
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
    const backwards = checked.beforeSeq !== null;

    const result = await this.driver.query<EventRow>(
      `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind, payload, meta
       FROM canonical_events
       ${where}
       ORDER BY seq ${backwards ? "DESC" : "ASC"}
       LIMIT $${parameters.length}`,
      parameters,
    );
    const events = result.rows.map((row) => this.toEvent(row));
    return backwards ? events.reverse() : events;
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    const checked = checkSearchQuery(query);

    const conditions: string[] = [
      `payload::text ILIKE $1 ESCAPE '\\'`,
    ];
    const parameters: unknown[] = [`%${escapeLike(checked.query)}%`];

    if (checked.sessionId !== null) {
      parameters.push(checked.sessionId);
      conditions.push(`session_id = $${parameters.length}`);
    }
    if (checked.projectId !== null) {
      const firstParameter = parameters.length + 1;
      conditions.push(projectMembershipSql(`$${firstParameter}`));
      parameters.push(checked.projectId, checked.projectId);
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

  async listSessions(): Promise<SessionSummary[]> {
    const result = await this.driver.query<SessionRow>(
      `SELECT s.session_id, s.project_id, s.node_id, s.cwd,
              COALESCE(
                s.title,
                (
                  SELECT q.payload->>'text'
                  FROM canonical_events q
                  WHERE q.session_id = s.session_id
                    AND q.actor = 'user'
                    AND q.kind = 'user_message'
                  ORDER BY q.seq ASC
                  LIMIT 1
                )
              ) AS title,
              s.created_at,
              COALESCE(
                (
                  SELECT e.ts FROM canonical_events e
                  WHERE e.session_id = s.session_id
                  ORDER BY e.seq DESC
                  LIMIT 1
                ),
                s.created_at
              ) AS updated_at
       FROM sessions s
       ORDER BY updated_at DESC, s.session_id DESC`,
    );

    return result.rows.map((row) => ({
      session_id: row.session_id,
      parent_session_id: null,
      project_id: row.project_id,
      node_id: row.node_id,
      status: "idle",
      updated_at: row.updated_at,
      cwd: row.cwd,
      title: row.title,
    }));
  }

  async getSession(sessionId: string): Promise<SessionRecord | null> {
    const result = await this.driver.query<SessionRecordRow>(
      `SELECT session_id, node_id, project_id, cwd, title, created_at
       FROM sessions WHERE session_id = $1`,
      [sessionId],
    );
    const row = result.rows[0];
    return row === undefined ? null : toSessionRecord(row);
  }

  async ensureSession(input: NewSessionRecord): Promise<SessionRecord> {
    await this.driver.query(
      `INSERT INTO sessions (
         session_id, node_id, project_id, cwd, title, created_at
       ) VALUES ($1, $2, $3, $4, NULL, $5)
       ON CONFLICT (session_id) DO NOTHING`,
      [
        input.session_id,
        input.node_id,
        input.project_id,
        input.cwd,
        input.created_at,
      ],
    );
    const session = await this.getSession(input.session_id);
    if (session === null) {
      throw new Error(`Session ${input.session_id} was not created`);
    }
    return session;
  }

  async setSessionTitle(
    sessionId: string,
    title: string,
  ): Promise<SessionRecord> {
    const result = await this.driver.query<SessionRecordRow>(
      `UPDATE sessions SET title = $1 WHERE session_id = $2
       RETURNING session_id, node_id, project_id, cwd, title, created_at`,
      [title, sessionId],
    );
    const row = result.rows[0];
    if (row === undefined) {
      throw new SessionNotFoundError(sessionId);
    }
    return toSessionRecord(row);
  }

  async appendMemoryRun(payload: MemoryRunPayload): Promise<MemoryRunRecord> {
    const parsed = parseMemoryRunPayload(payload);
    const result = await this.driver.query<MemoryRunRow>(
      `INSERT INTO memory_runs (run_id, payload)
       VALUES ($1, $2::jsonb)
       RETURNING seq, payload`,
      [parsed.run_id, JSON.stringify(parsed)],
    );
    return this.toMemoryRun(result.rows[0]!);
  }

  async getMemoryRun(runId: string): Promise<MemoryRunRecord | null> {
    const result = await this.driver.query<MemoryRunRow>(
      `SELECT seq, payload FROM memory_runs WHERE run_id = $1`,
      [runId],
    );
    const row = result.rows[0];
    return row === undefined ? null : this.toMemoryRun(row);
  }

  async listMemoryRuns(limit: number): Promise<MemoryRunRecord[]> {
    const result = await this.driver.query<MemoryRunRow>(
      `SELECT seq, payload FROM memory_runs
       ORDER BY seq DESC LIMIT $1`,
      [limit],
    );
    return result.rows.map((row) => this.toMemoryRun(row));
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

  async setProjectName(projectId: string, name: string): Promise<Project> {
    await this.driver.query(
      `UPDATE projects SET name = $1 WHERE project_id = $2`,
      [name, projectId],
    );
    const project = await this.getProject(projectId);
    if (project === null) {
      throw new ProjectNotFoundError(projectId);
    }
    return project;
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

  private toMemoryRun(row: MemoryRunRow): MemoryRunRecord {
    const seq =
      typeof row.seq === "bigint"
        ? Number(row.seq)
        : typeof row.seq === "string"
          ? Number(row.seq)
          : row.seq;
    const payload =
      typeof row.payload === "string"
        ? (JSON.parse(row.payload) as Record<string, unknown>)
        : (row.payload as Record<string, unknown>);
    return parseMemoryRunRecord({ ...payload, seq });
  }
}

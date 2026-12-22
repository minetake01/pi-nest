import { mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { DatabaseSync, type SQLInputValue } from "node:sqlite";
import {
  type CanonicalEvent,
  type EventReadQuery,
  type EventSearchQuery,
  type MemoryRunPayload,
  type MemoryRunRecord,
  type Project,
  type RunnerCursor,
  type SessionSummary,
  ValidationError,
  isRecord,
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

CREATE TABLE IF NOT EXISTS sessions (
  session_id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL,
  project_id TEXT,
  cwd TEXT,
  title TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS memory_runs (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL UNIQUE,
  payload_json TEXT NOT NULL
);
`;

const SCHEMA_VERSION = 2;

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

/**
 * SQLite-backed canonical store. The Hub process is the only writer, so the
 * synchronous DatabaseSync API is sufficient; the public interface stays async
 * so a Postgres adapter is a drop-in replacement. What a query means is decided
 * in `query.ts`; this class owns the dialect and the row shapes only.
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
    const hasEvents =
      this.db
        .prepare(
          "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'canonical_events'",
        )
        .get() !== undefined;
    const versionRow = this.db.prepare("PRAGMA user_version").get();
    const version = Number(versionRow?.["user_version"] ?? 0);
    if (hasEvents && version < SCHEMA_VERSION) {
      this.migrateFromV1();
    } else {
      this.db.exec(SCHEMA);
      this.db.exec(`PRAGMA user_version = ${SCHEMA_VERSION}`);
    }
    this.initialized = true;
  }

  /**
   * One-way conversion of the node-transfer model into node-owned sessions,
   * and of the pseudo-session Memory Runs into their own record table.
   */
  private migrateFromV1(): void {
    this.db.exec("PRAGMA foreign_keys = OFF");
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const oldEvents = this.db
        .prepare("SELECT * FROM canonical_events ORDER BY seq ASC")
        .all() as Array<Record<string, unknown>>;
      const oldOwners = this.db
        .prepare("SELECT * FROM session_owners")
        .all() as Array<Record<string, unknown>>;
      const oldCursors = this.db
        .prepare("SELECT name, last_processed_event_id, updated_at FROM cursors")
        .all() as Array<Record<string, unknown>>;

      this.db.exec(`
        CREATE TABLE canonical_events_v2 (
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
          project_id TEXT,
          git_head TEXT
        );
        CREATE TABLE sessions (
          session_id TEXT PRIMARY KEY,
          node_id TEXT NOT NULL,
          project_id TEXT,
          cwd TEXT,
          title TEXT,
          created_at TEXT NOT NULL
        );
        CREATE TABLE memory_runs (
          seq INTEGER PRIMARY KEY AUTOINCREMENT,
          run_id TEXT NOT NULL UNIQUE,
          payload_json TEXT NOT NULL
        );
      `);

      const insertEvent = this.db.prepare(
        `INSERT INTO canonical_events_v2 (
           seq, event_id, session_id, parent_session_id, ts, actor, kind,
           payload_json, node_id, host_os, project_id, git_head
         ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      );
      const insertRun = this.db.prepare(
        "INSERT INTO memory_runs (run_id, payload_json) VALUES (?, ?)",
      );
      const keptEventIds = new Set<string>();
      const keptBySession = new Map<
        string,
        Array<{
          ts: string;
          node_id: string;
          project_id: string | null;
          payload: Record<string, unknown>;
          kind: string;
          title: string | null;
        }>
      >();

      for (const row of oldEvents) {
        const kind = asString(row["kind"], "kind");
        const actor = asString(row["actor"], "actor");
        const sessionId = asString(row["session_id"], "session_id");
        const ts = asString(row["ts"], "ts");
        const nodeId = asString(row["node_id"], "node_id");
        const projectId = asNullableString(row["project_id"], "project_id");
        const payload = JSON.parse(
          asString(row["payload_json"], "payload_json"),
        ) as Record<string, unknown>;
        const legacyTitle =
          typeof payload["title"] === "string" &&
          payload["title"].trim().length > 0
            ? payload["title"]
            : null;

        if (actor === "observer") continue;
        if (kind === "memory_run") {
          const { memory_ops: _dropped, ...run } = payload;
          if (isRecord(run["turn"])) {
            const { harness: _harness, ...turn } = run["turn"] as Record<
              string,
              unknown
            >;
            run["turn"] = turn;
          }
          insertRun.run(
            asString(run["run_id"], "run_id"),
            JSON.stringify(run),
          );
          continue;
        }
        if (kind === "observer_note" || kind === "session_workspace") {
          continue;
        }
        if (kind === "session_meta") {
          delete payload["title"];
          delete payload["harness"];
          delete payload["generation"];
        }
        if (kind === "user_message") {
          delete payload["source"];
          delete payload["evidence"];
        }

        insertEvent.run(
          asNumber(row["seq"], "seq"),
          asString(row["event_id"], "event_id"),
          sessionId,
          asNullableString(row["parent_session_id"], "parent_session_id"),
          ts,
          actor,
          kind,
          JSON.stringify(payload),
          nodeId,
          asString(row["host_os"], "host_os"),
          projectId,
          asNullableString(row["git_head"], "git_head"),
        );
        keptEventIds.add(asString(row["event_id"], "event_id"));
        if (sessionId !== "memory/runner") {
          const entries = keptBySession.get(sessionId) ?? [];
          entries.push({
            ts,
            node_id: nodeId,
            project_id: projectId,
            payload,
            kind,
            title: kind === "session_meta" ? legacyTitle : null,
          });
          keptBySession.set(sessionId, entries);
        }
      }

      const owners = new Map(
        oldOwners.map((row) => [
          asString(row["session_id"], "session_id"),
          row,
        ]),
      );
      const insertSession = this.db.prepare(
        `INSERT INTO sessions (
           session_id, node_id, project_id, cwd, title, created_at
         ) VALUES (?, ?, ?, ?, ?, ?)`,
      );
      const sessionIds = new Set<string>([
        ...keptBySession.keys(),
        ...owners.keys(),
      ]);
      sessionIds.delete("memory/runner");
      for (const sessionId of sessionIds) {
        const events = keptBySession.get(sessionId) ?? [];
        const owner = owners.get(sessionId);
        const nodeId =
          owner === undefined
            ? events[0]?.node_id
            : asString(owner["node_id"], "node_id");
        if (nodeId === undefined) continue;
        const latestMeta = [...events]
          .reverse()
          .find((event) => event.kind === "session_meta");
        const projectId =
          [...events].reverse().find((event) => event.project_id !== null)
            ?.project_id ?? null;
        const titleValue = latestMeta?.title;
        insertSession.run(
          sessionId,
          nodeId,
          projectId,
          typeof latestMeta?.payload["cwd"] === "string"
            ? latestMeta.payload["cwd"]
            : null,
          typeof titleValue === "string" && titleValue.trim().length > 0
            ? titleValue
            : null,
          events[0]?.ts ??
            (owner === undefined
              ? nowRfc3339()
              : asString(owner["updated_at"], "updated_at")),
        );
      }

      this.db.exec(`
        DROP TABLE cursors;
        DROP TABLE canonical_events;
        ALTER TABLE canonical_events_v2 RENAME TO canonical_events;
        DROP TABLE session_owners;
      `);
      this.db.exec(SCHEMA);
      const insertCursor = this.db.prepare(
        `INSERT INTO cursors (name, last_processed_event_id, updated_at)
         VALUES (?, ?, ?)`,
      );
      for (const row of oldCursors) {
        const eventId = asString(
          row["last_processed_event_id"],
          "last_processed_event_id",
        );
        if (!keptEventIds.has(eventId)) continue;
        insertCursor.run(
          asString(row["name"], "name"),
          eventId,
          asString(row["updated_at"], "updated_at"),
        );
      }
      this.db.exec(`PRAGMA user_version = ${SCHEMA_VERSION}`);
      this.db.exec("COMMIT");
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    } finally {
      this.db.exec("PRAGMA foreign_keys = ON");
    }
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
             payload_json, node_id, host_os, project_id, git_head
           ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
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
                payload_json, node_id, host_os, project_id, git_head
         FROM canonical_events WHERE event_id = ?`,
      )
      .get(eventId);
    return row === undefined ? null : this.toEvent(row);
  }

  async readEvents(query: EventReadQuery): Promise<CanonicalEvent[]> {
    const checked = checkReadQuery(query);
    const conditions: string[] = [];
    const parameters: SQLInputValue[] = [];

    if (checked.sessionId !== null) {
      conditions.push("session_id = ?");
      parameters.push(checked.sessionId);
    }
    if (checked.projectId !== null) {
      conditions.push(
        projectMembershipSql().replaceAll(":project_id", "?"),
      );
      parameters.push(checked.projectId, checked.projectId);
    }
    if (checked.kinds !== null) {
      conditions.push(`kind IN (${checked.kinds.map(() => "?").join(", ")})`);
      parameters.push(...checked.kinds);
    }
    if (checked.actors !== null) {
      conditions.push(`actor IN (${checked.actors.map(() => "?").join(", ")})`);
      parameters.push(...checked.actors);
    }
    if (checked.afterSeq !== null) {
      conditions.push("seq > ?");
      parameters.push(checked.afterSeq);
    }
    if (checked.beforeSeq !== null) {
      conditions.push("seq < ?");
      parameters.push(checked.beforeSeq);
    }

    if (query.after_event_id !== undefined) {
      const cursor = this.db
        .prepare(
          `SELECT session_id, seq FROM canonical_events WHERE event_id = ?`,
        )
        .get(query.after_event_id);
      if (cursor === undefined) {
        throw new InvalidCursorError(
          checked.sessionId!,
          query.after_event_id,
          "cursor event does not exist",
        );
      }
      const cursorSession = asString(cursor["session_id"], "session_id");
      if (cursorSession !== checked.sessionId) {
        throw new InvalidCursorError(
          checked.sessionId!,
          query.after_event_id,
          "cursor event belongs to another session",
        );
      }
      conditions.push("seq > ?");
      parameters.push(asNumber(cursor["seq"], "seq"));
    }

    const limit = readLimit(query.limit, DEFAULT_READ_LIMIT, MAX_READ_LIMIT);
    const where = conditions.length === 0 ? "" : `WHERE ${conditions.join(" AND ")}`;
    const backwards = checked.beforeSeq !== null;
    const rows = this.db
      .prepare(
        `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind,
                payload_json, node_id, host_os, project_id, git_head
         FROM canonical_events
         ${where}
         ORDER BY seq ${backwards ? "DESC" : "ASC"}
         LIMIT ?`,
      )
      .all(...parameters, limit);

    const events = rows.map((row) => this.toEvent(row));
    return backwards ? events.reverse() : events;
  }

  async searchEvents(query: EventSearchQuery): Promise<CanonicalEvent[]> {
    const checked = checkSearchQuery(query);

    const conditions: string[] = ["payload_json LIKE ? ESCAPE '\\'"];
    const parameters: SQLInputValue[] = [`%${escapeLike(checked.query)}%`];

    if (checked.sessionId !== null) {
      conditions.push("session_id = ?");
      parameters.push(checked.sessionId);
    }
    if (checked.projectId !== null) {
      conditions.push(
        projectMembershipSql().replaceAll(":project_id", "?"),
      );
      parameters.push(checked.projectId, checked.projectId);
    }

    const limit = readLimit(
      query.limit,
      DEFAULT_SEARCH_LIMIT,
      MAX_SEARCH_LIMIT,
    );
    const rows = this.db
      .prepare(
        `SELECT seq, event_id, session_id, parent_session_id, ts, actor, kind,
                payload_json, node_id, host_os, project_id, git_head
         FROM canonical_events
         WHERE ${conditions.join(" AND ")}
         ORDER BY seq DESC
         LIMIT ?`,
      )
      .all(...parameters, limit);

    return rows.map((row) => this.toEvent(row));
  }

  async listSessions(): Promise<SessionSummary[]> {
    const rows = this.db
      .prepare(
        `SELECT s.session_id, s.project_id, s.node_id, s.cwd,
                COALESCE(
                  s.title,
                  (
                    SELECT json_extract(q.payload_json, '$.text')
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
      )
      .all();

    return rows.map((row): SessionSummary => ({
      session_id: asString(row["session_id"], "session_id"),
      parent_session_id: null,
      project_id: asNullableString(row["project_id"], "project_id"),
      node_id: asString(row["node_id"], "node_id"),
      status: "idle",
      updated_at: asString(row["updated_at"], "updated_at"),
      cwd: asNullableString(row["cwd"], "cwd"),
      title: asNullableString(row["title"], "title"),
    }));
  }

  async getSession(sessionId: string): Promise<SessionRecord | null> {
    const row = this.db
      .prepare(
        `SELECT session_id, node_id, project_id, cwd, title, created_at
         FROM sessions WHERE session_id = ?`,
      )
      .get(sessionId);
    return row === undefined ? null : toSessionRecord(row);
  }

  async ensureSession(input: NewSessionRecord): Promise<SessionRecord> {
    this.db
      .prepare(
        `INSERT OR IGNORE INTO sessions (
           session_id, node_id, project_id, cwd, title, created_at
         ) VALUES (?, ?, ?, ?, NULL, ?)`,
      )
      .run(
        input.session_id,
        input.node_id,
        input.project_id,
        input.cwd,
        input.created_at,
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
    const result = this.db
      .prepare("UPDATE sessions SET title = ? WHERE session_id = ?")
      .run(title, sessionId);
    if (result.changes === 0) {
      throw new SessionNotFoundError(sessionId);
    }
    const session = await this.getSession(sessionId);
    if (session === null) {
      throw new SessionNotFoundError(sessionId);
    }
    return session;
  }

  async appendMemoryRun(payload: MemoryRunPayload): Promise<MemoryRunRecord> {
    const parsed = parseMemoryRunPayload(payload);
    const result = this.db
      .prepare("INSERT INTO memory_runs (run_id, payload_json) VALUES (?, ?)")
      .run(parsed.run_id, JSON.stringify(parsed));
    return { seq: Number(result.lastInsertRowid), ...parsed };
  }

  async getMemoryRun(runId: string): Promise<MemoryRunRecord | null> {
    const row = this.db
      .prepare("SELECT seq, payload_json FROM memory_runs WHERE run_id = ?")
      .get(runId);
    return row === undefined ? null : this.toMemoryRun(row);
  }

  async listMemoryRuns(limit: number): Promise<MemoryRunRecord[]> {
    const rows = this.db
      .prepare(
        `SELECT seq, payload_json FROM memory_runs
         ORDER BY seq DESC LIMIT ?`,
      )
      .all(limit);
    return rows.map((row) => this.toMemoryRun(row));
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

  async setProjectName(projectId: string, name: string): Promise<Project> {
    this.db
      .prepare("UPDATE projects SET name = ? WHERE project_id = ?")
      .run(name, projectId);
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
      },
      seq: asNumber(row["seq"], "seq"),
    });
  }

  private toMemoryRun(row: Record<string, unknown>): MemoryRunRecord {
    let payload: unknown;
    try {
      payload = JSON.parse(asString(row["payload_json"], "payload_json"));
    } catch (error) {
      throw new Error(
        `Memory run ${String(row["run_id"])} has invalid payload JSON`,
        { cause: error },
      );
    }
    return parseMemoryRunRecord({
      ...(payload as Record<string, unknown>),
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

function toSessionRecord(row: Record<string, unknown>): SessionRecord {
  return {
    session_id: asString(row["session_id"], "session_id"),
    node_id: asString(row["node_id"], "node_id"),
    project_id: asNullableString(row["project_id"], "project_id"),
    cwd: asNullableString(row["cwd"], "cwd"),
    title: asNullableString(row["title"], "title"),
    created_at: asString(row["created_at"], "created_at"),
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

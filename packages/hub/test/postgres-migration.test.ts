import { describe, expect, it } from "vitest";
import { timestamp } from "./support/events.js";
import {
  PostgresHubDatabase,
  type PostgresDriver,
  type PostgresQueryResult,
} from "../src/db/postgres.js";

class LegacyMigrationDriver implements PostgresDriver {
  readonly queries: Array<{ sql: string; parameters: readonly unknown[] }> = [];
  private hasLegacyOwners = true;

  private readonly legacyEvents = [
    {
      seq: 1,
      session_id: "sess-legacy",
      ts: timestamp(0),
      actor: "system",
      kind: "session_meta",
      payload: {
        cwd: "/work",
        title: "Legacy title",
        harness: "pi",
        generation: 1,
      },
      meta: {
        node_id: "node-a",
        host_os: "linux",
        project_id: "p1",
        git_head: null,
        generation: 1,
      },
    },
    {
      seq: 2,
      session_id: "sess-legacy",
      ts: timestamp(1),
      actor: "observer",
      kind: "user_message",
      payload: { text: "old steered text", source: "observer_steer" },
      meta: {
        node_id: "node-a",
        host_os: "linux",
        project_id: "p1",
        git_head: null,
        generation: 1,
      },
    },
    {
      seq: 3,
      session_id: "memory/runner",
      ts: timestamp(2),
      actor: "system",
      kind: "memory_run",
      payload: {
        run_id: "memory-1-2",
        status: "completed",
        from_seq: 1,
        to_seq: 2,
        from_event_id: "ev-1",
        from_session_id: "sess-legacy",
        to_event_id: "ev-2",
        event_count: 2,
        session_count: 1,
        started_at: timestamp(1),
        finished_at: timestamp(2),
        memory_ops: [{ op: "retire", id: "old", reason: "stale" }],
        turn: { harness: "pi", model: "test-model", total_tokens: 4, tools: {} },
      },
      meta: {
        node_id: "memory-runner",
        host_os: "linux",
        project_id: null,
        git_head: null,
        generation: 1,
      },
    },
  ];

  async query<T = Record<string, unknown>>(
    sql: string,
    parameters?: readonly unknown[],
  ): Promise<PostgresQueryResult<T>> {
    this.queries.push({ sql, parameters: parameters ?? [] });
    if (sql.includes("information_schema.tables")) {
      return {
        rows: this.hasLegacyOwners ? ([{ exists: 1 }] as T[]) : [],
        rowCount: null,
      };
    }
    if (sql.includes("SELECT seq, session_id, ts, actor, kind, payload, meta")) {
      return { rows: this.legacyEvents as T[], rowCount: null };
    }
    if (sql.includes("SELECT session_id, node_id, updated_at FROM session_owners")) {
      return {
        rows: [
          {
            session_id: "sess-legacy",
            node_id: "node-a",
            updated_at: timestamp(0),
          },
        ] as T[],
        rowCount: null,
      };
    }
    if (sql.includes("DROP TABLE session_owners")) this.hasLegacyOwners = false;
    return { rows: [], rowCount: 0 };
  }

  async withTransaction<T>(
    operation: (driver: PostgresDriver) => Promise<T>,
  ): Promise<T> {
    return operation(this);
  }
}

describe("PostgreSQL one-way migration", () => {
  it("migrates sessions and runner history and removes every observer-origin event", async () => {
    const driver = new LegacyMigrationDriver();
    await new PostgresHubDatabase(driver).initialize();

    const sessionInsert = driver.queries.find((query) =>
      query.sql.includes("INSERT INTO sessions"),
    );
    expect(sessionInsert?.parameters).toEqual([
      "sess-legacy",
      "node-a",
      "p1",
      "/work",
      "Legacy title",
      timestamp(0),
    ]);
    const runInsert = driver.queries.find((query) =>
      query.sql.includes("INSERT INTO memory_runs (run_id, payload)"),
    );
    const run = JSON.parse(String(runInsert?.parameters[1])) as Record<
      string,
      unknown
    >;
    expect(run["run_id"]).toBe("memory-1-2");
    expect(run).not.toHaveProperty("memory_ops");
    expect(run["turn"]).toEqual({
      model: "test-model",
      total_tokens: 4,
      tools: {},
    });

    const cursorCleanup = driver.queries.find((query) =>
      query.sql.includes("DELETE FROM cursors"),
    );
    const eventCleanup = driver.queries.find((query) =>
      query.sql.includes("DELETE FROM canonical_events"),
    );
    expect(cursorCleanup?.sql).toContain("actor = 'observer'");
    expect(eventCleanup?.sql).toContain("actor = 'observer'");
    expect(eventCleanup?.sql).toContain("'observer_note'");
    expect(eventCleanup?.sql).toContain("'memory_run'");
    expect(
      driver.queries.some((query) =>
        query.sql.includes("UPDATE canonical_events SET meta = meta - 'generation'"),
      ),
    ).toBe(true);
    expect(
      driver.queries.some((query) =>
        query.sql.includes("SET payload = payload - 'source' - 'evidence'"),
      ),
    ).toBe(true);

    const runsBefore = driver.queries.filter((query) =>
      query.sql.includes("INSERT INTO memory_runs"),
    ).length;
    await new PostgresHubDatabase(driver).initialize();
    expect(
      driver.queries.filter((query) =>
        query.sql.includes("INSERT INTO memory_runs"),
      ),
    ).toHaveLength(runsBefore);
  });
});

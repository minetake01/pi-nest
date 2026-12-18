import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { timestamp, withTempDir } from "./support/events.js";

describe("SQLite one-way migration", () => {
  it("moves sessions to node ownership and Memory Runner history out of the event log", async () => {
    await withTempDir(async (directory) => {
      const path = join(directory, "legacy.sqlite");
      const legacy = new DatabaseSync(path);
      legacy.exec(`
        CREATE TABLE canonical_events (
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
        CREATE TABLE projects (
          project_id TEXT PRIMARY KEY,
          name TEXT NOT NULL,
          created_at TEXT NOT NULL
        );
        CREATE TABLE project_aliases (
          alias TEXT PRIMARY KEY,
          project_id TEXT NOT NULL
        );
        CREATE TABLE cursors (
          name TEXT PRIMARY KEY,
          last_processed_event_id TEXT NOT NULL,
          updated_at TEXT NOT NULL
        );
        CREATE TABLE session_owners (
          session_id TEXT PRIMARY KEY,
          node_id TEXT NOT NULL,
          host_os TEXT NOT NULL,
          generation INTEGER NOT NULL,
          active INTEGER NOT NULL DEFAULT 1,
          updated_at TEXT NOT NULL,
          released_at TEXT
        );
        INSERT INTO projects VALUES ('p1', 'Project', '2026-01-01T00:00:00.000Z');
      `);
      const insertEvent = legacy.prepare(
        `INSERT INTO canonical_events (
           event_id, session_id, parent_session_id, ts, actor, kind,
           payload_json, node_id, host_os, generation, project_id, git_head
         ) VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?, 1, ?, NULL)`,
      );
      insertEvent.run(
        "ev-1",
        "sess-1",
        timestamp(0),
        "system",
        "session_meta",
        JSON.stringify({
          cwd: "/work",
          title: "Legacy title",
          harness: "pi",
          generation: 1,
        }),
        "node-a",
        "linux",
        "p1",
      );
      insertEvent.run(
        "ev-2",
        "sess-1",
        timestamp(1),
        "user",
        "user_message",
        JSON.stringify({ text: "hello", source: "user" }),
        "node-a",
        "linux",
        "p1",
      );
      insertEvent.run(
        "ev-3",
        "sess-1",
        timestamp(2),
        "observer",
        "observer_note",
        JSON.stringify({
          mode: "active",
          delivered: "ui_only",
          content: "old observer note",
          unit_ids: [],
          evidence: [],
        }),
        "node-a",
        "linux",
        "p1",
      );
      insertEvent.run(
        "ev-4",
        "memory/runner",
        timestamp(3),
        "system",
        "memory_run",
        JSON.stringify({
          run_id: "memory-1-2",
          status: "completed",
          from_seq: 1,
          to_seq: 2,
          from_event_id: "ev-1",
          from_session_id: "sess-1",
          to_event_id: "ev-2",
          event_count: 1,
          session_count: 1,
          started_at: timestamp(2),
          finished_at: timestamp(3),
          memory_ops: [{ op: "retire", id: "old", reason: "stale" }],
          turn: {
            harness: "pi",
            model: "test-model",
            total_tokens: 10,
            tools: {},
          },
        }),
        "memory-runner",
        "linux",
        null,
      );
      insertEvent.run(
        "ev-5",
        "sess-1",
        timestamp(4),
        "agent",
        "assistant_message",
        JSON.stringify({ text: "done" }),
        "node-a",
        "linux",
        "p1",
      );
      insertEvent.run(
        "ev-6",
        "sess-1",
        timestamp(5),
        "observer",
        "user_message",
        JSON.stringify({ text: "old observer steer", source: "observer_steer" }),
        "node-a",
        "linux",
        "p1",
      );
      legacy
        .prepare(
          `INSERT INTO session_owners (
             session_id, node_id, host_os, generation, active, updated_at, released_at
           ) VALUES ('sess-1', 'node-a', 'linux', 1, 1, ?, NULL)`,
        )
        .run(timestamp(0));
      legacy
        .prepare(
          `INSERT INTO cursors VALUES ('memory/global', 'ev-2', ?)`,
        )
        .run(timestamp(1));
      legacy.close();

      const migrated = new SqliteHubDatabase(path);
      await migrated.initialize();
      const events = await migrated.readEvents({ session_id: "sess-1" });
      expect(events.map((event) => event.kind)).toEqual([
        "session_meta",
        "user_message",
        "assistant_message",
      ]);
      expect(events[0]?.payload).toEqual({ cwd: "/work" });
      expect(events[0]?.meta).toEqual({
        node_id: "node-a",
        host_os: "linux",
        project_id: "p1",
        git_head: null,
      });
      expect(await migrated.listSessions()).toEqual([
        expect.objectContaining({
          session_id: "sess-1",
          node_id: "node-a",
          project_id: "p1",
          cwd: "/work",
          title: "Legacy title",
        }),
      ]);
      const runs = await migrated.listMemoryRuns(10);
      expect(runs).toEqual([
        expect.objectContaining({
          run_id: "memory-1-2",
          turn: { model: "test-model", total_tokens: 10, tools: {} },
        }),
      ]);
      expect(runs[0]).not.toHaveProperty("memory_ops");
      expect((await migrated.getCursor("memory/global"))?.seq).toBe(2);

      const raw = new DatabaseSync(path);
      const eventColumns = raw
        .prepare("PRAGMA table_info(canonical_events)")
        .all()
        .map((column) => column["name"]);
      expect(eventColumns).not.toContain("generation");
      expect(
        raw
          .prepare(
            "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'session_owners'",
          )
          .get(),
      ).toBeUndefined();
      raw.close();
      await migrated.close();
    });
  });
});

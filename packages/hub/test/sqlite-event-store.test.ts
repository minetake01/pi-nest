import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import {
  DuplicateEventError,
  InvalidCursorError,
} from "../src/errors.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { makeEvent, timestamp, withTempDir } from "./support/events.js";

async function openDatabase(): Promise<SqliteHubDatabase> {
  const database = new SqliteHubDatabase(":memory:");
  await database.initialize();
  return database;
}

describe("SqliteHubDatabase event log", () => {
  it("returns events in append order and follows after_event_id", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0), text: "one" });
    const second = makeEvent({ ts: timestamp(1), text: "two" });
    const third = makeEvent({ ts: timestamp(2), text: "three" });

    await database.appendEvent(first);
    await database.appendEvent(second);
    await database.appendEvent(third);

    const all = await database.readEvents({ session_id: "session-1" });
    expect(all.map((event) => event.event_id)).toEqual([
      first.event_id,
      second.event_id,
      third.event_id,
    ]);
    expect(all.map((event) => event.seq)).toEqual([1, 2, 3]);

    const tail = await database.readEvents({
      session_id: "session-1",
      after_event_id: second.event_id,
    });
    expect(tail.map((event) => event.event_id)).toEqual([third.event_id]);

    const preceding = await database.readEvents({
      session_id: "session-1",
      before_seq: 3,
      limit: 1,
    });
    expect(preceding.map((event) => event.event_id)).toEqual([second.event_id]);
    const before = await database.readEvents({
      session_id: "session-1",
      before_seq: 3,
    });
    expect(before.map((event) => event.event_id)).toEqual([
      first.event_id,
      second.event_id,
    ]);
    await expect(
      database.readEvents({
        session_id: "session-1",
        after_seq: 1,
        before_seq: 3,
      }),
    ).rejects.toThrow(/cannot be combined/);
    await database.close();
  });

  it("scans forward across sessions with kind and actor filters", async () => {
    const database = await openDatabase();
    const first = makeEvent({
      session_id: "session-1",
      ts: timestamp(0),
      kind: "user_message",
      actor: "user",
      text: "one",
    });
    const second = makeEvent({
      session_id: "session-2",
      ts: timestamp(1),
      kind: "session_monitor_note",
      actor: "monitor",
      payload: {
        phase: "periodic",
        model_type: "decision",
        model: "test-model",
        content: "remember the build target",
        unit_ids: ["mem-1"],
        duration_ms: 5,
      },
    });
    const third = makeEvent({
      session_id: "session-1",
      ts: timestamp(2),
      kind: "assistant_message",
      actor: "agent",
      payload: { text: "done" },
    });
    await database.appendEvent(first);
    await database.appendEvent(second);
    await database.appendEvent(third);

    expect(
      (await database.readEvents({ after_seq: 0 })).map(
        (event) => event.event_id,
      ),
    ).toEqual([first.event_id, second.event_id, third.event_id]);
    expect(
      (await database.readEvents({ after_seq: 1 })).map(
        (event) => event.event_id,
      ),
    ).toEqual([second.event_id, third.event_id]);
    expect(
      (
        await database.readEvents({
          after_seq: 0,
          kinds: ["session_monitor_note", "assistant_message"],
        })
      ).map((event) => event.event_id),
    ).toEqual([second.event_id, third.event_id]);
    expect(
      (
        await database.readEvents({
          after_seq: 0,
          actors: ["user"],
        })
      ).map((event) => event.event_id),
    ).toEqual([first.event_id]);
    await database.close();
  });

  it("rejects a cursor from another session", async () => {
    const database = await openDatabase();
    const other = makeEvent({ session_id: "session-2" });
    await database.appendEvent(other);

    await expect(
      database.readEvents({
        session_id: "session-1",
        after_event_id: other.event_id,
      }),
    ).rejects.toBeInstanceOf(InvalidCursorError);
    await database.close();
  });

  it("rejects duplicate event ids", async () => {
    const database = await openDatabase();
    const event = makeEvent();
    await database.appendEvent(event);
    await expect(database.appendEvent(event)).rejects.toBeInstanceOf(
      DuplicateEventError,
    );
    await database.close();
  });

  it("searches payload text and returns newest matches first", async () => {
    const database = await openDatabase();
    const old = makeEvent({
      ts: timestamp(0),
      text: "needle old",
    });
    const other = makeEvent({
      ts: timestamp(1),
      text: "nothing here",
    });
    const recent = makeEvent({
      ts: timestamp(2),
      text: "needle recent",
    });
    await database.appendEvent(old);
    await database.appendEvent(other);
    await database.appendEvent(recent);

    const results = await database.searchEvents({ query: "needle" });
    expect(results.map((event) => event.event_id)).toEqual([
      recent.event_id,
      old.event_id,
    ]);
    await database.close();
  });

  it("reads a session's pre-bind events as part of the project it joined", async () => {
    const database = await openDatabase();
    const beforeBind = makeEvent({
      session_id: "session-1",
      ts: timestamp(0),
      text: "scratch phase",
    });
    const afterBind = makeEvent({
      session_id: "session-1",
      ts: timestamp(1),
      project_id: "p1",
      text: "project phase",
    });
    const foreign = makeEvent({
      session_id: "session-2",
      ts: timestamp(2),
      project_id: "p2",
      text: "other project",
    });
    await database.appendEvent(beforeBind);
    await database.appendEvent(afterBind);
    await database.appendEvent(foreign);

    const read = await database.readEvents({ project_id: "p1" });
    expect(read.map((event) => event.event_id)).toEqual([
      beforeBind.event_id,
      afterBind.event_id,
    ]);

    const search = await database.searchEvents({
      query: "scratch phase",
      project_id: "p1",
    });
    expect(search.map((event) => event.event_id)).toEqual([
      beforeBind.event_id,
    ]);

    const unattached = makeEvent({
      session_id: "session-3",
      ts: timestamp(3),
      text: "still scratch",
    });
    await database.appendEvent(unattached);
    expect(
      (await database.readEvents({ project_id: "p1" })).map(
        (event) => event.event_id,
      ),
    ).toEqual([beforeBind.event_id, afterBind.event_id]);
    await database.close();
  });

  it("derives session summaries from owning records and the first user message", async () => {
    const database = await openDatabase();
    await database.ensureSession({
      session_id: "session-1",
      node_id: "node-1",
      project_id: "p1",
      cwd: null,
      created_at: timestamp(0),
    });
    await database.ensureSession({
      session_id: "session-2",
      node_id: "node-1",
      project_id: "p1",
      cwd: "/work",
      created_at: timestamp(1),
    });
    await database.setSessionTitle("session-2", "Pi Run");
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(0),
        kind: "user_message",
        project_id: "p1",
        text: "hello world",
      }),
    );
    await database.appendEvent(
      makeEvent({
        session_id: "session-2",
        ts: timestamp(1),
        kind: "session_meta",
        actor: "system",
        project_id: "p1",
        payload: {
          cwd: "/work",
        },
      }),
    );

    const sessions = await database.listSessions();
    expect(sessions).toHaveLength(2);
    expect(sessions[0]).toMatchObject({
      session_id: "session-2",
      status: "idle",
      title: "Pi Run",
      project_id: "p1",
    });
    expect(sessions[1]).toMatchObject({
      session_id: "session-1",
      status: "idle",
      title: "hello world",
    });
    await database.close();
  });

  it("enforces immutability at the SQL layer", async () => {
    await withTempDir(async (directory) => {
      const path = join(directory, "hub.sqlite");
      const database = new SqliteHubDatabase(path);
      await database.initialize();
      await database.appendEvent(makeEvent({ text: "immutable" }));
      await database.close();

      const raw = new DatabaseSync(path);
      try {
        expect(() =>
          raw
            .prepare("UPDATE canonical_events SET actor = 'system'")
            .run(),
        ).toThrow(/append-only/);
        expect(() =>
          raw.prepare("DELETE FROM canonical_events").run(),
        ).toThrow(/append-only/);
      } finally {
        raw.close();
      }
    });
  });
});

import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import {
  DuplicateEventError,
  InvalidCursorError,
} from "../src/errors.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import {
  makeEvent,
  needsHumanPayload,
  timestamp,
  withTempDir,
} from "./support/events.js";

async function openDatabase(): Promise<SqliteHubDatabase> {
  const database = new SqliteHubDatabase(":memory:");
  await database.initialize();
  return database;
}

describe("SqliteHubDatabase event log", () => {
  it("returns events in append order and follows after_event_id", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0), payload: { n: 1 } });
    const second = makeEvent({ ts: timestamp(1), payload: { n: 2 } });
    const third = makeEvent({ ts: timestamp(2), payload: { n: 3 } });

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
    await database.close();
  });

  it("scans forward across sessions with kind and actor filters", async () => {
    const database = await openDatabase();
    const first = makeEvent({
      session_id: "session-1",
      ts: timestamp(0),
      kind: "prompt",
      actor: "user",
      payload: { text: "one" },
    });
    const second = makeEvent({
      session_id: "session-2",
      ts: timestamp(1),
      kind: "needs_human",
      actor: "proxy",
      payload: needsHumanPayload("two"),
    });
    const third = makeEvent({
      session_id: "session-1",
      ts: timestamp(2),
      kind: "session_end",
      actor: "system",
      payload: { reason: "closed" },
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
          kinds: ["needs_human", "session_end"],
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

  it("derives closed status from a session_end event", async () => {
    const database = await openDatabase();
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(0),
        kind: "prompt",
      }),
    );
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(1),
        kind: "session_end",
        actor: "system",
        payload: { reason: "closed" },
      }),
    );
    const sessions = await database.listSessions();
    expect(sessions[0]).toMatchObject({
      session_id: "session-1",
      status: "closed",
      needs_human: false,
    });
    expect(
      await database.listSessions({ status: "needs_human" }),
    ).toEqual([]);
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
      payload: { text: "needle old" },
    });
    const other = makeEvent({
      ts: timestamp(1),
      payload: { text: "nothing here" },
    });
    const recent = makeEvent({
      ts: timestamp(2),
      payload: { text: "needle recent" },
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
    // The session starts unattached (project_id: null), then binds to p1.
    const beforeBind = makeEvent({
      session_id: "session-1",
      ts: timestamp(0),
      payload: { text: "scratch phase" },
    });
    const afterBind = makeEvent({
      session_id: "session-1",
      ts: timestamp(1),
      project_id: "p1",
      payload: { text: "project phase" },
    });
    // A different project's session, which must never leak into p1.
    const foreign = makeEvent({
      session_id: "session-2",
      ts: timestamp(2),
      project_id: "p2",
      payload: { text: "other project" },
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

    // A session still unattached has no project membership at all.
    const unattached = makeEvent({
      session_id: "session-3",
      ts: timestamp(3),
      payload: { text: "still scratch" },
    });
    await database.appendEvent(unattached);
    expect(
      (await database.readEvents({ project_id: "p1" })).map(
        (event) => event.event_id,
      ),
    ).toEqual([beforeBind.event_id, afterBind.event_id]);
    await database.close();
  });

  it("derives session summaries from the latest event", async () => {
    const database = await openDatabase();
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(0),
        kind: "prompt",
        project_id: "p1",
      }),
    );
    await database.appendEvent(
      makeEvent({
        session_id: "session-2",
        ts: timestamp(1),
        kind: "needs_human",
        payload: needsHumanPayload(),
        project_id: "p1",
      }),
    );

    const sessions = await database.listSessions();
    expect(sessions).toHaveLength(2);
    expect(sessions[0]).toMatchObject({
      session_id: "session-2",
      status: "needs_human",
      needs_human: true,
      project_id: "p1",
    });
    // A session nobody named is known by what it was first asked.
    expect(sessions[1]).toMatchObject({
      session_id: "session-1",
      status: "idle",
      needs_human: false,
      title: "hello",
    });

    const needingHuman = await database.listSessions({ needs_human: true });
    expect(needingHuman.map((session) => session.session_id)).toEqual([
      "session-2",
    ]);
    await database.close();
  });

  it("keeps needs_human until a human prompt or steer arrives", async () => {
    const database = await openDatabase();
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(0),
        kind: "prompt",
      }),
    );
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(1),
        kind: "needs_human",
        actor: "proxy",
        payload: needsHumanPayload(),
      }),
    );
    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(2),
        kind: "prompt",
        actor: "agent",
      }),
    );

    expect(await database.listSessions({ needs_human: true })).toEqual([
      expect.objectContaining({
        session_id: "session-1",
        needs_human: true,
        status: "needs_human",
      }),
    ]);

    await database.appendEvent(
      makeEvent({
        session_id: "session-1",
        ts: timestamp(3),
        kind: "prompt",
        actor: "user",
      }),
    );
    expect(await database.listSessions({ needs_human: true })).toEqual([]);
    expect((await database.listSessions())[0]).toMatchObject({
      needs_human: false,
      status: "idle",
    });
    await database.close();
  });

  it("enforces immutability at the SQL layer", async () => {
    await withTempDir(async (directory) => {
      const path = join(directory, "hub.sqlite");
      const database = new SqliteHubDatabase(path);
      await database.initialize();
      await database.appendEvent(makeEvent({ payload: { text: "immutable" } }));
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



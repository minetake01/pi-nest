import { describe, expect, it } from "vitest";
import {
  CursorConflictError,
  CursorEventNotFoundError,
  CursorRegressionError,
} from "../src/errors.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { makeEvent, timestamp } from "./support/events.js";

async function openDatabase(): Promise<SqliteHubDatabase> {
  const database = new SqliteHubDatabase(":memory:");
  await database.initialize();
  return database;
}

describe("SqliteHubDatabase cursor store", () => {
  it("stores, advances, and reports the cursor sequence", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0) });
    const second = makeEvent({ ts: timestamp(1) });
    await database.appendEvent(first);
    await database.appendEvent(second);

    expect(await database.getCursor("memory-runner")).toBeNull();
    const created = await database.setCursor("memory-runner", first.event_id, null);
    expect(created).toMatchObject({
      name: "memory-runner",
      last_processed_event_id: first.event_id,
      seq: 1,
    });

    const advanced = await database.setCursor(
      "memory-runner",
      second.event_id,
      first.event_id,
    );
    expect(advanced).toMatchObject({
      last_processed_event_id: second.event_id,
      seq: 2,
    });

    expect(
      await database.setCursor("memory-runner", second.event_id, second.event_id),
    ).toMatchObject({ last_processed_event_id: second.event_id });
    await database.close();
  });

  it("rejects a stale compare-and-swap and cursor regression", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0) });
    const second = makeEvent({ ts: timestamp(1) });
    await database.appendEvent(first);
    await database.appendEvent(second);
    await database.setCursor("memory-runner", second.event_id, null);

    await expect(
      database.setCursor("memory-runner", first.event_id, null),
    ).rejects.toBeInstanceOf(CursorConflictError);
    await expect(
      database.setCursor("memory-runner", first.event_id, second.event_id),
    ).rejects.toBeInstanceOf(CursorRegressionError);
    await expect(
      database.setCursor("memory-runner", "unknown-event", second.event_id),
    ).rejects.toBeInstanceOf(CursorEventNotFoundError);
    await database.close();
  });
});

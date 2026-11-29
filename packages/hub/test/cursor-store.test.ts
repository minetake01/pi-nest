import { describe, expect, it } from "vitest";
import {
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
  it("stores and advances last_processed_event_id", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0) });
    const second = makeEvent({ ts: timestamp(1) });
    await database.appendEvent(first);
    await database.appendEvent(second);

    expect(await database.getCursor("meta-runner")).toBeNull();
    await database.setCursor("meta-runner", first.event_id);
    expect(await database.getCursor("meta-runner")).toBe(first.event_id);

    await database.setCursor("meta-runner", second.event_id);
    expect(await database.getCursor("meta-runner")).toBe(second.event_id);

    await database.setCursor("meta-runner", second.event_id);
    expect(await database.getCursor("meta-runner")).toBe(second.event_id);
    await database.close();
  });

  it("rejects cursor regression and unknown events", async () => {
    const database = await openDatabase();
    const first = makeEvent({ ts: timestamp(0) });
    const second = makeEvent({ ts: timestamp(1) });
    await database.appendEvent(first);
    await database.appendEvent(second);
    await database.setCursor("meta-runner", second.event_id);

    await expect(
      database.setCursor("meta-runner", first.event_id),
    ).rejects.toBeInstanceOf(CursorRegressionError);
    await expect(
      database.setCursor("meta-runner", "unknown-event"),
    ).rejects.toBeInstanceOf(CursorEventNotFoundError);
    await database.close();
  });
});

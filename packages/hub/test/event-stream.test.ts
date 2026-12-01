import { describe, expect, it } from "vitest";
import { InvalidCursorError } from "../src/errors.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { CanonicalEventStream } from "../src/relay/event-stream.js";
import { makeEvent, timestamp } from "./support/events.js";

async function setup(): Promise<{
  database: SqliteHubDatabase;
  stream: CanonicalEventStream;
}> {
  const database = new SqliteHubDatabase(":memory:");
  await database.initialize();
  return { database, stream: new CanonicalEventStream(database) };
}

describe("CanonicalEventStream", () => {
  it("replays after_event_id and then delivers live events to every reader", async () => {
    const { database, stream } = await setup();
    const first = makeEvent({ ts: timestamp(0), text: "one" });
    const second = makeEvent({ ts: timestamp(1), text: "two" });
    const third = makeEvent({ ts: timestamp(2), text: "three" });
    await stream.append(first);
    await stream.append(second);
    await stream.append(third);

    const readerOne: string[] = [];
    const readerTwo: string[] = [];
    const unsubscribeOne = await stream.subscribe(
      "session-1",
      second.event_id,
      (event) => {
        readerOne.push(event.event_id);
      },
    );
    const unsubscribeTwo = await stream.subscribe(
      "session-1",
      undefined,
      (event) => {
        readerTwo.push(event.event_id);
      },
    );

    expect(readerOne).toEqual([third.event_id]);
    expect(readerTwo).toEqual([
      first.event_id,
      second.event_id,
      third.event_id,
    ]);
    expect(stream.subscriberCount("session-1")).toBe(2);

    const fourth = makeEvent({ ts: timestamp(3), text: "four" });
    await stream.append(fourth);
    expect(readerOne).toEqual([third.event_id, fourth.event_id]);
    expect(readerTwo).toEqual([
      first.event_id,
      second.event_id,
      third.event_id,
      fourth.event_id,
    ]);

    unsubscribeOne();
    unsubscribeTwo();
    expect(stream.subscriberCount("session-1")).toBe(0);
    await database.close();
  });

  it("fails subscription on an invalid cursor before installing a reader", async () => {
    const { database, stream } = await setup();
    await expect(
      stream.subscribe("session-1", "missing-event", () => undefined),
    ).rejects.toBeInstanceOf(InvalidCursorError);
    expect(stream.subscriberCount()).toBe(0);
    await database.close();
  });

  it("removes a subscriber whose sink throws and keeps appending", async () => {
    const { database, stream } = await setup();
    const received: string[] = [];
    await stream.subscribe("session-1", undefined, () => {
      throw new Error("sink failed");
    });
    await stream.subscribe("session-1", undefined, (event) => {
      received.push(event.event_id);
    });

    const live = makeEvent({ ts: timestamp(1) });
    await stream.append(live);
    expect(received).toEqual([live.event_id]);
    expect(stream.subscriberCount("session-1")).toBe(1);
    await database.close();
  });
});

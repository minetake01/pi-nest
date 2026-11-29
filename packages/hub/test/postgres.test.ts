import { describe, expect, it } from "vitest";
import type {
  PostgresDriver,
  PostgresQueryResult,
} from "../src/db/postgres.js";
import { PostgresHubDatabase } from "../src/db/postgres.js";
import { makeEvent } from "./support/events.js";

class RecordingDriver implements PostgresDriver {
  readonly queries: Array<{
    sql: string;
    parameters: readonly unknown[] | undefined;
  }> = [];

  async query<T = Record<string, unknown>>(
    sql: string,
    parameters?: readonly unknown[],
  ): Promise<PostgresQueryResult<T>> {
    this.queries.push({ sql, parameters });
    return { rows: [], rowCount: 0 };
  }

  async withTransaction<T>(
    operation: (driver: PostgresDriver) => Promise<T>,
  ): Promise<T> {
    return operation(this);
  }
}

describe("PostgresHubDatabase", () => {
  it("runs its schema through the injected driver", async () => {
    const driver = new RecordingDriver();
    const database = new PostgresHubDatabase(driver);
    await database.initialize();
    expect(driver.queries.some((query) => query.sql.includes("canonical_events"))).toBe(
      true,
    );
    expect(
      driver.queries.some((query) => query.sql.includes("append-only")),
    ).toBe(true);
  });

  it("parameterizes appends instead of interpolating payloads", async () => {
    const driver = new RecordingDriver();
    const database = new PostgresHubDatabase(driver);
    await database.initialize();
    driver.queries.length = 0;

    const event = makeEvent({ payload: { text: "parameterized" } });
    await database.appendEvent(event);

    expect(driver.queries).toHaveLength(1);
    const [insert] = driver.queries;
    expect(insert!.sql).toContain("INSERT INTO canonical_events");
    expect(insert!.sql).toContain("$1");
    expect(insert!.parameters).toHaveLength(8);
    expect(insert!.parameters?.[6]).toBe(
      JSON.stringify(event.payload),
    );
  });

  it("returns null when the driver has no row", async () => {
    const driver = new RecordingDriver();
    const database = new PostgresHubDatabase(driver);
    expect(await database.getEvent("missing")).toBeNull();
  });
});

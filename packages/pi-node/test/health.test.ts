import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { RevisionStore } from "../src/health.js";

describe("RevisionStore", () => {
  it("rolls back to the last healthy revision", async () => {
    const directory = await mkdtemp(join(tmpdir(), "pi-nest-rev-"));
    try {
      const first = await RevisionStore.open(directory, "rev-1");
      await first.markHealthy("rev-1");

      await writeFile(
        join(directory, "harness-revisions.json"),
        JSON.stringify({
          version: 1,
          active: "rev-3",
          lastKnownGood: "rev-2",
        }),
        "utf8",
      );
      const store = await RevisionStore.open(directory, "rev-3");
      expect(store.active).toBe("rev-3");
      expect(store.lastKnownGood).toBe("rev-2");
      expect(await store.rollback()).toBe("rev-2");
      expect(store.active).toBe("rev-2");
      expect(await store.rollback()).toBeNull();
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });
});

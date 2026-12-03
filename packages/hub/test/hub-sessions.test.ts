import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { LocalFsBlobStore } from "../src/blob/local-fs.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { Hub } from "../src/hub.js";
import { makeEvent, timestamp, withTempDir } from "./support/events.js";

describe("Hub session listing", () => {
  it("overlays active writer leases and pending permission approvals", async () => {
    await withTempDir(async (directory) => {
      const database = new SqliteHubDatabase(":memory:");
      const hub = await Hub.open({
        database,
        blobs: new LocalFsBlobStore(join(directory, "blobs")),
      });

      try {
        await hub.appendEvent(
          makeEvent({ session_id: "session-1", ts: timestamp(0) }),
        );
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "idle",
            harness: "pi",
          }),
        ]);

        const lease = hub.locks.acquire("session-1", "ui-a");
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "active",
          }),
        ]);
        expect(hub.hasAnyActiveSession()).toBe(true);

        hub.notePendingPermission({
          session_id: "session-1",
          request_id: "perm-1",
          tool_name: "bash",
          title: "git push origin main",
          options: [
            { option_id: "allow_once", name: "Allow once", kind: "allow_once" },
            { option_id: "reject_once", name: "Reject", kind: "reject_once" },
          ],
        });
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "awaiting_approval",
          }),
        ]);
        expect(
          (await hub.listSessions({ status: "awaiting_approval" })).map(
            (s) => s.session_id,
          ),
        ).toEqual(["session-1"]);

        hub.clearPendingPermission("session-1", "perm-1");
        hub.locks.release("session-1", lease.token);
        expect(hub.hasAnyActiveSession()).toBe(false);
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "idle",
          }),
        ]);
      } finally {
        await hub.close();
      }
    });
  });

  it("filters status without truncating the stored list first", async () => {
    await withTempDir(async (directory) => {
      const database = new SqliteHubDatabase(":memory:");
      const hub = await Hub.open({
        database,
        blobs: new LocalFsBlobStore(join(directory, "blobs")),
      });

      try {
        for (let index = 0; index <= 1000; index += 1) {
          await hub.appendEvent(
            makeEvent({
              session_id: `session-${index}`,
              ts: new Date(Date.UTC(2026, 0, 1, 0, 0, index)).toISOString(),
            }),
          );
        }
        const lease = hub.locks.acquire("session-0", "ui-a");
        const active = await hub.listSessions({ status: "active" });
        expect(active.map((session) => session.session_id)).toEqual([
          "session-0",
        ]);
        hub.locks.release("session-0", lease.token);
      } finally {
        await hub.close();
      }
    });
  }, 30_000);

  it("includes node-registered sessions before their first event", async () => {
    await withTempDir(async (directory) => {
      const database = new SqliteHubDatabase(":memory:");
      const hub = await Hub.open({
        database,
        blobs: new LocalFsBlobStore(join(directory, "blobs")),
      });

      try {
        hub.nodes.register({
          node_id: "node-a",
          host_os: "linux",
          projects: [{ project_id: "p1", local_path: "/work" }],
          sessions: [
            { session_id: "session-new", project_id: "p1", harness: "dsh" },
          ],
        });

        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-new",
            node_id: "node-a",
            project_id: "p1",
            harness: "dsh",
            status: "idle",
          }),
        ]);

        const lease = hub.locks.acquire("session-new", "ui-a");
        expect(await hub.listSessions({ status: "active" })).toEqual([
          expect.objectContaining({
            session_id: "session-new",
            status: "active",
          }),
        ]);
        hub.locks.release("session-new", lease.token);
      } finally {
        await hub.close();
      }
    });
  });
});

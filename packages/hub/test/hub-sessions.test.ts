import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { LocalFsBlobStore } from "../src/blob/local-fs.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { Hub } from "../src/hub.js";
import { makeEvent, timestamp, withTempDir } from "./support/events.js";

describe("Hub session listing", () => {
  it("overlays active writer leases and needs_human events", async () => {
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
            needs_human: false,
          }),
        ]);

        const lease = hub.locks.acquire("session-1", "ui-a");
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "active",
          }),
        ]);
        hub.locks.release("session-1", lease.token);

        await hub.appendEvent(
          makeEvent({
            session_id: "session-1",
            ts: timestamp(1),
            kind: "needs_human",
          }),
        );
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "needs_human",
            needs_human: true,
          }),
        ]);

        const secondLease = hub.locks.acquire("session-1", "ui-b");
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "needs_human",
          }),
        ]);
        hub.locks.release("session-1", secondLease.token);

        await hub.appendEvent(
          makeEvent({
            session_id: "session-1",
            ts: timestamp(2),
            kind: "prompt",
            actor: "agent",
          }),
        );
        expect(await hub.listSessions({ needs_human: true })).toEqual([
          expect.objectContaining({ session_id: "session-1" }),
        ]);

        await hub.appendEvent(
          makeEvent({
            session_id: "session-1",
            ts: timestamp(3),
            kind: "prompt",
            actor: "user",
          }),
        );
        expect(await hub.listSessions({ needs_human: true })).toEqual([]);
      } finally {
        await hub.close();
      }
    });
  });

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
          sessions: [{ session_id: "session-new", project_id: "p1" }],
        });

        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-new",
            node_id: "node-a",
            project_id: "p1",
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

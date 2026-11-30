import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { LocalFsBlobStore } from "../src/blob/local-fs.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";
import { SessionClosedError } from "../src/errors.js";
import { Hub } from "../src/hub.js";
import {
  makeEvent,
  needsHumanPayload,
  timestamp,
  withTempDir,
} from "./support/events.js";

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
            payload: needsHumanPayload(),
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

  it("ends a session without deleting its generation and resumes monotonically", async () => {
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
          sessions: [],
        });
        await hub.bindSession("session-1", "node-a", "p1");
        await hub.appendEvent(
          makeEvent({
            session_id: "session-1",
            node_id: "node-a",
            project_id: "p1",
            actor: "user",
            kind: "prompt",
            ts: timestamp(0),
          }),
          { nodeId: "node-a" },
        );

        const ended = await hub.endSession("session-1", "offline");
        expect(ended).toMatchObject({
          kind: "session_end",
          payload: { reason: "offline" },
          meta: { node_id: "node-a", generation: 1 },
        });
        expect(await hub.listSessions()).toEqual([
          expect.objectContaining({
            session_id: "session-1",
            status: "closed",
            needs_human: false,
          }),
        ]);

        await expect(
          hub.appendEvent(
            makeEvent({
              session_id: "session-1",
              node_id: "node-a",
              project_id: "p1",
              generation: 1,
            }),
            { nodeId: "node-a" },
          ),
        ).rejects.toBeInstanceOf(SessionClosedError);

        const claimed = await hub.claimSession("session-1", "node-a", 1, "p1");
        expect(claimed.generation).toBe(2);
        await hub.appendEvent(
          makeEvent({
            session_id: "session-1",
            node_id: "node-a",
            project_id: "p1",
            generation: 2,
            ts: timestamp(1),
          }),
          { nodeId: "node-a", generation: 2 },
        );
        expect((await hub.listSessions())[0]).toMatchObject({
          session_id: "session-1",
          status: "idle",
        });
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



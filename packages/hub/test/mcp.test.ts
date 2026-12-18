import { describe, expect, it } from "vitest";
import { join } from "node:path";
import {
  Hub,
  HubServer,
  LocalFsBlobStore,
  SqliteHubDatabase,
  StaticBearerTokenVerifier,
} from "../src/index.js";
import { makeEvent, timestamp, withTempDir } from "./support/events.js";

describe("Hub MCP server (/mcp)", () => {
  it("exposes read tools to node tokens and write/scan tools only to Memory Runner tokens", async () => {
    await withTempDir(async (dir) => {
      const hub = await Hub.open({
        database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
        blobs: new LocalFsBlobStore(join(dir, "blobs")),
      });
      const verifier = new StaticBearerTokenVerifier([
        { token: "node-tok", subject: "win-main", scopes: ["hub:node", "hub:read"] },
        { token: "memory-tok", subject: "memory", scopes: ["hub:memory", "hub:read"] },
      ]);
      const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
      const addr = await server.start();
      const base = `http://${addr.host}:${addr.port}`;

      try {
        const project = await hub.createProject({ name: "Project" });
        const ev = makeEvent({
          event_id: "ev-mcp-1",
          session_id: "sess-1",
          project_id: project.project_id,
          ts: timestamp(1),
          text: "Unity build target is Android for Quest 2",
        });
        await hub.appendEvent(ev);

        const mcp = async (token: string, method: string, params: unknown) => {
          const res = await fetch(
            `${base}/mcp?project_id=${project.project_id}&run_id=mcp-test-run`,
            {
            method: "POST",
            headers: {
              Authorization: `Bearer ${token}`,
              "Content-Type": "application/json",
            },
            body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
            },
          );
          expect(res.status).toBe(200);
          return (await res.json()) as { result: Record<string, unknown> };
        };

        const nodeList = await mcp("node-tok", "tools/list", {});
        const nodeToolNames = (nodeList.result["tools"] as Array<{ name: string }>).map((t) => t.name);
        expect(nodeToolNames).toContain("memory_search");
        expect(nodeToolNames).not.toContain("memory_apply_patch");
        expect(nodeToolNames).toContain("session_context");
        expect(nodeToolNames).toContain("event_get");

        const memoryList = await mcp("memory-tok", "tools/list", {});
        const memoryToolNames = (memoryList.result["tools"] as Array<{ name: string }>).map((t) => t.name);
        expect(memoryToolNames).toContain("events_after");
        expect(memoryToolNames).toContain("memory_apply_patch");

        const patched = await mcp("memory-tok", "tools/call", {
          name: "memory_apply_patch",
          arguments: {
            patch_id: "patch-mcp-1",
            ops: [
              {
                op: "put",
                unit: {
                  id: "unity-target",
                  scope: `project:${project.project_id}`,
                  content: "Unity build target is Android for Quest 2.",
                  sources: [
                    {
                      event_id: ev.event_id,
                      stated_at: ev.ts,
                      quote: "Unity build target is Android",
                    },
                  ],
                  supersedes: [],
                },
              },
            ],
          },
        });
        expect(patched.result["isError"]).toBeUndefined();

        const recorded = await fetch(`${base}/api/memory-runs`, {
          method: "POST",
          headers: {
            Authorization: "Bearer memory-tok",
            "Content-Type": "application/json",
          },
          body: JSON.stringify({
            run_id: "mcp-test-run",
            status: "completed",
            from_seq: 1,
            to_seq: 1,
            from_event_id: ev.event_id,
            from_session_id: ev.session_id,
            to_event_id: ev.event_id,
            event_count: 1,
            session_count: 1,
            started_at: timestamp(0),
            finished_at: timestamp(2),
          }),
        });
        expect(recorded.status).toBe(201);
        const changes = await fetch(
          `${base}/api/memory-runs/mcp-test-run/changes`,
          { headers: { Authorization: "Bearer memory-tok" } },
        );
        expect(changes.status).toBe(200);
        expect(await changes.json()).toMatchObject({
          changes: [
            {
              scope: `project:${project.project_id}`,
              run_id: "mcp-test-run",
              ops: [
                {
                  op: "put",
                  unit: { id: "unity-target" },
                },
              ],
            },
          ],
        });

        const search = await mcp("node-tok", "tools/call", {
          name: "memory_search",
          arguments: { query: "Quest Android" },
        });
        const text = ((search.result["content"] as Array<{ text: string }>)[0]?.text) ?? "";
        expect(text).toContain("unity-target");
      } finally {
        await server.stop();
        await hub.close();
      }
    });
  });

  it("reads one event in full and the session window around it", async () => {
    await withTempDir(async (dir) => {
      const hub = await Hub.open({
        database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
        blobs: new LocalFsBlobStore(join(dir, "blobs")),
      });
      const verifier = new StaticBearerTokenVerifier([
        { token: "node-tok", subject: "win-main", scopes: ["hub:node", "hub:read"] },
      ]);
      const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
      const addr = await server.start();
      const base = `http://${addr.host}:${addr.port}`;

      try {
        const longText = `begin ${"x".repeat(2100)} end`;
        const other = makeEvent({
          event_id: "ev-w-other",
          session_id: "sess-other",
          ts: timestamp(0),
          text: "other session",
        });
        const first = makeEvent({
          event_id: "ev-w-1",
          session_id: "sess-w",
          ts: timestamp(1),
          text: "first message",
        });
        const second = makeEvent({
          event_id: "ev-w-2",
          session_id: "sess-w",
          ts: timestamp(2),
          actor: "agent",
          text: "assistant reply",
        });
        const third = makeEvent({
          event_id: "ev-w-3",
          session_id: "sess-w",
          ts: timestamp(3),
          text: longText,
        });
        const fourth = makeEvent({
          event_id: "ev-w-4",
          session_id: "sess-w",
          ts: timestamp(4),
          actor: "agent",
          text: "after one",
        });
        const fifth = makeEvent({
          event_id: "ev-w-5",
          session_id: "sess-w",
          ts: timestamp(5),
          actor: "agent",
          text: "after two",
        });
        for (const event of [other, first, second, third, fourth, fifth]) {
          await hub.appendEvent(event);
        }

        const call = async (
          name: string,
          args: Record<string, unknown>,
        ): Promise<Record<string, unknown>> => {
          const res = await fetch(`${base}/mcp`, {
            method: "POST",
            headers: {
              Authorization: "Bearer node-tok",
              "Content-Type": "application/json",
            },
            body: JSON.stringify({
              jsonrpc: "2.0",
              id: 1,
              method: "tools/call",
              params: { name, arguments: args },
            }),
          });
          expect(res.status).toBe(200);
          const body = (await res.json()) as {
            result: {
              content: Array<{ text: string }>;
              isError?: boolean;
            };
          };
          expect(body.result.isError).toBeUndefined();
          return JSON.parse(body.result.content[0]!.text) as Record<
            string,
            unknown
          >;
        };

        const got = await call("event_get", { event_id: "ev-w-3" });
        const gotEvent = got["event"] as {
          event_id: string;
          text: string;
          payload: { text: string };
        };
        expect(gotEvent.event_id).toBe("ev-w-3");
        expect(gotEvent.text).toBe(longText);
        expect(gotEvent.payload.text).toBe(longText);

        const context = await call("session_context", {
          event_id: "ev-w-3",
          before: 1,
          after: 1,
        });
        const window = context["events"] as Array<{
          event_id: string;
          text: string;
        }>;
        expect(window.map((event) => event.event_id)).toEqual([
          "ev-w-2",
          "ev-w-3",
          "ev-w-4",
        ]);
        expect(window[1]!.text).toHaveLength(2000);

        const missing = await call("event_get", { event_id: "ev-missing" });
        expect(missing["event"]).toBeNull();
      } finally {
        await server.stop();
        await hub.close();
      }
    });
  });
});

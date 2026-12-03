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
  it("exposes read tools to node tokens and write/scan tools only to meta tokens", async () => {
    await withTempDir(async (dir) => {
      const hub = await Hub.open({
        database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
        blobs: new LocalFsBlobStore(join(dir, "blobs")),
      });
      const verifier = new StaticBearerTokenVerifier([
        { token: "node-tok", subject: "win-main", scopes: ["hub:node", "hub:read"] },
        { token: "meta-tok", subject: "meta", scopes: ["hub:meta", "hub:read"] },
      ]);
      const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
      const addr = await server.start();
      const base = `http://${addr.host}:${addr.port}`;

      try {
        const ev = makeEvent({
          event_id: "ev-mcp-1",
          session_id: "sess-1",
          project_id: "proj-1",
          ts: timestamp(1),
          text: "Unity build target is Android for Quest 2",
        });
        await hub.appendEvent(ev);

        const mcp = async (token: string, method: string, params: unknown) => {
          const res = await fetch(`${base}/mcp?project_id=proj-1`, {
            method: "POST",
            headers: {
              Authorization: `Bearer ${token}`,
              "Content-Type": "application/json",
            },
            body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
          });
          expect(res.status).toBe(200);
          return (await res.json()) as { result: Record<string, unknown> };
        };

        const nodeList = await mcp("node-tok", "tools/list", {});
        const nodeToolNames = (nodeList.result["tools"] as Array<{ name: string }>).map((t) => t.name);
        expect(nodeToolNames).toContain("memory_search");
        expect(nodeToolNames).not.toContain("memory_apply_patch");

        const metaList = await mcp("meta-tok", "tools/list", {});
        const metaToolNames = (metaList.result["tools"] as Array<{ name: string }>).map((t) => t.name);
        expect(metaToolNames).toContain("events_after");
        expect(metaToolNames).toContain("memory_apply_patch");

        const patched = await mcp("meta-tok", "tools/call", {
          name: "memory_apply_patch",
          arguments: {
            patch_id: "patch-mcp-1",
            ops: [
              {
                op: "put",
                unit: {
                  id: "unity-target",
                  scope: "project:proj-1",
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
});

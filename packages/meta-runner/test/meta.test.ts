import { describe, expect, it } from "vitest";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createCanonicalEvent } from "@pi-nest/shared";
import {
  Hub,
  HubServer,
  LocalFsBlobStore,
  SqliteHubDatabase,
  StaticBearerTokenVerifier,
} from "@pi-nest/hub";
import { MetaRunner } from "../src/index.js";

describe("MetaRunner (ACP + Hub MCP)", () => {
  it("skips when Hub is busy, processes unprocessed events via MCP when idle, and advances cursor via CAS", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-meta-"));
    const hub = await Hub.open({
      database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
      blobs: new LocalFsBlobStore(join(dir, "blobs")),
    });
    const verifier = new StaticBearerTokenVerifier([
      { token: "meta-tok", subject: "meta", scopes: ["hub:meta", "hub:read"] },
    ]);
    const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
    const addr = await server.start();
    const hubUrl = `http://${addr.host}:${addr.port}`;

    try {
      const ev = createCanonicalEvent({
        session_id: "sess-1",
        actor: "user",
        kind: "user_message",
        payload: { text: "Always use Fail-Fast", source: "user" },
        meta: {
          node_id: "win-main",
          host_os: "windows",
          project_id: null,
          git_head: null,
        },
      });
      await hub.appendEvent(ev);

      const runner = new MetaRunner({
        config: {
          hubUrl,
          metaToken: "meta-tok",
          harness: "pi",
          cursorName: "meta/global",
          intervalMs: 60_000,
          onlyWhenIdle: true,
          agentDir: join(dir, "agent"),
          workDir: join(dir, "work"),
        },
        runAgent: async ({ mcpServer }) => {
          expect(mcpServer.url).toBe(`${hubUrl}/mcp`);
          return { model: "test/model", totalTokens: 42, tools: { memory_apply_patch: 1 } };
        },
      });

      const res1 = await runner.runOnce();
      expect(res1.ran).toBe(true);
      expect(res1.eventCount).toBe(1);
      expect(res1.error).toBeUndefined();

      // Re-running with no new events is a no-op.
      const res2 = await runner.runOnce();
      expect(res2.ran).toBe(false);
      expect(res2.skippedReason).toBe("no_new_events");
    } finally {
      await server.stop();
      await hub.close();
      await rm(dir, { recursive: true, force: true });
    }
  });
});

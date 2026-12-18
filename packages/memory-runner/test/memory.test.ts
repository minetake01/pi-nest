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
import { MemoryRunner } from "../src/index.js";

describe("Memory Runner (Pi + Hub MCP)", () => {
  it("skips when Hub is busy, processes unprocessed events via MCP when idle, and advances cursor via CAS", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-memory-"));
    const hub = await Hub.open({
      database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
      blobs: new LocalFsBlobStore(join(dir, "blobs")),
    });
    const verifier = new StaticBearerTokenVerifier([
      { token: "memory-tok", subject: "memory", scopes: ["hub:memory", "hub:read"] },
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

      const runner = new MemoryRunner({
        config: {
          hubUrl,
          memoryToken: "memory-tok",
          cursorName: "memory/global",
          intervalMs: 60_000,
          onlyWhenIdle: true,
          agentDir: join(dir, "agent"),
          workDir: join(dir, "work"),
        },
        runAgent: async ({ mcpServer }) => {
          expect(mcpServer.url).toBeDefined();
          const url = new URL(mcpServer.url!);
          expect(`${url.origin}${url.pathname}`).toBe(`${hubUrl}/mcp`);
          expect(url.searchParams.get("run_id")).toBeTruthy();
          return { model: "test/model", totalTokens: 42, tools: { memory_apply_patch: 1 } };
        },
      });

      const res1 = await runner.runOnce();
      expect(res1.ran).toBe(true);
      expect(res1.eventCount).toBe(1);
      expect(res1.error).toBeUndefined();
      const runs = await fetch(`${hubUrl}/api/memory-runs`, {
        headers: { Authorization: "Bearer memory-tok" },
      });
      expect(runs.status).toBe(200);
      expect(await runs.json()).toMatchObject({
        runs: [
          {
            run_id: res1.runId,
            status: "completed",
            event_count: 1,
          },
        ],
      });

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

  it("supplies only complete user messages and labels an unbound project as null", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-memory-"));
    const hub = await Hub.open({
      database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
      blobs: new LocalFsBlobStore(join(dir, "blobs")),
    });
    const verifier = new StaticBearerTokenVerifier([
      { token: "memory-tok", subject: "memory", scopes: ["hub:memory", "hub:read"] },
    ]);
    const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
    const addr = await server.start();
    const hubUrl = `http://${addr.host}:${addr.port}`;

    try {
      const longText = `Keep this verbatim: ${"x".repeat(350)}`;
      const first = createCanonicalEvent({
        session_id: "sess-1",
        actor: "user",
        kind: "user_message",
        payload: { text: longText, source: "user" },
        meta: {
          node_id: "win-main",
          host_os: "windows",
          project_id: "proj-1",
          git_head: null,
        },
      });
      const assistant = createCanonicalEvent({
        session_id: "sess-1",
        actor: "agent",
        kind: "assistant_message",
        payload: { text: "ASSISTANT-ONLY-CONTEXT" },
        meta: {
          node_id: "win-main",
          host_os: "windows",
          project_id: "proj-1",
          git_head: null,
        },
      });
      const second = createCanonicalEvent({
        session_id: "sess-2",
        actor: "user",
        kind: "user_message",
        payload: { text: "second user message", source: "user" },
        meta: {
          node_id: "win-main",
          host_os: "windows",
          project_id: null,
          git_head: null,
        },
      });
      await hub.appendEvent(first);
      await hub.appendEvent(assistant);
      await hub.appendEvent(second);

      let prompt: string | null = null;
      const runner = new MemoryRunner({
        config: {
          hubUrl,
          memoryToken: "memory-tok",
          cursorName: "memory/global",
          intervalMs: 60_000,
          onlyWhenIdle: true,
          agentDir: join(dir, "agent"),
          workDir: join(dir, "work"),
        },
        runAgent: async (input) => {
          prompt = input.prompt;
          return { model: "test/model", totalTokens: 1, tools: {} };
        },
      });

      const result = await runner.runOnce();
      expect(result).toMatchObject({ ran: true, eventCount: 2 });
      expect(prompt).not.toBeNull();
      const text = prompt ?? "";
      expect(text).toContain(longText);
      expect(text).not.toContain("ASSISTANT-ONLY-CONTEXT");
      expect(text).toContain(`event_id=${first.event_id}`);
      expect(text).toContain(`ts=${first.ts}`);
      expect(text).toContain("project_id=proj-1");
      expect(text).toContain("project_id=null");
      expect(text).not.toContain("project=global");
      expect(text).toContain("session_context");
      expect(text).toContain("event_get");
      expect(text).toContain("complete, unmodified text");
    } finally {
      await server.stop();
      await hub.close();
      await rm(dir, { recursive: true, force: true });
    }
  });

  it("advances the cursor only over the user messages it actually showed", async () => {
    const dir = await mkdtemp(join(tmpdir(), "pinest-memory-"));
    const hub = await Hub.open({
      database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
      blobs: new LocalFsBlobStore(join(dir, "blobs")),
    });
    const verifier = new StaticBearerTokenVerifier([
      { token: "memory-tok", subject: "memory", scopes: ["hub:memory", "hub:read"] },
    ]);
    const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
    const addr = await server.start();
    const hubUrl = `http://${addr.host}:${addr.port}`;

    try {
      const count = 121;
      for (let index = 0; index < count; index += 1) {
        await hub.appendEvent(
          createCanonicalEvent({
            session_id: "sess-many",
            actor: "user",
            kind: "user_message",
            payload: {
              text: `MESSAGE_${String(index).padStart(3, "0")}_END`,
              source: "user",
            },
            meta: {
              node_id: "win-main",
              host_os: "windows",
              project_id: "proj-1",
              git_head: null,
            },
          }),
        );
      }

      const prompts: string[] = [];
      const runner = new MemoryRunner({
        config: {
          hubUrl,
          memoryToken: "memory-tok",
          cursorName: "memory/global",
          intervalMs: 60_000,
          onlyWhenIdle: true,
          agentDir: join(dir, "agent"),
          workDir: join(dir, "work"),
        },
        runAgent: async (input) => {
          prompts.push(input.prompt);
          return { model: "test/model", totalTokens: 1, tools: {} };
        },
      });

      const firstRun = await runner.runOnce();
      expect(firstRun).toMatchObject({ ran: true, eventCount: 120 });
      expect(prompts[0]).toContain("MESSAGE_000_END");
      expect(prompts[0]).toContain("MESSAGE_119_END");
      expect(prompts[0]).not.toContain("MESSAGE_120_END");

      const secondRun = await runner.runOnce();
      expect(secondRun).toMatchObject({ ran: true, eventCount: 1 });
      expect(prompts[1]).toContain("MESSAGE_120_END");
      expect(prompts[1]).not.toContain("MESSAGE_000_END");

      const thirdRun = await runner.runOnce();
      expect(thirdRun).toMatchObject({
        ran: false,
        skippedReason: "no_new_events",
      });
    } finally {
      await server.stop();
      await hub.close();
      await rm(dir, { recursive: true, force: true });
    }
  });
});

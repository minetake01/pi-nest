import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { PaseoApi } from "@getpaseo/client";
import type {
  PluginHookAgent,
  PluginSessionOpenRequest,
} from "@getpaseo/plugin/server";
import type {
  AgentPermissionRequest,
  AgentPermissionResponse,
} from "@getpaseo/protocol/agent-types";
import {
  Hub,
  HubServer,
  LocalFsBlobStore,
  SqliteHubDatabase,
  StaticBearerTokenVerifier,
} from "@pi-nest/hub";
import { createCanonicalEvent } from "@pi-nest/shared";
import { PinestPaseoBridge } from "../server/bridge.js";
import type { EffectivePinestConfig } from "../server/config.js";

describe("@pi-nest/paseo-plugin bridge", () => {
  it("injects Hub MCP + Global Memory, gates permissions, records turns, and appends observer notes", async () => {
    const dir = mkdtempSync(join(tmpdir(), "pinest-paseo-"));
    const hub = await Hub.open({
      database: new SqliteHubDatabase(join(dir, "hub.sqlite")),
      blobs: new LocalFsBlobStore(join(dir, "blobs")),
    });
    const verifier = new StaticBearerTokenVerifier([
      {
        token: "node-tok",
        subject: "paseo-win",
        scopes: ["hub:node", "hub:read", "hub:write"],
        node_id: "paseo-win",
      },
      {
        token: "meta-tok",
        subject: "meta",
        scopes: ["hub:meta", "hub:read", "hub:write"],
      },
    ]);
    const server = new HubServer({ hub, verifier, host: "127.0.0.1", port: 0 });
    const addr = await server.start();
    const baseUrl = `http://${addr.host}:${addr.port}`;

    try {
      // Seed one Global Memory unit via Hub /mcp
      const seedEvent = createCanonicalEvent({
        session_id: "seed-sess",
        actor: "user",
        kind: "user_message",
        payload: { text: "Unity build target is Android for Quest 2", steer: false },
        meta: {
          node_id: "paseo-win",
          host_os: "windows",
          project_id: null,
          git_head: null,
          generation: 1,
        },
        ts: "2026-01-01T00:00:00.000Z",
      });
      await hub.appendEvent(seedEvent);

      const patchRes = await fetch(`${baseUrl}/mcp`, {
        method: "POST",
        headers: {
          Authorization: "Bearer meta-tok",
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          jsonrpc: "2.0",
          id: 1,
          method: "tools/call",
          params: {
            name: "memory_apply_patch",
            arguments: {
              patch_id: "seed-paseo-1",
              ops: [
                {
                  op: "put",
                  unit: {
                    id: "unity-target",
                    scope: "global",
                    content: "Unity build target is Android for Quest 2.",
                    sources: [
                      {
                        event_id: seedEvent.event_id,
                        stated_at: seedEvent.ts,
                        quote: "Unity build target is Android for Quest 2",
                      },
                    ],
                    supersedes: [],
                  },
                },
              ],
            },
          },
        }),
      });
      expect(patchRes.status).toBe(200);

      const config: EffectivePinestConfig = {
        hubUrl: baseUrl,
        hubToken: "node-tok",
        nodeId: "paseo-win",
        hostOs: "windows",
        injectMcp: true,
        injectGlobalMemory: true,
        approvalMode: "auto_safe",
        guardAllow: [],
        observerMode: "active",
      };
      const bridge = new PinestPaseoBridge(() => config);

      // 1. agent.open.before injects PiNest MCP server + Global Memory markdown
      const openReq: PluginSessionOpenRequest = {
        agentId: "agent-1",
        workspaceId: "ws-1",
        provider: "dsh",
        cwd: dir,
        reason: "create",
        purpose: "interactive",
        title: "Build Quest",
        background: false,
        labels: {},
        metadata: {},
        tools: [],
        env: {},
        mcpServers: {},
      };
      const opened = await bridge.onAgentOpenBefore(openReq);
      expect(opened.mcpServers["pi-nest"]).toMatchObject({
        type: "http",
        url: `${baseUrl}/mcp`,
        alwaysLoad: true,
      });
      expect(opened.appendSystemPrompt?.join("\n")).toContain("unity-target");

      // Fake PaseoApi capturing respondToPermission and timeline.append
      const permissionResponses: Array<{
        requestId: string;
        response: AgentPermissionResponse;
      }> = [];
      const appendedNotes: unknown[] = [];

      const fakePaseo = {
        agents: {
          ref: () => ({
            respondToPermission: async (opts: {
              requestId: string;
              response: AgentPermissionResponse;
            }) => {
              permissionResponses.push(opts);
            },
            timeline: {
              refetch: async () => ({
                entries: [
                  {
                    seqStart: 1,
                    seqEnd: 1,
                    turnId: "t-1",
                    timestamp: "2026-01-01T00:01:00.000Z",
                    item: { type: "user_message", text: "Build Unity project" },
                  },
                  {
                    seqStart: 2,
                    seqEnd: 2,
                    turnId: "t-1",
                    timestamp: "2026-01-01T00:01:05.000Z",
                    item: {
                      type: "tool_call",
                      callId: "c-1",
                      name: "bash",
                      status: "completed",
                      error: null,
                      detail: {
                        type: "shell",
                        command: "unity -buildTarget Android Quest",
                        output: "ok",
                        exitCode: 0,
                      },
                    },
                  },
                  {
                    seqStart: 3,
                    seqEnd: 3,
                    turnId: "t-1",
                    timestamp: "2026-01-01T00:01:10.000Z",
                    item: {
                      type: "assistant_message",
                      text: "Build finished.",
                    },
                  },
                ],
              }),
              append: async (item: unknown) => {
                appendedNotes.push(item);
                return { seq: 4, epoch: "e1" };
              },
            },
          }),
        },
      } as unknown as PaseoApi;

      const agent: PluginHookAgent = {
        id: "agent-1",
        workspaceId: "ws-1",
        parentAgentId: null,
        provider: "dsh",
        cwd: dir,
        title: "Build Quest",
        background: false,
        metadata: {},
      };

      // 2. agent.permission.before auto-allows safe command and denies git push
      const safePerm: AgentPermissionRequest = {
        id: "perm-safe",
        provider: "dsh",
        name: "bash",
        kind: "tool",
        detail: { type: "shell", command: "ls -la" },
      };
      await bridge.onPermissionBefore(agent, safePerm, fakePaseo);

      const pushPerm: AgentPermissionRequest = {
        id: "perm-push",
        provider: "dsh",
        name: "bash",
        kind: "tool",
        detail: { type: "shell", command: "git push origin main" },
      };
      await bridge.onPermissionBefore(agent, pushPerm, fakePaseo);

      expect(permissionResponses).toEqual([
        { requestId: "perm-safe", response: { behavior: "allow" } },
        expect.objectContaining({
          requestId: "perm-push",
          response: expect.objectContaining({ behavior: "deny" }),
        }),
      ]);

      // 3. agent.turn.after persists normalized events to Hub and appends Observer note
      await bridge.onTurnAfter(agent, "t-1", fakePaseo);

      const stored = await hub.readEvents({ session_id: "agent-1" });
      const kinds = stored.map((e) => e.kind);
      expect(kinds).toContain("permission");
      expect(kinds).toContain("session_meta");
      expect(kinds).toContain("user_message");
      expect(kinds).toContain("tool_call");
      expect(kinds).toContain("tool_result");
      expect(kinds).toContain("assistant_message");
      expect(kinds).toContain("observer_note");
      expect(appendedNotes).toHaveLength(1);
    } finally {
      await server.stop();
      await hub.close();
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

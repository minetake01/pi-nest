import { afterEach, describe, expect, it } from "vitest";
import {
  ACP_EXTENSION_METHODS,
  createCanonicalEvent,
  jsonRpcRequest,
  jsonRpcResultResponse,
  type AnyMessage,
  type CanonicalEvent,
} from "@pi-nest/shared";
import {
  TestWebSocketClient,
  httpJson,
  startTestHub,
  type TestHub,
} from "./support/server.js";

let testHub: TestHub | null = null;

afterEach(async () => {
  if (testHub !== null) {
    await testHub.close();
    testHub = null;
  }
});

function isResponse(id: number) {
  return (message: AnyMessage): boolean =>
    "id" in message && message.id === id;
}

function isRequest(method: string) {
  return (message: AnyMessage): boolean =>
    "id" in message && "method" in message && message.method === method;
}

function result(message: AnyMessage): Record<string, unknown> {
  if (!("result" in message) || message.result === undefined) {
    throw new Error(`Expected result: ${JSON.stringify(message)}`);
  }
  return message.result as Record<string, unknown>;
}

async function register(
  node: TestWebSocketClient,
  id: number,
  params: {
    node_id: string;
    epoch: number;
    projects?: Array<{ project_id: string; local_path: string | null }>;
    sessions?: Array<{ session_id: string; project_id: string | null }>;
  },
): Promise<AnyMessage> {
  node.send(
    jsonRpcRequest(id, ACP_EXTENSION_METHODS.nodesRegister, {
      host_os: "linux",
      projects: params.projects ?? [],
      ...params,
    }),
  );
  return node.next(isResponse(id));
}

describe("Phase 2 Hub prerequisites", () => {
  it("serves initialize, standard session/new, list, load, and long prompts without timing out", async () => {
    testHub = await startTestHub({ nodeRequestTimeoutMs: 50 });
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      await register(node, 1, {
        node_id: "node-a",
        epoch: 1,
        projects: [{ project_id: "p1", local_path: "/work" }],
      });

      ui.send(
        jsonRpcRequest(10, "initialize", {
          protocolVersion: 1,
          clientCapabilities: {},
        }),
      );
      expect(result(await ui.next(isResponse(10)))).toMatchObject({
        protocolVersion: 1,
        agentCapabilities: { loadSession: true },
      });

      ui.send(
        jsonRpcRequest(11, "session/new", {
          cwd: "/work",
          mcpServers: [],
        }),
      );
      const newRequest = await node.next(isRequest("session/new"));
      if (!("id" in newRequest)) {
        throw new Error("session/new must be a request");
      }
      node.send(
        jsonRpcResultResponse(newRequest.id, {
          sessionId: "session-1",
          _meta: { "pi-nest/project_id": "p1" },
        }),
      );
      expect(result(await ui.next(isResponse(11)))).toMatchObject({
        sessionId: "session-1",
      });

      ui.send(jsonRpcRequest(12, "session/list", {}));
      expect(result(await ui.next(isResponse(12)))).toMatchObject({
        sessions: [
          expect.objectContaining({
            sessionId: "session-1",
            cwd: "/work",
          }),
        ],
      });

      ui.send(
        jsonRpcRequest(13, "session/load", {
          sessionId: "session-1",
          cwd: "/work",
          mcpServers: [],
        }),
      );
      const loadRequest = await node.next(isRequest("session/load"));
      if (!("id" in loadRequest) || !("method" in loadRequest)) {
        throw new Error("session/load must be a request");
      }
      expect(loadRequest.params).toMatchObject({
        sessionId: "session-1",
        _meta: { "pi-nest/generation": 1 },
      });
      node.send(jsonRpcResultResponse(loadRequest.id, {}));
      expect(await ui.next(isResponse(13))).toMatchObject({
        result: {},
      });

      ui.send(
        jsonRpcRequest(14, "session/prompt", {
          sessionId: "session-1",
          prompt: [{ type: "text", text: "work" }],
        }),
      );
      const promptRequest = await node.next(isRequest("session/prompt"));
      if (!("id" in promptRequest)) {
        throw new Error("session/prompt must be a request");
      }
      await new Promise((resolve) => setTimeout(resolve, 150));
      node.send(
        jsonRpcResultResponse(promptRequest.id, { stopReason: "end_turn" }),
      );
      expect(result(await ui.next(isResponse(14)))).toEqual({
        stopReason: "end_turn",
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("takes over a node by epoch and rejects stale registrations", async () => {
    testHub = await startTestHub({
      heartbeatIntervalMs: 30,
      heartbeatTimeoutMs: 500,
    });
    const first = await TestWebSocketClient.connect(testHub.wsUrl);
    const second = await TestWebSocketClient.connect(testHub.wsUrl);
    const stale = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      await register(first, 1, { node_id: "node-a", epoch: 1 });
      await register(second, 1, { node_id: "node-a", epoch: 2 });
      await first.waitClosed();

      second.send(
        jsonRpcRequest(2, ACP_EXTENSION_METHODS.nodesHeartbeat, {
          node_id: "node-a",
          epoch: 2,
        }),
      );
      expect(result(await second.next(isResponse(2)))).toMatchObject({
        online: true,
      });

      const staleResult = await register(stale, 1, {
        node_id: "node-a",
        epoch: 1,
      });
      expect(staleResult).toMatchObject({
        error: { code: -32013 },
      });
    } finally {
      await stale.close();
      await second.close();
    }
  });

  it("fences session ownership by generation", async () => {
    testHub = await startTestHub();
    const nodeA = await TestWebSocketClient.connect(testHub.wsUrl);
    const nodeB = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      await register(nodeA, 1, {
        node_id: "node-a",
        epoch: 1,
        projects: [{ project_id: "p1", local_path: "/work" }],
      });
      await register(nodeB, 1, {
        node_id: "node-b",
        epoch: 1,
        projects: [{ project_id: "p1", local_path: "/work-b" }],
      });

      ui.send(
        jsonRpcRequest(10, "session/new", { cwd: "/work", mcpServers: [] }),
      );
      const newRequest = await nodeA.next(isRequest("session/new"));
      if (!("id" in newRequest)) {
        throw new Error("session/new must be a request");
      }
      nodeA.send(
        jsonRpcResultResponse(newRequest.id, { sessionId: "session-1" }),
      );
      await ui.next(isResponse(10));

      nodeB.send(
        jsonRpcRequest(11, ACP_EXTENSION_METHODS.sessionsClaim, {
          session_id: "session-1",
          node_id: "node-b",
          expected_generation: 1,
        }),
      );
      expect(await nodeB.next(isResponse(11))).toMatchObject({
        error: { code: -32021 },
      });

      await nodeA.close();
      await new Promise((resolve) => setTimeout(resolve, 50));

      nodeB.send(
        jsonRpcRequest(12, ACP_EXTENSION_METHODS.sessionsClaim, {
          session_id: "session-1",
          node_id: "node-b",
          expected_generation: 1,
        }),
      );
      expect(result(await nodeB.next(isResponse(12)))).toMatchObject({
        generation: 2,
      });

      const event = (generation: number): CanonicalEvent =>
        createCanonicalEvent({
          session_id: "session-1",
          actor: "agent",
          kind: "entry",
          payload: {
            entry: {
              type: "message",
              id: "entry-1",
              parentId: null,
              timestamp: "2026-01-01T00:00:01.000Z",
              message: {
                role: "assistant",
                content: [{ type: "text", text: "ok" }],
                timestamp: 1,
              },
            },
            blob: null,
            text: "ok",
            entry_id: "entry-1",
            entry_type: "message",
            parent_id: null,
            timestamp: "2026-01-01T00:00:01.000Z",
            evidence: [],
          },
          meta: {
            node_id: "node-b",
            host_os: "linux",
            project_id: "p1",
            git_head: null,
            generation,
          },
          ts: "2026-01-01T00:00:01.000Z",
        });

      await expect(
        testHub.hub.appendEvent(event(1), { nodeId: "node-b" }),
      ).rejects.toThrow();
      await expect(
        testHub.hub.appendEvent(event(2), { nodeId: "node-b" }),
      ).resolves.toBeDefined();
    } finally {
      await ui.close();
      await nodeB.close();
    }
  });

  it("enforces scopes and node-bound event identity", async () => {
    testHub = await startTestHub({
      tokens: [
        { token: "read", subject: "reader", scopes: ["hub:read"] },
        {
          token: "node-a",
          subject: "node-a",
          scopes: ["hub:node"],
          node_id: "node-a",
        },
        {
          token: "node-b",
          subject: "node-b",
          scopes: ["hub:node"],
          node_id: "node-b",
        },
        {
          token: "admin",
          subject: "admin",
          scopes: ["hub:read", "hub:write", "hub:node", "hub:ui"],
        },
      ],
    });

    const denied = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      token: "read",
      body: { invalid: true },
    });
    expect(denied.status).toBe(403);

    const event = createCanonicalEvent({
      session_id: "session-1",
      actor: "system",
      kind: "session_meta",
      payload: {
        cwd: "/work",
        title: null,
        git_branch: null,
        generation: 1,
      },
      meta: {
        node_id: "node-a",
        host_os: "linux",
        project_id: null,
        git_head: null,
        generation: 1,
      },
    });
    const wrongNode = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      token: "node-b",
      body: event,
    });
    expect(wrongNode.status).toBe(400);

    const accepted = await httpJson(testHub.baseUrl, "/api/events", {
      method: "POST",
      token: "node-a",
      body: event,
    });
    expect(accepted.status).toBe(201);

    const node = await TestWebSocketClient.connect(
      testHub.wsUrl,
      "node-a",
    );
    try {
      await register(node, 1, { node_id: "node-a", epoch: 5 });
      expect(testHub.hub.nodes.epochOf("node-a")).toBe(5);
      const epochEvent = createCanonicalEvent({
        session_id: "session-2",
        actor: "system",
        kind: "session_meta",
        payload: {
          cwd: "/work",
          title: null,
          git_branch: null,
          generation: 1,
        },
        meta: {
          node_id: "node-a",
          host_os: "linux",
          project_id: null,
          git_head: null,
          generation: 1,
        },
      });
      const staleEpoch = await fetch(`${testHub.baseUrl}/api/events`, {
        method: "POST",
        headers: {
          Authorization: "Bearer node-a",
          "Content-Type": "application/json",
          "X-PiNest-Node-Epoch": "4",
        },
        body: JSON.stringify(epochEvent),
      });
      expect(staleEpoch.status).toBe(409);
      const currentEpoch = await fetch(`${testHub.baseUrl}/api/events`, {
        method: "POST",
        headers: {
          Authorization: "Bearer node-a",
          "Content-Type": "application/json",
          "X-PiNest-Node-Epoch": "5",
        },
        body: JSON.stringify(epochEvent),
      });
      expect(currentEpoch.status).toBe(201);
    } finally {
      await node.close();
    }

    const blob = Buffer.from("payload", "utf8");
    const put = await fetch(
      `${testHub.baseUrl}/api/blobs/events%2Fsession-1%2Fpayload.txt`,
      {
        method: "PUT",
        headers: {
          Authorization: "Bearer admin",
          "Content-Type": "text/plain",
        },
        body: blob,
      },
    );
    expect(put.status).toBe(201);
    const get = await fetch(
      `${testHub.baseUrl}/api/blobs/events%2Fsession-1%2Fpayload.txt`,
      { headers: { Authorization: "Bearer node-a" } },
    );
    expect(get.status).toBe(200);
    expect(Buffer.from(await get.arrayBuffer()).toString("utf8")).toBe(
      "payload",
    );
  });
});

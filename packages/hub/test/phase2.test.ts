import { afterEach, describe, expect, it } from "vitest";
import {
  PROTOCOL_METHODS,
  PROTOCOL_VERSION,
  createCanonicalEvent,
  jsonRpcRequest,
  jsonRpcResultResponse,
  type AnyMessage,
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
    jsonRpcRequest(id, PROTOCOL_METHODS.nodeRegister, {
      host_os: "linux",
      projects: params.projects ?? [],
      ...params,
    }),
  );
  return node.next(isResponse(id));
}

describe("Hub internal protocol, epoch fencing, and scopes", () => {
  it("serves hub.hello, sessions.create, sessions.list, and long prompts without timing out", async () => {
    testHub = await startTestHub({ nodeRequestTimeoutMs: 50 });
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      await register(node, 1, {
        node_id: "node-a",
        epoch: 1,
        projects: [{ project_id: "p1", local_path: "/work" }],
      });

      ui.send(jsonRpcRequest(10, PROTOCOL_METHODS.hubHello, {}));
      expect(result(await ui.next(isResponse(10)))).toMatchObject({
        protocol_version: PROTOCOL_VERSION,
      });

      ui.send(
        jsonRpcRequest(11, PROTOCOL_METHODS.sessionsCreate, {
          node_id: "node-a",
          harness: "dsh",
          local_path: "/work",
        }),
      );
      const createReq = await node.next(
        isRequest(PROTOCOL_METHODS.agentSessionCreate),
      );
      if (!("id" in createReq)) {
        throw new Error("agent.session.create must be a request");
      }
      node.send(
        jsonRpcResultResponse(createReq.id, {
          session_id: "session-1",
          harness: "dsh",
          project_id: "p1",
          cwd: "/work",
        }),
      );
      expect(result(await ui.next(isResponse(11)))).toMatchObject({
        session_id: "session-1",
        harness: "dsh",
        project_id: "p1",
      });

      ui.send(jsonRpcRequest(12, PROTOCOL_METHODS.sessionsList, {}));
      expect(result(await ui.next(isResponse(12)))).toMatchObject({
        sessions: [
          expect.objectContaining({
            session_id: "session-1",
            harness: "dsh",
          }),
        ],
      });

      ui.send(
        jsonRpcRequest(14, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-1",
          blocks: [{ type: "text", text: "work" }],
        }),
      );
      const promptReq = await node.next(
        isRequest(PROTOCOL_METHODS.agentSessionPrompt),
      );
      if (!("id" in promptReq)) {
        throw new Error("agent.session.prompt must be a request");
      }
      // Prompts have no short RPC timeout — wait longer than nodeRequestTimeoutMs.
      await new Promise((resolve) => setTimeout(resolve, 150));
      node.send(
        jsonRpcResultResponse(promptReq.id, { stop_reason: "end_turn" }),
      );
      expect(result(await ui.next(isResponse(14)))).toEqual({
        stop_reason: "end_turn",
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
        jsonRpcRequest(2, PROTOCOL_METHODS.nodeHeartbeat, {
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
        harness: "pi",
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

    const node = await TestWebSocketClient.connect(testHub.wsUrl, "node-a");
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
          harness: "pi",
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

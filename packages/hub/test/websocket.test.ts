import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  PROTOCOL_METHODS,
  jsonRpcNotification,
  jsonRpcRequest,
  jsonRpcResultResponse,
  type AnyMessage,
} from "@pi-nest/shared";
import { makeEvent, timestamp } from "./support/events.js";
import {
  TestWebSocketClient,
  expectWebSocketRejected,
  startTestHub,
  type TestHub,
} from "./support/server.js";

let testHub: TestHub;

beforeEach(async () => {
  testHub = await startTestHub();
});

afterEach(async () => {
  await testHub.close();
});

function isResponseWithId(id: number) {
  return (message: AnyMessage): boolean =>
    "id" in message && message.id === id;
}

function isNotification(method: string) {
  return (message: AnyMessage): boolean =>
    "method" in message && message.method === method;
}

function isNodeRequest(method: string) {
  return (message: AnyMessage): boolean =>
    "method" in message && "id" in message && message.method === method;
}

function resultOf(message: AnyMessage): unknown {
  if (!("result" in message) || message.result === undefined) {
    throw new Error(
      `Expected a result response, got ${JSON.stringify(message)}`,
    );
  }
  return message.result;
}

function eventIdOfNotification(message: AnyMessage): string {
  const params = (message as { params?: { event?: { event_id?: string } } })
    .params;
  if (params?.event?.event_id === undefined) {
    throw new Error("Notification does not carry an event id");
  }
  return params.event.event_id;
}

describe("WebSocket transport", () => {
  it("rejects missing and invalid bearer tokens during upgrade", async () => {
    expect(await expectWebSocketRejected(testHub.wsUrl, null)).toBe(401);
    expect(await expectWebSocketRejected(testHub.wsUrl, "wrong")).toBe(401);
  });

  it("lists online nodes to an authenticated UI", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          projects: [{ project_id: "p1", local_path: "/work" }],
        }),
      );
      expect(resultOf(await node.next(isResponseWithId(1)))).toMatchObject({
        node_id: "node-a",
      });

      ui.send(jsonRpcRequest(10, PROTOCOL_METHODS.nodesList));
      const result = resultOf(await ui.next(isResponseWithId(10))) as {
        nodes: Array<{ node_id: string; online: boolean }>;
      };
      expect(result.nodes).toEqual([
        expect.objectContaining({ node_id: "node-a", online: true }),
      ]);
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("catches up after_event_id without gaps and fans out live events to N readers", async () => {
    const first = makeEvent({ ts: timestamp(0), text: "one" });
    const second = makeEvent({ ts: timestamp(1), text: "two" });
    const third = makeEvent({ ts: timestamp(2), text: "three" });
    await testHub.hub.appendEvent(first);
    await testHub.hub.appendEvent(second);
    await testHub.hub.appendEvent(third);

    const readerOne = await TestWebSocketClient.connect(testHub.wsUrl);
    const readerTwo = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      readerOne.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.sessionsSubscribe, {
          session_id: "session-1",
          after_event_id: second.event_id,
        }),
      );
      readerTwo.send(
        jsonRpcRequest(2, PROTOCOL_METHODS.sessionsSubscribe, {
          session_id: "session-1",
        }),
      );

      expect(resultOf(await readerOne.next(isResponseWithId(1)))).toMatchObject(
        {
          session_id: "session-1",
          after_event_id: second.event_id,
        },
      );
      expect(resultOf(await readerTwo.next(isResponseWithId(2)))).toMatchObject(
        {
          session_id: "session-1",
          after_event_id: null,
        },
      );

      expect(
        eventIdOfNotification(
          await readerOne.next(isNotification(PROTOCOL_METHODS.hubEvent)),
        ),
      ).toBe(third.event_id);

      const readerTwoEventIds: string[] = [];
      for (let index = 0; index < 3; index += 1) {
        readerTwoEventIds.push(
          eventIdOfNotification(
            await readerTwo.next(isNotification(PROTOCOL_METHODS.hubEvent)),
          ),
        );
      }
      expect(readerTwoEventIds).toEqual([
        first.event_id,
        second.event_id,
        third.event_id,
      ]);

      const fourth = makeEvent({ ts: timestamp(3), text: "four" });
      await testHub.hub.appendEvent(fourth);

      expect(
        eventIdOfNotification(
          await readerOne.next(isNotification(PROTOCOL_METHODS.hubEvent)),
        ),
      ).toBe(fourth.event_id);
      expect(
        eventIdOfNotification(
          await readerTwo.next(isNotification(PROTOCOL_METHODS.hubEvent)),
        ),
      ).toBe(fourth.event_id);
    } finally {
      await readerTwo.close();
      await readerOne.close();
    }
  });

  it("fails a second prompt immediately, then allows it after the writer releases", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const uiOne = await TestWebSocketClient.connect(testHub.wsUrl);
    const uiTwo = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          projects: [{ project_id: "p1", local_path: "/work" }],
        }),
      );
      await node.next(isResponseWithId(1));

      uiOne.send(
        jsonRpcRequest(10, PROTOCOL_METHODS.sessionsCreate, {
          node_id: "node-a",
          local_path: "/work",
        }),
      );
      const createReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionCreate),
      );
      if (!("id" in createReq)) {
        throw new Error("agent.session.create must be a request");
      }
      node.send(
        jsonRpcResultResponse(createReq.id, {
          session_id: "session-x",
          project_id: "p1",
          cwd: "/work",
        }),
      );
      expect(resultOf(await uiOne.next(isResponseWithId(10)))).toMatchObject({
        session_id: "session-x",
        node_id: "node-a",
        project_id: "p1",
      });

      uiOne.send(
        jsonRpcRequest(11, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-x",
          blocks: [{ type: "text", text: "first" }],
        }),
      );
      const firstPrompt = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionPrompt),
      );
      if (!("id" in firstPrompt)) {
        throw new Error("agent.session.prompt must be a request");
      }

      uiTwo.send(
        jsonRpcRequest(21, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-x",
          blocks: [{ type: "text", text: "second" }],
        }),
      );
      expect(await uiTwo.next(isResponseWithId(21))).toMatchObject({
        error: { code: -32010 },
      });

      node.send(
        jsonRpcResultResponse(firstPrompt.id, { stop_reason: "end_turn" }),
      );
      expect(resultOf(await uiOne.next(isResponseWithId(11)))).toMatchObject({
        stop_reason: "end_turn",
      });

      uiTwo.send(
        jsonRpcRequest(22, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-x",
          blocks: [{ type: "text", text: "retry" }],
        }),
      );
      const secondPrompt = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionPrompt),
      );
      if (!("id" in secondPrompt)) {
        throw new Error("agent.session.prompt must be a request");
      }
      node.send(
        jsonRpcResultResponse(secondPrompt.id, { stop_reason: "end_turn" }),
      );
      expect(resultOf(await uiTwo.next(isResponseWithId(22)))).toMatchObject({
        stop_reason: "end_turn",
      });
    } finally {
      await uiTwo.close();
      await uiOne.close();
      await node.close();
    }
  });

  it("relays permission approvals between UI and Node", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      // Create a session and emit a permission request from Node to UI.
      ui.send(
        jsonRpcRequest(11, PROTOCOL_METHODS.sessionsCreate, {
          node_id: "node-a",
          local_path: "/work",
        }),
      );
      const createReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionCreate),
      );
      if (!("id" in createReq)) throw new Error("expected create request");
      node.send(
        jsonRpcResultResponse(createReq.id, {
          session_id: "sess-perm",
          project_id: null,
          cwd: "/work",
        }),
      );
      await ui.next(isResponseWithId(11));

      node.send(
        jsonRpcNotification(PROTOCOL_METHODS.sessionPermissionRequested, {
          session_id: "sess-perm",
          request_id: "perm-1",
          tool_name: "bash",
          title: "rm -rf /tmp/foo",
          options: [
            { option_id: "allow_once", name: "Allow once", kind: "allow_once" },
            { option_id: "reject_once", name: "Reject", kind: "reject_once" },
          ],
        }),
      );
      const permNotif = await ui.next(
        isNotification(PROTOCOL_METHODS.sessionPermissionRequested),
      );
      expect(permNotif).toMatchObject({
        params: { session_id: "sess-perm", request_id: "perm-1" },
      });

      ui.send(
        jsonRpcRequest(12, PROTOCOL_METHODS.permissionsRespond, {
          session_id: "sess-perm",
          request_id: "perm-1",
          decision: "allow_once",
        }),
      );
      const permReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentPermissionRespond),
      );
      if (!("id" in permReq)) throw new Error("expected permission respond");
      node.send(jsonRpcResultResponse(permReq.id, { ok: true }));
      expect(resultOf(await ui.next(isResponseWithId(12)))).toEqual({
        ok: true,
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("relays node model listing and default saves to the addressed node", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      ui.send(
        jsonRpcRequest(10, PROTOCOL_METHODS.nodesModels, {
          node_id: "node-a",
        }),
      );
      const modelsReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentNodeModels),
      );
      if (!("id" in modelsReq) || !("method" in modelsReq)) {
        throw new Error("expected model listing");
      }
      expect(modelsReq.params).toEqual({});
      node.send(
        jsonRpcResultResponse(modelsReq.id, {
          models: [
            {
              provider: "anthropic",
              id: "claude-haiku-5-5",
              name: "Claude Haiku 5.5",
              reasoning: true,
              thinking_levels: ["off", "high"],
              auth: { configured: true, source: "stored" },
            },
          ],
          providers: [
            {
              id: "anthropic",
              name: "Anthropic",
              auth: { configured: true, source: "stored" },
              login_methods: ["api_key"],
            },
          ],
          defaults: {
            provider: "anthropic",
            model: "claude-haiku-5-5",
            thinking_level: "high",
          },
        }),
      );
      expect(resultOf(await ui.next(isResponseWithId(10)))).toMatchObject({
        models: [{ provider: "anthropic", id: "claude-haiku-5-5" }],
        defaults: { provider: "anthropic", model: "claude-haiku-5-5" },
      });

      ui.send(
        jsonRpcRequest(11, PROTOCOL_METHODS.nodesSetDefaults, {
          node_id: "node-a",
          model: "anthropic/claude-haiku-5-5",
          thinking_level: "high",
        }),
      );
      const defaultsReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentNodeSetDefaults),
      );
      if (!("id" in defaultsReq) || !("method" in defaultsReq)) {
        throw new Error("expected default save");
      }
      expect(defaultsReq.params).toEqual({
        model: "anthropic/claude-haiku-5-5",
        thinking_level: "high",
      });
      node.send(
        jsonRpcResultResponse(defaultsReq.id, {
          provider: "anthropic",
          model: "claude-haiku-5-5",
          thinking_level: "high",
        }),
      );
      expect(resultOf(await ui.next(isResponseWithId(11)))).toEqual({
        provider: "anthropic",
        model: "claude-haiku-5-5",
        thinking_level: "high",
      });

      node.send(
        jsonRpcRequest(12, PROTOCOL_METHODS.nodesModels, {
          node_id: "node-a",
        }),
      );
      expect(await node.next(isResponseWithId(12))).toMatchObject({
        error: { code: -32602 },
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("tells every UI that a project was renamed", async () => {
    const project = await testHub.hub.createProject({ name: "repo" });
    const editor = await TestWebSocketClient.connect(testHub.wsUrl);
    const other = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      other.send(jsonRpcRequest(1, PROTOCOL_METHODS.hubHello));
      await other.next(isResponseWithId(1));

      editor.send(
        jsonRpcRequest(2, PROTOCOL_METHODS.projectsSetName, {
          project_id: project.project_id,
          name: "Website",
        }),
      );
      expect(resultOf(await editor.next(isResponseWithId(2)))).toEqual({ ok: true });
      await other.next(isNotification(PROTOCOL_METHODS.hubProjectsChanged));
      expect(await testHub.hub.getProject(project.project_id)).toMatchObject({
        name: "Website",
      });
    } finally {
      await other.close();
      await editor.close();
    }
  });

  it("publishes node runtime config via node.status", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 3,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      node.send(
        jsonRpcRequest(2, PROTOCOL_METHODS.nodeStatus, {
          node_id: "node-a",
          epoch: 3,
          projects: [{ project_id: "p1", local_path: "/work" }],
          config: {
            approval_mode: "auto_safe",
            guard_allow: [],
          },
        }),
      );
      resultOf(await node.next(isResponseWithId(2)));

      ui.send(jsonRpcRequest(10, PROTOCOL_METHODS.nodesList));
      const result = resultOf(await ui.next(isResponseWithId(10))) as {
        nodes: Array<Record<string, unknown>>;
      };
      expect(result.nodes[0]).toMatchObject({
        node_id: "node-a",
        epoch: 3,
        projects: [{ project_id: "p1", local_path: "/work" }],
        config: expect.objectContaining({ approval_mode: "auto_safe" }),
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("stops waiting for an approval once its turn has ended", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a", host_os: "linux", epoch: 1, projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));
      await testHub.hub.registerSession({
        session_id: "session-1", node_id: "node-a", project_id: null,
        cwd: "/work", created_at: timestamp(0),
      });
      ui.send(
        jsonRpcRequest(10, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-1",
          blocks: [{ type: "text", text: "work" }],
        }),
      );
      const prompt = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionPrompt),
      );
      if (!("id" in prompt)) throw new Error("expected prompt request");
      node.send(
        jsonRpcNotification(PROTOCOL_METHODS.sessionPermissionRequested, {
          session_id: "session-1", request_id: "perm-1",
          tool_name: "bash", title: "bash", options: [],
        }),
      );
      await ui.next(isNotification(PROTOCOL_METHODS.sessionPermissionRequested));

      // A client that connected after the request can still answer it.
      ui.send(jsonRpcRequest(11, PROTOCOL_METHODS.permissionsList, {}));
      expect(resultOf(await ui.next(isResponseWithId(11)))).toMatchObject({
        permissions: [{ session_id: "session-1", request_id: "perm-1" }],
      });

      node.send(jsonRpcResultResponse(prompt.id, { stop_reason: "other" }));
      await ui.next(isResponseWithId(10));
      ui.send(jsonRpcRequest(12, PROTOCOL_METHODS.permissionsList, {}));
      expect(resultOf(await ui.next(isResponseWithId(12)))).toEqual({
        permissions: [],
      });
      expect((await testHub.hub.listSessions())[0]?.status).toBe("idle");
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("lets a UI subscribe to a session again after leaving it", async () => {
    await testHub.hub.appendEvent(makeEvent({ ts: timestamp(0), text: "one" }));
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      const target = { session_id: "session-1" };
      ui.send(jsonRpcRequest(1, PROTOCOL_METHODS.sessionsSubscribe, target));
      resultOf(await ui.next(isResponseWithId(1)));
      ui.send(jsonRpcRequest(2, PROTOCOL_METHODS.sessionsUnsubscribe, target));
      resultOf(await ui.next(isResponseWithId(2)));
      expect(testHub.hub.stream.subscriberCount("session-1")).toBe(0);
      ui.send(jsonRpcRequest(3, PROTOCOL_METHODS.sessionsSubscribe, target));
      resultOf(await ui.next(isResponseWithId(3)));
      expect(testHub.hub.stream.subscriberCount("session-1")).toBe(1);
    } finally {
      await ui.close();
    }
  });

  it("keeps a session on the node that created it across node reconnects", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    let reconnected = null as TestWebSocketClient | null;
    try {
      node.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      ui.send(
        jsonRpcRequest(10, PROTOCOL_METHODS.sessionsCreate, {
          node_id: "node-a",
        }),
      );
      const createReq = await node.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionCreate),
      );
      if (!("id" in createReq)) throw new Error("expected create request");
      node.send(
        jsonRpcResultResponse(createReq.id, {
          session_id: "session-owned",
          project_id: null,
          cwd: "/work",
        }),
      );
      resultOf(await ui.next(isResponseWithId(10)));

      await node.close();
      reconnected = await TestWebSocketClient.connect(testHub.wsUrl);
      reconnected.send(
        jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 2,
          projects: [],
        }),
      );
      resultOf(await reconnected.next(isResponseWithId(1)));

      ui.send(
        jsonRpcRequest(11, PROTOCOL_METHODS.sessionsPrompt, {
          session_id: "session-owned",
          blocks: [{ type: "text", text: "continue" }],
        }),
      );
      const promptReq = await reconnected.next(
        isNodeRequest(PROTOCOL_METHODS.agentSessionPrompt),
      );
      if (!("id" in promptReq)) throw new Error("expected prompt request");
      reconnected.send(
        jsonRpcResultResponse(promptReq.id, { stop_reason: "end_turn" }),
      );
      expect(resultOf(await ui.next(isResponseWithId(11)))).toEqual({
        stop_reason: "end_turn",
      });
    } finally {
      await ui.close();
      await node.close();
      await reconnected?.close();
    }
  });
  it("derives node identity from the bound connection for every node-scoped operation", async () => {
    await testHub.close();
    testHub = await startTestHub({
      tokens: [
        { token: "node-a", subject: "a", scopes: ["hub:node"], node_id: "node-a" },
        { token: "node-b", subject: "b", scopes: ["hub:node"], node_id: "node-b" },
      ],
    });
    const nodeA = await TestWebSocketClient.connect(testHub.wsUrl, "node-a");
    const nodeB = await TestWebSocketClient.connect(testHub.wsUrl, "node-b");
    try {
      nodeA.send(jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
        node_id: "node-a", host_os: "linux", epoch: 1, projects: [],
      }));
      resultOf(await nodeA.next(isResponseWithId(1)));
      nodeB.send(jsonRpcRequest(1, PROTOCOL_METHODS.nodeRegister, {
        node_id: "node-b", host_os: "linux", epoch: 1, projects: [],
      }));
      resultOf(await nodeB.next(isResponseWithId(1)));

      nodeA.send(jsonRpcRequest(2, PROTOCOL_METHODS.nodeHeartbeat, {
        node_id: "node-b", epoch: 1,
      }));
      const heartbeat = await nodeA.next(isResponseWithId(2));
      expect(heartbeat).toMatchObject({ error: { code: -32003 } });
      expect(testHub.hub.nodes.isOnline("node-b")).toBe(true);

      nodeA.send(jsonRpcRequest(3, PROTOCOL_METHODS.nodeStatus, {
        node_id: "node-b", epoch: 1, projects: [], config: { approval_mode: "allow_all", guard_allow: [] },
      }));
      const status = await nodeA.next(isResponseWithId(3));
      expect(status).toMatchObject({ error: { code: -32003 } });

      await testHub.hub.registerSession({
        session_id: "owned-by-b",
        node_id: "node-b",
        project_id: null,
        cwd: "/work",
        created_at: timestamp(0),
      });
      nodeA.send(jsonRpcNotification(PROTOCOL_METHODS.sessionPermissionRequested, {
        session_id: "owned-by-b",
        request_id: "forged",
        tool_name: "bash",
        title: "forged",
        options: [],
      }));
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(testHub.hub.hasPendingPermission("owned-by-b")).toBe(false);
    } finally {
      await nodeA.close();
      await nodeB.close();
    }
  });

});

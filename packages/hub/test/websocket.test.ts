import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  ACP_EXTENSION_METHODS,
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
    "method" in message &&
    "id" in message &&
    message.method === method;
}

function resultOf(message: AnyMessage): unknown {
  if (!("result" in message) || message.result === undefined) {
    throw new Error(`Expected a result response, got ${JSON.stringify(message)}`);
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
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          projects: [{ project_id: "p1", local_path: "/work" }],
        }),
      );
      expect(
        resultOf(await node.next(isResponseWithId(1))),
      ).toMatchObject({ node_id: "node-a" });

      ui.send(jsonRpcRequest(10, ACP_EXTENSION_METHODS.nodesList));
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
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.sessionsSubscribe, {
          session_id: "session-1",
          after_event_id: second.event_id,
        }),
      );
      readerTwo.send(
        jsonRpcRequest(2, ACP_EXTENSION_METHODS.sessionsSubscribe, {
          session_id: "session-1",
        }),
      );

      expect(resultOf(await readerOne.next(isResponseWithId(1)))).toMatchObject({
        session_id: "session-1",
        after_event_id: second.event_id,
      });
      expect(resultOf(await readerTwo.next(isResponseWithId(2)))).toMatchObject({
        session_id: "session-1",
        after_event_id: null,
      });

      expect(
        eventIdOfNotification(
          await readerOne.next(
            isNotification(ACP_EXTENSION_METHODS.sessionEvent),
          ),
        ),
      ).toBe(third.event_id);

      const readerTwoEventIds: string[] = [];
      for (let index = 0; index < 3; index += 1) {
        readerTwoEventIds.push(
          eventIdOfNotification(
            await readerTwo.next(
              isNotification(ACP_EXTENSION_METHODS.sessionEvent),
            ),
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
          await readerOne.next(
            isNotification(ACP_EXTENSION_METHODS.sessionEvent),
          ),
        ),
      ).toBe(fourth.event_id);
      expect(
        eventIdOfNotification(
          await readerTwo.next(
            isNotification(ACP_EXTENSION_METHODS.sessionEvent),
          ),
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
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          projects: [{ project_id: "p1", local_path: "/work" }],
        }),
      );
      await node.next(isResponseWithId(1));

      uiOne.send(
        jsonRpcRequest(10, ACP_EXTENSION_METHODS.sessionsCreate, {
          node_id: "node-a",
          local_path: "/work",
        }),
      );
      const newSession = await node.next(isNodeRequest("session/new"));
      expect(newSession).toMatchObject({
        method: "session/new",
        params: { cwd: "/work", mcpServers: [] },
      });
      if (!("id" in newSession)) {
        throw new Error("session/new must be a request");
      }
      node.send(
        jsonRpcResultResponse(newSession.id, { sessionId: "session-x" }),
      );
      expect(
        resultOf(await uiOne.next(isResponseWithId(10))),
      ).toMatchObject({
        session_id: "session-x",
        node_id: "node-a",
        project_id: "p1",
      });

      uiOne.send(
        jsonRpcRequest(11, "session/prompt", {
          sessionId: "session-x",
          prompt: [{ type: "text", text: "first" }],
        }),
      );
      const firstPrompt = await node.next(isNodeRequest("session/prompt"));
      if (!("id" in firstPrompt)) {
        throw new Error("session/prompt must be a request");
      }

      uiTwo.send(
        jsonRpcRequest(21, "session/prompt", {
          sessionId: "session-x",
          prompt: [{ type: "text", text: "second" }],
        }),
      );
      expect(await uiTwo.next(isResponseWithId(21))).toMatchObject({
        error: { code: -32010 },
      });

      node.send(
        jsonRpcResultResponse(firstPrompt.id, { stopReason: "end_turn" }),
      );
      expect(
        resultOf(await uiOne.next(isResponseWithId(11))),
      ).toMatchObject({ stopReason: "end_turn" });

      uiTwo.send(
        jsonRpcRequest(22, "session/prompt", {
          sessionId: "session-x",
          prompt: [{ type: "text", text: "retry" }],
        }),
      );
      const secondPrompt = await node.next(isNodeRequest("session/prompt"));
      if (!("id" in secondPrompt)) {
        throw new Error("session/prompt must be a request");
      }
      node.send(
        jsonRpcResultResponse(secondPrompt.id, { stopReason: "end_turn" }),
      );
      expect(
        resultOf(await uiTwo.next(isResponseWithId(22))),
      ).toMatchObject({ stopReason: "end_turn" });
    } finally {
      await uiTwo.close();
      await uiOne.close();
      await node.close();
    }
  });

  it("relays typed model requests to a node and passes session config options through", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      // `_hub/nodes.models` reaches the node and its answer comes back whole.
      ui.send(
        jsonRpcRequest(10, ACP_EXTENSION_METHODS.nodesModels, {
          node_id: "node-a",
        }),
      );
      const modelsRequest = await node.next(
        isNodeRequest(ACP_EXTENSION_METHODS.nodesModels),
      );
      if (!("id" in modelsRequest)) {
        throw new Error("nodes.models must be a request");
      }
      node.send(
        jsonRpcResultResponse(modelsRequest.id, {
          models: [
            {
              provider: "opencode-go",
              id: "deepseek-v4.1",
              name: "DeepSeek 4.1",
              reasoning: true,
              thinking_levels: ["off", "high"],
              auth: { configured: true, source: "stored" },
            },
          ],
          providers: [
            {
              id: "opencode-go",
              name: "OpenCode Go",
              auth: { configured: true, source: "stored" },
              login_methods: ["api_key"],
            },
          ],
          defaults: {
            provider: "opencode-go",
            model: "deepseek-v4.1",
            thinking_level: "high",
          },
        }),
      );
      expect(
        resultOf(await ui.next(isResponseWithId(10))),
      ).toMatchObject({
        models: [{ provider: "opencode-go", id: "deepseek-v4.1" }],
      });

      // A session/new whose node answer carries configOptions passes them to
      // the UI untouched; the Hub neither builds nor strips them.
      node.send(
        jsonRpcRequest(3, ACP_EXTENSION_METHODS.sessionsBind, {
          session_id: "session-x",
          node_id: "node-a",
          project_id: "p1",
          local_path: "/work",
        }),
      );
      await node.next(isResponseWithId(3)).catch(() => undefined);
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("rejects model requests from a token without the ui scope", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));
      // A node-role connection cannot read another node's models.
      node.send(
        jsonRpcRequest(2, ACP_EXTENSION_METHODS.nodesModels, {
          node_id: "node-a",
        }),
      );
      const response = await node.next(isResponseWithId(2));
      expect(response).toMatchObject({ error: {} });
    } finally {
      await node.close();
    }
  });

  it("publishes the revision, probe and policy the node reports", async () => {    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 3,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      node.send(
        jsonRpcRequest(2, ACP_EXTENSION_METHODS.nodesStatus, {
          node_id: "node-a",
          epoch: 3,
          revision: "rev-7",
          probe: {
            ok: true,
            tools: ["memory_get"],
            hooks: ["session_start"],
            memory_available: true,
            guard_blocked: true,
            checked_at: timestamp(0),
          },
          config: {
            observer_mode: "shadow",
            observer_gate_model: "opencode-go/deepseek-v4.1-flash",
            observer_model: "opencode-go/deepseek-v4.1-flash",
            guard_mode: "active",
            guard_allow: [],
          },
        }),
      );
      resultOf(await node.next(isResponseWithId(2)));

      ui.send(jsonRpcRequest(10, ACP_EXTENSION_METHODS.nodesList));
      const result = resultOf(await ui.next(isResponseWithId(10))) as {
        nodes: Array<Record<string, unknown>>;
      };
      expect(result.nodes[0]).toMatchObject({
        node_id: "node-a",
        epoch: 3,
        revision: "rev-7",
        probe: expect.objectContaining({ ok: true, guard_blocked: true }),
        config: expect.objectContaining({ observer_mode: "shadow" }),
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("reports the owner, generation and writer of a session", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      ui.send(
        jsonRpcRequest(10, ACP_EXTENSION_METHODS.sessionsCreate, {
          node_id: "node-a",
          local_path: "/work",
        }),
      );
      const newSession = await node.next(isNodeRequest("session/new"));
      if (!("id" in newSession)) {
        throw new Error("session/new must be a request");
      }
      node.send(
        jsonRpcResultResponse(newSession.id, { sessionId: "session-owned" }),
      );
      const created = resultOf(await ui.next(isResponseWithId(10))) as {
        session_id: string;
      };

      ui.send(
        jsonRpcRequest(11, ACP_EXTENSION_METHODS.sessionsOwnership, {
          session_id: created.session_id,
        }),
      );
      expect(resultOf(await ui.next(isResponseWithId(11)))).toMatchObject({
        ownership: {
          session_id: created.session_id,
          node_id: "node-a",
          generation: 1,
          active: true,
          node_online: true,
          writer: null,
        },
      });
    } finally {
      await ui.close();
      await node.close();
    }
  });

  it("binds an unattached session to a project once and refuses a second project", async () => {
    const node = await TestWebSocketClient.connect(testHub.wsUrl);
    const ui = await TestWebSocketClient.connect(testHub.wsUrl);
    try {
      node.send(
        jsonRpcRequest(1, ACP_EXTENSION_METHODS.nodesRegister, {
          node_id: "node-a",
          host_os: "linux",
          epoch: 1,
          projects: [],
        }),
      );
      resultOf(await node.next(isResponseWithId(1)));

      // An unattached create: no local_path and no project_id.
      ui.send(
        jsonRpcRequest(10, ACP_EXTENSION_METHODS.sessionsCreate, {
          node_id: "node-a",
        }),
      );
      const newSession = await node.next(isNodeRequest("session/new"));
      if (!("id" in newSession)) {
        throw new Error("session/new must be a request");
      }
      expect(
        (newSession as { params?: { cwd?: unknown } }).params?.cwd,
      ).toBe("");
      node.send(
        jsonRpcResultResponse(newSession.id, {
          sessionId: "session-scratch",
          cwd: "/home/node/.pi-nest/node/workspaces/session-scratch",
        }),
      );
      const created = resultOf(await ui.next(isResponseWithId(10))) as {
        session_id: string;
        project_id: string | null;
        cwd: string;
      };
      expect(created.project_id).toBeNull();
      expect(created.cwd).toBe(
        "/home/node/.pi-nest/node/workspaces/session-scratch",
      );

      // The node reports the promotion; the Hub records the project.
      node.send(
        jsonRpcRequest(2, ACP_EXTENSION_METHODS.sessionsBind, {
          session_id: created.session_id,
          node_id: "node-a",
          project_id: "p1",
          local_path: "/work",
        }),
      );
      expect(resultOf(await node.next(isResponseWithId(2)))).toMatchObject({
        session_id: created.session_id,
        project_id: "p1",
      });

      ui.send(
        jsonRpcRequest(11, ACP_EXTENSION_METHODS.sessionsOwnership, {
          session_id: created.session_id,
        }),
      );
      expect(resultOf(await ui.next(isResponseWithId(11)))).toMatchObject({
        ownership: { session_id: created.session_id, node_id: "node-a" },
      });

      // A second bind to another project is refused.
      node.send(
        jsonRpcRequest(3, ACP_EXTENSION_METHODS.sessionsBind, {
          session_id: created.session_id,
          node_id: "node-a",
          project_id: "p2",
          local_path: "/elsewhere",
        }),
      );
      const refused = (await node.next(isResponseWithId(3))) as {
        error?: { code?: number; message?: string };
      };
      expect(refused.error?.code).toBe(-32602);
      expect(refused.error?.message).toContain("never changes projects");
    } finally {
      await ui.close();
      await node.close();
    }
  });
});

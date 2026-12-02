import { describe, expect, it } from "vitest";
import { jsonRpcRequest, type AnyMessage } from "@pi-nest/shared";
import { AcpBridge } from "../src/acp-bridge.js";
import type { SessionRuntime } from "../src/sessions.js";

function waitForResponse(
  messages: AnyMessage[],
  id: number,
  timeoutMs = 2000,
): Promise<AnyMessage> {
  return new Promise((resolve, reject) => {
    const started = Date.now();
    const poll = (): void => {
      const found = messages.find(
        (message) => "id" in message && message.id === id,
      );
      if (found !== undefined) {
        resolve(found);
        return;
      }
      if (Date.now() - started > timeoutMs) {
        reject(new Error(`Timed out waiting for response ${id}`));
        return;
      }
      setTimeout(poll, 5);
    };
    poll();
  });
}

function fakeRuntime(): SessionRuntime {
  const sourceInfo = { path: "/work/prompts/review.md", source: "local", scope: "project", origin: "top-level" };
  const agent = {
    subscribe() {
      return () => undefined;
    },
    messages: [],
    extensionRunner: {
      getRegisteredCommands() {
        return [
          {
            invocationName: "deploy",
            description: "Deploy the current project",
            sourceInfo,
          },
        ];
      },
    },
    promptTemplates: [
      { name: "review", description: "Review a change", sourceInfo },
    ],
    resourceLoader: {
      getSkills() {
        return {
          skills: [{ name: "triage", description: "Sort the inbox", sourceInfo }],
        };
      },
    },
  };
  return {
    async create() {
      return {
        sessionId: "session-1",
        cwd: "/work",
        projectId: null,
        generation: 1,
        agent,
        recorder: {},
        running: false,
      };
    },
    get() {
      return {
        sessionId: "session-1",
        cwd: "/work",
        projectId: null,
        generation: 1,
        agent,
        recorder: {},
        running: false,
      };
    },
    sessionConfigOptions() {
      return [];
    },
    async prompt() {
      return "end_turn";
    },
    async steer() {},
    async close() {},
    async cancel() {},
  } as unknown as SessionRuntime;
}

describe("AcpBridge", () => {
  it("answers session/new and session/prompt over the ACP stream", async () => {
    const bridge = new AcpBridge(fakeRuntime());
    const sent: AnyMessage[] = [];
    const attachment = bridge.attach((message) => sent.push(message));
    try {
      attachment.push(
        jsonRpcRequest(1, "session/new", {
          cwd: "/work",
          mcpServers: [],
        }),
      );
      expect(await waitForResponse(sent, 1)).toMatchObject({
        result: {
          sessionId: "session-1",
          availableCommands: [
            { name: "deploy", description: "Deploy the current project" },
            { name: "review", description: "Review a change" },
            { name: "skill:triage", description: "Sort the inbox" },
          ],
        },
      });

      attachment.push(
        jsonRpcRequest(2, "session/prompt", {
          sessionId: "session-1",
          prompt: [{ type: "text", text: "hello" }],
        }),
      );
      expect(await waitForResponse(sent, 2)).toMatchObject({
        result: { stopReason: "end_turn" },
      });
      expect(
        sent.find(
          (message) =>
            "method" in message &&
            message.method === "session/update" &&
            (message.params as { update?: { sessionUpdate?: string } } | undefined)
              ?.update?.sessionUpdate === "available_commands_update",
        ),
      ).toMatchObject({
        params: {
          sessionId: "session-1",
          update: {
            sessionUpdate: "available_commands_update",
            availableCommands: [
              { name: "deploy" },
              { name: "review" },
              { name: "skill:triage" },
            ],
          },
        },
      });

      attachment.push(
        jsonRpcRequest(3, "_session/steering", {
          session_id: "session-1",
          actor: "proxy",
          content: "continue",
          evidence: [],
        }),
      );
      expect(await waitForResponse(sent, 3)).toMatchObject({
        result: { accepted: true },
      });
    } finally {
      attachment.close();
    }
  });

  it("rejects MCP servers explicitly", async () => {
    const bridge = new AcpBridge(fakeRuntime());
    const sent: AnyMessage[] = [];
    const attachment = bridge.attach((message) => sent.push(message));
    try {
      attachment.push(
        jsonRpcRequest(1, "session/new", {
          cwd: "/work",
          mcpServers: [
            {
              name: "x",
              type: "http",
              url: "https://example.com",
              headers: [],
            },
          ],
        }),
      );
      expect(await waitForResponse(sent, 1)).toMatchObject({
        error: { code: -32602 },
      });
    } finally {
      attachment.close();
    }
  });
});

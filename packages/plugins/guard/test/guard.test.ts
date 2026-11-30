import { describe, expect, it } from "vitest";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import type {
  CanonicalEvent,
  GuardDecisionPayload,
  GuardDecisionSink,
} from "@pi-nest/shared";
import {
  createGuardExtension,
  type GuardExtensionOptions,
} from "../src/index.js";

interface CapturedHandler {
  event: string;
  handler: (event: unknown) => Promise<unknown> | unknown;
}

function compose(
  options: GuardExtensionOptions,
): CapturedHandler[] {
  const handlers: CapturedHandler[] = [];
  const pi = {
    on(event: string, handler: (event: unknown) => unknown) {
      handlers.push({ event, handler });
      return () => undefined;
    },
  };
  const factory = createGuardExtension(options);
  void factory(pi as unknown as ExtensionAPI);
  return handlers;
}

function toolCall(command: string, toolName = "bash"): unknown {
  return {
    type: "tool_call",
    toolName,
    toolCallId: "call-1",
    input: { command },
  };
}

function recordingSink(): {
  sink: GuardDecisionSink;
  recorded: GuardDecisionPayload[];
} {
  const recorded: GuardDecisionPayload[] = [];
  return {
    recorded,
    sink: {
      appendGuardDecision(payload: GuardDecisionPayload) {
        recorded.push(payload);
        return Promise.resolve({} as CanonicalEvent);
      },
    },
  };
}

describe("createGuardExtension", () => {
  it("blocks an unauthorized release command with a reason", async () => {
    const handlers = compose({ mode: "active", allow: [] });
    expect(handlers.map((handler) => handler.event)).toEqual(["tool_call"]);
    const result = await handlers[0]!.handler(
      toolCall("git push origin main"),
    );

    expect(result).toMatchObject({ block: true });
    expect((result as { reason: string }).reason).toContain("git.push");
    expect((result as { reason: string }).reason).toContain(
      "PI_NEST_NODE_GUARD_ALLOW",
    );
  });

  it("records an active block with the action, the call and the command", async () => {
    const { sink, recorded } = recordingSink();
    const handlers = compose({ mode: "active", allow: [], sink });
    await handlers[0]!.handler(toolCall("git push origin main"));

    expect(recorded).toEqual([
      {
        mode: "active",
        outcome: "block",
        action: "git.push",
        detail: expect.any(String),
        tool_name: "bash",
        tool_call_id: "call-1",
        command: "git push origin main",
      },
    ]);
  });

  it("records a shadow judgment without blocking and without an action", async () => {
    const { sink, recorded } = recordingSink();
    const handlers = compose({ mode: "shadow", allow: [], sink });

    expect(await handlers[0]!.handler(toolCall("sh -c 'git push'"))).toBe(
      undefined,
    );
    expect(recorded).toHaveLength(1);
    expect(recorded[0]).toMatchObject({
      mode: "shadow",
      outcome: "would_block",
      tool_name: "bash",
    });
    expect(recorded[0]?.action).toBeUndefined();
  });

  it("records nothing when the policy allows the command", async () => {
    const { sink, recorded } = recordingSink();
    const handlers = compose({ mode: "active", allow: ["git.push"], sink });
    await handlers[0]!.handler(toolCall("git push origin main"));
    expect(recorded).toEqual([]);
  });

  it("still blocks when the record cannot be written", async () => {
    const handlers = compose({
      mode: "active",
      allow: [],
      sink: {
        appendGuardDecision: () =>
          Promise.reject(new Error("hub down")),
      },
      logger: () => undefined,
    });
    const result = await handlers[0]!.handler(
      toolCall("git push origin main"),
    );
    expect(result).toMatchObject({ block: true });
  });

  it("blocks an unverifiable command", async () => {
    const handlers = compose({ mode: "active", allow: [] });
    const result = await handlers[0]!.handler(toolCall("sh -c 'git push'"));

    expect(result).toMatchObject({ block: true });
    expect((result as { reason: string }).reason).toContain(
      "sh is asked to run a command string",
    );
  });

  it("honors the allowlist", async () => {
    const handlers = compose({ mode: "active", allow: ["git.push"] });
    expect(
      await handlers[0]!.handler(toolCall("git push origin main")),
    ).toBeUndefined();
  });

  it("only logs in shadow mode", async () => {
    const logs: string[] = [];
    const handlers = compose({
      mode: "shadow",
      allow: [],
      logger: (message) => logs.push(message),
    });
    expect(await handlers[0]!.handler(toolCall("npm publish"))).toBeUndefined();
    expect(logs[0]).toContain("npm.publish");
  });

  it("applies to powershell and ignores other tools", async () => {
    const handlers = compose({ mode: "active", allow: [] });
    expect(
      await handlers[0]!.handler(
        toolCall("gh release create v1", "powershell"),
      ),
    ).toMatchObject({ block: true });
    expect(
      await handlers[0]!.handler(toolCall("git push", "read")),
    ).toBeUndefined();
  });
});

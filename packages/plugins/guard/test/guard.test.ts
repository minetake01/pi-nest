import { describe, expect, it } from "vitest";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import {
  createGuardExtension,
  type GuardExtensionOptions,
} from "../src/index.js";

interface CapturedHandler {
  event: string;
  handler: (event: unknown) => unknown;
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

describe("createGuardExtension", () => {
  it("blocks an unauthorized release command with a reason", () => {
    const handlers = compose({ mode: "active", allow: [] });
    expect(handlers.map((handler) => handler.event)).toEqual(["tool_call"]);
    const result = handlers[0]!.handler(toolCall("git push origin main"));

    expect(result).toMatchObject({ block: true });
    expect((result as { reason: string }).reason).toContain("git.push");
    expect((result as { reason: string }).reason).toContain(
      "PI_NEST_NODE_GUARD_ALLOW",
    );
  });

  it("blocks an unverifiable command", () => {
    const handlers = compose({ mode: "active", allow: [] });
    const result = handlers[0]!.handler(toolCall("sh -c 'git push'"));

    expect(result).toMatchObject({ block: true });
    expect((result as { reason: string }).reason).toContain(
      "sh is asked to run a command string",
    );
  });

  it("honors the allowlist", () => {
    const handlers = compose({ mode: "active", allow: ["git.push"] });
    expect(
      handlers[0]!.handler(toolCall("git push origin main")),
    ).toBeUndefined();
  });

  it("only logs in shadow mode", () => {
    const logs: string[] = [];
    const handlers = compose({
      mode: "shadow",
      allow: [],
      logger: (message) => logs.push(message),
    });
    expect(
      handlers[0]!.handler(toolCall("npm publish")),
    ).toBeUndefined();
    expect(logs[0]).toContain("npm.publish");
  });

  it("applies to powershell and ignores other tools", () => {
    const handlers = compose({ mode: "active", allow: [] });
    expect(
      handlers[0]!.handler(toolCall("gh release create v1", "powershell")),
    ).toMatchObject({ block: true });
    expect(
      handlers[0]!.handler(toolCall("git push", "read")),
    ).toBeUndefined();
  });
});

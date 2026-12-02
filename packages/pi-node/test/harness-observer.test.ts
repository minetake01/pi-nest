import { describe, expect, it } from "vitest";
import type { SessionPluginContext } from "@pi-nest/shared";
import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import {
  createHarnessExtension,
  harnessOptionsFor,
} from "../src/harness.js";

interface Recorded {
  hooks: string[];
  tools: string[];
}

function context(): SessionPluginContext {
  return {
    session_id: "session-1",
    cwd: () => "/workspace",
    project_id: () => null,
    generation: () => 1,
    git_head: () => null,
    reader: {
      async readEvents() {
        return [];
      },
      async searchEvents() {
        return [];
      },
      async listSessions() {
        return [];
      },
    } as never,
    memory: {
      async getGlobalCore() {
        return [];
      },
      async query() {
        return [];
      },
    } as never,
    proxy: {
      async appendProxyDecision() {
        throw new Error("no proxy writes in this test");
      },
      async appendNeedsHuman() {
        throw new Error("no proxy writes in this test");
      },
    },
    guard: null,
    current_event_id: () => null,
    steer: {
      async steer() {
        throw new Error("no steering in this test");
      },
    },
    notify: {
      proxyEvent: () => undefined,
      needsHuman: () => undefined,
    },
  };
}

async function register(factory: ExtensionFactory): Promise<Recorded> {
  const recorded: Recorded = { hooks: [], tools: [] };
  const pi = {
    on: (name: string) => {
      recorded.hooks.push(name);
    },
    registerTool: (tool: { name: string }) => {
      recorded.tools.push(tool.name);
    },
  };
  await factory(pi as never);
  return recorded;
}

const base = { observerMode: "shadow" as const, observerModel: null };

describe("harness observer composition", () => {
  it("leaves the observer out when no gate model is configured", async () => {
    const options = harnessOptionsFor({ ...base, observerGateModel: null });
    const recorded = await register(createHarnessExtension(context(), options));
    expect(recorded.hooks).not.toContain("input");
    expect(recorded.hooks).not.toContain("message_update");
    expect(recorded.hooks).not.toContain("turn_end");
  });

  it("registers the observer once a gate model is configured", async () => {
    const options = harnessOptionsFor({
      ...base,
      observerGateModel: "gate/model",
    });
    const recorded = await register(createHarnessExtension(context(), options));
    for (const hook of [
      "input",
      "tool_call",
      "message_update",
      "turn_end",
    ]) {
      expect(recorded.hooks).toContain(hook);
    }
  });
});

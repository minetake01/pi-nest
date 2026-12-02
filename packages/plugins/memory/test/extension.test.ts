import { describe, expect, it } from "vitest";
import type {
  MemoryScope,
  MemoryProvider,
  MemoryQuery,
  MemoryUnit,
} from "@pi-nest/shared";
import {
  MEMORY_CORE_CUSTOM_TYPE,
  createMemoryExtension,
  formatGlobalCore,
} from "../src/index.js";

function coreUnit(id: string, content: string): MemoryUnit {
  return {
    id,
    scope: "global",
    content,
    sources: [
      {
        event_id: "event-1",
        stated_at: "2026-01-01T00:00:00.000Z",
        quote: "policy",
      },
    ],
    supersedes: [],
  };
}

function providerWith(overrides: Partial<MemoryProvider> = {}): MemoryProvider & {
  queries: MemoryQuery[];
} {
  const queries: MemoryQuery[] = [];
  return {
    queries,
    async getGlobalCore() {
      return [coreUnit("unit-1", "Prefer explicit failures.")];
    },
    async listActive() {
      return [coreUnit("unit-1", "Prefer explicit failures.")];
    },
    async query(params) {
      queries.push(params);
      return [];
    },
    async getById() {
      return null;
    },
    async applyPatch() {
      return { patch_id: "test", applied: false };
    },
    ...overrides,
  };
}

interface FakePi {
  tools: Array<{
    name: string;
    execute: (...args: any[]) => Promise<unknown>;
  }>;
  handlers: Map<string, Array<(event: unknown, ctx: unknown) => unknown>>;
  messages: Array<{ customType: string; content: string }>;
}

function fakePi(): FakePi & Record<string, unknown> {
  const tools: FakePi["tools"] = [];
  const handlers = new Map<
    string,
    Array<(event: unknown, ctx: unknown) => unknown>
  >();
  const messages: FakePi["messages"] = [];
  return {
    tools,
    handlers,
    messages,
    registerTool(tool: FakePi["tools"][number]) {
      tools.push(tool);
    },
    on(event: string, handler: (event: unknown, ctx: unknown) => unknown) {
      const list = handlers.get(event) ?? [];
      list.push(handler);
      handlers.set(event, list);
    },
    sendMessage(message: { customType: string; content: string }) {
      messages.push(message);
    },
  };
}

function sessionContext(entries: unknown[] = []): unknown {
  return {
    sessionManager: {
      getEntries: () => entries,
    },
  };
}

async function fire(pi: FakePi, event: string, ctx: unknown): Promise<void> {
  for (const handler of pi.handlers.get(event) ?? []) {
    await handler({}, ctx);
  }
}

describe("memory extension", () => {
  it("registers the two read-only tools bound to the session scopes", async () => {
    const provider = providerWith();
    const pi = fakePi();
    createMemoryExtension({
      provider,
      scopes: () => ["global", "project:p1"] as MemoryScope[],
    })(pi as never);

    expect(pi.tools.map((tool) => tool.name)).toEqual([
      "memory_search",
      "memory_get",
    ]);
    await pi.tools[0]!.execute(
      "call-1",
      { query: "policy" },
      undefined,
      undefined,
      {},
    );
    expect(provider.queries).toEqual([
      { scopes: ["global", "project:p1"], query: "policy" },
    ]);
  });

  it("injects the global core once and skips a restored marker", async () => {
    const provider = providerWith();
    const pi = fakePi();
    createMemoryExtension({ provider, scopes: () => ["global"] })(pi as never);

    await fire(pi, "session_start", sessionContext());
    expect(pi.messages).toHaveLength(1);
    expect(pi.messages[0]).toMatchObject({
      customType: MEMORY_CORE_CUSTOM_TYPE,
      content: expect.stringContaining("Prefer explicit failures."),
    });

    await fire(
      pi,
      "session_start",
      sessionContext([
        { type: "custom_message", customType: MEMORY_CORE_CUSTOM_TYPE },
      ]),
    );
    expect(pi.messages).toHaveLength(1);
  });

  it("does not inject an empty core", async () => {
    const provider = providerWith({ async getGlobalCore() { return []; } });
    const pi = fakePi();
    createMemoryExtension({ provider, scopes: () => ["global"] })(pi as never);
    await fire(pi, "session_start", sessionContext());
    expect(pi.messages).toEqual([]);
  });

  it("keeps the session start alive when memory is unavailable", async () => {
    const messages: string[] = [];
    const provider = providerWith({
      async getGlobalCore() {
        throw new Error("hub down");
      },
    });
    const pi = fakePi();
    createMemoryExtension({
      provider,
      scopes: () => ["global"] as MemoryScope[],
      logger: (message) => messages.push(message),
    })(pi as never);

    await expect(
      fire(pi, "session_start", sessionContext()),
    ).resolves.toBeUndefined();
    expect(messages[0]).toContain("hub down");
  });

  it("formats the core with unit ids for later memory_get calls", () => {
    const text = formatGlobalCore([
      coreUnit("unit-a", "line one"),
      coreUnit("unit-b", "line two"),
    ]);
    expect(text).toContain("[unit-a] line one");
    expect(text).toContain("[unit-b] line two");
  });
});

import { describe, expect, it } from "vitest";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import type {
  CanonicalEvent,
  EventBlobDigest,
  HubBlobStore,
  HubEventWriter,
} from "@pi-nest/shared";
import { EventRecorder } from "../src/recorder.js";
import { SessionBinding } from "../src/binding.js";
import { createTurnUsageExtension } from "../src/turn-usage.js";

class MemoryWriter implements HubEventWriter {
  readonly events: CanonicalEvent[] = [];

  async appendEvent(event: CanonicalEvent): Promise<void> {
    this.events.push(event);
  }
}

class MemoryBlobs implements HubBlobStore {
  async putBlob(
    key: string,
    data: Uint8Array,
    contentType: string,
  ): Promise<EventBlobDigest> {
    return {
      key,
      sha256: "0".repeat(64),
      size: data.byteLength,
      content_type: contentType,
    };
  }

  async getBlob(): Promise<Uint8Array> {
    return new Uint8Array();
  }
}

interface FakePi {
  handlers: Map<string, Array<(event: unknown, ctx: unknown) => unknown>>;
}

function fakePi(): FakePi & ExtensionAPI {
  const handlers = new Map<
    string,
    Array<(event: unknown, ctx: unknown) => unknown>
  >();
  return {
    handlers,
    on(event: string, handler: (event: unknown, ctx: unknown) => unknown) {
      const list = handlers.get(event) ?? [];
      list.push(handler);
      handlers.set(event, list);
    },
  } as unknown as FakePi & ExtensionAPI;
}

async function fire(pi: FakePi, event: string, payload: unknown): Promise<void> {
  for (const handler of pi.handlers.get(event) ?? []) {
    await handler(payload, {});
  }
}

function setup(): {
  writer: MemoryWriter;
  pi: FakePi & ExtensionAPI;
} {
  const writer = new MemoryWriter();
  const recorder = new EventRecorder({
    writer,
    blobs: new MemoryBlobs(),
    sessionId: "session-1",
    nodeId: "node-1",
    hostOs: "linux",
    binding: new SessionBinding({
      cwd: "/work",
      projectId: "p1",
      git: { head: null, branch: null, remote: null },
    }),
    generation: 1,
    blobThresholdBytes: 1024,
    maxAttempts: 1,
    baseDelayMs: 1,
  });
  const pi = fakePi();
  createTurnUsageExtension(recorder, "session-1")(pi);
  return { writer, pi };
}

function turnEndWithUsage(): unknown {
  return {
    type: "turn_end",
    turnIndex: 3,
    message: {
      role: "assistant",
      content: [{ type: "text", text: "done" }],
      model: "claude-sonnet-4-5",
      usage: {
        input: 1200,
        output: 340,
        cacheRead: 800,
        cacheWrite: 12,
        reasoning: 120,
        totalTokens: 2352,
        cost: {
          input: 0.001,
          output: 0.002,
          cacheRead: 0.0001,
          cacheWrite: 0.0002,
          total: 0.0033,
          totalFromProvider: true,
        },
      },
    },
  };
}

describe("turn usage recording", () => {
  it("appends one turn_usage event carrying the turn's numbers", async () => {
    const { writer, pi } = setup();
    await fire(pi, "turn_end", turnEndWithUsage());

    expect(writer.events).toHaveLength(1);
    expect(writer.events[0]).toMatchObject({
      session_id: "session-1",
      actor: "agent",
      kind: "turn_usage",
    });
    expect(writer.events[0]?.payload).toEqual({
      model: "claude-sonnet-4-5",
      input_tokens: 1200,
      output_tokens: 340,
      cache_read_tokens: 800,
      cache_write_tokens: 12,
      reasoning_tokens: 120,
      total_tokens: 2352,
      cost_usd: 0.0033,
      cost_from_provider: true,
      turn: 3,
    });
  });

  it("appends nothing when the turn reports no usage", async () => {
    const { writer, pi } = setup();
    const event = turnEndWithUsage() as {
      message: Record<string, unknown>;
    };
    delete event.message["usage"];
    await fire(pi, "turn_end", event);

    expect(writer.events).toHaveLength(0);
  });

  it("appends nothing for a turn whose message is not an assistant message", async () => {
    const { writer, pi } = setup();
    await fire(pi, "turn_end", {
      type: "turn_end",
      turnIndex: 0,
      message: { role: "toolResult", toolCallId: "call-1" },
    });

    expect(writer.events).toHaveLength(0);
  });
});

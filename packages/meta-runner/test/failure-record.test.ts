import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { HubHttpClient, type MetaTurnSummary } from "@pi-nest/shared";
import { makeEvent } from "../../hub/test/support/events.js";
import {
  MetaRunner,
  type MetaAgent,
  type MetaAgentInput,
  type MetaRunnerConfig,
} from "../src/index.js";
import {
  startTestHub,
  type TestHub,
} from "../../hub/test/support/server.js";

let testHub: TestHub | null = null;
const directories: string[] = [];

afterEach(async () => {
  if (testHub !== null) {
    await testHub.close();
    testHub = null;
  }
  await Promise.all(
    directories.splice(0).map((directory) =>
      rm(directory, { recursive: true, force: true }),
    ),
  );
});

const turn: MetaTurnSummary = {
  model: "test-model",
  total_tokens: 1200,
  tools: { session_read: 2 },
};

const failingAgent: MetaAgent = {
  async run(): Promise<MetaTurnSummary> {
    throw new Error("model unavailable");
  },
};

async function setup(): Promise<{ hub: HubHttpClient; config: MetaRunnerConfig }> {
  testHub = await startTestHub({
    tokens: [
      {
        token: "meta-token",
        subject: "meta-runner",
        scopes: ["hub:read", "hub:meta"],
      },
    ],
  });
  await testHub.hub.appendEvent(
    makeEvent({ ts: "2026-01-01T00:00:00.000Z" }),
  );
  const stateDir = await mkdtemp(join(tmpdir(), "pi-nest-meta-fail-"));
  directories.push(stateDir);
  return {
    hub: new HubHttpClient({ baseUrl: testHub.baseUrl, token: "meta-token" }),
    config: {
      hubUrl: testHub.baseUrl,
      token: "meta-token",
      cursorName: "meta/global",
      intervalMs: 60_000,
      batchSize: 100,
      turnTimeoutMs: 60_000,
      stateDir,
      agentDir: join(stateDir, "agent"),
      memoryPrefix: "memory/v1",
      eventKinds: null,
      harness: null,
    },
  };
}

async function failedRuns(): Promise<unknown[]> {
  const records = await testHub!.hub.readEvents({
    session_id: "meta/runner",
    kinds: ["meta_run"],
  });
  return records.map((event) => event.payload);
}

describe("a failed meta run", () => {
  it("is recorded once however often its range is replayed", async () => {
    const { hub, config } = await setup();
    const runner = new MetaRunner({ config, hub, agent: failingAgent });
    await expect(runner.runOnce()).rejects.toThrow("model unavailable");
    await expect(runner.runOnce()).rejects.toThrow("model unavailable");

    const runs = await failedRuns();
    expect(runs).toHaveLength(1);
    expect(runs[0]).toMatchObject({
      run_id: "meta-1-1",
      status: "failed",
      error: "model unavailable",
    });
  });

  it("is recorded on a later replay when its first append was lost", async () => {
    const { hub, config } = await setup();
    let refuse = true;
    const flakyHub = new Proxy(hub, {
      get(target, property, receiver) {
        if (property === "appendEvent" && refuse) {
          return async (): Promise<never> => {
            refuse = false;
            throw new Error("hub unreachable");
          };
        }
        const value = Reflect.get(target, property, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    }) as HubHttpClient;
    const logs: string[] = [];
    const runner = new MetaRunner({
      config,
      hub: flakyHub,
      agent: failingAgent,
      logger: (line) => logs.push(line),
    });
    await expect(runner.runOnce()).rejects.toThrow("model unavailable");
    expect(await failedRuns()).toHaveLength(0);
    expect(logs.some((line) => line.includes("hub unreachable"))).toBe(true);

    await expect(runner.runOnce()).rejects.toThrow("model unavailable");
    expect(await failedRuns()).toHaveLength(1);
  });
});

describe("the runner's own records", () => {
  it("are the next run's context, not its range", async () => {
    const { hub, config } = await setup();
    const seen: MetaAgentInput[] = [];
    let fail = true;
    const agent: MetaAgent = {
      async run(input): Promise<MetaTurnSummary> {
        seen.push(input);
        if (fail) {
          throw new Error("model unavailable");
        }
        return turn;
      },
    };
    const runner = new MetaRunner({ config, hub, agent });
    await expect(runner.runOnce()).rejects.toThrow("model unavailable");

    fail = false;
    const retry = await runner.runOnce();
    expect(retry.run_id).toBe("meta-1-1");
    expect(retry.processed).toBe(1);
    const second = seen[1]!;
    expect(second.events.map((event) => event.seq)).toEqual([1]);
    expect(second.prior_runs.map((event) => event.payload)).toMatchObject([
      { run_id: "meta-1-1", status: "failed", error: "model unavailable" },
    ]);
    expect(second.prompt).toContain('"status":"failed"');
  });

  it("move the cursor past them without a run when nothing else is new", async () => {
    const { hub, config } = await setup();
    const runner = new MetaRunner({
      config,
      hub,
      agent: { run: async (): Promise<MetaTurnSummary> => turn },
    });
    const first = await runner.runOnce();
    expect(first.run_id).toBe("meta-1-1");

    // The only event after the cursor is the record `first` appended.
    const idle = await runner.runOnce();
    expect(idle).toMatchObject({ run_id: "none", processed: 0 });
    const records = await testHub!.hub.readEvents({
      session_id: "meta/runner",
    });
    expect(idle.cursor?.last_processed_event_id).toBe(
      records.at(-1)!.event_id,
    );
    expect(await failedRuns()).toHaveLength(1);

    const quiet = await runner.runOnce();
    expect(quiet).toMatchObject({ run_id: "none", processed: 0 });
  });
});

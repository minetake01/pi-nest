import { mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { WebSocketServer } from "ws";
import type { PiNodeConfig } from "../src/config.js";
import { PiNodeRuntime } from "../src/runtime.js";

const directories: string[] = [];

afterEach(async () => {
  await Promise.all(
    directories.splice(0).map((directory) =>
      rm(directory, { recursive: true, force: true }),
    ),
  );
});

interface NodeMessage {
  id?: number;
  method?: string;
  params?: Record<string, unknown>;
}

interface Registration extends NodeMessage {
  params: Record<string, unknown>;
}

function configFor(port: number, stateDir: string): PiNodeConfig {
  return {
    hubUrl: `http://127.0.0.1:${port}`,
    token: "node-token",
    nodeId: "node-test",
    hostOs: "linux",
    stateDir,
    agentDir: join(stateDir, "agent"),
    harnessDir: null,
    harnessRevision: null,
    scratchDir: join(stateDir, "workspaces"),
    blobThresholdBytes: 256 * 1024,
    outboxMaxAttempts: 3,
    outboxBaseDelayMs: 10,
    memoryBlobPrefix: "memory/v1",
    observerMode: "shadow",
    observerGateModel: null,
    observerModel: null,
    guardMode: "active",
    guardAllow: [],
  };
}

async function waitFor<T>(
  probe: () => T | null,
  timeoutMs = 10_000,
): Promise<T> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const value = probe();
    if (value !== null) {
      return value;
    }
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error("timed out waiting for the node");
}

describe("pi-node reconnect", () => {
  it("reports its revision, probe and config again on every registration", async () => {
    const stateDir = await mkdtemp(join(tmpdir(), "pi-nest-reconnect-"));
    directories.push(stateDir);
    const registrations: Registration[] = [];
    const statuses: NodeMessage[] = [];
    const sockets: Array<{ close(): void }> = [];

    const server = createServer((_request, response) => {
      // The Hub endpoints (identity, memory blobs) are out of scope here.
      response.statusCode = 404;
      response.end();
    });
    const wss = new WebSocketServer({ server });
    wss.on("connection", (socket) => {
      sockets.push(socket);
      socket.on("message", (data) => {
        const message = JSON.parse(data.toString()) as NodeMessage;
        if (message.method === "_hub/nodes.register") {
          registrations.push(message as Registration);
          socket.send(
            JSON.stringify({
              jsonrpc: "2.0",
              id: message.id,
              result: {
                node_id: message.params?.["node_id"],
                registered_at: "2026-01-01T00:00:00.000Z",
                epoch: message.params?.["epoch"] ?? 0,
              },
            }),
          );
          return;
        }
        if (message.method === "_hub/nodes.status") {
          statuses.push(message);
        }
        if (message.id !== undefined) {
          socket.send(
            JSON.stringify({ jsonrpc: "2.0", id: message.id, result: { ok: true } }),
          );
        }
      });
    });
    await new Promise<void>((resolve) => {
      server.listen(0, "127.0.0.1", resolve);
    });
    const address = server.address();
    if (address === null || typeof address === "string") {
      throw new Error("test server did not bind a TCP port");
    }

    const runtime = await PiNodeRuntime.create({
      config: configFor(address.port, stateDir),
      logger: () => undefined,
    });
    try {
      await runtime.start();
      const firstStatus = await waitFor(() => statuses[0] ?? null);

      // The Hub rebuilds a node's state on every registration, so a reconnect
      // must republish what the node actually runs.
      sockets[0]?.close();
      const second = await waitFor(() => registrations[1] ?? null);

      expect(second.params["probe"]).toEqual(firstStatus.params?.["probe"]);
      expect(second.params["config"]).toEqual(firstStatus.params?.["config"]);
      expect(second.params["probe"]).toMatchObject({ ok: true });
      expect(second.params["config"]).toMatchObject({ guard_mode: "active" });
    } finally {
      await runtime.stop();
      await new Promise<void>((resolve) => {
        wss.close(() => resolve());
      });
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    }
  }, 30_000);
});

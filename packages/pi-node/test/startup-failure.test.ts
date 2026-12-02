import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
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

describe("pi-node startup failure", () => {
  it("closes the registration socket when the Hub rejects the node", async () => {
    const stateDir = await mkdtemp(join(tmpdir(), "pi-nest-fail-"));
    directories.push(stateDir);
    const server = createServer();
    // This Hub predates /api/nodes/identity, so the runtime must keep its
    // configured id and proceed to registration.
    server.on("request", (_request, response) => {
      response.statusCode = 404;
      response.end();
    });
    const sockets = new WebSocketServer({ server });
    sockets.on("connection", (socket) => {
      socket.on("message", (data) => {
        const message = JSON.parse(data.toString()) as {
          id: number;
          method: string;
        };
        if (message.method === "_hub/nodes.register") {
          socket.send(
            JSON.stringify({
              jsonrpc: "2.0",
              id: message.id,
              error: { code: -32013, message: "node rejected" },
            }),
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
      await expect(runtime.start()).rejects.toThrow(/node rejected/);
      // The failed handshake must not leave a live socket behind: the
      // supervisor keeps the child alive while that socket is open.
      await new Promise((resolve) => setTimeout(resolve, 100));
      expect(sockets.clients.size).toBe(0);
    } finally {
      await runtime.stop();
      await new Promise<void>((resolve) => {
        sockets.close(() => resolve());
      });
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    }
  });

  it("turns the observer off when the gate provider has no credential", async () => {
    const stateDir = await mkdtemp(join(tmpdir(), "pi-nest-gate-"));
    directories.push(stateDir);
    const server = createServer((_request, response) => {
      response.statusCode = 404;
      response.end();
    });
    await new Promise<void>((resolve) => {
      server.listen(0, "127.0.0.1", resolve);
    });
    const address = server.address();
    if (address === null || typeof address === "string") {
      throw new Error("test server did not bind a TCP port");
    }

    const runtime = await PiNodeRuntime.create({
      config: {
        ...configFor(address.port, stateDir),
        observerGateModel: "opencode-go/jev-1.14",
      },
      logger: () => undefined,
    });
    try {
      expect(runtime.config.observerGateModel).toBeNull();
    } finally {
      await runtime.stop();
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    }
  });

  it("keeps a decision gate that has provider credentials", async () => {
    const stateDir = await mkdtemp(join(tmpdir(), "pi-nest-decision-gate-"));
    directories.push(stateDir);
    const agentDir = join(stateDir, "agent");
    await mkdir(agentDir, { recursive: true });
    await writeFile(
      join(agentDir, "auth.json"),
      JSON.stringify({
        "opencode-go": { type: "api_key", key: "test-key" },
      }),
    );
    const server = createServer((_request, response) => {
      response.statusCode = 404;
      response.end();
    });
    await new Promise<void>((resolve) => {
      server.listen(0, "127.0.0.1", resolve);
    });
    const address = server.address();
    if (address === null || typeof address === "string") {
      throw new Error("test server did not bind a TCP port");
    }

    const runtime = await PiNodeRuntime.create({
      config: {
        ...configFor(address.port, stateDir),
        observerGateModel: "opencode-go/jev-1.14",
        observerModel: "opencode-go/jev-1.14",
      },
      logger: () => undefined,
    });
    try {
      expect(runtime.config.observerGateModel).toBe("opencode-go/jev-1.14");
      expect(runtime.config.observerModel).toBeNull();
    } finally {
      await runtime.stop();
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    }
  });
});

import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { WebSocket } from "ws";
import type { AnyMessage } from "@pi-nest/shared";
import { StaticBearerTokenVerifier } from "../../src/auth/bearer.js";
import { LocalFsBlobStore } from "../../src/blob/local-fs.js";
import { SqliteHubDatabase } from "../../src/db/sqlite.js";
import { Hub } from "../../src/hub.js";
import { HubServer } from "../../src/server/server.js";
import type { Logger } from "../../src/server/logger.js";

export const TEST_TOKEN = "test-token";
export const TEST_SUBJECT = "test-subject";

export const silentLogger: Logger = {
  info() {
    // Tests assert behavior, not log output.
  },
  error() {
    // Tests assert behavior, not log output.
  },
};

export interface TestHub {
  hub: Hub;
  server: HubServer;
  baseUrl: string;
  wsUrl: string;
  directory: string;
  close: () => Promise<void>;
}

export interface TestHubOptions {
  tokens?: Array<{
    token: string;
    subject: string;
    scopes?: readonly string[];
    node_id?: string;
  }>;
  nodeRequestTimeoutMs?: number;
  heartbeatIntervalMs?: number;
  heartbeatTimeoutMs?: number;
}

export async function startTestHub(
  options: TestHubOptions = {},
): Promise<TestHub> {
  const directory = await mkdtemp(join(tmpdir(), "pi-nest-hub-"));
  const database = new SqliteHubDatabase(":memory:");
  const blobs = new LocalFsBlobStore(join(directory, "blobs"));
  const hub = await Hub.open({ database, blobs });
  const verifier = new StaticBearerTokenVerifier(
    options.tokens ?? [
      {
        token: TEST_TOKEN,
        subject: TEST_SUBJECT,
        scopes: ["hub:read", "hub:write", "hub:node", "hub:ui"],
      },
    ],
  );
  const server = new HubServer({
    hub,
    verifier,
    host: "127.0.0.1",
    port: 0,
    logger: silentLogger,
    ...(options.nodeRequestTimeoutMs === undefined
      ? {}
      : { nodeRequestTimeoutMs: options.nodeRequestTimeoutMs }),
    ...(options.heartbeatIntervalMs === undefined
      ? {}
      : { heartbeatIntervalMs: options.heartbeatIntervalMs }),
    ...(options.heartbeatTimeoutMs === undefined
      ? {}
      : { heartbeatTimeoutMs: options.heartbeatTimeoutMs }),
  });

  try {
    const address = await server.start();
    return {
      hub,
      server,
      baseUrl: `http://${address.host}:${address.port}`,
      wsUrl: `ws://${address.host}:${address.port}/ws`,
      directory,
      close: async () => {
        await server.stop();
        await hub.close();
        await rm(directory, { recursive: true, force: true });
      },
    };
  } catch (error) {
    await hub.close();
    await rm(directory, { recursive: true, force: true });
    throw error;
  }
}

export interface HttpResult {
  status: number;
  body: unknown;
}

export async function httpJson(
  baseUrl: string,
  path: string,
  options: {
    method?: string;
    token?: string | null;
    body?: unknown;
  } = {},
): Promise<HttpResult> {
  const headers: Record<string, string> = {};
  if (options.token !== null) {
    headers["Authorization"] = `Bearer ${options.token ?? TEST_TOKEN}`;
  }
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }

  const response = await fetch(`${baseUrl}${path}`, {
    method: options.method ?? "GET",
    headers,
    ...(options.body === undefined
      ? {}
      : { body: JSON.stringify(options.body) }),
  });
  const text = await response.text();
  let body: unknown = null;
  if (text.length > 0) {
    try {
      body = JSON.parse(text) as unknown;
    } catch {
      body = text;
    }
  }
  return { status: response.status, body };
}

interface Waiter {
  predicate: (message: AnyMessage) => boolean;
  resolve: (message: AnyMessage) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
}

export class TestWebSocketClient {
  private readonly ws: WebSocket;
  private readonly messages: AnyMessage[] = [];
  private readonly waiters: Waiter[] = [];
  private closed = false;
  private readonly closedPromise: Promise<void>;
  private resolveClosed!: () => void;

  private constructor(ws: WebSocket) {
    this.ws = ws;
    this.closedPromise = new Promise<void>((resolve) => {
      this.resolveClosed = resolve;
    });
    ws.on("message", (data) => {
      const text = Buffer.isBuffer(data)
        ? data.toString("utf8")
        : Buffer.from(data as ArrayBuffer).toString("utf8");
      const message = JSON.parse(text) as AnyMessage;
      const waiter = this.waiters.findIndex((candidate) =>
        candidate.predicate(message),
      );
      if (waiter >= 0) {
        const [matched] = this.waiters.splice(waiter, 1);
        clearTimeout(matched!.timer);
        matched!.resolve(message);
      } else {
        this.messages.push(message);
      }
    });
    ws.on("close", () => {
      this.closed = true;
      this.resolveClosed();
      for (const waiter of this.waiters.splice(0)) {
        clearTimeout(waiter.timer);
        waiter.reject(new Error("WebSocket closed"));
      }
    });
    ws.on("error", (error) => {
      for (const waiter of this.waiters.splice(0)) {
        clearTimeout(waiter.timer);
        waiter.reject(error);
      }
    });
  }

  static connect(url: string, token = TEST_TOKEN): Promise<TestWebSocketClient> {
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(url, {
        headers: { Authorization: `Bearer ${token}` },
      });
      const client = new TestWebSocketClient(ws);
      ws.once("open", () => resolve(client));
      ws.once("unexpected-response", (_request, response) => {
        reject(new Error(`WebSocket upgrade rejected: ${response.statusCode}`));
        ws.terminate();
      });
      ws.once("error", reject);
    });
  }

  send(message: AnyMessage): void {
    this.ws.send(JSON.stringify(message));
  }

  next(
    predicate: (message: AnyMessage) => boolean,
    timeoutMs = 3000,
  ): Promise<AnyMessage> {
    const index = this.messages.findIndex(predicate);
    if (index >= 0) {
      const [message] = this.messages.splice(index, 1);
      return Promise.resolve(message!);
    }
    if (this.closed) {
      return Promise.reject(new Error("WebSocket is closed"));
    }

    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        const waiterIndex = this.waiters.findIndex(
          (candidate) => candidate.timer === timer,
        );
        if (waiterIndex >= 0) {
          this.waiters.splice(waiterIndex, 1);
        }
        reject(new Error("Timed out waiting for WebSocket message"));
      }, timeoutMs);
      this.waiters.push({ predicate, resolve, reject, timer });
    });
  }

  async close(): Promise<void> {
    if (this.closed || this.ws.readyState === WebSocket.CLOSED) {
      return;
    }
    await new Promise<void>((resolve) => {
      this.ws.once("close", () => resolve());
      this.ws.close();
    });
  }

  async waitClosed(timeoutMs = 3000): Promise<void> {
    await Promise.race([
      this.closedPromise,
      new Promise<void>((_resolve, reject) => {
        setTimeout(() => reject(new Error("Timed out waiting for close")), timeoutMs);
      }),
    ]);
  }
}

export async function expectWebSocketRejected(
  url: string,
  token: string | null,
): Promise<number> {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(url, {
      headers:
        token === null ? {} : { Authorization: `Bearer ${token}` },
    });
    ws.once("open", () => {
      ws.terminate();
      reject(new Error("WebSocket unexpectedly opened"));
    });
    ws.once("unexpected-response", (_request, response) => {
      ws.terminate();
      resolve(response.statusCode ?? 0);
    });
    ws.once("error", (error) => {
      reject(error);
    });
  });
}

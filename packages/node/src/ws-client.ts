import { WebSocket, type RawData } from "ws";
import {
  PROTOCOL_METHODS,
  isJsonRpcRequest,
  jsonRpcErrorResponse,
  jsonRpcNotification,
  jsonRpcRequest,
  jsonRpcResultResponse,
  parseJsonRpcMessage,
  parseNodeRegisterResult,
  type AnyNotification,
  type AnyRequest,
  type HarnessSummary,
  type HostOs,
  type NodeProject,
  type NodeRuntimeConfig,
  type NodeSessionRegistration,
} from "@pi-nest/shared";

interface Pending {
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
}

export interface NodeTransportOptions {
  wsUrl: string;
  token: string;
  nodeId: string;
  hostOs: HostOs;
  heartbeatIntervalMs: number;
  nextEpoch: () => number;
  onRegistered?: (epoch: number) => void;
  getProjects: () => Promise<NodeProject[]>;
  getHarnesses: () => Promise<HarnessSummary[]>;
  getSessions: () => Promise<NodeSessionRegistration[]>;
  getConfig: () => NodeRuntimeConfig;
  onRequest: (method: string, params: Record<string, unknown>) => Promise<unknown>;
  logger?: (message: string) => void;
}

export class NodeTransport {
  private readonly options: NodeTransportOptions;
  private ws: WebSocket | null = null;
  private pending = new Map<number, Pending>();
  private nextRequestId = 1;
  private heartbeatTimer: NodeJS.Timeout | null = null;
  private reconnectTimer: NodeJS.Timeout | null = null;
  private stopped = false;
  private epoch = 0;
  private reconnectDelayMs = 1000;

  constructor(options: NodeTransportOptions) {
    this.options = options;
  }

  get currentEpoch(): number {
    return this.epoch;
  }

  async start(): Promise<void> {
    await this.connectOnce();
  }

  async stop(): Promise<void> {
    this.stopped = true;
    if (this.heartbeatTimer !== null) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    const ws = this.ws;
    this.ws = null;
    if (ws !== null) {
      await new Promise<void>((resolve) => {
        ws.once("close", () => resolve());
        ws.close();
      });
    }
    this.rejectPending(new Error("Node transport stopped"));
  }

  notify(method: string, params: Record<string, unknown>): void {
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) return;
    this.ws.send(JSON.stringify(jsonRpcNotification(method, params)));
  }

  async reportStatus(
    harnesses: HarnessSummary[],
    config: NodeRuntimeConfig,
  ): Promise<void> {
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) return;
    await this.request(PROTOCOL_METHODS.nodeStatus, {
      node_id: this.options.nodeId,
      epoch: this.epoch,
      harnesses,
      config,
    });
  }

  async bindSession(
    sessionId: string,
    projectId: string,
    localPath: string,
  ): Promise<void> {
    await this.request(PROTOCOL_METHODS.sessionsBind, {
      session_id: sessionId,
      node_id: this.options.nodeId,
      project_id: projectId,
      local_path: localPath,
    });
  }

  private async connectOnce(): Promise<void> {
    const epoch = this.options.nextEpoch();
    this.epoch = epoch;

    const ws = new WebSocket(this.options.wsUrl, {
      headers: { Authorization: `Bearer ${this.options.token}` },
    });

    await new Promise<void>((resolve, reject) => {
      const onOpen = (): void => {
        ws.off("error", onErr);
        resolve();
      };
      const onErr = (err: Error): void => {
        ws.off("open", onOpen);
        reject(err);
      };
      ws.once("open", onOpen);
      ws.once("error", onErr);
    });

    this.ws = ws;
    this.reconnectDelayMs = 1000;

    ws.on("message", (data: RawData) => {
      const raw = Buffer.isBuffer(data)
        ? data.toString("utf8")
        : Array.isArray(data)
          ? Buffer.concat(data).toString("utf8")
          : Buffer.from(data).toString("utf8");
      this.handleMessage(raw);
    });

    ws.on("close", () => {
      if (this.ws === ws) this.ws = null;
      if (this.heartbeatTimer !== null) {
        clearInterval(this.heartbeatTimer);
        this.heartbeatTimer = null;
      }
      this.rejectPending(new Error("Hub WebSocket closed"));
      if (!this.stopped) {
        this.scheduleReconnect();
      }
    });

    const [projects, harnesses, sessions] = await Promise.all([
      this.options.getProjects(),
      this.options.getHarnesses(),
      this.options.getSessions(),
    ]);

    const rawReg = await this.request(PROTOCOL_METHODS.nodeRegister, {
      node_id: this.options.nodeId,
      host_os: this.options.hostOs,
      epoch,
      projects,
      harnesses,
      sessions,
      config: this.options.getConfig(),
    });
    parseNodeRegisterResult(rawReg);
    this.options.onRegistered?.(epoch);

    this.heartbeatTimer = setInterval(() => {
      void this.request(PROTOCOL_METHODS.nodeHeartbeat, {
        node_id: this.options.nodeId,
        epoch: this.epoch,
      }).catch((err) => {
        this.options.logger?.(
          `[node] heartbeat failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      });
    }, this.options.heartbeatIntervalMs);
    this.heartbeatTimer.unref();
  }

  private scheduleReconnect(): void {
    if (this.reconnectTimer !== null || this.stopped) return;
    const delay = this.reconnectDelayMs;
    this.reconnectDelayMs = Math.min(delay * 2, 30_000);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      void this.connectOnce().catch((err) => {
        this.options.logger?.(
          `[node] reconnect failed: ${err instanceof Error ? err.message : String(err)}`,
        );
        if (!this.stopped) this.scheduleReconnect();
      });
    }, delay);
  }

  private handleMessage(raw: string): void {
    let parsed: unknown;
    try {
      parsed = JSON.parse(raw);
    } catch {
      return;
    }
    let msg: AnyRequest | AnyNotification | ReturnType<typeof parseJsonRpcMessage>;
    try {
      msg = parseJsonRpcMessage(parsed);
    } catch {
      return;
    }

    if (isJsonRpcRequest(msg)) {
      const params =
        typeof msg.params === "object" && msg.params !== null
          ? (msg.params as Record<string, unknown>)
          : {};
      void this.options
        .onRequest(msg.method, params)
        .then((result) => {
          this.ws?.send(JSON.stringify(jsonRpcResultResponse(msg.id, result)));
        })
        .catch((err) => {
          const message = err instanceof Error ? err.message : String(err);
          this.ws?.send(
            JSON.stringify(
              jsonRpcErrorResponse(msg.id, { code: -32000, message }),
            ),
          );
        });
      return;
    }

    if ("id" in msg) {
      const id = Number(msg.id);
      const pending = this.pending.get(id);
      if (pending === undefined) return;
      this.pending.delete(id);
      clearTimeout(pending.timer);
      if ("error" in msg) {
        pending.reject(new Error(msg.error.message));
      } else {
        pending.resolve(msg.result);
      }
    }
  }

  private request(
    method: string,
    params: Record<string, unknown>,
  ): Promise<unknown> {
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error("Node transport is not connected"));
    }
    const id = this.nextRequestId++;
    this.ws.send(JSON.stringify(jsonRpcRequest(id, method, params)));
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`Node RPC ${method} timed out`));
      }, 30_000);
      this.pending.set(id, { resolve, reject, timer });
    });
  }

  private rejectPending(error: Error): void {
    for (const [id, entry] of this.pending) {
      this.pending.delete(id);
      clearTimeout(entry.timer);
      entry.reject(error);
    }
  }
}

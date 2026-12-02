import { WebSocket, type RawData } from "ws";
import {
  ACP_EXTENSION_METHODS,
  isJsonRpcNotification,
  isJsonRpcRequest,
  jsonRpcNotification,
  jsonRpcRequest,
  parseJsonRpcMessage,
  parseNodeRegisterResult,
  type AnyMessage,
  type AnyNotification,
  type AnyRequest,
  type JsonRpcId,
  type NodeProject,
  type NodeProbeReport,
  type NodeRuntimeConfig,
  type NodeSessionRegistration,
  type SessionClaimResult,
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
  hostOs: "windows" | "macos" | "linux";
  heartbeatIntervalMs: number;
  nextEpoch: () => number;
  onRegistered?: (epoch: number) => void;
  getProjects: () => Promise<NodeProject[]>;
  getSessions: () => Promise<NodeSessionRegistration[]>;
  openAttachment: (send: (message: AnyMessage) => void) => {
    push(message: AnyRequest | AnyNotification): void;
    close(): void;
  };
  logger?: (message: string) => void;
}

/**
 * Outbound WebSocket transport. It owns the node identity (registration,
 * heartbeat, epoch takeover) while the ACP bridge above it owns method
 * semantics. Reconnects create a fresh ACP connection.
 */
export class NodeTransport {
  private readonly options: NodeTransportOptions;
  private ws: WebSocket | null = null;
  private pending = new Map<number, Pending>();
  private nextRequestId = 1;
  private heartbeatTimer: NodeJS.Timeout | null = null;
  private reconnectTimer: NodeJS.Timeout | null = null;
  private attachment: ReturnType<NodeTransportOptions["openAttachment"]> | null =
    null;
  private stopped = false;
  private epoch = 0;
  private reconnectDelayMs = 1000;
  /**
   * The policy this node last published. Registration rebuilds the Hub's node
   * state, so every (re)connect repeats it instead of leaving the node's
   * revision, probe and config empty until a restart.
   */
  private status: {
    revision: string | null;
    probe: NodeProbeReport | null;
    config: NodeRuntimeConfig | null;
  } | null = null;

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
    this.attachment?.close();
    this.attachment = null;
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

  async claimSession(
    sessionId: string,
    expectedGeneration: number,
  ): Promise<SessionClaimResult> {
    return (await this.request(ACP_EXTENSION_METHODS.sessionsClaim, {
      session_id: sessionId,
      node_id: this.options.nodeId,
      expected_generation: expectedGeneration,
    })) as SessionClaimResult;
  }

  /**
   * Reports a workspace promotion to the Hub. The node enforces the
   * same-project rule first; this makes the binding visible to every client
   * that reads the node inventory.
   */
  async bindSession(
    sessionId: string,
    projectId: string,
    localPath: string,
  ): Promise<void> {
    await this.request(ACP_EXTENSION_METHODS.sessionsBind, {
      session_id: sessionId,
      node_id: this.options.nodeId,
      project_id: projectId,
      local_path: localPath,
    });
  }

  /**
   * Publish the policy this node actually runs: the harness revision, what the
   * startup probe proved, and the runtime configuration. Called after the probe
   * because the probe is what makes those answers true.
   */
  async reportStatus(status: {
    revision: string | null;
    probe: NodeProbeReport | null;
    config: NodeRuntimeConfig | null;
  }): Promise<void> {
    this.status = status;
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    await this.request(ACP_EXTENSION_METHODS.nodesStatus, {
      node_id: this.options.nodeId,
      epoch: this.epoch,
      revision: status.revision,
      probe: status.probe,
      config: status.config,
    });
  }

  send(message: AnyMessage): void {
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    this.ws.send(JSON.stringify(message));  }

  /**
   * Best-effort live notification. The canonical event is the source of truth;
   * an offline socket drops the signal instead of buffering it.
   */
  notify(method: string, params: unknown): void {
    this.send(jsonRpcNotification(method, params));
  }

  private async connectOnce(): Promise<void> {
    const ws = new WebSocket(this.options.wsUrl, {
      headers: { Authorization: `Bearer ${this.options.token}` },
    });
    this.ws = ws;
    await new Promise<void>((resolve, reject) => {
      ws.once("open", () => resolve());
      ws.once("error", (error) => reject(error));
    }).catch((error: unknown) => {
      this.ws = null;
      throw error;
    });

    ws.on("message", (data) => {
      this.onMessage(data);
    });
    ws.on("close", () => {
      this.onClose();
    });
    ws.on("error", (error) => {
      this.log(`WebSocket error: ${String(error)}`);
    });

    this.epoch = this.options.nextEpoch();
    const projects = await this.options.getProjects();
    const sessions = await this.options.getSessions();
    const registered = parseNodeRegisterResult(
      await this.request(ACP_EXTENSION_METHODS.nodesRegister, {
        node_id: this.options.nodeId,
        host_os: this.options.hostOs,
        epoch: this.epoch,
        projects,
        sessions,
        ...(this.status ?? {}),
      }),
    );
    if (registered.node_id !== this.options.nodeId) {
      throw new Error(
        `Hub registered node ${registered.node_id} but the transport expected ${this.options.nodeId}`,
      );
    }
    this.options.onRegistered?.(this.epoch);
    this.reconnectDelayMs = 1000;

    this.attachment = this.options.openAttachment((message) => {
      this.send(message);
    });
    this.heartbeatTimer = setInterval(() => {
      void this.heartbeat();
    }, this.options.heartbeatIntervalMs);
    this.heartbeatTimer.unref();
  }

  private async heartbeat(): Promise<void> {
    if (this.ws === null || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    try {
      await this.request(ACP_EXTENSION_METHODS.nodesHeartbeat, {
        node_id: this.options.nodeId,
        epoch: this.epoch,
      });
    } catch (error) {
      this.log(`Heartbeat failed: ${String(error)}`);
      this.ws?.close(4002, "Heartbeat failed");
    }
  }

  private onMessage(data: RawData): void {
    let message: AnyMessage;
    try {
      message = parseJsonRpcMessage(
        JSON.parse(data.toString()) as unknown,
      );
    } catch (error) {
      this.log(`Dropping malformed Hub message: ${String(error)}`);
      return;
    }

    if (!isJsonRpcRequest(message) && !isJsonRpcNotification(message)) {
      const pending = this.pending.get(Number(message.id));
      if (pending === undefined) {
        return;
      }
      this.pending.delete(Number(message.id));
      clearTimeout(pending.timer);
      if ("error" in message) {
        pending.reject(
          new Error(
            `Hub request failed: ${message.error.message} (${message.error.code})`,
          ),
        );
      } else {
        pending.resolve(message.result);
      }
      return;
    }

    this.attachment?.push(message);
  }

  private onClose(): void {
    this.ws = null;
    this.attachment?.close();
    this.attachment = null;
    if (this.heartbeatTimer !== null) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    this.rejectPending(new Error("Hub WebSocket closed"));
    if (this.stopped || this.reconnectTimer !== null) {
      return;
    }
    const delay = this.reconnectDelayMs;
    this.reconnectDelayMs = Math.min(delay * 2, 15_000);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      void this.connectOnce().catch((error: unknown) => {
        this.log(`Reconnect failed: ${String(error)}`);
        if (!this.stopped) {
          this.onClose();
        }
      });
    }, delay);
    this.reconnectTimer.unref();
  }

  private request(method: string, params: unknown): Promise<unknown> {
    const ws = this.ws;
    if (ws === null || ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error("Hub WebSocket is not open"));
    }
    const id = this.nextRequestId;
    this.nextRequestId += 1;
    return new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`Hub request ${method} timed out`));
      }, 30_000);
      this.pending.set(id, { resolve, reject, timer });
      ws.send(JSON.stringify(jsonRpcRequest(id, method, params)));
    });
  }

  private rejectPending(error: Error): void {
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.pending.clear();
  }

  private log(message: string): void {
    this.options.logger?.(`[pi-node] ${message}`);
  }
}

export type { JsonRpcId };

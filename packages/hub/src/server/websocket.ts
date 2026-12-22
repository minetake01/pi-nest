import type { IncomingMessage } from "node:http";
import type { Duplex } from "node:stream";
import { WebSocket, WebSocketServer, type RawData } from "ws";
import {
  JSON_RPC_ERROR_CODES,
  JsonRpcCallError,
  PROTOCOL_METHODS,
  PROTOCOL_VERSION,
  ValidationError,
  WS_CONNECT_SCOPES,
  isJsonRpcNotification,
  isJsonRpcRequest,
  isRecord,
  jsonRpcErrorResponse,
  jsonRpcNotification,
  jsonRpcRequest,
  jsonRpcResultResponse,
  newUuidv7,
  nowRfc3339,
  parseJsonRpcMessage,
  parseNodeHeartbeatParams,
  parseNodeRegisterParams,
  parseNodeStatusParams,
  parseNodesModelsParams,
  parseNodesSetDefaultsParams,
  parsePermissionsRespondParams,
  parseProjectsSetNameParams,
  parseNodeAddressedParams,
  parseSessionTarget,
  parseSessionsCreateParams,
  parseSessionsListParams,
  parseSessionsPromptParams,
  parseSessionsSetConfigParams,
  parseSessionsSetTitleParams,
  parseSessionsSteerParams,
  parseSessionsSubscribeParams,
  type AnyNotification,
  type AnyRequest,
  type AnyResponse,
  type CanonicalEvent,
  type JsonRpcErrorObject,
  type JsonRpcId,
  type PermissionRequestedNotification,
} from "@pi-nest/shared";
import {
  AuthorizationError,
  authenticateBearer,
  requireAnyScope,
  type AuthPrincipal,
  type TokenVerifier,
} from "../auth/index.js";
import {
  AlreadySubscribedError,
  NodeDisconnectedError,
  NodeNotFoundError,
  SessionNotFoundError,
} from "../errors.js";
import type { Hub } from "../hub.js";
import { toJsonRpcError } from "./errors.js";
import { HUB_VERSION } from "./info.js";
import type { Logger } from "./logger.js";

type Role = "unknown" | "node" | "ui";

interface ClientState {
  id: string;
  ws: WebSocket;
  principal: AuthPrincipal;
  role: Role;
  nodeId: string | null;
  epoch: number;
  lastSeenAt: number;
  subscriptions: Map<string, () => void>;
  notificationTail: Promise<void>;
}

interface PendingNodeRequest {
  nodeId: string;
  client: ClientState;
  resolve: (outcome: NodeCallOutcome) => void;
  timer: NodeJS.Timeout | null;
}

type NodeCallOutcome =
  | { ok: true; result: unknown }
  | { ok: false; error: JsonRpcErrorObject };

export interface WebSocketRelayOptions {
  hub: Hub;
  verifier: TokenVerifier;
  logger: Logger;
  path?: string;
  nodeRequestTimeoutMs?: number;
  heartbeatIntervalMs?: number;
  heartbeatTimeoutMs?: number;
  maxPayloadBytes?: number;
}

const DEFAULT_NODE_REQUEST_TIMEOUT_MS = 30_000;
/** Downloading and starting a sidecar release takes minutes on a slow line. */
const SIDECAR_INSTALL_TIMEOUT_MS = 10 * 60_000;
const DEFAULT_MAX_PAYLOAD_BYTES = 16 * 1024 * 1024;
const DEFAULT_HEARTBEAT_INTERVAL_MS = 15_000;
const DEFAULT_HEARTBEAT_TIMEOUT_MS = 45_000;

/** UI requests the Hub hands to the addressed node without interpreting them. */
const NODE_RELAY = new Map<string, { method: string; timeoutMs?: number }>([
  [PROTOCOL_METHODS.nodesSettings, { method: PROTOCOL_METHODS.agentNodeSettings }],
  [PROTOCOL_METHODS.nodesUpdateSettings, { method: PROTOCOL_METHODS.agentNodeUpdateSettings }],
  [PROTOCOL_METHODS.nodesSetProvider, { method: PROTOCOL_METHODS.agentNodeSetProvider }],
  [PROTOCOL_METHODS.nodesRemoveProvider, { method: PROTOCOL_METHODS.agentNodeRemoveProvider }],
  [PROTOCOL_METHODS.nodesSetManualModel, { method: PROTOCOL_METHODS.agentNodeSetManualModel }],
  [PROTOCOL_METHODS.nodesRemoveManualModel, { method: PROTOCOL_METHODS.agentNodeRemoveManualModel }],
  [PROTOCOL_METHODS.nodesCommands, { method: PROTOCOL_METHODS.agentNodeCommands }],
  [PROTOCOL_METHODS.nodesListFolders, { method: PROTOCOL_METHODS.agentNodeListFolders }],
  [PROTOCOL_METHODS.nodesSetProjectFolder, { method: PROTOCOL_METHODS.agentNodeSetProjectFolder }],
  [PROTOCOL_METHODS.nodesSidecarStatus, { method: PROTOCOL_METHODS.agentSidecarStatus }],
  [
    PROTOCOL_METHODS.nodesSidecarInstall,
    { method: PROTOCOL_METHODS.agentSidecarInstall, timeoutMs: SIDECAR_INSTALL_TIMEOUT_MS },
  ],
  [
    PROTOCOL_METHODS.nodesSidecarUpdate,
    { method: PROTOCOL_METHODS.agentSidecarUpdate, timeoutMs: SIDECAR_INSTALL_TIMEOUT_MS },
  ],
  [PROTOCOL_METHODS.nodesSidecarStart, { method: PROTOCOL_METHODS.agentSidecarStart, timeoutMs: 60_000 }],
  [PROTOCOL_METHODS.nodesSidecarCredentials, { method: PROTOCOL_METHODS.agentSidecarCredentials }],
  [PROTOCOL_METHODS.nodesSidecarDeleteCredential, { method: PROTOCOL_METHODS.agentSidecarDeleteCredential }],
  [PROTOCOL_METHODS.nodesSidecarOAuthStart, { method: PROTOCOL_METHODS.agentSidecarOAuthStart }],
  [PROTOCOL_METHODS.nodesSidecarOAuthStatus, { method: PROTOCOL_METHODS.agentSidecarOAuthStatus }],
  [PROTOCOL_METHODS.nodesSidecarOAuthCallback, { method: PROTOCOL_METHODS.agentSidecarOAuthCallback }],
  [PROTOCOL_METHODS.nodesSidecarOAuthCancel, { method: PROTOCOL_METHODS.agentSidecarOAuthCancel }],
]);

/** Requests about one session that its owning node answers as they are. */
const SESSION_RELAY = new Map<string, string>([
  [PROTOCOL_METHODS.sessionsCancel, PROTOCOL_METHODS.agentSessionCancel],
  [PROTOCOL_METHODS.sessionsGetConfig, PROTOCOL_METHODS.agentSessionGetConfig],
  [PROTOCOL_METHODS.sessionsSnapshots, PROTOCOL_METHODS.agentSessionSnapshots],
]);

function rawDataToString(data: RawData): string {
  if (Array.isArray(data)) return Buffer.concat(data).toString("utf8");
  if (Buffer.isBuffer(data)) return data.toString("utf8");
  return Buffer.from(data).toString("utf8");
}

function failUpgrade(socket: Duplex, status: number, message: string): void {
  if (socket.destroyed) return;
  const body = JSON.stringify({ error: { code: String(status), message } });
  socket.write(
    [
      `HTTP/1.1 ${status} Error`,
      "Connection: close",
      "Content-Type: application/json",
      `Content-Length: ${Buffer.byteLength(body)}`,
      "",
      body,
    ].join("\r\n"),
  );
  socket.destroy();
}

/**
 * PiNest internal JSON-RPC 2.0 WebSocket relay (GUI ↔ Hub ↔ Node).
 */
export class WebSocketRelay {
  private readonly hub: Hub;
  private readonly verifier: TokenVerifier;
  private readonly logger: Logger;
  private readonly path: string;
  private readonly nodeRequestTimeoutMs: number;
  private readonly heartbeatTimeoutMs: number;
  private readonly wss: WebSocketServer;

  private readonly clients = new Set<ClientState>();
  private readonly nodeClients = new Map<string, ClientState>();
  private readonly sessionSubscribers = new Map<string, Set<ClientState>>();
  private readonly pendingNode = new Map<string, PendingNodeRequest>();
  private nextRelayId = 1;
  private readonly sweeper: NodeJS.Timeout;

  constructor(options: WebSocketRelayOptions) {
    this.hub = options.hub;
    this.verifier = options.verifier;
    this.logger = options.logger;
    this.path = options.path ?? "/ws";
    this.nodeRequestTimeoutMs =
      options.nodeRequestTimeoutMs ?? DEFAULT_NODE_REQUEST_TIMEOUT_MS;
    this.heartbeatTimeoutMs =
      options.heartbeatTimeoutMs ?? DEFAULT_HEARTBEAT_TIMEOUT_MS;

    this.wss = new WebSocketServer({
      noServer: true,
      maxPayload: options.maxPayloadBytes ?? DEFAULT_MAX_PAYLOAD_BYTES,
    });

    const interval =
      options.heartbeatIntervalMs ?? DEFAULT_HEARTBEAT_INTERVAL_MS;
    this.sweeper = setInterval(() => this.sweepNodes(), interval);
    this.sweeper.unref();
  }

  async handleUpgrade(
    request: IncomingMessage,
    socket: Duplex,
    head: Buffer,
  ): Promise<void> {
    const url = new URL(request.url ?? "/", "http://localhost");
    if (url.pathname !== this.path) {
      failUpgrade(socket, 404, "Not found");
      return;
    }
    let principal: AuthPrincipal;
    try {
      principal = await authenticateBearer(this.verifier, request.headers.authorization);
      requireAnyScope(principal, WS_CONNECT_SCOPES);
    } catch (error) {
      const status = error instanceof AuthorizationError ? 403 : 401;
      failUpgrade(
        socket,
        status,
        error instanceof Error ? error.message : "Unauthorized",
      );
      return;
    }

    this.wss.handleUpgrade(request, socket, head, (ws) => {
      this.attachClient(ws, principal);
    });
  }

  async close(): Promise<void> {
    clearInterval(this.sweeper);
    for (const client of [...this.clients]) {
      this.cleanupClient(client);
      client.ws.close(1001, "Hub shutting down");
    }
    await new Promise<void>((resolve) => this.wss.close(() => resolve()));
  }

  private attachClient(ws: WebSocket, principal: AuthPrincipal): void {
    const client: ClientState = {
      id: newUuidv7(),
      ws,
      principal,
      role: "unknown",
      nodeId: null,
      epoch: 0,
      lastSeenAt: Date.now(),
      subscriptions: new Map(),
      notificationTail: Promise.resolve(),
    };
    this.clients.add(client);

    ws.on("message", (data) => {
      client.lastSeenAt = Date.now();
      this.handleMessage(client, rawDataToString(data));
    });
    ws.on("close", () => this.cleanupClient(client));
    ws.on("error", (err) => {
      this.logger.error(`WS client ${client.id} error`, err);
      this.cleanupClient(client);
    });
  }

  private cleanupClient(client: ClientState): void {
    if (!this.clients.delete(client)) return;

    for (const unsub of client.subscriptions.values()) {
      unsub();
    }
    client.subscriptions.clear();

    for (const [sid, subs] of this.sessionSubscribers) {
      subs.delete(client);
      if (subs.size === 0) this.sessionSubscribers.delete(sid);
    }

    if (client.role === "node" && client.nodeId !== null) {
      const current = this.nodeClients.get(client.nodeId);
      if (current === client) {
        this.nodeClients.delete(client.nodeId);
        this.hub.nodes.markOffline(client.nodeId, client.epoch);
        this.rejectPendingForNode(client.nodeId);
        this.broadcastNodesChanged();
      }
    }
  }

  private rejectPendingForNode(nodeId: string): void {
    for (const [key, pending] of this.pendingNode) {
      if (pending.nodeId !== nodeId) continue;
      this.pendingNode.delete(key);
      if (pending.timer !== null) clearTimeout(pending.timer);
      pending.resolve({
        ok: false,
        error: toJsonRpcError(new NodeDisconnectedError(nodeId)),
      });
    }
  }

  private sweepNodes(): void {
    const now = Date.now();
    for (const [nodeId, client] of [...this.nodeClients]) {
      if (now - client.lastSeenAt > this.heartbeatTimeoutMs) {
        this.logger.info(`Node ${nodeId} heartbeat timed out`);
        client.ws.close(4002, "Heartbeat timeout");
        this.cleanupClient(client);
      }
    }
  }

  private send(client: ClientState, message: unknown): void {
    if (client.ws.readyState !== WebSocket.OPEN) return;
    client.ws.send(JSON.stringify(message));
  }

  private broadcastToUis(method: string, params: Record<string, unknown>): void {
    const payload = jsonRpcNotification(method, params);
    for (const client of this.clients) {
      if (client.role === "ui") {
        this.send(client, payload);
      }
    }
  }

  private broadcastToSession(
    sessionId: string,
    method: string,
    params: Record<string, unknown>,
  ): void {
    const payload = jsonRpcNotification(method, params);
    const subs = this.sessionSubscribers.get(sessionId);
    if (subs === undefined) return;
    for (const client of subs) {
      this.send(client, payload);
    }
  }

  private broadcastNodesChanged(): void {
    this.broadcastToUis(PROTOCOL_METHODS.hubNodesChanged, {
      nodes: this.hub.nodes.list(),
    });
  }

  /** A listing's contents or a session's status changed; UIs re-read the list. */
  private broadcastSessionsChanged(): void {
    this.broadcastToUis(PROTOCOL_METHODS.hubSessionsChanged, {});
  }

  /**
   * Tell every connected node that Hub-owned skill and MCP definitions changed
   * so it can sync without waiting for the next restart.
   */
  notifyDefinitionsChanged(): void {
    const payload = jsonRpcNotification(
      PROTOCOL_METHODS.definitionsChanged,
      {},
    );
    for (const client of this.nodeClients.values()) {
      this.send(client, payload);
    }
  }

  private handleMessage(client: ClientState, raw: string): void {
    let parsed: unknown;
    try {
      parsed = JSON.parse(raw);
    } catch {
      this.send(
        client,
        jsonRpcErrorResponse(null, {
          code: JSON_RPC_ERROR_CODES.parseError,
          message: "Invalid JSON",
        }),
      );
      return;
    }

    let message: AnyRequest | AnyNotification | AnyResponse;
    try {
      message = parseJsonRpcMessage(parsed);
    } catch (error) {
      this.send(
        client,
        jsonRpcErrorResponse(null, {
          code: JSON_RPC_ERROR_CODES.invalidRequest,
          message:
            error instanceof Error ? error.message : "Invalid JSON-RPC message",
        }),
      );
      return;
    }

    if (isJsonRpcRequest(message)) {
      void this.handleRequest(client, message).catch((error) => {
        const rpcErr = toJsonRpcError(error);
        this.send(client, jsonRpcErrorResponse(message.id, rpcErr));
      });
      return;
    }

    if (isJsonRpcNotification(message)) {
      client.notificationTail = client.notificationTail
        .then(() => this.handleNotification(client, message))
        .catch((error) => {
          this.logger.error(
            `Node ${client.nodeId ?? "unknown"} notification failed`,
            error,
          );
        });
      return;
    }

    this.handleResponse(client, message);
  }

  private handleResponse(client: ClientState, response: AnyResponse): void {
    if (client.role !== "node") return;
    const key = String(response.id);
    const pending = this.pendingNode.get(key);
    if (pending === undefined || pending.client !== client) return;
    this.pendingNode.delete(key);
    if (pending.timer !== null) clearTimeout(pending.timer);
    if ("error" in response) {
      pending.resolve({ ok: false, error: response.error });
    } else {
      pending.resolve({ ok: true, result: response.result });
    }
  }

  private async handleNotification(
    client: ClientState,
    notification: AnyNotification,
  ): Promise<void> {
    if (client.role !== "node") return;
    const params = isRecord(notification.params) ? notification.params : {};
    const sessionId =
      typeof params["session_id"] === "string" ? params["session_id"] : null;
    if (sessionId === null) return;
    const session = await this.hub.getSession(sessionId);
    if (
      client.nodeId === null ||
      session === null ||
      session.node_id !== client.nodeId
    ) {
      this.logger.error(
        `Node ${client.nodeId ?? "unknown"} cannot emit events for session ${sessionId}`,
      );
      return;
    }

    if (notification.method === PROTOCOL_METHODS.sessionStream) {
      this.broadcastToSession(sessionId, PROTOCOL_METHODS.sessionStream, params);
      return;
    }

    if (
      notification.method === PROTOCOL_METHODS.sessionPermissionRequested &&
      sessionId.length > 0
    ) {
      const req = params as unknown as PermissionRequestedNotification;
      this.hub.notePendingPermission(req);
      this.broadcastToUis(PROTOCOL_METHODS.sessionPermissionRequested, params);
      this.broadcastSessionsChanged();
      return;
    }

  }

  private requireRole(client: ClientState, expected: "node" | "ui"): void {
    if (client.role === "unknown") {
      client.role = expected;
    } else if (client.role !== expected) {
      throw new ValidationError(
        "role",
        `Connection already bound to role ${client.role}`,
      );
    }
  }

  private requireNodeBinding(client: ClientState, nodeId: string): void {
    if (client.nodeId === null) {
      throw new AuthorizationError(
        "Register a node before sending node-scoped operations",
        ["hub:node"],
      );
    }
    if (client.nodeId !== nodeId) {
      throw new AuthorizationError(
        `This connection belongs to node ${client.nodeId}, not ${nodeId}`,
        ["hub:node"],
      );
    }
  }

  private async callNode(
    nodeId: string,
    method: string,
    params: Record<string, unknown>,
    timeoutMs: number | null = this.nodeRequestTimeoutMs,
  ): Promise<unknown> {
    const nodeClient = this.nodeClients.get(nodeId);
    if (nodeClient === undefined) {
      throw new NodeNotFoundError(nodeId);
    }
    const id: JsonRpcId = `hub-${this.nextRelayId++}`;
    const outcome = await new Promise<NodeCallOutcome>((resolve) => {
      const timer =
        timeoutMs === null
          ? null
          : setTimeout(() => {
              this.pendingNode.delete(String(id));
              resolve({
                ok: false,
                error: {
                  code: -32010,
                  message: `Node ${nodeId} timed out handling ${method}`,
                },
              });
            }, timeoutMs);
      this.pendingNode.set(String(id), {
        nodeId,
        client: nodeClient,
        resolve,
        timer,
      });
      this.send(nodeClient, jsonRpcRequest(id, method, params));
    });

    if (!outcome.ok) {
      throw new JsonRpcCallError(
        outcome.error.code,
        outcome.error.message,
        outcome.error.data,
      );
    }
    return outcome.result;
  }

  private async handleRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const nodeRelay = NODE_RELAY.get(request.method);
    if (nodeRelay !== undefined) {
      requireAnyScope(client.principal, ["hub:ui"]);
      this.requireRole(client, "ui");
      const { node_id: nodeId, params } = parseNodeAddressedParams(request.params);
      const result = await this.callNode(
        nodeId,
        nodeRelay.method,
        params,
        nodeRelay.timeoutMs,
      );
      this.send(client, jsonRpcResultResponse(request.id, result));
      return;
    }
    const sessionRelay = SESSION_RELAY.get(request.method);
    if (sessionRelay !== undefined) {
      requireAnyScope(client.principal, ["hub:ui"]);
      this.requireRole(client, "ui");
      const target = parseSessionTarget(request.params);
      const nodeId = await this.ownerNodeForSession(target.session_id);
      const result = await this.callNode(nodeId, sessionRelay, { ...target });
      this.send(client, jsonRpcResultResponse(request.id, result));
      return;
    }

    switch (request.method) {
      case PROTOCOL_METHODS.nodeRegister: {
        requireAnyScope(client.principal, ["hub:node"]);
        this.requireRole(client, "node");
        const params = parseNodeRegisterParams(request.params);
        if (
          client.principal.nodeId !== undefined &&
          client.principal.nodeId !== null &&
          client.principal.nodeId !== params.node_id
        ) {
          throw new AuthorizationError(
            `Token bound to node ${client.principal.nodeId}`,
            ["hub:node"],
          );
        }
        if (client.nodeId !== null && client.nodeId !== params.node_id) {
          throw new AuthorizationError(
            `Connection is already bound to node ${client.nodeId}`,
            ["hub:node"],
          );
        }
        const prev = this.nodeClients.get(params.node_id);
        await this.hub.registerNode(params);
        if (prev !== undefined && prev !== client) {
          prev.ws.close(4001, "Replaced by newer node epoch");
          this.cleanupClient(prev);
        }
        client.nodeId = params.node_id;
        client.epoch = params.epoch ?? 0;
        this.nodeClients.set(params.node_id, client);
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            node_id: params.node_id,
            registered_at: nowRfc3339(),
            epoch: client.epoch,
          }),
        );
        this.broadcastNodesChanged();
        return;
      }

      case PROTOCOL_METHODS.nodeHeartbeat: {
        requireAnyScope(client.principal, ["hub:node"]);
        this.requireRole(client, "node");
        const params = parseNodeHeartbeatParams(request.params);
        this.requireNodeBinding(client, params.node_id);
        this.hub.nodes.heartbeat(params.node_id, params.epoch);
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            node_id: params.node_id,
            online: true,
            server_time: nowRfc3339(),
          }),
        );
        return;
      }

      case PROTOCOL_METHODS.nodeStatus: {
        requireAnyScope(client.principal, ["hub:node"]);
        this.requireRole(client, "node");
        const params = parseNodeStatusParams(request.params);
        this.requireNodeBinding(client, params.node_id);
        this.hub.nodes.updateStatus(params.node_id, params.epoch, {
          config: params.config,
          projects: params.projects,
        });
        this.send(client, jsonRpcResultResponse(request.id, { ok: true }));
        this.broadcastNodesChanged();
        return;
      }

      case PROTOCOL_METHODS.hubHello: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            protocol_version: PROTOCOL_VERSION,
            hub_version: HUB_VERSION,
          }),
        );
        return;
      }

      case PROTOCOL_METHODS.nodesList: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        this.send(
          client,
          jsonRpcResultResponse(request.id, { nodes: this.hub.nodes.list() }),
        );
        return;
      }

      case PROTOCOL_METHODS.nodesModels: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        const params = parseNodesModelsParams(request.params);
        const result = await this.callNode(
          params.node_id,
          PROTOCOL_METHODS.agentNodeModels,
          {},
        );
        this.send(client, jsonRpcResultResponse(request.id, result));
        return;
      }

      case PROTOCOL_METHODS.nodesSetDefaults: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseNodesSetDefaultsParams(request.params);
        const result = await this.callNode(
          params.node_id,
          PROTOCOL_METHODS.agentNodeSetDefaults,
          {
            model: params.model,
            ...(params.thinking_level === undefined
              ? {}
              : { thinking_level: params.thinking_level }),
          },
        );
        this.send(client, jsonRpcResultResponse(request.id, result));
        return;
      }

      case PROTOCOL_METHODS.sessionsList: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        const params = parseSessionsListParams(request.params);
        const sessions = await this.hub.listSessions(params);
        this.send(client, jsonRpcResultResponse(request.id, { sessions }));
        return;
      }

      case PROTOCOL_METHODS.sessionsCreate: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseSessionsCreateParams(request.params);
        const cwd =
          params.local_path !== undefined
            ? params.local_path
            : params.project_id !== undefined
              ? this.hub.nodes.localPathForProject(
                  params.node_id,
                  params.project_id,
                )
              : undefined;
        const created = (await this.callNode(
          params.node_id,
          PROTOCOL_METHODS.agentSessionCreate,
          {
            ...(cwd === undefined ? {} : { cwd }),
            ...(params.project_id === undefined
              ? {}
              : { project_id: params.project_id }),
            ...(params.model === undefined ? {} : { model: params.model }),
            ...(params.thinking_level === undefined
              ? {}
              : { thinking_level: params.thinking_level }),
          },
          60_000,
        )) as {
          session_id: string;
          project_id: string | null;
          cwd: string;
          config_options?: unknown[];
          available_commands?: unknown[];
        };
        await this.hub.registerSession({
          session_id: created.session_id,
          node_id: params.node_id,
          project_id: created.project_id,
          cwd: created.cwd,
          created_at: nowRfc3339(),
        });
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            session_id: created.session_id,
            node_id: params.node_id,
            project_id: created.project_id,
            cwd: created.cwd,
            ...(created.config_options === undefined
              ? {}
              : { config_options: created.config_options }),
            ...(created.available_commands === undefined
              ? {}
              : { available_commands: created.available_commands }),
          }),
        );
        this.broadcastSessionsChanged();
        return;
      }

      case PROTOCOL_METHODS.sessionsSubscribe: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        const params = parseSessionsSubscribeParams(request.params);
        if (client.subscriptions.has(params.session_id)) {
          throw new AlreadySubscribedError(params.session_id);
        }

        const buffered: CanonicalEvent[] = [];
        let ready = false;
        const unsub = await this.hub.stream.subscribe(
          params.session_id,
          params.after_event_id,
          (event) => {
            if (!ready) {
              buffered.push(event);
            } else {
              this.send(
                client,
                jsonRpcNotification(PROTOCOL_METHODS.hubEvent, { event }),
              );
            }
          },
        );
        client.subscriptions.set(params.session_id, unsub);
        let subs = this.sessionSubscribers.get(params.session_id);
        if (subs === undefined) {
          subs = new Set();
          this.sessionSubscribers.set(params.session_id, subs);
        }
        subs.add(client);

        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            session_id: params.session_id,
            after_event_id: params.after_event_id ?? null,
          }),
        );
        ready = true;
        for (const event of buffered) {
          this.send(
            client,
            jsonRpcNotification(PROTOCOL_METHODS.hubEvent, { event }),
          );
        }
        return;
      }

      case PROTOCOL_METHODS.sessionsUnsubscribe: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        const { session_id: sessionId } = parseSessionTarget(request.params);
        client.subscriptions.get(sessionId)?.();
        client.subscriptions.delete(sessionId);
        const subs = this.sessionSubscribers.get(sessionId);
        subs?.delete(client);
        if (subs?.size === 0) this.sessionSubscribers.delete(sessionId);
        this.send(client, jsonRpcResultResponse(request.id, { ok: true }));
        return;
      }

      case PROTOCOL_METHODS.sessionsPrompt: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseSessionsPromptParams(request.params);
        const nodeId = await this.ownerNodeForSession(params.session_id);
        const lease = this.hub.locks.acquire(params.session_id, client.id);
        this.broadcastSessionsChanged();
        try {
          const result = await this.callNode(
            nodeId,
            PROTOCOL_METHODS.agentSessionPrompt,
            { session_id: params.session_id, blocks: params.blocks },
            null,
          );
          this.send(client, jsonRpcResultResponse(request.id, result));
        } finally {
          this.hub.locks.release(params.session_id, lease.token);
          this.hub.clearPendingPermissions(params.session_id);
          this.broadcastSessionsChanged();
        }
        return;
      }

      case PROTOCOL_METHODS.sessionsSteer: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseSessionsSteerParams(request.params);
        const nodeId = await this.ownerNodeForSession(params.session_id);
        const result = await this.callNode(
          nodeId,
          PROTOCOL_METHODS.agentSessionSteer,
          { session_id: params.session_id, text: params.text },
        );
        this.send(client, jsonRpcResultResponse(request.id, result));
        return;
      }

      case PROTOCOL_METHODS.sessionsSetConfig: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseSessionsSetConfigParams(request.params);
        const nodeId = await this.ownerNodeForSession(params.session_id);
        const result = await this.callNode(
          nodeId,
          PROTOCOL_METHODS.agentSessionSetConfig,
          {
            session_id: params.session_id,
            config_id: params.config_id,
            value: params.value,
          },
        );
        this.send(client, jsonRpcResultResponse(request.id, result));
        return;
      }

      case PROTOCOL_METHODS.sessionsSetTitle: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseSessionsSetTitleParams(request.params);
        await this.hub.setSessionTitle(params.session_id, params.title);
        this.send(client, jsonRpcResultResponse(request.id, { ok: true }));
        this.broadcastSessionsChanged();
        return;
      }

      case PROTOCOL_METHODS.projectsSetName: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parseProjectsSetNameParams(request.params);
        await this.hub.setProjectName(params.project_id, params.name);
        this.send(client, jsonRpcResultResponse(request.id, { ok: true }));
        this.broadcastToUis(PROTOCOL_METHODS.hubProjectsChanged, {});
        return;
      }

      case PROTOCOL_METHODS.permissionsList: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        this.requireRole(client, "ui");
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            permissions: this.hub.listPendingPermissions(),
          }),
        );
        return;
      }

      case PROTOCOL_METHODS.permissionsRespond: {
        requireAnyScope(client.principal, ["hub:ui"]);
        this.requireRole(client, "ui");
        const params = parsePermissionsRespondParams(request.params);
        const nodeId = await this.ownerNodeForSession(params.session_id);
        this.hub.clearPendingPermission(params.session_id, params.request_id);
        this.broadcastSessionsChanged();
        const result = await this.callNode(
          nodeId,
          PROTOCOL_METHODS.agentPermissionRespond,
          {
            session_id: params.session_id,
            request_id: params.request_id,
            decision: params.decision,
          },
        );
        this.send(client, jsonRpcResultResponse(request.id, result));
        return;
      }

      default:
        throw new JsonRpcCallError(
          JSON_RPC_ERROR_CODES.methodNotFound,
          `Unknown method: ${request.method}`,
        );
    }
  }

  private async ownerNodeForSession(sessionId: string): Promise<string> {
    const session = await this.hub.getSession(sessionId);
    if (session === null) {
      throw new SessionNotFoundError(sessionId);
    }
    return session.node_id;
  }
}

import type { IncomingMessage } from "node:http";
import type { Duplex } from "node:stream";
import { WebSocket, WebSocketServer, type RawData } from "ws";
import {
  ACP_EXTENSION_METHODS,
  ACP_METHODS,
  HUB_ERROR_CODES,
  JSON_RPC_ERROR_CODES,
  JsonRpcCallError,
  ValidationError,
  expectArray,
  expectRecord,
  expectString,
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
  parseNodesListParams,
  parseNodesModelsParams,
  parseNodesSetDefaultsParams,
  parseProxyEventNotification,
  parseProxyNeedsHumanNotification,
  parseSessionClaimParams,
  parseSessionSteeringParams,
  parseSessionsBindParams,
  parseSessionsCreateParams,
  parseSessionsListParams,
  parseSessionsOwnershipParams,
  parseSessionsSubscribeParams,
  type AnyNotification,
  type AnyRequest,
  type AnyResponse,
  type CanonicalEvent,
  type JsonRpcErrorObject,
  type JsonRpcId,
  type NodeStatusParams,
  type SessionOwnership,
  WS_CONNECT_SCOPES,
} from "@pi-nest/shared";
import {
  AuthenticationError,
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
  NoSubscriberError,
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
}

interface PendingNodeRequest {
  nodeId: string;
  client: ClientState;
  resolve: (outcome: NodeCallOutcome) => void;
  timer: NodeJS.Timeout | null;
}

interface PendingClientRequest {
  client: ClientState;
  nodeId: string;
  nodeRequestId: JsonRpcId;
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
const DEFAULT_MAX_PAYLOAD_BYTES = 16 * 1024 * 1024;
const DEFAULT_HEARTBEAT_INTERVAL_MS = 15_000;
const DEFAULT_HEARTBEAT_TIMEOUT_MS = 45_000;

const LONG_RUNNING_METHODS: ReadonlySet<string> = new Set([
  ACP_METHODS.agent.session.prompt,
  ACP_METHODS.agent.session.load,
  ACP_METHODS.agent.session.resume,
]);

function rawDataToString(data: RawData): string {
  if (Array.isArray(data)) {
    return Buffer.concat(data).toString("utf8");
  }
  if (Buffer.isBuffer(data)) {
    return data.toString("utf8");
  }
  return Buffer.from(data).toString("utf8");
}

function normalizeLocalPath(value: string): string {
  return value.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

function isAbsolutePath(value: string): boolean {
  return /^[A-Za-z]:[\\/]/.test(value) || value.startsWith("/") || value.startsWith("\\\\");
}

function failUpgrade(
  socket: Duplex,
  status: number,
  message: string,
  extraHeaders: readonly string[] = [],
): void {
  if (socket.destroyed) {
    return;
  }
  const body = JSON.stringify({
    error: {
      code: status === 401 ? "unauthorized" : status === 403 ? "forbidden" : "not_found",
      message,
    },
  });
  const reason =
    status === 401 ? "Unauthorized" : status === 403 ? "Forbidden" : "Not Found";
  const lines = [
    `HTTP/1.1 ${status} ${reason}`,
    "Connection: close",
    "Content-Type: application/json",
    `Content-Length: ${Buffer.byteLength(body)}`,
    ...extraHeaders,
    "",
    body,
  ];
  socket.write(`${lines.join("\r\n")}\r\n`);
  socket.destroy();
}

function sessionIdOf(params: unknown): string | null {
  if (!isRecord(params)) {
    return null;
  }
  const value = params["sessionId"];
  return typeof value === "string" && value.length > 0 ? value : null;
}

function metaOf(params: unknown): Record<string, unknown> {
  if (!isRecord(params)) {
    return {};
  }
  const meta = params["_meta"];
  return isRecord(meta) ? meta : {};
}

function projectIdOfMeta(params: unknown): string | null {
  const value = metaOf(params)["pi-nest/project_id"];
  return typeof value === "string" && value.length > 0 ? value : null;
}

function nodeIdOfMeta(params: unknown): string | null {
  const value = metaOf(params)["pi-nest/node_id"];
  return typeof value === "string" && value.length > 0 ? value : null;
}

/**
 * The model/thought-level selectors a node returned with a session response.
 * The Hub passes them through verbatim; their contract lives in the node.
 */
function sessionConfigOptionsOf(
  result: Record<string, unknown>,
): Array<Record<string, unknown>> | null {
  const value = result["configOptions"];
  if (!Array.isArray(value)) {
    return null;
  }
  return value.filter(isRecord) as Array<Record<string, unknown>>;
}

/** The slash commands a node returned with a session response. */
function sessionAvailableCommandsOf(
  result: Record<string, unknown>,
): Array<Record<string, unknown>> | null {
  const value = result["availableCommands"];
  if (!Array.isArray(value)) {
    return null;
  }
  return value.filter(isRecord) as Array<Record<string, unknown>>;
}

/**
 * ACP-over-WebSocket relay. Nodes register outbound and UIs talk JSON-RPC 2.0
 * to the same endpoint. Standard ACP lifecycle requests are answered or routed
 * by the Hub; harness-specific methods stay behind the `_hub/` prefix.
 */
export class WebSocketRelay {
  private readonly hub: Hub;
  private readonly verifier: TokenVerifier;
  private readonly logger: Logger;
  private readonly path: string;
  private readonly nodeRequestTimeoutMs: number;
  private readonly heartbeatTimeoutMs: number;
  private readonly server: WebSocketServer;
  private readonly heartbeatTimer: NodeJS.Timeout;
  private readonly clients = new Set<ClientState>();
  private readonly nodeConnections = new Map<string, ClientState>();
  private readonly sessionClients = new Map<string, Set<ClientState>>();
  private readonly pendingNodeRequests = new Map<number, PendingNodeRequest>();
  private readonly pendingClientRequests = new Map<number, PendingClientRequest>();
  private nextHubRequestId = 1;
  private closing = false;

  constructor(options: WebSocketRelayOptions) {
    this.hub = options.hub;
    this.verifier = options.verifier;
    this.logger = options.logger;
    this.path = options.path ?? "/ws";
    this.nodeRequestTimeoutMs =
      options.nodeRequestTimeoutMs ?? DEFAULT_NODE_REQUEST_TIMEOUT_MS;
    this.heartbeatTimeoutMs =
      options.heartbeatTimeoutMs ?? DEFAULT_HEARTBEAT_TIMEOUT_MS;
    const heartbeatIntervalMs =
      options.heartbeatIntervalMs ?? DEFAULT_HEARTBEAT_INTERVAL_MS;
    this.server = new WebSocketServer({
      noServer: true,
      maxPayload: options.maxPayloadBytes ?? DEFAULT_MAX_PAYLOAD_BYTES,
    });
    this.heartbeatTimer = setInterval(() => {
      this.sweepHeartbeats();
    }, Math.max(1, Math.min(heartbeatIntervalMs, this.heartbeatTimeoutMs)));
    this.heartbeatTimer.unref();
  }

  handleUpgrade(
    request: IncomingMessage,
    socket: Duplex,
    head: Buffer,
  ): void {
    void this.upgrade(request, socket, head).catch((error: unknown) => {
      this.logger.error("WebSocket upgrade failed", error);
      if (!socket.destroyed) {
        socket.destroy();
      }
    });
  }

  async close(): Promise<void> {
    if (this.closing) {
      return;
    }
    this.closing = true;
    clearInterval(this.heartbeatTimer);
    for (const client of this.clients) {
      try {
        client.ws.close(1001, "Hub is shutting down");
      } catch {
        client.ws.terminate();
      }
    }

    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        for (const client of this.clients) {
          client.ws.terminate();
        }
        resolve();
      }, 1000);
      this.server.close(() => {
        clearTimeout(timer);
        resolve();
      });
    });
  }

  private async upgrade(
    request: IncomingMessage,
    socket: Duplex,
    head: Buffer,
  ): Promise<void> {
    let pathname: string;
    try {
      pathname = new URL(request.url ?? "/", "http://hub.local").pathname;
    } catch {
      failUpgrade(socket, 404, "Invalid WebSocket path");
      return;
    }
    if (pathname !== this.path) {
      failUpgrade(socket, 404, "WebSocket route not found");
      return;
    }

    const header = request.headers.authorization;
    let principal: AuthPrincipal;
    try {
      principal = await authenticateBearer(
        this.verifier,
        Array.isArray(header) ? null : header,
      );
      requireAnyScope(principal, WS_CONNECT_SCOPES);
    } catch (error) {
      if (error instanceof AuthenticationError) {
        failUpgrade(socket, 401, "Authentication required", [
          "WWW-Authenticate: Bearer",
        ]);
        return;
      }
      if (error instanceof AuthorizationError) {
        failUpgrade(socket, 403, "Credential has no Hub scope");
        return;
      }
      throw error;
    }

    this.server.handleUpgrade(request, socket, head, (ws) => {
      this.attach(ws, principal);
    });
  }

  private attach(ws: WebSocket, principal: AuthPrincipal): void {
    const client: ClientState = {
      id: newUuidv7(),
      ws,
      principal,
      role: "unknown",
      nodeId: null,
      epoch: 0,
      lastSeenAt: Date.now(),
      subscriptions: new Map(),
    };
    this.clients.add(client);
    this.logger.info(
      `WebSocket client ${client.id} connected as ${principal.subject}`,
    );

    ws.on("message", (data) => {
      void this.onMessage(client, data).catch((error: unknown) => {
        this.logger.error(`WebSocket message failed for ${client.id}`, error);
      });
    });
    ws.on("close", () => {
      this.cleanup(client);
    });
    ws.on("error", (error) => {
      this.logger.error(`WebSocket error for ${client.id}`, error);
    });
  }

  private async onMessage(client: ClientState, data: RawData): Promise<void> {
    let parsed: unknown;
    try {
      parsed = JSON.parse(rawDataToString(data)) as unknown;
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

    let message;
    try {
      message = parseJsonRpcMessage(parsed);
    } catch (error) {
      this.send(
        client,
        jsonRpcErrorResponse(null, {
          code: JSON_RPC_ERROR_CODES.invalidRequest,
          message:
            error instanceof ValidationError
              ? error.message
              : "Invalid JSON-RPC message",
        }),
      );
      return;
    }

    if (isJsonRpcRequest(message)) {
      await this.handleRequest(client, message);
      return;
    }
    if (isJsonRpcNotification(message)) {
      await this.handleNotification(client, message);
      return;
    }
    this.handleResponse(client, message);
  }

  private async handleRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    try {
      if (client.role === "node") {
        if (request.method === ACP_EXTENSION_METHODS.nodesHeartbeat) {
          requireAnyScope(client.principal, ["hub:node"]);
          this.handleHeartbeat(client, request);
          return;
        }
        if (request.method === ACP_EXTENSION_METHODS.sessionsClaim) {
          requireAnyScope(client.principal, ["hub:node"]);
          await this.handleClaim(client, request);
          return;
        }
        if (request.method === ACP_EXTENSION_METHODS.sessionsBind) {
          requireAnyScope(client.principal, ["hub:node"]);
          await this.bindSession(client, request);
          return;
        }
        if (request.method === ACP_EXTENSION_METHODS.sessionSteering) {
          await this.handleSteering(client, request);
          return;
        }
        this.handleNodeRequest(client, request);
        return;
      }

      if (request.method === ACP_EXTENSION_METHODS.nodesRegister) {
        requireAnyScope(client.principal, ["hub:node"]);
        await this.registerNode(client, request);
        return;
      }
      if (request.method === ACP_EXTENSION_METHODS.nodesHeartbeat) {
        requireAnyScope(client.principal, ["hub:node"]);
        this.handleHeartbeat(client, request);
        return;
      }
      if (request.method === ACP_EXTENSION_METHODS.sessionsClaim) {
        requireAnyScope(client.principal, ["hub:node"]);
        await this.handleClaim(client, request);
        return;
      }

      if (request.method === ACP_METHODS.agent.initialize) {
        this.ensureUi(client);
        requireAnyScope(client.principal, ["hub:ui"]);
        this.send(client, jsonRpcResultResponse(request.id, initializeResult()));
        return;
      }
      if (request.method === ACP_METHODS.agent.session.new) {
        this.ensureUi(client);
        requireAnyScope(client.principal, ["hub:ui"]);
        await this.handleStandardNew(client, request);
        return;
      }
      if (request.method === ACP_METHODS.agent.session.list) {
        this.ensureUi(client);
        requireAnyScope(client.principal, ["hub:ui"]);
        await this.handleStandardList(client, request);
        return;
      }
      if (
        request.method === ACP_METHODS.agent.session.load ||
        request.method === ACP_METHODS.agent.session.resume
      ) {
        this.ensureUi(client);
        requireAnyScope(client.principal, ["hub:ui"]);
        await this.handleLoadOrResume(client, request);
        return;
      }
      if (request.method === ACP_METHODS.agent.session.close) {
        this.ensureUi(client);
        requireAnyScope(client.principal, ["hub:ui"]);
        await this.handleSessionClose(client, request);
        return;
      }
      if (request.method.startsWith("_hub/")) {
        await this.handleHubRequest(client, request);
        return;
      }
      if (request.method === ACP_EXTENSION_METHODS.sessionSteering) {
        await this.handleSteering(client, request);
        return;
      }
      if (
        request.method === ACP_EXTENSION_METHODS.sessionSetWorkspace ||
        request.method === ACP_EXTENSION_METHODS.sessionSetTitle
      ) {
        await this.forwardWorkspaceRequest(client, request);
        return;
      }
      if (request.method.startsWith("_")) {
        throw JsonRpcCallError.methodNotFound(request.method);
      }
      await this.forwardAcpRequest(client, request);
    } catch (error) {
      this.respondWithError(client, request.id, error);
    }
  }

  private handleNodeRequest(
    client: ClientState,
    request: AnyRequest,
  ): void {
    if (client.nodeId === null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "Node must register before issuing requests",
      );
    }
    if (request.method === ACP_EXTENSION_METHODS.nodesStatus) {
      this.handleNodeStatus(client, request, parseNodeStatusParams(request.params));
      return;
    }
    const sessionId = sessionIdOf(request.params);
    if (sessionId === null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        `Node request ${request.method} requires params.sessionId`,
      );
    }

    const subscribers = this.sessionClients.get(sessionId);
    const target = subscribers
      ? [...subscribers].find(
          (candidate) => candidate.ws.readyState === WebSocket.OPEN,
        )
      : undefined;
    if (target === undefined) {
      throw new NoSubscriberError(sessionId);
    }

    const id = this.nextHubRequestId;
    this.nextHubRequestId += 1;
    this.pendingClientRequests.set(id, {
      client: target,
      nodeId: client.nodeId,
      nodeRequestId: request.id,
    });
    const sent = this.send(
      target,
      jsonRpcRequest(id, request.method, request.params),
    );
    if (!sent) {
      this.pendingClientRequests.delete(id);
      throw new NodeDisconnectedError(client.nodeId);
    }
  }

  private async registerNode(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    if (client.role !== "unknown") {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "This connection is already registered as a node or UI",
      );
    }
    const params = parseNodeRegisterParams(request.params);
    if (
      client.principal.nodeId !== undefined &&
      client.principal.nodeId !== params.node_id
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.forbidden,
        `This credential is bound to node ${client.principal.nodeId}`,
      );
    }

    await this.hub.registerNode(params);

    const previous = this.nodeConnections.get(params.node_id);
    if (previous !== undefined && previous !== client) {
      previous.ws.close(4001, "Replaced by a newer node connection");
    }

    client.role = "node";
    client.nodeId = params.node_id;
    client.epoch = params.epoch ?? 0;
    client.lastSeenAt = Date.now();
    this.nodeConnections.set(params.node_id, client);
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        node_id: params.node_id,
        registered_at:
          this.hub.nodes.registeredAt(params.node_id) ?? nowRfc3339(),
        epoch: params.epoch ?? 0,
      }),
    );
    this.logger.info(`Node ${params.node_id} registered (epoch ${params.epoch})`);
    this.broadcastNodesChanged();
  }

  private handleNodeStatus(
    client: ClientState,
    request: AnyRequest,
    params: NodeStatusParams,
  ): void {
    if (client.role !== "node" || client.nodeId !== params.node_id) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "Only the registered node connection may report its status",
      );
    }
    if (
      client.principal.nodeId !== undefined &&
      client.principal.nodeId !== params.node_id
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.forbidden,
        `This credential is bound to node ${client.principal.nodeId}`,
      );
    }
    if (client.epoch !== params.epoch) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.nodeOffline,
        `Node ${params.node_id} epoch ${params.epoch} is not the active connection`,
      );
    }
    if (
      !this.hub.nodes.updateStatus(params.node_id, params.epoch, {
        revision: params.revision,
        probe: params.probe,
        config: params.config,
      })
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.nodeOffline,
        `Node ${params.node_id} is not registered at epoch ${params.epoch}`,
      );
    }
    this.send(client, jsonRpcResultResponse(request.id, { ok: true }));
    this.broadcastNodesChanged();
  }

  private handleHeartbeat(client: ClientState, request: AnyRequest): void {    const params = parseNodeHeartbeatParams(request.params);
    if (
      client.principal.nodeId !== undefined &&
      client.principal.nodeId !== params.node_id
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.forbidden,
        `This credential is bound to node ${client.principal.nodeId}`,
      );
    }
    if (
      client.nodeId !== params.node_id ||
      client.epoch !== params.epoch ||
      !this.hub.nodes.heartbeat(params.node_id, params.epoch)
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.nodeOffline,
        `Node ${params.node_id} epoch ${params.epoch} is not the active connection`,
      );
    }
    client.lastSeenAt = Date.now();
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        node_id: params.node_id,
        online: true,
        server_time: nowRfc3339(),
      }),
    );
  }

  private async handleClaim(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const params = parseSessionClaimParams(request.params);
    if (
      client.nodeId !== params.node_id ||
      (client.principal.nodeId !== undefined &&
        client.principal.nodeId !== params.node_id)
    ) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.forbidden,
        "A node can only claim sessions for its own identity",
      );
    }
    const projectId = this.hub.nodes.projectIdForSession(params.session_id);
    const claimed = await this.hub.claimSession(
      params.session_id,
      params.node_id,
      params.expected_generation,
      projectId,
    );
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        session_id: claimed.session_id,
        node_id: claimed.node_id,
        generation: claimed.generation,
      }),
    );
  }

  private async handleHubRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    this.ensureUi(client);
    switch (request.method) {
      case ACP_EXTENSION_METHODS.nodesList: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        parseNodesListParams(request.params);
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            nodes: this.hub.nodes.list(),
          }),
        );
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsOwnership: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        const params = parseSessionsOwnershipParams(request.params);
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            ownership: await this.sessionOwnership(params.session_id),
          }),
        );
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsList: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        const params = parseSessionsListParams(request.params);
        const sessions = await this.hub.listSessions(params);
        this.send(
          client,
          jsonRpcResultResponse(request.id, { sessions }),
        );
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsCreate: {
        requireAnyScope(client.principal, ["hub:ui"]);
        const params = parseSessionsCreateParams(request.params);
        await this.createSession(client, request.id, params);
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsBind: {
        requireAnyScope(client.principal, ["hub:node"]);
        await this.bindSession(client, request);
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsSubscribe: {
        requireAnyScope(client.principal, ["hub:ui", "hub:read"]);
        const params = parseSessionsSubscribeParams(request.params);
        await this.subscribe(client, request.id, params);
        return;
      }
      case ACP_EXTENSION_METHODS.nodesModels: {
        requireAnyScope(client.principal, ["hub:ui"]);
        const params = parseNodesModelsParams(request.params);
        await this.relayToNode(
          client,
          request,
          params.node_id,
          ACP_EXTENSION_METHODS.nodesModels,
          request.params,
        );
        return;
      }
      case ACP_EXTENSION_METHODS.nodesSetDefaults: {
        requireAnyScope(client.principal, ["hub:ui"]);
        const params = parseNodesSetDefaultsParams(request.params);
        await this.relayToNode(
          client,
          request,
          params.node_id,
          ACP_EXTENSION_METHODS.nodesSetDefaults,
          request.params,
        );
        return;
      }
      default:
        throw JsonRpcCallError.methodNotFound(request.method);
    }
  }

  /**
   * Forwards a typed `_hub/nodes.*` request to one node and relays the
   * response. The Hub validates the envelope (scopes, node existence, epoch)
   * and passes the payload through; the node owns the answer's contract.
   */
  private async relayToNode(
    client: ClientState,
    request: AnyRequest,
    nodeId: string,
    method: string,
    params: unknown,
  ): Promise<void> {
    if (!this.hub.nodes.has(nodeId)) {
      throw new NodeNotFoundError(nodeId);
    }
    if (!this.hub.nodes.isOnline(nodeId)) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.nodeOffline,
        `Node ${nodeId} is offline`,
      );
    }
    const outcome = await this.sendNodeRequest(nodeId, method, params, {
      timeoutMs: this.nodeRequestTimeoutMs,
    });
    if (!outcome.ok) {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
      return;
    }
    this.send(client, jsonRpcResultResponse(request.id, outcome.result));
  }

  private async createSession(
    client: ClientState,
    requestId: JsonRpcId,
    params: ReturnType<typeof parseSessionsCreateParams>,
  ): Promise<void> {
    if (!this.hub.nodes.has(params.node_id)) {
      throw new NodeNotFoundError(params.node_id);
    }

    let cwd: string;
    let projectId: string | null;
    if (params.local_path !== undefined) {
      cwd = params.local_path;
      projectId =
        this.hub.nodes
          .get(params.node_id)
          ?.projects.find(
            (project) => project.local_path === params.local_path,
          )?.project_id ?? null;
    } else if (params.project_id !== undefined) {
      projectId = params.project_id;
      cwd = this.hub.nodes.localPathForProject(params.node_id, projectId);
    } else {
      // An unattached start: the node mints a scratch workspace and the
      // session belongs to no project until it promotes itself.
      cwd = "";
      projectId = null;
    }
    if (params.local_path !== undefined && !isAbsolutePath(cwd)) {
      throw new ValidationError("local_path", "must be an absolute path");
    }

    const created = await this.createNodeSession(
      params.node_id,
      cwd,
      projectId,
      1,
      params.model ?? null,
    );
    await this.hub.bindSession(
      created.sessionId,
      params.node_id,
      created.projectId,
      created.generation,
    );
    this.addSessionClient(created.sessionId, client);
    this.send(
      client,
      jsonRpcResultResponse(requestId, {
        session_id: created.sessionId,
        node_id: params.node_id,
        project_id: created.projectId,
        cwd: created.cwd,
        generation: created.generation,
        ...(created.configOptions === null
          ? {}
          : { config_options: created.configOptions }),
        ...(created.availableCommands === null
          ? {}
          : { available_commands: created.availableCommands }),
      }),
    );
  }

  /**
   * A node's report that a live session moved to a project workspace. The node
   * has already enforced the same-project rule; the Hub refuses anything that
   * is not an unattached session or one it already lists under this project,
   * so a second, independent fence stands between a bug and another project's
   * event history. The report is made durable (see Hub.joinProject), not just
   * noted in the registry.
   */
  private async bindSession(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    if (client.role !== "node" || client.nodeId === null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "Only a registered node can bind a session it owns",
      );
    }
    const params = parseSessionsBindParams(request.params);
    if (params.node_id !== client.nodeId) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.forbidden,
        "A node can only bind sessions it owns",
      );
    }
    await this.hub.joinProject(
      params.session_id,
      params.node_id,
      params.project_id,
      params.local_path,
    );
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        session_id: params.session_id,
        project_id: params.project_id,
      }),
    );
    this.logger.info(
      `Session ${params.session_id} bound to project ${params.project_id} at ${params.local_path}`,
    );
  }

  private async handleStandardNew(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const record = expectRecord(request.params, "params");
    const cwd = expectString(record["cwd"], "params.cwd");
    if (!isAbsolutePath(cwd)) {
      throw new ValidationError("params.cwd", "must be an absolute path");
    }
    const mcpServers = record["mcpServers"];
    if (mcpServers !== undefined && expectArray(mcpServers, "params.mcpServers").length > 0) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "MCP servers are not supported",
      );
    }
    const additional = record["additionalDirectories"];
    if (additional !== undefined && expectArray(additional, "params.additionalDirectories").length > 0) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "Additional directories are not supported",
      );
    }
    if (record["systemPrompt"] !== undefined && record["systemPrompt"] !== null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "Client-provided system prompts are not supported",
      );
    }

    const nodeId = this.selectNodeForCwd(cwd, nodeIdOfMeta(request.params));
    const projectId = this.projectIdForCwd(nodeId, cwd);
    const created = await this.createNodeSession(
      nodeId,
      cwd,
      projectId,
      1,
      null,
    );
    await this.hub.bindSession(
      created.sessionId,
      nodeId,
      created.projectId,
      1,
    );
    this.addSessionClient(created.sessionId, client);
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        sessionId: created.sessionId,
        _meta: {
          "pi-nest/project_id": created.projectId,
          "pi-nest/generation": 1,
        },
        ...(created.configOptions === null
          ? {}
          : { configOptions: created.configOptions }),
        ...(created.availableCommands === null
          ? {}
          : { availableCommands: created.availableCommands }),
      }),
    );
  }

  private async handleStandardList(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    void client;
    const record =
      request.params === undefined
        ? {}
        : expectRecord(request.params, "params");
    const cwdValue = record["cwd"];
    const cwd =
      cwdValue === undefined || cwdValue === null
        ? null
        : expectString(cwdValue, "params.cwd");
    const sessions = await this.hub.listSessions({ limit: 1000 });
    const visible = sessions
      .filter((session) => session.cwd !== null)
      .filter(
        (session) =>
          cwd === null ||
          normalizeLocalPath(session.cwd!) === normalizeLocalPath(cwd),
      )
      .map((session) => ({
        sessionId: session.session_id,
        cwd: session.cwd!,
        ...(session.title === null ? {} : { title: session.title }),
        updatedAt: session.updated_at,
        _meta: {
          "pi-nest/project_id": session.project_id,
          "pi-nest/node_id": session.node_id,
        },
      }));
    this.send(
      client,
      jsonRpcResultResponse(request.id, { sessions: visible }),
    );
  }

  private async handleLoadOrResume(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const record = expectRecord(request.params, "params");
    const sessionId = expectString(record["sessionId"], "params.sessionId");
    const cwd = expectString(record["cwd"], "params.cwd");
    if (!isAbsolutePath(cwd)) {
      throw new ValidationError("params.cwd", "must be an absolute path");
    }
    const mcpServers = record["mcpServers"];
    if (mcpServers !== undefined && expectArray(mcpServers, "params.mcpServers").length > 0) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "MCP servers are not supported",
      );
    }
    const additional = record["additionalDirectories"];
    if (additional !== undefined && expectArray(additional, "params.additionalDirectories").length > 0) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "Additional directories are not supported",
      );
    }
    if (record["systemPrompt"] !== undefined && record["systemPrompt"] !== null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "Client-provided system prompts are not supported",
      );
    }

    const owner = await this.hub.database.getSessionOwner(sessionId);
    let targetNode: string;
    let generation: number;
    let projectId: string | null = null;

    if (
      owner !== null &&
      owner.active &&
      this.hub.nodes.isOnline(owner.node_id)
    ) {
      targetNode = owner.node_id;
      generation = owner.generation;
      projectId = this.hub.nodes.projectIdForSession(sessionId);
    } else {
      if (owner === null) {
        const existing = await this.hub.readEvents({
          session_id: sessionId,
          limit: 1,
        });
        if (existing.length === 0) {
          throw new SessionNotFoundError(sessionId);
        }
      }
      targetNode = this.selectNodeForCwd(cwd, nodeIdOfMeta(request.params));
      const claimed = await this.hub.claimSession(
        sessionId,
        targetNode,
        owner?.generation ?? 0,
        this.projectIdForCwd(targetNode, cwd),
      );
      generation = claimed.generation;
      projectId = this.hub.nodes.projectIdForSession(sessionId);
    }

    this.hub.nodes.bindSession(
      sessionId,
      targetNode,
      projectId,
      generation,
    );
    this.addSessionClient(sessionId, client);
    const generationMeta = {
      ...metaOf(request.params),
      "pi-nest/generation": generation,
      ...(projectId === null ? {} : { "pi-nest/project_id": projectId }),
    };
    const outcome = await this.sendNodeRequest(
      targetNode,
      request.method,
      { ...record, _meta: generationMeta },
      { timeoutMs: null },
    );
    if (outcome.ok) {
      this.send(client, jsonRpcResultResponse(request.id, outcome.result));
    } else {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
    }
  }

  private async handleSessionClose(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const record = expectRecord(request.params, "params");
    const sessionId = expectString(record["sessionId"], "params.sessionId");
    const owner = await this.hub.database.getSessionOwner(sessionId);
    if (owner === null || !owner.active) {
      this.send(client, jsonRpcResultResponse(request.id, {}));
      return;
    }
    if (!this.hub.nodes.isOnline(owner.node_id)) {
      await this.hub.endSession(sessionId, "offline");
      this.send(client, jsonRpcResultResponse(request.id, {}));
      return;
    }

    this.addSessionClient(sessionId, client);
    const outcome = await this.sendNodeRequest(
      owner.node_id,
      request.method,
      record,
      { timeoutMs: this.nodeRequestTimeoutMs },
    );
    if (!outcome.ok) {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
      return;
    }
    await this.hub.releaseSession(sessionId, owner.node_id);
    this.send(client, jsonRpcResultResponse(request.id, outcome.result));
  }

  private selectNodeForCwd(cwd: string, explicitNodeId: string | null): string {
    if (explicitNodeId !== null) {
      if (!this.hub.nodes.isOnline(explicitNodeId)) {
        throw new NodeNotFoundError(explicitNodeId);
      }
      return explicitNodeId;
    }

    const candidates = this.hub.nodes
      .list()
      .filter((node) => node.online)
      .filter((node) =>
        node.projects.some(
          (project) =>
            project.local_path !== null &&
            normalizeLocalPath(project.local_path) === normalizeLocalPath(cwd),
        ),
      );
    if (candidates.length === 1) {
      return candidates[0]!.node_id;
    }
    if (candidates.length > 1) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        "Multiple nodes host this cwd; set _meta['pi-nest/node_id']",
      );
    }

    const online = this.hub.nodes.list().filter((node) => node.online);
    if (online.length === 1) {
      return online[0]!.node_id;
    }
    throw new JsonRpcCallError(
      JSON_RPC_ERROR_CODES.invalidParams,
      "Cannot select a node; set _meta['pi-nest/node_id']",
    );
  }

  private projectIdForCwd(nodeId: string, cwd: string): string | null {
    return (
      this.hub.nodes
        .get(nodeId)
        ?.projects.find(
          (project) =>
            project.local_path !== null &&
            normalizeLocalPath(project.local_path) === normalizeLocalPath(cwd),
        )?.project_id ?? null
    );
  }

  private async createNodeSession(
    nodeId: string,
    cwd: string,
    projectId: string | null,
    generation: number,
    model: string | null,
  ): Promise<{
    sessionId: string;
    projectId: string | null;
    /** The directory the node actually runs the session in. */
    cwd: string;
    generation: number;
    /** The node's model and thought-level selectors, when it advertises them. */
    configOptions: Array<Record<string, unknown>> | null;
    /** The slash commands the session's prompt accepts, when advertised. */
    availableCommands: Array<Record<string, unknown>> | null;
  }> {
    const outcome = await this.sendNodeRequest(
      nodeId,
      ACP_METHODS.agent.session.new,
      {
        cwd,
        mcpServers: [],
        _meta: {
          ...(projectId === null ? {} : { "pi-nest/project_id": projectId }),
          "pi-nest/generation": generation,
          ...(model === null ? {} : { "pi-nest/model": model }),
        },
      },
    );
    if (!outcome.ok) {
      throw new JsonRpcCallError(
        outcome.error.code,
        outcome.error.message,
        outcome.error.data,
      );
    }
    const result = expectRecord(outcome.result, "session/new result");
    const sessionId = expectString(result["sessionId"], "sessionId");
    const responseProjectId = projectIdOfMeta(result);
    const resolvedProjectId = responseProjectId ?? projectId;
    const responseCwd = result["cwd"];
    const resolvedCwd =
      typeof responseCwd === "string" && responseCwd.length > 0
        ? responseCwd
        : cwd;
    if (resolvedProjectId !== null) {
      this.hub.nodes.rememberProject(nodeId, resolvedProjectId, resolvedCwd);
    }
    const configOptions = sessionConfigOptionsOf(result);
    const availableCommands = sessionAvailableCommandsOf(result);
    return {
      sessionId,
      projectId: resolvedProjectId,
      cwd: resolvedCwd,
      generation,
      configOptions,
      availableCommands,
    };
  }

  private async subscribe(
    client: ClientState,
    requestId: JsonRpcId,
    params: ReturnType<typeof parseSessionsSubscribeParams>,
  ): Promise<void> {
    if (client.subscriptions.has(params.session_id)) {
      throw new AlreadySubscribedError(params.session_id);
    }

    const buffered: CanonicalEvent[] = [];
    let live = false;
    const unsubscribe = await this.hub.stream.subscribe(
      params.session_id,
      params.after_event_id,
      (event) => {
        if (live) {
          this.sendNotification(
            client,
            ACP_EXTENSION_METHODS.sessionEvent,
            { event },
          );
        } else {
          buffered.push(event);
        }
      },
      (error, sessionId) => {
        this.logger.error(
          `Live subscription for session ${sessionId} failed`,
          error,
        );
        this.dropSubscription(client, sessionId);
      },
    );

    client.subscriptions.set(params.session_id, unsubscribe);
    this.addSessionClient(params.session_id, client);
    this.send(
      client,
      jsonRpcResultResponse(requestId, {
        session_id: params.session_id,
        after_event_id: params.after_event_id ?? null,
      }),
    );

    live = true;
    for (const event of buffered) {
      this.sendNotification(client, ACP_EXTENSION_METHODS.sessionEvent, {
        event,
      });
    }
  }

  private async handleSteering(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    const params = parseSessionSteeringParams(request.params);
    if (client.role === "node") {
      if (client.nodeId !== this.hub.nodes.nodeForSession(params.session_id)) {
        throw new JsonRpcCallError(
          HUB_ERROR_CODES.forbidden,
          "A node can only steer sessions it owns",
        );
      }
      requireAnyScope(client.principal, ["hub:node"]);
    } else {
      this.ensureUi(client);
      requireAnyScope(client.principal, ["hub:ui"]);
    }

    if (!this.hub.locks.isHeld(params.session_id)) {
      throw new JsonRpcCallError(
        HUB_ERROR_CODES.writerLockConflict,
        `Session ${params.session_id} has no active turn to steer`,
        { session_id: params.session_id },
      );
    }
    const nodeId = this.hub.nodes.nodeForSession(params.session_id);
    if (nodeId === null) {
      throw new SessionNotFoundError(params.session_id);
    }
    const outcome = await this.sendNodeRequest(
      nodeId,
      ACP_EXTENSION_METHODS.sessionSteering,
      params,
    );
    if (!outcome.ok) {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
      return;
    }
    this.send(client, jsonRpcResultResponse(request.id, outcome.result));
  }

  /**
   * A UI's `session_set_workspace` / `session_set_title` relayed to the owning
   * node. The node owns the rules; the Hub only needs the target.
   */
  private async forwardWorkspaceRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    this.ensureUi(client);
    requireAnyScope(client.principal, ["hub:ui"]);
    const sessionId = sessionIdOf(request.params);
    if (sessionId === null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        `Method ${request.method} requires params.sessionId`,
      );
    }
    const nodeId = this.hub.nodes.nodeForSession(sessionId);
    if (nodeId === null) {
      throw new SessionNotFoundError(sessionId);
    }
    const outcome = await this.sendNodeRequest(
      nodeId,
      request.method,
      request.params,
      { timeoutMs: this.nodeRequestTimeoutMs },
    );
    if (!outcome.ok) {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
      return;
    }
    this.send(client, jsonRpcResultResponse(request.id, outcome.result));
  }

  private async forwardAcpRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    this.ensureUi(client);
    requireAnyScope(client.principal, ["hub:ui"]);
    if (request.method === ACP_METHODS.agent.session.new) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "Use session/new or _hub/sessions.create so the Hub can bind the session",
      );
    }

    const sessionId = sessionIdOf(request.params);
    if (sessionId === null) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidParams,
        `Method ${request.method} requires params.sessionId`,
      );
    }
    const nodeId = this.hub.nodes.nodeForSession(sessionId);
    if (nodeId === null) {
      throw new SessionNotFoundError(sessionId);
    }

    this.addSessionClient(sessionId, client);

    if (request.method === ACP_METHODS.agent.session.prompt) {
      const lease = this.hub.locks.acquire(sessionId, client.id);
      try {
        const outcome = await this.sendNodeRequest(
          nodeId,
          request.method,
          request.params,
          { timeoutMs: null },
        );
        if (outcome.ok) {
          this.send(client, jsonRpcResultResponse(request.id, outcome.result));
        } else {
          this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
        }
      } finally {
        const current = this.hub.locks.get(sessionId);
        if (current !== null && current.token === lease.token) {
          this.hub.locks.release(sessionId, lease.token);
        }
      }
      return;
    }

    const outcome = await this.sendNodeRequest(
      nodeId,
      request.method,
      request.params,
      LONG_RUNNING_METHODS.has(request.method)
        ? { timeoutMs: null }
        : { timeoutMs: this.nodeRequestTimeoutMs },
    );
    if (outcome.ok) {
      this.send(client, jsonRpcResultResponse(request.id, outcome.result));
    } else {
      this.send(client, jsonRpcErrorResponse(request.id, outcome.error));
    }
  }

  private async handleNotification(
    client: ClientState,
    notification: AnyNotification,
  ): Promise<void> {
    try {
      if (client.role === "node") {
        this.handleNodeNotification(client, notification);
        return;
      }
      this.ensureUi(client);
      requireAnyScope(client.principal, ["hub:ui", "hub:node"]);
      if (
        notification.method === ACP_EXTENSION_METHODS.proxyEvent ||
        notification.method === ACP_EXTENSION_METHODS.proxyNeedsHuman
      ) {
        this.handleProxyNotification(client, notification);
        return;
      }

      const sessionId = sessionIdOf(notification.params);
      if (sessionId === null) {
        this.logger.error(
          `Dropping notification ${notification.method}: no params.sessionId`,
        );
        return;
      }
      const nodeId = this.hub.nodes.nodeForSession(sessionId);
      if (nodeId === null) {
        this.logger.error(
          `Dropping notification ${notification.method}: unknown session ${sessionId}`,
        );
        return;
      }
      const node = this.nodeConnections.get(nodeId);
      if (node === undefined) {
        throw new NodeDisconnectedError(nodeId);
      }
      this.send(node, {
        jsonrpc: "2.0",
        method: notification.method,
        ...(notification.params === undefined
          ? {}
          : { params: notification.params }),
      });
    } catch (error) {
      this.logger.error(
        `Notification ${notification.method} failed`,
        error,
      );
    }
  }

  private handleProxyNotification(
    client: ClientState,
    notification: AnyNotification,
  ): void {
    this.ensureUi(client);
    if (notification.method === ACP_EXTENSION_METHODS.proxyEvent) {
      const params = parseProxyEventNotification(notification.params);
      this.broadcastToSession(params.session_id, {
        jsonrpc: "2.0",
        method: notification.method,
        params,
      });
      return;
    }
    const params = parseProxyNeedsHumanNotification(notification.params);
    this.broadcastToSession(params.session_id, {
      jsonrpc: "2.0",
      method: notification.method,
      params,
    });
  }

  private handleNodeNotification(
    client: ClientState,
    notification: AnyNotification,
  ): void {
    if (client.nodeId === null) {
      return;
    }
    if (
      notification.method === ACP_EXTENSION_METHODS.proxyEvent ||
      notification.method === ACP_EXTENSION_METHODS.proxyNeedsHuman
    ) {
      const params =
        notification.method === ACP_EXTENSION_METHODS.proxyEvent
          ? parseProxyEventNotification(notification.params)
          : parseProxyNeedsHumanNotification(notification.params);
      this.broadcastToSession(params.session_id, {
        jsonrpc: "2.0",
        method: notification.method,
        params,
      });
      return;
    }

    const sessionId = sessionIdOf(notification.params);
    if (sessionId === null) {
      this.logger.error(
        `Dropping node notification ${notification.method}: no params.sessionId`,
      );
      return;
    }
    this.broadcastToSession(sessionId, {
      jsonrpc: "2.0",
      method: notification.method,
      ...(notification.params === undefined
        ? {}
        : { params: notification.params }),
    });
  }

  private handleResponse(client: ClientState, response: AnyResponse): void {
    if (typeof response.id === "number") {
      if (client.role === "node") {
        const pendingNode = this.pendingNodeRequests.get(response.id);
        if (
          pendingNode !== undefined &&
          pendingNode.client === client
        ) {
          if (pendingNode.timer !== null) {
            clearTimeout(pendingNode.timer);
          }
          this.pendingNodeRequests.delete(response.id);
          pendingNode.resolve(
            "error" in response
              ? { ok: false, error: response.error }
              : { ok: true, result: response.result },
          );
          return;
        }
      } else {
        const pendingClient = this.pendingClientRequests.get(response.id);
        if (
          pendingClient !== undefined &&
          pendingClient.client === client
        ) {
          this.pendingClientRequests.delete(response.id);
          const node = this.nodeConnections.get(pendingClient.nodeId);
          if (node === undefined) {
            return;
          }
          if ("error" in response) {
            this.send(
              node,
              jsonRpcErrorResponse(
                pendingClient.nodeRequestId,
                response.error,
              ),
            );
          } else {
            this.send(
              node,
              jsonRpcResultResponse(
                pendingClient.nodeRequestId,
                response.result,
              ),
            );
          }
          return;
        }
      }
    }

    this.logger.error(
      `Dropping unmatched JSON-RPC response from ${client.id}`,
    );
  }

  private sendNodeRequest(
    nodeId: string,
    method: string,
    params: unknown,
    options: { timeoutMs?: number | null } = {},
  ): Promise<NodeCallOutcome> {
    const node = this.nodeConnections.get(nodeId);
    if (node === undefined) {
      return Promise.resolve({
        ok: false,
        error: {
          code: HUB_ERROR_CODES.nodeOffline,
          message: `Node ${nodeId} is not connected`,
          data: { node_id: nodeId },
        },
      });
    }

    const id = this.nextHubRequestId;
    this.nextHubRequestId += 1;
    const timeoutMs =
      options.timeoutMs === undefined
        ? this.nodeRequestTimeoutMs
        : options.timeoutMs;

    return new Promise<NodeCallOutcome>((resolve) => {
      const timer =
        timeoutMs === null
          ? null
          : setTimeout(() => {
              if (this.pendingNodeRequests.delete(id)) {
                resolve({
                  ok: false,
                  error: {
                    code: HUB_ERROR_CODES.nodeOffline,
                    message: `Node ${nodeId} did not respond within ${timeoutMs}ms`,
                    data: { node_id: nodeId },
                  },
                });
              }
            }, timeoutMs);

      this.pendingNodeRequests.set(id, { nodeId, client: node, resolve, timer });
      const sent = this.send(
        node,
        jsonRpcRequest(id, method, params),
      );
      if (!sent) {
        if (timer !== null) {
          clearTimeout(timer);
        }
        this.pendingNodeRequests.delete(id);
        resolve({
          ok: false,
          error: {
            code: HUB_ERROR_CODES.nodeOffline,
            message: `Node ${nodeId} connection is closed`,
            data: { node_id: nodeId },
          },
        });
      }
    });
  }

  private addSessionClient(sessionId: string, client: ClientState): void {
    let clients = this.sessionClients.get(sessionId);
    if (clients === undefined) {
      clients = new Set();
      this.sessionClients.set(sessionId, clients);
    }
    clients.add(client);
  }

  private removeSessionClient(sessionId: string, client: ClientState): void {
    const clients = this.sessionClients.get(sessionId);
    if (clients === undefined) {
      return;
    }
    clients.delete(client);
    if (clients.size === 0) {
      this.sessionClients.delete(sessionId);
    }
  }

  private broadcastToSession(
    sessionId: string,
    message: AnyNotification,
  ): void {
    const clients = this.sessionClients.get(sessionId);
    if (clients === undefined) {
      return;
    }
    for (const client of [...clients]) {
      this.send(client, message);
    }
  }

  /**
   * Node inventory is polled by a UI today, but a node that comes online, drops
   * or replaces its connection changes ownership of live sessions. Pushing the
   * inventory keeps a watching client from showing a stale owner for seconds.
   */
  private broadcastNodesChanged(): void {
    const message = {
      jsonrpc: "2.0",
      method: ACP_EXTENSION_METHODS.nodesChanged,
      params: { nodes: this.hub.nodes.list() },
    } as unknown as AnyNotification;
    for (const client of this.clients) {
      if (client.role !== "ui") {
        continue;
      }
      this.send(client, message);
    }
  }

  private async sessionOwnership(
    sessionId: string,
  ): Promise<SessionOwnership | null> {
    const owner = await this.hub.database.getSessionOwner(sessionId);
    if (owner === null) {
      return null;
    }
    const registry = this.hub.nodes.ownershipOf(sessionId);
    const writer = this.hub.locks.get(sessionId);
    return {
      session_id: sessionId,
      node_id: owner.node_id,
      host_os: owner.host_os,
      generation: owner.generation,
      active: owner.active,
      released_at: owner.released_at,
      writer:
        writer === null
          ? null
          : { client_id: writer.owner_id, acquired_at: writer.acquired_at },
      node_online: registry?.online ?? false,
    };
  }

  private dropSubscription(client: ClientState, sessionId: string): void {
    const unsubscribe = client.subscriptions.get(sessionId);
    if (unsubscribe === undefined) {
      return;
    }
    client.subscriptions.delete(sessionId);
    unsubscribe();
    this.removeSessionClient(sessionId, client);
  }

  private cleanup(client: ClientState): void {
    if (!this.clients.delete(client)) {
      return;
    }
    this.logger.info(`WebSocket client ${client.id} disconnected`);

    for (const [sessionId, unsubscribe] of client.subscriptions) {
      try {
        unsubscribe();
      } catch (error) {
        this.logger.error(
          `Failed to unsubscribe session ${sessionId}`,
          error,
        );
      }
    }
    client.subscriptions.clear();

    for (const sessionId of [...this.sessionClients.keys()]) {
      this.removeSessionClient(sessionId, client);
    }

    if (client.nodeId !== null) {
      const nodeId = client.nodeId;
      if (this.nodeConnections.get(nodeId) === client) {
        this.nodeConnections.delete(nodeId);
        this.hub.nodes.markOffline(nodeId, client.epoch);
        this.broadcastNodesChanged();
      }

      for (const [id, pending] of this.pendingNodeRequests) {
        if (pending.client === client) {
          if (pending.timer !== null) {
            clearTimeout(pending.timer);
          }
          this.pendingNodeRequests.delete(id);
          pending.resolve({
            ok: false,
            error: {
              code: HUB_ERROR_CODES.nodeOffline,
              message: `Node ${nodeId} disconnected before responding`,
              data: { node_id: nodeId },
            },
          });
        }
      }

      for (const [id, pending] of this.pendingClientRequests) {
        if (pending.nodeId === nodeId) {
          this.pendingClientRequests.delete(id);
        }
      }
    }

    for (const [id, pending] of this.pendingClientRequests) {
      if (pending.client !== client) {
        continue;
      }
      this.pendingClientRequests.delete(id);
      const node = this.nodeConnections.get(pending.nodeId);
      if (node !== undefined) {
        this.send(
          node,
          jsonRpcErrorResponse(pending.nodeRequestId, {
            code: HUB_ERROR_CODES.noSubscriber,
            message: "UI client disconnected before responding",
          }),
        );
      }
    }
  }

  private sweepHeartbeats(): void {
    const now = Date.now();
    for (const [nodeId, client] of this.nodeConnections) {
      if (now - client.lastSeenAt > this.heartbeatTimeoutMs) {
        this.logger.info(`Node ${nodeId} heartbeat timed out`);
        try {
          client.ws.close(4002, "Heartbeat timeout");
        } catch {
          client.ws.terminate();
        }
      }
    }
  }

  private ensureUi(client: ClientState): void {
    if (client.role === "node") {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "A node connection cannot issue UI requests",
      );
    }
    client.role = "ui";
  }

  private respondWithError(
    client: ClientState,
    id: JsonRpcId,
    error: unknown,
  ): void {
    const publicError = toJsonRpcError(error);
    if (publicError.code === JSON_RPC_ERROR_CODES.internalError) {
      this.logger.error(`JSON-RPC request ${String(id)} failed`, error);
    }
    this.send(client, jsonRpcErrorResponse(id, publicError));
  }

  private sendNotification(
    client: ClientState,
    method: string,
    params?: unknown,
  ): void {
    this.send(client, jsonRpcNotification(method, params));
  }

  private send(client: ClientState, message: unknown): boolean {
    if (client.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    try {
      client.ws.send(JSON.stringify(message));
      return true;
    } catch (error) {
      this.logger.error(`Failed to send to ${client.id}`, error);
      return false;
    }
  }
}

function initializeResult(): Record<string, unknown> {
  return {
    protocolVersion: 1,
    agentCapabilities: {
      loadSession: true,
      promptCapabilities: {
        image: true,
        audio: false,
        embeddedContext: false,
      },
      sessionCapabilities: {
        list: {},
        resume: {},
        close: {},
      },
    },
    agentInfo: {
      name: "PiNest Hub",
      version: HUB_VERSION,
    },
    _meta: {
      "pi-nest/nodes": true,
      "pi-nest/cross_session": true,
    },
  };
}



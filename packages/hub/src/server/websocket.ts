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
  parseJsonRpcMessage,
  parseNodeRegisterParams,
  parseNodesListParams,
  parseProxyEventNotification,
  parseProxyNeedsHumanNotification,
  parseSessionSteeringParams,
  parseSessionsCreateParams,
  parseSessionsListParams,
  parseSessionsSubscribeParams,
  type AnyNotification,
  type AnyRequest,
  type AnyResponse,
  type CanonicalEvent,
  type JsonRpcErrorObject,
  type JsonRpcId,
} from "@pi-nest/shared";
import {
  AuthenticationError,
  authenticateBearer,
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
import type { Logger } from "./logger.js";

type Role = "unknown" | "node" | "ui";

interface ClientState {
  id: string;
  ws: WebSocket;
  principal: AuthPrincipal;
  role: Role;
  nodeId: string | null;
  subscriptions: Map<string, () => void>;
}

interface PendingNodeRequest {
  nodeId: string;
  resolve: (outcome: NodeCallOutcome) => void;
  timer: NodeJS.Timeout;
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
  maxPayloadBytes?: number;
}

const DEFAULT_NODE_REQUEST_TIMEOUT_MS = 30_000;
const DEFAULT_MAX_PAYLOAD_BYTES = 16 * 1024 * 1024;

function rawDataToString(data: RawData): string {
  if (Array.isArray(data)) {
    return Buffer.concat(data).toString("utf8");
  }
  if (Buffer.isBuffer(data)) {
    return data.toString("utf8");
  }
  return Buffer.from(data).toString("utf8");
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
    error: { code: status === 401 ? "unauthorized" : "not_found", message },
  });
  const lines = [
    `HTTP/1.1 ${status} ${status === 401 ? "Unauthorized" : "Not Found"}`,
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

/**
 * ACP-over-WebSocket relay. Nodes register here and UIs talk JSON-RPC 2.0 to
 * the same endpoint. Session-scoped ACP requests are forwarded to the owning
 * node; session events are broadcast to every subscribed reader.
 */
export class WebSocketRelay {
  private readonly hub: Hub;
  private readonly verifier: TokenVerifier;
  private readonly logger: Logger;
  private readonly path: string;
  private readonly nodeRequestTimeoutMs: number;
  private readonly server: WebSocketServer;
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
    this.server = new WebSocketServer({
      noServer: true,
      maxPayload: options.maxPayloadBytes ?? DEFAULT_MAX_PAYLOAD_BYTES,
    });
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
    } catch (error) {
      if (error instanceof AuthenticationError) {
        failUpgrade(socket, 401, "Authentication required", [
          "WWW-Authenticate: Bearer",
        ]);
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
        this.handleNodeRequest(client, request);
        return;
      }
      if (request.method === ACP_EXTENSION_METHODS.nodesRegister) {
        this.registerNode(client, request);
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

  private registerNode(client: ClientState, request: AnyRequest): void {
    if (client.role !== "unknown") {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "This connection is already registered as a node or UI",
      );
    }
    const params = parseNodeRegisterParams(request.params);
    this.hub.nodes.register(params);
    const registered = this.hub.nodes.get(params.node_id);
    if (registered === null) {
      throw new Error("Node registration disappeared immediately");
    }
    client.role = "node";
    client.nodeId = params.node_id;
    this.nodeConnections.set(params.node_id, client);
    this.send(
      client,
      jsonRpcResultResponse(request.id, {
        node_id: params.node_id,
        registered_at: registered.registeredAt,
      }),
    );
    this.logger.info(`Node ${params.node_id} registered`);
  }

  private async handleHubRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    this.ensureUi(client);
    switch (request.method) {
      case ACP_EXTENSION_METHODS.nodesList: {
        parseNodesListParams(request.params);
        this.send(
          client,
          jsonRpcResultResponse(request.id, {
            nodes: this.hub.nodes.list(),
          }),
        );
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsList: {
        const params = parseSessionsListParams(request.params);
        const sessions = await this.hub.listSessions(params);
        this.send(
          client,
          jsonRpcResultResponse(request.id, { sessions }),
        );
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsCreate: {
        const params = parseSessionsCreateParams(request.params);
        await this.createSession(client, request.id, params);
        return;
      }
      case ACP_EXTENSION_METHODS.sessionsSubscribe: {
        const params = parseSessionsSubscribeParams(request.params);
        await this.subscribe(client, request.id, params);
        return;
      }
      default:
        throw JsonRpcCallError.methodNotFound(request.method);
    }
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
    } else {
      projectId = params.project_id!;
      cwd = this.hub.nodes.localPathForProject(params.node_id, projectId);
    }

    const outcome = await this.sendNodeRequest(
      params.node_id,
      ACP_METHODS.agent.session.new,
      { cwd, mcpServers: [] },
    );
    if (!outcome.ok) {
      this.send(client, jsonRpcErrorResponse(requestId, outcome.error));
      return;
    }

    const result = expectRecord(outcome.result, "session/new result");
    const sessionId = expectString(result["sessionId"], "sessionId");
    this.hub.nodes.bindSession(sessionId, params.node_id, projectId);
    this.addSessionClient(sessionId, client);
    this.send(
      client,
      jsonRpcResultResponse(requestId, {
        session_id: sessionId,
        node_id: params.node_id,
        project_id: projectId,
      }),
    );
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
    this.ensureUi(client);
    const params = parseSessionSteeringParams(request.params);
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

  private async forwardAcpRequest(
    client: ClientState,
    request: AnyRequest,
  ): Promise<void> {
    this.ensureUi(client);
    if (request.method === ACP_METHODS.agent.session.new) {
      throw new JsonRpcCallError(
        JSON_RPC_ERROR_CODES.invalidRequest,
        "Use _hub/sessions.create so the Hub can bind the session",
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
      if (
        notification.method === ACP_EXTENSION_METHODS.proxyEvent ||
        notification.method === ACP_EXTENSION_METHODS.proxyNeedsHuman
      ) {
        this.handleProxyNotification(client, notification);
        return;
      }

      this.ensureUi(client);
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
          pendingNode.nodeId === client.nodeId
        ) {
          clearTimeout(pendingNode.timer);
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

    return new Promise<NodeCallOutcome>((resolve) => {
      const timer = setTimeout(() => {
        if (this.pendingNodeRequests.delete(id)) {
          resolve({
            ok: false,
            error: {
              code: HUB_ERROR_CODES.nodeOffline,
              message: `Node ${nodeId} did not respond within ${this.nodeRequestTimeoutMs}ms`,
              data: { node_id: nodeId },
            },
          });
        }
      }, this.nodeRequestTimeoutMs);

      this.pendingNodeRequests.set(id, { nodeId, resolve, timer });
      const sent = this.send(
        node,
        jsonRpcRequest(id, method, params),
      );
      if (!sent) {
        clearTimeout(timer);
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
      }
      this.hub.nodes.unregister(nodeId);

      for (const [id, pending] of this.pendingNodeRequests) {
        if (pending.nodeId === nodeId) {
          clearTimeout(pending.timer);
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

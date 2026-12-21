import {
  createServer,
  type Server,
} from "node:http";
import type { AddressInfo } from "node:net";
import type { TokenVerifier } from "../auth/index.js";
import type { Hub } from "../hub.js";
import { createHttpHandler } from "./http.js";
import { HUB_VERSION } from "./info.js";
import { consoleLogger, type Logger } from "./logger.js";
import { WebSocketRelay } from "./websocket.js";
import { DefinitionsStore } from "../definitions/store.js";

export interface HubServerOptions {
  hub: Hub;
  verifier: TokenVerifier;
  host?: string;
  port?: number;
  logger?: Logger;
  wsPath?: string;
  nodeRequestTimeoutMs?: number;
  heartbeatIntervalMs?: number;
  heartbeatTimeoutMs?: number;
}

export interface HubServerAddress {
  host: string;
  port: number;
}

export function createHubServer(options: HubServerOptions): HubServer {
  return new HubServer(options);
}

/**
 * HTTP and WebSocket transport for one Hub. Authentication is applied to both
 * transports from the same TokenVerifier; the network exposure layer (tunnel,
 * reverse proxy, TLS termination) remains entirely outside this process.
 */
export class HubServer {
  readonly httpServer: Server;
  readonly relay: WebSocketRelay;
  private readonly logger: Logger;
  private readonly hostOption: string | undefined;
  private readonly portOption: number | undefined;
  private started = false;

  constructor(options: HubServerOptions) {
    this.logger = options.logger ?? consoleLogger;
    this.hostOption = options.host;
    this.portOption = options.port;
    this.httpServer = createServer(
      createHttpHandler({
        hub: options.hub,
        verifier: options.verifier,
        logger: this.logger,
        info: { version: HUB_VERSION, started_at: new Date().toISOString() },
        definitions: new DefinitionsStore(options.hub.blobs),
        onDefinitionsChanged: () => this.relay.notifyDefinitionsChanged(),
      }),
    );
    this.relay = new WebSocketRelay({
      hub: options.hub,
      verifier: options.verifier,
      logger: this.logger,
      ...(options.wsPath === undefined ? {} : { path: options.wsPath }),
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

    this.httpServer.on("upgrade", (request, socket, head) => {
      this.relay.handleUpgrade(request, socket, head);
    });
    this.httpServer.on("clientError", (_error, socket) => {
      if (socket.writable) {
        socket.end("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n");
      }
    });
  }

  async start(): Promise<HubServerAddress> {
    if (this.started) {
      throw new Error("Hub server is already started");
    }
    const host = this.host;
    const port = this.port;
    await new Promise<void>((resolve, reject) => {
      const onError = (error: Error): void => {
        this.httpServer.off("listening", onListening);
        reject(error);
      };
      const onListening = (): void => {
        this.httpServer.off("error", onError);
        resolve();
      };
      this.httpServer.once("error", onError);
      this.httpServer.once("listening", onListening);
      this.httpServer.listen(port, host);
    });
    this.started = true;
    const address = this.httpServer.address();
    if (address === null || typeof address === "string") {
      throw new Error("Hub server did not expose a TCP address");
    }
    return { host: address.address, port: address.port };
  }

  async stop(): Promise<void> {
    if (!this.started) {
      return;
    }
    this.started = false;
    await this.relay.close();
    this.httpServer.closeAllConnections();
    await new Promise<void>((resolve) => {
      this.httpServer.close(() => resolve());
    });
  }

  address(): AddressInfo | null {
    const address = this.httpServer.address();
    return address === null || typeof address === "string" ? null : address;
  }

  private get host(): string {
    return this.hostOption ?? "127.0.0.1";
  }

  private get port(): number {
    return this.portOption ?? 8080;
  }
}

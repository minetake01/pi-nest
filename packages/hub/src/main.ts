import { pathToFileURL } from "node:url";
import { loadHubConfig, createHubRuntime } from "./config.js";
import { consoleLogger } from "./server/logger.js";
import { HubServer } from "./server/server.js";

export async function main(): Promise<void> {
  const config = loadHubConfig();
  const runtime = await createHubRuntime(config);
  const server = new HubServer({
    hub: runtime.hub,
    verifier: runtime.verifier,
    host: config.host,
    port: config.port,
    nodeRequestTimeoutMs: config.nodeRequestTimeoutMs,
    heartbeatIntervalMs: config.heartbeatIntervalMs,
    heartbeatTimeoutMs: config.heartbeatTimeoutMs,
  });

  const address = await server.start();
  consoleLogger.info(
    `PiNest Hub listening on http://${address.host}:${address.port} (ws ${address.host}:${address.port}/ws)`,
  );

  let shuttingDown = false;
  const shutdown = async (reason: string, exitCode: number): Promise<void> => {
    if (shuttingDown) {
      return;
    }
    shuttingDown = true;
    consoleLogger.info(`PiNest Hub shutting down (${reason})`);
    try {
      await server.stop();
      await runtime.hub.close();
    } catch (error) {
      consoleLogger.error("Graceful shutdown failed", error);
      process.exit(1);
    }
    process.exit(exitCode);
  };

  process.once("SIGINT", () => {
    void shutdown("SIGINT", 0);
  });
  process.once("SIGTERM", () => {
    void shutdown("SIGTERM", 0);
  });
  process.once("uncaughtException", (error) => {
    consoleLogger.error("Uncaught exception", error);
    void shutdown("uncaughtException", 1);
  });
  process.once("unhandledRejection", (reason) => {
    consoleLogger.error("Unhandled rejection", reason);
    void shutdown("unhandledRejection", 1);
  });
}

const invokedPath = process.argv[1];
const isMain =
  invokedPath !== undefined &&
  pathToFileURL(invokedPath).href === import.meta.url;

if (isMain) {
  void main().catch((error: unknown) => {
    consoleLogger.error("Failed to start PiNest Hub", error);
    process.exitCode = 1;
  });
}

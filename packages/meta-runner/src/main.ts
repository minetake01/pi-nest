import { pathToFileURL } from "node:url";
import { HubHttpClient } from "@pi-nest/shared";
import { PiMetaAgent } from "./agent.js";
import { loadMetaRunnerConfig } from "./config.js";
import { MetaRunner } from "./runner.js";

export async function main(): Promise<void> {
  const config = loadMetaRunnerConfig();
  const hub = new HubHttpClient({
    baseUrl: config.hubUrl,
    token: config.token,
  });
  await hub.health();
  const agent = new PiMetaAgent({
    agentDir: config.agentDir,
    cwd: config.harness?.repoPath ?? config.stateDir,
    turnTimeoutMs: config.turnTimeoutMs,
    logger: (message) => process.stderr.write(`${message}\n`),
  });
  const runner = new MetaRunner({
    config,
    hub,
    agent,
    logger: (message) => process.stderr.write(`${message}\n`),
  });
  await runner.initialize();
  runner.start();
  process.stderr.write(
    `[meta-runner] watching ${config.cursorName} on ${config.hubUrl}\n`,
  );

  let stopping = false;
  const shutdown = (): void => {
    if (stopping) {
      return;
    }
    stopping = true;
    runner.stop();
    process.exit(0);
  };
  for (const signal of ["SIGINT", "SIGTERM"] as const) {
    process.once(signal, shutdown);
  }
  process.once("uncaughtException", (error) => {
    process.stderr.write(`[meta-runner] uncaught exception: ${String(error)}\n`);
    runner.stop();
    process.exit(1);
  });
  process.once("unhandledRejection", (reason) => {
    process.stderr.write(`[meta-runner] unhandled rejection: ${String(reason)}\n`);
    runner.stop();
    process.exit(1);
  });
}

const invokedPath = process.argv[1];
const isMain =
  invokedPath !== undefined &&
  pathToFileURL(invokedPath).href === import.meta.url;

if (isMain) {
  void main().catch((error: unknown) => {
    process.stderr.write(`[meta-runner] failed to start: ${String(error)}\n`);
    process.exitCode = 1;
  });
}

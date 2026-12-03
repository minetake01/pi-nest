#!/usr/bin/env node
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { loadNodeConfig } from "./config.js";
import { NodeRuntime } from "./runtime.js";
import { runAuthCommand } from "./auth-cli.js";

export async function main(): Promise<void> {
  const args = process.argv.slice(2);
  if (args[0] === "auth") {
    const code = await runAuthCommand(args.slice(1));
    process.exitCode = code;
    return;
  }

  const config = loadNodeConfig();
  const runtime = new NodeRuntime({ config });

  const shutdown = async (): Promise<void> => {
    await runtime.stop();
    process.exit(0);
  };
  process.on("SIGINT", () => void shutdown());
  process.on("SIGTERM", () => void shutdown());

  await runtime.start();
  console.info(
    `[node] ${config.nodeId} connected to ${config.hubUrl} (approval=${config.approvalMode}, observer=${config.observerMode})`,
  );
}

const isEntrypoint =
  process.argv[1] !== undefined &&
  resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isEntrypoint) {
  main().catch((error) => {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  });
}

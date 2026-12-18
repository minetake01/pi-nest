#!/usr/bin/env node
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { loadMemoryRunnerConfig } from "./config.js";
import { MemoryRunner } from "./runner.js";

export async function main(): Promise<void> {
  const config = loadMemoryRunnerConfig();
  const runner = new MemoryRunner({ config });

  const tick = async (): Promise<void> => {
    const res = await runner.runOnce();
    if (res.ran) {
      console.info(
        `[memory] ${res.runId} events=${res.eventCount}${res.error ? ` error=${res.error}` : " ok"}`,
      );
    }
  };

  await tick();
  const timer = setInterval(() => void tick(), config.intervalMs);
  const stop = (): void => {
    clearInterval(timer);
    process.exit(0);
  };
  process.on("SIGINT", stop);
  process.on("SIGTERM", stop);
}

const isEntrypoint =
  process.argv[1] !== undefined &&
  resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isEntrypoint) {
  main().catch((err) => {
    console.error(err instanceof Error ? err.message : String(err));
    process.exit(1);
  });
}

#!/usr/bin/env node
import { loadMetaRunnerConfig } from "./config.js";
import { MetaRunner } from "./runner.js";

async function main(): Promise<void> {
  const config = loadMetaRunnerConfig();
  const runner = new MetaRunner({ config });

  const tick = async (): Promise<void> => {
    const res = await runner.runOnce();
    if (res.ran) {
      console.info(
        `[meta] ${res.runId} events=${res.eventCount}${res.error ? ` error=${res.error}` : " ok"}`,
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

main().catch((err) => {
  console.error(err instanceof Error ? err.message : String(err));
  process.exit(1);
});

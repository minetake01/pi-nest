import { pathToFileURL } from "node:url";
import { PiNodeRuntime } from "./runtime.js";

export async function main(): Promise<void> {
  const runtime = await PiNodeRuntime.create();
  await runtime.start();

  const log = (message: string): void => {
    process.stderr.write(`${message}\n`);
  };
  log(
    `[pi-node] ${runtime.config.nodeId} connected to ${runtime.config.hubUrl}`,
  );

  let stopping = false;
  const shutdown = async (reason: string, exitCode: number): Promise<void> => {
    if (stopping) {
      return;
    }
    stopping = true;
    log(`[pi-node] shutting down (${reason})`);
    try {
      await runtime.stop();
    } catch (error) {
      log(`[pi-node] shutdown failed: ${String(error)}`);
      process.exit(1);
    }
    process.exit(exitCode);
  };

  for (const signal of ["SIGINT", "SIGTERM"] as const) {
    process.once(signal, () => {
      void shutdown(signal, 0);
    });
  }
  process.once("uncaughtException", (error) => {
    log(`[pi-node] uncaught exception: ${String(error)}`);
    void shutdown("uncaughtException", 1);
  });
  process.once("unhandledRejection", (reason) => {
    log(`[pi-node] unhandled rejection: ${String(reason)}`);
    void shutdown("unhandledRejection", 1);
  });
}

const invokedPath = process.argv[1];
const isMain =
  invokedPath !== undefined &&
  pathToFileURL(invokedPath).href === import.meta.url;

if (isMain) {
  void main().catch((error: unknown) => {
    process.stderr.write(`[pi-node] failed to start: ${String(error)}\n`);
    process.exitCode = 1;
  });
}

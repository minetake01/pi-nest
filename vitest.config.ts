import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("./packages/shared/src/index.ts", import.meta.url),
);
const hubSyncEntry = fileURLToPath(
  new URL("./packages/plugins/hub-sync/src/index.ts", import.meta.url),
);
const memoryEntry = fileURLToPath(
  new URL("./packages/plugins/memory/src/index.ts", import.meta.url),
);
const observerEntry = fileURLToPath(
  new URL("./packages/plugins/observer/src/index.ts", import.meta.url),
);
const guardEntry = fileURLToPath(
  new URL("./packages/plugins/guard/src/index.ts", import.meta.url),
);
const piNodeHostEntry = fileURLToPath(
  new URL("./packages/pi-node/src/host.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/hub-sync": hubSyncEntry,
      "@pi-nest/memory": memoryEntry,
      "@pi-nest/observer": observerEntry,
      "@pi-nest/guard": guardEntry,
      "@pi-nest/pi-node/host": piNodeHostEntry,
    },
  },
  test: {
    projects: [
      "packages/shared",
      "packages/hub",
      "packages/pi-node",
      "packages/plugins/hub-sync",
      "packages/plugins/memory",
      "packages/plugins/observer",
      "packages/plugins/guard",
      "packages/meta-runner",
    ],
    testTimeout: 10_000,
    hookTimeout: 10_000,
    sequence: {
      concurrent: false,
    },
  },
});

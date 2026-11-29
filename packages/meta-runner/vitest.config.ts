import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../shared/src/index.ts", import.meta.url),
);
const hubEntry = fileURLToPath(
  new URL("../hub/src/index.ts", import.meta.url),
);
const hubSyncEntry = fileURLToPath(
  new URL("../plugins/hub-sync/src/index.ts", import.meta.url),
);
const memoryEntry = fileURLToPath(
  new URL("../plugins/memory/src/index.ts", import.meta.url),
);
const guardEntry = fileURLToPath(
  new URL("../plugins/guard/src/index.ts", import.meta.url),
);
const piNodeHostEntry = fileURLToPath(
  new URL("../pi-node/src/host.ts", import.meta.url),
);
const piNodeEntry = fileURLToPath(
  new URL("../pi-node/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/hub": hubEntry,
      "@pi-nest/hub-sync": hubSyncEntry,
      "@pi-nest/memory": memoryEntry,
      "@pi-nest/guard": guardEntry,
      "@pi-nest/pi-node/host": piNodeHostEntry,
      "@pi-nest/pi-node": piNodeEntry,
    },
  },
  test: {
    name: "@pi-nest/meta-runner",
  },
});

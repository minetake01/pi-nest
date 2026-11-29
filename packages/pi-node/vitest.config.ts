import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../shared/src/index.ts", import.meta.url),
);
const hubSyncEntry = fileURLToPath(
  new URL("../plugins/hub-sync/src/index.ts", import.meta.url),
);

const hubEntry = fileURLToPath(
  new URL("../hub/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/hub-sync": hubSyncEntry,
      "@pi-nest/hub": hubEntry,
    },
  },
  test: {
    name: "@pi-nest/pi-node",
  },
});

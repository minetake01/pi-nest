import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../../shared/src/index.ts", import.meta.url),
);
const hubSyncEntry = fileURLToPath(
  new URL("../hub-sync/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/hub-sync": hubSyncEntry,
    },
  },
  test: {
    name: "@pi-nest/observer",
  },
});

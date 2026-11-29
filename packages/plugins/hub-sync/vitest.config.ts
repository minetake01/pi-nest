import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../../shared/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
    },
  },
  test: {
    name: "@pi-nest/hub-sync",
  },
});

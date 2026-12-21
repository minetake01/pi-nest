import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("./packages/shared/src/index.ts", import.meta.url),
);
const memoryEntry = fileURLToPath(
  new URL("./packages/plugins/memory/src/index.ts", import.meta.url),
);
export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/memory": memoryEntry,
    },
  },
  test: {
    projects: [
      "packages/shared",
      "packages/hub",
      "packages/plugins/memory",
    ],
    testTimeout: 10_000,
    hookTimeout: 10_000,
    sequence: {
      concurrent: false,
    },
  },
});

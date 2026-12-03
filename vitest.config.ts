import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("./packages/shared/src/index.ts", import.meta.url),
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

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/memory": memoryEntry,
      "@pi-nest/observer": observerEntry,
      "@pi-nest/guard": guardEntry,
    },
  },
  test: {
    projects: [
      "packages/shared",
      "packages/hub",
      "packages/plugins/memory",
      "packages/plugins/observer",
      "packages/plugins/guard",
      "packages/meta-runner",
      "packages/paseo-plugin",
    ],
    testTimeout: 10_000,
    hookTimeout: 10_000,
    sequence: {
      concurrent: false,
    },
  },
});

import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../shared/src/index.ts", import.meta.url),
);
const hubEntry = fileURLToPath(
  new URL("../hub/src/index.ts", import.meta.url),
);
const memoryEntry = fileURLToPath(
  new URL("../plugins/memory/src/index.ts", import.meta.url),
);
const guardEntry = fileURLToPath(
  new URL("../plugins/guard/src/index.ts", import.meta.url),
);
const nodeEntry = fileURLToPath(
  new URL("../node/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/hub": hubEntry,
      "@pi-nest/memory": memoryEntry,
      "@pi-nest/guard": guardEntry,
      "@pi-nest/node": nodeEntry,
    },
  },
  test: {
    name: "@pi-nest/memory-runner",
  },
});

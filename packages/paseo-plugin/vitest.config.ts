import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const sharedEntry = fileURLToPath(
  new URL("../shared/src/index.ts", import.meta.url),
);
const memoryEntry = fileURLToPath(
  new URL("../plugins/memory/src/index.ts", import.meta.url),
);
const guardEntry = fileURLToPath(
  new URL("../plugins/guard/src/index.ts", import.meta.url),
);
const observerEntry = fileURLToPath(
  new URL("../plugins/observer/src/index.ts", import.meta.url),
);
const hubEntry = fileURLToPath(
  new URL("../hub/src/index.ts", import.meta.url),
);

export default defineConfig({
  resolve: {
    alias: {
      "@pi-nest/shared": sharedEntry,
      "@pi-nest/memory": memoryEntry,
      "@pi-nest/guard": guardEntry,
      "@pi-nest/observer": observerEntry,
      "@pi-nest/hub": hubEntry,
    },
  },
  test: {
    name: "@pi-nest/paseo-plugin",
  },
});

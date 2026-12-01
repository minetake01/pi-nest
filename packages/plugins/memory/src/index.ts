import type {
  ExtensionContext,
  ExtensionFactory,
} from "@earendil-works/pi-coding-agent";
import type {
  MemoryProvider,
  MemoryScope,
  MemoryUnit,
} from "@pi-nest/shared";
import { createMemoryTools } from "./tools.js";

export {
  BlobMemoryProvider,
  MemoryEvidenceError,
  type BlobMemoryProviderOptions,
} from "./provider.js";
export { createMemoryTools, type MemoryToolDependencies } from "./tools.js";

/**
 * The custom entry type used for the one-time global core injection. Its
 * presence is what makes resume idempotent: the restored transcript already
 * contains the core, so the plugin must not append it again.
 */
export const MEMORY_CORE_CUSTOM_TYPE = "pi-nest/memory-core";

export interface MemoryExtensionDependencies {
  provider: MemoryProvider;
  /** Resolved per call; see `MemoryToolDependencies.scopes`. */
  scopes: () => MemoryScope[];
  logger?: (message: string) => void;
}

export function formatGlobalCore(units: readonly MemoryUnit[]): string {
  const lines = [
    "<pi-nest-memory-core>",
    "Standing global policies curated by the PiNest harness. Follow them unless the human explicitly overrides one.",
  ];
  for (const unit of units) {
    lines.push(`- [${unit.id}] ${unit.content}`);
  }
  lines.push("</pi-nest-memory-core>");
  return lines.join("\n");
}

async function injectCoreOnce(
  pi: Parameters<ExtensionFactory>[0],
  ctx: ExtensionContext,
  deps: MemoryExtensionDependencies,
): Promise<void> {
  const alreadyInjected = ctx.sessionManager
    .getEntries()
    .some(
      (entry) =>
        entry.type === "custom_message" &&
        entry.customType === MEMORY_CORE_CUSTOM_TYPE,
    );
  if (alreadyInjected) {
    return;
  }

  let core: MemoryUnit[];
  try {
    core = await deps.provider.getGlobalCore();
  } catch (error) {
    // A memory outage must not prevent the session from starting; the next
    // session start retries because no marker was appended.
    deps.logger?.(
      `[memory] failed to load global core: ${
        error instanceof Error ? error.message : String(error)
      }`,
    );
    return;
  }
  if (core.length === 0) {
    return;
  }

  pi.sendMessage({
    customType: MEMORY_CORE_CUSTOM_TYPE,
    content: formatGlobalCore(core),
    display: false,
    details: { unit_ids: core.map((unit) => unit.id) },
  });
}

/**
 * Memory plugin: read-only tools plus the one-time global core injection.
 * Writing memory is deliberately absent from the agent-facing surface; only
 * the host (Scale 3 or an operator) holds a provider that calls `applyPatch`.
 */
export function createMemoryExtension(
  deps: MemoryExtensionDependencies,
): ExtensionFactory {
  return (pi) => {
    createMemoryTools(deps, (tool) => {
      pi.registerTool(tool);
    });
    pi.on("session_start", async (_event, ctx) => {
      await injectCoreOnce(pi, ctx, deps);
    });
  };
}

import type { MemoryUnit } from "@pi-nest/shared";

export {
  BlobMemoryProvider,
  MemoryEvidenceError,
  type BlobMemoryProviderOptions,
} from "./provider.js";
export {
  memoryMatchScore,
  normalizeMemoryText,
  rankMemoryUnits,
  tokenizeMemoryText,
} from "./retrieval.js";
export {
  MEMORY_STATE_VERSION,
  type AppliedMemoryPatch,
  type MemoryScopeState,
  type MemoryTombstone,
  type StoredMemoryUnit,
} from "./state.js";

/**
 * Formats global memory units as plain Markdown for syncing into harness
 * AGENTS.md / CLAUDE.md files.
 */
export function formatGlobalMemoryMarkdown(
  units: readonly MemoryUnit[],
): string {
  const lines = [
    "# PiNest Global Memory",
    "",
    "Standing global policies curated by PiNest. Follow them unless explicitly overridden.",
    "",
  ];
  for (const unit of units) {
    lines.push(`- **[${unit.id}]** ${unit.content}`);
  }
  lines.push("");
  return lines.join("\n");
}

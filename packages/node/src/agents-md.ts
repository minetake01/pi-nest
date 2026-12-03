import { mkdir, readFile, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import type { AgentsMdMode, HarnessId, MemoryUnit } from "@pi-nest/shared";
import { formatGlobalMemoryMarkdown } from "@pi-nest/memory";

const MARKER_START = "<!-- pi-nest:global-memory:start -->";
const MARKER_END = "<!-- pi-nest:global-memory:end -->";

export function sharedGlobalMemoryFile(homeDir = homedir()): string {
  return join(homeDir, ".pi-nest", "global-memory.md");
}

export function defaultAgentsMdPath(
  harness: HarnessId,
  homeDir = homedir(),
): string | null {
  switch (harness) {
    case "dsh":
      return join(homeDir, ".dsh", "AGENTS.md");
    case "claude":
      return join(homeDir, ".claude", "CLAUDE.md");
    case "agy":
      return join(homeDir, ".gemini", "GEMINI.md");
    case "pi":
      return join(homeDir, ".pi-nest", "agent", "AGENTS.md");
    case "custom":
      return null;
  }
}

export interface SyncAgentsMdResult {
  synced_path: string | null;
  imported_existing?: string;
}

/**
 * Synchronizes PiNest's global Memory into a harness's global instruction file
 * according to the per-harness mode:
 *
 * - `off`: do not touch the file.
 * - `manage`: PiNest owns the file and writes global memory directly.
 * - `import_and_manage`: if an existing non-PiNest file is present, return its
 *   contents so the caller can ingest it into memory, then replace the file.
 * - `append_ref`: write `~/.pi-nest/global-memory.md` and idempotently append
 *   either a native `@` include (`agy` / `claude`) or a fenced marker section
 *   (`dsh` / `pi`) to the harness file without clobbering manual rules.
 */
export async function syncHarnessAgentsMd(options: {
  harness: HarnessId;
  mode: AgentsMdMode;
  targetPath: string | null;
  units: readonly MemoryUnit[];
  homeDir?: string;
}): Promise<SyncAgentsMdResult> {
  if (options.mode === "off" || options.targetPath === null) {
    return { synced_path: null };
  }

  const markdown = formatGlobalMemoryMarkdown(options.units);
  const sharedFile = sharedGlobalMemoryFile(options.homeDir);
  await mkdir(dirname(sharedFile), { recursive: true });
  await writeFile(sharedFile, markdown, "utf8");

  await mkdir(dirname(options.targetPath), { recursive: true });

  let existing: string | null = null;
  try {
    existing = await readFile(options.targetPath, "utf8");
  } catch {
    existing = null;
  }

  if (options.mode === "manage") {
    await writeFile(options.targetPath, markdown, "utf8");
    return { synced_path: options.targetPath };
  }

  if (options.mode === "import_and_manage") {
    const alreadyManaged =
      existing !== null && existing.startsWith("# PiNest Global Memory");
    await writeFile(options.targetPath, markdown, "utf8");
    return {
      synced_path: options.targetPath,
      ...(existing !== null && !alreadyManaged && existing.trim().length > 0
        ? { imported_existing: existing }
        : {}),
    };
  }

  // append_ref
  const refLine =
    options.harness === "agy"
      ? `@[PiNest Global Memory](~/.pi-nest/global-memory.md)`
      : options.harness === "claude"
        ? `@~/.pi-nest/global-memory.md`
        : markdown.trim();

  const block = `${MARKER_START}\n${refLine}\n${MARKER_END}`;
  const base = existing ?? "";
  const startIdx = base.indexOf(MARKER_START);
  const endIdx = base.indexOf(MARKER_END);
  let next: string;
  if (startIdx !== -1 && endIdx !== -1 && endIdx >= startIdx) {
    next =
      base.slice(0, startIdx) +
      block +
      base.slice(endIdx + MARKER_END.length);
  } else {
    const sep = base.length === 0 ? "" : base.endsWith("\n") ? "\n" : "\n\n";
    next = `${base}${sep}${block}\n`;
  }
  await writeFile(options.targetPath, next, "utf8");
  return { synced_path: options.targetPath };
}

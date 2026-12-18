import { lstat, readdir, readFile } from "node:fs/promises";
import { basename, join } from "node:path";
import {
  SESSION_MONITOR_WORKSPACE_ENTRY_LIMIT,
  SESSION_MONITOR_WORKSPACE_FILE_CHARS,
} from "./defaults.js";
import type { MonitorWorkspaceSnapshot } from "./session-monitor-model.js";

const ROOT_TEXT_FILES = ["README.md", "package.json", "pyproject.toml", "Cargo.toml"] as const;
const MAX_TEXT_FILE_BYTES = 128 * 1024;

/**
 * Builds the Session Monitor's bounded, read-only workspace view. It never
 * writes, executes, follows symlinks, or reads environment/secret files.
 */
export async function readWorkspaceSnapshot(
  cwd: string,
  git: { branch: string | null; head: string | null },
): Promise<MonitorWorkspaceSnapshot> {
  const directory = await readdir(cwd, { withFileTypes: true });
  const entries = directory
    .filter((entry) => entry.name !== ".git")
    .sort((left, right) => left.name.localeCompare(right.name))
    .slice(0, SESSION_MONITOR_WORKSPACE_ENTRY_LIMIT)
    .map((entry) => `${entry.name}${entry.isDirectory() ? "/" : ""}`);

  const files: Record<string, string> = {};
  for (const name of ROOT_TEXT_FILES) {
    try {
      const path = join(cwd, name);
      const stat = await lstat(path);
      // lstat does not follow links: a symlink here is deliberately not read.
      if (!stat.isFile() || stat.size > MAX_TEXT_FILE_BYTES) continue;
      const text = await readFile(path, "utf8");
      files[name] = text.slice(0, SESSION_MONITOR_WORKSPACE_FILE_CHARS);
    } catch {
      // A missing or unreadable file is simply absent from the view.
    }
  }
  return {
    root: basename(cwd),
    entries,
    files,
    git_branch: git.branch,
    git_head: git.head,
  };
}

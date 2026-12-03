import { execFile } from "node:child_process";
import { basename } from "node:path";
import { promisify } from "node:util";
import {
  normalizeGitRemoteUrl,
  type HubClient,
} from "@pi-nest/shared";

const execFileAsync = promisify(execFile);

export class PaseoProjectResolver {
  private readonly cache = new Map<string, string | null>();

  async resolve(cwd: string, client: HubClient): Promise<string | null> {
    if (!cwd.trim()) return null;
    if (this.cache.has(cwd)) {
      return this.cache.get(cwd) ?? null;
    }

    let remoteAlias: string | null = null;
    try {
      const { stdout } = await execFileAsync(
        "git",
        ["-C", cwd, "remote", "get-url", "origin"],
        { timeout: 3_000 },
      );
      const url = stdout.trim();
      if (url.length > 0) {
        remoteAlias = normalizeGitRemoteUrl(url);
      }
    } catch {
      // Not a git repo or no origin remote.
    }

    if (remoteAlias !== null) {
      try {
        const existing = await client.findProjectByAlias(remoteAlias);
        if (existing !== null) {
          this.cache.set(cwd, existing.project_id);
          return existing.project_id;
        }
        const created = await client.createProject({
          name: basename(cwd) || remoteAlias,
          aliases: [remoteAlias],
        });
        this.cache.set(cwd, created.project_id);
        return created.project_id;
      } catch {
        return null;
      }
    }

    this.cache.set(cwd, null);
    return null;
  }
}

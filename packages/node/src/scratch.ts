import { mkdir, readdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { normalizeLocalPath } from "./project-resolver.js";

/**
 * The scratch workspace an unattached session starts in. It lives under the
 * node's state directory, so the resolver's ephemeral rule covers it and a
 * project promotion can never land back inside it.
 */
export class ScratchWorkspaces {
  private readonly root: string;

  constructor(root: string) {
    this.root = root;
  }

  /**
   * Creates `<root>/<session id>/`. The session id is a UUIDv7, so the name is
   * unique and collision-free without a registry.
   */
  async create(sessionId: string): Promise<string> {
    const dir = join(this.root, sessionId);
    await mkdir(dir, { recursive: true });
    return dir;
  }

  /** True when `cwd` is a scratch workspace of this node. */
  owns(cwd: string): boolean {
    if (this.root.length === 0) {
      return false;
    }
    const root = normalizeLocalPath(this.root);
    const normalized = normalizeLocalPath(cwd);
    return normalized.startsWith(`${root}/`);
  }

  /**
   * The files a promotion leaves behind, relative paths. An empty scratch
   * directory is removed; a populated one is kept so the operator can move
   * what the session wrote before it joined a project.
   */
  async release(sessionId: string, cwd: string): Promise<string[]> {
    if (!this.owns(cwd)) {
      return [];
    }
    if (normalizeLocalPath(cwd) !== normalizeLocalPath(join(this.root, sessionId))) {
      // The directory names the session it was created for; a mismatch means
      // the host lost that pairing, and silently keeping the directory would
      // hide the session's leftover files.
      throw new Error(
        `scratch workspace ${cwd} does not belong to session ${sessionId}`,
      );
    }
    const remaining = (await readdir(cwd)).sort();
    if (remaining.length === 0) {
      await rm(cwd, { recursive: true });
    }
    return remaining;
  }
}

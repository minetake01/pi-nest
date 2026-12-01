import { mkdir, readdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { isEphemeralPath, normalizeLocalPath } from "./project-resolver.js";

/**
 * The scratch workspace an unattached session starts in. It lives under the
 * node's state directory, so the resolver's ephemeral rule covers it and a
 * project promotion can never land back inside it.
 */
export class ScratchWorkspaces {
  private readonly root: string;
  private readonly extraEphemeral: readonly string[];

  constructor(root: string, extraEphemeral: readonly string[] = []) {
    this.root = root;
    this.extraEphemeral = extraEphemeral;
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
    return isEphemeralPath(cwd, [this.root, ...this.extraEphemeral]);
  }

  /**
   * The files a promotion leaves behind, relative paths. An empty scratch
   * directory is removed; a populated one is kept so the operator can move
   * what the session wrote before it joined a project.
   */
  async release(sessionId: string, cwd: string): Promise<string[]> {
    if (normalizeLocalPath(cwd) !== normalizeLocalPath(join(this.root, sessionId))) {
      return [];
    }
    const remaining = (await readdir(cwd)).sort();
    if (remaining.length === 0) {
      await rm(cwd, { recursive: true });
    }
    return remaining;
  }
}

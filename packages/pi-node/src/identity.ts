import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { INITIAL_EPOCH } from "./defaults.js";

interface IdentityFile {
  version: 1;
  epoch: number;
}

/**
 * The node id is configuration, but the connection epoch must survive restarts
 * so a restarted process can fence an older connection instead of being
 * rejected by it.
 */
export class NodeIdentityStore {
  private readonly path: string;
  private epoch: number;

  private constructor(path: string, epoch: number) {
    this.path = path;
    this.epoch = epoch;
  }

  static async open(stateDir: string): Promise<NodeIdentityStore> {
    const path = join(stateDir, "node-identity.json");
    let epoch = INITIAL_EPOCH;
    try {
      const raw = await readFile(path, "utf8");
      const parsed = JSON.parse(raw) as IdentityFile;
      if (
        parsed.version === 1 &&
        Number.isSafeInteger(parsed.epoch) &&
        parsed.epoch > epoch
      ) {
        epoch = parsed.epoch;
      }
    } catch {
      // First start or unreadable state: start from the initial epoch.
    }
    const store = new NodeIdentityStore(path, epoch);
    await store.persist();
    return store;
  }

  nextEpoch(): number {
    this.epoch += 1;
    void this.persist();
    return this.epoch;
  }

  private async persist(): Promise<void> {
    await mkdir(dirname(this.path), { recursive: true });
    const temp = `${this.path}.${process.pid}.tmp`;
    const data: IdentityFile = { version: 1, epoch: this.epoch };
    await writeFile(temp, JSON.stringify(data, null, 2), "utf8");
    await rename(temp, this.path);
  }
}

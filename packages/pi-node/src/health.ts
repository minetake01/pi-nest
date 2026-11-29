import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import type { SessionPluginContext } from "@pi-nest/shared";

interface RevisionState {
  version: 1;
  active: string;
  lastKnownGood: string | null;
}

export class RevisionStore {
  private readonly path: string;
  private state: RevisionState;

  private constructor(path: string, state: RevisionState) {
    this.path = path;
    this.state = state;
  }

  static async open(
    stateDir: string,
    active: string,
  ): Promise<RevisionStore> {
    const path = join(stateDir, "harness-revisions.json");
    let state: RevisionState = {
      version: 1,
      active,
      lastKnownGood: null,
    };
    try {
      const parsed = JSON.parse(await readFile(path, "utf8")) as RevisionState;
      if (parsed.version === 1 && typeof parsed.active === "string") {
        state = {
          version: 1,
          active,
          lastKnownGood:
            typeof parsed.lastKnownGood === "string"
              ? parsed.lastKnownGood
              : null,
        };
      }
    } catch {
      // First start.
    }
    const store = new RevisionStore(path, state);
    await store.persist();
    return store;
  }

  get active(): string {
    return this.state.active;
  }

  get lastKnownGood(): string | null {
    return this.state.lastKnownGood;
  }

  async markHealthy(revision: string): Promise<void> {
    this.state = {
      ...this.state,
      lastKnownGood: revision,
    };
    await this.persist();
  }

  async rollback(): Promise<string | null> {
    const previous = this.state.lastKnownGood;
    if (previous === null || previous === this.state.active) {
      return null;
    }
    this.state = { ...this.state, active: previous };
    await this.persist();
    return previous;
  }

  private async persist(): Promise<void> {
    await mkdir(dirname(this.path), { recursive: true });
    const temp = `${this.path}.${process.pid}.tmp`;
    await writeFile(temp, JSON.stringify(this.state, null, 2), "utf8");
    await rename(temp, this.path);
  }
}

export type HarnessFactoryForContext = (
  context: SessionPluginContext,
) => ExtensionFactory;

/**
 * A harness revision is a directory that owns the composition of its plugins,
 * not a single `hub-sync.js`. The host supplies the per-session context and the
 * revision decides which plugins to load from it.
 */
export async function loadRevisionFactory(options: {
  harnessDir: string;
  revision: string;
}): Promise<HarnessFactoryForContext> {
  const modulePath = join(
    options.harnessDir,
    "revisions",
    options.revision,
    "harness.js",
  );
  const module = (await import(pathToFileURL(modulePath).href)) as {
    createHarnessExtension?: HarnessFactoryForContext;
  };
  if (typeof module.createHarnessExtension !== "function") {
    throw new Error(
      `Harness revision ${options.revision} does not export createHarnessExtension`,
    );
  }
  return module.createHarnessExtension;
}

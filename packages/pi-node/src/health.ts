import { mkdir, readFile, rename, stat, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import type { ExtensionFactory } from "@earendil-works/pi-coding-agent";
import type { SessionPluginContext } from "@pi-nest/shared";

interface RevisionState {
  version: 1;
  active: string;
  lastKnownGood: string | null;
  failed: string[];
}

const MAX_FAILED_REVISIONS = 50;
const REVISION_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;

function isNodeError(error: unknown): error is NodeJS.ErrnoException {
  return error instanceof Error && "code" in error;
}

function parseState(value: unknown): RevisionState {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new Error("harness-revisions.json must contain an object");
  }
  const record = value as Record<string, unknown>;
  if (record["version"] !== 1) {
    throw new Error("harness-revisions.json has an unsupported version");
  }
  if (typeof record["active"] !== "string" || record["active"].length === 0) {
    throw new Error("harness-revisions.json has no active revision");
  }
  const lastKnownGood = record["lastKnownGood"];
  if (lastKnownGood !== null && typeof lastKnownGood !== "string") {
    throw new Error("harness-revisions.json has an invalid lastKnownGood");
  }
  const failedValue = record["failed"];
  const failed =
    failedValue === undefined
      ? []
      : Array.isArray(failedValue) &&
          failedValue.every((item) => typeof item === "string")
        ? [...failedValue]
        : null;
  if (failed === null) {
    throw new Error("harness-revisions.json has an invalid failed list");
  }
  return {
    version: 1,
    active: record["active"],
    lastKnownGood,
    failed,
  };
}

/**
 * Durable revision state. A failed revision stays failed across restarts, so a
 * supervisor that keeps requesting it does not undo a successful rollback.
 */
export class RevisionStore {
  private readonly path: string;
  private state: RevisionState;

  private constructor(path: string, state: RevisionState) {
    this.path = path;
    this.state = state;
  }

  static async open(
    stateDir: string,
    requested: string,
  ): Promise<RevisionStore> {
    const path = join(stateDir, "harness-revisions.json");
    let persisted: RevisionState | null = null;
    try {
      persisted = parseState(
        JSON.parse(await readFile(path, "utf8")) as unknown,
      );
    } catch (error) {
      if (!isNodeError(error) || error.code !== "ENOENT") {
        throw error;
      }
    }

    const failed = persisted?.failed ?? [];
    const lastKnownGood = persisted?.lastKnownGood ?? null;
    const active =
      failed.includes(requested) && lastKnownGood !== null
        ? lastKnownGood
        : requested;
    const store = new RevisionStore(path, {
      version: 1,
      active,
      lastKnownGood,
      failed,
    });
    await store.persist();
    return store;
  }

  get active(): string {
    return this.state.active;
  }

  get lastKnownGood(): string | null {
    return this.state.lastKnownGood;
  }

  get failed(): readonly string[] {
    return [...this.state.failed];
  }

  async markHealthy(revision: string): Promise<void> {
    this.state = {
      ...this.state,
      active: revision,
      lastKnownGood: revision,
      failed: this.state.failed.filter((item) => item !== revision),
    };
    await this.persist();
  }

  async rollback(): Promise<string | null> {
    const previous = this.state.lastKnownGood;
    if (previous === null || previous === this.state.active) {
      return null;
    }
    const failed = [
      ...this.state.failed.filter((item) => item !== this.state.active),
      this.state.active,
    ].slice(-MAX_FAILED_REVISIONS);
    this.state = { ...this.state, active: previous, failed };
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

/**
 * What the host owns and passes to every harness composition, in-process or
 * revision. The revision owns *which* plugins run; the host owns the operator's
 * policy that applies across revisions.
 */
export interface HarnessHostOptions {
  observerMode: "shadow" | "active";
  /**
   * Stage-1 gate model; null disables the observer. A composition must not
   * register the observer when this is null, and must register it when set:
   * the startup probe holds it to exactly that.
   */
  observerGateModel: string | null;
  /** Stage-2 `provider/model-id`; null uses the judged session's model. */
  observerModel: string | null;
  logger?: (message: string) => void;
}

export type HarnessFactoryForContext = (
  context: SessionPluginContext,
  hostOptions: HarnessHostOptions,
) => ExtensionFactory;

function validateRevision(revision: string): void {
  if (
    !REVISION_PATTERN.test(revision) ||
    revision.includes("..") ||
    revision.length > 128
  ) {
    throw new Error(`Invalid harness revision name ${JSON.stringify(revision)}`);
  }
}

/**
 * A harness revision is a directory that owns the composition of its plugins,
 * not a single `hub-sync.js`. The host supplies the per-session context plus
 * its policy options and the revision decides which plugins to load from them.
 */
export async function loadRevisionFactory(options: {
  harnessDir: string;
  revision: string;
}): Promise<HarnessFactoryForContext> {
  validateRevision(options.revision);
  const modulePath = join(
    options.harnessDir,
    "revisions",
    options.revision,
    "harness.js",
  );
  const info = await stat(modulePath);
  const url = pathToFileURL(modulePath);
  // A local revision edit must not be hidden by the ESM module cache.
  url.searchParams.set("mtime", String(info.mtimeMs));
  const module = (await import(url.href)) as {
    createHarnessExtension?: HarnessFactoryForContext;
  };
  if (typeof module.createHarnessExtension !== "function") {
    throw new Error(
      `Harness revision ${options.revision} does not export createHarnessExtension`,
    );
  }
  return module.createHarnessExtension;
}


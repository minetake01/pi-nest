import type {
  HubReader,
  MemoryPatch,
  MemoryPatchResult,
  MemoryProvider,
  MemoryScope,
} from "@pi-nest/shared";
import type { HarnessReport } from "./harness.js";
import { HarnessWorkspace } from "./harness.js";

export interface MetaToolsetOptions {
  reader: HubReader;
  memory: MemoryProvider;
  scopes: readonly MemoryScope[];
  harness?: HarnessWorkspace;
}

/**
 * The host-side implementation of the tools exposed to the meta agent. The
 * deterministic fake agent calls the same surface as the Pi tools, so tests
 * exercise the real validation and Git paths.
 */
export class MetaToolset {
  readonly reader: HubReader;
  readonly memory: MemoryProvider;
  readonly scopes: readonly MemoryScope[];
  private readonly harness: HarnessWorkspace | null;
  private readonly patches: Array<{
    patch: MemoryPatch;
    result: MemoryPatchResult;
  }> = [];
  private report: HarnessReport | null = null;

  constructor(options: MetaToolsetOptions) {
    this.reader = options.reader;
    this.memory = options.memory;
    this.scopes = [...options.scopes];
    this.harness = options.harness ?? null;
  }

  async applyMemoryPatch(patch: MemoryPatch): Promise<MemoryPatchResult> {
    const result = await this.memory.applyPatch(patch);
    this.patches.push({ patch, result });
    return result;
  }

  async writeHarnessFile(
    relativePath: string,
    content: string,
  ): Promise<{ path: string; bytes: number }> {
    return this.requireHarness().writeFile(relativePath, content);
  }

  async readHarnessFile(relativePath: string): Promise<string> {
    return this.requireHarness().readFile(relativePath);
  }

  async harnessStatus(): Promise<{
    branch: string;
    worktree: string | null;
    changed: boolean;
    porcelain: string;
  }> {
    return this.requireHarness().status();
  }

  async harnessDiff(): Promise<string> {
    return this.requireHarness().diff();
  }

  async finalizeHarness(): Promise<HarnessReport | null> {
    if (this.harness === null) {
      return null;
    }
    this.report = await this.harness.finalize();
    return this.report;
  }

  /** Patches this run applied, with the ops, for the run record. */
  get appliedPatches(): ReadonlyArray<{
    patch: MemoryPatch;
    result: MemoryPatchResult;
  }> {
    return [...this.patches];
  }

  get harnessReport(): HarnessReport | null {
    return this.report;
  }

  private requireHarness(): HarnessWorkspace {
    if (this.harness === null) {
      throw new Error("Harness Git Repo is not configured");
    }
    return this.harness;
  }
}


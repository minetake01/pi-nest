import type {
  CanonicalEvent,
  EventKind,
  MetaTurnSummary,
  Project,
  RunnerCursor,
} from "@pi-nest/shared";
import type { HarnessReport } from "./harness.js";
import type { MetaToolset } from "./toolset.js";

export interface MetaAgentInput {
  run_id: string;
  events: readonly CanonicalEvent[];
  /**
   * The runner's own `meta_run` records appended since the cursor: what the
   * previous runs did (or why they failed). Context for this run, never part of
   * its range and never Memory evidence.
   */
  prior_runs: readonly CanonicalEvent[];
  projects: readonly Project[];
  toolset: MetaToolset;
  prompt: string;
}

export interface MetaAgent {
  /** Runs the turn and says what it ran on and what it used. */
  run(input: MetaAgentInput): Promise<MetaTurnSummary>;
}

export interface MetaRunResult {
  run_id: string;
  processed: number;
  cursor: RunnerCursor | null;
  harness: HarnessReport | null;
}

export interface MetaRunnerConfig {
  hubUrl: string;
  token: string;
  cursorName: string;
  intervalMs: number;
  /**
   * Minimum milliseconds of harness-wide quiet (no active turns and no new
   * non-meta events) before running a batch. Undefined or 0 runs immediately.
   */
  quietWindowMs?: number;
  batchSize: number;
  turnTimeoutMs: number;
  stateDir: string;
  agentDir: string;
  memoryPrefix: string;
  eventKinds: readonly EventKind[] | null;
  harness: HarnessConfig | null;
}

export interface HarnessConfig {
  repoPath: string;
  baseBranch: string;
  testCommand: readonly string[];
  shadowCommand: readonly string[] | null;
  worktreeRoot: string;
  reportDir: string;
  commandTimeoutMs: number;
}

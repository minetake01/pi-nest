import { homedir } from "node:os";
import { join, resolve } from "node:path";
import {
  MEMORY_STATE_PREFIX,
  ValidationError,
  parseEventKind,
  type EventKind,
} from "@pi-nest/shared";
import type { HarnessConfig, MetaRunnerConfig } from "./types.js";

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (value === undefined || value.trim().length === 0) {
    throw new ValidationError(name, "is required");
  }
  return value.trim();
}

function nonNegativeInteger(
  env: NodeJS.ProcessEnv,
  name: string,
  fallback: number,
): number {
  const raw = env[name];
  if (raw === undefined) {
    return fallback;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 0) {
    throw new ValidationError(name, "must be a non-negative integer");
  }
  return value;
}

function positiveInteger(
  env: NodeJS.ProcessEnv,
  name: string,
  fallback: number,
): number {
  const raw = env[name];
  if (raw === undefined) {
    return fallback;
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 1) {
    throw new ValidationError(name, "must be a positive integer");
  }
  return value;
}

function parseCommand(
  env: NodeJS.ProcessEnv,
  name: string,
  requiredCommand: boolean,
): readonly string[] | null {
  const raw = env[name];
  if (raw === undefined || raw.trim().length === 0) {
    if (requiredCommand) {
      throw new ValidationError(name, "is required");
    }
    return null;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw) as unknown;
  } catch {
    throw new ValidationError(name, "must be a JSON array of strings");
  }
  if (
    !Array.isArray(parsed) ||
    parsed.length === 0 ||
    parsed.some((item) => typeof item !== "string" || item.length === 0)
  ) {
    throw new ValidationError(name, "must be a non-empty JSON array of strings");
  }
  return parsed as string[];
}

function parseEventKinds(value: string | undefined): readonly EventKind[] | null {
  if (value === undefined || value.trim().length === 0) {
    return null;
  }
  const kinds = value
    .split(",")
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
    .map((item) => parseEventKind(item, "PI_NEST_META_EVENT_KINDS"));
  if (kinds.length === 0) {
    throw new ValidationError(
      "PI_NEST_META_EVENT_KINDS",
      "must not be empty",
    );
  }
  return [...new Set(kinds)];
}

function harnessConfig(
  env: NodeJS.ProcessEnv,
  stateDir: string,
): HarnessConfig | null {
  const repo = env["PI_NEST_META_HARNESS_REPO"];
  if (repo === undefined || repo.trim().length === 0) {
    return null;
  }
  const testCommand = parseCommand(env, "PI_NEST_META_TEST_COMMAND", true);
  if (testCommand === null) {
    throw new ValidationError("PI_NEST_META_TEST_COMMAND", "is required");
  }
  const shadowCommand = parseCommand(
    env,
    "PI_NEST_META_SHADOW_COMMAND",
    false,
  );
  return {
    repoPath: resolve(repo),
    baseBranch: env["PI_NEST_META_BASE_BRANCH"] ?? "main",
    testCommand,
    shadowCommand,
    worktreeRoot: resolve(
      env["PI_NEST_META_WORKTREE_DIR"] ?? join(stateDir, "worktrees"),
    ),
    reportDir: resolve(
      env["PI_NEST_META_REPORT_DIR"] ?? join(stateDir, "reports"),
    ),
    commandTimeoutMs: positiveInteger(
      env,
      "PI_NEST_META_COMMAND_TIMEOUT_MS",
      300_000,
    ),
  };
}

export function loadMetaRunnerConfig(
  env: NodeJS.ProcessEnv = process.env,
): MetaRunnerConfig {
  const stateDir = resolve(
    env["PI_NEST_META_STATE_DIR"] ?? join(homedir(), ".pi-nest", "meta"),
  );
  return {
    hubUrl: (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").replace(
      /\/+$/,
      "",
    ),
    token: required(env, "PI_NEST_META_TOKEN"),
    cursorName: env["PI_NEST_META_CURSOR"] ?? "meta/global",
    intervalMs: positiveInteger(
      env,
      "PI_NEST_META_INTERVAL_MS",
      300_000,
    ),
    quietWindowMs: nonNegativeInteger(
      env,
      "PI_NEST_META_QUIET_WINDOW_MS",
      300_000,
    ),
    batchSize: positiveInteger(env, "PI_NEST_META_BATCH_SIZE", 500),
    turnTimeoutMs: positiveInteger(
      env,
      "PI_NEST_META_TURN_TIMEOUT_MS",
      600_000,
    ),
    stateDir,
    agentDir: resolve(
      env["PI_NEST_META_AGENT_DIR"] ?? join(stateDir, "agent"),
    ),
    memoryPrefix: MEMORY_STATE_PREFIX,
    eventKinds: parseEventKinds(env["PI_NEST_META_EVENT_KINDS"]),
    harness: harnessConfig(env, stateDir),
  };
}

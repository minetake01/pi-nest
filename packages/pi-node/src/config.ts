import { homedir } from "node:os";
import { join, resolve } from "node:path";
import {
  GUARD_ACTIONS,
  isGuardAction,
  type GuardAction,
  type GuardMode,
} from "@pi-nest/guard";
import { ValidationError, type HostOs } from "@pi-nest/shared";
import type { SessionHostConfig } from "./host-config.js";

export interface PiNodeConfig extends SessionHostConfig {
  hubUrl: string;
  wsUrl: string;
  token: string;
  epoch: number;
  stateDir: string;
  harnessDir: string | null;
  harnessRevision: string | null;
  heartbeatIntervalMs: number;
  memoryBlobPrefix: string;
  treatTmpAsEphemeral: boolean;
  /** Parent of the scratch workspaces unattached sessions start in. */
  scratchDir: string;
  observerMode: "shadow" | "active";
  observerMaxSteers: number;
  observerTimeoutMs: number;
  observerHistoryLimit: number;
  observerMaxUnits: number;
  observerMaxEvents: number;
  observerModel: string | null;
  guardMode: GuardMode;
  guardAllow: GuardAction[];
}

function required(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name];
  if (value === undefined || value.trim().length === 0) {
    throw new ValidationError(name, "is required");
  }
  return value.trim();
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

export function defaultAgentDir(): string {
  return join(homedir(), ".pi-nest", "agent");
}

export function hostOs(): HostOs {
  switch (process.platform) {
    case "win32":
      return "windows";
    case "darwin":
      return "macos";
    default:
      return "linux";
  }
}

function deriveWsUrl(hubUrl: string): string {
  const url = new URL(hubUrl);
  if (url.protocol === "https:") {
    url.protocol = "wss:";
  } else if (url.protocol === "http:") {
    url.protocol = "ws:";
  } else if (url.protocol !== "ws:" && url.protocol !== "wss:") {
    throw new ValidationError(
      "PI_NEST_HUB_URL",
      "must be an http(s) or ws(s) URL",
    );
  }
  url.pathname = "/ws";
  url.search = "";
  url.hash = "";
  return url.toString();
}

function observerMode(value: string | undefined): "shadow" | "active" {
  if (value === undefined) {
    return "shadow";
  }
  if (value === "shadow" || value === "active") {
    return value;
  }
  throw new ValidationError(
    "PI_NEST_NODE_OBSERVER_MODE",
    'must be "shadow" or "active"',
  );
}

function optionalModel(value: string | undefined): string | null {
  if (value === undefined) {
    return null;
  }
  const trimmed = value.trim();
  if (trimmed.length === 0) {
    return null;
  }
  const slash = trimmed.indexOf("/");
  if (slash <= 0 || slash === trimmed.length - 1) {
    throw new ValidationError(
      "PI_NEST_NODE_OBSERVER_MODEL",
      'must be "provider/model-id"',
    );
  }
  return trimmed;
}

function guardMode(value: string | undefined): GuardMode {
  if (value === undefined) {
    return "active";
  }
  if (value === "shadow" || value === "active") {
    return value;
  }
  throw new ValidationError(
    "PI_NEST_NODE_GUARD_MODE",
    'must be "active" or "shadow"',
  );
}

function guardAllow(value: string | undefined): GuardAction[] {
  if (value === undefined) {
    return [];
  }
  const allowed: GuardAction[] = [];
  for (const raw of value.split(",")) {
    const action = raw.trim();
    if (action.length === 0) {
      continue;
    }
    if (!isGuardAction(action)) {
      throw new ValidationError(
        "PI_NEST_NODE_GUARD_ALLOW",
        `unknown action "${action}"; expected one of ${GUARD_ACTIONS.join(", ")}`,
      );
    }
    if (!allowed.includes(action)) {
      allowed.push(action);
    }
  }
  return allowed;
}

function booleanFlag(value: string | undefined, fallback: boolean): boolean {
  if (value === undefined) {
    return fallback;
  }
  if (value === "true") {
    return true;
  }
  if (value === "false") {
    return false;
  }
  throw new ValidationError(
    "PI_NEST_NODE_TREAT_TMP_AS_EPHEMERAL",
    "must be true or false",
  );
}

function memoryPrefix(value: string | undefined): string {
  const prefix = (value ?? "memory/v1").trim().replace(/\/+$/u, "");
  if (prefix.length === 0) {
    throw new ValidationError(
      "PI_NEST_NODE_MEMORY_PREFIX",
      "must not be empty",
    );
  }
  return prefix;
}

export function loadNodeConfig(
  env: NodeJS.ProcessEnv = process.env,
): PiNodeConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").replace(
    /\/+$/,
    "",
  );
  const stateDir = resolve(
    env["PI_NEST_NODE_STATE_DIR"] ?? join(homedir(), ".pi-nest", "node"),
  );
  const harnessDirRaw = env["PI_NEST_NODE_HARNESS_DIR"];
  return {
    hubUrl,
    wsUrl: env["PI_NEST_HUB_WS_URL"] ?? deriveWsUrl(hubUrl),
    token: required(env, "PI_NEST_HUB_TOKEN"),
    nodeId: required(env, "PI_NEST_NODE_ID"),
    epoch: positiveInteger(env, "PI_NEST_NODE_EPOCH", 1),
    hostOs: hostOs(),
    stateDir,
    scratchDir: resolve(
      env["PI_NEST_NODE_SCRATCH_DIR"] ?? join(stateDir, "workspaces"),
    ),
    agentDir: resolve(
      env["PI_NEST_NODE_AGENT_DIR"] ?? defaultAgentDir(),
    ),
    harnessDir:
      harnessDirRaw === undefined ? null : resolve(harnessDirRaw),
    harnessRevision:
      env["PI_NEST_NODE_HARNESS_REVISION"] ?? null,
    heartbeatIntervalMs: positiveInteger(
      env,
      "PI_NEST_NODE_HEARTBEAT_MS",
      5_000,
    ),
    blobThresholdBytes: positiveInteger(
      env,
      "PI_NEST_NODE_BLOB_THRESHOLD_BYTES",
      256 * 1024,
    ),
    outboxMaxAttempts: positiveInteger(
      env,
      "PI_NEST_NODE_OUTBOX_ATTEMPTS",
      6,
    ),
    outboxBaseDelayMs: positiveInteger(
      env,
      "PI_NEST_NODE_OUTBOX_DELAY_MS",
      250,
    ),
    memoryBlobPrefix: memoryPrefix(env["PI_NEST_NODE_MEMORY_PREFIX"]),
    treatTmpAsEphemeral: booleanFlag(
      env["PI_NEST_NODE_TREAT_TMP_AS_EPHEMERAL"],
      true,
    ),
    observerMode: observerMode(env["PI_NEST_NODE_OBSERVER_MODE"]),
    observerMaxSteers: positiveInteger(
      env,
      "PI_NEST_NODE_OBSERVER_MAX_STEERS",
      3,
    ),
    observerTimeoutMs: positiveInteger(
      env,
      "PI_NEST_NODE_OBSERVER_TIMEOUT_MS",
      30_000,
    ),
    observerHistoryLimit: positiveInteger(
      env,
      "PI_NEST_NODE_OBSERVER_HISTORY_LIMIT",
      20,
    ),
    observerMaxUnits: positiveInteger(
      env,
      "PI_NEST_NODE_OBSERVER_MAX_UNITS",
      10,
    ),
    observerMaxEvents: positiveInteger(
      env,
      "PI_NEST_NODE_OBSERVER_MAX_EVENTS",
      10,
    ),
    observerModel: optionalModel(env["PI_NEST_NODE_OBSERVER_MODEL"]),
    guardMode: guardMode(env["PI_NEST_NODE_GUARD_MODE"]),
    guardAllow: guardAllow(env["PI_NEST_NODE_GUARD_ALLOW"]),
  };
}

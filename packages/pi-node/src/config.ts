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
import {
  NODE_BLOB_THRESHOLD_BYTES,
  NODE_OUTBOX_ATTEMPTS,
  NODE_OUTBOX_DELAY_MS,
} from "./defaults.js";
import { MEMORY_STATE_PREFIX } from "@pi-nest/shared";

export interface PiNodeConfig extends SessionHostConfig {
  hubUrl: string;
  token: string;
  stateDir: string;
  harnessDir: string | null;
  harnessRevision: string | null;
  memoryBlobPrefix: string;
  observerMode: "shadow" | "active";
  /** Stage-1 gate model; the observer is composed only when this is set. */
  observerGateModel: string | null;
  /** Stage-2 grounding model; null uses the judged session's model. */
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

/**
 * Derives the Hub's WebSocket URL from its HTTP URL, keeping any sub-path. A
 * Hub behind a reverse proxy at `http://host/pinest` serves WS at
 * `/pinest/ws`, so the path the operator configured must survive.
 */
export function deriveWsUrl(hubUrl: string): string {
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
  const path = url.pathname.replace(/\/+$/u, "");
  url.pathname = path.endsWith("/ws") ? path : `${path}/ws`;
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

function optionalModel(name: string, value: string | undefined): string | null {
  if (value === undefined) {
    return null;
  }
  const trimmed = value.trim();
  if (trimmed.length === 0) {
    return null;
  }
  const slash = trimmed.indexOf("/");
  if (slash <= 0 || slash === trimmed.length - 1) {
    throw new ValidationError(name, 'must be "provider/model-id"');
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

export function loadNodeConfig(
  env: NodeJS.ProcessEnv = process.env,
): PiNodeConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").replace(
    /\/+$/u,
    "",
  );
  const stateDir = resolve(
    env["PI_NEST_NODE_STATE_DIR"] ?? join(homedir(), ".pi-nest", "node"),
  );
  const harnessDirRaw = env["PI_NEST_NODE_HARNESS_DIR"];
  return {
    hubUrl,
    token: required(env, "PI_NEST_HUB_TOKEN"),
    nodeId: required(env, "PI_NEST_NODE_ID"),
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
    blobThresholdBytes: NODE_BLOB_THRESHOLD_BYTES,
    outboxMaxAttempts: NODE_OUTBOX_ATTEMPTS,
    outboxBaseDelayMs: NODE_OUTBOX_DELAY_MS,
    memoryBlobPrefix: MEMORY_STATE_PREFIX,
    observerMode: observerMode(env["PI_NEST_NODE_OBSERVER_MODE"]),
    observerGateModel: optionalModel(
      "PI_NEST_NODE_OBSERVER_GATE_MODEL",
      env["PI_NEST_NODE_OBSERVER_GATE_MODEL"],
    ),
    observerModel: optionalModel(
      "PI_NEST_NODE_OBSERVER_MODEL",
      env["PI_NEST_NODE_OBSERVER_MODEL"],
    ),
    guardMode: guardMode(env["PI_NEST_NODE_GUARD_MODE"]),
    guardAllow: guardAllow(env["PI_NEST_NODE_GUARD_ALLOW"]),
  };
}

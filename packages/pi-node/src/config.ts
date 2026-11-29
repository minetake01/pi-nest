import { homedir } from "node:os";
import { join, resolve } from "node:path";
import { ValidationError, type HostOs } from "@pi-nest/shared";

export interface PiNodeConfig {
  hubUrl: string;
  wsUrl: string;
  token: string;
  nodeId: string;
  epoch: number;
  hostOs: HostOs;
  stateDir: string;
  agentDir: string;
  harnessDir: string | null;
  harnessRevision: string | null;
  heartbeatIntervalMs: number;
  blobThresholdBytes: number;
  outboxMaxAttempts: number;
  outboxBaseDelayMs: number;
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

export function loadNodeConfig(
  env: NodeJS.ProcessEnv = process.env,
): PiNodeConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").replace(
    /\/+$/,
    "",
  );
  const stateDir = resolve(
    env["PI_NEST_NODE_STATE_DIR"] ?? join(process.cwd(), ".pi-nest-node"),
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
  };
}

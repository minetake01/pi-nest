import { homedir } from "node:os";
import { join } from "node:path";
import type { ApprovalMode, HostOs, PolicyMode } from "@pi-nest/shared";
import { isGuardAction, type GuardAction } from "@pi-nest/guard";

export interface NodeConfig {
  hubUrl: string;
  hubToken: string;
  nodeId: string;
  hostOs: HostOs;
  stateDir: string;
  agentDir: string;
  approvalMode: ApprovalMode;
  guardAllow: GuardAction[];
  observerMode: PolicyMode;
  observerModel: string | null;
  /**
   * The Session Monitor's active model connection. Absent disables automatic
   * supplement delivery; the model type selects the OpenAI-compatible protocol.
   */
  sessionMonitor: SessionMonitorConfig | null;
}

export const SESSION_MONITOR_TYPES = ["llm", "decision"] as const;
export type SessionMonitorModelType = (typeof SESSION_MONITOR_TYPES)[number];

export interface SessionMonitorConfig {
  type: SessionMonitorModelType;
  baseUrl: string;
  model: string;
  apiKey: string;
  intervalMs: number;
}

export function defaultAgentDir(): string {
  return join(homedir(), ".pi-nest", "agent");
}

export function detectHostOs(): HostOs {
  if (process.platform === "win32") return "windows";
  if (process.platform === "darwin") return "macos";
  return "linux";
}

export function deriveWsUrl(hubUrl: string): string {
  const url = new URL(hubUrl);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  const basePath = url.pathname.replace(/\/+$/, "");
  url.pathname = `${basePath}/ws`;
  return url.toString();
}

export function loadNodeConfig(
  env: NodeJS.ProcessEnv = process.env,
): NodeConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").trim();
  const hubToken = (env["PI_NEST_HUB_TOKEN"] ?? "").trim();
  if (!hubToken) {
    throw new Error("PI_NEST_HUB_TOKEN is required");
  }
  const nodeId = (env["PI_NEST_NODE_ID"] ?? "").trim();
  if (!nodeId) {
    throw new Error("PI_NEST_NODE_ID is required");
  }

  const stateDir =
    env["PI_NEST_NODE_STATE_DIR"]?.trim() || join(homedir(), ".pi-nest", "node");
  const agentDir =
    env["PI_NEST_NODE_AGENT_DIR"]?.trim() ||
    join(homedir(), ".pi-nest", "agent");

  const rawApproval = (env["PI_NEST_NODE_APPROVAL_MODE"] ?? "auto_safe").trim();
  const approvalMode: ApprovalMode =
    rawApproval === "supervised" ||
    rawApproval === "auto_safe" ||
    rawApproval === "allow_all"
      ? rawApproval
      : "auto_safe";

  const guardAllow: GuardAction[] = (env["PI_NEST_NODE_GUARD_ALLOW"] ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter((s): s is GuardAction => s.length > 0 && isGuardAction(s));

  const rawObsMode = (env["PI_NEST_NODE_OBSERVER_MODE"] ?? "shadow").trim();
  const observerMode: PolicyMode =
    rawObsMode === "active" ? "active" : "shadow";
  const observerModel = env["PI_NEST_NODE_OBSERVER_MODEL"]?.trim() || null;
  const sessionMonitor = loadSessionMonitorConfig(env);

  return {
    hubUrl,
    hubToken,
    nodeId,
    hostOs: detectHostOs(),
    stateDir,
    agentDir,
    approvalMode,
    guardAllow,
    observerMode,
    observerModel,
    sessionMonitor,
  };
}

const SESSION_MONITOR_INTERVAL_FALLBACK_MS = 30_000;
const SESSION_MONITOR_MIN_INTERVAL_MS = 1_000;

function requireMonitorEnv(
  env: NodeJS.ProcessEnv,
  name: string,
): string {
  const value = env[name]?.trim();
  if (!value) {
    throw new Error(`${name} is required when PI_NEST_SESSION_MONITOR_TYPE is set`);
  }
  return value;
}

/**
 * Reads the one active model profile for the Session Monitor. A host that does
 * not enable the monitor supplies no type; a partial enabled profile is a
 * configuration error rather than a silently disabled feature.
 */
export function loadSessionMonitorConfig(
  env: NodeJS.ProcessEnv,
): SessionMonitorConfig | null {
  const rawType = env["PI_NEST_SESSION_MONITOR_TYPE"]?.trim();
  if (rawType === undefined || rawType.length === 0) {
    return null;
  }
  if (rawType !== "llm" && rawType !== "decision") {
    throw new Error(
      `PI_NEST_SESSION_MONITOR_TYPE must be "llm" or "decision", got ${rawType}`,
    );
  }
  const rawBaseUrl = requireMonitorEnv(
    env,
    "PI_NEST_SESSION_MONITOR_BASE_URL",
  );
  let parsed: URL;
  try {
    parsed = new URL(rawBaseUrl);
  } catch {
    throw new Error("PI_NEST_SESSION_MONITOR_BASE_URL must be an absolute URL");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("PI_NEST_SESSION_MONITOR_BASE_URL must use http or https");
  }
  const model = requireMonitorEnv(env, "PI_NEST_SESSION_MONITOR_MODEL");
  const apiKey = requireMonitorEnv(env, "PI_NEST_SESSION_MONITOR_API_KEY");

  const rawInterval = env["PI_NEST_SESSION_MONITOR_INTERVAL_MS"]?.trim();
  const parsedInterval =
    rawInterval === undefined || rawInterval.length === 0
      ? SESSION_MONITOR_INTERVAL_FALLBACK_MS
      : Number(rawInterval);
  if (
    !Number.isSafeInteger(parsedInterval) ||
    parsedInterval < SESSION_MONITOR_MIN_INTERVAL_MS
  ) {
    throw new Error(
      `PI_NEST_SESSION_MONITOR_INTERVAL_MS must be an integer >= ${SESSION_MONITOR_MIN_INTERVAL_MS}`,
    );
  }

  return {
    type: rawType,
    baseUrl: rawBaseUrl.replace(/\/+$/u, ""),
    model,
    apiKey,
    intervalMs: parsedInterval,
  };
}

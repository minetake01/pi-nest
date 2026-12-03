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
  dshPatchPath?: string;
  customAcpCommand?: string;
  customAcpArgs?: string[];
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

  const dshPatchPath = env["PI_NEST_NODE_DSH_PATCH"]?.trim() || undefined;
  const customAcpCommand = env["PI_NEST_NODE_CUSTOM_ACP_CMD"]?.trim() || undefined;
  const customAcpArgs = env["PI_NEST_NODE_CUSTOM_ACP_ARGS"]
    ? env["PI_NEST_NODE_CUSTOM_ACP_ARGS"].split(" ").filter(Boolean)
    : undefined;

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
    ...(dshPatchPath === undefined ? {} : { dshPatchPath }),
    ...(customAcpCommand === undefined ? {} : { customAcpCommand }),
    ...(customAcpArgs === undefined ? {} : { customAcpArgs }),
  };
}

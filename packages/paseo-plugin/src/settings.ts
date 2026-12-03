import { readFileSync } from "node:fs";
import { homedir, hostname } from "node:os";
import { join } from "node:path";
import { defineSettings } from "@getpaseo/plugin";
import { z } from "zod";
import { isGuardAction, type GuardAction } from "@pi-nest/guard";
import type { ApprovalMode, HostOs } from "@pi-nest/shared";

export const PinestSettingsSchema = z.object({
  hubUrl: z.string().default(""),
  hubToken: z.string().default(""),
  nodeId: z.string().default(""),
  injectMcp: z.boolean().default(true),
  injectGlobalMemory: z.boolean().default(true),
  approvalMode: z
    .enum(["off", "auto_safe", "supervised", "allow_all"])
    .default("auto_safe"),
  guardAllow: z.string().default(""),
  observerMode: z.enum(["off", "shadow", "active"]).default("active"),
});

export type PinestSettingsValues = z.output<typeof PinestSettingsSchema>;

export const pinestSettings = defineSettings({
  id: "pi-nest",
  scope: "host",
  version: 1,
  schema: PinestSettingsSchema,
});

export interface EffectivePinestConfig {
  hubUrl: string;
  hubToken: string;
  nodeId: string;
  hostOs: HostOs;
  injectMcp: boolean;
  injectGlobalMemory: boolean;
  approvalMode: "off" | ApprovalMode;
  guardAllow: GuardAction[];
  observerMode: "off" | "shadow" | "active";
}

function detectHostOs(): HostOs {
  if (process.platform === "win32") return "windows";
  if (process.platform === "darwin") return "macos";
  return "linux";
}

function readRuntimeEnvJson(): Record<string, unknown> {
  try {
    const path = join(homedir(), ".pi-nest", "runtime-env.json");
    const parsed = JSON.parse(readFileSync(path, "utf8")) as unknown;
    return typeof parsed === "object" && parsed !== null
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {};
  }
}

function parseGuardAllow(raw: string): GuardAction[] {
  return raw
    .split(",")
    .map((s) => s.trim())
    .filter((s): s is GuardAction => isGuardAction(s));
}

export function resolveEffectiveConfig(
  values: Partial<PinestSettingsValues> | null,
): EffectivePinestConfig | null {
  const runtimeEnv = readRuntimeEnvJson();
  const tokens =
    typeof runtimeEnv["tokens"] === "object" && runtimeEnv["tokens"] !== null
      ? (runtimeEnv["tokens"] as Record<string, unknown>)
      : {};

  const hubUrl =
    (values?.hubUrl?.trim() ||
      process.env["PI_NEST_HUB_URL"]?.trim() ||
      (typeof runtimeEnv["hubUrl"] === "string"
        ? runtimeEnv["hubUrl"].trim()
        : "") ||
      (typeof runtimeEnv["port"] === "number"
        ? `http://127.0.0.1:${runtimeEnv["port"]}`
        : ""))
      .replace(/\/+$/, "");

  const hubToken =
    values?.hubToken?.trim() ||
    process.env["PI_NEST_HUB_TOKEN"]?.trim() ||
    process.env["PI_NEST_NODE_TOKEN"]?.trim() ||
    (typeof tokens["node"] === "string" ? tokens["node"].trim() : "");

  if (!hubUrl || !hubToken) {
    return null;
  }

  const nodeId =
    values?.nodeId?.trim() ||
    process.env["PI_NEST_NODE_ID"]?.trim() ||
    (typeof runtimeEnv["nodeId"] === "string"
      ? runtimeEnv["nodeId"].trim()
      : "") ||
    `paseo-${hostname().toLowerCase()}`;

  return {
    hubUrl,
    hubToken,
    nodeId,
    hostOs: detectHostOs(),
    injectMcp: values?.injectMcp ?? true,
    injectGlobalMemory: values?.injectGlobalMemory ?? true,
    approvalMode: values?.approvalMode ?? "auto_safe",
    guardAllow: parseGuardAllow(values?.guardAllow ?? ""),
    observerMode: values?.observerMode ?? "active",
  };
}

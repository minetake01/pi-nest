import { homedir } from "node:os";
import { join } from "node:path";
import type { HarnessId } from "@pi-nest/shared";

export interface MetaRunnerConfig {
  hubUrl: string;
  metaToken: string;
  harness: HarnessId;
  model?: string;
  cursorName: string;
  intervalMs: number;
  onlyWhenIdle: boolean;
  agentDir: string;
  workDir: string;
  dshPatchPath?: string;
}

export function loadMetaRunnerConfig(
  env: NodeJS.ProcessEnv = process.env,
): MetaRunnerConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").trim();
  const metaToken = (env["PI_NEST_META_TOKEN"] ?? "").trim();
  if (!metaToken) {
    throw new Error("PI_NEST_META_TOKEN is required");
  }
  const rawHarness = (env["PI_NEST_META_HARNESS"] ?? "pi").trim();
  const harness: HarnessId =
    rawHarness === "dsh" ||
    rawHarness === "agy" ||
    rawHarness === "claude" ||
    rawHarness === "custom"
      ? rawHarness
      : "pi";

  const model = env["PI_NEST_META_MODEL"]?.trim() || undefined;
  const cursorName = (env["PI_NEST_META_CURSOR"] ?? "meta/global").trim();
  const intervalMs = Number(env["PI_NEST_META_INTERVAL_MS"] ?? "300000");
  const onlyWhenIdle = (env["PI_NEST_META_ONLY_WHEN_IDLE"] ?? "true") !== "false";
  const agentDir =
    env["PI_NEST_META_AGENT_DIR"]?.trim() ||
    join(homedir(), ".pi-nest", "meta", "agent");
  const workDir =
    env["PI_NEST_META_WORKDIR"]?.trim() ||
    join(homedir(), ".pi-nest", "meta", "workspace");
  const dshPatchPath = env["PI_NEST_META_DSH_PATCH"]?.trim() || undefined;

  return {
    hubUrl,
    metaToken,
    harness,
    ...(model === undefined ? {} : { model }),
    cursorName,
    intervalMs: Number.isFinite(intervalMs) && intervalMs >= 1000 ? intervalMs : 300_000,
    onlyWhenIdle,
    agentDir,
    workDir,
    ...(dshPatchPath === undefined ? {} : { dshPatchPath }),
  };
}

import { homedir } from "node:os";
import { join } from "node:path";

export interface MetaRunnerConfig {
  hubUrl: string;
  metaToken: string;
  model?: string;
  cursorName: string;
  intervalMs: number;
  onlyWhenIdle: boolean;
  agentDir: string;
  workDir: string;
}

export function loadMetaRunnerConfig(
  env: NodeJS.ProcessEnv = process.env,
): MetaRunnerConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").trim();
  const metaToken = (env["PI_NEST_META_TOKEN"] ?? "").trim();
  if (!metaToken) {
    throw new Error("PI_NEST_META_TOKEN is required");
  }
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

  return {
    hubUrl,
    metaToken,
    ...(model === undefined ? {} : { model }),
    cursorName,
    intervalMs: Number.isFinite(intervalMs) && intervalMs >= 1000 ? intervalMs : 300_000,
    onlyWhenIdle,
    agentDir,
    workDir,
  };
}

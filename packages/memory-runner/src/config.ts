import { homedir } from "node:os";
import { join } from "node:path";

export interface MemoryRunnerConfig {
  hubUrl: string;
  memoryToken: string;
  model?: string;
  cursorName: string;
  intervalMs: number;
  onlyWhenIdle: boolean;
  agentDir: string;
  workDir: string;
}

export function loadMemoryRunnerConfig(
  env: NodeJS.ProcessEnv = process.env,
): MemoryRunnerConfig {
  const hubUrl = (env["PI_NEST_HUB_URL"] ?? "http://127.0.0.1:8080").trim();
  const memoryToken = (env["PI_NEST_MEMORY_TOKEN"] ?? "").trim();
  if (!memoryToken) {
    throw new Error("PI_NEST_MEMORY_TOKEN is required");
  }
  const model = env["PI_NEST_MEMORY_MODEL"]?.trim() || undefined;
  const cursorName = (env["PI_NEST_MEMORY_CURSOR"] ?? "memory/global").trim();
  const intervalMs = Number(env["PI_NEST_MEMORY_INTERVAL_MS"] ?? "300000");
  const onlyWhenIdle = (env["PI_NEST_MEMORY_ONLY_WHEN_IDLE"] ?? "true") !== "false";
  const agentDir =
    env["PI_NEST_MEMORY_AGENT_DIR"]?.trim() ||
    join(homedir(), ".pi-nest", "memory-runner", "agent");
  const workDir =
    env["PI_NEST_MEMORY_WORKDIR"]?.trim() ||
    join(homedir(), ".pi-nest", "memory-runner", "workspace");

  return {
    hubUrl,
    memoryToken,
    ...(model === undefined ? {} : { model }),
    cursorName,
    intervalMs: Number.isFinite(intervalMs) && intervalMs >= 1000 ? intervalMs : 300_000,
    onlyWhenIdle,
    agentDir,
    workDir,
  };
}

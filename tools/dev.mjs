#!/usr/bin/env node
// A throwaway local PiNest stack for manual testing: Hub + Node + GUI on
// 127.0.0.1, with its own data under data/dev. The machine's usual Hub
// (~/.pi-nest/runtime-env.json) and GUI settings (~/AppData/.../PiNest) are
// not read or written for the connection, so development never lands in the
// real session history.

import { spawn, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const repo = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const argv = process.argv.slice(2);

if (argv.includes("-h") || argv.includes("--help")) {
  console.log(`使い方: pnpm dev [--port 8090] [--no-gui] [--no-build]

  Hub と Node（と GUI）を、通常の Hub や設定とは別のデータで
  127.0.0.1 に起動します。Hub のデータは data/dev/ に置き、
  トークンは起動ごとに生成して data/dev/env.json に書きます。

  --port <n>   Hub のポート（既定 8090。環境変数 PI_NEST_DEV_PORT でも指定可）
  --no-gui     Hub と Node だけを起動し、接続情報を表示して待つ
  --no-build   pnpm build / cargo build を省略する

  GUI は単一インスタンスです。別の PiNest GUI が開いているときは
  そちらが前面に出るだけなので、閉じてから起動してください。`);
  process.exit(0);
}

function option(name, fallback) {
  const index = argv.indexOf(name);
  if (index === -1) return fallback;
  const value = argv[index + 1];
  if (value === undefined || value.startsWith("--")) {
    console.error(`${name} には値を指定してください`);
    process.exit(2);
  }
  return value;
}

const port = Number(option("--port", process.env.PI_NEST_DEV_PORT ?? "8090"));
if (!Number.isSafeInteger(port) || port < 1 || port > 65535) {
  console.error(`ポートは 1..65535 の整数で指定してください: ${port}`);
  process.exit(2);
}
const withGui = !argv.includes("--no-gui");
const noBuild = argv.includes("--no-build");

const dataDir = join(repo, "data", "dev");
const hubDir = join(dataDir, "hub");
const hubMain = join(repo, "packages", "hub", "dist", "main.js");
const nodeBinName = process.platform === "win32" ? "pi-nest-node.exe" : "pi-nest-node";
const nodeBin = join(repo, "packages", "node", "bin", nodeBinName);
const guiBin =
  process.env.PI_NEST_GUI_BIN ??
  join(
    repo,
    "apps",
    "desktop",
    "src-tauri",
    "target",
    "debug",
    process.platform === "win32" ? "pinest-desktop.exe" : "pinest-desktop",
  );
const viteBin = join(repo, "apps", "desktop", "node_modules", "vite", "bin", "vite.js");

mkdirSync(hubDir, { recursive: true });

// Only fixed commands go through the shell (pnpm is a .cmd on Windows); the
// arguments are literals, never user input.
function run(command) {
  const result = spawnSync(command, {
    cwd: repo,
    stdio: "inherit",
    shell: true,
  });
  if (result.error) {
    console.error(`起動できません: ${command}: ${result.error.message}`);
    process.exit(1);
  }
  if (result.status !== 0) {
    console.error(`${command} が失敗しました (exit ${result.status})`);
    process.exit(result.status ?? 1);
  }
}

function requireFile(label, path) {
  if (existsSync(path)) return;
  console.error(
    `${label} のビルド成果物がありません: ${path}\n` +
      "pnpm build と pnpm build:gui を先に実行するか、--no-build を外してください。",
  );
  process.exit(1);
}

const children = [];
let stopping = false;

function stop(exitCode = 0) {
  if (stopping) return;
  stopping = true;
  for (const child of [...children].reverse()) {
    if (child.exitCode === null && !child.killed) child.kill();
  }
  process.exitCode = exitCode;
  // A stuck child must not keep the terminal's prompt away.
  setTimeout(() => process.exit(exitCode), 1500).unref();
}

process.on("SIGINT", () => stop(0));
process.on("SIGTERM", () => stop(0));

/// The shell's PiNest variables must not steer the throwaway stack: a
/// PI_NEST_HUB_BEARER_TOKENS or PI_NEST_HUB_URL left in the terminal would
/// otherwise point the dev Hub or GUI at real data.
function without(prefix) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (key.startsWith(prefix)) delete env[key];
  }
  return env;
}

function start(label, command, args, env) {
  const child = spawn(command, args, {
    cwd: repo,
    env,
    stdio: ["ignore", "inherit", "inherit"],
  });
  children.push(child);
  child.on("error", (error) => {
    console.error(`${label} を起動できません: ${error.message}`);
    stop(1);
  });
  return child;
}

async function waitForHub(timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline && !stopping) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/healthz`, {
        signal: AbortSignal.timeout(1000),
      });
      if (response.ok) return true;
    } catch {
      // Not up yet.
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  return false;
}

async function waitForVite(timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline && !stopping) {
    try {
      const response = await fetch("http://localhost:1420/", {
        signal: AbortSignal.timeout(1000),
      });
      if (response.ok) return true;
    } catch {
      // Not up yet.
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  return false;
}

const token = () => randomBytes(24).toString("hex");

async function main() {
  if (!noBuild) {
    run("pnpm build");
    run("pnpm build:node");
    if (withGui) {
      run("cargo build --manifest-path apps/desktop/src-tauri/Cargo.toml");
    }
  }
  requireFile("Hub", hubMain);
  requireFile("Node", nodeBin);
  if (withGui) requireFile("GUI", guiBin);

  const uiToken = token();
  const nodeToken = token();
  const memoryToken = token();
  const nodeId = "dev-node";
  const hubUrl = `http://127.0.0.1:${port}`;
  const envFile = join(dataDir, "env.json");
  writeFileSync(
    envFile,
    JSON.stringify(
      {
        hubUrl,
        port,
        nodeId,
        tokens: { ui: uiToken, node: nodeToken, memory: memoryToken },
      },
      null,
      2,
    ) + "\n",
  );

  console.log(`\n[dev] Hub      : ${hubUrl}`);
  console.log(`[dev] Node     : ${nodeId} (状態: ${join(dataDir, "node")})`);
  console.log(`[dev] Hub データ: ${hubDir}`);
  console.log(`[dev] 接続情報  : ${envFile}\n`);

  const hub = start("Hub", process.execPath, [hubMain], {
    ...without("PI_NEST_HUB_"),
    PI_NEST_HUB_HOST: "127.0.0.1",
    PI_NEST_HUB_PORT: String(port),
    PI_NEST_HUB_DATA_DIR: hubDir,
    PI_NEST_HUB_DB_PATH: join(hubDir, "hub.sqlite"),
    PI_NEST_HUB_BEARER_TOKENS: JSON.stringify([
      { token: uiToken, subject: "dev-ui", scopes: ["hub:ui"] },
      { token: nodeToken, subject: nodeId, scopes: ["hub:node"], node_id: nodeId },
      { token: memoryToken, subject: "dev-memory", scopes: ["hub:memory", "hub:read"] },
    ]),
  });
  hub.on("exit", (code, signal) => {
    if (!stopping) {
      console.error(`\n[dev] Hub が終了しました (code=${code}, signal=${signal})`);
      stop(1);
    }
  });

  if (!(await waitForHub(15_000))) {
    if (!stopping) {
      console.error(`\n[dev] Hub が ${hubUrl} で応答しません`);
      stop(1);
    }
    return;
  }

  const node = start("Node", nodeBin, [], {
    ...process.env,
    PI_NEST_HUB_URL: hubUrl,
    PI_NEST_HUB_TOKEN: nodeToken,
    PI_NEST_NODE_ID: nodeId,
    PI_NEST_NODE_STATE_DIR: join(dataDir, "node"),
  });
  node.on("exit", (code, signal) => {
    if (!stopping) {
      console.error(`\n[dev] Node が終了しました (code=${code}, signal=${signal})`);
      stop(1);
    }
  });

  if (!withGui) {
    console.log(
      `[dev] Hub と Node を起動しました。Ctrl+C で両方止めます。\n` +
        `[dev] GUI を後から繋ぐ例:\n` +
        `      pnpm gui -- --hub-url ${hubUrl} --token <env.json の tokens.ui> --node-id ${nodeId} --no-local-node\n`,
    );
    return;
  }

  // The GUI remembers its connection and local node in the webview's storage.
  // Keep that in the dev tree so a dev run cannot rewrite the usual ones.
  const guiEnv = without("PI_NEST_HUB_URL");
  delete guiEnv.PI_NEST_UI_TOKEN;
  delete guiEnv.PI_NEST_NODE_TOKEN;
  guiEnv.WEBVIEW2_USER_DATA_FOLDER = join(dataDir, "webview");
  start("Vite", process.execPath, [viteBin, "apps/desktop"], { ...process.env });
  if (!(await waitForVite(30_000))) {
    console.error("[dev] Vite が http://localhost:1420 で応答しません");
    stop(1);
    return;
  }
  const gui = start(
    "GUI",
    guiBin,
    ["--hub-url", hubUrl, "--token", uiToken, "--node-id", nodeId],
    guiEnv,
  );
  const launchedAt = Date.now();
  gui.on("exit", (code, signal) => {
    if (!stopping) {
      if (Date.now() - launchedAt < 3000) {
        console.error(
          "\n[dev] GUI がすぐに終了しました。別の PiNest GUI が起動していないか確認してください" +
            "（単一インスタンスのため、2 つ目は前面に出るだけで終了します）。",
        );
      } else {
        console.log(`\n[dev] GUI が終了しました (code=${code}, signal=${signal})`);
      }
      stop(code ?? 0);
    }
  });
  console.log(
    `[dev] GUI を起動しました。GUI を閉じる（トレイから完全終了）か Ctrl+C で Hub と Node も止まります。\n`,
  );
}

await main();

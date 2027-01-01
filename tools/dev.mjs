#!/usr/bin/env node
// A throwaway local Pod Harness stack for manual testing: Hub + Node + GUI on
// 127.0.0.1, with its own data under data/dev, so development never lands in
// the real session history.

import { spawn, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "./build.mjs";

const repo = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const argv = process.argv.slice(2);

if (argv.includes("-h") || argv.includes("--help")) {
  console.log(`使い方: pnpm dev [--port 8090] [--no-gui] [--no-build]

  Hub と GUI（と、GUI が起動する Node）を、通常の Hub や設定とは
  別のデータで 127.0.0.1 に起動します。データと機器の鍵は data/dev/
  に置きます。最初の起動では、入力済みの登録コードでセットアップします。

  --port <n>   Hub のポート。外部ツール用には次の番号を使う（既定 8090。環境変数 POD_HARNESS_DEV_PORT でも指定可）
  --no-gui     Hub だけを起動し、接続情報を表示して待つ
  --no-build   Hub・Node・GUI のビルドを省略する`);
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

const port = Number(option("--port", process.env.POD_HARNESS_DEV_PORT ?? "8090"));
if (!Number.isSafeInteger(port) || port < 1 || port > 65534) {
  console.error(`ポートは 1..65534 の整数で指定してください: ${port}`);
  process.exit(2);
}
const withGui = !argv.includes("--no-gui");
const noBuild = argv.includes("--no-build");

const dataDir = join(repo, "data", "dev");
const hubDir = join(dataDir, "hub");
const suffix = process.platform === "win32" ? ".exe" : "";
const hubBin = join(repo, "backend", "bin", `pod-harness-hub${suffix}`);
const nodeBin = join(repo, "backend", "bin", `pod-harness-node${suffix}`);
const guiBin = join(repo, "apps", "desktop", "src-tauri", "target", "debug", `pod-harness-desktop${suffix}`);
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
      "--no-build を外して起動してください。",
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

/// The shell's Pod Harness variables must not steer the throwaway stack: a
/// POD_HARNESS_HUB_DATA_DIR or POD_HARNESS_GUI_STATE_DIR left in the terminal would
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
      const response = await fetch(`http://127.0.0.1:${port + 1}/healthz`, {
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

/** The Hub prints a code of its own unless it is given one. */
function setupCode() {
  const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
  const text = [...randomBytes(16)].map((value) => alphabet[value % 32]).join("");
  return text.match(/.{4}/g).join("-");
}

async function main() {
  if (!noBuild) {
    build("pod-harness-hub");
    build("pod-harness-node");
    if (withGui) {
      run("cargo build --manifest-path apps/desktop/src-tauri/Cargo.toml");
    }
  }
  requireFile("Hub", hubBin);
  if (withGui) {
    requireFile("Node", nodeBin);
    requireFile("GUI", guiBin);
  }

  const code = setupCode();
  const hubUrl = `https://127.0.0.1:${port}`;

  console.log(`\n[dev] Hub       : ${hubUrl}`);
  console.log(`[dev] 外部ツール: http://127.0.0.1:${port + 1}`);
  console.log(`[dev] データ    : ${dataDir}\n`);

  const hub = start("Hub", hubBin, [], {
    ...without("POD_HARNESS_"),
    POD_HARNESS_HUB_HOST: "127.0.0.1",
    POD_HARNESS_HUB_PORT: String(port),
    POD_HARNESS_HUB_TOOLS_PORT: String(port + 1),
    POD_HARNESS_HUB_DATA_DIR: hubDir,
    POD_HARNESS_HUB_SETUP_CODE: code,
  });
  hub.on("exit", (exitCode, signal) => {
    if (!stopping) {
      console.error(`\n[dev] Hub が終了しました (code=${exitCode}, signal=${signal})`);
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

  if (!withGui) {
    console.log(`[dev] Hub を起動しました。Ctrl+C で止めます。\n`);
    return;
  }

  // The GUI starts the node itself. Everything it remembers stays in the dev
  // tree, so a dev run cannot rewrite the usual registration.
  const guiEnv = {
    ...without("POD_HARNESS_"),
    POD_HARNESS_NODE_ID: "dev-node",
    POD_HARNESS_NODE_STATE_DIR: join(dataDir, "node"),
    POD_HARNESS_NODE_BIN: nodeBin,
    POD_HARNESS_GUI_STATE_DIR: join(dataDir, "gui"),
    WEBVIEW2_USER_DATA_FOLDER: join(dataDir, "webview"),
  };
  start("Vite", process.execPath, [viteBin, "apps/desktop"], { ...process.env });
  if (!(await waitForVite(30_000))) {
    console.error("[dev] Vite が http://localhost:1420 で応答しません");
    stop(1);
    return;
  }
  const gui = start("GUI", guiBin, ["--hub-url", hubUrl, "--setup-code", code], guiEnv);
  gui.on("exit", (exitCode, signal) => {
    if (!stopping) {
      console.log(`\n[dev] GUI が終了しました (code=${exitCode}, signal=${signal})`);
      stop(exitCode ?? 0);
    }
  });
  console.log(
    `[dev] GUI を起動しました。タスクトレイの「終了」か Ctrl+C で Hub と Node も止まります。\n`,
  );
}

await main();

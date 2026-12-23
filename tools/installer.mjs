#!/usr/bin/env node
// Builds the Windows installer: the desktop app with the node beside it.
import { copyFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { build, repo, run, version } from "./build.mjs";

if (process.platform !== "win32") {
  console.error("インストーラーは Windows で作成してください");
  process.exit(1);
}
// Tauri bundles a program under its target triple and installs it without one.
const binaries = join(repo, "apps", "desktop", "src-tauri", "binaries");
mkdirSync(binaries, { recursive: true });
copyFileSync(build("pi-nest-node", { os: "windows", arch: "amd64" }), join(binaries, "pi-nest-node-x86_64-pc-windows-msvc.exe"));
const config = JSON.stringify({ version, bundle: { active: true, targets: ["nsis"], externalBin: ["binaries/pi-nest-node"] } });
run(process.execPath, [
  join("node_modules", "@tauri-apps", "cli", "tauri.js"), "build", "--config", config,
], { cwd: join(repo, "apps", "desktop") });

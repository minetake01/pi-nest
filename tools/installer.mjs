#!/usr/bin/env node
// Builds the Windows installer: the desktop app with the node beside it.
import { copyFileSync, mkdirSync, renameSync } from "node:fs";
import { join } from "node:path";
import { build, repo, run, version } from "./build.mjs";

if (process.platform !== "win32") {
  console.error("インストーラーは Windows で作成してください");
  process.exit(1);
}
// Tauri bundles a program under its target triple and installs it without one.
const binaries = join(repo, "apps", "desktop", "src-tauri", "binaries");
mkdirSync(binaries, { recursive: true });
copyFileSync(build("pod-harness-node", { os: "windows", arch: "amd64" }), join(binaries, "pod-harness-node-x86_64-pc-windows-msvc.exe"));
const config = JSON.stringify({ version, bundle: { active: true, targets: ["nsis"], externalBin: ["binaries/pod-harness-node"] } });
run(process.execPath, [
  join("node_modules", "@tauri-apps", "cli", "tauri.js"), "build", "--config", config,
], { cwd: join(repo, "apps", "desktop") });
// GitHub renames a release file with a space, which would then not match its checksum.
const bundle = join(repo, "apps", "desktop", "src-tauri", "target", "release", "bundle", "nsis");
renameSync(join(bundle, `Pod Harness_${version}_x64-setup.exe`), join(bundle, `Pod-Harness_${version}_x64-setup.exe`));

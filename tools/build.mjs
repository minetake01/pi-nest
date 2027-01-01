#!/usr/bin/env node
// Builds the Hub and the node into backend/bin, and the GUI with its node as a
// release build. "build.mjs <program> [<os>/<arch>]" builds one program only.
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

export const repo = fileURLToPath(new URL("..", import.meta.url));
export const version = JSON.parse(readFileSync(join(repo, "package.json"), "utf8")).version;

export function run(command, args, options = {}) {
  const result = spawnSync(command, args, { cwd: repo, stdio: "inherit", ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
}

/** Returns the path of the built program. */
export function build(program, { os = process.platform === "win32" ? "windows" : process.platform, arch, out = join(repo, "backend", "bin") } = {}) {
  const path = join(out, os === "windows" ? `${program}.exe` : program);
  run("go", [
    "build", "-C", join(repo, "backend"), "-trimpath",
    "-ldflags", `-s -w -X github.com/minetake01/pod-harness/backend/internal/version.Version=${version}`,
    "-o", path, `./cmd/${program}`,
  ], { env: { ...process.env, CGO_ENABLED: "0", GOOS: os, ...(arch ? { GOARCH: arch } : {}) } });
  return path;
}

/** Builds the desktop app in release mode, without an installer, with the node for this machine beside it. */
export function buildGui() {
  run(process.execPath, [
    join("node_modules", "@tauri-apps", "cli", "tauri.js"), "build", "--no-bundle",
  ], { cwd: join(repo, "apps", "desktop") });
  build("pod-harness-node", { out: join(repo, "apps", "desktop", "src-tauri", "target", "release") });
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [program, target] = process.argv.slice(2);
  if (program) {
    // One program, for "<os>/<arch>" or this machine.
    const [os, arch] = target?.split("/") ?? [];
    console.log(build(program, { os, arch }));
  } else {
    for (const each of ["pod-harness-hub", "pod-harness-node"]) build(each);
    buildGui();
  }
}

#!/usr/bin/env node
// Packs the Hub and the node on their own, for every platform they are
// released for, into dist/.
import { copyFileSync, mkdirSync, rmSync } from "node:fs";
import { join } from "node:path";
import { build, repo, run, version } from "./build.mjs";

const TARGETS = {
  "pod-harness-hub": [["windows", "amd64"], ["linux", "amd64"], ["linux", "arm64"]],
  "pod-harness-node": [["windows", "amd64"], ["linux", "amd64"]],
};
const ARCH = { amd64: "x64", arm64: "arm64" };

// Windows' own tar, which also writes zip; a GNU tar may come first in PATH.
const tar = join(process.env.SystemRoot ?? "", "System32", "tar.exe");

const dist = join(repo, "dist");
rmSync(dist, { recursive: true, force: true });
for (const [program, targets] of Object.entries(TARGETS)) {
  for (const [os, arch] of targets) {
    const name = `${program}-v${version}-${os}-${ARCH[arch]}`;
    const folder = join(dist, name);
    mkdirSync(folder, { recursive: true });
    build(program, { os, arch, out: folder });
    copyFileSync(join(repo, "LICENSE"), join(folder, "LICENSE"));
    if (process.platform !== "win32") {
      if (os === "windows") run("zip", ["-qr", `${name}.zip`, name], { cwd: dist });
      else run("tar", ["-czf", `${name}.tar.gz`, name], { cwd: dist });
    } else if (os === "windows") {
      run(tar, ["-a", "-cf", `${name}.zip`, name], { cwd: dist });
    } else {
      // Windows files have no executable bit, so the archive is told about it.
      const files = [[program, "0755"], ["LICENSE", "0644"]];
      const list = files.map(([file, mode]) => `${name}/${file} type=file mode=${mode} contents=${name}/${file}`);
      run(tar, ["-czf", `${name}.tar.gz`, "@-"], { cwd: dist, stdio: ["pipe", "inherit", "inherit"], input: ["#mtree", ...list, ""].join("\n") });
    }
    rmSync(folder, { recursive: true });
  }
}

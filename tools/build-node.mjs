import { spawnSync } from "node:child_process";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// Windows needs the .exe suffix for the GUI to spawn the programs by name, and
// `go build -o bin/pi-nest-node` does not add it. Build with the platform name
// the GUI and the dev script both look for.
const repo = fileURLToPath(new URL("..", import.meta.url));
const suffix = process.platform === "win32" ? ".exe" : "";
for (const program of ["pi-nest-node", "pi-nest-memory"]) {
  const result = spawnSync(
    "go",
    ["build", "-C", join(repo, "packages", "node"), "-o", `bin/${program}${suffix}`, `./cmd/${program}`],
    { stdio: "inherit" },
  );
  if (result.error) {
    console.error(result.error.message);
    process.exit(1);
  }
  if (result.status !== 0) process.exit(result.status ?? 1);
}

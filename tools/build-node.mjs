import { spawnSync } from "node:child_process";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// Windows needs the .exe suffix for the GUI to spawn the node by name, and
// `go build -o bin/pi-nest-node` does not add it. Build with the platform name
// the supervisor and the dev script both look for.
const repo = fileURLToPath(new URL("..", import.meta.url));
const name = process.platform === "win32" ? "pi-nest-node.exe" : "pi-nest-node";
const result = spawnSync(
  "go",
  ["build", "-C", join(repo, "packages", "node-go"), "-o", `bin/${name}`, "./cmd/pi-nest-node"],
  { stdio: "inherit" },
);
if (result.error) {
  console.error(result.error.message);
  process.exit(1);
}
process.exit(result.status ?? 1);

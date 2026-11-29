import { InvalidGitRemoteUrlError } from "./errors.js";

const GIT_SCHEMES = new Set([
  "http",
  "https",
  "ssh",
  "git",
  "git+ssh",
  "ssh+git",
]);

const DEFAULT_PORTS: Readonly<Record<string, string>> = {
  http: "80",
  https: "443",
  ssh: "22",
  git: "9418",
  "git+ssh": "22",
  "ssh+git": "22",
};

const SCP_LIKE_PATTERN = /^(?:[^@/\s]+@)?([^:/\s]+):(.+)$/;
const WINDOWS_DRIVE_PATTERN = /^[A-Za-z]:[\\/]/;

/**
 * Reduces every supported Git remote spelling to a single canonical identity:
 * `https://<host>[:port]/<lower-cased path without .git>`.
 *
 * The same repository must resolve to the same string whether it was cloned
 * over SSH, HTTPS, or Git protocol, and whether or not it carried credentials
 * or a trailing slash. This is what makes a Project alias portable between
 * Windows and macOS nodes.
 */
export function normalizeGitRemoteUrl(input: string): string {
  const raw = input.trim();
  if (raw.length === 0) {
    throw new InvalidGitRemoteUrlError(input, "URL is empty");
  }
  if (WINDOWS_DRIVE_PATTERN.test(raw)) {
    throw new InvalidGitRemoteUrlError(input, "local paths are not remote URLs");
  }
  if (
    raw.startsWith("/") ||
    raw.startsWith("./") ||
    raw.startsWith("../") ||
    raw.startsWith("~")
  ) {
    throw new InvalidGitRemoteUrlError(input, "local paths are not remote URLs");
  }

  let host: string;
  let pathPart: string;
  let port = "";
  let defaultPort = "22";

  if (raw.includes("://")) {
    let url: URL;
    try {
      url = new URL(raw);
    } catch {
      throw new InvalidGitRemoteUrlError(input, "malformed URL");
    }

    const scheme = url.protocol.slice(0, -1).toLowerCase();
    if (!GIT_SCHEMES.has(scheme)) {
      throw new InvalidGitRemoteUrlError(
        input,
        `unsupported scheme ${JSON.stringify(scheme)}`,
      );
    }
    if (url.hostname.length === 0) {
      throw new InvalidGitRemoteUrlError(input, "host is missing");
    }

    host = url.hostname;
    pathPart = url.pathname;
    port = url.port;
    defaultPort = DEFAULT_PORTS[scheme] ?? "";
  } else {
    const match = SCP_LIKE_PATTERN.exec(raw);
    if (!match) {
      throw new InvalidGitRemoteUrlError(
        input,
        "expected a URL or scp-like host:path form",
      );
    }
    host = match[1]!;
    pathPart = match[2]!;
  }

  if (host.includes("\\") || /\s/.test(host)) {
    throw new InvalidGitRemoteUrlError(input, "host contains invalid characters");
  }
  if (pathPart.includes("\\")) {
    throw new InvalidGitRemoteUrlError(input, "path contains a backslash");
  }

  let path = pathPart.replace(/^\/+|\/+$/g, "").replace(/\/+/g, "/");
  if (path.toLowerCase().endsWith(".git")) {
    path = path.slice(0, -4);
  }
  if (path.length === 0) {
    throw new InvalidGitRemoteUrlError(input, "repository path is missing");
  }
  if (path.split("/").some((segment) => segment === "" || segment === "." || segment === "..")) {
    throw new InvalidGitRemoteUrlError(input, "repository path is not canonical");
  }

  const normalizedHost = host.toLowerCase();
  const normalizedPort = port === defaultPort ? "" : port;
  const authority =
    normalizedPort.length === 0
      ? normalizedHost
      : `${normalizedHost}:${normalizedPort}`;

  return `https://${authority}/${path.toLowerCase()}`;
}

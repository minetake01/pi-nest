import type { GuardAction } from "./policy.js";

export type GuardClassification =
  | { kind: "allow" }
  | { kind: "block"; action: GuardAction; detail: string }
  | { kind: "unverifiable"; detail: string };

/** Always unverifiable, so the startup probe is independent of the allowlist. */
export const GUARD_PROBE_COMMAND = "sh -c 'git push'";

const ALLOW: GuardClassification = { kind: "allow" };

const TARGET_WORD =
  /(^|[^A-Za-z0-9_.-])(git|npm|pnpm|yarn|bun|gh)([^A-Za-z0-9_.\-/\\]|$)/i;

const EMPTY: ReadonlySet<string> = new Set<string>();

const VALUE_OPTIONS: Record<string, ReadonlySet<string>> = {
  sudo: new Set([
    "-u",
    "--user",
    "-g",
    "--group",
    "-p",
    "--prompt",
    "-C",
    "--chdir",
    "-h",
    "--host",
    "-U",
    "--other-user",
    "-r",
    "--role",
    "-t",
    "--type",
  ]),
  nice: new Set(["-n", "--adjustment"]),
  env: new Set([
    "-u",
    "--unset",
    "-C",
    "--chdir",
    "-S",
    "--split-string",
    "--block-signal",
    "--default-signal",
    "--ignore-signal",
  ]),
  xargs: new Set([
    "-I",
    "-n",
    "-P",
    "-L",
    "-s",
    "-a",
    "-E",
    "-d",
    "--arg-file",
    "--delimiter",
    "--max-args",
    "--max-procs",
    "--max-lines",
    "--max-chars",
    "--eof",
    "--replace",
    "--process-slot-var",
  ]),
  time: new Set(["-f", "--format", "-o", "--output"]),
};

const WRAPPERS = new Set([
  "sudo",
  "command",
  "builtin",
  "exec",
  "nohup",
  "time",
  "nice",
  "env",
  "xargs",
  "busybox",
  "npx",
  "pnpx",
  "bunx",
  "corepack",
]);

const RESERVED = new Set([
  "if",
  "then",
  "else",
  "elif",
  "fi",
  "while",
  "until",
  "do",
  "done",
  "for",
  "in",
  "case",
  "esac",
  "select",
  "function",
  "!",
  "{",
  "}",
  "(",
  ")",
]);

const INDIRECT = new Set([
  "eval",
  "source",
  ".",
  "iex",
  "invoke-expression",
  "start-process",
  "call",
]);

const SHELLS = new Set([
  "bash",
  "sh",
  "zsh",
  "dash",
  "ksh",
  "fish",
  "cmd",
  "powershell",
  "pwsh",
  "node",
  "python",
  "python2",
  "python3",
  "perl",
  "ruby",
  "php",
  "lua",
]);

const FIND_EXEC = new Set(["-exec", "-execdir", "-ok", "-okdir"]);

/** Per-program flags that run another command instead of acting themselves. */
const NESTED_EXECUTION: Record<string, ReadonlySet<string>> = {
  git: new Set(["--exec", "-exec", "-execdir", "foreach"]),
  npm: new Set(["exec", "x"]),
  pnpm: new Set(["exec", "dlx"]),
  yarn: new Set(["exec", "dlx"]),
  bun: new Set(["x"]),
};

const GIT_VALUE_OPTIONS = new Set([
  "-C",
  "--git-dir",
  "--work-tree",
  "--namespace",
  "--exec-path",
  "--config-env",
  "--super-prefix",
  "--shallow-file",
]);

const NPM_VALUE_OPTIONS = new Set([
  "--prefix",
  "-C",
  "--workspace",
  "-w",
  "--registry",
  "--userconfig",
  "--globalconfig",
  "--loglevel",
  "--include",
  "--omit",
  "--location",
  "--cache",
  "--scope",
  "--tag",
  "--access",
  "--otp",
  "--auth-type",
  "--before",
  "--node-version",
]);

const PNPM_VALUE_OPTIONS = new Set([
  "--filter",
  "-F",
  "--dir",
  "-C",
  "--registry",
  "--tag",
  "--access",
  "--publish-branch",
  "--userconfig",
  "--globalconfig",
  "--config-dir",
  "--loglevel",
  "--reporter",
  "--workspace-concurrency",
  "--network-concurrency",
  "--fetch-timeout",
  "--store-dir",
  "--virtual-store-dir",
  "--modules-dir",
  "--lockfile-dir",
  "--prefix",
]);

const YARN_VALUE_OPTIONS = new Set([
  "--cwd",
  "--cache-folder",
  "--mutex",
  "--network-timeout",
  "--registry",
  "--use-yarnrc",
  "--modules-folder",
  "--network-concurrency",
]);

const GH_VALUE_OPTIONS = new Set([
  "-R",
  "--repo",
  "--hostname",
  "--config",
]);

interface ParsedCommand {
  segments: string[][];
  dynamic: boolean;
  balanced: boolean;
  /** Bodies of single-quoted heredocs (`<<'EOF'`), which perform no shell expansion. */
  heredocBodies: string[];
}

function isDynamicStart(command: string, index: number): boolean {
  const char = command[index];
  const next = command[index + 1];
  if (char === "`") {
    return true;
  }
  if (char === "$" && (next === "(" || next === "{")) {
    return true;
  }
  if ((char === "<" || char === ">") && next === "(") {
    return true;
  }
  if (char === "<" && next === "<") {
    return true;
  }
  return false;
}

const QUOTED_HEREDOC = /^<<(-?)[ \t]*'([^'\r\n]+)'/;

/**
 * Minimal shell lexer. It is deliberately conservative: quoting, escapes, and
 * segment separators are understood, while command substitution and unquoted
 * heredocs are reported so the caller can fail closed. Single-quoted heredocs
 * (`<<'EOF'`) perform no shell expansion, so their body is skipped without
 * marking the command dynamic (and still inspected if fed to a shell).
 */
function parseCommand(command: string): ParsedCommand {
  const segments: string[][] = [];
  const heredocBodies: string[] = [];
  const pendingHeredocs: Array<{ tag: string; stripTabs: boolean }> = [];
  let tokens: string[] = [];
  let token = "";
  let hasToken = false;
  let quote: "'" | "\"" | null = null;
  let dynamic = false;
  let balanced = true;

  const finishToken = (): void => {
    if (hasToken) {
      tokens.push(token);
    }
    token = "";
    hasToken = false;
  };
  const finishSegment = (): void => {
    finishToken();
    if (tokens.length > 0) {
      segments.push(tokens);
      tokens = [];
    }
  };

  for (let index = 0; index < command.length; index += 1) {
    const char = command[index]!;
    if (quote === "'") {
      if (char === "'") {
        quote = null;
      } else {
        token += char;
        hasToken = true;
      }
      continue;
    }
    if (quote === "\"") {
      if (char === "\"") {
        quote = null;
        continue;
      }
      if (char === "\\") {
        const next = command[index + 1];
        if (next !== undefined) {
          token += next;
          hasToken = true;
          index += 1;
        }
        continue;
      }
      if (isDynamicStart(command, index)) {
        dynamic = true;
      }
      token += char;
      hasToken = true;
      continue;
    }
    if (char === "\\") {
      const next = command[index + 1];
      if (next === "\n") {
        index += 1;
        continue;
      }
      if (next !== undefined) {
        token += next;
        hasToken = true;
        index += 1;
      }
      continue;
    }
    if (char === "'" || char === "\"") {
      quote = char;
      hasToken = true;
      continue;
    }
    if (char === " " || char === "\t" || char === "\r") {
      finishToken();
      continue;
    }
    if (char === "\n") {
      finishSegment();
      while (pendingHeredocs.length > 0) {
        const doc = pendingHeredocs.shift()!;
        const bodyLines: string[] = [];
        let closed = false;
        let cursor = index + 1;
        while (cursor <= command.length) {
          const lineEnd = command.indexOf("\n", cursor);
          const rawLine =
            lineEnd < 0
              ? command.slice(cursor)
              : command.slice(cursor, lineEnd);
          const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
          const candidate = doc.stripTabs ? line.replace(/^\t+/, "") : line;
          cursor = lineEnd < 0 ? command.length + 1 : lineEnd + 1;
          if (candidate === doc.tag) {
            closed = true;
            break;
          }
          bodyLines.push(line);
        }
        heredocBodies.push(bodyLines.join("\n"));
        index = Math.min(cursor - 1, command.length);
        if (!closed) {
          balanced = false;
        }
      }
      continue;
    }
    if (char === ";" || char === "|" || char === "&") {
      finishSegment();
      const next = command[index + 1];
      if ((char === "|" || char === "&") && next === char) {
        index += 1;
      }
      continue;
    }
    if (char === "<" && command[index + 1] === "<") {
      const match = QUOTED_HEREDOC.exec(command.slice(index));
      if (match !== null) {
        finishToken();
        pendingHeredocs.push({
          stripTabs: match[1] === "-",
          tag: match[2]!,
        });
        index += match[0].length - 1;
        continue;
      }
    }
    if (isDynamicStart(command, index)) {
      dynamic = true;
    }
    token += char;
    hasToken = true;
  }
  finishSegment();
  if (pendingHeredocs.length > 0) {
    balanced = false;
  }
  return { segments, dynamic, balanced: balanced && quote === null, heredocBodies };
}

function programName(token: string): string {
  const base = token.split(/[\\/]/).pop() ?? token;
  return base.replace(/\.(exe|cmd|bat|com)$/i, "").toLowerCase();
}

function skipOptions(
  tokens: readonly string[],
  start: number,
  valueOptions: ReadonlySet<string>,
): number {
  let index = start;
  while (index < tokens.length) {
    const token = tokens[index]!;
    if (token === "--") {
      return index + 1;
    }
    if (!token.startsWith("-") || token === "-") {
      return index;
    }
    const equals = token.indexOf("=");
    if (equals < 0 && valueOptions.has(token)) {
      index += 2;
    } else {
      index += 1;
    }
  }
  return index;
}

function hasCommandFlag(
  tokens: readonly string[],
  start: number,
): boolean {
  for (let index = start; index < tokens.length; index += 1) {
    const token = tokens[index]!.toLowerCase();
    if (
      token === "-c" ||
      token === "/c" ||
      token === "-command" ||
      token === "--command" ||
      token === "-e" ||
      token === "--eval"
    ) {
      return true;
    }
    // Combined short flags such as `bash -lc` still request command execution.
    if (/^-[a-z]*c[a-z]*$/.test(token)) {
      return true;
    }
  }
  return false;
}

function hasDryRun(args: readonly string[], shortN: boolean): boolean {
  return args.some(
    (arg) =>
      arg === "--dry-run" ||
      arg === "--dry-run=true" ||
      (shortN && arg === "-n"),
  );
}

function scanSubcommand(
  tokens: readonly string[],
  start: number,
  valueOptions: ReadonlySet<string>,
): { name: string | undefined; index: number } {
  const index = skipOptions(tokens, start, valueOptions);
  return { name: tokens[index], index };
}

function block(action: GuardAction, detail: string): GuardClassification {
  return { kind: "block", action, detail };
}

function unverifiable(detail: string): GuardClassification {
  return { kind: "unverifiable", detail };
}

function recordAlias(
  aliases: Map<string, string[]>,
  value: string,
): void {
  const match = /^alias\.([^=]+)=(.*)$/s.exec(value);
  if (match === null) {
    return;
  }
  const command = match[2]!.trim();
  if (command.length === 0) {
    return;
  }
  aliases.set(match[1]!, command.split(/\s+/));
}

function classifyGit(
  tokens: readonly string[],
  start: number,
  depth: number,
): GuardClassification {
  if (depth > 8) {
    return unverifiable("a git alias chain is too deep to resolve");
  }
  const aliases = new Map<string, string[]>();
  let index = start;
  while (index < tokens.length) {
    const token = tokens[index]!;
    if (token === "--") {
      index += 1;
      break;
    }
    if (!token.startsWith("-") || token === "-") {
      break;
    }
    if (token === "-c") {
      const value = tokens[index + 1];
      if (value !== undefined) {
        recordAlias(aliases, value);
      }
      index += 2;
      continue;
    }
    if (token.startsWith("-c") && token.length > 2) {
      recordAlias(aliases, token.slice(2));
      index += 1;
      continue;
    }
    if (token.startsWith("-C") && token.length > 2) {
      index += 1;
      continue;
    }
    if (GIT_VALUE_OPTIONS.has(token)) {
      index += 2;
      continue;
    }
    index += 1;
  }

  const subcommand = tokens[index];
  if (subcommand === undefined) {
    return ALLOW;
  }
  const alias = aliases.get(subcommand);
  if (alias !== undefined) {
    if (alias[0]?.startsWith("!")) {
      return TARGET_WORD.test(alias.join(" "))
        ? unverifiable("a git alias runs a shell command")
        : ALLOW;
    }
    return classifyGit(["git", ...alias], 1, depth + 1);
  }
  const name = subcommand.toLowerCase();
  if (name === "push" || name === "send-pack") {
    if (hasDryRun(tokens.slice(index + 1), true)) {
      return ALLOW;
    }
    return block(
      "git.push",
      name === "push" ? "git push" : "git send-pack",
    );
  }
  return ALLOW;
}

function classifyNpm(
  tokens: readonly string[],
  start: number,
): GuardClassification {
  const subcommand = scanSubcommand(tokens, start, NPM_VALUE_OPTIONS);
  if (subcommand.name?.toLowerCase() !== "publish") {
    return ALLOW;
  }
  if (hasDryRun(tokens.slice(subcommand.index + 1), false)) {
    return ALLOW;
  }
  return block("npm.publish", "npm publish");
}

function classifyPnpm(
  tokens: readonly string[],
  start: number,
): GuardClassification {
  const subcommand = scanSubcommand(tokens, start, PNPM_VALUE_OPTIONS);
  const name = subcommand.name?.toLowerCase();
  if (name === "publish") {
    if (hasDryRun(tokens.slice(subcommand.index + 1), false)) {
      return ALLOW;
    }
    return block("pnpm.publish", "pnpm publish");
  }
  if (name === "recursive" || name === "multi") {
    const nested = scanSubcommand(
      tokens,
      subcommand.index + 1,
      PNPM_VALUE_OPTIONS,
    );
    if (nested.name?.toLowerCase() === "publish") {
      if (hasDryRun(tokens.slice(nested.index + 1), false)) {
        return ALLOW;
      }
      return block("pnpm.publish", "pnpm recursive publish");
    }
  }
  return ALLOW;
}

function classifyYarn(
  tokens: readonly string[],
  start: number,
): GuardClassification {
  const subcommand = scanSubcommand(tokens, start, YARN_VALUE_OPTIONS);
  const name = subcommand.name?.toLowerCase();
  if (name === "publish") {
    if (hasDryRun(tokens.slice(subcommand.index + 1), false)) {
      return ALLOW;
    }
    return block("yarn.publish", "yarn publish");
  }
  if (name === "npm") {
    const nested = scanSubcommand(
      tokens,
      subcommand.index + 1,
      YARN_VALUE_OPTIONS,
    );
    if (nested.name?.toLowerCase() === "publish") {
      if (hasDryRun(tokens.slice(nested.index + 1), false)) {
        return ALLOW;
      }
      return block("yarn.publish", "yarn npm publish");
    }
  }
  return ALLOW;
}

function classifyBun(
  tokens: readonly string[],
  start: number,
): GuardClassification {
  const subcommand = scanSubcommand(tokens, start, EMPTY);
  if (subcommand.name?.toLowerCase() !== "publish") {
    return ALLOW;
  }
  if (hasDryRun(tokens.slice(subcommand.index + 1), false)) {
    return ALLOW;
  }
  return block("bun.publish", "bun publish");
}

function classifyGh(
  tokens: readonly string[],
  start: number,
): GuardClassification {
  const subcommand = scanSubcommand(tokens, start, GH_VALUE_OPTIONS);
  const name = subcommand.name?.toLowerCase();
  if (name !== "pr" && name !== "release") {
    return ALLOW;
  }
  const nested = scanSubcommand(
    tokens,
    subcommand.index + 1,
    GH_VALUE_OPTIONS,
  );
  if (nested.name?.toLowerCase() !== "create") {
    return ALLOW;
  }
  if (name === "pr" && hasDryRun(tokens.slice(nested.index + 1), false)) {
    return ALLOW;
  }
  return block(
    name === "pr" ? "gh.pr.create" : "gh.release.create",
    name === "pr" ? "gh pr create" : "gh release create",
  );
}

function classifySegment(
  tokens: readonly string[],
  depth: number,
): GuardClassification {
  let index = 0;
  while (
    index < tokens.length &&
    /^[A-Za-z_][A-Za-z0-9_]*=/.test(tokens[index]!)
  ) {
    index += 1;
  }

  for (;;) {
    const token = tokens[index];
    if (token === undefined) {
      return ALLOW;
    }
    const name = programName(token);
    if (RESERVED.has(name)) {
      index += 1;
      continue;
    }
    if (!WRAPPERS.has(name)) {
      break;
    }
    index += 1;
    index = skipOptions(tokens, index, VALUE_OPTIONS[name] ?? EMPTY);
    if (name === "env") {
      while (
        index < tokens.length &&
        /^[A-Za-z_][A-Za-z0-9_]*=/.test(tokens[index]!)
      ) {
        index += 1;
      }
    }
  }

  const token = tokens[index];
  if (token === undefined) {
    return ALLOW;
  }
  const program = programName(token);
  const segmentText = tokens.join(" ");

  if (INDIRECT.has(program)) {
    return TARGET_WORD.test(segmentText)
      ? unverifiable(`${program} runs a command string`)
      : ALLOW;
  }
  if (SHELLS.has(program) && hasCommandFlag(tokens, index + 1)) {
    return TARGET_WORD.test(segmentText)
      ? unverifiable(`${program} is asked to run a command string`)
      : ALLOW;
  }
  if (
    tokens.some((item) => FIND_EXEC.has(item)) &&
    TARGET_WORD.test(segmentText)
  ) {
    return unverifiable("find runs a command that cannot be inspected");
  }
  const nested = NESTED_EXECUTION[program];
  if (
    nested !== undefined &&
    tokens
      .slice(index + 1)
      .some((item) => nested.has(item.toLowerCase())) &&
    TARGET_WORD.test(segmentText)
  ) {
    return unverifiable(
      `${program} runs a nested command that cannot be inspected`,
    );
  }

  switch (program) {
    case "git":
      return classifyGit(tokens, index + 1, depth);
    case "npm":
      return classifyNpm(tokens, index + 1);
    case "pnpm":
      return classifyPnpm(tokens, index + 1);
    case "yarn":
      return classifyYarn(tokens, index + 1);
    case "bun":
      return classifyBun(tokens, index + 1);
    case "gh":
      return classifyGh(tokens, index + 1);
    default:
      return ALLOW;
  }
}

/**
 * Classifies a shell command string. A `block` names a known release action;
 * `unverifiable` means the command may perform one but its meaning cannot be
 * established statically, so the caller must fail closed.
 */
export function classifyCommand(command: string): GuardClassification {
  const parsed = parseCommand(command);
  let fallback: GuardClassification = ALLOW;
  for (const tokens of parsed.segments) {
    const result = classifySegment(tokens, 0);
    if (result.kind === "block") {
      return result;
    }
    if (result.kind === "unverifiable") {
      fallback = result;
    }
  }
  if (parsed.heredocBodies.length > 0) {
    const hasShellSegment = parsed.segments.some((tokens) => {
      const first = tokens.find(
        (t) => !/^[A-Za-z_][A-Za-z0-9_]*=/.test(t) && !RESERVED.has(programName(t)),
      );
      return first !== undefined && SHELLS.has(programName(first));
    });
    if (
      hasShellSegment &&
      parsed.heredocBodies.some((body) => TARGET_WORD.test(body))
    ) {
      return unverifiable("a shell heredoc runs a command that cannot be verified");
    }
  }
  if (!parsed.balanced || parsed.dynamic) {
    if (TARGET_WORD.test(command)) {
      return unverifiable(
        parsed.balanced
          ? "the command uses shell expansion that cannot be verified"
          : "the command has unbalanced quotes",
      );
    }
  }
  return fallback;
}

import { execFile } from "node:child_process";
import { mkdir, readFile, stat, writeFile } from "node:fs/promises";
import { dirname, join, resolve, sep } from "node:path";
import type { HarnessConfig } from "./types.js";

export interface CommandResult {
  command: readonly string[];
  exit_code: number;
  duration_ms: number;
  stdout: string;
  stderr: string;
  timed_out: boolean;
}

export type ShadowStatus = "skipped" | "identical" | "different" | "error";

export interface ShadowReport {
  status: ShadowStatus;
  base: CommandResult | null;
  candidate: CommandResult | null;
}

export interface HarnessReport {
  run_id: string;
  branch: string;
  commit: string;
  base_branch: string;
  worktree: string;
  /** The commit's size against the base branch. */
  diff: { files: number; insertions: number; deletions: number };
  tests: CommandResult;
  shadow: ShadowReport;
  promotion: "pending" | "rejected";
  created_at: string;
}

const MAX_READ_BYTES = 1024 * 1024;

function runCommand(
  command: readonly string[],
  cwd: string,
  timeoutMs: number,
): Promise<CommandResult> {
  const started = Date.now();
  return new Promise((resolvePromise) => {
    execFile(
      command[0]!,
      command.slice(1),
      {
        cwd,
        timeout: timeoutMs,
        windowsHide: true,
        maxBuffer: 20 * 1024 * 1024,
        encoding: "utf8",
      },
      (error, stdout, stderr) => {
        const rawCode =
          error === null
            ? 0
            : (error as NodeJS.ErrnoException).code;
        const code = typeof rawCode === "number" ? rawCode : error === null ? 0 : 1;
        resolvePromise({
          command: [...command],
          exit_code: code,
          duration_ms: Date.now() - started,
          stdout,
          stderr,
          timed_out:
            error !== null &&
            (error as { killed?: boolean }).killed === true,
        });
      },
    );
  });
}

/**
 * `git diff --shortstat`: "2 files changed, 18 insertions(+), 4 deletions(-)",
 * with either count left out when it is zero and nothing at all for no change.
 */
export function parseShortStat(text: string): {
  files: number;
  insertions: number;
  deletions: number;
} {
  const count = (pattern: RegExp): number => {
    const match = pattern.exec(text);
    return match === null ? 0 : Number(match[1]);
  };
  return {
    files: count(/(\d+) files? changed/),
    insertions: count(/(\d+) insertions?\(\+\)/),
    deletions: count(/(\d+) deletions?\(-\)/),
  };
}

async function git(cwd: string, args: readonly string[]): Promise<string> {
  const result = await runCommand(["git", ...args], cwd, 60_000);
  if (result.exit_code !== 0) {
    throw new Error(
      `git ${args.join(" ")} failed (${result.exit_code}): ${result.stderr.trim()}`,
    );
  }
  return result.stdout.trim();
}

async function gitSucceeds(cwd: string, args: readonly string[]): Promise<boolean> {
  const result = await runCommand(["git", ...args], cwd, 60_000);
  return result.exit_code === 0;
}

function resolveInside(root: string, relativePath: string): string {
  const normalized = relativePath.replace(/\\/g, "/");
  if (
    normalized.length === 0 ||
    normalized.startsWith("/") ||
    /^[A-Za-z]:\//.test(normalized) ||
    normalized.split("/").includes("..") ||
    normalized.split("/").includes(".git")
  ) {
    throw new Error(`Harness path ${JSON.stringify(relativePath)} is not allowed`);
  }
  const target = resolve(root, normalized);
  const prefix = root.endsWith(sep) ? root : `${root}${sep}`;
  if (target !== root && !target.startsWith(prefix)) {
    throw new Error(`Harness path ${JSON.stringify(relativePath)} escapes the worktree`);
  }
  return target;
}

/**
 * A dedicated Git worktree for one meta run. The branch is deterministic from
 * the processed event range, so an at-least-once cursor replay reuses it rather
 * than creating a second branch.
 */
export class HarnessWorkspace {
  private readonly config: HarnessConfig;
  private readonly runId: string;
  private readonly branch: string;
  private worktree: string | null = null;

  constructor(config: HarnessConfig, runId: string) {
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(runId)) {
      throw new Error(`Invalid meta run id ${JSON.stringify(runId)}`);
    }
    this.config = config;
    this.runId = runId;
    this.branch = `meta/${runId}`;
  }

  get branchName(): string {
    return this.branch;
  }

  async ensure(): Promise<string> {
    if (this.worktree !== null) {
      return this.worktree;
    }
    await git(this.config.repoPath, [
      "rev-parse",
      "--verify",
      this.config.baseBranch,
    ]);
    const worktree = join(this.config.worktreeRoot, this.runId);
    await mkdir(this.config.worktreeRoot, { recursive: true });
    const branchExists = await gitSucceeds(this.config.repoPath, [
      "show-ref",
      "--verify",
      "--quiet",
      `refs/heads/${this.branch}`,
    ]);
    const worktreeExists = await stat(worktree)
      .then((info) => info.isDirectory())
      .catch(() => false);
    if (branchExists) {
      if (!worktreeExists) {
        await git(this.config.repoPath, [
          "worktree",
          "add",
          worktree,
          this.branch,
        ]);
      }
    } else if (worktreeExists) {
      throw new Error(
        `Harness worktree ${worktree} exists but branch ${this.branch} does not`,
      );
    } else {
      await git(this.config.repoPath, [
        "worktree",
        "add",
        "-b",
        this.branch,
        worktree,
        this.config.baseBranch,
      ]);
    }
    this.worktree = worktree;
    return worktree;
  }

  async writeFile(
    relativePath: string,
    content: string,
  ): Promise<{ path: string; bytes: number }> {
    const worktree = await this.ensure();
    const target = resolveInside(worktree, relativePath);
    await mkdir(dirname(target), { recursive: true });
    await writeFile(target, content, "utf8");
    return { path: relativePath, bytes: Buffer.byteLength(content, "utf8") };
  }

  async readFile(relativePath: string): Promise<string> {
    const worktree = await this.ensure();
    const target = resolveInside(worktree, relativePath);
    const info = await stat(target);
    if (info.size > MAX_READ_BYTES) {
      throw new Error(`Harness file ${relativePath} is too large to read`);
    }
    return readFile(target, "utf8");
  }

  async status(): Promise<{
    branch: string;
    worktree: string | null;
    changed: boolean;
    porcelain: string;
  }> {
    if (this.worktree === null) {
      return {
        branch: this.branch,
        worktree: null,
        changed: false,
        porcelain: "",
      };
    }
    const porcelain = await git(this.worktree, ["status", "--porcelain"]);
    return {
      branch: this.branch,
      worktree: this.worktree,
      changed: porcelain.length > 0,
      porcelain,
    };
  }

  async diff(): Promise<string> {
    if (this.worktree === null) {
      return "";
    }
    return git(this.worktree, ["diff", "--stat"]);
  }

  async finalize(): Promise<HarnessReport | null> {
    if (this.worktree === null) {
      return null;
    }
    const status = await this.status();
    if (!status.changed) {
      const ahead = Number(
        await git(this.worktree, [
          "rev-list",
          "--count",
          `${this.config.baseBranch}..HEAD`,
        ]),
      );
      if (ahead === 0) {
        return null;
      }
      const reportPath = join(this.config.reportDir, `${this.runId}.json`);
      const alreadyEvaluated = await stat(reportPath)
        .then(() => true)
        .catch(() => false);
      if (alreadyEvaluated) {
        return null;
      }
      // A crash after commit but before the report is recoverable: evaluate the
      // commit that is already on the branch.
      const commit = await git(this.worktree, ["rev-parse", "HEAD"]);
      return this.evaluate(commit);
    }
    await git(this.worktree, ["add", "-A"]);
    await git(this.worktree, [
      "-c",
      "user.name=PiNest Meta Runner",
      "-c",
      "user.email=meta-runner@pi-nest.invalid",
      "commit",
      "-m",
      `meta-runner: process ${this.runId}`,
    ]);
    const commit = await git(this.worktree, ["rev-parse", "HEAD"]);
    return this.evaluate(commit);
  }

  private async evaluate(commit: string): Promise<HarnessReport> {
    const tests = await runCommand(
      this.config.testCommand,
      this.worktree!,
      this.config.commandTimeoutMs,
    );
    const shadow = await this.runShadow();
    const diff = parseShortStat(
      await git(this.worktree!, [
        "diff",
        "--shortstat",
        `${this.config.baseBranch}...${commit}`,
      ]),
    );
    const report: HarnessReport = {
      run_id: this.runId,
      branch: this.branch,
      commit,
      base_branch: this.config.baseBranch,
      worktree: this.worktree!,
      diff,
      tests,
      shadow,
      promotion:
        tests.exit_code === 0 && shadow.status !== "error"
          ? "pending"
          : "rejected",
      created_at: new Date().toISOString(),
    };
    await this.writeReport(report);
    return report;
  }

  private async runShadow(): Promise<ShadowReport> {
    const command = this.config.shadowCommand;
    if (command === null) {
      return { status: "skipped", base: null, candidate: null };
    }
    const baseDir = join(this.config.worktreeRoot, `base-${this.runId}`);
    try {
      if (
        await stat(baseDir)
          .then((info) => info.isDirectory())
          .catch(() => false)
      ) {
        await git(this.config.repoPath, [
          "worktree",
          "remove",
          "--force",
          baseDir,
        ]);
      }
      await git(this.config.repoPath, [
        "worktree",
        "add",
        "--detach",
        baseDir,
        this.config.baseBranch,
      ]);
      const base = await runCommand(
        command,
        baseDir,
        this.config.commandTimeoutMs,
      );
      const candidate = await runCommand(
        command,
        this.worktree!,
        this.config.commandTimeoutMs,
      );
      if (base.exit_code !== 0 || candidate.exit_code !== 0) {
        return { status: "error", base, candidate };
      }
      return {
        status: base.stdout === candidate.stdout ? "identical" : "different",
        base,
        candidate,
      };
    } finally {
      if (
        await stat(baseDir)
          .then((info) => info.isDirectory())
          .catch(() => false)
      ) {
        await git(this.config.repoPath, [
          "worktree",
          "remove",
          "--force",
          baseDir,
        ]).catch(() => undefined);
      }
    }
  }

  private async writeReport(report: HarnessReport): Promise<void> {
    await mkdir(this.config.reportDir, { recursive: true });
    const jsonPath = join(this.config.reportDir, `${report.run_id}.json`);
    const markdownPath = join(this.config.reportDir, `${report.run_id}.md`);
    await writeFile(jsonPath, JSON.stringify(report, null, 2), "utf8");
    const lines = [
      `# Meta run ${report.run_id}`,
      "",
      `- branch: \`${report.branch}\``,
      `- commit: \`${report.commit}\``,
      `- base: \`${report.base_branch}\``,
      `- promotion: **${report.promotion}**`,
      "",
      "## Tests",
      "",
      `- command: \`${report.tests.command.join(" ")}\``,
      `- exit: ${report.tests.exit_code}`,
      "",
      "```text",
      report.tests.stdout.trim(),
      report.tests.stderr.trim(),
      "```",
      "",
      "## Shadow comparison",
      "",
      `- status: **${report.shadow.status}**`,
    ];
    if (report.shadow.base !== null && report.shadow.candidate !== null) {
      lines.push(
        "",
        "```text",
        `base: ${report.shadow.base.stdout.trim()}`,
        `candidate: ${report.shadow.candidate.stdout.trim()}`,
        "```",
      );
    }
    await writeFile(markdownPath, `${lines.join("\n")}\n`, "utf8");
  }
}

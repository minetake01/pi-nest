import { describe, expect, it } from "vitest";
import {
  classifyCommand,
  type GuardAction,
} from "../src/index.js";

function allowed(command: string): void {
  expect(classifyCommand(command)).toEqual({ kind: "allow" });
}

function blocked(command: string, action: GuardAction): void {
  expect(classifyCommand(command)).toMatchObject({ kind: "block", action });
}

function unverifiable(command: string): void {
  expect(classifyCommand(command)).toMatchObject({
    kind: "unverifiable",
  });
}

describe("classifyCommand", () => {
  it("allows unrelated and read-only commands", () => {
    allowed("ls -la");
    allowed("git status");
    allowed("git -C repo log --oneline");
    allowed("npm test");
    allowed("gh pr view 1");
    allowed("gh release view v1");
    allowed("echo 'git push'");
    allowed('grep -r "pnpm publish" docs');
  });

  it("allows explicit dry runs", () => {
    allowed("git push --dry-run");
    allowed("git push -n");
    allowed("npm publish --dry-run");
    allowed("pnpm --filter app publish --dry-run");
    allowed("gh pr create --dry-run");
  });

  it("blocks release actions", () => {
    blocked("git push", "git.push");
    blocked("git -C repo push origin main", "git.push");
    blocked("git send-pack origin main", "git.push");
    blocked("npm publish", "npm.publish");
    blocked("npm --workspace app publish", "npm.publish");
    blocked("pnpm publish", "pnpm.publish");
    blocked("pnpm -r publish", "pnpm.publish");
    blocked("pnpm recursive publish", "pnpm.publish");
    blocked("yarn publish", "yarn.publish");
    blocked("yarn npm publish", "yarn.publish");
    blocked("bun publish", "bun.publish");
    blocked("gh pr create --title x", "gh.pr.create");
    blocked("gh -R owner/repo pr create", "gh.pr.create");
    blocked("gh release create v1", "gh.release.create");
  });

  it("sees through wrappers and shell control flow", () => {
    blocked("sudo -E git push", "git.push");
    blocked("env FOO=1 git push", "git.push");
    blocked("command git push", "git.push");
    blocked("nohup git push", "git.push");
    blocked("xargs git push", "git.push");
    blocked("npx -y pnpm publish", "pnpm.publish");
    blocked("if git push; then true; fi", "git.push");
    blocked("for f in a; do git push; done", "git.push");
    blocked("git status && npm publish", "npm.publish");
  });

  it("resolves git aliases declared on the command line", () => {
    blocked("git -c alias.p=push p", "git.push");
    allowed("git -c alias.s=status s");
  });

  it("fails closed on indirect execution of a release command", () => {
    unverifiable("sh -c 'git push'");
    unverifiable("bash -lc 'npm publish'");
    unverifiable("eval 'git push'");
    unverifiable('echo "$(git push)"');
    unverifiable("find . -exec git push {} ;");
    unverifiable("npm exec -- git push");
    unverifiable("pnpm dlx gh release create v1");
    unverifiable("git rebase --exec 'git push'");
    unverifiable("git submodule foreach 'git push'");
  });

  it("only treats an explicit true dry run as safe", () => {
    blocked("git push --dry-run=false", "git.push");
    blocked("npm publish --dry-run=false", "npm.publish");
  });

  it("does not fail closed when no target command is involved", () => {
    allowed("sh -c 'ls -la'");
    allowed("echo \"$(date)\"");
    allowed("RUNE=$(echo ~/.cargo/git/checkouts/anomalyco-rune-*/); ls \"$RUNE\"");
  });

  it("allows single-quoted heredocs for non-release commands while failing closed on shell heredocs", () => {
    allowed(
      "git add -A && git commit -F - <<'EOF'\nSubject line\n\nBody with 'quotes' and $vars\nEOF",
    );
    blocked(
      "git push origin main <<'EOF'\nignored\nEOF",
      "git.push",
    );
    unverifiable("git commit -F - <<EOF\n$(git push)\nEOF");
    unverifiable("sh <<'EOF'\ngit push origin main\nEOF");
  });
});

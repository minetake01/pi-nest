import { describe, expect, it } from "vitest";
import {
  InvalidGitRemoteUrlError,
  normalizeGitRemoteUrl,
} from "../src/index.js";

describe("normalizeGitRemoteUrl", () => {
  it.each([
    ["git@github.com:Foo/Bar.git", "https://github.com/foo/bar"],
    ["https://github.com/foo/bar", "https://github.com/foo/bar"],
    ["ssh://git@github.com/Foo/Bar.git", "https://github.com/foo/bar"],
    [
      "https://user:secret@GitHub.com/Foo/Bar.git/",
      "https://github.com/foo/bar",
    ],
    ["git://github.com/Foo/Bar.git", "https://github.com/foo/bar"],
    [
      "https://github.com/Foo/Bar.GIT",
      "https://github.com/foo/bar",
    ],
    [
      "ssh://git@example.com:2222/Team/Repo.git",
      "https://example.com:2222/team/repo",
    ],
    ["github.com:Team/Repo.git", "https://github.com/team/repo"],
  ])("normalizes %s", (input, expected) => {
    expect(normalizeGitRemoteUrl(input)).toBe(expected);
  });

  it.each([
    "",
    "   ",
    "/srv/git/repo.git",
    "C:\\repos\\repo",
    "file:///srv/git/repo.git",
    "https://github.com",
    "https://github.com/",
    "ftp://github.com/foo/bar.git",
  ])("rejects %s", (input) => {
    expect(() => normalizeGitRemoteUrl(input)).toThrow(
      InvalidGitRemoteUrlError,
    );
  });
});

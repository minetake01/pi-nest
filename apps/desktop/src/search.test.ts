import assert from "node:assert/strict";
import { test } from "node:test";
import { matcher } from "./search.ts";

const opus = "Claude Opus 5.5 sidecar:claude/claude-opus-5-5";

test("every word has to be there, in any order and case", () => {
  assert.equal(matcher("opus claude")(opus), true);
  assert.equal(matcher("OPUS 5.5")(opus), true);
  assert.equal(matcher("opus sonnet")(opus), false);
});

test("an empty query finds everything", () => {
  assert.equal(matcher("")(opus), true);
  assert.equal(matcher("  ")(opus), true);
});

test("a version is found however it is written", () => {
  assert.equal(matcher("5.5")("claude-opus-5-5"), true);
  assert.equal(matcher("5-5")("Claude Opus 5.5"), true);
  assert.equal(matcher("5.5")("Claude Opus 5"), false);
});

test("full-width input finds half-width names", () => {
  assert.equal(matcher("ｏｐｕｓ　５．５")(opus), true);
});

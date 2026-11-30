import { describe, expect, it } from "vitest";
import {
  assertMetaTurnSucceeded,
  parseShortStat,
  summarizeMetaTurn,
} from "../src/index.js";

describe("summarizeMetaTurn", () => {
  it("counts tool calls by name and sums every answer's tokens", () => {
    expect(
      summarizeMetaTurn([
        { role: "user" },
        {
          role: "assistant",
          model: "deepseek-v4.1-flash",
          usage: { totalTokens: 900 },
          content: [
            { type: "toolCall", name: "session_read" },
            { type: "toolCall", name: "session_read" },
          ],
        },
        { role: "toolResult" },
        {
          role: "assistant",
          model: "deepseek-v4.1-flash",
          usage: { totalTokens: 500 },
          content: [
            { type: "text", text: "done" },
            { type: "toolCall", name: "memory_apply_patch" },
          ],
        },
      ]),
    ).toEqual({
      model: "deepseek-v4.1-flash",
      total_tokens: 1400,
      tools: { session_read: 2, memory_apply_patch: 1 },
    });
  });

  it("adds nothing for an answer its provider did not count", () => {
    expect(
      summarizeMetaTurn([{ role: "assistant", model: "m", content: [] }])
        .total_tokens,
    ).toBe(0);
  });

  it("fails when no answer names its model", () => {
    expect(() => summarizeMetaTurn([{ role: "assistant" }])).toThrow(
      "meta turn names no model",
    );
  });
});

describe("parseShortStat", () => {
  it("reads git's summary, with counts it leaves out as zero", () => {
    expect(
      parseShortStat(" 2 files changed, 18 insertions(+), 4 deletions(-)"),
    ).toEqual({ files: 2, insertions: 18, deletions: 4 });
    expect(parseShortStat(" 1 file changed, 1 insertion(+)")).toEqual({
      files: 1,
      insertions: 1,
      deletions: 0,
    });
    expect(parseShortStat("")).toEqual({ files: 0, insertions: 0, deletions: 0 });
  });
});

describe("assertMetaTurnSucceeded", () => {
  it("fails fast when the turn produced no assistant message", () => {
    expect(() =>
      assertMetaTurnSucceeded([{ role: "user" }]),
    ).toThrow("meta turn produced no assistant response");
  });

  it("fails fast when the latest assistant turn stopped with an error", () => {
    expect(() =>
      assertMetaTurnSucceeded([
        { role: "user" },
        {
          role: "assistant",
          stopReason: "error",
          errorMessage: "OAuth refresh failed (401)",
        },
      ]),
    ).toThrow("OAuth refresh failed (401)");
  });

  it("fails fast when the latest assistant turn was aborted", () => {
    expect(() =>
      assertMetaTurnSucceeded([
        { role: "user" },
        { role: "assistant", stopReason: "aborted" },
      ]),
    ).toThrow("meta turn was aborted");
  });

  it("succeeds when the latest assistant turn stopped normally", () => {
    expect(() =>
      assertMetaTurnSucceeded([
        { role: "user" },
        { role: "assistant", stopReason: "error", errorMessage: "stale" },
        { role: "assistant", stopReason: "stop" },
      ]),
    ).not.toThrow();
  });
});

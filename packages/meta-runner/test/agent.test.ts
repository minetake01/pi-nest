import { describe, expect, it } from "vitest";
import { assertMetaTurnSucceeded } from "../src/index.js";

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

import { describe, expect, it } from "vitest";
import {
  AuthenticationError,
  StaticBearerTokenVerifier,
  authenticateBearer,
  extractBearerToken,
} from "../src/auth/index.js";

describe("bearer authentication", () => {
  it("extracts only well-formed Bearer headers", () => {
    expect(extractBearerToken("Bearer abc")).toBe("abc");
    expect(extractBearerToken("bearer abc")).toBe("abc");
    expect(extractBearerToken("  Bearer   abc  ")).toBe("abc");
    expect(extractBearerToken(undefined)).toBeNull();
    expect(extractBearerToken("Basic abc")).toBeNull();
    expect(extractBearerToken("Bearer")).toBeNull();
    expect(extractBearerToken("Bearer a b")).toBeNull();
  });

  it("verifies known tokens and rejects unknown tokens", async () => {
    const verifier = new StaticBearerTokenVerifier([
      { token: "one", subject: "alice", scopes: ["hub"] },
      { token: "two", subject: "bob" },
    ]);

    await expect(verifier.verify("one")).resolves.toEqual({
      subject: "alice",
      scopes: ["hub"],
    });
    await expect(verifier.verify("two")).resolves.toEqual({
      subject: "bob",
      scopes: [],
    });
    await expect(verifier.verify("missing")).rejects.toBeInstanceOf(
      AuthenticationError,
    );
    await expect(
      authenticateBearer(verifier, "Bearer one"),
    ).resolves.toMatchObject({ subject: "alice" });
    await expect(
      authenticateBearer(verifier, undefined),
    ).rejects.toBeInstanceOf(AuthenticationError);
  });

  it("refuses duplicate tokens and empty configurations", () => {
    expect(() => new StaticBearerTokenVerifier([])).toThrow();
    expect(
      () =>
        new StaticBearerTokenVerifier([
          { token: "same", subject: "a" },
          { token: "same", subject: "b" },
        ]),
    ).toThrow(/Duplicate bearer token/);
  });
});

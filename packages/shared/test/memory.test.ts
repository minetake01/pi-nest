import { describe, expect, it } from "vitest";
import {
  ValidationError,
  parseMemoryPatchOp,
  parseMemoryPatchOps,
  parseMemoryQuery,
  parseMemoryScope,
  parseMemoryUnit,
} from "../src/index.js";

const evidence = {
  event_id: "event-1",
  stated_at: "2026-01-02T03:04:05.000Z",
  quote: "the exact words",
};

const unit = {
  id: "unit-1",
  scope: "project:project-1",
  content: "Prefer explicit failures over silent fallbacks.",
  sources: [evidence],
  supersedes: [],
};

describe("memory validators", () => {
  it("parses scopes", () => {
    expect(parseMemoryScope("global")).toBe("global");
    expect(parseMemoryScope("project:p1")).toBe("project:p1");
    expect(() => parseMemoryScope("project:")).toThrow(ValidationError);
    expect(() => parseMemoryScope("team:p1")).toThrow(ValidationError);
  });

  it("parses a query and rejects an empty scope list", () => {
    expect(
      parseMemoryQuery({ scopes: ["global"], query: "policy", limit: 5 }),
    ).toEqual({ scopes: ["global"], query: "policy", limit: 5 });
    expect(() => parseMemoryQuery({ scopes: [], query: "policy" })).toThrow(
      ValidationError,
    );
  });

  it("parses a memory unit while preserving source quotes", () => {
    expect(parseMemoryUnit(unit)).toEqual(unit);
  });

  it("rejects evidence whose stated_at is not RFC3339", () => {
    expect(() =>
      parseMemoryUnit({
        ...unit,
        sources: [{ ...evidence, stated_at: "yesterday" }],
      }),
    ).toThrow(ValidationError);
  });

  it("discriminates put and retire patch operations", () => {
    const put = { op: "put", unit };
    const retire = { op: "retire", id: "unit-1", reason: "superseded" };
    expect(parseMemoryPatchOps([put, retire])).toEqual([put, retire]);
    expect(() => parseMemoryPatchOp({ op: "delete", id: "unit-1" })).toThrow(
      ValidationError,
    );
  });
});

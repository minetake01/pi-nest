import { describe, expect, it } from "vitest";
import { evaluatePermissionCommand } from "../src/index.js";

describe("evaluatePermissionCommand", () => {
  it("allows safe commands and blocks release commands in auto_safe mode", () => {
    const policy = { mode: "auto_safe" as const, allow: [] };
    expect(evaluatePermissionCommand("pnpm test", policy).decision).toBe("allow");
    expect(evaluatePermissionCommand("git push origin main", policy).decision).toBe("reject");
    expect(evaluatePermissionCommand("sh -c 'git push'", policy).decision).toBe("ask");
  });

  it("respects allowlisted release actions", () => {
    const policy = { mode: "auto_safe" as const, allow: ["git.push" as const] };
    expect(evaluatePermissionCommand("git push origin main", policy).decision).toBe("allow");
    expect(evaluatePermissionCommand("npm publish", policy).decision).toBe("reject");
  });

  it("asks human for non-blocked commands in supervised mode", () => {
    const policy = { mode: "supervised" as const, allow: [] };
    expect(evaluatePermissionCommand("pnpm test", policy).decision).toBe("ask");
    expect(evaluatePermissionCommand("git push", policy).decision).toBe("reject");
  });
});

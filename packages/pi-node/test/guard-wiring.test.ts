import { describe, expect, it } from "vitest";
import type { ExtensionAPI, ExtensionFactory } from "@earendil-works/pi-coding-agent";
import { withGuardExtension } from "../src/harness.js";

describe("guard composition", () => {
  it("registers the guard before the wrapped factory", async () => {
    const order: string[] = [];
    const inner: ExtensionFactory = (pi) => {
      pi.on("input", () => undefined);
    };
    const pi = {
      on(event: string) {
        order.push(event);
        return () => undefined;
      },
    };

    const factory = withGuardExtension(inner, {
      mode: "active",
      allow: [],
    });
    await factory(pi as unknown as ExtensionAPI);

    expect(order).toEqual(["tool_call", "input"]);
  });
});

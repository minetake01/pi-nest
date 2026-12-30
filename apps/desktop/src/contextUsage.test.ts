import assert from "node:assert/strict";
import { test } from "node:test";
import {
  BAR_WIDTH,
  barLayout,
  itemName,
  itemShade,
  shareOf,
  shownParts,
  spread,
  tokenCount,
  usedPercent,
  type ContextUsage,
} from "./contextUsage.ts";

const usage = (tokens: number, window: number): ContextUsage => ({ tokens, window, groups: [] });

test("token counts are short", () => {
  for (const [value, want] of [
    [0, "0"],
    [999, "999"],
    [2000, "2K"],
    [11_300, "11.3K"],
    [437_200, "437K"],
    [999_499, "999K"],
    [999_500, "1M"],
    [1_048_576, "1M"],
    [1_250_000, "1.3M"],
  ] as const) {
    assert.equal(tokenCount(value), want);
  }
});

test("the share is of the window, and unknown without one", () => {
  assert.equal(usedPercent(usage(437_000, 1_000_000)), 44);
  assert.equal(usedPercent(usage(300, 200)), 150);
  assert.equal(usedPercent(usage(300, 0)), null);
});

test("a part that is there never shows as nothing", () => {
  assert.equal(shareOf(1_000_000, 416_000), "41.6%");
  assert.equal(shareOf(1_000_000, 500), "0.1%");
  assert.equal(shareOf(1_000_000, 499), "<0.1%");
  assert.equal(shareOf(1_000_000, 0), "0.0%");
});

test("what is small still gets the least, at the cost of the others", () => {
  assert.deepEqual(spread([1, 3], 100, 2), [25, 75]);
  assert.deepEqual(spread([1, 9999], 100, 2), [2, 98]);
  assert.deepEqual(spread([1, 1, 499_999, 499_999], 104, 2), [2, 2, 50, 50]);
  assert.deepEqual(spread([], 100, 2), []);
});

test("the bar is filled by its groups and what is free, closed and opened", () => {
  const groups = [
    { kind: "system", tokens: 10, items: [] },
    { kind: "summary", tokens: 0, items: [] },
    { kind: "agent", tokens: 490, items: [] },
  ];
  const ends = (window: number, open: string) => {
    const layout = barLayout({ tokens: 500, window, groups }, open);
    const places = Object.values(layout);
    places.forEach((place, index) => {
      if (index > 0) assert.ok(Math.abs(places[index - 1].start + places[index - 1].width + 1 - place.start) < 1e-9);
    });
    assert.ok(Math.abs(places.at(-1)!.start + places.at(-1)!.width - BAR_WIDTH) < 1e-9);
    return layout;
  };
  assert.deepEqual(Object.keys(ends(1000, "")), ["system", "agent", "free"]);
  assert.deepEqual(Object.keys(ends(400, "")), ["system", "agent"]);
  assert.deepEqual(ends(1000, "agent"), {
    system: { start: 0, width: 4 },
    agent: { start: 5, width: BAR_WIDTH - 11 },
    free: { start: BAR_WIDTH - 5, width: 5 },
  });
});

test("an instruction file is named with its folder, and what is unknown by what is there", () => {
  assert.equal(itemName({ kind: "instructions", name: "I:\\Develop\\pi-nest\\AGENTS.md", tokens: 1 }), "pi-nest/AGENTS.md");
  assert.equal(itemName({ kind: "instructions", name: "/AGENTS.md", tokens: 1 }), "AGENTS.md");
  assert.equal(itemName({ kind: "mcp", name: "github", tokens: 1 }), "MCP: github");
  assert.equal(itemName({ kind: "tool", name: "read", tokens: 1 }), "read");
  assert.equal(itemName({ kind: "later", tokens: 1 }), "later");
});

test("a kind keeps its colour whatever else is there, and neighbours differ", () => {
  const item = (kind: string, name?: string) => ({ kind, name, tokens: 1 });
  const results = item("results");
  assert.equal(itemShade([results], results), itemShade([item("answers"), item("thinking"), results], results));
  const custom = [item("instructions", "a"), item("instructions", "b"), item("instructions", "c"), item("skills"), item("mcp", "x"), item("mcp", "y")];
  const shades = custom.map((one) => itemShade(custom, one));
  assert.ok(shades.every((shade, index) => index === 0 || shade !== shades[index - 1]), String(shades));
});

test("many tools are shown as the largest and the rest", () => {
  const tools = (count: number) => ({
    kind: "results",
    tokens: 0,
    parts: Array.from({ length: count }, (_, index) => ({ kind: "tool", name: `t${index}`, tokens: 100 - index })),
  });
  assert.equal(shownParts(tools(6)).length, 6);
  const shown = shownParts(tools(8));
  assert.equal(shown.length, 6);
  assert.deepEqual(shown[5], { kind: "others", name: "ほか 3 種類", tokens: 95 + 94 + 93 });
  assert.deepEqual(shownParts({ kind: "user", tokens: 1 }), []);
});

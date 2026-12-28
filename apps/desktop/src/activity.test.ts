import assert from "node:assert/strict";
import { test } from "node:test";
import { currentQuota, remaining, summarize, totalOf, type Activity, type Quota } from "./activity.ts";

const at = (seconds: number) => new Date(Date.UTC(2026, 0, 1) + seconds * 1000).toISOString();
let id = 0;
const call = (start: number, seconds: number, more: Record<string, unknown> = {}): Activity => ({
  event_id: String(id++),
  kind: "turn_usage",
  payload: {
    model: "direct:openai:a",
    turn: 1,
    started_at: at(start),
    duration_ms: seconds * 1000,
    first_token_ms: 1000,
    input_tokens: 100,
    cache_read_tokens: 40,
    output_tokens: 50,
    cost_usd: 0.5,
    ...more,
  },
});
const tool = (start: number, seconds: number): Activity => ({
  event_id: String(id++),
  kind: "tool_result",
  payload: { started_at: at(start), duration_ms: seconds * 1000 },
});

test("the clock runs only while a model or a tool does", () => {
  // Two tools side by side, then an hour of waiting for the person.
  const summary = summarize([call(0, 10), tool(10, 20), tool(15, 20), call(3600, 10, { turn: 2 })]);
  assert.equal(summary.modelTime, 20_000);
  assert.equal(summary.toolTime, 25_000);
  assert.deepEqual(
    summary.calls.map((item) => item.at),
    [10_000, 45_000],
  );
  assert.equal(summary.turns, 2);
});

test("speed and first token are those of the last five minutes of the clock", () => {
  const old = call(0, 11, { output_tokens: 10_000, first_token_ms: 9000 });
  const summary = summarize([
    old,
    tool(11, 290),
    call(9000, 11, { output_tokens: 100 }),
    call(9100, 6, { output_tokens: 50, first_token_ms: 3000 }),
  ]);
  assert.equal(summary.speed, (150 / 13_000) * 1000);
  assert.equal(summary.firstToken, 2000);
  assert.equal(summarize([old, tool(11, 301)]).speed, null);
});

test("a call that came in one piece has no speed", () => {
  assert.equal(summarize([call(0, 1)]).speed, null);
  assert.equal(summarize([call(0, 5, { first_token_ms: null })]).firstToken, null);
});

test("a model change is marked at the step where the new model began", () => {
  const summary = summarize([call(0, 10), call(100, 10), call(200, 10, { model: "direct:openai:b" })]);
  assert.deepEqual(summary.changes, [{ step: 2, model: "direct:openai:b" }]);
});

test("only calls with an API key cost money, and an unknown price is not zero", () => {
  const { cost } = summarize([
    call(0, 1),
    call(2, 1, { cost_usd: null }),
    call(4, 1, { model: "sidecar:openai:c", cost_usd: null }),
  ]);
  assert.deepEqual(cost, { usd: 0.5, calls: 2, unpriced: 1 });
});

test("calls beside the conversation cost money and are told apart, but take none of its time", () => {
  const beside = (start: number, purpose: string, cost_usd: number | null): Activity => ({
    event_id: String(id++),
    kind: "side_usage",
    payload: { purpose, model: "direct:openai/judge", started_at: at(start), duration_ms: 9000, cost_usd },
  });
  const summary = summarize([
    call(0, 1),
    beside(100, "approval", null),
    beside(0, "session_monitor", 0.25),
    beside(50, "session_monitor", 0.25),
  ]);
  assert.equal(summary.calls.length, 1);
  assert.equal(summary.modelTime, 1000);
  assert.deepEqual(summary.cost, { usd: 0.5, calls: 1, unpriced: 0 });
  assert.deepEqual(summary.side, [
    { purpose: "approval", cost: { usd: 0, calls: 1, unpriced: 1 } },
    { purpose: "session_monitor", cost: { usd: 0.5, calls: 2, unpriced: 0 } },
  ]);
  assert.deepEqual(totalOf([summary.cost, ...summary.side.map((part) => part.cost)]), { usd: 1, calls: 4, unpriced: 1 });
});

const quota = (account: string, windows: Quota["windows"] = []): Quota => ({ account, name: account, provider: "claude", windows });

test("the quota shown is that of the account used last", () => {
  const { calls } = summarize([call(0, 1, { account: "a" }), call(2, 1, { account: "b" }), call(4, 1, { account: "elsewhere" })]);
  assert.equal(currentQuota([quota("a"), quota("b")], calls)?.account, "b");
  assert.equal(currentQuota([quota("c")], calls), undefined);
});

test("another model's own limit does not count", () => {
  const window = (scope: string, used_percent: number) => ({ seconds: 1, scope, used_percent, resets_at: null });
  const shared = quota("a", [window("", 30), window("Opus", 90)]);
  assert.equal(remaining(shared, "claude-sonnet-5"), 70);
  assert.equal(remaining(shared, "claude-opus-5"), 10);
  assert.equal(remaining(quota("a"), "claude-opus-5"), null);
});

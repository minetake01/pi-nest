import assert from "node:assert/strict";
import { test } from "node:test";
import { review } from "./notify.ts";

const session = (session_id: string, status: "idle" | "active" | "awaiting_approval", title: string | null = null) => ({
  session_id,
  status,
  title,
});
const ask = (session_id: string, request_id: string, tool_name = "shell") => ({
  session_id,
  request_id,
  tool_name,
});

test("the first read only remembers what is there", () => {
  const first = review(null, [session("a", "active", "調べもの")], [ask("a", "r1")]);
  assert.deepEqual(first.notices, []);
  assert.deepEqual([...first.state.waiting], ["a:r1"]);
  assert.equal(first.state.statuses.get("a"), "active");
});

test("a new approval request is told, once", () => {
  const first = review(null, [session("a", "active", "調べもの")], []);
  const second = review(first.state, [session("a", "awaiting_approval", "調べもの")], [ask("a", "r1", "read")]);
  assert.deepEqual(second.notices, [{ title: "承認が求められています", body: "調べもの（read）", sessionId: "a" }]);
  const third = review(second.state, [session("a", "awaiting_approval", "調べもの")], [ask("a", "r1", "read")]);
  assert.deepEqual(third.notices, []);
});

test("a session that finished is told, whatever title it has", () => {
  const first = review(null, [session("a", "active", "調べもの"), session("b", "awaiting_approval")], []);
  const second = review(first.state, [session("a", "idle", "調べもの"), session("b", "idle")], []);
  assert.deepEqual(second.notices, [
    { title: "作業が終わりました", body: "調べもの", sessionId: "a" },
    { title: "作業が終わりました", body: "b", sessionId: "b" },
  ]);
});

test("a session seen idle, or seen first while idle, is not told", () => {
  const first = review(null, [session("a", "idle", "前の作業")], []);
  assert.deepEqual(review(first.state, [session("a", "idle", "前の作業")], []).notices, []);
  const second = review(first.state, [session("a", "idle", "前の作業"), session("b", "idle", "古い作業")], []);
  assert.deepEqual(second.notices, []);
});

test("a session that went away and came back is a new one", () => {
  const first = review(null, [session("a", "active", "調べもの")], []);
  const gone = review(first.state, [], []);
  assert.deepEqual(gone.notices, []);
  const back = review(gone.state, [session("a", "idle", "調べもの")], []);
  assert.deepEqual(back.notices, []);
});

test("approval and the end of another session are both told", () => {
  const first = review(null, [session("a", "active", "調べもの"), session("b", "active", "直しもの")], []);
  const second = review(
    first.state,
    [session("a", "awaiting_approval", "調べもの"), session("b", "idle", "直しもの")],
    [ask("a", "r1")],
  );
  assert.deepEqual(second.notices, [
    { title: "承認が求められています", body: "調べもの（shell）", sessionId: "a" },
    { title: "作業が終わりました", body: "直しもの", sessionId: "b" },
  ]);
});

import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { createReminders, review, type Notice } from "./notify.ts";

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
  assert.deepEqual(second.notices, [{ title: "承認が求められています", body: "調べもの（read）", sessionId: "a", requestId: "r1" }]);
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
    { title: "承認が求められています", body: "調べもの（shell）", sessionId: "a", requestId: "r1" },
    { title: "作業が終わりました", body: "直しもの", sessionId: "b" },
  ]);
});

const MINUTE = 60_000;
const ended: Notice = { title: "作業が終わりました", body: "調べもの", sessionId: "a" };
const asked: Notice = { title: "承認が求められています", body: "調べもの（shell）", sessionId: "a", requestId: "r1" };
const lists = (status: "idle" | "active" | "awaiting_approval", waiting: string[] = []) => ({
  waiting: new Set(waiting),
  statuses: new Map([["a", status]]),
});

/** What was told so far, each with whether nobody seemed to be there. */
function reminding(t: TestContext) {
  t.mock.timers.enable({ apis: ["setTimeout", "Date"] });
  const told: [string, boolean][] = [];
  const reminders = createReminders((notice, away) => told.push([notice.title, away]));
  return { told, reminders, pass: (minutes: number) => t.mock.timers.tick(minutes * MINUTE) };
}

test("what nobody reacts to is told again every five minutes", (t) => {
  const { told, reminders, pass } = reminding(t);
  pass(9);
  reminders.update(lists("idle"), [ended]);
  assert.deepEqual(told, [[ended.title, false]]);
  pass(4);
  assert.equal(told.length, 1);
  pass(1);
  assert.deepEqual(told.slice(1), [[ended.title, true]]);
  pass(5);
  pass(5);
  assert.equal(told.length, 4);
});

test("after ten minutes without use nobody is taken to be there", (t) => {
  const { told, reminders, pass } = reminding(t);
  pass(10);
  reminders.update(lists("idle"), [ended]);
  assert.deepEqual(told, [[ended.title, true]]);
  reminders.used();
  reminders.update(lists("idle"), [ended]);
  assert.deepEqual(told.at(-1), [ended.title, false]);
});

test("using the window ends the reminders", (t) => {
  const { told, reminders, pass } = reminding(t);
  reminders.update(lists("idle"), [ended]);
  pass(4);
  reminders.used();
  pass(60);
  assert.equal(told.length, 1);
});

test("what no longer holds is not told again", (t) => {
  const { told, reminders, pass } = reminding(t);
  reminders.update(lists("awaiting_approval", ["a:r1"]), [asked]);
  reminders.update(lists("awaiting_approval", ["a:r1"]), []);
  pass(5);
  assert.equal(told.length, 2);
  // Answered from another PC.
  reminders.update(lists("active"), []);
  pass(60);
  assert.equal(told.length, 2);
  reminders.update(lists("idle"), [ended]);
  pass(5);
  assert.equal(told.length, 4);
  // The session works again.
  reminders.update(lists("active"), []);
  pass(60);
  assert.equal(told.length, 4);
});

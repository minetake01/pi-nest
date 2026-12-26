import assert from "node:assert/strict";
import { test } from "node:test";
import { itemEvents, items, type ToolItem } from "./toolRows.ts";
import type { CanonicalEvent } from "./hub.ts";

let id = 0;
const event = (kind: string, payload: Record<string, unknown>): CanonicalEvent => ({
  event_id: `e${id++}`,
  session_id: "s",
  ts: "2026-01-01T00:00:00Z",
  actor: "agent",
  kind,
  payload,
});

const call = (callId: string) =>
  event("tool_call", { tool_call_id: callId, name: "pwsh", input: { command: "echo hi" } });
const result = (callId: string, status = "completed") =>
  event("tool_result", { tool_call_id: callId, name: "pwsh", status, text: "hi" });
const asked = (callId: string) =>
  event("permission_requested", { request_id: callId, tool_name: "pwsh", title: "echo hi", text: "echo hi" });
const allowed = (callId: string, decidedBy: string) =>
  event("permission", { request_id: callId, tool_name: "pwsh", title: "echo hi", decision: "allow", decided_by: decidedBy });

test("a call owns its ask, approval and result as one row", () => {
  const asking = asked("c1");
  const permission = allowed("c1", "user");
  const answer = result("c1");
  const rows = items([call("c1"), asking, permission, answer]);
  assert.equal(rows.length, 1);
  const row = rows[0] as ToolItem;
  assert.equal(row.request, asking);
  assert.equal(row.approval, permission);
  assert.equal(row.result, answer);
  assert.deepEqual(itemEvents(row), [row.id, asking.event_id, permission.event_id, answer.event_id]);
});

test("a refusal stays on its own while the ask belongs to the call", () => {
  const asking = asked("c1");
  const refusal = event("permission", { request_id: "c1", decision: "reject", decided_by: "user" });
  const rows = items([call("c1"), asking, refusal, result("c1", "failed")]);
  assert.equal(rows.length, 2);
  assert.equal((rows[0] as ToolItem).request, asking);
  assert.equal((rows[0] as ToolItem).approval, undefined);
  assert.equal(rows[1].kind, "event");
  assert.equal(rows[1].id, refusal.event_id);
});

test("an approval whose call is outside the loaded page still has a row", () => {
  const permission = allowed("c1", "gate");
  const rows = items([permission]);
  assert.deepEqual(rows.map((row) => row.id), [permission.event_id]);
});

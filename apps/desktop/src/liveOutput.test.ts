import assert from "node:assert/strict";
import { test } from "node:test";
import { shownOutput, withPiece, type LiveOutputs, type OutputPiece } from "./liveOutput.ts";

const piece = (seq: number, text: string, line = "", more: Partial<OutputPiece> = {}): OutputPiece => ({
  tool_call_id: "c1",
  seq,
  text,
  line,
  ...more,
});
const after = (...pieces: OutputPiece[]) =>
  pieces.reduce<LiveOutputs>((outputs, next) => withPiece(outputs, next), new Map());

test("lines are added, and the last one is replaced", () => {
  const outputs = after(piece(1, "a\n", "10%", { reset: true }), piece(2, "", "50%"), piece(3, "100%\nb\n"));
  assert.deepEqual(outputs.get("c1"), { seq: 3, text: "a\n100%\nb\n", line: "", ended: false });
});

test("a piece that does not follow waits for the whole", () => {
  assert.equal(after(piece(4, "late\n")).size, 0);
  const outputs = after(piece(1, "a\n", "", { reset: true }), piece(3, "c\n"), piece(1, "a\n"));
  assert.equal(outputs.get("c1")?.text, "a\n");
  assert.equal(withPiece(outputs, piece(3, "a\nb\nc\n", "", { reset: true })).get("c1")?.text, "a\nb\nc\n");
});

test("the output is shown until the call has its result and the command has ended", () => {
  const running = after(piece(1, "a\n", "", { reset: true }));
  const ended = withPiece(running, piece(2, "", "", { ended: true }));
  assert.equal(shownOutput(running.get("c1"), true)?.text, "a\n");
  assert.equal(shownOutput(ended.get("c1"), false)?.text, "a\n");
  assert.equal(shownOutput(ended.get("c1"), true), undefined);
});

test("only the end of a long output is kept, from the start of a line", () => {
  const outputs = after(piece(1, "first\n", "", { reset: true }), piece(2, "0123456789\n".repeat(5000)));
  const text = outputs.get("c1")!.text;
  assert.ok(text.length <= 32 * 1024 && text.length > 32 * 1024 - 11);
  assert.ok(text.startsWith("0123456789\n"));
});

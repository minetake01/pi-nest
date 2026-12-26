import assert from "node:assert/strict";
import { test } from "node:test";
import { MAX_SECONDS, RATE, toWav } from "./recorder.ts";

test("a recording becomes a WAV file that says what it holds", () => {
  const wav = toWav([new Float32Array([0, 1]), new Float32Array([-2])]);
  const view = new DataView(wav.buffer);
  const text = (at: number) => String.fromCharCode(...wav.slice(at, at + 4));
  assert.deepEqual([text(0), text(8), text(36)], ["RIFF", "WAVE", "data"]);
  assert.equal(view.getUint32(4, true), wav.length - 8);
  assert.equal(view.getUint32(24, true), RATE);
  assert.equal(view.getUint32(40, true), 6);
  // Louder than full is cut off, not wrapped around.
  assert.deepEqual([44, 46, 48].map((at) => view.getInt16(at, true)), [0, 32767, -32767]);
});

test("the longest recording fits into one message to the Hub", () => {
  const sealed = ((MAX_SECONDS * RATE * 2 * 4) / 3) * (4 / 3);
  assert.ok(sealed < 15 * 1024 * 1024);
});

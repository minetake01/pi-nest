import assert from "node:assert/strict";
import { test } from "node:test";
import { clearDraft, readDraft, writeDraft } from "./drafts.ts";

const image = (name: string) => ({ name, mime_type: "image/png", data: "AA==", size: 1 });

test("each session keeps its own draft", () => {
  writeDraft("a", { text: "a への指示", images: [] });
  writeDraft("b", { text: "b への指示", images: [image("shot.png")] });
  assert.deepEqual(readDraft("a"), { text: "a への指示", images: [] });
  assert.deepEqual(readDraft("b").images.map((item) => item.name), ["shot.png"]);
  assert.deepEqual(readDraft("untouched"), { text: "", images: [] });
});

test("the session not created yet has a draft of its own", () => {
  writeDraft(null, { text: "まだ送らない指示", images: [] });
  writeDraft("named", { text: "セッションの指示", images: [] });
  assert.equal(readDraft(null).text, "まだ送らない指示");
  assert.equal(readDraft("").text, "まだ送らない指示");
  assert.equal(readDraft("named").text, "セッションの指示");
});

test("what is left is kept, and an emptied draft is forgotten", () => {
  writeDraft("c", { text: "送る文", images: [image("one.png")] });
  writeDraft("c", { text: "送る文", images: [image("one.png"), image("two.png")] });
  assert.deepEqual(readDraft("c").images.map((item) => item.name), ["one.png", "two.png"]);
  writeDraft("c", { text: "", images: [] });
  assert.deepEqual(readDraft("c"), { text: "", images: [] });
});

test("clearing takes the text and the attachments", () => {
  writeDraft("d", { text: "消える", images: [image("gone.png")] });
  clearDraft("d");
  assert.deepEqual(readDraft("d"), { text: "", images: [] });
});

test("what a reader gets is not the kept draft itself", () => {
  writeDraft("e", { text: "元", images: [image("kept.png")] });
  const read = readDraft("e");
  read.text = "書き換え";
  read.images.pop();
  assert.equal(readDraft("e").text, "元");
  assert.deepEqual(readDraft("e").images.map((item) => item.name), ["kept.png"]);
});

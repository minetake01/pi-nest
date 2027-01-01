import assert from "node:assert/strict";
import { test } from "node:test";
import { dateTime, duration, fileSize, reasonOf, tokenCount } from "./format.ts";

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

test("a time has tenths only while they matter", () => {
  for (const [ms, want] of [
    [0, "0秒"],
    [840, "0.8秒"],
    [9_960, "10秒"],
    [59_600, "1分0秒"],
    [2_014_000, "33分34秒"],
    [7_500_000, "2時間5分"],
  ] as const) {
    assert.equal(duration(ms), want);
  }
});

test("a date and time are of this PC's clock, each part with its zeros", () => {
  assert.equal(dateTime(new Date(2026, 11, 31, 21, 39).toISOString()), "2026-12-31 21:39");
  assert.equal(dateTime(new Date(2027, 0, 2, 3, 4, 59).toISOString()), "2027-01-02 03:04");
});

test("a download is counted in megabytes until it is a gigabyte", () => {
  assert.equal(fileSize(12_400_000), "12MB");
  assert.equal(fileSize(2_165_035_232), "2.2GB");
});

test("a failure says its reason without the name of its class", () => {
  assert.equal(reasonOf(new Error("つながりません")), "つながりません");
  assert.equal(reasonOf("つながりません"), "つながりません");
});

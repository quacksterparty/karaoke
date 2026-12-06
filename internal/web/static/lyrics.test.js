import test from "node:test";
import assert from "node:assert/strict";
import { activeIndex, blocks, followPosition, gapRing, manualSlice, windowSlice, wordStates, wordUnits } from "./lyrics.js";

const line = (start, end, text, extra = {}) => ({ start, end, text, ...extra });

test("blocks keeps order and groups overlapping vocal lines", () => {
  const b = blocks([
    line(16, 18, "lead", { group: 1 }),
    line(8, 13, "first"),
    line(16.2, 18, "backing", { group: 1 }),
  ]);
  assert.equal(b.length, 2);
  assert.equal(b[0].start, 8);
  assert.deepEqual(b[1].lines.map((l) => l.text), ["lead", "backing"]);
  assert.equal(b[1].start, 16);
});

test("activeIndex picks the last started block and -1 before the first", () => {
  const b = blocks([line(8, 13, "a"), line(13, 16, "b")]);
  assert.equal(activeIndex(b, 0), -1);
  assert.equal(activeIndex(b, 8), 0);
  assert.equal(activeIndex(b, 12.99), 0);
  assert.equal(activeIndex(b, 13), 1);
  assert.equal(activeIndex(b, 99), 1);
});

test("intro shows a ring and counts whole seconds", () => {
  const b = blocks([line(8, 13, "a")]);
  const ring = gapRing(b, 3);
  assert.ok(ring);
  assert.equal(ring.from, 0);
  assert.equal(ring.to, 8);
  assert.equal(ring.remaining, 5);
  assert.ok(Math.abs(ring.progress - 3 / 8) < 1e-9);
});

test("a known gap of two seconds or more shows the ring", () => {
  const b = blocks([line(10, 14, "a"), line(20, 24, "b")]);
  const ring = gapRing(b, 17);
  assert.ok(ring);
  assert.equal(ring.from, 14);
  assert.equal(ring.to, 20);
  assert.equal(ring.remaining, 3);
  // Short gaps keep a steady preview instead of flashing a ring.
  const short = blocks([line(10, 14, "a"), line(15, 20, "b")]);
  assert.equal(gapRing(short, 14.5), null);
});

test("no ring without a known end, during a line, or in the outro", () => {
  const unknownEnd = blocks([line(10, 0, "a"), line(20, 30, "b")]);
  assert.equal(gapRing(unknownEnd, 15), null);
  const b = blocks([line(10, 14, "a"), line(20, 30, "b")]);
  assert.equal(gapRing(b, 11), null);
  assert.equal(gapRing(b, 35), null);
});

test("word timing marks sung words and the current one", () => {
  const words = wordStates(
    { words: [{ start: 1, end: 2, text: "one " }, { start: 2, end: 3, text: "two " }, { start: 3, end: 4, text: "three" }] },
    2.5,
  );
  assert.deepEqual(words.map((w) => w.sung), [true, true, false]);
  assert.deepEqual(words.map((w) => w.current), [false, true, false]);
  assert.equal(words[0].text, "one ");
});

test("syllable pieces of one word stay in one span", () => {
  const units = wordUnits([
    { start: 1, end: 1.2, text: "fl" },
    { start: 1.2, end: 1.5, text: "ood " },
    { start: 1.5, end: 1.8, text: "the " },
    { start: 1.8, end: 2, text: "l" },
    { start: 2, end: 2.2, text: "ine" },
  ]);
  assert.deepEqual(units.map((u) => u.text), ["flood ", "the ", "line"]);
  assert.equal(units[0].start, 1);
  assert.equal(units[2].end, 2.2);
  // Word highlighting stays at word granularity.
  const states = wordStates({ words: [{ start: 1, text: "fl" }, { start: 1, text: "ood " }] }, 1);
  assert.equal(states.length, 1);
  assert.equal(states[0].sung, true);
});

test("the stage clock never runs backwards on poll jitter", () => {
  assert.equal(followPosition(10, 9.8), 10);
  assert.equal(followPosition(10, 10.4), 10.4);
  assert.equal(followPosition(10, 7), 7); // a real seek is followed
  assert.equal(followPosition(10, Number.NaN), 10);
});

test("windows keep the active block centered and stop at the edges", () => {
  const b = blocks([line(1, 2, "a"), line(3, 4, "b"), line(5, 6, "c")]);
  assert.deepEqual(windowSlice(b, 1), { previous: 0, active: 1, next: 2 });
  assert.deepEqual(windowSlice(b, 0), { previous: -1, active: 0, next: 1 });
  assert.deepEqual(windowSlice(b, 2), { previous: 1, active: 2, next: -1 });
});

test("manual lyrics start on line 1 and clamp at both ends", () => {
  assert.deepEqual(manualSlice(["a", "b"], 0), { previous: -1, active: 0, next: 1 });
  assert.deepEqual(manualSlice(["a", "b"], 99), { previous: 0, active: 1, next: -1 });
  assert.deepEqual(manualSlice([], 0), { previous: -1, active: -1, next: -1 });
});

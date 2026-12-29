// Ported case for case from internal/web/static/lyrics.test.js: the same nine
// assertions, driven by explicit times.

import { describe, expect, it } from "vitest";
import type { Line, Word } from "../lib/lyric-types.js";
import {
  activeIndex,
  blocks,
  followPosition,
  gapRing,
  manualSlice,
  textWidth,
  wordStates,
  wordUnits,
} from "./lyrics";
import type { Ring } from "./lyrics";

const line = (start: number, end: number, text: string, extra: Partial<Line> = {}): Line => ({
  start,
  end,
  text,
  ...extra,
});

function ringOrThrow(ring: Ring | null): Ring {
  if (!ring) throw new Error("expected a countdown ring");
  return ring;
}

describe("lyrics timing", () => {
  it("blocks keeps order and groups overlapping vocal lines", () => {
    const b = blocks([
      line(16, 18, "lead", { group: 1 }),
      line(8, 13, "first"),
      line(16.2, 18, "backing", { group: 1 }),
    ]);
    expect(b.length).toBe(2);
    expect(b[0]?.start).toBe(8);
    expect(b[1]?.lines.map((l) => l.text)).toEqual(["lead", "backing"]);
    expect(b[1]?.start).toBe(16);
  });

  it("activeIndex picks the last started block and -1 before the first", () => {
    const b = blocks([line(8, 13, "a"), line(13, 16, "b")]);
    expect(activeIndex(b, 0)).toBe(-1);
    expect(activeIndex(b, 8)).toBe(0);
    expect(activeIndex(b, 12.99)).toBe(0);
    expect(activeIndex(b, 13)).toBe(1);
    expect(activeIndex(b, 99)).toBe(1);
  });

  it("intro shows a ring and counts whole seconds", () => {
    const b = blocks([line(8, 13, "a")]);
    const ring = ringOrThrow(gapRing(b, 3));
    expect(ring.from).toBe(0);
    expect(ring.to).toBe(8);
    expect(ring.remaining).toBe(5);
    expect(Math.abs(ring.progress - 3 / 8) < 1e-9).toBe(true);
  });

  it("a known gap of two seconds or more shows the ring", () => {
    const b = blocks([line(10, 14, "a"), line(20, 24, "b")]);
    const ring = ringOrThrow(gapRing(b, 17));
    expect(ring.from).toBe(14);
    expect(ring.to).toBe(20);
    expect(ring.remaining).toBe(3);
    // Short gaps keep a steady preview instead of flashing a ring.
    const short = blocks([line(10, 14, "a"), line(15, 20, "b")]);
    expect(gapRing(short, 14.5)).toBeNull();
  });

  it("no ring without a known end, during a line, or in the outro", () => {
    const unknownEnd = blocks([line(10, 0, "a"), line(20, 30, "b")]);
    expect(gapRing(unknownEnd, 15)).toBeNull();
    const b = blocks([line(10, 14, "a"), line(20, 30, "b")]);
    expect(gapRing(b, 11)).toBeNull();
    expect(gapRing(b, 35)).toBeNull();
  });

  it("word timing marks sung words and the current one", () => {
    const words: Word[] = [
      { start: 1, end: 2, text: "one " },
      { start: 2, end: 3, text: "two " },
      { start: 3, end: 4, text: "three" },
    ];
    const states = wordStates({ start: 1, end: 4, text: "one two three", words }, 2.5);
    expect(states.map((w) => w.sung)).toEqual([true, true, false]);
    expect(states.map((w) => w.current)).toEqual([false, true, false]);
    expect(states[0]?.text).toBe("one ");
  });

  it("syllable pieces of one word stay in one span", () => {
    const units = wordUnits([
      { start: 1, end: 1.2, text: "fl" },
      { start: 1.2, end: 1.5, text: "ood " },
      { start: 1.5, end: 1.8, text: "the " },
      { start: 1.8, end: 2, text: "l" },
      { start: 2, end: 2.2, text: "ine" },
    ]);
    expect(units.map((u) => u.text)).toEqual(["flood ", "the ", "line"]);
    expect(units[0]?.start).toBe(1);
    expect(units[2]?.end).toBe(2.2);
    // Word highlighting stays at word granularity.
    const states = wordStates(
      {
        start: 1,
        text: "flood",
        words: [
          { start: 1, text: "fl" },
          { start: 1, text: "ood " },
        ],
      },
      1,
    );
    expect(states.length).toBe(1);
    expect(states[0]?.sung).toBe(true);
  });

  it("the stage clock never runs backwards on poll jitter", () => {
    expect(followPosition(10, 9.8)).toBe(10);
    expect(followPosition(10, 10.4)).toBe(10.4);
    expect(followPosition(10, 7)).toBe(7); // a real seek is followed
    expect(followPosition(10, Number.NaN)).toBe(10);
  });

  it("manual lyrics start on line 1 and clamp at both ends", () => {
    expect(manualSlice(["a", "b"], 0)).toEqual({ previous: -1, active: 0, next: 1 });
    expect(manualSlice(["a", "b"], 99)).toEqual({ previous: 0, active: 1, next: -1 });
    expect(manualSlice([], 0)).toEqual({ previous: -1, active: -1, next: -1 });
  });
});

describe("textWidth", () => {
  it("takes the longest line of a block and counts wide letters twice", () => {
    expect(textWidth([{ text: "lead" }, { text: "(backing)" }])).toBe(9);
    expect(textWidth([{ text: "don’t stop" }])).toBe(10);
    expect(textWidth([{ text: "残酷な天使" }])).toBe(10);
    expect(textWidth([])).toBe(1);
  });
});

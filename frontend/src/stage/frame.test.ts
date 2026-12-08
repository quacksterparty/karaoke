// Ported case for case from internal/web/static/stage-frame.test.js: the
// stage's frame, driven with no DOM at all.

import { describe, expect, it } from "vitest";
import { blocks } from "./lyrics";
import { frame } from "./frame";
import type { Frame, FrameInput, RingSlotView } from "./frame";

// Two sung blocks with a five-second gap, plus the intro before them, laid out
// the way buildLyrics() appends: intro ring, block 0, gap ring, block 1.
const track = (): Pick<FrameInput, "blocks" | "childOfBlock" | "ringSlots"> => ({
  blocks: blocks([
    {
      start: 12,
      end: 15,
      text: "You can dance",
      words: [
        { start: 12, end: 12.5, text: "You" },
        { start: 12.5, end: 13, text: " can" },
        { start: 13, end: 13.5, text: " dance" },
      ],
    },
    { start: 20, end: 22, text: "you can jive" },
  ]),
  childOfBlock: [1, 3],
  ringSlots: [
    { child: 0, from: 0, to: 12, visibleFrom: 0, blockIndex: -1 },
    { child: 2, from: 15, to: 20, visibleFrom: 12, blockIndex: 0 },
  ],
});

const input = (t: number, extra: Partial<FrameInput> = {}): FrameInput => ({
  t,
  ...track(),
  manualLines: [],
  cursor: 0,
  duration: 231,
  playing: true,
  partyState: "running",
  credit: "",
  ...extra,
});

function slotOf(f: Frame, i: number): RingSlotView {
  const slot = f.ring.slots[i];
  if (!slot) throw new Error(`expected ring slot ${i}`);
  return slot;
}

describe("stage frame", () => {
  it("the active line changes on its own start time, not early", () => {
    expect(frame(input(11.99)).index, "still on the intro ring").toBe(0);
    expect(frame(input(12)).index, "the first line starts at 12").toBe(1);
    expect(frame(input(19.99)).index, "the gap ring holds until 20").toBe(2);
    expect(frame(input(20)).index).toBe(3);
  });

  it("the highlight never lands on a line that has not started", () => {
    // activeIndex is the last block that has started: t is compared to start,
    // so a fraction of a second early must not move the highlight.
    const f = frame(input(11.999));
    expect(f.words).toBeNull();
  });

  it("the intro ring counts down and the track centres it", () => {
    const f = frame(input(5));
    expect(f.index).toBe(0);
    expect(f.ring.active).toBe(0);
    const slot = slotOf(f, 0);
    expect(slot.hidden).toBe(false);
    expect(slot.off).toBe(false);
    expect(slot.percent).toBe(42);
    expect(slot.count).toBe(7);
    expect(slot.held).toBe(false);
  });

  it("a vocal gap counts down, and a pause holds the ring empty", () => {
    const running = frame(input(16));
    expect(running.index).toBe(2);
    expect(running.ring.active).toBe(2);
    expect(slotOf(running, 1).percent).toBe(20);
    expect(slotOf(running, 1).count).toBe(4);
    expect(slotOf(running, 1).held).toBe(false);

    const paused = frame(input(16, { playing: false, partyState: "paused" }));
    expect(slotOf(paused, 1).held).toBe(true);
    expect(paused.progress.text).toMatch(/Paused$/);
  });

  it("no ring on the outro, and passed slots stay in the flow", () => {
    const f = frame(input(23));
    expect(f.ring.active).toBeNull();
    expect(f.index).toBe(3);
    const passed = slotOf(f, 1);
    expect(passed.hidden).toBe(false);
    expect(passed.off).toBe(true);
  });

  it("a backwards seek moves the highlight back", () => {
    // The frame is stateless: monotonic clock smoothing is followPosition's job,
    // tested in state.test.ts.
    expect(frame(input(21)).index).toBe(3);
    expect(frame(input(13)).index).toBe(1);
  });

  it("words are marked sung by their own start time", () => {
    expect(frame(input(12.6)).words).toEqual({ block: 0, rows: [[true, true, false]] });
    expect(frame(input(13.5)).words).toEqual({ block: 0, rows: [[true, true, true]] });
    expect(frame(input(20.5)).words).toEqual({ block: 1, rows: [[]] });
  });

  it("plain lyrics follow the cursor and never show a ring", () => {
    const manual = (cursor: number): Frame =>
      frame(
        input(3, {
          blocks: [],
          manualLines: ["first", "second", "third"],
          childOfBlock: [0, 1, 2],
          ringSlots: [],
          cursor,
        }),
      );
    expect(manual(1).index).toBe(1);
    expect(manual(1).words).toBeNull();
    expect(manual(1).ring.active).toBeNull();
    const clamped = manual(99);
    expect(clamped.index).toBe(2);
  });

  it("no lyrics at all: nothing is active and nothing throws", () => {
    const f = frame(
      input(4, { blocks: [], childOfBlock: [], ringSlots: [], manualLines: [] }),
    );
    expect(f.index).toBe(-1);
    expect(f.words).toBeNull();
    expect(f.ring.active).toBeNull();
    expect(f.ring.slots).toEqual([]);
  });

  it("the footer clock names why it is standing still", () => {
    expect(frame(input(60)).progress.text, "playing shows no label").toBe("1:00 / 3:51");
    expect(frame(input(60, { playing: false, partyState: "paused" })).progress.text).toBe(
      "1:00 / 3:51  ·  Paused",
    );
    expect(frame(input(60, { playing: false, partyState: "running" })).progress.text).toBe(
      "1:00 / 3:51  ·  Buffering…",
    );
    expect(frame(input(60, { credit: "lrclib" })).progress.text).toBe("1:00 / 3:51 · lrclib");
    expect(frame(input(10, { duration: 0 })).progress.text, "no duration yet: no total").toBe(
      "0:10",
    );
  });

  it("progress reaches 100% at the end and never past it", () => {
    const end = frame(input(231));
    expect(end.progress.pct).toBe(100);
    expect(end.progress.valueNow).toBe(100);
  });
});

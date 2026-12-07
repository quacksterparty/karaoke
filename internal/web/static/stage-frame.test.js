import test from "node:test";
import assert from "node:assert/strict";
import { blocks } from "./lyrics.js";
import { frame } from "./stage-frame.js";

// The stage's frame, driven with no DOM at all: the five things that used to
// need a person watching the room display.

// Two sung blocks with a five-second gap, plus the intro before them, laid out
// the way buildLyrics() appends: intro ring, block 0, gap ring, block 1.
const track = () => ({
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

const input = (t, extra = {}) => ({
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

test("the active line changes on its own start time, not early", () => {
  assert.equal(frame(input(11.99)).index, 0, "still on the intro ring");
  assert.equal(frame(input(12)).index, 1, "the first line starts at 12");
  assert.equal(frame(input(19.99)).index, 2, "the gap ring holds until 20");
  assert.equal(frame(input(20)).index, 3);
});

test("the highlight never lands on a line that has not started", () => {
  // activeIndex is the last block that has started: t is compared to start,
  // so a fraction of a second early must not move the highlight.
  const f = frame(input(11.999));
  assert.equal(f.words, null, "no block is active during the intro");
});

test("the intro ring counts down and the track centres it", () => {
  const f = frame(input(5));
  assert.equal(f.index, 0, "the ring's child is centred like a lyric");
  assert.equal(f.ring.active, 0);
  const slot = f.ring.slots[0];
  assert.equal(slot.hidden, false);
  assert.equal(slot.off, false);
  assert.equal(slot.percent, 42, "5 of 12 seconds");
  assert.equal(slot.count, 7);
  assert.equal(slot.held, false);
});

test("a vocal gap counts down, and a pause holds the ring empty", () => {
  const running = frame(input(16));
  assert.equal(running.index, 2);
  assert.equal(running.ring.active, 2);
  assert.equal(running.ring.slots[1].percent, 20, "1 of 5 seconds");
  assert.equal(running.ring.slots[1].count, 4);
  assert.equal(running.ring.slots[1].held, false);

  const paused = frame(input(16, { playing: false, partyState: "paused" }));
  assert.equal(paused.ring.slots[1].held, true, "a paused gap shows an empty ring");
  assert.match(paused.progress.text, /Paused$/);
});

test("no ring on the outro, and passed slots stay in the flow", () => {
  const f = frame(input(23));
  assert.equal(f.ring.active, null, "the last line has no countdown after it");
  assert.equal(f.index, 3, "the track centres the last line");
  const passed = f.ring.slots[1];
  assert.equal(passed.hidden, false, "still in the flow, or lines above would shift");
  assert.equal(passed.off, true, "but invisible");
});

test("a backwards seek moves the highlight back", () => {
  // The frame is stateless: monotonic clock smoothing is followPosition's job,
  // tested in stage-state.test.js.
  assert.equal(frame(input(21)).index, 3);
  assert.equal(frame(input(13)).index, 1);
});

test("words are marked sung by their own start time", () => {
  assert.deepEqual(frame(input(12.6)).words, {
    block: 0,
    rows: [[true, true, false]],
  });
  assert.deepEqual(frame(input(13.5)).words, { block: 0, rows: [[true, true, true]] });
  assert.deepEqual(frame(input(20.5)).words, { block: 1, rows: [[]] }, "untimed line");
});

test("plain lyrics follow the cursor and never show a ring", () => {
  const manual = (cursor) =>
    frame(
      input(3, {
        blocks: [],
        manualLines: ["first", "second", "third"],
        childOfBlock: [0, 1, 2],
        ringSlots: [],
        cursor,
      }),
    );
  assert.equal(manual(1).index, 1);
  assert.equal(manual(1).words, null, "plain lines have no words to mark");
  assert.equal(manual(1).ring.active, null);
  const clamped = manual(99);
  assert.equal(clamped.index, 2, "a cursor past the end clamps to the last line");
});

test("no lyrics at all: nothing is active and nothing throws", () => {
  const f = frame(
    input(4, { blocks: [], childOfBlock: [], ringSlots: [], manualLines: [] }),
  );
  assert.equal(f.index, -1);
  assert.equal(f.words, null);
  assert.equal(f.ring.active, null);
  assert.deepEqual(f.ring.slots, []);
});

test("the footer clock names why it is standing still", () => {
  assert.equal(
    frame(input(60)).progress.text,
    "1:00 / 3:51",
    "playing shows no label",
  );
  assert.equal(
    frame(input(60, { playing: false, partyState: "paused" })).progress.text,
    "1:00 / 3:51  ·  Paused",
  );
  assert.equal(
    frame(input(60, { playing: false, partyState: "running" })).progress.text,
    "1:00 / 3:51  ·  Buffering…",
  );
  assert.equal(
    frame(input(60, { credit: "lrclib" })).progress.text,
    "1:00 / 3:51 · lrclib",
  );
  assert.equal(
    frame(input(10, { duration: 0 })).progress.text,
    "0:10",
    "no duration yet: no total",
  );
});

test("progress reaches 100% at the end and never past it", () => {
  const end = frame(input(231));
  assert.equal(end.progress.pct, 100);
  assert.equal(end.progress.valueNow, 100);
});

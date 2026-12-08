// The track slot layout: intro and gap countdowns, grouped lyric rows, plain
// lines and the placeholder message. Ported from buildLyrics in
// internal/web/static/stage-track.js, which decided all of this while building
// DOM; here it is data, so the 2 s thresholds are pinned exactly.

import { describe, expect, it } from "vitest";
import type { Payload } from "../lib/lyric-types.js";
import { layoutTrack } from "./track";

function timed(start: number, end: number, text: string, group?: number) {
  return group === undefined ? { start, end, text } : { start, end, text, group };
}

describe("track layout", () => {
  it("no lyric lines shows the lookup message, not an empty track", () => {
    const layout = layoutTrack({ status: "looking_up" });
    expect(layout.slots).toEqual([{ kind: "placeholder", key: "0", child: 0, text: "Looking up lyrics…" }]);
    expect(layout.blocks).toEqual([]);
    expect(layout.ringSlots).toEqual([]);
  });

  it("each status keeps its own message and instrumental is not a lookup", () => {
    expect(layoutTrack({ status: "instrumental" }).slots[0]).toMatchObject({ text: "Instrumental" });
    expect(layoutTrack({ status: "not_found" }).slots[0]).toMatchObject({
      text: "No lyrics for this one. Sing it from memory.",
    });
    expect(layoutTrack({ status: "lookup_failed" }).slots[0]).toMatchObject({ text: "Lyrics lookup failed." });
    expect(layoutTrack(null).slots[0]).toMatchObject({ text: "…" });
  });

  it("a timed intro of two seconds or more gets a countdown slot first", () => {
    const layout = layoutTrack({ status: "timed", lines: [timed(4, 6, "first")] });
    expect(layout.slots.map((slot) => slot.kind)).toEqual(["ring", "block"]);
    expect(layout.ringSlots).toEqual([{ child: 0, from: 0, to: 4, visibleFrom: 0, blockIndex: -1 }]);
    // The block still gets its own index: the ring is a track child, not a block.
    expect(layout.childOfBlock).toEqual([1]);
  });

  it("a shorter intro keeps a steady preview", () => {
    const layout = layoutTrack({ status: "timed", lines: [timed(1.9, 6, "first")] });
    expect(layout.slots.map((slot) => slot.kind)).toEqual(["block"]);
    expect(layout.ringSlots).toEqual([]);
  });

  it("a known vocal gap of two seconds or more gets a slot after its line", () => {
    const layout = layoutTrack({
      status: "timed",
      lines: [timed(1, 5, "one"), timed(9, 12, "two")],
    });
    expect(layout.slots.map((slot) => slot.kind)).toEqual(["block", "ring", "block"]);
    expect(layout.ringSlots).toEqual([{ child: 1, from: 5, to: 9, visibleFrom: 1, blockIndex: 0 }]);
    expect(layout.childOfBlock).toEqual([0, 2]);
  });

  it("a short gap or an unknown end never invents a countdown", () => {
    const short = layoutTrack({ status: "timed", lines: [timed(1, 5, "one"), timed(6.5, 9, "two")] });
    expect(short.ringSlots).toEqual([]);
    const unknown = layoutTrack({ status: "timed", lines: [{ start: 1, text: "one" }, timed(9, 12, "two")] });
    expect(unknown.ringSlots).toEqual([]);
  });

  it("the last line has no outro ring", () => {
    const layout = layoutTrack({ status: "timed", lines: [timed(1, 200, "the end")] });
    expect(layout.slots.map((slot) => slot.kind)).toEqual(["block"]);
  });

  it("lines sung together are one block with one track child", () => {
    const layout = layoutTrack({
      status: "timed",
      lines: [timed(2, 5, "lead", 3), timed(2, 5, "backing", 3), timed(8, 10, "next")],
    });
    expect(layout.blocks.length).toBe(2);
    const block = layout.slots[1];
    expect(block?.kind).toBe("block");
    expect(block !== undefined && block.kind === "block" ? block.lines.map((line) => line.text) : []).toEqual([
      "lead",
      "backing",
    ]);
    // Intro ring, the grouped block, its countdown, then the last block.
    expect(layout.slots.map((slot) => slot.kind)).toEqual(["ring", "block", "ring", "block"]);
    expect(layout.childOfBlock).toEqual([1, 3]);
  });

  it("plain lyrics become one line per non-empty row", () => {
    const layout = layoutTrack({ status: "plain_only", plain: "one\n\n two \n" });
    expect(layout.manualLines).toEqual(["one", " two "]);
    expect(layout.slots).toEqual([
      { kind: "line", key: "0", child: 0, index: 0, text: "one" },
      { kind: "line", key: "1", child: 1, index: 1, text: " two " },
    ]);
    expect(layout.childOfBlock).toEqual([0, 1]);
  });

  it("keys are the track child index, so an unchanged poll keeps every node", () => {
    const lyrics: Payload = { status: "timed", lines: [timed(4, 6, "one"), timed(9, 12, "two")] };
    const first = layoutTrack(lyrics);
    const again = layoutTrack(lyrics);
    expect(again.slots.map((slot) => slot.key)).toEqual(first.slots.map((slot) => slot.key));
    again.slots.forEach((slot, index) => expect(slot.child).toBe(index));
  });
});

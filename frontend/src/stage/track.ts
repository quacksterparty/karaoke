// The lyric track's slots: what the page renders after a song or lyric change.
// Pure data, so the layout rules (intro and gap countdowns, grouped rows, plain
// lines) are testable without a DOM; paint.ts only moves what this describes.
//
// Ported from buildLyrics in internal/web/static/stage-track.js, with the slot
// list made explicit so the component can key its nodes by child index.

import type { Line, Payload } from "../lib/lyric-types.js";
import type { RingSlot } from "./frame.js";
import { blocks } from "./lyrics.js";
import type { Block } from "./lyrics.js";

/** A countdown shows from the start of the line before it, so it slides in. */
const RING_MIN_GAP = 2;
/** Shorter intros keep a steady preview: a ring under this reads as noise. */
const INTRO_RING_MIN = 2;

export type Slot =
  | { kind: "ring"; key: string; child: number; ringIndex: number }
  | { kind: "block"; key: string; child: number; index: number; lines: Line[] }
  | { kind: "line"; key: string; child: number; index: number; text: string }
  | { kind: "placeholder"; key: string; child: number; text: string };

export interface TrackLayout {
  blocks: Block[];
  manualLines: string[];
  /** Track child index per lyric block. */
  childOfBlock: number[];
  ringSlots: RingSlot[];
  /** Every child of the track in order, with the key its node keeps. */
  slots: Slot[];
}

/** layoutTrack places one song's lyric blocks and countdown slots. */
export function layoutTrack(lyrics: Payload | null | undefined): TrackLayout {
  const blockList = blocks(lyrics?.lines ?? []);
  const manualLines =
    lyrics?.status === "plain_only"
      ? String(lyrics.plain ?? "")
          .split("\n")
          .filter((line) => line.trim() !== "")
      : [];
  const layout: TrackLayout = { blocks: blockList, manualLines, childOfBlock: [], ringSlots: [], slots: [] };
  if (manualLines.length > 0) {
    manualLines.forEach((text, index) => {
      layout.childOfBlock[index] = layout.slots.length;
      layout.slots.push({ kind: "line", key: String(layout.slots.length), child: layout.slots.length, index, text });
    });
    return layout;
  }
  if (blockList.length === 0) {
    const text = placeholderText(lyrics);
    layout.slots.push({ kind: "placeholder", key: "0", child: 0, text });
    return layout;
  }
  const first = blockList[0];
  if (first !== undefined && first.start >= INTRO_RING_MIN) {
    pushRing(layout, 0, first.start, 0, -1);
  }
  blockList.forEach((block, index) => {
    layout.childOfBlock[index] = layout.slots.length;
    layout.slots.push({
      kind: "block",
      key: String(layout.slots.length),
      child: layout.slots.length,
      index,
      lines: block.lines,
    });
    const next = blockList[index + 1];
    if (next !== undefined && block.end > 0 && next.start - block.end >= RING_MIN_GAP) {
      // Visible from the line before it, so the room sees the countdown arrive.
      pushRing(layout, block.end, next.start, block.start, index);
    }
  });
  return layout;
}

function pushRing(layout: TrackLayout, from: number, to: number, visibleFrom: number, blockIndex: number): void {
  const child = layout.slots.length;
  const slot: RingSlot = { child, from, to, visibleFrom, blockIndex };
  layout.slots.push({
    kind: "ring",
    key: String(child),
    child,
    ringIndex: layout.ringSlots.length,
  });
  layout.ringSlots.push(slot);
}

/** placeholderText is the one message a song with no lyric lines shows. */
export function placeholderText(lyrics: Payload | null | undefined): string {
  if (!lyrics) {
    return "…";
  }
  switch (lyrics.status) {
    case "looking_up":
      return "Looking up lyrics…";
    case "instrumental":
      return "Instrumental";
    case "not_found":
      return "No lyrics for this one. Sing it from memory.";
    case "lookup_failed":
      return "Lyrics lookup failed.";
    default:
      return "";
  }
}

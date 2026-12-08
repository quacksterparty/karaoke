// What the stage should show at one moment, as data: the active child, the
// ring's state, the sung words and the footer clock.
//
// No DOM and no module state: the caller passes the time and applies the result.
// Ported from internal/web/static/stage-frame.js.

import { activeIndex, gapRing, manualSlice, wordStates } from "./lyrics.js";
import type { Block } from "./lyrics.js";

/** RingSlot is one countdown slot as laid out in the lyric track. */
export interface RingSlot {
  child: number;
  from: number;
  to: number;
  visibleFrom: number;
  blockIndex: number;
}

export interface RingSlotView {
  hidden: boolean;
  off: boolean;
  percent: number | null;
  count: number | null;
  held: boolean | null;
}

export interface RingView {
  /** Child index of the current countdown, or null when no ring is counting. */
  active: number | null;
  slots: RingSlotView[];
}

export interface WordsView {
  block: number;
  rows: boolean[][];
}

export interface ProgressView {
  pct: number;
  valueNow: number;
  text: string;
}

export interface Frame {
  /** A child index in the track, ring slots included; -1 when nothing is active. */
  index: number;
  ring: RingView;
  words: WordsView | null;
  progress: ProgressView;
}

export interface FrameInput {
  /** Seconds into the song. */
  t: number;
  blocks: readonly Block[];
  /** Plain lyric lines, when there is no timing. */
  manualLines: readonly string[];
  /** Track child index per block. */
  childOfBlock: readonly number[];
  ringSlots: readonly RingSlot[];
  cursor: number;
  duration: number;
  playing: boolean;
  partyState: string;
  credit: string;
}

// frame decides the page for one moment. `index` is a child index in the track,
// ring slots included, so applying it needs no lookup.
export function frame(input: FrameInput): Frame {
  const t = input.t;
  const manual = input.manualLines.length > 0;
  const ring = ringView(input, manual);
  const activeBlock = manual ? -1 : activeIndex(input.blocks, t);

  let blockIndex = -1;
  let index: number;
  if (manual) {
    blockIndex = manualSlice(input.manualLines, input.cursor).active;
    index = input.childOfBlock[blockIndex] ?? -1;
  } else if (ring.active !== null) {
    // A countdown gap is centred like a lyric, so the ring's child is active.
    index = ring.active;
  } else {
    blockIndex = activeBlock;
    index = input.childOfBlock[activeBlock] ?? -1;
  }

  return {
    index,
    ring,
    words: wordsView(input, blockIndex, manual),
    progress: progressView(input, t),
  };
}

// ringView reports every slot's visibility and, when a gap is current, which
// child it is. A slot the active line has passed stays visible-but-off so the
// lines above it never shift in one frame.
function ringView(input: FrameInput, manual: boolean): RingView {
  const t = input.t;
  const gap = !manual && input.blocks.length > 0 ? gapRing(input.blocks, t) : null;
  const activeBlock = manual ? -1 : activeIndex(input.blocks, t);
  const slots: RingSlotView[] = [];
  let active: number | null = null;
  for (const entry of input.ringSlots) {
    const passed = activeBlock > entry.blockIndex;
    const upcoming = t >= entry.visibleFrom && t < entry.to;
    const current = gap !== null && entry.from === gap.from && entry.to === gap.to;
    // Not counting down yet: the whole gap shows with an empty ring.
    const before = upcoming && t < entry.from;
    slots.push({
      hidden: !(passed || upcoming),
      off: !upcoming,
      percent: before ? 0 : current ? Math.round(gap.progress * 100) : null,
      count: before ? Math.ceil(entry.to - entry.from) : current ? gap.remaining : null,
      held: before ? true : current ? !input.playing : null,
    });
    if (current) active = entry.child;
  }
  return { active, slots };
}

// wordsView is the active block's word timings, row by row. Null while a ring
// is centred or the lines are plain: there is no block to mark up.
function wordsView(input: FrameInput, blockIndex: number, manual: boolean): WordsView | null {
  if (manual || blockIndex < 0) return null;
  const block = input.blocks[blockIndex];
  if (!block) return null;
  return {
    block: blockIndex,
    rows: block.lines.map((line) => wordStates(line, input.t).map((w) => w.sung)),
  };
}

function progressView(input: FrameInput, t: number): ProgressView {
  const pct = input.duration > 0 ? Math.min(100, (t / input.duration) * 100) : 0;
  const clock =
    input.duration > 0
      ? `${clockText(t)} / ${clockText(input.duration)}`
      : clockText(t);
  return { pct, valueNow: Math.round(pct), text: `${clock}${statusSuffix(input)}` };
}

// statusSuffix names why the clock is standing still, then credits the lyrics.
function statusSuffix(input: FrameInput): string {
  const credit = input.credit ? ` · ${input.credit}` : "";
  const label = input.playing
    ? ""
    : input.partyState === "paused"
      ? "Paused"
      : input.partyState === "running"
        ? "Buffering…"
        : "";
  return `${label ? `  ·  ${label}` : ""}${credit}`;
}

function clockText(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

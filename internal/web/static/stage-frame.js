// What the stage should show at one moment, as data: the active child, the
// ring's state, the sung words and the footer clock.
//
// No DOM, no clock, no module state: the caller passes the time and applies the
// result. That is what lets node --test drive the whole frame, and it is also
// the shape any future renderer (hand-written here, or a framework) would read.

import { activeIndex, gapRing, manualSlice, wordStates } from "./lyrics.js";

/**
 * @typedef {object} FrameInput
 * @property {number} t seconds into the song
 * @property {any[]} blocks lyric blocks from lyrics.js
 * @property {string[]} manualLines plain lyric lines, when there is no timing
 * @property {number[]} childOfBlock track child index per block
 * @property {any[]} ringSlots countdown slots from stage-render.js
 * @property {number} cursor
 * @property {number} duration
 * @property {boolean} playing
 * @property {string} partyState
 * @property {string} credit
 */

// frame decides the page for one moment. `index` is a child index in the track,
// ring slots included, so applying it needs no lookup.
/** @param {FrameInput} input */
export function frame(input) {
  const t = input.t;
  const manual = input.manualLines.length > 0;
  const ring = ringView(input, manual);
  const activeBlock = manual ? -1 : activeIndex(input.blocks, t);

  let blockIndex = -1;
  let index;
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
function ringView(input, manual) {
  const t = input.t;
  const gap =
    !manual && input.blocks.length > 0 ? gapRing(input.blocks, t) : null;
  const activeBlock = manual ? -1 : activeIndex(input.blocks, t);
  const slots = [];
  let active = null;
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
function wordsView(input, blockIndex, manual) {
  if (manual || blockIndex < 0) return null;
  const block = input.blocks[blockIndex];
  if (!block) return null;
  return {
    block: blockIndex,
    rows: block.lines.map((line) =>
      wordStates(line, input.t).map((w) => w.sung),
    ),
  };
}

function progressView(input, t) {
  const pct =
    input.duration > 0 ? Math.min(100, (t / input.duration) * 100) : 0;
  const clock =
    input.duration > 0
      ? `${clockText(t)} / ${clockText(input.duration)}`
      : clockText(t);
  return { pct, valueNow: Math.round(pct), text: `${clock}${statusSuffix(input)}` };
}

// statusSuffix names why the clock is standing still, then credits the lyrics.
function statusSuffix(input) {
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

/** @param {number} seconds */
function clockText(seconds) {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

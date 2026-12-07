// The lyric track's geometry: build it once per song or lyric change, then aim
// it at the active child and ease the slide there. Every line change moves one
// existing element; nothing here rebuilds a block that is already on screen.

import { el } from "./dom.js";
import { blocks } from "./lyrics.js";
import {
  blockEl,
  markWrappingLines,
  placeholder,
  ringSlot,
  shell,
} from "./stage-render.js";

/** @typedef {import("./lyric-types.js").Payload} LyricPayload */

// The active lyric sits below the visual centre so the coming lines have room.
const ANCHOR_RATIO = 0.64;
// Easing toward the aim: a short time constant keeps the line change visibly
// animated without lagging behind the growing type.
const FOLLOW_TAU_MS = 160;
const FOLLOW_SNAP_PX = 0.4;
const FOLLOW_MAX_STEP_MS = 48;

const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

// view is the track's own state: the layout it derives from the lyrics, the DOM
// drawn into, and how far the slide has got. The payload lives in
// stage-state.js, so apply() and paint() cannot both own the same field.
export const view = {
  // layout: derived once per song or lyric change, then only moved.
  blocks: [],
  manualLines: [],
  childOfBlock: [],
  ringSlots: [],

  // paint: the DOM drawn into, the line on screen (null before the first paint)
  // and how far the slide has got.
  ui: null,
  shownIndex: null,
  layoutUntil: 0,
  currentY: null,
  targetY: 0,
  animating: false,
};

// lastFrameAt paces the follow animation; 0 means the next frame starts fresh.
let lastFrameAt = 0;

// buildLyrics lays out blocks and countdown slots once per song or lyric
// change; after that line changes move the track.
/**
 * @param {LyricPayload | null} lyrics
 * @param {ReturnType<typeof shell>} ui
 * @param {boolean} relayout
 */
export function buildLyrics(lyrics, ui, relayout) {
  const blockList = Array.isArray(lyrics && lyrics.lines) ? lyrics.lines : [];
  view.blocks = blocks(blockList);
  view.manualLines =
    lyrics && lyrics.status === "plain_only"
      ? String(lyrics.plain || "")
          .split("\n")
          .filter((l) => l.trim() !== "")
      : [];
  // A song change comes with a fresh shell, so an empty track already rebuilds.
  if (!relayout && ui.track.childElementCount > 0) return;
  ui.track.innerHTML = "";
  view.childOfBlock = [];
  view.ringSlots = [];
  view.shownIndex = null;
  if (isManual()) {
    view.manualLines.forEach((text, i) => {
      view.childOfBlock[i] = ui.track.childElementCount;
      ui.track.append(blockEl([{ text }], i));
    });
    return;
  }
  if (view.blocks.length === 0) {
    ui.track.append(el("p", "lyric-block placeholder", placeholder(lyrics)));
    return;
  }
  const first = view.blocks[0];
  if (first.start >= 2)
    view.ringSlots.push(ringSlot(ui, 0, first.start, 0, -1));
  view.blocks.forEach((block, i) => {
    view.childOfBlock[i] = ui.track.childElementCount;
    ui.track.append(blockEl(block.lines, i));
    const next = view.blocks[i + 1];
    if (next && block.end > 0 && next.start - block.end >= 2) {
      // The ring shows while the line before it is on screen, so the room sees
      // it arrive instead of it appearing out of nowhere.
      view.ringSlots.push(
        ringSlot(ui, block.end, next.start, block.start, i),
      );
    }
  });
  markWrappingLines(ui);
}

export function isManual() {
  return view.manualLines.length > 0;
}

// layout aims the track at the active child. The follow animation eases toward
// that aim, so a line change slides instead of snapping; while the type grows
// the aim keeps moving and the animation stays with it.
/** @param {number | null} index */
export function layout(index) {
  view.targetY = aimY(index);
  if (reduced || view.currentY === null) {
    view.currentY = view.targetY;
    applyY();
    return;
  }
  if (!view.animating) {
    view.animating = true;
    lastFrameAt = 0;
    requestAnimationFrame(step);
  }
}

/** @param {number | null} index */
function aimY(index) {
  if (index === null || index < 0) {
    const first = view.ui.track.children[0];
    if (!first) return view.targetY;
    // A lone placeholder message is centred; lyric lines wait at the anchor
    // because the upcoming lines need the room below.
    if (!first.classList.contains("placeholder")) {
      return (
        view.ui.viewport.clientHeight * ANCHOR_RATIO - first.offsetHeight / 2
      );
    }
    index = 0;
  }
  const node = view.ui.track.children[index];
  if (!node) return view.targetY;
  // offsetTop is measured inside the positioned track, the box a transform
  // moves, so a child's own margins are included instead of skewing the aim.
  return -(
    node.offsetTop +
    node.offsetHeight / 2 -
    view.ui.viewport.clientHeight / 2
  );
}

function applyY() {
  view.ui.track.style.transform = `translateY(${view.currentY.toFixed(2)}px)`;
}

// step eases the track toward the aim, re-aiming while the size transition runs.
/** @param {number} now */
function step(now) {
  const dt = lastFrameAt ? Math.min(FOLLOW_MAX_STEP_MS, now - lastFrameAt) : 16;
  lastFrameAt = now;
  if (performance.now() < view.layoutUntil && view.shownIndex !== null)
    view.targetY = aimY(view.shownIndex);
  const k = 1 - Math.exp(-dt / FOLLOW_TAU_MS);
  view.currentY += (view.targetY - view.currentY) * k;
  if (
    Math.abs(view.targetY - view.currentY) < FOLLOW_SNAP_PX &&
    performance.now() >= view.layoutUntil
  ) {
    view.currentY = view.targetY;
    applyY();
    view.animating = false;
    lastFrameAt = 0;
    return;
  }
  applyY();
  requestAnimationFrame(step);
}

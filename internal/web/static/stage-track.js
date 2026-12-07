// The lyric track's geometry: build it once per song or lyric change, then aim
// it at the active child and ease the slide there. Every line change moves one
// existing element; nothing here rebuilds a block that is already on screen.

import { el } from "./dom.js";
import { blocks } from "./lyrics.js";
import { blockEl, placeholder, ringSlot, shell } from "./stage-render.js";

/** @typedef {import("./lyric-types.js").Payload} LyricPayload */

// The active lyric sits below the visual centre so the coming lines have room.
const ANCHOR_RATIO = 0.64;

// view is the track's own state: the layout it derives from the lyrics and the
// DOM drawn into. The payload lives in stage-state.js, so apply() and paint()
// cannot both own the same field.
export const view = {
  // layout: derived once per song or lyric change, then only moved.
  blocks: [],
  manualLines: [],
  childOfBlock: [],
  ringSlots: [],

  // paint: the DOM drawn into, the line on screen and the aim last written.
  // currentY is null before the first paint of a song, when the track is placed
  // rather than slid into place.
  ui: null,
  shownIndex: null,
  currentY: null,
  targetY: 0,
};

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
      view.ringSlots.push(ringSlot(ui, block.end, next.start, block.start, i));
    }
  });
}

export function isManual() {
  return view.manualLines.length > 0;
}

// layout aims the track at the active child. app.css transitions the transform,
// so a line change slides instead of snapping; the first paint of a song is
// placed, because there is nothing to slide from.
/** @param {number | null} index */
export function layout(index) {
  const track = view.ui.track;
  const place = view.currentY === null;
  view.targetY = aimY(index);
  view.currentY = view.targetY;
  if (place) track.style.transition = "none";
  applyY();
  if (place) {
    void track.offsetHeight; // commit the placement before easing comes back
    track.style.transition = "";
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

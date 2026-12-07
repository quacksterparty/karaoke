// Applying the frame: the only code that writes to the lyric track. Every
// decision comes from stage-frame.js, which knows nothing about the DOM, so
// this file stays mechanical and the behaviour is tested in node.

import { frame } from "./stage-frame.js";
import { position, state } from "./stage-state.js";
import { layout, view } from "./stage-track.js";

// The active line grows while the others shrink, so the centering target moves
// for the length of that transition; the frame loop follows it. This matches
// the lyric size transition in app.css.
const SIZE_ANIMATION_MS = 360;

export function tick() {
  if (state.mode !== "track") return;
  const now = performance.now();
  const f = frame(frameInput(position(now)));
  applyRing(f.ring);
  if (f.index !== view.shownIndex) {
    applyClasses(f.index);
    view.shownIndex = f.index;
    view.layoutUntil = now + SIZE_ANIMATION_MS;
    layout(f.index);
  }
  applyWords(f.index, f.words);
  applyProgress(f.progress);
}

// frameInput gathers what the pure frame needs: the track's layout, the cursor
// and the playback clock, none of which the frame is allowed to reach for.
/** @param {number} t */
function frameInput(t) {
  return {
    t,
    blocks: view.blocks,
    manualLines: view.manualLines,
    childOfBlock: view.childOfBlock,
    ringSlots: view.ringSlots,
    cursor: state.cursor,
    duration: state.duration,
    playing: state.anchor.playing,
    partyState: state.partyState,
    credit: state.lyrics && state.lyrics.credit ? state.lyrics.credit : "",
  };
}

/** @param {{ slots: any[] }} ring */
function applyRing(ring) {
  view.ringSlots.forEach((entry, i) => {
    const slot = ring.slots[i];
    entry.slot.hidden = slot.hidden;
    entry.slot.classList.toggle("off", slot.off);
    if (slot.percent !== null)
      entry.ring.style.setProperty("--p", String(slot.percent));
    if (slot.count !== null)
      entry.ring.querySelector(".ring-count").textContent = String(slot.count);
    if (slot.held !== null) entry.ring.classList.toggle("held", slot.held);
  });
}

/** @param {number} index */
function applyClasses(index) {
  Array.prototype.forEach.call(view.ui.track.children, (node, i) => {
    node.classList.toggle("active", i === index);
    node.classList.toggle("gone", i < index);
  });
}

/**
 * @param {number} index
 * @param {{ rows: boolean[][] } | null} words
 */
function applyWords(index, words) {
  if (!words) return;
  const node = view.ui.track.children[index];
  if (!node || !node.classList.contains("lyric-block")) return;
  words.rows.forEach((sung, row) => {
    const line = node.children[row];
    if (!line) return;
    const spans = line.querySelectorAll(".word");
    sung.forEach((on, i) => {
      const span = spans[i];
      if (!span) return;
      span.classList.toggle("sung", on);
    });
  });
}

// applyProgress owns the footer's clock line: the position, the paused or
// buffering label and the lyric credit, built once so no later step rewrites it.
/** @param {{ pct: number, valueNow: number, text: string }} progress */
function applyProgress(progress) {
  const fill = view.ui.progress.querySelector(".progress-fill");
  if (fill) fill.style.width = `${progress.pct.toFixed(1)}%`;
  view.ui.progress.setAttribute("aria-valuenow", String(progress.valueNow));
  view.ui.time.textContent = progress.text;
}

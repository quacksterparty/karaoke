// The stage's frame: what changes every tick. It reads the payload state and
// the track's geometry, then toggles classes, moves the countdown ring and
// writes the footer clock. It never builds a node; stage-render.js did that.

import { activeIndex, gapRing, manualSlice, wordStates } from "./lyrics.js";
import { position, state } from "./stage-state.js";
import { isManual, layout, view } from "./stage-track.js";

// The active line grows while the others shrink, so the centering target moves
// for the length of that transition; the frame loop follows it. This matches
// the lyric size transition in app.css.
const SIZE_ANIMATION_MS = 360;

export function tick() {
  if (state.mode !== "track") return;
  const t = position(performance.now());
  const slot = paintRing(t);
  let index;
  if (isManual()) {
    index =
      view.childOfBlock[manualSlice(view.manualLines, state.cursor).active] ??
      -1;
  } else if (slot) {
    index = Array.prototype.indexOf.call(view.ui.track.children, slot);
  } else {
    index = view.childOfBlock[activeIndex(view.blocks, t)] ?? -1;
  }
  if (index !== view.shownIndex) {
    paintClasses(index);
    view.shownIndex = index;
    view.layoutUntil = performance.now() + SIZE_ANIMATION_MS;
    layout(index);
  }
  paintWords(t, index);
  paintProgress(t, state.duration, statusSuffix());
}

/** @param {number} index */
function paintClasses(index) {
  Array.prototype.forEach.call(view.ui.track.children, (node, i) => {
    node.classList.toggle("active", i === index);
    node.classList.toggle("gone", i < index);
  });
}

/**
 * @param {number} t
 * @param {number} index
 */
function paintWords(t, index) {
  if (isManual()) return;
  const node = view.ui.track.children[index];
  if (!node || !node.classList.contains("lyric-block")) return;
  const block = view.blocks[Number(node.dataset.index)];
  if (!block) return;
  const rows = node.children;
  block.lines.forEach((line, li) => {
    const row = rows[li];
    if (!row) return;
    const words = wordStates(line, t);
    if (!words.length) return;
    const spans = row.querySelectorAll(".word");
    words.forEach((w, wi) => {
      const span = spans[wi];
      if (!span) return;
      span.classList.toggle("sung", w.sung);
    });
  });
}

// paintRing previews an upcoming gap during the line before it and returns the
// slot when the gap is current, so the track centers it like a lyric.
//
// A slot that the active line has already passed stays in the flow, invisible:
// removing it would shift every line above it in one frame and break the slide.
/** @param {number} t */
function paintRing(t) {
  const ring =
    !isManual() && view.blocks.length > 0 ? gapRing(view.blocks, t) : null;
  const activeBlock = isManual() ? -1 : activeIndex(view.blocks, t);
  let activeSlot = null;
  for (const entry of view.ringSlots) {
    const passed = activeBlock > entry.blockIndex;
    const upcoming = t >= entry.visibleFrom && t < entry.to;
    entry.slot.hidden = !(passed || upcoming);
    entry.slot.classList.toggle("off", !upcoming);
    if (ring && entry.from === ring.from && entry.to === ring.to)
      activeSlot = entry;
    if (upcoming && t < entry.from) {
      // Not counting down yet: show the whole gap with an empty ring.
      entry.ring.style.setProperty("--p", "0");
      entry.ring.querySelector(".ring-count").textContent = String(
        Math.ceil(entry.to - entry.from),
      );
      entry.ring.classList.add("held");
    }
  }
  if (!activeSlot) return null;
  activeSlot.ring.style.setProperty(
    "--p",
    String(Math.round(ring.progress * 100)),
  );
  activeSlot.ring.querySelector(".ring-count").textContent = String(
    ring.remaining,
  );
  activeSlot.ring.classList.toggle("held", !state.anchor.playing);
  return activeSlot.slot;
}

// paintProgress owns the footer's clock line: the position, the paused or
// buffering label and the lyric credit, built once so no later step rewrites it.
/**
 * @param {number} t
 * @param {number} duration
 * @param {string} suffix
 */
function paintProgress(t, duration, suffix) {
  const pct = duration > 0 ? Math.min(100, (t / duration) * 100) : 0;
  const fill = view.ui.progress.querySelector(".progress-fill");
  if (fill) fill.style.width = `${pct.toFixed(1)}%`;
  view.ui.progress.setAttribute("aria-valuenow", String(Math.round(pct)));
  const clock =
    duration > 0 ? `${clockText(t)} / ${clockText(duration)}` : clockText(t);
  view.ui.time.textContent = `${clock}${suffix}`;
}

function statusSuffix() {
  const credit =
    state.lyrics && state.lyrics.credit ? ` · ${state.lyrics.credit}` : "";
  const label = state.anchor.playing
    ? ""
    : state.partyState === "paused"
      ? "Paused"
      : state.partyState === "running"
        ? "Buffering…"
        : "";
  return `${label ? `  ·  ${label}` : ""}${credit}`;
}

/** @param {number} seconds */
function clockText(seconds) {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

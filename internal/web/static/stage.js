// Stage renderer: polls /stage/state and draws what changed. The lyric track is
// one continuous element moved with a single transform — line changes are
// transforms, not rebuilds — and the countdown ring is a slot in that same
// track, so it slides in like a lyric line. All lyric text enters through
// textContent.
//
// stage-render.js builds the DOM, stage-track.js places and moves the track,
// stage-paint.js runs the 10 Hz frame, and this file decides which one runs.

import { subscribe } from "./events.js";
import { apply, state } from "./stage-state.js";
import { tick } from "./stage-paint.js";
import { idleBox, shell, songParts } from "./stage-render.js";
import { buildLyrics, layout, view } from "./stage-track.js";

/** @typedef {import("./stage-types.js").StageState} StageState */

const root = document.getElementById("stage");
const stateURL = root.dataset.stateUrl;

let pollTimer = 0;
let inflight = false;

async function poll() {
  if (inflight) return;
  inflight = true;
  let delay = 2000;
  try {
    const res = await fetch(`${stateURL}?since=${state.lyricsRevision}`, {
      cache: "no-store",
    });
    if (res.ok) {
      const payload = await res.json();
      const dirty = apply(payload, performance.now());
      if (dirty) paint(payload, dirty);
      delay = state.mode === "idle" ? 2000 : 500;
    }
  } catch {
    // keep the last frame; the next poll retries
  } finally {
    inflight = false;
    pollTimer = setTimeout(poll, delay);
  }
}

// wake refreshes now instead of waiting for the next poll.
function wake() {
  clearTimeout(pollTimer);
  poll();
}

// paint draws what apply invalidated. Between polls only tick touches the page,
// so a state refresh never rebuilds a slide that is already moving.
/**
 * @param {StageState} payload
 * @param {string[]} dirty
 */
function paint(payload, dirty) {
  if (state.mode === "idle") {
    if (dirty.includes("idle")) paintIdle(payload);
    return;
  }
  if (dirty.includes("song")) {
    view.ui = shell(root);
    view.ui.footer.hidden = false;
    view.ui.logo.hidden = false;
    view.shownIndex = null;
    view.currentY = null;
  }
  paintTrack(payload, dirty.includes("lyrics"));
}

/** @param {StageState} payload */
function paintIdle(payload) {
  view.ui = shell(root);
  view.shownIndex = null;
  view.ui.footer.hidden = true;
  view.ui.logo.hidden = true;
  // The lyric viewport fades and clips its edges for the lyric track; the join
  // screen gets the full body instead, or its title fades out at the top.
  view.ui.viewport.hidden = true;
  view.ui.body.append(idleBox(payload));
}

/**
 * @param {StageState} payload
 * @param {boolean} relayout
 */
function paintTrack(payload, relayout) {
  songParts(view.ui, payload);
  view.ui.qr.update(payload);
  buildLyrics(state.lyrics, view.ui, relayout);
  tick();
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") wake();
});
window.addEventListener("resize", () => {
  if (state.mode === "track" && !view.ui.qr.dragging()) layout(view.shownIndex);
});

view.ui = shell(root);
view.ui.footer.hidden = true;
setInterval(tick, 100);
poll();

// Push only says the revision moved; the poll stays the state source because it
// carries the playback position, and it is the fallback when the stream fails.
subscribe("stage", -1, wake);

// Applying one frame to the stage DOM: the only code that writes the lyric
// track. Every decision comes from frame.ts, which knows nothing about the DOM,
// so this adapter stays mechanical and the behaviour is tested around it.
//
// The track is one element moved by a single transform, so a line change slides
// instead of rebuilding; the countdown rings are children of that same track.

import { frame } from "./frame.js";
import type { FrameInput, ProgressView, RingView, WordsView } from "./frame.js";
import type { Stage } from "./state";
import type { TrackLayout } from "./track";

/** The active lyric sits below the visual centre so the coming lines have room. */
const ANCHOR_RATIO = 0.64;

export interface StageRefs {
  viewport: HTMLElement;
  track: HTMLElement;
  progress: HTMLElement;
  fill: HTMLElement;
  time: HTMLElement;
}

export interface Paint {
  /** Point the track at a freshly rendered layout, placed rather than slid. */
  reset(layout: TrackLayout | null): void;
  /** Re-aim after the viewport changed size. */
  resize(): void;
  /** Draw one frame of the shot at `now`. */
  tick(stage: Stage, now: number): void;
}

export function createPaint(refs: () => StageRefs | null): Paint {
  let layout: TrackLayout | null = null;
  let shown: number | null = null;
  let currentY: number | null = null;
  let targetY = 0;

  function aim(index: number | null): void {
    const ui = refs();
    if (ui === null) {
      return;
    }
    const place = currentY === null;
    targetY = aimY(ui, index);
    currentY = targetY;
    if (place) {
      ui.track.style.transition = "none";
    }
    ui.track.style.transform = `translateY(${currentY.toFixed(2)}px)`;
    if (place) {
      void ui.track.offsetHeight; // commit the placement before easing comes back
      ui.track.style.transition = "";
    }
  }

  function aimY(ui: StageRefs, index: number | null): number {
    let at = index;
    if (at === null || at < 0) {
      const first = ui.track.children[0];
      if (!(first instanceof HTMLElement)) {
        return targetY;
      }
      // A lone placeholder message is centred; lyric lines wait at the anchor
      // because the upcoming lines need the room below.
      if (!first.classList.contains("placeholder")) {
        return ui.viewport.clientHeight * ANCHOR_RATIO - first.offsetHeight / 2;
      }
      at = 0;
    }
    const node = ui.track.children[at];
    if (!(node instanceof HTMLElement)) {
      return targetY;
    }
    // offsetTop is measured inside the positioned track, the box the transform
    // moves, so a child's own margins are included instead of skewing the aim.
    return -(node.offsetTop + node.offsetHeight / 2 - ui.viewport.clientHeight / 2);
  }

  function applyClasses(ui: StageRefs, index: number): void {
    for (let i = 0; i < ui.track.children.length; i++) {
      const node = ui.track.children[i];
      if (!(node instanceof HTMLElement)) {
        continue;
      }
      node.classList.toggle("active", i === index);
      node.classList.toggle("gone", i < index);
    }
  }

  function applyRing(ui: StageRefs, ring: RingView): void {
    if (layout === null) {
      return;
    }
    layout.ringSlots.forEach((entry, i) => {
      const view = ring.slots[i];
      const slot = ui.track.children[entry.child];
      if (view === undefined || !(slot instanceof HTMLElement)) {
        return;
      }
      slot.hidden = view.hidden;
      slot.classList.toggle("off", view.off);
      const node = slot.firstElementChild;
      if (!(node instanceof HTMLElement)) {
        return;
      }
      if (view.percent !== null) {
        node.style.setProperty("--p", String(view.percent));
      }
      if (view.held !== null) {
        node.classList.toggle("held", view.held);
      }
      if (view.count !== null) {
        const count = node.querySelector(".ring-count");
        if (count !== null) {
          count.textContent = String(view.count);
        }
      }
    });
  }

  function applyWords(ui: StageRefs, index: number, words: WordsView | null): void {
    if (words === null) {
      return;
    }
    const node = ui.track.children[index];
    if (!(node instanceof HTMLElement) || !node.classList.contains("lyric-block")) {
      return;
    }
    words.rows.forEach((sung, row) => {
      const line = node.children[row];
      if (!(line instanceof HTMLElement)) {
        return;
      }
      const spans = line.querySelectorAll(".word");
      sung.forEach((on, i) => {
        spans[i]?.classList.toggle("sung", on);
      });
    });
  }

  // applyProgress owns the footer's clock line: the position, the paused or
  // buffering label and the lyric credit, built once so no later step rewrites it.
  function applyProgress(ui: StageRefs, progress: ProgressView): void {
    ui.fill.style.width = `${progress.pct.toFixed(1)}%`;
    ui.progress.setAttribute("aria-valuenow", String(progress.valueNow));
    ui.time.textContent = progress.text;
  }

  return {
    reset(next) {
      layout = next;
      shown = null;
      currentY = null;
    },
    resize() {
      if (layout === null || refs() === null) {
        return;
      }
      aim(shown);
    },
    tick(stage, now) {
      const ui = refs();
      if (ui === null || layout === null) {
        return;
      }
      const input: FrameInput = {
        t: stage.position(now),
        blocks: layout.blocks,
        manualLines: layout.manualLines,
        childOfBlock: layout.childOfBlock,
        ringSlots: layout.ringSlots,
        cursor: stage.cursor,
        duration: stage.duration,
        playing: stage.anchor.playing,
        partyState: stage.partyState,
        credit: stage.lyrics?.credit ?? "",
      };
      const shot = frame(input);
      applyRing(ui, shot.ring);
      if (shot.index !== shown) {
        applyClasses(ui, shot.index);
        shown = shot.index;
        aim(shot.index);
      }
      applyWords(ui, shot.index, shot.words);
      applyProgress(ui, shot.progress);
    },
  };
}

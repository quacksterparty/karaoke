// Room lyric panel: the phone follows the song from the position the server
// anchored when it rendered the card. Every #now refresh re-anchors, so the
// highlight stays right without polling playback. Text is server-rendered;
// this only moves classes.

import { activeIndex } from "./lyrics.js";

let timer = 0;
let box = null;
let lines = [];
let anchor = { position: 0, at: 0, playing: false };
let active = -2;

// Hiding the lyrics is a per-device choice, so it survives the card being
// swapped and the guest coming back later.
const prefKey = "qk-lyrics-hidden";

function storedHidden() {
  try {
    return localStorage.getItem(prefKey) === "1";
  } catch {
    return false;
  }
}

let off = storedHidden();

function init() {
  clearInterval(timer);
  timer = 0;
  active = -2;
  box = document.getElementById("room-lyrics");
  lines = [];
  paintToggle();
  if (!box) return;
  if (box.dataset.mode !== "timed") {
    // Plain lyrics: the server already marks the cursor line.
    const current = box.querySelector(".active");
    if (current) reveal(current);
    return;
  }
  lines = Array.from(box.children, (node) => ({ node, start: Number(node.dataset.start) }));
  anchor = {
    position: Number(box.dataset.position) || 0,
    at: performance.now(),
    playing: box.dataset.playing === "true",
  };
  tick();
  timer = setInterval(tick, 250);
}

function tick() {
  const t = anchor.position + (anchor.playing ? (performance.now() - anchor.at) / 1000 : 0);
  const index = activeIndex(lines, t);
  if (index === active) return;
  active = index;
  lines.forEach(({ node }, i) => {
    node.classList.toggle("active", i === index);
    node.classList.toggle("gone", i < index);
  });
  if (index >= 0) reveal(lines[index].node);
}

// reveal scrolls only when the active line is out of sight, so reading ahead
// by hand is not yanked back.
function reveal(node) {
  if (box.hidden) return;
  const top = node.offsetTop;
  if (top < box.scrollTop || top + node.offsetHeight > box.scrollTop + box.clientHeight) {
    box.scrollTop = top - box.clientHeight / 2 + node.offsetHeight / 2;
  }
}

function paintToggle() {
  const button = document.querySelector("[data-lyrics-toggle]");
  if (!button || !box) return;
  box.hidden = off;
  button.textContent = off ? "Show lyrics" : "Hide lyrics";
  button.setAttribute("aria-expanded", String(!off));
}

// The button is inside the swapped card, so the click is delegated.
document.addEventListener("click", (event) => {
  if (!(event.target instanceof Element) || !event.target.closest("[data-lyrics-toggle]")) return;
  off = !off;
  try {
    localStorage.setItem(prefKey, off ? "1" : "0");
  } catch {
    // Storage blocked: the choice lasts until the next card swap.
  }
  paintToggle();
});

// Every swap that redraws the lyrics re-anchors the ticker: the room's card and
// the copy the host dashboard shows are the same component.
document.body.addEventListener("htmx:afterSwap", (event) => {
  const target = event.target;
  if (target instanceof Element && target.closest("#now, #host-live")) init();
});
init();

// Stage renderer: polls /stage/state, keeps one continuous lyric track and
// moves it with a single transform. Line changes are transforms, not rebuilds,
// and the countdown ring is a slot in that same track, so it slides in like a
// lyric line. All lyric text enters through textContent.

import { accentFrom } from "./accent.js";
import { el } from "./dom.js";
import { subscribe } from "./events.js";
import {
  activeIndex,
  blocks,
  gapRing,
  manualSlice,
  wordStates,
  wordUnits,
} from "./lyrics.js";
import { createQR } from "./qr.js";
import { apply, position, state } from "./stage-state.js";

/** @typedef {import("./stage-types.js").StageState} StageState */
/** @typedef {import("./lyric-types.js").Payload} LyricPayload */

const root = document.getElementById("stage");
const stateURL = root.dataset.stateUrl;
const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

// The active lyric sits below the visual centre so the coming lines have room.
const ANCHOR_RATIO = 0.64;
// The slide keeps aiming while the active line grows; this matches the lyric
// size transition in app.css.
const SIZE_ANIMATION_MS = 360;
// Easing toward the aim: a short time constant keeps the line change visibly
// animated without lagging behind the growing type.
const FOLLOW_TAU_MS = 160;
const FOLLOW_SNAP_PX = 0.4;
const FOLLOW_MAX_STEP_MS = 48;
const IDLE_QR_RATIO = 0.36;
const IDLE_QR_MAX = 360;

// view is what the renderer keeps for itself: the lyric layout it derives from
// state, and the paint cursor it moves every frame. The payload lives in
// stage-state.js, so apply() and paint() cannot both own the same field.
const view = {
  pollTimer: 0,
  inflight: false,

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

function shell() {
  root.innerHTML = "";
  const art = el("div", "art");
  const scrim = el("div", "scrim");
  const body = el("div", "stage-body");
  const viewport = el("div", "lyric-viewport");
  const track = el("div", "lyric-track");
  viewport.append(track);
  body.append(viewport);

  const footer = el("footer", "stage-footer");
  const cover = el("img", "cover");
  cover.alt = "";
  const meta = el("div", "meta");
  meta.append(el("p", "meta-title"), el("p", "meta-sub"));
  const nextRow = el("div", "next-row");
  nextRow.hidden = true;
  const nextCover = el("img", "next-cover");
  nextCover.alt = "";
  nextRow.append(nextCover, el("span", "next-text"));
  const progress = el("div", "progress");
  progress.append(el("div", "progress-fill"));
  progress.setAttribute("role", "progressbar");
  const time = el("p", "stage-time muted small");
  footer.append(cover, meta, progress, time, nextRow);

  const measure = el("span", "measure-active");
  viewport.append(measure);
  const qr = createQR();
  const logo = el("img", "stage-logo");
  logo.src = "/static/duck.svg";
  logo.alt = "";

  root.append(art, scrim, body, footer, logo, qr.box);
  return {
    art,
    body,
    viewport,
    track,
    measure,
    footer,
    cover,
    meta,
    nextRow,
    nextCover,
    qr,
    progress,
    time,
    logo,
  };
}

async function poll() {
  if (view.inflight) return;
  view.inflight = true;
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
    view.inflight = false;
    view.pollTimer = setTimeout(poll, delay);
  }
}

// wake refreshes now instead of waiting for the next poll.
function wake() {
  clearTimeout(view.pollTimer);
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
    view.ui = shell();
    view.ui.footer.hidden = false;
    view.ui.logo.hidden = false;
    view.shownIndex = null;
    view.currentY = null;
  }
  paintTrack(payload, dirty.includes("lyrics"));
}

// paintIdle draws the join screen: the brand, the invite QR and the queue.
/** @param {StageState} payload */
function paintIdle(payload) {
  view.ui = shell();
  view.shownIndex = null;
  view.ui.footer.hidden = true;
  view.ui.logo.hidden = true;
  const idle = payload.idle;
  const box = el("div", "idle");
  const brand = el("h1", "brand");
  const duck = el("img", "brand-duck");
  duck.src = "/static/duck.svg";
  duck.alt = "";
  brand.append(duck, "Quackster ", el("span", "brand-suffix", "Karaoke"));
  box.append(brand);
  // The idle brand already carries the duck; the corner mark stays for the song.
  if (idle && idle.qr) {
    const img = el("img", "qr");
    img.src = idle.qr;
    img.alt = "Invite QR code";
    const px = Math.round(
      Math.min(window.innerHeight * IDLE_QR_RATIO, IDLE_QR_MAX),
    );
    img.width = px;
    img.height = px;
    box.append(img);
  }
  if (idle && idle.join_url)
    box.append(el("p", "invite", idle.join_url));
  box.append(el("p", "eyebrow", "Scan to add a song"));
  if (payload.output) box.append(el("p", "muted small", payload.output));
  const queue = el("div", "idle-queue");
  const list = el("ol", "queue");
  (payload.queue || []).slice(0, 8).forEach((item) => {
    const li = el("li", "entry");
    li.append(el("div", "who", item.name));
    const song = el("div", "song");
    song.append(
      el("strong", null, item.title),
      el("span", "muted", item.artist),
    );
    li.append(song);
    if (item.boosted) li.append(el("span", "pill boost", "boosted"));
    list.append(li);
  });
  if (!(payload.queue || []).length)
    queue.append(el("p", "muted", "The queue is empty."));
  else queue.append(list);
  box.append(queue);
  view.ui.viewport.append(box);
}

// paintTrack draws the current song into the shell paint chose.
/**
 * @param {StageState} payload
 * @param {boolean} relayout
 */
function paintTrack(payload, relayout) {
  const ui = view.ui;
  const track = payload.track;
  ui.art.style.backgroundImage = track.cover_url
    ? `url("${cssURL(track.cover_url)}")`
    : "";
  if (track.cover_url) accentFrom(track.cover_url);
  if (track.cover_url) {
    ui.cover.src = track.cover_url;
    ui.cover.hidden = false;
  } else {
    ui.cover.hidden = true;
    ui.cover.removeAttribute("src");
  }
  ui.meta.querySelector(".meta-title").textContent = track.title;
  ui.meta.querySelector(".meta-sub").textContent = [
    track.artist,
    track.requester,
  ]
    .filter(Boolean)
    .join(" · ");
  paintNext(ui, payload);
  ui.qr.update(payload);
  buildLyrics(state.lyrics, ui, relayout);
  tick();
}

// paintNext shows the coming song under the current one, with its cover.
/**
 * @param {ReturnType<typeof shell>} ui
 * @param {StageState} payload
 */
function paintNext(ui, payload) {
  const queue = payload.queue || [];
  const index = queue.findIndex((item) => item.current);
  const next = queue[index + 1] || (index < 0 ? queue[0] : null);
  if (!next) {
    ui.nextRow.hidden = true;
    return;
  }
  ui.nextRow.hidden = false;
  if (next.cover_url) {
    ui.nextCover.src = next.cover_url;
    ui.nextCover.hidden = false;
  } else {
    ui.nextCover.hidden = true;
    ui.nextCover.removeAttribute("src");
  }
  const by = next.name ? ` · ${next.name}` : "";
  ui.nextRow.querySelector(".next-text").textContent =
    `Next · ${next.title} — ${next.artist}${by}`;
}

// buildLyrics lays out blocks and countdown slots once per song or lyric
// change; after that line changes move the track.
/**
 * @param {LyricPayload | null} lyrics
 * @param {ReturnType<typeof shell>} ui
 * @param {boolean} relayout
 */
function buildLyrics(lyrics, ui, relayout) {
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
  if (first.start >= 2) ringSlot(ui, 0, first.start, 0, -1);
  view.blocks.forEach((block, i) => {
    view.childOfBlock[i] = ui.track.childElementCount;
    ui.track.append(blockEl(block.lines, i));
    const next = view.blocks[i + 1];
    if (next && block.end > 0 && next.start - block.end >= 2) {
      // The ring shows while the line before it is on screen, so the room sees
      // it arrive instead of it appearing out of nowhere.
      ringSlot(ui, block.end, next.start, block.start, i);
    }
  });
  markWrappingLines(ui);
}

// markWrappingLines pins the size of lines that would re-wrap at the active
// size, so a line never turns into two rows while it grows.
function markWrappingLines(ui) {
  const width = ui.track.clientWidth;
  for (const node of ui.track.children) {
    if (
      !node.classList.contains("lyric-block") ||
      node.classList.contains("placeholder")
    )
      continue;
    ui.measure.textContent = node.innerText.replace(/\n/g, " ");
    if (ui.measure.offsetWidth > width) node.classList.add("no-grow");
  }
  ui.measure.textContent = "";
}

function ringSlot(ui, from, to, visibleFrom, blockIndex) {
  const slot = el("div", "ring-slot off");
  const ring = el("div", "ring");
  ring.append(el("span", "ring-count"));
  slot.append(ring);
  ui.track.append(slot);
  view.ringSlots.push({ slot, ring, from, to, visibleFrom, blockIndex });
}

function placeholder(lyrics) {
  const status = lyrics && lyrics.status;
  if (!lyrics) return "…";
  if (status === "looking_up") return "Looking up lyrics…";
  if (status === "instrumental") return "Instrumental";
  if (status === "not_found")
    return "No lyrics for this one. Sing it from memory.";
  if (status === "lookup_failed") return "Lyrics lookup failed.";
  return "";
}

function blockEl(lines, index) {
  const node = el("div", "lyric-block");
  node.dataset.index = String(index);
  for (const line of lines) {
    const p = el("p", "lyric-line");
    if (line.words && line.words.length) {
      for (const w of wordUnits(line.words))
        p.append(el("span", "word", w.text));
    } else {
      p.textContent = line.text;
    }
    node.append(p);
  }
  return node;
}

function isManual() {
  return view.manualLines.length > 0;
}

function tick() {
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
    // The active line grows while the others shrink, so the centering target
    // moves for the length of that transition; the frame loop follows it.
    view.layoutUntil = performance.now() + SIZE_ANIMATION_MS;
    layout(index);
  }
  paintWords(t, index);
  paintProgress(t, state.duration, statusSuffix());
}

function paintClasses(index) {
  Array.prototype.forEach.call(view.ui.track.children, (node, i) => {
    node.classList.toggle("active", i === index);
    node.classList.toggle("gone", i < index);
  });
}

// layout aims the track at the active child. The follow animation eases toward
// that aim, so a line change slides instead of snapping; while the type grows
// the aim keeps moving and the animation stays with it.
function layout(index) {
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

function clockText(seconds) {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

function cssURL(url) {
  return String(url).replace(/["\\]/g, "");
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") wake();
});
window.addEventListener("resize", () => {
  if (state.mode === "track" && !view.ui.qr.dragging()) layout(view.shownIndex);
});

view.ui = shell();
view.ui.footer.hidden = true;
setInterval(tick, 100);
poll();

// Push only says the revision moved; the poll stays the state source because it
// carries the playback position, and it is the fallback when the stream fails.
subscribe("stage", -1, wake);

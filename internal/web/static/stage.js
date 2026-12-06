// Stage renderer: polls /stage/state, keeps one continuous lyric track and
// moves it with a single transform. Line changes are transforms, not rebuilds,
// and the countdown ring is a slot in that same track, so it slides in like a
// lyric line. All lyric text enters through textContent.

import { activeIndex, blocks, followPosition, gapRing, manualSlice, wordStates, wordUnits } from "./lyrics.js";
import { subscribe } from "./events.js";

const root = document.getElementById("stage");
const stateURL = root.dataset.stateUrl;
const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

const QR_DEFAULT = 132;
const QR_MIN = 60;
const QR_MAX = 600;

let lastRevision = -1;
let lyricsRevision = -1;
let lyrics = null;
let lyricsChanged = false;
let trackKey = "";
let mode = "";
let partyState = "";
let anchor = { position: 0, at: performance.now(), playing: false };
let duration = 0;
let pollTimer = 0;
let inflight = false;
let shownIndex = -2;
let cursor = 0;
let cursorRevision = -1;
let lyricBlocks = [];
let manualLines = [];
let childOfBlock = [];
let ringSlots = [];
let accentCache = new Map();
let idleSignature = "";
let trackPlayID = "";
let ui = null;
let dragging = false;
let layoutUntil = 0;
let currentY = null;
let targetY = 0;
let animating = false;

const el = (tag, cls, text) => {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text != null) node.textContent = text;
  return node;
};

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
  const qrBox = el("div", "qr-box");
  qrBox.hidden = true;
  const qr = el("img", "qr-img");
  qr.alt = "Join the party";
  qr.draggable = false;
  qrBox.append(qr, el("span", "qr-handle"));
  initQR(qrBox);

  root.append(art, scrim, body, footer, qrBox);
  return { art, body, viewport, track, measure, footer, cover, meta, nextRow, nextCover, qrBox, qr, progress, time };
}

function position() {
  const t = anchor.position + (anchor.playing ? (performance.now() - anchor.at) / 1000 : 0);
  return duration > 0 ? Math.min(t, duration) : t;
}

function sample(state) {
  anchor.position = followPosition(position(), state.position || 0, 1.5);
  anchor.at = performance.now();
  anchor.playing = !!state.playing;
  duration = (state.track && state.track.duration_ms / 1000) || 0;
}

async function poll() {
  if (inflight) return;
  inflight = true;
  let delay = 2000;
  try {
    const res = await fetch(`${stateURL}?since=${lyricsRevision}`, { cache: "no-store" });
    if (res.ok) delay = apply(await res.json());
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

function apply(state) {
  if (state.revision < lastRevision) return 500;
  lastRevision = state.revision;
  if (state.lyrics) {
    if (state.lyrics_revision !== lyricsRevision) lyricsChanged = true;
    lyrics = state.lyrics;
    lyricsRevision = state.lyrics_revision;
  }
  if (typeof state.cursor === "number" && state.cursor_revision !== cursorRevision) {
    cursor = state.cursor;
    cursorRevision = state.cursor_revision;
  }
  partyState = state.state || "";
  sample(state);
  if (state.idle || !state.track) {
    renderIdle(state);
    return 2000;
  }
  renderTrack(state);
  return 500;
}

function renderIdle(state) {
  // (idle has no lyric track to measure)
  const signature = JSON.stringify(state.queue || []) + (state.idle ? state.idle.join_url : "");
  if (mode === "idle" && signature === idleSignature) return;
  idleSignature = signature;
  mode = "idle";
  trackPlayID = "";
  ui = shell();
  shownIndex = -2;
  trackKey = "";
  ui.footer.hidden = true;
  ui.qrBox.hidden = true;
  const idle = state.idle || {};
  const box = el("div", "idle");
  box.append(el("h1", "brand", "Quackster"));
  if (idle.qr) {
    const img = el("img", "qr");
    img.src = idle.qr;
    img.alt = "Invite QR code";
    const px = Math.round(Math.min(window.innerHeight * 0.36, 360));
    img.width = px;
    img.height = px;
    box.append(img);
  }
  if (idle.join_url) box.append(el("p", "invite", idle.join_url));
  box.append(el("p", "eyebrow", "Scan to add a song"));
  if (state.output) box.append(el("p", "muted small", state.output));
  const queue = el("div", "idle-queue");
  const list = el("ol", "queue");
  (state.queue || []).slice(0, 8).forEach((item) => {
    const li = el("li", "entry");
    li.append(el("div", "who", item.name));
    const song = el("div", "song");
    song.append(el("strong", null, item.title), el("span", "muted", item.artist));
    li.append(song);
    if (item.boosted) li.append(el("span", "pill boost", "boosted"));
    list.append(li);
  });
  if (!(state.queue || []).length) queue.append(el("p", "muted", "The queue is empty."));
  else queue.append(list);
  box.append(queue);
  ui.viewport.append(box);
}

function renderTrack(state) {
  mode = "track";
  const key = `${state.play_id}:${state.track.title}`;
  const changedTrack = key !== trackKey;
  if (changedTrack) {
    const playID = String(state.play_id);
    if (playID !== trackPlayID) {
      // A new attempt means new lyrics: never keep the previous song's lines.
      trackPlayID = playID;
      lyrics = state.lyrics || null;
      lyricsRevision = state.lyrics ? state.lyrics_revision : -1;
      lyricsChanged = true;
    }
    trackKey = key;
    shownIndex = -2;
    currentY = null;
    ui = shell();
    ui.footer.hidden = false;
  }
  ui.art.style.backgroundImage = state.track.cover_url ? `url("${cssURL(state.track.cover_url)}")` : "";
  if (state.track.cover_url) accentFrom(state.track.cover_url);
  if (state.track.cover_url) {
    ui.cover.src = state.track.cover_url;
    ui.cover.hidden = false;
  } else {
    ui.cover.hidden = true;
    ui.cover.removeAttribute("src");
  }
  ui.meta.querySelector(".meta-title").textContent = state.track.title;
  ui.meta.querySelector(".meta-sub").textContent =
    [state.track.artist, state.track.requester].filter(Boolean).join(" · ");
  renderNext(state);
  renderQR(state);
  buildLyrics(changedTrack || lyricsChanged);
  lyricsChanged = false;
  tick();
}

// renderNext shows the coming song under the current one, with its cover.
function renderNext(state) {
  const queue = state.queue || [];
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
  ui.nextRow.querySelector(".next-text").textContent = `Next · ${next.title} — ${next.artist}${by}`;
}

// renderQR keeps a scannable invite on screen during playback. Position and
// size are the host's, dragged on the stage itself.
function renderQR(state) {
  if (!state.qr) {
    ui.qrBox.hidden = true;
    return;
  }
  ui.qrBox.hidden = false;
  if (ui.qr.src !== state.qr) ui.qr.src = state.qr;
  if (dragging) return;
  const size = state.qr_size >= QR_MIN ? state.qr_size : QR_DEFAULT;
  const x = state.qr_x >= 0 ? state.qr_x : 24;
  const y = state.qr_y >= 0 ? state.qr_y : 24;
  placeQR(clamp(x, 0, window.innerWidth - size), clamp(y, 0, window.innerHeight - size), size);
}

function placeQR(x, y, size) {
  ui.qrBox.style.left = `${Math.round(x)}px`;
  ui.qrBox.style.top = `${Math.round(y)}px`;
  ui.qrBox.style.width = `${Math.round(size)}px`;
  ui.qrBox.style.height = `${Math.round(size)}px`;
}

function initQR(box) {
  let start = null;
  box.addEventListener("pointerdown", (e) => {
    const resizing = e.target.classList.contains("qr-handle");
    dragging = true;
    start = {
      resizing,
      x: e.clientX,
      y: e.clientY,
      left: parseFloat(box.style.left || "0"),
      top: parseFloat(box.style.top || "0"),
      size: parseFloat(box.style.width || String(QR_DEFAULT)),
    };
    try {
      box.setPointerCapture(e.pointerId);
    } catch {
      // synthetic or already-released pointer: dragging still works
    }
    box.classList.toggle("resizing", resizing);
    e.preventDefault();
  });
  box.addEventListener("pointermove", (e) => {
    if (!start) return;
    if (start.resizing) {
      const size = clamp(start.size + (e.clientX - start.x), QR_MIN, QR_MAX);
      placeQR(
        clamp(start.left, 0, window.innerWidth - size),
        clamp(start.top, 0, window.innerHeight - size),
        size,
      );
      return;
    }
    const size = start.size;
    placeQR(
      clamp(start.left + (e.clientX - start.x), 0, window.innerWidth - size),
      clamp(start.top + (e.clientY - start.y), 0, window.innerHeight - size),
      size,
    );
  });
  const finish = () => {
    if (!start) return;
    start = null;
    box.classList.remove("resizing");
    saveQR();
    dragging = false;
  };
  box.addEventListener("pointerup", finish);
  box.addEventListener("pointercancel", finish);
}

// saveQR remembers the placement, so the stage keeps it after a reload.
async function saveQR() {
  const body = new URLSearchParams({
    x: String(Math.round(parseFloat(ui.qrBox.style.left || "0"))),
    y: String(Math.round(parseFloat(ui.qrBox.style.top || "0"))),
    size: String(Math.round(parseFloat(ui.qrBox.style.width || String(QR_DEFAULT)))),
  });
  try {
    await fetch("/stage/qr", { method: "POST", body });
  } catch {
    // a lost save only means the stage keeps the old placement
  }
}

// buildLyrics lays out blocks and countdown slots once per song or lyric
// change; after that line changes move the track.
function buildLyrics(force) {
  const blockList = Array.isArray(lyrics && lyrics.lines) ? lyrics.lines : [];
  lyricBlocks = blocks(blockList);
  manualLines = lyrics && lyrics.status === "plain_only"
    ? String(lyrics.plain || "").split("\n").filter((l) => l.trim() !== "")
    : [];
  if (!force && ui.track.childElementCount > 0) return;
  ui.track.innerHTML = "";
  childOfBlock = [];
  ringSlots = [];
  shownIndex = -2;
  if (isManual()) {
    manualLines.forEach((text, i) => {
      childOfBlock[i] = ui.track.childElementCount;
      ui.track.append(blockEl([{ text }], i));
    });
    return;
  }
  if (lyricBlocks.length === 0) {
    ui.track.append(el("p", "lyric-block placeholder", placeholder()));
    return;
  }
  const first = lyricBlocks[0];
  if (first.start >= 2) ringSlot(0, first.start, 0, -1);
  lyricBlocks.forEach((block, i) => {
    childOfBlock[i] = ui.track.childElementCount;
    ui.track.append(blockEl(block.lines, i));
    const next = lyricBlocks[i + 1];
    if (next && block.end > 0 && next.start - block.end >= 2) {
      // The ring shows while the line before it is on screen, so the room sees
      // it arrive instead of it appearing out of nowhere.
      ringSlot(block.end, next.start, block.start, i);
    }
  });
  markWrappingLines();
}

// markWrappingLines pins the size of lines that would re-wrap at the active
// size, so a line never turns into two rows while it grows.
function markWrappingLines() {
  const width = ui.track.clientWidth;
  for (const node of ui.track.children) {
    if (!node.classList.contains("lyric-block") || node.classList.contains("placeholder")) continue;
    ui.measure.textContent = node.innerText.replace(/\n/g, " ");
    if (ui.measure.offsetWidth > width) node.classList.add("no-grow");
  }
  ui.measure.textContent = "";
}

function ringSlot(from, to, visibleFrom, blockIndex) {
  const slot = el("div", "ring-slot off");
  const ring = el("div", "ring");
  ring.append(el("span", "ring-count"));
  slot.append(ring);
  ui.track.append(slot);
  ringSlots.push({ slot, ring, from, to, visibleFrom, blockIndex });
}

function placeholder() {
  const status = lyrics && lyrics.status;
  if (!lyrics) return "…";
  if (status === "looking_up") return "Looking up lyrics…";
  if (status === "instrumental") return "Instrumental";
  if (status === "not_found") return "No lyrics for this one. Sing it from memory.";
  if (status === "lookup_failed") return "Lyrics lookup failed.";
  return "";
}

function blockEl(lines, index) {
  const node = el("div", "lyric-block");
  node.dataset.index = String(index);
  for (const line of lines) {
    const p = el("p", "lyric-line");
    if (line.words && line.words.length) {
      for (const w of wordUnits(line.words)) p.append(el("span", "word", w.text));
    } else {
      p.textContent = line.text;
    }
    node.append(p);
  }
  return node;
}

function isManual() {
  return manualLines.length > 0;
}

function tick() {
  if (mode !== "track") return;
  const t = position();
  const slot = paintRing(t);
  let index;
  if (isManual()) {
    index = childOfBlock[manualSlice(manualLines, cursor).active] ?? -1;
  } else if (slot) {
    index = Array.prototype.indexOf.call(ui.track.children, slot);
  } else {
    index = childOfBlock[activeIndex(lyricBlocks, t)] ?? -1;
  }
  if (index !== shownIndex) {
    paintClasses(index);
    shownIndex = index;
    // The active line grows while the others shrink, so the centering target
    // moves for the length of that transition; the frame loop follows it.
    layoutUntil = performance.now() + 360;
    layout(index);
  }
  paintWords(t, index);
  paintProgress(t);
  setStatus();
}

function paintClasses(index) {
  Array.prototype.forEach.call(ui.track.children, (node, i) => {
    node.classList.toggle("active", i === index);
    node.classList.toggle("gone", i < index);
  });
}

// layout aims the track at the active child. The follow animation eases toward
// that aim, so a line change slides instead of snapping; while the type grows
// the aim keeps moving and the animation stays with it.
function layout(index) {
  targetY = aimY(index);
  if (reduced || currentY === null) {
    currentY = targetY;
    applyY();
    return;
  }
  if (!animating) {
    animating = true;
    step.last = 0;
    requestAnimationFrame(step);
  }
}

function aimY(index) {
  if (index < 0) {
    const first = ui.track.children[0];
    if (!first) return targetY;
    return ui.viewport.clientHeight * 0.64 - first.offsetHeight / 2;
  }
  const node = ui.track.children[index];
  if (!node) return targetY;
  const gap = parseFloat(getComputedStyle(ui.track).rowGap || "0") || 0;
  let top = 0;
  for (let i = 0; i < index; i++) top += ui.track.children[i].offsetHeight + gap;
  return -(top + node.offsetHeight / 2 - ui.viewport.clientHeight / 2);
}

function applyY() {
  ui.track.style.transform = `translateY(${currentY.toFixed(2)}px)`;
}

// step eases the track toward the aim, re-aiming while the size transition runs.
function step(now) {
  const dt = step.last ? Math.min(48, now - step.last) : 16;
  step.last = now;
  if (performance.now() < layoutUntil && shownIndex > -2) targetY = aimY(shownIndex);
  const k = 1 - Math.exp(-dt / 160);
  currentY += (targetY - currentY) * k;
  if (Math.abs(targetY - currentY) < 0.4 && performance.now() >= layoutUntil) {
    currentY = targetY;
    applyY();
    animating = false;
    step.last = 0;
    return;
  }
  applyY();
  requestAnimationFrame(step);
}

function paintWords(t, index) {
  if (isManual()) return;
  const node = ui.track.children[index];
  if (!node || !node.classList.contains("lyric-block")) return;
  const block = lyricBlocks[Number(node.dataset.index)];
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
  const ring = !isManual() && lyricBlocks.length > 0 ? gapRing(lyricBlocks, t) : null;
  const activeBlock = isManual() ? -1 : activeIndex(lyricBlocks, t);
  let activeSlot = null;
  for (const entry of ringSlots) {
    const passed = activeBlock > entry.blockIndex;
    const upcoming = t >= entry.visibleFrom && t < entry.to;
    entry.slot.hidden = !(passed || upcoming);
    entry.slot.classList.toggle("off", !upcoming);
    if (ring && entry.from === ring.from && entry.to === ring.to) activeSlot = entry;
    if (upcoming && t < entry.from) {
      // Not counting down yet: show the whole gap with an empty ring.
      entry.ring.style.setProperty("--p", "0");
      entry.ring.querySelector(".ring-count").textContent = String(Math.ceil(entry.to - entry.from));
      entry.ring.classList.add("held");
    }
  }
  if (!activeSlot) return null;
  activeSlot.ring.style.setProperty("--p", String(Math.round(ring.progress * 100)));
  activeSlot.ring.querySelector(".ring-count").textContent = String(ring.remaining);
  activeSlot.ring.classList.toggle("held", !anchor.playing);
  return activeSlot.slot;
}

function paintProgress(t) {
  const pct = duration > 0 ? Math.min(100, (t / duration) * 100) : 0;
  const fill = ui.progress.querySelector(".progress-fill");
  if (fill) fill.style.width = `${pct.toFixed(1)}%`;
  ui.progress.setAttribute("aria-valuenow", String(Math.round(pct)));
  ui.time.textContent = duration > 0 ? `${clock(t)} / ${clock(duration)}` : clock(t);
}

function setStatus() {
  if (!ui) return;
  const credit = lyrics && lyrics.credit ? ` · ${lyrics.credit}` : "";
  const state = anchor.playing ? "" : partyState === "paused" ? "Paused" : partyState === "running" ? "Buffering…" : "";
  ui.time.textContent = `${ui.time.textContent}${state ? `  ·  ${state}` : ""}${credit}`;
}

function clock(seconds) {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

function clamp(value, min, max) {
  return Math.min(Math.max(value, min), Math.max(min, max));
}

function cssURL(url) {
  return String(url).replace(/["\\]/g, "");
}

// accentFrom samples the cover and lightens the result for lyric contrast. A
// tainted canvas (no CORS) keeps the fallback accent, as the plan requires.
function accentFrom(url) {
  if (accentCache.has(url)) return;
  accentCache.set(url, null);
  const img = new Image();
  img.crossOrigin = "anonymous";
  img.onload = () => {
    try {
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 16;
      const ctx = canvas.getContext("2d", { willReadFrequently: true });
      ctx.drawImage(img, 0, 0, 16, 16);
      const { data } = ctx.getImageData(0, 0, 16, 16);
      const accent = accentOf(data);
      if (accent) {
        accentCache.set(url, accent);
        document.documentElement.style.setProperty("--accent", accent);
      }
    } catch {
      // CORS or a broken image: fallback accent stays
    }
  };
  img.src = url;
}

function accentOf(data) {
  let best = null;
  let bestScore = 0;
  for (let i = 0; i < data.length; i += 4) {
    const r = data[i], g = data[i + 1], b = data[i + 2];
    const max = Math.max(r, g, b), min = Math.min(r, g, b);
    const sat = max === 0 ? 0 : (max - min) / max;
    const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
    const score = sat * (1 - Math.abs(lum - 0.55));
    if (score > bestScore) {
      bestScore = score;
      best = [r, g, b];
    }
  }
  if (!best) return null;
  const [h, s] = rgbToHSL(best);
  return `hsl(${h} ${Math.round(Math.min(0.95, Math.max(0.45, s)) * 100)}% 74%)`;
}

function rgbToHSL([r, g, b]) {
  r /= 255; g /= 255; b /= 255;
  const max = Math.max(r, g, b), min = Math.min(r, g, b);
  let h = 0;
  const l = (max + min) / 2;
  const d = max - min;
  const s = d === 0 ? 0 : d / (1 - Math.abs(2 * l - 1));
  if (d !== 0) {
    if (max === r) h = ((g - b) / d) % 6;
    else if (max === g) h = (b - r) / d + 2;
    else h = (r - g) / d + 4;
    h *= 60;
    if (h < 0) h += 360;
  }
  return [Math.round(h), s];
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") wake();
});
window.addEventListener("resize", () => {
  if (mode === "track" && !dragging) layout(shownIndex);
});

mode = "idle";
ui = shell();
ui.footer.hidden = true;
setInterval(tick, 100);
poll();

// Push only says the revision moved; the poll stays the state source because it
// carries the playback position, and it is the fallback when the stream fails.
subscribe("stage", -1, wake);

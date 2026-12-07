// Stage DOM: builds the shell, the idle screen and the song footer, and
// measures the lyric blocks. Nothing here polls, animates or decides what to
// draw — stage.js dispatches, stage-track.js places the track.

import { accentFrom } from "./accent.js";
import { el } from "./dom.js";
import { wordUnits } from "./lyrics.js";
import { createQR } from "./qr.js";

/** @typedef {import("./stage-types.js").StageState} StageState */

// The idle QR is sized from the screen, bounded so it still reads from a sofa.
const IDLE_QR_RATIO = 0.36;
const IDLE_QR_MAX = 360;

// shell replaces the stage's contents with an empty frame and returns the parts
// the painters write into.
/** @param {HTMLElement} root */
export function shell(root) {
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

// idleBox is the join screen: the brand, the invite QR and the queue.
/**
 * @param {StageState} payload
 * @returns {HTMLDivElement}
 */
export function idleBox(payload) {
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
  if (idle && idle.join_url) box.append(el("p", "invite", idle.join_url));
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
  return box;
}

// songParts fills the shell's footer and artwork from the current song.
/**
 * @param {ReturnType<typeof shell>} ui
 * @param {StageState} payload
 */
export function songParts(ui, payload) {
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
  nextRow(ui, payload);
}

// nextRow shows the coming song under the current one, with its cover.
/**
 * @param {ReturnType<typeof shell>} ui
 * @param {StageState} payload
 */
function nextRow(ui, payload) {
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

// blockEl is one active lyric block: a written line, or the timed words of one.
// The plain form carries only text, so this stays looser than a timed Line.
/**
 * @param {{ text: string, words?: import("./lyric-types.js").Word[] }[]} lines
 * @param {number} index
 */
export function blockEl(lines, index) {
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

// ringSlot appends a countdown slot and returns it with the child index it
// takes, so the frame can centre it without looking it up in the DOM.
/**
 * @param {ReturnType<typeof shell>} ui
 * @param {number} from
 * @param {number} to
 * @param {number} visibleFrom
 * @param {number} blockIndex
 */
export function ringSlot(ui, from, to, visibleFrom, blockIndex) {
  const slot = el("div", "ring-slot off");
  const ring = el("div", "ring");
  ring.append(el("span", "ring-count"));
  slot.append(ring);
  const child = ui.track.childElementCount;
  ui.track.append(slot);
  return { slot, ring, from, to, visibleFrom, blockIndex, child };
}

/** @param {import("./lyric-types.js").Payload | null} lyrics */
export function placeholder(lyrics) {
  const status = lyrics && lyrics.status;
  if (!lyrics) return "…";
  if (status === "looking_up") return "Looking up lyrics…";
  if (status === "instrumental") return "Instrumental";
  if (status === "not_found")
    return "No lyrics for this one. Sing it from memory.";
  if (status === "lookup_failed") return "Lyrics lookup failed.";
  return "";
}

// markWrappingLines pins the size of lines that would re-wrap at the active
// size, so a line never turns into two rows while it grows.
/** @param {ReturnType<typeof shell>} ui */
export function markWrappingLines(ui) {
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

function cssURL(url) {
  return String(url).replace(/["\\]/g, "");
}

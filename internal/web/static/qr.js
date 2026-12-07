// The invite QR shown on the stage during playback: the host drags it anywhere
// and resizes it from the corner handle. Placement is saved server-side, so a
// reload and a song change keep it.

import { el } from "./dom.js";

const DEFAULT_SIZE = 132;
const MIN_SIZE = 60;
const MAX_SIZE = 600;
const DEFAULT_OFFSET = 24;

const clamp = (value, min, max) => Math.min(Math.max(value, min), Math.max(min, max));

export function createQR() {
  const box = el("div", "qr-box");
  box.hidden = true;
  const img = el("img", "qr-img");
  img.alt = "Join the party";
  img.draggable = false;
  box.append(img, el("span", "qr-handle"));

  let dragging = false;
  let start = null;

  const place = (x, y, size) => {
    box.style.left = `${Math.round(x)}px`;
    box.style.top = `${Math.round(y)}px`;
    box.style.width = `${Math.round(size)}px`;
    box.style.height = `${Math.round(size)}px`;
  };

  const geometry = () => ({
    x: Math.round(parseFloat(box.style.left || "0")),
    y: Math.round(parseFloat(box.style.top || "0")),
    size: Math.round(parseFloat(box.style.width || String(DEFAULT_SIZE))),
  });

  // A lost save only means the stage keeps the old placement.
  const save = async () => {
    const { x, y, size } = geometry();
    const body = new URLSearchParams({ x: String(x), y: String(y), size: String(size) });
    try {
      await fetch("/stage/qr", { method: "POST", body });
    } catch {
      // offline for a moment: the next drag saves again
    }
  };

  box.addEventListener("pointerdown", (event) => {
    const resizing = event.target.classList.contains("qr-handle");
    dragging = true;
    start = {
      resizing,
      x: event.clientX,
      y: event.clientY,
      left: parseFloat(box.style.left || "0"),
      top: parseFloat(box.style.top || "0"),
      size: parseFloat(box.style.width || String(DEFAULT_SIZE)),
    };
    try {
      box.setPointerCapture(event.pointerId);
    } catch {
      // synthetic or already-released pointer: dragging still works
    }
    box.classList.toggle("resizing", resizing);
    event.preventDefault();
  });

  box.addEventListener("pointermove", (event) => {
    if (!start) return;
    if (start.resizing) {
      const size = clamp(start.size + (event.clientX - start.x), MIN_SIZE, MAX_SIZE);
      place(clamp(start.left, 0, window.innerWidth - size), clamp(start.top, 0, window.innerHeight - size), size);
      return;
    }
    place(
      clamp(start.left + (event.clientX - start.x), 0, window.innerWidth - start.size),
      clamp(start.top + (event.clientY - start.y), 0, window.innerHeight - start.size),
      start.size,
    );
  });

  const finish = () => {
    if (!start) return;
    start = null;
    box.classList.remove("resizing");
    save();
    dragging = false;
  };
  box.addEventListener("pointerup", finish);
  box.addEventListener("pointercancel", finish);

  return {
    box,
    dragging: () => dragging,
    // update shows the server's placement unless the host is mid-drag.
    /** @param {import("./stage-types.js").StageState} state */
    update(state) {
      if (!state.qr) {
        box.hidden = true;
        return;
      }
      box.hidden = false;
      if (img.src !== state.qr) img.src = state.qr;
      if (dragging) return;
      const size = state.qr_size >= MIN_SIZE ? state.qr_size : DEFAULT_SIZE;
      const x = state.qr_x >= 0 ? state.qr_x : DEFAULT_OFFSET;
      const y = state.qr_y >= 0 ? state.qr_y : DEFAULT_OFFSET;
      place(clamp(x, 0, window.innerWidth - size), clamp(y, 0, window.innerHeight - size), size);
    },
  };
}

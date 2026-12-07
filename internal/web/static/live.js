import { subscribe } from "./events.js";

// Push pages. The fragments already know how to refresh themselves from their
// own URLs, so a pushed revision just re-runs them; their slow poll keeps the
// page current when the stream cannot connect.
/** @type {HTMLElement | null} */
const page = document.querySelector("[data-events-kind]");
if (page && window.htmx) {
  subscribe(page.dataset.eventsKind, page.dataset.eventsSince, () => {
    htmx.trigger(document.body, "queue-updated");
  });
}

// Confirming a destructive form used to be an inline onsubmit, which the
// script-src 'self' policy blocks. Capture runs before htmx's own submit
// listener, so cancelling here stops the request.
document.addEventListener(
  "submit",
  (event) => {
    const prompt = event.target instanceof HTMLElement && event.target.dataset.confirm;
    if (prompt && !confirm(prompt)) event.preventDefault();
  },
  true,
);

// Toasts: the server renders one line of feedback per action. Marking each as
// live keeps a re-swap from restarting its timer, and the stack clears itself
// so a room page never keeps stale feedback.
const toastLifetime = 4000;

function drainToasts() {
  const toasts = /** @type {NodeListOf<HTMLElement>} */ (
    document.querySelectorAll("#toasts .toast:not([data-live])")
  );
  for (const toast of toasts) {
    toast.dataset.live = "1";
    setTimeout(() => toast.classList.add("out"), toastLifetime - 200);
    setTimeout(() => toast.remove(), toastLifetime);
  }
  syncNag();
}

document.body.addEventListener("htmx:afterSwap", drainToasts);

document.body.addEventListener("htmx:afterSettle", drainToasts);

// The no-lyrics nag is swapped into the toast column with every queue refresh,
// so its dismissal is remembered against the songs it named: a new song without
// lyrics asks again. Tapping its text points the queue at those songs.
const nagDismissed = "qk-lyrics-nag-dismissed";

function syncNag() {
  const nag = document.getElementById("lyrics-nag");
  if (!nag) return;
  try {
    nag.hidden = nag.dataset.lyricsNag === localStorage.getItem(nagDismissed);
  } catch {
    // Storage blocked: the nag simply comes back with the next swap.
  }
}

function spotQueue(nag) {
  for (const id of (nag.dataset.lyricsNag || "").split(",")) {
    const row = document.querySelector(`#queue [data-entry-id="${id}"]`);
    if (!row) continue;
    row.scrollIntoView({ block: "center", behavior: "smooth" });
    row.classList.add("spotlight");
    setTimeout(() => row.classList.remove("spotlight"), 2400);
  }
}

document.addEventListener("click", (event) => {
  if (!(event.target instanceof Element)) return;
  const nag = document.getElementById("lyrics-nag");
  if (event.target.closest("[data-nag-close]")) {
    if (!nag) return;
    try {
      localStorage.setItem(nagDismissed, nag.dataset.lyricsNag);
    } catch {
      // Storage blocked: dismissing lasts until the queue swaps again.
    }
    nag.hidden = true;
    return;
  }
  if (nag && event.target.closest("[data-nag-go]")) spotQueue(nag);
});

syncNag();

// Adding a song empties the search, so the next one starts from a blank box.
document.body.addEventListener("song-added", () => {
  const q = /** @type {HTMLInputElement | null} */ (document.getElementById("q"));
  if (q) q.value = "";
  const results = document.getElementById("results");
  if (results) results.replaceChildren();
});

// Search results float over the page instead of pushing the queue down, so a
// click outside them is what closes them.
document.addEventListener("click", (event) => {
  const results = document.getElementById("results");
  if (!results || results.childElementCount === 0) return;
  if (event.target instanceof Element && event.target.closest(".search-box")) return;
  results.replaceChildren();
});

// One dialog pastes lyrics for whichever queued song asked for them.
const lyricsDialog = /** @type {HTMLDialogElement | null} */ (
  document.getElementById("lyrics-dialog")
);
if (lyricsDialog) {
  const form = /** @type {HTMLFormElement} */ (
    lyricsDialog.querySelector("form")
  );
  const entry = /** @type {HTMLInputElement} */ (
    form.elements.namedItem("entry")
  );
  const text = /** @type {HTMLTextAreaElement} */ (
    form.elements.namedItem("text")
  );
  const genius = /** @type {HTMLAnchorElement} */ (
    lyricsDialog.querySelector("[data-lyrics-genius]")
  );

  document.addEventListener("click", (event) => {
    if (!(event.target instanceof Element)) return;
    const add = /** @type {HTMLElement | null} */ (
      event.target.closest("[data-lyrics-add]")
    );
    if (add) {
      entry.value = add.dataset.entry;
      lyricsDialog.querySelector("[data-lyrics-song]").textContent = add.dataset.song;
      genius.href = add.dataset.genius;
      text.value = "";
      lyricsDialog.showModal();
      text.focus();
      return;
    }
    if (event.target.closest("[data-dialog-close]")) lyricsDialog.close();
  });

  document.body.addEventListener("lyrics-saved", () => lyricsDialog.close());
}

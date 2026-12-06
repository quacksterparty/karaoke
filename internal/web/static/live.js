import { subscribe } from "./events.js";

// Push pages. The fragments already know how to refresh themselves from their
// own URLs, so a pushed revision just re-runs them; their slow poll keeps the
// page current when the stream cannot connect.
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
  for (const toast of document.querySelectorAll("#toasts .toast:not([data-live])")) {
    toast.dataset.live = "1";
    setTimeout(() => toast.classList.add("out"), toastLifetime - 200);
    setTimeout(() => toast.remove(), toastLifetime);
  }
}

document.body.addEventListener("htmx:afterSwap", drainToasts);
document.body.addEventListener("htmx:afterSettle", drainToasts);

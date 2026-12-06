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

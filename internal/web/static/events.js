// One EventSource per page. An event carries only a kind, a revision and a
// play ID: the page re-fetches its own fragment when the revision is newer, so
// a duplicate or a replayed older revision redraws nothing. EventSource
// reconnects by itself; every page keeps a slow poll as the fallback.

export function subscribe(kind, since, onChange) {
  if (!kind || !("EventSource" in window)) return null;
  const start = Number(since);
  let last = Number.isFinite(start) ? start : -1;
  const source = new EventSource(`/events?kind=${encodeURIComponent(kind)}&since=${last}`);
  source.onmessage = (message) => {
    let event;
    try {
      event = JSON.parse(message.data);
    } catch {
      return;
    }
    if (!(event.revision > last)) return;
    last = event.revision;
    onChange(event);
  };
  return source;
}

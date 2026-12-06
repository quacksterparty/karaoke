// The client half of the push contract: only a newer revision refreshes, so a
// duplicate or a replayed older event cannot re-render or restart an animation.
import test from "node:test";
import assert from "node:assert/strict";

import { subscribe } from "./events.js";

class FakeSource {
  constructor(url) {
    this.url = url;
    this.onmessage = null;
    FakeSource.last = this;
  }

  emit(revision) {
    this.onmessage({ data: JSON.stringify({ kind: "room", revision, play_id: 1 }) });
  }
}

test("pushes refresh only on a newer revision", () => {
  globalThis.window = { EventSource: FakeSource };
  globalThis.EventSource = FakeSource; // browsers alias the global
  const seen = [];
  const source = subscribe("room", 5, (event) => seen.push(event.revision));
  assert.equal(source.url, "/events?kind=room&since=5");

  source.emit(5); // duplicate of what the page already rendered
  source.emit(4); // replayed older revision
  source.emit(6);
  source.emit(6); // duplicate of the one just handled
  source.emit(7);

  assert.deepEqual(seen, [6, 7]);
  delete globalThis.window;
  delete globalThis.EventSource;
});

test("a page without a stream still gets a usable helper", () => {
  globalThis.window = {};
  assert.equal(subscribe("room", 0, () => {}), null);
  delete globalThis.window;
});

import test from "node:test";
import assert from "node:assert/strict";
import { apply, position, reset, state } from "./stage-state.js";

// Every payload is newer than the last, the way the server's revisions are.
let revision = 0;

const payload = (extra = {}) => {
  revision += 1;
  return { revision, position: 0, playing: true, ...extra };
};

const track = (playID, title, extra = {}) =>
  payload({
    play_id: playID,
    track: { title, artist: "Artist", duration_ms: 180000 },
    lyrics: { lines: [], status: "synced" },
    lyrics_revision: 1,
    ...extra,
  });

test("a new song rebuilds the shell and the lyric track", () => {
  reset();
  assert.deepEqual(apply(track(7, "Song A"), 1000), ["song", "lyrics"]);
  assert.equal(state.mode, "track");
});

test("a poll that changes nothing redraws nothing", () => {
  reset();
  apply(track(7, "Song A"), 1000);
  assert.deepEqual(apply(track(7, "Song A"), 1500), []);
});

test("a manual lyric cursor moves without relaying out", () => {
  reset();
  apply(track(7, "Song A", { cursor: 0, cursor_revision: 1 }), 1000);
  const dirty = apply(
    track(7, "Song A", { cursor: 1, cursor_revision: 2 }),
    1500,
  );
  assert.deepEqual(dirty, []);
  assert.equal(state.cursor, 1);
});

test("new lyrics for the same song relayout the track", () => {
  reset();
  apply(track(7, "Song A"), 1000);
  const next = {
    ...track(7, "Song A", { lyrics_revision: 2 }),
    lyrics: { lines: [{ start: 1, end: 2, text: "hi" }], status: "synced" },
  };
  assert.deepEqual(apply(next, 1500), ["lyrics"]);
  assert.equal(state.lyrics.lines.length, 1);
});

test("a retry of the same song drops the previous lyrics", () => {
  reset();
  apply(track(7, "Song A"), 1000);
  const retry = payload({
    play_id: 8,
    track: { title: "Song A", artist: "Artist", duration_ms: 180000 },
  });
  assert.deepEqual(apply(retry, 1500), ["song", "lyrics"]);
  assert.equal(state.lyrics, null);
});

test("an older revision is ignored", () => {
  reset();
  const first = track(7, "Song A");
  apply(first, 1000);
  assert.equal(apply({ ...first, revision: first.revision - 1 }, 1500), null);
});

test("idle redraws only when its queue or invite changes", () => {
  reset();
  const idle = { join_url: "http://x/join/abc" };
  assert.deepEqual(apply(payload({ idle, queue: [] }), 1000), ["idle"]);
  assert.deepEqual(apply(payload({ idle, queue: [] }), 1500), []);
  assert.deepEqual(apply(payload({ idle, queue: [{ title: "A" }] }), 2000), [
    "idle",
  ]);
});

test("a song after idle counts as new", () => {
  reset();
  apply(track(7, "Song A"), 1000);
  apply(payload({ idle: { join_url: "http://x" }, queue: [] }), 1500);
  assert.deepEqual(apply(track(7, "Song A"), 2000), ["song", "lyrics"]);
});

test("the clock ignores poll jitter and follows a seek", () => {
  reset();
  apply(track(7, "Song A", { position: 30, playing: true }), 10000);
  assert.equal(position(10000), 30);
  assert.equal(position(12000), 32);
  apply(track(7, "Song A", { position: 31, playing: true }), 12000);
  assert.equal(position(12000), 32);
  apply(track(7, "Song A", { position: 90, playing: true }), 13000);
  assert.equal(position(13000), 90);
});

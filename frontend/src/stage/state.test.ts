// Ported case for case from internal/web/static/stage-state.test.js. Each case
// gets a fresh stage, and every payload is newer than the last, the way the
// server's revisions are. Revisions and attempt ids are decimal strings now, so
// the cases pin exact comparison instead of float rounding.

import { beforeEach, describe, expect, it } from "vitest";
import type { StageQueue, StageTrack } from "../lib/api-types";
import { createStage } from "./state";
import type { Stage, StagePayload } from "./state";

let stage: Stage;
let revision = 0n;

beforeEach(() => {
  stage = createStage();
  revision = 0n;
});

const payload = (extra: Partial<StagePayload> = {}): StagePayload => {
  revision += 1n;
  return {
    revision: String(revision),
    play_id: "0",
    position: 0,
    playing: true,
    lyrics_revision: "0",
    ...extra,
  };
};

const songTrack = (title: string): StageTrack => ({
  title,
  artist: "Artist",
  requester: "",
  duration_ms: 180000,
  cover_url: "",
});

const track = (
  playID: string,
  title: string,
  extra: Partial<StagePayload> = {},
): StagePayload =>
  payload({
    play_id: playID,
    track: songTrack(title),
    lyrics: { lines: [], status: "synced" },
    lyrics_revision: "1",
    ...extra,
  });

describe("stage state", () => {
  it("a new song rebuilds the shell and the lyric track", () => {
    expect(stage.apply(track("7", "Song A"), 1000)).toEqual(["song", "lyrics"]);
    expect(stage.mode).toBe("track");
  });

  it("a poll that changes nothing redraws nothing", () => {
    stage.apply(track("7", "Song A"), 1000);
    expect(stage.apply(track("7", "Song A"), 1500)).toEqual([]);
  });

  it("a manual lyric cursor moves without relaying out", () => {
    stage.apply(track("7", "Song A", { cursor: 0, cursor_revision: "1" }), 1000);
    const dirty = stage.apply(track("7", "Song A", { cursor: 1, cursor_revision: "2" }), 1500);
    expect(dirty).toEqual([]);
    expect(stage.cursor).toBe(1);
  });

  it("new lyrics for the same song relayout the track", () => {
    stage.apply(track("7", "Song A"), 1000);
    const next: StagePayload = {
      ...track("7", "Song A", { lyrics_revision: "2" }),
      lyrics: { lines: [{ start: 1, end: 2, text: "hi" }], status: "synced" },
    };
    expect(stage.apply(next, 1500)).toEqual(["lyrics"]);
    expect(stage.lyrics?.lines?.length).toBe(1);
  });

  it("a retry of the same song drops the previous lyrics", () => {
    stage.apply(track("7", "Song A"), 1000);
    const retry = payload({ play_id: "8", track: songTrack("Song A") });
    expect(stage.apply(retry, 1500)).toEqual(["song", "lyrics"]);
    expect(stage.lyrics).toBeNull();
  });

  it("a new attempt never keeps the old lines when revisions coincide", () => {
    stage.apply(track("7", "Song A", { lyrics_revision: "4" }), 1000);
    // A different song can carry the same per-entry lyric revision; omitting the
    // payload must still clear the previous lines rather than show them.
    const next = payload({ play_id: "8", track: songTrack("Song B"), lyrics_revision: "4" });
    expect(stage.apply(next, 1500)).toEqual(["song", "lyrics"]);
    expect(stage.lyrics).toBeNull();
    expect(stage.lyricsRevision).toBeNull();
  });

  it("an older revision is ignored", () => {
    const first = track("7", "Song A");
    stage.apply(first, 1000);
    const older = String(BigInt(first.revision) - 1n);
    expect(stage.apply({ ...first, revision: older }, 1500)).toBeNull();
  });

  it("a fresher sample at the same revision still moves the clock", () => {
    stage.apply(track("7", "Song A", { position: 10, playing: true }), 10000);
    const same = track("7", "Song A", { position: 12, playing: true });
    same.revision = String(revision);
    expect(stage.apply(same, 12000)).toEqual([]);
    expect(stage.position(12000)).toBe(12);
  });

  it("opaque ids past the safe integer range stay distinct", () => {
    const first = track("9007199254740993", "Song A");
    stage.apply(first, 1000);
    const second = payload({ play_id: "9007199254740992", track: songTrack("Song A") });
    expect(stage.apply(second, 1500)).toEqual(["song", "lyrics"]);
    expect(stage.trackPlayID).toBe("9007199254740992");
  });

  it("idle redraws only when its queue or invite changes", () => {
    const idle = { join_url: "http://x/join/abc", qr: "" };
    expect(stage.apply(payload({ idle, queue: [] }), 1000)).toEqual(["idle"]);
    expect(stage.apply(payload({ idle, queue: [] }), 1500)).toEqual([]);
    const queued: StageQueue = {
      name: "",
      title: "A",
      artist: "",
      cover_url: "",
      boosted: false,
      current: false,
      position: 0,
    };
    expect(stage.apply(payload({ idle, queue: [queued] }), 2000)).toEqual(["idle"]);
  });

  it("the same idle screen after a song replaces the song", () => {
    const idle = { join_url: "http://x/join/abc", qr: "" };
    stage.apply(payload({ idle, queue: [] }), 1000);
    stage.apply(track("7", "Song A"), 1500);
    // The last song ended back on the join screen the stage started on: the
    // unchanged invite must still clear the song.
    expect(stage.apply(payload({ idle, queue: [] }), 2000)).toEqual(["idle"]);
    expect(stage.mode).toBe("idle");
  });

  it("a song after idle counts as new", () => {
    stage.apply(track("7", "Song A"), 1000);
    stage.apply(payload({ idle: { join_url: "http://x", qr: "" }, queue: [] }), 1500);
    expect(stage.apply(track("7", "Song A"), 2000)).toEqual(["song", "lyrics"]);
  });

  it("the clock ignores poll jitter and follows a seek", () => {
    stage.apply(track("7", "Song A", { position: 30, playing: true }), 10000);
    expect(stage.position(10000)).toBe(30);
    expect(stage.position(12000)).toBe(32);
    stage.apply(track("7", "Song A", { position: 31, playing: true }), 12000);
    expect(stage.position(12000)).toBe(32);
    stage.apply(track("7", "Song A", { position: 90, playing: true }), 13000);
    expect(stage.position(13000)).toBe(90);
  });
});

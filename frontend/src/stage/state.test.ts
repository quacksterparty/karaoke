import { describe, expect, it } from "vitest";
import type { StageTrack } from "../lib/api-types";
import type { Payload } from "../lib/lyric-types";
import { applyPlayback, applyStagePlayback, positionAt } from "./state";

const track: StageTrack = {
  title: "Song",
  artist: "Artist",
  requester: "",
  duration_ms: 180_000,
  cover_url: "",
};
const lyrics: Payload = {
  status: "synced",
  lines: [{ start: 1, end: 2, text: "hi" }],
};
const sample = {
  play_id: "7",
  track,
  playing: true,
  position: 0,
  sampled_at: 0,
  lyrics_revision: "1",
};

describe("stage playback", () => {
  it("reuses unchanged lyrics on same-attempt samples", () => {
    const first = applyPlayback(null, { ...sample, lyrics }, 1000);
    expect(applyPlayback(first, sample, 1500)?.lyrics).toBe(lyrics);
    const duplicate = { ...lyrics };
    expect(
      applyPlayback(first, { ...sample, lyrics: duplicate }, 2000)?.lyrics,
    ).toBe(lyrics);
  });

  it("accepts new lyrics for the same attempt", () => {
    const first = applyPlayback(null, { ...sample, lyrics }, 1000);
    const updated: Payload = { status: "plain_only", plain: "new words" };
    const next = applyPlayback(
      first,
      { ...sample, lyrics_revision: "2", lyrics: updated },
      1500,
    );
    expect(next?.lyrics).toBe(updated);
    expect(next?.lyricsRevision).toBe("2");
  });

  it("drops the previous song’s lyrics and clock on a new attempt", () => {
    const first = applyPlayback(
      null,
      { ...sample, play_id: "9007199254740992", lyrics },
      1000,
    );
    const next = applyPlayback(
      first,
      { ...sample, play_id: "9007199254740993" },
      2000,
    );
    expect(next?.playID).toBe("9007199254740993");
    expect(next?.position).toBe(0);
    expect(next?.lyrics).toBeNull();
    expect(next?.lyricsRevision).toBeNull();
  });

  it("clears playback on idle and accepts the lyrics on the next track", () => {
    const first = applyPlayback(null, { ...sample, lyrics }, 1000);
    const idle = applyPlayback(
      first,
      { ...sample, idle: { join_url: "", qr: "" } },
      1500,
    );
    expect(idle).toBeNull();
    expect(applyPlayback(idle, { ...sample, lyrics }, 2000)?.lyrics).toBe(
      lyrics,
    );
  });

  it("ignores small poll jitter but follows a seek on the same attempt", () => {
    const first = applyPlayback(null, { ...sample, position: 30 }, 1000)!;
    expect(positionAt(first, 3000)).toBe(32);
    const jitter = applyPlayback(first, { ...sample, position: 31 }, 3000)!;
    expect(positionAt(jitter, 3000)).toBe(32);
    const seek = applyPlayback(jitter, { ...sample, position: 20 }, 4000)!;
    expect(positionAt(seek, 4000)).toBe(20);
  });

  it("does not rewind a pushed clock when a delayed snapshot supplies new lyrics", () => {
    const initial = applyPlayback(null, { ...sample, lyrics }, 1000)!;
    const push = {
      revision: "4",
      play_id: "7",
      available: true,
      playing: false,
      position: 21,
      sampled_at: 20,
    };
    const pushed = applyStagePlayback(initial, push, 1200)!;
    expect(applyStagePlayback(pushed, { ...push, play_id: "8" }, 1300)).toBe(pushed);
    expect(applyStagePlayback(pushed, { ...push, position: 0, sampled_at: 19 }, 1300)).toBe(pushed);

    const lyrics2: Payload = { status: "plain_only", plain: "new words" };
    const delayed = applyPlayback(
      pushed,
      { ...sample, sampled_at: 19, lyrics_revision: "2", lyrics: lyrics2 },
      1500,
    )!;
    expect(delayed.lyrics).toBe(lyrics2);
    expect(delayed.playing).toBe(false);
    expect(positionAt(delayed, 5000)).toBe(21);
  });

  it("freezes the current position when the stream reports an unavailable sample", () => {
    const initial = applyPlayback(null, { ...sample, position: 10 }, 1000);
    const unavailable = applyStagePlayback(initial, {
      revision: "4",
      play_id: "7",
      available: false,
      playing: false,
      position: 0,
      sampled_at: 1,
    }, 2000)!;
    expect(unavailable.playing).toBe(false);
    expect(positionAt(unavailable, 5000)).toBe(11);
  });

  it("holds the clock when paused and caps it at the track length", () => {
    const paused = applyPlayback(
      null,
      { ...sample, position: 20, playing: false },
      1000,
    )!;
    expect(positionAt(paused, 3000)).toBe(20);
    const ending = applyPlayback(null, { ...sample, position: 179 }, 1000)!;
    expect(positionAt(ending, 3000)).toBe(180);
  });
});

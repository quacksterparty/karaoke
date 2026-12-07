// The stage's state half: what /stage/state told us last, and the playback
// clock derived from it. No DOM and no browser globals, so node --test can
// drive it: the caller passes the time, apply() returns what to redraw.

import { followPosition } from "./lyrics.js";

function fresh() {
  return {
    lastRevision: -1,
    mode: "idle",
    trackKey: "",
    trackPlayID: "",
    lyrics: null,
    lyricsRevision: -1,
    cursor: 0,
    cursorRevision: -1,
    partyState: "",
    anchor: { position: 0, at: 0, playing: false },
    duration: 0,
    idleSignature: "",
  };
}

export const state = fresh();

// reset returns state to its first-load values; the tests use it between cases.
export function reset() {
  Object.assign(state, fresh());
}

// position extrapolates the playback clock from the last anchor.
export function position(now) {
  const { anchor } = state;
  const t = anchor.position + (anchor.playing ? (now - anchor.at) / 1000 : 0);
  return state.duration > 0 ? Math.min(t, state.duration) : t;
}

// apply folds one payload into state and returns the parts of the page it
// invalidated (any of "idle", "song", "lyrics"), or null when that revision is
// already on screen. It draws nothing: paint is the only drawer.
/**
 * @param {import("./stage-types.js").StageState} payload
 * @param {number} now
 * @returns {string[] | null}
 */
export function apply(payload, now) {
  if (payload.revision < state.lastRevision) return null;
  state.lastRevision = payload.revision;
  state.partyState = payload.state || "";
  if (
    typeof payload.cursor === "number" &&
    payload.cursor_revision !== state.cursorRevision
  ) {
    state.cursor = payload.cursor;
    state.cursorRevision = payload.cursor_revision;
  }
  state.anchor.position = followPosition(
    position(now),
    payload.position || 0,
    1.5,
  );
  state.anchor.at = now;
  state.anchor.playing = !!payload.playing;
  state.duration = (payload.track && payload.track.duration_ms / 1000) || 0;

  const dirty = [];
  if (payload.idle || !payload.track) {
    const signature =
      JSON.stringify(payload.queue || []) +
      (payload.idle ? payload.idle.join_url : "");
    state.mode = "idle";
    state.trackKey = "";
    state.trackPlayID = "";
    if (signature !== state.idleSignature) {
      state.idleSignature = signature;
      dirty.push("idle");
    }
    return dirty;
  }

  state.mode = "track";
  const key = `${payload.play_id}:${payload.track.title}`;
  if (key !== state.trackKey) {
    state.trackKey = key;
    dirty.push("song");
  }
  const playID = String(payload.play_id);
  if (playID !== state.trackPlayID) {
    // A new attempt means new lyrics: never keep the previous song's lines.
    state.trackPlayID = playID;
    state.lyrics = payload.lyrics || null;
    state.lyricsRevision = payload.lyrics ? payload.lyrics_revision : -1;
    dirty.push("lyrics");
  } else if (
    payload.lyrics &&
    payload.lyrics_revision !== state.lyricsRevision
  ) {
    state.lyrics = payload.lyrics;
    state.lyricsRevision = payload.lyrics_revision;
    dirty.push("lyrics");
  }
  return dirty;
}

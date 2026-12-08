// The stage's state half: what /stage/state told us last, and the playback
// clock derived from it. No DOM and no browser globals: the caller passes the
// time and apply() returns what to redraw.
//
// Ported from internal/web/static/stage-state.js. The singleton became a
// factory so a stage, a test and a second renderer cannot share one clock.
// Revisions arrive as decimal strings and are compared exactly: the renderer
// must never round an attempt id or a revision into a float.

import type { Payload } from "../lib/lyric-types.js";
import type { StageState } from "../lib/api-types";
import { followPosition } from "./lyrics.js";

/**
 * StagePayload is the part of the polled snapshot apply() reads. The required
 * fields are always on the wire; the optional ones are omitted by idle payloads
 * or only needed once a track exists.
 */
export type StagePayload = Pick<
  StageState,
  "revision" | "play_id" | "position" | "playing" | "lyrics_revision"
> &
  Partial<
    Pick<
      StageState,
      "state" | "queue" | "idle" | "track" | "lyrics" | "cursor" | "cursor_revision"
    >
  >;

/** DirtyPart names the page parts one payload invalidated. */
export type DirtyPart = "idle" | "song" | "lyrics";

export type StageMode = "idle" | "track";

export interface Anchor {
  position: number;
  at: number;
  playing: boolean;
}

export interface Stage {
  /** The revision on screen, or null before the first payload. */
  lastRevision: string | null;
  mode: StageMode;
  trackKey: string;
  trackPlayID: string;
  lyrics: Payload | null;
  /** The lyric revision on screen, or null when this attempt has no lyrics yet. */
  lyricsRevision: string | null;
  cursor: number;
  cursorRevision: string | null;
  partyState: string;
  anchor: Anchor;
  duration: number;
  idleSignature: string;
  // position extrapolates the playback clock from the last anchor.
  position(now: number): number;
  // apply folds one payload into the state and returns the parts it
  // invalidated, or null when that revision is already on screen. It draws
  // nothing: paint is the only drawer.
  apply(payload: StagePayload, now: number): DirtyPart[] | null;
}

/** compareRevision orders two decimal revisions exactly: -1, 0 or 1. */
export function compareRevision(a: string, b: string): number {
  const left = BigInt(a);
  const right = BigInt(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

export function createStage(): Stage {
  const stage: Stage = {
    lastRevision: null,
    mode: "idle",
    trackKey: "",
    trackPlayID: "",
    lyrics: null,
    lyricsRevision: null,
    cursor: 0,
    cursorRevision: null,
    partyState: "",
    anchor: { position: 0, at: 0, playing: false },
    duration: 0,
    idleSignature: "",
    position(now) {
      return positionOf(stage, now);
    },
    apply(payload, now) {
      return applyTo(stage, payload, now);
    },
  };
  return stage;
}

function positionOf(stage: Stage, now: number): number {
  const { anchor } = stage;
  const t = anchor.position + (anchor.playing ? (now - anchor.at) / 1000 : 0);
  return stage.duration > 0 ? Math.min(t, stage.duration) : t;
}

function applyTo(stage: Stage, payload: StagePayload, now: number): DirtyPart[] | null {
  // An equal revision is a fresh sample of the same party: it moves the clock.
  // Only an older revision is stale.
  if (stage.lastRevision !== null && compareRevision(payload.revision, stage.lastRevision) < 0) {
    return null;
  }
  stage.lastRevision = payload.revision;
  stage.partyState = payload.state ?? "";
  if (
    typeof payload.cursor === "number" &&
    payload.cursor_revision !== undefined &&
    payload.cursor_revision !== stage.cursorRevision
  ) {
    stage.cursor = payload.cursor;
    stage.cursorRevision = payload.cursor_revision;
  }
  stage.anchor.position = followPosition(positionOf(stage, now), payload.position || 0, 1.5);
  stage.anchor.at = now;
  stage.anchor.playing = payload.playing;
  stage.duration = (payload.track?.duration_ms ?? 0) / 1000;

  const dirty: DirtyPart[] = [];
  if (payload.idle !== undefined || payload.track === undefined) {
    const signature = JSON.stringify(payload.queue ?? []) + (payload.idle?.join_url ?? "");
    // The same join screen after a song still has to replace the song: leaving
    // the track is a redraw even when the idle box has not changed.
    const fromSong = stage.mode !== "idle";
    stage.mode = "idle";
    stage.trackKey = "";
    stage.trackPlayID = "";
    if (fromSong || signature !== stage.idleSignature) {
      stage.idleSignature = signature;
      dirty.push("idle");
    }
    return dirty;
  }

  stage.mode = "track";
  const key = `${payload.play_id}:${payload.track.title}`;
  if (key !== stage.trackKey) {
    stage.trackKey = key;
    dirty.push("song");
  }
  const playID = payload.play_id;
  if (playID !== stage.trackPlayID) {
    // A new attempt means new lyrics: never keep the previous song's lines,
    // even when both songs happen to carry the same lyric revision.
    stage.trackPlayID = playID;
    stage.lyrics = payload.lyrics ?? null;
    stage.lyricsRevision = payload.lyrics ? payload.lyrics_revision : null;
    dirty.push("lyrics");
  } else if (payload.lyrics !== undefined && payload.lyrics_revision !== stage.lyricsRevision) {
    stage.lyrics = payload.lyrics;
    stage.lyricsRevision = payload.lyrics_revision;
    dirty.push("lyrics");
  }
  return dirty;
}

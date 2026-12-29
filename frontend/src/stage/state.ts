import type { StagePlayback, StageState } from "../lib/api-types";
import type { Payload } from "../lib/lyric-types";
import { followPosition } from "./lyrics";

type PlaybackSample = Pick<
  StageState,
  | "play_id"
  | "position"
  | "playing"
  | "sampled_at"
  | "lyrics_revision"
  | "track"
  | "idle"
  | "lyrics"
>;

export type Playback = {
  playID: string;
  position: number;
  at: number;
  sampledAt: number;
  playing: boolean;
  duration: number;
  lyrics: Payload | null;
  lyricsRevision: string | null;
};

export function positionAt(sample: Playback, now: number): number {
  const elapsed = sample.playing ? Math.max(0, now - sample.at) / 1000 : 0;
  const position = sample.position + elapsed;
  return sample.duration > 0 ? Math.min(position, sample.duration) : position;
}

export function applyPlayback(
  previous: Playback | null,
  sample: PlaybackSample,
  now: number,
): Playback | null {
  if (sample.idle || !sample.track) return null;

  const sameAttempt = previous?.playID === sample.play_id ? previous : null;
  const newLyrics =
    sample.lyrics !== undefined &&
    sample.lyrics_revision !== sameAttempt?.lyricsRevision;
  // A slow snapshot can still update lyrics, but not a more recent push clock.
  const clock = sameAttempt && sample.sampled_at < sameAttempt.sampledAt
    ? sameAttempt
    : anchor(sameAttempt, sample, now);

  return {
    ...clock,
    playID: sample.play_id,
    duration: sample.track.duration_ms / 1000,
    lyrics: newLyrics ? (sample.lyrics ?? null) : (sameAttempt?.lyrics ?? null),
    lyricsRevision: newLyrics
      ? sample.lyrics_revision
      : (sameAttempt?.lyricsRevision ?? null),
  };
}

export function applyStagePlayback(
  current: Playback | null,
  sample: StagePlayback,
  now: number,
): Playback | null {
  if (!current || sample.play_id !== current.playID || sample.sampled_at <= current.sampledAt) {
    return current;
  }
  const clock = sample.available
    ? anchor(current, sample, now)
    : { position: positionAt(current, now), at: now, playing: false, sampledAt: sample.sampled_at };
  return { ...current, ...clock };
}

function anchor(
  current: Playback | null,
  sample: Pick<StagePlayback, "position" | "playing" | "sampled_at">,
  now: number,
): Pick<Playback, "position" | "at" | "playing" | "sampledAt"> {
  return {
    position: current ? followPosition(positionAt(current, now), sample.position) : sample.position,
    at: now,
    playing: sample.playing,
    sampledAt: sample.sampled_at,
  };
}

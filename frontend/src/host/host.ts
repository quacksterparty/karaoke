import type { HostState, NowPlaying } from "../lib/api-types";

// Small, browser-free decisions the host console makes from a snapshot, so the
// rules are tested without mounting a component.

/** The playback attempt on screen. Skip may name only this one. */
export function shownAttempt(now: NowPlaying | undefined): string | null {
  return now?.play_id ?? null;
}

/** Why Start is unavailable, or "" when it can start. */
export function startBlocked(state: HostState | null): string {
  if (state === null || state.active || state.output_ready) {
    return "";
  }
  return "Pick the room output first.";
}

/** The party state the console shows, or that there is no party yet. */
export function partyLabel(state: HostState | null): string {
  if (state === null) {
    return "loading";
  }
  return state.active ? state.state : "no party";
}

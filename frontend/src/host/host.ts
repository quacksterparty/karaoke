import { ApiError } from "../lib/api";
import type { HostState, NowPlaying } from "../lib/api-types";

// Small, browser-free decisions the host console makes from a snapshot, so the
// rules are tested without mounting a component.

/**
 * sessionLost is the loss of the host role: a missing session (401), or the
 * host-role refusal (403 "forbidden") Go sends while another role's cookie
 * remains. Ownership ("not_your_entry"), Origin ("bad_origin") and any other
 * 403 answer one action, not the role, and must not clear the console.
 */
export function sessionLost(err: unknown): boolean {
  if (!(err instanceof ApiError)) {
    return false;
  }
  return err.status === 401 || (err.status === 403 && err.code === "forbidden");
}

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

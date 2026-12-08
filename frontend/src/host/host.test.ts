import { describe, expect, it } from "vitest";
import { ApiError } from "../lib/api";
import type { HostState, NowPlaying } from "../lib/api-types";
import { partyLabel, sessionLost, shownAttempt, startBlocked } from "./host";

const now: NowPlaying = {
  play_id: "3",
  entry_id: "40",
  title: "Bohemian Rhapsody",
  artist: "Queen",
  album: "A Night at the Opera",
  cover_url: "",
  requester: "Ada",
  duration_ms: 355000,
  playing: true,
  position: 12.5,
  lyrics: {
    status: "timed",
    lines: [{ start: 8, text: "first timed line" }],
    plain: [],
    cursor: 0,
    credit: "fixture",
    can_edit: true,
  },
};

const inactive: HostState = {
  revision: "7",
  active: false,
  state: "",
  invite_url: "",
  invite_qr: "",
  output: "fake player (development)",
  output_id: "",
  output_ready: true,
  queue: [],
};

describe("shownAttempt", () => {
  it("names only the attempt that is on screen", () => {
    expect(shownAttempt(now)).toBe("3");
    expect(shownAttempt(undefined)).toBeNull();
  });
});

describe("startBlocked", () => {
  it("asks for an output only when no party exists and none is selected", () => {
    expect(startBlocked(null)).toBe("");
    expect(startBlocked(inactive)).toBe("");
    expect(startBlocked({ ...inactive, output_ready: false, output: "none selected" })).toBe(
      "Pick the room output first.",
    );
    expect(startBlocked({ ...inactive, active: true, state: "idle" })).toBe("");
  });
});

describe("partyLabel", () => {
  it("distinguishes loading, no party and a live state", () => {
    expect(partyLabel(null)).toBe("loading");
    expect(partyLabel(inactive)).toBe("no party");
    expect(partyLabel({ ...inactive, active: true, state: "paused" })).toBe("paused");
  });
});

describe("sessionLost", () => {
  it("treats a missing session and the host-role refusal as a lost role", () => {
    expect(sessionLost(new ApiError(401, "unauthenticated", "Sign in."))).toBe(true);
    expect(sessionLost(new ApiError(403, "forbidden", "Sign in as the host to use the console."))).toBe(true);
  });

  it("keeps one-action refusals from clearing the console", () => {
    expect(sessionLost(new ApiError(409, "stale_attempt", "The song changed."))).toBe(false);
    expect(sessionLost(new ApiError(403, "not_your_entry", "Only the requester."))).toBe(false);
    expect(sessionLost(new ApiError(403, "bad_origin", "Origin not allowed."))).toBe(false);
    expect(sessionLost(new ApiError(403, "bad_request", "Something else."))).toBe(false);
    expect(sessionLost(new ApiError(0, "network", "Could not reach the party server."))).toBe(false);
  });
});

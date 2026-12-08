import { describe, expect, it } from "vitest";
import type { NowLyrics } from "../lib/api-types";
import {
  activeTimedLine,
  elapsedSeconds,
  geniusURL,
  lyricMode,
  nagKey,
  nagVisible,
  offersPaste,
  orderedTimedLines,
  shouldReveal,
  showsManualControls,
} from "./lyrics";

function lyrics(over: Partial<NowLyrics>): NowLyrics {
  return {
    status: "looking_up",
    lines: [],
    plain: [],
    cursor: 0,
    credit: "",
    can_edit: true,
    ...over,
  };
}

const timed = lyrics({
  status: "timed",
  lines: [
    { start: 8, text: "first timed line" },
    { start: 16, text: "second timed line" },
    { start: 16.2, text: "backing vocal" },
  ],
  credit: "lrclib",
});

describe("lyricMode", () => {
  it("keeps the provider modes apart and treats empty text as missing", () => {
    expect(lyricMode(timed)).toBe("timed");
    expect(lyricMode(lyrics({ status: "plain_only", plain: ["one"] }))).toBe("plain");
    expect(lyricMode(lyrics({ status: "instrumental" }))).toBe("instrumental");
    expect(lyricMode(lyrics({ status: "looking_up" }))).toBe("looking_up");
    expect(lyricMode(lyrics({ status: "" }))).toBe("looking_up");
    expect(lyricMode(lyrics({ status: "not_found" }))).toBe("missing");
    expect(lyricMode(lyrics({ status: "lookup_failed" }))).toBe("missing");
  });

  it("does not call a timed or manual song with no lines readable", () => {
    expect(lyricMode(lyrics({ status: "timed", lines: [] }))).toBe("missing");
    expect(lyricMode(lyrics({ status: "plain_only", plain: [] }))).toBe("missing");
  });
});

describe("activeTimedLine", () => {
  it("follows the timed lines and starts on the first one", () => {
    expect(activeTimedLine(timed, 0)).toBe(-1);
    expect(activeTimedLine(timed, 7.9)).toBe(-1);
    expect(activeTimedLine(timed, 8)).toBe(0);
    expect(activeTimedLine(timed, 15.9)).toBe(0);
    expect(activeTimedLine(timed, 16)).toBe(1);
    expect(activeTimedLine(timed, 16.2)).toBe(2);
    expect(activeTimedLine(timed, 300)).toBe(2);
  });

  it("orders lines by start even if a provider sends them unsorted", () => {
    const unsorted = lyrics({
      status: "timed",
      lines: [
        { start: 20, text: "later" },
        { start: 5, text: "earlier" },
      ],
    });
    const displayed = orderedTimedLines(unsorted);
    expect(displayed[activeTimedLine(unsorted, 10)]?.text).toBe("earlier");
    expect(displayed[activeTimedLine(unsorted, 25)]?.text).toBe("later");
    expect(unsorted.lines[0]?.text).toBe("later");
  });

  it("has nothing active without timed lines", () => {
    expect(activeTimedLine(lyrics({ status: "plain_only", plain: ["one"] }), 30)).toBe(-1);
  });
});

describe("elapsedSeconds", () => {
  it("extrapolates a playing sample and stands still when paused", () => {
    const playing = { position: 12, at: 1000, playing: true };
    expect(elapsedSeconds(playing, 3500)).toBe(14.5);
    expect(elapsedSeconds({ ...playing, playing: false }, 3500)).toBe(12);
  });

  it("keeps the sample when the clock reading is unusable", () => {
    expect(elapsedSeconds({ position: 12, at: 1000, playing: true }, Number.NaN)).toBe(12);
  });
});

describe("shouldReveal", () => {
  const box = { scrollTop: 100, clientHeight: 200 };

  it("scrolls only when the line is outside the viewport", () => {
    expect(shouldReveal(box, { offsetTop: 150, offsetHeight: 20 })).toBe(false);
    expect(shouldReveal(box, { offsetTop: 90, offsetHeight: 20 })).toBe(true);
    expect(shouldReveal(box, { offsetTop: 290, offsetHeight: 20 })).toBe(true);
  });
});

describe("capabilities", () => {
  it("offers paste only for a missing song this viewer may edit", () => {
    expect(offersPaste(lyrics({ status: "not_found" }))).toBe(true);
    expect(offersPaste(lyrics({ status: "not_found", can_edit: false }))).toBe(false);
    expect(offersPaste(timed)).toBe(false);
    expect(offersPaste(lyrics({ status: "looking_up" }))).toBe(false);
  });

  it("shows manual controls only for a manual song this viewer may drive", () => {
    const plain = lyrics({ status: "plain_only", plain: ["one", "two"] });
    expect(showsManualControls(plain)).toBe(true);
    expect(showsManualControls({ ...plain, can_edit: false })).toBe(false);
    expect(showsManualControls(lyrics({ status: "not_found" }))).toBe(false);
  });
});

describe("geniusURL", () => {
  it("searches for the song and escapes the query", () => {
    expect(geniusURL({ title: "Take On Me", artist: "a-ha" })).toBe(
      "https://genius.com/search?q=a-ha%20Take%20On%20Me",
    );
  });
});

describe("nag", () => {
  it("is keyed to the exact set of songs it named", () => {
    expect(nagKey(["4", "9"])).toBe("4,9");
    expect(nagVisible(["4", "9"], "4,9")).toBe(false);
    expect(nagVisible(["4", "9"], "4")).toBe(true);
    expect(nagVisible([], "")).toBe(false);
  });
});

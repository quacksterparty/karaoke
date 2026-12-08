// Pure decisions for the shared phone lyric card: no DOM, no clock and no
// fetch, so the timing and permission rules are testable on their own. Timing
// math is the stage's, imported rather than copied.

import type { NowLyrics } from "../lib/api-types";
import { activeIndex } from "../stage/lyrics";

/** PasteTarget is the song a dialog is open for; entryID is what Go writes to. */
export type PasteTarget = { entryID: string; title: string; artist: string };

/** WriteResult is one lyric write's outcome, ready for the card to show. */
export type WriteResult = { ok: true; message: string } | { ok: false; message: string };

/** LyricMode is the presentation branch: empty timed/manual text is missing. */
export type LyricMode = "timed" | "plain" | "instrumental" | "looking_up" | "missing";

/**
 * lyricMode maps the provider status onto what the card shows. A timed or
 * manual song with no lines is as empty as a failed lookup, which is what the
 * legacy card offered to paste over.
 */
export function lyricMode(lyrics: NowLyrics): LyricMode {
  switch (lyrics.status) {
    case "timed":
      return lyrics.lines.length > 0 ? "timed" : "missing";
    case "plain_only":
      return lyrics.plain.length > 0 ? "plain" : "missing";
    case "instrumental":
      return "instrumental";
    case "looking_up":
    case "":
      return "looking_up";
    default:
      // not_found and lookup_failed: the requester can still paste text.
      return "missing";
  }
}

export function orderedTimedLines(lyrics: NowLyrics): NowLyrics["lines"] {
  return [...lyrics.lines].sort((a, b) => a.start - b.start);
}

/** activeTimedLine is the last timed line that has started by t, or -1. */
export function activeTimedLine(lyrics: NowLyrics, t: number): number {
  return activeIndex(orderedTimedLines(lyrics), t);
}

export type PlaybackAnchor = { position: number; at: number; playing: boolean };

/** elapsedSeconds extrapolates the playback anchor; a paused song stands still. */
export function elapsedSeconds(anchor: PlaybackAnchor, nowMs: number): number {
  const span = anchor.playing ? (nowMs - anchor.at) / 1000 : 0;
  return Number.isFinite(span) ? anchor.position + span : anchor.position;
}

/**
 * shouldReveal scrolls only when the active line is out of sight, so a reader
 * who scrolled ahead is not yanked back on the next line.
 */
export function shouldReveal(
  box: { scrollTop: number; clientHeight: number },
  line: { offsetTop: number; offsetHeight: number },
): boolean {
  const top = line.offsetTop;
  return top < box.scrollTop || top + line.offsetHeight > box.scrollTop + box.clientHeight;
}

/** offersPaste is the card's paste prompt: Go's capability, and a missing song. */
export function offersPaste(lyrics: NowLyrics): boolean {
  return lyrics.can_edit && lyricMode(lyrics) === "missing";
}

/** showsManualControls is a manual song this viewer may drive. */
export function showsManualControls(lyrics: NowLyrics): boolean {
  return lyrics.can_edit && lyricMode(lyrics) === "plain";
}

/** geniusURL searches for this song; pasted text is never turned into a URL. */
export function geniusURL(target: { title: string; artist: string }): string {
  return "https://genius.com/search?q=" + encodeURIComponent(`${target.artist} ${target.title}`);
}

/** nagKey is the exact set of entry ids a nag dismissal is remembered against. */
export function nagKey(ids: readonly string[]): string {
  return ids.join(",");
}

/** nagVisible is a non-empty missing set the guest has not dismissed wholesale. */
export function nagVisible(ids: readonly string[], dismissed: string): boolean {
  const key = nagKey(ids);
  return key !== "" && key !== dismissed;
}

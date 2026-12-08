// The stage's poll loop and read ordering. One poll in flight at a time, with a
// single trailing poll when a wake arrives mid-read, and a cadence that is
// slower while the display is idle. The clock is injected, so the cadence is
// testable without waiting.
//
// Push only says a revision moved; the poll stays the state source because it
// carries the playback position, and it is the fallback when the stream fails.

import type { StageState } from "../lib/api-types";
import { isAbortError } from "../lib/api";
import { compareRevision } from "./state";

/** Idle display: nothing moves, so a slow poll is enough. */
export const IDLE_POLL_MS = 2000;
/** A song is playing: the position sample has to keep up with the lyrics. */
export const ACTIVE_POLL_MS = 500;

/** StageClock is the timer surface the poller needs; browsers pass their own. */
export interface StageClock {
  now(): number;
  setTimeout(callback: () => void, ms: number): number;
  clearTimeout(handle: number): void;
}

export const browserClock: StageClock = {
  now: () => performance.now(),
  setTimeout: (callback, ms) => window.setTimeout(callback, ms),
  clearTimeout: (handle) => window.clearTimeout(handle),
};

/** What the display already shows, for the incremental request. */
export interface StageCursor {
  /** Lyric revision on screen, or "-1" before the first read. */
  since: string;
  /** Attempt id on screen, or "0" before the first read. */
  play: string;
}

export interface StagePollerOptions {
  clock: StageClock;
  shown(): StageCursor;
  load(since: string, play: string, signal: AbortSignal): Promise<StageState>;
  /** Fold one read in; false refuses a read older than what is shown. */
  accept(payload: StageState): boolean;
  /** True while the display is idle, which polls slower. */
  idle(): boolean;
  /** A refused or failed read. The last frame stays on screen. */
  fail(err: unknown): void;
}

export interface StagePoller {
  start(): void;
  /** Refresh now instead of waiting, as a push or a foregrounded tab does. */
  wake(): void;
  stop(): void;
}

export function createStagePoller(options: StagePollerOptions): StagePoller {
  const { clock } = options;
  let controller: AbortController | null = null;
  let timer: number | null = null;
  let busy = false;
  let trailing = false;
  let stopped = false;

  function clear(): void {
    if (timer !== null) {
      clock.clearTimeout(timer);
      timer = null;
    }
  }

  function schedule(ms: number): void {
    clear();
    timer = clock.setTimeout(() => void run(), ms);
  }

  async function run(): Promise<void> {
    if (stopped) {
      return;
    }
    timer = null;
    if (busy) {
      // A wake during a read becomes one trailing read, never a second parallel one.
      trailing = true;
      return;
    }
    busy = true;
    controller = new AbortController();
    let delay = IDLE_POLL_MS;
    try {
      const { since, play } = options.shown();
      const payload = await options.load(since, play, controller.signal);
      if (!stopped && options.accept(payload)) {
        delay = options.idle() ? IDLE_POLL_MS : ACTIVE_POLL_MS;
      }
    } catch (err) {
      // A cancelled request is the display leaving, not a failure to show.
      if (!stopped && !isAbortError(err)) {
        options.fail(err);
      }
    } finally {
      busy = false;
      controller = null;
      if (!stopped) {
        if (trailing) {
          trailing = false;
          schedule(0);
        } else {
          schedule(delay);
        }
      }
    }
  }

  return {
    start: () => void run(),
    wake: () => {
      if (stopped) {
        return;
      }
      if (busy) {
        trailing = true;
        return;
      }
      clear();
      void run();
    },
    stop: () => {
      if (stopped) {
        return;
      }
      stopped = true;
      clear();
      controller?.abort();
    },
  };
}

/**
 * createStageOrder refuses a read older than the one on screen, and a read that
 * names another attempt at the same revision. A later attempt always carries a
 * later revision, so the display never shows the previous song's lyrics under
 * the new song.
 */
export function createStageOrder(): (payload: StageState) => boolean {
  let revision: string | null = null;
  let play = "";
  return (payload) => {
    if (revision !== null) {
      const order = compareRevision(payload.revision, revision);
      if (order < 0 || (order === 0 && payload.play_id !== play)) {
        return false;
      }
    }
    revision = payload.revision;
    play = payload.play_id;
    return true;
  };
}

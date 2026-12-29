// The stage's snapshot loop and read ordering. One read in flight plus one
// trailing wake; the poll backs up push for both metadata and playback.

import type { StageState } from "../lib/api-types";
import { isAbortError } from "../lib/api";

/** Idle display: nothing moves, so a slow poll is enough. */
export const IDLE_POLL_MS = 2000;
/** Without a stream, position samples still have to keep up with lyrics. */
export const ACTIVE_POLL_MS = 500;
export const STREAM_POLL_MS = 12_000;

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
  streaming(): boolean;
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
        delay = options.streaming() ? STREAM_POLL_MS : options.idle() ? IDLE_POLL_MS : ACTIVE_POLL_MS;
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
  let revision: bigint | null = null;
  let play = "";
  return (payload) => {
    const next = BigInt(payload.revision);
    if (revision !== null && (next < revision || (next === revision && payload.play_id !== play))) {
      return false;
    }
    revision = next;
    play = payload.play_id;
    return true;
  };
}

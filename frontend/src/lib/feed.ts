import { isAbortError } from "./api";

// Snapshot feed for one mounted route: every invalidation, local write and slow
// poll becomes at most one fetch in flight plus one trailing fetch. Snapshots
// older than the last accepted revision are dropped, so a delayed response can
// never overwrite a newer state or an optimistic-free local write.

export type SnapshotFeed<T> = {
  /** Fetch now; calls made while a fetch is in flight collapse into one trailing run. */
  refresh: () => Promise<void>;
  /** Deliver a snapshot a write already returned, in the same revision order. */
  accept: (value: T) => void;
  /** Cancel the fallback timer and the in-flight request; later calls do nothing. */
  stop: () => void;
};

export type FeedOptions<T> = {
  load: (signal: AbortSignal) => Promise<T>;
  revision: (value: T) => bigint;
  accept: (value: T) => void;
  fail: (err: unknown) => void;
  /** Fallback poll while mounted, in milliseconds. */
  intervalMs: number;
};

export function createFeed<T>(options: FeedOptions<T>): SnapshotFeed<T> {
  const controller = new AbortController();
  let last: bigint | null = null;
  let inFlight: Promise<void> | null = null;
  let trailing = false;
  let stopped = false;
  let timer: ReturnType<typeof setInterval> | undefined;

  function deliver(value: T): void {
    if (stopped) {
      return; // a late load or a write for an unmounted route never reaches it
    }
    const revision = options.revision(value);
    if (last !== null && revision < last) {
      return; // out-of-order state: the newer snapshot already won
    }
    last = revision;
    options.accept(value);
  }

  function refresh(): Promise<void> {
    if (stopped) {
      return Promise.resolve();
    }
    if (inFlight !== null) {
      trailing = true;
      return inFlight;
    }
    inFlight = (async () => {
      try {
        deliver(await options.load(controller.signal));
      } catch (err) {
        // A cancelled request is the page leaving, not a failure to show.
        if (!stopped && !isAbortError(err)) {
          options.fail(err);
        }
      } finally {
        inFlight = null;
        if (trailing && !stopped) {
          trailing = false;
          void refresh();
        }
      }
    })();
    return inFlight;
  }

  timer = setInterval(() => void refresh(), options.intervalMs);

  return {
    refresh,
    accept: deliver,
    stop: () => {
      if (stopped) {
        return;
      }
      stopped = true;
      clearInterval(timer);
      controller.abort();
    },
  };
}

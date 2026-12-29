import { isAbortError } from "./api";
import { subscribe } from "./live";

const FALLBACK_MS = 12_000;

export type SnapshotFeed<T> = {
  /** Fetch now; calls made while a fetch is in flight collapse into one trailing run. */
  refresh: () => Promise<void>;
  /** Deliver a snapshot a write already returned, in the same revision order. */
  accept: (value: T) => void;
  /** Close the stream, stop polling and cancel the in-flight request. */
  stop: () => void;
};

type FeedOptions<T> = {
  kind: "room" | "host";
  load: (signal: AbortSignal) => Promise<T>;
  accept: (value: T) => void;
  fail: (err: unknown) => void;
};

export function createFeed<T extends { revision: string }>(options: FeedOptions<T>): SnapshotFeed<T> {
  const controller = new AbortController();
  let last: bigint | null = null;
  let inFlight: Promise<void> | null = null;
  let trailing = false;
  let stopLive: (() => void) | undefined;

  function deliver(value: T): void {
    if (controller.signal.aborted) return;

    const revision = BigInt(value.revision);
    if (last !== null && revision < last) {
      return; // out-of-order state: the newer snapshot already won
    }
    last = revision;
    stopLive ??= subscribe(options.kind, value.revision, () => void refresh());
    options.accept(value);
  }

  function refresh(): Promise<void> {
    if (controller.signal.aborted) return Promise.resolve();
    if (inFlight !== null) {
      trailing = true;
      return inFlight;
    }
    inFlight = (async () => {
      try {
        deliver(await options.load(controller.signal));
      } catch (err) {
        // A cancelled request is the page leaving, not a failure to show.
        if (!controller.signal.aborted && !isAbortError(err)) {
          options.fail(err);
        }
      } finally {
        inFlight = null;
        if (trailing && !controller.signal.aborted) {
          trailing = false;
          void refresh();
        }
      }
    })();
    return inFlight;
  }

  const timer = setInterval(() => void refresh(), FALLBACK_MS);

  return {
    refresh,
    accept: deliver,
    stop: () => {
      if (controller.signal.aborted) return;
      controller.abort();
      stopLive?.();
      clearInterval(timer);
    },
  };
}

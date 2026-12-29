import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { createFeed } from "./feed";
import * as live from "./live";

type Snapshot = { revision: string; value: string };

type Deferred<T> = { promise: Promise<T>; resolve: (value: T) => void };

function deferred<T>(): Deferred<T> {
  let resolve: (value: T) => void = () => {};
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

/** feedFor builds a feed over a scripted loader and records accepted revisions. */
function feedFor(load: (signal: AbortSignal) => Promise<Snapshot>, fail = vi.fn()) {
  const seen: string[] = [];
  const feed = createFeed({
    kind: "room",
    load,
    accept: (snapshot) => seen.push(snapshot.value),
    fail,
  });
  return { feed, seen, fail };
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("createFeed", () => {
  it("collapses concurrent invalidations into one fetch plus one trailing run", async () => {
    const first = deferred<Snapshot>();
    let calls = 0;
    const load = vi.fn(async () => {
      calls += 1;
      return calls === 1 ? first.promise : { revision: "2", value: "second" };
    });
    const { feed, seen } = feedFor(load);

    const a = feed.refresh();
    const b = feed.refresh();
    const c = feed.refresh();
    expect(load).toHaveBeenCalledTimes(1);

    first.resolve({ revision: "1", value: "first" });
    await Promise.all([a, b, c]);
    await vi.waitFor(() => expect(load).toHaveBeenCalledTimes(2));

    expect(seen).toEqual(["first", "second"]);
    feed.stop();
  });

  it("drops a snapshot older than the one already shown", async () => {
    const older = deferred<Snapshot>();
    let calls = 0;
    const load = vi.fn(async () => {
      calls += 1;
      return calls === 1 ? older.promise : { revision: "1", value: "stale" };
    });
    const { feed, seen } = feedFor(load);

    const first = feed.refresh();
    feed.accept({ revision: "5", value: "fresh" });
    older.resolve({ revision: "4", value: "delayed" });
    await first;

    expect(seen).toEqual(["fresh"]);
    feed.stop();
  });

  it("accepts a write's snapshot and a same-revision refetch", async () => {
    const load = vi.fn(async () => ({ revision: "7", value: "polled" }));
    const { feed, seen } = feedFor(load);

    feed.accept({ revision: "7", value: "boosted" });
    await feed.refresh();

    expect(seen).toEqual(["boosted", "polled"]);
    feed.stop();
  });

  it("opens one stream from the first snapshot and stops it with the feed", async () => {
    const stop = vi.fn();
    const subscribe = vi.spyOn(live, "subscribe").mockReturnValue(stop);
    const load = vi.fn(async () => ({ revision: "6", value: "refetched" }));
    const { feed, seen } = feedFor(load);

    expect(subscribe).not.toHaveBeenCalled();
    feed.accept({ revision: "5", value: "first" });
    expect(subscribe).toHaveBeenCalledWith("room", "5", expect.any(Function));

    const wake = subscribe.mock.calls[0]![2];
    wake();
    await vi.waitFor(() => expect(seen).toEqual(["first", "refetched"]));
    expect(subscribe).toHaveBeenCalledTimes(1);

    feed.stop();
    wake();
    expect(stop).toHaveBeenCalledTimes(1);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("keeps a 12 s fallback poll that stops with the route", async () => {
    vi.useFakeTimers();
    const load = vi.fn(async () => ({ revision: "1", value: "poll" }));
    const { feed } = feedFor(load);

    await vi.advanceTimersByTimeAsync(11_999);
    expect(load).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(load).toHaveBeenCalledTimes(1);

    feed.stop();
    await vi.advanceTimersByTimeAsync(24_000);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("cancels the in-flight read on stop without reporting it as a failure", async () => {
    const load = vi.fn(
      (signal: AbortSignal) =>
        new Promise<Snapshot>((_resolve, reject) => {
          signal.addEventListener("abort", () => reject(new ApiError(0, "aborted", "cancelled")));
        }),
    );
    const { feed, fail } = feedFor(load);

    const running = feed.refresh();
    feed.stop();
    await running;

    expect(fail).not.toHaveBeenCalled();
    await expect(feed.refresh()).resolves.toBeUndefined();
  });

  it("ignores a late successful load and a write accepted after stop", async () => {
    const late = deferred<Snapshot>();
    const load = vi.fn(() => late.promise);
    const { feed, seen } = feedFor(load);

    const running = feed.refresh();
    feed.stop();
    // A write that returns after the route left, and the load in flight, both
    // arrive for a component that is gone.
    feed.accept({ revision: "9", value: "after-stop" });
    late.resolve({ revision: "8", value: "late-load" });
    await running;

    expect(seen).toEqual([]);
  });
});

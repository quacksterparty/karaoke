// The stage poll loop: cadence, wake and teardown, driven by a fake clock so the
// 2 s idle / 500 ms active timing is checked exactly instead of slept through.

import { describe, expect, it, vi } from "vitest";
import type { StageState } from "../lib/api-types";
import {
  ACTIVE_POLL_MS,
  IDLE_POLL_MS,
  STREAM_POLL_MS,
  createStageOrder,
  createStagePoller,
} from "./controller";
import type { StageClock } from "./controller";

/** fakeClock runs due timers only when the test advances it. */
function fakeClock(): StageClock & { advance(ms: number): void; pending(): number } {
  let now = 0;
  let nextID = 1;
  const timers = new Map<number, { at: number; run: () => void }>();
  return {
    now: () => now,
    setTimeout(run, ms) {
      const id = nextID++;
      timers.set(id, { at: now + ms, run });
      return id;
    },
    clearTimeout(id) {
      timers.delete(id);
    },
    advance(ms) {
      const until = now + ms;
      for (;;) {
        const due = [...timers.entries()]
          .filter(([, timer]) => timer.at <= until)
          .sort((a, b) => a[1].at - b[1].at)[0];
        if (due === undefined) {
          break;
        }
        const [id, timer] = due;
        timers.delete(id);
        now = timer.at;
        timer.run();
      }
      now = until;
    },
    pending: () => timers.size,
  };
}

function state(extra: Partial<StageState> = {}): StageState {
  return {
    revision: "1",
    play_id: "1",
    state: "running",
    playing: true,
    position: 0,
    sampled_at: 0,
    output: "",
    qr: "",
    qr_x: -1,
    qr_y: -1,
    qr_size: -1,
    lyrics_revision: "0",
    manual: false,
    cursor: 0,
    cursor_revision: "0",
    queue: [],
    ...extra,
  };
}

/** settle lets the promise chain of one poll run to completion. */
async function settle(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function pollerOf(overrides: Partial<Parameters<typeof createStagePoller>[0]> = {}) {
  const clock = fakeClock();
  const load = vi.fn(() => Promise.resolve(state()));
  let idle = true;
  const fail = vi.fn();
  const poller = createStagePoller({
    clock,
    shown: () => ({ since: "-1", play: "0" }),
    load,
    accept: () => true,
    idle: () => idle,
    streaming: () => false,
    fail,
    ...overrides,
  });
  return { clock, load, fail, poller, setIdle: (value: boolean) => (idle = value) };
}

describe("stage poller", () => {
  it("polls immediately, then every two seconds while idle", async () => {
    const h = pollerOf();
    h.poller.start();
    await settle();
    expect(h.load).toHaveBeenCalledTimes(1);
    h.clock.advance(IDLE_POLL_MS - 1);
    await settle();
    expect(h.load).toHaveBeenCalledTimes(1);
    h.clock.advance(1);
    await settle();
    expect(h.load).toHaveBeenCalledTimes(2);
  });

  it("polls every half second while a song plays", async () => {
    const h = pollerOf();
    h.setIdle(false);
    h.poller.start();
    await settle();
    h.clock.advance(ACTIVE_POLL_MS);
    await settle();
    expect(h.load).toHaveBeenCalledTimes(2);
    h.clock.advance(ACTIVE_POLL_MS);
    await settle();
    expect(h.load).toHaveBeenCalledTimes(3);
  });

  it("uses a slow backup with push and wakes fast fallback on disconnect", async () => {
    let connected = true;
    const h = pollerOf({ idle: () => false, streaming: () => connected });
    h.poller.start();
    await settle();
    h.clock.advance(STREAM_POLL_MS - 1);
    expect(h.load).toHaveBeenCalledTimes(1);

    connected = false;
    h.poller.wake();
    await settle();
    expect(h.load).toHaveBeenCalledTimes(2);
    h.clock.advance(ACTIVE_POLL_MS);
    await settle();
    expect(h.load).toHaveBeenCalledTimes(3);
  });

  it("asks for the lyrics of the attempt already on screen", async () => {
    const h = pollerOf({ shown: () => ({ since: "4", play: "9007199254740993" }) });
    h.poller.start();
    await settle();
    expect(h.load).toHaveBeenCalledWith("4", "9007199254740993", expect.any(AbortSignal));
  });

  it("keeps the last frame and retries after a failure", async () => {
    const clock = fakeClock();
    const fail = vi.fn();
    const load = vi
      .fn<(since: string, play: string, signal: AbortSignal) => Promise<StageState>>()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue(state());
    const poller = createStagePoller({
      clock,
      shown: () => ({ since: "-1", play: "0" }),
      load,
      accept: () => true,
      idle: () => false,
      streaming: () => false,
      fail,
    });
    poller.start();
    await settle();
    expect(fail).toHaveBeenCalledTimes(1);
    clock.advance(IDLE_POLL_MS);
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("wakes now and drops the pending wait", async () => {
    const h = pollerOf();
    h.poller.start();
    await settle();
    h.clock.advance(100);
    h.poller.wake();
    await settle();
    expect(h.load).toHaveBeenCalledTimes(2);
    // The cancelled timer is gone: only the new wait remains.
    expect(h.clock.pending()).toBe(1);
  });

  it("coalesces a wake during a read into one trailing poll", async () => {
    let release: () => void = () => {};
    const load = vi.fn(
      () =>
        new Promise<StageState>((resolve) => {
          release = () => resolve(state());
        }),
    );
    const h = pollerOf({ load });
    h.poller.start();
    h.poller.wake();
    h.poller.wake();
    expect(load).toHaveBeenCalledTimes(1);
    release();
    await settle();
    h.clock.advance(0);
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("stop aborts the read in flight and schedules nothing", async () => {
    let aborted = false;
    const load = vi.fn(
      (_since: string, _play: string, signal: AbortSignal) =>
        new Promise<StageState>((_resolve, reject) => {
          signal.addEventListener("abort", () => {
            aborted = true;
            reject(new DOMException("cancelled", "AbortError"));
          });
        }),
    );
    const h = pollerOf({ load });
    h.poller.start();
    h.poller.stop();
    await settle();
    expect(aborted).toBe(true);
    expect(h.fail).not.toHaveBeenCalled();
    expect(h.clock.pending()).toBe(0);
  });
});

describe("stage read order", () => {
  it("accepts a fresher position sample at the same party revision", () => {
    const order = createStageOrder();
    expect(order(state({ revision: "5", play_id: "2", position: 10 }))).toBe(true);
    expect(order(state({ revision: "5", play_id: "2", position: 12 }))).toBe(true);
  });

  it("refuses an older revision", () => {
    const order = createStageOrder();
    expect(order(state({ revision: "5" }))).toBe(true);
    expect(order(state({ revision: "4" }))).toBe(false);
  });

  it("refuses another attempt at the same revision", () => {
    const order = createStageOrder();
    expect(order(state({ revision: "5", play_id: "2" }))).toBe(true);
    expect(order(state({ revision: "5", play_id: "1" }))).toBe(false);
    expect(order(state({ revision: "6", play_id: "3" }))).toBe(true);
  });
});

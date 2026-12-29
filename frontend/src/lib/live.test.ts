import { afterEach, describe, expect, it, vi } from "vitest";
import { parseLiveEvent, parseStagePlayback, revisionValue, subscribe } from "./live";

type Listener = (message: MessageEvent) => void;

/** fakeSources records every stream the helper opens, like a browser would. */
class FakeEventSource extends EventTarget {
  static all: FakeEventSource[] = [];
  readonly url: string;
  onmessage: Listener | null = null;
  onerror: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    super();
    this.url = url;
    FakeEventSource.all.push(this);
  }

  close(): void {
    this.closed = true;
  }

  emit(data: unknown): void {
    this.onmessage?.({ data: JSON.stringify(data) } as MessageEvent);
  }
}

afterEach(() => {
  FakeEventSource.all = [];
  vi.unstubAllGlobals();
});

describe("revisionValue", () => {
  it("compares decimal revisions exactly", () => {
    expect(revisionValue("7")).toBe(7n);
    expect(revisionValue("0")).toBe(0n);
    expect(revisionValue("9007199254740993")).toBe(9007199254740993n);
  });

  it("starts from the sentinel when the snapshot revision is unusable", () => {
    expect(revisionValue("nope")).toBe(-1n);
    expect(revisionValue("-1")).toBe(-1n);
    expect(revisionValue("1.5")).toBe(-1n);
  });
});

describe("parseLiveEvent", () => {
  it("narrows the event payload", () => {
    expect(parseLiveEvent('{"kind":"room","revision":"4","play_id":"2"}', "room")).toEqual({
      kind: "room",
      revision: "4",
      play_id: "2",
    });
  });

  it("drops a wrong kind, a rounded revision and malformed JSON", () => {
    expect(parseLiveEvent('{"kind":"host","revision":"4","play_id":"2"}', "room")).toBeNull();
    expect(parseLiveEvent('{"kind":"room","revision":4,"play_id":"2"}', "room")).toBeNull();
    expect(parseLiveEvent('{"kind":"room","revision":"4.5","play_id":"2"}', "room")).toBeNull();
    expect(parseLiveEvent('{"kind":"room","revision":"4"}', "room")).toBeNull();
    expect(parseLiveEvent("not json", "room")).toBeNull();
  });
});

describe("subscribe", () => {
  it("opens one versioned stream seeded with the snapshot revision", () => {
    vi.stubGlobal("EventSource", FakeEventSource);
    const onInvalidate = vi.fn();
    const stop = subscribe("host", "5", onInvalidate);

    expect(FakeEventSource.all).toHaveLength(1);
    expect(FakeEventSource.all[0]?.url).toBe("/api/v1/events?kind=host&since=5");

    stop();
    expect(FakeEventSource.all[0]?.closed).toBe(true);
  });

  it("refreshes only on a newer revision", () => {
    vi.stubGlobal("EventSource", FakeEventSource);
    const seen: string[] = [];
    subscribe("room", "5", () => seen.push("refresh"));
    const source = FakeEventSource.all[0];
    if (source === undefined) {
      throw new Error("no stream opened");
    }

    source.emit({ kind: "room", revision: "5", play_id: "1" }); // already rendered
    source.emit({ kind: "room", revision: "4", play_id: "1" }); // replayed older
    source.emit({ kind: "room", revision: "6", play_id: "1" });
    source.emit({ kind: "room", revision: "6", play_id: "1" }); // duplicate
    source.emit({ kind: "room", revision: "7", play_id: "1" });

    expect(seen).toHaveLength(2);
  });

  it("delivers named playback samples without advancing the revision", () => {
    vi.stubGlobal("EventSource", FakeEventSource);
    const invalidate = vi.fn();
    const onPlayback = vi.fn();
    const onDisconnect = vi.fn();
    const stop = subscribe("stage", "5", invalidate, { onPlayback, onDisconnect });
    const source = FakeEventSource.all[0]!;
    const sample = {
      revision: "5", play_id: "9007199254740993", position: 14.5,
      available: true, playing: true, sampled_at: 17,
    };
    source.dispatchEvent(new MessageEvent("playback", { data: JSON.stringify(sample) }));
    expect(onPlayback).toHaveBeenCalledWith(sample);
    expect(invalidate).not.toHaveBeenCalled();

    expect(parseStagePlayback(JSON.stringify({ ...sample, play_id: 1 }))).toBeNull();
    expect(parseStagePlayback(JSON.stringify({ ...sample, sampled_at: -1 }))).toBeNull();
    expect(parseStagePlayback(JSON.stringify({ ...sample, position: "14.5" }))).toBeNull();
    source.onerror?.();
    expect(onDisconnect).toHaveBeenCalledOnce();
    stop();
    expect(FakeEventSource.all).toHaveLength(1);
  });

  it("starts from the sentinel when there is no usable revision", () => {
    vi.stubGlobal("EventSource", FakeEventSource);
    subscribe("stage", "nope", () => {});
    expect(FakeEventSource.all[0]?.url).toBe("/api/v1/events?kind=stage&since=-1");
  });

  it("a page without a stream still gets a teardown", () => {
    const stop = subscribe("room", "0", () => {});
    expect(() => stop()).not.toThrow();
  });
});

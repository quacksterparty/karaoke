// One EventSource per route. Revision messages invalidate metadata; only the
// stage also consumes named playback events.

import type { Event, StagePlayback } from "./api-types";

export type LiveKind = "room" | "host" | "stage";

const STREAM = "/api/v1/events";

function readEvent(raw: string): Record<string, unknown> | null {
  try {
    const value: unknown = JSON.parse(raw);
    return typeof value === "object" && value !== null ? value as Record<string, unknown> : null;
  } catch {
    return null;
  }
}

function isDecimal(value: unknown): value is string {
  return typeof value === "string" && /^(0|[1-9][0-9]*)$/.test(value);
}

/**
 * parseLiveEvent narrows one stream payload for `kind`. A stream decoder must
 * never trust a revision it cannot compare exactly; anything else is dropped and
 * the route's poll is the fallback.
 */
export function parseLiveEvent(raw: string, kind: LiveKind): Event | null {
  const value = readEvent(raw);
  if (!value || value.kind !== kind || !isDecimal(value.revision) || !isDecimal(value.play_id)) {
    return null;
  }
  return { kind, revision: value.revision, play_id: value.play_id };
}

export function parseStagePlayback(raw: string): StagePlayback | null {
  const value = readEvent(raw);
  if (!value) return null;

  const { revision, play_id, position, available, playing, sampled_at } = value;
  if (
    !isDecimal(revision) ||
    !isDecimal(play_id) ||
    typeof available !== "boolean" ||
    typeof playing !== "boolean" ||
    typeof position !== "number" ||
    !Number.isFinite(position) ||
    position < 0 ||
    typeof sampled_at !== "number" ||
    !Number.isSafeInteger(sampled_at) ||
    sampled_at < 0
  ) {
    return null;
  }
  return { revision, play_id, available, playing, position, sampled_at };
}

/**
 * revisionValue converts a snapshot's decimal revision for comparison. An
 * unusable revision starts the stream from the sentinel: the server then sends
 * its current one and the route refetches, instead of comparing a guess.
 */
export function revisionValue(revision: string): bigint {
  return isDecimal(revision) ? BigInt(revision) : -1n;
}

/**
 * subscribe opens the one stream for this route and returns its teardown. The
 * first invalidation carrying a newer revision calls `onInvalidate`; the route
 * coalesces those into one refresh.
 */
export function subscribe(
  kind: LiveKind,
  revision: string,
  onInvalidate: () => void,
  stage?: { onPlayback: (sample: StagePlayback) => void; onDisconnect: () => void },
): () => void {
  if (!("EventSource" in globalThis)) {
    return () => {};
  }
  let last = revisionValue(revision);
  const source = new EventSource(`${STREAM}?kind=${encodeURIComponent(kind)}&since=${last}`);
  source.onmessage = (message: MessageEvent) => {
    const event = parseLiveEvent(String(message.data), kind);
    if (event === null) {
      return;
    }
    const next = BigInt(event.revision);
    if (next <= last) {
      return;
    }
    last = next;
    onInvalidate();
  };
  if (kind === "stage" && stage) {
    source.addEventListener("playback", (event) => {
      if (!(event instanceof MessageEvent)) return;
      const sample = parseStagePlayback(String(event.data));
      if (sample) stage.onPlayback(sample);
    });
    source.onerror = stage.onDisconnect;
  }
  return () => source.close();
}

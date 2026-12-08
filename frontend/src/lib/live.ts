// One EventSource per mounted route, under the versioned API. A push carries a
// kind and the revision it moved to as decimal strings: the route refetches its
// snapshot and keeps its own slow poll as the fallback, so a duplicate, an older
// revision or a replayed one wakes nothing.

import type { Event } from "./api-types";

export type LiveKind = "room" | "host" | "stage";

const STREAM = "/api/v1/events";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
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
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!isRecord(value) || value.kind !== kind || !isDecimal(value.revision) || !isDecimal(value.play_id)) {
    return null;
  }
  return { kind, revision: value.revision, play_id: value.play_id };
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
export function subscribe(kind: LiveKind, revision: string, onInvalidate: () => void): () => void {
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
  return () => source.close();
}

// Pure lyric timing helpers for the stage and phone lyrics. No DOM, no clock:
// the caller passes the time, so the same input always gives the same output.
// Ported from internal/web/static/lyrics.js with the same arithmetic.

import type { Line, Word } from "../lib/lyric-types.js";

/** Block is lines sung together (same Group), ordered by start time. */
export interface Block {
  start: number;
  end: number;
  lines: Line[];
}

/** Ring is one countdown: the intro, or a known vocal gap. */
export interface Ring {
  from: number;
  to: number;
  progress: number;
  remaining: number;
}

/** WordUnit is one written word, syllables merged back into one span. */
export interface WordUnit {
  text: string;
  start: number;
  end: number | undefined;
}

export interface WordState {
  text: string;
  sung: boolean;
  current: boolean;
}

export interface ManualSlice {
  previous: number;
  active: number;
  next: number;
}

// endOf gives a block's known end, or 0 when neither line nor word timing
// decides it. A gap is never invented from an unknown end.
function endOf(line: Line): number {
  const end = line.end ?? 0;
  if (end > 0) return end;
  let latest = 0;
  for (const w of line.words ?? []) {
    const wordEnd = w.end ?? 0;
    if (wordEnd > latest) latest = wordEnd;
  }
  return latest;
}

export function blocks(lines?: readonly Line[] | null): Block[] {
  const out: Block[] = [];
  const byGroup = new Map<number, Block>();
  for (const line of lines ?? []) {
    const group = line.group ?? 0;
    if (group > 0) {
      const existing = byGroup.get(group);
      if (existing) {
        existing.lines.push(line);
        existing.start = Math.min(existing.start, line.start);
        existing.end = Math.max(existing.end, endOf(line));
        continue;
      }
      const block: Block = { start: line.start, end: endOf(line), lines: [line] };
      byGroup.set(group, block);
      out.push(block);
      continue;
    }
    out.push({ start: line.start, end: endOf(line), lines: [line] });
  }
  out.sort((a, b) => a.start - b.start || a.end - b.end);
  return out;
}

// activeIndex is the last line or block that has started by t, or -1.
export function activeIndex(blocks: readonly { start: number }[], t: number): number {
  let index = -1;
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i];
    if (block && block.start <= t) index = i;
    else break;
  }
  return index;
}

// gapRing returns the countdown ring for the intro or a known vocal gap of at
// least two seconds, or null. remaining is whole seconds still to wait.
export function gapRing(blocks: readonly Block[], t: number): Ring | null {
  const first = blocks[0];
  if (!first) return null;
  if (t < first.start) {
    if (first.start < 0.5) return null;
    return ring(0, first.start, t);
  }
  const index = activeIndex(blocks, t);
  if (index < 0) return null;
  const current = blocks[index];
  const next = blocks[index + 1];
  if (!current) return null;
  if (!next) return null; // outro: no ring
  if (current.end <= 0 || t < current.end) return null;
  if (next.start - current.end < 2) return null; // short gaps keep a steady preview
  return ring(current.end, next.start, t);
}

function ring(from: number, to: number, t: number): Ring {
  const span = to - from;
  const progress = Math.min(1, Math.max(0, (t - from) / span));
  return { from, to, progress, remaining: Math.max(0, Math.ceil(to - t)) };
}

// textWidth is the longest line in letters; Chinese, Japanese and Korean ones
// are about twice as wide.
export function textWidth(lines: { text: string }[]): number {
  let widest = 1;
  for (const { text } of lines) {
    let width = 0;
    for (const letter of text) width += (letter.codePointAt(0) ?? 0) >= 0x2e80 ? 2 : 1;
    widest = Math.max(widest, width);
  }
  return widest;
}

// wordUnits merges timed pieces that belong to one written word: some sources
// split "flood" into syllables, and one span per syllable breaks shaping (the
// fl ligature and kerning). A unit starts where whitespace separates it.
export function wordUnits(words?: readonly Word[] | null): WordUnit[] {
  const units: WordUnit[] = [];
  for (const w of words ?? []) {
    const last = units.at(-1);
    if (last && !/\s$/.test(last.text) && !/^\s/.test(w.text)) {
      last.text += w.text;
      last.end = w.end || last.end;
      continue;
    }
    units.push({ text: w.text, start: w.start, end: w.end });
  }
  return units;
}

// wordStates marks each word of a line as sung by t. Words keep their spacing.
export function wordStates(line: Line | null | undefined, t: number): WordState[] {
  const units = wordUnits(line?.words);
  return units.map((w, i) => {
    const next = units[i + 1];
    return {
      text: w.text,
      sung: w.start <= t,
      current: w.start <= t && (next === undefined || next.start > t),
    };
  });
}

// followPosition keeps the stage clock monotonic across poll jitter: a sample
// slightly behind our local clock must not move the highlight backwards. A
// drop larger than tolerance is a seek and is followed exactly.
export function followPosition(current: number, sample: number, tolerance = 1.5): number {
  if (!Number.isFinite(sample)) return current;
  if (sample < current - tolerance) return sample;
  return Math.max(current, sample);
}

// manualSlice is the plain-lyrics window around a cursor, line 1 active first.
export function manualSlice(
  lines: readonly string[] | null | undefined,
  cursor: number,
): ManualSlice {
  const n = (lines ?? []).length;
  if (n === 0) return { previous: -1, active: -1, next: -1 };
  const active = Math.min(Math.max(0, cursor), n - 1);
  return {
    previous: active - 1 >= 0 ? active - 1 : -1,
    active,
    next: active + 1 < n ? active + 1 : -1,
  };
}

// Pure lyric timing helpers for the stage. No DOM, no clock: tested with node --test.

// endOf gives a block's known end, or 0 when neither line nor word timing
// decides it. A gap is never invented from an unknown end.
function endOf(line) {
  if (line.end > 0) return line.end;
  let end = 0;
  for (const w of line.words || []) {
    if (w.end > end) end = w.end;
  }
  return end;
}

// blocks groups lines that are sung together (same Group) into one active
// block, ordered by start time.
export function blocks(lines) {
  const out = [];
  const byGroup = new Map();
  for (const line of lines || []) {
    if (line.group > 0) {
      const existing = byGroup.get(line.group);
      if (existing) {
        existing.lines.push(line);
        existing.start = Math.min(existing.start, line.start);
        existing.end = Math.max(existing.end, endOf(line));
        continue;
      }
      const block = { start: line.start, end: endOf(line), lines: [line] };
      byGroup.set(line.group, block);
      out.push(block);
      continue;
    }
    out.push({ start: line.start, end: endOf(line), lines: [line] });
  }
  out.sort((a, b) => a.start - b.start || a.end - b.end);
  return out;
}

// activeIndex is the last block that has started by t, or -1.
export function activeIndex(blocks, t) {
  let index = -1;
  for (let i = 0; i < blocks.length; i++) {
    if (blocks[i].start <= t) index = i;
    else break;
  }
  return index;
}

// gapRing returns the countdown ring for the intro or a known vocal gap of at
// least two seconds, or null. remaining is whole seconds still to wait.
export function gapRing(blocks, t) {
  if (!blocks || blocks.length === 0) return null;
  const first = blocks[0];
  if (t < first.start) {
    if (first.start < 0.5) return null;
    return ring(0, first.start, t);
  }
  const index = activeIndex(blocks, t);
  if (index < 0 || index + 1 >= blocks.length) return null; // outro: no ring
  const current = blocks[index];
  const next = blocks[index + 1];
  if (current.end <= 0 || t < current.end) return null;
  if (next.start - current.end < 2) return null; // short gaps keep a steady preview
  return ring(current.end, next.start, t);
}

function ring(from, to, t) {
  const span = to - from;
  const progress = Math.min(1, Math.max(0, (t - from) / span));
  return { from, to, progress, remaining: Math.max(0, Math.ceil(to - t)) };
}

// wordUnits merges timed pieces that belong to one written word: some sources
// split "flood" into syllables, and one span per syllable breaks shaping (the
// fl ligature and kerning). A unit starts where whitespace separates it.
export function wordUnits(words) {
  const units = [];
  for (const w of words || []) {
    const last = units[units.length - 1];
    const joins = last && !/\s$/.test(last.text) && !/^\s/.test(w.text);
    if (joins) {
      last.text += w.text;
      last.end = w.end || last.end;
      continue;
    }
    units.push({ text: w.text, start: w.start, end: w.end });
  }
  return units;
}

// wordStates marks each word of a line as sung by t. Words keep their spacing.
export function wordStates(line, t) {
  const units = wordUnits(line && line.words);
  return units.map((w, i) => ({
    text: w.text,
    sung: w.start <= t,
    current: w.start <= t && (i + 1 === units.length || units[i + 1].start > t),
  }));
}

// followPosition keeps the stage clock monotonic across poll jitter: a sample
// slightly behind our local clock must not move the highlight backwards. A
// drop larger than tolerance is a seek and is followed exactly.
export function followPosition(current, sample, tolerance = 1.5) {
  if (!Number.isFinite(sample)) return current;
  if (sample < current - tolerance) return sample;
  return Math.max(current, sample);
}

// windowSlice returns the previous, active and next block indexes for display.
export function windowSlice(blocks, index) {
  return {
    previous: index - 1 >= 0 ? index - 1 : -1,
    active: index,
    next: index + 1 < blocks.length ? index + 1 : -1,
  };
}

// manualSlice is the plain-lyrics window around a cursor, line 1 active first.
export function manualSlice(lines, cursor) {
  const n = (lines || []).length;
  if (n === 0) return { previous: -1, active: -1, next: -1 };
  const active = Math.min(Math.max(0, cursor), n - 1);
  return {
    previous: active - 1 >= 0 ? active - 1 : -1,
    active,
    next: active + 1 < n ? active + 1 : -1,
  };
}

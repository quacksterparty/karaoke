// Accent colour from the current cover, lifted so lyric text keeps its contrast
// over the dark scrim. A tainted canvas (no CORS) keeps the fallback accent, as
// the design requires: the art still shows, unblurred-by-tint.
//
// Ported from internal/web/static/accent.js, with the pixel choice exported so
// it can be checked without an image.

const cache = new Map<string, string>();

/** accentFrom gives the stage its cover color, unless it has moved on. */
export function accentFrom(url: string, apply: (accent: string) => void): void | (() => void) {
  const cached = cache.get(url);
  if (cached !== undefined) {
    apply(cached);
    return;
  }
  const img = new Image();
  img.crossOrigin = "anonymous";
  img.onload = () => {
    try {
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 16;
      const ctx = canvas.getContext("2d", { willReadFrequently: true });
      if (ctx === null) {
        return;
      }
      ctx.drawImage(img, 0, 0, 16, 16);
      const accent = accentOf(ctx.getImageData(0, 0, 16, 16).data);
      if (accent === null) {
        return;
      }
      cache.set(url, accent);
      apply(accent);
    } catch {
      // CORS or a broken image: the fallback accent stays
    }
  };
  img.src = url;
  return () => { img.onload = null; };
}

/** accentOf picks the most saturated mid-light pixel and lifts its lightness. */
export function accentOf(data: Uint8ClampedArray): string | null {
  let best: [number, number, number] | null = null;
  let bestScore = 0;
  for (let i = 0; i + 3 < data.length; i += 4) {
    const r = data[i] ?? 0;
    const g = data[i + 1] ?? 0;
    const b = data[i + 2] ?? 0;
    const max = Math.max(r, g, b);
    const min = Math.min(r, g, b);
    const sat = max === 0 ? 0 : (max - min) / max;
    const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
    const score = sat * (1 - Math.abs(lum - 0.55));
    if (score > bestScore) {
      bestScore = score;
      best = [r, g, b];
    }
  }
  if (best === null) {
    return null;
  }
  const [h, s] = rgbToHsl(best);
  return `hsl(${h} ${Math.round(Math.min(0.95, Math.max(0.45, s)) * 100)}% 74%)`;
}

function rgbToHsl(rgb: [number, number, number]): [number, number] {
  const r = rgb[0] / 255;
  const g = rgb[1] / 255;
  const b = rgb[2] / 255;
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  let h = 0;
  const l = (max + min) / 2;
  const d = max - min;
  const s = d === 0 ? 0 : d / (1 - Math.abs(2 * l - 1));
  if (d !== 0) {
    if (max === r) {
      h = ((g - b) / d) % 6;
    } else if (max === g) {
      h = (b - r) / d + 2;
    } else {
      h = (r - g) / d + 4;
    }
    h *= 60;
    if (h < 0) {
      h += 360;
    }
  }
  return [Math.round(h), s];
}

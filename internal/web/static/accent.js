// Accent colour from the current cover. A tainted canvas (no CORS) keeps the
// fallback accent, as the design requires: the art still shows unblurred-by-tint.

const cache = new Map();

export function accentFrom(url) {
  if (cache.has(url)) return;
  cache.set(url, null);
  const img = new Image();
  img.crossOrigin = "anonymous";
  img.onload = () => {
    try {
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 16;
      const ctx = canvas.getContext("2d", { willReadFrequently: true });
      ctx.drawImage(img, 0, 0, 16, 16);
      const accent = accentOf(ctx.getImageData(0, 0, 16, 16).data);
      if (!accent) return;
      cache.set(url, accent);
      document.documentElement.style.setProperty("--accent", accent);
    } catch {
      // CORS or a broken image: the fallback accent stays
    }
  };
  img.src = url;
}

// accentOf picks the most saturated mid-light pixel and lifts its lightness so
// lyric text keeps its contrast over the dark scrim.
function accentOf(data) {
  let best = null;
  let bestScore = 0;
  for (let i = 0; i < data.length; i += 4) {
    const r = data[i], g = data[i + 1], b = data[i + 2];
    const max = Math.max(r, g, b), min = Math.min(r, g, b);
    const sat = max === 0 ? 0 : (max - min) / max;
    const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
    const score = sat * (1 - Math.abs(lum - 0.55));
    if (score > bestScore) {
      bestScore = score;
      best = [r, g, b];
    }
  }
  if (!best) return null;
  const [h, s] = rgbToHSL(best);
  return `hsl(${h} ${Math.round(Math.min(0.95, Math.max(0.45, s)) * 100)}% 74%)`;
}

function rgbToHSL([r, g, b]) {
  r /= 255; g /= 255; b /= 255;
  const max = Math.max(r, g, b), min = Math.min(r, g, b);
  let h = 0;
  const l = (max + min) / 2;
  const d = max - min;
  const s = d === 0 ? 0 : d / (1 - Math.abs(2 * l - 1));
  if (d !== 0) {
    if (max === r) h = ((g - b) / d) % 6;
    else if (max === g) h = (b - r) / d + 2;
    else h = (r - g) / d + 4;
    h *= 60;
    if (h < 0) h += 360;
  }
  return [Math.round(h), s];
}

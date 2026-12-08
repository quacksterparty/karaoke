// The invite QR's geometry: where the host left it, clamped onto the screen.
// Pure numbers, so dragging, resizing and the keyboard controls are tested
// without a DOM; the component only writes the result as a style.

export interface QrGeometry {
  x: number;
  y: number;
  size: number;
}

export interface QrViewport {
  width: number;
  height: number;
}

export const QR_DEFAULT_SIZE = 132;
export const QR_MIN_SIZE = 60;
export const QR_MAX_SIZE = 600;
export const QR_DEFAULT_OFFSET = 24;
/** One arrow press, and one resize press, in pixels. */
export const QR_STEP = 10;
/** Shift makes a press fine enough to land on the pixel. */
export const QR_FINE_STEP = 1;

function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), Math.max(min, max));
}

/**
 * fitted is the saved placement on this screen. -1 is the server's "never set",
 * and a saved size outside the handle's range came from another build.
 */
export function fitted(saved: QrGeometry, viewport: QrViewport): QrGeometry {
  const size = Math.round(
    saved.size >= QR_MIN_SIZE ? clamp(saved.size, QR_MIN_SIZE, QR_MAX_SIZE) : QR_DEFAULT_SIZE,
  );
  const x = saved.x >= 0 ? saved.x : QR_DEFAULT_OFFSET;
  const y = saved.y >= 0 ? saved.y : QR_DEFAULT_OFFSET;
  return {
    x: Math.round(clamp(x, 0, viewport.width - size)),
    y: Math.round(clamp(y, 0, viewport.height - size)),
    size,
  };
}

/** moved is the box after a drag of dx/dy from `start`. */
export function moved(start: QrGeometry, dx: number, dy: number, viewport: QrViewport): QrGeometry {
  return {
    x: Math.round(clamp(start.x + dx, 0, viewport.width - start.size)),
    y: Math.round(clamp(start.y + dy, 0, viewport.height - start.size)),
    size: start.size,
  };
}

/** resized is the box after dragging the corner handle horizontally. */
export function resized(start: QrGeometry, dx: number, viewport: QrViewport): QrGeometry {
  const size = Math.round(clamp(start.size + dx, QR_MIN_SIZE, QR_MAX_SIZE));
  return {
    x: Math.round(clamp(start.x, 0, viewport.width - size)),
    y: Math.round(clamp(start.y, 0, viewport.height - size)),
    size,
  };
}

/**
 * keyed is the box after one keyboard press: arrows move it, plus and minus
 * resize it. Null means the key is not a QR control.
 */
export function keyed(
  box: QrGeometry,
  key: string,
  fine: boolean,
  viewport: QrViewport,
): QrGeometry | null {
  const step = fine ? QR_FINE_STEP : QR_STEP;
  switch (key) {
    case "ArrowLeft":
      return moved(box, -step, 0, viewport);
    case "ArrowRight":
      return moved(box, step, 0, viewport);
    case "ArrowUp":
      return moved(box, 0, -step, viewport);
    case "ArrowDown":
      return moved(box, 0, step, viewport);
    case "+":
    case "=":
      return resized(box, step, viewport);
    case "-":
    case "_":
      return resized(box, -step, viewport);
    default:
      return null;
  }
}

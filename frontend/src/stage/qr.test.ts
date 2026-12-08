// The invite QR geometry: the saved placement fitted onto the screen, drag and
// resize clamps, and the keyboard steps. Pure numbers, no pointer events.

import { describe, expect, it } from "vitest";
import {
  QR_DEFAULT_OFFSET,
  QR_DEFAULT_SIZE,
  QR_MAX_SIZE,
  QR_MIN_SIZE,
  QR_STEP,
  fitted,
  keyed,
  moved,
  resized,
} from "./qr";

const screen = { width: 1920, height: 1080 };

describe("invite QR geometry", () => {
  it("an unset placement starts in the top-left corner at the default size", () => {
    expect(fitted({ x: -1, y: -1, size: -1 }, screen)).toEqual({
      x: QR_DEFAULT_OFFSET,
      y: QR_DEFAULT_OFFSET,
      size: QR_DEFAULT_SIZE,
    });
  });

  it("a saved placement is kept exactly on the screen it was set on", () => {
    expect(fitted({ x: 40, y: 50, size: 180 }, screen)).toEqual({ x: 40, y: 50, size: 180 });
  });

  it("a placement from a larger screen is pulled back on screen", () => {
    expect(fitted({ x: 1800, y: 1000, size: 180 }, screen)).toEqual({ x: 1740, y: 900, size: 180 });
  });

  it("a size outside the handle's reach falls back to the default", () => {
    expect(fitted({ x: 10, y: 10, size: 10 }, screen).size).toBe(QR_DEFAULT_SIZE);
    expect(fitted({ x: 10, y: 10, size: 5000 }, screen).size).toBe(QR_MAX_SIZE);
  });

  it("dragging moves the box but never off the screen", () => {
    expect(moved({ x: 100, y: 100, size: 132 }, 20, -30, screen)).toEqual({ x: 120, y: 70, size: 132 });
    expect(moved({ x: 100, y: 100, size: 132 }, -500, -500, screen)).toEqual({ x: 0, y: 0, size: 132 });
    expect(moved({ x: 100, y: 100, size: 132 }, 5000, 5000, screen)).toEqual({ x: 1788, y: 948, size: 132 });
  });

  it("resizing keeps the box on the screen and inside the handle's range", () => {
    expect(resized({ x: 100, y: 100, size: 132 }, 100, screen)).toEqual({ x: 100, y: 100, size: 232 });
    expect(resized({ x: 100, y: 100, size: 132 }, -500, screen).size).toBe(QR_MIN_SIZE);
    expect(resized({ x: 100, y: 100, size: 132 }, 5000, screen).size).toBe(QR_MAX_SIZE);
    // Growing at the screen edge pulls the box back inside.
    expect(resized({ x: 1788, y: 948, size: 132 }, 100, screen)).toEqual({ x: 1688, y: 848, size: 232 });
  });

  it("arrow keys move, plus and minus resize, and shift makes it fine", () => {
    const box = { x: 100, y: 100, size: 132 };
    expect(keyed(box, "ArrowRight", false, screen)).toEqual({ x: 100 + QR_STEP, y: 100, size: 132 });
    expect(keyed(box, "ArrowUp", true, screen)).toEqual({ x: 100, y: 99, size: 132 });
    expect(keyed(box, "+", false, screen)).toEqual({ x: 100, y: 100, size: 132 + QR_STEP });
    expect(keyed(box, "-", true, screen)).toEqual({ x: 100, y: 100, size: 131 });
    expect(keyed(box, "Enter", false, screen)).toBeNull();
  });
});

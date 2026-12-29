const PREVIEW_ANCHOR = 0.64;

export function centerTrack(
  viewport: HTMLElement,
  track: HTMLElement,
  index: number,
  snap: boolean,
): void {
  const slot = track.children[Math.max(0, index)];
  if (!(slot instanceof HTMLElement)) return;

  // Upcoming lyrics get extra room below; a lone message is centered.
  const preview = index < 0 && !slot.classList.contains("placeholder");
  const anchor = viewport.clientHeight * (preview ? PREVIEW_ANCHOR : 0.5);
  const y = anchor - (preview ? 0 : slot.offsetTop) - slot.offsetHeight / 2;

  if (snap) track.style.transition = "none";
  track.style.transform = `translateY(${y.toFixed(2)}px)`;
  if (snap) {
    void track.offsetHeight; // Commit the initial position before restoring the slide.
    track.style.transition = "";
  }
}

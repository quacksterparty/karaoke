<!--
  The invite QR on the playing stage: the host drags it anywhere and resizes it
  from the corner handle, and the placement is saved server-side so a reload and
  a song change keep it. Arrows move it, plus and minus resize it, so a host on
  a keyboard can still place it. Geometry is pure (see qr.ts); this component
  only turns pointers and keys into it.
-->
<script lang="ts">
  import { fitted, keyed, moved, resized } from "./qr";
  import type { QrGeometry } from "./qr";

  let {
    url,
    saved,
    onSave,
    onDragChange,
  }: {
    url: string;
    saved: QrGeometry;
    onSave: (geometry: QrGeometry) => void;
    onDragChange: (dragging: boolean) => void;
  } = $props();

  /** One keyboard press settles before it is saved, so a nudge is one write. */
  const SAVE_DELAY_MS = 300;

  let box = $state.raw<HTMLButtonElement | null>(null);
  // Placed from the server's saved geometry by the effect below; -1 is unset.
  let geo = $state<QrGeometry>({ x: -1, y: -1, size: -1 });
  let resizing = $state(false);
  let width = $state(window.innerWidth);
  let height = $state(window.innerHeight);

  // Plain handles: only the geometry and the resize class render.
  let midDrag = false;
  // The server placement this box last applied, so its own edits never read
  // back into the effect as if they were a server change.
  let placed: QrGeometry | null = null;
  let start: { pointerX: number; pointerY: number; from: QrGeometry; resizing: boolean } | null = null;
  let saveTimer: number | null = null;

  // The server's placement wins whenever it changes and nobody is dragging;
  // the host's own nudge or drag stays on screen until the next save lands.
  $effect(() => {
    const next = fitted(saved, { width: window.innerWidth, height: window.innerHeight });
    if (midDrag) {
      return;
    }
    if (placed !== null && next.x === placed.x && next.y === placed.y && next.size === placed.size) {
      return;
    }
    placed = next;
    geo = next;
  });

  $effect(() => () => {
    if (saveTimer !== null) {
      window.clearTimeout(saveTimer);
    }
  });

  function scheduleSave(geometry: QrGeometry): void {
    if (saveTimer !== null) {
      window.clearTimeout(saveTimer);
    }
    saveTimer = window.setTimeout(() => {
      saveTimer = null;
      onSave(geometry);
    }, SAVE_DELAY_MS);
  }

  function pointerDown(event: PointerEvent): void {
    if (event.pointerType === "mouse" && event.button !== 0) {
      return;
    }
    const target = event.target;
    const onHandle = target instanceof Element && target.classList.contains("qr-handle");
    if (saveTimer !== null) {
      window.clearTimeout(saveTimer);
      saveTimer = null;
    }
    midDrag = true;
    resizing = onHandle;
    start = {
      pointerX: event.clientX,
      pointerY: event.clientY,
      from: { x: geo.x, y: geo.y, size: geo.size },
      resizing: onHandle,
    };
    try {
      box?.setPointerCapture(event.pointerId);
    } catch {
      // synthetic or already-released pointer: dragging still works
    }
    onDragChange(true);
    event.preventDefault();
  }

  function pointerMove(event: PointerEvent): void {
    if (start === null) {
      return;
    }
    const dx = event.clientX - start.pointerX;
    const dy = event.clientY - start.pointerY;
    geo = start.resizing
      ? resized(start.from, dx, { width, height })
      : moved(start.from, dx, dy, { width, height });
  }

  function finish(): void {
    if (start === null) {
      return;
    }
    // Capture the geometry this gesture produced before any later read can
    // replace it.
    const placedAt = { x: geo.x, y: geo.y, size: geo.size };
    start = null;
    midDrag = false;
    resizing = false;
    onDragChange(false);
    onSave(placedAt);
  }

  function keyDown(event: KeyboardEvent): void {
    const next = keyed(geo, event.key, event.shiftKey, { width, height });
    if (next === null) {
      return;
    }
    event.preventDefault();
    geo = next;
    scheduleSave(next);
  }

  function reflow(): void {
    width = window.innerWidth;
    height = window.innerHeight;
    if (!midDrag) {
      geo = fitted(geo, { width, height });
    }
  }

</script>

<svelte:window onresize={reflow} />

<button
  type="button"
  class={["qr-box", resizing && "resizing"]}
  hidden={url === ""}
  style:left="{geo.x}px"
  style:top="{geo.y}px"
  style:width="{geo.size}px"
  style:height="{geo.size}px"
  bind:this={box}
  aria-roledescription="movable invite QR code"
  aria-label="Invite QR code. Drag to move it, or use the arrow keys; shift and an arrow key move it a pixel, plus and minus resize it."
  onpointerdown={pointerDown}
  onpointermove={pointerMove}
  onpointerup={finish}
  onpointercancel={finish}
  onkeydown={keyDown}
>
  <img class="qr-img" src={url} alt="Join the party" draggable="false" />
  <span class="qr-handle" aria-hidden="true"></span>
</button>

<style>
  .qr-box {
    position: absolute;
    top: 24px;
    left: 24px;
    width: 132px;
    height: 132px;
    box-sizing: border-box;
    padding: 8px;
    border: 0;
    border-radius: 12px;
    background: #fff;
    box-shadow: 0 6px 20px rgba(0, 0, 0, 0.4);
    touch-action: none;
    cursor: grab;
    z-index: 3;
  }

  .qr-box:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }

  .qr-box.resizing {
    cursor: nwse-resize;
  }

  .qr-img {
    display: block;
    width: 100%;
    height: 100%;
    image-rendering: pixelated;
    pointer-events: none;
  }

  .qr-handle {
    position: absolute;
    right: 0;
    bottom: 0;
    width: 0;
    height: 0;
    border-left: 20px solid transparent;
    border-bottom: 20px solid var(--accent);
    border-bottom-right-radius: 12px;
    cursor: nwse-resize;
  }
</style>

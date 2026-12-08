<!--
  The stage display at /stage: the room screen the host opens on a TV. It
  polls /api/v1/stage/state (2 s idle, 500 ms while a song plays), wakes on the
  stage push stream and on foreground, and moves one lyric track instead of
  rebuilding it. The geometry is written from script; the stage owns its styles.
-->
<script lang="ts">
  import { onMount } from "svelte";
  import type { Payload } from "../lib/lyric-types.js";
  import { ApiError, getStageState, saveStageQR } from "../lib/api";
  import type { StageIdle, StageQueue, StageState, StageTrack } from "../lib/api-types";
  import { subscribe } from "../lib/live";
  import Theme from "../ui/Theme.svelte";
  import { accentFrom } from "./accent";
  import { browserClock, createStageOrder, createStagePoller } from "./controller";
  import type { StagePoller } from "./controller";
  import { wordUnits } from "./lyrics";
  import { createPaint } from "./paint";
  import type { StageRefs } from "./paint";
  import QrBox from "./QrBox.svelte";
  import type { QrGeometry } from "./qr";
  import { createStage } from "./state";
  import { layoutTrack } from "./track";

  /** The idle invite QR is sized from the screen, bounded to read from a sofa. */
  const IDLE_QR_RATIO = 0.36;
  const IDLE_QR_MAX = 360;
  /** The frame the lyric track is aimed at, as the legacy stage runs it. */
  const TICK_MS = 100;

  const stage = createStage();
  const order = createStageOrder();
  const paint = createPaint(() =>
    viewportEl !== null && trackEl !== null && progressEl !== null && fillEl !== null && timeEl !== null
      ? { viewport: viewportEl, track: trackEl, progress: progressEl, fill: fillEl, time: timeEl }
      : null,
  );

  // Everything that renders; the per-frame coordinates stay in paint.ts.
  let mode = $state<"idle" | "track">("idle");
  let idle = $state.raw<StageIdle | null>(null);
  let output = $state("");
  let accent = $state<string>();
  let queue = $state.raw<StageQueue[]>([]);
  let song = $state.raw<StageTrack | null>(null);
  let lyrics = $state.raw<Payload | null>(null);
  let qr = $state.raw<QrGeometry & { url: string }>({ url: "", x: -1, y: -1, size: -1 });
  let ready = $state(false);
  let signedOut = $state(false);
  let height = $state(window.innerHeight);

  let viewportEl = $state.raw<HTMLDivElement | null>(null);
  let trackEl = $state.raw<HTMLDivElement | null>(null);
  let progressEl = $state.raw<HTMLDivElement | null>(null);
  let fillEl = $state.raw<HTMLDivElement | null>(null);
  let timeEl = $state.raw<HTMLParagraphElement | null>(null);

  // Handles stay plain: only what renders is reactive.
  let poller: StagePoller | null = null;
  let stopLive: (() => void) | null = null;
  let qrDragging = false;

  let layout = $derived(mode === "track" ? layoutTrack(lyrics) : null);
  let previewQueue = $derived(queue.slice(0, 8));
  let idleQrPx = $derived(Math.round(Math.min(height * IDLE_QR_RATIO, IDLE_QR_MAX)));
  let metaSub = $derived(
    song === null ? "" : [song.artist, song.requester].filter((part) => part !== "").join(" · "),
  );
  let art = $derived(song !== null && song.cover_url !== "" ? `url("${cssURL(song.cover_url)}")` : "none");
  let next = $derived.by(() => {
    const index = queue.findIndex((row) => row.current);
    return queue[index + 1] ?? (index < 0 ? queue[0] : undefined) ?? null;
  });

  // A song or lyric change resets the track after the DOM patch, so the first
  // frame of a new song is placed instead of eased from the previous one.
  $effect(() => {
    paint.reset(layout);
  });

  // The accent belongs to the cover, exactly as the legacy stage reads it.
  $effect(() => {
    const cover = song?.cover_url;
    if (cover) return accentFrom(cover, (color) => (accent = color));
    accent = undefined;
  });

  onMount(() => {
    const ticker = window.setInterval(() => paint.tick(stage, browserClock.now()), TICK_MS);
    poller = createStagePoller({
      clock: browserClock,
      shown: () => ({
        since: stage.lyricsRevision ?? "-1",
        play: stage.trackPlayID === "" ? "0" : stage.trackPlayID,
      }),
      load: getStageState,
      accept: acceptRead,
      idle: () => stage.mode === "idle",
      fail,
    });
    poller.start();
    return () => {
      window.clearInterval(ticker);
      poller?.stop();
      stopLive?.();
      stopLive = null;
    };
  });

  // acceptRead folds one poll in. Ordering is checked here rather than in the
  // view, so a delayed read can never redraw the page the host just left.
  function acceptRead(payload: StageState): boolean {
    if (!order(payload)) {
      return false;
    }
    const dirty = stage.apply(payload, browserClock.now());
    if (dirty === null) {
      return true;
    }
    ready = true;
    ensureLive(payload.revision);
    if (dirty.length === 0) {
      return true; // a poll that changed nothing redraws nothing
    }
    mode = stage.mode;
    lyrics = stage.lyrics;
    if (dirty.includes("idle")) {
      idle = payload.idle ?? null;
      output = payload.output;
      queue = payload.queue;
    }
    if (dirty.includes("song")) {
      song = payload.track ?? null;
      queue = payload.queue;
    }
    const placement = { url: payload.qr, x: payload.qr_x, y: payload.qr_y, size: payload.qr_size };
    if (
      placement.url !== qr.url ||
      placement.x !== qr.x ||
      placement.y !== qr.y ||
      placement.size !== qr.size
    ) {
      qr = placement;
    }
    return true;
  }

  // Push only says the revision moved: it wakes a poll, it never edits the page.
  function ensureLive(revision: string): void {
    if (stopLive !== null || signedOut) {
      return;
    }
    stopLive = subscribe("stage", revision, () => poller?.wake());
  }

  function fail(err: unknown): void {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
      // The host session is gone: this display must not keep showing the party.
      signedOut = true;
      poller?.stop();
      stopLive?.();
      stopLive = null;
      idle = null;
      song = null;
      lyrics = null;
      queue = [];
      mode = "idle";
      return;
    }
    // A dropped connection or a server hiccup keeps the last frame: the next
    // poll retries and the stream reconnects by itself.
  }

  // A lost save only means the server keeps the placement it already had.
  function saveQr(geometry: QrGeometry): void {
    void saveStageQR(geometry).catch(() => {});
  }

  function onVisibilityChange(): void {
    if (document.visibilityState === "visible") {
      poller?.wake();
    }
  }

  function onResize(): void {
    if (!qrDragging) {
      paint.resize();
    }
  }

  // The cover URL is a style value, so quotes and backslashes never reach it.
  function cssURL(url: string): string {
    return url.replace(/["\\]/g, "");
  }
</script>

<svelte:head>
  <title>Quackster Karaoke</title>
  <link rel="icon" href="/static/duck.svg" />
</svelte:head>

<svelte:window bind:innerHeight={height} onresize={onResize} onfocus={() => poller?.wake()} />
<svelte:document onvisibilitychange={onVisibilityChange} />

<Theme>
{#if signedOut}
  <div class="stage" style:--accent={accent}>
    <main class="stage-root">
      <div class="stage-body">
        <p class="muted">The host session ended. Sign in on the host console to show the stage.</p>
      </div>
    </main>
  </div>
{:else}
  <div class="stage" style:--accent={accent}>
    <main class="stage-root">
      <div class="art" style:background-image={art}></div>
      <div class="scrim"></div>
      <div class="stage-body">
        {#if mode === "track"}
          <div class="lyric-viewport" bind:this={viewportEl}>
            <div class="lyric-track" bind:this={trackEl}>
              {#if layout}
                {#each layout.slots as slot (slot.key)}
                  {#if slot.kind === "ring"}
                    <div class="ring-slot off">
                      <div class="ring"><span class="ring-count"></span></div>
                    </div>
                  {:else if slot.kind === "block"}
                    <div class="lyric-block">
                      <!-- Rows and words are positional: the sung state of a
                           position is what changes, never which word it is. -->
                      {#each slot.lines as line, row (row)}
                        <p class="lyric-line">
                          {#if line.words !== undefined && line.words.length > 0}
                            {#each wordUnits(line.words) as word, index (index)}
                              <span class="word">{word.text}</span>
                            {/each}
                          {:else}
                            {line.text}
                          {/if}
                        </p>
                      {/each}
                    </div>
                  {:else if slot.kind === "line"}
                    <div class="lyric-block"><p class="lyric-line">{slot.text}</p></div>
                  {:else}
                    <p class="lyric-block placeholder">{slot.text}</p>
                  {/if}
                {/each}
              {/if}
            </div>
          </div>
        {:else if ready}
          <div class="idle">
            <h1 class="brand">
              <img class="brand-duck" src="/static/duck.svg" alt="" />
              Quackster <span class="brand-suffix">Karaoke</span>
            </h1>
            {#if idle !== null && idle.qr !== ""}
              <img class="qr" src={idle.qr} alt="Invite QR code" width={idleQrPx} height={idleQrPx} />
            {/if}
            {#if idle !== null && idle.join_url !== ""}
              <p class="invite">{idle.join_url}</p>
            {/if}
            <p class="eyebrow">Scan to add a song</p>
            {#if output !== ""}
              <p class="muted small">{output}</p>
            {/if}
            <div class="idle-queue">
              {#if previewQueue.length === 0}
                <p class="muted">The queue is empty.</p>
              {:else}
                <ol class="queue">
                  {#each previewQueue as item (item.position)}
                    <li class="entry">
                      <div class="who">{item.name}</div>
                      <div class="song"><strong>{item.title}</strong> <span class="muted">{item.artist}</span></div>
                      {#if item.boosted}<span class="pill boost">boosted</span>{/if}
                    </li>
                  {/each}
                </ol>
              {/if}
            </div>
          </div>
        {:else}
          <p class="muted">Loading the stage…</p>
        {/if}
      </div>

      <footer class="stage-footer" hidden={mode !== "track"}>
        {#if song !== null}
          {#if song.cover_url !== ""}
            <img class="cover" src={song.cover_url} alt="" />
          {:else}
            <img class="cover" alt="" hidden />
          {/if}
          <div class="meta">
            <p class="meta-title">{song.title}</p>
            <p class="meta-sub">{metaSub}</p>
          </div>
        {/if}
        <div
          class="progress"
          role="progressbar"
          aria-label="Song progress"
          aria-valuemin="0"
          aria-valuemax="100"
          aria-valuenow="0"
          bind:this={progressEl}
        >
          <div class="progress-fill" bind:this={fillEl}></div>
        </div>
        <p class="stage-time muted small" bind:this={timeEl}></p>
        {#if next !== null}
          <div class="next-row">
            {#if next.cover_url !== ""}
              <img class="next-cover" src={next.cover_url} alt="" />
            {:else}
              <img class="next-cover" alt="" hidden />
            {/if}
            <span class="next-text">Next · {next.title} — {next.artist}{next.name !== "" ? ` · ${next.name}` : ""}</span>
          </div>
        {/if}
      </footer>

      <img class="stage-logo" src="/static/duck.svg" alt="" hidden={mode !== "track"} />

      {#if mode === "track"}
        <QrBox url={qr.url} saved={qr} onSave={saveQr} onDragChange={(dragging) => (qrDragging = dragging)} />
      {/if}
    </main>
  </div>
{/if}
</Theme>

<style>
  .qr {
    box-sizing: border-box;
    background: #fff;
    padding: 12px;
    border-radius: 12px;
    width: 220px;
    height: 220px;
    image-rendering: pixelated;
  }

  .stage {
    /* The glow takes the cover accent, so the backdrop belongs to the song. */
    background: radial-gradient(
      120% 120% at 50% 0%,
      color-mix(in srgb, var(--accent) 30%, var(--bg)) 0%,
      var(--bg) 70%
    );
    position: fixed;
    inset: 0;
    overflow: hidden;
  }

  .stage-root {
    position: fixed;
    inset: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  /* The cover should still be recognisable: light blur, a dark scrim for text. */
  .stage-root .art {
    position: absolute;
    inset: -6%;
    background-size: cover;
    background-position: center;
    filter: blur(16px) saturate(1.1);
    opacity: 0.8;
    transform: scale(1.08);
    transition: background-image 240ms ease;
  }

  .stage-root .scrim {
    position: absolute;
    inset: 0;
    background: linear-gradient(
      to bottom,
      rgba(9, 7, 8, 0.5) 0%,
      rgba(9, 7, 8, 0.68) 55%,
      rgba(9, 7, 8, 0.94) 100%
    );
  }

  /* The duck holds the free top-right corner: clear of the lyrics, the footer
     and the invite QR, which starts top-left and is moved by the host. */
  .stage-logo {
    position: absolute;
    top: 2.4vh;
    right: 2.4vw;
    width: clamp(2rem, 4.5vh, 3.5rem);
    height: auto;
    opacity: 0.5;
    pointer-events: none;
    z-index: 2;
  }

  .stage-body {
    position: relative;
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    min-height: 0;
    padding: 5vh 4vw 0;
  }

  .lyric-viewport {
    position: relative;
    /* The full padded width: an active line is never wrapped, so a long one
       needs the room rather than a smaller size. */
    width: 100%;
    height: min(54vh, 34rem);
    overflow: hidden;
    -webkit-mask-image: linear-gradient(
      transparent,
      #000 14%,
      #000 86%,
      transparent
    );
    mask-image: linear-gradient(transparent, #000 14%, #000 86%, transparent);
  }

  .lyric-track {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.7rem;
    will-change: transform;
    /* The slide. This is the only place its timing lives: a line change writes
       the aim once and the browser eases it. */
    transition: transform 800ms cubic-bezier(0.22, 0.85, 0.3, 1);
  }

  .lyric-block {
    width: 100%;
    text-align: center;
    color: var(--muted);
    font-weight: 650;
    font-size: clamp(1rem, 1.9vw, 1.8rem);
    /* A length, not a ratio: the active line then grows without pushing the other
       lines around, so the aim it slides to has stopped moving. */
    line-height: calc(clamp(1rem, 1.9vw, 1.8rem) * 1.22);
    /* One row, always. A line that wrapped would re-wrap when it grows, so the
       track gives it width instead; anything past the screen is clipped at the
       viewport edge rather than pushed onto a second row. */
    white-space: nowrap;
    opacity: 0.55;
    /* Slow fade out of the accent; the active rule fades in quickly. */
    transition:
      color 1400ms ease,
      opacity 1400ms ease,
      font-size 300ms ease;
  }

  .lyric-block:global(.active) {
    color: var(--accent);
    font-weight: 800;
    font-size: clamp(1.6rem, 3.6vw, 3.2rem);
    opacity: 1;
    /* Air around the grown block, proportional to its size via em. Keep it out of
       the transitions: an animated margin would move the slide's aim mid-flight. */
    margin-block: 0.4em;
    /* A block that carries several written lines must not stack them on top of
       each other, which is what the base rule's small line height does at this
       size. A length, not a ratio: the font-size transition must not drag the row
       height along after the aim has been set. */
    line-height: calc(clamp(1.6rem, 3.6vw, 3.2rem) * 1.15);
    transition:
      color 320ms ease,
      opacity 320ms ease,
      font-size 300ms ease;
  }

  .lyric-block:global(.gone) {
    opacity: 0.35;
  }

  /* A "no lyrics"/"instrumental" message is the only thing on the stage, so it
     carries the accent and full contrast instead of the dim inactive lyric look. */
  .lyric-block.placeholder {
    color: var(--accent);
    opacity: 1;
  }

  .lyric-line {
    margin: 0;
  }

  .lyric-block:global(.active) .word {
    color: var(--text);
    transition: color 900ms ease;
  }

  .lyric-block:global(.active) .word:global(.sung) {
    color: var(--accent);
  }

  /* The countdown sits in the lyric slot, where the next line would appear. */
  /* The countdown is a slot in the lyric track: it slides in like a line. */
  .ring-slot {
    display: flex;
    justify-content: center;
    align-items: center;
    width: 100%;
    padding: 0.2rem 0;
    transition: opacity 300ms ease;
  }

  .ring-slot.off {
    opacity: 0;
  }

  .ring-slot:global([hidden]) {
    display: none;
  }

  .ring {
    position: relative;
    width: clamp(2.8rem, 6vh, 4rem);
    aspect-ratio: 1;
    border-radius: 50%;
    display: grid;
    place-items: center;
    background: conic-gradient(
      var(--accent) calc(var(--p, 0) * 1%),
      rgba(255, 255, 255, 0.14) 0
    );
    transition: opacity 200ms ease;
  }

  .ring::before {
    content: "";
    position: absolute;
    inset: 9%;
    border-radius: 50%;
    background: black;
  }

  .ring-count {
    position: relative;
    font-weight: 800;
    font-size: clamp(0.9rem, 1.4vw, 1.2rem);
    color: var(--accent);
    font-variant-numeric: tabular-nums;
  }

  .ring:global(.held) {
    opacity: 0.6;
  }

  .next-row {
    grid-column: 1 / -1;
    display: flex;
    align-items: center;
    gap: 0.6rem;
    margin-top: 0.25rem;
  }

  .next-cover {
    width: 40px;
    height: 40px;
    border-radius: 8px;
    object-fit: cover;
    background: var(--surface-2);
  }

  .next-text {
    color: var(--muted);
    font-size: clamp(0.8rem, 1.1vw, 1rem);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* The footer is one display rule away from ignoring the hidden attribute, which
     stage.js sets while no song plays. */
  .stage-footer[hidden] {
    display: none;
  }

  .stage-footer {
    position: relative;
    width: min(72rem, 100%);
    margin: 0 auto;
    padding: 1rem 4vw 2vh;
    display: grid;
    grid-template-columns: auto 1fr;
    grid-template-rows: auto auto auto;
    column-gap: 1rem;
    row-gap: 0.45rem;
    align-items: center;
  }

  .cover {
    grid-row: 1 / span 2;
    width: 72px;
    height: 72px;
    border-radius: 12px;
    object-fit: cover;
    background: var(--surface);
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.45);
  }

  .meta {
    min-width: 0;
    grid-row: 1 / span 2;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }

  .meta-title {
    margin: 0;
    font-weight: 800;
    font-size: clamp(1rem, 1.6vw, 1.4rem);
  }

  .meta-sub {
    margin: 0;
    color: var(--muted);
    font-size: clamp(0.8rem, 1.1vw, 1rem);
  }

  .progress {
    grid-column: 1 / -1;
    height: 5px;
    border-radius: 999px;
    background: rgba(255, 255, 255, 0.12);
    overflow: hidden;
  }

  .progress-fill {
    height: 100%;
    width: 0;
    background: var(--accent);
    border-radius: inherit;
    transition: width 400ms linear;
  }

  .stage-time {
    grid-column: 1 / -1;
    margin: 0;
  }

  .idle {
    display: flex;
    flex-direction: column;
    align-items: center;
    width: 100%;
    gap: 1rem;
    text-align: center;
    max-height: 100%;
    overflow: hidden;
  }

  .brand {
    display: flex;
    align-items: center;
    margin-top: 1rem;
    gap: 0.45em;
  }

  /* The idle stage is the one place the brand is the whole screen. */
  .idle .brand {
    font-size: clamp(2rem, 5vw, 4rem);
    letter-spacing: -0.02em;
  }

  .brand-duck {
    width: 1em;
    height: 1em;
    flex: 0 0 auto;
  }

  .brand-suffix {
    color: var(--muted);
    font-weight: 600;
  }

  .idle .qr {
    width: min(36vh, 360px);
    height: min(36vh, 360px);
  }

  .invite {
    margin: 0;
    font-size: clamp(0.8rem, 1.3vw, 1.1rem);
    color: var(--muted);
    word-break: break-all;
  }

  .idle-queue {
    max-width: 46rem;
    width: 100%;
    text-align: left;
    font-size: clamp(0.85rem, 1.2vw, 1.05rem);
    max-height: 22vh;
    overflow: hidden;
  }

  .eyebrow {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    margin: 0 0 0.5rem;
    text-transform: uppercase;
    letter-spacing: 0.12em;
    font-size: 0.72rem;
    color: var(--muted);
  }

  .pill {
    display: inline-block;
    padding: 0.2rem 0.6rem;
    border-radius: 999px;
    font-size: 0.75rem;
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--accent);
    text-transform: capitalize;
  }

  .pill.boost {
    background: color-mix(in srgb, var(--accent) 26%, transparent);
  }

  h1 { margin: 0; line-height: 1.15; }
  .muted { color: var(--muted); }
  .small { font-size: 0.85rem; }
  .queue { list-style: none; padding: 0; margin: 0; display: grid; gap: 0.4rem; }
  .entry { display: flex; align-items: center; gap: 0.6rem; padding: 0.55rem 0.6rem; border-radius: 12px; background: var(--surface-2); }
  .who { max-width: 6rem; color: var(--muted); font-size: 0.8rem; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
  .song { flex: 1; min-width: 0; }
  @media (prefers-reduced-motion: reduce) {
    .art, .lyric-track, .lyric-block, .lyric-block:global(.active), .word, .ring-slot, .ring, .progress-fill { transition: none; }
  }
</style>

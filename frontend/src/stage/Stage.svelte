<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError, getStageState, saveStageQR } from "../lib/api";
  import type { StagePlayback, StageState } from "../lib/api-types";
  import { subscribe } from "../lib/live";
  import Theme from "../ui/Theme.svelte";
  import { accentFrom } from "./accent";
  import {
    browserClock,
    createStageOrder,
    createStagePoller,
    type StagePoller,
  } from "./controller";
  import { frame } from "./frame";
  import LyricTrack from "./LyricTrack.svelte";
  import QrBox from "./QrBox.svelte";
  import type { QrGeometry } from "./qr";
  import { applyPlayback, applyStagePlayback, positionAt, type Playback } from "./state";
  import { layoutTrack } from "./track";

  const TICK_MS = 100;
  const STREAM_STALE_MS = 4000;
  const order = createStageOrder();

  let snapshot = $state.raw<StageState | null>(null);
  let playback = $state.raw<Playback | null>(null);
  let now = $state(0);
  let accent = $state<string>();
  let signedOut = $state(false);
  let poller: StagePoller | null = null;
  let stopLive: (() => void) | null = null;
  let lastPushAt: number | null = null;

  let idle = $derived(snapshot?.idle);
  let queue = $derived(snapshot?.queue ?? []);
  let previewQueue = $derived(queue.slice(0, 8));
  let song = $derived(playback === null ? undefined : snapshot?.track);
  let cover = $derived(song?.cover_url);
  let metaSub = $derived(
    [song?.artist, song?.requester].filter(Boolean).join(" · "),
  );
  let art = $derived(cover ? `url("${cssURL(cover)}")` : "none");
  let next = $derived(queue[queue.findIndex((row) => row.current) + 1]);

  let lyrics = $derived(playback?.lyrics);
  let layout = $derived(layoutTrack(lyrics));
  let playing = $derived(playback?.playing === true);
  let view = $derived(
    playback === null
      ? null
      : frame({
          ...layout,
          t: positionAt(playback, now),
          cursor: snapshot?.cursor ?? 0,
          duration: playback.duration,
          playing,
          partyState: snapshot?.state ?? "",
          credit: lyrics?.credit ?? "",
        }),
  );

  $effect(() => {
    if (!playing) return;
    const timer = window.setInterval(() => (now = browserClock.now()), TICK_MS);
    return () => window.clearInterval(timer);
  });

  $effect(() => {
    accent = undefined;
    if (cover) return accentFrom(cover, (color) => (accent = color));
  });

  onMount(() => {
    poller = createStagePoller({
      clock: browserClock,
      shown: () => ({
        since: playback?.lyricsRevision ?? "-1",
        play: playback?.playID ?? "0",
      }),
      load: getStageState,
      accept: acceptRead,
      idle: () => playback === null,
      streaming: () =>
        lastPushAt !== null && (playback === null || browserClock.now() - lastPushAt < STREAM_STALE_MS),
      fail,
    });
    poller.start();
    return stop;
  });

  function acceptRead(payload: StageState): boolean {
    if (!order(payload)) return false;

    now = browserClock.now();
    playback = applyPlayback(playback, payload, now);
    snapshot = payload;
    stopLive ??= subscribe("stage", payload.revision, () => poller?.wake(), {
      onPlayback: acceptPush,
      onDisconnect: resumePolling,
    });
    return true;
  }

  function acceptPush(sample: StagePlayback): void {
    // A new party can reuse a play ID. Wait for its metadata before moving the clock.
    if (sample.revision !== snapshot?.revision || sample.play_id !== snapshot?.play_id) return;
    now = browserClock.now();
    lastPushAt = now;
    playback = applyStagePlayback(playback, sample, now);
  }

  function resumePolling(): void {
    if (lastPushAt === null) return;
    lastPushAt = null;
    poller?.wake();
  }

  function stop(): void {
    poller?.stop();
    stopLive?.();
    stopLive = null;
  }

  function fail(err: unknown): void {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
      signedOut = true;
      stop();
      snapshot = null;
      playback = null;
    }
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

  // The cover URL is a style value, so quotes and backslashes never reach it.
  function cssURL(url: string): string {
    return url.replace(/["\\]/g, "");
  }
</script>

<svelte:head>
  <title>Quackster Karaoke</title>
  <link rel="icon" href="/static/duck.svg" />
</svelte:head>

<svelte:window onfocus={() => poller?.wake()} />
<svelte:document onvisibilitychange={onVisibilityChange} />

<Theme>
  <div class="stage" style:--accent={accent}>
    <main class="stage-root">
      {#if !signedOut}
        <div class="art" style:background-image={art}></div>
        <div class="scrim"></div>
      {/if}
      <div class="stage-body">
        {#if signedOut}
          <p class="muted">The host session ended. Sign in on the host console to show the stage.</p>
        {:else if playback && view}
          <LyricTrack {layout} {view} playID={playback.playID} />
        {:else if snapshot}
          <div class="idle">
            <h1 class="brand">
              <img class="brand-duck" src="/static/duck.svg" alt="" />
              Quackster <span class="brand-suffix">Karaoke</span>
            </h1>
            {#if idle?.qr}
              <img class="qr" src={idle.qr} alt="Invite QR code" />
            {/if}
            {#if idle?.join_url}
              <p class="invite">{idle.join_url}</p>
            {/if}
            <p class="eyebrow">Scan to add a song</p>
            {#if snapshot.output}
              <p class="muted small">{snapshot.output}</p>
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

      {#if song && snapshot && view}
        <footer class="stage-footer">
          {#if song.cover_url}
            <img class="cover" src={song.cover_url} alt="" />
          {/if}
          <div class="meta">
            <p class="meta-title">{song.title}</p>
            <p class="meta-sub">{metaSub}</p>
          </div>
          <div
            class="progress"
            role="progressbar"
            aria-label="Song progress"
            aria-valuemin="0"
            aria-valuemax="100"
            aria-valuenow={view.progress.valueNow}
          >
            <div class="progress-fill" style:width={`${view.progress.pct.toFixed(1)}%`}></div>
          </div>
          <p class="stage-time muted small">{view.progress.text}</p>
          {#if next}
            <div class="next-row">
              {#if next.cover_url}
                <img class="next-cover" src={next.cover_url} alt="" />
              {/if}
              <span class="next-text">Next · {next.title} — {next.artist}{next.name ? ` · ${next.name}` : ""}</span>
            </div>
          {/if}
        </footer>

        <img class="stage-logo" src="/static/duck.svg" alt="" />
        <QrBox
          url={snapshot.qr}
          saved={{ x: snapshot.qr_x, y: snapshot.qr_y, size: snapshot.qr_size }}
          onSave={saveQr}
        />
      {/if}
    </main>
  </div>
</Theme>

<style>
  .qr {
    box-sizing: border-box;
    background: #fff;
    padding: 12px;
    border-radius: 12px;
    width: min(36vh, 360px);
    height: min(36vh, 360px);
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
    .art, .progress-fill { transition: none; }
  }
</style>

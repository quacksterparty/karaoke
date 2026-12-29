<!--
  The one Now Playing card for guest phones and the host console. Timed lyrics
  follow the playback anchor from the snapshot; manual lyrics follow Go's
  cursor; the hide preference is per device. The card is not remounted on a new
  sample, only its highlight moves.
-->
<script lang="ts">
  import type { NowPlaying } from "../lib/api-types";
  import Button from "../ui/Button.svelte";
  import { activeIndex } from "../stage/lyrics";
  import {
    orderedTimedLines,
    elapsedSeconds,
    lyricMode,
    offersPaste,
    shouldReveal,
    showsManualControls,
    type PasteTarget,
    type WriteResult,
  } from "./lyrics";

  let {
    now,
    openPaste,
    stepLine,
  }: {
    now: NowPlaying;
    openPaste: (target: PasteTarget) => void;
    stepLine: (playID: string, direction: 1 | -1) => Promise<WriteResult>;
  } = $props();

  // Hiding the lyrics is a per-device choice, kept across cards and reloads.
  const prefKey = "qk-lyrics-hidden";
  const tickMs = 250;

  let hidden = $state(storedHidden());
  let box = $state<HTMLDivElement | null>(null);
  let active = $state(-1);
  // A line step and its answer belong to the attempt that asked. A poll that
  // shows the next song neither blocks its buttons nor repeats the notice.
  let pending = $state<{ playID: string; direction: 1 | -1 } | null>(null);
  let outcome = $state<{ playID: string; ok: boolean; message: string } | null>(
    null,
  );

  let playID = $derived(now.play_id);
  let stepping = $derived(
    pending !== null && pending.playID === playID
      ? pending.direction === 1
        ? "next"
        : "previous"
      : "",
  );
  let lineFailure = $derived(
    outcome !== null && outcome.playID === playID && !outcome.ok
      ? outcome.message
      : "",
  );
  let mode = $derived(lyricMode(now.lyrics));
  let timed = $derived(orderedTimedLines(now.lyrics));
  let plain = $derived(now.lyrics.plain);
  let cursor = $derived(now.lyrics.cursor);

  function storedHidden(): boolean {
    try {
      return localStorage.getItem(prefKey) === "1";
    } catch {
      return false;
    }
  }

  // A new sample re-anchors the highlight; the attempt keys it, not the poll.
  $effect(() => {
    const anchor = {
      position: now.position,
      at: performance.now(),
      playing: now.playing,
    };
    if (mode !== "timed") {
      active = -1;
      return;
    }
    const lines = timed;
    let shown = -2;
    const paint = (): void => {
      const index = activeIndex(
        lines,
        elapsedSeconds(anchor, performance.now()),
      );
      if (index !== shown) {
        shown = index;
        active = index;
      }
    };
    paint();
    if (!anchor.playing) {
      return;
    }
    const timer = setInterval(paint, tickMs);
    return () => clearInterval(timer);
  });

  $effect(() => {
    // Reset the viewport for a new attempt, not for each position sample.
    if (playID && box) box.scrollTop = 0;
  });

  // Scroll only when the line on screen is outside the viewport.
  $effect(() => {
    const index = mode === "plain" ? cursor : active;
    if (!playID || hidden || box === null || index < 0) {
      return;
    }
    const line = box.children[index];
    if (!(line instanceof HTMLElement)) {
      return;
    }
    if (shouldReveal(box, line)) {
      box.scrollTop =
        line.offsetTop - box.clientHeight / 2 + line.offsetHeight / 2;
    }
  });

  function toggle(): void {
    hidden = !hidden;
    try {
      localStorage.setItem(prefKey, hidden ? "1" : "0");
    } catch {
      // Storage blocked: the choice lasts until the next load.
    }
  }

  async function step(direction: 1 | -1): Promise<void> {
    if (pending !== null) {
      return; // one line write at a time, whichever attempt is displayed
    }
    const forPlay = playID;
    pending = { playID: forPlay, direction };
    outcome = null;
    const result = await stepLine(forPlay, direction);
    pending = null;
    outcome = { playID: forPlay, ok: result.ok, message: result.message };
  }
</script>

<section class="card now">
  <div class="top">
    <p class="eyebrow">Now playing</p>
    {#if (mode === "timed" && timed.length > 0) || (mode === "plain" && plain.length > 0)}
      <Button
        small
        tone="ghost"
        onclick={toggle}
        aria-controls="phone-lyrics"
        aria-expanded={!hidden}
      >
        {hidden ? "Show lyrics" : "Hide lyrics"}
      </Button>
    {/if}
  </div>
  <div class="head">
    {#if now.cover_url !== ""}
      <img
        class="thumb"
        src={now.cover_url}
        alt=""
        width="56"
        height="56"
        loading="lazy"
      />
    {/if}
    <div class="grow">
      <strong>{now.title}</strong>
      <span class="muted">{now.artist} · requested by {now.requester}</span>
    </div>
    <span class="pill">{now.playing ? "playing" : "paused"}</span>
  </div>

  {#if mode === "timed" && timed.length > 0}
    <div class="lyrics" id="phone-lyrics" bind:this={box} {hidden}>
      {#each timed as line, i (i)}
        <p class={["line", i === active && "active", i < active && "gone"]}>
          {line.text}
        </p>
      {/each}
    </div>
  {:else if mode === "plain" && plain.length > 0}
    <div class="lyrics" id="phone-lyrics" bind:this={box} {hidden}>
      {#each plain as line, i (i)}
        <p
          class={[
            "line",
            i === now.lyrics.cursor && "active",
            i < now.lyrics.cursor && "gone",
          ]}
        >
          {line}
        </p>
      {/each}
    </div>
    {#if showsManualControls(now.lyrics)}
      <div class="controls">
        <Button
          tone="ghost"
          onclick={() => void step(-1)}
          disabled={pending !== null}
        >
          {stepping === "previous" ? "Backing up…" : "Previous line"}
        </Button>
        <Button
          tone="ghost"
          onclick={() => void step(1)}
          disabled={pending !== null}
        >
          {stepping === "next" ? "Moving on…" : "Next line"}
        </Button>
      </div>
      {#if lineFailure}
        <p class="alert" role="alert">{lineFailure}</p>
      {/if}
    {/if}
  {:else if mode === "instrumental"}
    <p class="muted small">Instrumental. Enjoy the silence solo.</p>
  {:else if mode === "looking_up"}
    <p class="muted small">Looking up lyrics…</p>
  {:else if offersPaste(now.lyrics)}
    <p class="muted small">
      No lyrics found. Paste them and drive the lines from here.
    </p>
    <Button
      small
      tone="ghost"
      onclick={() =>
        openPaste({
          entryID: now.entry_id,
          title: now.title,
          artist: now.artist,
        })}
    >
      Paste lyrics
    </Button>
  {/if}
  {#if now.lyrics.credit !== ""}
    <p class="muted small">{now.lyrics.credit}</p>
  {/if}
</section>

<style>
  .card {
    background: var(--surface-2);
    border-radius: var(--radius);
    padding: 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .top,
  .head,
  .controls {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }
  .head {
    gap: 0.75rem;
  }
  .controls {
    flex-wrap: wrap;
  }
  .top .eyebrow,
  .grow {
    flex: 1;
    min-width: 0;
  }
  .head strong,
  .head .muted {
    display: block;
    overflow-wrap: anywhere;
  }
  .eyebrow {
    font-size: 0.72rem;
    letter-spacing: 0.12em;
    text-transform: uppercase;
  }
  .eyebrow,
  .muted {
    color: var(--muted);
    margin: 0;
  }
  .small {
    font-size: 0.85rem;
  }
  .alert {
    color: var(--danger);
    margin: 0;
  }
  .pill {
    font-size: 0.75rem;
    border-radius: 999px;
    padding: 0.2rem 0.6rem;
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--accent);
    white-space: nowrap;
  }
  .thumb {
    border-radius: 10px;
    object-fit: cover;
    flex: none;
  }
  .lyrics {
    position: relative; /* Each line's offsetTop must be relative to this scroller. */
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    max-height: 40vh;
    overflow-y: auto;
    overscroll-behavior: contain;
  }
  .lyrics[hidden] {
    display: none;
  }
  .line {
    flex: none;
    margin: 0;
    font-weight: 650;
    line-height: 1.3;
    color: var(--muted);
  }
  .line.active {
    color: var(--accent);
    font-weight: 800;
    font-size: 1.15rem;
  }
  .line.gone {
    opacity: 0.45;
  }
</style>

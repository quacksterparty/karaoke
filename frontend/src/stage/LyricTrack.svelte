<!--
  The stage lyric viewport: one track element that paint.ts moves with a single
  transform, plus the countdown rings and positioned slots from the layout. The
  layout decides the children, so a poll or a position sample never rebuilds
  them; the viewport and track elements are handed back for the paint adapter.
-->
<script lang="ts">
  import { wordUnits } from "./lyrics.js";
  import type { TrackLayout } from "./track.js";

  let {
    layout,
    viewport = $bindable<HTMLDivElement | null>(null),
    track = $bindable<HTMLDivElement | null>(null),
  }: {
    layout: TrackLayout | null;
    viewport?: HTMLDivElement | null;
    track?: HTMLDivElement | null;
  } = $props();
</script>

<div class="lyric-viewport" bind:this={viewport}>
  <div class="lyric-track" bind:this={track}>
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

<style>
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

  @media (prefers-reduced-motion: reduce) {
    .lyric-track, .lyric-block, .lyric-block:global(.active), .word, .ring-slot, .ring { transition: none; }
  }
</style>

<script lang="ts">
  import type { Frame } from "./frame";
  import { textWidth, wordUnits } from "./lyrics";
  import { centerTrack } from "./paint";
  import type { TrackLayout } from "./track";

  let {
    layout,
    view,
    playID,
  }: {
    layout: TrackLayout;
    view: Frame;
    playID: string;
  } = $props();

  let viewport = $state<HTMLDivElement>();
  let track = $state<HTMLDivElement>();
  let activeIndex = $derived(view.index);
  let lastLayout: TrackLayout | undefined;
  let lastPlayID: string | undefined;

  $effect(() => {
    if (!viewport || !track) return;

    const snap = lastLayout !== layout || lastPlayID !== playID;
    lastLayout = layout;
    lastPlayID = playID;
    centerTrack(viewport, track, activeIndex, snap);
  });

  function observeViewport(element: HTMLDivElement): () => void {
    const observer = new ResizeObserver(() => {
      if (track) centerTrack(element, track, activeIndex, false);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }
</script>

<div class="lyric-viewport" bind:this={viewport} {@attach observeViewport}>
  <div class="lyric-track" bind:this={track}>
    {#each layout.slots as slot (slot.key)}
      {#if slot.kind === "ring"}
        {@const ring = view.ring.slots[slot.ringIndex]}
        <div
          class={["ring-slot", ring?.off && "off"]}
          hidden={ring?.hidden ?? true}
        >
          <div class={["ring", ring?.held && "held"]} style:--p={ring?.percent}>
            <span class="ring-count">{ring?.count}</span>
          </div>
        </div>
      {:else}
        <div
          class={[
            "lyric-block",
            {
              active: slot.child === activeIndex,
              gone: slot.child < activeIndex,
              placeholder: slot.kind === "placeholder",
            },
          ]}
          style:--chars={slot.kind === "block" ? textWidth(slot.lines) : undefined}
        >
          {#if slot.kind === "block"}
            {#each slot.lines as line, row (line)}
              <p class="lyric-line">
                {#if line.words?.length}
                  {#each wordUnits(line.words) as word, index (word)}
                    <span
                      class={[
                        "word",
                        slot.child === activeIndex &&
                          view.words?.rows[row]?.[index] &&
                          "sung",
                      ]}
                    >
                      {word.text}
                    </span>
                  {/each}
                {:else}
                  {line.text}
                {/if}
              </p>
            {/each}
          {:else}
            <p class="lyric-line">{slot.text}</p>
          {/if}
        </div>
      {/if}
    {/each}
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
    /* The widest size that still fits this line on the screen: 0.6em is a
       generous average letter, and the stage pads 4vw on each side. */
    --fit: calc(92vw / (var(--chars, 1) * 0.6));
    font-size: min(clamp(1rem, 1.9vw, 1.8rem), var(--fit));
    /* A length, not a ratio: the active line then grows without pushing the other
       lines around, so the aim it slides to has stopped moving. */
    line-height: calc(clamp(1rem, 1.9vw, 1.8rem) * 1.22);
    /* One row, always. A line that wrapped would re-wrap when it grows, so the
       track gives it width instead, and a line too long even for that gets a
       smaller size rather than losing its ends at the screen edge. */
    white-space: nowrap;
    /* Singers read ahead, so the next lines must be legible across a room. */
    opacity: 0.85;
    /* Slow fade out of the accent; the active rule fades in quickly. */
    transition:
      color 1400ms ease,
      opacity 1400ms ease,
      font-size 300ms ease;
  }

  .lyric-block.active {
    color: var(--accent);
    font-weight: 800;
    --active-font-size: min(clamp(1.6rem, 3.6vw, 3.2rem), var(--fit));
    font-size: var(--active-font-size);
    opacity: 1;
    /* Use the final font size for spacing so the slide can measure its target
       before the font transition finishes. */
    margin-block: calc(var(--active-font-size) * 0.4);
    line-height: calc(var(--active-font-size) * 1.15);
    transition:
      color 320ms ease,
      opacity 320ms ease,
      font-size 300ms ease;
  }

  .lyric-block.gone {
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

  .lyric-block.active .word {
    color: var(--text);
    transition: color 900ms ease;
  }

  .lyric-block.active .word.sung {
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

  .ring-slot[hidden] {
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

  .ring.held {
    opacity: 0.6;
  }

  @media (prefers-reduced-motion: reduce) {
    .lyric-track,
    .lyric-block,
    .lyric-block.active,
    .word,
    .ring-slot,
    .ring {
      transition: none;
    }
  }
</style>

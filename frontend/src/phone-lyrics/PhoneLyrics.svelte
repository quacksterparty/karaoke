<!--
  The shared phone lyric surface: the Now Playing card plus the one paste
  dialog. The page keeps the dialog target so a queue row and the card open the
  same form, and the dialog stays mounted while the song changes.
-->
<script lang="ts">
  import type { NowPlaying } from "../lib/api-types";
  import NowPlayingCard from "./NowPlayingCard.svelte";
  import PasteLyricsDialog from "./PasteLyricsDialog.svelte";
  import type { PasteTarget, WriteResult } from "./lyrics";

  let {
    now,
    target,
    savePaste,
    stepLine,
    openPaste,
    closePaste,
  }: {
    now: NowPlaying | null;
    target: PasteTarget | null;
    savePaste: (target: PasteTarget, text: string) => Promise<WriteResult>;
    stepLine: (playID: string, direction: 1 | -1) => Promise<WriteResult>;
    openPaste: (target: PasteTarget) => void;
    closePaste: () => void;
  } = $props();
</script>

{#if now}
  <NowPlayingCard {now} {openPaste} {stepLine} />
{:else}
  <section class="card">
    <p class="eyebrow">Now playing</p>
    <span class="muted">Nothing on the output yet.</span>
  </section>
{/if}
<PasteLyricsDialog {target} submit={savePaste} close={closePaste} />

<style>
  .card {
    background: var(--surface-2);
    border-radius: var(--radius);
    padding: 1rem;
  }
  .eyebrow {
    font-size: 0.75rem;
    letter-spacing: 0.06em;
    text-transform: uppercase;
    color: var(--muted);
    margin: 0 0 0.25rem;
  }
  .muted {
    color: var(--muted);
  }
</style>

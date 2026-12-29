<script lang="ts">
  import { describeApiError, pasteLyrics, stepLyricLine } from "../lib/api";
  import type { NowPlaying } from "../lib/api-types";
  import NowPlayingCard from "./NowPlayingCard.svelte";
  import PasteLyricsDialog from "./PasteLyricsDialog.svelte";
  import type { PasteTarget, WriteResult } from "./lyrics";

  let {
    now,
    target,
    openPaste,
    closePaste,
    refresh,
    handleSessionLoss,
    notify,
  }: {
    now: NowPlaying | null;
    target: PasteTarget | null;
    openPaste: (target: PasteTarget) => void;
    closePaste: () => void;
    refresh: () => void;
    handleSessionLoss: (err: unknown) => boolean;
    notify: (message: string) => void;
  } = $props();

  async function savePaste(
    song: PasteTarget,
    text: string,
  ): Promise<WriteResult> {
    try {
      await pasteLyrics(song.entryID, text);
    } catch (err) {
      handleSessionLoss(err);
      return { ok: false, message: describeApiError(err) };
    }
    const message = `Lyrics saved for ${song.title}.`;
    notify(message);
    refresh();
    return { ok: true, message };
  }

  async function stepLine(
    playID: string,
    direction: 1 | -1,
  ): Promise<WriteResult> {
    try {
      await stepLyricLine(playID, direction);
    } catch (err) {
      // A stale attempt needs a fresh snapshot, not another write.
      if (!handleSessionLoss(err)) refresh();
      return { ok: false, message: describeApiError(err) };
    }
    refresh();
    return {
      ok: true,
      message: direction === 1 ? "Next line." : "Previous line.",
    };
  }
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

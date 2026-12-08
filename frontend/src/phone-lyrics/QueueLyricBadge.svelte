<!--
  One queue row's lyric state, shared by the room and the console. The badge is
  public; the paste button appears only where Go said this caller may paste.
-->
<script lang="ts">
  import type { QueueEntry } from "../lib/api-types";
  import type { PasteTarget } from "./lyrics";

  let { row, openPaste }: { row: QueueEntry; openPaste: (target: PasteTarget) => void } = $props();
</script>

{#if row.lyrics === "synced"}
  <span class="badge synced" title="Synced lyrics">synced</span>
{:else if row.lyrics === "plain"}
  <span class="badge plain" title="Plain lyrics, one line at a time">plain</span>
{:else if row.lyrics === "missing"}
  {#if row.can_paste}
    <button
      class="paste"
      onclick={() => openPaste({ entryID: row.entry_id, title: row.title, artist: row.artist })}
      aria-label="Paste lyrics for {row.title}"
    >
      Paste lyrics
    </button>
  {:else}
    <span class="badge missing" title="No lyrics yet">no lyrics</span>
  {/if}
{/if}

<style>
  .badge, .paste {
    flex: none;
    font: inherit;
    font-size: 0.75rem;
    border-radius: 999px;
    padding: 0.2rem 0.5rem;
    white-space: nowrap;
    background: rgb(255 255 255 / 0.06);
  }
  .synced { color: var(--synced); }
  .plain { color: var(--plain); }
  .missing, .paste { color: var(--danger); }
  .paste {
    border: 1px dashed currentColor;
    background: transparent;
    cursor: pointer;
  }
  .paste:hover { background: color-mix(in srgb, var(--danger) 18%, transparent); }
  .paste:focus-visible { outline: 2px solid var(--danger); outline-offset: 2px; }
</style>

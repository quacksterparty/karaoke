<script lang="ts">
  import type { Snippet } from "svelte";
  import type { QueueEntry } from "../lib/api-types";
  import QueueLyricBadge from "../phone-lyrics/QueueLyricBadge.svelte";
  import type { PasteTarget } from "../phone-lyrics/lyrics";

  let { row, openPaste, spotlight = false, children }: {
    row: QueueEntry;
    openPaste: (target: PasteTarget) => void;
    spotlight?: boolean;
    children?: Snippet;
  } = $props();
</script>

<li class={["entry", row.state === "current" && "current", spotlight && "spotlight"]} data-entry-id={row.entry_id}>
  <span class="who">{row.guest}</span>
  {#if row.cover_url}
    <img src={row.cover_url} alt="" width="40" height="40" loading="lazy" />
  {/if}
  <div class="song">
    <strong>{row.title}</strong>
    <span>{row.artist}</span>
  </div>
  <QueueLyricBadge {row} {openPaste} />
  {#if row.boosted}<span class="boost">boosted</span>{/if}
  {@render children?.()}
</li>

<style>
  .entry {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    padding: 0.55rem 0.6rem;
    border-radius: 12px;
    background: var(--surface-2);
  }
  .current {
    outline: 1px solid var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }
  .spotlight {
    outline: 2px solid var(--danger);
    animation: pulse 1.2s ease-in-out 2;
  }
  @keyframes pulse {
    50% { outline-color: transparent; }
  }
  .who {
    max-width: 6rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--muted);
    font-size: 0.8rem;
  }
  img {
    flex: none;
    border-radius: 8px;
    object-fit: cover;
  }
  .song {
    flex: 1;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .song span {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--muted);
    font-size: 0.85rem;
  }
  .boost {
    border-radius: 999px;
    padding: 0.2rem 0.55rem;
    background: color-mix(in srgb, var(--accent) 26%, transparent);
    color: var(--accent);
    font-size: 0.75rem;
  }
  @media (prefers-reduced-motion: reduce) {
    .spotlight { animation: none; }
  }
</style>

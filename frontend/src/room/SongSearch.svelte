<!--
  The guest search panel: the one input, its 350 ms debounce, one cancellable
  read at a time, cumulative More, the results popover and the focus return.
  The room keeps the queue write and the snapshot, so Add goes through onAdd.
-->
<script lang="ts">
  import { onDestroy } from "svelte";
  import { SvelteSet } from "svelte/reactivity";
  import { isAbortError, searchSongs } from "../lib/api";
  import type { SearchResponse, SearchResult } from "../lib/api-types";
  import Button from "../ui/Button.svelte";

  let {
    onAdd,
    onFailure,
  }: {
    /** Queue the track; true means the room took it and the old search can go. */
    onAdd: (track: SearchResult) => Promise<boolean>;
    /** A search read failed; the room decides between a toast and an ended party. */
    onFailure: (err: unknown) => void;
  } = $props();

  // Search debounce preserved from the legacy room.
  const searchDelay = 350;

  let query = $state("");
  let results = $state.raw<SearchResponse | null>(null);
  let searching = $state(false);
  let adding = new SvelteSet<string>();
  let input = $state<HTMLInputElement | null>(null);

  // Handles and counters stay plain: only what renders is reactive.
  let debounce: ReturnType<typeof setTimeout> | undefined;
  let searchAbort: AbortController | null = null;
  let searchTick = 0;
  let queryRev = 0;

  function cancelSearch(): void {
    searchAbort?.abort();
    searchAbort = null;
    searchTick++;
    searching = false;
  }

  // cancelScheduled owns the debounce handle for its whole life, so a pending
  // search is visible to dismissal instead of firing after the panel closed.
  function cancelScheduled(): void {
    clearTimeout(debounce);
    debounce = undefined;
  }

  // dismissSearch drops stale results, a scheduled read and any read in flight,
  // but keeps what the guest typed.
  function dismissSearch(): void {
    cancelScheduled();
    cancelSearch();
    results = null;
  }

  async function runSearch(wanted: string, show: number): Promise<void> {
    cancelScheduled();
    cancelSearch();
    const tick = searchTick;
    const controller = new AbortController();
    searchAbort = controller;
    searching = true;
    try {
      const page = await searchSongs(wanted, show, controller.signal);
      if (tick !== searchTick) {
        return; // overtaken by a newer search, More or dismissal
      }
      results = page;
    } catch (err) {
      if (tick !== searchTick || isAbortError(err)) {
        return;
      }
      results = null;
      onFailure(err);
    } finally {
      if (tick === searchTick) {
        searching = false;
      }
    }
  }

  // onQuery is the input's setter, so the debounce sees the value just typed
  // instead of relying on a listener's order against bind:value.
  function onQuery(value: string): void {
    query = value;
    queryRev++;
    cancelScheduled();
    // The read for the old text must not answer during this debounce.
    cancelSearch();
    const wanted = query.trim();
    if (wanted.length < 2) {
      results = null;
      return;
    }
    debounce = setTimeout(() => void runSearch(wanted, 0), searchDelay);
  }

  function more(): void {
    if (results === null || results.next_show === 0 || searching) {
      return;
    }
    void runSearch(results.query, results.next_show);
  }

  async function add(track: SearchResult): Promise<void> {
    if (adding.has(track.track_id)) {
      return; // a double click must not queue twice
    }
    const typedAtAdd = queryRev;
    adding.add(track.track_id);
    try {
      if (!(await onAdd(track))) {
        return;
      }
      // A newer query typed while this Add ran stays on screen.
      if (queryRev === typedAtAdd) {
        dismissSearch();
        query = "";
        input?.focus();
      }
    } finally {
      adding.delete(track.track_id);
    }
  }

  onDestroy(() => {
    cancelScheduled();
    searchAbort?.abort();
  });
</script>

<svelte:document
  onclick={(event) => {
    const target = event.target;
    if (
      (debounce !== undefined || searching || results !== null) &&
      target instanceof Element &&
      !target.closest(".search-box")
    ) {
      dismissSearch(); // abort a held read too, or its answer reopens the panel
    }
  }}
/>

<section class="card">
  <label class="eyebrow" for="q">Find a song</label>
  <div class="search-box">
    <form
      onsubmit={(event) => {
        event.preventDefault();
        const wanted = query.trim();
        if (wanted.length >= 2) {
          void runSearch(wanted, 0);
        }
      }}
    >
      <input
        id="q"
        type="search"
        bind:value={() => query, (value: string) => onQuery(value)}
        bind:this={input}
        onkeydown={(event) => {
          if (event.key === "Escape") {
            dismissSearch();
          }
        }}
        placeholder="Title or artist"
        autocomplete="off"
        minlength="2"
      />
    </form>
    {#if searching || results !== null}
      <div class="search-panel">
        {#if searching}
          <p class="hint" aria-live="polite">Searching…</p>
        {/if}
        {#if results !== null && results.results.length > 0}
          <ul class="results">
            {#each results.results as track (track.track_id)}
              <li>
                {#if track.cover_url !== ""}
                  <img class="thumb" src={track.cover_url} alt="" width="48" height="48" loading="lazy" />
                {/if}
                <div class="grow">
                  <strong>{track.title}</strong>
                  <span class="muted">{track.artist} · {track.album}</span>
                </div>
                <Button
                  small
                  onclick={() => void add(track)}
                  disabled={adding.has(track.track_id)}
                  aria-label="Add {track.title} to the queue"
                >
                  {adding.has(track.track_id) ? "Adding…" : "Add"}
                </Button>
              </li>
            {/each}
          </ul>
          {#if results.next_show > 0}
            <Button small tone="ghost" onclick={more} disabled={searching}>More</Button>
          {/if}
        {:else if results !== null && results.query.length >= 2}
          <p class="hint">No songs match “{results.query}”.</p>
        {/if}
      </div>
    {/if}
  </div>
</section>

<style>
  .card {
    min-width: 0;
    background: var(--surface);
    border-radius: var(--radius);
    padding: 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .eyebrow {
    margin: 0;
    font-size: 0.72rem;
    letter-spacing: 0.12em;
    text-transform: uppercase;
    color: var(--muted);
  }
  .muted, .hint { color: var(--muted); }
  .hint { margin: 0; }
  .search-box { position: relative; }
  .search-panel {
    box-sizing: border-box;
    position: absolute;
    inset: calc(100% + 0.35rem) 0 auto;
    z-index: 20;
    display: grid;
    gap: 0.4rem;
    padding: 0.4rem;
    max-height: 60vh;
    overflow-y: auto;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    box-shadow: 0 16px 40px rgb(0 0 0 / 0.5);
  }
  ul {
    list-style: none;
    padding: 0;
    margin: 0;
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .results li {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    padding: 0.55rem 0.6rem;
    background: var(--surface-2);
    border-radius: 12px;
  }
  .thumb { flex: none; object-fit: cover; border-radius: 8px; }
  .grow { flex: 1; min-width: 0; overflow-wrap: anywhere; }
  .grow .muted { display: block; font-size: 0.85rem; }
  input {
    box-sizing: border-box;
    width: 100%;
    padding: 0.8rem 0.9rem;
    font: inherit;
    color: var(--text);
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: 12px;
  }
  input:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
</style>

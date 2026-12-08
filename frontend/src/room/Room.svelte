<!--
  The guest room at /room: one revision-guarded snapshot, the typed room
  client and the /api/v1/events stream. Phone lyrics render from the same
  snapshot.
-->
<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError, addRequest, boostRequest, getRoomState, isAbortError, pasteLyrics, searchSongs, stepLyricLine } from "../lib/api";
  import type { QueueEntry, RoomState, SearchResponse, SearchResult } from "../lib/api-types";
  import { createFeed, type SnapshotFeed } from "../lib/feed";
  import { subscribe } from "../lib/live";
  import PhoneLyrics from "../phone-lyrics/PhoneLyrics.svelte";
  import Brand from "../ui/Brand.svelte";
  import Button from "../ui/Button.svelte";
  import Page from "../ui/Page.svelte";
  import QueueRow from "../ui/QueueRow.svelte";
  import ToastStack from "../ui/ToastStack.svelte";
  import { nagKey, nagVisible, type PasteTarget, type WriteResult } from "../phone-lyrics/lyrics";

  // Search debounce preserved from the legacy room.
  const searchDelay = 350;
  // The push fallback, so a blocked stream still converges.
  const fallbackMs = 12_000;
  // Spotlit queue rows settle back after this long.
  const spotMs = 2400;
  // The missing-lyrics nag is remembered against the exact songs it named.
  const nagDismissed = "qk-lyrics-nag-dismissed";

  let snapshot = $state.raw<RoomState | null>(null);
  let loading = $state(true);
  let ended = $state(false);
  let failure = $state("");
  let toasts = $state<ToastStack>();

  let query = $state("");
  let results = $state.raw<SearchResponse | null>(null);
  let searching = $state(false);
  let pending = $state<string[]>([]);
  let boosting = $state<string[]>([]);
  let input = $state<HTMLInputElement | null>(null);

  let pasteTarget = $state<PasteTarget | null>(null);
  let dismissedNag = $state(storedNag());
  let spotlight = $state<string[]>([]);
  let queueBox = $state<HTMLOListElement | null>(null);

  let rows = $derived(snapshot?.queue ?? []);
  let now = $derived(snapshot?.now ?? null);
  let missing = $derived(snapshot?.missing_lyrics ?? []);
  let showNag = $derived(nagVisible(missing, dismissedNag));

  // Handles and counters stay plain: only what renders is reactive.
  let feed: SnapshotFeed<RoomState> | null = null;
  let stopLive: (() => void) | null = null;
  let debounce: ReturnType<typeof setTimeout> | undefined;
  let spotTimer: ReturnType<typeof setTimeout> | undefined;
  let searchAbort: AbortController | null = null;
  let searchTick = 0;
  let queryRev = 0;

  function storedNag(): string {
    try {
      return localStorage.getItem(nagDismissed) ?? "";
    } catch {
      return "";
    }
  }

  function describe(err: unknown): string {
    // Server refusals already carry the sentence to show.
    return err instanceof ApiError ? err.message : "Something went wrong. Try again.";
  }

  function isEnded(err: unknown): boolean {
    return err instanceof ApiError && err.status === 401;
  }

  function endRoom(err: unknown): void {
    cancelSearch();
    stopLive?.();
    stopLive = null;
    feed?.stop();
    snapshot = null;
    results = null;
    pending = [];
    boosting = [];
    pasteTarget = null;
    spotlight = [];
    clearTimeout(spotTimer);
    ended = true;
    loading = false;
    failure = describe(err);
  }

  // savePaste writes for exactly the named entry. Go decides who may; a
  // refusal keeps the dialog and its draft, and nothing is retried.
  async function savePaste(target: PasteTarget, text: string): Promise<WriteResult> {
    try {
      await pasteLyrics(target.entryID, text);
      const message = `Lyrics saved for ${target.title}.`;
      toasts?.show(message);
      // The acting page refreshes now, with or without a push.
      void feed?.refresh();
      return { ok: true, message };
    } catch (err) {
      if (isEnded(err)) {
        endRoom(err);
      }
      return { ok: false, message: describe(err) };
    }
  }

  // stepLine moves the line of the attempt on screen. A conflict means this
  // view is behind, so it resyncs instead of retrying the write.
  async function stepLine(playID: string, direction: 1 | -1): Promise<WriteResult> {
    try {
      await stepLyricLine(playID, direction);
      void feed?.refresh();
      return { ok: true, message: direction === 1 ? "Next line." : "Previous line." };
    } catch (err) {
      if (isEnded(err)) {
        endRoom(err);
        return { ok: false, message: describe(err) };
      }
      void feed?.refresh();
      return { ok: false, message: describe(err) };
    }
  }

  function dismissNag(): void {
    const key = nagKey(missing);
    dismissedNag = key;
    try {
      localStorage.setItem(nagDismissed, key);
    } catch {
      // Storage blocked: the nag returns with the next load.
    }
  }

  // spotMissing points the queue at the songs the nag named.
  function spotMissing(): void {
    spotlight = [...missing];
    for (const id of missing) {
      const row = queueBox?.querySelector(`[data-entry-id="${CSS.escape(id)}"]`);
      if (row instanceof HTMLElement) {
        row.scrollIntoView({ block: "center", behavior: "smooth" });
      }
    }
    clearTimeout(spotTimer);
    spotTimer = setTimeout(() => {
      spotlight = [];
    }, spotMs);
  }

  // ensureLive subscribes once, from the first accepted revision. Later pushes
  // only wake a coalesced refetch; the stream never edits the queue itself.
  function ensureLive(revision: string): void {
    if (stopLive !== null || ended) {
      return;
    }
    stopLive = subscribe("room", revision, () => void feed?.refresh());
  }

  function accept(value: RoomState): void {
    snapshot = value;
    ended = false;
    loading = false;
    failure = "";
    ensureLive(value.revision);
  }

  function fail(err: unknown): void {
    if (isEnded(err)) {
      endRoom(err);
      return;
    }
    failure = describe(err);
    loading = false;
  }

  function cancelSearch(): void {
    searchAbort?.abort();
    searchAbort = null;
    searchTick++;
    searching = false;
  }

  // dismissSearch drops stale results but keeps what the guest typed.
  function dismissSearch(): void {
    clearTimeout(debounce);
    cancelSearch();
    results = null;
  }

  async function runSearch(wanted: string, show: number): Promise<void> {
    clearTimeout(debounce);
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
      failure = "";
    } catch (err) {
      if (tick !== searchTick || isAbortError(err)) {
        return;
      }
      if (isEnded(err)) {
        endRoom(err);
        return;
      }
      results = null;
      toasts?.show(describe(err), true);
    } finally {
      if (tick === searchTick) {
        searching = false;
      }
    }
  }

  // input handler: the 350 ms debounce, and clearing results for a short query.
  function onInput(): void {
    queryRev++;
    clearTimeout(debounce);
    const wanted = query.trim();
    if (wanted.length < 2) {
      dismissSearch();
      failure = "";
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
    if (pending.includes(track.track_id)) {
      return; // a double click must not queue twice
    }
    const typedAtAdd = queryRev;
    pending = [...pending, track.track_id];
    failure = "";
    try {
      const added = await addRequest(track.track_id);
      toasts?.show(`Added ${added.title} to the queue.`);
      // A newer query typed while this Add ran stays on screen.
      if (queryRev === typedAtAdd) {
        dismissSearch();
        query = "";
        input?.focus();
      }
      // The acting page refreshes now, with or without a push.
      await feed?.refresh();
    } catch (err) {
      if (isEnded(err)) {
        endRoom(err);
        return;
      }
      failure = describe(err);
    } finally {
      pending = pending.filter((id) => id !== track.track_id);
    }
  }

  async function boost(row: QueueEntry): Promise<void> {
    if (!row.can_boost || boosting.includes(row.entry_id)) {
      return;
    }
    boosting = [...boosting, row.entry_id];
    failure = "";
    try {
      // Go returns the refreshed snapshot: no optimistic reorder, no waiting.
      feed?.accept(await boostRequest(row.entry_id));
      toasts?.show("Your song moved to the front of the queue.");
    } catch (err) {
      if (isEnded(err)) {
        endRoom(err);
        return;
      }
      toasts?.show(describe(err), true);
      await feed?.refresh(); // the refusal may mean this guest spent the boost
    } finally {
      boosting = boosting.filter((id) => id !== row.entry_id);
    }
  }

  onMount(() => {
    feed = createFeed<RoomState>({
      load: (signal) => getRoomState(signal),
      revision: (state) => BigInt(state.revision),
      accept,
      fail,
      intervalMs: fallbackMs,
    });
    void feed.refresh();
    return () => {
      clearTimeout(debounce);
      clearTimeout(spotTimer);
      cancelSearch();
      stopLive?.();
      stopLive = null;
      feed?.stop();
    };
  });
</script>

<svelte:document
  onclick={(event) => {
    const target = event.target;
    if (results !== null && target instanceof Element && !target.closest(".search-box")) {
      results = null;
    }
  }}
/>

<svelte:head>
  <title>Your queue · Quackster Karaoke</title>
</svelte:head>

<Page>
  <header class="bar">
    <Brand />
    {#if snapshot !== null}
      <span class="pill">{snapshot.name}</span>
      {#if snapshot.boost_spent}
        <span class="pill muted">boost used</span>
      {/if}
    {/if}
  </header>

  {#if loading}
    <p class="hint" aria-live="polite">Joining the room…</p>
  {:else if ended}
    <section class="card">
      <h2>This party has ended</h2>
      <p class="hint">{failure || "Your place is gone. Scan a fresh invite to join a new queue."}</p>
    </section>
  {:else if snapshot === null}
    <section class="card">
      <h2>Cannot reach the room</h2>
      <p class="alert" role="alert">{failure || "The room did not answer."}</p>
      <Button
        onclick={() => {
          loading = true;
          void feed?.refresh();
        }}>Try again</Button>
    </section>
  {:else}
    {#if failure}
      <p class="alert" role="alert">{failure}</p>
    {/if}

    <PhoneLyrics
      {now}
      target={pasteTarget}
      savePaste={savePaste}
      stepLine={stepLine}
      openPaste={(target) => (pasteTarget = target)}
      closePaste={() => (pasteTarget = null)}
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
            bind:value={query}
            bind:this={input}
            oninput={onInput}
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
                  disabled={pending.includes(track.track_id)}
                  aria-label="Add {track.title} to the queue"
                >
                  {pending.includes(track.track_id) ? "Adding…" : "Add"}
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

    <section class="card">
      <p class="eyebrow">Queue</p>
      {#if rows.length === 0}
        <p class="hint">Queue is empty. Search above to add the first song.</p>
      {:else}
        <ol class="queue" bind:this={queueBox}>
          {#each rows as row (row.entry_id)}
            <QueueRow {row} spotlight={spotlight.includes(row.entry_id)} openPaste={(target) => (pasteTarget = target)}>
              {#if row.can_boost}
                <Button
                  small tone="ghost"
                  onclick={() => void boost(row)}
                  disabled={boosting.includes(row.entry_id)}
                  aria-label="Boost {row.title} to the front of the queue"
                >
                  {boosting.includes(row.entry_id) ? "Boosting…" : "Boost"}
                </Button>
              {/if}
            </QueueRow>
          {/each}
        </ol>
      {/if}
    </section>
  {/if}
  <ToastStack bind:this={toasts}>
    {#if showNag}
      <div class="nag">
        <button type="button" class="nag-go" onclick={spotMissing}>
          No lyrics yet for {missing.length} of your songs. Tap Paste lyrics in the queue to add them.
        </button>
        <Button small tone="ghost" onclick={dismissNag}>Dismiss</Button>
      </div>
    {/if}
  </ToastStack>
</Page>

<style>
  .bar { display: flex; align-items: center; gap: 0.6rem; flex-wrap: wrap; }
  h2 { margin: 0; font-size: 1.25rem; }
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
  .hint, .alert { margin: 0; }
  .alert { color: var(--danger); }
  .pill {
    padding: 0.2rem 0.6rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--accent);
    font-size: 0.75rem;
  }
  .queue, ul {
    list-style: none;
    padding: 0;
    margin: 0;
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .pill.muted { color: var(--muted); background: rgb(255 255 255 / 0.06); }
  .nag {
    pointer-events: auto;
    max-width: min(22rem, calc(100vw - 2rem));
    display: flex;
    align-items: center;
    gap: 0.75rem;
    padding: 0.6rem 0.85rem;
    border-left: 3px solid var(--plain);
    border-radius: 12px;
    background: var(--surface-2);
    box-shadow: 0 10px 30px rgb(0 0 0 / 0.5);
  }
  .nag-go {
    font: inherit;
    font-size: 0.85rem;
    text-align: left;
    background: transparent;
    border: 0;
    padding: 0;
    color: inherit;
    cursor: pointer;
  }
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
  input:focus-visible, .nag-go:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
</style>

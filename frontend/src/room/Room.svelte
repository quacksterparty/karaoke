<script lang="ts">
  import { onMount } from "svelte";
  import { SvelteSet } from "svelte/reactivity";
  import { ApiError, addRequest, boostRequest, describeApiError, getRoomState } from "../lib/api";
  import type { QueueEntry, RoomState, SearchResult } from "../lib/api-types";
  import { createFeed, type SnapshotFeed } from "../lib/feed";
  import PhoneLyrics from "../phone-lyrics/PhoneLyrics.svelte";
  import Brand from "../ui/Brand.svelte";
  import Button from "../ui/Button.svelte";
  import Page from "../ui/Page.svelte";
  import QueueRow from "../ui/QueueRow.svelte";
  import ToastStack from "../ui/ToastStack.svelte";
  import { nagKey, nagVisible, type PasteTarget } from "../phone-lyrics/lyrics";
  import SongSearch from "./SongSearch.svelte";

  // Spotlit queue rows settle back after this long.
  const spotMs = 2400;
  // The missing-lyrics nag is remembered against the exact songs it named.
  const nagDismissed = "qk-lyrics-nag-dismissed";

  let snapshot = $state.raw<RoomState | null>(null);
  let loading = $state(true);
  let ended = $state(false);
  let failure = $state("");
  let toasts = $state<ToastStack>();

  let pasteTarget = $state<PasteTarget | null>(null);
  let dismissedNag = $state(storedNag());
  let queueBox = $state<HTMLOListElement | null>(null);

  // Membership, not order: a boost in flight and the spotlit rows.
  let boosting = new SvelteSet<string>();
  let spotlight = new SvelteSet<string>();

  let rows = $derived(snapshot?.queue ?? []);
  let now = $derived(snapshot?.now ?? null);
  let missing = $derived(snapshot?.missing_lyrics ?? []);
  let showNag = $derived(nagVisible(missing, dismissedNag));

  // Handles and counters stay plain: only what renders is reactive.
  let feed: SnapshotFeed<RoomState> | null = null;
  let spotTimer: ReturnType<typeof setTimeout> | undefined;

  function storedNag(): string {
    try {
      return localStorage.getItem(nagDismissed) ?? "";
    } catch {
      return "";
    }
  }

  function handleSessionLoss(err: unknown): boolean {
    if (!(err instanceof ApiError) || err.status !== 401) return false;

    feed?.stop();
    snapshot = null;
    boosting.clear();
    pasteTarget = null;
    spotlight.clear();
    clearTimeout(spotTimer);
    ended = true;
    loading = false;
    failure = describeApiError(err);
    return true;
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
    spotlight.clear();
    for (const id of missing) {
      spotlight.add(id);
      const row = queueBox?.querySelector(`[data-entry-id="${CSS.escape(id)}"]`);
      if (row instanceof HTMLElement) {
        row.scrollIntoView({ block: "center", behavior: "smooth" });
      }
    }
    clearTimeout(spotTimer);
    spotTimer = setTimeout(() => {
      spotlight.clear();
    }, spotMs);
  }

  function accept(value: RoomState): void {
    snapshot = value;
    loading = false;
    failure = "";
  }

  function fail(err: unknown): void {
    if (handleSessionLoss(err)) return;
    failure = describeApiError(err);
    loading = false;
  }

  // add queues one track and returns whether the room took it; the search
  // panel owns the query it came from.
  async function add(track: SearchResult): Promise<boolean> {
    failure = "";
    try {
      const added = await addRequest(track.track_id);
      toasts?.show(`Added ${added.title} to the queue.`);
      // The acting page refreshes now, with or without a push.
      await feed?.refresh();
      return true;
    } catch (err) {
      if (!handleSessionLoss(err)) failure = describeApiError(err);
      return false;
    }
  }

  // A transient search failure is a toast; an ended session still ends the page.
  function searchFailure(err: unknown): void {
    if (!handleSessionLoss(err)) toasts?.show(describeApiError(err), true);
  }

  async function boost(row: QueueEntry): Promise<void> {
    if (!row.can_boost || boosting.has(row.entry_id)) {
      return;
    }
    boosting.add(row.entry_id);
    failure = "";
    try {
      // Go returns the refreshed snapshot: no optimistic reorder, no waiting.
      feed?.accept(await boostRequest(row.entry_id));
      toasts?.show("Your song moved to the front of the queue.");
    } catch (err) {
      if (handleSessionLoss(err)) return;
      toasts?.show(describeApiError(err), true);
      await feed?.refresh(); // the refusal may mean this guest spent the boost
    } finally {
      boosting.delete(row.entry_id);
    }
  }

  onMount(() => {
    feed = createFeed({
      kind: "room",
      load: getRoomState,
      accept,
      fail,
    });
    void feed.refresh();
    return () => {
      clearTimeout(spotTimer);
      feed?.stop();
    };
  });
</script>

<svelte:document
  onvisibilitychange={() => {
    // Back on screen: a phone that slept may have missed the push.
    if (document.visibilityState === "visible") void feed?.refresh();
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
      openPaste={(target) => (pasteTarget = target)}
      closePaste={() => (pasteTarget = null)}
      refresh={() => feed?.refresh()}
      {handleSessionLoss}
      notify={(message) => toasts?.show(message)}
    />

    <SongSearch onAdd={add} onFailure={searchFailure} />

    <section class="card">
      <p class="eyebrow">Queue</p>
      {#if rows.length === 0}
        <p class="hint">Queue is empty. Search above to add the first song.</p>
      {:else}
        <ol class="queue" bind:this={queueBox}>
          {#each rows as row (row.entry_id)}
            <QueueRow {row} spotlight={spotlight.has(row.entry_id)} openPaste={(target) => (pasteTarget = target)}>
              {#if row.can_boost}
                <Button
                  small tone="ghost"
                  onclick={() => void boost(row)}
                  disabled={boosting.has(row.entry_id)}
                  aria-label="Boost {row.title} to the front of the queue"
                >
                  {boosting.has(row.entry_id) ? "Boosting…" : "Boost"}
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
  .queue {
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
  .nag-go:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
</style>

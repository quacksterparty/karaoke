<!--
  The host console at /host: one revision-guarded snapshot, the typed host
  client and the host /api/v1/events stream. Sign-in belongs to the entry
  screen.
-->
<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError, endHostParty, getHostOutputs, getHostState, isAbortError, pasteLyrics, pauseHost, playHost, removeHostEntry, selectHostOutput, skipHost, startHostParty, stepLyricLine } from "../lib/api";
  import type { HostState, OutputsResponse } from "../lib/api-types";
  import { createFeed, type SnapshotFeed } from "../lib/feed";
  import { subscribe } from "../lib/live";
  import PhoneLyrics from "../phone-lyrics/PhoneLyrics.svelte";
  import Brand from "../ui/Brand.svelte";
  import Button from "../ui/Button.svelte";
  import Page from "../ui/Page.svelte";
  import QueueRow from "../ui/QueueRow.svelte";
  import ToastStack from "../ui/ToastStack.svelte";
  import type { PasteTarget, WriteResult } from "../phone-lyrics/lyrics";
  import { partyLabel, shownAttempt, startBlocked } from "./host";

  // The push fallback, so a blocked stream still converges.
  const fallbackMs = 12_000;

  let snapshot = $state.raw<HostState | null>(null);
  let choices = $state.raw<OutputsResponse | null>(null);
  let choicesFailure = $state("");
  let choicesBusy = $state(false);
  let loading = $state(true);
  let failure = $state("");
  let toasts = $state<ToastStack>();
  let busy = $state("");
  let signedOut = $state(false);
  let endDialog = $state<HTMLDialogElement | null>(null);
  let pasteTarget = $state<PasteTarget | null>(null);

  let active = $derived(snapshot?.active ?? false);
  let rows = $derived(snapshot?.queue ?? []);
  let now = $derived(snapshot?.now);
  let attempt = $derived(shownAttempt(now));
  let startHint = $derived(startBlocked(snapshot));

  // Handles stay plain: only what renders is reactive.
  let feed: SnapshotFeed<HostState> | null = null;
  let stopLive: (() => void) | null = null;
  let choicesAbort: AbortController | null = null;

  function describe(err: unknown): string {
    // Server refusals already carry the sentence to show.
    return err instanceof ApiError ? err.message : "Something went wrong. Try again.";
  }

  // An expired host session is a distinct state; a guest is not an outage.
  function sessionLost(err: unknown): boolean {
    return err instanceof ApiError && (err.status === 401 || err.status === 403);
  }

  // ensureLive subscribes once, from the first accepted revision. Later pushes
  // only wake a coalesced refetch; the stream never edits the console itself.
  function ensureLive(revision: string): void {
    if (stopLive !== null || signedOut) {
      return;
    }
    stopLive = subscribe("host", revision, () => void feed?.refresh());
  }

  function accept(value: HostState): void {
    snapshot = value;
    signedOut = false;
    loading = false;
    failure = "";
    ensureLive(value.revision);
  }

  function fail(err: unknown): void {
    if (sessionLost(err)) {
      signedOut = true;
      stopLive?.();
      stopLive = null;
      feed?.stop();
      snapshot = null;
      pasteTarget = null;
      loading = false;
      failure = describe(err);
      return;
    }
    failure = describe(err);
    loading = false;
  }

  // loadOutputs is the separate provider listing, never part of the live
  // snapshot. A failed listing is recoverable on its own.
  async function loadOutputs(): Promise<void> {
    choicesAbort?.abort();
    const controller = new AbortController();
    choicesAbort = controller;
    choicesBusy = true;
    choicesFailure = "";
    try {
      choices = await getHostOutputs(controller.signal);
    } catch (err) {
      if (isAbortError(err)) {
        return; // a newer listing or the route leaving owns the result
      }
      if (!sessionLost(err)) {
        choices = null;
        choicesFailure = describe(err);
      }
    } finally {
      if (choicesAbort === controller) {
        choicesBusy = false;
      }
    }
  }

  async function run(name: string, action: () => Promise<HostState>, done: string): Promise<void> {
    if (busy !== "") {
      return;
    }
    busy = name;
    failure = "";
    try {
      // Every host action answers with the fresh snapshot: no waiting for a push.
      feed?.accept(await action());
      toasts?.show(done);
    } catch (err) {
      if (sessionLost(err)) {
        fail(err);
        return;
      }
      toasts?.show(describe(err), true);
      // A conflict means this view is behind: resync before the next action.
      await feed?.refresh();
    } finally {
      busy = "";
    }
  }

  async function chooseOutput(outputID: string): Promise<void> {
    if (busy !== "") {
      return;
    }
    busy = "output";
    failure = "";
    try {
      feed?.accept(await selectHostOutput(outputID));
      toasts?.show("Room output changed.");
      await loadOutputs();
    } catch (err) {
      if (sessionLost(err)) {
        fail(err);
        return;
      }
      toasts?.show(describe(err), true);
      await feed?.refresh();
    } finally {
      busy = "";
    }
  }

  // savePaste writes for exactly the named entry; the host may paste for any
  // queued song. A refusal keeps the dialog and its draft, and is not retried.
  async function savePaste(target: PasteTarget, text: string): Promise<WriteResult> {
    try {
      await pasteLyrics(target.entryID, text);
      const message = `Lyrics saved for ${target.title}.`;
      toasts?.show(message);
      // The acting page refreshes now, with or without a push.
      void feed?.refresh();
      return { ok: true, message };
    } catch (err) {
      if (sessionLost(err)) {
        fail(err);
      }
      return { ok: false, message: describe(err) };
    }
  }

  // stepLine moves the line of the attempt on screen and resyncs on a conflict
  // instead of retrying the write.
  async function stepLine(playID: string, direction: 1 | -1): Promise<WriteResult> {
    try {
      await stepLyricLine(playID, direction);
      void feed?.refresh();
      return { ok: true, message: direction === 1 ? "Next line." : "Previous line." };
    } catch (err) {
      if (sessionLost(err)) {
        fail(err);
        return { ok: false, message: describe(err) };
      }
      void feed?.refresh();
      return { ok: false, message: describe(err) };
    }
  }

  // skip captures the attempt that is on screen now. Go refuses it if the song
  // changed meanwhile, instead of consuming the next one.
  function skip(): void {
    const shown = attempt;
    if (shown === null) {
      return;
    }
    void run("skip", () => skipHost(shown), "Skipped.");
  }

  function openEnd(): void {
    endDialog?.showModal();
  }

  async function confirmEnd(): Promise<void> {
    endDialog?.close();
    await run("end", endHostParty, "Party ended.");
  }

  onMount(() => {
    feed = createFeed<HostState>({
      load: (signal) => getHostState(signal),
      revision: (state) => BigInt(state.revision),
      accept,
      fail,
      intervalMs: fallbackMs,
    });
    void feed.refresh();
    void loadOutputs();
    return () => {
      choicesAbort?.abort();
      stopLive?.();
      stopLive = null;
      feed?.stop();
    };
  });
</script>

{#snippet outputSection()}
  <section class="card">
    <p class="eyebrow">Room output</p>
    <p class="muted small">Playing on: {snapshot?.output}</p>
    {#if choicesFailure}
      <p class="alert" role="alert">{choicesFailure}</p>
      <Button small tone="ghost" onclick={() => void loadOutputs()} disabled={choicesBusy}>Try again</Button>
    {:else if choicesBusy && choices === null}
      <p class="hint" aria-live="polite">Loading players…</p>
    {:else if choices !== null && choices.outputs.length > 0}
      <p class="muted small">Moving to another player restarts the current song there.</p>
      <ul class="outputs">
        {#each choices.outputs as choice (choice.id)}
          <li>
            <span class="grow">{choice.label}</span>
            {#if choice.selected}
              <span class="pill">selected</span>
            {:else}
              <Button small tone="ghost" onclick={() => void chooseOutput(choice.id)} disabled={busy !== ""}>
                Use
              </Button>
            {/if}
          </li>
        {/each}
      </ul>
      <Button small tone="ghost" onclick={() => void loadOutputs()} disabled={choicesBusy}>Refresh players</Button>
    {/if}
  </section>
{/snippet}

<svelte:head>
  <title>Host console · Quackster Karaoke</title>
</svelte:head>

<Page narrow={snapshot !== null && !active}>
  <header class="bar">
    <Brand />
    <span class="pill">Host</span>
    {#if snapshot?.active}
      <span class="pill">{partyLabel(snapshot)}</span>
    {/if}
  </header>

  {#if loading}
    <p class="hint" aria-live="polite">Connecting to the console…</p>
  {:else if signedOut}
    <section class="card">
      <h2>Host sign-in needed</h2>
      <p class="alert" role="alert">{failure || "Your host session ended."}</p>
      <a class="button" href="/host">Sign in again</a>
    </section>
  {:else if snapshot === null}
    <section class="card">
      <h2>Cannot reach the console</h2>
      <p class="alert" role="alert">{failure || "The party server did not answer."}</p>
      <Button
        onclick={() => {
          loading = true;
          void feed?.refresh();
        }}>Try again</Button>
    </section>
  {:else if !active}
    <section class="card">
      <h2>No party yet</h2>
      {#if failure}
        <p class="alert" role="alert">{failure}</p>
      {/if}
      {@render outputSection()}
      <p class="hint">{startHint || "Starting a party creates a fresh invite and an empty queue."}</p>
      <Button
        onclick={() => void run("party", startHostParty, "Party started.")}
        disabled={busy !== "" || startHint !== ""}
      >
        {busy === "party" ? "Starting…" : "Start a party"}
      </Button>
    </section>
  {:else}
    {#if failure}
      <p class="alert" role="alert">{failure}</p>
    {/if}

    <PhoneLyrics
      now={now ?? null}
      target={pasteTarget}
      savePaste={savePaste}
      stepLine={stepLine}
      openPaste={(target) => (pasteTarget = target)}
      closePaste={() => (pasteTarget = null)}
    />

    <section class="card controls">
      <Button onclick={() => void run("play", playHost, "Playing.")} disabled={busy !== ""}>
        {busy === "play" ? "Starting…" : "Play / Resume"}
      </Button>
      <Button tone="ghost" onclick={() => void run("pause", pauseHost, "Paused.")} disabled={busy !== ""}>
        Pause
      </Button>
      <Button tone="ghost" onclick={skip} disabled={busy !== "" || attempt === null}>
        Skip
      </Button>
      <Button tone="danger" onclick={openEnd} disabled={busy !== ""}>End party</Button>
    </section>

    <section class="card">
      <p class="eyebrow">Invite</p>
      <p><a href={snapshot.invite_url}>{snapshot.invite_url}</a></p>
      {#if snapshot.invite_qr !== ""}
        <img class="qr" src={snapshot.invite_qr} alt="Invite QR code" width="220" height="220" />
      {/if}
      <p class="muted small">Open <a href="/stage">the stage</a> on the room display.</p>
    </section>

    {@render outputSection()}

    <section class="card">
      <p class="eyebrow">Queue</p>
      {#if rows.length === 0}
        <p class="hint">Queue is empty.</p>
      {:else}
        <ol class="queue">
          {#each rows as row (row.entry_id)}
            <QueueRow {row} openPaste={(target) => (pasteTarget = target)}>
              {#if row.can_remove}
                <Button
                  small tone="ghost"
                  onclick={() =>
                    void run(`remove:${row.entry_id}`, () => removeHostEntry(row.entry_id), `Removed ${row.title}.`)}
                  disabled={busy !== ""}
                  aria-label="Remove {row.title} from the queue"
                >
                  Remove
                </Button>
              {/if}
            </QueueRow>
          {/each}
        </ol>
      {/if}
    </section>
  {/if}
  <ToastStack bind:this={toasts} />

<dialog bind:this={endDialog} aria-labelledby="end-title">
  <h2 id="end-title">End the party?</h2>
  <p>The queue and every guest place are cleared. This cannot be undone.</p>
  <div class="row-actions">
    <Button tone="ghost" onclick={() => endDialog?.close()}>Keep the party</Button>
    <Button tone="danger" onclick={() => void confirmEnd()}>End party</Button>
  </div>
</dialog>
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
  .controls, .row-actions { display: flex; flex-direction: row; gap: 0.5rem; flex-wrap: wrap; }
  .outputs li { display: flex; align-items: center; gap: 0.6rem; }
  .grow { flex: 1; min-width: 0; overflow-wrap: anywhere; }
  .small { font-size: 0.85rem; }
  p { margin: 0; }
  a { color: var(--accent); overflow-wrap: anywhere; }
  .qr {
    box-sizing: border-box;
    background: white;
    padding: 12px;
    border-radius: 12px;
    max-width: 100%;
    height: auto;
    image-rendering: pixelated;
  }
  dialog {
    box-sizing: border-box;
    width: min(26rem, calc(100% - 2rem));
    padding: 1rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
    color: var(--text);
  }
  dialog p { margin: 0.5rem 0 1rem; }
  dialog::backdrop { background: rgb(0 0 0 / 0.7); }
  .row-actions { justify-content: flex-end; }
</style>

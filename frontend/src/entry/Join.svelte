<!--
  The invite entry screen: checks the link once, sends a returning guest back
  to the room, and claims a name. Join sets its HttpOnly cookie from Go and
  lands on /room.
-->
<script lang="ts">
  import Button from "../ui/Button.svelte";
  import Brand from "../ui/Brand.svelte";
  import Page from "../ui/Page.svelte";
  import { getAbortSignal } from "svelte";
  import { describeEntryError, getInvite, joinParty } from "../lib/api";

  let { invite }: { invite: string } = $props();

  let checking = $state(true);
  let invalid = $state(false);
  let name = $state("");
  let busy = $state(false);
  let failure = $state("");
  let field = $state<HTMLInputElement | null>(null);

  // A dead invite never shows a name form, and a guest that already joined
  // goes straight back to the room instead of claiming a second name. The
  // signal dies with the route, so a slow read cannot answer a form that left.
  $effect(() => {
    const signal = getAbortSignal();
    void (async () => {
      try {
        const found = await getInvite(invite, signal);
        if (signal.aborted) {
          return;
        }
        if (found.joined) {
          window.location.assign("/room");
          return;
        }
      } catch (err) {
        if (!signal.aborted) {
          invalid = true;
          failure = describeEntryError(err);
        }
      } finally {
        if (!signal.aborted) {
          checking = false;
        }
      }
    })();
  });

  // Focus the name as soon as the form exists, and again after a refusal.
  $effect(() => {
    if (!checking && !invalid) {
      field?.focus();
    }
  });

  async function submit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (busy) {
      return;
    }
    const wanted = name.trim();
    if (wanted === "") {
      field?.focus();
      return;
    }
    busy = true;
    failure = "";
    try {
      await joinParty(invite, wanted);
      // Keep the button disabled: the browser is leaving for the room.
      window.location.assign("/room");
    } catch (err) {
      failure = describeEntryError(err);
      busy = false;
      field?.focus();
    }
  }
</script>

<svelte:head>
  <title>Join the queue · Quackster Karaoke</title>
</svelte:head>

<Page narrow>
  <Brand />

  {#if checking}
    <p class="hint" aria-live="polite">Checking your invite…</p>
  {:else if invalid}
    <p class="alert" role="alert">{failure}</p>
  {:else}
    <p class="hint">Pick the name the room will see next to your songs.</p>
    {#if failure}
      <p class="alert" role="alert">{failure}</p>
    {/if}
    <form onsubmit={submit}>
      <label for="name">Your name</label>
      <input
        id="name"
        bind:value={name}
        bind:this={field}
        maxlength="32"
        autocomplete="nickname"
        required
        disabled={busy}
      />
      <Button type="submit" disabled={busy || name.trim() === ""}>
        {busy ? "Joining…" : "Join the queue"}
      </Button>
    </form>
  {/if}
</Page>

<style>
  label { font-weight: 600; }

  form { display: flex; flex-direction: column; gap: 0.5rem; }
  p { margin: 0; }
  .hint { color: var(--muted); }
  .alert { color: var(--danger); }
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
  input:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>

<script lang="ts">
  import { getAbortSignal, tick } from "svelte";
  import { describeEntryError, getInvite, joinParty } from "../lib/api";
  import Brand from "../ui/Brand.svelte";
  import Button from "../ui/Button.svelte";
  import Page from "../ui/Page.svelte";

  let { invite }: { invite: string } = $props();

  let name = $state("");
  let busy = $state(false);
  let failure = $state("");
  let field = $state<HTMLInputElement>();
  let inviteCheck = $derived(checkInvite(invite, getAbortSignal()));

  async function checkInvite(code: string, signal: AbortSignal): Promise<boolean> {
    const { joined } = await getInvite(code, signal);
    if (joined && !signal.aborted) window.location.assign("/room");
    return joined;
  }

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
      await tick();
      field?.focus();
    }
  }
</script>

<svelte:head>
  <title>Join the queue · Quackster Karaoke</title>
</svelte:head>

<Page narrow>
  <Brand />

  {#await inviteCheck}
    <p class="hint" aria-live="polite">Checking your invite…</p>
  {:then joined}
    {#if joined}
      <p class="hint" aria-live="polite">Opening the room…</p>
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
          {@attach (node) => node.focus()}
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
  {:catch err}
    <p class="alert" role="alert">{describeEntryError(err)}</p>
  {/await}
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

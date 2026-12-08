<!--
  The host sign-in form: the secret is posted in a JSON body, Go sets the
  HttpOnly host cookie, and the host route swaps this form for the console.
  Reading the session belongs to that route, not here.
-->
<script lang="ts">
  import Button from "../ui/Button.svelte";
  import Brand from "../ui/Brand.svelte";
  import Page from "../ui/Page.svelte";
  import { describeEntryError, hostLogin } from "../lib/api";

  let { signedIn }: { signedIn: () => void } = $props();

  let secret = $state("");
  let busy = $state(false);
  let failure = $state("");
  let field = $state<HTMLInputElement | null>(null);

  // The browser is already signed in by the time this form mounts.
  $effect(() => {
    field?.focus();
  });

  async function submit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (busy) {
      return;
    }
    if (secret === "") {
      field?.focus();
      return;
    }
    busy = true;
    failure = "";
    try {
      await hostLogin(secret);
      // Keep the button disabled: the route is replacing this form.
      signedIn();
    } catch (err) {
      failure = describeEntryError(err);
      busy = false;
      field?.focus();
    }
  }
</script>

<svelte:head>
  <title>Host sign-in · Quackster Karaoke</title>
</svelte:head>

<Page narrow>
  <Brand><span class="tag">host</span></Brand>

  {#if failure}
    <p class="alert" role="alert">{failure}</p>
  {/if}
  <form onsubmit={submit}>
    <label for="secret">Host secret</label>
    <input
      id="secret"
      type="password"
      bind:value={secret}
      bind:this={field}
      autocomplete="current-password"
      required
      disabled={busy}
    />
    <Button type="submit" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</Button>
  </form>
</Page>

<style>
  label { font-weight: 600; }
  .tag { color: var(--muted); font-size: 0.85rem; font-weight: 400; }
  form { display: flex; flex-direction: column; gap: 0.5rem; }
  p { margin: 0; }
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

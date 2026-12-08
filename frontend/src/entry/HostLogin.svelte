<!--
  The host entry screen: a browser that is already signed in goes straight to
  the console, otherwise the secret is posted in a JSON body and Go sets the
  HttpOnly host cookie, and the caller says where to land.
-->
<script lang="ts">
  import Button from "../ui/Button.svelte";
  import Brand from "../ui/Brand.svelte";
  import Page from "../ui/Page.svelte";
  import { onMount } from "svelte";
  import { describeEntryError, getSession, hostLogin } from "../lib/api";

  let { redirectTo = "/host" }: { redirectTo?: string } = $props();

  let checking = $state(true);
  let secret = $state("");
  let busy = $state(false);
  let failure = $state("");
  let field = $state<HTMLInputElement | null>(null);

  // Reload restores the role: a signed-in host never sees the form again.
  onMount(() => {
    let cancelled = false;
    void (async () => {
      try {
        const session = await getSession();
        if (cancelled) {
          return;
        }
        if (session.host) {
          window.location.assign(redirectTo);
          return;
        }
      } catch (err) {
        // A failed check is not a reason to hide the form; show it and let the
        // login attempt report its own result.
        if (!cancelled) {
          failure = describeEntryError(err);
        }
      } finally {
        if (!cancelled) {
          checking = false;
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  });

  $effect(() => {
    if (!checking) {
      field?.focus();
    }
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
      // Keep the button disabled: the browser is leaving for the console.
      window.location.assign(redirectTo);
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

  {#if checking}
    <p class="hint" aria-live="polite">Checking sign-in…</p>
  {:else}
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
  {/if}
</Page>

<style>
  label { font-weight: 600; }
  .tag { color: var(--muted); font-size: 0.85rem; font-weight: 400; }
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

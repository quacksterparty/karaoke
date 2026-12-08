<!--
  The /host route: the one place that reads the session. A browser with a host
  cookie gets the console, everyone else gets the sign-in form, which reports
  back here instead of checking again. This is navigation only; the API decides
  what a browser may do.
-->
<script lang="ts">
  import { getAbortSignal } from "svelte";
  import HostLogin from "../entry/HostLogin.svelte";
  import { getSession } from "../lib/api";
  import Console from "./Console.svelte";

  let host = $state<boolean | null>(null);

  // Reload restores the role. The signal dies with this route, so a slow check
  // cannot answer a screen that already left; a failed check is not a reason to
  // hide the form, only the API can refuse the login.
  $effect(() => {
    const signal = getAbortSignal();
    void (async () => {
      try {
        const session = await getSession(signal);
        if (!signal.aborted) {
          host = session.host;
        }
      } catch {
        if (!signal.aborted) {
          host = false;
        }
      }
    })();
  });
</script>

{#if host === null}
  <p class="hint" aria-live="polite">Checking sign-in…</p>
{:else if host}
  <Console />
{:else}
  <HostLogin signedIn={() => (host = true)} />
{/if}

<style>
  .hint {
    margin: 1.5rem auto;
    max-width: 28rem;
    padding: 0 1.5rem;
    color: #555;
    font: 1rem/1.5 system-ui, sans-serif;
  }
</style>

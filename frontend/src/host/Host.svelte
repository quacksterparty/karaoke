<!--
  The /host entry: a browser with a host cookie gets the console, everyone
  else gets the entry sign-in form and comes back here after signing in. This is
  navigation only; the API decides what a browser may do.
-->
<script lang="ts">
  import { onMount } from "svelte";
  import HostLogin from "../entry/HostLogin.svelte";
  import { getSession } from "../lib/api";
  import Console from "./Console.svelte";

  let host = $state<boolean | null>(null);

  // Reload restores the role. A failed check is not a reason to hide the form.
  onMount(() => {
    let cancelled = false;
    void (async () => {
      try {
        const session = await getSession();
        if (!cancelled) {
          host = session.host;
        }
      } catch {
        if (!cancelled) {
          host = false;
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  });
</script>

{#if host === null}
  <p class="hint" aria-live="polite">Checking sign-in…</p>
{:else if host}
  <Console />
{:else}
  <HostLogin redirectTo="/host" />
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

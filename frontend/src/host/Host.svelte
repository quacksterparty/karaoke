<script lang="ts">
  import { onDestroy } from "svelte";
  import HostLogin from "../entry/HostLogin.svelte";
  import { getSession } from "../lib/api";
  import Console from "./Console.svelte";

  const controller = new AbortController();
  const sessionCheck = getSession(controller.signal).catch(() => null);
  let signedIn = $state(false);

  onDestroy(() => controller.abort());
</script>

{#await sessionCheck}
  <p class="hint" aria-live="polite">Checking sign-in…</p>
{:then session}
  {#if session?.host || signedIn}
    <Console />
  {:else}
    <HostLogin signedIn={() => (signedIn = true)} />
  {/if}
{/await}

<style>
  .hint {
    margin: 1.5rem auto;
    max-width: 28rem;
    padding: 0 1.5rem;
    color: #555;
    font: 1rem/1.5 system-ui, sans-serif;
  }
</style>

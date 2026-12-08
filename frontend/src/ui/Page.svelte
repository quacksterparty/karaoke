<script lang="ts">
  import type { Snippet } from "svelte";
  import Theme from "./Theme.svelte";
  let { children, narrow = false }: { children: Snippet; narrow?: boolean } = $props();
</script>

<Theme>
  <main class:narrow>{@render children()}</main>
</Theme>

<style>
  main {
    box-sizing: border-box;
    max-width: 34rem;
    margin: 0 auto;
    padding: 1rem 1rem 4rem;
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
  }
  main.narrow {
    max-width: 26rem;
    padding-top: 3rem;
  }
</style>

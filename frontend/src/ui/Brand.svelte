<script lang="ts">
  import type { Snippet } from "svelte";
  let { children }: { children?: Snippet } = $props();
</script>

<h1>
  <img src="/static/duck.svg" alt="" />
  <span>Quackster <span class="suffix">Karaoke</span></span>
  {@render children?.()}
</h1>

<style>
  h1 {
    display: flex;
    align-items: center;
    gap: 0.45em;
    margin: 0;
    font-size: 1.6rem;
    line-height: 1.15;
  }
  img {
    width: 1em;
    height: 1em;
    flex: none;
  }
  .suffix {
    color: var(--muted);
    font-weight: 600;
  }
</style>

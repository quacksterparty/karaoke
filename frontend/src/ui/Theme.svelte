<script lang="ts">
  import type { Snippet } from "svelte";
  let { children }: { children: Snippet } = $props();
</script>

<div class="theme">{@render children()}</div>

<style>
  @font-face {
    font-family: Inter;
    font-weight: 400;
    font-display: swap;
    src: url("/static/fonts/inter-latin-400-normal.woff2") format("woff2");
  }
  @font-face {
    font-family: Inter;
    font-weight: 700;
    font-display: swap;
    src: url("/static/fonts/inter-latin-700-normal.woff2") format("woff2");
  }
  @font-face {
    font-family: Inter;
    font-weight: 500;
    font-display: swap;
    src: url("/static/fonts/inter-latin-500-normal.woff2") format("woff2");
  }
  @font-face {
    font-family: Inter;
    font-weight: 600;
    font-display: swap;
    src: url("/static/fonts/inter-latin-600-normal.woff2") format("woff2");
  }
  @font-face {
    font-family: Inter;
    font-weight: 800;
    font-display: swap;
    src: url("/static/fonts/inter-latin-800-normal.woff2") format("woff2");
  }
  .theme {
    --bg: #0f172a;
    --surface: #1e293b;
    --surface-2: #334155;
    --border: #334155;
    --text: #e2e8f0;
    --muted: #94a3b8;
    --accent: #818cf8;
    --danger: #f87171;
    --synced: #4ade80;
    --plain: #fb923c;
    --radius: 16px;
    color-scheme: dark;
    color: var(--text);
    font: 1rem/1.4 Inter, system-ui, sans-serif;
    isolation: isolate;
  }
  .theme::before {
    content: "";
    position: fixed;
    inset: 0;
    z-index: -1;
    background: var(--bg);
  }
</style>

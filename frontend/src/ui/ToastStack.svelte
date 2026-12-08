<script lang="ts">
  import { onDestroy, type Snippet } from "svelte";

  let { children }: { children?: Snippet } = $props();
  let items = $state<{ id: number; message: string; error: boolean }[]>([]);
  let nextID = 0;
  const timers = new Map<number, ReturnType<typeof setTimeout>>();

  export function show(message: string, error = false): void {
    const id = nextID++;
    items = [...items, { id, message, error }];
    timers.set(id, setTimeout(() => {
      timers.delete(id);
      items = items.filter((item) => item.id !== id);
    }, 4000));
  }

  onDestroy(() => {
    for (const timer of timers.values()) clearTimeout(timer);
  });
</script>

<div class="toasts">
  <div class="messages" aria-live="polite">
    {#each items as item (item.id)}
      <p class={["toast", item.error && "error"]} role={item.error ? "alert" : "status"}>{item.message}</p>
    {/each}
  </div>
  {@render children?.()}
</div>

<style>
  .toasts {
    position: fixed;
    right: 1rem;
    bottom: 1rem;
    z-index: 50;
    display: grid;
    gap: 0.5rem;
    justify-items: end;
    pointer-events: none;
  }
  .messages {
    display: grid;
    gap: 0.5rem;
    justify-items: end;
  }
  .messages:empty { display: none; }
  .toast {
    box-sizing: border-box;
    margin: 0;
    max-width: min(22rem, calc(100vw - 2rem));
    padding: 0.6rem 0.85rem;
    border-radius: 12px;
    border-left: 3px solid var(--accent);
    background: var(--surface-2);
    box-shadow: 0 10px 30px rgb(0 0 0 / 0.5);
    animation: toast-in 150ms ease-out;
  }
  .error { border-left-color: var(--danger); }
  @keyframes toast-in {
    from { opacity: 0; transform: translateY(8px); }
  }
  @media (prefers-reduced-motion: reduce) {
    .toast { animation: none; }
  }
</style>

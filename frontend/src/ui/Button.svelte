<script lang="ts">
  import type { Snippet } from "svelte";
  import type { HTMLButtonAttributes } from "svelte/elements";

  let {
    children,
    tone = "accent",
    small = false,
    ...props
  }: HTMLButtonAttributes & {
    children: Snippet;
    tone?: "accent" | "ghost" | "danger";
    small?: boolean;
  } = $props();
</script>

<button type="button" {...props} class={[tone, small && "small", props.class]}
  >{@render children()}</button
>

<style>
  button {
    flex: none;
    font: inherit;
    font-weight: 650;
    padding: 0.7rem 1rem;
    min-height: 2.75rem;
    border: 1px solid transparent;
    border-radius: 12px;
    background: var(--accent);
    color: var(--bg);
    cursor: pointer;
  }
  .ghost {
    background: transparent;
    color: var(--text);
    border-color: var(--muted);
  }
  .danger {
    background: transparent;
    color: var(--danger);
    border-color: var(--danger);
  }
  .small {
    padding: 0.35rem 0.65rem;
    min-height: 2.25rem;
    font-size: 0.85rem;
    border-radius: 10px;
  }
  button:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  button:disabled {
    opacity: 0.55;
    cursor: default;
  }
</style>

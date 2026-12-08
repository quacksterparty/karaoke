<!--
  The one paste dialog for a queued or playing song. The draft belongs to this
  component, so a snapshot arriving mid-paste never clears it; a failed write
  keeps the dialog open with the text and one accessible error.
-->
<script lang="ts">
  import Button from "../ui/Button.svelte";
  import { tick } from "svelte";
  import { geniusURL, type PasteTarget, type WriteResult } from "./lyrics";

  let {
    target,
    submit,
    close,
  }: {
    target: PasteTarget | null;
    submit: (target: PasteTarget, text: string) => Promise<WriteResult>;
    close: () => void;
  } = $props();

  let dialog = $state<HTMLDialogElement | null>(null);
  let textarea = $state<HTMLTextAreaElement | null>(null);
  let draft = $state("");
  let busy = $state(false);
  let failure = $state("");

  // The native dialog mirrors the parent's target: opening starts an empty
  // draft for that song, closing never loses text on its own.
  $effect(() => {
    const wanted = target;
    if (dialog === null) {
      return;
    }
    if (wanted === null) {
      if (dialog.open) {
        dialog.close();
      }
      return;
    }
    if (dialog.open) {
      return;
    }
    draft = "";
    failure = "";
    busy = false;
    dialog.showModal();
    textarea?.focus();
  });

  async function save(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (target === null || busy) {
      return;
    }
    busy = true;
    failure = "";
    const result = await submit(target, draft);
    busy = false;
    if (result.ok) {
      draft = "";
      close(); // once, after the accepted write
      return;
    }
    failure = result.message;
    // The pending state disabled the textarea; wait for the DOM so focus can
    // return to it and the draft stays editable.
    await tick();
    textarea?.focus();
  }
</script>

<dialog
  bind:this={dialog}
  aria-labelledby="paste-title"
  onclose={() => {
    if (target !== null) {
      close();
    }
  }}
>
  <form onsubmit={(event) => void save(event)} class="stack">
    <h2 id="paste-title">Lyrics for {target?.artist} · {target?.title}</h2>
    <p class="muted small">
      Find the song on Genius, copy the lyrics, then paste them here, one line per row. The room moves
      through them line by line.
    </p>
    {#if target}
      <a href={geniusURL(target)} target="_blank" rel="noopener noreferrer">Open Genius</a>
    {/if}
    <textarea
      bind:this={textarea}
      bind:value={draft}
      rows="8"
      maxlength="32000"
      placeholder="Paste lyrics, one line per row"
      required
      disabled={busy}
    ></textarea>
    {#if failure}
      <p class="alert" role="alert">{failure}</p>
    {/if}
    <div class="controls">
      <Button type="submit" small disabled={busy}>{busy ? "Saving…" : "Use these lines"}</Button>
      <Button small tone="ghost" onclick={() => close()} disabled={busy}>Cancel</Button>
    </div>
  </form>
</dialog>

<style>
  dialog {
    box-sizing: border-box;
    width: min(30rem, calc(100vw - 2rem));
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
    color: var(--text);
    padding: 1rem;
  }
  dialog::backdrop { background: rgb(9 7 8 / 0.7); }
  h2 { font-size: 1.25rem; margin: 0; overflow-wrap: anywhere; }
  a { color: var(--accent); }
  .controls { display: flex; flex-wrap: wrap; gap: 0.5rem; }
  .small { font-size: 0.85rem; }
  form { display: flex; flex-direction: column; gap: 0.5rem; }
  p { margin: 0; }
  .muted { color: var(--muted); }
  .alert { color: var(--danger); }
  textarea {
    box-sizing: border-box;
    width: 100%;
    padding: 0.8rem 0.9rem;
    font: inherit;
    color: var(--text);
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: 12px;
  }
  textarea:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>

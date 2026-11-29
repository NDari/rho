<script lang="ts" module>
  export interface DialogSpec {
    // approve: a tool call waiting for approval. It answers "yes",
    // "session", "no", or "reason:" and the reason (events.Answer*).
    kind: "confirm" | "input" | "approve";
    title: string;
    message?: string;
    placeholder?: string;
    initial?: string;
    // session is the label of the "yes for the session" answer (approve).
    session?: string;
    respond: (value: string, ok: boolean) => void;
  }
</script>

<script lang="ts">
  import { onMount } from "svelte";

  let { spec }: { spec: DialogSpec } = $props();
  // svelte-ignore state_referenced_locally
  let value = $state(spec.initial ?? "");
  let inputEl: HTMLInputElement | undefined = $state();
  let okEl: HTMLButtonElement | undefined = $state();
  // asking is set when an approval is being declined with a reason.
  let asking = $state(false);

  onMount(() => (spec.kind === "input" ? inputEl?.focus() : okEl?.focus()));

  function why() {
    asking = true;
    void Promise.resolve().then(() => inputEl?.focus());
  }

  function key(e: KeyboardEvent) {
    if (spec.kind === "approve") {
      if (asking) {
        if (e.key === "Escape") {
          e.preventDefault();
          spec.respond("no", true);
        } else if (e.key === "Enter") {
          e.preventDefault();
          spec.respond("reason:" + value, true);
        }
        return;
      }
      const answers: Record<string, string> = { y: "yes", Enter: "yes", s: "session", n: "no", Escape: "no" };
      if (e.key in answers) {
        e.preventDefault();
        spec.respond(answers[e.key], true);
      } else if (e.key === "r") {
        e.preventDefault();
        why();
      }
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      spec.respond("", false);
    } else if (e.key === "Enter") {
      e.preventDefault();
      spec.respond(value, true);
    } else if (spec.kind === "confirm" && (e.key === "y" || e.key === "n")) {
      e.preventDefault();
      spec.respond("", e.key === "y");
    }
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="backdrop" onkeydown={key}>
  <div class="dialog" role="dialog" aria-modal="true" aria-label={spec.title}>
    <div class="title">{spec.title}</div>
    {#if spec.kind === "approve"}
      {#if spec.message}<pre class="detail">{spec.message}</pre>{/if}
      {#if asking}
        <input bind:this={inputEl} bind:value placeholder="why not (sent to the model)" />
        <div class="buttons">
          <button onclick={() => spec.respond("no", true)}>Cancel</button>
          <button class="primary" onclick={() => spec.respond("reason:" + value, true)}>Send</button>
        </div>
      {:else}
        <div class="buttons approve">
          <button onclick={why} title="Do not run it, tell the model why, and go on (r)">No, and say why</button>
          <button onclick={() => spec.respond("no", true)} title="Do not run it, and end the turn (n, Esc)">No</button>
          <button onclick={() => spec.respond("session", true)} title="s">{spec.session}</button>
          <button class="primary" bind:this={okEl} onclick={() => spec.respond("yes", true)} title="y, Enter">Yes</button>
        </div>
      {/if}
    {:else}
    {#if spec.message}<div class="message">{spec.message}</div>{/if}
    {#if spec.kind === "input"}
      <input bind:this={inputEl} bind:value placeholder={spec.placeholder ?? ""} />
    {/if}
    <div class="buttons">
      <button onclick={() => spec.respond("", false)}>{spec.kind === "confirm" ? "No" : "Cancel"}</button>
      <button class="primary" bind:this={okEl} onclick={() => spec.respond(value, true)}>
        {spec.kind === "confirm" ? "Yes" : "OK"}
      </button>
    </div>
    {/if}
  </div>
</div>

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.35);
    display: flex;
    justify-content: center;
    align-items: flex-start;
    padding-top: 15vh;
    z-index: 20;
  }
  .dialog {
    width: min(520px, 92vw);
    background: var(--bg-raised);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    box-shadow: 0 12px 40px rgba(0, 0, 0, 0.35);
  }
  .title {
    font-weight: 600;
  }
  .message {
    white-space: pre-wrap;
    color: var(--fg-muted);
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
  .buttons.approve {
    flex-wrap: wrap;
  }
  .detail {
    margin: 0;
    padding: 8px 10px;
    max-height: 40vh;
    overflow: auto;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: var(--mono);
    font-size: 12.5px;
    background: var(--code-bg);
    border: 1px solid var(--border);
    border-radius: 6px;
  }
</style>

<script lang="ts" module>
  import type { Diff } from "../../bindings/github.com/NDari/rho/core/events/models";

  // ApprovalRequest is the part of events.ApprovalRequest the approval
  // card shows (it arrives in an event, so it has no generated binding).
  export interface ApprovalRequest {
    class: string;
    path?: string;
    display?: { diff?: Diff; path?: string };
    preview_error?: string;
  }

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
    // approval is the request an approve dialog asks about.
    approval?: ApprovalRequest;
    respond: (value: string, ok: boolean) => void;
  }
</script>

<script lang="ts">
  import { onMount, tick } from "svelte";
  import DiffView from "./DiffView.svelte";

  let { spec }: { spec: DialogSpec } = $props();
  // svelte-ignore state_referenced_locally
  let value = $state(spec.initial ?? "");
  let inputEl: HTMLInputElement | undefined = $state();
  let okEl: HTMLButtonElement | undefined = $state();
  // asking is set when an approval is being declined with a reason.
  let asking = $state(false);

  // The answers of an approval card. There are no one-key answers, so a
  // stray key cannot approve: the selection starts on No, the arrow keys
  // move it and Enter confirms it.
  const answers = $derived(
    spec.kind === "approve"
      ? [
          { label: "No, and end the turn", value: "no", title: "Do not run it, and end the turn" },
          { label: "No, and say why", value: "reason", title: "Do not run it, tell the model why, and go on" },
          { label: "Yes", value: "yes", title: "Run it" },
          { label: spec.session ?? "Yes for the session", value: "session", title: "Run it, and calls like it for the rest of this session" },
        ]
      : [],
  );
  let sel = $state(0);
  let answerEls: HTMLButtonElement[] = $state([]);

  function choose(i: number) {
    if (answers[i].value === "reason") why();
    else spec.respond(answers[i].value, true);
  }

  function move(by: number) {
    sel = Math.max(0, Math.min(answers.length - 1, sel + by));
    answerEls[sel]?.focus();
  }

  onMount(() => {
    if (spec.kind === "input") inputEl?.focus();
    else if (spec.kind === "approve") answerEls[0]?.focus();
    else okEl?.focus();
  });

  function why() {
    asking = true;
    // The field exists only once the change is drawn.
    void tick().then(() => inputEl?.focus());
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
      if (e.key === "ArrowUp" || e.key === "ArrowLeft") {
        e.preventDefault();
        move(-1);
      } else if (e.key === "ArrowDown" || e.key === "ArrowRight") {
        e.preventDefault();
        move(1);
      } else if (e.key === "Enter") {
        e.preventDefault();
        choose(sel);
      } else if (e.key === "Escape") {
        e.preventDefault();
        spec.respond("no", true);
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
  <div class="dialog" class:approve={spec.kind === "approve"} role="dialog" aria-modal="true" aria-label={spec.title}>
    <div class="title">{spec.title}</div>
    {#if spec.kind === "approve"}
      {@const d = spec.approval?.display}
      {#if d?.diff}
        <div class="path">{spec.approval?.path}</div>
        <div class="diff"><DiffView diff={d.diff} path={d.path ?? ""} maxRows={60} /></div>
      {:else if spec.message}<pre class="detail">{spec.message}</pre>{/if}
      {#if spec.approval?.preview_error}
        <div class="fail">This call would fail: {spec.approval.preview_error}</div>
      {/if}
      {#if asking}
        <input bind:this={inputEl} bind:value placeholder="why not (sent to the model)" />
        <div class="buttons">
          <button onclick={() => spec.respond("no", true)}>Cancel</button>
          <button class="primary" onclick={() => spec.respond("reason:" + value, true)}>Send</button>
        </div>
      {:else}
        <div class="answers">
          {#each answers as a, i (a.value)}
            <button
              bind:this={answerEls[i]}
              class:selected={i === sel}
              title={a.title}
              onclick={() => choose(i)}
              onfocus={() => (sel = i)}>{a.label}</button
            >
          {/each}
        </div>
        <div class="hint">↑/↓ choose · Enter: confirm · Esc: no</div>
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
  .answers {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }
  .answers button {
    text-align: left;
  }
  .answers button.selected {
    background: var(--accent);
    color: var(--accent-fg);
    border-color: var(--accent);
  }
  .hint {
    color: var(--fg-muted);
    font-size: 12px;
  }
  .dialog.approve {
    width: min(820px, 94vw);
    border-color: var(--warn);
  }
  .dialog.approve .title {
    color: var(--warn);
  }
  .path {
    font-family: var(--mono);
    font-size: 12.5px;
    color: var(--fg-muted);
    word-break: break-all;
  }
  .diff {
    max-height: 50vh;
    overflow: auto;
    border: 1px solid var(--border);
    border-radius: 6px;
  }
  .fail {
    color: var(--warn);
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

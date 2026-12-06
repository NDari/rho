<script lang="ts" module>
  export interface CommandInfo {
    name: string;
    description: string;
  }
</script>

<script lang="ts">
  import { History } from "../lib/history";
  import { matchCommands } from "../lib/fuzzy";
  import type { CommandOutput } from "../../bindings/github.com/NDari/rho/core/app/models";

  let {
    busy,
    aside,
    commands,
    colonCommands,
    attached,
    running,
    draft = $bindable(),
    files,
    onsubmit,
    oncancel,
    onshell,
    onstop,
    ondetach,
  }: {
    busy: boolean;
    aside: boolean;
    commands: CommandInfo[];
    /** The commands of tui.commands, run as :name. */
    colonCommands: CommandInfo[];
    /** Output of "! " lines that goes with the next message. */
    attached: CommandOutput[];
    /** A "! " line is running. */
    running: boolean;
    draft: string | null;
    files: (partial: string) => Promise<string[] | null>;
    /** literal is set when a ":" line was turned into a message (Esc). */
    onsubmit: (text: string, followUp: boolean, literal: boolean) => void;
    oncancel: () => void;
    /** Runs a "! " line. */
    onshell: (line: string) => void;
    onstop: () => void;
    ondetach: (index: number) => void;
  } = $props();

  // shell is set while the input is a "! " line (the "! " is not in the
  // box); literal while a ":" line is to be sent as a message.
  let shell = $state(false);
  let literal = $state(false);

  // A completion replaces the text from `start` to the caret with `insert`.
  interface Completion {
    label: string;
    detail: string;
    insert: string;
    start: number;
    /** Shown but can't run here (commands that need a terminal). */
    disabled?: boolean;
  }

  let value = $state("");
  let caret = $state(0);
  let el: HTMLTextAreaElement | undefined = $state();
  let compCursor = $state(0);
  // dismissed hides completions (Esc) until the text changes.
  let dismissed = $state(false);
  let fileComps: Completion[] = $state([]);
  let fileSeq = 0;
  const history = new History();

  export function focus() {
    el?.focus();
  }

  // Put drafts (rewound messages, leftover queue) into the editor, before
  // what is already typed, so nothing typed is lost.
  $effect(() => {
    if (draft != null) {
      value = [draft, fullText()].filter((s) => s.trim() !== "").join("\n\n");
      shell = literal = false;
      checkMode();
      caret = value.length;
      draft = null;
      queueMicrotask(() => {
        resize();
        el?.focus();
      });
    }
  });

  /** The input as typed, with "! " in front in shell mode. */
  function fullText(): string {
    return shell ? "! " + value : value;
  }

  // Text starting with "! " switches to shell mode, however it got there
  // (typed, pasted or recalled); a ":" line stays a message (literal) until
  // its colon is deleted.
  function checkMode() {
    if (!shell && value.startsWith("! ")) {
      shell = true;
      literal = false;
      value = value.slice(2);
      caret = Math.max(0, caret - 2);
      queueMicrotask(() => el?.setSelectionRange(caret, caret));
    }
    if (literal && !value.startsWith(":")) literal = false;
  }

  /** A ":name" line: a colon and a letter at the start. */
  const colonLine = $derived(!shell && !literal && /^:\p{L}/u.test(value));
  // The command color shows once the line names a command, or the start
  // of one while the name is typed.
  const colonMatch = $derived.by(() => {
    if (!colonLine) return false;
    const m = /^:(\S*)(\s?)/.exec(value)!;
    const name = m[1].toLowerCase();
    return colonCommands.some((c) => (m[2] ? c.name.toLowerCase() === name : c.name.toLowerCase().startsWith(name)));
  });

  // The @path (a file reference) or ./path or ../path (a plain path)
  // being typed before the caret, if any; mark is what goes before the
  // completed path.
  const fileToken = $derived.by(() => {
    const before = value.slice(0, caret);
    const m = /(?:^|\s)@(\S*)$/.exec(before);
    if (m) return { partial: m[1], start: caret - m[1].length - 1, mark: "@" };
    const p = /(?:^|\s)(\.\.?\/\S*)$/.exec(before);
    return p ? { partial: p[1], start: caret - p[1].length, mark: "" } : null;
  });

  $effect(() => {
    const tok = fileToken;
    const seq = ++fileSeq;
    if (!tok) {
      fileComps = [];
      return;
    }
    void files(tok.partial).then((list) => {
      if (seq !== fileSeq) return;
      fileComps = (list ?? []).map((p) => {
        const dir = p.endsWith("/");
        return { label: tok.mark + p, detail: dir ? "folder" : "", insert: tok.mark + p + (dir ? "" : " "), start: tok.start };
      });
    });
  });

  const completions: Completion[] = $derived.by(() => {
    if (dismissed || shell) return [];
    const m = /^\/(\S*)$/.exec(value);
    if (m) {
      return matchCommands(m[1], commands)
        .slice(0, 12)
        .map((c) => ({ label: "/" + c.name, detail: c.description, insert: "/" + c.name + " ", start: 0 }));
    }
    const u = /^:(\S*)$/.exec(value);
    if (u && !literal && (u[1] === "" || colonLine)) {
      return matchCommands(u[1], colonCommands)
        .slice(0, 12)
        .map((c) => ({ label: ":" + c.name, detail: c.description, insert: ":" + c.name + " ", start: 0, disabled: true }));
    }
    return fileComps.slice(0, 12);
  });

  $effect(() => {
    void completions;
    compCursor = 0;
  });

  function syncCaret() {
    if (el) caret = el.selectionStart;
  }

  function resize() {
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, window.innerHeight * 0.4) + "px";
  }

  function accept(c: Completion) {
    const end = c.start === 0 && /^[/:]/.test(c.label) ? value.length : caret;
    value = value.slice(0, c.start) + c.insert + value.slice(end);
    const pos = c.start + c.insert.length;
    caret = pos;
    queueMicrotask(() => {
      el?.setSelectionRange(pos, pos);
      // A keyup may have read the caret before the text changed.
      caret = pos;
      resize();
    });
  }

  function submit(followUp: boolean) {
    const text = value.trim();
    if (shell) {
      if (!text) return;
      if (running) return; // one line at a time
      history.add("! " + text);
      value = "";
      caret = 0;
      shell = false;
      queueMicrotask(resize);
      onshell(text);
      return;
    }
    if (!text && attached.length === 0) return;
    const wasLiteral = literal;
    if (text) history.add(text);
    value = "";
    caret = 0;
    literal = false;
    queueMicrotask(resize);
    onsubmit(text, followUp, wasLiteral);
  }

  function key(e: KeyboardEvent) {
    // Esc stops a running "! " line, then leaves shell mode or turns a ":"
    // line into a message, then hides completions or cancels the turn.
    if (e.key === "Escape") {
      if (running) {
        e.preventDefault();
        onstop();
        return;
      }
      if (shell || colonLine) {
        e.preventDefault();
        if (shell) shell = false;
        else literal = true;
        return;
      }
    }
    if (e.key === "Backspace" && shell && value === "") {
      e.preventDefault();
      shell = false;
      return;
    }
    // Ctrl+X still cuts a selection.
    if (e.key === "x" && e.ctrlKey && !e.altKey && !e.metaKey && attached.length > 0 && el?.selectionStart === el?.selectionEnd) {
      e.preventDefault();
      ondetach(attached.length - 1);
      return;
    }
    const comp = completions;
    if (comp.length > 0) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        compCursor = (compCursor + (e.key === "ArrowDown" ? 1 : comp.length - 1)) % comp.length;
        e.preventDefault();
        return;
      }
      const c = comp[compCursor];
      const exact = /^[/:]/.test(c.label) && value === c.label;
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !e.altKey && !exact)) {
        accept(c);
        e.preventDefault();
        return;
      }
      if (e.key === "Escape" && !busy) {
        dismissed = true;
        e.preventDefault();
        return;
      }
    }
    if (e.key === "Enter" && !e.shiftKey && !(e.ctrlKey || e.metaKey)) {
      if (e.altKey && !busy) return; // Alt+Enter adds a line when idle
      e.preventDefault();
      submit(e.altKey);
      return;
    }
    if (e.key === "Enter" && e.ctrlKey) return;
    if (e.key === "Escape") {
      if (busy) {
        e.preventDefault();
        oncancel();
      }
      return;
    }
    if (e.key === "ArrowUp" || e.key === "ArrowDown") {
      const before = value.slice(0, el!.selectionStart);
      const after = value.slice(el!.selectionEnd);
      if ((e.key === "ArrowUp" && before.includes("\n")) || (e.key === "ArrowDown" && after.includes("\n"))) {
        return;
      }
      const h = history.move(e.key === "ArrowUp" ? 1 : -1, fullText());
      if (h != null) {
        value = h;
        shell = literal = false;
        checkMode();
        caret = value.length;
        // A recalled entry opens no completions until it is edited, so the
        // arrows keep moving through history (back to the draft).
        dismissed = true;
        e.preventDefault();
        queueMicrotask(resize);
      }
    }
  }

  const placeholder = $derived(
    busy
      ? "Enter steers · Alt+Enter queues a follow-up · Esc cancels"
      : aside
        ? "Side conversation (read-only) · /back to return"
        : "Message Rho · / for commands · ! for shell · @path attaches a file",
  );

  const modeLabel = $derived(
    shell
      ? "! shell · the output goes to the model with your next message · Esc: leave"
      : colonMatch
        ? "Colon commands run in a terminal, which the GUI does not have yet · Esc: send as a message"
        : "",
  );
</script>

<div class="composer" class:busy class:shell class:colon={colonMatch}>
  {#if completions.length > 0}
    <div class="completions">
      {#each completions as c, i (c.label)}
        <button
          class="comp"
          class:sel={i === compCursor}
          class:disabled={c.disabled}
          title={c.disabled ? "Runs in a terminal; use it in the TUI" : undefined}
          onmousedown={(e) => (e.preventDefault(), accept(c))}
        >
          <span class="n">{c.label}</span><span class="d">{c.detail}</span>
        </button>
      {/each}
    </div>
  {/if}
  {#if attached.length > 0 || modeLabel}
    <div class="above">
      {#each attached as a, i (i)}
        <span class="chip" title={a.text}
          ><span class="bang">!</span> {a.line}<span class="muted"> · exit {a.exit_code}</span><button
            class="x"
            title="Don't send this output (Ctrl+X removes the last)"
            onclick={() => ondetach(i)}>×</button
          ></span
        >
      {/each}
      {#if modeLabel}<span class="label">{modeLabel}</span>{/if}
    </div>
  {/if}
  <textarea
    bind:this={el}
    bind:value
    rows="1"
    {placeholder}
    oninput={() => (history.reset(), (dismissed = false), syncCaret(), checkMode(), resize())}
    onkeydown={key}
    onkeyup={syncCaret}
    onclick={syncCaret}
    onselect={syncCaret}
    spellcheck="false"
  ></textarea>
  {#if busy}
    <button class="stop" onclick={oncancel} title="Cancel (Esc)">Stop</button>
  {:else}
    <button class="primary send" onclick={() => submit(false)} disabled={!value.trim() && (shell || attached.length === 0)}
      >{shell ? "Run" : "Send"}</button
    >
  {/if}
</div>

<style>
  .composer {
    position: relative;
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    align-items: flex-end;
    padding: 1.5em 14px;
    border-top: 1px solid var(--border);
    background: var(--bg);
  }
  textarea {
    flex: 1;
    resize: none;
    min-height: 38px;
    padding: 8px 10px;
    line-height: 1.45;
    border-radius: 10px;
    font-family: var(--mono);
  }
  .busy textarea {
    border-color: var(--accent);
  }
  .shell textarea {
    border-color: var(--warn);
  }
  .colon textarea {
    border-color: var(--tool);
  }
  .above {
    flex-basis: 100%;
    margin-top: -0.9em;
    display: flex;
    flex-wrap: wrap;
    gap: 4px 10px;
    font-size: 12px;
    line-height: 1.2;
  }
  .label {
    color: var(--fg-muted);
  }
  .shell .label {
    color: var(--warn);
  }
  .colon .label {
    color: var(--tool);
  }
  .chip {
    font-family: var(--mono);
    max-width: 40ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .bang {
    color: var(--warn);
    font-weight: 600;
  }
  .muted {
    color: var(--fg-muted);
  }
  .x {
    border: none;
    background: none;
    padding: 0 0 0 4px;
    color: var(--fg-muted);
    cursor: pointer;
  }
  .comp.disabled .n,
  .comp.disabled .d {
    opacity: 0.55;
  }
  .send,
  .stop {
    height: 38px;
    border-radius: 10px;
  }
  .send:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .completions {
    position: absolute;
    left: 14px;
    right: 14px;
    bottom: 100%;
    background: var(--bg-raised);
    border: 1px solid var(--border);
    border-radius: 8px;
    box-shadow: 0 -6px 24px rgba(0, 0, 0, 0.25);
    overflow: hidden;
  }
  .comp {
    display: flex;
    gap: 12px;
    width: 100%;
    border: none;
    border-radius: 0;
    background: none;
    text-align: left;
    padding: 4px 10px;
  }
  .comp.sel {
    background: var(--bg-soft);
  }
  .n {
    font-family: var(--mono);
    color: var(--accent);
  }
  .d {
    color: var(--fg-muted);
  }
</style>

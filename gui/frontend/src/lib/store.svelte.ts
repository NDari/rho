// Frontend state: the transcript and status, updated from core events.

import { Bridge } from "../../bindings/github.com/NDari/rho/gui/bridge";
import type { State } from "../../bindings/github.com/NDari/rho/gui/bridge";
import type { CommandOutput } from "../../bindings/github.com/NDari/rho/core/app/models";
import { elapsed } from "./format";
import type { CacheStats, CoreEvent, Item, Message, NewItem, ToolState } from "./types";

const maxToolOutput = 256 * 1024;

function resultText(content?: { type: string; text?: string }[]): string {
  return (content ?? [])
    .filter((b) => b.type === "text")
    .map((b) => b.text ?? "")
    .join("");
}

/** Splits a user message into its text and what was attached to it:
 * @file paths, and "! " lines (shown as "! line"). */
function userText(msg: Message): { text: string; attached: string[] } {
  let text = "";
  const attached: string[] = [];
  (msg.content ?? []).forEach((b, i) => {
    if (b.type !== "text") return;
    const t = b.text ?? "";
    const cmd = /^<command line=("(?:[^"\\]|\\.)*") exit="-?\d+">/.exec(t);
    if (cmd) {
      let line = cmd[1].slice(1, -1);
      try {
        line = JSON.parse(cmd[1]);
      } catch {
        // Go quoting that JSON does not read; show it as written.
      }
      attached.push("! " + line.replace(/\s+/g, " "));
    } else if (i === 0) {
      text = t;
    } else if (t.startsWith("<file path=")) {
      const m = /^<file path="([^"]*)"/.exec(t);
      if (m) attached.push(m[1]);
    } else {
      text += "\n" + t;
    }
  });
  return { text, attached };
}

export class Store {
  items: Item[] = $state([]);
  busy = $state(false);
  state: State | null = $state(null);
  contextTokens = $state(0);
  contextWindow = $state(0);
  cost = $state(0);
  cache: CacheStats | null = $state(null);
  statuses: Record<string, string> = $state({});
  steering: string[] = $state([]);
  followUps: string[] = $state([]);
  showThinking = $state(false);
  expandAll = $state(false);
  /** Changes when the session list may have changed. */
  sessionsVersion = $state(0);
  /** Text to put back into the composer (rewind, leftover queue). */
  draft: string | null = $state(null);
  /** Output of "! " lines, sent with the next message. */
  attached: CommandOutput[] = $state([]);
  /** The "! " line that is running, if any. */
  runningCommand = $state(false);
  // What went with the last prompt, put back if it gets no reply.
  private sentAttached: CommandOutput[] = [];
  private commandSeq = 0;
  // Changes when another session file opens; attachments belong to the
  // session they were run in.
  private sessionGen = 0;

  private nextKey = 1;
  private tools = new Map<string, ToolState>();
  private cur: Extract<Item, { kind: "assistant" }> | null = null;
  private compaction: Extract<Item, { kind: "compaction" }> | null = null;
  private postReload: NewItem[] = [];

  add(it: NewItem): Item {
    const item = { ...it, key: this.nextKey++ } as Item;
    this.items.push(item);
    // Return the reactive proxy so later changes update the view.
    return this.items[this.items.length - 1];
  }

  notice(level: string, text: string) {
    this.add({ kind: "notice", level, text });
  }

  /** Sends a message with the output of "! " lines attached. */
  async send(text: string, followUp: boolean) {
    const attached = this.attached;
    const prompt = !this.busy;
    await Bridge.SendWith(text, followUp, attached);
    this.attached = [];
    if (prompt) this.sentAttached = attached;
  }

  /** Runs a "! " line in the user's shell, with its output in a card, and
   * attaches the output to the next message unless it was stopped. */
  async runCommandLine(line: string) {
    if (this.runningCommand) {
      this.notice("warn", "A command is running (Esc stops it)");
      return;
    }
    const id = `user-command-${++this.commandSeq}`;
    const item = this.add({
      kind: "tool",
      tool: {
        id,
        name: "bash",
        user: true,
        args: { command: line },
        running: true,
        output: "",
        result: "",
        isError: false,
        display: null,
        durationMs: 0,
      },
    });
    if (item.kind !== "tool") return;
    const t = item.tool;
    this.tools.set(id, t);
    this.runningCommand = true;
    const gen = this.sessionGen;
    const start = Date.now();
    try {
      const out = await Bridge.RunCommandLine(id, line);
      t.isError = !!out.is_error;
      t.result = out.text;
      t.display = out.display ?? null;
      if (gen !== this.sessionGen) {
        this.notice("info", "The conversation changed while the command ran; its output is not attached");
      } else if (!out.cancelled) {
        this.attached.push(out);
      }
    } catch (err) {
      t.isError = true;
      t.result = String(err);
    } finally {
      t.running = false;
      t.durationMs = Date.now() - start;
      this.runningCommand = false;
    }
  }

  /** Shows a notice after the next transcript reload. */
  noticeAfterReload(level: string, text: string) {
    this.postReload.push({ kind: "notice", level, text });
  }

  /** Forgets the notices waiting for a reload that will not come. */
  dropNoticesAfterReload() {
    this.postReload = [];
  }

  /** Drops the output attached for the next message, and that of a "! "
   * line still running (another session file, /clear). */
  dropAttached() {
    this.sessionGen++;
    this.attached = [];
    this.sentAttached = [];
  }

  async refreshState() {
    const s = await Bridge.State();
    this.state = s;
    this.busy = s.busy;
    this.contextTokens = s.context_tokens;
    this.contextWindow = s.context_window;
    this.cost = s.session_cost;
    this.cache = s.session_cache;
  }

  /** Rebuilds the transcript from the session. */
  async loadTranscript() {
    const t = await Bridge.Transcript();
    // Startup warnings stay until the first real content.
    const keep = this.items.filter(
      (it) => it.kind === "notice" && it.level === "warn" && this.tools.size === 0 && !this.cur,
    );
    this.items = keep;
    this.tools.clear();
    this.cur = null;
    this.compaction = null;
    for (const it of t.items ?? []) {
      switch (it.kind) {
        case "user":
          // "! " lines show as cards before the message they went with,
          // as when they ran.
          for (const c of it.commands ?? []) {
            this.add({
              kind: "tool",
              tool: {
                id: "",
                name: "bash",
                user: true,
                args: { command: c.line },
                running: false,
                output: "",
                result: c.text,
                isError: !!c.is_error,
                display: c.display ?? null,
                durationMs: 0,
              },
            });
          }
          this.add({
            kind: "user",
            text: it.text ?? "",
            attached: [...(it.attached ?? []), ...(it.commands ?? []).map((c) => "! " + c.line.replace(/\s+/g, " "))],
          });
          break;
        case "assistant":
          this.add({
            kind: "assistant",
            text: it.text ?? "",
            thinking: it.thinking ?? "",
            cancelled: !!it.cancelled,
            streaming: false,
            composing: "",
            requested: 0,
            thinkStart: 0,
            thinkEnd: 0,
          });
          break;
        case "tool": {
          const tc = it.tool!;
          const item = this.add({
            kind: "tool",
            tool: {
              id: tc.id,
              name: tc.name,
              args: tc.args,
              running: false,
              output: "",
              result: tc.result ?? "",
              isError: !!tc.is_error,
              display: tc.display ?? null,
              durationMs: 0,
            },
          });
          if (item.kind === "tool") this.tools.set(tc.id, item.tool);
          break;
        }
        case "compaction":
          this.add({
            kind: "compaction",
            running: false,
            reason: "",
            before: it.tokens_before ?? 0,
            after: 0,
            summary: it.summary ?? "",
            error: "",
          });
          break;
        case "note":
          this.notice("info", it.text ?? "");
          break;
      }
    }
    if (t.aside) {
      this.notice(
        "warn",
        "Side conversation: read-only tools; nothing here joins the main conversation. /back to return.",
      );
    }
    for (const it of this.postReload) this.add(it);
    this.postReload = [];
    await this.refreshState();
  }

  handle(e: CoreEvent) {
    switch (e.type) {
      case "turn_start":
        this.busy = true;
        break;
      case "message_start":
        if (!this.cur || this.cur.text || this.cur.thinking || this.cur.composing) {
          if (this.cur) {
            // A discarded partial response.
            endThinking(this.cur);
            this.cur.streaming = false;
            this.cur.composing = "";
          }
          this.cur = this.add({
            kind: "assistant",
            text: "",
            thinking: "",
            cancelled: false,
            streaming: true,
            composing: "",
            requested: 0,
            thinkStart: 0,
            thinkEnd: 0,
          }) as Extract<Item, { kind: "assistant" }>;
        }
        // A retry reuses the empty item and starts the wait again.
        this.cur.requested = Date.now();
        break;
      case "text_delta":
        if (this.cur) {
          this.cur.text += e.text;
          this.cur.composing = "";
          if (e.text.trim()) endThinking(this.cur);
        }
        break;
      case "thinking_delta":
        if (this.cur) {
          this.cur.thinking += e.text;
          // Thinking that resumes after text continues the same span.
          if (!this.cur.thinkStart) this.cur.thinkStart = Date.now();
          this.cur.thinkEnd = 0;
        }
        break;
      case "tool_call_delta":
        if (this.cur && e.name) {
          this.cur.composing = e.name;
          endThinking(this.cur);
        }
        break;
      case "message_end":
        if (e.message.role === "user") {
          const { text, attached } = userText(e.message);
          this.add({ kind: "user", text, attached });
        } else if (e.message.role === "assistant" && this.cur) {
          this.cur.text = resultText(e.message.content);
          endThinking(this.cur);
          this.cur.streaming = false;
          this.cur.composing = "";
          this.cur.cancelled = e.message.meta?.stop_reason === "cancelled";
          this.dropIfEmpty(this.cur);
          this.cur = null;
        }
        break;
      case "tool_start": {
        const item = this.add({
          kind: "tool",
          tool: {
            id: e.id,
            name: e.name,
            args: e.args,
            running: true,
            output: "",
            result: "",
            isError: false,
            display: null,
            durationMs: 0,
          },
        });
        if (item.kind === "tool") this.tools.set(e.id, item.tool);
        break;
      }
      case "tool_output": {
        const t = this.tools.get(e.id);
        if (t) {
          t.output += e.text;
          if (t.output.length > maxToolOutput) t.output = t.output.slice(-maxToolOutput / 2);
        }
        break;
      }
      case "tool_end": {
        const t = this.tools.get(e.id);
        if (t) {
          t.running = false;
          t.isError = !!e.result.is_error;
          t.result = resultText(e.result.content);
          t.display = e.display ?? null;
          t.durationMs = e.duration_ns / 1e6;
        }
        break;
      }
      case "usage":
        this.contextTokens = e.context_tokens;
        this.contextWindow = e.context_window;
        this.cost = e.session_cost;
        this.cache = e.session_cache;
        break;
      case "retry":
        this.notice(
          "warn",
          `Retrying in ${(e.delay_ns / 1e9).toFixed(1)}s (attempt ${e.attempt}/${e.max}): ${e.error}`,
        );
        break;
      case "error":
        this.notice("error", e.message);
        break;
      case "notice":
        this.notice(e.level, e.text);
        break;
      case "compaction_start":
        this.compaction = this.add({
          kind: "compaction",
          running: true,
          reason: e.reason,
          before: e.tokens,
          after: 0,
          summary: "",
          error: "",
        }) as Extract<Item, { kind: "compaction" }>;
        break;
      case "compaction_end":
        if (this.compaction) {
          const c = this.compaction;
          c.running = false;
          c.after = e.tokens_after;
          c.error = e.error ?? "";
          if (e.entry_id) void Bridge.CompactionSummary(e.entry_id).then((s) => (c.summary = s));
          this.compaction = null;
        }
        break;
      case "status":
        if (e.text) this.statuses[e.key] = e.text;
        else delete this.statuses[e.key];
        break;
      case "queue":
        this.steering = e.steering ?? [];
        this.followUps = e.follow_ups ?? [];
        break;
      case "model_changed":
        this.notice("info", "Model: " + e.model);
        if (this.state) this.state.model = e.model;
        break;
      case "session_changed":
        // Another session file (/new, /resume, /fork) drops the output
        // attached for the next message, as /clear does; rewind and the
        // tree keep it.
        if (e.path !== this.state?.session_path) {
          if (this.attached.length > 0) {
            const n = this.attached.length;
            this.noticeAfterReload("info", n === 1 ? "Another session: the attached output was dropped" : `Another session: ${n} attached outputs were dropped`);
          }
          this.dropAttached();
          if (this.state) this.state.session_path = e.path;
        }
        void this.loadTranscript();
        this.sessionsVersion++;
        break;
      case "turn_end":
        this.busy = false;
        this.sessionsVersion++;
        if (this.cur) {
          endThinking(this.cur);
          this.cur.streaming = false;
          this.dropIfEmpty(this.cur);
          this.cur = null;
        }
        for (const t of this.tools.values()) {
          if (t.running && !t.user) {
            t.running = false;
            t.isError = true;
          }
        }
        const took = elapsed(e.duration_ns / 1e6);
        if (e.reason === "cancelled") {
          const by = e.cancelled_by && e.cancelled_by !== "the user" ? " by " + e.cancelled_by : "";
          this.notice("warn", "Cancelled" + by + " after " + took);
        } else if (e.reason === "done" || e.reason === "error") {
          this.notice("info", "Turn took " + took);
        }
        // A prompt that got no reply was taken off the conversation: drop
        // it from the transcript and put it back in the composer, so
        // sending again (edited or not) replaces it.
        const unanswered = e.unanswered ? [escapeForInput(e.unanswered)] : [];
        const back = e.unanswered ? this.sentAttached : [];
        if (unanswered.length > 0) this.dropLastUser();
        this.sentAttached = [];
        void Bridge.TakeQueued().then((left) => {
          const parts = [...unanswered, ...(left ?? []).filter((q) => q.text).map((q) => escapeForInput(q.text))];
          if (parts.length > 0) this.draft = parts.join("\n\n");
          // What was attached to unsent messages goes with the next one.
          const cmds = [...back, ...(left ?? []).flatMap((q) => q.commands ?? [])];
          if (cmds.length > 0) this.attached = [...cmds, ...this.attached];
        });
        void this.refreshState();
        break;
    }
  }

  private dropLastUser() {
    for (let i = this.items.length - 1; i >= 0; i--) {
      if (this.items[i].kind === "user") {
        this.items.splice(i, 1);
        return;
      }
    }
  }

  private dropIfEmpty(a: Extract<Item, { kind: "assistant" }>) {
    if (!a.text && !a.thinking && !a.cancelled) {
      const i = this.items.indexOf(a);
      if (i >= 0) this.items.splice(i, 1);
    }
  }
}

export const store = new Store();

/** Returns text that was sent as a message in the form that sends it again
 * as one: a leading "/" or ":" command is escaped by doubling it. */
export function escapeForInput(text: string): string {
  if (text.startsWith("/")) return "/" + text;
  if (text.startsWith("::") || /^:\p{L}/u.test(text)) return ":" + text;
  return text;
}

// endThinking records that an assistant message's thinking ended now, if
// it was going.
function endThinking(it: Extract<Item, { kind: "assistant" }>) {
  if (it.thinkStart && !it.thinkEnd) it.thinkEnd = Date.now();
}

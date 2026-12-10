# Rho: Design Spec

*A minimal-core, richly presented coding agent harness, written in Go.*

Status: living document, kept in step with the code · License: MIT

---

## 1. Principles

1. **Small core, small concepts.** The harness has few moving parts: an agent loop, a few built-in tools, a session tree, compaction, context files. Everything else is a file, an extension, or a patch to your own copy.
2. **Rich, beautiful UX.** Minimal does not mean bare. Diffs, syntax highlighting, markdown, themes and smooth streaming are first-class. Presentation lives in the frontend, never in the core.
3. **No runtime dependencies.** One static Go binary. No Node, Bun, Deno or Python required, neither for the harness nor for Go extensions.
4. **Transparent context.** The user can always see what goes into the model: system prompt, context files, skills, compaction summaries.
5. **Cheap features are fine; expensive ones must earn their place.**
6. **Public tool, personal first.** Built for daily personal use, but documented and stable enough for others (versioned extension protocol, clear config, MIT license).

## 2. Goals and non-goals

### Goals (v1)
- Interactive TUI (Bubble Tea) with a polished, rich experience.
- Headless mode for scripting and tests.
- Multiple providers, including local models via OpenAI-compatible servers.
- Session tree: continue, resume, rewind (conversation only), fork, side conversations.
- Automatic compaction.
- AGENTS.md / SYSTEM.md context, skills, prompt templates.
- Out-of-process extensions with a built-in Go interpreter host (Yaegi).
- macOS and Linux fully supported; Windows as beta (Git Bash required).

### Non-goals (v1)
- MCP, sub-agents, plan mode, permission rules beyond the approval prompts of §5, built-in to-dos, background bash. (All possible later as extensions.)
- Subscription / OAuth logins. API keys only.
- Sandboxing. Security parity with pi: Rho runs with the user's permissions (see §13).
- Filesystem rewind. Rewind only ever affects the conversation.
- In-process extensions. Deep customization = editing your copy of Rho.
- A GUI inside the `rho` binary. The GUI is a separate `rho-gui` binary with its own downloads (see §18).

## 3. Architecture

```
            ┌──────────────┐   ┌──────────────┐   ┌──────────────┐
 frontends  │  TUI (Bubble │   │  Headless    │   │  GUI (Wails) │
            │  Tea)        │   │  (print/json)│   │              │
            └──────┬───────┘   └──────┬───────┘   └──────┬───────┘
                   │      Go event interface (in-process) │
            ┌──────┴──────────────────┴──────────────────┴───────┐
 core       │  agent loop · tools · session tree · compaction ·  │
 (library)  │  context builder · provider registry · ext manager │
            └──────┬───────────────────────────────┬─────────────┘
                   │                               │ JSON-RPC over stdio
            ┌──────┴───────┐               ┌───────┴──────────────┐
            │  providers   │               │  extension processes │
            │  (HTTP/SSE)  │               │  (Yaegi host or any  │
            └──────────────┘               │   executable)        │
                                           └──────────────────────┘
```

- The **core is a Go library** with no UI code. Frontends consume a typed **event stream** and call a small **command API** (send message, steer, follow-up, cancel, switch model, checkout entry, etc.).
- The TUI and the GUI both use this Go interface directly (Wails is Go, so no RPC needed).
- **JSON-RPC is used only** for extensions and the optional RPC mode (§11).
- Transport inside the extension manager is an interface, so an in-memory transport could be added later without protocol changes.

### Package layout

```
cmd/rho/            main, flag parsing, subcommands (`rho update`, `rho init`, `rho key`, `rho docs`, `rho export`, `rho ext-host`)
core/app/           wires config, sessions, providers, tools, extensions and the agent
core/agent/         agent loop, turn state, steering/follow-up queue, branching
core/tools/         read, write, edit, bash, grep, find, ls (+ platform files)
core/session/       JSONL tree store, context assembly, checkout
core/compact/       compaction policy + summarizer
core/prompt/        system prompt, AGENTS.md, SYSTEM.md, skills, prompt templates
core/docs/          the built-in docs and skills: rho docs, and the installed copy for the model
core/manual/        the docs as pages: written guides plus pages generated from the running Rho (/docs, rho docs)
rpcmode/            rho --mode rpc: JSON-RPC on stdio for other programs (a frontend, like headless/)
core/provider/      neutral message types; fake/ (tests), registry/
core/provider/replay/        replays recorded responses with injected faults (tests)
core/provider/openaicompat/  Chat Completions and Responses API adapters
core/provider/anthropic/     Anthropic Messages API adapter
core/provider/streamutil/    stall watchdog, retry-after, debug log shared by the adapters
core/provider/xmltools/      XML tool calling for models without native tool calls
core/provider/ratelimit/     requests/tokens per minute limits
core/ext/           extension manager, protocol, trust store; rpc/ (JSON-RPC)
core/ext/yaegihost/ Yaegi-based extension host + `rho` symbol package
core/config/        config loading, merging, validation
core/secret/        API keys in the system keychain
core/yamlfile/      YAML decoding (with defined and unknown keys), comment-keeping edits, JSONC conversion
core/events/        event types shared by frontends
core/theme/         color themes (built-in and user), shared by the frontends and the export
core/update/        release checks and self-update (§19)
tui/                Bubble Tea app, components, themes, diff renderer
headless/           print and JSON modes
gui/                separate Go module: Wails GUI (`rho-gui`), see §18
gui/bridge/         connects the core to the GUI frontend
gui/frontend/       Svelte + TypeScript web frontend
integration/        cross-cutting tests: config, providers, agent, tools and session files together
```

Clean package seams keep personal patches small and easy to rebase.

## 4. Agent loop

- A **turn** = user message → model streams → zero or more tool calls → tool results → model continues → until the model stops calling tools.
- Tool calls within one assistant message run **in order**, except that consecutive calls to concurrent tools run **in parallel** (at most 8 at once). Concurrent tools are read-only built-ins that keep no state: `read`, `grep`, `find` and `ls`. Anything that writes, `bash`, and extension tools run alone, so diffs stay predictable and an extension never handles two calls at once. Results are saved in call order whatever order they finish in; each card finishes as soon as its call does. `before_tool_call` and `after_tool_call` hooks are serialized.
- **Steering message:** sent while the agent is working. Interrupts after the current tool finishes; remaining queued tool calls are skipped with a "skipped by user" result; the steering message is injected and the loop continues.
- **Follow-up message:** queued; delivered when the agent finishes the turn.
- **Cancel (Esc / Ctrl+C):** aborts the stream or kills the running tool (process tree), records a cancelled result, returns control to the user.
- **Unanswered prompt:** if a turn is cancelled or fails before anything is saved after its prompt (e.g. the server is unreachable), the conversation moves back to before the prompt with a `checkout` (the prompt stays in the file on its own branch) and `turn_end` carries the prompt text in `unanswered`. The TUI and GUI drop it from the transcript and put it back in the editor, so sending it again, edited or not, replaces it instead of stacking a second copy. Once anything was saved (partial text, thinking, a tool result), the prompt stays and the next message follows it.
- **Unsent messages:** steering and follow-up messages still queued when a turn ends (cancelled or failed) go back into the TUI's editor or the GUI's composer, after an unanswered prompt and before what is already typed there, joined with blank lines. Nothing typed is dropped. A rewound message goes in the same way.
- Errors from providers are surfaced as events; transient errors (429, 5xx, network) retry with backoff (configurable, default 3 attempts). The backoff (2s doubling, at most 30s, with up to 20% jitter) is stretched to a server's `Retry-After`; a server asking for more than 2 minutes is not retried. Errors a server reports inside a stream (an `error` chunk, or a Responses `response.failed` or `error` event) are classified the same way from their code, type and message.
- A stream that ends cleanly without a finish reason (Chat Completions) or a final event (Responses) was cut off and counts as a transient error, as does one that sends no data for `stream_idle_timeout` seconds (default 300).
- Context overflow error from provider → compact and retry once (see §8).

## 5. Tools

Seven built-in tools. Four are offered by default, matching pi: `read`, `write`, `edit` and `bash`. The read-only search tools `grep`, `find` and `ls` are offered when `bash` is not (see Tool selection). Each tool returns a model-facing result plus structured **display data** for the frontend (e.g., a diff).

### read
- Params: `path`, optional `offset` (line), `limit` (lines).
- Text files: returns the lines as they are, numbered only when `offset` or `limit` is given (line numbers cost about half again as many tokens on code with some tokenizers, and most reads are of whole files); default limit 2000 lines; truncation noted in result.
- Images (png/jpg/gif/webp): returned as image content if the model supports images, otherwise an error message.
- Binary files: refuse with a short description (size, type).

### write
- Params: `path`, `content`. Creates parent directories.
- Display data: diff against previous content (or "new file").
- Writes atomically (temp file + rename) where possible.

### edit
- Params: `path`, `edits: [{old_text, new_text}]`.
- Each `old_text` must match **exactly once**; otherwise fail with a helpful message (0 matches / N matches, with nearby context).
- When `old_text` does not match exactly, it is matched again with spaces and tabs at the ends of lines ignored, on both sides; it is applied if that matches exactly once. Models often get trailing whitespace wrong, and it never changes what the text means.
- When nothing matches, the message names the first line of `old_text` that differs from the file where it was meant to match (both quoted, so whitespace shows), and gives the file's text there without line numbers, to copy from.
- **Line endings:** match against LF-normalized text; write back preserving the file's original line ending style (LF or CRLF) and trailing newline state.
- Display data: unified diff with intraline (word-level) changes.

### bash
- Params: `command`, optional `timeout` (seconds, default 120, configurable max).
- Runs in the session working directory with the user's environment.
- Output: combined stdout/stderr, streamed to the frontend live.
- Truncation: model receives the **last** 2000 lines / 50 KB (whichever is smaller); full output saved to a temp file whose path is included in the result.
- Cancellation/timeout kills the **whole process tree** (Unix: process group; Windows: Job Object).
- Exit code included in result.

### grep, find, ls
Read-only, written in Go so they behave the same on every platform and need no external programs.
- **What they search:** `grep` and `find` walk the tree in path order and skip `.git` (and `.hg`, `.svn`), paths matched by `.gitignore` and `.ignore` files from the repository root down, and `.git/info/exclude`. Hidden files are included. Symbolic links are never followed. Ignore rules are matched with go-git's gitignore package, globs with doublestar.
- `grep`: params `pattern` (RE2 regular expression), optional `path` (a file or directory), `glob`, `ignore_case`, `literal`, `context` (lines, at most 10), `limit` (matching lines, default 100). Prints `path:line:text`, with `path-line-text` for context lines and `--` between groups. Skips binary files (a NUL byte or invalid UTF-8 in the first 8000 bytes). Lines are cut to 500 characters around the match. Output stops at the limit or 50 KB with a note.
- `find`: params `pattern` (glob), optional `path`, `limit` (default 1000). The glob is matched against paths relative to `path`; a glob without a slash matches names at any depth, as in rg and fd. Directories are listed too, ending in `/`.
- `ls`: params optional `path`, `limit` (default 500). One entry per line, sorted, directories ending in `/` and symbolic links in `@`; nothing is skipped.
- Paths in results are relative to the working directory when inside it.

### Tool selection
- `tools.enabled` lists the built-in tools to offer (default `read`, `write`, `edit`, `bash`); `--tools a,b` replaces it for one run (`rho`, `rho -p` and `rho-gui`). An unknown name is an error at start.
- `tools.disabled` lists tools never to offer, built-in or from extensions, by name. It wins over `tools.enabled` and `--tools`. The extension keeps running (its hooks and commands still work), and `/extensions` marks the tool as disabled. A name that matches no built-in tool and no loaded extension tool gets a warning at start and on `/reload`, since it is usually a typo.
- When `bash` is not offered, `grep`, `find` and `ls` are added unless disabled, so a read-only setup can still search.
- An extension tool may not take the name of a built-in tool that is offered (it is ignored with a warning), with one exception: it replaces a search tool that was only added because `bash` is off, with a notice. A search tool listed in `tools.enabled` or `--tools` stays built-in.
- The built-in system prompt's tool guidelines follow the tools offered. With both `read` and `bash`, they tell the model to look at files with `read` rather than `cat`, `sed` or `head`: in tests on a small local model, this cut the steps a coding task took by about a third.

### Read-only tool set
Used in side conversations (§7.5): the read-only tools offered, plus the read-only built-ins (`read`, `grep`, `find`, `ls`) that are not disabled, even when the main conversation does not offer them. **No bash**, since no shell command can be guaranteed read-only.

### Path handling
- All tools accept absolute or cwd-relative paths.
- On Windows, accept both `C:\x\y` and Git Bash style `/c/x/y`; normalize internally.

### Approval

Before a tool call runs, after the `before_tool_call` hooks (so on the arguments it will run with), the agent classes it and may ask the user (`core/agent/approval.go`; the design and its reasons are in `docs/approval.md` in the repository):

| Class | Calls | `off` | `auto` (default) | `strict` |
|---|---|---|---|---|
| `read` | read-only tools: `read`, `grep`, `find`, `ls`, extension tools declaring `read_only` | run | run | ask |
| `edit_inside` | `edit`, `write` inside the project root | run | run | ask |
| `edit_outside` | `edit`, `write` outside it, after resolving `..` and symbolic links (a new file by its nearest existing parent) | run | ask | ask |
| `bash` | every `bash` call; commands are never matched against patterns, since any command, even `go test`, can run code the model wrote | run | ask | ask |
| `other` | extension tools not declaring `read_only`, unless in `approval.allow_tools` | run | ask | ask |

- **Asking:** the agent emits `approval_request` (class, tool, command or path, arguments) and calls its `Approver` (the TUI and GUI set one), one prompt at a time, with no timeout. `approval_end` gives the decision. Answers: yes; yes for the session (the class, or for `other` the one tool, in memory only and cleared on `SetSession`, so never in the session file); no, which gives the model "Declined by the user" and ends the turn, skipping the response's remaining calls (a queued steering message still goes to the model); no with a reason, which gives the model the reason and goes on. A dismissed prompt counts as no. A steering message closes an open prompt: the call does not run and the message goes to the model. Cancelling the turn cancels the prompt.
- **No one to ask:** with `Options.Approval` `allow` (headless and RPC by default) nothing asks; with `deny`, or with no `Approver`, a call that would ask gets "Declined: this call needs the user's approval, and no one can answer here." and the turn goes on.
- **Record:** the tool result entry's `approval` field, also in `tool_end`: `policy` (the mode did not ask), `user`, `session`, `config` (`approval.allow_tools`), `declined` or `declined_headless`; empty when approval is off or set to allow.
- **Config:** `approval.mode` and `approval.allow_tools`. A project config may raise the mode (`off` < `auto` < `strict`), never lower it (a warning says so), and may not set `allow_tools`.
- **Prompts:** the TUI and GUI show an approval card, bordered in the theme's warning color: the question; for `edit` and `write`, the path and the diff the call would make, computed by the tool's `Preview` without writing (`tools.Previewer`; when the call would fail, the card says why instead); for `bash`, the highlighted command; otherwise the arguments. Then the four answers as a list, No first: there are no one-key answers, so a stray key cannot approve. The selection starts on No, the arrow keys move it, Enter confirms it and Esc is No; in the GUI the answers are also buttons. The request carries the preview as `display` and `preview_error`.

## 6. Providers

### Neutral message format
Stored in sessions and used internally:

```
Message  { role: user | assistant | tool_result, content: []Block, meta }
Block    = Text{text}
         | Thinking{text, provider, opaque}               // opaque = signatures etc.
         | Image{mime, data|path}
         | ToolCall{id, name, args, provider, opaque}     // opaque = e.g. Gemini thought signature
         | ToolResult{call_id, content []Block, is_error}
```

`opaque` holds provider-specific data that must be sent back verbatim to the provider that produced it. For example, Gemini 3 and 4 attach a thought signature to function calls, and requests fail if it is not returned within the current turn. It is stored in the session log but never interpreted by the core.

### v1 providers
- **OpenAI-compatible** (Chat Completions) with configurable `base_url`: covers OpenAI itself, llama.cpp `llama-server`, Ollama, LM Studio, vLLM, OpenRouter, Google Gemini's OpenAI-compatible endpoint and similar.
  - Gemini needs tool call thought signatures preserved (`ToolCall.opaque`). Its thought summaries must be requested explicitly (`include_thoughts`), which Rho does not do yet.
- **OpenAI Responses API** (provider `type = "openai-responses"`): stateless (`store=false`), with encrypted reasoning items kept in the session as `Thinking.opaque`.
- **Anthropic** (Messages API, provider `type = "anthropic"`; built in as `anthropic` with `ANTHROPIC_API_KEY`): the official Go SDK, used with only the configured key (never credentials it would find in the environment or a claude.ai sign-in, which third-party tools may not use). `base_url` is the API root without `/v1`, so llama.cpp's `llama-server`, which also serves `/v1/messages`, works too.
  - Thinking blocks keep their `signature` (or a redacted block's data) in `Thinking.opaque` and go back unchanged, in order, to the provider that produced them. On current Claude models a thinking block is bound to everything before it; when that changed (compaction keeps recent turns after a summary, or `/reload` rebuilt the system prompt), requests set `block_binding.prefix_mismatch_behavior = "drop_block"` (beta `thinking-binding-controls-2026-08-01`) so the API drops those blocks instead of failing the request.
  - `supports_thinking` turns on adaptive thinking with summarized display; `reasoning_effort` is sent as `output_config.effort`. Prompt caching marks the system prompt and the newest message (5-minute cache).
  - Tool results and the user message after them form one user turn. A `refusal` stop is reported as an error.
- Native Google Gemini API: later, only if the OpenAI-compatible endpoint proves lossy.

### XML tool calling
For models or gateways without native tool calls, `tool_format = "xml"` (on a provider or a model) wraps the adapter:
- Tool definitions and calling instructions are added to the system prompt; no `tools` field is sent. The instructions open by saying the tools are connected and run on the user's machine although they are described as text, and that other tools offered to the model (some gateways add their own function declarations) are not for files, commands or searching the project: models otherwise assumed the text tools were not wired up. `system_prompt_in = "user"` moves the system prompt into the first user message for gateways that drop system messages. `history_in = "user"` writes the turns before the last user message as a transcript (`<conversation>` with `<user>` and `<assistant>` turns, thinking left out, images kept in place) at the start of that message, for gateways that read only the last message; copies of the `<assistant>` tags in replies are removed.
- The model writes `<tool_call name="...">` blocks with raw (unescaped) values. They are parsed from the stream into ordinary tool calls, so sessions, hooks and the TUI are unaffected, and switching between native and XML models mid-session works.
- Earlier calls and results are replayed as XML text; consecutive user messages are merged.
- A stop sequence (`<tool_result`) ends the response before the model invents a result; if it starts one anyway, the stream is cut there.
- The parser also accepts common fallbacks: child tags, JSON bodies, CDATA, and calls written as ` ```tool_call ` fences. `decode_entities` handles models that XML-escape values.
- Calls that cannot be parsed are answered with an error result showing what was received, so the model can retry.

### Rate limits and debugging
- `prompt_cache_key` on an `openai-compat` or `openai-responses` provider (off by default) sends `rho-` and the first 32 hex digits of the SHA-256 of the session id as `prompt_cache_key` with every request of the session, so servers that honor it route the session's requests to the same cache. The id itself is not sent. Servers that do not know the field usually ignore it; turn it off for one that rejects it.
- `requests_per_minute` and `tokens_per_minute` on a provider make requests wait (with a status-bar countdown) until they fit a rolling 60-second window. A 429 is retried up to 5 times with waits sized to the window before the agent's own retry sees it; quota errors are not retried.
- `debug_log` on a provider appends one JSON line per request with the exact payload and the response.

Implementation preference: use the **official Go SDKs** (or a widely used, well-maintained client library) per provider. Hand-written HTTP + SSE clients only where no good library exists.

### Models config
Models are listed under their provider (`providers.NAME.models`). Per model: `id` (unique across providers), `name`, `context_window`, `max_output`, `supports_images`, `supports_thinking`, `reasoning_effort` (`low`, `medium`, `high`; `xhigh` and `max` on Anthropic), `thinking_budget` (a cap on the reply's thinking tokens, sent as `thinking_budget_tokens` for llama.cpp; openai-compat only, an error on other providers), `compaction_reserve` and `compaction_keep_recent` (replace the global compaction values for the model, §8), optional pricing (for cost display), and the XML tool options (`tool_format`, `system_prompt_in`, `history_in`, `decode_entities`, `stop_sequences`), which default to the provider's. Local servers often don't report context size, so it's always configurable. `default_model` picks the model for new sessions; without it, the first model of the first provider by name.

### Mid-session switching
- `/model` switches the model for subsequent requests; recorded as a `model_change` entry.
- A session also records the model it starts on: before a turn saves its prompt, a `model_change` is appended when the conversation does not name the model the turn runs on yet (a new session, `--model` on one, or a session whose model is no longer configured). Reopening a session (`-c`, `-r`, `--session`, `/resume`, a tree checkout) uses the model of the last `model_change` on the path, so a later change of `default_model` does not move it; sessions written before this fall back to the model of the last reply on the path, and sessions naming no model use the current one. An explicit `--model` wins and is recorded. When the session's model is no longer configured, the current one is kept with a warning, and the next turn records it.
- When switching across providers, opaque data from another provider (on `Thinking` and `ToolCall` blocks) is dropped from the outgoing request (kept in the log). If the target provider requires it (e.g., Gemini signatures on tool calls in the current turn), the adapter substitutes that provider's documented placeholder.

### Local models notes (document for users)
- llama.cpp needs `--jinja` for tool calling.
- Tool-calling quality varies a lot by model.
- Smaller context windows mean more frequent compaction.

### Auth
API keys only, looked up in this order when a provider is built:
1. `api_key`, a raw key in the config. Allowed, but Rho warns.
2. The variable named by `api_key_env` (e.g., `"api_key_env": "ANTHROPIC_API_KEY"`), when it is set. It comes before the keychain so it can override a stored key (CI, a one-off run).
3. The system keychain entry named by `api_key_keyring`: service `rho`, account as given (e.g., `"api_key_keyring": "anthropic"`). `core/secret` wraps `github.com/zalando/go-keyring`, which needs no CGO: the login Keychain through `/usr/bin/security` on macOS (the key goes over stdin, not the command line), the Secret Service over D-Bus on Linux (GNOME Keyring, KWallet, KeePassXC) and the Credential Manager on Windows. The account is explicit rather than the provider's name, so renaming a provider keeps its key and providers can share one.

`rho key set <account>` stores a key (read from the terminal without echo, or from stdin) and `rho key rm <account>` removes it; keychains can't list their entries, so there is no list. The GUI's provider form stores keys the same way and shows whether one is stored. A project config can't set any of these (§13: provider settings are global only), so a repository can't make Rho read a keychain entry or send a key elsewhere. Where there is no keychain (SSH sessions, servers, containers, CI), the error says to use `api_key_env`. On macOS the item's access list trusts `security`, not Rho, so any process of the user can read it, as with environment variables; a per-app list would need the native API and CGO. Tests replace the keychain with go-keyring's in-memory store (`secret.UseMemory`).

## 7. Sessions

### 7.1 Storage
- Location: `~/.rho/sessions/<encoded-cwd>/<timestamp>_<short-id>.jsonl`.
- **Append-only JSONL.** One entry per line. Never rewritten (except explicit delete). Each entry is synced to disk when written; a failed write is undone as far as possible so the next entry starts on a fresh line.
- **Stored as sent.** `&`, `<` and `>` are written as they are, not as `\u` escapes. Tool call arguments are kept compacted (no insignificant spaces), in memory as in the file, and requests are built from the session, so a turn sends the same bytes live as after the session is reopened and a server's prompt cache still matches across a resume. Older files with escaped arguments are read as they are.
- **Damage from interrupted writes is tolerated.** An incomplete final line (a crash mid-write) is ignored and cut off before the next append; it was never a complete entry. A partial entry joined to the start of a complete one (left by older versions) is dropped, and other unreadable lines are skipped. Only an unreadable header refuses the file. Frontends show what was found as a warning.

### 7.2 Entry schema

Common fields: `id` (short random), `parent` (id; left out on the first entry), `type`, `ts`.

| type | purpose |
|---|---|
| `header` | first line: `version`, `cwd`, `rho_version`, and `forked_from` (source session and entry) for a `/fork`; `ts` is when it was created |
| `message` | a neutral `Message`; a tool result also carries `display` (presentation data such as a diff, never sent to the model) and `approval` (§5) |
| `model_change` | provider/model switch, or the model a conversation starts on (§6, mid-session switching) |
| `compaction` | `summary`, `first_kept` (entry id), token stats |
| `checkout` | moves the current position to `target` (used by rewind / back) |
| `aside_start` | begins a side conversation branching from `parent` |
| `aside_summary` | optional note carried back into the main branch |
| `label` | user bookmark/name for an entry |

### 7.3 Current position
The current leaf is the most recently appended entry, unless a later `checkout` entry moves it. New entries attach to the current leaf, so rewinding then sending a message naturally creates a branch.

### 7.4 Context assembly
Walk from the current leaf to the root. If a `compaction` entry lies on the path, send its summary followed by entries from `first_kept` onward. Side-conversation branches are never on the main path, so they are excluded automatically.

### 7.5 Operations
- **Continue** (`rho -c`): reopen the most recent session for this cwd at its current leaf.
- **Resume** (`rho -r` or `/resume`): pick from a list (title = the most recently set label still in place, else the first user message, or the first one after the last `/clear`; shows date, model, size).
- **Rewind** (`/rewind`): pick an earlier entry; append `checkout`. Conversation only: show a clear banner that files on disk are **not** reverted.
- **Clear** (`/clear`): empty the conversation without opening another session file: append a `checkout` to the start (`target` ""), so the next message starts a new root branch and the earlier messages stay reachable in `/tree`. The model in use, session approval grants and the session cost stay; output attached for the next message (and a shell line still running) is dropped. Nothing is written when the conversation is already empty. Unlike `/new`, the cleared conversation and the new one share a file, and one `/resume` entry.
- **Fork** (`/fork`): create a **new session file** starting from a chosen entry (copies the path), so both sessions continue independently.
- **Tree** (`/tree`): navigate all branches, check out any entry, add labels. A `model_change` with no message above it (the starting model) is not shown.
- **Side conversation** (`/aside`, return with `/back`):
  - Appends `aside_start` from the current main leaf. The side thread sees the full main context but uses the **read-only tool set**.
  - Messages in the side thread never join the main branch.
  - `/back` appends a `checkout` to the main leaf. Optionally the user can carry back a short note (`aside_summary`), written by the user or generated on request.
  - Shares the main conversation's prefix, so it should benefit from prompt caching.
- **Export** (`/export`, `rho export`): the conversation on the current branch as one self-contained HTML page, with thinking, tool calls and their results, diffs and compaction summaries, in the configured theme (with `system`, its light and dark themes, picked by the reader's system). It embeds no fonts, to stay small: monospace text uses JetBrains Mono when the reader has it installed, as the GUI does, and the system's monospace font otherwise.

## 8. Compaction

- **Automatic.** Triggered when estimated context tokens exceed `context_window - reserve` (`compaction.reserve`, default 16000 tokens).
- **Per model.** A model's `compaction_reserve` and `compaction_keep_recent` replace `compaction.reserve` and `compaction.keep_recent` while it is in use, so a 32K and a 128K model can share a config.
- Token estimate: last provider-reported usage + rough estimate (chars/4) for newer entries. Thinking that is not sent back (all plain thinking text; only opaque encrypted reasoning is replayed) is left out: when the last response had such thinking, its input tokens are used and the rest of the response is estimated, since its output tokens count the thinking too.
- Process: summarize everything before a cut point, keeping roughly the most recent 20k tokens verbatim (cut at a turn boundary, never inside a tool call/result pair). Append a `compaction` entry.
- The summary is requested at the end of the conversation itself, with the same system prompt and tools, so the provider's prompt cache covers everything except the instruction. If the model calls a tool, returns nothing, or the request overflows, Rho retries once with a plain transcript (long tool results shortened) and shows a notice.
- The summarization prompt can be overridden with `~/.rho/COMPACT.md` (or project `.rho/COMPACT.md`).
- Provider context-overflow error → compact immediately and retry once.
- Output limit: each request sends the model's `max_output`, lowered when the context plus the output would not fit the window: `min(max_output, window - tokens - margin)`, where the margin is `max(4096, half the part counted from characters)`, since characters / 4 undercounts code and tool output. It never goes below 4096 (or `max_output`, if lower); below that the server decides. This only changes requests near the window, so large windows keep their full limit.
- A response cut off at a lowered limit is discarded; Rho compacts and sends the request again, once per turn. This only happens when compaction would leave room for a higher limit (the context is well above what compaction keeps); otherwise, or if compaction has nothing to do, the response is kept with the usual cut-off warning.
- **Idle compaction** (`idle_compaction` on a provider, off by default): after a turn, when the conversation sits idle until shortly before the provider's prompt cache expires, Rho compacts it while the cache is still warm, so the summary request reads the context from the cache and the next turn writes only the shorter context instead of the whole one. The timer runs from when the turn's last request was sent, since the cache lifetime (`cache_ttl`, default 300 seconds, Anthropic's default cache) counts from there, and fires 30 seconds before it ends. It skips contexts below `idle_compaction_min_tokens` (default 50,000; below about 40k with the default `keep_recent`, writing the context to the cache again costs less than compacting) and side conversations. Its `compaction_start` has reason `idle`. A message sent meanwhile cancels it (`compaction_end` error `cancelled`) and is sent at once: the summary request has already read the cache, which renews it. While it runs the agent does not count as busy, so frontends send messages as prompts, not steering. A session or model switch also cancels it, and it is never scheduled once the frontend shuts down. It is independent of `compaction.auto`.
- `/compact` manual command: allowed (cheap), even though automatic is the default. `compaction.auto = false` turns automatic compaction off; a request the server rejects as too long is still compacted and retried.
- The original entries stay in the log; compaction only changes what is sent.

## 9. Context: AGENTS.md, SYSTEM.md, skills, templates

- **AGENTS.md:** load `~/.rho/AGENTS.md`, then every `AGENTS.md` from the repo root (or filesystem root) down to cwd. Concatenate in that order, each file in a `<project_instructions path="...">` tag inside one `<project_context>` tag (tags rather than headings, since the files have headings of their own).
- **SYSTEM.md:** `.rho/SYSTEM.md` or `~/.rho/SYSTEM.md` replaces the built-in system prompt; `APPEND_SYSTEM.md` appends to it.
- **Built-in system prompt:** short (target under 1,000 tokens): role, tools, cwd, date, platform/shell notes.
- **Skills:** Agent Skills format (`SKILL.md` with `name` and `description` frontmatter). Discovered from `~/.rho/skills/` and `.rho/skills/`, after Rho's built-in skills (global and project skills with the same name replace them). Only names, descriptions and paths go into the system prompt; the model reads a skill on demand with `read`.
- **Built-in docs (self-extension):** the user docs (`commands.md`, `configuration.md`, `extensions.md`, `rpc.md`, this spec, `gui.md`), the examples and the built-in skills are embedded in the binary (`embed.go`). `rho docs [topic or file]` prints them (several words are one topic, as in `rho docs config example`). At start Rho installs them in `~/.rho/docs/<content hash>/` (guides at the top, skills as `skills/<name>/SKILL.md`, examples under `examples/`) and removes older copies. The built-in `rho-extensions` skill tells the model where they are, so a model inside Rho can read the guide and examples and write an extension in one session, and the built-in `rho-usage` skill points it to `rho docs` for questions about using Rho (§10, Docs).
- **Prompt templates:** markdown files in `~/.rho/prompts/` and `.rho/prompts/` become slash commands (`/name args…`), with `$ARGS` / `$1…` substitution.
- `/context` command shows exactly what was loaded and its token cost.
- **When the system prompt is built:** on the first request, then kept, keyed by the offered tools and whether it is a side conversation. Rereading the files on every request would change the request prefix whenever the model edits `AGENTS.md` or the date rolls over, voiding the provider's prompt cache and dropping earlier thinking blocks. It is rebuilt, rereading every file above, when the prefix changes anyway: after compaction, on a model or session switch, when the tool set changes (extensions reload), and on `/reload`.
- **Prompt files from the command line:** `--system-file <file>` replaces the system prompt (and any `SYSTEM.md`); `--append-system-file <file>` (repeatable in `rho`) is added after the `APPEND_SYSTEM.md` files. Both are read when the system prompt is built, like the files above, and a file that cannot be read is an error at start.
- **Ignoring the project:** `--no-project-context` ignores every Rho file the project provides: its `.rho/` directory (config, `SYSTEM.md`, `APPEND_SYSTEM.md`, `COMPACT.md`, skills, prompts, extensions) and its `AGENTS.md` files. The global files in `~/.rho` still load. It is meant for untrusted checkouts, such as reviewing a pull request, together with `--tools` and `RHO_HOME`.

## 10. TUI

Built with Bubble Tea, Bubbles, Lip Gloss, Glamour (markdown) and Chroma (syntax highlighting).

### Layout
- Full-screen: scrollable transcript, input editor at the bottom, status bar.
- Status bar: model, context usage (% and tokens), prompt cache use, session cost, cwd/branch, current position (main vs aside). Cache use (`cache 94% (243/259)`) is the share of the session's input tokens read from the provider's cache, then the requests that read from it out of all requests. It is counted from the usage of every request (compaction summaries too) and rebuilt from the session's messages when a session is opened, and it is shown only once the provider has reported cache reads or writes.
- Built-in transcript search (Ctrl+F) and copying by mouse selection and `/copy` (to make up for leaving terminal scrollback).

### Rendering
- **Markdown:** Glamour, themed. While streaming, render completed blocks once and only re-render the in-progress tail, to avoid re-rendering the whole message per token.
- **Streaming:** batch updates to the frame rate (no per-token redraws).
- **Code:** Chroma highlighting in code blocks, `read` results and diffs.
- **Diffs (edit/write):** unified diff with line numbers, syntax highlighting and word-level intraline changes. Side-by-side when the terminal is wide enough (threshold configurable). Collapsible.
- **Tool calls:** compact cards (tool, args summary, status, duration). Collapsed by default with a one-line preview; expand to see full output. Bash output streams live.
- **Thinking:** shown dimmed and collapsible; toggle to hide.
- **Errors and banners:** clearly styled (e.g., rewind "files not reverted" notice).
- **Themes:** one theme set shared by the TUI, the GUI and the HTML export (`core/theme`): 17 built-in themes from public, documented palettes (Gruvbox, GitHub, Catppuccin, Tokyo Night, Rosé Pine, Solarized and Kanagawa in dark and light, plus Dracula, Nord and One Dark), each paired with its Chroma style. `theme = "system"` (the default) picks `theme_dark` or `theme_light` to match the terminal's background (the TUI asks once at start) or the system (GUI, export). The TUI paints the terminal's background in the theme's color, as Vim does, and restores it on exit. `/theme` previews each theme as the cursor moves; Enter saves, Esc restores. Markdown headings, links and inline code take the theme's colors; user themes are YAML files over a `base` theme, with unset roles derived from the main colors; respect terminal color capabilities.
- Images: later, via Kitty/iTerm2 graphics protocols where supported.

### Input
- Multi-line editor, history, paste handling.
- Completion for slash commands (`/`), colon commands (`:`) (fuzzy matched, names starting with what was typed first), `@file` paths (inserts a file reference, whose contents are attached) and plain paths starting with `./` or `../` (inserted as typed). Paths are matched fuzzily against the tree below the directory that the leading `./` and `../` elements name (the working directory when there are none), as the find tool walks it (breadth first, ignored paths left out, at most 20000 paths or 150 ms, the walk reused for 5 seconds): paths starting with what was typed first, then names starting with it, both shallowest first with directories first, then fuzzy matches. Typing a directory narrows the search to it; hidden entries appear once a `.` starts a path element. An absolute path, or one that matches nothing else (inside an ignored directory), lists the entries of its directory.
- **Prefixes:** a line starting with `/` is a slash command (a built-in command, prompt template or extension command), `:name` runs a colon command (a shell line saved under a name, below) and `!` with a space is a shell line; each counts only at the start of the input. `//` and `::` send the rest as a message.
- **Shell lines:** `! ` at the start of the input (typed, pasted or recalled) switches to shell mode: the prefix leaves the input, which takes the warning color and a label saying the output goes to the model. Enter runs the line in the user's shell (as `/shell` finds it) without a terminal, through the `bash` tool's runner (`bash.timeout`, output cut the same way, process tree killed on cancel), with `RHO_SHELL=1`, into a card in the transcript (`core/app.RunCommandLine`). It starts no turn: the output is attached to the next message the user sends, prompt, steering or follow-up, as a `<command line="..." exit="N">` text block after the text (as `@file` contents are), and listed above the input until then; a prompt template counts as a message. Ctrl+X removes the last one, and a command stopped with Esc is not attached. Opening another session file (`SessionChanged` with another path: `/new`, `/resume`, `/fork`) or `/clear` drops the attachments, and a line still running then is not attached; rewind, the tree and side conversations keep them. Attachments of a prompt that got no reply, and of unsent queued messages, come back with their text. Transcripts and the export show the block as a card before the message. One line runs at a time. Esc stops a running line, then leaves shell mode (or turns a `:` line into a message), then cancels the turn; Backspace in an empty shell line leaves the mode. No approval or tool hooks apply. History keeps lines with their prefix, and Up and Down in a shell or `:` line visit only lines of that kind.
- Mouse: the wheel scrolls; dragging selects transcript or input text and copies it on release (OSC 52, to both the clipboard and the primary selection); in the input, a click moves the cursor and typing or deleting replaces the selection. On by default; `tui.mouse_select = false` leaves selection to the terminal. Shift+drag always uses the terminal's selection.
- Keys: Enter send · Shift+Enter / Alt+Enter / Ctrl+J newline · Esc cancel · Ctrl+C cancel/clear/quit (twice) · Ctrl+G edit the input in `$VISUAL` or `$EDITOR` (else `vi`, or `notepad` on Windows; editors with arguments such as `code --wait` work; the text comes back unsent, and an empty file or a failed editor leaves the input as it was) · Ctrl+D quit on empty input · Ctrl+O expand or collapse tool output · Ctrl+T show thinking · Ctrl+F search · Ctrl+X remove the last attached output · while busy: Enter steers, Alt+Enter queues a follow-up. `/keybindings` lists them all.
- Each turn ends with a note of how long it took ("turn took 1m23s", or "cancelled after 5s"). It is shown live only, not saved in the session.
- Closing the terminal (SIGHUP) or SIGTERM quits as `/quit` does: the turn and any running command are cancelled, a `/shell` shell is hung up and the session is saved.

### Commands
`/model` · `/new` · `/clear` · `/resume` · `/rewind` · `/fork` · `/tree` · `/aside` · `/back` · `/compact` · `/context` · `/label` · `/copy` · `/export` · `/extensions` · `/reload` · `/shell` · `/theme` · `/config` · `/keybindings` · `/docs` · `/quit`, plus prompt templates and extension commands, and the user's colon commands (`:name`).

**Shell:** `/shell` suspends the TUI and runs an interactive shell in the working directory, as Ctrl+G does for the editor; exiting the shell returns to Rho. `/shell COMMAND` runs one command line in that shell (`-c`) instead, then waits for a key so its output can be read. It is `$SHELL`, else `/bin/zsh` on macOS and `/bin/sh` elsewhere, and Git Bash on Windows (found as for the bash tool; `$SHELL` is not used there). The shell gets `RHO_SHELL=1`, so a prompt can show that it runs inside Rho. A running turn goes on meanwhile and shows on return; an approval it asks for waits until then. The shell does not outlive Rho: SIGHUP and SIGTERM hang it up before Rho quits, and on Linux it gets SIGHUP when Rho dies without cleaning up (SIGKILL, a crash). On macOS that last case is not covered, and on Windows the shell is killed only when Rho quits normally.

**Colon commands:** `tui.commands` (global config only, edited in the file) adds colon commands (`:name`), shell lines saved under a name that run a program the same way, so a terminal tool can stand in for a viewer Rho would otherwise need: `"diff": {"run": "git diff $ARGS | bat", "description": "show the diff"}` gives `:diff`. The line runs in the user's shell, so it uses that shell's syntax. `$ARGS`, `$1…` and `${1}…` are replaced by the arguments as typed, quotes included, so the shell parses them; without placeholders the arguments go at the end. Rho waits for a key after the program exits unless `"pause": false` (for interactive programs such as `tig`). A name starts with a letter and has no spaces; others, and commands without `run`, get a warning at start and are ignored. Their own prefix keeps them apart from slash commands, so no name clashes with a built-in command. While the input is a `:` line naming a command (or the start of one), the input box takes the theme's tool color; `:word` naming no command is an error and is not sent. Nothing a command does goes into the session.

**Export:** `/export [file]` (TUI and GUI) and `rho export [session file] [-o file]` save the conversation on the current path as one self-contained HTML page (default `rho-<session>.html` in the working directory): messages rendered from Markdown with goldmark, thinking and tool calls collapsed, edits as diffs, tool results cut at 20,000 characters, compaction summaries. Raw HTML in messages is escaped, so the page runs nothing a model wrote. It follows the system's light or dark scheme.

In the TUI, `/config` lists the settings that can change while Rho runs (`default_model`, `reasoning_effort` for the current model, `theme`, `theme_dark`, `theme_light`, `tui.show_thinking`, `tui.mouse_select`, `tui.side_by_side_width`, `compaction.auto`, `compaction.reserve`, `compaction.keep_recent`, `approval.mode`, `max_retries`, `bash.timeout`, `bash.max_timeout`, `update_check`). Up/Down select, Enter moves the selected setting to its next value; `/config KEY VALUE` sets any value. Changes apply at once and are saved to the global config by editing just that key (per-model settings in the model's entry under its provider), so comments are kept; the file is formatted as it is saved.

### Docs
Rho's manual is browsable inside the app, so learning a command, a setting or what an extension adds needs no browser or source tree.

- **Pages.** `core/manual` builds the manual as a list of markdown pages, with no UI code; the TUI, the GUI and `rho docs` show the same pages. Written pages come from the built-in docs (`docs/commands.md`, `configuration.md`, `extensions.md`, `gui.md`, `rpc.md`, this spec), and the **Example config** page after the configuration guide shows `examples/config.yml` in a code block (`rho docs config example` prints the file itself). Generated pages describe the running Rho:
  - **Overview** (the first page): the frontend's main keys and prefixes, every command available here with its one-line description, and the list of pages.
  - **Commands:** a table of the commands available here, the written section of each built-in command (`docs/commands.md`), then the prompt templates (with their files), extension commands (with their extension) and the user's colon commands (with their command lines).
  - **Keys:** the frontend's key bindings (`/keybindings` opens it in the TUI).
  - **Settings:** every config key from `core/config/schema.go` (top-level, provider and model keys), with its description, kind, choices, default, the value in effect and the file that sets it, and the paths of both config files.
  - **Models:** the providers (type, base URL, where the API key comes from, never the key or header values) and models (context window, output limit, capabilities, pricing), with the current and default model.
  - **Tools:** the tools offered (built-in or from which extension, read-only or not, description), then the built-in tools not offered (such as `grep`, `find` and `ls` by default) with their descriptions and how to offer them, `tools.disabled` and the approval mode.
  - **Context:** the `SYSTEM.md`, `APPEND_SYSTEM.md` and `AGENTS.md` files in effect, the skills and the prompt templates, with their paths (`/context` gives token counts).
  - **Your extensions:** each extension found, with its status, path, tools, commands, hooks and error.
- **Topics.** `/docs TOPIC` (and `rho docs TOPIC`) opens a page by name, title or alias (`config` and `configuration` for the configuration guide, `config example` for the example config, `keybindings` for Keys), else the first heading matching the topic, with or without its slash (`/docs tree` opens the `/tree` section of Commands). An unknown topic gives a notice listing the pages.
- **TUI viewer.** `/docs` opens a full-screen view over the transcript on the Overview page; `/help` is an alias, not listed in completion. The page is rendered with Glamour in the current theme. A list of pages sits on the left when the terminal is at least 100 columns wide. Keys: ↑/↓, PgUp/PgDn, Home/End and the mouse wheel scroll; Tab and Shift+Tab move to the next or previous page; Ctrl+P (or `g`) opens a list of every page and heading, filtered by typing; Ctrl+F (or `/`) searches. Search covers every page as rendered: typing jumps to the first match from the current position, the status line counts the matches across pages, Enter or ↓ goes to the next match and Shift+Enter or ↑ to the previous one, moving to other pages as needed, and matches are highlighted. Esc closes the search, then the viewer, returning to the session as it was (input, scroll position). The manual is built when the viewer opens, so it shows the current state.
- **GUI view.** The same pages in a full-window view like Settings (§18): a sidebar with the pages and the headings of the current one, a search field covering every page (a list of matches with their page and a snippet; picking one scrolls to it and highlights it), the page rendered as the transcript renders markdown, and links between pages. Esc closes it.
- **`rho docs`** lists the pages (generated and written) and the examples, and prints a page as markdown. It reads the config of the current directory but starts no extensions and opens no session, so its Your extensions page only says where extensions are looked for, and Tools lists only the built-in tools.
- **Kept in step.** A test checks that every built-in command of the TUI and the GUI has a `## /name` section in `docs/commands.md` and that every section is a command; the generated pages follow the code.
- **For the model.** The built-in `rho-usage` skill tells the model that `rho docs PAGE` prints these pages, so questions about using or configuring Rho are answered from them.

## 11. Headless mode

- `rho -p "prompt"`: run one turn (with tools), print the final assistant text.
- `rho -p --json "prompt"`: stream core events as JSONL to stdout. The last line is a `result` object: `status` (`done`, `error`, `cancelled`, `blocked` when an extension blocked the prompt, `max_steps`, or `cut_off` when the last response was cut off at the output token limit), `error`, `answer` (the last assistant text; for `cut_off`, the cut-off response's text alone, often empty), `model`, `steps` (model responses), `usage` and `cost` summed over every request of the turn (compaction included), `duration_ns` (how long the turn took, also in `turn_end`), and the `session` file.
- Exit status: 0 when the turn finished, 1 otherwise (error, cancel, blocked prompt, step limit), with the reason on stderr.
- Ctrl-C (SIGINT), SIGTERM (sent by service managers, and on Windows when the console window is closed) and SIGHUP (a Unix terminal was closed) cancel the turn: the result is `cancelled` and what streamed stays in the session. In RPC mode they shut Rho down as `shutdown` does.
- `--max-steps N` stops the turn with an error after N model responses, so a stuck run cannot loop forever. A final answer within the limit is a success.
- Never asks for approval (§5): `--approval allow` (the default) runs every call; `--approval deny` declines each call the approval mode would ask about, with a result telling the model why, and the turn goes on. The same flag applies to RPC mode.
- Works with `-c`, `--session`, `--model`, `--tools`, `--no-extensions`, `--no-project-context`, `--system-file` and `--append-system-file`; `-r` needs the TUI and is an error with `-p`.
- Prompt text piped or redirected into stdin is added after the argument prompt (`rho -p "Review this" < file`), or is the whole prompt without one.
- Used heavily for automated tests.
- **RPC mode** (`rho --mode rpc`): another program drives Rho with JSON-RPC 2.0 on stdin and stdout, newline-delimited as for extensions (it reuses `core/ext/rpc`). Requests: `initialize`, `prompt`, `steer`, `follow_up`, `cancel`, `wait` (the turn result, as in `rho -p --json`), `session/info`, `session/messages`, `session/new`, `set_model`, `set_tools`, `compact`, `shutdown`, and the `exit` notification. Every core event is sent as an `event` notification. Extensions' `ui/` requests are forwarded to the client; a client that cannot answer gets the headless defaults. The protocol is in [rpc.md](rpc.md); it is versioned (`protocol_version` 1) and is the stable way to embed Rho, while `core/app` is not promised to be.

## 12. Extensions

### 12.1 Layers of customization
1. **Files and config:** skills, prompts, AGENTS.md, SYSTEM.md, themes, models.
2. **Extensions:** always a **separate process**, speaking JSON-RPC over stdio.
3. **Editing Rho itself:** for anything deeper.

### 12.2 Kinds
- **Go source extensions** (`*.go` or a directory): run by the built-in host: Rho re-executes itself as `rho ext-host <path>`, which embeds Yaegi. No Go toolchain or other runtime needed.
- **Executable extensions:** any program (compiled Go, Python, TS, Rust…) declared in a small manifest (`rho-extension.yml`: name, command, args). The runtime is the extension's own dependency, never Rho's.

### 12.3 Discovery and trust
- Global: `~/.rho/extensions/`, loaded automatically.
- Project: `.rho/extensions/`, requires **one-time approval**, keyed to a **content hash** of the extension's files. Changes (e.g., after `git pull`) require re-approval.
- Trust store: `~/.rho/trust.json`.

### 12.4 Protocol (JSON-RPC 2.0, newline-delimited, over stdin/stdout)
- **Handshake:** `initialize` with `protocol_version`; extension replies with name, version and registrations. Version mismatch → refuse with a clear message.
- **Registrations:**
  - **Tools:** name, description, JSON Schema params. Rho calls `tool/execute`; extension may stream progress.
  - **Commands:** slash commands with description; Rho calls `command/run`.
  - **Hooks** (events): `session_start`, `user_message` (may rewrite or block a user message before it is saved), `before_request` (may replace the system prompt and messages of one model request; the session is not changed), `before_tool_call` (may block or modify args), `after_tool_call` (may modify result), `turn_end`, `before_compaction` (may supply its own summary), `session_end`.
  - `user_message` sees every user message: typed, queued (steering and follow-ups, joined into one) and appended by extensions. It gets the text the user wrote as `text` and the attached texts (`@file` contents, shell-line output) as `attachments`; it may replace `text`, while attachments and images are kept as they are. A blocked message is not saved or sent, and a notice gives the reason.
  - `before_request` also gets the names of the tools offered and may narrow them for that request; the system prompt's tool list is rebuilt to match unless the hook replaced the prompt, and calls to tools that were not offered are refused.
  - `before_request` runs before each request of a turn, including side conversations (`aside` is set), but not compaction requests. Messages use the session file's format, and tool calls and results are re-paired afterwards. What it adds counts toward the output limit (§8). Changing earlier messages defeats the provider's prompt cache, so adding to the system prompt or the end is cheaper.
  - Hooks run in extension order, each seeing the previous one's changes.
  - **Hooks fail closed.** An extension that registered a hook is always consulted: a hook that returns an error, times out, sends a reply that does not parse or belongs to an extension that has failed (§12.5) never lets the action go ahead as if it had answered `{}`. `user_message` blocks the message, `before_request` fails the turn without sending the request, `before_tool_call` blocks the call (the model gets an error result), `after_tool_call` replaces the result with an error, and `before_compaction` fails the compaction (the built-in summary is not used in its place). The notice or error names the extension and what went wrong. `session_start`, `turn_end` and `session_end` have nothing to stop, so their failures are only reported. An extension that is turned off (`/extensions`, `extensions.disabled`) or not loaded registers no hooks and is not consulted.
  - **Notification hooks** `message_end` (every saved message, tool results included) and `tool_end` (every finished tool call, blocked and failed ones too, with the arguments it ran with) are sent as JSON-RPC notifications through a per-extension queue (256; overflow is dropped and logged), so a slow extension never stalls the agent. The Go host runs their handlers off its read loop, so they may call back into Rho.
- **Extension → Rho requests:** `ui/confirm`, `ui/select`, `ui/input`, `ui/notify`, `ui/status` (status-bar text), `session/append_message` (inject a message), `session/info`, `session/messages` (the current branch), `agent/set_model`, `agent/set_tools` (the tools offered for the rest of the session; `tools.disabled` always wins), `agent/cancel`, `agent/compact`, `log`. `initialize` lists the supported hooks and methods (`hooks`, `methods`), so extensions can check for features.
- No per-token or per-frame hooks (keeps out-of-process cheap).
- UI requests are deliberately simple so any frontend (TUI, headless, GUI) can render them; headless mode answers them with defaults or fails them.

### 12.5 Lifecycle
- Started at session start; one process per extension, running in the session working directory (`RHO_EXTENSION_DIR` points to the extension's own directory; manifests may use `${dir}`).
- Per-call timeouts (configurable). Time an extension's UI prompt is open does not count against the call that is waiting; a prompt opened during a call is closed when the call ends (e.g. the turn is cancelled), the frontends take it off the screen with the reason, and RPC clients get `ui/closed` (before the call's `turn_end`; Rho waits up to a second for the frontend). A tool call cancelled while its `before_tool_call` hook waits does not run.
- Cancels record who cancelled (the user, the RPC client, an extension by name, or Rho shutting down); cancelled tool results, `turn_end` (`cancelled_by`) and closed prompts say so.
- Crash → extension marked failed, user notified (with its last stderr lines), Rho continues. It is restarted automatically after a second, once per minute at most, so a one-off crash heals and a crash loop stops; a project extension is only restarted while it is still trusted, so a restart never prompts. A call to its tools or hooks during the restart waits for the new process. While it stays failed, its hooks fail (§12.4) until `/reload` restarts it or it is turned off. `/reload` restarts all extensions (this is "hot reload").
- `/extensions` lists extensions; Enter turns one on or off without restarting the others and saves the choice in `extensions.disabled` in the global config. Tab shows status, registrations and errors.

### 12.6 Yaegi host API
A small `rho` package exposed to interpreted code: `Info`, `RegisterTool` (with `ToolContext.Progress/Cancelled/Done`), `RegisterCommand`, `On(event, fn)`, `UI.Confirm/Select/Input/Notify/Status`, `Log`, `AppendMessage`, `Session.Info/Messages`, `Agent.SetModel/SetTools/Cancel/Compact` and `Supports`; [extensions.md](extensions.md) documents them. A handler that panics fails its hook, so the hook fails closed (§12.4). Interpreted code also gets the Go standard library.

## 13. Security model

- Parity with pi: **no sandbox**. Tools and extensions run with the user's permissions. Documented prominently; recommend containers/VMs for untrusted work.
- **Approval** (§5): the TUI and GUI ask before `bash`, edits outside the project and extension tools that are not read-only (`approval.mode = auto`, the default). It is a pause before actions, not a security boundary; an allowed `bash` command can do anything. A project config can only make it stricter.
- Project extensions require hash-based approval (§12.3).
- **Project config is restricted:** `.rho/config.yml` may not add providers, change their settings (endpoints, API key sources), redefine a model the global config defines (under any provider), or set `bash.shell`, `tools.enabled`, `approval.allow_tools`, `update_check`, `tui.keybindings` or `tui.commands`, so a cloned repo can't redirect your API keys or a global model's prompts, run code without approval, turn tools back on, silence update checks, remap keys or add commands that run programs. It may add models with new ids to configured providers, add to `tools.disabled`, make `approval.mode` stricter and lower `bash.max_timeout`. Those keys are only honored from global config, and an ignored key gets a warning.
- **Untrusted checkouts:** project instruction files (`SYSTEM.md`, `AGENTS.md`, skills, prompts) load without approval, so a repository can steer the model. `--no-project-context` ignores all of them, and `--tools` limits what the model can do.

## 14. Configuration

- Global: `~/.rho/config.yml`; project: `.rho/config.yml` (restricted keys, see §13). Project overrides global.
- Format: YAML (`core/yamlfile`, on `go.yaml.in/yaml/v3`). The same format is used for themes and extension manifests. Keys are case-sensitive; unknown keys give a warning. A scalar is read as text wherever text is expected (`name: 1.10` is "1.10", `mode: off` is "off"); where a bool or number is expected, a value of another kind is an error naming its line (`yes`, `on` are not booleans). Errors also catch the silent YAML traps that can be detected: a value left empty because an unquoted `#color` was read as a comment, a value starting with `!` read as a tag, tabs, and a key set twice. Anchors and merge keys work. `/config` edits the file in place, keeping comments and blank lines, and formats it; new strings that older YAML readers would take for another type (`off`, `yes`) are written quoted, and a flow collection (`{a: 1}`) keeps its style unless it was empty.
- Migration from JSONC: Rho read JSONC (`config.jsonc`, `themes/*.jsonc`, `rho-extension.jsonc`) before. A JSONC file with no YAML file beside it is converted once (keys in order, comments and blank lines carried over, number literals kept as written) with a warning, and left in place; only the YAML file is read afterwards. The converter is the only use of `tailscale/hujson` and can be removed in a later release. TOML files, from before JSONC, are no longer read or converted.
- Contents: every key is listed with its default in `core/config/schema.go`, described in [configuration.md](configuration.md), and shown at its default in [examples/config.yml](../examples/config.yml) (`rho docs config example`; `TestExampleConfigFile` checks that it has every key, with the defaults of the code, and loads without warnings). `tui.keybindings` is parsed but not applied yet (see Later).
- `rho init` writes a starting `~/.rho/config.yml` for a local llama.cpp server (`http://localhost:9931/v1`, llama-server's default port; older versions use 8080) and never replaces an existing file. When no model is configured, `rho` prints the same example and points at `rho init`; the GUI's start-up screen offers to create the file.
- Data directories via Go's standard per-OS config/cache locations where appropriate; `~/.rho/` as the user-facing home.

## 15. Platforms

- **macOS, Linux:** fully supported.
- **GUI (`rho-gui`):** loads the system webview at runtime: WebView2 on Windows, WKWebView on macOS, GTK 4.8+ and WebKitGTK 6.0 (2.40+) on Linux. `rho` itself needs none of these.
- **Release builds:** Linux amd64, Windows amd64, macOS arm64 (§19).
- **Windows (beta):** requires Git Bash.
  - Locate Git Bash from standard install locations, then PATH; config override. Never use `C:\Windows\System32\bash.exe` (that's WSL).
  - Process trees killed with Job Objects (`golang.org/x/sys/windows`).
  - Path normalization (§5), CRLF handling (§5 edit).
  - Clear errors for locked files.
  - Child processes (bash commands, extensions) start with `CREATE_NO_WINDOW`, so `rho-gui`, which has no console, does not open a console window for each.
  - Windows CI runner from day one.

## 16. Milestones

1. **M0 - Skeleton:** repo, packages, config loading, event types, CI (macOS/Linux/Windows).
2. **M1 - Core loop:** neutral messages, OpenAI-compatible provider (Chat Completions), four tools, headless print/JSON mode, fake provider for tests, cancel.
3. **M2 - Sessions & base context:** JSONL tree store, context assembly, continue/resume, built-in system prompt, AGENTS.md, SYSTEM.md.
4. **M3 - Compaction:** automatic compaction, compact-and-retry on context overflow, `COMPACT.md` override.
5. **M4 - TUI:** transcript, streaming markdown, tool cards, diffs, input editor, status bar, themes, steering/follow-up, `/compact`.
6. **M5 - Skills & templates:** skills, prompt templates, `/context`.
7. **M6 - Branching:** rewind, fork, tree view, side conversations.
8. **M7 - Extensions:** protocol, manager, trust store, Yaegi host, executable extensions.
9. **M8 - Polish & Windows beta:** OpenAI Responses API, model switching UX, cost tracking, docs, packaging/releases.
10. **M9 - GUI:** separate `rho-gui` binary with Wails (§18): transcript, tool cards and diffs, sessions and branching, settings, extensions, release builds.
11. **M10 - Release cleanup (next):**
    - Done: the release set (§19), with every published file in `checksums.txt`; update checks, `rho update` and the GUI's update-and-restart; `rho init` and the GUI's create-config button; no console windows from `rho-gui` on Windows; separate `rho` and GUI downloads in each release (§19). (The GUI spent v0.4.0 in its own repository and came back for v0.5.0.)
    - Speed up the `gui` CI job (about 7 minutes): cache the `wails3` tool build used for bindings, and check what else the job rebuilds each run.
    - Test `rho-gui` on Windows (only cross-compiled so far), including the update and the absence of console windows.
    - Releases stay unsigned for now. macOS signing and notarization start working once the secrets in `docs/releasing.md` are added; Windows signing is not set up.
12. **Later:** images in TUI, native Gemini API, extension SDK, in-memory extension transport, custom key bindings (`tui.keybindings` is parsed but not applied yet; `/keybindings` lists the fixed bindings).

## 17. Decisions on former open questions

- Default themes: `gruvbox-dark` and `github-light` for `system`. Rho's own two themes (`dark` and `light`) were replaced by the public set, with no aliases: an old name gets the unknown-theme warning.
- `/fork` stays in the current working directory.
- Hooks fail closed (§12.4): an extension that fails never lets an action through unchecked, whatever the extension is for. To fall back to Rho's default, a hook answers `{}`.
- Side-conversation summaries stay opt-in (`/back --summarize`).

## 18. GUI

A desktop frontend built with [Wails](https://wails.io) v3. It is a frontend like `tui/`: it drives `core/app` and the agent directly and renders the `core/events` stream. No JSON-RPC is involved.

### Binary and module
- The GUI is a **separate binary, `rho-gui`**, in its own Go module under `gui/` (with a `replace` pointing at the root module). The root module, `go build ./...` and the `rho` binary never depend on Wails or GTK.
- Keeping it out of `rho` matters: linking Wails loads GTK and WebKitGTK when the program starts, even if no window is opened, and needs those libraries on the machine. `rho` must stay a static binary that runs on servers without a desktop.
- `rho-gui` is built with Wails' experimental pure-Go backend (`CGO_ENABLED=0`, `-tags purego,production`), so every platform builds and cross-compiles without a C toolchain. It is not fully static: it loads the system webview at runtime (§15). If the pure-Go backend misbehaves, dropping the tag selects Wails' cgo backend with the same code.

### Structure
- **Go bridge** (`gui/`): creates the App, forwards each event to the frontend as JSON (`events.Marshal`) over Wails events, exposes the command API (send, steer, follow-up, cancel, model, sessions, branching, compaction, settings, extensions) as bound service methods, and implements the extension UI (`Confirm`, `Select`, `Input`, `Notify`, `SetStatus`) as modal dialogs answered by the frontend.
- **Frontend** (`gui/frontend/`): Svelte + TypeScript, built with Vite; the built assets are embedded in the binary.
- **Shared view helpers** in `core/app` (transcript rebuilding, message lists for rewind and fork, the session tree, `@file` attachments and completion) keep session logic out of both frontends, so the TUI and GUI only differ in presentation.

### Behavior
- Same capabilities as the TUI (§10): streaming markdown and thinking, tool cards with live output, diffs from the structured display data, status bar (model, context, cost, position), steering and follow-ups, the slash commands (built-in commands, prompt templates and extension commands), and `! ` shell lines (the bridge's `RunCommandLine` streams the output as `tool_output` events for the card; `SendWith` attaches the outputs). Colon commands need a terminal: the composer lists them, shown as unavailable, and sending one gives an error.
- Keys follow the TUI where it makes sense: Enter sends, Shift+Enter adds a line, while working Enter steers and Alt+Enter queues a follow-up, Esc cancels.
- The same themes and `theme` setting as the TUI (§10); with `system` the GUI follows the system's light or dark mode. Highlight.js colors come from the theme's Chroma style.
- Monospace text (code, tool output, diffs, the composer) uses a bundled font, so it looks the same on every system: JetBrains Mono NL 2.304, with the icons of JetBrainsMonoNL Nerd Font Mono (Nerd Fonts 3.5.1, one cell wide) in a separate file for the code points JetBrains Mono lacks, without Font Logos, whose licence is unclear. About 1.3 MB as WOFF2, in `gui/frontend/src/assets/fonts/` with their licences, which the GUI downloads and `Rho.app` also carry (`fonts/`). It is not configurable.
- Ctrl+F searches the rendered transcript (what is on screen; collapsed tool output is not searched).
- `/docs` (and `/help`) opens the docs view (§10, Docs).
- The window can switch to another project directory (`/open`, a native folder dialog) with a new session, without restarting.
- A sidebar lists the project's sessions (newest first; a click resumes one), with **New session** at the top, the project folder (a click opens another) and **Settings** at the bottom. It can be hidden; the choice is remembered per browser profile.
- **Settings** (also `/config` with no arguments) is a window of forms over the config files, so nobody has to edit YAML by hand. Its sections are General, Providers, Appearance, Tools, Compaction, Extensions and Terminal, built from field lists in `core/config` (`FileFields`, `ProviderFields`, `ModelFields`). Every config key has a field there (a test checks it), except `tui.keybindings`, which is not applied yet, and `tui.commands`, which is edited in the file; nothing is hidden behind an advanced switch. A field's placeholder is the value that applies without it, which is Rho's real default: a field whose Go zero value stands for another value (`cache_ttl` 0 means 300) gives that value. A field that applies only under a condition (`When`: another field of the same form has one of some values, such as `tool_format` `xml` or a provider type) is disabled otherwise, unless the file sets it so it can be removed, and its hover text says why (`prompt_cache_key`: only openai-compat and openai-responses providers send a prompt cache key). A switch picks the global file or the project's. Each field shows the value that applies when the file doesn't set it (the built-in default, or under a project the global value); **Use the default** removes the key. Under Global, a value the project overrides says so. Under This project, keys only the global config may set (§13) are locked, provider settings are read-only and only models can be added, and a note says whether git ignores the file, since a file in the repository is shared. Providers are cards (type, URL, models, whether the key variable is visible to the GUI); a provider's form can store its key in the system keychain and shows whether one is stored under its `api_key_keyring` account; a provider's form has **Test connection**, which lists the server's models (`provider.ModelLister`), and its models' forms can fill themselves from that list (Anthropic's API also gives context window, output limit and capabilities). Saving goes through `config.EditFile`: it edits only what changed, keeps comments (a rename moves the entry with its comments), refuses a change that would stop the config from loading or that Rho would ignore, refuses to write over a file that changed since the form read it, and the open project picks the change up at once (`App.EditConfig`: config, providers, models, tools; extensions start or stop on `/reload`). On the start-up screen the settings work too, and closing them tries to start again.
- When the project cannot be opened (no model configured, a broken config file), the window still opens and shows the error, an example configuration and a way to try again, since a GUI started from a desktop launcher has no terminal for the message. Without a config file it offers to create one from the example.
- Release builds offer a newer version in a notice (§19), from the GUI's own downloads: **Update and restart** installs it and starts the new `rho-gui` with the same folder and session (`-session`, once the session has a file); it is disabled while the agent works. **Later** hides it until the next start.
- Go extensions run as `<host> ext-host <file>`. `rho-gui` prefers a `rho` binary next to itself (or on `PATH` with the same version) as the host, because starting `rho-gui` again would load the GUI libraries in every extension process; it falls back to itself. The GUI archives and `Rho.app` include `rho` for this reason.
- Packaging: the icon comes from `gui/build/appicon.svg`. The application ID `io.github.ndari.rho` names the Linux `.desktop` file (GTK 4 has no per-window icons, so Wayland desktops take the icon from it) and the macOS bundle. Releases add Windows resources (icon, high-DPI manifest, version information) and an Apple silicon `Rho.app` for macOS, signed and notarized when Apple credentials are configured.

## 19. Releases and updates

### Release set
- Every release has `rho` on its own for each platform, for general use: `rho_<version>_linux_amd64.tar.gz`, `rho_<version>_darwin_arm64.tar.gz` and `rho_<version>_windows_amd64.zip`.
- Next to them, the GUI downloads, for those who want it: `rho-gui_<version>_linux_amd64.tar.gz` (with the desktop entry and icon) and `rho-gui_<version>_windows_amd64.zip` hold `rho-gui` and `rho`; on macOS (Apple silicon only) `Rho_<version>_macos.zip` holds `Rho.app` with both programs. The macOS archive `Rho.app` is built from goes only to the job that builds it and is not published.
- Both programs always have the same version.
- Every archive carries `LICENSE` and `THIRD_PARTY_LICENSES.txt` (the licences of the Go modules and npm packages compiled in; see docs/releasing.md), and each has an SPDX SBOM next to it (`<archive>.sbom.json`).
- `checksums.txt` covers every published file. goreleaser creates the release as a draft; the `macos-app` job adds `Rho.app` and its checksum, then publishes it, so a published release is always complete.

### Update checks
- `core/update` asks the GitHub API for the latest release (drafts and pre-releases excluded) at most once a day and keeps the answer in `~/.rho/update.json`. A `Product` names the archives and programs to update: the default is `rho` alone (`rho_*` archives); `rho-gui` passes its own (`rho-gui_*` archives and `Rho.app`, with `~/.rho/update-gui.json`). Frontends show a newer version from that file at once and check again in the background.
- The TUI shows a banner at start-up: "Rho update to version X is available! Quit and run 'rho update' to update to the latest version." The GUI shows the notice in §18. Headless mode never checks.
- Checks are off with `update_check = false` (also in `/config`) or `RHO_NO_UPDATE_CHECK`. Builds without a version (`dev`, or a modified checkout) never check. `task install` sets the version `source`: the copy takes its version from the module version in its build information (a modified checkout included) and updates like a release archive, so a newer release replaces it; `rho-gui` gets the same version. A `go install` copy, recognized by the module version in its build information, is told to run `go install github.com/NDari/rho/cmd/rho@latest` instead; the GUI only updates release builds.

### Installing an update
- `rho update` (and the GUI) downloads its product's archive for this platform, or the product's macOS app when the program runs from an app bundle, and checks it against `checksums.txt` before changing anything. The `rho` inside `Rho.app` is updated with the app, not on its own.
- It replaces the running program and the product's other programs that are next to it (it does not add missing ones), using `go-selfupdate`'s `update` package to swap files, which also works for a running `.exe` on Windows. An app bundle is replaced as a whole.
- When the folder is not writable, the update goes to `~/.local/bin` (`~/Applications` for an app, `%LOCALAPPDATA%\Programs\Rho` on Windows) without `sudo`, and the result says to add that folder to `PATH`, or that the old copy comes first on `PATH`. The old copy is left alone.

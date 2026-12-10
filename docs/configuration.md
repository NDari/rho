# Configuration

Rho reads `~/.rho/config.yml` (global) and `.rho/config.yml` in the project (the nearest directory with `.git`, or the working directory). Project settings override global ones, except for keys that could redirect your API keys, run code or loosen a limit: **providers, `bash.shell`, `tools.enabled`, `approval.allow_tools`, `update_check`, `tui.keybindings` (not applied yet) and `tui.commands` are only honored in the global config**. A project config can add models to a provider configured globally (or a built-in one), but not add a provider, change one's other settings or redefine a model the global config defines. It can make `approval.mode` stricter and lower `bash.max_timeout`, but not the other way round.

The files are YAML, indented with spaces (never tabs), with `#` comments. Keys are case-sensitive, and Rho warns about a key it doesn't know. JSON is also valid YAML, so a JSON file (without comments or trailing commas) works too. See [Writing YAML](#writing-yaml) for the values that need quotes.

[examples/config.yml](../examples/config.yml) lists every key with its default value and a short description: copy the keys you want to change. `rho docs config example` prints it, and `/docs config example` shows it inside Rho. `rho docs settings` (or `/docs settings`) shows each key with the value in effect.

Set `RHO_HOME` to use a directory other than `~/.rho`. `rho init` creates `~/.rho/config.yml` with a starting configuration for a local server (it never replaces an existing file).

The GUI's **Settings** window (see [gui.md](gui.md#settings)) edits both files with forms, providers and models included. In the TUI, `/config` changes common settings without editing the file: Up/Down select a setting and Enter cycles it through its usual values (`/config bash.timeout 45` sets any value). The change applies at once and is saved to `~/.rho/config.yml`, keeping the file's comments and blank lines (Rho formats the file as it saves it). `reasoning_effort` applies to the current model and is saved in its entry in its provider's `models` (`default` removes it); for a model that isn't in the global file, it changes only for the session. A value set in the project config still wins the next time Rho starts.

Earlier versions of Rho used JSONC files. When it finds a `config.jsonc` with no `config.yml` next to it, it writes `config.yml` from it once, carrying the comments over, warns, and from then on reads only `config.yml`. It does the same for JSONC themes in `~/.rho/themes/` and `rho-extension.jsonc` manifests. The old files are left in place for you to delete. TOML files, from before JSONC, are no longer read or converted.

## Updates

Rho asks GitHub for the latest release at most once a day, when the TUI or the GUI starts (never in print mode), and shows a banner (TUI) or an offer to update and restart (GUI) when there is a newer one. `rho update` installs it. Set `"update_check": false`, or the `RHO_NO_UPDATE_CHECK` environment variable, to stop the check; `rho update` still works. A modified checkout built with `go build` or `task build` has no version and never checks; `task install` builds take their version from the commit and do check.

## Example

```yaml
default_model: local
theme: system # a theme name, or "system" (see Themes)
max_retries: 3 # retries for 429/5xx/network errors
update_check: true # look for a new Rho release once a day

providers:
  # A local OpenAI-compatible server (llama.cpp, Ollama, LM Studio, vLLM...).
  # llama.cpp's llama-server listens on port 9931 by default (older versions: 8080).
  local:
    base_url: http://localhost:9931/v1
    models:
      - id: local # the name you use in Rho (--model, /model)
        name: qwen3-coder # the model name sent to the server (defaults to id)
        context_window: 65536 # local servers often don't report this; set it
        max_output: 8192
        supports_thinking: true
  # A built-in provider (see Providers) needs only its models. Pricing is for
  # cost tracking (US dollars per million tokens; the numbers here are
  # placeholders, use your provider's prices).
  openai:
    models:
      - id: hosted
        name: provider-model-name
        context_window: 200000
        max_output: 32000
        supports_images: true
        reasoning_effort: medium
        pricing:
          input: 1
          output: 5
          cache_read: 0.1

bash:
  timeout: 120 # default timeout in seconds
  max_timeout: 600 # the most the model may request
  # shell: /usr/bin/zsh # the shell bash runs in (default: bash, else sh, on the PATH; Git Bash on Windows)

tui:
  side_by_side_width: 160 # show diffs side by side at this terminal width or more
  show_thinking: false # start with thinking expanded (ctrl+t toggles)
  mouse_select: true # drag to select text and copy it, click in the input to move the cursor; false: the terminal's own selection
  commands: {} # colon commands (:name) that run a program; see Colon commands

compaction:
  auto: true # false: compact only on /compact or when the server says the context is full
  reserve: 16000 # compact when the context comes within this many tokens of the window
  keep_recent: 20000 # roughly how many recent tokens to keep verbatim

extensions:
  timeout: 30 # seconds per hook/command call
  disabled: [] # extension names not to start

tools:
  enabled: # built-in tools to offer (this is the default)
    - read
    - write
    - edit
    - bash
  disabled: [] # tools never to offer, built-in or from extensions

approval:
  mode: auto # when to ask before a tool call runs: off, auto or strict; see Approval
  allow_tools: [] # extension tools that never ask
```

## Writing YAML

Most values need no quotes. Rho reads a value as text wherever text is expected, so `name: 1.10` is `"1.10"` and `mode: off` is `"off"`. It writes such values in quotes (`mode: "off"`), for other YAML tools that would read them as a number or a boolean. Quote a value, with `"..."` or `'...'`, when it:

- **starts with `#`**, such as a color: unquoted, `#` starts a comment and the value is empty. Rho stops with an error naming the line when a color is left out this way.
- **contains ` #`** (a space, then `#`): everything from there is a comment, without an error. `api_key: abc #1` is `abc`. Commands in `tui.commands` and API keys are where this happens.
- **contains `: `**, such as a command line: an error.
- **starts with** `!`, `&`, `*`, `@`, a backtick, `%`, `[`, `{`, `|`, `>`, `- ` or `? `: an error, or (`!`) a YAML tag, which Rho rejects.
- **starts or ends with spaces** you want kept.

In double quotes a backslash starts an escape, so a Windows path like `"C:\Program Files"` turns `\P` into another character. Leave Windows paths unquoted or use single quotes: `shell: 'C:\Program Files\Git\bin\bash.exe'`. Inside single quotes, write `'` twice.

Booleans are only `true` and `false`; `yes`, `no`, `on` and `off` are an error where a boolean is expected. Indent with spaces: a tab is an error. A key set twice in one mapping is an error. Long text, such as a command, can go in a block, which needs no quotes:

```yaml
tui:
  commands:
    review:
      run: |
        git diff main... | less -R
```

Anchors and merge keys work, for example to share settings between models:

```yaml
providers:
  local:
    base_url: http://localhost:9931/v1
    models:
      - &local
        id: small
        context_window: 32768
        tool_format: xml
      - <<: *local
        id: large
        context_window: 131072
```

## Tools

Rho has seven built-in tools: `read`, `write`, `edit` and `bash`, offered by default, and the read-only search tools `grep`, `find` and `ls`. `grep` and `find` skip `.git` and anything ignored by `.gitignore` or `.ignore`; hidden files are included.

- `tools.enabled` chooses the built-in tools. `rho --tools read,grep` (also with `-p`, and `rho-gui -tools`) replaces it for one run.
- `tools.disabled` removes tools by name, including extension tools, and wins over both. The extension itself keeps running, and `/extensions` marks the tool as disabled. A name that matches no tool gets a warning, so a typo like `bassh` does not leave `bash` on unnoticed.
- Whenever `bash` is not offered, `grep`, `find` and `ls` are added unless disabled. A read-only assistant is `--tools read`. An extension tool with one of those names replaces the built-in one, unless you listed the built-in yourself.
- Side conversations (`/aside`) always get the read-only built-ins that are not disabled.
- A project's `.rho/config.yml` can add to `tools.disabled` but cannot set `tools.enabled`.
- `bash` runs commands with `bash`, or `sh` when there is no `bash`, found on the `PATH`; on Windows it looks for Git Bash. `bash.shell` (global config only) names another shell. On Windows it is also the shell for `/shell`, colon commands and shell lines.

For example, to also offer the search tools in normal sessions:

```yaml
tools:
  enabled:
    - read
    - write
    - edit
    - bash
    - grep
    - find
    - ls
```

## Colon commands

A colon command is a shell line saved under a name. `tui.commands` adds them to the TUI (not the GUI, which lists them as unavailable): each runs a program in the terminal, as `/shell` does, and returns to Rho when it exits. You run one by typing a colon and its name at the start of the input (`:diff`); typing `:` lists them. Only the global config can set them, since a project's commands would run whatever a cloned repository defines.

```yaml
tui:
  commands:
    diff:
      run: git diff $ARGS | bat
      description: show the diff
    grep:
      run: rg --pretty $1 | less -R
    log:
      run: tig
      pause: false
```

- `run` is the command line. It runs in your shell (`$SHELL`, or Git Bash on Windows), in the working directory, so it uses your shell's syntax.
- `$ARGS` is replaced by the arguments as you typed them, and `$1`, `$2`… (or `${1}`…) by each one, quotes included, so `:grep "two words"` searches for the phrase. Without placeholders, the arguments go at the end: `:diff main` runs `git diff main`. The replacing happens before the shell sees the line, so a program that uses `$1` itself (an `awk` script, say) belongs in a script file.
- Rho waits for a key after the program exits, so you can read its output. Set `"pause": false` for interactive programs that you quit yourself.
- `description` is shown in completion and `/docs`; without one, the command line is.
- A name starts with a letter and has no spaces. A name that doesn't, or a command without `run`, gets a warning at start and is ignored. Names can be the same as slash commands: `:model` and `/model` are different commands.
- `:name` counts only at the start of the input. A name that is not one of your colon commands gives an error and nothing is sent. To send a message that starts with a colon and a letter, start it with `::` or press Esc, which turns the line into an ordinary message; in the middle of a message, `:diff` is ordinary text.
- `/shell COMMAND` runs a command line once, the same way.

To run a command line and give its output to the model instead, start the input with `!` and a space: see [Shell lines](#shell-lines).

## Shell lines

Shell lines work in the TUI and the GUI. Typing `!` and a space at the start of the input (or pasting or recalling a line that starts that way) switches the input to shell mode: the `! ` disappears, the input box takes the theme's warning color, and its label says that the line will run and its output will go to the model. Enter runs the line in your shell (`$SHELL`, or Git Bash on Windows) in the working directory, without a terminal, as the `bash` tool runs commands: the output streams into a card in the transcript, `bash.timeout` applies, and long output is cut to the last 2000 lines or 50 KB, with the full output in a temporary file. The program gets `RHO_SHELL=1`.

The output does not start a turn. It is attached to the next message you send, a prompt, a prompt template or (while the agent works) a steering or follow-up message, and shown above the input until then, so you can run a few commands and then ask about them. Ctrl+X removes the last attachment. A command you stop with Esc is not attached. Opening another session (`/new`, `/resume`, `/fork`) or clearing the conversation (`/clear`) drops what is attached, since it was run for the conversation you left, and a line still running then is not attached; rewinding or moving in `/tree` keeps it. When a prompt gets no reply, or a queued message is not sent, its attachments come back with its text. The session keeps the output in the message, so the model sees it on every later request.

- `!cmd` without a space is an ordinary message.
- Esc stops a running command; otherwise it leaves shell mode (or turns a `:` line into a message) and keeps the text as a message. Backspace in an empty shell line also leaves the mode.
- Up and Down in shell mode go through earlier shell lines only, and in a `:` line through earlier colon commands only.
- The line runs without a terminal, so interactive programs belong in `/shell` or a colon command.
- Shell lines need no approval: you typed them. Extensions see the output in their `user_message` hook when the message is sent, as attachments they cannot change.

## Approval

Rho asks before tool calls that may change things, depending on `approval.mode`:

| Calls | `off` | `auto` (default) | `strict` |
|---|---|---|---|
| reads: `read`, `grep`, `find`, `ls`, extension tools marked read-only | run | run | ask |
| `edit` and `write` inside the project | run | run | ask |
| `edit` and `write` outside the project (symbolic links are followed) | run | ask | ask |
| every `bash` command | run | ask | ask |
| other extension tools | run | ask | ask |

The prompt shows the command, path or arguments. Answers: **yes**; **yes for the session**, which covers calls of the same kind until you start, resume or fork a session (for `bash` that is every command); **no**, which does not run the call and ends the turn; and **no, and say why**, which tells the model your reason and lets it go on. The selection starts on no, and there are no one-key answers, so a stray key cannot approve: move with the arrow keys and press Enter (Esc is no). A message you send while a prompt is open answers it with no and goes to the model.

- **Approval is not a sandbox.** An allowed command can do anything you can, and even a harmless-looking `go test` runs code the model just wrote. For untrusted work, run Rho in a container or VM.
- Rho cannot see what an extension tool does, so it goes by the tool's own read-only flag. `approval.allow_tools` lists extension tools to run without asking.
- A project's `.rho/config.yml` can make `approval.mode` stricter, never looser, and cannot set `approval.allow_tools`.
- `rho -p` and RPC mode never ask: by default they run every call; `--approval deny` declines the calls that would ask, and the model is told why.
- Each tool result in the session records how it was allowed or declined.

## Providers

| Field | Meaning |
|---|---|
| `type` | `openai-compat` (Chat Completions, default), `openai-responses` (Responses API) or `anthropic` (Messages API) |
| `base_url` | API root, e.g. `http://localhost:9931/v1` (for `anthropic`, without `/v1`) |
| `api_key_env` | environment variable holding the API key |
| `api_key_keyring` | the account the API key is stored under in the system keychain, used when the `api_key_env` variable is not set; see API keys in the keychain |
| `api_key` | a raw key (works, but Rho warns; prefer `api_key_env` or `api_key_keyring`) |
| `flavor` | endpoint-specific handling; `gemini` is detected automatically |
| `headers` | extra HTTP headers |
| `requests_per_minute`, `tokens_per_minute` | wait before sending a request that would exceed these limits (0, the default, means no limit) |
| `debug_log` | a file that receives one JSON line per request with the exact payload and the response; it holds whole conversations, so leave it off normally |
| `stream_idle_timeout` | seconds a response may go without data (including the wait for the first data, while the server reads the prompt) before the request counts as stalled and is retried; 0, the default, means 300, and a negative value turns the check off. Raise it for slow local servers that take minutes to read long prompts |
| `idle_compaction` | compact the conversation while the prompt cache is still warm, 30 seconds before it expires, so the next turn does not write the whole context to the cache again (default false); see Idle compaction |
| `idle_compaction_min_tokens` | the smallest context idle compaction compacts (0, the default, means 50000) |
| `cache_ttl` | seconds the provider keeps a prompt cached after the last request that used it (0, the default, means 300, the default of Anthropic's cache) |
| `prompt_cache_key` | send a key derived from the session as `prompt_cache_key`, so the server can route the session's requests to the same cache (default false; `openai-compat` and `openai-responses` only) |
| `tool_format`, `system_prompt_in`, `history_in`, `decode_entities`, `stop_sequences` | defaults for this provider's models, see below |
| `models` | the models used through this provider, see Models |

Built-in providers you can use without configuring them (set the API key variable):

| Name | Endpoint | Key variable |
|---|---|---|
| `openai` | `https://api.openai.com/v1` | `OPENAI_API_KEY` |
| `openrouter` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` |
| `gemini` | Google's OpenAI-compatible endpoint | `GEMINI_API_KEY` |
| `anthropic` | `https://api.anthropic.com` (Messages API) | `ANTHROPIC_API_KEY` |

Without an entry in `models` you can still use any model as `provider/name`, e.g. `rho --model openrouter/qwen/qwen3-coder`. Ad-hoc models assume a 128k context window.

## Idle compaction

Providers such as Anthropic keep a prompt cached for a few minutes after the last request that used it. When you step away for longer, the next turn writes the whole conversation to the cache again, which for a long conversation costs more than the turn itself. With `idle_compaction` on, Rho compacts the conversation 30 seconds before the cache expires, while the summary request can still read it from the cache, so the next turn writes only the summary and the recent turns:

```yaml
providers:
  anthropic:
    idle_compaction: true
    idle_compaction_min_tokens: 50000 # the default; smaller contexts are left alone
    cache_ttl: 300 # the default: Anthropic's 5-minute cache
```

It runs once per idle period, only on the main conversation, and only in a running TUI, GUI or RPC session. A message you send while it runs cancels it and goes out at once. Compaction keeps `compaction.keep_recent` tokens verbatim; the rest becomes a summary, so some detail of older turns is lost, as with any compaction. Leave it off for local servers such as llama-server, which keep the last prompt until another request replaces it.

## API keys in the keychain

Instead of an environment variable, a key can live in the system keychain: the login Keychain on macOS, the Secret Service on Linux (GNOME Keyring, KWallet or KeePassXC) and the Credential Manager on Windows. Store it once, under an account name of your choice:

```sh
rho key set openrouter            # asks for the key without echoing it
echo "$KEY" | rho key set openrouter   # or reads it from stdin
```

and point the provider at it in the global config:

```yaml
providers:
  openrouter:
    api_key_keyring: openrouter
```

Rho uses `api_key` if set, then the `api_key_env` variable if it is set, then the keychain, so a variable still overrides a stored key. `rho key rm openrouter` removes the key. In the GUI, a provider's settings have a field to store the key and show whether one is stored. Linux machines without a desktop session (servers, SSH, containers) usually have no keychain; use `api_key_env` there.

## Anthropic

The built-in `anthropic` provider uses the Messages API with a key from the [Claude Console](https://platform.claude.com/settings/keys) in `ANTHROPIC_API_KEY`. Rho never uses a claude.ai sign-in (a Pro or Max subscription can't be used by other tools), and it ignores Anthropic credentials found elsewhere in the environment, so the key in `api_key_env` is the only one sent. List the models you use, with `supports_thinking` so they think and you see summaries of it:

```yaml
providers:
  anthropic:
    models:
      - id: opus
        name: claude-opus-5-5
        context_window: 1000000
        max_output: 128000
        supports_thinking: true
        supports_images: true
        reasoning_effort: high
        pricing:
          input: 4
          output: 20
          cache_read: 0.2
          cache_write: 5
```

`reasoning_effort` is sent as the API's effort (`low`, `medium`, `high`, `xhigh` or `max`); without it the model's default applies. Rho caches the system prompt and the conversation so far (5-minute cache), which makes long sessions much cheaper. The prices above are examples; check Anthropic's pricing page.

Any server that speaks the Messages API works with `"type": "anthropic"` and its `base_url`. llama.cpp's `llama-server` serves it at the same port as Chat Completions; give the root without `/v1`, e.g. `"base_url": "http://localhost:9931"`.

## Models

Each provider lists its models in `models`:

| Field | Meaning |
|---|---|
| `id` | the name you use in Rho (`--model`, `/model`, `default_model`); it must be unique across all providers |
| `name` | the model name sent to the API (defaults to `id`) |
| `context_window`, `max_output` | token limits (default 128000 and 16384); local servers often don't report the context window, so set it |
| `supports_images`, `supports_thinking` | what the model can do |
| `reasoning_effort` | `low`, `medium` or `high`, or `xhigh` and `max` on Anthropic, for models that support it |
| `thinking_budget` | the most tokens the model may think in one reply, sent as `thinking_budget_tokens` (llama.cpp's `llama-server`; openai-compat providers only); see [Local models](#local-models) |
| `compaction_reserve`, `compaction_keep_recent` | replace `compaction.reserve` and `compaction.keep_recent` for this model (0, the default, uses the global value) |
| `pricing` | US dollars per million tokens (`input`, `output`, `cache_read`, `cache_write`), for cost tracking |
| `tool_format`, `system_prompt_in`, `history_in`, `decode_entities`, `stop_sequences` | override the provider's, see below |

`default_model` picks the model for new sessions. Without it, Rho uses the first model of the first provider by name. A session keeps the model it started on, or last switched to with `/model`: continuing or resuming it uses that model even if `default_model` has changed since, unless you pass `--model`. If that model is no longer in the config, Rho warns and uses the current one.

## Models without native tool calling

Some models and gateways don't support tool calls. Set `"tool_format": "xml"` on the provider (or on individual models) and Rho describes the tools in the prompt, the model calls them by writing XML blocks, and Rho turns those into ordinary tool calls:

```yaml
providers:
  gateway:
    base_url: https://gateway.example.com/v1
    api_key_env: GATEWAY_API_KEY
    tool_format: xml
    system_prompt_in: user # for gateways that drop or override system messages
    requests_per_minute: 120
    tokens_per_minute: 500000
```

Values are written raw, without JSON escaping, which also makes code edits more reliable for some models that do support native tools.

| Option | Default | Meaning |
|---|---|---|
| `tool_format` | `"native"` | `"xml"` for prompt-based tool calling |
| `system_prompt_in` | `"system"` | `"user"` puts the system prompt and tool instructions at the start of the first user message |
| `history_in` | `"messages"` | `"user"` writes the earlier turns as a transcript (in a `<conversation>` block) at the start of the last user message, so the request has a single message; for gateways that read only the last message, where the model otherwise forgets everything before it |
| `decode_entities` | `"off"` | `"auto"` decodes `&lt; &gt; &amp; &quot; &apos;` in values that look fully escaped (for models that escape them anyway, such as Gemma 3); `"always"` decodes every value |
| `stop_sequences` | `true` | sends `stop: ["<tool_result"]` so the server stops before the model invents a tool result; set `false` if a gateway rejects `stop` (Rho still cuts invented results off itself) |

The tool descriptions are part of every request. They sit at the start of the prompt, so prompt caching usually absorbs most of the cost.

## Local models

- llama.cpp's `llama-server` needs `--jinja` for tool calling. It listens on port 9931 by default; versions before the switch use 8080 (or set `--port`).
- Tool-calling quality varies a lot between models; small models often struggle with the `edit` tool's exact matching.
- Smaller context windows mean more frequent compaction. Set `context_window` to the server's actual context size (for llama.cpp, the `-c` value). When models with different windows share a config, `compaction_reserve` and `compaction_keep_recent` on a model replace the global `compaction` values for it, for example a smaller reserve and keep for a 32K model.
- A thinking model can think until no room is left to answer. `thinking_budget` on the model caps the thinking of each reply: Rho sends it as `thinking_budget_tokens`, and `llama-server` ends the thinking there and lets the model answer. It needs `--reasoning on` (or the model's default) on the server, and replaces a server-wide `--reasoning-budget` for that model. It applies to compaction summaries too.

```yaml
id: local
context_window: 32768
supports_thinking: true
thinking_budget: 8192
compaction_reserve: 6000
compaction_keep_recent: 8000
```

## Themes

One theme colors everything: the TUI, the GUI, syntax highlighting, Markdown, diffs and the HTML export. The built-in themes use their projects' published palettes, each with the matching [Chroma](https://github.com/alecthomas/chroma) style for code:

| Dark | Light |
|---|---|
| `gruvbox-dark` | `gruvbox-light` |
| `github-dark` | `github-light` |
| `catppuccin-mocha` | `catppuccin-latte` |
| `tokyo-night` | `tokyo-night-day` |
| `rose-pine` | `rose-pine-dawn` |
| `solarized-dark` | `solarized-light` |
| `kanagawa-wave` | `kanagawa-lotus` |
| `dracula`, `nord`, `one-dark` | |

`theme` names one of them (or one of yours), or is `system` (the default): then `theme_dark` (default `gruvbox-dark`) or `theme_light` (default `github-light`) is used, whichever matches the system. The TUI asks the terminal for its background color when it starts; the GUI follows the system's light or dark mode, also while it runs; an export holds both and follows the reader's system.

`/theme` lists the themes and shows each one as the cursor reaches it; Enter saves it, Esc puts back the theme you had. The TUI paints the terminal's background in the theme's color (and puts the terminal's own back on exit), so a light theme works in a dark terminal. In `/config`, Enter on `theme`, `theme_dark` or `theme_light` opens the same list.

### Your own themes

A theme is a YAML file in `~/.rho/themes/`, named after the file (`~/.rho/themes/mine.yml` is `mine`) unless it sets `name`. It starts from `base` (any theme; `gruvbox-dark` when not set) and changes only what it sets:

```yaml
base: nord
accent: '#ebcb8b'
chroma: nord
```

Colors are `#rrggbb`, in quotes (`"#ebcb8b"`: unquoted, `#` starts a comment), or ANSI 256 numbers such as `39` (but a color worked out from others needs hex ones). The roles:

| Role | Used for |
|---|---|
| `background`, `text` | the page and its text (in the TUI, the terminal's background and text) |
| `surface` | code blocks and cards |
| `muted`, `subtle` | secondary text, and fainter text and rules |
| `border`, `accent` | borders, and headings, links and the cursor |
| `user_bg` | your messages and the selected row |
| `error`, `warning`, `success` | errors, warnings and inline code, success marks |
| `tool_name`, `thinking`, `line_number` | tool names, thinking text, diff line numbers |
| `diff_add_bg`, `diff_del_bg` | backgrounds of added and removed lines |
| `diff_add_emph`, `diff_del_emph` | the changed words within them |
| `diff_add_sign`, `diff_del_sign` | the `+` and `-` signs |
| `status_bg`, `status_fg` | the status bar |
| `search_bg`, `search_fg` | search matches |
| `chroma` | the [Chroma style](https://github.com/alecthomas/chroma/tree/master/styles) for code (the file name without `.xml`) |

A role that neither the theme nor its base sets is worked out from the others: `surface`, `user_bg`, `border`, `subtle` and `muted` mix `text` into `background`, the diff colors mix `success` and `error` into it, and `search_fg` is black or white, whichever reads better. The built-in themes set most roles themselves, so a theme that changes `background` over one of them should set its surfaces too. Rho warns about an unknown key, base theme or Chroma style.

## Files Rho reads

| File | Purpose |
|---|---|
| `~/.rho/AGENTS.md`, then every `AGENTS.md` from the project root down to the working directory | instructions added to the system prompt |
| `.rho/SYSTEM.md` or `~/.rho/SYSTEM.md` | replaces the built-in system prompt |
| `~/.rho/APPEND_SYSTEM.md`, `.rho/APPEND_SYSTEM.md` | appended to the system prompt |
| `~/.rho/skills/*/SKILL.md`, `.rho/skills/*/SKILL.md` | skills (name and description are listed in the prompt; the model reads the file on demand) |
| `~/.rho/prompts/*.md`, `.rho/prompts/*.md` | prompt templates, available as `/name args`, with `$ARGS` and `$1`, `$2`... |
| `.rho/COMPACT.md` or `~/.rho/COMPACT.md` | replaces the compaction instructions |
| `~/.rho/themes/*.yml` | color themes, see [Themes](#themes) |
| `~/.rho/extensions/`, `.rho/extensions/` | extensions, see [extensions.md](extensions.md) |

Use `/context` to see exactly what is sent to the model and what each part costs.

The system prompt is built from these files on a session's first request and then kept, so the start of every request stays the same and the provider's prompt cache keeps working. Edits to `AGENTS.md`, `SYSTEM.md` or a skill, including ones the model makes, take effect after `/reload`, after compaction, or in the next session. Switching model or session, or changing the tools, also rebuilds it.

`--no-project-context` ignores every file in this table that comes from the project (the `.rho/` directory and `AGENTS.md` files) and the project's `.rho/config.yml`, for running on a checkout you don't trust. `--system-file <file>` replaces the system prompt and `--append-system-file <file>` adds to it, without putting anything in the project. For example, a read-only pull request reviewer in CI:

```bash
gh pr diff 123 | rho -p --no-project-context --tools read --system-file reviewer.md "Review this pull request."
```

## Data Rho writes

| Path | Contents |
|---|---|
| `~/.rho/sessions/<directory>/*.jsonl` | sessions (append-only) |
| `~/.rho/history.jsonl` | prompt history |
| `~/.rho/trust.json` | approved project extensions |
| `~/.rho/update.json`, `~/.rho/update-gui.json` | when `rho` (or `rho-gui`) last looked for a new release, and the latest version it found |
| `~/.rho/docs/<hash>/` | a copy of the built-in docs, examples and skills for the model to read (in a new folder when they change, and older copies are removed; see `rho docs`) |

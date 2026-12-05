# Rho

A minimal-core, richly presented coding agent harness, written in Go.

Rho keeps the core small (an agent loop, a few built-in tools, a session tree, compaction and context files) and puts the effort into a polished terminal experience: streaming markdown, syntax highlighting, word-level diffs and themes. It ships as a single static binary with no runtime dependencies.

> **Status:** early development. Expect rough edges and breaking changes. The [design spec](https://github.com/NDari/rho/blob/main/docs/rho-spec.md) describes where it is going.

## Install

### From a release

Download the file for your platform from the [releases page](https://github.com/NDari/rho/releases/latest):

| Platform | File |
|---|---|
| Linux (x86-64) | `rho_<version>_linux_amd64.tar.gz` |
| macOS (Apple silicon) | `rho_<version>_darwin_arm64.tar.gz` |
| Windows (x86-64) | `rho_<version>_windows_amd64.zip` |

Unpack it and put `rho` in a folder on your `PATH`, for example `~/.local/bin`.

The same release has the desktop app, which some people may want as well:

| Platform | File | Contains |
|---|---|---|
| macOS (Apple silicon) | `Rho_<version>_macos.zip` | `Rho.app` |
| Linux (x86-64) | `rho-gui_<version>_linux_amd64.tar.gz` | `rho-gui` and `rho` |
| Windows (x86-64) | `rho-gui_<version>_windows_amd64.zip` | `rho-gui.exe` and `rho.exe` |

The GUI needs the system webview and uses the `rho` next to it to run extensions; [docs/gui.md](docs/gui.md) covers installing it.

macOS and Linux are supported; Windows is in beta and needs [Git for Windows](https://git-scm.com/download/win) (Git Bash).

### Updating

Rho looks for a new release once a day. When there is one, the TUI shows a banner when it starts, and the GUI offers to update and restart. To update from a terminal, quit Rho and run:

```sh
rho update
```

This replaces `rho` where it is. If that folder is not writable, the new version goes to `~/.local/bin` instead (`%LOCALAPPDATA%\Programs\Rho` on Windows), and Rho tells you if you need to add that folder to your `PATH`. To turn the daily check off, set `"update_check": false` in `~/.rho/config.jsonc` or set the `RHO_NO_UPDATE_CHECK` environment variable.

### With Go

With Go 1.27.4 or newer:

```sh
go install github.com/NDari/rho/cmd/rho@latest
```

This puts `rho` in Go's `bin` folder (`go env GOPATH`, then `bin`), which needs to be on your `PATH`. Run the same command again to update; `rho update` reminds you of it.

### Working on Rho

The repository has a Taskfile for [Task](https://taskfile.dev):

| Task | What it does |
|---|---|
| `task tui` | builds `bin/rho` and starts the TUI in the folder you ran `task` from |
| `task gui` | builds `bin/rho` and `bin/rho-gui` and opens that folder in the GUI |
| `task build` | builds both into `bin/` |
| `task install` | installs both over the `rho` on your `PATH` (as `rho update` does), or else into `~/.local/bin`; `task install BIN=folder` picks the folder. `rho update` replaces this build with a newer release |
| `task test` | runs the tests of both Go modules |
| `task ci` | runs the CI checks locally (see [docs/releasing.md](docs/releasing.md)) |
| `task licenses` | writes `THIRD_PARTY_LICENSES.txt`; run it after changing dependencies |
| `task release:check` | builds a snapshot release into `dist/` |

The GUI also needs Node.js 22.12 or newer, since its web frontend is built with npm. Arguments after `--` go to the program, for example `task tui -- -c` or `task gui -- path/to/project`. To try your build on another project, run `task -d path/to/rho tui` from that project. The frontend is built again only when its files change.

## Quick start

Point Rho at a model in `~/.rho/config.jsonc` (JSON that allows comments and trailing commas). `rho init` creates the file with this example for a local OpenAI-compatible server such as llama.cpp's `llama-server` (port 9931 by default; older versions use 8080):

```jsonc
{
	"default_model": "local",
	"providers": {
		"local": {
			"base_url": "http://localhost:9931/v1",
			"models": [
				{
					"id":             "local",
					"context_window": 65536
				}
			]
		}
	}
}
```

Or use a hosted provider directly by setting its API key, for example `OPENAI_API_KEY`, and running `rho --model openai/<model-name>`.

Then, in your project:

```sh
rho                       # interactive TUI
rho "fix the failing test"  # TUI, starting with a prompt
rho -c                    # continue the last session in this directory
rho -r                    # pick a session to resume
rho -p "summarize README.md"          # print mode: one turn, print the answer
git diff | rho -p "review this diff"  # piped input is added to the prompt
rho -p --json "list the TODOs" > events.jsonl  # stream events as JSON lines, ending with a result line
rho -p --max-steps 20 "fix the lint errors"     # stop with exit status 1 after 20 model responses
rho docs                  # list the docs pages and examples; rho docs settings prints every config key, rho docs tree one section
rho --mode rpc            # let another program drive Rho with JSON-RPC on stdin/stdout (docs/rpc.md)
rho export                # save the latest session here as an HTML page (also /export in the TUI and GUI)
rho key set openrouter    # store an API key in the system keychain (use it with "api_key_keyring")
```

In `--json` mode the last line is `{"type":"result","status":"done","answer":"...","steps":3,"usage":{...},"cost":0.01,...}`, so `tail -n 1` gives a script everything it needs. `rho -p` exits with status 1 when the turn does not finish (an error, a cancel, a blocked prompt or the step limit).

See [docs/configuration.md](docs/configuration.md) for all settings, and [examples/config.jsonc](examples/config.jsonc) (`rho docs config example`) for every key with its default.

## Features

- **Interactive TUI** built with Bubble Tea: streaming markdown, collapsible tool cards with live bash output, syntax-highlighted diffs (side by side on wide terminals), transcript search, themes.
- **Headless mode** for scripting and tests.
- **Desktop GUI** (`rho-gui`, early, a separate download): the same sessions and commands in a desktop window. See [docs/gui.md](docs/gui.md).
- **Providers:** any OpenAI-compatible Chat Completions endpoint (OpenAI, llama.cpp, Ollama, LM Studio, vLLM, OpenRouter, Gemini), plus the OpenAI Responses API and the Anthropic Messages API.
- **XML tool calling** for models and gateways without native tool calls, plus per-provider rate limits. See [docs/configuration.md](docs/configuration.md#models-without-native-tool-calling).
- **Tools:** `read`, `write`, `edit` (exact replacement, line endings preserved) and `bash` (process tree killed on cancel), plus read-only `grep`, `find` and `ls` that respect `.gitignore`. Choose them with `--tools` or the `tools` config key; see [docs/configuration.md](docs/configuration.md#tools).
- **Session tree:** sessions are append-only JSONL. Continue, resume, rewind, fork, browse every branch with `/tree`, or start a read-only side conversation with `/aside`.
- **Approval:** Rho asks before every `bash` command, edits outside the project and extension tools that are not read-only (`approval.mode`). See [docs/configuration.md](docs/configuration.md#approval).
- **Shell lines and colon commands:** `! cmd` runs a command line and attaches its output to your next message; a colon command (`:name`) runs a shell line you save in `tui.commands` (a pager, `tig`) in the terminal; `/shell` opens a shell. See [docs/configuration.md](docs/configuration.md#shell-lines).
- **Steering:** while the agent works, Enter interrupts after the current tool and Alt+Enter queues a follow-up.
- **Automatic compaction** when the context window fills up.
- **Transparent context:** `AGENTS.md`, `SYSTEM.md`, skills and prompt templates, with `/context` to see exactly what the model receives.
- **Extensions:** out-of-process, over JSON-RPC. Go source extensions run in a built-in interpreter, so no Go toolchain is needed; any other language works through a small manifest. See [docs/extensions.md](docs/extensions.md).

## Keys

| Key | Action |
|---|---|
| Enter | send (while working: steer) |
| Shift+Enter, Alt+Enter, Ctrl+J | new line (Alt+Enter while working: queue a follow-up) |
| Esc | cancel the current turn |
| Ctrl+C | cancel, clear the input, or press twice to quit |
| Ctrl+D | quit (on empty input) |
| Ctrl+X | remove the last attached shell-line output |
| Ctrl+O | expand tool output and diffs |
| Ctrl+T | show thinking |
| Ctrl+F | search the transcript |
| Ctrl+G | edit the input in `$VISUAL` or `$EDITOR` (GUI editors need a wait flag, e.g. `code --wait`) |
| PgUp/PgDn, mouse wheel | scroll |

Type `/docs` to browse and search the docs inside Rho: every command, key and setting, your models, tools and extensions, and the guides.

## Security

Rho does not sandbox anything. The model's tools and any extensions run with your user permissions. By default Rho asks before every `bash` command, edits outside the project and extension tools that are not read-only, but approval is a pause, not a boundary: an allowed command can do anything you can. Use a container or VM for untrusted work. Project-level extensions need your approval (and re-approval when they change). A project config cannot change providers, API endpoints or keys, the shell, enabled tools, `tui.commands` or the update check, and can only make approval stricter; see [docs/configuration.md](docs/configuration.md). Instruction files such as `AGENTS.md` load without approval; on a checkout you don't trust, use `--no-project-context` (and `--tools read` for a read-only run).

## License

MIT. Release archives include `THIRD_PARTY_LICENSES.txt` with the licences of the dependencies, and each release has SPDX SBOMs.

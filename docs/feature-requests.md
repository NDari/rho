# Feature requests

Ideas for Rho, mostly the TUI and GUI, that are not built yet, with the notes from discussing them. Nothing here is decided until it moves into the spec ([rho-spec.md](rho-spec.md)).

| # | Feature | TUI | GUI | Status |
|---|---|---|---|---|
| 1 | File restore and a changes view | yes | yes | to discuss |
| 2 | Edit the prompt in an external editor (Ctrl+G) | done | no | done |
| 3 | Notifications when a turn needs you | yes | yes | on hold |
| 4 | Sessions sidebar | no | yes | GUI only |
| 5 | Open another project (`/open`) | no | done | GUI only |
| 6 | Terminal in the GUI | no | yes | needs dependencies |
| 7 | Built-in source code for the model | core | core | to discuss |
| 8 | Shared theme set (UI, syntax highlighting, export) | done | done | done |
| 9 | Custom commands that run a program (`:diff`) | done | no | done |
| 10 | Rho's context for commands | yes | later | to discuss |
| 11 | Command output into the input box | yes | yes | to discuss |
| 12 | Command output attached to or sent as a message | yes | yes | to discuss |
| 13 | Background commands | yes | yes | to discuss |
| 14 | Commands in a tmux pane or popup | yes | no | to discuss |
| 15 | Commands on events (user hooks) | yes | yes | to discuss |
| 16 | Project commands with trust | yes | later | to discuss |
| 17 | Extensions that run terminal programs | yes | no | to discuss |
| 18 | Key bindings for commands | yes | yes | waits for remapping |
| 19 | Driving a running Rho from the shell | yes | yes | to discuss |
| 20 | Prefixes: `/` for Rho, `:` for commands, `! ` for shell lines | done | done | done |

## 1. File restore and a changes view

**To discuss.** A diff view of what the agent changed is wanted, especially in the GUI; restoring files on rewind has many edge cases to settle first.

### The idea

Today `/rewind` only rewinds the conversation and shows a banner that files on disk are not reverted (spec 7.5). The proposal is a store of file contents kept by Rho itself, not git:

- `edit` and `write` already read a file before changing it. They would save that content (or "did not exist") and the new content as blobs named by their hash, in a folder next to the session file, for example `~/.rho/sessions/<session>.files/`.
- The tool result entry records the path and both hashes. That is a new field on a new entry, so session files stay append-only.
- `/rewind` puts back the "before" content of every file changed after the chosen point, newest first, and deletes files the agent created.
- Since "after" is stored too, a `/tree` checkout could move the files to any branch: undo back to the common ancestor, then apply the other branch's changes.
- The same records give a **changes view**: the files changed in the last turn or the session, with their diffs, and a way to revert one file. In the GUI this could become a review pane where comments on lines are sent back as a follow-up message.

It works for any file content, but only `edit` and `write` write files today, so in practice it covers text.

### Not covered

- Changes made through `bash` (`sed -i`, `npm install`, `go generate`, `rm`, `git checkout`, ...).
- Changes made by the user or other programs in the meantime.
- Effects outside the project: databases, network calls, installed packages.

### The git alternative

Some harnesses snapshot the whole project into a hidden git repository before each turn. That also covers `bash`, but it needs a `git` binary (Rho has no external dependencies today), scans the whole tree on every snapshot (slow in large repositories), must decide what to do with ignored folders like `node_modules`, and snapshots files the agent never touched.

### Edge cases to settle

- **Conflicts:** the file changed after the agent wrote it (by the user, an editor, `bash`). Compare with the recorded "after" hash and skip and list such files instead of overwriting them? Offer to overwrite anyway?
- **Partial restores:** some files restore and others conflict. Is the rewind still done, and how is that shown?
- **Files outside the project folder:** the tools accept any path. Restore them, ask, or refuse?
- **Moves and deletes:** a `bash` `mv` or `rm` of a file the agent created or edited. The file is gone or somewhere else; what does restore do?
- **File modes, symbolic links and line endings:** restore the mode bits; write through or replace a link; keep CRLF files as they were.
- **Large files:** a size limit above which the content is not kept and the file is marked as not restorable.
- **Secrets:** blobs copy files such as `.env` into `~/.rho`. Same permissions as the session files? Excluded patterns?
- **Storage and cleanup:** when are blobs deleted (with the session, after some time, `/compact`)? Forks share blobs with the session they came from.
- **Two Rho instances in one project:** each only knows its own changes.
- **Windows:** files locked by another program.
- **Undo of a restore:** keep the pre-restore content too, so a mistaken rewind can be taken back?
- **Scope of the changes view:** last turn, whole session, current branch only, or the working tree compared with git `HEAD` when there is a repository.

## 2. Edit the prompt in an external editor (TUI)

**Done.** Ctrl+G opens the current input in `$VISUAL` or `$EDITOR` (falling back to `vi`, or `notepad` on Windows), as in other terminal agents. Rho writes the input to a temporary `.md` file, suspends the TUI while the editor runs (Bubble Tea's `tea.ExecProcess`) and puts the saved text back into the input. Not sent automatically. An empty file or a non-zero exit leaves the input unchanged.

Not needed in the GUI.

## 3. Notifications (both)

**On hold** until the macOS check below is done. Tell the user when Rho needs them while they are looking elsewhere. No core change is needed: the frontends already get `turn_end` and the UI requests.

### Design (agreed)

- **When:** a turn ends (done, failed after retries, or cancelled by an extension or RPC client, not by the user, who is there), or an extension asks a question (`ui/confirm`, `ui/select`, `ui/input`).
- **Only when the window is not focused.** Where focus is unknown (the terminal never reports it), notify only for turns that took more than about 10 seconds.
- **Content:** "Rho", the project folder name and what happened ("turn finished", "needs your answer"). Never the model's text, since notifications can show on a locked screen. In the GUI, clicking the notification brings the window forward.
- **On by default.**
- **TUI:** `tui.notify = auto | osc9 | osc777 | bell | off`. `auto` picks OSC 9 or OSC 777 from the terminal's environment variables (`TERM_PROGRAM` and similar) and falls back to the bell. Send one sequence, never both: terminals that support both would notify twice.
- **GUI:** a system notification, and on macOS perhaps a dock badge (not checked).

### What was checked (2026-11-24)

**TUI.** Bubble Tea v2 reports focus (`View.ReportFocus`, then `FocusMsg` and `BlurMsg`; in tmux this needs `focus-events on`). Escape sequences go out with `tea.Raw`; `x/ansi` has no notification helper, so the sequences are written by hand (OSC 777 is `ESC ] 777 ; notify ; title ; body ST` and has no escaping, so semicolons and control characters must be stripped). Since they are escape sequences, the notification shows where the terminal runs, so it works over SSH, unlike `notify-send` or D-Bus from Rho. Support, mostly from other projects' tables (only Ghostty's and kitty's from their own docs):

| Terminal | OSC 9 | OSC 777 |
|---|---|---|
| iTerm2 | yes | |
| kitty | yes (compatibility; its own is OSC 99) | |
| WezTerm | yes | yes |
| Ghostty | yes | yes (dropped while the surface is focused) |
| foot | | yes |
| VTE terminals (GNOME Terminal) | | only with Fedora's patch |
| Windows Terminal | no | 1.26 Preview and Canary only, off by default (`compatibility.allowOSC777`) |

No terminal answers a query for this, so `auto` must guess; stable Windows Terminal, Alacritty and stock GNOME Terminal get the bell. Inside tmux, OSC sequences need `allow-passthrough`; the bell passes through.

**GUI.** Wails v3.1.0 has a notifications service (`pkg/services/notifications`) with a pure-Go macOS file (`notifications_darwin_purego.go`), D-Bus on Linux through godbus (pure Go) and toasts on Windows, so it should build with `CGO_ENABLED=0`. On macOS it refuses to start without a bundle identifier: `Rho.app` has one (`gui/build/darwin/Info.plist`), a bare `rho-gui` (dev builds) does not, so that case must fail quietly.

### Still to check

- **macOS with an ad-hoc signed app.** Releases are ad-hoc signed unless the signing secrets are set (see [releasing.md](releasing.md)). No authoritative answer was found on whether macOS grants notification permission to an ad-hoc signed app downloaded from the internet; reports say only code-signed apps are allowed, and that ad-hoc signing may count. Test: build `Rho.app` ad-hoc signed, start it on a Mac, and see whether the permission prompt appears and a notification arrives.
- The Windows GUI toast and the Linux D-Bus notification, in real use.
- Terminals in the table not seen first hand.

References: [Ghostty VT reference](https://ghostty.org/docs/vt/reference), [kitty desktop notifications](https://sw.kovidgoyal.net/kitty/desktop-notifications/), [Windows Terminal OSC 777 issue](https://github.com/microsoft/terminal/issues/7718).

## 4. Sessions sidebar (GUI only)

**Ready.** `/resume` already picks a session, but only from the current folder. The GUI gets a sidebar, which can be hidden, that lists sessions from every project:

- grouped by project folder, newest first, with the title (first message or label), date, model and size,
- search by title and folder,
- rename (sets the label), delete (with a confirmation),
- picking a session in another folder switches to that project first, as `/open` does (see 5).

**Decided: no `/sessions` in the TUI.** It would overlap with `/resume` and only add the list across all projects. Picking a session from another folder would then need a project switch, which the TUI is not getting (see 5). In the terminal, `/resume` covers the current folder, and `rho --session FILE` or starting `rho -r` in the other folder covers the rest.

## 5. Open another project (GUI only)

**Decided: GUI only, and the GUI already has it.** The GUI has `/open` (with a folder dialog, or `/open path`). It is more useful there, since the GUI is often started from a launcher instead of in the project folder. In the terminal, starting `rho` in another folder does the same, so the TUI does not get `/open`, and the `/cd` idea is dropped.

Possible GUI additions: a list of recent project folders (the folders that have sessions) when `/open` has no path, next to the folder dialog.

## 6. Terminal in the GUI

**Needs dependencies.** A terminal panel at the bottom of the window, opened in the project folder, toggled with a key (Ctrl+` in many editors).

- Needs a pseudo terminal on the Go side (for example `creack/pty` on Linux and macOS, ConPTY on Windows) and a terminal widget in the frontend (for example xterm.js). Both are new dependencies to approve.
- A smaller first step: an **Open in terminal** action that starts the system terminal in the project folder.
- Later, the agent's `bash` output could be opened in the panel.

## 7. Built-in source code for the model

**To discuss.** The built-in docs (`rho docs`, installed in `~/.rho/docs/<hash>/`) let a model learn the extension API. Embedding the source code as well would let it check the details the docs leave out: the order hooks run in, timeouts, which fields are set when, and what happens on failure.

### The idea

- Embed the non-test `.go` files of `core/`, `cmd/`, `tui/` and `headless/`, plus `go.mod`, next to the docs, in a `source/` directory of the installed copy. Leave out tests, `gui/`, `Taskfile.yml`, CI and the docs about developing Rho.
- Cost: about 490 KB (roughly 0.5% of the `rho` binary), no tokens unless the model reads a file, and half a megabyte more per installed copy.
- It always matches the binary and works offline, which matters on locked-down machines that cannot reach the repository.
- The `rho-extensions` skill would give the exact version (`rho --version`) and the repository URL, so a model that is online can clone the matching tag to change Rho itself. The embedded source is a reference, not a build kit.

### Why not yet

- **Internals are not the API.** A model reading the source may build an extension on behavior that is not promised and changes between versions. If this is done, the skill must say that `extensions.md` defines the API and the source is only for checking details, and it may be worth embedding only the API's own definitions first (`core/ext/protocol.go` and `core/ext/yaegihost/api.go`, about 13 KB).
- Better docs may cover the same need: answering in `extensions.md` the questions a model would otherwise answer from the code.

## 8. Shared theme set (both, and the HTML export)

**Done.** Rho's own two themes were replaced by 17 public ones (Gruvbox, GitHub, Catppuccin, Tokyo Night, Rosé Pine, Solarized and Kanagawa in dark and light, plus Dracula, Nord and One Dark), each taken from its project's published palette and paired with its Chroma style. They live in `core/theme` as embedded JSONC files in the format of `~/.rho/themes/`, where a user theme starts from any `base`; roles a theme leaves unset are derived from its main colors. One `theme` setting (or `system`, with `theme_dark` and `theme_light`) drives the TUI, the GUI (CSS variables, and highlight.js colors from the Chroma style) and the HTML export (Chroma's HTML output for code). `/theme` previews each theme as the cursor moves in both frontends; the TUI paints the terminal's background, as Vim does. Unknown theme, base or Chroma names give a warning. See [configuration.md](configuration.md#themes).

### Not taken

- **bubbletint** (`github.com/lrstanley/bubbletint/v2`): over 770 schemes from iTerm2-Color-Schemes, with Chroma and Glamour mappings and following the terminal's theme. Its schemes are terminal palettes (the 16 ANSI colors plus foreground and background), so every Rho role would still be derived automatically, and 770 unchecked themes would vary in quality. It could come back later for "match my terminal".

## 9. Custom commands that run a program (TUI)

**Done.** `tui.commands` in the global config adds commands that run a program in place of the TUI, as `/shell` does, such as `:diff` for `git diff | bat` or `:log` for `tig` (`/diff` and `/log` before item 20), so Rho needs no diff viewer of its own; `/shell COMMAND` runs a command line once. See [configuration.md](configuration.md#colon-commands) and spec §10.

Decided while discussing it:

- **Pause:** Rho waits for a key after the program exits, since a short `git diff` (its pager quits by itself) or `ls` would otherwise flash and vanish. `"pause": false` turns it off for interactive programs.
- **Global config only**, for now: a project's commands would run whatever a cloned repository defines. Project commands would need the trust prompt that project extensions get.
- **The user's shell** runs the line, so it uses that shell's syntax.
- **Placeholders** as in prompt templates (`$ARGS`, `$1`), with the arguments as typed; without them, the arguments go at the end.
- **The session sees nothing** of what ran. Attaching a command's output to the next message could come later.
- **Settings window:** edited in the file, as `tui.keybindings` is, since the forms have no field for a map of commands.

## 10. Rho's context for commands

**To discuss.** Commands (item 9) and `/shell` know nothing about Rho today, which is what a tmux pane next to Rho already gives. Passing Rho's state in is what makes them more than that. Each run would get environment variables (or temporary files for long values):

- `RHO_SESSION`: the session file (JSONL), so a script can read the conversation.
- `RHO_LAST_REPLY`: a file with the last answer.
- `RHO_INPUT`: what is in the input box.
- `RHO_CHANGED_FILES`: the files the agent edited in this session or turn.
- `RHO_MODEL`, `RHO_PROJECT_ROOT`.

Examples: `/agentdiff` as `git diff -- $RHO_CHANGED_FILES | bat` (only what the agent touched), `/review` opening the changed files in `$EDITOR`, `/reply` showing the last answer in a Markdown viewer.

Open: one variable per value against one JSON file with everything; whether "changed files" means this turn or the whole session (maybe both); a list of paths in one variable needs a separator that survives every shell, so a file may be better. Small.

## 11. Command output into the input box

**To discuss.** A per-command `"output": "input"` puts what the command prints into the input box, as Ctrl+G already does for the editor. Nothing is sent.

Examples: `/pick` as `fd | fzf -m` inserting `@path` references for the files chosen; `/commit` as `git log --oneline | fzf` inserting a hash; `/dictate` running a speech-to-text tool; a prompt library picked with fzf.

Open: insert at the cursor or replace the input (maybe `"output": "replace"` as well); trimming the trailing newline; turning each line into `@path` for file pickers, or leaving that to the command. Small, and the most capability for the code it needs. With item 13 it also works in the GUI.

## 12. Command output attached to or sent as a message

**To discuss.** Two more output modes for colon commands:

- `"output": "attach"`: keep the output and attach it to the next message, shown in the input area as an attachment. For example `:test` runs the tests, then the user types "fix these". `! ` lines (item 20) already do this for a typed line, so this can reuse their attachment: the `<command>` block, the limits of the `bash` tool, the list above the input and Ctrl+X.
- `"output": "send"`: send the output as a message at once.

This is what item 9 left out ("the session sees nothing"), but per command and only when the command asks for it. Item 20 settled the size limit (cut as `bash` output is), where the attachment is saved (a text block in the user's message) and showing it before it is sent. Open: a command that needs a terminal has no output to capture, so `attach` fits commands that run without one (item 13), or the output has to be captured while the terminal shows it.

## 13. Background commands

**To discuss.** A per-command `"mode": "background"` runs the command without taking the terminal. Rho keeps running and shows the output as a notice in the transcript when the command ends (or only on failure).

Examples: a build, `notify-send`, a sync script. It also lets the GUI run commands, since it needs no terminal (today it lists colon commands as unavailable, item 20), and with item 11 a background command can fill the input.

Open: whether a running background command shows in the status bar; cancelling one; a time limit; whether its output is kept anywhere after the notice.

## 14. Commands in a tmux pane or popup

**To discuss.** A per-command `"mode": "pane"` (or a setting for `/shell`) runs the command in a tmux split (`tmux split-window`) or popup (`tmux display-popup`) when Rho runs inside tmux (`$TMUX` is set), so Rho stays on screen.

- A popup attached to a tmux session per Rho comes close to the persistent popup terminal first asked for with `/shell`: Esc-free toggling, state kept between opens. That session must be ended when Rho quits, and Rho can't end it if Rho is killed (see `/shell`).
- Other terminals with control commands (kitty, WezTerm) could come later.

Open: what happens outside tmux (fall back to `"terminal"`, or refuse); how output modes (items 11 and 12) work when the program runs in another pane.

## 15. Commands on events (user hooks)

**To discuss.** Commands that run when something happens instead of when typed, with `"on"`: turn end, an approval waiting, a turn failing, session start. They would usually run in the background (item 13).

Examples: `notify-send` on turn end or approval, which covers item 3 (notifications) without notification code in Rho; `gofmt` or a linter after each turn, with the output in the transcript.

These are the user's own hooks, beside extension hooks (spec §12). Open: which events; whether a hook can stop anything (probably not: extensions are for that); the context each event gives (item 10); not running a hook while the user is in `/shell`.

## 16. Project commands with trust

**To discuss.** Item 9 allows commands only in the global config, since a project's commands would run whatever a cloned repository defines. With the trust prompt project extensions get (spec §12.3), a repository could ship its own `/test`, `/run` or `/deploy-staging`.

Open: trust per project or per command; asking again when a command's line changes; how project commands show in `/help` (marked as the project's).

## 17. Extensions that run terminal programs

**To discuss.** An extension API call that hands the terminal to a program, as commands do, and returns its exit status and (optionally) its output. Extensions can already ask the user through prompts; this would let them build on terminal tools: fzf pickers, a lazygit step after a turn, an approval that opens each hunk in `vimdiff`.

It would also make commands shareable as extension packs instead of config entries. Open: TUI only (the GUI has no terminal, item 6), so extensions need to know whether it is available; which extension runtimes get it (spec §12).

## 18. Key bindings for commands

**Waits for key remapping** (`tui.keybindings` is read but not applied yet). Once keys can be remapped, a binding could run a command, for example `"ctrl+x d": "/diff"`. Open: the same key questions as Ctrl+T earlier: many combinations reach Rho only in some terminals.

## 19. Driving a running Rho from the shell

**To discuss.** Export a local socket (`RHO_SOCKET`) into `/shell`, commands and hooks, so that a script or the user in `/shell` can talk to the running Rho:

- `rho attach build.log`: attach a file to the next message.
- `rho say "why does this fail?"`: send a message.
- `rho input "..."`: put text in the input box.

RPC mode (`rpcmode/`, spec §11) already has a protocol for other programs to drive Rho; this would serve it on a socket for the running TUI (and GUI). It makes `/shell` a second way to drive Rho instead of a side room. The largest of these items. Open: which methods to offer (read-only first?); socket permissions (only the user); Windows (named pipes); what happens when two Rho processes run.

## 20. Prefixes: `/` for Rho, `:` for commands, `!` for shell lines

**Done.** See [configuration.md](configuration.md#shell-lines), spec §10 and §18. In the GUI, colon commands are listed but need a terminal, so they run only in the TUI. Before this, one `/` namespace held built-in commands, prompt templates, extension commands and the commands of `tui.commands` (item 9), so a name clash needed a rule (built-ins won, with a warning). Giving whatever runs a program its own prefix separates them:

- **`/`** talks to Rho: built-in commands, prompt templates and extension commands.
- **`:name args`** runs a configured command (`:diff main`) in the terminal, as `/diff` did before.
- **`! line`** runs a line in the user's shell and gives its output to the model with the next message.

Why:

- **Security:** a leading `:` or `! ` shows that a program will run, and no `/` command can run one. A clash can no longer turn a slash command into a program, and project commands (item 16) could not shadow a built-in.
- **Ergonomics:** the namespaces can't collide, so the "built-ins win" rule and its warning go away; each prefix gets its own short list.

Decisions:

- **No migration.** `/diff` for a configured command stops working and becomes `:diff` (Rho is before 1.0).
- **Prefixes count only at the start of the input.** `:cmd` or `! ` later in a message is sent as written, as with `/`.
- **`! ` mode:** when the input starts with `! ` (an exclamation mark and a space), whether typed, pasted or recalled from history, the input switches to shell mode: the `! ` is removed, the input box changes color, and a line says that the command will run and its output will go to the model. Pasted text behaves like typed text, so the color always warns that Enter will run something. `!cmd` without the space is an ordinary message. A message that starts with `! ` can't be sent as written; that is accepted.
- **Running it:** Enter runs the line with the user's shell (`$SHELL -c`, Git Bash on Windows), as `/shell COMMAND` does, without a terminal: the output streams into a card in the transcript. It does not start a turn. The result (command line, exit status, output) is attached to the next message the user sends (a prompt, a steering message or a follow-up), shown as a removable attachment in the input area, so several commands can be run before asking about them, and removing one keeps it from the model. A command may run while a turn runs.
- **Output limits:** as for the `bash` tool: `bash.timeout`, the last 2000 lines or 50 KB, the full output in a temporary file. ANSI color codes are stripped from what the model gets.
- **In the session:** the attachment is a text block in the user message (`<command line="..." exit="N">`), as `@file` contents are, so the session format does not change. The transcript, a resumed session and the HTML export show it as a command card.
- **No approval and no tool hooks:** the user typed the command. Extensions see the attachment in `user_message` when the message is sent.
- **Interactive programs** use `/shell`, `/shell COMMAND` or a colon command; `! ` never gets a terminal.
- **`:` mode:** the input changes color (a different one from `! `) once the line starts with `:` and a letter and the name matches a command or the start of one. The `:` stays visible, with a fuzzy-matched list of the configured commands below it. `:word` that names no command gives an error and is not sent, so a typo never reaches the model; `::` at the start sends the rest as written. `:)` (no letter after the colon) is sent as written.
- **Esc:** kills a running `! ` command; otherwise, in `! ` or `:` mode, leaves the mode and keeps the text as an ordinary message; otherwise cancels the turn as today. Backspace in an empty `! ` input also leaves the mode.
- **History:** one history file. Lines are saved with their prefix, so recalling one restores its mode; when the input starts with `! ` or `:`, Up and Down step only through lines with that prefix.
- **Colors:** the theme's warning color for `! ` and its tool-name color for `:` (the accent was already the border while the agent works), to adjust after trying them.
- **Search:** fuzzy matching (a library such as `sahilm/fuzzy`) for the `:` list and for `/` completion, with prefix matches first.
- **Frontends:** running a `! ` line and building the attachment live in `core/app`, so the GUI behaves the same. In the GUI, colon commands that need a terminal are shown disabled, with the reason, until background commands (item 13). Headless and RPC modes send prompt text as written: the prefixes are a feature of the input box.
- **Item 12** (`"output": "attach"` for colon commands) can reuse the `! ` attachment.

### Suggested order (items 10 to 19)

1. Items 10 and 11: small, and they open the most.
2. Items 13 and 15: background commands and events, which bring notifications (item 3).
3. Item 12, once commands may feed the model.
4. Item 14.
5. Items 17 and 19: larger designs, each to discuss on its own.

## Other ideas from the same review

Mentioned while comparing Rho with other harnesses and editors, not requested yet:

- **Images:** paste or drop a screenshot into the input for models with `supports_images`. In the TUI, paste an image path or read an image from the clipboard.
- **Edit an earlier prompt and send it again** in one step, instead of `/rewind` and retyping.
- **Custom key bindings in the TUI:** `tui.keybindings` is read but not applied yet.
- **GUI command palette** (Ctrl+K).

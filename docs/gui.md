# Rho GUI

`rho-gui` is a desktop frontend for Rho. It uses the same configuration, sessions, skills, prompt templates and extensions as the `rho` command, so you can move between the two: a session started in the terminal can be resumed in the GUI and the other way around.

> **Status:** early. The GUI covers the main workflow (chat, tool cards, diffs, sessions and branching, settings, extensions) but has rough edges.

## Running

```sh
rho-gui                 # the current directory (or your home directory when started from a launcher)
rho-gui path/to/project
rho-gui -c              # continue the last session in the directory
rho-gui -m openai/<model-name>  # pick a model
rho-gui -session FILE   # open a specific session file
rho-gui -no-extensions
rho-gui -no-project-context  # ignore the project's .rho directory and AGENTS.md (untrusted checkouts)
rho-gui -tools read,grep,find,ls  # the built-in tools to offer
rho-gui -system-file FILE  # replace the system prompt (-append-system-file FILE adds to it)
rho-gui -version
```

Configure models in `~/.rho/config.jsonc` first, as described in the [README](../README.md#quick-start) and [configuration.md](configuration.md). If Rho cannot start (for example because no model is configured yet), the window shows the error with an example configuration for a local llama.cpp server. When there is no config file yet, **Create the config file with this example** writes it and opens the project; otherwise fix the file and press **Try again**.

To work in another project, use `/open` (or **Open another folder…** in an empty conversation) to pick a folder. `/open path/to/project` skips the dialog. Switching starts a new session in that folder.

## Requirements

The GUI draws its window with the system webview, which must be installed:

| Platform | Needs |
|---|---|
| Windows 10/11 | WebView2 (included with current Windows versions) |
| macOS | nothing extra |
| Linux | GTK 4.8+ and WebKitGTK 6.0 (2.40+), e.g. `libgtk-4-1` and `libwebkitgtk-6.0-4` on Debian and Ubuntu, `gtk4` and `webkitgtk-6.0` on Arch |

The `rho` command needs none of these; it stays a single static binary.

The GUI downloads contain both `rho-gui` and `rho`, and `Rho.app` has both inside. Keep the two side by side: the GUI uses `rho` to run Go extensions, which starts them faster and with less memory than running them through `rho-gui`.

## Installing

Each [release](https://github.com/NDari/rho/releases/latest) has the GUI downloads next to the `rho`-only ones:

| Platform | File |
|---|---|
| macOS (Apple silicon) | `Rho_<version>_macos.zip` |
| Linux (x86-64) | `rho-gui_<version>_linux_amd64.tar.gz` |
| Windows (x86-64) | `rho-gui_<version>_windows_amd64.zip` |

- **macOS:** unzip the file and move `Rho.app` to Applications. Unless the release is signed and notarized, macOS blocks the first start; allow it under System Settings, Privacy & Security, or remove the quarantine flag with `xattr -dr com.apple.quarantine /Applications/Rho.app`. For the terminal, install `rho_<version>_darwin_arm64.tar.gz` as well; the `rho` inside `Rho.app` is for the GUI and is updated with it.
- **Linux:** unpack the archive and put `rho-gui` and `rho` together in a folder on your `PATH`, for example `~/.local/bin`. That `rho` is the same as the one in `rho_<version>_linux_amd64.tar.gz`, so it also gives you the TUI. For an entry in the application menu with the Rho icon, install the files from the archive's `linux/` folder:

  ```sh
  mkdir -p ~/.local/share/applications ~/.local/share/icons/hicolor/scalable/apps
  cp linux/io.github.ndari.rho.desktop ~/.local/share/applications/
  cp linux/io.github.ndari.rho.svg ~/.local/share/icons/hicolor/scalable/apps/
  ```

  Wayland desktops take the window icon from this entry, so without it the window shows a generic icon.
- **Windows:** unzip the file and keep `rho-gui.exe` and `rho.exe` together.

## Updating

Release builds look for a new version once a day. When there is one, a notice in the top right corner offers **Update and restart**: Rho downloads the release, checks it against the release's checksums, replaces `rho-gui` and `rho` (or `Rho.app`) and opens again in the same folder and session. The button waits while the agent is working. **Later** hides the notice until the next start.

The GUI keeps the result of its last check in `~/.rho/update-gui.json`. When the folder the GUI runs from is not writable, the update goes to `~/.local/bin` (`~/Applications` for `Rho.app`, `%LOCALAPPDATA%\Programs\Rho` on Windows) and the notice says what to do about the old copy and your `PATH`. On Linux, a desktop entry that starts `rho-gui` from the old folder keeps starting the old copy until you change it. See [configuration.md](configuration.md#updates) to turn the check off.

## Using it

The window works like the TUI:

- **Enter** sends, **Shift+Enter** or **Alt+Enter** adds a line. **↑** and **↓** on the first or last line go through earlier prompts.
- While the agent works, **Enter** steers it (interrupts after the current tool), **Alt+Enter** queues a follow-up and **Esc** (or the Stop button) cancels.
- Type `/` for commands: `/model`, `/new`, `/clear`, `/open`, `/resume`, `/rewind`, `/fork`, `/tree`, `/aside`, `/back`, `/compact`, `/context`, `/label`, `/copy`, `/export`, `/theme`, `/config`, `/extensions`, `/reload`, `/docs` and `/quit`, plus prompt templates and extension commands. **Tab** completes a command. Start a message with `//` to send one that begins with a slash.
- The sidebar lists this project's sessions, newest first; click one to resume it. **New session** is at the top and **Settings** at the bottom. The arrow next to New session hides the sidebar.
- `@path` attaches a file, as in the TUI; typing `@` completes paths, matched fuzzily against the project's files, and so does typing `./` or `../`, which inserts a plain path. **Esc** hides a completion.
- `!` and a space at the start of the message box runs the line in your shell, as in the TUI: the box turns the warning color, **Enter** runs the line, its output shows in a card and goes to the model with your next message or prompt template (shown above the box until then; **Ctrl+X** or the × removes it). Opening another session drops it, and a line still running then is not attached. **Esc** stops a running line or leaves the mode. See [Shell lines](configuration.md#shell-lines).
- Colon commands (`:name`, set in `tui.commands`) run in a terminal, which the GUI does not have: typing `:` lists them, but they run only in the TUI. Start a message with `::` to send one that begins with a colon.
- Before `bash` commands, edits outside the project and extension tools that are not read-only, an approval card asks first (`approval.mode`): it shows the command, or the diff an edit would make, and the answers yes, yes for the session, no, and no with a reason. The arrow keys and **Enter** choose, **Esc** is no. See [Approval](configuration.md#approval).
- `/docs` opens the docs: every command, key and setting, your models, tools and extensions, and the guides, with a search field that covers every page (**Enter** and **Shift+Enter** move between matches, across pages). `/docs TOPIC` opens a page or a section, such as `/docs tree`. **Esc** returns.
- **Ctrl+F** finds text in the conversation (**Enter** and **Shift+Enter** move between matches). Collapsed tool output is not searched; **Ctrl+O** expands it.
- Click a tool card's header to expand or collapse it. **Ctrl+O** expands all of them, **Ctrl+T** shows the model's thinking.
- Code and tool output use a bundled font, JetBrains Mono NL, with Nerd Font icons, so nothing needs installing. Its licences are in the `fonts` folder of the download (in `Rho.app`, `Contents/Resources/fonts`).
- `/theme` lists the themes and shows each one as you move through the list (or hover it); Enter saves it, Esc puts back the one you had. The `theme` setting is shared with the TUI; `system` follows the system's light or dark mode with `theme_light` and `theme_dark`. See [Themes](configuration.md#themes).
- Links in answers open in your browser.

## Settings

**Settings** in the sidebar (or `/config`) changes everything in the config files with forms: the default model, retries, themes, tools, compaction, extensions, the terminal's settings, and the providers with their models. `/config KEY VALUE` still sets one value directly.

- **Global** edits `~/.rho/config.jsonc`, which applies everywhere. **This project** edits the project's `.rho/config.jsonc`, which wins over it. When git doesn't ignore the project file, a note says that changes may be shared with everyone who works on the repository.
- Each field shows, greyed out, the value that applies when the file doesn't set it. **Use the default** (or **Use the global value**) removes it from the file. When the project overrides a global value, the global field says so.
- A change is saved as soon as you make it, or with **Save** in a provider's or model's form. Only what changed is written, so the file's comments stay, and the open session picks up the change at once. Extensions you turn on or off start or stop on `/reload`.
- Under **Providers**, each card shows a provider's API, URL, models and where its API key comes from (a variable that is set, or the system keychain). Open one to change it, rename it (its models move with it), remove it, or use **Test connection**, which asks the server which models it offers. **Add a model** can fill itself in from that list; Anthropic's API also gives the context window, output limit and whether the model thinks and reads images. Built-in providers (`openai`, `openrouter`, `gemini`, `anthropic`) only need models; changing their settings overrides the built-in ones, and **Reset to built-in** removes the override.
- In a project, provider settings are read-only, and so are the shell, the list of built-in tools, `approval.allow_tools` and the update check: a repository can't redirect your API keys, run a program of its choice or silence updates. A project can add models to a provider, turn tools off, make `approval.mode` stricter and lower `bash.max_timeout`.
- A change Rho would refuse to load (a model ID used twice, a default model that doesn't exist, a provider without a URL) is not saved, and the form says why. If the file changed on disk since the window read it, reload and try again.
- The API key itself is best kept in the system keychain or in the environment variable the provider names. A provider's form can store the key in the keychain (macOS Keychain, the Secret Service on Linux, Windows Credential Manager): paste it next to **Keychain account** and choose **Store in keychain**, then save the provider. Variables set only in your shell's startup files don't reach programs started from the desktop: set the variable in your desktop session's environment (on Linux, a file in `~/.config/environment.d/`, then log in again), or start `rho-gui` from a terminal. A variable that is set wins over the keychain.
- **Open the file** opens the config file in your editor, for what the forms don't cover: `tui.commands` and key bindings.
- When Rho can't start (for example, no model is configured yet), the start-up screen has **Open the settings**; closing them tries to start again.

## Building from source

You need Go 1.27.4 or newer and Node.js 22.12 or newer. From the repository root:

```sh
cd gui/frontend
npm ci
npm run build    # generates the Go bindings and builds the web assets into dist/
cd ..
CGO_ENABLED=0 go build -tags purego,production -o rho-gui .
```

With [Task](https://taskfile.dev), `task build` does this (and builds `rho`) into `bin/`, and `task gui` also starts the GUI; see the [README](../README.md#working-on-rho) for the other tasks.

The GUI is built with [Wails](https://wails.io) v3 and its pure-Go backend (the `purego` tag), so no C compiler is needed and you can cross-compile with `GOOS` and `GOARCH`. On Windows, add `-ldflags "-H windowsgui"` so no console window opens.

The icons are generated from `gui/build/appicon.svg` with `sh gui/build/icons.sh`. Release builds also run `gui/build/windows/syso.sh`, which adds the icon, a high-DPI manifest and version information to the Windows program, and `gui/build/darwin/bundle.sh` (on macOS), which builds `Rho.app`. A plain `go build` from source has no version, so it does not look for updates; `task install` builds take their version from the commit and do.

The GUI lives in its own Go module (`gui/`), so building or testing the rest of Rho never needs Wails or the webview libraries. See section 18 of the [design spec](rho-spec.md) for how it is put together.

## Signing macOS releases

See `docs/releasing.md` in the repository for the secrets that turn on signing and notarization.

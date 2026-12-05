# Commands

Commands are named by how you type them:

- **Slash commands** (`/name`) are run by Rho. There are three kinds:
  - **Built-in commands**, described below.
  - **Prompt templates:** markdown files in `~/.rho/prompts/` and `.rho/prompts/` become commands of their own (`/name args`), with `$ARGS`, `$1`, `$2`… replaced by the arguments.
  - **Extension commands:** extensions can add commands; `/extensions` shows which extension adds what.
- **Colon commands** (`:name`) are shell lines you save under a name in `tui.commands` of the global config, such as `:diff` for `git diff $ARGS | bat`. They run in the TUI's terminal, so the GUI lists them but can't run them. See the Colon commands section of the configuration guide.
- **Shell lines:** `!` and a space at the start of the input runs the line in your shell, and its output goes to the model with your next message.

Type `/` or `:` at the start of the input to list the commands; completion narrows the list as you type and Tab accepts one. A command counts only at the start of the input: to send a message that begins with a slash or a colon, start it with `//` or `::`.

`/docs commands` (or `rho docs commands`) also lists the prompt templates, extension commands and colon commands available here, with their descriptions.

Most commands that change the conversation wait until the agent is idle: press Esc to cancel a turn first.

## /model

`/model` · `/model ID` · `/model provider/name`

Switch the model for the next requests. Without an argument it lists the configured models, with the current one marked. The switch is saved in the session, so resuming it later goes back to this model. `default_model` (set with `/config`) chooses the model for new sessions.

## /new

`/new`

Start a new, empty session in a new session file. The old session stays as it was, and `/resume` can open it again. The model, settings and extensions stay; session approval grants and shell output waiting to be sent are dropped.

## /clear

`/clear`

Empty the conversation, staying in the same session file. The earlier messages are not deleted: they become a branch that `/tree` can go back to. The model, session approval grants and the session cost stay; shell output waiting to be sent is dropped. In `/resume`, the session is then named after the first message sent after the clear, unless it has a label.

Use `/new` when you start on something unrelated, and `/clear` for a fresh start on the same task.

## /resume

`/resume`

List the other sessions of this directory, newest first, and open the one you pick. Each shows its title (its label, or its first message), date, size and model. `rho -r` does the same at start, and `rho -c` reopens the latest one.

## /rewind

`/rewind`

Go back to before one of your earlier messages and put its text back in the input, so you can edit it and send it again. Only the conversation goes back: **files on disk are not changed**. The messages after that point stay in the session as a branch (see `/tree`).

## /fork

`/fork`

Copy the conversation, up to a message you pick (or all of it), into a new session file and switch to it. Both sessions then go on separately.

## /tree

`/tree`

Browse every branch of the session (from `/rewind`, `/clear` and side conversations) and move to any entry. Ctrl+L labels the selected entry; labels name sessions in `/resume`. Moving changes only the conversation, not files on disk.

## /aside

`/aside`

Start a side conversation from the current point: the model sees the whole conversation so far but gets only the read-only tools, and nothing said in the side conversation joins the main one. Use it to ask a question without derailing the task. `/back` returns.

## /back

`/back` · `/back NOTE` · `/back --summarize`

Return from a side conversation to the main one. A note, if given, is carried into the main conversation. `--summarize` (or `-s`) asks the model to write the note and puts it in the input for you to edit before you send it.

## /compact

`/compact`

Summarize the older part of the conversation now, to free room in the context. The most recent messages are kept word for word. Rho also compacts by itself when the context nears the model's limit (`compaction.auto`). The original messages stay in the session file.

## /context

`/context`

Show what is sent to the model and roughly how many tokens each part takes: the system prompt and its files (`SYSTEM.md`, `APPEND_SYSTEM.md`, `AGENTS.md`), the tool definitions and the conversation, against the model's context window.

## /label

`/label TEXT` · `/label`

Label the current position in the session. The latest label names the session in `/resume`. Without text, the label is removed.

## /copy

`/copy` · `/copy all`

Copy the last answer to the clipboard, or with `all` the whole conversation as markdown (tool results left out).

## /export

`/export` · `/export FILE`

Save the conversation as one self-contained HTML page, by default `rho-<session>.html` in the working directory. `rho export` does the same from the command line.

## /theme

`/theme` · `/theme NAME`

Change the color theme. Without a name it lists the themes, previewed as you move. `system` follows the terminal's or the system's light or dark mode, with `theme_dark` and `theme_light`. The choice is saved in the global config.

## /config

`/config` · `/config KEY VALUE`

Change settings. In the TUI, `/config` lists the settings that can change while Rho runs and Enter moves one to its next value; in the GUI it opens the settings window, which covers every key except `tui.keybindings` and `tui.commands`. `/config KEY VALUE` sets a value directly, such as `/config bash.timeout 300`. Changes apply at once and are saved to the global config file, keeping its comments. The Settings page of the docs lists every key.

## /extensions

`/extensions`

List the extensions found, with their status and what they add, and turn them on or off (Enter). In the TUI, Tab shows an extension's details. The choice is saved in `extensions.disabled`.

## /reload

`/reload`

Restart the extensions and read the skills, prompt templates and context files again, after you change them. The system prompt is rebuilt with the next request.

## /shell

`/shell` · `/shell COMMAND`

TUI only. Open your shell in the working directory; exit it to return to Rho. With a command, run just that command line and wait for a key so you can read its output. Nothing done in the shell goes into the session; use a `!` line to give output to the model.

## /open

`/open` · `/open PATH`

GUI only. Open another project folder in the same window, with a new session. Without a path it asks for a folder.

## /docs

`/docs` · `/docs TOPIC`

Open these docs. A topic opens a page (`/docs settings`, `/docs config example` for an example config with every key at its default) or the section with that heading (`/docs tree`). Search covers every page. Esc returns to the session. `/help` does the same, and `rho docs` prints the same pages in a terminal.

## /keybindings

`/keybindings`

TUI only. Open the Keys page of the docs, which lists every key binding. `/keys` does the same.

## /quit

`/quit`

Quit Rho. A running turn is cancelled and the session is saved. `/exit` and `/q` do the same.

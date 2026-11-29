# Approval before tools run (proposal)

**Status: step 1 built** (see "Work, in order"): the policy, the record, headless and RPC behavior, and a simple prompt dialog in the TUI and GUI. The current behavior is in the spec (§5, Approval). This file keeps the reasons and the remaining steps. It answers "Approval: whether, and in core or as an extension" in [todo.md](todo.md#approval-whether-and-in-core-or-as-an-extension-to-discuss). When it is built, the result moves into the spec (§5 tools, §13 security model) and this file goes away.

## Decisions

| # | Question | Decision |
|---|---|---|
| 1 | Core or extension? | **Core** mechanism and policy; extensions can still block or rewrite calls in `before_tool_call`, which runs first. |
| 2 | Default mode? | **`auto`** in the TUI and GUI: ask before every `bash` call, every `edit` and `write` (inside the project or not), and extension tools that are not read-only; no prompts for reads. `strict` also asks before reads; `off` gives today's behavior. (Edits inside the project ran without asking at first; they ask since, as every file change should be seen.) |
| 3 | Can `bash` calls be allowed by pattern? | **No.** Every `bash` call asks (see "What it is not"). The only grant is "allow all `bash` for this session", and the prompt says what that means. |
| 4 | Headless (`rho -p`)? | **Unchanged by default** (no prompts, everything runs): it is for automation, which should run in a container. `--approval deny` turns every would-be prompt into a refusal, for runs on untrusted input. |
| 5 | RPC mode? | Clients that say they can answer approvals get `ui/approve`; others behave like headless. |
| 6 | What does "No" do? | Ends the turn, so the model cannot work around the refusal. "No, and say why" sends the reason to the model instead and lets the turn go on. |
| 7 | Where are session grants kept? | **In memory only**, cleared by `/new`, `/resume` and `/fork`, never in the session file, so reopening a session does not reopen its permissions. |
| 8 | Can a project config loosen approval? | **No.** A project may only make it stricter. |
| 9 | Extension tools? | Rho cannot see what an extension tool does, so it goes by the tool's own `read_only` declaration (below). |

## What it is not

Approval is not a sandbox, and no analysis of a command can make it one:

- Once a `bash` call runs, it can do anything the user can. A command can hide what it does (`echo ... | base64 -d | sh`), build it up across calls, or run a script written a step earlier.
- Even a command that looks harmless runs code the model controls: `go test`, `make`, `npm test` and `python script.py` run whatever the model just wrote into the project. That is why there is no allowlist of "safe" commands: allowing `go test` would allow anything the model can put in a test file.
- Approving every call is still only as good as the reading. Approving `go test ./...` approves the tests as they are now, and prompts that come all the time get approved without being read.

What approval gives is a pause before each action the user has not allowed, a record of what ran and who allowed it, and a way to stop a turn that is going wrong. Containing a model that tries to get around it needs a sandbox: a container or VM today, perhaps OS-level confinement in Rho later ([todo.md](todo.md)). The docs and the prompt for "allow all `bash`" say so.

## Where it sits

In `Agent.execute` (`core/agent/agent.go`), after the `before_tool_call` hooks and before the tool runs:

1. Hooks run as today. An extension can block the call or rewrite its arguments.
2. Approval looks at the **final** arguments, so no later hook can change a call after the user said yes.
3. If the policy says ask, the agent emits an `approval_request` event and asks the frontend through `ext.UI`, then waits without a timeout. Cancelling the turn (Esc) cancels the prompt.
4. The decision is emitted as `approval_end` and recorded with the tool result in the session (below).

Parallel batches are unaffected in `auto`: only read-only tools run together, and they do not ask. In `strict`, where reads ask too, prompts are shown one at a time.

A steering message sent while a prompt is open counts as "No, and say why" with the message as the reason, so typing a correction works as it does elsewhere.

## The policy

Every call falls into one class:

| Class | Which calls | `off` | `auto` | `strict` |
|---|---|---|---|---|
| read | `read`, `grep`, `find`, `ls`, and extension tools that declare `read_only` | run | run | ask |
| edit inside | `edit`, `write` on a path inside the project root | run | ask | ask |
| edit outside | `edit`, `write` on a path outside the project root (after resolving `..` and symbolic links) | run | ask | ask |
| bash | every `bash` call | run | ask | ask |
| other | extension tools that do not declare `read_only`, unless in `approval.allow_tools` | run | ask | ask |

```jsonc
{
	"approval": {
		"mode": "auto",         // off, auto or strict
		"allow_tools": ["deploy_preview"], // extension tools that never ask (global config only)
	},
}
```

**Project config** may set a stricter `mode` (`strict` over `auto` over `off`) but not `allow_tools`, so a repository cannot allow its own tools. This fits the existing restricted keys (spec §13).

### Extension tools

An extension tool runs in the extension's own process, not through Rho's `bash` or `read`: a Go extension under Yaegi has the whole standard library (`os/exec`, files, network), and an executable extension can be written in anything. Rho sees only the call's arguments and its result, so it cannot tell whether a tool runs commands or reads outside the project, and reading an extension's source for that would be easy to get around.

What it has is the tool's own `read_only` declaration (already in the protocol, used to pick the tools of side conversations). It is the author's claim, not something Rho checks, but installing an extension, or approving a project's, is already the decision to trust its code. So:

- tools that declare `read_only` run without asking in `auto` and ask in `strict`, like the built-in reads;
- other tools ask in `auto`, with the tool's name and arguments in the prompt;
- "allow this tool for the session" is an honest grant here, unlike for `bash`, since it covers one named tool;
- `approval.allow_tools` (global config only) allows named tools for good, such as a search tool whose author did not mark it.

An extension's hooks and commands run without the model choosing them, so approval does not apply to them; installing the extension is that decision.

## The prompt

A new request beside `ui/confirm` and `ui/select`, `Approve` on `ext.UI`, with structured fields so each frontend can draw a proper card:

- the tool, the class, and whether the path is inside the project;
- the command for `bash`, the path and a **diff preview** for `edit` and `write` (the tools compute the change without writing it), or the arguments of an extension tool;
- the model's short text before the call, if there is one.

Answers:

| Answer | Effect |
|---|---|
| Yes | Run this call. |
| Yes for the session | Run it and do not ask again until the session changes, for this class: all `bash` (the prompt says this allows any command), edits inside the project, edits outside it (each its own grant), or this one extension tool. |
| No | Do not run it and end the turn; the model gets "The user declined this call." |
| No, and say why | Do not run it; the model gets the reason as the tool result, and the turn goes on. |

- **TUI:** a card above the input, like the tool cards, with the command, diff or arguments, and the answers as a list. There are no one-key answers, so a stray key cannot approve: the selection starts on "No", the arrow keys move it, Enter confirms it and Esc is "No".
- **GUI:** the same card, with the answers as buttons and the same keys, and the window asks for attention.
- **Notifications** (feature request 3) get their "needs your answer" case from `approval_request`.

## Headless and RPC

- **`rho -p`:** no prompts. The default `--approval allow` runs everything, as today. `--approval deny` turns every call that would ask into a refusal ("Declined: approval needed and no one to ask"). The result line counts declined calls.
- **RPC mode:** a client that sends `{"capabilities": {"approve": true}}` in `initialize` gets `ui/approve` requests with the fields above, and the configured policy applies. Other clients behave like headless (`allow` unless started with `--approval deny`), so existing clients keep working.
- **Extensions** do not get `ui/approve`; they keep `before_tool_call` and `ui/confirm`.

## Record

Each tool result entry gets an `approval` field: `"policy"` (no prompt was needed), `"user"` (allowed), `"session"` (allowed by an earlier session grant), `"config"` (`approval.allow_tools`), `"declined"`, or `"declined_headless"`. It is a new field on a new entry, so session files stay append-only. `/export` shows it on the tool card, and `rho -p --json` reports it in `tool_end`. This is an audit trail of what ran and who allowed it.

## Edge cases

- **Symbolic links and `..`:** "inside the project" is decided after resolving the path, so `./link-to-home/.bashrc` counts as outside.
- **New files:** `write` to a path that does not exist yet is classed by its resolved parent folder.
- **Side conversations:** offer only read-only tools, so they ask only in `strict`.
- **Model switch or `/reload` with a prompt open:** both wait for the turn, as today.
- **Long waits:** the turn's duration includes the wait, and the status bar shows "waiting for approval".
- **Changing the mode while a prompt is open** (`/config approval.mode off`) answers it with Yes.

## Work, in order

1. **Done.** Core: classes, policy and config (with the project rule), the `Approver` the TUI and GUI set (`agent.SetApprover`, not on `ext.UI`, which extensions use), the events, session grants, the record, and `--approval` for headless and RPC mode. Tests for every class and mode, the answers, fail-closed behavior, steering and cancelling. The TUI and GUI got a simple dialog in the meantime.
2. **Done.** The approval card with diff previews in the TUI and GUI (`Preview` on `edit` and `write`).
3. **GUI:** the card and the settings fields are done; the window asking for attention remains.
4. **RPC:** the capability and `ui/approve` in [rpc.md](rpc.md).
5. **Docs:** spec §5 and §13, configuration.md, and the `guard.go` example reworded as a way to add rules on top.

A medium change: step 1 is the bulk, steps 2 and 3 are UI work about the size of the existing tool cards.

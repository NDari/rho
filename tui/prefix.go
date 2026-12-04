package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
)

// This file holds the input prefixes besides "/": "! " runs a line in the
// user's shell and attaches its output to the next message, and ":name"
// runs a command of tui.commands in the terminal.

// shellPrefix switches the input to shell mode when it starts the input.
const shellPrefix = "! "

// runningCommand is a "! " line while it runs.
type runningCommand struct {
	cancel context.CancelFunc
	item   *toolItem
}

// commandDoneMsg reports that a "! " line finished.
type commandDoneMsg struct {
	out  app.CommandOutput
	item *toolItem
	// gen is the model's sessionGen when the line started.
	gen int
}

// inputText is the input as typed, with "! " in front in shell mode.
func (m *Model) inputText() string {
	if m.shellMode {
		return shellPrefix + m.input.Value()
	}
	return m.input.Value()
}

// setInput replaces the input; text starting with "! " switches to shell
// mode, as typing it does.
func (m *Model) setInput(text string) {
	m.shellMode, m.literal = false, false
	m.input.SetValue(text)
	m.afterInputChange()
}

// checkMode switches to shell mode when the input starts with "! ",
// however it got there (typed, pasted or recalled), and ends the literal
// state of a ":" line once the input no longer starts with ":".
func (m *Model) checkMode() {
	val := m.input.Value()
	if !m.shellMode && strings.HasPrefix(val, shellPrefix) {
		m.shellMode = true
		m.literal = false
		m.input.SetValue(strings.TrimPrefix(val, shellPrefix))
		m.dirty = true
	}
	if m.literal && !strings.HasPrefix(m.input.Value(), ":") {
		m.literal = false
	}
}

// colonLine reports whether the input is a ":name" command line: a colon
// and a letter at the start, not left as a message with Esc.
func (m *Model) colonLine() bool {
	return !m.shellMode && !m.literal && isColonCommand(m.input.Value())
}

func isColonCommand(s string) bool {
	rest, ok := strings.CutPrefix(s, ":")
	if !ok {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsLetter(r)
}

// colonMatches reports whether the ":" line names a command, or the start
// of one while the name is still being typed; the input box then shows
// the command color.
func (m *Model) colonMatches() bool {
	if !m.colonLine() {
		return false
	}
	name, _, hasArgs := strings.Cut(strings.TrimPrefix(m.input.Value(), ":"), " ")
	if hasArgs || strings.Contains(name, "\n") {
		_, ok := m.commands[strings.TrimSpace(name)]
		return ok
	}
	for n := range m.commands {
		if strings.HasPrefix(strings.ToLower(n), strings.ToLower(name)) {
			return true
		}
	}
	return false
}

// leaveMode leaves shell mode, or turns a ":" line into an ordinary
// message, keeping the text. It reports whether there was a mode to leave.
func (m *Model) leaveMode() bool {
	switch {
	case m.shellMode:
		m.shellMode = false
	case m.colonLine():
		m.literal = true
		m.comp = nil
	default:
		return false
	}
	m.dirty = true
	m.updateCompletion()
	return true
}

// escapeForInput returns text that was sent as a message in the form that
// sends it again as one: a leading "/" or ":" command is escaped by
// doubling it.
func escapeForInput(text string) string {
	switch {
	case strings.HasPrefix(text, "/"):
		return "/" + text
	case strings.HasPrefix(text, "::") || isColonCommand(text):
		return ":" + text
	}
	return text
}

// runShellLine runs a "! " line in the user's shell, with its output in a
// card in the transcript. The output is attached to the next message when
// the command ends, unless it was cancelled.
func (m *Model) runShellLine(line string) tea.Cmd {
	m.cmdSeq++
	args, _ := json.Marshal(map[string]string{"command": line})
	it := &toolItem{id: fmt.Sprintf("user-command-%d", m.cmdSeq), name: "bash", user: true, args: args, running: true, started: time.Now()}
	m.tools[it.id] = it
	m.addItem(it)
	ctx, cancel := context.WithCancel(context.Background())
	m.running = &runningCommand{cancel: cancel, item: it}
	gen := m.sessionGen
	return func() tea.Msg {
		defer cancel()
		out := m.app.RunCommandLine(ctx, line, func(s string) {
			m.events.push(events.ToolOutput{ID: it.id, Text: s})
		})
		return commandDoneMsg{out: out, item: it, gen: gen}
	}
}

// finishCommand shows how a "! " line ended and attaches its output.
func (m *Model) finishCommand(msg commandDoneMsg) {
	// Output streamed meanwhile is still queued; show it first.
	for _, e := range m.events.drain() {
		m.handleEvent(e)
	}
	if m.running != nil && m.running.item == msg.item {
		m.running = nil
	}
	it, out := msg.item, msg.out
	it.running = false
	it.isError = out.IsError
	it.result = out.Text
	it.display = out.Display
	it.duration = time.Since(it.started)
	it.touch()
	m.dirty = true
	if out.Cancelled {
		m.setFlash("command stopped; its output is not attached")
		return
	}
	if msg.gen != m.sessionGen {
		m.setFlash("the conversation changed while the command ran; its output is not attached")
		return
	}
	m.attached = append(m.attached, out)
}

// sessionChanged drops the output attached for the next message when
// another session file is opened (/new, /resume, /fork): it was meant for
// the conversation it was run in. /clear drops it too; rewinding or moving
// in the tree keeps it.
func (m *Model) sessionChanged(path string) {
	if path == m.sessionPath {
		return
	}
	m.sessionPath = path
	m.dropAttached("another session")
}

// dropAttached drops the output attached for the next message, and that of
// a line still running, saying why (another session, or /clear).
func (m *Model) dropAttached(why string) {
	m.sessionGen++
	switch n := len(m.attached); n {
	case 0:
	case 1:
		m.setFlash(why + ": the attached output was dropped")
	default:
		m.setFlash(fmt.Sprintf("%s: %d attached outputs were dropped", why, n))
	}
	m.attached, m.sentAttached = nil, nil
}

// stopCommand cancels the running "! " line, if any.
func (m *Model) stopCommand() bool {
	if m.running == nil {
		return false
	}
	m.running.cancel()
	return true
}

// detachLast removes the most recent attachment.
func (m *Model) detachLast() {
	if len(m.attached) == 0 {
		m.setFlash("nothing attached")
		return
	}
	last := m.attached[len(m.attached)-1]
	m.attached = m.attached[:len(m.attached)-1]
	m.setFlash("removed: ! " + oneLine(last.Line))
}

// attachedLines show what goes with the next message, above the input.
func (m *Model) attachedLines() []string {
	var out []string
	for i, c := range m.attached {
		info := fmt.Sprintf("exit %d", c.ExitCode)
		if c.Display != nil && c.Display.Text != "" {
			info += fmt.Sprintf(" · %d lines", strings.Count(strings.TrimRight(c.Display.Text, "\n"), "\n")+1)
		}
		if i == len(m.attached)-1 {
			info += " · ctrl+x removes"
		}
		line := m.st.accent.Render("+ attached: ") + m.st.warning.Render("! ") + oneLine(c.Line)
		out = append(out, ansi.Truncate(line+m.st.muted.Render("  "+info), max(10, m.width-1), "…"))
	}
	return out
}

// commandsFromBlocks reads attached commands back from message blocks.
func commandsFromBlocks(blocks []provider.Block) []app.CommandOutput {
	return app.UserMessageParts(provider.Message{Role: provider.RoleUser, Content: blocks}).Commands
}

// userCommandList lists the commands of tui.commands, for ":" completion
// and /help.
func (m *Model) userCommandList() []commandInfo {
	var cmds []commandInfo
	for n, c := range m.commands {
		desc := c.Description
		if desc == "" {
			desc = "run " + c.Run
		}
		cmds = append(cmds, commandInfo{n, desc})
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].name < cmds[j].name })
	return cmds
}

// runUserCommand runs a ":name args" line.
func (m *Model) runUserCommand(line string) tea.Cmd {
	name, args, _ := strings.Cut(strings.TrimPrefix(line, ":"), " ")
	c, ok := m.commands[name]
	if !ok {
		m.notice("error", fmt.Sprintf("no command :%s in tui.commands (start with :: to send a message that begins with a colon)", name))
		return nil
	}
	return m.runInTerminal(commandLine(c.Run, args), c.PauseAfter())
}

// matchCommands returns the commands whose names match what was typed:
// those starting with it first, in order, then fuzzy matches, best first.
func matchCommands(typed string, cmds []commandInfo) []commandInfo {
	if typed == "" {
		return cmds
	}
	lower := strings.ToLower(typed)
	var out, rest []commandInfo
	for _, c := range cmds {
		if strings.HasPrefix(strings.ToLower(c.name), lower) {
			out = append(out, c)
		} else {
			rest = append(rest, c)
		}
	}
	names := make([]string, len(rest))
	for i, c := range rest {
		names[i] = c.name
	}
	for _, match := range fuzzy.Find(typed, names) {
		out = append(out, rest[match.Index])
	}
	return out
}

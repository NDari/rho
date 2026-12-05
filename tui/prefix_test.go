package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// inputLabel is the top line of the input box, without styling.
func inputLabel(m *Model) string { return plainLines(m.inputView()[:1]) }

func TestShellMode(t *testing.T) {
	tests := []struct {
		name  string
		enter func(m *Model)
	}{
		{"typed", func(m *Model) { typeText(m, "! git status") }},
		{"pasted", func(m *Model) { m.Update(tea.PasteMsg{Content: "! git status"}) }},
		{"recalled", func(m *Model) {
			m.hist.add("! git status")
			m.handleKey(press("up"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newTestModel(t)
			tt.enter(m)
			if !m.shellMode || m.input.Value() != "git status" || m.inputText() != "! git status" {
				t.Fatalf("shellMode = %v, input = %q", m.shellMode, m.input.Value())
			}
			if l := inputLabel(m); !strings.Contains(l, "! shell · the output goes to the model") {
				t.Errorf("label = %q", l)
			}
			if m.comp != nil {
				t.Errorf("completion in shell mode: %+v", m.comp)
			}
			// Esc leaves the mode and keeps the text as a message.
			m.handleKey(press("esc"))
			if m.shellMode || m.input.Value() != "git status" {
				t.Errorf("after esc: shellMode = %v, input = %q", m.shellMode, m.input.Value())
			}
		})
	}

	m, _ := newTestModel(t)
	typeText(m, "!cmd")
	if m.shellMode {
		t.Error("!cmd without a space switched to shell mode")
	}
	m.setInput("")
	typeText(m, "see ! x")
	if m.shellMode {
		t.Error("! in the middle switched to shell mode")
	}

	// Backspace on an empty shell line leaves the mode; ctrl+c clears it.
	m.setInput("")
	typeText(m, "! ")
	m.handleKey(press("backspace"))
	if m.shellMode || m.input.Value() != "" {
		t.Errorf("after backspace: shellMode = %v, input = %q", m.shellMode, m.input.Value())
	}
	typeText(m, "! ls")
	m.handleKey(press("ctrl+c"))
	if m.shellMode || m.input.Value() != "" {
		t.Errorf("after ctrl+c: shellMode = %v, input = %q", m.shellMode, m.input.Value())
	}
}

func TestColonCommands(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "ok"}, fake.Step{Text: "ok"})
	m.commands, _ = colonCommands(map[string]config.Command{"diff": {Run: "git diff"}})

	typeText(m, ":di")
	if !m.colonMatches() || !strings.Contains(inputLabel(m), "colon command: runs in the terminal") {
		t.Errorf(":di: matches = %v, label = %q", m.colonMatches(), inputLabel(m))
	}
	if m.comp == nil || m.comp.items[0].title != ":diff" {
		t.Errorf("completion = %+v", m.comp)
	}
	m.setInput(":nope")
	if m.colonMatches() {
		t.Error(":nope matches a command")
	}
	// An unknown command is an error and nothing is sent.
	m.handleKey(press("enter"))
	if n, ok := m.items[len(m.items)-1].(*noticeItem); !ok || !strings.Contains(n.text, "no colon command :nope") {
		t.Errorf("last item = %+v", m.items[len(m.items)-1])
	}
	if m.busy {
		t.Error(":nope was sent")
	}

	// :: sends a message that starts with a colon.
	m.setInput("::nope")
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	// Esc turns a command line into a message.
	m.setInput(":diff please")
	m.handleKey(press("esc"))
	if !m.literal || m.colonMatches() || m.input.Value() != ":diff please" {
		t.Errorf("after esc: literal = %v, input = %q", m.literal, m.input.Value())
	}
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	if got := pathTexts(m); strings.Join(got, "|") != ":nope|ok|:diff please|ok" {
		t.Errorf("conversation = %q", got)
	}
	// Deleting the colon ends the literal state.
	m.setInput(":x")
	m.handleKey(press("esc"))
	m.setInput("")
	typeText(m, ":diff")
	if m.literal || !m.colonMatches() {
		t.Errorf("literal = %v after the input was cleared", m.literal)
	}
}

// pathTexts lists the texts of the messages on the session's path.
func pathTexts(m *Model) []string {
	var out []string
	for _, msg := range m.agent.Session().BuildContext().Messages {
		out = append(out, msg.TextContent())
	}
	return out
}

func TestHistoryByPrefix(t *testing.T) {
	m, _ := newTestModel(t)
	for _, s := range []string{"one", "! ls", ":diff", "two", "! pwd"} {
		m.hist.add(s)
	}
	recall := func(keys ...string) string {
		for _, k := range keys {
			m.handleKey(press(k))
		}
		return m.inputText()
	}
	if got := recall("up", "up", "up"); got != ":diff" {
		t.Errorf("all entries: %q", got)
	}
	m.setInput("")
	m.hist.pos = len(m.hist.entries)
	typeText(m, "! ")
	if got := recall("up"); got != "! pwd" {
		t.Errorf("shell up = %q", got)
	}
	if got := recall("up"); got != "! ls" {
		t.Errorf("shell up up = %q", got)
	}
	if got := recall("down", "down"); got != "! " {
		t.Errorf("back to the draft = %q", got)
	}
	m.setInput(":")
	m.hist.pos = len(m.hist.entries)
	if got := recall("up"); got != ":diff" {
		t.Errorf("command up = %q", got)
	}
}

func TestAttachedCommands(t *testing.T) {
	var sent provider.Message
	m, ag := newTestModel(t, fake.Step{Text: "ok", Check: func(r provider.Request) { sent = r.Messages[len(r.Messages)-1] }})
	m.attached = []app.CommandOutput{{Line: "make", ExitCode: 2, Text: "boom\nExit code: 2"}, {Line: "ls", Text: "a\nExit code: 0"}}
	if lines := plainLines(m.attachedLines()); !strings.Contains(lines, "+ attached: ! make  exit 2") || !strings.Contains(lines, "ctrl+x removes") {
		t.Errorf("attached lines = %q", lines)
	}
	m.handleKey(press("ctrl+x"))
	if len(m.attached) != 1 {
		t.Fatalf("attached = %+v", m.attached)
	}
	typeText(m, "fix it")
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	p := app.UserMessageParts(sent)
	if p.Text != "fix it" || len(p.Commands) != 1 || p.Commands[0].Line != "make" {
		t.Errorf("sent %+v", p)
	}
	if len(m.attached) != 0 {
		t.Errorf("attachments left after sending: %+v", m.attached)
	}
	// The transcript shows the card before the message, as when it ran.
	m.loadTranscript()
	var kinds []string
	for _, it := range m.items {
		switch it := it.(type) {
		case *toolItem:
			if it.user {
				kinds = append(kinds, "! "+it.summary(""))
			}
		case *userItem:
			kinds = append(kinds, it.text)
		}
	}
	if got := strings.Join(kinds, "|"); got != "! make|fix it\n(attached: ! make)" {
		t.Errorf("transcript = %q", got)
	}
}

// TestUnansweredPromptKeepsAttachments checks that the output attached to
// a prompt that got no reply goes back with it.
func TestUnansweredPromptKeepsAttachments(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Err: &provider.Error{Kind: provider.ErrAuth, StatusCode: 401, Message: "bad key"}})
	m.attached = []app.CommandOutput{{Line: "make", Text: "x\nExit code: 0"}}
	typeText(m, "why")
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	if m.input.Value() != "why" || len(m.attached) != 1 || m.attached[0].Line != "make" {
		t.Errorf("input = %q, attached = %+v", m.input.Value(), m.attached)
	}
}

func TestEscapeForInput(t *testing.T) {
	tests := []struct{ in, want string }{
		{"/x", "//x"},
		{":diff", "::diff"},
		{":)", ":)"},
		{"::x", ":::x"},
		{"plain", "plain"},
	}
	for _, tt := range tests {
		if got := escapeForInput(tt.in); got != tt.want {
			t.Errorf("escapeForInput(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestAttachmentsBelongToTheSession checks that output attached for the
// next message is dropped when another session opens, and kept when the
// same session is shown again (rewind, tree).
func TestAttachmentsBelongToTheSession(t *testing.T) {
	m, _ := newTestModel(t)
	m.attached = []app.CommandOutput{{Line: "ls", Text: "a\nExit code: 0"}}
	m.sessionChanged(m.sessionPath)
	if len(m.attached) != 1 {
		t.Fatalf("same session dropped the attachments")
	}
	typeText(m, "/new")
	m.handleKey(press("enter"))
	drainEvents(m)
	if len(m.attached) != 0 || m.sessionPath != m.agent.Session().Path() {
		t.Errorf("after /new: attached = %+v, sessionPath = %q", m.attached, m.sessionPath)
	}
	// A line that finishes after the switch is not attached either.
	m.finishCommand(commandDoneMsg{out: app.CommandOutput{Line: "ls"}, item: &toolItem{}, gen: m.sessionGen - 1})
	if len(m.attached) != 0 {
		t.Errorf("output of a line from another session attached: %+v", m.attached)
	}
}

//go:build !windows

package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// runShell types a shell line, presses enter and returns the command that
// runs it.
func runShell(t *testing.T, m *Model, line string) tea.Cmd {
	t.Helper()
	typeText(m, "! "+line)
	cmd := m.handleKey(press("enter"))
	if cmd == nil {
		t.Fatal("enter in shell mode ran nothing")
	}
	return cmd
}

func TestShellLineRunsAndAttaches(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	var sent provider.Message
	m, ag := newTestModel(t, fake.Step{Text: "ok", Check: func(r provider.Request) { sent = r.Messages[len(r.Messages)-1] }})
	cmd := runShell(t, m, "echo hello; exit 4")
	if m.shellMode || m.input.Value() != "" || m.running == nil {
		t.Errorf("while running: shellMode = %v, input = %q, running = %v", m.shellMode, m.input.Value(), m.running)
	}
	m.Update(cmd())
	if m.running != nil || len(m.attached) != 1 {
		t.Fatalf("running = %v, attached = %+v", m.running, m.attached)
	}
	it := m.items[len(m.items)-1].(*toolItem)
	if !it.user || it.running || !it.isError || it.summary("") != "echo hello; exit 4" {
		t.Errorf("card = %+v", it)
	}
	if out := plainLines(it.render(m.renderCtx())); !strings.HasPrefix(out, "✗ ! echo hello; exit 4") || !strings.Contains(out, "hello") {
		t.Errorf("card shows %q", out)
	}
	if m.hist.entries[len(m.hist.entries)-1] != "! echo hello; exit 4" {
		t.Errorf("history = %q", m.hist.entries)
	}

	// The output goes with the next message, even one with no text.
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	if len(sent.Content) != 1 || !strings.Contains(sent.Content[0].Text, "<command line=\"echo hello; exit 4\" exit=\"4\">\nhello\nExit code: 4\n</command>") {
		t.Errorf("sent %+v", sent.Content)
	}
}

func TestShellLineStopped(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	m, _ := newTestModel(t)
	cmd := runShell(t, m, "sleep 10")
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	time.Sleep(100 * time.Millisecond)

	// A second line waits for the first.
	typeText(m, "! ls")
	if m.handleKey(press("enter")) != nil {
		t.Error("a second line ran while one was running")
	}
	m.setInput("")

	m.handleKey(press("esc"))
	select {
	case msg := <-done:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatal("esc did not stop the command")
	}
	if m.running != nil || len(m.attached) != 0 {
		t.Errorf("running = %v, attached = %+v", m.running, m.attached)
	}
}

// TestShellLineWhileBusy checks that output attached while the agent
// works goes with a steering message.
func TestShellLineWhileBusy(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	var steered provider.Message
	m, ag := newTestModel(t,
		fake.Step{Text: "first", Check: func(provider.Request) { time.Sleep(300 * time.Millisecond) }},
		fake.Step{Text: "done", Check: func(r provider.Request) { steered = r.Messages[len(r.Messages)-1] }},
	)
	typeText(m, "go")
	m.handleKey(press("enter"))
	time.Sleep(50 * time.Millisecond)
	m.Update(runShell(t, m, "echo side")())
	typeText(m, "also this")
	m.handleKey(press("enter"))
	ag.Wait()
	drainEvents(m)
	if len(steered.Content) != 2 || steered.Content[0].Text != "also this" || !strings.Contains(steered.Content[1].Text, "side") {
		t.Errorf("steering message = %+v", steered.Content)
	}
}

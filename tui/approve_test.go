package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/events"
)

func key(text string) tea.KeyPressMsg {
	switch text {
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	}
	return tea.KeyPressMsg{Code: rune(text[0]), Text: text}
}

// TestApprovalDialog checks the approval prompt's keys and what it shows.
func TestApprovalDialog(t *testing.T) {
	req := events.ApprovalRequest{ID: "c1", Tool: "bash", Class: events.ClassBash, Command: "rm -rf build"}
	tests := []struct {
		keys   []string
		answer events.ApprovalAnswer
	}{
		// Enter on the card as it opens is no; the old one-key answers do
		// nothing.
		{[]string{"enter"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"y", "s", "enter"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"esc"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"right", "right", "esc"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"right", "right", "enter"}, events.ApprovalAnswer{Answer: events.AnswerYes}},
		{[]string{"down", "down", "down", "enter"}, events.ApprovalAnswer{Answer: events.AnswerSession}},
		{[]string{"right", "right", "right", "right", "right", "enter"}, events.ApprovalAnswer{Answer: events.AnswerSession}},
		{[]string{"right", "right", "left", "left", "left", "enter"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"right", "enter", "u", "s", "e", " ", "m", "a", "k", "e", "enter"}, events.ApprovalAnswer{Answer: events.AnswerReason, Reason: "use make"}},
		{[]string{"right", "enter", "esc"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.keys, ""), func(t *testing.T) {
			m, _ := newTestModel(t)
			ui := UI{m: m}
			got := make(chan events.ApprovalAnswer, 1)
			go func() {
				a, _ := ui.Approve(context.Background(), req)
				got <- a
			}()
			m.handleUIRequest(nextUIRequest(t, m))
			if m.dlg == nil || m.dlg.kind != "approve" {
				t.Fatalf("dialog = %+v", m.dlg)
			}
			view := ansi.Strip(strings.Join(m.dialogView(), "\n"))
			if !strings.Contains(view, "Run this command?") || !strings.Contains(view, "rm -rf build") || !strings.Contains(view, "every command this session") || !strings.Contains(view, "> No, and end the turn") {
				t.Errorf("view:\n%s", view)
			}
			for _, k := range tt.keys {
				m.handleDialogKey(key(k))
			}
			if a := <-got; a != tt.answer {
				t.Errorf("answer = %+v, want %+v", a, tt.answer)
			}
		})
	}
}

// TestApprovalCardShowsTheDiff checks that an edit's prompt draws the diff
// it would make, and says when the call would fail.
func TestApprovalCardShowsTheDiff(t *testing.T) {
	m, _ := newTestModel(t)
	m.width, m.height = 100, 40
	ui := UI{m: m}
	req := events.ApprovalRequest{
		ID: "c1", Tool: "edit", Class: events.ClassEditOutside, Path: "/elsewhere/a.go",
		Display: &events.Display{Kind: "diff", Path: "/elsewhere/a.go", Diff: &events.Diff{Added: 1, Removed: 1, Hunks: []events.Hunk{{
			OldStart: 1, NewStart: 1,
			Lines: []events.DiffLine{{Kind: events.LineRemoved, Text: "old line"}, {Kind: events.LineAdded, Text: "new line"}},
		}}}},
		PreviewError: "",
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = ui.Approve(ctx, req) }()
	m.handleUIRequest(nextUIRequest(t, m))
	view := ansi.Strip(strings.Join(m.dialogView(), "\n"))
	for _, want := range []string{"Change a file outside the project?", "/elsewhere/a.go", "old line", "new line"} {
		if !strings.Contains(view, want) {
			t.Errorf("card lacks %q:\n%s", want, view)
		}
	}

	m2, _ := newTestModel(t)
	ui2 := UI{m: m2}
	failing := events.ApprovalRequest{ID: "c2", Tool: "edit", Class: events.ClassEditOutside, Path: "/elsewhere/a.go", PreviewError: "old_text not found"}
	go func() { _, _ = ui2.Approve(ctx, failing) }()
	m2.handleUIRequest(nextUIRequest(t, m2))
	if view := ansi.Strip(strings.Join(m2.dialogView(), "\n")); !strings.Contains(view, "would fail: old_text not found") {
		t.Errorf("card lacks the preview error:\n%s", view)
	}
}

// TestApprovalCardFitsTheScreen checks that a tall card (a long diff)
// leaves the screen no taller than the terminal, with the card and its
// answers on it, above the status bar.
func TestApprovalCardFitsTheScreen(t *testing.T) {
	m, _ := newTestModel(t)
	m.width, m.height = 100, 30
	var lines []events.DiffLine
	for i := range 200 {
		lines = append(lines, events.DiffLine{Kind: events.LineAdded, Text: fmt.Sprintf("line %d", i)})
	}
	req := events.ApprovalRequest{
		ID: "c1", Tool: "write", Class: events.ClassEditOutside, Path: "/elsewhere/a.go",
		Display: &events.Display{Kind: "diff", Path: "/elsewhere/a.go", Diff: &events.Diff{Added: 200, Hunks: []events.Hunk{{NewStart: 1, Lines: lines}}}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = UI{m: m}.Approve(ctx, req) }()
	m.handleUIRequest(nextUIRequest(t, m))
	screen := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(screen) > m.height {
		t.Fatalf("the screen has %d lines, more than the terminal's %d", len(screen), m.height)
	}
	text := strings.Join(screen, "\n")
	for _, want := range []string{"Change a file outside the project?", "> No, and end the turn", "Yes", "enter: confirm"} {
		if !strings.Contains(text, want) {
			t.Errorf("screen lacks %q:\n%s", want, text)
		}
	}
}

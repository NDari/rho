package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/events"
)

func key(text string) tea.KeyPressMsg {
	switch text {
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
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
		{[]string{"y"}, events.ApprovalAnswer{Answer: events.AnswerYes}},
		{[]string{"enter"}, events.ApprovalAnswer{Answer: events.AnswerYes}},
		{[]string{"s"}, events.ApprovalAnswer{Answer: events.AnswerSession}},
		{[]string{"n"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"esc"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{[]string{"r", "u", "s", "e", " ", "m", "a", "k", "e", "enter"}, events.ApprovalAnswer{Answer: events.AnswerReason, Reason: "use make"}},
		{[]string{"r", "esc"}, events.ApprovalAnswer{Answer: events.AnswerNo}},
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
			view := strings.Join(m.dialogView(), "\n")
			if !strings.Contains(view, "Run this command?") || !strings.Contains(view, "rm -rf build") || !strings.Contains(view, "every command this session") {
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

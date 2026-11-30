package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/events"
)

// TestScreenFillsTerminal checks that in each state the screen has as
// many lines as the terminal and none wider, so nothing wraps and pushes
// the input or the status bar off screen.
func TestScreenFillsTerminal(t *testing.T) {
	// narrow states fit 40 columns too; the others have hints wider than
	// that.
	states := []struct {
		name   string
		narrow bool
		setup  func(m *Model)
	}{
		{"empty", true, func(m *Model) {}},
		{"transcript", true, func(m *Model) {
			for i := range 30 {
				m.notice("info", fmt.Sprintf("notice %d with some words to wrap around", i))
			}
		}},
		{"busy", false, func(m *Model) { m.busy = true }},
		{"search", false, func(m *Model) {
			m.notice("info", "findme")
			m.handleKey(press("ctrl+f"))
			typeText(m, "findme")
		}},
		{"completion", true, func(m *Model) { typeText(m, "/") }},
		{"queue", true, func(m *Model) {
			m.handleEvent(events.Queue{Steering: []string{"a steering message that is long enough to be cut"}, FollowUps: []string{"x", "y"}})
		}},
		{"multi-line input", true, func(m *Model) { m.input.SetValue("one\ntwo\nthree") }},
		{"picker", false, func(m *Model) { m.runCommand("/config") }},
		{"theme preview", false, func(m *Model) { m.runCommand("/theme") }},
		{"confirm", true, func(m *Model) {
			m.dlg = &dialog{kind: "confirm", title: "Sure?", message: "really", respond: func(string, bool) tea.Cmd { return nil }}
		}},
	}
	for _, s := range states {
		for _, size := range [][2]int{{40, 16}, {80, 24}, {120, 40}} {
			if size[0] < 80 && !s.narrow {
				continue
			}
			t.Run(fmt.Sprintf("%s %dx%d", s.name, size[0], size[1]), func(t *testing.T) {
				m, _ := newTestModel(t)
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				s.setup(m)
				screen := strings.Split(m.View().Content, "\n")
				if len(screen) != m.height {
					t.Errorf("%d lines, want %d:\n%s", len(screen), m.height, ansi.Strip(strings.Join(screen, "\n")))
				}
				for i, l := range screen {
					if w := ansi.StringWidth(l); w > m.width {
						t.Errorf("line %d is %d wide, more than %d: %q", i, w, m.width, ansi.Strip(l))
					}
				}
				last := ansi.Strip(screen[len(screen)-1])
				if !strings.HasPrefix(last, " m ") {
					t.Errorf("the status bar is not last: %q", last)
				}
			})
		}
	}
}

// TestStatusLineParts checks the status bar's model, cost, directory,
// extension statuses and working indicator, and that on a narrow
// terminal the left side is cut so the right side stays.
func TestStatusLineParts(t *testing.T) {
	m, _ := newTestModel(t)
	m.gitBranch = "main"
	m.app.Paths.Cwd = "/work/proj"
	if line := stripANSI(m.statusLine()); strings.Contains(line, "$") {
		t.Errorf("cost shown before any: %q", line)
	}
	m.width = 120
	m.usage = events.Usage{ContextTokens: 85000, ContextWindow: 100000}
	m.statuses["lint"] = "ok"
	m.busy = true
	m.frame = 1
	m.setFlash("saved")
	line := stripANSI(m.statusLine())
	if !strings.HasPrefix(line, " m · ctx 85% (85.0k/100.0k) · /work/proj (main) ") || !strings.HasSuffix(line, "lint: ok · ⠙ working · saved ") {
		t.Errorf("status line = %q", line)
	}
	if w := ansi.StringWidth(line); w != 120 {
		t.Errorf("width %d, want 120", w)
	}
	// The right side is 29 cells, leaving 10 for the left, cut with an
	// ellipsis, and one space between.
	m.width = 40
	line = stripANSI(m.statusLine())
	if line != " m · ctx … lint: ok · ⠙ working · saved " {
		t.Errorf("narrow status line = %q (%d wide)", line, ansi.StringWidth(line))
	}
	// An expired flash is not shown.
	m.width = 120
	m.flashUntil = m.flashUntil.Add(-5e9)
	if line := stripANSI(m.statusLine()); strings.Contains(line, "saved") {
		t.Errorf("expired flash shown: %q", line)
	}
}

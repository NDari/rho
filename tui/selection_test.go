package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/NDari/rho/core/app"
)

func TestMouseSelectionCopies(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	a, err := app.New(app.Options{Cwd: t.TempDir(), Model: "openai/test-model", NoExtensions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Agent.Session().Close() })
	m := New(a)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.rebuildLines()
	m.lines = []string{"\x1b[1mhello world\x1b[0m   ", "second line", "third"}
	m.dirty = false
	m.offset, m.follow = 0, false

	m.Update(tea.MouseClickMsg{X: 6, Y: 0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 3, Y: 2, Button: tea.MouseLeft})
	_, cmd := m.Update(tea.MouseReleaseMsg{X: 3, Y: 2, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("release did not copy")
	}
	if got, want := m.selectedText(), "world\nsecond line\nthir"; got != want {
		t.Errorf("selected %q, want %q", got, want)
	}
	body := m.highlightSelection([]string{m.lines[0], m.lines[1], m.lines[2]}, 0)
	if body[1] == m.lines[1] {
		t.Error("selection not highlighted")
	}

	// A click without a drag copies nothing and clears the selection.
	m.Update(tea.MouseClickMsg{X: 2, Y: 1, Button: tea.MouseLeft})
	if _, cmd := m.Update(tea.MouseReleaseMsg{X: 2, Y: 1, Button: tea.MouseLeft}); cmd != nil || m.sel != nil {
		t.Error("a plain click copied or kept a selection")
	}

	// Off: the mouse does nothing.
	off := false
	m.app.Config.TUI.MouseSelect = &off
	m.Update(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 4, Y: 0, Button: tea.MouseLeft})
	if _, cmd := m.Update(tea.MouseReleaseMsg{X: 4, Y: 0, Button: tea.MouseLeft}); cmd != nil || m.sel != nil {
		t.Error("selection worked with mouse_select off")
	}
}

// newSelectModel is a 60x20 model (a 14-line transcript) showing lines
// from the top.
func newSelectModel(t *testing.T, lines []string, offset int) *Model {
	t.Helper()
	m, _ := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.rebuildLines()
	m.lines = lines
	m.dirty = false
	m.offset, m.follow = offset, false
	return m
}

func drag(m *Model, x0, y0, x1, y1 int) tea.Cmd {
	m.Update(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	return cmd
}

// TestSelectionText checks the text copied for drags in each direction
// and past the end of the transcript.
func TestSelectionText(t *testing.T) {
	lines := []string{"hello world", "second line", "third"}
	tests := []struct {
		name           string
		x0, y0, x1, y1 int
		want           string
	}{
		{"same line forward", 2, 0, 8, 0, "llo wor"},
		{"same line backward", 8, 0, 2, 0, "llo wor"},
		{"lines forward", 6, 0, 3, 2, "world\nsecond line\nthir"},
		{"lines backward", 3, 2, 6, 0, "world\nsecond line\nthir"},
		{"past the last line", 0, 0, 40, 10, "hello world\nsecond line\nthird"},
		{"past the line end", 7, 1, 50, 1, "line"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newSelectModel(t, lines, 0)
			if cmd := drag(m, tt.x0, tt.y0, tt.x1, tt.y1); cmd == nil {
				t.Fatal("nothing copied")
			}
			if got := m.selectedText(); got != tt.want {
				t.Errorf("selected %q, want %q", got, tt.want)
			}
			if want := "copied " + plural(len([]rune(tt.want)), "character"); m.flash != want {
				t.Errorf("flash = %q, want %q", m.flash, want)
			}
		})
	}
}

// TestSelectionClamps checks that a release below the transcript ends the
// selection on its last visible line.
func TestSelectionClamps(t *testing.T) {
	var lines []string
	for i := range 30 {
		lines = append(lines, fmt.Sprintf("row %02d", i))
	}
	m := newSelectModel(t, lines, 0)
	m.Update(tea.MouseClickMsg{X: 0, Y: 12, Button: tea.MouseLeft})
	m.Update(tea.MouseReleaseMsg{X: 2, Y: 50, Button: tea.MouseLeft})
	if got := m.selectedText(); got != "row 12\nrow" {
		t.Errorf("selected %q", got)
	}
}

// TestSelectionIgnores checks the clicks and releases that select
// nothing.
func TestSelectionIgnores(t *testing.T) {
	lines := []string{"hello world", "second line"}
	m := newSelectModel(t, lines, 0)
	// A release or motion with no click first.
	m.Update(tea.MouseMotionMsg{X: 3, Y: 1, Button: tea.MouseLeft})
	if _, cmd := m.Update(tea.MouseReleaseMsg{X: 3, Y: 1, Button: tea.MouseLeft}); cmd != nil || m.sel != nil {
		t.Error("a release without a click selected")
	}
	// A right click, and a click on the input box (row 14, below the
	// transcript).
	for _, c := range []tea.MouseClickMsg{{X: 0, Y: 0, Button: tea.MouseRight}, {X: 0, Y: 14, Button: tea.MouseLeft}} {
		m.Update(c)
		if m.sel != nil {
			t.Errorf("%+v started a selection", c)
		}
		m.Update(tea.MouseMotionMsg{X: 5, Y: 1, Button: tea.MouseLeft})
		if _, cmd := m.Update(tea.MouseReleaseMsg{X: 5, Y: 1, Button: tea.MouseLeft}); cmd != nil || m.sel != nil {
			t.Errorf("%+v then a drag selected", c)
		}
	}
	// Selecting only blank cells copies nothing.
	m.lines = []string{"ab", "", ""}
	if cmd := drag(m, 10, 1, 20, 2); cmd != nil || m.sel != nil {
		t.Error("a selection of blank cells copied")
	}
	// A key press drops the selection.
	m.lines = lines
	drag(m, 0, 0, 3, 0)
	m.handleKey(press("x"))
	if m.sel != nil {
		t.Error("a key press kept the selection")
	}
}

// TestSelectionDragScrolls checks that dragging to the top row scrolls up
// while the selection started lower, and dragging below the transcript
// scrolls down.
func TestSelectionDragScrolls(t *testing.T) {
	var lines []string
	for i := range 30 {
		lines = append(lines, fmt.Sprintf("row %02d", i))
	}
	m := newSelectModel(t, lines, 10)
	m.Update(tea.MouseClickMsg{X: 0, Y: 5, Button: tea.MouseLeft}) // row 15
	m.Update(tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	if m.offset != 9 || m.sel.head.line != 9 {
		t.Errorf("drag to the top: offset %d, head %d; want 9, 9", m.offset, m.sel.head.line)
	}
	m.Update(tea.MouseMotionMsg{X: 0, Y: 14, Button: tea.MouseLeft})
	if m.offset != 10 || m.sel.head.line != 23 {
		t.Errorf("drag below: offset %d, head %d; want 10, 23", m.offset, m.sel.head.line)
	}
	m.Update(tea.MouseMotionMsg{X: 0, Y: 3, Button: tea.MouseLeft})
	if m.offset != 10 || m.sel.head.line != 13 {
		t.Errorf("drag inside: offset %d, head %d; want 10, 13", m.offset, m.sel.head.line)
	}

	// A selection that starts on the top row does not scroll up.
	m = newSelectModel(t, lines, 10)
	m.Update(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 3, Y: 0, Button: tea.MouseLeft})
	if m.offset != 10 {
		t.Errorf("offset %d, want 10", m.offset)
	}
}

// TestHighlightSelectionRows checks that only the selected cells are
// shown reversed, and that no text changes.
func TestHighlightSelectionRows(t *testing.T) {
	lines := []string{"zero", "one two", "three four", "five", "six"}
	m := newSelectModel(t, lines, 0)
	m.sel = &selection{anchor: textPos{1, 4}, head: textPos{2, 2}}
	body := m.highlightSelection(append([]string(nil), lines...), 0)
	rev := lipgloss.NewStyle().Reverse(true)
	want := []string{"zero", "one " + rev.Render("two"), rev.Render("thr") + "ee four", "five", "six"}
	for i := range lines {
		if body[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, body[i], want[i])
		}
	}
	// With the view scrolled, rows map to their transcript lines.
	body = m.highlightSelection([]string{"one two", "three four"}, 1)
	if body[0] != want[1] || body[1] != want[2] {
		t.Errorf("scrolled rows = %q", body)
	}
	// A selection that starts past a line's end leaves it as it is.
	m.sel = &selection{anchor: textPos{0, 9}, head: textPos{1, 1}}
	body = m.highlightSelection(append([]string(nil), lines...), 0)
	if body[0] != "zero" || body[1] != rev.Render("on")+"e two" {
		t.Errorf("rows = %q", body[:2])
	}
}

// TestInputMouse checks that a click in the input box moves its cursor and
// a drag selects and copies its text.
func TestInputMouse(t *testing.T) {
	m := newSelectModel(t, []string{"transcript"}, 0)
	m.input.SetValue("hello world\nsecond line")
	top := m.inputTop()
	if rows := strings.Split(m.View().Content, "\n"); top < 0 || top+1 >= len(rows) ||
		!strings.Contains(stripANSI(rows[top]), " hello world") || !strings.Contains(stripANSI(rows[top+1]), " second line") {
		t.Fatalf("input text is not at rows %d and %d", top, top+1)
	}

	// The text starts one column in, so X 7 is column 6.
	m.Update(tea.MouseClickMsg{X: 7, Y: top + 1, Button: tea.MouseLeft})
	if _, cmd := m.Update(tea.MouseReleaseMsg{X: 7, Y: top + 1, Button: tea.MouseLeft}); cmd != nil || m.input.HasSelection() {
		t.Error("a plain click copied or selected")
	}
	if m.input.Line() != 1 || m.input.Column() != 6 {
		t.Errorf("click: cursor at %d:%d, want 1:6", m.input.Line(), m.input.Column())
	}

	m.Update(tea.MouseClickMsg{X: 7, Y: top, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 3, Y: top + 1, Button: tea.MouseLeft})
	_, cmd := m.Update(tea.MouseReleaseMsg{X: 7, Y: top + 1, Button: tea.MouseLeft})
	if cmd == nil {
		t.Error("release did not copy")
	}
	if got := m.input.SelectedText(); got != "world\nsecond" {
		t.Errorf("selected %q", got)
	}
	// Typing replaces the selection.
	typeText(m, "x")
	if got := m.input.Value(); got != "hello x line" {
		t.Errorf("typed over the selection: %q", got)
	}

	// A click in the transcript clears the input's selection.
	m.input.SelectAll()
	m.Update(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	if m.input.HasSelection() {
		t.Error("a transcript click kept the input selection")
	}

	// Off: clicks leave the input alone.
	off := false
	m.app.Config.TUI.MouseSelect = &off
	m.input.SetValue("hello")
	m.Update(tea.MouseClickMsg{X: 1, Y: m.inputTop(), Button: tea.MouseLeft})
	if m.input.Column() != 5 {
		t.Errorf("click with mouse_select off moved the cursor to %d", m.input.Column())
	}
}

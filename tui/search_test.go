package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// withLines gives the model a transcript of n numbered lines, scrolled to
// the end.
func withLines(m *Model, n int) {
	m.lines = nil
	for i := range n {
		m.lines = append(m.lines, fmt.Sprintf("line %d", i))
	}
	m.dirty = false
	m.follow = true
	m.offset = 0
}

// screenTranscript is the transcript part of the screen, as plain text.
func screenTranscript(m *Model) []string {
	screen := strings.Split(ansi.Strip(m.View().Content), "\n")
	return screen[:m.transcriptHeight()]
}

// TestScrollKeys checks the scroll keys and following new output. With a
// 80x24 screen and a one-line input the transcript is 24-5-1 = 18 lines.
func TestScrollKeys(t *testing.T) {
	m, _ := newTestModel(t)
	withLines(m, 100)
	if h := m.transcriptHeight(); h != 18 {
		t.Fatalf("transcript height = %d, want 18", h)
	}
	if got := screenTranscript(m); got[0] != "line 82" || got[17] != "line 99" {
		t.Fatalf("following: first %q, last %q", got[0], got[17])
	}
	tests := []struct {
		key        string
		wantOffset int
		wantFollow bool
	}{
		{"shift+up", 81, false},
		{"pgup", 65, false}, // a page is the height less 2 lines
		{"shift+down", 66, false},
		{"pgdown", 82, true}, // back at the end: follow again
		{"pgdown", 82, true},
		{"ctrl+home", 0, false},
		{"shift+up", 0, false},
		{"ctrl+end", 82, true},
		{"ctrl+home", 0, false},
		{"pgdown", 16, false},
		{"ctrl+end", 82, true},
	}
	for _, tt := range tests {
		m.handleKey(press(tt.key))
		m.dirty = false // keep the lines above, which no item renders
		m.View()
		if m.offset != tt.wantOffset || m.follow != tt.wantFollow {
			t.Errorf("%s: offset %d, follow %v; want %d, %v", tt.key, m.offset, m.follow, tt.wantOffset, tt.wantFollow)
		}
	}

	// Scrolled up, the last row says how many lines follow the window.
	m.handleKey(press("ctrl+home"))
	got := screenTranscript(m)
	if got[0] != "line 0" || got[17] != "↓ 82 more lines · ctrl+end to follow" {
		t.Errorf("at the top: first %q, last %q", got[0], got[17])
	}
	// New output does not move a scrolled-up view.
	m.lines = append(m.lines, "line 100")
	if got := screenTranscript(m); got[0] != "line 0" {
		t.Errorf("new output moved the view to %q", got[0])
	}
}

func TestMouseWheel(t *testing.T) {
	m, _ := newTestModel(t)
	withLines(m, 100)
	m.Update(wheel(true))
	if m.offset != 79 || m.follow {
		t.Errorf("wheel up: offset %d, follow %v", m.offset, m.follow)
	}
	m.Update(wheel(false))
	if m.offset != 82 || !m.follow {
		t.Errorf("wheel down: offset %d, follow %v", m.offset, m.follow)
	}
}

// TestShortTranscript checks that a transcript shorter than the screen
// does not scroll.
func TestShortTranscript(t *testing.T) {
	m, _ := newTestModel(t)
	withLines(m, 5)
	m.handleKey(press("pgup"))
	m.handleKey(press("pgdown"))
	if m.offset != 0 || !m.follow {
		t.Errorf("offset %d, follow %v", m.offset, m.follow)
	}
	if got := screenTranscript(m); got[0] != "line 0" || got[4] != "line 4" || got[5] != "" {
		t.Errorf("screen = %q", got)
	}
}

// TestSearch checks transcript search: typing finds matches (case
// insensitive) and jumps to the last one, enter and up move between them
// with wrap-around, and esc closes the search.
func TestSearch(t *testing.T) {
	m, _ := newTestModel(t)
	withLines(m, 100)
	m.lines[10] = "the Needle here"
	m.lines[50] = "\x1b[1mneedle\x1b[0m again"
	m.lines[90] = "a NEEDLE too"
	m.handleKey(press("ctrl+f"))
	if m.search == nil {
		t.Fatal("ctrl+f did not open the search")
	}
	typeText(m, "needlx")
	if len(m.search.matches) != 0 {
		t.Errorf("matches for needlx = %v", m.search.matches)
	}
	if info := stripANSI(m.inputView()[1]); !strings.HasSuffix(info, "/needlx  no matches") {
		t.Errorf("input = %q", info)
	}
	m.handleKey(press("backspace"))
	typeText(m, "e")
	if got := fmt.Sprint(m.search.matches); got != "[10 50 90]" {
		t.Fatalf("matches = %s", got)
	}
	if m.search.idx != 2 || m.follow {
		t.Errorf("idx %d, follow %v", m.search.idx, m.follow)
	}
	// The match is shown in the middle of the screen: 90 - 18/2.
	if m.offset != 81 {
		t.Errorf("offset = %d, want 81", m.offset)
	}
	if info := stripANSI(m.inputView()[1]); !strings.HasSuffix(info, "/needle  3/3 · enter next · up prev · esc close") {
		t.Errorf("input = %q", info)
	}
	steps := []struct {
		key  string
		idx  int
		line int
	}{
		{"enter", 0, 10},
		{"down", 1, 50},
		{"ctrl+n", 2, 90},
		{"up", 1, 50},
		{"ctrl+p", 0, 10},
		{"shift+enter", 2, 90},
	}
	for _, s := range steps {
		m.handleKey(press(s.key))
		if m.search.idx != s.idx {
			t.Errorf("%s: idx %d, want %d", s.key, m.search.idx, s.idx)
		}
	}
	m.handleKey(press("enter"))
	if m.offset != 1 { // line 10 - 9
		t.Errorf("offset = %d, want 1", m.offset)
	}
	// The current match is marked on screen with the matched text kept.
	got := screenTranscript(m)
	if got[9] != "the Needle here" {
		t.Errorf("row 9 = %q", got[9])
	}
	m.handleKey(press("esc"))
	if m.search != nil {
		t.Error("esc did not close the search")
	}

	// Backspace on an empty query keeps it empty.
	m.handleKey(press("ctrl+f"))
	m.handleKey(press("backspace"))
	if m.search.query != "" || len(m.search.matches) != 0 {
		t.Errorf("query %q, matches %v", m.search.query, m.search.matches)
	}
	// Keys go to the search, not the editor, while it is open.
	typeText(m, "é")
	if m.input.Value() != "" || m.search.query != "é" {
		t.Errorf("input %q, query %q", m.input.Value(), m.search.query)
	}
	m.handleKey(press("backspace"))
	if m.search.query != "" {
		t.Errorf("backspace left %q", m.search.query)
	}
	m.handleKey(press("ctrl+c"))
	if m.search != nil || m.quitting {
		t.Error("ctrl+c did not just close the search")
	}
}

// TestHighlightSearch checks that marking matches keeps every character
// of the line.
func TestHighlightSearch(t *testing.T) {
	m, _ := newTestModel(t)
	m.search = &searchState{query: "ab", matches: []int{1}, idx: 0}
	lines := []string{"xxABxx", "\x1b[31mab\x1b[0m", "none"}
	out := m.highlightSearch(lines, 0)
	for i, want := range []string{"xxABxx", "ab", "none"} {
		if got := stripANSI(out[i]); got != want {
			t.Errorf("line %d = %q, want %q", i, got, want)
		}
	}
	if out[2] != "none" {
		t.Errorf("a line without a match changed: %q", out[2])
	}
	if out[0] == lines[0] {
		t.Error("the match was not marked")
	}
}

func wheel(up bool) tea.MouseWheelMsg {
	if up {
		return tea.MouseWheelMsg{Button: tea.MouseWheelUp}
	}
	return tea.MouseWheelMsg{Button: tea.MouseWheelDown}
}

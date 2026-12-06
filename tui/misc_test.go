package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/config"
)

func TestStableSplitBoundaries(t *testing.T) {
	tests := []struct {
		src  string
		want string
	}{
		// A blank line at the very end is not a boundary yet: the next
		// block may still be a continuation.
		{"para one\n\n", ""},
		{"a\n\nb\n\nc", "a\n\nb\n\n"},
		{"~~~\nx\n\ny\n~~~\n\nz", "~~~\nx\n\ny\n~~~\n\n"},
		{"  ```\nx\n\n", ""},
		{"a\n   \nb", "a\n   \n"},
	}
	for _, tt := range tests {
		if got := tt.src[:stableSplit(tt.src)]; got != tt.want {
			t.Errorf("stableSplit(%q) prefix = %q, want %q", tt.src, got, tt.want)
		}
	}
}

func TestTrimBlankLines(t *testing.T) {
	tests := []struct{ in, want []string }{
		{[]string{"", "  ", "a", "", "b", "\x1b[0m ", ""}, []string{"a", "", "b"}},
		{[]string{"", ""}, nil},
		{[]string{"a"}, []string{"a"}},
	}
	for _, tt := range tests {
		if got := trimBlankLines(tt.in); strings.Join(got, "|") != strings.Join(tt.want, "|") || len(got) != len(tt.want) {
			t.Errorf("trimBlankLines(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestStreamingMarkdown checks that a streaming message renders the same
// text as the final render, whether or not the stable prefix is cached.
func TestStreamingMarkdown(t *testing.T) {
	md := newMarkdown(testTheme)
	var sm streamingMarkdown
	src := ""
	for _, part := range []string{"# Title\n\n", "Some text.\n\n", "- one\n- two"} {
		src += part
		got := plainLines(sm.render(md, src, 60, false))
		want := plainLines(md.Render(src, 60))
		if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
			t.Errorf("after %q:\n%s\nwant\n%s", part, got, want)
		}
	}
	if sm.prefixLen != len("# Title\n\nSome text.\n\n") {
		t.Errorf("cached prefix = %d bytes", sm.prefixLen)
	}
	// A narrower screen renders the cached prefix again at its width.
	for _, l := range sm.render(md, src, 20, false) {
		if w := ansi.StringWidth(l); w > 20 {
			t.Errorf("line %d wide after resizing: %q", w, ansi.Strip(l))
		}
	}
	if got := plainLines(sm.render(md, src, 60, true)); got != plainLines(md.Render(src, 60)) || sm.prefixLen != 0 {
		t.Errorf("final render = %q", got)
	}
}

func TestCompletionTokens(t *testing.T) {
	cmds := []commandInfo{{"model", "switch"}, {"Mode", "x"}, {"fork", "y"}}
	colon := []commandInfo{{"diff", "show the diff"}, {"log", "tig"}}
	tests := []struct {
		before    string
		firstLine bool
		want      string // titles, or "" for no popup
	}{
		{"/MO", true, "/model,/Mode"},
		{"/model x", true, ""},
		{"/zz", true, ""},
		{"text /mo", true, ""},
		{"@", true, ""},
		// Names starting with what was typed come first, then fuzzy matches.
		{"/mdl", true, "/model"},
		{"/ork", true, "/fork"},
		{":", true, ":diff,:log"},
		{":D", true, ":diff"},
		{":lg", true, ":log"},
		{":diff x", true, ""},
		{":)", true, ""},
		{"::d", true, ""},
		{"see :d", true, ""},
		{":d", false, ""},
	}
	for _, tt := range tests {
		c := computeCompletion(tt.before, tt.firstLine, cmds, colon, t.TempDir())
		var got []string
		if c != nil {
			for _, it := range c.items {
				got = append(got, it.title)
			}
		}
		if strings.Join(got, ",") != tt.want {
			t.Errorf("computeCompletion(%q) = %q, want %q", tt.before, got, tt.want)
		}
	}
}

// TestFileCompletionTokenAtStart checks that an @ token found after a
// space at the start of the line still completes.
func TestFileCompletionTokenAtStart(t *testing.T) {
	m, _ := newTestModel(t)
	writeFile(t, m.app.Paths.Cwd, "notes.md")
	for _, before := range []string{"@no", " @no", "a\tb @no"} {
		c := computeCompletion(before, true, nil, nil, m.app.Paths.Cwd)
		if c == nil || c.token != "@no" || len(c.items) != 1 || c.items[0].value != "@notes.md " {
			t.Errorf("computeCompletion(%q) = %+v", before, c)
		}
	}
}

// TestCompletionRenderWindow checks that the popup scrolls to keep the
// selected row visible.
func TestCompletionRenderWindow(t *testing.T) {
	c := &completion{}
	for _, s := range "abcdefghij" {
		c.items = append(c.items, pickerItem{title: "/" + string(s), detail: "d"})
	}
	c.cursor = 9
	out := c.render(testRC(40), 8)
	if len(out) != 8 {
		t.Fatalf("%d rows", len(out))
	}
	if first, last := plainLines(out[:1]), plainLines(out[7:]); first != "  /c  d" || last != "▸ /j  d" {
		t.Errorf("first %q, last %q", first, last)
	}
	c.cursor = 0
	if first := plainLines(c.render(testRC(40), 8)[:1]); first != "▸ /a  d" {
		t.Errorf("first %q", first)
	}
	// The cursor just past the first window scrolls by one row.
	c.cursor = 8
	out = c.render(testRC(40), 8)
	if first, last := plainLines(out[:1]), plainLines(out[7:]); first != "  /b  d" || last != "▸ /i  d" {
		t.Errorf("cursor 8: first %q, last %q", first, last)
	}
	// A smaller window ends at the cursor too.
	c.cursor = 5
	out = c.render(testRC(40), 3)
	if len(out) != 3 || plainLines(out[:1]) != "  /d  d" || plainLines(out[2:]) != "▸ /f  d" {
		t.Errorf("3 rows at cursor 5: %q", plainLines(out))
	}
	// A popup with fewer rows than it has room for.
	short := &completion{items: c.items[:3], cursor: 1}
	if got := plainLines(short.render(testRC(40), 8)); got != "  /a  d\n▸ /b  d\n  /c  d" {
		t.Errorf("short popup = %q", got)
	}
	// Long rows are cut to the width, the selected one too.
	c.items[8].detail = strings.Repeat("long detail ", 10)
	for i, l := range c.render(testRC(40), 8) {
		if w := ansi.StringWidth(l); w > 36+2 {
			t.Errorf("row %d is %d wide: %q", i, w, ansi.Strip(l))
		}
	}
}

// TestConfigPickerIntNext checks that Enter on an integer setting whose
// value is not one of the choices moves to the next larger choice.
func TestConfigPickerIntNext(t *testing.T) {
	m, ag := newTestModel(t)
	m.runCommand("/config bash.timeout 200")
	if got := ag.Config().Bash.Timeout; got != 200 {
		t.Fatalf("timeout = %d", got)
	}
	m.runCommand("/config")
	m.picker.filter = "bash.timeout"
	m.picker.refilter()
	m.handleKey(press("enter"))
	if got := ag.Config().Bash.Timeout; got != 300 {
		t.Errorf("timeout = %d after enter, want 300", got)
	}
}

// TestConfigItemsShowModel checks that per-model settings name the model
// they apply to.
func TestConfigItemsShowModel(t *testing.T) {
	m, _ := newTestModel(t)
	for _, it := range m.configItems() {
		s, _ := config.LookupSetting(it.value.(string))
		want := s.Description
		if s.PerModel {
			want += " (m)"
		}
		if it.detail != want {
			t.Errorf("%v: detail %q, want %q", it.value, it.detail, want)
		}
	}
	// The model in this test is in no config file, so a per-model
	// setting holds for this session only, and says so.
	m.runCommand("/config reasoning_effort high")
	if got := lastNotice(m); !strings.HasPrefix(got, "warn: changed for this session only: model m is not listed under any provider in ") {
		t.Errorf("notice = %q", got)
	}
	if m.flash != "reasoning_effort = high (this session)" {
		t.Errorf("flash = %q", m.flash)
	}
}

// TestThemePickerRows checks the theme list: "system" first with its
// explanation, and the theme in use marked and selected.
func TestThemePickerRows(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/config theme nord")
	m.runCommand("/theme")
	p := m.picker
	if p == nil || p.items[0].title != "system" || p.items[0].detail != "theme_dark or theme_light, to match the terminal" {
		t.Fatalf("first row = %+v", p.items[0])
	}
	for i, it := range p.items[1:] {
		want := ""
		if it.title == "nord" {
			want = "current"
			if p.cursor != i+1 {
				t.Errorf("cursor %d, want %d", p.cursor, i+1)
			}
		}
		if it.detail != want {
			t.Errorf("%s: detail %q, want %q", it.title, it.detail, want)
		}
	}
	m.handleKey(press("esc"))
}

func TestConfigCommandErrors(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/config nosuch 1")
	if got := lastNotice(m); !strings.HasPrefix(got, "error: unknown setting nosuch; one of: default_model, ") {
		t.Errorf("unknown: %q", got)
	}
	m.runCommand("/config bash.timeout  ")
	if got := lastNotice(m); got != "error: usage: /config bash.timeout VALUE (or /config to pick)" {
		t.Errorf("no value: %q", got)
	}
	m.runCommand("/config bash.timeout soon")
	if got := lastNotice(m); !strings.HasPrefix(got, "error: ") || m.flash == "" {
		t.Errorf("bad value: notice %q, flash %q", got, m.flash)
	}
}

// TestPathCompletion checks that ./ and ../ tokens complete plain paths,
// and that other tokens don't.
func TestPathCompletion(t *testing.T) {
	m, _ := newTestModel(t)
	cwd := m.app.Paths.Cwd
	writeFile(t, cwd, "notes.md")
	sub := filepath.Join(cwd, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		cwd, before, token, value string
	}{
		{cwd, "./no", "./no", "./notes.md "},
		{cwd, "see ./no", "./no", "./notes.md "},
		{cwd, "./su", "./su", "./sub/"},
		{sub, "../no", "../no", "../notes.md "},
		{sub, "x ./../no", "./../no", "./../notes.md "},
		{cwd, "@./no", "@./no", "@./notes.md "},
		{cwd, "no", "", ""},
		{cwd, "a.b/no", "", ""},
		{cwd, ".no", "", ""},
	}
	for _, tt := range tests {
		c := computeCompletion(tt.before, true, nil, nil, tt.cwd)
		if tt.token == "" {
			if c != nil {
				t.Errorf("computeCompletion(%q) = %+v, want none", tt.before, c)
			}
			continue
		}
		if c == nil || c.token != tt.token || len(c.items) == 0 || c.items[0].value != tt.value {
			t.Errorf("computeCompletion(%q) = %+v, want token %q, first %q", tt.before, c, tt.token, tt.value)
		}
	}
}

func writeFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

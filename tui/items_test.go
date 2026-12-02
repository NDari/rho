package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/events"
)

func testRC(width int) *renderCtx {
	return &renderCtx{width: width, theme: testTheme, st: newStyles(testTheme), md: newMarkdown(testTheme),
		hl: newHighlighter(testTheme.Chroma), diff: &diffRenderer{theme: testTheme, hl: newHighlighter(testTheme.Chroma), st: newStyles(testTheme)},
		spinner: "*", cwd: filepath.FromSlash("/work")}
}

// plainLines is the text of lines without styling or trailing padding.
func plainLines(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(ansi.Strip(l), " ")
	}
	return strings.Join(out, "\n")
}

// osArgs gives tool arguments with their slash "path" in the platform's
// form, as a model on that platform sends it.
func osArgs(args string) json.RawMessage {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return json.RawMessage(args)
	}
	p, ok := m["path"].(string)
	if !ok {
		return json.RawMessage(args)
	}
	m["path"] = filepath.FromSlash(p)
	out, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage(args)
	}
	return out
}

// TestToolSummary checks the one-line summary of each tool's arguments
// in its card header.
func TestToolSummary(t *testing.T) {
	home, _ := os.UserHomeDir()
	tests := []struct {
		name, args, want string
	}{
		{"read", `{"path":"/work/src/a.go"}`, filepath.FromSlash("src/a.go")},
		{"read", `{"path":"/work/src/a.go","offset":40}`, filepath.FromSlash("src/a.go:40")},
		{"read", `{"path":"/work/a.go","offset":0}`, "a.go"},
		{"read", `{"path":"/elsewhere/a.go"}`, filepath.FromSlash("/elsewhere/a.go")},
		{"read", `{"path":"` + filepath.ToSlash(filepath.Join(home, "notes.md")) + `"}`, filepath.FromSlash("~/notes.md")},
		{"write", `{"path":"/work/b.txt","content":"x"}`, "b.txt"},
		{"edit", `{"path":"/workshop/c.txt"}`, filepath.FromSlash("/workshop/c.txt")},
		{"bash", `{"command":"go test ./..."}`, "go test ./..."},
		{"bash", `{"command":"cd x\nmake"}`, "cd x …"},
		{"bash", `{"command":"\nmake"}`, " …"},
		{"grep", `{"pattern":"TODO"}`, "TODO"},
		{"grep", `{"pattern":"TODO","path":"/work/core","glob":"*.go"}`, "TODO in core (*.go)"},
		{"find", `{"pattern":"*.md","path":"/work/docs"}`, "*.md in docs"},
		{"ls", `{}`, "."},
		{"ls", `{"path":"/work/core"}`, "core"},
		{"deploy", `{"env":"staging"}`, `{"env":"staging"}`},
		{"deploy", ``, ""},
	}
	for _, tt := range tests {
		ti := &toolItem{name: tt.name, args: osArgs(tt.args)}
		if got := ti.summary(filepath.FromSlash("/work")); got != tt.want {
			t.Errorf("%s %s: summary = %q, want %q", tt.name, tt.args, got, tt.want)
		}
	}
}

// TestToolCardHeader checks the icon, the summary and the right-hand
// stat and duration of a tool card.
func TestToolCardHeader(t *testing.T) {
	code := 2
	zero := 0
	tests := []struct {
		name string
		ti   *toolItem
		want string // header, spaces squeezed
	}{
		{"done", &toolItem{name: "ls", args: json.RawMessage(`{}`), duration: 250 * time.Millisecond, display: &events.Display{Summary: "3 entries"}}, "✓ ls . 3 entries · 250ms"},
		{"failed bash", &toolItem{name: "bash", args: json.RawMessage(`{"command":"make"}`), isError: true, duration: 2500 * time.Millisecond, display: &events.Display{ExitCode: &code}}, "✗ bash make exit 2 · 2.5s"},
		{"bash exit 0", &toolItem{name: "bash", args: json.RawMessage(`{"command":"true"}`), duration: 90 * time.Second, display: &events.Display{ExitCode: &zero}}, "✓ bash true 1m30s"},
		{"diff", &toolItem{name: "edit", args: osArgs(`{"path":"/work/a.go"}`), display: &events.Display{Diff: &events.Diff{Added: 3, Removed: 1}}}, "✓ edit a.go +3 -1"},
		{"new file", &toolItem{name: "write", args: osArgs(`{"path":"/work/n.go"}`), display: &events.Display{Diff: &events.Diff{NewFile: true, Added: 7}}}, "✓ write n.go new file, 7 lines"},
		{"running", &toolItem{name: "bash", args: json.RawMessage(`{"command":"sleep 9"}`), running: true, started: time.Now().Add(-3 * time.Second)}, "* bash sleep 9 3s"},
		{"bash summary ignored", &toolItem{name: "bash", args: json.RawMessage(`{"command":"x"}`), display: &events.Display{Summary: "s"}}, "✓ bash x"},
	}
	for _, tt := range tests {
		lines := tt.ti.render(testRC(80))
		header := strings.Join(strings.Fields(ansi.Strip(lines[0])), " ")
		if header != tt.want {
			t.Errorf("%s: header = %q, want %q", tt.name, header, tt.want)
		}
		if w := ansi.StringWidth(lines[0]); w > 80 {
			t.Errorf("%s: header width %d > 80", tt.name, w)
		}
	}
}

// TestToolCardLongSummary checks that a long command is cut so the
// header keeps its stat on a narrow screen.
func TestToolCardLongSummary(t *testing.T) {
	ti := &toolItem{name: "bash", args: json.RawMessage(`{"command":"` + strings.Repeat("x", 200) + `"}`), duration: time.Second}
	for _, w := range []int{20, 40, 80} {
		h := ti.render(testRC(w))[0]
		plain := ansi.Strip(h)
		if !strings.HasSuffix(plain, "1.0s") || !strings.Contains(plain, "…") {
			t.Errorf("width %d: %q", w, plain)
		}
		if ansi.StringWidth(h) > w {
			t.Errorf("width %d: header is %d wide", w, ansi.StringWidth(h))
		}
		ti.touch()
	}
}

// TestToolCardBody checks what a tool card shows under its header,
// collapsed and expanded.
func TestToolCardBody(t *testing.T) {
	var six []string
	for i := range 8 {
		six = append(six, fmt.Sprintf("err %d", i))
	}
	tests := []struct {
		name     string
		ti       *toolItem
		expand   bool
		wantBody string
	}{
		{"result collapsed", &toolItem{name: "deploy", result: "first\nsecond\nthird\n"}, false, "  └ first  (+2 lines)"},
		{"result expanded", &toolItem{name: "deploy", result: "first\nsecond\n"}, true, "  │ first\n  └ second"},
		{"one-line result", &toolItem{name: "deploy", result: "only"}, false, "  └ only"},
		{"error tail", &toolItem{name: "deploy", isError: true, result: strings.Join(six, "\n")}, false,
			"  │ … 2 lines hidden (ctrl+o)\n  │ err 2\n  │ err 3\n  │ err 4\n  │ err 5\n  │ err 6\n  └ err 7"},
		{"error of six lines", &toolItem{name: "deploy", isError: true, result: strings.Join(six[:6], "\n")}, false,
			"  │ err 0\n  │ err 1\n  │ err 2\n  │ err 3\n  │ err 4\n  └ err 5"},
		{"bash error without output", &toolItem{name: "bash", isError: true, result: "timed out"}, false, "  └ timed out"},
		{"bash three lines", &toolItem{name: "bash", display: &events.Display{Text: "1\n2\n3"}}, false, "  │ 1\n  │ 2\n  └ 3"},
		{"error expanded", &toolItem{name: "deploy", isError: true, result: "a\nb"}, true, "  │ a\n  └ b"},
		{"bash error shows output and the last result line", &toolItem{name: "bash", isError: true, result: "out\nexit status 1", display: &events.Display{Text: "line one\nline two"}}, false,
			"  │ line one\n  │ line two\n  └ exit status 1"},
		{"bash short", &toolItem{name: "bash", display: &events.Display{Text: "a\nb\n"}}, false, "  │ a\n  └ b"},
		{"bash long", &toolItem{name: "bash", display: &events.Display{Text: "1\n2\n3\n4\n5"}}, false, "  │ 3\n  │ 4\n  │ 5\n  └ 5 lines · ctrl+o to expand"},
		{"bash long expanded", &toolItem{name: "bash", display: &events.Display{Text: "1\n2\n3\n4", FullOutputPath: "out/full.txt"}}, true, "  │ 1\n  │ 2\n  │ 3\n  │ 4\n  └ full output: out/full.txt"},
		{"bash empty", &toolItem{name: "bash", display: &events.Display{}}, false, "  └ (no output)"},
		{"text collapsed", &toolItem{name: "read", display: &events.Display{Kind: "text", Text: "body"}}, false, ""},
		{"text expanded", &toolItem{name: "read", display: &events.Display{Kind: "text", Path: "x.txt", Text: "l1\n\tl2\n"}}, true, "  │ l1\n  └     l2"},
		{"running output", &toolItem{name: "bash", running: true, started: time.Now()}, false, ""},
	}
	for _, tt := range tests {
		rc := testRC(80)
		rc.expandAll = tt.expand
		lines := tt.ti.render(rc)
		if got := plainLines(lines[1:]); got != tt.wantBody {
			t.Errorf("%s: body =\n%s\nwant\n%s", tt.name, got, tt.wantBody)
		}
	}

	// Live output shows the last 8 lines.
	ti := &toolItem{name: "bash", running: true, started: time.Now()}
	for i := range 12 {
		fmt.Fprintf(&ti.output, "out %d\n", i)
	}
	if got := plainLines(ti.render(testRC(80))[1:]); got != "  │ out 4\n  │ out 5\n  │ out 6\n  │ out 7\n  │ out 8\n  │ out 9\n  │ out 10\n  └ out 11" {
		t.Errorf("live output:\n%s", got)
	}

	// Body lines are cut to the width, tabs expanded first.
	ti = &toolItem{name: "deploy", result: "\t" + strings.Repeat("y", 100)}
	body := ti.render(testRC(40))[1]
	if w := ansi.StringWidth(body); w != 40 {
		t.Errorf("body width %d, want 40: %q", w, ansi.Strip(body))
	}
}

// TestDiffCardCollapse checks that a long diff is cut at 40 rows unless
// expanded.
func TestDiffCardCollapse(t *testing.T) {
	var lines []events.DiffLine
	for i := range 50 {
		lines = append(lines, events.DiffLine{Kind: events.LineAdded, Text: fmt.Sprintf("l%d", i)})
	}
	ti := &toolItem{name: "write", display: &events.Display{Path: "a.txt", Diff: &events.Diff{Added: 50, Hunks: []events.Hunk{{NewStart: 1, Lines: lines}}}}}
	rc := testRC(80)
	out := ti.render(rc)
	if len(out) != 1+41 || !strings.Contains(ansi.Strip(out[41]), "… 10 more lines (ctrl+o to expand)") {
		t.Errorf("collapsed: %d lines, last %q", len(out), ansi.Strip(out[len(out)-1]))
	}
	rc.expandAll = true
	rc.key = "expanded"
	if out := ti.render(rc); len(out) != 51 {
		t.Errorf("expanded: %d lines, want 51", len(out))
	}
	// Exactly 40 rows fit without a note.
	ti = &toolItem{name: "write", display: &events.Display{Path: "a.txt", Diff: &events.Diff{Added: 40, Hunks: []events.Hunk{{NewStart: 1, Lines: lines[:40]}}}}}
	if out := ti.render(testRC(80)); len(out) != 41 || strings.Contains(plainLines(out), "more lines") {
		t.Errorf("40 rows: %d lines, last %q", len(out), ansi.Strip(out[len(out)-1]))
	}
}

// TestUnifiedDiffNumbers checks the line numbers and signs of a unified
// diff, with numbers padded to the widest.
func TestUnifiedDiffNumbers(t *testing.T) {
	d := &events.Diff{Hunks: []events.Hunk{
		{OldStart: 8, NewStart: 8, Lines: []events.DiffLine{
			{Kind: events.LineContext, Text: "ctx"},
			{Kind: events.LineRemoved, Text: "old"},
			{Kind: events.LineAdded, Text: "new"},
			{Kind: events.LineAdded, Text: "more"},
			{Kind: events.LineContext, Text: "end"},
		}},
		{OldStart: 20, NewStart: 21, Lines: []events.DiffLine{{Kind: events.LineRemoved, Text: "gone"}}},
	}}
	r := &diffRenderer{theme: testTheme, hl: newHighlighter(testTheme.Chroma), st: newStyles(testTheme)}
	var got []string
	for _, l := range r.Render(d, "", 40, false, 0) {
		got = append(got, strings.TrimRight(ansi.Strip(l), " "))
	}
	want := []string{
		" 8  8   ctx",
		" 9    - old",
		"    9 + new",
		"   10 + more",
		"10 11   end",
		strings.Repeat("┄", 40),
		"20    - gone",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("diff:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if out := r.Render(&events.Diff{}, "", 40, false, 0); ansi.Strip(strings.Join(out, "")) != "(no changes)" {
		t.Errorf("empty diff: %q", out)
	}
}

// TestSideBySideDiff checks that side by side pairs removed lines with
// added ones and keeps every line.
func TestSideBySideDiff(t *testing.T) {
	d := &events.Diff{Hunks: []events.Hunk{{OldStart: 1, NewStart: 1, Lines: []events.DiffLine{
		{Kind: events.LineContext, Text: "same"},
		{Kind: events.LineRemoved, Text: "old a"},
		{Kind: events.LineRemoved, Text: "old b"},
		{Kind: events.LineAdded, Text: "new a"},
		{Kind: events.LineContext, Text: "tail"},
	}}}}
	r := &diffRenderer{theme: testTheme, hl: newHighlighter(testTheme.Chroma), st: newStyles(testTheme)}
	out := r.Render(d, "", 61, true, 0)
	var got []string
	for _, l := range out {
		if w := ansi.StringWidth(l); w != 61 {
			t.Errorf("row width %d, want 61: %q", w, ansi.Strip(l))
		}
		left, right, _ := strings.Cut(ansi.Strip(l), "│")
		got = append(got, strings.Join(strings.Fields(left), " ")+" | "+strings.Join(strings.Fields(right), " "))
	}
	want := "1 same | 1 same\n2 - old a | 2 + new a\n3 - old b | \n4 tail | 3 tail"
	if strings.Join(got, "\n") != want {
		t.Errorf("side by side:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	// More added than removed lines, and a hunk that ends with a removal.
	d = &events.Diff{Hunks: []events.Hunk{{OldStart: 1, NewStart: 1, Lines: []events.DiffLine{
		{Kind: events.LineRemoved, Text: "x"},
		{Kind: events.LineAdded, Text: "y"},
		{Kind: events.LineAdded, Text: "z"},
		{Kind: events.LineContext, Text: "c"},
		{Kind: events.LineRemoved, Text: "end"},
	}}}}
	got = nil
	for _, l := range r.Render(d, "", 61, true, 0) {
		left, right, _ := strings.Cut(ansi.Strip(l), "│")
		got = append(got, strings.Join(strings.Fields(left), " ")+" | "+strings.Join(strings.Fields(right), " "))
	}
	want = "1 - x | 1 + y\n | 2 + z\n2 c | 3 c\n3 - end | "
	if strings.Join(got, "\n") != want {
		t.Errorf("side by side:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
}

func TestEmphAt(t *testing.T) {
	emph := []rng{{2, 4}, {7, 9}}
	tests := []struct {
		pos, limit int
		in         bool
		until      int
	}{
		{0, 10, false, 2},
		{2, 10, true, 4},
		{3, 10, true, 4},
		{4, 10, false, 7},
		{8, 10, true, 9},
		{9, 10, false, 10},
		{2, 3, true, 3},
		{0, 1, false, 1},
	}
	for _, tt := range tests {
		in, until := emphAt(emph, tt.pos, tt.limit)
		if in != tt.in || until != tt.until {
			t.Errorf("emphAt(%d, %d) = %v, %d; want %v, %d", tt.pos, tt.limit, in, until, tt.in, tt.until)
		}
	}
}

// TestRenderLineKeepsText checks that a diff line keeps its text and is
// padded or cut to the width.
func TestRenderLineKeepsText(t *testing.T) {
	r := &diffRenderer{theme: testTheme, hl: newHighlighter(testTheme.Chroma), st: newStyles(testTheme)}
	text := `x := fmt.Sprintf("%d", n)`
	a, _ := wordDiff(text, `x := fmt.Sprint(n)`)
	for _, lexer := range []bool{false, true} {
		l := lexerFor("")
		if lexer {
			l = lexerFor("a.go")
		}
		line := r.renderLine(l, text, a, "#331111", "#662222", 40)
		if got := ansi.Strip(line); got != text+strings.Repeat(" ", 40-len(text)) {
			t.Errorf("lexer %v: %q", lexer, got)
		}
		if got := ansi.Strip(r.renderLine(l, text, a, "", "", 10)); got != "x := fmt.…" {
			t.Errorf("lexer %v, cut: %q", lexer, got)
		}
	}
}

func TestWordDiffRanges(t *testing.T) {
	a, b := wordDiff("return a - b", "return a + b")
	if fmt.Sprint(a, b) != "[{9 10}] [{9 10}]" {
		t.Errorf("ranges = %v %v", a, b)
	}
	a, b = wordDiff("hello world", "hello brave world")
	if len(a) != 0 || fmt.Sprint(b) != "[{6 12}]" {
		t.Errorf("insert: %v %v", a, b)
	}
	if a, b := wordDiff("", ""); a != nil || b != nil {
		t.Errorf("empty: %v %v", a, b)
	}
}

// TestWrapKeepsText checks that user messages and notices wrap without
// losing characters, at any width.
func TestWrapKeepsText(t *testing.T) {
	text := "a fairly long message with averyveryverylongwordthatdoesnotfit and\ttabs, plus ünïcödé"
	for _, w := range []int{1, 5, 12, 30, 200} {
		u := &userItem{text: text}
		lines := u.render(testRC(w))
		var b strings.Builder
		for _, l := range lines {
			plain := ansi.Strip(l)
			if lw := ansi.StringWidth(plain); w >= 20 && lw > w {
				t.Errorf("width %d: user line is %d wide: %q", w, lw, plain)
			}
			if !strings.HasPrefix(plain, "▌ ") {
				t.Fatalf("width %d: line %q lacks the bar", w, plain)
			}
			b.WriteString(strings.TrimPrefix(plain, "▌ "))
		}
		if got, want := strings.Join(strings.Fields(b.String()), ""), strings.Join(strings.Fields(expandTabs(text)), ""); got != want {
			t.Errorf("width %d: user text %q, want %q", w, got, want)
		}

		n := &noticeItem{level: "error", text: text}
		b.Reset()
		for i, l := range n.render(testRC(w)) {
			plain := ansi.Strip(l)
			if lw := ansi.StringWidth(plain); w >= 20 && lw > w {
				t.Errorf("width %d: notice line is %d wide: %q", w, lw, plain)
			}
			prefix := "  "
			if i == 0 {
				prefix = "✗ "
			}
			if !strings.HasPrefix(plain, prefix) {
				t.Fatalf("width %d: notice line %d = %q", w, i, plain)
			}
			b.WriteString(strings.TrimPrefix(plain, prefix))
		}
		if got, want := strings.Join(strings.Fields(b.String()), ""), strings.Join(strings.Fields(text), ""); got != want {
			t.Errorf("width %d: notice text %q, want %q", w, got, want)
		}
	}
}

func TestNoticeIcons(t *testing.T) {
	for _, tt := range []struct{ level, want string }{
		{"info", "· hi"}, {"warn", "! hi"}, {"error", "✗ hi"}, {"other", "· hi"},
	} {
		if got := plainLines((&noticeItem{level: tt.level, text: "hi"}).render(testRC(40))); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.level, got, tt.want)
		}
	}
	banner := plainLines((&noticeItem{level: "banner", text: "Files were NOT reverted."}).render(testRC(40)))
	if !strings.Contains(banner, "Files were NOT reverted.") || !strings.HasPrefix(banner, "╭") {
		t.Errorf("banner:\n%s", banner)
	}
}

// TestAssistantItem checks the parts of an assistant message: text,
// what it is preparing, and the cancelled mark.
func TestAssistantItem(t *testing.T) {
	rc := testRC(60)
	a := &assistantItem{text: "Done.", composing: "edit", streaming: true}
	if got := plainLines(a.render(rc)); got != "Done.\n* preparing edit…" {
		t.Errorf("streaming: %q", got)
	}
	a.streaming = false
	a.cancelled = true
	a.touch()
	if got := plainLines(a.render(rc)); got != "Done.\n⏹ cancelled" {
		t.Errorf("cancelled: %q", got)
	}
	// Thinking and text are separated by a blank line.
	b := &assistantItem{text: "Answer", thinking: "one\ntwo"}
	if got := plainLines(b.render(rc)); got != "∴ Thought · 2 lines · ctrl+t to show\n\nAnswer" {
		t.Errorf("with thinking: %q", got)
	}
	// Thinking that ended while the reply still streams shows as done.
	end := time.Date(2026, 11, 20, 9, 5, 0, 0, time.Local)
	c := &assistantItem{thinking: "x", text: "partial", streaming: true, thinkStart: end.Add(-15 * time.Second), thinkEnd: end}
	if got := plainLines(c.render(rc)); got != "∴ Thought for 15s · 09:05:00 · 1 line · ctrl+t to show\n\npartial" {
		t.Errorf("thought while streaming: %q", got)
	}
	// Text after the thinking does not move its end.
	d := &assistantItem{thinking: "x"}
	d.startThinking(end.Add(-5 * time.Second))
	d.endThinking(end)
	d.endThinking(end.Add(30 * time.Second))
	if !d.thinkEnd.Equal(end) {
		t.Errorf("thinkEnd = %v, want %v", d.thinkEnd, end)
	}
	// Ending thinking that never started records nothing.
	e := &assistantItem{}
	e.endThinking(end)
	if !e.thinkEnd.IsZero() {
		t.Errorf("thinkEnd = %v without thinking", e.thinkEnd)
	}
	// Blank text renders nothing.
	if got := (&assistantItem{text: "  \n"}).render(rc); len(got) != 0 {
		t.Errorf("blank: %q", got)
	}
}

func TestCompactionSummaryToggle(t *testing.T) {
	ci := &compactionItem{summary: "the **summary**", before: 500, after: 100}
	rc := testRC(60)
	if got := plainLines(ci.render(rc)); got != "⇣ context compacted  500 → 100 tokens\n  summary hidden · ctrl+o to show" {
		t.Errorf("collapsed: %q", got)
	}
	rc.expandAll = true
	rc.key = "x"
	if got := plainLines(ci.render(rc)); got != "⇣ context compacted  500 → 100 tokens\n  the summary" {
		t.Errorf("expanded: %q", got)
	}
	// A compaction loaded without a count shows no numbers.
	if got := plainLines((&compactionItem{}).render(rc)); got != "⇣ context compacted" {
		t.Errorf("no count: %q", got)
	}
}

func TestTextItem(t *testing.T) {
	ti := &textItem{title: "T", body: "one two three four\nfive"}
	if got := plainLines(ti.render(testRC(12))); got != "T\none two\nthree four\nfive" {
		t.Errorf("plain text: %q", got)
	}
}

// TestRebuildLinesSeparatesItems checks that items are separated by one
// blank line and that items rendering nothing leave no gap.
func TestRebuildLinesSeparatesItems(t *testing.T) {
	m, _ := newTestModel(t)
	m.items = nil
	m.addItem(&noticeItem{level: "info", text: "a"})
	m.addItem(&assistantItem{text: " "})
	m.addItem(&noticeItem{level: "info", text: "b"})
	m.rebuildLines()
	if got := plainLines(m.lines); got != "· a\n\n· b" {
		t.Errorf("lines = %q", got)
	}
	m.items = []item{&assistantItem{}, &noticeItem{level: "info", text: "c"}}
	m.rebuildLines()
	if got := plainLines(m.lines); got != "· c" {
		t.Errorf("lines = %q", got)
	}
}

func TestFormatHelpers(t *testing.T) {
	tests := []struct{ got, want string }{
		{elapsed(400 * time.Millisecond), "0s"},
		{elapsed(1500 * time.Millisecond), "2s"},
		{elapsed(59 * time.Second), "59s"},
		{elapsed(60 * time.Second), "1m0s"},
		{elapsed(83 * time.Second), "1m23s"},
		{formatDuration(999 * time.Millisecond), "999ms"},
		{formatDuration(time.Second), "1.0s"},
		{formatDuration(59900 * time.Millisecond), "59.9s"},
		{formatDuration(time.Minute), "1m0s"},
		{formatDuration(61600 * time.Millisecond), "1m2s"},
		{humanTokens(999), "999"},
		{humanTokens(1000), "1.0k"},
		{humanTokens(123456), "123.5k"},
		{humanBytes(1023), "1023 B"},
		{humanBytes(1024), "1 KB"},
		{humanBytes(1536 * 1024), "1.5 MB"},
		{humanBytes(1 << 20), "1.0 MB"},
		{plural(0, "line"), "0 lines"},
		{plural(1, "line"), "1 line"},
		{plural(2, "tool"), "2 tools"},
		{oneLine(" a\n b\t c "), "a b c"},
		{userText("see", []string{"a.go", "b.go"}, nil), "see\n(attached: a.go, b.go)"},
		{userText("see", nil, nil), "see"},
		{userText("fix", []string{"a.go"}, []app.CommandOutput{{Line: "go test\n./..."}}), "fix\n(attached: a.go, ! go test ./...)"},
		{userText("", nil, []app.CommandOutput{{Line: "ls"}}), "(attached: ! ls)"},
		{strings.Join(lastLines("a\nb\nc\n", 2), ","), "b,c"},
		{strings.Join(lastLines("a\nb", 5), ","), "a,b"},
		{diffStat(nil), ""},
	}
	for i, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%d: got %q, want %q", i, tt.got, tt.want)
		}
	}
}

func TestShortenHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	if got := shortenHome(filepath.Join(home, "proj")); got != "~"+string(filepath.Separator)+"proj" {
		t.Errorf("got %q", got)
	}
	if got := shortenHome("/elsewhere/x"); got != "/elsewhere/x" {
		t.Errorf("got %q", got)
	}
	if got := relPath("", "/a/b"); got != "/a/b" {
		t.Errorf("relPath without cwd = %q", got)
	}
}

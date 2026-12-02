package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/session"
	"github.com/NDari/rho/core/theme"
)

func TestExportHTML(t *testing.T) {
	dir := t.TempDir()
	sess := session.New(dir, dir, "test")
	t.Cleanup(func() { _ = sess.Close() })
	add := func(m provider.Message, display *events.Display) {
		t.Helper()
		e := session.Entry{Type: session.TypeMessage, Message: &m}
		if display != nil {
			e.Display, _ = json.Marshal(display)
		}
		if _, err := sess.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	add(provider.UserText("Fix **the bug** <script>alert(1)</script>"), nil)
	add(AttachCommands(provider.UserText(""), []CommandOutput{{Line: "go vet <x>", ExitCode: 1, Text: "bad <b>\nExit code: 1"}}), nil)
	add(provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockThinking, Text: "look at main.go"},
		provider.Text("Done. See `main.go`:\n\n| a | b |\n|---|---|\n| 1 | 2 |"),
		{Type: provider.BlockToolCall, ID: "c1", Name: "edit", Args: json.RawMessage(`{"path":"main.go"}`)},
	}}, nil)
	add(provider.Message{Role: provider.RoleToolResult, Content: []provider.Block{
		{Type: provider.BlockToolResult, CallID: "c1", Content: []provider.Block{provider.Text("edited")}},
	}}, &events.Display{Kind: "diff", Diff: &events.Diff{Hunks: []events.Hunk{{Lines: []events.DiffLine{
		{Kind: events.LineRemoved, Text: "old()"}, {Kind: events.LineAdded, Text: "new()"},
	}}}}})

	var b bytes.Buffer
	if err := ExportHTML(&b, sess); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, want := range []string{
		"<title>Fix **the bug** &lt;script&gt;alert(1)&lt;/script&gt;</title>",
		"<strong>the bug</strong>",
		"<table>",
		"<code>main.go</code>",
		`<span class="name">edit</span> main.go`,
		`<span class="del">-old()</span>`,
		`<span class="add">&#43;new()</span>`,
		"look at main.go",
		`<details class="item tool error"><summary><span class="name">!</span> go vet &lt;x&gt;</summary><div><pre>bad &lt;b&gt;`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>") {
		t.Error("raw HTML from the conversation reached the page")
	}
}

func TestExportThemes(t *testing.T) {
	dir := t.TempDir()
	sess := session.New(dir, dir, "test")
	t.Cleanup(func() { _ = sess.Close() })
	m := provider.UserText("Run this:\n\n```go\nfunc main() {}\n```")
	if _, err := sess.Append(session.Entry{Type: session.TypeMessage, Message: &m}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		themes   []theme.Theme
		want     []string
		wantNone []string
	}{
		{"default pair", nil,
			[]string{"--bg: #ffffff;", "@media (prefers-color-scheme: dark)", "--bg: #282828;", `<span class="kd">func</span>`}, nil},
		{"one theme", ExportThemes("nord", "", "", dir),
			[]string{"color-scheme: dark;", "--bg: #2e3440;"}, []string{"prefers-color-scheme"}},
		{"system", ExportThemes("system", "dracula", "solarized-light", dir),
			[]string{"--bg: #fdf6e3;", "--bg: #282a36;", "prefers-color-scheme: dark"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := ExportHTML(&b, sess, tt.themes...); err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.want {
				if !strings.Contains(b.String(), want) {
					t.Errorf("page lacks %q", want)
				}
			}
			for _, bad := range tt.wantNone {
				if strings.Contains(b.String(), bad) {
					t.Errorf("page has %q", bad)
				}
			}
		})
	}
}

// TestExportTitle checks the page title: the first line of the first user
// message with text, cut at 80 characters.
func TestExportTitle(t *testing.T) {
	long := strings.Repeat("é", 90)
	tests := []struct {
		name  string
		users []string
		want  string
	}{
		{"first message", []string{"fix the build\nwith details", "later"}, "fix the build"},
		{"blank message skipped", []string{"  ", "real question"}, "real question"},
		{"exactly 80 characters", []string{long[:2*80]}, long[:2*80]},
		{"cut at 80 characters", []string{long}, long[:2*80] + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			sess := session.New(dir, dir, "test")
			t.Cleanup(func() { _ = sess.Close() })
			for _, u := range tt.users {
				m := provider.UserText(u)
				if _, err := sess.Append(session.Entry{Type: session.TypeMessage, Message: &m}); err != nil {
					t.Fatal(err)
				}
			}
			var b bytes.Buffer
			if err := ExportHTML(&b, sess); err != nil {
				t.Fatal(err)
			}
			if want := "<title>" + tt.want + "</title>"; !strings.Contains(b.String(), want) {
				t.Errorf("page lacks %q", want)
			}
		})
	}
}

// TestExportCutsLongResults checks that a tool result over 20,000
// characters is cut, with a note of how much was left out.
func TestExportCutsLongResults(t *testing.T) {
	tests := []struct {
		name   string
		length int
		want   string
		bad    string
	}{
		{"cut", exportMaxResult + 5, strings.Repeat("Z", exportMaxResult) + "\n[... 5 more characters not exported]", strings.Repeat("Z", exportMaxResult+1)},
		{"at the limit", exportMaxResult, strings.Repeat("Z", exportMaxResult), "not exported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			sess := session.New(dir, dir, "test")
			t.Cleanup(func() { _ = sess.Close() })
			for _, m := range []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockToolCall, ID: "c1", Name: "bash", Args: json.RawMessage(`{"command":"cat big"}`)}}},
				{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("c1", strings.Repeat("Z", tt.length), false)}},
			} {
				if _, err := sess.Append(session.Entry{Type: session.TypeMessage, Message: &m}); err != nil {
					t.Fatal(err)
				}
			}
			var b bytes.Buffer
			if err := ExportHTML(&b, sess); err != nil {
				t.Fatal(err)
			}
			if page := b.String(); !strings.Contains(page, tt.want) || strings.Contains(page, tt.bad) {
				t.Errorf("result in the page is not %d characters plus the note", exportMaxResult)
			}
		})
	}
}

func TestExportArgsAndSummary(t *testing.T) {
	if got, want := exportArgs(json.RawMessage(`{"path":"a.go","n":1}`)), "{\n  \"n\": 1,\n  \"path\": \"a.go\"\n}"; got != want {
		t.Errorf("exportArgs = %q, want %q", got, want)
	}
	if got := exportArgs(json.RawMessage(`not json`)); got != "not json" {
		t.Errorf("exportArgs of invalid JSON = %q, want it unchanged", got)
	}
	tests := []struct {
		name, args, want string
	}{
		{"bash", `{"command":"go test ./...\necho done"}`, "go test ./..."},
		{"grep", `{"pattern":"TODO","path":"src"}`, "TODO in src"},
		{"find", `{"pattern":"*.go"}`, "*.go"},
		{"edit", `{"path":"main.go"}`, "main.go"},
	}
	for _, tt := range tests {
		if got := exportSummary(&ToolCall{Name: tt.name, Args: json.RawMessage(tt.args)}); got != tt.want {
			t.Errorf("exportSummary(%s %s) = %q, want %q", tt.name, tt.args, got, tt.want)
		}
	}
}

// TestExportDarkThemeInMediaQuery checks that of two themes the first is
// the page's default and only the second is inside the dark-mode query.
func TestExportDarkThemeInMediaQuery(t *testing.T) {
	css, err := exportCSS(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	light, media, dark := strings.Index(s, "--bg: #ffffff;"), strings.Index(s, "@media (prefers-color-scheme: dark) {\n"), strings.Index(s, "--bg: #282828;")
	if light < 0 || media < 0 || dark < 0 || light >= media || media >= dark || !strings.HasSuffix(s, "}\n}\n") {
		t.Errorf("light theme at %d, media query at %d, dark theme at %d; want them in that order and the query closed at the end", light, media, dark)
	}
}

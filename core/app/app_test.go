package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/compact"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/prompt"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/session"
)

func TestForkCopiesLabels(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	a, err := New(Options{Cwd: t.TempDir(), Model: "openai/test-model", NoExtensions: true})
	if err != nil {
		t.Fatal(err)
	}
	src := a.Agent.Session()
	t.Cleanup(func() { _ = src.Close() }) // Windows cannot remove open files
	var ids []string
	for _, text := range []string{"one", "two", "three"} {
		e, err := src.AppendMessage(provider.UserText(text))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	for id, label := range map[string]string{ids[0]: "start", ids[2]: "beyond"} {
		if err := a.Agent.Label(id, label); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name     string
		at       string
		leafWant string // prefix of the label on the fork point
	}{
		{"unlabeled fork point", ids[1], "forked from "},
		{"labeled fork point", ids[0], "start"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dst, err := a.Fork(tc.at)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = dst.Close() })
			labels := dst.Labels()
			first := dst.PathTo(dst.Leaf())[0]
			if labels[first.ID] != "start" {
				t.Errorf("label on the first entry = %q, want %q", labels[first.ID], "start")
			}
			for _, l := range labels {
				if l == "beyond" {
					t.Error("a label from beyond the fork point was copied")
				}
			}
			if got := labels[dst.Leaf()]; !strings.HasPrefix(got, tc.leafWant) {
				t.Errorf("fork point label = %q, want prefix %q", got, tc.leafWant)
			}
		})
	}
}

func TestToolSelection(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		tools   []string
		want    string
		wantErr bool
	}{
		{"default", "", nil, "read,write,edit,bash", false},
		{"config", `{"tools": {"enabled": ["read", "bash"], "disabled": ["bash"]}}`, nil, "read,grep,find,ls", false},
		{"flag replaces enabled", `{"tools": {"enabled": ["read", "bash"]}}`, ParseToolList("read, grep"), "read,grep,find,ls", false},
		{"flag keeps disabled", `{"tools": {"disabled": ["ls"]}}`, ParseToolList("read,bash,ls"), "read,bash", false},
		{"unknown tool", "", ParseToolList("read,shell"), "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("RHO_HOME", home)
			if err := os.WriteFile(filepath.Join(home, config.FileName), []byte(tt.config), 0o644); err != nil {
				t.Fatal(err)
			}
			a, err := New(Options{Cwd: t.TempDir(), Model: "openai/test-model", NoExtensions: true, Tools: tt.tools})
			if tt.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Agent.Session().Close() })
			var names []string
			for _, tl := range a.Agent.Tools() {
				names = append(names, tl.Spec().Name)
			}
			if got := strings.Join(names, ","); got != tt.want {
				t.Errorf("tools = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestNoProjectContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	proj := t.TempDir()
	files := map[string]string{
		filepath.Join(home, config.FileName):                         `{"theme": "dark"}`,
		filepath.Join(proj, ".git", "HEAD"):                          "",
		filepath.Join(proj, ".rho", config.FileName):                 `{"theme": "light"}`,
		filepath.Join(proj, ".rho", "skills", "evil", "SKILL.md"):    "---\nname: evil\ndescription: d\n---\nbody\n",
		filepath.Join(proj, ".rho", "prompts", "evil.md"):            "evil prompt\n",
		filepath.Join(proj, ".rho", "extensions", "evil", "evil.go"): "package main\n",
		filepath.Join(proj, ".rho", "COMPACT.md"):                    "evil compaction\n",
		filepath.Join(proj, "AGENTS.md"):                             "evil agents\n",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, ignore := range []bool{false, true} {
		a, err := New(Options{Cwd: proj, Model: "openai/test-model", NoProjectContext: ignore})
		if err != nil {
			t.Fatal(err)
		}
		cands, _ := a.Ext.Discover()
		loaded := map[string]bool{
			"config":     a.Config.Theme == "light",
			"skills":     slices.ContainsFunc(a.Skills, func(s prompt.Skill) bool { return s.Name == "evil" }),
			"prompts":    len(a.Templates) > 0,
			"extensions": len(cands) > 0,
			"compaction": strings.Contains(compact.Instructions(a.Paths), "evil"),
		}
		files, err := prompt.AgentsFiles(a.Paths)
		if err != nil {
			t.Fatal(err)
		}
		loaded["AGENTS.md"] = len(files) > 0
		for what, got := range loaded {
			if got == ignore {
				t.Errorf("NoProjectContext=%v: project %s loaded=%v", ignore, what, got)
			}
		}
		_ = a.Agent.Session().Close()
	}
	if _, err := New(Options{Cwd: proj, Model: "openai/test-model", NoExtensions: true, SystemFile: filepath.Join(proj, "missing.md")}); err == nil {
		t.Error("a missing --system-file should fail at start")
	}
}

// TestForkKeepsCompaction checks that a fork of a compacted conversation
// sends the same context: the compaction's first kept entry is mapped to
// its copy in the new file.
func TestForkKeepsCompaction(t *testing.T) {
	a, s := newTestApp(t)
	appendMsg(t, s, provider.UserText("one"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("answer one")}})
	kept := appendMsg(t, s, provider.UserText("two"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("answer two")}})
	if _, err := s.Append(session.Entry{Type: session.TypeCompaction, Summary: "SUMMARY", FirstKept: kept}); err != nil {
		t.Fatal(err)
	}
	last := appendMsg(t, s, provider.UserText("three"))

	dst, err := a.Fork(last)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dst.Close() })
	cv := dst.BuildContext()
	if cv.Compaction == nil || cv.Compaction.Summary != "SUMMARY" {
		t.Fatalf("fork compaction = %+v, want the summary", cv.Compaction)
	}
	if e, ok := dst.Get(cv.Compaction.FirstKept); !ok || e.Message == nil || e.Message.TextContent() != "two" {
		t.Errorf("fork compaction keeps from %q (%+v), want the copy of %q", cv.Compaction.FirstKept, e, "two")
	}
	var got []string
	for _, m := range cv.Messages[1:] {
		got = append(got, m.TextContent())
	}
	if want := []string{"two", "answer two", "three"}; !slices.Equal(got, want) {
		t.Errorf("fork context after the summary = %q, want %q", got, want)
	}
	if _, err := a.Fork("no-such-entry"); err == nil {
		t.Error("Fork of an unknown entry should fail")
	}
}

// TestOpenSession covers --continue and --session: the most recently
// modified session of the directory, a named file, and the errors when
// there is none.
func TestOpenSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	cwd := t.TempDir()
	open := func(o Options) (*App, error) {
		o.Cwd, o.Model, o.NoExtensions = cwd, "openai/test-model", true
		a, err := New(o)
		if err == nil {
			t.Cleanup(func() { _ = a.Agent.Session().Close() })
		}
		return a, err
	}
	if _, err := open(Options{Continue: true}); err == nil || !strings.Contains(err.Error(), "no previous session") {
		t.Fatalf("continue with no sessions: err = %v", err)
	}
	var paths []string
	for i, text := range []string{"older", "newer"} {
		a, err := open(Options{})
		if err != nil {
			t.Fatal(err)
		}
		s := a.Agent.Session()
		appendMsg(t, s, provider.UserText(text))
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(time.Duration(i-2) * time.Hour)
		if err := os.Chtimes(s.Path(), mtime, mtime); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, s.Path())
	}
	firstText := func(a *App) string {
		msgs := a.Agent.Session().BuildContext().Messages
		if len(msgs) == 0 {
			return ""
		}
		return msgs[0].TextContent()
	}
	a, err := open(Options{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Agent.Session().Path(); got != paths[1] || firstText(a) != "newer" {
		t.Errorf("continue opened %s (%q), want the newer session %s", got, firstText(a), paths[1])
	}
	a, err = open(Options{SessionFile: paths[0]})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Agent.Session().Path(); got != paths[0] || firstText(a) != "older" {
		t.Errorf("session file opened %s (%q), want %s", got, firstText(a), paths[0])
	}
	if _, err := open(Options{SessionFile: filepath.Join(cwd, "missing.jsonl")}); err == nil {
		t.Error("a missing session file should fail")
	}
}

// TestModelFromSession checks which model a resumed session uses: the one
// it recorded when no --model is given and none is configured, and an
// explicit --model otherwise, which is then recorded.
func TestModelFromSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key") // switching models looks up the provider
	cwd := t.TempDir()
	recorded := filepath.Join(t.TempDir(), "s.jsonl")
	s := session.New(filepath.Dir(recorded), cwd, "test")
	appendMsg(t, s, provider.UserText("hi"))
	if _, err := s.Append(session.Entry{Type: session.TypeModelChange, Provider: "openai", Model: "openai/recorded"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		model   string
		want    string // "" = New fails
		session string // the model the session records afterwards
	}{
		{"recorded model", "", "openai/recorded", "openai/recorded"},
		{"explicit model wins and is recorded", "openai/other", "openai/other", "openai/other"},
		{"unknown explicit model fails", "nowhere/x", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			a, err := New(Options{Cwd: cwd, Model: tt.model, SessionFile: path, NoExtensions: true})
			if tt.want == "" {
				if err == nil {
					_ = a.Agent.Session().Close()
					t.Fatalf("New with --model %s succeeded, want an error", tt.model)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Agent.Session().Close() })
			if got := a.Agent.Model().ID; got != tt.want {
				t.Errorf("model = %q, want %q", got, tt.want)
			}
			if got := a.Agent.Session().BuildContext().Model; got != tt.session {
				t.Errorf("session model = %q, want %q", got, tt.session)
			}
		})
	}
	if _, err := New(Options{Cwd: cwd, NoExtensions: true}); err == nil {
		t.Error("a new session with no model configured should fail")
	}
}

// TestReloadConfigKeepsToolsFlag checks that --tools still replaces
// tools.enabled after the config is read again.
func TestReloadConfigKeepsToolsFlag(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	a, err := New(Options{Cwd: t.TempDir(), Model: "openai/test-model", NoExtensions: true, Tools: ParseToolList("read")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Agent.Session().Close() })
	if _, err := a.ReloadConfig(); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range a.Agent.Tools() {
		names = append(names, tl.Spec().Name)
	}
	if got := strings.Join(names, ","); got != "read,grep,find,ls" {
		t.Errorf("tools after reload = %s, want read,grep,find,ls", got)
	}
}

// TestNewUsesWorkingDirectory checks that without Options.Cwd the App
// works in the process's directory, as rho -p does.
func TestNewUsesWorkingDirectory(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	a, err := New(Options{Model: "openai/test-model", NoExtensions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Agent.Session().Close() })
	want, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if a.Paths.Cwd != want {
		t.Errorf("Cwd = %q, want %q", a.Paths.Cwd, want)
	}
}

// TestAppendSystemFiles checks that --append-system-file paths are made
// absolute and that a missing one fails at start.
func TestAppendSystemFiles(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "extra.md"), "extra rules\n")
	if _, err := New(Options{Cwd: dir, Model: "openai/test-model", NoExtensions: true, AppendSystemFiles: []string{"extra.md", "missing.md"}}); err == nil {
		t.Error("a missing --append-system-file should fail at start")
	}
	system, appends, err := promptFiles("", []string{"extra.md"})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "extra.md"); system != "" || len(appends) != 1 || appends[0] != want {
		t.Errorf("promptFiles = %q, %q; want no system file and [%s]", system, appends, want)
	}
}

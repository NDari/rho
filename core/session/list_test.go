package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

func TestSummarize(t *testing.T) {
	long := strings.Repeat("é", 100)
	tests := []struct {
		name string
		// build appends to a fresh session in a file.
		build    func(t *testing.T, s *Session)
		title    string
		model    string
		messages int
	}{
		{
			name: "title skips synthetic and assistant messages",
			build: func(t *testing.T, s *Session) {
				m := provider.UserText("compacted summary")
				m.Meta.Synthetic = SyntheticCompaction
				if _, err := s.AppendMessage(m); err != nil {
					t.Fatal(err)
				}
				appendText(t, s, provider.RoleAssistant, "assistant first")
				appendText(t, s, provider.RoleUser, "  the real\n\tquestion  ")
				appendText(t, s, provider.RoleUser, "a later question")
			},
			title:    "the real question",
			messages: 4,
		},
		{
			name: "model from the last change or assistant reply",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, "q")
				if _, err := s.AppendMessage(provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("a")}, Meta: provider.Meta{Model: "m1"}}); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Append(Entry{Type: TypeModelChange, Provider: "p", Model: "m2"}); err != nil {
					t.Fatal(err)
				}
				// A user message's model is not the session's model.
				if _, err := s.AppendMessage(provider.Message{Role: provider.RoleUser, Content: []provider.Block{provider.Text("q2")}, Meta: provider.Meta{Model: "not-this"}}); err != nil {
					t.Fatal(err)
				}
				// An assistant reply without a model keeps the last one.
				appendText(t, s, provider.RoleAssistant, "a2")
			},
			title:    "q",
			model:    "m2",
			messages: 4,
		},
		{
			name: "label is the title",
			build: func(t *testing.T, s *Session) {
				e := appendText(t, s, provider.RoleUser, "question")
				if _, err := s.Append(Entry{Type: TypeLabel, Target: e.ID, Label: "named"}); err != nil {
					t.Fatal(err)
				}
			},
			title:    "named",
			messages: 1,
		},
		{
			name: "a removed label is not the title",
			build: func(t *testing.T, s *Session) {
				e := appendText(t, s, provider.RoleUser, "question")
				label(t, s, e.ID, "named")
				label(t, s, e.ID, "")
			},
			title:    "question",
			messages: 1,
		},
		{
			name: "a replaced label gives the new one",
			build: func(t *testing.T, s *Session) {
				e := appendText(t, s, provider.RoleUser, "question")
				label(t, s, e.ID, "old")
				label(t, s, e.ID, "new")
			},
			title:    "new",
			messages: 1,
		},
		{
			name: "the latest label still set is the title",
			build: func(t *testing.T, s *Session) {
				a := appendText(t, s, provider.RoleUser, "first")
				b := appendText(t, s, provider.RoleUser, "second")
				label(t, s, a.ID, "on first")
				label(t, s, b.ID, "on second")
				label(t, s, b.ID, "")
			},
			title:    "on first",
			messages: 2,
		},
		{
			name: "after a clear, the next message is the title",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, "first")
				if err := s.Checkout(""); err != nil {
					t.Fatal(err)
				}
				appendText(t, s, provider.RoleUser, "after the clear")
				appendText(t, s, provider.RoleUser, "later")
			},
			title:    "after the clear",
			messages: 3,
		},
		{
			name: "a clear with nothing after it keeps the title",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, "first")
				if err := s.Checkout(""); err != nil {
					t.Fatal(err)
				}
			},
			title:    "first",
			messages: 1,
		},
		{
			name: "a label wins over the message after a clear",
			build: func(t *testing.T, s *Session) {
				e := appendText(t, s, provider.RoleUser, "first")
				label(t, s, e.ID, "named")
				if err := s.Checkout(""); err != nil {
					t.Fatal(err)
				}
				appendText(t, s, provider.RoleUser, "after the clear")
			},
			title:    "named",
			messages: 2,
		},
		{
			name: "message entry without a message",
			build: func(t *testing.T, s *Session) {
				if _, err := s.Append(Entry{Type: TypeMessage}); err != nil {
					t.Fatal(err)
				}
				appendText(t, s, provider.RoleUser, "after it")
			},
			title:    "after it",
			messages: 1,
		},
		{
			name: "no messages",
			build: func(t *testing.T, s *Session) {
				if _, err := s.Append(Entry{Type: TypeModelChange, Provider: "p", Model: "m"}); err != nil {
					t.Fatal(err)
				}
			},
			title: "(empty)",
			model: "m",
		},
		{
			name: "title of exactly 100 characters is kept whole",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, long)
			},
			title:    long,
			messages: 1,
		},
		{
			name: "longer title is cut to 100 characters",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, long+"x")
			},
			title:    long + "…",
			messages: 1,
		},
		{
			name: "line longer than the default scanner buffer",
			build: func(t *testing.T, s *Session) {
				appendText(t, s, provider.RoleUser, "big")
				appendText(t, s, provider.RoleAssistant, strings.Repeat("x", 3<<20))
				appendText(t, s, provider.RoleUser, "after")
			},
			title:    "big",
			messages: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(t.TempDir(), "/work", "test")
			tt.build(t, s)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			info, err := Summarize(s.Path())
			if err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(s.Path())
			if err != nil {
				t.Fatal(err)
			}
			if info.Path != s.Path() || info.ID != s.ID() || info.Cwd != "/work" || !info.Created.Equal(s.Header().TS) {
				t.Errorf("header fields = %+v, want id %s cwd /work created %v", info, s.ID(), s.Header().TS)
			}
			if info.Size != st.Size() || !info.Modified.Equal(st.ModTime()) {
				t.Errorf("size %d modified %v, want %d %v", info.Size, info.Modified, st.Size(), st.ModTime())
			}
			if info.Title != tt.title {
				t.Errorf("title = %q, want %q", info.Title, tt.title)
			}
			if info.Model != tt.model {
				t.Errorf("model = %q, want %q", info.Model, tt.model)
			}
			if info.Messages != tt.messages {
				t.Errorf("messages = %d, want %d", info.Messages, tt.messages)
			}
		})
	}
}

// TestSummarizeWithoutHeader leaves the header fields empty when the first
// entry is not a header, instead of taking them from that entry.
func TestSummarizeWithoutHeader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	data := `{"id":"m1","type":"message","ts":"2026-01-02T03:04:05Z","cwd":"/not-a-header","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := Summarize(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "" || info.Cwd != "" || !info.Created.IsZero() {
		t.Errorf("header fields = %q %q %v, want empty", info.ID, info.Cwd, info.Created)
	}
	if info.Messages != 1 || info.Title != "hi" {
		t.Errorf("messages %d title %q, want 1 and hi", info.Messages, info.Title)
	}
}

func TestListSkipsOtherFiles(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, "/w", "test")
	appendText(t, s, provider.RoleUser, "the session")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// A directory named like a session, a session-shaped file with another
	// extension, and an unreadable .jsonl file are all left out. Their
	// names sort before the session's, so skipping them must not end the
	// listing.
	if err := os.Mkdir(filepath.Join(dir, "0dir.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0copy.jsonl.bak"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "0broken.jsonl")); err != nil {
		t.Skip("symlinks not available:", err)
	}
	list, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Path != s.Path() {
		t.Errorf("list = %+v, want only %s", list, s.Path())
	}
}

func TestListMissingAndEmptyDir(t *testing.T) {
	for name, dir := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "nope"),
		"empty":   t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			list, err := List(dir)
			if err != nil || len(list) != 0 {
				t.Errorf("List = %v, %v; want nothing and no error", list, err)
			}
			latest, err := Latest(dir)
			if err != nil || latest != "" {
				t.Errorf("Latest = %q, %v; want empty and no error", latest, err)
			}
		})
	}
}

// label sets (or with "" removes) the label of entry id.
func label(t *testing.T, s *Session, id, text string) {
	t.Helper()
	if _, err := s.Append(Entry{Type: TypeLabel, Target: id, Label: text}); err != nil {
		t.Fatal(err)
	}
}

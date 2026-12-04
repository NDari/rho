package session

import (
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

// TestCompactionContextCases checks which compaction the context starts
// from and which messages it keeps after the summary.
func TestCompactionContextCases(t *testing.T) {
	tests := []struct {
		name string
		// build appends entries and returns the summary the context must use.
		build   func(t *testing.T, s *Session) string
		want    []string // message texts after the summary
		summary bool     // whether a summary message comes first
	}{
		{
			name: "no compaction",
			build: func(t *testing.T, s *Session) string {
				appendText(t, s, provider.RoleUser, "u1")
				appendText(t, s, provider.RoleAssistant, "a1")
				return ""
			},
			want: []string{"u1", "a1"},
		},
		{
			name: "latest of two compactions wins",
			build: func(t *testing.T, s *Session) string {
				appendText(t, s, provider.RoleUser, "u1")
				k1 := appendText(t, s, provider.RoleUser, "u2")
				compactAt(t, s, "first summary", k1.ID)
				k2 := appendText(t, s, provider.RoleUser, "u3")
				appendText(t, s, provider.RoleAssistant, "a3")
				compactAt(t, s, "second summary", k2.ID)
				appendText(t, s, provider.RoleUser, "u4")
				return "second summary"
			},
			want:    []string{"u3", "a3", "u4"},
			summary: true,
		},
		{
			name: "nothing kept before the compaction",
			build: func(t *testing.T, s *Session) string {
				appendText(t, s, provider.RoleUser, "u1")
				appendText(t, s, provider.RoleAssistant, "a1")
				compactAt(t, s, "all of it", "")
				appendText(t, s, provider.RoleUser, "u2")
				return "all of it"
			},
			want:    []string{"u2"},
			summary: true,
		},
		{
			name: "first kept entry not on the path",
			build: func(t *testing.T, s *Session) string {
				appendText(t, s, provider.RoleUser, "u1")
				compactAt(t, s, "S", "not-an-entry")
				appendText(t, s, provider.RoleUser, "u2")
				return "S"
			},
			want:    []string{"u2"},
			summary: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New("", "/w", "test")
			summary := tt.build(t, s)
			c := s.BuildContext()
			got := texts(c)
			if tt.summary {
				if c.Compaction == nil || c.Compaction.Summary != summary {
					t.Fatalf("compaction = %+v, want summary %q", c.Compaction, summary)
				}
				if len(got) == 0 || !strings.Contains(got[0], "<summary>\n"+summary+"\n</summary>") {
					t.Fatalf("first message = %q, want the summary %q", got, summary)
				}
				if c.EntryIDs[0] != "" || c.Messages[0].Meta.Synthetic != SyntheticCompaction {
					t.Errorf("summary message must be synthetic with no entry id: %+v", c.Messages[0])
				}
				got = got[1:]
			} else if c.Compaction != nil {
				t.Errorf("compaction = %+v, want none", c.Compaction)
			}
			if !equal(got, tt.want) {
				t.Errorf("messages = %q, want %q", got, tt.want)
			}
			if len(c.EntryIDs) != len(c.Messages) {
				t.Errorf("entry ids = %d for %d messages", len(c.EntryIDs), len(c.Messages))
			}
		})
	}
}

func compactAt(t *testing.T, s *Session, summary, firstKept string) {
	t.Helper()
	if _, err := s.Append(Entry{Type: TypeCompaction, Summary: summary, FirstKept: firstKept}); err != nil {
		t.Fatal(err)
	}
}

// TestContextModel takes the provider and model from the last model change
// on the path, ignoring changes on other branches.
func TestContextModel(t *testing.T) {
	s := New("", "/w", "test")
	if _, err := s.Append(Entry{Type: TypeModelChange, Provider: "p1", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	u := appendText(t, s, provider.RoleUser, "u1")
	if _, err := s.Append(Entry{Type: TypeModelChange, Provider: "p2", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	appendText(t, s, provider.RoleUser, "u2")
	if c := s.BuildContext(); c.Provider != "p2" || c.Model != "m2" {
		t.Errorf("model = %s/%s, want p2/m2", c.Provider, c.Model)
	}
	if c := s.ContextAt(u.ID); c.Provider != "p1" || c.Model != "m1" {
		t.Errorf("model at u1 = %s/%s, want p1/m1", c.Provider, c.Model)
	}
}

// TestContextModelFromReplies covers sessions written before the starting
// model was recorded: without a model change, the model is the one of the
// last reply on the path.
func TestContextModelFromReplies(t *testing.T) {
	s := New("", "/w", "test")
	if c := s.BuildContext(); c.Model != "" {
		t.Errorf("empty session model = %q", c.Model)
	}
	appendText(t, s, provider.RoleUser, "u1")
	if _, err := s.AppendMessage(provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("a1")}, Meta: provider.Meta{Provider: "p1", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if c := s.BuildContext(); c.Provider != "p1" || c.Model != "m1" {
		t.Errorf("model = %s/%s, want p1/m1 from the reply", c.Provider, c.Model)
	}
	if _, err := s.Append(Entry{Type: TypeModelChange, Provider: "p2", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if c := s.BuildContext(); c.Provider != "p2" || c.Model != "m2" {
		t.Errorf("model = %s/%s, want p2/m2 from the model change", c.Provider, c.Model)
	}
}

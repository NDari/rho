package agent

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/session"
	"github.com/NDari/rho/core/tools"
)

// appendAfter appends e once the clock has moved past the session's last
// entry, so entries compare by time even where the clock is coarse.
func appendAfter(t *testing.T, s *session.Session, e session.Entry) string {
	t.Helper()
	if entries := s.Entries(); len(entries) > 0 {
		last := entries[len(entries)-1].TS
		deadline := time.Now().Add(5 * time.Second)
		for !time.Now().UTC().After(last) {
			if time.Now().After(deadline) {
				t.Fatal("the clock does not move")
			}
			time.Sleep(time.Millisecond)
		}
	}
	got, err := s.Append(e)
	if err != nil {
		t.Fatal(err)
	}
	return got.ID
}

func userMsg(text string) session.Entry {
	m := provider.UserText(text)
	return session.Entry{Type: session.TypeMessage, Message: &m}
}

func assistantMsg(u *provider.Usage, blocks ...provider.Block) session.Entry {
	m := provider.Message{Role: provider.RoleAssistant, Content: blocks, Meta: provider.Meta{Model: "m", Usage: u}}
	return session.Entry{Type: session.TypeMessage, Message: &m}
}

// TestEstimateContext checks the context size estimate: the last reported
// usage plus characters / 4 + 4 for each later message, or, without usage
// to go by, 1500 for the system prompt and tools plus every message.
func TestEstimateContext(t *testing.T) {
	text := provider.Text
	thinking := provider.Block{Type: provider.BlockThinking, Text: strings.Repeat("t", 4000)}
	replayed := provider.Block{Type: provider.BlockThinking, Text: strings.Repeat("t", 4000), Opaque: []byte("sig")}
	y400 := strings.Repeat("y", 400) // 104 tokens
	y200 := strings.Repeat("y", 200) // 54 tokens
	tests := []struct {
		name    string
		entries func(t *testing.T, s *session.Session)
		want    int
	}{
		{"reported usage plus later messages", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 5000, OutputTokens: 100}, text("a")))
			appendAfter(t, s, userMsg(y400))
			appendAfter(t, s, userMsg(y200))
		}, 5000 + 100 + 104 + 54},
		{"the latest usage wins", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 1000, OutputTokens: 10}, text("a")))
			appendAfter(t, s, userMsg("q2"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 5000, OutputTokens: 100}, text("b")))
		}, 5100},
		{"zero usage counts characters", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{}, text("a")))
		}, 1500 + 4 + 4},
		{"no usage counts characters", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(nil, text("a")))
		}, 1500 + 4 + 4},
		// The output tokens were mostly thinking that is not sent again:
		// the input plus the rest of the response by estimate (4) and the
		// later message.
		{"thinking not sent again", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 5000, OutputTokens: 3000}, thinking, text("a")))
			appendAfter(t, s, userMsg(y400))
		}, 5000 + 4 + 104},
		{"replayed thinking is sent again", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 5000, OutputTokens: 3000}, replayed, text("a")))
			appendAfter(t, s, userMsg(y400))
		}, 8000 + 104},
		// Usage reported before a compaction counted the whole old
		// context. The summary message is 103 characters: 29 tokens.
		{"usage from before a compaction is ignored", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 50000, OutputTokens: 100}, text("a")))
			kept := appendAfter(t, s, userMsg("q2"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 60000, OutputTokens: 100}, text("b")))
			appendAfter(t, s, session.Entry{Type: session.TypeCompaction, Summary: "S", FirstKept: kept})
		}, 1500 + 29 + 4 + 4},
		{"usage from after a compaction counts", func(t *testing.T, s *session.Session) {
			appendAfter(t, s, userMsg("q"))
			kept := appendAfter(t, s, userMsg("q2"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 60000, OutputTokens: 100}, text("b")))
			appendAfter(t, s, session.Entry{Type: session.TypeCompaction, Summary: "S", FirstKept: kept})
			appendAfter(t, s, userMsg("q3"))
			appendAfter(t, s, assistantMsg(&provider.Usage{InputTokens: 3000, OutputTokens: 50}, text("c")))
		}, 3050},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _, _ := newTestAgent(t, fake.New("fake"))
			tt.entries(t, a.Session())
			if got := a.EstimateContext(a.Session().BuildContext()); got != tt.want {
				t.Errorf("EstimateContext = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestTurnCostAndUsage checks the cost and usage added up over the
// requests of a turn, and the session cost rebuilt from the file, which
// skips messages from models no longer configured.
func TestTurnCostAndUsage(t *testing.T) {
	u1 := provider.Usage{InputTokens: 10000, OutputTokens: 1000, CacheReadTokens: 6000, CacheWriteTokens: 2000}
	u2 := provider.Usage{InputTokens: 12000, OutputTokens: 500, CacheReadTokens: 10000}
	fp := fake.New("fake",
		fake.Step{Calls: []fake.Call{{Name: "ls", Args: map[string]string{}}}, Usage: u1},
		fake.Step{Text: "done", Usage: u2},
	)
	a, _, _ := newTestAgent(t, fp)
	cfg := a.Config()
	cfg.Models[0].Pricing = &config.Pricing{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 3.75}
	a.SetConfig(cfg)
	// A message from a model that is no longer configured has no price.
	appendAfter(t, a.Session(), userMsg("earlier"))
	gone := assistantMsg(&provider.Usage{InputTokens: 1000, OutputTokens: 1000}, provider.Text("old"))
	gone.Message.Meta.Model = "gone"
	appendAfter(t, a.Session(), gone)

	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// Per million tokens: uncached input 2000*3, cache reads 6000*0.3,
	// cache writes 2000*3.75, output 1000*15 = 30300; then 2000*3 +
	// 10000*0.3 + 500*15 = 16500.
	const want = (30300.0 + 16500.0) / 1e6
	near := func(x float64) bool { return math.Abs(x-want) < 1e-12 }
	turn := a.LastTurn()
	if !near(turn.Cost) || !near(a.Cost()) {
		t.Errorf("turn cost = %v, session cost = %v, want %v", turn.Cost, a.Cost(), want)
	}
	wantUsage := provider.Usage{InputTokens: 22000, OutputTokens: 1500, CacheReadTokens: 16000, CacheWriteTokens: 2000}
	if turn.Usage != wantUsage {
		t.Errorf("turn usage = %+v, want %+v", turn.Usage, wantUsage)
	}
	if turn.Steps != 2 {
		t.Errorf("steps = %d, want 2", turn.Steps)
	}
	// Entries without a message, such as labels, have no cost.
	if err := a.Label(a.Session().Leaf(), "checked"); err != nil {
		t.Fatal(err)
	}
	b := New(Options{Config: a.Config(), Paths: a.Paths(), Session: a.Session(), Providers: a.providers, Model: a.Model()})
	if !near(b.Cost()) {
		t.Errorf("session cost rebuilt from the file = %v, want %v", b.Cost(), want)
	}
}

func TestContextReport(t *testing.T) {
	fp := fake.New("fake", fake.Step{Text: "abcdefgh"})
	a, _, _ := newTestAgent(t, fp)
	a.SetTools([]tools.Tool{noteTool{"Takes notes."}, quickTool{}})
	if err := a.Run(context.Background(), provider.UserText("q")); err != nil {
		t.Fatal(err)
	}
	r, err := a.ContextReport()
	if err != nil {
		t.Fatal(err)
	}
	// Tools count (characters + 3) / 4 of name, description and
	// parameters: "note"+"Takes notes."+`{"type":"object"}` is 33
	// characters (9 tokens), "quick"+`{"type":"object"}` 22 (6).
	// Messages: "q" is 4 tokens, "abcdefgh" 6.
	if r.ToolTokens != 15 || r.MessageTokens != 10 || r.Messages != 2 || r.Window != 100000 || r.Compacted {
		t.Errorf("report = tools %d, messages %d tokens in %d, window %d, compacted %v; want 15, 10 in 2, 100000, false",
			r.ToolTokens, r.MessageTokens, r.Messages, r.Window, r.Compacted)
	}
	parts := 0
	for _, p := range r.Parts {
		parts += p.Tokens
	}
	if len(r.Parts) < 2 || parts == 0 || r.Total != parts+15+10 {
		t.Errorf("total = %d with %d parts of %d tokens, want the parts plus 25", r.Total, len(r.Parts), parts)
	}
}

// TestCompactionKeepsRecentTokens checks how much compaction keeps:
// compaction.keep_recent tokens, or half of that after a context
// overflow, so the retried request fits.
func TestCompactionKeepsRecentTokens(t *testing.T) {
	big := strings.Repeat("x", 3996) // 1003 tokens
	tests := []struct {
		name     string
		overflow bool
		perModel bool   // set keep_recent on the model rather than globally
		want     string // the first kept message
	}{
		// From the end: 4 ("go"), 1007, 2010, 3013 tokens reach 3000 at a2.
		{"manual", false, false, "a2"},
		// 4, 1007, 2010 reach 1500 at u3.
		{"overflow", true, false, "u3"},
		// The model's compaction_keep_recent wins over the global value.
		{"per model", false, true, "a2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fp := fake.New("fake")
			a, _, _ := newTestAgent(t, fp)
			cfg := a.Config()
			cfg.Compaction.KeepRecent = 3000
			if tt.perModel {
				cfg.Compaction.KeepRecent = 50000
				cfg.Models[0].CompactionKeepRecent = 3000
			}
			a.SetConfig(cfg)
			if err := a.SetModel("m"); err != nil {
				t.Fatal(err)
			}
			s := a.Session()
			ids := map[string]string{}
			for _, n := range []string{"u1", "a1", "u2", "a2", "u3", "a3"} {
				e := userMsg(n + big)
				if n[0] == 'a' {
					e = assistantMsg(nil, provider.Text(n+big))
				}
				ids[n] = appendAfter(t, s, e)
			}
			ctx := context.Background()
			if tt.overflow {
				fp.Add(fake.Step{Err: &provider.Error{Kind: provider.ErrContextOverflow, Message: "too long"}}, fake.Step{Text: "SUMMARY"}, fake.Step{Text: "after"})
				if err := a.Run(ctx, provider.UserText("go")); err != nil {
					t.Fatal(err)
				}
			} else {
				appendAfter(t, s, userMsg("go"))
				fp.Add(fake.Step{Text: "SUMMARY"})
				if err := a.Compact(ctx); err != nil {
					t.Fatal(err)
				}
			}
			cv := s.BuildContext()
			if cv.Compaction == nil || cv.Compaction.FirstKept != ids[tt.want] {
				t.Errorf("compaction = %+v, want it to keep from %s (%s)", cv.Compaction, tt.want, ids[tt.want])
			}
		})
	}
}

// TestCompactingAgainNeedsNewMessages checks that compacting right after a
// compaction does nothing: only the summary would be summarized again.
func TestCompactingAgainNeedsNewMessages(t *testing.T) {
	fp := fake.New("fake", fake.Step{Text: "first"}, fake.Step{Text: "SUMMARY"})
	a, _, _ := newTestAgent(t, fp)
	ctx := context.Background()
	if err := a.Run(ctx, provider.UserText("one")); err != nil {
		t.Fatal(err)
	}
	if err := a.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Compact(ctx); !errors.Is(err, ErrNothingToCompact) {
		t.Errorf("second Compact: err = %v, want ErrNothingToCompact", err)
	}
	if len(fp.Requests) != 2 {
		t.Errorf("%d requests, want 2 (no second summary)", len(fp.Requests))
	}
}

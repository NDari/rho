package agent

import (
	"testing"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/session"
)

// TestCacheStatsFollowSession checks that the statistics count each
// request as it happens, reach frontends in usage events, and are rebuilt
// from the session file.
func TestCacheStatsFollowSession(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Text: "one", Usage: provider.Usage{InputTokens: 1000, OutputTokens: 10, CacheWriteTokens: 1000}},
		fake.Step{Text: "two", Usage: provider.Usage{InputTokens: 1100, OutputTokens: 10, CacheReadTokens: 1000, CacheWriteTokens: 100}},
	)
	a, rec := newFileAgent(t, fp)
	runTurn(t, a, "first")
	runTurn(t, a, "second")
	want := provider.CacheStats{Requests: 2, Hits: 1, InputTokens: 2100, CachedTokens: 1000, WriteTokens: 1100}
	if got := a.CacheStats(); got != want {
		t.Fatalf("live stats = %+v, want %+v", got, want)
	}
	var last events.Usage
	rec.mu.Lock()
	for _, e := range rec.events {
		if u, ok := e.(events.Usage); ok {
			last = u
		}
	}
	rec.mu.Unlock()
	if last.SessionCache != want {
		t.Errorf("last usage event has %+v, want %+v", last.SessionCache, want)
	}

	s, err := session.Open(a.Session().Path())
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := newTestAgent(t, fake.New("fake"))
	if err := b.SetSession(s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := b.CacheStats(); got != want {
		t.Errorf("reopened stats = %+v, want %+v", got, want)
	}
}

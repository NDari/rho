package agent

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// newIdleAgent returns an agent whose provider has idle compaction on,
// after two turns that each report a context of tokens.
func newIdleAgent(t *testing.T, tokens int, more ...fake.Step) (*Agent, *recorder) {
	t.Helper()
	big := provider.Usage{InputTokens: tokens}
	fp := fake.New("fake", append([]fake.Step{{Text: "first", Usage: big}, {Text: "second", Usage: big}}, more...)...)
	a, rec, _ := newTestAgent(t, fp)
	cfg := a.Config()
	p := cfg.Providers["fake"]
	p.IdleCompaction = true
	cfg.Providers["fake"] = p
	a.SetConfig(cfg)
	for _, msg := range []string{"one", "two"} {
		if err := a.Run(context.Background(), provider.UserText(msg)); err != nil {
			t.Fatal(err)
		}
	}
	return a, rec
}

// compactionEnds returns the compaction_end events recorded so far.
func compactionEnds(rec *recorder) []events.CompactionEnd {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []events.CompactionEnd
	for _, e := range rec.events {
		if ce, ok := e.(events.CompactionEnd); ok {
			out = append(out, ce)
		}
	}
	return out
}

func TestIdleCompactionRunsBeforeTheCacheExpires(t *testing.T) {
	a, rec := newIdleAgent(t, 60000, fake.Step{Text: "SUMMARY"})
	if a.idleTimer == nil {
		t.Fatal("no idle compaction timer after a turn")
	}
	// Pretend the last request went out just under the lead time before
	// the 5-minute cache expires, so the timer fires at once.
	a.mu.Lock()
	a.lastSent = time.Now().Add(-(config.DefaultCacheTTL*time.Second - config.IdleCompactionLead) + 10*time.Millisecond)
	a.mu.Unlock()
	a.scheduleIdle()
	deadline := time.Now().Add(5 * time.Second)
	for len(compactionEnds(rec)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	a.Wait()
	ends := compactionEnds(rec)
	if len(ends) != 1 || ends[0].Error != "" {
		t.Fatalf("compaction_end events = %+v", ends)
	}
	var reason string
	for _, e := range rec.events {
		if cs, ok := e.(events.CompactionStart); ok {
			reason = cs.Reason
		}
	}
	if reason != "idle" {
		t.Errorf("compaction reason = %q, want idle", reason)
	}
	if cv := a.Session().BuildContext(); cv.Compaction == nil || cv.Compaction.Summary != "SUMMARY" {
		t.Errorf("compaction = %+v", cv.Compaction)
	}
	if a.Busy() {
		t.Error("agent still busy after idle compaction")
	}
}

func TestIdleCompactionSkips(t *testing.T) {
	t.Run("small context", func(t *testing.T) {
		a, rec := newIdleAgent(t, 1000)
		a.idleCompact(a.idleGen)
		if len(compactionEnds(rec)) != 0 {
			t.Error("compacted a context below idle_compaction_min_tokens")
		}
	})
	t.Run("at the minimum it compacts", func(t *testing.T) {
		a, rec := newIdleAgent(t, config.DefaultIdleCompactionMinTokens, fake.Step{Text: "SUMMARY"})
		a.idleCompact(a.idleGen)
		if ends := compactionEnds(rec); len(ends) != 1 || ends[0].Error != "" {
			t.Errorf("compaction_end events = %+v, want one that succeeded", ends)
		}
	})
	t.Run("stale timer", func(t *testing.T) {
		a, rec := newIdleAgent(t, 60000)
		a.idleCompact(a.idleGen - 1)
		if len(compactionEnds(rec)) != 0 {
			t.Error("a timer from an earlier generation compacted")
		}
	})
	t.Run("expired cache", func(t *testing.T) {
		a, _ := newIdleAgent(t, 60000)
		a.mu.Lock()
		a.lastSent = time.Now().Add(-time.Hour)
		a.mu.Unlock()
		a.scheduleIdle()
		if a.idleTimer != nil {
			t.Error("scheduled idle compaction for a cache that has expired")
		}
	})
	t.Run("turned off", func(t *testing.T) {
		fp := fake.New("fake", fake.Step{Text: "ok", Usage: provider.Usage{InputTokens: 60000}})
		a, _, _ := newTestAgent(t, fp)
		if err := a.Run(context.Background(), provider.UserText("hi")); err != nil {
			t.Fatal(err)
		}
		if a.idleTimer != nil {
			t.Error("scheduled idle compaction with idle_compaction off")
		}
	})
	t.Run("shut down", func(t *testing.T) {
		a, _ := newIdleAgent(t, 60000)
		a.CancelBy(events.ByShutdown)
		a.scheduleIdle()
		if a.idleTimer != nil {
			t.Error("scheduled idle compaction after shutdown")
		}
	})
}

// TestMessageCancelsIdleCompaction checks that a message sent while an
// idle compaction runs cancels it and is answered, and that the agent
// does not look busy meanwhile (frontends would steer instead).
func TestMessageCancelsIdleCompaction(t *testing.T) {
	started := make(chan struct{})
	a, rec := newIdleAgent(t, 60000,
		fake.Step{Wait: true, Check: func(provider.Request) { close(started) }},
		fake.Step{Text: "answer"},
	)
	go a.idleCompact(a.idleGen)
	<-started
	if a.Busy() {
		t.Error("Busy() is true during idle compaction")
	}
	if err := a.Steer("x"); err == nil {
		t.Error("Steer accepted a message during idle compaction")
	}
	if err := a.Run(context.Background(), provider.UserText("three")); err != nil {
		t.Fatal(err)
	}
	ends := compactionEnds(rec)
	if len(ends) != 1 || ends[0].Error != "cancelled" {
		t.Fatalf("compaction_end events = %+v", ends)
	}
	cv := a.Session().BuildContext()
	if cv.Compaction != nil {
		t.Error("a cancelled idle compaction was saved")
	}
	if got := cv.Messages[len(cv.Messages)-1].TextContent(); got != "answer" {
		t.Errorf("last answer = %q", got)
	}
}

func TestPromptCacheKey(t *testing.T) {
	var keys []string
	record := func(r provider.Request) { keys = append(keys, r.CacheKey) }
	fp := fake.New("fake", fake.Step{Text: "a", Check: record}, fake.Step{Text: "b", Check: record}, fake.Step{Text: "c", Check: record})
	a, _, _ := newTestAgent(t, fp)
	ctx := context.Background()
	if err := a.Run(ctx, provider.UserText("off")); err != nil {
		t.Fatal(err)
	}
	cfg := a.Config()
	p := cfg.Providers["fake"]
	p.PromptCacheKey = true
	cfg.Providers["fake"] = p
	a.SetConfig(cfg)
	for _, msg := range []string{"on", "again"} {
		if err := a.Run(ctx, provider.UserText(msg)); err != nil {
			t.Fatal(err)
		}
	}
	if keys[0] != "" {
		t.Errorf("key sent with prompt_cache_key off: %q", keys[0])
	}
	if !regexp.MustCompile(`^rho-[0-9a-f]{32}$`).MatchString(keys[1]) || keys[2] != keys[1] {
		t.Errorf("keys = %q, want one stable rho-<32 hex> key", keys[1:])
	}
}

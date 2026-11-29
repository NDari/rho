package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
)

// Idle compaction: when the current model's provider has idle_compaction
// on, a turn's end starts a timer that fires config.IdleCompactionLead
// before the prompt cache written by the turn's last request expires. If
// the context is still large enough then, it is compacted while the cache
// is warm, so the next turn writes only the shorter context to the cache.
// A turn started meanwhile (or a session or model switch) cancels it.

// scheduleIdle restarts the idle compaction timer after a turn.
func (a *Agent) scheduleIdle() {
	model := a.Model()
	p, ok := a.Config().Providers[model.Provider]
	a.mu.Lock()
	defer a.mu.Unlock()
	a.idleGen++
	if a.idleTimer != nil {
		a.idleTimer.Stop()
		a.idleTimer = nil
	}
	if !ok || !p.IdleCompaction || a.closed || a.lastSent.IsZero() {
		return
	}
	wait := time.Until(a.lastSent.Add(p.CacheLifetime() - config.IdleCompactionLead))
	if wait <= 0 {
		return // the cache has expired, or nearly
	}
	gen := a.idleGen
	a.idleTimer = time.AfterFunc(wait, func() { a.idleCompact(gen) })
}

// stopIdle stops the idle compaction timer and cancels an idle compaction
// in progress, waiting for it to end.
func (a *Agent) stopIdle() {
	a.mu.Lock()
	a.idleGen++
	if a.idleTimer != nil {
		a.idleTimer.Stop()
		a.idleTimer = nil
	}
	var done chan struct{}
	if a.idleRun {
		a.cancel(&events.Cancelled{By: events.ByUser})
		done = a.done
	}
	a.mu.Unlock()
	if done != nil {
		<-done
	}
}

// idleCompact runs when the timer of generation gen fires.
func (a *Agent) idleCompact(gen uint64) {
	model := a.Model()
	p := a.Config().Providers[model.Provider]
	cv := a.Session().BuildContext()
	if cv.Aside || a.EstimateContext(cv) < p.IdleCompactionMin() {
		return
	}
	a.mu.Lock()
	if gen != a.idleGen || a.busy || a.closed {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	a.busy, a.idleRun, a.cancel, a.done = true, true, cancel, make(chan struct{})
	a.mu.Unlock()
	_ = a.compact(ctx, "idle") // failures are reported by events.CompactionEnd
	a.mu.Lock()
	a.busy, a.idleRun, a.cancel = false, false, nil
	done := a.done
	a.mu.Unlock()
	cancel(nil)
	close(done)
}

// cacheKey is the prompt_cache_key for the session's requests to model's
// provider, or "" when the provider does not send one. It is a hash of the
// session id, so the id itself is not sent.
func (a *Agent) cacheKey(model config.Model) string {
	if !a.Config().Providers[model.Provider].PromptCacheKey {
		return ""
	}
	sum := sha256.Sum256([]byte(a.Session().ID()))
	return "rho-" + hex.EncodeToString(sum[:16])
}

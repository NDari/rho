package agent

import (
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/session"
)

// CacheStats returns the session's prompt cache statistics.
func (a *Agent) CacheStats() provider.CacheStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cache
}

// sessionCache adds up the usage of all assistant messages in the session,
// like sessionCost.
func sessionCache(entries []session.Entry) provider.CacheStats {
	var s provider.CacheStats
	for _, e := range entries {
		if e.Type == session.TypeMessage && e.Message != nil && e.Message.Meta.Usage != nil {
			s.Add(*e.Message.Meta.Usage)
		}
	}
	return s
}

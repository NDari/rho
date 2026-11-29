package provider

// CacheStats counts how much of a session's input the provider read from
// its prompt cache. Requests counts the model requests that reported input
// tokens, and Hits those that read some of it from the cache.
type CacheStats struct {
	Requests     int `json:"requests"`
	Hits         int `json:"hits"`
	InputTokens  int `json:"input_tokens"`
	CachedTokens int `json:"cached_tokens"`
	WriteTokens  int `json:"write_tokens"`
}

// Add counts one request's usage.
func (s *CacheStats) Add(u Usage) {
	if u.InputTokens <= 0 {
		return
	}
	s.Requests++
	if u.CacheReadTokens > 0 {
		s.Hits++
	}
	s.InputTokens += u.InputTokens
	s.CachedTokens += u.CacheReadTokens
	s.WriteTokens += u.CacheWriteTokens
}

// Reported reports whether the provider reported any cache use, so a
// provider without a prompt cache shows no statistics.
func (s CacheStats) Reported() bool { return s.CachedTokens > 0 || s.WriteTokens > 0 }

// Rate is the share of input tokens read from the cache, from 0 to 1.
func (s CacheStats) Rate() float64 {
	if s.InputTokens <= 0 {
		return 0
	}
	return float64(s.CachedTokens) / float64(s.InputTokens)
}

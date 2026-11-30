package provider

import (
	"math"
	"testing"
)

func TestCacheStatsAdd(t *testing.T) {
	tests := []struct {
		name     string
		usages   []Usage
		want     CacheStats
		reported bool
		rate     float64
	}{
		{"none", nil, CacheStats{}, false, 0},
		{"no cache reported", []Usage{{InputTokens: 100}, {InputTokens: 200}},
			CacheStats{Requests: 2, InputTokens: 300}, false, 0},
		{"write then reads", []Usage{
			{InputTokens: 1000, CacheWriteTokens: 1000},
			{InputTokens: 1200, CacheReadTokens: 1000, CacheWriteTokens: 200},
			{InputTokens: 1800, CacheReadTokens: 1200},
		}, CacheStats{Requests: 3, Hits: 2, InputTokens: 4000, CachedTokens: 2200, WriteTokens: 1200}, true, 0.55},
		{"no input is skipped", []Usage{{OutputTokens: 5}, {InputTokens: 10, CacheReadTokens: 10}},
			CacheStats{Requests: 1, Hits: 1, InputTokens: 10, CachedTokens: 10}, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s CacheStats
			for _, u := range tt.usages {
				s.Add(u)
			}
			if s != tt.want {
				t.Errorf("stats = %+v, want %+v", s, tt.want)
			}
			if s.Reported() != tt.reported {
				t.Errorf("Reported() = %v, want %v", s.Reported(), tt.reported)
			}
			if got := s.Rate(); math.IsNaN(got) || math.Abs(got-tt.rate) > 1e-9 {
				t.Errorf("Rate() = %v, want %v", got, tt.rate)
			}
		})
	}
}

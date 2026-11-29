package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// TestStatusLineCache checks that the status bar shows the prompt cache
// statistics only once the provider has reported cache use.
func TestStatusLineCache(t *testing.T) {
	tests := []struct {
		name   string
		usages []provider.Usage
		want   string // "" = no cache item
	}{
		{"no cache reported", []provider.Usage{{InputTokens: 1000}, {InputTokens: 1200}}, ""},
		{"write then read", []provider.Usage{
			{InputTokens: 1000, CacheWriteTokens: 1000},
			{InputTokens: 1250, CacheReadTokens: 1000, CacheWriteTokens: 250},
		}, "cache 44% (1/2)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var steps []fake.Step
			for _, u := range tt.usages {
				steps = append(steps, fake.Step{Text: "ok", Usage: u})
			}
			m, ag := newTestModel(t, steps...)
			m.width = 120
			for range tt.usages {
				if err := ag.Run(context.Background(), provider.UserText("hi")); err != nil {
					t.Fatal(err)
				}
			}
			line := stripANSI(m.statusLine())
			if tt.want == "" {
				if strings.Contains(line, "· cache ") {
					t.Errorf("status line shows cache stats: %q", line)
				}
			} else if !strings.Contains(line, tt.want) {
				t.Errorf("status line = %q, want %q in it", line, tt.want)
			}
		})
	}
}

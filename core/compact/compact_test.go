package compact

import (
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

func msg(role provider.Role, n int) provider.Message {
	return provider.Message{Role: role, Content: []provider.Block{provider.Text(strings.Repeat("x", n*4))}}
}

func TestFindCutKeepsRecentAndAvoidsToolResults(t *testing.T) {
	msgs := []provider.Message{
		msg(provider.RoleUser, 1000),
		msg(provider.RoleAssistant, 1000),
		msg(provider.RoleUser, 1000),
		msg(provider.RoleAssistant, 1000),
		msg(provider.RoleToolResult, 1000),
		msg(provider.RoleAssistant, 1000),
	}
	ids := []string{"a", "b", "c", "d", "e", "f"}
	cut, ok := FindCut(msgs, ids, 2500)
	if !ok {
		t.Fatal("expected a cut")
	}
	if msgs[cut].Role == provider.RoleToolResult {
		t.Errorf("cut at a tool result (%d)", cut)
	}
	if cut != 3 {
		t.Errorf("cut = %d, want 3", cut)
	}
}

func TestFindCutSkipsSyntheticSummary(t *testing.T) {
	msgs := []provider.Message{msg(provider.RoleUser, 10), msg(provider.RoleAssistant, 10)}
	if _, ok := FindCut(msgs, []string{"", "b"}, 1); !ok {
		t.Error("expected cut at index 1")
	}
	if _, ok := FindCut(msgs[:1], []string{""}, 1); ok {
		t.Error("nothing to compact with a single message")
	}
}

func TestShouldCompact(t *testing.T) {
	if !ShouldCompact(50000, 64000, 16000) || ShouldCompact(40000, 64000, 16000) {
		t.Error("threshold wrong")
	}
	// Small windows never drop below half the window.
	if ShouldCompact(7000, 16000, 16000) || !ShouldCompact(9000, 16000, 16000) {
		t.Error("small window handling wrong")
	}
}

func TestOutputLimit(t *testing.T) {
	tests := []struct {
		name                                 string
		maxOutput, window, tokens, estimated int
		want                                 int
	}{
		{"far from the window", 16384, 128000, 50000, 2000, 16384},
		{"64k just under the trigger", 16384, 64000, 47000, 2000, 12904},
		{"large estimated tail widens the margin", 16384, 64000, 40000, 20000, 14000},
		{"1M window near the trigger", 16384, 1000000, 983000, 2000, 12904},
		{"never below the floor", 16384, 64000, 62000, 0, MinOutput},
		{"model limit below the floor", 2048, 64000, 63000, 0, 2048},
		{"unknown window", 16384, 0, 50000, 0, 16384},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := OutputLimit(tt.maxOutput, tt.window, tt.tokens, tt.estimated); got != tt.want {
				t.Errorf("OutputLimit = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestTranscriptShortensResults(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("a", strings.Repeat("y", 10000), false)}},
	}
	out := Transcript(msgs, 100)
	if len(out) > 300 || !strings.Contains(out, "omitted") {
		t.Errorf("transcript not shortened: %d chars", len(out))
	}
}

func TestKeepTokens(t *testing.T) {
	if got := KeepTokens(20000, 200000, 16000); got != 20000 {
		t.Errorf("large window keep = %d", got)
	}
	if got := KeepTokens(20000, 6000, 16000); got != 1500 {
		t.Errorf("tiny window keep = %d", got)
	}
}

// TestFindCutChoices pins down where the cut falls: the first message
// that brings the kept tokens to keepTokens, moved earlier past tool
// results and messages without an entry id.
func TestFindCutChoices(t *testing.T) {
	// Each message is 100 tokens (96*4 characters plus 4 of overhead).
	roles := []provider.Role{provider.RoleUser, provider.RoleAssistant, provider.RoleUser, provider.RoleAssistant, provider.RoleToolResult, provider.RoleAssistant}
	msgs := make([]provider.Message, len(roles))
	for i, r := range roles {
		msgs[i] = msg(r, 96)
	}
	all := []string{"a", "b", "c", "d", "e", "f"}
	tests := []struct {
		name string
		ids  []string
		keep int
		want int
	}{
		{"budget reached exactly", all, 100, 5},
		{"budget reached on a tool result moves to its call", all, 200, 3},
		{"message without an entry id is skipped", []string{"a", "b", "c", "", "e", "f"}, 200, 2},
		{"fewer ids than messages", all[:5], 100, 3},
		{"large budget keeps all but the first", all, 100000, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cut, ok := FindCut(msgs, tt.ids, tt.keep)
			if !ok || cut != tt.want {
				t.Errorf("FindCut = %d, %t, want %d, true", cut, ok, tt.want)
			}
		})
	}
}

func TestShouldCompactLimits(t *testing.T) {
	tests := []struct {
		name                    string
		tokens, window, reserve int
		want                    bool
	}{
		{"unknown window never compacts", 50000, 0, 16000, false},
		{"exactly the usable window", 48000, 64000, 16000, false},
		{"one token over", 48001, 64000, 16000, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldCompact(tt.tokens, tt.window, tt.reserve); got != tt.want {
				t.Errorf("ShouldCompact(%d, %d, %d) = %t, want %t", tt.tokens, tt.window, tt.reserve, got, tt.want)
			}
		})
	}
}

func TestKeepTokensUnknownWindow(t *testing.T) {
	// Without a known window there is nothing to cap against.
	if got := KeepTokens(20000, 0, 16000); got != 20000 {
		t.Errorf("KeepTokens with no window = %d, want 20000", got)
	}
}

// TestTranscriptShortening checks the exact text of a shortened tool
// result: the head and tail halves, and how many characters were left
// out.
func TestTranscriptShortening(t *testing.T) {
	tests := []struct {
		name   string
		result string
		max    int
		want   string
	}{
		{"shortened", "abcdefghij", 4, "[tool result]\nab\n[... 6 characters omitted ...]\nij"},
		{"exactly the limit is kept", "abcd", 4, "[tool result]\nabcd"},
		{"no limit", "abcdefghij", 0, "[tool result]\nabcdefghij"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := []provider.Message{{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("a", tt.result, false)}}}
			if got := Transcript(msgs, tt.max); got != tt.want {
				t.Errorf("Transcript = %q, want %q", got, tt.want)
			}
		})
	}
}

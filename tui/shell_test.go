package tui

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/NDari/rho/core/config"
)

func TestCommandLine(t *testing.T) {
	tests := []struct{ run, args, want string }{
		{"git diff", "", "git diff"},
		{"git diff", " main ", "git diff main"},
		{"git diff $ARGS | bat", "main -- a.go", "git diff main -- a.go | bat"},
		{"git log -n ${2} $1", "main 5", "git log -n 5 main"},
		{"grep -rn $1 .", `"two words" x`, `grep -rn "two words" .`},
		{"git show $1", "", "git show "},
		{"echo $3", "a b", "echo "},
	}
	for _, tt := range tests {
		if got := commandLine(tt.run, tt.args); got != tt.want {
			t.Errorf("commandLine(%q, %q) = %q, want %q", tt.run, tt.args, got, tt.want)
		}
	}
}

func TestSplitTyped(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  a   b ", []string{"a", "b"}},
		{`"a b" 'c d' e"f g"`, []string{`"a b"`, `'c d'`, `e"f g"`}},
		{`'it"s' x`, []string{`'it"s'`, "x"}},
		{`"open`, []string{`"open`}},
	}
	for _, tt := range tests {
		if got := splitTyped(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("splitTyped(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestColonCommandsConfig(t *testing.T) {
	ok := config.Command{Run: "git diff"}
	// Built-in names are fine: ":model" can't be mistaken for "/model".
	cmds, warnings := colonCommands(map[string]config.Command{
		"diff":  ok,
		"model": ok,
		"x/y":   ok,
		"a b":   ok,
		"2fa":   ok,
		"":      ok,
		"empty": {Run: "  "},
	})
	if want := map[string]config.Command{"diff": ok, "model": ok, "x/y": ok}; !reflect.DeepEqual(cmds, want) {
		t.Errorf("commands = %v, want %v", cmds, want)
	}
	want := []string{`"" is not a valid`, `"2fa" is not a valid`, `"a b" is not a valid`, ":empty has no run command"}
	if len(warnings) != len(want) {
		t.Fatalf("warnings = %q, want %d", warnings, len(want))
	}
	for i, w := range want {
		if !strings.Contains(warnings[i], w) {
			t.Errorf("warning %d = %q, want it to contain %q", i, warnings[i], w)
		}
	}
}

func TestWaitForKeyWithoutTerminal(t *testing.T) {
	var out bytes.Buffer
	waitForKey(strings.NewReader("x"), &out) // must not block or ask
	if out.Len() != 0 {
		t.Errorf("asked for a key without a terminal: %q", out.String())
	}
}

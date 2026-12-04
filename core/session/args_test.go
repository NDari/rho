package session

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/NDari/rho/core/provider"
)

func TestNormalArgs(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"already normal", `{"command":"ls"}`, `{"command":"ls"}`},
		{"spaces", "{\"command\": \"a b\",\n \"n\": 1}", `{"command":"a b","n":1}`},
		{"html escapes", `{"command":"a && b > c < d"}`, `{"command":"a && b > c < d"}`},
		{"escaped backslash before u", `{"s":"\\u0026"}`, `{"s":"\\u0026"}`},
		{"other escapes kept", `{"s":"é \" \\ \n"}`, `{"s":"é \" \\ \n"}`},
		{"invalid JSON kept", `{"command": oops`, `{"command": oops`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalArgs(json.RawMessage(tt.in))
			if string(got) != tt.want {
				t.Errorf("normalArgs(%s) = %s, want %s", tt.in, got, tt.want)
			}
			if json.Valid([]byte(tt.in)) {
				var a, b any
				_ = json.Unmarshal([]byte(tt.in), &a)
				if err := json.Unmarshal(got, &b); err != nil {
					t.Fatalf("result is not JSON: %v", err)
				}
				if !jsonEqual(a, b) {
					t.Errorf("value changed: %v -> %v", a, b)
				}
			}
		})
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// TestToolArgsSurviveReopen checks that a tool call reads back from the
// file with the arguments the session holds in memory, byte for byte, so
// a reopened session sends what a live one did.
func TestToolArgsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, "/w", "test")
	raw := json.RawMessage("{\"command\": \"cd x && ls > out\"}")
	msg := provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockToolCall, ID: "c1", Name: "bash", Args: raw},
	}}
	if _, err := s.AppendMessage(msg); err != nil {
		t.Fatal(err)
	}
	if string(msg.Content[0].Args) != string(raw) {
		t.Errorf("caller's message changed: %s", msg.Content[0].Args)
	}
	live := s.BuildContext().Messages[0].Content[0].Args
	if want := `{"command":"cd x && ls > out"}`; string(live) != want {
		t.Errorf("args in memory = %s, want %s", live, want)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.Base(s.Path())))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`cd x && ls > out`)) {
		t.Errorf("file does not hold the command as written:\n%s", data)
	}
	r, err := Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if got := r.BuildContext().Messages[0].Content[0].Args; !bytes.Equal(got, live) {
		t.Errorf("reopened args = %s, want %s", got, live)
	}
}

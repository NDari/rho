package integration

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestHeadlessApproval runs rho -p with approval on (raised by the
// project's config, which may make it stricter): by default the bash call
// runs, and with --approval deny it is declined without asking and the
// turn goes on.
func TestHeadlessApproval(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		record string
		ran    bool
	}{
		{name: "allow by default", ran: true},
		{name: "deny", args: []string{"--approval", "deny"}, record: "declined_headless"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t,
				callReply("bash", `{"command": "echo ran-it"}`),
				textReply("Done."),
			)
			e.write(filepath.Join(e.cwd, ".rho", "config.jsonc"), `{"approval": {"mode": "auto"}}`)
			p := e.start(t, append(tt.args, "Run it.")...)
			lines, code := p.finish(t)
			if code != 0 {
				t.Fatalf("exit %d; stderr:\n%s", code, p.stderr.String())
			}
			var end map[string]any
			for _, l := range lines {
				if l["type"] == "tool_end" {
					end = l
				}
			}
			if end == nil {
				t.Fatalf("no tool_end in %v", lines)
			}
			rec, _ := end["approval"].(string)
			result, _ := end["result"].(map[string]any)
			text := ""
			if c, ok := result["content"].([]any); ok && len(c) > 0 {
				text, _ = c[0].(map[string]any)["text"].(string)
			}
			if rec != tt.record || strings.Contains(text, "ran-it") != tt.ran {
				t.Errorf("approval %q, result %q", rec, text)
			}
			if last := lines[len(lines)-1]; last["status"] != "done" {
				t.Errorf("result line %v", last)
			}
		})
	}
}

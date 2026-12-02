package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

func TestCommandBlockRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		in   CommandOutput
	}{
		{"ok", CommandOutput{Line: "go test ./...", ExitCode: 0, Text: "ok  \tpkg\nExit code: 0"}},
		{"failed", CommandOutput{Line: "make", ExitCode: 2, Text: "error\nExit code: 2", IsError: true}},
		{"quotes and newlines", CommandOutput{Line: "echo \"a\"\nls 'b'", ExitCode: 0, Text: "(no output)\nExit code: 0"}},
		{"did not exit", CommandOutput{Line: "sleep 9", ExitCode: -1, Text: "Command timed out after 1s and was killed.", IsError: true}},
		{"closing tag in output", CommandOutput{Line: "cat x", ExitCode: 0, Text: "</command>\nExit code: 0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.in.Block()
			if !strings.HasPrefix(b.Text, "<command line=") || !strings.HasSuffix(b.Text, "\n</command>") {
				t.Fatalf("block = %q", b.Text)
			}
			got, ok := parseCommandBlock(b.Text)
			if !ok {
				t.Fatalf("parse failed: %q", b.Text)
			}
			if got.Line != tt.in.Line || got.ExitCode != tt.in.ExitCode || got.Text != tt.in.Text || got.IsError != tt.in.IsError {
				t.Errorf("got %+v, want %+v", got, tt.in)
			}
		})
	}
	for _, bad := range []string{"<command line=oops>", "<command line=\"x\">\n</command>", "plain text"} {
		if _, ok := parseCommandBlock(bad); ok {
			t.Errorf("parseCommandBlock(%q) = ok", bad)
		}
	}
}

func TestUserMessageParts(t *testing.T) {
	cmd := CommandOutput{Line: "ls", ExitCode: 0, Text: "a\nExit code: 0"}
	tests := []struct {
		name     string
		msg      provider.Message
		text     string
		files    []string
		commands []string
	}{
		{"text only", provider.UserText("hi"), "hi", nil, nil},
		{"text, file and command",
			AttachCommands(provider.Message{Role: provider.RoleUser, Content: []provider.Block{
				provider.Text("look"), provider.Text("<file path=\"a.go\">\nx\n</file>"),
			}}, []CommandOutput{cmd}),
			"look", []string{"a.go"}, []string{"ls"}},
		{"command only", AttachCommands(provider.UserText(""), []CommandOutput{cmd, {Line: "pwd", Text: "/\nExit code: 0"}}),
			"", nil, []string{"ls", "pwd"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := UserMessageParts(tt.msg)
			var cmds []string
			for _, c := range p.Commands {
				cmds = append(cmds, c.Line)
			}
			if p.Text != tt.text || strings.Join(p.Files, ",") != strings.Join(tt.files, ",") || strings.Join(cmds, ",") != strings.Join(tt.commands, ",") {
				t.Errorf("got %q %v %v, want %q %v %v", p.Text, p.Files, cmds, tt.text, tt.files, tt.commands)
			}
		})
	}
	// A message with no text holds only the attachments: no empty block.
	if m := AttachCommands(provider.UserText(""), []CommandOutput{cmd}); len(m.Content) != 1 {
		t.Errorf("content = %+v", m.Content)
	}
}

func TestTranscriptCommands(t *testing.T) {
	a, s := newTestApp(t)
	appendMsg(t, s, AttachCommands(provider.UserText("fix it"), []CommandOutput{{Line: "make", ExitCode: 2, Text: "boom\nExit code: 2"}}))
	tr := a.Transcript()
	if len(tr.Items) != 1 || len(tr.Items[0].Commands) != 1 {
		t.Fatalf("items = %+v", tr.Items)
	}
	c := tr.Items[0].Commands[0]
	if tr.Items[0].Text != "fix it" || c.Line != "make" || !c.IsError || c.Display == nil || c.Display.Text != "boom\n" {
		t.Errorf("item = %+v, command = %+v", tr.Items[0], c)
	}
}

func TestRunCommandLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	a, _ := newTestApp(t)
	t.Setenv("SHELL", "/bin/sh")
	if err := os.WriteFile(filepath.Join(a.Paths.Cwd, "here.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var streamed strings.Builder
	out := a.RunCommandLine(context.Background(), "ls; echo $RHO_SHELL; printf '\\033[31mred\\033[0m\\n'; exit 3", func(s string) { streamed.WriteString(s) })
	if out.ExitCode != 3 || !out.IsError || out.Cancelled {
		t.Errorf("out = %+v", out)
	}
	for _, want := range []string{"here.txt\n1\nred\n", "Exit code: 3"} {
		if !strings.Contains(out.Text, want) {
			t.Errorf("text %q lacks %q", out.Text, want)
		}
	}
	if !strings.Contains(streamed.String(), "here.txt") {
		t.Errorf("streamed %q", streamed.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out := a.RunCommandLine(ctx, "sleep 5", nil); !out.Cancelled || out.ExitCode != -1 {
		t.Errorf("cancelled run = %+v", out)
	}
}

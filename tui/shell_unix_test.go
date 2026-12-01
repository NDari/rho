//go:build !windows

package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/NDari/rho/core/config"
)

// fakeShell writes an executable shell script and returns its path.
func fakeShell(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fakesh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestShellPath(t *testing.T) {
	tests := []struct{ name, env, want string }{
		{"SHELL set", "/usr/local/bin/fish", "/usr/local/bin/fish"},
		{"SHELL unset", "", fallbackShell},
		{"SHELL blank", "  ", fallbackShell},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", tt.env)
			got, err := shellPath("/ignored/bash")
			if err != nil || got != tt.want {
				t.Errorf("shellPath = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestShellRuns(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	tests := []struct {
		name, body string
		flash      bool
	}{
		// The exit status is that of the last command, not an error.
		{"exit 0", "exit 0\n", false},
		{"exit 3", "exit 3\n", false},
		{"cannot start", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_ = os.Remove(out)
			shell := "/nonexistent/rho-test-shell"
			if tt.body != "" {
				shell = fakeShell(t, "printf '%s|%s' \"$(pwd -P)\" \"$RHO_SHELL\" > "+out+"\n"+tt.body)
			}
			t.Setenv("SHELL", shell)
			m := newEditorModel(t)
			c, err := m.shellCommand("", false)
			if err != nil {
				t.Fatal(err)
			}
			m.finishShell(shellDoneMsg{err: c.Run()})
			if got := m.flash != ""; got != tt.flash {
				t.Errorf("flash = %q, want flash %v", m.flash, tt.flash)
			}
			if m.shell.Load() != nil {
				t.Error("shell still recorded as running")
			}
			if tt.flash {
				return
			}
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			cwd, _ := filepath.EvalSymlinks(m.app.Paths.Cwd)
			if want := cwd + "|1"; string(data) != want {
				t.Errorf("shell saw %q, want %q (directory|RHO_SHELL)", data, want)
			}
		})
	}
}

func TestHangUpShell(t *testing.T) {
	t.Setenv("SHELL", fakeShell(t, "exec sleep 30\n"))
	m := newEditorModel(t)
	m.hangUpShell() // no shell running: nothing to do
	c, err := m.shellCommand("", false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Run() }()
	for deadline := time.Now().Add(5 * time.Second); m.shell.Load() == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("shell did not start")
		}
	}
	m.hangUpShell()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !strings.Contains(exit.String(), "hangup") {
			t.Errorf("shell ended with %v, want a hangup", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell still running after the hangup")
	}
	_ = syscall.Kill(c.Process.Pid, syscall.SIGKILL)
}

func TestShellRunsCommand(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("SHELL", "/bin/sh")
	m := newEditorModel(t)
	c, err := m.shellCommand(commandLine(`printf '%s|%s|%s' "$RHO_SHELL" $1 > $2`, `"a  b" `+out), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "1|a  b|"; string(data) != want {
		t.Errorf("command wrote %q, want %q", data, want)
	}
}

// TestCommandPause checks that a command waits for a key on a terminal
// before the TUI comes back.
func TestCommandPause(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	m := newEditorModel(t)
	ptm, tty, err := pty.Open()
	if err != nil {
		t.Skip("no pseudo terminal:", err)
	}
	defer func() { _ = ptm.Close(); _ = tty.Close() }()
	c, err := m.shellCommand("echo done", true)
	if err != nil {
		t.Fatal(err)
	}
	c.SetStdin(tty)
	c.SetStdout(tty)
	c.SetStderr(tty)
	done := make(chan error, 1)
	go func() { done <- c.Run() }()

	// Reads from a pseudo terminal ignore deadlines, so read in the
	// background and stop waiting after a while.
	chunks := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := ptm.Read(buf)
			if n > 0 {
				chunks <- string(buf[:n])
			}
			if err != nil {
				close(chunks)
				return
			}
		}
	}()
	var seen strings.Builder
	timeout := time.After(5 * time.Second)
	for !strings.Contains(seen.String(), "Press any key") {
		select {
		case c, ok := <-chunks:
			if !ok {
				t.Fatalf("terminal closed; output %q", seen.String())
			}
			seen.WriteString(c)
		case <-timeout:
			t.Fatalf("no prompt for a key; output %q", seen.String())
		}
	}
	if !strings.Contains(seen.String(), "done") {
		t.Errorf("command output missing: %q", seen.String())
	}
	select {
	case err := <-done:
		t.Fatalf("returned before a key was pressed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := ptm.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after a key was pressed")
	}
}

func TestUserCommandInHelp(t *testing.T) {
	m := newEditorModel(t)
	m.commands, _ = userCommands(map[string]config.Command{
		"diff": {Run: "git diff", Description: "show the diff"},
		"log":  {Run: "tig"},
	})
	help := m.helpText()
	for _, line := range []string{"- /diff: show the diff\n", "- /log: run tig\n"} {
		if !strings.Contains(help, line) {
			t.Errorf("help lacks %q", line)
		}
	}
}

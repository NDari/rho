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
			c, err := m.shellCommand()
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
	c, err := m.shellCommand()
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

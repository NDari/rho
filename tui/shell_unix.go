//go:build !windows

package tui

import (
	"os"
	"strings"
	"syscall"
)

// shellArgs are the arguments of the /shell shell. With a terminal on
// stdin, shells are interactive without arguments.
var shellArgs []string

// shellPath returns the /shell shell: $SHELL, then the platform default.
// The override (bash.shell) is for the bash tool, so it is not used here.
func shellPath(string) (string, error) {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s, nil
	}
	return fallbackShell, nil
}

// hangUp sends SIGHUP, as a closed terminal would. Shells pass it on to
// their jobs.
func hangUp(p *os.Process) { _ = p.Signal(syscall.SIGHUP) }

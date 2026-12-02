//go:build !windows

package tui

import (
	"os"
	"syscall"

	"github.com/NDari/rho/core/tools"
)

// shellArgs are the arguments of the /shell shell. With a terminal on
// stdin, shells are interactive without arguments.
var shellArgs []string

// shellPath returns the /shell shell (tools.UserShell).
func shellPath(override string) (string, error) { return tools.UserShell(override) }

// hangUp sends SIGHUP, as a closed terminal would. Shells pass it on to
// their jobs.
func hangUp(p *os.Process) { _ = p.Signal(syscall.SIGHUP) }

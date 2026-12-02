package tui

import (
	"os"
	"os/exec"

	"github.com/NDari/rho/core/tools"
)

// shellArgs start Git Bash interactively.
var shellArgs = []string{"-i"}

// shellPath returns Git Bash (tools.UserShell).
func shellPath(override string) (string, error) { return tools.UserShell(override) }

// hangUp kills the shell; Windows has no SIGHUP.
func hangUp(p *os.Process) { _ = p.Kill() }

// setDeathSignal does nothing: Windows has no parent death signal.
func setDeathSignal(*exec.Cmd) {}

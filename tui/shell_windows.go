package tui

import (
	"os"
	"os/exec"

	"github.com/NDari/rho/core/tools"
)

// shellArgs start Git Bash interactively.
var shellArgs = []string{"-i"}

// shellPath returns Git Bash, found as the bash tool finds it (override is
// bash.shell). $SHELL is not used: Git Bash sets it to a path such as
// /usr/bin/bash, which Windows cannot run.
func shellPath(override string) (string, error) { return tools.FindShell(override) }

// hangUp kills the shell; Windows has no SIGHUP.
func hangUp(p *os.Process) { _ = p.Kill() }

// setDeathSignal does nothing: Windows has no parent death signal.
func setDeathSignal(*exec.Cmd) {}

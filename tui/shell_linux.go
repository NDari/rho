package tui

import (
	"os/exec"
	"syscall"
)

const fallbackShell = "/bin/sh"

// setDeathSignal hangs up the shell when Rho dies without cleaning up
// (SIGKILL, a crash), which would otherwise leave it reading the terminal
// alongside the shell Rho was started from.
func setDeathSignal(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGHUP}
}

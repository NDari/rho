//go:build !linux && !darwin && !windows

package tui

import "os/exec"

// setDeathSignal does nothing: this platform has no parent death signal.
func setDeathSignal(*exec.Cmd) {}

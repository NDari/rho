package tui

import "os/exec"

// setDeathSignal does nothing: macOS has no parent death signal.
func setDeathSignal(*exec.Cmd) {}

package tui

import "os/exec"

// fallbackShell is the default shell of current macOS versions.
const fallbackShell = "/bin/zsh"

// setDeathSignal does nothing: macOS has no parent death signal.
func setDeathSignal(*exec.Cmd) {}

//go:build !windows

package tools

import (
	"os"
	"strings"
)

// UserShell returns the user's own shell, for the TUI's /shell and for
// lines the user runs with "! ": $SHELL, then the platform default. The
// override (bash.shell) is for the bash tool, so it is not used here.
func UserShell(string) (string, error) {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s, nil
	}
	return fallbackShell, nil
}

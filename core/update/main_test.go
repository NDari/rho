package update

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the home folders at a temporary one, so an install that
// falls back (or a bug that makes it fall back) never writes to the real
// ~/.local/bin, ~/Applications or %LOCALAPPDATA%.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "rho-update-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, k := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA"} {
		os.Setenv(k, home)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

//go:build !windows

package streamutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

// The log holds whole conversations, so only its owner may read it.
func TestDebugLogMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "debug.jsonl")
	d := NewDebugLog(path)
	ctx, c := d.Start(context.Background())
	sendThrough(t, d, ctx, strings.NewReader(`{}`))
	d.Write("p", c, provider.Response{}, nil)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
}

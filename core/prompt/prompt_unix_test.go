//go:build !windows

package prompt

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
)

// TestEnvironmentWithBash checks that the Git Bash note is left out
// outside Windows, also when bash is offered.
func TestEnvironmentWithBash(t *testing.T) {
	p := config.Paths{Cwd: "/work/proj", ProjectRoot: "/work/proj"}
	got := environment(p, time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC), true)
	want := "Environment:\n- Working directory: /work/proj\n- Platform: " + runtime.GOOS + "/" + runtime.GOARCH + "\n- Date: 2026-11-29"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// TestLoadTemplatesUnreadable checks that a template that can't be read
// is reported and the others still load.
func TestLoadTemplatesUnreadable(t *testing.T) {
	p := testPaths(t)
	dir := filepath.Join(p.Home, "prompts")
	write(t, filepath.Join(dir, "b.md"), "Fix it")
	link := filepath.Join(dir, "a.md")
	if err := os.Symlink(filepath.Join(dir, "missing"), link); err != nil {
		t.Fatal(err)
	}
	tpls, warnings := LoadTemplates(p)
	want := []Template{{Name: "b", Description: "Fix it", Path: filepath.Join(dir, "b.md"), Body: "Fix it"}}
	if !reflect.DeepEqual(tpls, want) {
		t.Errorf("templates = %+v, want %+v", tpls, want)
	}
	if len(warnings) != 1 || warnings[0] != link+": open "+link+": no such file or directory" {
		t.Errorf("warnings = %q", warnings)
	}
}

//go:build !windows

package update

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestInstallThroughSymlink checks that running the program through a
// symbolic link replaces the file it points to and keeps the link.
func TestInstallThroughSymlink(t *testing.T) {
	dir := mustEval(t, t.TempDir())
	realDir, binDir := filepath.Join(dir, "real"), filepath.Join(dir, "bin")
	for _, d := range []string{realDir, binDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installed(t, realDir, "rho")
	link := filepath.Join(binDir, "rho")
	if err := os.Symlink(filepath.Join("..", "real", "rho"), link); err != nil {
		t.Fatal(err)
	}
	name := CLI.ArchiveName("0.3.0")
	s := newServer(t, map[string][]byte{name: archive(t, name, map[string]string{"rho": "new rho"})})
	c := s.checker(t.TempDir())
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Install(context.Background(), rel, link)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(realDir, "rho"); res.Exe != want {
		t.Errorf("Exe = %q, want %q", res.Exe, want)
	}
	if got := readFile(t, filepath.Join(realDir, "rho")); got != "new rho" {
		t.Errorf("rho = %q", got)
	}
	if target, err := os.Readlink(link); err != nil || target != filepath.Join("..", "real", "rho") {
		t.Errorf("the link changed: %q, %v", target, err)
	}
}

// TestUnzipKeepsLinksAndModes checks that an app bundle keeps its
// symbolic links and executable files when unpacked.
func TestUnzipKeepsLinksAndModes(t *testing.T) {
	dir := t.TempDir()
	data := zipData(t, []zipEntry{
		{"Rho.app/Contents/MacOS/rho-gui", "new rho-gui", 0o755},
		{"Rho.app/Contents/Frameworks/Current", "A", os.ModeSymlink | 0o777},
		{"Rho.app/Contents/Info.plist", "plist", 0o444},
	})
	if err := unzipAll(data, dir); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "Rho.app", "Contents", "Frameworks", "Current")); err != nil || target != "A" {
		t.Errorf("link = %q, %v", target, err)
	}
	// The program stays executable, and a read-only file becomes writable
	// by its owner so a later update can replace the bundle.
	for name, bit := range map[string]os.FileMode{"MacOS/rho-gui": 0o100, "Info.plist": 0o200} {
		p := filepath.Join(dir, "Rho.app", "Contents", filepath.FromSlash(name))
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&bit == 0 {
			t.Errorf("%s: mode %v, %v; want bit %v set", name, fi.Mode().Perm(), err, bit)
		}
	}
}

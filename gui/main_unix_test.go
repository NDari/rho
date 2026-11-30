//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtHostOnPath(t *testing.T) {
	tests := []struct {
		name    string
		version string // what the rho on PATH prints; "" for none
		use     bool
	}{
		{"same version", "rho version " + version, true},
		{"other version", "rho version 0.0.1", false},
		{"no rho", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rho := filepath.Join(dir, "rho")
			if tc.version != "" {
				script := "#!/bin/sh\necho '" + tc.version + "'\n"
				if err := os.WriteFile(rho, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			want := ""
			if tc.use {
				want = rho
			}
			if got := extHost(); got != want {
				t.Errorf("extHost = %q, want %q", got, want)
			}
		})
	}
}

// Started from a desktop launcher, the working directory is / and the
// home directory is used instead.
func TestWorkDirFromRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir("/")
	if got, err := workDir(""); err != nil || got != home {
		t.Errorf("from /: %q, %v; want %q", got, err, home)
	}
}

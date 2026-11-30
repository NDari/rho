package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	tests := []struct {
		name    string
		arg     string
		want    string
		wantErr string
	}{
		{"the current directory", "", dir, ""},
		{"a relative argument", "project", filepath.Join(dir, "project"), ""},
		{"an absolute argument", filepath.Join(dir, "project"), filepath.Join(dir, "project"), ""},
		{"a file", "notes.txt", "", "notes.txt is not a directory"},
	}
	for _, tc := range tests {
		got, err := workDir(tc.arg)
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("%s: %q, %v; want error %q", tc.name, got, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	if _, err := workDir("missing"); !os.IsNotExist(err) {
		t.Errorf("a missing directory: %v", err)
	}

}

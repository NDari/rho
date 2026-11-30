package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
)

func TestEnabled(t *testing.T) {
	off := false
	tests := []struct {
		name    string
		method  Method
		env     string
		setting *bool
		want    bool
	}{
		{"release", Archive, "", nil, true},
		{"go install", GoInstall, "", nil, true},
		{"build from source", Dev, "", nil, false},
		{"turned off by the environment", Archive, "1", nil, false},
		{"turned off in the config", Archive, "", &off, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(DisableEnv, tt.env)
			cfg := config.Defaults()
			cfg.UpdateCheck = tt.setting
			if got := Enabled(Current{Version: "0.3.0", Method: tt.method}, cfg); got != tt.want {
				t.Errorf("Enabled = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestDefaultClientHasTimeout checks that a stalled GitHub can't hang a
// check or a download for ever.
func TestDefaultClientHasTimeout(t *testing.T) {
	if got := (&Checker{}).client().Timeout; got <= 0 {
		t.Errorf("default client timeout = %v", got)
	}
}

// TestCheckSavesState checks the file a check leaves in the Rho home,
// also when it can't be saved there.
func TestCheckSavesState(t *testing.T) {
	s := newServer(t, nil)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	c := s.checker(home)
	c.Now = func() time.Time { return now }
	if _, err := c.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := `{"checked":"2026-11-20T12:00:00Z","latest":"0.3.0"}`
	if got := readFile(t, filepath.Join(home, "update.json")); got != want {
		t.Errorf("update.json = %s, want %s", got, want)
	}

	// A directory in the way: the check still works and leaves no
	// temporary file behind.
	home = t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "update.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	c = s.checker(home)
	if rel, err := c.Latest(context.Background()); err != nil || rel.Version != "0.3.0" {
		t.Fatalf("Latest = %+v, %v", rel, err)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 1 {
		t.Errorf("files left in the home: %v", entries)
	}
}

func TestChecksum(t *testing.T) {
	sums := []byte("AAA  rho_0.3.0_linux_amd64.tar.gz\n" +
		"zzz\n" +
		"bbb *rho_0.3.0_darwin_arm64.tar.gz\n" +
		"ccc  rho_0.3.0_windows_amd64.zip extra\n")
	tests := []struct {
		name, want, err string
	}{
		{"rho_0.3.0_linux_amd64.tar.gz", "aaa", ""},
		{"rho_0.3.0_darwin_arm64.tar.gz", "bbb", ""},
		{"rho_0.3.0_windows_amd64.zip", "", "checksums.txt has no entry for rho_0.3.0_windows_amd64.zip"},
		{"rho_0.3.0_plan9_amd64.tar.gz", "", "checksums.txt has no entry for rho_0.3.0_plan9_amd64.tar.gz"},
	}
	for _, tt := range tests {
		got, err := checksum(sums, tt.name)
		if got != tt.want || (err == nil) != (tt.err == "") || (err != nil && err.Error() != tt.err) {
			t.Errorf("checksum(%s) = %q, %v; want %q, %q", tt.name, got, err, tt.want, tt.err)
		}
	}
}

// tarGz builds a .tar.gz from headers and the bodies of their regular
// files.
func tarGz(t *testing.T, entries []tar.Header, bodies map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := bodies[h.Name]
		h.Size = int64(len(body))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// zipEntry is a file in a test zip archive.
type zipEntry struct {
	name, body string
	mode       os.FileMode
}

func zipData(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestExtract checks that only the wanted regular files come out of an
// archive: not other files, directories or links with a wanted name.
func TestExtract(t *testing.T) {
	want := []string{"rho", "rho-gui"}
	tgz := tarGz(t, []tar.Header{
		{Name: "LICENSE", Mode: 0o644, Typeflag: tar.TypeReg},
		{Name: "rho-gui", Linkname: "rho", Typeflag: tar.TypeSymlink},
		{Name: "docs/", Mode: 0o755, Typeflag: tar.TypeDir},
		{Name: "./rho", Mode: 0o755, Typeflag: tar.TypeReg},
	}, map[string]string{"LICENSE": "license", "./rho": "new rho"})
	zipped := zipData(t, []zipEntry{
		{"LICENSE", "license", 0o644},
		{"rho-gui", "rho", os.ModeSymlink | 0o777},
		{"docs/", "", os.ModeDir | 0o755},
		{"rho", "new rho", 0o755},
	})
	for name, data := range map[string][]byte{"rho.tar.gz": tgz, "rho.zip": zipped} {
		got, err := extract(data, name, want)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w := map[string][]byte{"rho": []byte("new rho")}; !reflect.DeepEqual(got, w) {
			t.Errorf("%s: extract = %q, want %q", name, got, w)
		}
	}
	for _, name := range []string{"rho.tar.gz", "rho.zip"} {
		if _, err := extract([]byte("not an archive"), name, want); err == nil || !strings.HasPrefix(err.Error(), "unpack "+name+": ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestUnzipRejectsUnsafePaths(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "out")
	data := zipData(t, []zipEntry{{"../evil", "x", 0o644}})
	if err := unzipAll(data, dir); err == nil || err.Error() != `unsafe path "../evil"` {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "evil")); !os.IsNotExist(err) {
		t.Errorf("a file was written outside the folder: %v", err)
	}
}

// TestInstallNotesMissingProgram checks that a program the release lacks
// is reported and the others are still replaced.
func TestInstallNotesMissingProgram(t *testing.T) {
	dir := t.TempDir()
	installed(t, dir, "rho-gui", "rho")
	name := gui.ArchiveName("0.3.0")
	s := newRepoServer(t, gui.Repo, map[string][]byte{name: archive(t, name, map[string]string{exeName("rho"): "new rho"})})
	c := s.guiChecker(t.TempDir())
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Install(context.Background(), rel, filepath.Join(dir, exeName("rho")))
	if err != nil {
		t.Fatal(err)
	}
	guiPath := filepath.Join(mustEval(t, dir), exeName("rho-gui"))
	want := []string{guiPath + " was not updated: the release has no " + exeName("rho-gui") + " for this platform."}
	if !reflect.DeepEqual(res.Notes, want) {
		t.Errorf("notes = %q, want %q", res.Notes, want)
	}
	if got := readFile(t, filepath.Join(dir, exeName("rho"))); got != "new rho" {
		t.Errorf("rho = %q", got)
	}
	if got := readFile(t, guiPath); got != "old rho-gui" {
		t.Errorf("rho-gui = %q", got)
	}
}

func TestFallbackNotes(t *testing.T) {
	old, fallback := t.TempDir(), t.TempDir()
	first := old + " is not writable, so Rho 0.3.0 was installed to " + fallback + " instead. The old copy in " + old + " was left as it is; remove it once the new one works."
	sep := string(os.PathListSeparator)
	tests := []struct {
		name, path string
		want       []string
	}{
		{"new folder not on PATH", old, []string{first, "Add " + fallback + " to your PATH."}},
		{"old folder first", old + sep + fallback, []string{first, old + " comes before " + fallback + " on your PATH, so the old copy still runs; remove it or put " + fallback + " first."}},
		{"new folder first", fallback + sep + old, []string{first}},
		{"old folder not on PATH", sep + fallback, []string{first}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PATH", tt.path)
			if got := fallbackNotes(old, fallback, "0.3.0"); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("notes =\n %q\nwant\n %q", got, tt.want)
			}
		})
	}
}

func TestInstallAppFallsBackWhenNotWritable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a read-only directory")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	parent := t.TempDir()
	macos := filepath.Join(parent, "Rho.app", "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o755); err != nil {
		t.Fatal(err)
	}
	installed(t, macos, "rho-gui")
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	name := gui.AppName("0.3.0")
	s := newRepoServer(t, gui.Repo, map[string][]byte{name: archive(t, name, map[string]string{
		"Rho.app/Contents/MacOS/rho-gui": "new rho-gui",
	})})
	c := s.guiChecker(t.TempDir())
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.installApp(context.Background(), rel, filepath.Join(parent, "Rho.app"), "rho-gui")
	if err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(home, "Applications")
	want := Result{
		Version: "0.3.0",
		App:     filepath.Join(apps, "Rho.app"),
		Exe:     filepath.Join(apps, "Rho.app", "Contents", "MacOS", "rho-gui"),
		Notes:   []string{parent + " is not writable, so Rho 0.3.0 was installed to " + apps + " instead. The old Rho.app in " + parent + " was left as it is."},
	}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("result =\n %+v\nwant\n %+v", res, want)
	}
	if got := readFile(t, want.Exe); got != "new rho-gui" {
		t.Errorf("new rho-gui = %q", got)
	}
	if got := readFile(t, filepath.Join(macos, "rho-gui")); got != "old rho-gui" {
		t.Errorf("old rho-gui = %q", got)
	}
}

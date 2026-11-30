package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
)

// TestApprovalFlag checks the values --approval takes with -p.
func TestApprovalFlag(t *testing.T) {
	tests := []struct {
		value   string
		wantErr string
	}{
		{"allow", ""},
		{"deny", ""},
		{"ask", `--approval must be allow or deny, not "ask"`},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			home := testEnv(t)
			srv := newChatServer(t, "hello")
			writeConfig(t, home, srv.URL)
			stdout, _, err := execute("-p", "--no-extensions", "--approval", tt.value, "hi")
			switch {
			case tt.wantErr == "" && (err != nil || stdout != "hello\n"):
				t.Errorf("stdout %q, error %v; want hello", stdout, err)
			case tt.wantErr != "" && (err == nil || err.Error() != tt.wantErr):
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// TestPrintSilentStdin runs -p with a prompt argument and a stdin pipe
// that never sends anything nor closes, as some launchers leave it: Rho
// warns and answers the prompt.
func TestPrintSilentStdin(t *testing.T) {
	home := testEnv(t)
	srv := newChatServer(t, "hello")
	writeConfig(t, home, srv.URL)
	old := stdinWait
	stdinWait = 50 * time.Millisecond
	t.Cleanup(func() { stdinWait = old })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = saved
		_ = w.Close()
		_ = r.Close()
	})
	type result struct {
		stdout, stderr string
		err            error
	}
	done := make(chan result, 1)
	go func() {
		stdout, stderr, err := execute("-p", "--no-extensions", "hi")
		done <- result{stdout, stderr, err}
	}()
	select {
	case res := <-done:
		if res.err != nil || res.stdout != "hello\n" || res.stderr != "rho: no input on stdin; continuing with the prompt argument only\n" {
			t.Errorf("stdout %q, stderr %q, error %v", res.stdout, res.stderr, res.err)
		}
		if reqs := srv.requests(); len(reqs) != 1 || lastUserText(t, reqs[0]) != "hi" {
			t.Errorf("requests = %+v, want one with the prompt hi", reqs)
		}
	case <-time.After(20 * time.Second):
		_ = w.Close() // let the stuck read end
		t.Fatal("rho -p waited for a silent stdin")
	}
}

// TestExportTheme checks that export uses the theme the config names, and
// fails on a config it cannot read.
func TestExportTheme(t *testing.T) {
	home := testEnv(t)
	path := newSession(t, home, "what is rho", "a coding agent")
	const darkQuery = "@media (prefers-color-scheme: dark)"
	stdout, _, err := execute("export", path, "-o", "-")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, darkQuery) {
		t.Errorf("with the default theme the page has no dark variant")
	}

	cfgPath := filepath.Join(home, config.FileName)
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	light := strings.Replace(string(cfg), "{", `{"theme": "github-light",`, 1)
	if err := os.WriteFile(cfgPath, []byte(light), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = execute("export", path, "-o", "-")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, darkQuery) || !strings.Contains(stdout, "a coding agent") {
		t.Errorf("with a light theme the page still has a dark variant, or lost the conversation")
	}

	if err := os.WriteFile(cfgPath, []byte(`{"theme": `), 0o644); err != nil {
		t.Fatal(err)
	}
	if stdout, _, err := execute("export", path, "-o", "-"); err == nil || stdout != "" {
		t.Errorf("export with a broken config: %d bytes, error %v", len(stdout), err)
	}
}

// TestPrintFailedTurn checks that a turn the provider fails is an error,
// so rho -p exits with a failure status.
func TestPrintFailedTurn(t *testing.T) {
	home := testEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	t.Cleanup(srv.Close)
	writeConfig(t, home, srv.URL)
	stdout, _, err := execute("-p", "--no-extensions", "hi")
	if err == nil || !strings.Contains(err.Error(), "bad key") || stdout != "" {
		t.Errorf("stdout %q, error %v; want the provider's error", stdout, err)
	}
}

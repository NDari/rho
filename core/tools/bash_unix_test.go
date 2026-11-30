//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// bashTemp points the bash output files at a fresh directory and returns
// it, so a test can see which files are left behind.
func bashTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	return dir
}

func TestBashResultText(t *testing.T) {
	tests := []struct {
		name    string
		env     Env
		args    map[string]any
		want    string
		isError bool
		code    int
	}{
		{
			// No configured timeout means the default, not zero.
			name: "default timeout",
			args: map[string]any{"command": "echo hi"},
			want: "hi\nExit code: 0",
		},
		{
			name: "no output",
			args: map[string]any{"command": "true"},
			want: "(no output)\nExit code: 0",
		},
		{
			name: "output without a final newline",
			args: map[string]any{"command": "printf abc"},
			want: "abc\nExit code: 0",
		},
		{
			name:    "maximum timeout caps the requested one",
			env:     Env{BashTimeout: 10, BashMaxTimeout: 1},
			args:    map[string]any{"command": "sleep 20", "timeout": 30},
			want:    "(no output)\nCommand timed out after 1s and was killed.",
			isError: true,
			code:    -1,
		},
		{
			name:    "maximum timeout caps the configured one",
			env:     Env{BashTimeout: 10, BashMaxTimeout: 1},
			args:    map[string]any{"command": "sleep 20"},
			want:    "(no output)\nCommand timed out after 1s and was killed.",
			isError: true,
			code:    -1,
		},
		{
			name: "requested timeout under the maximum",
			env:  Env{BashTimeout: 1, BashMaxTimeout: 10},
			args: map[string]any{"command": "sleep 2; echo done", "timeout": 5},
			want: "done\nExit code: 0",
		},
		{
			name:    "killed by a signal",
			args:    map[string]any{"command": "kill -9 $$"},
			want:    "(no output)\nCommand failed: signal: killed",
			isError: true,
			code:    -1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := bashTemp(t)
			env := tt.env
			env.Cwd = t.TempDir()
			r := run(t, Bash{}, &env, tt.args)
			if got := text(r); got != tt.want || r.IsError != tt.isError {
				t.Errorf("got %q (error %v), want %q (error %v)", got, r.IsError, tt.want, tt.isError)
			}
			if *r.Display.ExitCode != tt.code {
				t.Errorf("exit code = %d, want %d", *r.Display.ExitCode, tt.code)
			}
			if r.Display.Truncated || r.Display.FullOutputPath != "" {
				t.Errorf("short output marked truncated: %+v", r.Display)
			}
			if names := dirNames(t, tmp); len(names) != 0 {
				t.Errorf("output files left behind: %q", names)
			}
		})
	}
}

func TestBashTruncation(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	tests := []struct {
		name    string
		command string
		// header is the truncation note without its path; empty when the
		// output is not truncated.
		header string
		body   string
	}{
		{
			name:    "exactly the line limit",
			command: "seq 1 2000",
			body:    seq(1, 2000),
		},
		{
			// seq 1 2001 prints 8898 bytes.
			name:    "one line over the limit",
			command: "seq 1 2001",
			header:  "[Output truncated: showing the last 2000 lines of 2001 (8.7 KB total). Full output: ",
			body:    seq(2, 2001),
		},
		{
			name:    "exactly the byte limit",
			command: "head -c 51199 /dev/zero | tr '\\0' 0; echo",
			body:    zeros(51199) + "\n",
		},
		{
			// 100 lines of 1000 bytes: the last 51200 bytes, cut to the
			// start of a line, are the last 51 lines.
			name:    "over the byte limit",
			command: "yes " + zeros(999) + " | head -n 100",
			header:  "[Output truncated: showing the last 51 lines of 100 (97.7 KB total). Full output: ",
			body:    strings.Repeat(zeros(999)+"\n", 51),
		},
		{
			// 10 lines of 60000 bytes, more than the in-memory tail keeps.
			// The last 51200 bytes are inside the last line.
			name:    "over the kept tail",
			command: "yes " + zeros(59999) + " | head -n 10",
			header:  "[Output truncated: showing the last 1 line of 10 (585.9 KB total). Full output: ",
			body:    zeros(51199) + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := bashTemp(t)
			r := run(t, Bash{}, &Env{Cwd: t.TempDir(), BashTimeout: 30}, map[string]any{"command": tt.command})
			got := text(r)
			want := tt.body + "Exit code: 0"
			if tt.header != "" {
				want = tt.header + r.Display.FullOutputPath + "]\n" + want
			}
			if got != want {
				t.Errorf("got %d bytes %q\nwant %d bytes %q", len(got), short(got), len(want), short(want))
			}
			if r.Display.Truncated != (tt.header != "") || r.Display.Text != tt.body {
				t.Errorf("display truncated %v, text %d bytes; want %v, %d bytes", r.Display.Truncated, len(r.Display.Text), tt.header != "", len(tt.body))
			}
			if tt.header == "" {
				if names := dirNames(t, tmp); len(names) != 0 {
					t.Errorf("output files left behind: %q", names)
				}
				return
			}
			// The full output is kept, all of it.
			if filepath.Dir(r.Display.FullOutputPath) != tmp {
				t.Fatalf("full output at %s, want it in %s", r.Display.FullOutputPath, tmp)
			}
			full, err := os.ReadFile(r.Display.FullOutputPath)
			if err != nil || !strings.HasSuffix(string(full), tt.body) {
				t.Errorf("full output (%d bytes, %v) does not end with the shown text", len(full), err)
			}
		})
	}
}

// TestBashTruncationWithoutNewline checks the truncation note when the
// output does not end with a newline: its last line still counts.
func TestBashTruncationWithoutNewline(t *testing.T) {
	tests := []struct{ name, command, header string }{
		{"one long line", "head -c 60000 /dev/zero | tr '\\0' 0",
			"[Output truncated: showing the last 1 line of 1 (58.6 KB total). Full output: "},
		{"lines, the last unterminated", "seq 1 2500 | head -c -1",
			"[Output truncated: showing the last 2000 lines of 2500 (11.1 KB total). Full output: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bashTemp(t)
			r := run(t, Bash{}, &Env{Cwd: t.TempDir(), BashTimeout: 30}, map[string]any{"command": tt.command})
			if got := text(r); !strings.HasPrefix(got, tt.header+r.Display.FullOutputPath+"]\n") {
				t.Errorf("got %q, want it to start with %q", short(got), tt.header)
			}
		})
	}
}

func seq(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		b.WriteString(strconv.Itoa(i))
		b.WriteByte('\n')
	}
	return b.String()
}

// TestBashCancelKillsProcessGroup checks that cancelling a command kills
// the processes it started in the background too: SIGTERM reaches the
// whole group at once, and SIGKILL follows for processes that ignore it.
func TestBashCancelKillsProcessGroup(t *testing.T) {
	tests := []struct {
		name    string
		command string
		// within is how soon the child must be gone; SIGKILL is sent two
		// seconds after SIGTERM.
		within time.Duration
	}{
		{"background child", "sleep 60 & echo $! > pid; wait", 1500 * time.Millisecond},
		{"child ignoring SIGTERM", "trap '' TERM; sleep 60 & echo $! > pid; wait", 6 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cancelled := make(chan time.Time, 1)
			go func() {
				defer func() { cancelled <- time.Now() }()
				for range 100 {
					if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				cancel()
			}()
			args, _ := json.Marshal(map[string]any{"command": tt.command})
			r := Bash{}.Execute(ctx, &Env{Cwd: dir, BashTimeout: 60}, args, nil)
			if !r.IsError || !strings.Contains(text(r), "cancelled") {
				t.Errorf("result = %q", text(r))
			}
			data, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			// Counted from the cancel: a shell that dies alone leaves its
			// child holding the output pipe, and Execute returns only when
			// the child is gone or the pipe wait gives up.
			deadline := (<-cancelled).Add(tt.within)
			for syscall.Kill(pid, 0) == nil {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("background process %d still running %v after cancel", pid, tt.within)
				}
				time.Sleep(50 * time.Millisecond)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("kill(%d, 0) = %v, want ESRCH", pid, err)
			}
		})
	}
}

func TestResolvePathHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	tests := []struct {
		p, want string
	}{
		{"~", home},
		{"~/a/b.go", filepath.Join(home, "a", "b.go")},
		{" ~/a ", filepath.Join(home, "a")},
		{"~user/a", filepath.Join(cwd, "~user", "a")},
		{"a/../b", filepath.Join(cwd, "b")},
		{"/abs/x", "/abs/x"},
	}
	for _, tt := range tests {
		if got := ResolvePath(cwd, tt.p); got != tt.want {
			t.Errorf("ResolvePath(%q) = %q, want %q", tt.p, got, tt.want)
		}
	}
}

func TestGitIgnoredRules(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		".git/HEAD":  "ref: refs/heads/main\n",
		".gitignore": "# notes.txt\n\nout/\n",
		// A file named like a directory-only pattern is not ignored.
		"out":         "",
		"build/out/x": "",
		"notes.txt":   "",
		"# notes.txt": "",
	})
	for path, want := range map[string]bool{
		"out":         false,
		"build/out/x": true,
		"notes.txt":   false,
		"# notes.txt": false,
	} {
		in, got := GitIgnored(filepath.Join(root, filepath.FromSlash(path)))
		if !in || got != want {
			t.Errorf("%s: in repo %v, ignored %v, want ignored %v", path, in, got, want)
		}
	}
}

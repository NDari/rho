package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, tool Tool, env *Env, args any) Result {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(context.Background(), env, raw, nil)
}

func text(r Result) string {
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

func TestReadText(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := 1; i <= 30; i++ {
		content.WriteString("line\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	env := &Env{Cwd: dir}
	r := run(t, Read{}, env, map[string]any{"path": "a.txt", "offset": 10, "limit": 5})
	if r.IsError {
		t.Fatal(text(r))
	}
	out := text(r)
	if !strings.Contains(out, "    10\tline") || strings.Contains(out, "    15\t") {
		t.Errorf("unexpected range:\n%s", out)
	}
	if !strings.Contains(out, "Use offset=15") {
		t.Errorf("missing continuation hint:\n%s", out)
	}

	// A whole-file read has no line numbers.
	r = run(t, Read{}, env, map[string]any{"path": "a.txt"})
	if out := text(r); r.IsError || out != content.String() {
		t.Errorf("whole file = %q, want the file as it is", out)
	}
	// A limit alone is a range too.
	r = run(t, Read{}, env, map[string]any{"path": "a.txt", "limit": 2})
	if out := text(r); !strings.HasPrefix(out, "     1\tline\n     2\tline\n") {
		t.Errorf("limit only:\n%s", out)
	}
}

func TestReadBinaryAndMissing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.bin"), []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	env := &Env{Cwd: dir}
	if r := run(t, Read{}, env, map[string]any{"path": "b.bin"}); !r.IsError || !strings.Contains(text(r), "binary") {
		t.Errorf("binary: %s", text(r))
	}
	if r := run(t, Read{}, env, map[string]any{"path": "nope"}); !r.IsError {
		t.Error("missing file should error")
	}
	if r := run(t, Read{}, env, map[string]any{"path": "x.png"}); !r.IsError {
		t.Error("missing image should error")
	}
}

func TestWriteCreatesAndDiffs(t *testing.T) {
	dir := t.TempDir()
	env := &Env{Cwd: dir}
	r := run(t, Write{}, env, map[string]any{"path": "sub/new.txt", "content": "a\nb\n"})
	if r.IsError {
		t.Fatal(text(r))
	}
	if !r.Display.Diff.NewFile || r.Display.Diff.Added != 2 {
		t.Errorf("diff = %+v", r.Display.Diff)
	}
	r = run(t, Write{}, env, map[string]any{"path": "sub/new.txt", "content": "a\nc\n"})
	if r.IsError || r.Display.Diff.NewFile || r.Display.Diff.Added != 1 || r.Display.Diff.Removed != 1 {
		t.Errorf("overwrite diff = %+v (%s)", r.Display.Diff, text(r))
	}
	got, _ := os.ReadFile(filepath.Join(dir, "sub", "new.txt"))
	if string(got) != "a\nc\n" {
		t.Errorf("content = %q", got)
	}
}

func TestEdit(t *testing.T) {
	tests := []struct {
		name    string
		initial string
		edits   []map[string]string
		want    string
		errSub  string
	}{
		{
			name:    "simple",
			initial: "one\ntwo\nthree\n",
			edits:   []map[string]string{{"old_text": "two", "new_text": "2"}},
			want:    "one\n2\nthree\n",
		},
		{
			name:    "crlf preserved",
			initial: "one\r\ntwo\r\nthree",
			edits:   []map[string]string{{"old_text": "one\ntwo", "new_text": "1\n2"}},
			want:    "1\r\n2\r\nthree",
		},
		{
			name:    "multiple sequential",
			initial: "a b c",
			edits:   []map[string]string{{"old_text": "a", "new_text": "x"}, {"old_text": "x b", "new_text": "y"}},
			want:    "y c",
		},
		{
			name:    "ambiguous",
			initial: "dup\ndup\n",
			edits:   []map[string]string{{"old_text": "dup", "new_text": "x"}},
			errSub:  "edit 1: old_text matches 2 times in f.txt (at lines 1, 2). Include more surrounding context",
		},
		{
			name:    "whitespace hint",
			initial: "func f() {\n\treturn 1\n}\n",
			edits:   []map[string]string{{"old_text": "    return 1", "new_text": "\treturn 2"}},
			errSub:  "differs only in whitespace",
		},
		{
			name:    "trailing whitespace in old_text ignored",
			initial: "a\nb\nc\n",
			edits:   []map[string]string{{"old_text": "a  \nb", "new_text": "x\ny"}},
			want:    "x\ny\nc\n",
		},
		{
			name:    "trailing whitespace in file ignored",
			initial: "a \t\nb\nc\n",
			edits:   []map[string]string{{"old_text": "a\nb\n", "new_text": "z\n"}},
			want:    "z\nc\n",
		},
		{
			name:    "ambiguous without trailing whitespace",
			initial: "x \nx\n",
			edits:   []map[string]string{{"old_text": "x\t", "new_text": "y"}},
			errSub:  "edit 1: old_text matches 2 times in f.txt (at lines 1, 2) when trailing whitespace is ignored",
		},
		{
			name:    "hint names the differing line and shows the text to copy",
			initial: "func f() {\n\treturn towards\n}\n",
			edits:   []map[string]string{{"old_text": "func f() {\n\treturn toward\n}", "new_text": "x"}},
			errSub: "Line 2 of old_text differs from line 2 of the file:\n  old_text: \"\\treturn toward\"\n  file:     \"\\treturn towards\"\n\n" +
				"Lines 1-4 of the file, as they are:\nfunc f() {\n\treturn towards\n}\n\nCopy old_text from this text exactly.",
		},
		{
			name:    "not found leaves file unchanged",
			initial: "keep\n",
			edits:   []map[string]string{{"old_text": "keep", "new_text": "x"}, {"old_text": "zzz", "new_text": "y"}},
			errSub:  "edit 2: old_text not found in f.txt.",
		},
		{
			name:    "empty old_text names the edit",
			initial: "a\n",
			edits:   []map[string]string{{"old_text": "a", "new_text": "b"}, {"old_text": "", "new_text": "c"}},
			errSub:  "edit 2: old_text is empty",
		},
		{
			name:    "identical texts name the edit",
			initial: "a\n",
			edits:   []map[string]string{{"old_text": "a", "new_text": "b"}, {"old_text": "b", "new_text": "b"}},
			errSub:  "edit 2: old_text and new_text are identical",
		},
		{
			name:    "match lines stop at ten",
			initial: strings.Repeat("dup\n", 12),
			edits:   []map[string]string{{"old_text": "dup", "new_text": "x"}},
			errSub:  "edit 1: old_text matches 12 times in f.txt (at lines 1, 2, 3, 4, 5, 6, 7, 8, 9, 10). Include",
		},
		{
			// The match starts and ends inside lines and spans a blank
			// line, so the replaced range must map back exactly.
			name:    "trailing whitespace ignored mid-line and across a blank line",
			initial: "keep\nfunc a() {  \n\n\treturn 1\t\n}\nend\n",
			edits:   []map[string]string{{"old_text": "a() {\n\n\treturn 1", "new_text": "b()"}},
			want:    "keep\nfunc b()\t\n}\nend\n",
		},
		{
			name:    "hint: whitespace match on the first line",
			initial: "\talpha\n  beta\n",
			edits:   []map[string]string{{"old_text": "alpha\nbeta", "new_text": "x"}},
			errSub: "edit 1: old_text not found in f.txt. A match that differs only in whitespace or indentation is at line 1. " +
				"Line 1 of old_text differs from line 1 of the file:\n  old_text: \"alpha\"\n  file:     \"\\talpha\"\n\n" +
				"Lines 1-3 of the file, as they are:\n\talpha\n  beta\n\nCopy old_text from this text exactly.",
		},
		{
			name:    "hint: whitespace match at the end of the file",
			initial: "x\n  y\n  z",
			edits:   []map[string]string{{"old_text": "y\nz", "new_text": "w"}},
			errSub: "A match that differs only in whitespace or indentation is at line 2. " +
				"Line 1 of old_text differs from line 2 of the file:\n  old_text: \"y\"\n  file:     \"  y\"\n",
		},
		{
			name:    "hint: first of two whitespace matches",
			initial: "  a\n  a\n",
			edits:   []map[string]string{{"old_text": "\ta", "new_text": "b"}},
			errSub:  "differs only in whitespace or indentation is at line 1.",
		},
		{
			// Line 1 shares one word of three, line 2 two of three.
			name:    "hint: most similar line",
			initial: "one alpha beta\none two three\ndelta epsilon\n",
			edits:   []map[string]string{{"old_text": "one two four", "new_text": "x"}},
			errSub: "The most similar text is at line 2. Line 1 of old_text differs from line 2 of the file:\n" +
				"  old_text: \"one two four\"\n  file:     \"one two three\"\n\n" +
				"Lines 1-4 of the file, as they are:\none alpha beta\none two three\ndelta epsilon\n\nCopy old_text from this text exactly.",
		},
		{
			// The region starts at old_text's first line even when the
			// line matched is a later one.
			name:    "hint: similar line after a blank first line",
			initial: "one alpha beta\none two three\ndelta epsilon\n",
			edits:   []map[string]string{{"old_text": "   \none two four", "new_text": "x"}},
			errSub: "The most similar text is at line 1. Line 1 of old_text differs from line 1 of the file:\n" +
				"  old_text: \"   \"\n  file:     \"one alpha beta\"\n",
		},
		{
			name:    "hint: half the words in common is similar enough",
			initial: "x y z\none two\n",
			edits:   []map[string]string{{"old_text": "one three", "new_text": "x"}},
			errSub:  "The most similar text is at line 2.",
		},
		{
			name:    "hint: nothing similar enough",
			initial: "one alpha beta\n",
			edits:   []map[string]string{{"old_text": "one two three four", "new_text": "x"}},
			errSub:  "edit 1: old_text not found in f.txt. Read the file again to see its current content.",
		},
		{
			name:    "hint: old_text runs past the end of the file",
			initial: "a b c\nd e f",
			edits:   []map[string]string{{"old_text": "a b c\nd e f\ng h i", "new_text": "x"}},
			errSub: "The most similar text is at line 1. Line 3 of old_text differs from line 3 of the file:\n" +
				"  old_text: \"g h i\"\n  file:     (end of file)\n\n" +
				"Lines 1-2 of the file, as they are:\na b c\nd e f\nCopy old_text from this text exactly.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(path, []byte(tt.initial), 0o644); err != nil {
				t.Fatal(err)
			}
			r := run(t, Edit{}, &Env{Cwd: dir}, map[string]any{"path": "f.txt", "edits": tt.edits})
			got, _ := os.ReadFile(path)
			if tt.errSub != "" {
				if !r.IsError || !strings.Contains(text(r), tt.errSub) {
					t.Fatalf("want error containing %q, got %q", tt.errSub, text(r))
				}
				if string(got) != tt.initial {
					t.Errorf("file changed on error: %q", got)
				}
				return
			}
			if r.IsError {
				t.Fatal(text(r))
			}
			if string(got) != tt.want {
				t.Errorf("content = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := findShell(""); err != nil {
			t.Skip("Git Bash not available")
		}
	}
	dir := t.TempDir()
	env := &Env{Cwd: dir, BashTimeout: 10}
	r := run(t, Bash{}, env, map[string]any{"command": "echo hello; echo err 1>&2; exit 3"})
	out := text(r)
	if !r.IsError || !strings.Contains(out, "hello") || !strings.Contains(out, "err") || !strings.Contains(out, "Exit code: 3") {
		t.Errorf("unexpected result: %q", out)
	}
	if *r.Display.ExitCode != 3 {
		t.Errorf("exit code = %d", *r.Display.ExitCode)
	}
}

func TestBashTruncatesKeepingTail(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := findShell(""); err != nil {
			t.Skip("Git Bash not available")
		}
	}
	env := &Env{Cwd: t.TempDir(), BashTimeout: 30}
	r := run(t, Bash{}, env, map[string]any{"command": "for i in $(seq 1 5000); do echo line$i; done"})
	out := text(r)
	if !strings.Contains(out, "line5000") || strings.Contains(out, "line1\n") {
		t.Errorf("tail not kept: %s", out[:200])
	}
	if !r.Display.Truncated || r.Display.FullOutputPath == "" {
		t.Fatalf("expected truncation with full output path")
	}
	full, err := os.ReadFile(r.Display.FullOutputPath)
	if err != nil || !strings.Contains(string(full), "line1\n") {
		t.Errorf("full output missing: %v", err)
	}
	_ = os.Remove(r.Display.FullOutputPath)
}

func TestBashCancelKillsTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := findShell(""); err != nil {
			t.Skip("Git Bash not available")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	env := &Env{Cwd: t.TempDir(), BashTimeout: 60}
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	r := Bash{}.Execute(ctx, env, json.RawMessage(`{"command":"sleep 30 & sleep 30; wait"}`), nil)
	if time.Since(start) > 10*time.Second {
		t.Fatalf("cancel took too long: %v", time.Since(start))
	}
	if !r.IsError || !strings.Contains(text(r), "cancelled") {
		t.Errorf("result = %q", text(r))
	}
}

func TestBashTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := findShell(""); err != nil {
			t.Skip("Git Bash not available")
		}
	}
	env := &Env{Cwd: t.TempDir(), BashTimeout: 1}
	r := run(t, Bash{}, env, map[string]any{"command": "sleep 20"})
	if !r.IsError || !strings.Contains(text(r), "timed out") {
		t.Errorf("result = %q", text(r))
	}
}

func TestStripANSI(t *testing.T) {
	if got := StripANSI("\x1b[31mred\x1b[0m plain"); got != "red plain" {
		t.Errorf("StripANSI = %q", got)
	}
}

// TestPreviewWritesNothing checks that edit and write previews show the
// diff the call would make, or why it would fail, and leave the files
// alone.
func TestPreviewWritesNothing(t *testing.T) {
	dir := t.TempDir()
	env := &Env{Cwd: dir}
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		tool    Previewer
		args    string
		added   int
		removed int
		err     string
	}{
		{"edit", Edit{}, `{"path": "a.txt", "edits": [{"old_text": "two", "new_text": "2"}]}`, 1, 1, ""},
		{"edit that would fail", Edit{}, `{"path": "a.txt", "edits": [{"old_text": "three", "new_text": "3"}]}`, 0, 0, "old_text not found"},
		{"write over a file", Write{}, `{"path": "a.txt", "content": "new\n"}`, 1, 2, ""},
		{"write a new file in a new folder", Write{}, `{"path": "sub/b.txt", "content": "b\n"}`, 1, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.tool.Preview(env, json.RawMessage(tt.args))
			if tt.err != "" {
				if !r.IsError || !strings.Contains(r.Content[0].Text, tt.err) {
					t.Fatalf("result = %+v, want error %q", r, tt.err)
				}
			} else if r.IsError || r.Display == nil || r.Display.Diff == nil || r.Display.Diff.Added != tt.added || r.Display.Diff.Removed != tt.removed {
				t.Fatalf("result = %+v (display %+v)", r, r.Display)
			}
			if data, _ := os.ReadFile(file); string(data) != "one\ntwo\n" {
				t.Errorf("a.txt changed to %q", data)
			}
			if _, err := os.Stat(filepath.Join(dir, "sub")); err == nil {
				t.Error("the preview created a folder")
			}
		})
	}
}

// TestEditTopLevelArgs accepts a single old_text/new_text pair given at the
// top level, alone or after the edits list.
func TestEditTopLevelArgs(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"alone", map[string]any{"path": "f.txt", "old_text": "two", "new_text": "2"}, "one\n2\nthree\n"},
		{"new_text missing", map[string]any{"path": "f.txt", "old_text": "two"}, ""},
		{"after edits", map[string]any{
			"path":     "f.txt",
			"edits":    []map[string]string{{"old_text": "one", "new_text": "1"}},
			"old_text": "three", "new_text": "3",
		}, "1\ntwo\n3\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			r := run(t, Edit{}, &Env{Cwd: dir}, tt.args)
			if tt.want == "" {
				// Half a pair is no edit at all.
				if !r.IsError || text(r) != "edits must contain at least one {old_text, new_text} pair" {
					t.Errorf("result = %q", text(r))
				}
				return
			}
			if r.IsError {
				t.Fatal(text(r))
			}
			if r.Display.Diff.NewFile {
				t.Error("an edit's diff is marked as a new file")
			}
			if got, _ := os.ReadFile(path); string(got) != tt.want {
				t.Errorf("content = %q, want %q", got, tt.want)
			}
		})
	}
}

// dirNames lists the names in dir, to catch temporary files left behind.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestWriteMessages(t *testing.T) {
	dir := t.TempDir()
	env := &Env{Cwd: dir}
	steps := []struct {
		content string
		want    string
	}{
		{"a\nb\n", "Created f.txt (2 lines)"},
		{"a\nb", "Wrote f.txt (2 lines)"},
		{"", "Wrote f.txt (0 lines)"},
		{"x", "Wrote f.txt (1 lines)"},
	}
	for _, s := range steps {
		r := run(t, Write{}, env, map[string]any{"path": "f.txt", "content": s.content})
		if r.IsError || text(r) != s.want {
			t.Errorf("write %q: %q, want %q", s.content, text(r), s.want)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(got) != s.content {
			t.Errorf("content = %q, want %q", got, s.content)
		}
		// The write goes through a temporary file that must not be left.
		if names := dirNames(t, dir); !slices.Equal(names, []string{"f.txt"}) {
			t.Errorf("directory holds %q, want only f.txt", names)
		}
	}
}

func TestEditLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := run(t, Edit{}, &Env{Cwd: dir}, map[string]any{"path": "f.txt", "old_text": "a", "new_text": "b"}); r.IsError {
		t.Fatal(text(r))
	}
	if names := dirNames(t, dir); !slices.Equal(names, []string{"f.txt"}) {
		t.Errorf("directory holds %q, want only f.txt", names)
	}
}

func TestReadSummaries(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&content, "line %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		args      map[string]any
		summary   string
		truncated bool
		first     string // first line of Display.Text
	}{
		{"whole file", map[string]any{}, "30 lines", false, "line 1"},
		{"range in the middle", map[string]any{"offset": 10, "limit": 5}, "lines 10-14 of 30", true, "line 10"},
		{"range to the end", map[string]any{"offset": 26, "limit": 10}, "lines 26-30 of 30", false, "line 26"},
		{"whole file as a range", map[string]any{"offset": 1, "limit": 30}, "30 lines", false, "line 1"},
		{"first lines", map[string]any{"limit": 3}, "lines 1-3 of 30", true, "line 1"},
		{"last line", map[string]any{"offset": 30}, "lines 30-30 of 30", false, "line 30"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := map[string]any{"path": "a.txt"}
			for k, v := range tt.args {
				args[k] = v
			}
			r := run(t, Read{}, &Env{Cwd: dir}, args)
			if r.IsError {
				t.Fatal(text(r))
			}
			if r.Display.Summary != tt.summary || r.Display.Truncated != tt.truncated {
				t.Errorf("summary %q truncated %v, want %q %v", r.Display.Summary, r.Display.Truncated, tt.summary, tt.truncated)
			}
			if first, _, _ := strings.Cut(r.Display.Text, "\n"); first != tt.first {
				t.Errorf("first line %q, want %q", first, tt.first)
			}
		})
	}
}

func TestReadLimits(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string // the whole result text
	}{
		{"no final newline", "a\nb", "a\nb\n"},
		{"empty file", "", "(empty file)"},
		{
			"line of exactly the maximum length",
			strings.Repeat("x", ReadMaxLineLen) + "\n",
			strings.Repeat("x", ReadMaxLineLen) + "\n",
		},
		{
			"longer line is cut",
			strings.Repeat("x", ReadMaxLineLen+1) + "\n",
			strings.Repeat("x", ReadMaxLineLen) + " [line truncated]\n" +
				fmt.Sprintf("[Some lines were longer than %d characters and were truncated.]\n", ReadMaxLineLen),
		},
		{
			// 50 lines of 1024 bytes fill ReadMaxBytes exactly.
			"output limit",
			strings.Repeat(strings.Repeat("y", 1023)+"\n", 60),
			strings.Repeat(strings.Repeat("y", 1023)+"\n", 50) +
				"\n[Showing lines 1-50 of 60 (output limit 50.0 KB reached). Use offset=51 to continue.]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			r := run(t, Read{}, &Env{Cwd: dir}, map[string]any{"path": "f.txt"})
			if r.IsError {
				t.Fatal(text(r))
			}
			if got := text(r); got != tt.want {
				t.Errorf("got %d bytes %q\nwant %d bytes %q", len(got), short(got), len(tt.want), short(tt.want))
			}
		})
	}
}

// short abbreviates long test output.
func short(s string) string {
	if len(s) <= 200 {
		return s
	}
	return s[:100] + " ... " + s[len(s)-100:]
}

func TestIsBinary(t *testing.T) {
	tests := []struct {
		name string
		data string
		want bool
	}{
		{"text", "hello\n", false},
		{"nul byte", "a\x00b", true},
		{"invalid utf-8", "\xff\xfe\xfd plain text after it", true},
		// The sample is the first 8000 bytes; a character cut in two at
		// its end is still text.
		{"two-byte character cut by the sample", strings.Repeat("a", 7999) + "é\n", false},
		{"four-byte character cut by the sample", strings.Repeat("a", 7997) + "🎉\n", false},
		{"invalid utf-8 at the end of the sample", strings.Repeat("a", 7995) + "\xff\xff\xff\xff\xff\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isBinary([]byte(tt.data)); got != tt.want {
				t.Errorf("isBinary = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGrepContextAndSummary(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"a.txt": "m1\nx\ny\nz\nm2\n",
		"b.txt": "m3\n",
	})
	tests := []struct {
		name    string
		args    map[string]any
		want    []string
		summary string
	}{
		{"separate groups in one file", map[string]any{"pattern": "^m", "context": 1}, []string{
			"a.txt:1:m1",
			"a.txt-2-x",
			"--",
			"a.txt-4-z",
			"a.txt:5:m2",
			"--",
			"b.txt:1:m3",
		}, "3 matches in 2 files"},
		{"context lines count down", map[string]any{"pattern": "m1", "context": 2}, []string{
			"a.txt:1:m1",
			"a.txt-2-x",
			"a.txt-3-y",
		}, "1 match in 1 file"},
		{"stopped", map[string]any{"pattern": "^m", "limit": 2}, []string{
			"a.txt:1:m1",
			"a.txt:5:m2",
			"",
			"[Stopped at 2 matches. Narrow the search with path or glob, or raise limit.]",
		}, "2 matches in 1 file, stopped"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, Grep{}, &Env{Cwd: dir}, tt.args)
			if r.IsError {
				t.Fatal(text(r))
			}
			if got := lines(text(r)); !slices.Equal(got, tt.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			if r.Display.Summary != tt.summary {
				t.Errorf("summary = %q, want %q", r.Display.Summary, tt.summary)
			}
		})
	}
}

func TestGrepCutLine(t *testing.T) {
	tail := strings.Repeat("y", GrepMaxLineLen-len("needle"))
	tests := []struct {
		name string
		line string
		want string
	}{
		{"short line", "needle", "needle"},
		{"exactly the maximum", "needle" + tail, "needle" + tail},
		{"match at the start", "needle" + tail + "zz", "needle" + tail + "…"},
		{
			"match in the middle",
			strings.Repeat("x", 2000) + "needle" + strings.Repeat("y", 2000),
			"…" + strings.Repeat("x", GrepMaxLineLen/4) + "needle" + strings.Repeat("y", GrepMaxLineLen-GrepMaxLineLen/4-6) + "…",
		},
		{
			"match at the end",
			strings.Repeat("x", 600) + "needle",
			"…" + strings.Repeat("x", GrepMaxLineLen-6) + "needle",
		},
		{
			// The cut moves back to the start of a character at both ends:
			// 63 two-byte characters before the match, 184 after it.
			"multi-byte characters",
			strings.Repeat("é", 1000) + "needle" + strings.Repeat("é", 1000),
			"…" + strings.Repeat("é", 63) + "needle" + strings.Repeat("é", 184) + "…",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{"f.txt": tt.line + "\n"})
			r := run(t, Grep{}, &Env{Cwd: dir}, map[string]any{"pattern": "needle"})
			if r.IsError {
				t.Fatal(text(r))
			}
			if got := text(r); got != "f.txt:1:"+tt.want {
				t.Errorf("got  %q\nwant %q", short(got), short("f.txt:1:"+tt.want))
			}
		})
	}
}

func TestGrepOutputLimit(t *testing.T) {
	dir := t.TempDir()
	line := "needle " + strings.Repeat("z", 400)
	writeTree(t, dir, map[string]string{"f.txt": strings.Repeat(line+"\n", 200)})
	r := run(t, Grep{}, &Env{Cwd: dir}, map[string]any{"pattern": "needle", "limit": 1000})
	if r.IsError {
		t.Fatal(text(r))
	}
	body, note, ok := strings.Cut(text(r), "\n\n")
	if !ok {
		t.Fatalf("no note in %q", short(text(r)))
	}
	n := len(lines(body))
	if want := fmt.Sprintf("[Output limit 50.0 KB reached after %d matches. Narrow the search with path or glob.]", n); note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	// As many lines as fit: one more would pass the limit.
	lineLen := len(fmt.Sprintf("f.txt:%d:%s\n", n+1, line))
	if size := len(body) + 1; size > ReadMaxBytes || size+lineLen <= ReadMaxBytes {
		t.Errorf("%d lines (%d bytes) for a %d byte limit", n, size, ReadMaxBytes)
	}
	if !r.Display.Truncated || r.Display.Summary != fmt.Sprintf("%d matches in 1 file, stopped", n) {
		t.Errorf("display = %+v", r.Display)
	}
}

func TestFindOutputLimit(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{}
	for i := range 220 {
		files[fmt.Sprintf("%03d%s", i, strings.Repeat("n", 240))] = ""
	}
	writeTree(t, dir, files)
	r := run(t, Find{}, &Env{Cwd: dir}, map[string]any{"pattern": "*"})
	if r.IsError {
		t.Fatal(text(r))
	}
	body, note, _ := strings.Cut(text(r), "\n\n")
	n := len(lines(body))
	if want := fmt.Sprintf("[Stopped at %d paths. Narrow the pattern or path, or raise limit.]", n); note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	// Each path is 243 bytes plus a newline.
	if size := len(body) + 1; size > ReadMaxBytes || size+244 <= ReadMaxBytes {
		t.Errorf("%d paths (%d bytes) for a %d byte limit", n, size, ReadMaxBytes)
	}
	if !r.Display.Truncated || r.Display.Summary != fmt.Sprintf("%d paths, stopped", n) {
		t.Errorf("display = %+v", r.Display)
	}
	r = run(t, Find{}, &Env{Cwd: dir}, map[string]any{"pattern": "00*", "limit": 10})
	if got := lines(text(r)); len(got) != 10 || r.Display.Truncated || r.Display.Summary != "10 paths" {
		t.Errorf("exactly the limit: %d lines, display %+v", len(got), r.Display)
	}
}

func TestLsLimit(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "", "b": "", "c": ""})
	tests := []struct {
		limit     int
		want      string
		summary   string
		truncated bool
	}{
		{3, "a\nb\nc", "3 entries", false},
		{2, "a\nb\n\n[Showing 2 of 3 entries. Raise limit to see more.]", "2 of 3 entries", true},
	}
	for _, tt := range tests {
		r := run(t, Ls{}, &Env{Cwd: dir}, map[string]any{"limit": tt.limit})
		if text(r) != tt.want || r.Display.Summary != tt.summary || r.Display.Truncated != tt.truncated {
			t.Errorf("limit %d: %q %+v", tt.limit, text(r), r.Display)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "work")
	outside := filepath.Join(filepath.Dir(cwd), "other", "f.go")
	tests := []struct {
		p, want string
	}{
		{filepath.Join(cwd, "a", "b.go"), "a/b.go"},
		{cwd, "."},
		{outside, outside},
	}
	for _, tt := range tests {
		if got := DisplayPath(cwd, tt.p); got != tt.want {
			t.Errorf("DisplayPath(%q) = %q, want %q", tt.p, got, tt.want)
		}
	}
}

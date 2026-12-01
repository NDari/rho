package ext_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/ext"
	"github.com/NDari/rho/core/ext/rpc"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/tools"
)

// fakeExt scripts an extension that runs in this process.
type fakeExt struct {
	// init answers initialize; nil answers with the protocol version and
	// nothing registered.
	init func(p *fakeProc) (any, error)
	// answer answers every other request and notification; nil answers
	// {}.
	answer func(p *fakeProc, method string, params json.RawMessage) (any, error)
	// stderr is what the process writes to stderr before it ends.
	stderr []string
	// launchErr makes starting the process fail.
	launchErr error
	// project puts the extension in the project's .rho/extensions.
	project bool
	// goFile makes it a single-file Go extension instead of a directory
	// with a manifest; manifest replaces the default manifest.
	goFile   bool
	manifest string
}

// fakeProc is one process of a fakeExt.
type fakeProc struct {
	name string
	n    int // 1 for the first process of the extension
	conn *rpc.Conn
	// crash ends the process: stderr is written and closed, then stdout.
	crash func()
	rig   *rig
}

// registers answers initialize with res.
func registers(res ext.InitializeResult) func(*fakeProc) (any, error) {
	res.ProtocolVersion = ext.ProtocolVersion
	return func(*fakeProc) (any, error) { return res, nil }
}

// rig runs a Manager over fake extensions and records, per process, the
// methods each one receives ("name#n method") and when it is killed.
type rig struct {
	t       *testing.T
	home    string
	proj    string
	exts    map[string]*fakeExt
	m       *ext.Manager
	notices *noticeLog

	mu      sync.Mutex
	events  []string
	started map[string]int
}

func newRig(t *testing.T, exts map[string]*fakeExt, setup func(*ext.Options)) *rig {
	t.Helper()
	r := &rig{t: t, home: t.TempDir(), proj: t.TempDir(), exts: exts, notices: &noticeLog{}, started: map[string]int{}}
	for name, f := range exts {
		dir := filepath.Join(r.home, "extensions")
		if f.project {
			dir = filepath.Join(r.proj, ".rho", "extensions")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if f.goFile {
			if err := os.WriteFile(filepath.Join(dir, name+".go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		mf := f.manifest
		if mf == "" {
			mf = `{"command": "unused"}`
		}
		if err := os.WriteFile(filepath.Join(dir, name, ext.ManifestName), []byte(mf), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	o := ext.Options{
		Paths:  config.Paths{Home: r.home, Cwd: r.proj, ProjectRoot: r.proj, ProjectDir: filepath.Join(r.proj, ".rho")},
		Config: config.Defaults(),
		Launch: r.launch,
		Sink:   r.notices.sink,
	}
	if setup != nil {
		setup(&o)
	}
	r.m = ext.NewManager(o)
	return r
}

func (r *rig) record(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, s)
}

// eventsOf returns what process n of the extension name received.
func (r *rig) eventsOf(name string, n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	prefix := fmt.Sprintf("%s#%d ", name, n)
	var out []string
	for _, e := range r.events {
		if rest, ok := strings.CutPrefix(e, prefix); ok {
			out = append(out, rest)
		}
	}
	return out
}

func (r *rig) launch(c ext.Candidate) (io.ReadCloser, io.WriteCloser, io.ReadCloser, func(), error) {
	f := r.exts[c.Name]
	if f == nil {
		r.t.Errorf("launched unknown extension %q", c.Name)
		return nil, nil, nil, nil, errors.New("unknown")
	}
	if f.launchErr != nil {
		return nil, nil, nil, nil, f.launchErr
	}
	r.mu.Lock()
	r.started[c.Name]++
	n := r.started[c.Name]
	r.mu.Unlock()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	p := &fakeProc{name: c.Name, n: n, rig: r}
	var once sync.Once
	p.crash = func() {
		once.Do(func() {
			for _, l := range f.stderr {
				_, _ = fmt.Fprintln(errW, l)
			}
			_ = errW.Close()
			_ = outW.Close()
			_ = inR.Close()
		})
	}
	p.conn = rpc.NewConn(inR, outW, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		r.record(fmt.Sprintf("%s#%d %s", c.Name, n, method))
		if method == "initialize" {
			if f.init == nil {
				return ext.InitializeResult{ProtocolVersion: ext.ProtocolVersion}, nil
			}
			return f.init(p)
		}
		if f.answer == nil {
			return struct{}{}, nil
		}
		return f.answer(p, method, params)
	})
	kill := func() {
		r.record(fmt.Sprintf("%s#%d kill", c.Name, n))
		p.crash()
	}
	return outR, inW, errR, kill, nil
}

// start starts the manager's extensions and stops them when the test ends.
func (r *rig) start() {
	r.m.Start(context.Background())
	r.t.Cleanup(r.m.Stop)
}

// statuses describes every extension as "id/name: status (error)".
func (r *rig) statuses() []string {
	var out []string
	for _, e := range r.m.Extensions() {
		e.Lock()
		s := e.ID + "/" + e.Name + ": " + e.Status
		if e.Err != "" {
			s += " (" + e.Err + ")"
		}
		e.Unlock()
		out = append(out, s)
	}
	return out
}

func equalLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

// askUI confirms the prompts whose title it is given and records what
// each prompt said.
type askUI struct {
	fakeUI
	yes   string
	asked []string
}

func (u *askUI) Confirm(_ context.Context, title, message string) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.asked = append(u.asked, title+"|"+message)
	return title == u.yes, nil
}

// TestStart checks what Start makes of each extension: disabled ones and
// unapproved project ones are skipped without stopping the others, the
// name an extension reports replaces its directory name, and each failure
// to start is recorded, reported and ends the process.
func TestStart(t *testing.T) {
	logThenFail := func(msg string, logs ...string) func(p *fakeProc) (any, error) {
		return func(p *fakeProc) (any, error) {
			for _, l := range logs {
				_ = p.conn.Notify("log", ext.LogParams{Level: "error", Message: l})
			}
			return nil, errors.New(msg)
		}
	}
	exts := map[string]*fakeExt{
		"a": {},
		"b": {},
		"c": {init: registers(ext.InitializeResult{Name: "reported"})},
		"d": {init: logThenFail("boom", "bad config", "giving up")},
		"e": {launchErr: errors.New(`exec: "nope": executable file not found in $PATH`)},
		"f": {init: func(*fakeProc) (any, error) {
			return ext.InitializeResult{ProtocolVersion: ext.ProtocolVersion + 1}, nil
		}},
		"g":  {init: logThenFail("nope")},
		"p1": {project: true, goFile: true},
		"p2": {project: true, manifest: `{"command": "python3", "args": ["${dir}/main.py", "-v"]}`},
	}
	ui := &askUI{yes: "Run project extension p2?"}
	r := newRig(t, exts, func(o *ext.Options) {
		o.Config.Extensions.Disabled = []string{"a"}
		o.UI = ui
	})
	r.start()

	equalLines(t, "statuses", r.statuses(), []string{
		"a/a: disabled",
		"b/b: running",
		"c/reported: running",
		"d/d: failed (initialize: boom: [error] bad config | [error] giving up)",
		`e/e: failed (exec: "nope": executable file not found in $PATH)`,
		"f/f: failed (protocol version 2 is not supported (Rho speaks version 1))",
		"g/g: failed (initialize: nope)",
		"p1/p1: not approved",
		"p2/p2: running",
	})
	equalLines(t, "notices", strings.Split(r.notices.all(), "\n"), []string{
		"error: extension d failed: initialize: boom: [error] bad config | [error] giving up",
		`error: extension e failed: exec: "nope": executable file not found in $PATH`,
		"error: extension f failed: protocol version 2 is not supported (Rho speaks version 1)",
		"error: extension g failed: initialize: nope",
	})
	// A process that failed to start is ended at once.
	for _, name := range []string{"d", "f", "g"} {
		equalLines(t, name, r.eventsOf(name, 1), []string{"initialize", "kill"})
	}
	for _, name := range []string{"a", "e", "p1"} {
		if n := len(r.eventsOf(name, 1)); n != 0 {
			t.Errorf("%s was started", name)
		}
	}
	p1 := filepath.Join(r.proj, ".rho", "extensions", "p1.go")
	p2 := filepath.Join(r.proj, ".rho", "extensions", "p2")
	const tail = " with your permissions. Approve only if you trust this repository. (You will be asked again if it changes.)"
	equalLines(t, "approval prompts", ui.asked, []string{
		"Run project extension p1?|" + p1 + " runs a Go extension" + tail,
		"Run project extension p2?|" + p2 + " runs the command " + fmt.Sprintf("%q", "python3 "+p2+"/main.py -v") + tail,
	})
}

// TestCrashRestartsInPlace crashes the second of three extensions: the
// notice carries what it wrote to stderr, the new process takes its place
// and its hooks, and a tool the new process no longer offers is not
// running. A crash with nothing on stderr says only that it exited.
func TestCrashRestartsInPlace(t *testing.T) {
	exts := map[string]*fakeExt{
		"a": {init: registers(ext.InitializeResult{Hooks: []string{ext.HookBeforeToolCall}})},
		"b": {
			init: func(p *fakeProc) (any, error) {
				tool := "old"
				if p.n > 1 {
					tool = "new"
				}
				return registers(ext.InitializeResult{
					Hooks:    []string{ext.HookBeforeToolCall},
					Tools:    []ext.ToolInfo{{Name: tool}},
					Commands: []ext.CommandInfo{{Name: "die"}},
				})(p)
			},
			answer: func(p *fakeProc, method string, _ json.RawMessage) (any, error) {
				switch {
				case method == "command/run" && p.n == 1:
					p.crash()
					return nil, errors.New("crashed")
				case method == "tool/execute":
					return ext.ToolResult{Content: []ext.ContentBlock{{Type: "text", Text: fmt.Sprint("ran on ", p.n)}}}, nil
				}
				return struct{}{}, nil
			},
			stderr: []string{"panic: oops", "goroutine 7 [running]"},
		},
		"c": {
			init: registers(ext.InitializeResult{Commands: []ext.CommandInfo{{Name: "boom"}}}),
			answer: func(p *fakeProc, method string, _ json.RawMessage) (any, error) {
				if method == "command/run" {
					p.crash()
					return nil, errors.New("crashed")
				}
				return struct{}{}, nil
			},
		},
	}
	r := newRig(t, exts, nil)
	r.m.SetRestartDelay(10 * time.Millisecond)
	r.start()
	ctx := context.Background()
	oldTool := toolNamed(r.m, "old")
	if oldTool == nil {
		t.Fatal("no tool old")
	}

	if err := r.m.RunCommand(ctx, "die", ""); err == nil {
		t.Error("the command that crashed b succeeded")
	}
	r.notices.waitFor(t, "info: extension b restarted")
	if err := r.m.RunCommand(ctx, "boom", ""); err == nil {
		t.Error("the command that crashed c succeeded")
	}
	r.notices.waitFor(t, "info: extension c restarted")

	var crashes []string
	for _, l := range strings.Split(r.notices.all(), "\n") {
		if strings.Contains(l, "crashed") {
			crashes = append(crashes, l)
		}
	}
	slices.Sort(crashes)
	equalLines(t, "crash notices", crashes, []string{
		"error: extension b crashed (exited unexpectedly: panic: oops | goroutine 7 [running]); restarting it",
		"error: extension c crashed (exited unexpectedly); restarting it",
	})
	equalLines(t, "statuses", r.statuses(), []string{"a/a: running", "b/b: running", "c/c: running"})

	// The new process answers the hooks.
	if _, reason := r.m.BeforeToolCall(ctx, "bash", json.RawMessage(`{}`)); reason != "" {
		t.Errorf("after the restart: blocked %q", reason)
	}
	if got := r.eventsOf("b", 2); !slices.Contains(got, "hook/before_tool_call") {
		t.Errorf("the new process of b got %q, want a before_tool_call hook", got)
	}
	// The tool of the crashed process is gone from the new one.
	res := oldTool.Execute(ctx, &tools.Env{}, json.RawMessage(`{}`), nil)
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "extension b is not running" {
		t.Errorf("old tool = %+v, want an error saying b is not running", res)
	}
	if res := toolNamed(r.m, "new").Execute(ctx, &tools.Env{}, json.RawMessage(`{}`), nil); res.IsError || res.Content[0].Text != "ran on 2" {
		t.Errorf("new tool = %+v", res)
	}
}

// shutdownSlowly answers shutdown after a moment, recording when it
// answers, so the order of the answer and the kill shows.
func shutdownSlowly(p *fakeProc, method string, _ json.RawMessage) (any, error) {
	if method == "shutdown" {
		time.Sleep(50 * time.Millisecond)
		p.rig.record(fmt.Sprintf("%s#%d answered shutdown", p.name, p.n))
	}
	return struct{}{}, nil
}

// TestStopAndDisable checks the order in which a running extension is
// stopped, when it is turned off and when Rho stops: session_end, then
// shutdown, whose answer is awaited before the process is ended.
func TestStopAndDisable(t *testing.T) {
	ends := registers(ext.InitializeResult{Hooks: []string{ext.HookSessionEnd}})
	r := newRig(t, map[string]*fakeExt{
		"a": {init: ends, answer: shutdownSlowly},
		"b": {init: ends, answer: shutdownSlowly},
		"c": {init: ends, answer: shutdownSlowly},
	}, func(o *ext.Options) { o.Config.Extensions.Disabled = []string{"c"} })
	r.start()
	if err := r.m.SetEnabled(context.Background(), "a", false); err != nil {
		t.Fatal(err)
	}
	stopped := []string{"initialize", "hook/session_end", "shutdown", "answered shutdown", "kill"}
	equalLines(t, "a turned off", r.eventsOf("a", 1), stopped)
	r.m.Stop()
	equalLines(t, "b at stop", r.eventsOf("b", 1), stopped)
	// a was stopped already: only its process is ended again.
	equalLines(t, "a at stop", r.eventsOf("a", 1), append(slices.Clone(stopped), "kill"))
	if got := r.eventsOf("c", 1); len(got) != 0 {
		t.Errorf("the disabled extension got %q", got)
	}
}

// TestSetEnabledKeepsTheOtherChoices turns on the second of two disabled
// extensions: it runs in its place, and the first stays disabled across a
// reload.
func TestSetEnabledKeepsTheOtherChoices(t *testing.T) {
	r := newRig(t, map[string]*fakeExt{"a": {}, "b": {}}, func(o *ext.Options) {
		o.Config.Extensions.Disabled = []string{"a", "b"}
	})
	r.start()
	ctx := context.Background()
	if err := r.m.SetEnabled(ctx, "b", true); err != nil {
		t.Fatal(err)
	}
	equalLines(t, "after enabling b", r.statuses(), []string{"a/a: disabled", "b/b: running"})
	if err := r.m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	equalLines(t, "after a reload", r.statuses(), []string{"a/a: disabled", "b/b: running"})
	// Enabling a running extension changes nothing.
	if err := r.m.SetEnabled(ctx, "b", true); err != nil {
		t.Fatal(err)
	}
	if n := len(r.eventsOf("b", 3)); n != 0 {
		t.Error("enabling a running extension started another process")
	}
}

// TestWorkAfterPromptCountsAgainstTimeout lets a hook work, ask the user,
// and work again: only the time the prompt is open is not counted, so
// the hook still times out.
func TestWorkAfterPromptCountsAgainstTimeout(t *testing.T) {
	r := newRig(t, map[string]*fakeExt{"w": {
		init: registers(ext.InitializeResult{Hooks: []string{ext.HookAfterToolCall}}),
		answer: func(p *fakeProc, method string, _ json.RawMessage) (any, error) {
			if method != "hook/after_tool_call" {
				return struct{}{}, nil
			}
			time.Sleep(200 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var res ext.ConfirmResult
			if err := p.conn.Call(ctx, "ui/confirm", ext.ConfirmParams{Title: "ok?"}, &res); err != nil || !res.Confirmed {
				return nil, fmt.Errorf("confirm = %v, %w", res, err)
			}
			time.Sleep(150 * time.Millisecond)
			return struct{}{}, nil
		},
	}}, func(o *ext.Options) { o.UI = &fakeUI{confirm: true} })
	// after_tool_call gets this timeout, 300ms: less than the 350ms the
	// hook works, and the 150ms after the prompt are more than the 100ms
	// left of it.
	r.m.SetTimeout(300 * time.Millisecond)
	r.start()
	got := r.m.AfterToolCall(context.Background(), "read", nil, tools.Result{Content: []provider.Block{provider.Text("data")}})
	const want = "The tool ran, but its result was withheld: extension w failed in its after_tool_call hook: hook/after_tool_call: no reply within 300ms"
	if !got.IsError || len(got.Content) != 1 || got.Content[0].Text != want {
		t.Errorf("result = %+v, want %q", got, want)
	}
}

// TestPromptOutsideACallStaysOpen opens a prompt while Rho waits for no
// call: a hook call that ends meanwhile does not close it.
func TestPromptOutsideACallStaysOpen(t *testing.T) {
	opened := make(chan context.Context, 1)
	release := make(chan struct{})
	ui := &promptUI{confirm: func(ctx context.Context) (bool, error) {
		opened <- ctx
		select {
		case <-release:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}}
	r := newRig(t, map[string]*fakeExt{"u": {
		init: registers(ext.InitializeResult{Hooks: []string{ext.HookMessageEnd, ext.HookBeforeToolCall}}),
		answer: func(p *fakeProc, method string, _ json.RawMessage) (any, error) {
			if method == "hook/message_end" {
				go func() { _ = p.conn.Call(context.Background(), "ui/confirm", ext.ConfirmParams{Title: "later"}, nil) }()
			}
			return struct{}{}, nil
		},
	}}, func(o *ext.Options) { o.UI = ui })
	r.start()
	t.Cleanup(func() { close(release) })
	r.m.MessageEnd("e1", provider.UserText("hi"))
	var pctx context.Context
	select {
	case pctx = <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was not opened")
	}
	if _, reason := r.m.BeforeToolCall(context.Background(), "bash", json.RawMessage(`{}`)); reason != "" {
		t.Fatalf("blocked: %q", reason)
	}
	if err := pctx.Err(); err != nil {
		t.Errorf("the prompt was closed when an unrelated call ended: %v", context.Cause(pctx))
	}
}

// TestCommandTimeout checks that a command gets ten times the call
// timeout, and no more.
func TestCommandTimeout(t *testing.T) {
	r := newRig(t, map[string]*fakeExt{"c": {
		init: registers(ext.InitializeResult{Commands: []ext.CommandInfo{{Name: "slow"}}}),
		answer: func(_ *fakeProc, method string, _ json.RawMessage) (any, error) {
			if method == "command/run" {
				time.Sleep(time.Second)
			}
			return struct{}{}, nil
		},
	}}, nil)
	r.start()
	// Set after the start so a slow test machine does not time out
	// initialize.
	r.m.SetTimeout(20 * time.Millisecond)
	if err := r.m.RunCommand(context.Background(), "slow", ""); err == nil || err.Error() != "command/run: no reply within 200ms" {
		t.Errorf("slow command = %v, want a timeout after 200ms", err)
	}
	if err := r.m.RunCommand(context.Background(), "nope", ""); err == nil || err.Error() != "unknown command /nope" {
		t.Errorf("unknown command = %v", err)
	}
}

// TestDescribe checks the /extensions report.
func TestDescribe(t *testing.T) {
	if got := ext.NewManager(ext.Options{Config: config.Defaults()}).Describe(); got != "No extensions found. Put extensions in ~/.rho/extensions (global) or .rho/extensions (project)." {
		t.Errorf("without extensions: %q", got)
	}
	r := newRig(t, map[string]*fakeExt{
		"a": {init: func(p *fakeProc) (any, error) {
			_ = p.conn.Notify("log", ext.LogParams{Level: "info", Message: "ready"})
			return registers(ext.InitializeResult{
				Tools:    []ext.ToolInfo{{Name: "t1"}, {Name: "t2"}},
				Commands: []ext.CommandInfo{{Name: "c"}},
				Hooks:    []string{ext.HookBeforeToolCall, ext.HookTurnEnd},
			})(p)
		}},
		"b": {init: func(*fakeProc) (any, error) { return nil, errors.New("nope") }},
		"p": {project: true},
	}, func(o *ext.Options) { o.Config.Tools.Disabled = []string{"t2"} })
	r.start()
	want := strings.Join([]string{
		"a (exec, global) · running",
		"  " + filepath.Join(r.home, "extensions", "a"),
		"  tool: t1",
		"  tool: t2 (disabled in tools.disabled)",
		"  command: /c",
		"  hooks: before_tool_call, turn_end",
		"  log: [info] ready",
		"b (exec, global) · failed",
		"  " + filepath.Join(r.home, "extensions", "b"),
		"  error: initialize: nope",
		"p (exec, project) · not approved",
		"  " + filepath.Join(r.proj, ".rho", "extensions", "p"),
	}, "\n")
	if got := r.m.Describe(); got != want {
		t.Errorf("Describe:\n%s\nwant:\n%s", got, want)
	}
}

// TestHooksRunInTurn checks that each extension sees the changes of the
// one before it, that a hook changing only the system prompt keeps the
// messages, and that before_compaction takes the first summary that is
// not blank.
func TestHooksRunInTurn(t *testing.T) {
	var bSaw atomic.Value // the system prompt b's before_request got
	var bSummary atomic.Value
	bSummary.Store("from b")
	hooks := []string{ext.HookBeforeRequest, ext.HookBeforeCompaction}
	r := newRig(t, map[string]*fakeExt{
		"a": {init: registers(ext.InitializeResult{Hooks: hooks}), answer: func(_ *fakeProc, method string, _ json.RawMessage) (any, error) {
			switch method {
			case "hook/before_request":
				return ext.HookResult{System: "S2"}, nil
			case "hook/before_compaction":
				return ext.HookResult{Summary: "  \n"}, nil
			}
			return struct{}{}, nil
		}},
		"b": {init: registers(ext.InitializeResult{Hooks: hooks}), answer: func(_ *fakeProc, method string, params json.RawMessage) (any, error) {
			switch method {
			case "hook/before_request":
				var p ext.HookParams
				_ = json.Unmarshal(params, &p)
				bSaw.Store(p.System)
			case "hook/before_compaction":
				return ext.HookResult{Summary: bSummary.Load().(string)}, nil
			}
			return struct{}{}, nil
		}},
	}, nil)
	r.start()
	ctx := context.Background()
	sys, msgs, keep, err := r.m.BeforeRequest(ctx, "S1", []provider.Message{provider.UserText("q")}, []string{"read", "bash"}, false)
	if err != nil || sys != "S2" || keep != nil || len(msgs) != 1 || msgs[0].Role != provider.RoleUser || msgs[0].TextContent() != "q" {
		t.Errorf("BeforeRequest = %q, %+v, %v, %v; want S2, the message q, no tool change", sys, msgs, keep, err)
	}
	if got, _ := bSaw.Load().(string); got != "S2" {
		t.Errorf("b got system %q, want a's S2", got)
	}
	if s, err := r.m.BeforeCompaction(ctx, []provider.Message{provider.UserText("q")}); err != nil || s != "from b" {
		t.Errorf("summary = %q, %v; want b's, after a's blank one", s, err)
	}
	bSummary.Store("")
	if s, err := r.m.BeforeCompaction(ctx, []provider.Message{provider.UserText("q")}); err != nil || s != "" {
		t.Errorf("summary = %q, %v; want none", s, err)
	}
}

// TestHookAfterExtensionWithoutIt checks that an extension that did not
// register a hook does not keep a later one from being consulted.
func TestHookAfterExtensionWithoutIt(t *testing.T) {
	r := newRig(t, map[string]*fakeExt{
		"a": {},
		"b": {
			init: registers(ext.InitializeResult{Hooks: []string{ext.HookBeforeToolCall}}),
			answer: func(*fakeProc, string, json.RawMessage) (any, error) {
				return ext.HookResult{Block: "not here"}, nil
			},
		},
	}, nil)
	r.start()
	if _, reason := r.m.BeforeToolCall(context.Background(), "bash", json.RawMessage(`{}`)); reason != "not here (blocked by extension b)" {
		t.Errorf("reason = %q, want b's block", reason)
	}
}

// TestHashPathDirectory checks the hash a directory extension is approved
// by: any change to its files, or to their names, changes it, and .git
// does not count.
func TestHashPathDirectory(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hash := func() string {
		t.Helper()
		h, err := ext.HashPath(dir)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	write("main.py", "print(1)")
	write("lib/util.py", "x = 1")
	write(".git/HEAD", "ref: main")
	h1 := hash()
	if len(h1) != 64 {
		t.Fatalf("hash %q is not a SHA-256", h1)
	}
	write(".git/HEAD", "ref: other")
	if hash() != h1 {
		t.Error("a change under .git changed the hash")
	}
	write("lib/util.py", "x = 2")
	h2 := hash()
	if h2 == h1 {
		t.Error("a change in a subdirectory kept the hash")
	}
	if err := os.Rename(filepath.Join(dir, "lib", "util.py"), filepath.Join(dir, "lib", "other.py")); err != nil {
		t.Fatal(err)
	}
	if hash() == h2 {
		t.Error("renaming a file kept the hash")
	}
	if _, err := ext.HashPath(filepath.Join(dir, "missing")); err == nil {
		t.Error("hashing a missing path succeeded")
	}
}

// TestNameConflicts checks that a tool or command whose name is taken, by
// a built-in tool or an earlier extension, is dropped with a notice, and
// that commands are listed by name.
func TestNameConflicts(t *testing.T) {
	r := newRig(t, map[string]*fakeExt{
		"a": {
			init: registers(ext.InitializeResult{
				Tools:    []ext.ToolInfo{{Name: "read"}, {Name: "t"}},
				Commands: []ext.CommandInfo{{Name: "zeta"}, {Name: "c"}, {Name: "alpha"}},
			}),
			answer: func(*fakeProc, string, json.RawMessage) (any, error) {
				return ext.ToolResult{Content: []ext.ContentBlock{{Type: "text", Text: "from a"}}}, nil
			},
		},
		"b": {init: registers(ext.InitializeResult{
			Tools:    []ext.ToolInfo{{Name: "t"}, {Name: "u"}},
			Commands: []ext.CommandInfo{{Name: "c"}, {Name: "d"}},
		})},
	}, func(o *ext.Options) { o.Builtin = []string{"read", "bash"} })
	r.start()
	var names []string
	for _, tl := range r.m.Tools() {
		names = append(names, tl.Spec().Name)
	}
	equalLines(t, "tools", names, []string{"t", "u"})
	var cmds []string
	for _, c := range r.m.Commands() {
		cmds = append(cmds, c.Extension+":"+c.Name)
	}
	equalLines(t, "commands", cmds, []string{"a:alpha", "a:c", "b:d", "a:zeta"})
	equalLines(t, "notices", strings.Split(r.notices.all(), "\n"), []string{
		`warn: extension a: tool "read" already provided by built-in; ignored`,
		`warn: extension b: tool "t" already provided by a; ignored`,
		"warn: extension b: command /c already provided by a; ignored",
	})
	if res := toolNamed(r.m, "t").Execute(context.Background(), &tools.Env{}, json.RawMessage(`{}`), nil); res.Content[0].Text != "from a" {
		t.Errorf("t ran on %q, want a", res.Content[0].Text)
	}
}

// TestNotificationsDropWhenBehind keeps an extension from reading: the
// message_end notifications beyond its queue are dropped, which its log
// says, and the agent is not held up.
func TestNotificationsDropWhenBehind(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, map[string]*fakeExt{"s": {
		init: registers(ext.InitializeResult{Hooks: []string{ext.HookMessageEnd}}),
		answer: func(_ *fakeProc, method string, _ json.RawMessage) (any, error) {
			if method == "hook/message_end" {
				<-release // blocks the extension's read loop
			}
			return struct{}{}, nil
		},
	}}, nil)
	r.start()
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	for range 300 {
		r.m.MessageEnd("e1", provider.UserText("hi"))
	}
	if d := r.m.Describe(); !strings.Contains(d, "  log: hook/message_end: dropped, the extension is not keeping up") {
		t.Errorf("no drop in the log:\n%s", d)
	}
	unblock()
}

// TestToolCancelAndLargeOutput checks a tool call cancelled by the RPC
// client (the extension is told which call, the model who cancelled), a
// result larger than the default line buffer, and a call to an extension
// that was turned off.
func TestToolCancelAndLargeOutput(t *testing.T) {
	big := strings.Repeat("0123456789", 20000)
	executing := make(chan string, 1)
	cancelled := make(chan string, 1)
	r := newRig(t, map[string]*fakeExt{"t": {
		init: registers(ext.InitializeResult{Tools: []ext.ToolInfo{{Name: "wait"}, {Name: "dump"}}}),
		answer: func(_ *fakeProc, method string, params json.RawMessage) (any, error) {
			var p ext.ToolExecuteParams
			_ = json.Unmarshal(params, &p)
			switch {
			case method == "tool/cancel":
				cancelled <- p.CallID
			case method == "tool/execute" && p.Name == "dump":
				return ext.ToolResult{Content: []ext.ContentBlock{{Type: "text", Text: big}}}, nil
			case method == "tool/execute":
				executing <- p.CallID
				time.Sleep(100 * time.Millisecond)
				return ext.ToolResult{Content: []ext.ContentBlock{{Type: "text", Text: "too late"}}}, nil
			}
			return struct{}{}, nil
		},
	}}, nil)
	r.start()
	ctx, cancel := context.WithCancelCause(context.Background())
	executeID := make(chan string, 1)
	go func() {
		id := <-executing
		executeID <- id
		cancel(&events.Cancelled{By: events.ByRPCClient})
	}()
	wait, dump := toolNamed(r.m, "wait"), toolNamed(r.m, "dump")
	res := wait.Execute(ctx, &tools.Env{}, json.RawMessage(`{}`), nil)
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "Cancelled by the RPC client." {
		t.Errorf("cancelled call = %+v", res)
	}
	select {
	case id := <-cancelled:
		if want := <-executeID; id == "" || id != want {
			t.Errorf("tool/cancel for call %q, want %q", id, want)
		}
	case <-time.After(5 * time.Second):
		t.Error("the extension was not told the call was cancelled")
	}

	res = dump.Execute(context.Background(), &tools.Env{}, json.RawMessage(`{}`), nil)
	if res.IsError || len(res.Content) != 1 || res.Content[0].Text != big || res.Display == nil || res.Display.Text != big {
		t.Errorf("large result: error %v, %d blocks", res.IsError, len(res.Content))
	}

	if err := r.m.SetEnabled(context.Background(), "t", false); err != nil {
		t.Fatal(err)
	}
	res = dump.Execute(context.Background(), &tools.Env{}, json.RawMessage(`{}`), nil)
	if !res.IsError || res.Content[0].Text != "extension t is not running" {
		t.Errorf("call to a turned off extension = %+v", res)
	}
}

// TestDiscoverEntries checks which entries of the extension directories
// are extensions, and the warnings for broken manifests.
func TestDiscoverEntries(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	dir := filepath.Join(home, "extensions")
	files := map[string]string{
		".hidden.go":                  "package main",
		"_off.go":                     "package main",
		"notes.md":                    "# notes",
		"tool_test.go":                "package main",
		"ok.go":                       "package main",
		"empty/README.md":             "nothing to run",
		"_dir/x.go":                   "package main",
		"multi/a.go":                  "package main",
		"multi/b.go":                  "package main",
		"nocmd/" + ext.ManifestName:   `{"name": "x"}`,
		"badjson/" + ext.ManifestName: `{`,
		"rel/" + ext.ManifestName:     `{"command": "./bin/tool"}`,
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pdir := filepath.Join(proj, ".rho", "extensions")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "local.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := ext.NewManager(ext.Options{Paths: config.Paths{Home: home, ProjectDir: filepath.Join(proj, ".rho")}, Config: config.Defaults()})
	cands, warnings := m.Discover()
	var got []string
	for _, c := range cands {
		got = append(got, fmt.Sprintf("%s %s %s project=%v cmd=%q args=%q dir=%s", c.Name, c.Kind, c.Path, c.Project, c.Command, c.Args, c.Dir))
	}
	equalLines(t, "candidates", got, []string{
		fmt.Sprintf(`multi go %s project=false cmd="" args=[] dir=%s`, filepath.Join(dir, "multi"), filepath.Join(dir, "multi")),
		fmt.Sprintf(`ok go %s project=false cmd="" args=[] dir=%s`, filepath.Join(dir, "ok.go"), dir),
		fmt.Sprintf(`rel exec %s project=false cmd=%q args=[] dir=%s`, filepath.Join(dir, "rel"), filepath.Join(dir, "rel", "bin", "tool"), filepath.Join(dir, "rel")),
		fmt.Sprintf(`local go %s project=true cmd="" args=[] dir=%s`, filepath.Join(pdir, "local.go"), pdir),
	})
	if len(warnings) != 2 ||
		!strings.HasPrefix(warnings[0], filepath.Join(dir, "badjson")+": invalid "+ext.ManifestName+": ") ||
		warnings[1] != filepath.Join(dir, "nocmd")+": "+ext.ManifestName+": command is required" {
		t.Errorf("warnings = %q", warnings)
	}
}

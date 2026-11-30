package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/session"
	"github.com/NDari/rho/core/tools"
)

// approver answers approval requests with answer and counts them.
type approver struct {
	mu     sync.Mutex
	asked  []events.ApprovalRequest
	answer func(ctx context.Context, req events.ApprovalRequest) (events.ApprovalAnswer, error)
}

func (p *approver) Approve(ctx context.Context, req events.ApprovalRequest) (events.ApprovalAnswer, error) {
	p.mu.Lock()
	p.asked = append(p.asked, req)
	p.mu.Unlock()
	return p.answer(ctx, req)
}

func (p *approver) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.asked)
}

func answers(a string) func(context.Context, events.ApprovalRequest) (events.ApprovalAnswer, error) {
	return func(context.Context, events.ApprovalRequest) (events.ApprovalAnswer, error) {
		return events.ApprovalAnswer{Answer: a}, nil
	}
}

// deployTool is an extension-like tool that is not read-only.
type deployTool struct{}

func (deployTool) Spec() provider.ToolSpec {
	return provider.ToolSpec{Name: "deploy", Description: "deploy", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (deployTool) ReadOnly() bool { return false }
func (deployTool) Execute(context.Context, *tools.Env, json.RawMessage, func(string)) tools.Result {
	return tools.Result{Content: []provider.Block{provider.Text("deployed")}}
}

// newApprovalAgent returns an agent with approval mode and policy, asking
// ap (which may be nil), and the deploy tool besides the built-ins.
func newApprovalAgent(t *testing.T, mode, policy string, ap Approver, steps ...fake.Step) (*Agent, *recorder, string) {
	t.Helper()
	a, rec, dir := newTestAgent(t, fake.New("fake", steps...))
	cfg := a.Config()
	cfg.Approval.Mode = mode
	a.SetConfig(cfg)
	a.mu.Lock()
	a.approvalPolicy = policy
	a.mu.Unlock()
	if ap != nil {
		a.SetApprover(ap)
	}
	a.SetTools(append(tools.Builtins(), deployTool{}))
	return a, rec, dir
}

// toolResults returns the text and approval record of each tool result in
// the session, in order.
func toolResults(a *Agent) (texts, records []string) {
	for _, e := range a.Session().Entries() {
		if e.Type == session.TypeMessage && e.Message != nil && e.Message.Role == provider.RoleToolResult {
			var b strings.Builder
			for _, c := range e.Message.Content {
				for _, cc := range c.Content {
					b.WriteString(cc.Text)
				}
			}
			texts = append(texts, b.String())
			records = append(records, e.Approval)
		}
	}
	return texts, records
}

func call(name string, args any) fake.Step {
	return fake.Step{Calls: []fake.Call{{Name: name, Args: args}}}
}

// TestApprovalClasses checks which calls ask in each mode, and what is
// recorded when they do not.
func TestApprovalClasses(t *testing.T) {
	outside := t.TempDir()
	tests := []struct {
		name   string
		mode   string
		tool   string
		args   func(dir string) any
		asks   bool
		record string // when the call does not ask
	}{
		{"auto bash", config.ApprovalAuto, "bash", func(string) any { return map[string]string{"command": "true"} }, true, ""},
		{"auto read", config.ApprovalAuto, "read", func(string) any { return map[string]string{"path": "a.txt"} }, false, events.ApprovedPolicy},
		{"auto ls", config.ApprovalAuto, "ls", func(string) any { return map[string]string{} }, false, events.ApprovedPolicy},
		{"auto write inside", config.ApprovalAuto, "write", func(string) any { return map[string]string{"path": "new/b.txt", "content": "x"} }, false, events.ApprovedPolicy},
		{"auto edit inside", config.ApprovalAuto, "edit", func(string) any {
			return map[string]any{"path": "a.txt", "edits": []map[string]string{{"old_text": "hi", "new_text": "ho"}}}
		}, false, events.ApprovedPolicy},
		{"auto write outside", config.ApprovalAuto, "write", func(string) any { return map[string]string{"path": filepath.Join(outside, "b.txt"), "content": "x"} }, true, ""},
		{"auto write through a link out of the project", config.ApprovalAuto, "write", func(string) any { return map[string]string{"path": "out/c.txt", "content": "x"} }, true, ""},
		{"auto write with ..", config.ApprovalAuto, "write", func(dir string) any {
			return map[string]string{"path": filepath.Join("sub", "..", "..", filepath.Base(dir)+"-sibling", "d.txt"), "content": "x"}
		}, true, ""},
		{"auto extension tool", config.ApprovalAuto, "deploy", func(string) any { return map[string]string{} }, true, ""},
		{"strict read", config.ApprovalStrict, "read", func(string) any { return map[string]string{"path": "a.txt"} }, true, ""},
		{"strict write inside", config.ApprovalStrict, "write", func(string) any { return map[string]string{"path": "e.txt", "content": "x"} }, true, ""},
		{"strict bash", config.ApprovalStrict, "bash", func(string) any { return map[string]string{"command": "true"} }, true, ""},
		{"strict extension tool", config.ApprovalStrict, "deploy", func(string) any { return map[string]string{} }, true, ""},
		{"off bash", config.ApprovalOff, "bash", func(string) any { return map[string]string{"command": "true"} }, false, ""},
		{"off extension tool", config.ApprovalOff, "deploy", func(string) any { return map[string]string{} }, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ap := &approver{answer: answers(events.AnswerYes)}
			a, _, dir := newApprovalAgent(t, tt.mode, ApprovalAsk, ap)
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
				t.Fatal(err)
			}
			fp := a.providers.(providers)["fake"].(*fake.Provider)
			fp.Add(call(tt.tool, tt.args(dir)), fake.Step{Text: "done"})
			if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if got := ap.count() == 1; got != tt.asks {
				t.Fatalf("asked %d times, want asks=%v", ap.count(), tt.asks)
			}
			_, records := toolResults(a)
			want := tt.record
			if tt.asks {
				want = events.ApprovedUser
			}
			if len(records) != 1 || records[0] != want {
				t.Errorf("records = %q, want %q", records, want)
			}
		})
	}
}

func TestApprovalAnswers(t *testing.T) {
	bash := call("bash", map[string]string{"command": "echo ran"})
	t.Run("no ends the turn", func(t *testing.T) {
		ap := &approver{answer: answers(events.AnswerNo)}
		steps := []fake.Step{
			{Calls: []fake.Call{{ID: "a", Name: "bash", Args: map[string]string{"command": "echo one"}}, {ID: "b", Name: "bash", Args: map[string]string{"command": "echo two"}}}},
			{Text: "not reached"},
		}
		a, rec, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, steps...)
		if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
			t.Fatal(err)
		}
		texts, records := toolResults(a)
		if ap.count() != 1 || len(texts) != 2 || !strings.Contains(texts[0], "Declined by the user") || !strings.Contains(texts[1], "Skipped") {
			t.Fatalf("asked %d, results %q", ap.count(), texts)
		}
		if records[0] != events.Declined {
			t.Errorf("record = %q", records[0])
		}
		if n := len(a.providers.(providers)["fake"].(*fake.Provider).Requests); n != 1 {
			t.Errorf("%d requests, want 1: the turn should end after no", n)
		}
		var end events.ApprovalEnd
		for _, e := range rec.events {
			if ae, ok := e.(events.ApprovalEnd); ok {
				end = ae
			}
		}
		if end.Decision != events.Declined {
			t.Errorf("approval_end = %+v", end)
		}
	})
	t.Run("no with a reason goes on", func(t *testing.T) {
		ap := &approver{answer: func(context.Context, events.ApprovalRequest) (events.ApprovalAnswer, error) {
			return events.ApprovalAnswer{Answer: events.AnswerReason, Reason: "use make instead"}, nil
		}}
		a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, bash, fake.Step{Text: "ok"})
		if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
			t.Fatal(err)
		}
		texts, _ := toolResults(a)
		if len(texts) != 1 || !strings.Contains(texts[0], "use make instead") {
			t.Fatalf("results %q", texts)
		}
		if got := a.Session().BuildContext().Messages; got[len(got)-1].TextContent() != "ok" {
			t.Errorf("the turn did not go on: last message %q", got[len(got)-1].TextContent())
		}
	})
	t.Run("a dismissed prompt counts as no", func(t *testing.T) {
		ap := &approver{answer: func(context.Context, events.ApprovalRequest) (events.ApprovalAnswer, error) {
			return events.ApprovalAnswer{}, context.Canceled
		}}
		a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, bash, fake.Step{Text: "not reached"})
		if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if _, records := toolResults(a); len(records) != 1 || records[0] != events.Declined {
			t.Fatalf("records %q", records)
		}
	})
	t.Run("session grants last until the session changes", func(t *testing.T) {
		ap := &approver{answer: answers(events.AnswerSession)}
		a, _, dir := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, bash, bash, fake.Step{Text: "done"})
		if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if _, records := toolResults(a); ap.count() != 1 || len(records) != 2 || records[0] != events.ApprovedSession || records[1] != events.ApprovedSession {
			t.Fatalf("asked %d, records %q", ap.count(), records)
		}
		// An extension tool is not covered by a bash grant.
		fp := a.providers.(providers)["fake"].(*fake.Provider)
		fp.Add(call("deploy", map[string]string{}), fake.Step{Text: "done"})
		if err := a.Run(context.Background(), provider.UserText("deploy")); err != nil {
			t.Fatal(err)
		}
		if ap.count() != 2 {
			t.Fatalf("asked %d times, want the deploy tool asked too", ap.count())
		}
		if err := a.SetSession(session.New("", dir, "test")); err != nil {
			t.Fatal(err)
		}
		fp.Add(bash, fake.Step{Text: "done"})
		if err := a.Run(context.Background(), provider.UserText("again")); err != nil {
			t.Fatal(err)
		}
		if ap.count() != 3 {
			t.Errorf("asked %d times, want a new session to ask again", ap.count())
		}
	})
}

func TestApprovalWithoutAUser(t *testing.T) {
	bash := call("bash", map[string]string{"command": "echo ran"})
	tests := []struct {
		name   string
		policy string
		ap     *approver
		record string
		ran    bool
	}{
		{"allow runs everything", ApprovalAllow, &approver{answer: answers(events.AnswerNo)}, "", true},
		{"deny declines without asking", ApprovalDeny, &approver{answer: answers(events.AnswerYes)}, events.DeclinedHeadless, false},
		{"no approver declines", ApprovalAsk, nil, events.DeclinedHeadless, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ap Approver
			if tt.ap != nil {
				ap = tt.ap
			}
			a, _, _ := newApprovalAgent(t, config.ApprovalAuto, tt.policy, ap, bash, fake.Step{Text: "done"})
			if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if tt.ap != nil && tt.ap.count() != 0 {
				t.Errorf("asked %d times, want none", tt.ap.count())
			}
			texts, records := toolResults(a)
			if len(texts) != 1 || records[0] != tt.record || strings.Contains(texts[0], "ran") != tt.ran {
				t.Fatalf("results %q, records %q", texts, records)
			}
		})
	}
}

// TestApprovalPreview checks that an edit's prompt shows the diff it would
// make, and one that would fail says why, without changing the file.
func TestApprovalPreview(t *testing.T) {
	outside := t.TempDir()
	file := filepath.Join(outside, "a.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var seen []events.ApprovalRequest
	ap := &approver{answer: func(_ context.Context, req events.ApprovalRequest) (events.ApprovalAnswer, error) {
		if data, _ := os.ReadFile(file); string(data) != "one\ntwo\n" {
			t.Errorf("the file changed before the answer: %q", data)
		}
		seen = append(seen, req)
		return events.ApprovalAnswer{Answer: events.AnswerReason, Reason: "no"}, nil
	}}
	a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap,
		call("edit", map[string]any{"path": file, "edits": []map[string]string{{"old_text": "two", "new_text": "2"}}}),
		call("edit", map[string]any{"path": file, "edits": []map[string]string{{"old_text": "three", "new_text": "3"}}}),
		fake.Step{Text: "done"},
	)
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("asked %d times", len(seen))
	}
	if d := seen[0].Display; d == nil || d.Diff == nil || d.Diff.Added != 1 || d.Diff.Removed != 1 || seen[0].PreviewError != "" {
		t.Errorf("first prompt: display %+v, error %q", d, seen[0].PreviewError)
	}
	if seen[1].Display != nil || !strings.Contains(seen[1].PreviewError, "old_text not found") {
		t.Errorf("second prompt: display %+v, error %q", seen[1].Display, seen[1].PreviewError)
	}
}

func TestApprovalAllowTools(t *testing.T) {
	ap := &approver{answer: answers(events.AnswerNo)}
	a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, call("deploy", map[string]string{}), fake.Step{Text: "done"})
	cfg := a.Config()
	cfg.Approval.AllowTools = []string{"deploy"}
	a.SetConfig(cfg)
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if texts, records := toolResults(a); ap.count() != 0 || records[0] != events.ApprovedConfig || texts[0] != "deployed" {
		t.Fatalf("asked %d, results %q, records %q", ap.count(), texts, records)
	}
}

// TestSteeringAnswersAnApprovalPrompt checks that a message sent while a
// prompt is open closes it, the call does not run, and the message goes
// to the model.
func TestSteeringAnswersAnApprovalPrompt(t *testing.T) {
	var a *Agent
	ap := &approver{answer: func(ctx context.Context, _ events.ApprovalRequest) (events.ApprovalAnswer, error) {
		go func() { _ = a.Steer("use the tests instead") }()
		<-ctx.Done()
		return events.ApprovalAnswer{}, ctx.Err()
	}}
	saw := false
	a, _, _ = newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap,
		call("bash", map[string]string{"command": "echo ran"}),
		fake.Step{Text: "ok", Check: func(r provider.Request) {
			last := r.Messages[len(r.Messages)-1]
			saw = last.Role == provider.RoleUser && strings.Contains(last.TextContent(), "use the tests instead")
		}},
	)
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	texts, records := toolResults(a)
	if len(texts) != 1 || !strings.Contains(texts[0], "sent a message") || records[0] != events.Declined {
		t.Fatalf("results %q, records %q", texts, records)
	}
	if !saw {
		t.Error("the steering message did not reach the model")
	}
}

func TestCancelDuringApproval(t *testing.T) {
	ap := &approver{}
	var a *Agent
	ap.answer = func(ctx context.Context, _ events.ApprovalRequest) (events.ApprovalAnswer, error) {
		go a.Cancel()
		<-ctx.Done()
		return events.ApprovalAnswer{}, ctx.Err()
	}
	a, _, _ = newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, call("bash", map[string]string{"command": "echo ran"}))
	_ = a.Run(context.Background(), provider.UserText("go"))
	texts, _ := toolResults(a)
	if len(texts) != 1 || !strings.Contains(texts[0], "Cancelled") {
		t.Fatalf("results %q", texts)
	}
}

// launchTool is a second extension-like tool, for grants that must not
// carry over from deployTool.
type launchTool struct{ deployTool }

func (launchTool) Spec() provider.ToolSpec {
	return provider.ToolSpec{Name: "launch", Description: "launch", Parameters: json.RawMessage(`{"type":"object"}`)}
}

// TestSessionGrantScope checks what "yes for the session" covers: the
// class of a built-in call (a write outside the project covers edits
// outside it too), but only the one extension tool.
func TestSessionGrantScope(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "o.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edit := call("edit", map[string]any{"path": filepath.Join(outside, "o.txt"), "edits": []map[string]string{{"old_text": "hi", "new_text": "ho"}}})
	tests := []struct {
		name          string
		first, second fake.Step
		asked         int
	}{
		{"write grant covers an edit outside", call("write", map[string]string{"path": filepath.Join(outside, "n.txt"), "content": "x"}), edit, 1},
		{"extension grant covers that tool", call("deploy", map[string]string{}), call("deploy", map[string]string{}), 1},
		{"extension grant does not cover another tool", call("deploy", map[string]string{}), call("launch", map[string]string{}), 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ap := &approver{answer: answers(events.AnswerSession)}
			a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap, tt.first, tt.second, fake.Step{Text: "done"})
			a.SetTools(append(a.Tools(), launchTool{}))
			if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if ap.count() != tt.asked {
				t.Errorf("asked %d times, want %d", ap.count(), tt.asked)
			}
			if _, records := toolResults(a); len(records) != 2 || records[0] != events.ApprovedSession || records[1] != events.ApprovedSession {
				t.Errorf("records = %q, want both %q", records, events.ApprovedSession)
			}
		})
	}
}

// TestApprovalRequestFields checks what the user is shown for each kind
// of call: the class, the resolved path or the command.
func TestApprovalRequestFields(t *testing.T) {
	outside := t.TempDir()
	tests := []struct {
		name string
		call func(dir string) fake.Step
		want func(dir string) events.ApprovalRequest
	}{
		{"read", func(string) fake.Step { return call("read", map[string]string{"path": "a.txt"}) }, func(dir string) events.ApprovalRequest {
			return events.ApprovalRequest{Tool: "read", Class: events.ClassRead, Path: filepath.Join(dir, "a.txt")}
		}},
		{"ls without a path", func(string) fake.Step { return call("ls", map[string]string{}) }, func(string) events.ApprovalRequest {
			return events.ApprovalRequest{Tool: "ls", Class: events.ClassRead}
		}},
		{"bash", func(string) fake.Step { return call("bash", map[string]string{"command": "echo hi"}) }, func(string) events.ApprovalRequest {
			return events.ApprovalRequest{Tool: "bash", Class: events.ClassBash, Command: "echo hi"}
		}},
		{"write outside", func(string) fake.Step {
			return call("write", map[string]string{"path": filepath.Join(outside, "b.txt"), "content": "x"})
		}, func(string) events.ApprovalRequest {
			return events.ApprovalRequest{Tool: "write", Class: events.ClassEditOutside, Path: filepath.Join(outside, "b.txt")}
		}},
		{"extension tool", func(string) fake.Step { return call("deploy", map[string]string{}) }, func(string) events.ApprovalRequest {
			return events.ApprovalRequest{Tool: "deploy", Class: events.ClassOther}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ap := &approver{answer: answers(events.AnswerYes)}
			a, _, dir := newApprovalAgent(t, config.ApprovalStrict, ApprovalAsk, ap)
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			fp := a.providers.(providers)["fake"].(*fake.Provider)
			fp.Add(tt.call(dir), fake.Step{Text: "done"})
			if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if ap.count() != 1 {
				t.Fatalf("asked %d times, want 1", ap.count())
			}
			got, want := ap.asked[0], tt.want(dir)
			if got.Tool != want.Tool || got.Class != want.Class || got.Path != want.Path || got.Command != want.Command || got.ID != "call_a" {
				t.Errorf("request = id %q tool %q class %q path %q command %q, want id %q tool %q class %q path %q command %q",
					got.ID, got.Tool, got.Class, got.Path, got.Command, "call_a", want.Tool, want.Class, want.Path, want.Command)
			}
		})
	}
}

// TestProjectRootThroughALink checks that a project opened through a
// symbolic link (as with a linked home directory) still counts its own
// files as inside.
func TestProjectRootThroughALink(t *testing.T) {
	ap := &approver{answer: answers(events.AnswerYes)}
	a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap,
		call("write", map[string]string{"path": "inside.txt", "content": "x"}), fake.Step{Text: "done"})
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a.paths.Cwd, a.paths.ProjectRoot = link, link
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if ap.count() != 0 {
		t.Errorf("asked %d times about a write inside the linked project", ap.count())
	}
	if _, records := toolResults(a); len(records) != 1 || records[0] != events.ApprovedPolicy {
		t.Errorf("records = %q, want %q", records, events.ApprovedPolicy)
	}
	if data, err := os.ReadFile(filepath.Join(real, "inside.txt")); err != nil || string(data) != "x" {
		t.Errorf("inside.txt = %q, %v", data, err)
	}
}

// TestDeclineWithAMessageGoesOn checks that when the user declines a call
// and ends the turn but has also sent a message, the message goes to the
// model.
func TestDeclineWithAMessageGoesOn(t *testing.T) {
	ap := &approver{answer: answers(events.AnswerNo)}
	a, _, _ := newApprovalAgent(t, config.ApprovalAuto, ApprovalAsk, ap,
		call("bash", map[string]string{"command": "echo ran"}), fake.Step{Text: "ok"})
	var once sync.Once
	a.SetHooks(testHooks{toolEnd: func(string, json.RawMessage, tools.Result) {
		once.Do(func() {
			if err := a.Steer("use make instead"); err != nil {
				t.Errorf("steer: %v", err)
			}
		})
	}})
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	fp := a.providers.(providers)["fake"].(*fake.Provider)
	if len(fp.Requests) != 2 {
		t.Fatalf("%d requests, want 2", len(fp.Requests))
	}
	if last := fp.Requests[1].Messages[len(fp.Requests[1].Messages)-1]; last.TextContent() != "use make instead" {
		t.Errorf("last message sent = %q, want the user's message", last.TextContent())
	}
	if texts, _ := toolResults(a); len(texts) != 1 || texts[0] != "Declined by the user, who ended the turn." {
		t.Errorf("results = %q", texts)
	}
}

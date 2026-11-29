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

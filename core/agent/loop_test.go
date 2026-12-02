package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/tools"
)

// waitFor polls until the recorder has an event of type typ.
func waitFor(t *testing.T, rec *recorder, typ string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(rec.types(), typ) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s event within 5s: %v", typ, rec.types())
		}
		time.Sleep(time.Millisecond)
	}
}

// pathTexts is the text of every message on the current path.
func pathTexts(a *Agent) []string {
	var out []string
	for _, m := range a.Session().BuildContext().Messages {
		out = append(out, m.TextContent())
	}
	return out
}

// notices returns the text of every notice event.
func notices(rec *recorder) []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []string
	for _, e := range rec.events {
		if n, ok := e.(events.Notice); ok {
			out = append(out, n.Text)
		}
	}
	return out
}

// TestMessageQueuedDuringFinalAnswerIsSent checks that a steering message
// or follow-up sent while the model writes an answer without tool calls
// goes to the model in the same turn, and that the queue shown to the
// user is emptied once it is sent.
func TestMessageQueuedDuringFinalAnswerIsSent(t *testing.T) {
	for _, tt := range []struct {
		name  string
		queue func(a *Agent, text string) error
	}{
		{"steer", (*Agent).Steer},
		{"follow-up", (*Agent).FollowUp},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var (
				a   *Agent
				rec *recorder
			)
			fp := fake.New("fake",
				fake.Step{Text: "first answer", Check: func(provider.Request) {
					if err := tt.queue(a, "one more thing"); err != nil {
						t.Errorf("queue: %v", err)
					}
				}},
				// By the time the message is sent, the queue shown to the
				// user is empty again.
				fake.Step{Text: "second answer", Check: func(provider.Request) {
					var last *events.Queue
					rec.mu.Lock()
					for _, e := range rec.events {
						if q, ok := e.(events.Queue); ok {
							last = &q
						}
					}
					rec.mu.Unlock()
					if last == nil || len(last.Steering) != 0 || len(last.FollowUps) != 0 {
						t.Errorf("last queue event = %+v, want an empty queue once the message is sent", last)
					}
				}},
			)
			a, rec, _ = newTestAgent(t, fp)
			if err := a.Run(context.Background(), provider.UserText("q")); err != nil {
				t.Fatal(err)
			}
			want := []string{"q", "first answer", "one more thing", "second answer"}
			if got := pathTexts(a); !slices.Equal(got, want) {
				t.Errorf("conversation = %q, want %q", got, want)
			}
		})
	}
}

func TestQueueNeedsARunningTurn(t *testing.T) {
	a, _, _ := newTestAgent(t, fake.New("fake"))
	if err := a.Steer("x"); err == nil {
		t.Error("Steer on an idle agent should fail")
	}
	if err := a.FollowUp("x"); err == nil {
		t.Error("FollowUp on an idle agent should fail")
	}
	if q := a.TakeQueue(); len(q) != 0 {
		t.Errorf("queue = %q, want empty", q)
	}
}

// TestRetriesGiveUp checks that a transient error is retried
// config.MaxRetries times (2 in newTestAgent) and then ends the turn.
func TestRetriesGiveUp(t *testing.T) {
	busy := &provider.Error{Kind: provider.ErrTransient, StatusCode: 503, Message: "busy"}
	fp := fake.New("fake", fake.Step{Err: busy}, fake.Step{Err: busy}, fake.Step{Err: busy}, fake.Step{Text: "too late"})
	a, rec, _ := newTestAgent(t, fp)
	fastRetries(a)
	err := a.Run(context.Background(), provider.UserText("hi"))
	if provider.KindOf(err) != provider.ErrTransient || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("err = %v, want the transient error", err)
	}
	if len(fp.Requests) != 3 {
		t.Errorf("%d requests, want 3 (the first and 2 retries)", len(fp.Requests))
	}
	var attempts []int
	rec.mu.Lock()
	for _, e := range rec.events {
		if r, ok := e.(events.Retry); ok {
			attempts = append(attempts, r.Attempt)
			if r.Max != 2 {
				t.Errorf("retry event max = %d, want 2", r.Max)
			}
		}
	}
	rec.mu.Unlock()
	if !slices.Equal(attempts, []int{1, 2}) {
		t.Errorf("retry attempts = %v, want [1 2]", attempts)
	}
}

// quickTool is a concurrent read-only tool that returns at once.
type quickTool struct{}

func (quickTool) Spec() provider.ToolSpec {
	return provider.ToolSpec{Name: "quick", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (quickTool) ReadOnly() bool   { return true }
func (quickTool) Concurrent() bool { return true }
func (quickTool) Execute(context.Context, *tools.Env, json.RawMessage, func(string)) tools.Result {
	return tools.Result{Content: []provider.Block{provider.Text("ok")}}
}

// TestParallelBatchesAreCapped checks that at most maxParallelTools
// concurrent calls run together. All calls of a batch start before any of
// its results is saved, so the batches show in the event order.
func TestParallelBatchesAreCapped(t *testing.T) {
	var calls []fake.Call
	for i := range 10 {
		calls = append(calls, fake.Call{ID: string(rune('a' + i)), Name: "quick"})
	}
	fp := fake.New("fake", fake.Step{Calls: calls}, fake.Step{Text: "done"})
	a, rec, _ := newTestAgent(t, fp)
	a.SetTools(append(tools.Builtins(), quickTool{}))
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	var batches []int
	started := 0
	rec.mu.Lock()
	for _, e := range rec.events {
		switch e := e.(type) {
		case events.ToolStart:
			started++
		case events.MessageEnd:
			if e.Message.Role == provider.RoleToolResult && started > 0 {
				batches = append(batches, started)
				started = 0
			}
		}
	}
	rec.mu.Unlock()
	if !slices.Equal(batches, []int{8, 2}) {
		t.Errorf("batches = %v, want [8 2]", batches)
	}
}

// TestCallsAfterCancelAreNotRun checks that once a turn is cancelled
// during a tool call, the calls after it do not run and get a cancelled
// result, so every call still has its result.
func TestCallsAfterCancelAreNotRun(t *testing.T) {
	fp := fake.New("fake", fake.Step{Calls: []fake.Call{
		{ID: "1", Name: "bash", Args: map[string]string{"command": "sleep 5"}},
		{ID: "2", Name: "write", Args: map[string]string{"path": "later.txt", "content": "x"}},
	}})
	a, rec, dir := newTestAgent(t, fp)
	if err := a.Prompt(provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, rec, "tool_start")
	a.Cancel()
	a.Wait()
	if _, err := os.Stat(filepath.Join(dir, "later.txt")); !os.IsNotExist(err) {
		t.Errorf("the call after the cancel ran: stat err = %v", err)
	}
	msgs := a.Session().BuildContext().Messages
	last := msgs[len(msgs)-1]
	if last.Role != provider.RoleToolResult || len(last.Content) != 1 {
		t.Fatalf("last message = %+v, want the second call's result", last)
	}
	if b := last.Content[0]; b.CallID != "2" || !b.IsError || len(b.Content) != 1 || b.Content[0].Text != "Cancelled by the user." {
		t.Errorf("second call's result = %+v, want the error %q", b, "Cancelled by the user.")
	}
}

// loweredLimitAgent is set up as in TestCutOffAtLoweredLimitCompactsAndRetries:
// after the first turn, the context is below the compaction trigger but too
// full for the model's whole output limit, and compaction would make room.
func loweredLimitAgent(t *testing.T, fp *fake.Provider) (*Agent, *recorder) {
	t.Helper()
	a, rec, _ := newTestAgent(t, fp)
	cfg := a.Config()
	cfg.Models[0].ContextWindow = 40000
	cfg.Models[0].MaxOutput = 30000
	a.SetConfig(cfg)
	if err := a.Run(context.Background(), provider.UserText("one")); err != nil {
		t.Fatal(err)
	}
	return a, rec
}

func TestCompleteAnswerAtLoweredLimitIsKept(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Text: strings.Repeat("x", 80000)},
		fake.Step{Text: "complete"},
	)
	a, rec := loweredLimitAgent(t, fp)
	if err := a.Run(context.Background(), provider.UserText("two")); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(rec.types(), "compaction_start") {
		t.Error("compacted after an answer that was not cut off")
	}
	if len(fp.Requests) != 2 {
		t.Errorf("%d requests, want 2", len(fp.Requests))
	}
	if got := pathTexts(a); got[len(got)-1] != "complete" {
		t.Errorf("last message = %q, want %q", got[len(got)-1], "complete")
	}
	if a.LastTurn().CutOff {
		t.Error("LastTurn().CutOff set for a complete answer")
	}
}

// TestCutOffKeptWhenCompactionFails checks that a response cut off at a
// lowered limit is kept, with the cut-off warning, when the compaction
// meant to make room for it fails.
func TestCutOffKeptWhenCompactionFails(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Text: strings.Repeat("x", 80000)},
		fake.Step{Text: "partial", Stop: provider.StopMaxTokens},
		fake.Step{Err: &provider.Error{Kind: provider.ErrAuth, StatusCode: 401, Message: "bad key"}}, // compaction
	)
	a, rec := loweredLimitAgent(t, fp)
	if err := a.Run(context.Background(), provider.UserText("two")); err != nil {
		t.Fatal(err)
	}
	if cv := a.Session().BuildContext(); cv.Compaction != nil {
		t.Errorf("compaction entry %+v after a failed compaction", cv.Compaction)
	}
	if got := pathTexts(a); got[len(got)-1] != "partial" {
		t.Errorf("last message = %q, want the cut-off response", got[len(got)-1])
	}
	if !a.LastTurn().CutOff {
		t.Error("LastTurn().CutOff not set")
	}
	if !slices.ContainsFunc(notices(rec), func(s string) bool {
		return strings.HasPrefix(s, "the response was cut off at the output token limit (")
	}) {
		t.Errorf("no cut-off warning in %q", notices(rec))
	}
}

// TestOverflowCompactionFailureEndsTurn checks that when the compaction
// after a context overflow fails, the turn ends with the overflow error.
func TestOverflowCompactionFailureEndsTurn(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Text: "first"},
		fake.Step{Err: &provider.Error{Kind: provider.ErrContextOverflow, StatusCode: 400, Message: "context length exceeded"}},
		fake.Step{Err: &provider.Error{Kind: provider.ErrAuth, StatusCode: 401, Message: "bad key"}}, // compaction
	)
	a, _, _ := newTestAgent(t, fp)
	ctx := context.Background()
	if err := a.Run(ctx, provider.UserText("one")); err != nil {
		t.Fatal(err)
	}
	err := a.Run(ctx, provider.UserText("two"))
	if provider.KindOf(err) != provider.ErrContextOverflow {
		t.Fatalf("err = %v, want the context overflow", err)
	}
	if len(fp.Requests) != 3 {
		t.Errorf("%d requests, want 3", len(fp.Requests))
	}
	if a.Session().BuildContext().Compaction != nil {
		t.Error("compaction entry after a failed compaction")
	}
}

// TestFailedAutoCompactionWarnsAndContinues checks that a failed
// automatic compaction is reported and the turn goes on uncompacted.
func TestFailedAutoCompactionWarnsAndContinues(t *testing.T) {
	fp := fake.New("fake",
		// About 2000 tokens, then the failing compaction request.
		fake.Step{Text: strings.Repeat("x", 8000)},
		fake.Step{Err: &provider.Error{Kind: provider.ErrAuth, StatusCode: 401, Message: "bad key"}},
		fake.Step{Text: "answer"},
	)
	a, rec, _ := newTestAgent(t, fp)
	// The usable window is half of 4000, so the second turn starts over
	// it and compacts first.
	cfg := a.Config()
	cfg.Models[0].ContextWindow = 4000
	a.SetConfig(cfg)
	ctx := context.Background()
	for _, p := range []string{"one", "two"} {
		if err := a.Run(ctx, provider.UserText(p)); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if got := pathTexts(a); got[len(got)-1] != "answer" {
		t.Errorf("last message = %q, want %q", got[len(got)-1], "answer")
	}
	if a.Session().BuildContext().Compaction != nil {
		t.Error("compaction entry after a failed compaction")
	}
	if !slices.ContainsFunc(notices(rec), func(s string) bool {
		return strings.HasPrefix(s, "automatic compaction failed: ") && strings.Contains(s, "bad key")
	}) {
		t.Errorf("no compaction failure warning in %q", notices(rec))
	}
}

func TestCancelKeepsStreamedThinking(t *testing.T) {
	fp := fake.New("fake", fake.Step{Thinking: "pondering", Text: "partial", Wait: true})
	a, rec, _ := newTestAgent(t, fp)
	if err := a.Prompt(provider.UserText("hi")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, rec, "text_delta")
	a.Cancel()
	a.Wait()
	msgs := a.Session().BuildContext().Messages
	last := msgs[len(msgs)-1]
	if last.Role != provider.RoleAssistant || last.Meta.StopReason != provider.StopCancelled || len(last.Content) != 2 {
		t.Fatalf("saved message = %+v, want the thinking and text", last)
	}
	if b := last.Content[0]; b.Type != provider.BlockThinking || b.Text != "pondering" {
		t.Errorf("first block = %+v, want the thinking", b)
	}
	if b := last.Content[1]; b.Type != provider.BlockText || b.Text != "partial" {
		t.Errorf("second block = %+v, want the text", b)
	}
}

// TestAsideAddsReadOnlyBuiltins checks that a side conversation offers the
// read-only tools of the main set plus the read-only built-ins it lacks,
// unless tools.disabled turns them off.
func TestAsideAddsReadOnlyBuiltins(t *testing.T) {
	tests := []struct {
		name     string
		main     []string
		disabled []string
		want     []string
	}{
		{"main offers none", []string{"write", "edit", "bash"}, nil, []string{"read", "grep", "find", "ls"}},
		{"main offers one", []string{"grep", "write"}, nil, []string{"grep", "read", "find", "ls"}},
		{"disabled built-in left out", []string{"bash"}, []string{"grep"}, []string{"read", "find", "ls"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _, _ := newTestAgent(t, fake.New("fake"))
			cfg := a.Config()
			cfg.Tools.Disabled = tt.disabled
			a.SetConfig(cfg)
			a.SetTools(filterTools(tools.Builtins(), tt.main))
			if err := a.StartAside(); err != nil {
				t.Fatal(err)
			}
			if got := a.ActiveTools(); !slices.Equal(got, tt.want) {
				t.Errorf("aside tools = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestBeforeRequestTokensInOutputLimit checks the exact output limit when
// a before_request hook adds or removes messages. Here the context is
// estimated: 1500 tokens for the system prompt and tools plus each
// message's characters / 4 + 4. What the hook adds counts as estimated
// too; what it removes lowers the total but not the estimated part.
func TestBeforeRequestTokensInOutputLimit(t *testing.T) {
	big := strings.Repeat("x", 40000) // 10004 tokens as a message
	tests := []struct {
		name   string
		prompt string
		hook   func([]provider.Message) []provider.Message
		want   int
	}{
		// tokens = estimated = 1504 + 10004 = 11508; margin 11508/2 = 5754:
		// 30000 - 11508 - 5754.
		{"hook adds a message", "hi", func(msgs []provider.Message) []provider.Message {
			return append(msgs, provider.UserText(big))
		}, 12738},
		// tokens = 1500 + 10004 - 10000 = 1504; estimated stays 11504, so
		// the margin is 5752: 30000 - 1504 - 5752.
		{"hook replaces a large message", big, func([]provider.Message) []provider.Message {
			return []provider.Message{provider.UserText("hi")}
		}, 22744},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var limit int
			fp := fake.New("fake", fake.Step{Text: "ok", Check: func(r provider.Request) { limit = r.MaxTokens }})
			a, _, _ := newTestAgent(t, fp)
			m := a.Model()
			m.MaxOutput, m.ContextWindow = 30000, 30000
			a.mu.Lock()
			a.model = m
			a.mu.Unlock()
			a.SetHooks(testHooks{request: func(system string, msgs []provider.Message) (string, []provider.Message) {
				return system, tt.hook(msgs)
			}})
			if err := a.Run(context.Background(), provider.UserText(tt.prompt)); err != nil {
				t.Fatal(err)
			}
			if limit != tt.want {
				t.Errorf("output limit = %d, want %d", limit, tt.want)
			}
		})
	}
}

// noteTool is a tool whose description can change, as an extension's can
// when it restarts.
type noteTool struct{ desc string }

func (n noteTool) Spec() provider.ToolSpec {
	return provider.ToolSpec{Name: "note", Description: n.desc, Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (noteTool) ReadOnly() bool { return true }
func (noteTool) Execute(context.Context, *tools.Env, json.RawMessage, func(string)) tools.Result {
	return tools.Result{}
}

// TestSetToolsRebuildsPromptOnlyWhenToolsChange checks that the same
// tools set again keep the system prompt (and so the prompt cache), and a
// changed description rebuilds it, rereading AGENTS.md too.
func TestSetToolsRebuildsPromptOnlyWhenToolsChange(t *testing.T) {
	var systems []string
	check := func(r provider.Request) { systems = append(systems, r.System) }
	fp := fake.New("fake", fake.Step{Text: "a", Check: check}, fake.Step{Text: "b", Check: check}, fake.Step{Text: "c", Check: check})
	a, _, dir := newTestAgent(t, fp)
	agents := filepath.Join(dir, "AGENTS.md")
	write := func(s string) {
		if err := os.WriteFile(agents, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("rule one\n")
	ctx := context.Background()
	a.SetTools([]tools.Tool{noteTool{"Takes notes. More text."}})
	if err := a.Run(ctx, provider.UserText("1")); err != nil {
		t.Fatal(err)
	}
	write("rule two\n")
	a.SetTools([]tools.Tool{noteTool{"Takes notes. More text."}})
	if err := a.Run(ctx, provider.UserText("2")); err != nil {
		t.Fatal(err)
	}
	a.SetTools([]tools.Tool{noteTool{"Writes notes. More text."}})
	if err := a.Run(ctx, provider.UserText("3")); err != nil {
		t.Fatal(err)
	}
	if len(systems) != 3 {
		t.Fatalf("%d requests, want 3", len(systems))
	}
	if systems[1] != systems[0] {
		t.Error("setting the same tools again rebuilt the system prompt")
	}
	if !strings.Contains(systems[2], "- note: Writes notes.") || !strings.Contains(systems[2], "rule two") {
		t.Errorf("system prompt after a description change lacks the new description or AGENTS.md:\n%s", systems[2])
	}
}

// TestBeforeToolCallWithoutArgsKeepsThem checks that a before_tool_call
// hook that returns no arguments leaves the call's own arguments alone.
func TestBeforeToolCallWithoutArgsKeepsThem(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Calls: []fake.Call{{Name: "write", Args: map[string]string{"path": "a.txt", "content": "hi\n"}}}},
		fake.Step{Text: "done"},
	)
	a, _, dir := newTestAgent(t, fp)
	a.SetHooks(testHooks{before: func(string, json.RawMessage) (json.RawMessage, string) { return nil, "" }})
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(data) != "hi\n" {
		t.Errorf("a.txt = %q, %v; want the call's own content", data, err)
	}
}

// TestToolDisplaySaved checks that a tool result's display data (the diff
// of a write) is saved with the result, for frontends that rebuild the
// transcript from the session, and that a result without any saves none.
func TestToolDisplaySaved(t *testing.T) {
	fp := fake.New("fake",
		fake.Step{Calls: []fake.Call{
			{ID: "w", Name: "write", Args: map[string]string{"path": "a.txt", "content": "hi\n"}},
			{ID: "q", Name: "quick"},
		}},
		fake.Step{Text: "done"},
	)
	a, _, _ := newTestAgent(t, fp)
	a.SetTools(append(tools.Builtins(), quickTool{}))
	if err := a.Run(context.Background(), provider.UserText("go")); err != nil {
		t.Fatal(err)
	}
	displays := map[string][]byte{}
	for _, e := range a.Session().Entries() {
		if e.Message != nil && e.Message.Role == provider.RoleToolResult {
			displays[e.Message.Content[0].CallID] = e.Display
		}
	}
	var d events.Display
	if err := json.Unmarshal(displays["w"], &d); err != nil || d.Kind != "diff" || d.Path != "a.txt" || d.Diff == nil {
		t.Errorf("write display = %s (%v), want a diff of a.txt", displays["w"], err)
	}
	if len(displays["q"]) != 0 {
		t.Errorf("display saved for a result without one: %s", displays["q"])
	}
}

// TestQueuedAttachments checks that what is attached to queued messages
// is sent after their joined text, in one user message, that the queue
// event counts it, and that TakeQueued returns it.
func TestQueuedAttachments(t *testing.T) {
	att := func(s string) []provider.Block { return []provider.Block{provider.Text(s)} }
	var (
		a   *Agent
		rec *recorder
	)
	fp := fake.New("fake",
		fake.Step{Text: "first", Check: func(provider.Request) {
			if err := a.SteerWith("look", att("<one>")); err != nil {
				t.Errorf("steer: %v", err)
			}
			if err := a.SteerWith("", att("<two>")); err != nil {
				t.Errorf("steer: %v", err)
			}
		}},
		fake.Step{Text: "second", Check: func(r provider.Request) {
			last := r.Messages[len(r.Messages)-1]
			var got []string
			for _, b := range last.Content {
				got = append(got, b.Text)
			}
			if want := []string{"look", "<one>", "<two>"}; !slices.Equal(got, want) {
				t.Errorf("sent %q, want %q", got, want)
			}
		}},
	)
	a, rec, _ = newTestAgent(t, fp)
	if err := a.Run(context.Background(), provider.UserText("q")); err != nil {
		t.Fatal(err)
	}
	var labels []string
	rec.mu.Lock()
	for _, e := range rec.events {
		if q, ok := e.(events.Queue); ok && len(q.Steering) > 0 {
			labels = q.Steering
		}
	}
	rec.mu.Unlock()
	if want := []string{"look (+1 attached)", "(1 attached)"}; !slices.Equal(labels, want) {
		t.Errorf("queue labels = %q, want %q", labels, want)
	}

	// Attachments alone make a message without a text block.
	fp2 := fake.New("fake",
		fake.Step{Text: "first", Check: func(provider.Request) {
			if err := a.FollowUpWith("", att("<only>")); err != nil {
				t.Errorf("follow-up: %v", err)
			}
		}},
		fake.Step{Text: "second", Check: func(r provider.Request) {
			last := r.Messages[len(r.Messages)-1]
			if len(last.Content) != 1 || last.Content[0].Text != "<only>" {
				t.Errorf("sent %+v", last.Content)
			}
		}},
	)
	a, _, _ = newTestAgent(t, fp2)
	if err := a.Run(context.Background(), provider.UserText("q")); err != nil {
		t.Fatal(err)
	}
}

func TestTakeQueued(t *testing.T) {
	var a *Agent
	var got []Queued
	fp := fake.New("fake", fake.Step{Text: "answer", Check: func(provider.Request) {
		_ = a.SteerWith("s", []provider.Block{provider.Text("<x>")})
		_ = a.FollowUp("f")
		got = a.TakeQueued()
	}})
	a, _, _ = newTestAgent(t, fp)
	if err := a.Run(context.Background(), provider.UserText("q")); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "s" || len(got[0].Attach) != 1 || got[1].Text != "f" {
		t.Errorf("TakeQueued = %+v", got)
	}
	if left := a.TakeQueue(); len(left) != 0 {
		t.Errorf("queue not emptied: %q", left)
	}
}

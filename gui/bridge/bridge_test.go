package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// fakeHost records what the bridge sends to the frontend.
type fakeHost struct {
	mu        sync.Mutex
	events    []map[string]any
	uiReqs    chan UIRequest
	uiCloses  chan UIClose
	clipboard string
	title     string
	folder    string
	updates   []string
	// batches counts the event batches sent, opened the files opened.
	batches int
	opened  []string
	// noClipboard makes SetClipboard fail.
	noClipboard bool
}

func newFakeHost() *fakeHost {
	return &fakeHost{uiReqs: make(chan UIRequest, 4), uiCloses: make(chan UIClose, 4)}
}

func (h *fakeHost) Emit(name string, data any) {
	switch name {
	case EventBatch:
		h.mu.Lock()
		defer h.mu.Unlock()
		h.batches++
		for _, raw := range data.([]json.RawMessage) {
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				panic(err)
			}
			h.events = append(h.events, m)
		}
	case EventUIRequest:
		h.uiReqs <- data.(UIRequest)
	case EventUIClose:
		h.uiCloses <- data.(UIClose)
	case EventUpdate:
		h.mu.Lock()
		h.updates = append(h.updates, data.(string))
		h.mu.Unlock()
	}
}

func (h *fakeHost) SetClipboard(text string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noClipboard {
		return false
	}
	h.clipboard = text
	return true
}

func (h *fakeHost) SetTitle(title string) {
	h.mu.Lock()
	h.title = title
	h.mu.Unlock()
}

func (h *fakeHost) ChooseFolder(title, dir string) (string, error) { return h.folder, nil }

func (h *fakeHost) OpenFile(path string) error {
	h.mu.Lock()
	h.opened = append(h.opened, path)
	h.mu.Unlock()
	return nil
}

// waitFor waits until an event of type typ arrived and returns all events.
func (h *fakeHost) waitFor(t *testing.T, typ string) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		for _, e := range h.events {
			if e["type"] == typ {
				out := append([]map[string]any(nil), h.events...)
				h.mu.Unlock()
				return out
			}
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no %s event", typ)
	return nil
}

// waitUntil waits until the events that arrived satisfy cond and returns
// them.
func (h *fakeHost) waitUntil(t *testing.T, what string, cond func([]map[string]any) bool) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		evs := slices.Clone(h.events)
		h.mu.Unlock()
		if cond(evs) {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no %s", what)
	return nil
}

// testOpener opens projects with the fake provider answering steps.
func testOpener(steps ...fake.Step) Opener {
	return func(dir string, first bool) (*app.App, error) {
		a, err := app.New(app.Options{Cwd: dir, Model: "openai/test-model", NoExtensions: true})
		if err != nil {
			return nil, err
		}
		a.Registry.Set("openai", fake.New("openai", steps...))
		return a, nil
	}
}

func newTestBridge(t *testing.T, steps ...fake.Step) (*Bridge, *fakeHost) {
	t.Helper()
	t.Setenv("RHO_HOME", t.TempDir())
	h := newFakeHost()
	b := New(h, testOpener(steps...), t.TempDir())
	t.Cleanup(b.close)
	if info := b.Startup(); info.Error != "" {
		t.Fatal(info.Error)
	}
	return b, h
}

func TestSendStreamsEventsAndTranscript(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Thinking: "plan", Text: "hello there"})
	if err := b.Send("hi", false); err != nil {
		t.Fatal(err)
	}
	evs := h.waitFor(t, "turn_end")
	var types []string
	for _, e := range evs {
		types = append(types, e["type"].(string))
	}
	for _, want := range []string{"turn_start", "message_start", "text_delta", "message_end"} {
		found := false
		for _, typ := range types {
			found = found || typ == want
		}
		if !found {
			t.Errorf("missing %s event in %v", want, types)
		}
	}

	tr := b.Transcript()
	if len(tr.Items) != 2 || tr.Items[0].Text != "hi" || tr.Items[1].Text != "hello there" || tr.Items[1].Thinking != "plan" {
		t.Fatalf("transcript = %+v", tr.Items)
	}
	if s := b.State(); s.Busy || s.Model != "openai/test-model" || s.Extensions {
		t.Errorf("state = %+v", s)
	}

	ok, err := b.Copy(false)
	if err != nil || !ok || h.clipboard != "hello there" {
		t.Errorf("Copy = %v, %v; clipboard %q", ok, err, h.clipboard)
	}
}

func TestSessionsAndBranching(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Text: "one"}, fake.Step{Text: "two"})
	for _, text := range []string{"first", "second"} {
		h.mu.Lock()
		h.events = nil
		h.mu.Unlock()
		if err := b.Send(text, false); err != nil {
			t.Fatal(err)
		}
		h.waitFor(t, "turn_end")
		b.core().Agent.Wait()
	}

	targets := b.RewindTargets()
	if len(targets) != 2 || targets[0].Text != "second" {
		t.Fatalf("rewind targets = %+v", targets)
	}
	text, err := b.Rewind(targets[0].ID)
	if err != nil || text != "second" {
		t.Fatalf("Rewind = %q, %v", text, err)
	}
	if n := len(b.Transcript().Items); n != 2 {
		t.Errorf("transcript after rewind has %d items, want 2", n)
	}

	path, err := b.Fork(b.ForkTargets()[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.State().SessionPath != path {
		t.Errorf("session path = %q, want the fork %q", b.State().SessionPath, path)
	}
	list, err := b.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("sessions = %+v", list)
	}
	// Only the open session (the fork) is marked current.
	var current []string
	for _, s := range list {
		if s.Current {
			current = append(current, s.Path)
		}
	}
	if !slices.Equal(current, []string{path}) {
		t.Errorf("current sessions = %q, want only %q", current, path)
	}
	if err := b.Label("", "here"); err != nil {
		t.Fatal(err)
	}
	if tree := b.Tree(); len(tree) == 0 || tree[len(tree)-1].Label != "here" {
		t.Errorf("tree = %+v", tree)
	}
}

func TestExtensionPrompts(t *testing.T) {
	b, h := newTestBridge(t)
	ui := extUI{b}

	tests := []struct {
		name    string
		ask     func() (string, error)
		value   string
		ok      bool
		want    string
		wantErr error
	}{
		{"confirm yes", func() (string, error) {
			ok, err := ui.Confirm(context.Background(), "Trust?", "a project extension")
			if ok {
				return "yes", err
			}
			return "no", err
		}, "", true, "yes", nil},
		{"select", func() (string, error) { return ui.Select(context.Background(), "Pick", []string{"a", "b"}) }, "b", true, "b", nil},
		{"confirm dismissed", func() (string, error) {
			ok, err := ui.Confirm(context.Background(), "Trust?", "a project extension")
			if ok {
				return "yes", err
			}
			return "no", err
		}, "", false, "no", nil},
		{"select dismissed", func() (string, error) { return ui.Select(context.Background(), "Pick", []string{"a", "b"}) }, "", false, "", ErrDismissed},
		{"input", func() (string, error) { return ui.Input(context.Background(), "Name", "type") }, "rho", true, "rho", nil},
		{"input dismissed", func() (string, error) { return ui.Input(context.Background(), "Name", "type") }, "", false, "", ErrDismissed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			type result struct {
				v   string
				err error
			}
			done := make(chan result, 1)
			go func() {
				v, err := tc.ask()
				done <- result{v, err}
			}()
			req := <-h.uiReqs
			b.Respond(req.ID, tc.value, tc.ok)
			r := <-done
			if r.v != tc.want || !errors.Is(r.err, tc.wantErr) {
				t.Errorf("got %q, %v; want %q, %v", r.v, r.err, tc.want, tc.wantErr)
			}
		})
	}

	// A withdrawn prompt is closed in the frontend, with the reason.
	ctx, cancel := context.WithCancelCause(context.Background())
	var id int64
	go func() {
		id = (<-h.uiReqs).ID
		cancel(&events.Cancelled{By: "extension guard"})
	}()
	if _, err := ui.Confirm(ctx, "t", "m"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled prompt error = %v", err)
	}
	if c := <-h.uiCloses; c.ID != id || c.Reason != "cancelled by extension guard" {
		t.Errorf("close = %+v, want id %d and the reason", c, id)
	}
}

func TestThemes(t *testing.T) {
	b, _ := newTestBridge(t)
	th := b.Themes()
	if th.Theme != "system" || th.Dark != "gruvbox-dark" || th.Light != "github-light" || len(th.Themes) != 17 {
		t.Fatalf("themes = %+v", th)
	}
	for _, info := range th.Themes {
		if info.Name == "nord" && (!info.Dark || info.Vars["bg"] != "#2e3440" || info.Vars["hl-keyword"] == "") {
			t.Errorf("nord = %+v", info)
		}
	}
	if _, err := b.SetSetting("theme", "light"); err == nil {
		t.Error("the old name light was accepted")
	}
	res, err := b.SetSetting("theme", "nord")
	if err != nil {
		t.Fatal(err)
	}
	if res != (SettingResult{Saved: true, Value: "nord"}) {
		t.Errorf("SetSetting = %+v", res)
	}
	if got := b.Themes().Theme; got != "nord" {
		t.Errorf("theme = %q, want nord", got)
	}
}

func TestStartupErrorAndRetry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	cfg := filepath.Join(home, "config.jsonc")
	if err := os.WriteFile(cfg, []byte(`{"not": valid`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newFakeHost()
	dir := t.TempDir()
	b := New(h, testOpener(), dir)
	t.Cleanup(b.close)

	info := b.Startup()
	if info.Error == "" || info.Dir != dir || info.ConfigPath != cfg {
		t.Fatalf("startup = %+v", info)
	}
	// The frontend still calls Ready on the start-up screen.
	b.Ready()
	if err := b.Retry(); err == nil {
		t.Fatal("Retry succeeded with a broken config")
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := b.Retry(); err != nil {
		t.Fatal(err)
	}
	if info := b.Startup(); info.Error != "" {
		t.Errorf("startup after retry = %+v", info)
	}
	if b.State().Cwd != dir || h.title != WindowTitle(dir) {
		t.Errorf("cwd %q, title %q", b.State().Cwd, h.title)
	}
}

func TestOpenAndFiles(t *testing.T) {
	b, h := newTestBridge(t)
	first := b.State().SessionPath

	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "README.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.folder = other
	dir, err := b.ChooseFolder()
	if err != nil || dir != other {
		t.Fatalf("ChooseFolder = %q, %v", dir, err)
	}
	if err := b.Open(filepath.Join(other, "README.md")); err == nil {
		t.Error("Open accepted a file")
	}
	if err := b.Open(dir); err != nil {
		t.Fatal(err)
	}
	s := b.State()
	if s.Cwd != other || s.SessionPath == first || h.title != WindowTitle(other) {
		t.Errorf("after Open: state %+v, title %q", s, h.title)
	}
	if got := b.Files("RE"); len(got) != 1 || got[0] != "README.md" {
		t.Errorf("Files = %q", got)
	}
}

// lastEvent returns the last event of type typ in evs.
func lastEvent(t *testing.T, evs []map[string]any, typ string) map[string]any {
	t.Helper()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i]["type"] == typ {
			return evs[i]
		}
	}
	t.Fatalf("no %s event in %v", typ, evs)
	return nil
}

// strs turns a decoded JSON array into strings.
func strs(v any) []string {
	out := []string{}
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestNoEmptyBatches(t *testing.T) {
	b, h := newTestBridge(t)
	// Several flush intervals pass with nothing to send.
	b.flush()
	b.close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.batches != 0 || len(h.events) != 0 {
		t.Errorf("sent %d batches (%v) with no events", h.batches, h.events)
	}
}

func TestSteerFollowUpAndCancel(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Wait: true})
	if err := b.Send("start", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_start")
	if !b.State().Busy {
		t.Fatal("not busy during the turn")
	}
	if err := b.Send("later", true); err != nil {
		t.Fatal(err)
	}
	if err := b.Send("now", false); err != nil {
		t.Fatal(err)
	}
	// Each queued message sends the whole queue again.
	evs := h.waitUntil(t, "queue with both messages", func(evs []map[string]any) bool {
		n := 0
		for _, e := range evs {
			if e["type"] == "queue" {
				n++
			}
		}
		return n == 2
	})
	q := lastEvent(t, evs, "queue")
	if got := strs(q["steering"]); !slices.Equal(got, []string{"now"}) {
		t.Errorf("steering = %q, want [now]", got)
	}
	if got := strs(q["follow_ups"]); !slices.Equal(got, []string{"later"}) {
		t.Errorf("follow-ups = %q, want [later]", got)
	}
	// Steering messages come first.
	if got := b.TakeQueue(); !slices.Equal(got, []string{"now", "later"}) {
		t.Errorf("TakeQueue = %q", got)
	}
	b.Cancel()
	end := lastEvent(t, h.waitFor(t, "turn_end"), "turn_end")
	if end["reason"] != "cancelled" || end["cancelled_by"] != events.ByUser {
		t.Errorf("turn_end = %v", end)
	}
}

func TestCloseCancelsTheTurn(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Wait: true})
	if err := b.Send("start", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_start")
	done := make(chan struct{})
	go func() {
		b.close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not stop the running turn")
	}
	// The events of the shutdown are delivered before forwarding stops.
	h.mu.Lock()
	evs := slices.Clone(h.events)
	h.mu.Unlock()
	end := lastEvent(t, evs, "turn_end")
	if end["reason"] != "cancelled" || end["cancelled_by"] != events.ByShutdown {
		t.Errorf("turn_end = %v", end)
	}
}

func TestOpenWhileBusy(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Wait: true})
	first := b.State().Cwd
	if err := b.Send("start", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_start")
	if err := b.Open(t.TempDir()); err == nil || err.Error() != "the agent is working; cancel it first" {
		t.Errorf("Open while busy: %v", err)
	}
	b.Cancel()
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	if got := b.State().Cwd; got != first {
		t.Errorf("cwd = %q, want %q", got, first)
	}
}

func TestOpenDismissesPromptsAndKeepsProjectOnFailure(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	h := newFakeHost()
	first := t.TempDir()
	bad := t.TempDir()
	open := testOpener()
	b := New(h, func(dir string, isFirst bool) (*app.App, error) {
		if dir == bad {
			return nil, errors.New("cannot open")
		}
		return open(dir, isFirst)
	}, first)
	t.Cleanup(b.close)

	// A project that fails to open leaves the open one as it was.
	if err := b.Open(bad); err == nil || err.Error() != "cannot open" {
		t.Errorf("Open(bad) = %v", err)
	}
	if got := b.State().Cwd; got != first {
		t.Errorf("cwd after a failed Open = %q", got)
	}

	// Switching projects answers the old project's open prompts as
	// dismissed, so its extensions don't wait for ever.
	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		ok, err := extUI{b}.Confirm(context.Background(), "Trust?", "m")
		done <- result{ok, err}
	}()
	<-h.uiReqs
	if err := b.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.ok || r.err != nil {
			t.Errorf("dismissed prompt = %v, %v", r.ok, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was not dismissed")
	}
}

func TestSelectWithoutOptions(t *testing.T) {
	b, h := newTestBridge(t)
	_, err := extUI{b}.Select(context.Background(), "Pick", nil)
	if err == nil || err.Error() != `select "Pick": no options` {
		t.Errorf("Select(nil) = %v", err)
	}
	select {
	case r := <-h.uiReqs:
		t.Errorf("a prompt without options was shown: %+v", r)
	default:
	}
}

func TestApprovePrompt(t *testing.T) {
	b, h := newTestBridge(t)
	req := events.ApprovalRequest{ID: "c1", Tool: "bash", Class: events.ClassBash, Command: "ls -l"}
	tests := []struct {
		name  string
		value string
		ok    bool
		want  events.ApprovalAnswer
	}{
		{"yes", events.AnswerYes, true, events.ApprovalAnswer{Answer: events.AnswerYes}},
		{"for the session", events.AnswerSession, true, events.ApprovalAnswer{Answer: events.AnswerSession}},
		{"no", events.AnswerNo, true, events.ApprovalAnswer{Answer: events.AnswerNo}},
		{"with a reason", "reason:use git status instead", true, events.ApprovalAnswer{Answer: events.AnswerReason, Reason: "use git status instead"}},
		{"dismissed", events.AnswerYes, false, events.ApprovalAnswer{Answer: events.AnswerNo}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			type result struct {
				ans events.ApprovalAnswer
				err error
			}
			done := make(chan result, 1)
			go func() {
				ans, err := extUI{b}.Approve(context.Background(), req)
				done <- result{ans, err}
			}()
			r := <-h.uiReqs
			if r.Kind != "approve" || r.Title != "Run this command?" || r.Message != "ls -l" ||
				r.Session != "Yes, and every command this session (any command at all)" ||
				r.Approval == nil || r.Approval.ID != "c1" || r.Approval.Command != "ls -l" {
				t.Errorf("request = %+v", r)
			}
			b.Respond(r.ID, tc.value, tc.ok)
			got := <-done
			if got.err != nil || got.ans != tc.want {
				t.Errorf("answer = %+v, %v; want %+v", got.ans, got.err, tc.want)
			}
		})
	}
}

func TestCloseReason(t *testing.T) {
	bare, cancelBare := context.WithCancel(context.Background())
	cancelBare()
	by, cancelBy := context.WithCancelCause(context.Background())
	cancelBy(&events.Cancelled{By: "extension guard"})
	other, cancelOther := context.WithCancelCause(context.Background())
	cancelOther(errors.New("the window closed"))
	expired, cancelExpired := context.WithTimeout(context.Background(), -time.Second)
	defer cancelExpired()
	tests := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"bare cancel", bare, "no longer needed"},
		{"cancelled by", by, "cancelled by extension guard"},
		{"other cause", other, "the window closed"},
		{"deadline", expired, "context deadline exceeded"},
	}
	for _, tc := range tests {
		if got := closeReason(tc.ctx); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReadyAsksForApprovalInTheWindow(t *testing.T) {
	b, h := newTestBridge(t,
		fake.Step{Calls: []fake.Call{{ID: "c1", Name: "bash", Args: map[string]any{"command": "echo hi"}}}},
		fake.Step{Text: "done"})
	b.Ready()
	if err := b.Send("run it", false); err != nil {
		t.Fatal(err)
	}
	var r UIRequest
	select {
	case r = <-h.uiReqs:
	case <-time.After(5 * time.Second):
		t.Fatal("the bash call was not offered for approval")
	}
	if r.Kind != "approve" || r.Message != "echo hi" {
		t.Errorf("request = %+v", r)
	}
	// Queued events are delivered before the prompt, so the frontend
	// already has the approval request it shows.
	h.mu.Lock()
	before := slices.Clone(h.events)
	h.mu.Unlock()
	if req := lastEvent(t, before, "approval_request"); req["command"] != "echo hi" {
		t.Errorf("approval_request = %v", req)
	}
	b.Respond(r.ID, events.AnswerYes, true)
	evs := h.waitFor(t, "turn_end")
	if end := lastEvent(t, evs, "approval_end"); end["decision"] != events.ApprovedUser {
		t.Errorf("approval_end = %v", end)
	}
	if end := lastEvent(t, evs, "turn_end"); end["reason"] != "done" {
		t.Errorf("turn_end = %v", end)
	}
}

func TestForkTargets(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Text: "one"})
	if got := b.ForkTargets(); len(got) != 0 {
		t.Errorf("fresh session: %+v", got)
	}
	const current = "Current position (everything so far)"
	// A model change is a position that is not a message.
	if err := b.SetModel("openai/test-model"); err != nil {
		t.Fatal(err)
	}
	leaf := b.core().Agent.Session().Leaf()
	if got := b.ForkTargets(); len(got) != 1 || got[0].ID != leaf || got[0].Text != current {
		t.Errorf("after a model change: %+v", got)
	}

	if err := b.Send("first", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	// At the answer, the answer itself is the first target.
	got := b.ForkTargets()
	if len(got) != 2 || got[0].ID != b.core().Agent.Session().Leaf() ||
		got[0].Role != "assistant" || got[0].Text != "one" || got[1].Role != "user" || got[1].Text != "first" {
		t.Errorf("after a turn: %+v", got)
	}
	if err := b.SetModel("openai/test-model"); err != nil {
		t.Fatal(err)
	}
	got = b.ForkTargets()
	if len(got) != 3 || got[0].ID != b.core().Agent.Session().Leaf() || got[0].Text != current || got[1].Text != "one" || got[2].Text != "first" {
		t.Errorf("after a turn and a model change: %+v", got)
	}
}

func TestNothingToCopyOrLabel(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Text: "answer"})
	if ok, err := b.Copy(false); ok || err != nil {
		t.Errorf("Copy on an empty session = %v, %v", ok, err)
	}
	if err := b.Label("", "here"); err == nil || err.Error() != "nothing to label yet" {
		t.Errorf("Label on an empty session: %v", err)
	}
	if err := b.Send("hi", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	h.mu.Lock()
	h.noClipboard = true
	h.mu.Unlock()
	if ok, err := b.Copy(true); ok || err == nil || err.Error() != "could not use the clipboard" {
		t.Errorf("Copy without a clipboard = %v, %v", ok, err)
	}
}

func TestNewSessionAndResume(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Text: "answer"})
	if err := b.Send("hi", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	first := b.State().SessionPath

	if err := b.NewSession(); err != nil {
		t.Fatal(err)
	}
	if s := b.State(); s.SessionPath == first || len(b.Transcript().Items) != 0 {
		t.Errorf("after NewSession: path %q, transcript %+v", s.SessionPath, b.Transcript().Items)
	}
	second := b.State().SessionPath

	if err := b.Resume(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("Resume opened a missing file")
	}
	if got := b.State().SessionPath; got != second {
		t.Errorf("a failed Resume switched to %q", got)
	}
	if err := b.Resume(first); err != nil {
		t.Fatal(err)
	}
	items := b.Transcript().Items
	if b.State().SessionPath != first || len(items) != 2 || items[0].Text != "hi" || items[1].Text != "answer" {
		t.Errorf("after Resume: path %q, transcript %+v", b.State().SessionPath, items)
	}
}

// TestClear checks that Clear empties the conversation in the same session
// file, and reports when there is nothing to clear.
func TestClear(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Text: "answer"})
	if ok, err := b.Clear(); ok || err != nil {
		t.Errorf("Clear on an empty conversation = %v, %v", ok, err)
	}
	if err := b.Send("hi", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	path := b.State().SessionPath
	if ok, err := b.Clear(); !ok || err != nil {
		t.Fatalf("Clear = %v, %v", ok, err)
	}
	if s := b.State(); s.SessionPath != path || len(b.Transcript().Items) != 0 || len(b.Tree()) == 0 {
		t.Errorf("after Clear: path %q (was %q), transcript %+v, tree %+v", s.SessionPath, path, b.Transcript().Items, b.Tree())
	}
}

// newConfiguredBridge is newTestBridge with a global config file and
// files under RHO_HOME (path relative to it: content).
func newConfiguredBridge(t *testing.T, files map[string]string, steps ...fake.Step) (*Bridge, *fakeHost) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	writeFiles(t, home, files)
	h := newFakeHost()
	b := New(h, testOpener(steps...), t.TempDir())
	t.Cleanup(b.close)
	if info := b.Startup(); info.Error != "" {
		t.Fatal(info.Error)
	}
	return b, h
}

func TestThemeSettingsNamingNoTheme(t *testing.T) {
	b, _ := newConfiguredBridge(t, map[string]string{
		"config.jsonc": `{"theme_dark": "nope"}`,
	})
	th := b.Themes()
	// theme_light is not set, so it gets its default without a warning.
	want := []string{`unknown theme "nope"; using gruvbox-dark`}
	if th.Theme != "system" || th.Dark != "gruvbox-dark" || th.Light != "github-light" || !slices.Equal(th.Warnings, want) {
		t.Errorf("themes = %q %q %q, warnings %q", th.Theme, th.Dark, th.Light, th.Warnings)
	}
}

func TestUnknownThemeWarns(t *testing.T) {
	b, _ := newConfiguredBridge(t, map[string]string{
		"config.jsonc": `{"theme": "missing"}`,
	})
	th := b.Themes()
	want := []string{`unknown theme "missing"; using system`}
	if th.Theme != "system" || !slices.Equal(th.Warnings, want) {
		t.Errorf("theme %q, warnings %q", th.Theme, th.Warnings)
	}
}

func TestModels(t *testing.T) {
	b, _ := newConfiguredBridge(t, map[string]string{
		"config.jsonc": `{"providers": {"local": {"base_url": "http://localhost:9931/v1", "models": [
			{"id": "small", "context_window": 8192},
			{"id": "large", "context_window": 131072}
		]}}}`,
	})
	want := []ModelInfo{{ID: "small", Provider: "local", ContextWindow: 8192}, {ID: "large", Provider: "local", ContextWindow: 131072}}
	if got := b.Models(); !slices.Equal(got, want) {
		t.Errorf("Models = %+v", got)
	}
}

func TestTemplateCommands(t *testing.T) {
	var sent []string
	check := func(r provider.Request) {
		m := r.Messages[len(r.Messages)-1]
		sent = append(sent, m.TextContent())
	}
	b, h := newConfiguredBridge(t, map[string]string{
		"prompts/zulu.md":  "---\ndescription: Last one\n---\nReview $1 carefully.\n",
		"prompts/alpha.md": "Explain $ARGS.\n",
	}, fake.Step{Text: "ok", Check: check})

	want := []Command{
		{Name: "alpha", Description: "Explain $ARGS.", Source: "template"},
		{Name: "zulu", Description: "Last one", Source: "template"},
	}
	if got := b.Commands(); !slices.Equal(got, want) {
		t.Errorf("Commands = %+v", got)
	}
	if ok, err := b.RunCommand(context.Background(), "nope", "", false); ok || err != nil {
		t.Errorf("unknown command = %v, %v", ok, err)
	}
	ok, err := b.RunCommand(context.Background(), "zulu", "main.go other", false)
	if !ok || err != nil {
		t.Fatalf("RunCommand = %v, %v", ok, err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	if !slices.Equal(sent, []string{"Review main.go carefully.\n"}) {
		t.Errorf("sent %q", sent)
	}
}

func TestReload(t *testing.T) {
	b, h := newTestBridge(t)
	if got := b.Commands(); len(got) != 0 {
		t.Fatalf("commands before = %+v", got)
	}
	dir := filepath.Join(b.core().Paths.Home, "prompts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fix.md"), []byte("Fix it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(dir, "broken.md")
	if err := os.WriteFile(broken, []byte("---\n: [\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := b.Commands(); len(got) != 1 || got[0].Name != "fix" {
		t.Errorf("commands after Reload = %+v", got)
	}
	evs := h.waitUntil(t, "two notices", func(evs []map[string]any) bool { return len(noticesOf(evs)) >= 2 })
	got := noticesOf(evs)
	if len(got) != 2 || got[0][0] != "warn" || !strings.HasPrefix(got[0][1], broken+": ") ||
		got[1] != [2]string{"info", "reloaded skills, prompt templates and context files"} {
		t.Errorf("notices = %q", got)
	}
}

// noticesOf returns the level and text of the notice events in evs.
func noticesOf(evs []map[string]any) [][2]string {
	var out [][2]string
	for _, e := range evs {
		if e["type"] == "notice" {
			out = append(out, [2]string{e["level"].(string), e["text"].(string)})
		}
	}
	return out
}

func TestRetryWhenOpen(t *testing.T) {
	opened := 0
	t.Setenv("RHO_HOME", t.TempDir())
	open := testOpener()
	b := New(newFakeHost(), func(dir string, first bool) (*app.App, error) {
		opened++
		return open(dir, first)
	}, t.TempDir())
	t.Cleanup(b.close)
	a := b.core()
	if err := b.Retry(); err != nil {
		t.Fatal(err)
	}
	if opened != 1 || b.core() != a {
		t.Errorf("Retry with a project open opened it again (%d opens)", opened)
	}
}

func TestOpenConfig(t *testing.T) {
	b, h := newTestBridge(t)
	cfg := b.Startup().ConfigPath
	if err := b.OpenConfig(); err == nil || err.Error() != cfg+" does not exist" {
		t.Errorf("OpenConfig without a file: %v", err)
	}
	if err := os.WriteFile(cfg, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.OpenConfig(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.opened, []string{cfg}) {
		t.Errorf("opened %q", h.opened)
	}
}

func TestContext(t *testing.T) {
	b, h := newConfiguredBridge(t, map[string]string{
		"skills/notes/SKILL.md": "---\nname: notes\ndescription: Keeps notes\n---\nWrite notes.\n",
	}, fake.Step{Text: "answer"})
	if err := b.Send("hi", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	b.core().Agent.Wait()
	info, err := b.Context()
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.core().Agent.ContextReport()
	if err != nil {
		t.Fatal(err)
	}
	if info.Messages != 2 || info.Tools != len(b.core().Agent.Tools()) || info.Tools == 0 ||
		info.ToolTokens != r.ToolTokens || info.MessageTokens != r.MessageTokens || info.Total != r.Total ||
		info.Window != r.Window || info.Compacted || len(info.Parts) != len(r.Parts) {
		t.Errorf("context = %+v, report %+v", info, r)
	}
	for i, p := range r.Parts {
		if info.Parts[i] != (ContextPart{Name: p.Name, Path: p.Path, Tokens: p.Tokens}) {
			t.Errorf("part %d = %+v, want %+v", i, info.Parts[i], p)
		}
	}
	if !slices.Contains(info.Skills, "notes") {
		t.Errorf("skills = %q", info.Skills)
	}
}

// writeFiles writes files (path relative to dir: content) under dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExpandTemplate(t *testing.T) {
	b, _ := newTestBridge(t)
	dir := filepath.Join(b.core().Paths.Cwd, ".rho", "prompts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "review.md"), []byte("Review $1 for bugs."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if text, ok := b.ExpandTemplate("review", "a.go"); !ok || text != "Review a.go for bugs." {
		t.Errorf("ExpandTemplate = %q, %v", text, ok)
	}
	if _, ok := b.ExpandTemplate("nope", ""); ok {
		t.Error("ExpandTemplate found a template that does not exist")
	}
}

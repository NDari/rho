package tui

import (
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/session"
)

func assistantMsg(text string, stop provider.StopReason) provider.Message {
	return provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockText, Text: text}}, Meta: provider.Meta{StopReason: stop}}
}

// TestStreamingEvents feeds a turn's events and checks the transcript
// items and the model state after each.
func TestStreamingEvents(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleEvent(events.TurnStart{})
	if !m.busy {
		t.Fatal("TurnStart did not set busy")
	}
	m.handleEvent(events.MessageStart{})
	a := m.cur
	if a == nil || !a.streaming || a.requested.IsZero() || m.items[len(m.items)-1] != a {
		t.Fatalf("MessageStart: cur = %+v", a)
	}
	// A retry before anything arrived reuses the same item.
	m.handleEvent(events.MessageStart{})
	if m.cur != a || len(m.items) != 1 {
		t.Fatalf("retry added an item: %d items", len(m.items))
	}
	m.handleEvent(events.ThinkingDelta{Text: "let me "})
	m.handleEvent(events.ThinkingDelta{Text: "think"})
	if a.thinking != "let me think" || a.thinkStart.IsZero() || !a.thinkEnd.IsZero() {
		t.Errorf("thinking = %q, start %v, end %v", a.thinking, a.thinkStart, a.thinkEnd)
	}
	// Whitespace text does not end the thinking; real text does.
	m.handleEvent(events.TextDelta{Text: "\n"})
	if !a.thinkEnd.IsZero() {
		t.Error("a blank text delta ended the thinking")
	}
	m.handleEvent(events.TextDelta{Text: "Hel"})
	m.handleEvent(events.TextDelta{Text: "lo"})
	if a.text != "\nHello" || a.thinkEnd.IsZero() {
		t.Errorf("text = %q, thinkEnd = %v", a.text, a.thinkEnd)
	}
	m.handleEvent(events.ToolCallDelta{Name: "bash"})
	m.handleEvent(events.ToolCallDelta{})
	if a.composing != "bash" {
		t.Errorf("composing = %q", a.composing)
	}
	m.handleEvent(events.TextDelta{Text: "!"})
	if a.composing != "" {
		t.Errorf("text did not clear composing: %q", a.composing)
	}
	m.handleEvent(events.MessageEnd{Message: assistantMsg("Hello, world", provider.StopToolUse)})
	if m.cur != nil || a.streaming || a.text != "Hello, world" || a.cancelled {
		t.Errorf("MessageEnd: cur = %v, item = %+v", m.cur, a)
	}

	args := json.RawMessage(`{"command":"ls"}`)
	m.handleEvent(events.ToolStart{ID: "t1", Name: "bash", Args: args})
	m.handleEvent(events.ToolStart{ID: "t2", Name: "read", Args: json.RawMessage(`{"path":"a"}`)})
	t1, t2 := m.tools["t1"], m.tools["t2"]
	if t1 == nil || !t1.running || t1.name != "bash" || string(t1.args) != `{"command":"ls"}` || t1.started.IsZero() {
		t.Fatalf("ToolStart: %+v", t1)
	}
	m.handleEvent(events.ToolOutput{ID: "t1", Text: "a\n"})
	m.handleEvent(events.ToolOutput{ID: "t1", Text: "b\n"})
	m.handleEvent(events.ToolOutput{ID: "nope", Text: "lost"})
	if got := t1.output.String(); got != "a\nb\n" {
		t.Errorf("output = %q", got)
	}
	code := 0
	m.handleEvent(events.ToolEnd{ID: "t1", Name: "bash", Result: provider.Block{Type: provider.BlockToolResult, Content: []provider.Block{{Type: provider.BlockText, Text: "a\nb"}}, IsError: true},
		Display: &events.Display{Kind: "bash", Text: "a\nb", ExitCode: &code}, Duration: 1500 * time.Millisecond})
	if t1.running || !t1.isError || t1.result != "a\nb" || t1.display == nil || t1.duration != 1500*time.Millisecond {
		t.Errorf("ToolEnd: %+v", t1)
	}

	// A new message after a finished one gets its own item.
	m.handleEvent(events.MessageStart{})
	if m.cur == nil || m.cur == a || len(m.items) != 4 {
		t.Fatalf("second message: %d items", len(m.items))
	}
	b := m.cur
	m.handleEvent(events.TextDelta{Text: "partial"})
	// The turn ends without MessageEnd: the partial reply and the tool
	// still running are closed, the latter as failed.
	m.handleEvent(events.TurnEnd{Reason: "error", Duration: 2 * time.Second})
	if m.busy || m.cur != nil || b.streaming {
		t.Errorf("TurnEnd: busy %v, cur %v, streaming %v", m.busy, m.cur, b.streaming)
	}
	if t2.running || !t2.isError {
		t.Errorf("TurnEnd left the unfinished tool %+v", t2)
	}
	if !t1.isError || t1.running {
		t.Errorf("TurnEnd changed the finished tool %+v", t1)
	}
	if got := lastNotice(m); got != "info: turn took 2s" {
		t.Errorf("notice = %q", got)
	}
}

// TestDiscardedPartialResponse checks that a MessageStart after a partial
// response (a retry after a stream broke) closes the partial item and
// starts a new one.
func TestDiscardedPartialResponse(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleEvent(events.MessageStart{})
	first := m.cur
	m.handleEvent(events.ThinkingDelta{Text: "hm"})
	m.handleEvent(events.MessageStart{})
	if m.cur == first || len(m.items) != 2 {
		t.Fatalf("no new item: %d items", len(m.items))
	}
	if first.streaming || first.thinkEnd.IsZero() {
		t.Errorf("partial item still open: %+v", first)
	}
	m.handleEvent(events.MessageEnd{Message: assistantMsg("stopped", provider.StopCancelled)})
	if a := m.items[1].(*assistantItem); !a.cancelled || a.text != "stopped" {
		t.Errorf("cancelled reply: %+v", a)
	}
}

// TestToolOutputCap checks that live output keeps its last 128 KiB once it
// passes 256 KiB.
func TestToolOutputCap(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleEvent(events.ToolStart{ID: "t", Name: "bash"})
	chunk := strings.Repeat("x", 64*1024)
	for range 4 {
		m.handleEvent(events.ToolOutput{ID: "t", Text: chunk})
	}
	if n := m.tools["t"].output.Len(); n != 256*1024 {
		t.Fatalf("output = %d bytes, want all 256 KiB kept", n)
	}
	m.handleEvent(events.ToolOutput{ID: "t", Text: "END"})
	out := m.tools["t"].output.String()
	if len(out) != 128*1024 || !strings.HasSuffix(out, "xEND") {
		t.Errorf("output = %d bytes ending %q, want the last 128 KiB", len(out), out[len(out)-4:])
	}
}

// TestNoticeEvents checks the events that become transcript notices or
// state.
func TestNoticeEvents(t *testing.T) {
	tests := []struct {
		ev   events.Event
		want string
	}{
		{events.Retry{Attempt: 2, Max: 5, Delay: 3 * time.Second, Error: "overloaded"}, "warn: retrying in 3s (attempt 2/5): overloaded"},
		{events.Error{Message: "boom"}, "error: boom"},
		{events.Notice{Level: "warn", Text: "careful"}, "warn: careful"},
		{events.ModelChanged{Model: "fast"}, "info: model: fast"},
	}
	for _, tt := range tests {
		m, _ := newTestModel(t)
		m.handleEvent(tt.ev)
		if got := strings.Join(notices(m), "|"); got != tt.want {
			t.Errorf("%T: notices = %q, want %q", tt.ev, got, tt.want)
		}
	}
}

func TestStatusAndQueueEvents(t *testing.T) {
	m, _ := newTestModel(t)
	m.width = 200
	m.handleEvent(events.Status{Key: "lint", Text: "2 warnings"})
	m.handleEvent(events.Status{Key: "ci", Text: "green"})
	m.handleEvent(events.Status{Key: "ci", Text: ""})
	if len(m.statuses) != 1 || m.statuses["lint"] != "2 warnings" {
		t.Errorf("statuses = %v", m.statuses)
	}
	if line := stripANSI(m.statusLine()); !strings.Contains(line, "lint: 2 warnings") || strings.Contains(line, "ci:") {
		t.Errorf("status line = %q", line)
	}
	q := events.Queue{Steering: []string{"s"}, FollowUps: []string{"f1", "f2"}}
	m.handleEvent(q)
	if len(m.queue.Steering) != 1 || len(m.queue.FollowUps) != 2 || m.queue.FollowUps[1] != "f2" {
		t.Errorf("queue = %+v", m.queue)
	}
	// The queue lines take room from the transcript.
	if got, want := m.transcriptHeight(), m.height-m.inputHeight()-1-3; got != want {
		t.Errorf("transcript height = %d, want %d", got, want)
	}
}

// TestUsageInStatusLine checks the context share in the status bar.
func TestUsageInStatusLine(t *testing.T) {
	m, _ := newTestModel(t)
	m.width = 200
	m.handleEvent(events.Usage{ContextTokens: 45000, ContextWindow: 100000})
	if line := stripANSI(m.statusLine()); !strings.Contains(line, " m · ctx 45% (45.0k/100.0k)") {
		t.Errorf("status line = %q", line)
	}
}

// TestTickAppliesEvents checks that each frame applies the queued agent
// events, and that a quit takes effect on the next frame.
func TestTickAppliesEvents(t *testing.T) {
	m, _ := newTestModel(t)
	frame := m.frame
	m.events.push(events.TurnStart{})
	m.events.push(events.Notice{Level: "info", Text: "queued"})
	_, cmd := m.Update(tickMsg(time.Now()))
	if !m.busy || lastNotice(m) != "info: queued" || m.frame != frame+1 {
		t.Errorf("busy %v, notice %q, frame %d", m.busy, lastNotice(m), m.frame)
	}
	if cmd == nil {
		t.Fatal("no next tick")
	}
	if len(m.events.drain()) != 0 {
		t.Error("events left in the queue")
	}
	// While busy each frame redraws, for the spinners.
	m.dirty = false
	m.Update(tickMsg(time.Now()))
	if !m.dirty {
		t.Error("a busy frame did not redraw")
	}
	m.busy = false
	m.dirty = false
	m.Update(tickMsg(time.Now()))
	if m.dirty {
		t.Error("an idle frame redrew")
	}
	m.quitting = true
	if _, cmd := m.Update(tickMsg(time.Now())); cmd == nil {
		t.Fatal("no command")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("a tick while quitting did not quit")
	}
}

// TestBackgroundColor checks that only the terminal's first background
// report picks the theme, and that a terminal that never answers keeps
// the dark default.
func TestBackgroundColor(t *testing.T) {
	m, _ := newTestModel(t)
	m.Update(tea.BackgroundColorMsg{Color: color.White})
	if !m.bgKnown || m.systemDark || m.theme.IsDark() {
		t.Errorf("light terminal: known %v, dark %v, theme %s", m.bgKnown, m.systemDark, m.theme.Name)
	}
	m.Update(tea.BackgroundColorMsg{Color: color.Black})
	if m.systemDark {
		t.Error("a later report changed the terminal's background")
	}
	if v := m.View(); v.BackgroundColor == nil {
		t.Error("the theme's background is not painted")
	}

	m2, _ := newTestModel(t)
	if v := m2.View(); v.BackgroundColor != nil {
		t.Error("painted before the terminal answered")
	}
	m2.Update(tickMsg(time.Now()))
	if m2.bgKnown {
		t.Error("gave up on the terminal's answer before the wait")
	}
	m2.started = time.Now().Add(-time.Second)
	m2.Update(tickMsg(time.Now()))
	if !m2.bgKnown || !m2.theme.IsDark() {
		t.Errorf("no answer: known %v, theme %s", m2.bgKnown, m2.theme.Name)
	}
}

// TestSpinnerFrames checks that the spinner cycles through its frames.
func TestSpinnerFrames(t *testing.T) {
	m, _ := newTestModel(t)
	for _, f := range []int{0, 3, 13, 1000} {
		m.frame = f
		if got, want := m.renderCtx().spinner, spinnerFrames[f%len(spinnerFrames)]; got != want {
			t.Errorf("frame %d: spinner %q, want %q", f, got, want)
		}
	}
	m.frame = 13
	m.handleEvent(events.ToolStart{ID: "t", Name: "ls"})
	if got := stripANSI(m.View().Content); !strings.Contains(got, spinnerFrames[3]+" ls .") {
		t.Errorf("screen lacks the running tool:\n%s", got)
	}
}

// TestUsageWithoutWindow checks that the context share is left out when
// the model's window is not known.
func TestUsageWithoutWindow(t *testing.T) {
	m, _ := newTestModel(t)
	m.width = 200
	m.handleEvent(events.Usage{ContextTokens: 500})
	if line := stripANSI(m.statusLine()); strings.Contains(line, "ctx") {
		t.Errorf("status line = %q", line)
	}
}

// TestCompactionSummaryFromSession checks that a finished compaction
// takes its summary from the session entry it names.
func TestCompactionSummaryFromSession(t *testing.T) {
	m, ag := newTestModel(t)
	e, err := ag.Session().Append(session.Entry{Type: session.TypeCompaction, Summary: "we fixed the parser", TokensBefore: 9000})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEvent(events.CompactionStart{Reason: "manual", Tokens: 9000})
	ci := m.compactIt
	m.handleEvent(events.CompactionEnd{EntryID: e.ID, TokensAfter: 100})
	if ci.summary != "we fixed the parser" {
		t.Errorf("summary = %q", ci.summary)
	}
	m.handleEvent(events.CompactionStart{Reason: "manual", Tokens: 10})
	ci = m.compactIt
	m.handleEvent(events.CompactionEnd{EntryID: "nosuch"})
	if ci.summary != "" {
		t.Errorf("summary for an unknown entry = %q", ci.summary)
	}
}

// TestCompactionEvents checks the compaction item through its life.
func TestCompactionEvents(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleEvent(events.CompactionStart{Reason: "threshold", Tokens: 90000})
	ci := m.compactIt
	if ci == nil || !ci.running || ci.before != 90000 || ci.reason != "threshold" {
		t.Fatalf("CompactionStart: %+v", ci)
	}
	rc := m.renderCtx()
	rc.spinner = "*"
	if got := stripANSI(strings.Join(ci.render(rc), "\n")); got != "* compacting context (90.0k tokens, threshold)…" {
		t.Errorf("running: %q", got)
	}
	m.handleEvent(events.CompactionEnd{TokensAfter: 12000})
	if m.compactIt != nil || ci.running || ci.after != 12000 {
		t.Errorf("CompactionEnd: %+v", ci)
	}
	if got := stripANSI(strings.Join(ci.render(rc), "\n")); got != "⇣ context compacted  90.0k → 12.0k tokens" {
		t.Errorf("done: %q", got)
	}

	for _, tt := range []struct{ err, want string }{
		{"cancelled", "· compaction cancelled"},
		{"no model", "! compaction failed: no model"},
	} {
		m.handleEvent(events.CompactionStart{Reason: "manual", Tokens: 10})
		ci := m.compactIt
		m.handleEvent(events.CompactionEnd{Error: tt.err})
		if got := stripANSI(strings.Join(ci.render(rc), "\n")); got != tt.want {
			t.Errorf("error %q: %q, want %q", tt.err, got, tt.want)
		}
	}
	// An end without a start changes nothing.
	n := len(m.items)
	m.handleEvent(events.CompactionEnd{})
	if len(m.items) != n {
		t.Error("a stray CompactionEnd added an item")
	}
}

// TestSessionChangedReloads checks that a session change rebuilds the
// transcript from the new session and keeps only warnings from before.
func TestSessionChangedReloads(t *testing.T) {
	m, ag := newTestModel(t)
	m.notice("info", "old info")
	m.notice("warn", "startup warning")
	m.handleEvent(events.TurnEnd{Reason: "done"})
	m.noticeAfterReload("info", "new session")
	if err := ag.SetSession(m.app.NewSession()); err != nil {
		t.Fatal(err)
	}
	drainEvents(m)
	if got, want := strings.Join(notices(m), "|"), "warn: startup warning|info: new session"; got != want {
		t.Errorf("notices = %q, want %q", got, want)
	}
	if m.postReload != nil {
		t.Error("postReload not cleared")
	}
}

// TestTranscriptReload checks that reloading the transcript from the
// session rebuilds the user, assistant and tool items, with the tool's
// result, so a resumed session shows what happened.
func TestTranscriptReload(t *testing.T) {
	m, ag := newTestModel(t,
		fake.Step{Thinking: "plan", Calls: []fake.Call{{ID: "c1", Name: "ls", Args: map[string]any{}}}},
		fake.Step{Text: "all done"})
	if err := os.WriteFile(filepath.Join(m.app.Paths.Cwd, "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runTurn(t, m, ag, "list files")
	m.loadTranscript()
	var kinds []string
	for _, it := range m.items {
		switch it := it.(type) {
		case *userItem:
			kinds = append(kinds, "user "+it.text)
		case *assistantItem:
			kinds = append(kinds, "assistant "+it.text+"/"+it.thinking)
		case *toolItem:
			kinds = append(kinds, "tool "+it.name+" "+strings.ReplaceAll(it.result, "\n", ","))
			if m.tools[it.id] != it || it.running {
				t.Errorf("tool %q not indexed or still running", it.id)
			}
		case *noticeItem:
			kinds = append(kinds, "notice "+it.text)
		}
	}
	want := "user list files|assistant /plan|tool ls file.txt|assistant all done/"
	if got := strings.Join(kinds, "|"); got != want {
		t.Errorf("items = %q\nwant      %q", got, want)
	}
	if !m.follow || m.cur != nil {
		t.Errorf("follow %v, cur %v", m.follow, m.cur)
	}
	if m.usage.ContextWindow != 100000 || m.usage.ContextTokens == 0 {
		t.Errorf("usage = %+v", m.usage)
	}
}

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/agent"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// press builds a key press from its name as Bubble Tea prints it, such as
// "a", "enter", "ctrl+c", "alt+enter" or "shift+up".
func press(name string) tea.KeyPressMsg {
	named := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
		"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd,
		"space": tea.KeySpace,
	}
	var mod tea.KeyMod
	parts := strings.Split(name, "+")
	for _, p := range parts[:len(parts)-1] {
		switch p {
		case "ctrl":
			mod |= tea.ModCtrl
		case "alt":
			mod |= tea.ModAlt
		case "shift":
			mod |= tea.ModShift
		}
	}
	last := parts[len(parts)-1]
	if code, ok := named[last]; ok {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}
	r := []rune(last)[0]
	if mod != 0 {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	return tea.KeyPressMsg{Code: r, Text: last}
}

// typeText types s into the model one key at a time.
func typeText(m *Model, s string) {
	for _, r := range s {
		m.handleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// drainEvents applies the events the agent has sent so far.
func drainEvents(m *Model) {
	for _, e := range m.events.drain() {
		m.handleEvent(e)
	}
}

// waitBusy waits until the agent is running a turn.
func waitBusy(t *testing.T, ag *agent.Agent) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ag.Busy() {
		if time.Now().After(deadline) {
			t.Fatal("the agent did not start a turn")
		}
		time.Sleep(time.Millisecond)
	}
}

// notices returns the text of the notices in the transcript.
func notices(m *Model) []string {
	var out []string
	for _, it := range m.items {
		if n, ok := it.(*noticeItem); ok {
			out = append(out, n.level+": "+n.text)
		}
	}
	return out
}

func lastNotice(m *Model) string {
	n := notices(m)
	if len(n) == 0 {
		return ""
	}
	return n[len(n)-1]
}

func TestPressNames(t *testing.T) {
	for _, name := range []string{"a", "enter", "ctrl+c", "alt+enter", "shift+enter", "shift+up", "ctrl+end", "pgup", "tab", "backspace"} {
		if got := press(name).String(); got != name {
			t.Errorf("press(%q).String() = %q", name, got)
		}
	}
}

// TestCtrlC checks the three jobs of ctrl+c: cancel a turn, clear the
// input, and quit when pressed twice on an empty input.
func TestCtrlC(t *testing.T) {
	m, _ := newTestModel(t)
	typeText(m, "draft")
	if cmd := m.handleKey(press("ctrl+c")); cmd != nil || m.input.Value() != "" {
		t.Fatalf("ctrl+c on a draft: input = %q, cmd = %v", m.input.Value(), cmd)
	}
	if m.quitting {
		t.Fatal("clearing the input quit")
	}
	if cmd := m.handleKey(press("ctrl+c")); cmd != nil || m.quitting {
		t.Fatal("the first ctrl+c on an empty input quit")
	}
	if m.flash != "press ctrl+c again to quit" {
		t.Errorf("flash = %q", m.flash)
	}
	cmd := m.handleKey(press("ctrl+c"))
	if !m.quitting || cmd == nil {
		t.Fatal("the second ctrl+c did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("the second ctrl+c did not return tea.Quit")
	}

	// A press long after the first one arms quitting again instead.
	m2, _ := newTestModel(t)
	m2.quitArmed = time.Now().Add(-3 * time.Second)
	m2.handleKey(press("ctrl+c"))
	if m2.quitting {
		t.Error("a ctrl+c 3s after the first quit")
	}
}

// TestCtrlCCancelsTurn checks that ctrl+c and esc while the agent works
// cancel the turn. The prompt got no reply, so it goes back in the editor
// ahead of the draft, and leaves the transcript.
func TestCtrlCCancelsTurn(t *testing.T) {
	for _, k := range []string{"ctrl+c", "esc"} {
		t.Run(k, func(t *testing.T) {
			m, ag := newTestModel(t, fake.Step{Wait: true})
			typeText(m, "do it")
			m.handleKey(press("enter"))
			if !m.busy {
				t.Fatal("enter did not start a turn")
			}
			waitBusy(t, ag)
			typeText(m, "next")
			m.handleKey(press(k))
			ag.Wait()
			drainEvents(m)
			if m.busy {
				t.Error("still busy after the turn ended")
			}
			if m.quitting {
				t.Error("cancelling quit")
			}
			if got, want := m.input.Value(), "do it\n\nnext"; got != want {
				t.Errorf("input = %q, want %q", got, want)
			}
			for _, it := range m.items {
				if _, ok := it.(*userItem); ok {
					t.Error("the unanswered prompt is still in the transcript")
				}
			}
			if got := lastNotice(m); !strings.HasPrefix(got, "warn: cancelled after ") {
				t.Errorf("last notice = %q", got)
			}
		})
	}
}

func TestCtrlD(t *testing.T) {
	m, _ := newTestModel(t)
	typeText(m, "x")
	m.handleKey(press("ctrl+d"))
	if m.quitting {
		t.Fatal("ctrl+d with text quit")
	}
	m.input.Reset()
	if cmd := m.handleKey(press("ctrl+d")); !m.quitting || cmd == nil {
		t.Error("ctrl+d on an empty input did not quit")
	}
}

// TestEnterSends checks that enter sends the trimmed input to the model,
// records it in the history and clears the editor.
func TestEnterSends(t *testing.T) {
	var got []provider.Message
	m, ag := newTestModel(t, fake.Step{Text: "hello back", Check: func(r provider.Request) { got = r.Messages }})
	typeText(m, "  hello  ")
	m.handleKey(press("enter"))
	if !m.busy {
		t.Fatal("not busy after sending")
	}
	if m.input.Value() != "" {
		t.Errorf("input = %q after sending", m.input.Value())
	}
	ag.Wait()
	drainEvents(m)
	if len(got) == 0 || got[len(got)-1].TextContent() != "hello" {
		t.Fatalf("the model got %+v", got)
	}
	if m.busy {
		t.Error("busy after the turn")
	}
	var texts []string
	for _, it := range m.items {
		switch it := it.(type) {
		case *userItem:
			texts = append(texts, "user: "+it.text)
		case *assistantItem:
			texts = append(texts, "assistant: "+it.text)
		}
	}
	if want := "user: hello|assistant: hello back"; strings.Join(texts, "|") != want {
		t.Errorf("transcript = %q, want %q", texts, want)
	}
	if s, ok := m.hist.prev(""); !ok || s != "hello" {
		t.Errorf("history = %q, %v", s, ok)
	}

	// Enter on blank input sends nothing.
	typeText(m, "   ")
	if m.handleKey(press("enter")); m.busy {
		t.Error("blank input started a turn")
	}
}

// TestSlashPrefix checks that "/" runs a command and "//" sends the rest
// as text.
func TestSlashPrefix(t *testing.T) {
	var got string
	m, ag := newTestModel(t, fake.Step{Text: "ok", Check: func(r provider.Request) {
		got = r.Messages[len(r.Messages)-1].TextContent()
	}})
	m.input.SetValue("/nosuch thing")
	m.submit(false)
	if want := "error: unknown command /nosuch (see /help)"; lastNotice(m) != want {
		t.Errorf("notice = %q, want %q", lastNotice(m), want)
	}
	if m.busy {
		t.Fatal("a command started a turn")
	}
	m.input.SetValue("//etc/hosts is a path")
	m.submit(false)
	ag.Wait()
	if got != "/etc/hosts is a path" {
		t.Errorf("the model got %q", got)
	}
}

// TestNewlineKeys checks the keys that add a line instead of sending.
func TestNewlineKeys(t *testing.T) {
	for _, k := range []string{"shift+enter", "ctrl+j", "alt+enter"} {
		t.Run(k, func(t *testing.T) {
			m, _ := newTestModel(t)
			typeText(m, "a")
			m.handleKey(press(k))
			typeText(m, "b")
			if got := m.input.Value(); got != "a\nb" {
				t.Errorf("input = %q", got)
			}
			if m.busy {
				t.Error("the key sent the message")
			}
		})
	}
}

// TestSteerAndQueue checks that while the agent works enter steers and
// alt+enter queues a follow-up, that both show above the input, and that
// a cancelled turn puts the unanswered prompt and what is still queued
// back in the editor, in that order.
func TestSteerAndQueue(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Wait: true})
	typeText(m, "start")
	m.handleKey(press("enter"))
	waitBusy(t, ag)
	typeText(m, "go left")
	m.handleKey(press("enter"))
	typeText(m, "then  stop")
	m.handleKey(press("alt+enter"))
	if m.input.Value() != "" {
		t.Errorf("input = %q after queueing", m.input.Value())
	}
	drainEvents(m)
	if got, want := stripANSI(strings.Join(m.queueLines(), "\n")), "↳ steer: go left\n↳ queued: then stop"; got != want {
		t.Errorf("queue lines = %q, want %q", got, want)
	}
	ag.Cancel()
	ag.Wait()
	drainEvents(m)
	if got, want := m.input.Value(), "start\n\ngo left\n\nthen  stop"; got != want {
		t.Errorf("input = %q, want %q", got, want)
	}
}

// TestQueueAfterAnsweredTurn checks that follow-ups still queued when an
// answered turn is cancelled go back into the editor, before any draft.
func TestQueueAfterAnsweredTurn(t *testing.T) {
	tests := []struct{ draft, want string }{
		{"", "later\n\nand this"},
		{"half typed", "later\n\nand this\n\nhalf typed"},
		{"  \n", "later\n\nand this"},
	}
	for _, tt := range tests {
		t.Run(tt.draft, func(t *testing.T) {
			m, ag := newTestModel(t,
				fake.Step{Calls: []fake.Call{{ID: "c1", Name: "ls", Args: map[string]any{}}}},
				fake.Step{Wait: true})
			typeText(m, "start")
			m.handleKey(press("enter"))
			waitBusy(t, ag)
			if err := ag.FollowUp("later"); err != nil {
				t.Fatal(err)
			}
			if err := ag.FollowUp("and this"); err != nil {
				t.Fatal(err)
			}
			m.input.SetValue(tt.draft)
			// Cancel once the second request is waiting, after the tool ran.
			deadline := time.Now().Add(2 * time.Second)
			for len(m.agent.Session().BuildContext().Messages) < 3 {
				if time.Now().After(deadline) {
					t.Fatal("the tool call did not finish")
				}
				time.Sleep(time.Millisecond)
			}
			ag.Cancel()
			ag.Wait()
			drainEvents(m)
			if got := m.input.Value(); got != tt.want {
				t.Errorf("input = %q, want %q", got, tt.want)
			}
			var users int
			for _, it := range m.items {
				if _, ok := it.(*userItem); ok {
					users++
				}
			}
			if users != 1 {
				t.Errorf("%d user messages in the transcript, want the answered prompt", users)
			}
		})
	}
}

// TestDraftKeptAtTurnEnd checks that a draft typed while the agent works
// stays in the editor when the turn ends with nothing queued.
func TestDraftKeptAtTurnEnd(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleEvent(events.TurnStart{})
	typeText(m, "next question")
	m.handleEvent(events.TurnEnd{Reason: "done"})
	if got := m.input.Value(); got != "next question" {
		t.Errorf("input = %q", got)
	}
}

// TestHistoryKeys checks up and down on the first and last line.
func TestHistoryKeys(t *testing.T) {
	m, _ := newTestModel(t)
	m.hist.add("first")
	m.hist.add("second")
	typeText(m, "draft")
	m.handleKey(press("up"))
	if got := m.input.Value(); got != "second" {
		t.Fatalf("up: %q", got)
	}
	m.handleKey(press("up"))
	if got := m.input.Value(); got != "first" {
		t.Fatalf("up up: %q", got)
	}
	m.handleKey(press("down"))
	m.handleKey(press("down"))
	if got := m.input.Value(); got != "draft" {
		t.Fatalf("back down: %q", got)
	}

	// On a multi-line input, up off the first line moves the cursor.
	m.input.SetValue("one\ntwo")
	m.handleKey(press("up"))
	if got := m.input.Value(); got != "one\ntwo" {
		t.Errorf("up on the second line recalled history: %q", got)
	}
	m.handleKey(press("down"))
	if m.input.Line() != 1 {
		t.Errorf("down on the first line: cursor on line %d, want 1", m.input.Line())
	}
}

// TestHistoryPastCommand checks that a recalled command opens no
// completion menu, so down still leads back to the draft, and that
// editing it opens the menu again.
func TestHistoryPastCommand(t *testing.T) {
	m, _ := newTestModel(t)
	m.hist.add("/compact")
	m.hist.add("second")
	m.input.SetValue("line one\nline two")
	for range 4 {
		m.handleKey(press("up"))
	}
	if got := m.input.Value(); got != "/compact" || m.comp != nil {
		t.Fatalf("up to the command: %q, menu %v", got, m.comp != nil)
	}
	for range 3 {
		m.handleKey(press("down"))
	}
	if got := m.input.Value(); got != "line one\nline two" {
		t.Fatalf("back down: %q", got)
	}

	for range 3 {
		m.handleKey(press("up"))
	}
	m.handleKey(press("backspace"))
	if m.input.Value() != "/compac" || m.comp == nil {
		t.Errorf("edited command: %q, menu %v", m.input.Value(), m.comp != nil)
	}
}

func TestHistory_DedupAndLimit(t *testing.T) {
	dir := t.TempDir()
	h := loadHistory(dir)
	if _, ok := h.prev("x"); ok {
		t.Error("prev on an empty history")
	}
	if _, ok := h.next(); ok {
		t.Error("next when not browsing")
	}
	h.add("a")
	h.add("a")
	h.add("")
	h.add("b")
	if got := strings.Join(loadHistory(dir).entries, ","); got != "a,b" {
		t.Errorf("entries = %q, want a,b", got)
	}
	if s, _ := h.prev(""); s != "b" {
		t.Fatalf("prev = %q", s)
	}
	if s, _ := h.prev(""); s != "a" {
		t.Fatalf("prev = %q", s)
	}
	if _, ok := h.prev(""); ok {
		t.Error("prev past the oldest entry")
	}
	// Adding stops browsing.
	h.add("c")
	if s, _ := h.prev("d"); s != "c" {
		t.Errorf("prev after add = %q", s)
	}

	// Only the newest historyMax entries are kept.
	dir2 := t.TempDir()
	var b strings.Builder
	for i := range historyMax + 3 {
		fmt.Fprintf(&b, "\"e%d\"\n", i)
	}
	b.WriteString("not json\n\"\"\n\"last\"\n")
	if err := os.WriteFile(filepath.Join(dir2, "history.jsonl"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := loadHistory(dir2)
	if len(h2.entries) != historyMax || h2.entries[historyMax-1] != "last" || h2.pos != historyMax {
		t.Errorf("entries = %d, last = %q, pos = %d", len(h2.entries), h2.entries[len(h2.entries)-1], h2.pos)
	}
	// 504 readable entries: the four oldest are dropped.
	if h2.entries[0] != "e4" {
		t.Errorf("oldest kept = %q, want e4", h2.entries[0])
	}
}

// TestCompletionKeys checks the completion popup: moving, tab, and enter
// that runs a command.
func TestCompletionKeys(t *testing.T) {
	m, _ := newTestModel(t)
	typeText(m, "/he")
	if m.comp == nil || m.comp.items[0].title != "/help" {
		t.Fatalf("completion = %+v", m.comp)
	}
	m.handleKey(press("enter"))
	if m.comp != nil || m.input.Value() != "" {
		t.Errorf("after enter: comp = %+v, input = %q", m.comp, m.input.Value())
	}
	if ti, ok := m.items[len(m.items)-1].(*textItem); !ok || ti.title != "Rho help" {
		t.Errorf("enter on /help did not run it: %+v", m.items[len(m.items)-1])
	}

	// Tab fills in the command and leaves it to finish.
	m.input.Reset()
	typeText(m, "/re")
	if m.comp == nil || len(m.comp.items) != 4 {
		t.Fatalf("completion = %+v", m.comp)
	}
	// reload, resume, rewind, then tree (a fuzzy match): down three
	// times, then one more wraps to the first, and up wraps to the last.
	m.handleKey(press("down"))
	m.handleKey(press("ctrl+n"))
	m.handleKey(press("down"))
	if m.comp.cursor != 3 {
		t.Errorf("cursor = %d, want 3", m.comp.cursor)
	}
	m.handleKey(press("down"))
	if m.comp.cursor != 0 {
		t.Errorf("cursor = %d after wrapping down, want 0", m.comp.cursor)
	}
	m.handleKey(press("up"))
	if m.comp.cursor != 3 {
		t.Errorf("cursor = %d after wrapping up, want 3", m.comp.cursor)
	}
	m.handleKey(press("ctrl+p"))
	m.handleKey(press("ctrl+p"))
	m.handleKey(press("tab"))
	if got := m.input.Value(); got != "/resume " {
		t.Errorf("input = %q, want %q", got, "/resume ")
	}
	if m.picker != nil {
		t.Error("tab ran the command")
	}

	// Esc closes the popup and keeps the text.
	m.input.Reset()
	typeText(m, "/mo")
	m.handleKey(press("esc"))
	if m.comp != nil || m.input.Value() != "/mo" {
		t.Errorf("esc: comp = %+v, input = %q", m.comp, m.input.Value())
	}
}

// TestFileCompletionAccept checks that accepting a file completion
// replaces only the @ token and keeps completing inside a directory.
func TestFileCompletionAccept(t *testing.T) {
	m, _ := newTestModel(t)
	dir := m.app.Paths.Cwd
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	typeText(m, "see @sr")
	if m.comp == nil || m.comp.kind != "file" {
		t.Fatalf("completion = %+v", m.comp)
	}
	m.handleKey(press("tab"))
	if got := m.input.Value(); got != "see @src/" {
		t.Fatalf("input = %q", got)
	}
	if m.comp == nil || len(m.comp.items) != 1 || m.comp.items[0].value != "@src/main.go " {
		t.Fatalf("completion inside the directory = %+v", m.comp)
	}
	// Enter accepts a file completion without sending.
	m.handleKey(press("enter"))
	if got := m.input.Value(); got != "see @src/main.go " {
		t.Errorf("input = %q", got)
	}
	if m.busy {
		t.Error("enter on a file completion sent the message")
	}
}

func TestToggleKeys(t *testing.T) {
	m, _ := newTestModel(t)
	m.handleKey(press("ctrl+o"))
	m.handleKey(press("ctrl+t"))
	if !m.expandAll || !m.showThinking {
		t.Errorf("expandAll = %v, showThinking = %v", m.expandAll, m.showThinking)
	}
	m.handleKey(press("ctrl+o"))
	m.handleKey(press("ctrl+t"))
	if m.expandAll || m.showThinking {
		t.Errorf("expandAll = %v, showThinking = %v after a second press", m.expandAll, m.showThinking)
	}
}

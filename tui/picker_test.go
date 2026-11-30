package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/events"
)

func pickerOf(titles ...string) (*picker, *[]string) {
	var chosen []string
	var items []pickerItem
	for _, t := range titles {
		items = append(items, pickerItem{title: t, value: t})
	}
	p := newPicker("Pick", items, func(it pickerItem) tea.Cmd {
		chosen = append(chosen, it.value.(string))
		return nil
	})
	return p, &chosen
}

// TestPickerKeys checks moving, filtering and choosing in a picker.
func TestPickerKeys(t *testing.T) {
	titles := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa", "lambda", "mu"}
	p, _ := pickerOf(titles...)
	steps := []struct {
		key    string
		cursor int
	}{
		{"up", 0}, // stays at the top
		{"down", 1},
		{"ctrl+n", 2},
		{"ctrl+p", 1},
		{"pgdown", 11},
		{"down", 11}, // stays at the bottom
		{"pgup", 1},
		{"pgup", 0},
		{"end", 11},
		{"home", 0},
		{"pgdown", 10},
		{"pgdown", 11},
	}
	for _, s := range steps {
		if _, done := p.update(press(s.key)); done {
			t.Fatalf("%s closed the picker", s.key)
		}
		if p.cursor != s.cursor {
			t.Errorf("%s: cursor %d, want %d", s.key, p.cursor, s.cursor)
		}
	}

	// Typing filters on title and detail, case-insensitively, and pulls
	// the cursor back into the list.
	for _, r := range "ETA" {
		p.update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	var got []string
	for _, i := range p.filtered {
		got = append(got, p.items[i].title)
	}
	if strings.Join(got, ",") != "beta,zeta,eta,theta" || p.cursor != 3 {
		t.Errorf("filtered %q, cursor %d", got, p.cursor)
	}
	// A filter leaving exactly as many rows as the cursor's index pulls
	// the cursor onto the last row.
	q, _ := pickerOf("ab", "ac", "ad", "b")
	q.cursor = 3
	q.update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if it, ok := q.current(); !ok || q.cursor != 2 || it.title != "ad" {
		t.Errorf("cursor %d on %q", q.cursor, it.title)
	}
	p.update(press("backspace"))
	p.update(press("backspace"))
	if p.filter != "E" || len(p.filtered) != 6 {
		t.Errorf("filter %q, %d rows", p.filter, len(p.filtered))
	}
	p.update(press("backspace"))
	p.update(press("backspace"))
	if p.filter != "" || len(p.filtered) != len(titles) {
		t.Errorf("filter %q, %d rows", p.filter, len(p.filtered))
	}
}

func TestPickerChoose(t *testing.T) {
	p, chosen := pickerOf("one", "two", "three")
	p.update(press("down"))
	if _, done := p.update(press("enter")); !done || strings.Join(*chosen, ",") != "two" {
		t.Errorf("done %v, chosen %q", done, *chosen)
	}

	// Enter with nothing matching keeps the picker open, choosing nothing.
	p, chosen = pickerOf("one", "two")
	for _, r := range "zz" {
		p.update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if _, ok := p.current(); ok {
		t.Error("a current item with no matches")
	}
	if _, done := p.update(press("enter")); done || len(*chosen) != 0 {
		t.Errorf("done %v, chosen %q", done, *chosen)
	}
	rc := &renderCtx{width: 60, theme: testTheme, st: newStyles(testTheme)}
	if out := ansi.Strip(strings.Join(p.render(rc, 10), "\n")); !strings.Contains(out, "(no matches)") || !strings.Contains(out, "0/2") {
		t.Errorf("render:\n%s", out)
	}

	for _, k := range []string{"esc", "ctrl+c"} {
		p, chosen := pickerOf("one")
		if _, done := p.update(press(k)); !done || len(*chosen) != 0 {
			t.Errorf("%s: done %v, chosen %q", k, done, *chosen)
		}
	}
}

// TestPickerMoveAndCancel checks the preview hooks: onMove runs when the
// cursor reaches another item, onCancel when the picker closes without a
// choice.
func TestPickerMoveAndCancel(t *testing.T) {
	var log []string
	setup := func() *picker {
		log = nil
		p, _ := pickerOf("a", "b")
		p.onMove = func(it pickerItem) { log = append(log, "move "+it.title) }
		p.onCancel = func() { log = append(log, "cancel") }
		return p
	}
	p := setup()
	p.update(press("up"))   // no move at the top
	p.update(press("down")) // to b
	p.update(press("down")) // stays on b
	p.update(press("enter"))
	if got := strings.Join(log, ","); got != "move b" {
		t.Errorf("log = %q", got)
	}
	p = setup()
	p.update(press("esc"))
	if got := strings.Join(log, ","); got != "cancel" {
		t.Errorf("log = %q", got)
	}
	// Enter with nothing to choose neither closes nor cancels.
	p = setup()
	p.update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if _, done := p.update(press("enter")); done || len(log) != 0 {
		t.Errorf("done %v, log = %q", done, log)
	}
}

// TestPickerRenderScrolls checks that the selected row stays on screen
// in a long list.
func TestPickerRenderScrolls(t *testing.T) {
	var titles []string
	for _, s := range "abcdefghijklmnopqrst" {
		titles = append(titles, "item "+string(s))
	}
	p, _ := pickerOf(titles...)
	rc := &renderCtx{width: 60, theme: testTheme, st: newStyles(testTheme)}
	p.cursor = 15
	lines := p.render(rc, 10)
	if len(lines) != 10 {
		t.Fatalf("%d lines, want 10", len(lines))
	}
	plain := ansi.Strip(strings.Join(lines, "\n"))
	// 10 rows less title, filter, blank and two for the hint: 5 items,
	// ending on the cursor.
	for _, want := range []string{"  item l", "  item o", "▸ item p", "20/20"} {
		if !strings.Contains(plain, want) {
			t.Errorf("render lacks %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "item k") || strings.Contains(plain, "item q") {
		t.Errorf("rows outside the window:\n%s", plain)
	}
	// Rows show both the title and the detail.
	for _, l := range p.render(rc, 10) {
		if strings.Contains(l, "item p") && !strings.Contains(ansi.Strip(l), "▸ item p") {
			t.Errorf("row = %q", ansi.Strip(l))
		}
	}
	d := newPicker("Pick", []pickerItem{{title: "one", detail: "first"}, {title: "two", detail: "second"}}, nil)
	if got := plainLines(d.render(rc, 7)[3:5]); got != "▸ one  first\n  two  second" {
		t.Errorf("rows = %q", got)
	}
	// The cursor just past the first window scrolls by one row.
	p.cursor = 5
	plain = ansi.Strip(strings.Join(p.render(rc, 10), "\n"))
	if !strings.Contains(plain, "▸ item f") || strings.Contains(plain, "item a") {
		t.Errorf("cursor 5:\n%s", plain)
	}
}

// TestPickerClosesThroughModel checks that the model drops a picker that
// is done, and that a select prompt dismissed without a choice answers.
func TestPickerClosesThroughModel(t *testing.T) {
	m, _ := newTestModel(t)
	ui := UI{m: m}
	type result struct {
		v   string
		err error
	}
	for _, tt := range []struct {
		keys []string
		want result
	}{
		{[]string{"down", "enter"}, result{"b", nil}},
		{[]string{"esc"}, result{"", ErrDismissed}},
	} {
		got := make(chan result, 1)
		go func() {
			v, err := ui.Select(context.Background(), "Pick", []string{"a", "b"})
			got <- result{v, err}
		}()
		m.handleUIRequest(nextUIRequest(t, m))
		if m.picker == nil {
			t.Fatal("no picker")
		}
		for _, k := range tt.keys {
			m.handleKey(press(k))
		}
		if m.picker != nil {
			t.Errorf("%v: the picker is still open", tt.keys)
		}
		if r := <-got; r.v != tt.want.v || !errors.Is(r.err, tt.want.err) {
			t.Errorf("%v: got %+v, want %+v", tt.keys, r, tt.want)
		}
		if len(m.prompts) != 0 {
			t.Errorf("%v: prompts left open: %v", tt.keys, m.prompts)
		}
	}
}

// TestConfirmAndInputPrompts checks the keys of extension confirm and
// input prompts.
func TestConfirmAndInputPrompts(t *testing.T) {
	m, _ := newTestModel(t)
	ui := UI{m: m}
	confirm := func(keys ...string) bool {
		got := make(chan bool, 1)
		go func() {
			ok, _ := ui.Confirm(context.Background(), "Proceed?", "it deletes things")
			got <- ok
		}()
		m.handleUIRequest(nextUIRequest(t, m))
		view := ansi.Strip(strings.Join(m.dialogView(), "\n"))
		if !strings.Contains(view, "Proceed?") || !strings.Contains(view, "it deletes things") || !strings.Contains(view, "y / enter: yes · n / esc: no") {
			t.Errorf("confirm view:\n%s", view)
		}
		for _, k := range keys {
			m.handleKey(press(k))
		}
		if m.dlg != nil {
			t.Errorf("%v: the prompt is still open", keys)
		}
		return <-got
	}
	for _, tt := range []struct {
		keys []string
		want bool
	}{
		{[]string{"y"}, true},
		{[]string{"Y"}, true},
		{[]string{"x", "enter"}, true},
		{[]string{"n"}, false},
		{[]string{"esc"}, false},
		{[]string{"ctrl+c"}, false},
	} {
		if got := confirm(tt.keys...); got != tt.want {
			t.Errorf("confirm %v = %v, want %v", tt.keys, got, tt.want)
		}
	}
	if m.quitting {
		t.Fatal("ctrl+c in a prompt quit")
	}

	type result struct {
		v   string
		err error
	}
	input := func(keys ...string) result {
		got := make(chan result, 1)
		go func() {
			v, err := ui.Input(context.Background(), "Name", "your name")
			got <- result{v, err}
		}()
		m.handleUIRequest(nextUIRequest(t, m))
		for _, k := range keys {
			m.handleKey(press(k))
		}
		return <-got
	}
	if r := input("b", "o", "b", "backspace", "enter"); r.v != "bo" || r.err != nil {
		t.Errorf("input = %+v", r)
	}
	if r := input("x", "esc"); r.v != "" || !errors.Is(r.err, ErrDismissed) {
		t.Errorf("dismissed input = %+v", r)
	}
	// Pasted text goes into the prompt, not the editor.
	got := make(chan result, 1)
	go func() {
		v, err := ui.Input(context.Background(), "Name", "")
		got <- result{v, err}
	}()
	m.handleUIRequest(nextUIRequest(t, m))
	m.Update(tea.PasteMsg{Content: "pasted"})
	m.handleKey(press("enter"))
	if r := <-got; r.v != "pasted" || m.input.Value() != "" {
		t.Errorf("paste: prompt %q, editor %q", r.v, m.input.Value())
	}
}

// TestNotifyAndStatus checks the extension calls that show without
// asking.
func TestNotifyAndStatus(t *testing.T) {
	m, _ := newTestModel(t)
	ui := UI{m: m}
	do := func(f func()) {
		done := make(chan struct{})
		go func() { f(); close(done) }()
		m.handleUIRequest(nextUIRequest(t, m))
		<-done
	}
	do(func() { ui.Notify("", "hello") })
	do(func() { ui.Notify("error", "broke") })
	if got := strings.Join(notices(m), "|"); got != "info: hello|error: broke" {
		t.Errorf("notices = %q", got)
	}
	do(func() { ui.SetStatus("build", "ok") })
	if m.statuses["build"] != "ok" {
		t.Errorf("statuses = %v", m.statuses)
	}
	do(func() { ui.SetStatus("build", "") })
	if _, ok := m.statuses["build"]; ok {
		t.Errorf("status not cleared: %v", m.statuses)
	}
}

// TestWithdrawnBeforeShown checks that a prompt whose asker gave up before
// the TUI got to it never opens.
func TestWithdrawnBeforeShown(t *testing.T) {
	m, _ := newTestModel(t)
	done := make(chan struct{})
	close(done)
	m.handleUIRequest(uiRequestMsg{kind: "confirm", id: 1, title: "late", done: done})
	if m.dlg != nil || len(m.prompts) != 0 {
		t.Errorf("a withdrawn prompt opened: %+v", m.dlg)
	}
}

func TestCloseReason(t *testing.T) {
	bare, cancel := context.WithCancel(context.Background())
	cancel()
	by, cancel2 := context.WithCancelCause(context.Background())
	cancel2(&events.Cancelled{By: events.ByUser})
	other, cancel3 := context.WithCancelCause(context.Background())
	cancel3(errors.New("timed out"))
	for _, tt := range []struct {
		ctx  context.Context
		want string
	}{
		{bare, "no longer needed"},
		{by, (&events.Cancelled{By: events.ByUser}).Error()},
		{other, "timed out"},
	} {
		if got := closeReason(tt.ctx); got != tt.want {
			t.Errorf("closeReason = %q, want %q", got, tt.want)
		}
	}
}

// TestApprovalReasonClosesWithPrompt checks that withdrawing an approval
// prompt also closes the reason box that replaced it.
func TestApprovalReasonClosesWithPrompt(t *testing.T) {
	m, _ := newTestModel(t)
	ui := UI{m: m}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = ui.Approve(ctx, events.ApprovalRequest{ID: "c", Tool: "bash", Class: events.ClassBash, Command: "make"})
	}()
	m.handleUIRequest(nextUIRequest(t, m))
	m.handleKey(press("down"))
	m.handleKey(press("enter"))
	if m.dlg == nil || m.dlg.title != "No, because" {
		t.Fatalf("dialog = %+v", m.dlg)
	}
	cancel()
	m.handleUIRequest(nextUIRequest(t, m))
	if m.dlg != nil {
		t.Errorf("the reason box is still open: %+v", m.dlg)
	}
}

// TestApprovalCardLongCommand checks that a long command is cut to the
// rows the card has, saying how many lines are left out.
func TestApprovalCardLongCommand(t *testing.T) {
	m, _ := newTestModel(t)
	m.width, m.height = 100, 30
	var lines []string
	for i := range 20 {
		lines = append(lines, "echo "+string(rune('a'+i)))
	}
	cmd := strings.Join(lines, "\n")
	for _, tt := range []struct {
		class, tool string
	}{{events.ClassBash, "bash"}, {events.ClassOther, "deploy"}} {
		m.dlg = &dialog{kind: "approve", title: "Run?", message: cmd, session: "always", approval: &events.ApprovalRequest{Tool: tt.tool, Class: tt.class}}
		view := ansi.Strip(strings.Join(m.dialogView(), "\n"))
		// maxRows = 30/2 - 6 = 9.
		if !strings.Contains(view, "echo i") || strings.Contains(view, "echo j") || !strings.Contains(view, "... 11 more lines") {
			t.Errorf("%s card:\n%s", tt.class, view)
		}
		// Exactly 9 lines fit.
		m.dlg.message = strings.Join(lines[:9], "\n")
		if view := ansi.Strip(strings.Join(m.dialogView(), "\n")); !strings.Contains(view, "echo i") || strings.Contains(view, "more lines") {
			t.Errorf("%s card of 9 lines:\n%s", tt.class, view)
		}
	}
}

// TestSelectEnterWithNoMatches checks that Enter on a select prompt whose
// filter matches nothing keeps the picker open with the extension still
// waiting, and that closing it then answers the extension (as dismissed).
func TestSelectEnterWithNoMatches(t *testing.T) {
	m, _ := newTestModel(t)
	ui := UI{m: m}
	got := make(chan error, 1)
	go func() {
		_, err := ui.Select(context.Background(), "Pick", []string{"a", "b"})
		got <- err
	}()
	m.handleUIRequest(nextUIRequest(t, m))
	m.handleKey(press("z"))
	m.handleKey(press("enter"))
	if m.picker == nil {
		t.Fatal("Enter with no matches closed the picker")
	}
	select {
	case err := <-got:
		t.Fatalf("Select answered %v while the picker is open", err)
	default:
	}
	m.handleKey(press("esc"))
	if m.picker != nil {
		t.Fatal("the picker is still open")
	}
	select {
	case err := <-got:
		if !errors.Is(err, ErrDismissed) {
			t.Errorf("err = %v, want ErrDismissed", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("Select got no answer")
	}
	if len(m.prompts) != 0 {
		t.Errorf("prompts left open: %v", m.prompts)
	}
}

// TestModelPickerEnterWithNoMatches checks that a built-in picker also
// stays open on Enter when nothing matches.
func TestModelPickerEnterWithNoMatches(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/model")
	if m.picker == nil {
		t.Fatal("no picker")
	}
	m.handleKey(press("z"))
	m.handleKey(press("z"))
	m.handleKey(press("enter"))
	if m.picker == nil {
		t.Error("Enter with no matches closed /model")
	}
}

// TestApprovalCardParts checks what an approval card shows for each kind
// of call: the arguments of an extension tool, and no failure note when
// the preview worked.
func TestApprovalCardParts(t *testing.T) {
	m, _ := newTestModel(t)
	m.width, m.height = 100, 30
	m.dlg = &dialog{kind: "approve", title: "Run deploy?", message: `{"env":"staging"}`, session: "always deploy", approval: &events.ApprovalRequest{Tool: "deploy", Class: events.ClassOther}}
	got := ansi.Strip(strings.Join(m.dialogView(), "\n"))
	for _, want := range []string{"? Run deploy?", `{"env":"staging"}`, "> No, and end the turn", "  No, and say why", "  Yes", "  always deploy", "↑/↓ choose · enter: confirm · esc: no"} {
		if !strings.Contains(got, want) {
			t.Errorf("card lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "would fail") {
		t.Errorf("card has a failure note:\n%s", got)
	}
	m.dlg.sel = 2
	if got := ansi.Strip(strings.Join(m.dialogView(), "\n")); !strings.Contains(got, "> Yes") || !strings.Contains(got, "  No, and end the turn") {
		t.Errorf("selection not drawn:\n%s", got)
	}
}

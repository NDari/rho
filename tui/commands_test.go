package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho/core/agent"
	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/prompt"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/session"
	"github.com/NDari/rho/core/tools"
)

// newTwoModelTest is newTestModel with a second model, "m2", configured
// and sessions saved on disk.
func newTwoModelTest(t *testing.T, steps ...fake.Step) (*Model, *agent.Agent) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.Providers["fake"] = config.Provider{Type: config.ProviderOpenAICompat, BaseURL: "http://x"}
	model := config.Model{ID: "m", Provider: "fake", ContextWindow: 100000, MaxOutput: 1000}
	cfg.Models = []config.Model{model, {ID: "m2", Provider: "fake"}}
	paths := config.Paths{Home: filepath.Join(dir, "home"), Cwd: dir, ProjectRoot: dir, ProjectDir: filepath.Join(dir, ".rho")}
	a := &app.App{Config: cfg, Paths: paths}
	a.Agent = agent.New(agent.Options{
		Config:    cfg,
		Paths:     paths,
		Session:   a.NewSession(),
		Providers: fakeProviders{"fake": fake.New("fake", steps...)},
		Model:     model,
		Tools:     tools.Builtins(),
	})
	t.Cleanup(func() { _ = a.Agent.Session().Close() })
	m := New(a)
	m.width, m.height = 80, 24
	return m, a.Agent
}

// runTurn sends text as a prompt, waits for the turn and applies its
// events.
func runTurn(t *testing.T, m *Model, ag *agent.Agent, text string) {
	t.Helper()
	if err := ag.Run(context.Background(), provider.UserText(text)); err != nil {
		t.Fatal(err)
	}
	drainEvents(m)
}

// runCmd runs a command and the background work it starts, as the Bubble
// Tea loop would.
func runCmd(m *Model, line string) {
	cmd := m.runCommand(line)
	runAsync(m, cmd)
}

// runAsync runs cmd and feeds an asyncResultMsg it returns back into the
// model, along with any asyncResultMsg that its done step returns.
func runAsync(m *Model, cmd tea.Cmd) {
	for cmd != nil {
		msg, ok := cmd().(asyncResultMsg)
		if !ok {
			return
		}
		_, cmd = m.Update(msg)
	}
}

func lastText(m *Model) *textItem {
	for i := len(m.items) - 1; i >= 0; i-- {
		if ti, ok := m.items[i].(*textItem); ok {
			return ti
		}
	}
	return nil
}

// TestCommandsWaitForIdle checks that commands that change the session or
// the model refuse to run while the agent works.
func TestCommandsWaitForIdle(t *testing.T) {
	for _, name := range []string{"model", "model m2", "new", "resume", "rewind", "fork", "tree", "aside", "back", "back --summarize", "compact", "config", "reload", "extensions"} {
		t.Run(name, func(t *testing.T) {
			m, _ := newTestModel(t)
			m.ext = &fakeExt{}
			m.busy = true
			if cmd := m.runCommand("/" + name); cmd != nil {
				t.Error("the command returned work to do")
			}
			cmdName, _, _ := strings.Cut(name, " ")
			if want := "warn: /" + cmdName + " is not available while the agent is working (esc to cancel)"; lastNotice(m) != want {
				t.Errorf("notice = %q, want %q", lastNotice(m), want)
			}
			if m.picker != nil || m.dlg != nil {
				t.Error("a picker or dialog opened")
			}
		})
	}
}

// TestCommandsWhileBusy checks the commands that do work while the agent
// is busy.
func TestCommandsWhileBusy(t *testing.T) {
	m, _ := newTestModel(t)
	m.busy = true
	for _, c := range []struct{ line, page string }{{"/help", "overview"}, {"/docs", "overview"}, {"/keys", "keys"}, {"/keybindings", "keys"}} {
		m.runCommand(c.line)
		if m.docs == nil || m.docs.man.Pages[m.docs.page].Name != c.page {
			t.Errorf("%s: docs %+v", c.line, m.docs)
		}
		m.docs = nil
	}
	m.runCommand("/context")
	if ti := lastText(m); ti == nil || ti.title != "Context" {
		t.Errorf("/context: %+v", ti)
	}
}

func TestQuitCommands(t *testing.T) {
	for _, name := range []string{"/quit", "/exit", "/q"} {
		m, _ := newTestModel(t)
		if cmd := m.runCommand(name); cmd == nil || !m.quitting {
			t.Errorf("%s did not quit", name)
		}
	}
}

// TestDocsListCommands checks that the docs' Overview page lists every
// command, including prompt templates, in name order, and that /help is
// not offered in completion.
func TestDocsListCommands(t *testing.T) {
	m, _ := newTestModel(t)
	m.app.Templates = []prompt.Template{{Name: "review", Description: "review a file"}}
	m.app.Config.TUI.Commands = map[string]config.Command{"diff": {Run: "git diff", Description: "show the diff"}, "log": {Run: "tig"}}
	m.runCommand("/docs")
	body := m.docs.man.Pages[0].Body
	_, list, ok := strings.Cut(body, "## Commands\n\n| Command | What it does |\n|---|---|\n")
	if !ok {
		t.Fatalf("no command list:\n%s", body)
	}
	list, _, _ = strings.Cut(list, "\n\n")
	var names []string
	for _, l := range strings.Split(list, "\n") {
		name, _, _ := strings.Cut(strings.TrimPrefix(l, "| "), " ")
		names = append(names, name)
	}
	want := "/aside,/back,/clear,/compact,/config,/context,/copy,/docs,/export,/extensions,/fork,/keybindings,/label,/model,/new,/quit,/reload,/resume,/review,/rewind,/shell,/theme,/tree"
	if got := strings.Join(names, ","); got != want {
		t.Errorf("commands = %s\nwant       %s", got, want)
	}
	for _, line := range []string{"| /review | review a file (prompt template) |", "| /quit | exit Rho |", "| :diff | show the diff |", "| :log | run tig |"} {
		if !strings.Contains(body, line) {
			t.Errorf("overview lacks %q", line)
		}
	}
	for _, c := range m.commandList() {
		if c.name == "help" {
			t.Error("/help is offered in completion")
		}
	}
}

// TestTemplateCommand checks that a prompt template is expanded with its
// arguments and sent.
func TestTemplateCommand(t *testing.T) {
	var got string
	m, ag := newTestModel(t, fake.Step{Text: "ok", Check: func(r provider.Request) {
		got = r.Messages[len(r.Messages)-1].TextContent()
	}})
	m.app.Templates = []prompt.Template{{Name: "review", Body: "Review $1 for $2."}}
	m.runCommand("/review main.go bugs")
	ag.Wait()
	if got != "Review main.go for bugs." {
		t.Errorf("sent %q", got)
	}
}

// fakeExt is an extension layer with fixed commands and extensions.
type fakeExt struct {
	cmds    []ExtensionCommand
	list    []ExtensionInfo
	runErr  error
	ran     []string
	toggled []string
	note    string
	reloads int
}

func (f *fakeExt) Commands() []ExtensionCommand { return f.cmds }
func (f *fakeExt) Run(_ context.Context, name, args string) error {
	f.ran = append(f.ran, name+"("+args+")")
	return f.runErr
}
func (f *fakeExt) Describe() string { return "extension report" }
func (f *fakeExt) Reload(context.Context) error {
	f.reloads++
	return nil
}
func (f *fakeExt) List() []ExtensionInfo { return f.list }
func (f *fakeExt) SetEnabled(_ context.Context, id string, on bool) (string, error) {
	f.toggled = append(f.toggled, fmt.Sprintf("%s=%v", id, on))
	for i := range f.list {
		if f.list[i].ID == id {
			f.list[i].Disabled = !on
			f.list[i].Status = map[bool]string{true: "running", false: "disabled"}[on]
		}
	}
	return f.note, nil
}

// TestExtensionCommand checks that an extension command runs with its
// arguments and that its error is shown.
func TestExtensionCommand(t *testing.T) {
	m, _ := newTestModel(t)
	ext := &fakeExt{cmds: []ExtensionCommand{{Name: "lint"}}}
	m.ext = ext
	runCmd(m, "/lint  fix all ")
	if got := strings.Join(ext.ran, ","); got != "lint(fix all)" {
		t.Errorf("ran %q", got)
	}
	if n := notices(m); len(n) != 0 {
		t.Errorf("notices = %q", n)
	}
	ext.runErr = errors.New("lint failed")
	runCmd(m, "/lint")
	if got := lastNotice(m); got != "error: lint failed" {
		t.Errorf("notice = %q", got)
	}
	// Unknown names still say so with extensions on.
	runCmd(m, "/lin")
	if got := lastNotice(m); got != "error: unknown command /lin (see /docs)" {
		t.Errorf("notice = %q", got)
	}
}

func TestExtensionsCommand(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/extensions")
	if got := lastNotice(m); got != "info: extensions are turned off for this run" {
		t.Errorf("without extensions: %q", got)
	}

	// No extensions found: the report is shown.
	m.ext = &fakeExt{}
	m.runCommand("/extensions")
	if ti := lastText(m); m.picker != nil || ti == nil || ti.body != "extension report" {
		t.Errorf("empty list: picker %v, text %+v", m.picker, ti)
	}

	ext := &fakeExt{list: []ExtensionInfo{
		{ID: "a", Name: "alpha", Kind: "yaegi", Status: "running", Tools: 2, Hooks: 1},
		{ID: "b", Name: "beta-ext", Kind: "exec", Project: true, Status: "failed", Err: "exit 1", Commands: 1},
		{ID: "c", Name: "gamma", Kind: "exec", Status: "disabled", Disabled: true},
	}}
	m.ext = ext
	m.runCommand("/extensions")
	if m.picker == nil {
		t.Fatal("no picker")
	}
	var rows []string
	for _, it := range m.picker.items {
		rows = append(rows, it.title+" | "+it.detail)
	}
	want := []string{
		"alpha     on     | yaegi, global · 2 tools, 1 hook",
		"beta-ext  failed | exec, project · 1 command · exit 1",
		"gamma     off    | exec, global",
	}
	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
	}
	// Enter on alpha (on) turns it off; on gamma (off) turns it on.
	before := len(notices(m))
	runAsync(m, m.handleKey(press("enter")))
	m.handleKey(press("end"))
	runAsync(m, m.handleKey(press("enter")))
	if got := strings.Join(ext.toggled, ","); got != "a=false,c=true" {
		t.Errorf("toggled %q", got)
	}
	if m.flash != "gamma on (saved)" {
		t.Errorf("flash = %q", m.flash)
	}
	if it, _ := m.picker.current(); !strings.HasPrefix(it.title, "gamma     on") {
		t.Errorf("row not refreshed: %q", it.title)
	}
	if n := notices(m); len(n) != before {
		t.Errorf("notices = %q", n)
	}
	// A note from turning one on or off is shown as a warning.
	ext.note = "the project config turns it back on"
	runAsync(m, m.handleKey(press("enter")))
	if got := lastNotice(m); got != "warn: the project config turns it back on" {
		t.Errorf("notice = %q", got)
	}
	// Tab shows the report and closes the list.
	m.handleKey(press("tab"))
	if ti := lastText(m); m.picker != nil || ti == nil || ti.body != "extension report" {
		t.Errorf("tab: picker %v, text %+v", m.picker, ti)
	}
}

func TestReloadCommand(t *testing.T) {
	m, _ := newTestModel(t)
	runCmd(m, "/reload")
	if got := lastNotice(m); got != "info: reloaded skills, prompt templates and context files" {
		t.Errorf("without extensions: %q", got)
	}
	ext := &fakeExt{}
	m.ext = ext
	runCmd(m, "/reload")
	if ext.reloads != 1 {
		t.Errorf("reloads = %d", ext.reloads)
	}
	if got := lastNotice(m); got != "info: reloaded extensions, skills, prompt templates and context files" {
		t.Errorf("with extensions: %q", got)
	}
}

func TestLabelCommand(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "answer"})
	m.runCommand("/label v1")
	if got := lastNotice(m); got != "warn: nothing to label yet" {
		t.Errorf("empty session: %q", got)
	}
	runTurn(t, m, ag, "question")
	leaf := ag.Session().Leaf()
	m.runCommand("/label  v1 ")
	if got := lastNotice(m); got != "info: labeled: v1" {
		t.Errorf("notice = %q", got)
	}
	if got := ag.Session().Labels()[leaf]; got != "v1" {
		t.Errorf("label = %q", got)
	}
	m.runCommand("/label")
	if got := lastNotice(m); got != "info: label removed" {
		t.Errorf("notice = %q", got)
	}
	if got := ag.Session().Labels()[leaf]; got != "" {
		t.Errorf("label = %q after removing", got)
	}
}

func TestCopyCommand(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "the answer"})
	if cmd := m.runCommand("/copy"); cmd != nil || lastNotice(m) != "warn: nothing to copy" {
		t.Errorf("empty: cmd %v, notice %q", cmd, lastNotice(m))
	}
	runTurn(t, m, ag, "q")
	cmd := m.runCommand("/copy")
	if cmd == nil {
		t.Fatal("no clipboard command")
	}
	if got := fmt.Sprint(cmd()); got != "the answer" {
		t.Errorf("copied %q", got)
	}
	if m.flash != "copied to clipboard" {
		t.Errorf("flash = %q", m.flash)
	}
	if got := fmt.Sprint(m.runCommand("/copy all")()); got != "## user\n\nq\n\n## assistant\n\nthe answer\n\n" {
		t.Errorf("copied all %q", got)
	}
}

func TestExportCommand(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "answer"})
	runTurn(t, m, ag, "q")
	m.runCommand("/export out.html")
	want := filepath.Join(m.app.Paths.Cwd, "out.html")
	if got := lastNotice(m); got != "info: exported to "+want {
		t.Errorf("notice = %q", got)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
	m.runCommand("/export " + filepath.Join(m.app.Paths.Cwd, "missing", "dir", "x.html"))
	if got := lastNotice(m); !strings.HasPrefix(got, "error: export failed: ") {
		t.Errorf("notice = %q", got)
	}
}

func TestModelCommand(t *testing.T) {
	m, ag := newTwoModelTest(t)
	m.runCommand("/model")
	if m.picker == nil {
		t.Fatal("no picker")
	}
	var rows []string
	for _, it := range m.picker.items {
		rows = append(rows, it.title+" | "+it.detail)
	}
	if got, want := strings.Join(rows, "\n"), "m | fake · 100.0k ctx · current\nm2 | fake"; got != want {
		t.Errorf("rows:\n%s\nwant:\n%s", got, want)
	}
	m.handleKey(press("down"))
	m.handleKey(press("enter"))
	if m.picker != nil || ag.Model().ID != "m2" {
		t.Errorf("model = %q, picker %v", ag.Model().ID, m.picker)
	}
	drainEvents(m)
	if got := lastNotice(m); got != "info: model: m2" {
		t.Errorf("notice = %q", got)
	}
	m.runCommand("/model m")
	if ag.Model().ID != "m" {
		t.Errorf("model = %q", ag.Model().ID)
	}
	m.runCommand("/model nosuch")
	if got := lastNotice(m); !strings.HasPrefix(got, "error: ") || ag.Model().ID != "m" {
		t.Errorf("unknown model: notice %q, model %q", got, ag.Model().ID)
	}
}

// TestNewCommand checks that /new starts an empty session and says so
// after the transcript reloads.
func TestNewCommand(t *testing.T) {
	m, ag := newTwoModelTest(t, fake.Step{Text: "answer"})
	runTurn(t, m, ag, "q")
	old := ag.Session().Path()
	m.runCommand("/new")
	drainEvents(m)
	if ag.Session().Path() == old || ag.Session().Leaf() != "" {
		t.Error("no new session")
	}
	if got := strings.Join(notices(m), "|"); got != "info: new session" {
		t.Errorf("notices = %q", got)
	}
}

// TestClearCommand checks that /clear empties the conversation in the same
// session file, keeps the model and the earlier messages, and drops the
// output attached for the next message, also that of a line still running.
func TestClearCommand(t *testing.T) {
	m, ag := newTwoModelTest(t, fake.Step{Text: "answer"}, fake.Step{Text: "second answer"})
	m.runCommand("/clear")
	if got := lastNotice(m); got != "info: the conversation is already empty" {
		t.Errorf("empty conversation: notice %q", got)
	}
	m.runCommand("/model m2")
	runTurn(t, m, ag, "q")
	path, old := ag.Session().Path(), ag.Session().Leaf()
	m.attached = []app.CommandOutput{{Line: "ls", Text: "a\nExit code: 0"}}
	running := m.sessionGen
	m.runCommand("/clear")
	drainEvents(m)
	if ag.Session().Path() != path || ag.Session().Leaf() != "" || len(ag.Session().BuildContext().Messages) != 0 {
		t.Errorf("not cleared: path %q, leaf %q", ag.Session().Path(), ag.Session().Leaf())
	}
	if _, ok := ag.Session().Get(old); !ok {
		t.Error("the earlier messages are gone")
	}
	if ag.Model().ID != "m2" {
		t.Errorf("model = %q, want m2", ag.Model().ID)
	}
	if got := strings.Join(notices(m), "|"); got != "info: conversation cleared (/tree shows the earlier messages)" {
		t.Errorf("notices = %q", got)
	}
	if len(m.attached) != 0 {
		t.Errorf("attached = %+v", m.attached)
	}
	m.finishCommand(commandDoneMsg{out: app.CommandOutput{Line: "ls"}, item: &toolItem{}, gen: running})
	if len(m.attached) != 0 {
		t.Errorf("output of a line started before /clear attached: %+v", m.attached)
	}
	runTurn(t, m, ag, "fresh")
	if cv := ag.Session().BuildContext(); len(cv.Messages) != 2 || cv.Model != "m2" {
		t.Errorf("after /clear: %d messages on model %q, want 2 on m2", len(cv.Messages), cv.Model)
	}
}

// TestResumeCommand checks that /resume lists the other sessions in the
// directory and opens the one picked.
func TestResumeCommand(t *testing.T) {
	m, ag := newTwoModelTest(t, fake.Step{Text: "first answer"}, fake.Step{Text: "second answer"})
	m.runCommand("/resume")
	if got := lastNotice(m); got != "info: no other sessions in this directory" || m.picker != nil {
		t.Errorf("no sessions: notice %q, picker %v", got, m.picker)
	}
	runTurn(t, m, ag, "first question")
	first := ag.Session().Path()
	m.runCommand("/new")
	drainEvents(m)
	runTurn(t, m, ag, "second question")
	m.runCommand("/resume")
	if m.picker == nil || len(m.picker.items) != 1 {
		t.Fatalf("picker = %+v", m.picker)
	}
	it := m.picker.items[0]
	if it.title != "first question" || it.value != first || !strings.Contains(it.detail, " · 2 msgs · ") || !strings.HasSuffix(it.detail, " · m") {
		t.Errorf("row = %+v", it)
	}
	m.handleKey(press("enter"))
	drainEvents(m)
	if ag.Session().Path() != first {
		t.Errorf("session = %q, want %q", ag.Session().Path(), first)
	}
	var users []string
	for _, it := range m.items {
		if u, ok := it.(*userItem); ok {
			users = append(users, u.text)
		}
	}
	if strings.Join(users, ",") != "first question" {
		t.Errorf("transcript users = %q", users)
	}
}

// TestRewindCommand checks that /rewind lists the user messages newest
// first and puts the chosen one back in the editor.
func TestRewindCommand(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "a1"}, fake.Step{Text: "a2"})
	m.runCommand("/rewind")
	if got := lastNotice(m); got != "info: nothing to rewind" {
		t.Errorf("empty: %q", got)
	}
	runTurn(t, m, ag, "first  question")
	runTurn(t, m, ag, "second")
	m.runCommand("/rewind")
	if m.picker == nil {
		t.Fatal("no picker")
	}
	var titles []string
	for _, it := range m.picker.items {
		titles = append(titles, it.title)
		if !strings.HasPrefix(it.detail, "user · ") {
			t.Errorf("detail = %q", it.detail)
		}
	}
	if got := strings.Join(titles, "|"); got != "second|first question" {
		t.Errorf("titles = %q", got)
	}
	m.handleKey(press("down"))
	m.handleKey(press("enter"))
	drainEvents(m)
	if got := m.input.Value(); got != "first  question" {
		t.Errorf("input = %q", got)
	}
	if got := strings.Join(notices(m), "|"); got != "banner: Rewound the conversation. Files on disk were NOT reverted." {
		t.Errorf("notices = %q", got)
	}
	if n := len(ag.Session().BuildContext().Messages); n != 0 {
		t.Errorf("%d messages left after rewinding to the first", n)
	}
}

// TestForkCommand checks that /fork copies the path up to the chosen
// message into a new session.
func TestForkCommand(t *testing.T) {
	m, ag := newTwoModelTest(t, fake.Step{Text: "a1"}, fake.Step{Text: "a2"})
	m.runCommand("/fork")
	if got := lastNotice(m); got != "info: nothing to fork" {
		t.Errorf("empty: %q", got)
	}
	runTurn(t, m, ag, "q1")
	runTurn(t, m, ag, "q2")
	old := ag.Session().Path()
	m.runCommand("/fork")
	if m.picker == nil {
		t.Fatal("no picker")
	}
	var titles []string
	for _, it := range m.picker.items {
		titles = append(titles, it.title)
	}
	if got := strings.Join(titles, "|"); got != "a2|q2|a1|q1" {
		t.Errorf("titles = %q", got)
	}
	// Fork from a1: the new session has q1 and a1.
	m.handleKey(press("down"))
	m.handleKey(press("down"))
	m.handleKey(press("enter"))
	drainEvents(m)
	s := ag.Session()
	if s.Path() == old {
		t.Fatal("still on the old session")
	}
	var texts []string
	for _, msg := range s.BuildContext().Messages {
		texts = append(texts, msg.TextContent())
	}
	if got := strings.Join(texts, "|"); got != "q1|a1" {
		t.Errorf("forked messages = %q", got)
	}
	if got := lastNotice(m); got != "info: forked into a new session: "+shortenHome(s.Path()) {
		t.Errorf("notice = %q", got)
	}

	// A leaf that is not a message (a side-conversation start) is offered
	// as the current position.
	if err := ag.StartAside(); err != nil {
		t.Fatal(err)
	}
	drainEvents(m)
	m.runCommand("/fork")
	if m.picker == nil || m.picker.items[0].title != "Current position (everything so far)" || m.picker.items[0].value != ag.Session().Leaf() {
		t.Errorf("first row = %+v", m.picker.items[0])
	}
}

// TestTreeCommand checks the /tree rows, that the cursor starts on the
// current entry, labelling with ctrl+l and checking out with enter.
func TestTreeCommand(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "a1"}, fake.Step{Text: "a2"})
	m.runCommand("/tree")
	if got := lastNotice(m); got != "info: the session is empty" {
		t.Errorf("empty: %q", got)
	}
	runTurn(t, m, ag, "q1")
	runTurn(t, m, ag, "q2")
	m.runCommand("/tree")
	p := m.picker
	if p == nil {
		t.Fatal("no picker")
	}
	var titles []string
	for _, it := range p.items {
		titles = append(titles, it.title)
	}
	if got := strings.Join(titles, "|"); got != "› q1|  a1|› q2|  a2" {
		t.Errorf("titles = %q", got)
	}
	if p.cursor != 3 || !strings.HasPrefix(p.items[3].detail, "● current · ") || !strings.HasPrefix(p.items[0].detail, "│ ") {
		t.Errorf("cursor %d, details %q / %q", p.cursor, p.items[3].detail, p.items[0].detail)
	}

	// Label a1.
	m.handleKey(press("up"))
	m.handleKey(press("up"))
	a1 := p.items[1].value.(string)
	m.handleKey(press("ctrl+l"))
	if m.picker != nil || m.dlg == nil || m.dlg.kind != "input" || m.dlg.title != "Label" {
		t.Fatalf("ctrl+l: picker %v, dialog %+v", m.picker, m.dlg)
	}
	typeText(m, "good")
	m.handleKey(press("enter"))
	if got := ag.Session().Labels()[a1]; got != "good" {
		t.Errorf("label = %q", got)
	}

	// The label shows, and is offered for editing next time.
	m.runCommand("/tree")
	if d := m.picker.items[1].detail; !strings.HasPrefix(d, "🏷 good · │ ") {
		t.Errorf("detail = %q", d)
	}
	m.picker.cursor = 1
	m.handleKey(press("ctrl+l"))
	if got := m.dlg.input.Value(); got != "good" {
		t.Errorf("label offered = %q", got)
	}
	m.handleKey(press("esc"))
	if got := ag.Session().Labels()[a1]; got != "good" {
		t.Errorf("esc changed the label to %q", got)
	}

	// Check out a1.
	m.runCommand("/tree")
	m.picker.cursor = 1
	m.handleKey(press("enter"))
	drainEvents(m)
	if ag.Session().Leaf() != a1 {
		t.Errorf("leaf = %q, want %q", ag.Session().Leaf(), a1)
	}
	if got := lastNotice(m); got != "banner: Moved to another point in the conversation. Files on disk were NOT changed." {
		t.Errorf("notice = %q", got)
	}
}

func TestTreeTitle(t *testing.T) {
	tests := []struct {
		n    app.TreeNode
		want string
	}{
		{app.TreeNode{Kind: "user", Text: "fix\n the  bug"}, "› fix the bug"},
		{app.TreeNode{Kind: "assistant", Text: "done"}, "  done"},
		{app.TreeNode{Kind: app.NodeCompaction}, "⇣ compaction"},
		{app.TreeNode{Kind: app.NodeAsideStart}, "↪ side conversation"},
		{app.TreeNode{Kind: app.NodeAsideNote, Text: "use  v2"}, "↩ note: use v2"},
		{app.TreeNode{Kind: app.NodeModelChange, Text: "m2"}, "⚙ model: m2"},
		{app.TreeNode{Kind: "other", Text: "raw"}, "raw"},
	}
	for _, tt := range tests {
		if got := treeTitle(tt.n); got != tt.want {
			t.Errorf("treeTitle(%+v) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

// TestAsideCommands checks /aside and /back, and what shows that a side
// conversation is open.
func TestAsideCommands(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "a1"}, fake.Step{Text: "aside answer"}, fake.Step{Text: "the note"})
	m.width = 120
	runTurn(t, m, ag, "q1")
	m.runCommand("/back")
	if got := lastNotice(m); got != "error: not in a side conversation" {
		t.Errorf("/back outside: %q", got)
	}
	m.runCommand("/aside")
	drainEvents(m)
	if got := lastNotice(m); got != "warn: side conversation: read-only tools; nothing here joins the main conversation. /back to return." {
		t.Errorf("notice = %q", got)
	}
	if top := stripANSI(m.inputView()[0]); !strings.Contains(top, " side conversation (read-only) · /back to return ") {
		t.Errorf("input top = %q", top)
	}
	if line := stripANSI(m.statusLine()); !strings.Contains(line, " · aside") {
		t.Errorf("status line = %q", line)
	}
	m.runCommand("/aside")
	if got := lastNotice(m); !strings.HasPrefix(got, "error: already in a side conversation") {
		t.Errorf("second /aside: %q", got)
	}

	// /back --summarize puts the model's note in the editor for review.
	runCmd(m, "/back -s")
	if got := lastNotice(m); got != "error: the side conversation is empty" {
		t.Errorf("summarizing an empty side conversation: %q", got)
	}
	runTurn(t, m, ag, "aside question")
	cmd := m.runCommand("/back --summarize")
	if got := lastNotice(m); got != "info: summarizing the side conversation…" {
		t.Errorf("notice = %q", got)
	}
	runAsync(m, cmd)
	if got := m.input.Value(); got != "/back the note" {
		t.Errorf("input = %q", got)
	}
	if m.flash != "edit the note, then press enter" {
		t.Errorf("flash = %q", m.flash)
	}
	m.input.Reset()
	m.runCommand("/back keep it short")
	drainEvents(m)
	if ag.Session().BuildContext().Aside {
		t.Fatal("still in the side conversation")
	}
	var notes []string
	for _, it := range m.app.Transcript().Items {
		if it.Kind == app.ItemNote {
			notes = append(notes, it.Text)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "keep it short") {
		t.Errorf("notes = %q", notes)
	}
	if line := stripANSI(m.statusLine()); strings.Contains(line, "aside") {
		t.Errorf("status line = %q", line)
	}
}

// TestCompactCommand checks that /compact marks the TUI busy while it
// runs and shows its error.
func TestCompactCommand(t *testing.T) {
	m, _ := newTestModel(t)
	cmd := m.runCommand("/compact")
	if !m.busy || cmd == nil {
		t.Fatalf("busy %v, cmd %v", m.busy, cmd)
	}
	runAsync(m, cmd)
	if m.busy {
		t.Error("still busy after compaction")
	}
	if got := lastNotice(m); !strings.HasPrefix(got, "error: ") {
		t.Errorf("compacting an empty session: %q", got)
	}
}

func TestContextReport(t *testing.T) {
	m, ag := newTestModel(t, fake.Step{Text: "answer"})
	runTurn(t, m, ag, "question")
	m.app.Skills = []prompt.Skill{{Name: "deploy"}, {Name: "release"}}
	m.runCommand("/context")
	ti := lastText(m)
	if ti == nil {
		t.Fatal("no report")
	}
	r, err := ag.ContextReport()
	if err != nil {
		t.Fatal(err)
	}
	var builtin bool
	for _, p := range r.Parts {
		src := p.Path
		if src == "" {
			src, builtin = "built-in", true
		}
		row := fmt.Sprintf("| %s | %s | %s |\n", p.Name, shortenHome(src), humanTokens(p.Tokens))
		if !strings.Contains(ti.body, row) {
			t.Errorf("report lacks %q:\n%s", row, ti.body)
		}
	}
	if !builtin {
		t.Error("no built-in part to check")
	}
	for _, want := range []string{
		"| Part | Source | Tokens |\n|---|---|---|\n",
		fmt.Sprintf("| Tool definitions | %d tools | %s |\n", len(ag.Tools()), humanTokens(r.ToolTokens)),
		fmt.Sprintf("| Conversation | 2 messages | %s |\n", humanTokens(r.MessageTokens)),
		fmt.Sprintf("| **Total (estimate)** | | **%s** |\n", humanTokens(r.Total)),
		fmt.Sprintf("\nContext window: 100.0k tokens (%.0f%% used).", float64(r.Total)*100/100000),
		"\nSkills: deploy, release\n",
	} {
		if !strings.Contains(ti.body, want) {
			t.Errorf("report lacks %q:\n%s", want, ti.body)
		}
	}

	// No skills: no skills line.
	m2, _ := newTestModel(t)
	m2.runCommand("/context")
	if body := lastText(m2).body; strings.Contains(body, "Skills:") {
		t.Errorf("report:\n%s", body)
	}
}

func TestPathMessagesTitles(t *testing.T) {
	m, _ := newTestModel(t)
	s := m.agent.Session()
	add := func(msg provider.Message) string {
		e, err := s.Append(session.Entry{Type: session.TypeMessage, Message: &msg})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	add(provider.UserText("hi\nthere"))
	calls := provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockToolCall, CallID: "c", Name: "grep", Args: []byte(`{}`)}}}
	id := add(calls)
	add(provider.Message{Role: provider.RoleAssistant})
	if err := m.agent.Label(id, "here"); err != nil {
		t.Fatal(err)
	}
	items := m.pathMessages(provider.RoleUser, provider.RoleAssistant)
	if len(items) != 3 {
		t.Fatalf("%d rows", len(items))
	}
	// Newest first; the detail is the role and time, after the label.
	want := []struct{ title, detail string }{
		{"(empty)", "assistant · "},
		{"[tool calls: grep…]", "🏷 here · assistant · "},
		{"hi there", "user · "},
	}
	for i, w := range want {
		if items[i].title != w.title || !strings.HasPrefix(items[i].detail, w.detail) {
			t.Errorf("row %d = %q / %q, want %q / %q...", i, items[i].title, items[i].detail, w.title, w.detail)
		}
	}
}

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/session"
)

func newTestApp(t *testing.T) (*App, *session.Session) {
	t.Helper()
	t.Setenv("RHO_HOME", t.TempDir())
	a, err := New(Options{Cwd: t.TempDir(), Model: "openai/test-model", NoExtensions: true})
	if err != nil {
		t.Fatal(err)
	}
	s := a.Agent.Session()
	t.Cleanup(func() { _ = s.Close() }) // Windows cannot remove open files
	return a, s
}

func appendMsg(t *testing.T, s *session.Session, m provider.Message) string {
	t.Helper()
	e, err := s.AppendMessage(m)
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func TestTranscript(t *testing.T) {
	a, s := newTestApp(t)
	user := provider.UserText("look at @a.go")
	user.Content = append(user.Content, provider.Text("<file path=\"a.go\">\npackage a\n</file>"))
	appendMsg(t, s, user)
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockThinking, Text: "hmm"},
		{Type: provider.BlockToolCall, ID: "c1", Name: "edit", Args: json.RawMessage(`{"path":"a.go"}`)},
	}})
	disp, _ := json.Marshal(events.Display{Kind: "diff", Path: "a.go", Diff: &events.Diff{Added: 1}})
	result := provider.Message{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("c1", "ok", false)}}
	if _, err := s.Append(session.Entry{Type: session.TypeMessage, Message: &result, Display: disp}); err != nil {
		t.Fatal(err)
	}
	// An assistant message with only a tool call shows just the tool.
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockToolCall, ID: "c2", Name: "bash"},
	}})
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("done")}})

	tr := a.Transcript()
	var kinds []string
	for _, it := range tr.Items {
		kinds = append(kinds, it.Kind)
	}
	want := []string{ItemUser, ItemAssistant, ItemTool, ItemTool, ItemAssistant}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	if u := tr.Items[0]; u.Text != "look at @a.go" || !reflect.DeepEqual(u.Attached, []string{"a.go"}) {
		t.Errorf("user item = %+v", u)
	}
	if tr.Items[1].Thinking != "hmm" {
		t.Errorf("thinking = %q", tr.Items[1].Thinking)
	}
	tc := tr.Items[2].Tool
	if tc.Name != "edit" || tc.Result != "ok" || !tc.Done || tc.Display == nil || tc.Display.Diff.Added != 1 {
		t.Errorf("tool = %+v", tc)
	}
	if c2 := tr.Items[3].Tool; c2.Done {
		t.Errorf("unanswered tool call is done: %+v", c2)
	}
	if tr.Aside {
		t.Error("aside set on the main branch")
	}
}

func TestPathMessagesAndTree(t *testing.T) {
	a, s := newTestApp(t)
	u1 := appendMsg(t, s, provider.UserText("first"))
	a1 := appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("answer one")}})
	if err := a.Agent.Label(a1, "good"); err != nil {
		t.Fatal(err)
	}
	// Branch: go back to u1 and answer differently.
	if err := s.Checkout(u1); err != nil {
		t.Fatal(err)
	}
	a2 := appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockToolCall, ID: "c1", Name: "read"},
	}})

	msgs := a.PathMessages(provider.RoleUser, provider.RoleAssistant)
	if len(msgs) != 2 || msgs[0].ID != a2 || msgs[0].ToolName != "read" || msgs[1].ID != u1 {
		t.Fatalf("path messages = %+v", msgs)
	}
	if got := a.PathMessages(provider.RoleUser); len(got) != 1 || got[0].Text != "first" {
		t.Errorf("user messages = %+v", got)
	}

	tree := a.Tree()
	// a2 has only a tool call, so it is left out; a1 is on another branch.
	if len(tree) != 2 {
		t.Fatalf("tree = %+v", tree)
	}
	if n := tree[0]; n.ID != u1 || !n.OnPath || n.Current || n.Depth != 0 {
		t.Errorf("root node = %+v", n)
	}
	if n := tree[1]; n.ID != a1 || n.OnPath || n.Label != "good" || n.Depth != 1 {
		t.Errorf("branch node = %+v", n)
	}
}

// TestTreeHidesStartingModel checks that the model recorded before a
// conversation's first message is not shown as a change, while later
// switches are, and branches from the start keep their depth.
func TestTreeHidesStartingModel(t *testing.T) {
	a, s := newTestApp(t)
	start, err := s.Append(session.Entry{Type: session.TypeModelChange, Provider: "p", Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	appendMsg(t, s, provider.UserText("first"))
	if _, err := s.Append(session.Entry{Type: session.TypeModelChange, Provider: "p", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	// A second conversation from the start, as after rewinding the first message.
	if err := s.Checkout(start.ID); err != nil {
		t.Fatal(err)
	}
	appendMsg(t, s, provider.UserText("again"))

	var got []string
	for _, n := range a.Tree() {
		got = append(got, fmt.Sprintf("%s:%s:%d", n.Kind, n.Text, n.Depth))
	}
	want := []string{"user:first:1", "model_change:m2:1", "user:again:1"}
	if !slices.Equal(got, want) {
		t.Errorf("tree = %v, want %v", got, want)
	}
}

func TestCopyText(t *testing.T) {
	a, s := newTestApp(t)
	if got := a.CopyText(false); got != "" {
		t.Errorf("empty session copy = %q", got)
	}
	appendMsg(t, s, provider.UserText("q"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("a1")}})
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("a2")}})
	tests := []struct {
		all  bool
		want string
	}{
		{false, "a2"},
		{true, "## user\n\nq\n\n## assistant\n\na1\n\n## assistant\n\na2\n\n"},
	}
	for _, tc := range tests {
		if got := a.CopyText(tc.all); got != tc.want {
			t.Errorf("CopyText(%v) = %q, want %q", tc.all, got, tc.want)
		}
	}
}

func TestBuildUserMessage(t *testing.T) {
	a, _ := newTestApp(t)
	if err := os.WriteFile(filepath.Join(a.Paths.Cwd, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg := a.BuildUserMessage("see @a.txt, and @a.txt and @missing.txt")
	if len(msg.Content) != 2 {
		t.Fatalf("content = %+v", msg.Content)
	}
	if got := msg.Content[1].Text; !strings.HasPrefix(got, `<file path="a.txt">`) || !strings.Contains(got, "hello") {
		t.Errorf("attachment = %q", got)
	}
	text, attached := UserMessageText(msg)
	if text != "see @a.txt, and @a.txt and @missing.txt" || !reflect.DeepEqual(attached, []string{"a.txt"}) {
		t.Errorf("UserMessageText = %q, %v", text, attached)
	}
}

func TestFileCompletions(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "a", "proj")
	for _, d := range []string{"src", "scripts", ".git", "build", "docs/guide"} {
		if err := os.MkdirAll(filepath.Join(cwd, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"README.md", "go.mod", ".env", "src/main.go", "src/Makefile", "build/out.bin", "docs/guide/intro.md", "../mid.txt", "../../top.txt"} {
		writeFile(t, filepath.Join(cwd, f), "")
	}
	writeFile(t, filepath.Join(cwd, ".gitignore"), "build/\n")
	tree := []string{"docs/", "scripts/", "src/", "README.md", "go.mod", "docs/guide/", "src/Makefile", "src/main.go", "docs/guide/intro.md"}
	prefixed := func(p string, paths []string) []string {
		var out []string
		for _, s := range paths {
			out = append(out, p+s)
		}
		return out
	}
	tests := []struct {
		partial string
		want    []string
	}{
		// Shallowest first, directories before files; hidden and ignored
		// paths are left out.
		{"", tree},
		// Paths starting with what was typed, then names starting with
		// it, then fuzzy matches.
		{"s", []string{"scripts/", "src/", "src/Makefile", "src/main.go", "docs/", "docs/guide/", "docs/guide/intro.md"}},
		{"intro", []string{"docs/guide/intro.md"}},
		{"mgo", []string{"src/main.go"}},
		{"dgi", []string{"docs/guide/intro.md", "docs/guide/"}},
		{".", []string{".env", ".gitignore", "go.mod", "README.md", "src/main.go", "docs/guide/intro.md"}},
		// A directory narrows the search to what is inside it.
		{"src/", []string{"src/Makefile", "src/main.go"}},
		{"src/ma", []string{"src/Makefile", "src/main.go"}},
		{"missing/", nil},
		// An ignored directory is listed as it is.
		{"build/", []string{"build/out.bin"}},
		// Leading ./ and ../ elements name the directory searched.
		{"./", prefixed("./", tree)},
		{"./ma", []string{"./src/Makefile", "./src/main.go"}},
		{"../", append([]string{"../proj/", "../mid.txt"}, prefixed("../proj/", tree)...)},
		{"./../mi", []string{"./../mid.txt", "./../proj/src/main.go", "./../proj/src/Makefile"}},
		{"../../to", []string{"../../top.txt", "../../a/proj/docs/guide/intro.md"}},
		{"../proj/src/", []string{"../proj/src/Makefile", "../proj/src/main.go"}},
		{filepath.Join(cwd, "src") + "/main", []string{filepath.Join(cwd, "src") + "/main.go"}},
	}
	for _, tt := range tests {
		if got := FileCompletions(cwd, tt.partial); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("FileCompletions(%q) = %q, want %q", tt.partial, got, tt.want)
		}
	}
}

func TestGitBranch(t *testing.T) {
	tests := []struct {
		name string
		head string // contents of .git/HEAD ("" = no file)
		want string
	}{
		{"branch", "ref: refs/heads/feature/x\n", "feature/x"},
		{"detached head shows the short hash", "0123456789abcdef0123456789abcdef01234567\n", "0123456"},
		{"seven characters", "0123456\n", "0123456"},
		{"too short to be a hash", "abc\n", ""},
		{"not a repository", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.head != "" {
				if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte(tt.head), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := GitBranch(root); got != tt.want {
				t.Errorf("GitBranch = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBuildUserMessageAttachments checks which @file references are
// attached: each readable text file once, up to 256 KB, whatever comes
// before it.
func TestBuildUserMessageAttachments(t *testing.T) {
	a, _ := newTestApp(t)
	for name, data := range map[string]string{
		"a.txt":     "hello",
		"b.txt":     "bye",
		"bin.dat":   "a\x00b",
		"exact.txt": strings.Repeat("x", 256*1024),
		"over.txt":  strings.Repeat("x", 256*1024+1),
	} {
		if err := os.WriteFile(filepath.Join(a.Paths.Cwd, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		text string
		want []string
	}{
		{"@a.txt @a.txt @b.txt", []string{"a.txt", "b.txt"}},
		{"@missing.txt then @a.txt", []string{"a.txt"}},
		{"@bin.dat and @b.txt", []string{"b.txt"}},
		{"@exact.txt @over.txt", []string{"exact.txt"}},
	}
	for _, tt := range tests {
		msg := a.BuildUserMessage(tt.text)
		text, attached := UserMessageText(msg)
		if text != tt.text || !reflect.DeepEqual(attached, tt.want) {
			t.Errorf("BuildUserMessage(%q): text %q, attached %q; want %q", tt.text, text, attached, tt.want)
		}
	}
	msg := a.BuildUserMessage("@a.txt @b.txt")
	want := []string{"@a.txt @b.txt", "<file path=\"a.txt\">\nhello\n</file>", "<file path=\"b.txt\">\nbye\n</file>"}
	var got []string
	for _, b := range msg.Content {
		got = append(got, b.Text)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("content = %q, want %q", got, want)
	}
}

// TestUserMessageTextBlocks checks how a user message's blocks are split
// into typed text and attachments: images are skipped, and text blocks
// that are not attachments are joined with newlines.
func TestUserMessageTextBlocks(t *testing.T) {
	msg := provider.Message{Role: provider.RoleUser, Content: []provider.Block{
		provider.Text("look"),
		{Type: provider.BlockImage},
		provider.Text("<file path=\"a.go\">\npackage a\n</file>"),
		provider.Text("<file path=\"b.go\">\npackage b\n</file>"),
		provider.Text("and more"),
	}}
	text, attached := UserMessageText(msg)
	if text != "look\nand more" || !reflect.DeepEqual(attached, []string{"a.go", "b.go"}) {
		t.Errorf("UserMessageText = %q, %q; want %q, [a.go b.go]", text, attached, "look\nand more")
	}
}

// TestTranscriptSummaryAndNote checks the compaction and side
// conversation note items, and that several thinking blocks are joined.
func TestTranscriptSummaryAndNote(t *testing.T) {
	a, s := newTestApp(t)
	appendMsg(t, s, provider.UserText("old"))
	kept := appendMsg(t, s, provider.UserText("question"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockThinking, Text: "first "},
		{Type: provider.BlockThinking, Text: "second"},
		provider.Text("answer"),
	}})
	if _, err := s.Append(session.Entry{Type: session.TypeCompaction, Summary: "SUMMARY", FirstKept: kept, TokensBefore: 1234}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(session.Entry{Type: session.TypeAsideSummary, Note: "the note"}); err != nil {
		t.Fatal(err)
	}
	want := []TranscriptItem{
		{Kind: ItemCompaction, Summary: "SUMMARY", TokensBefore: 1234},
		{Kind: ItemUser, Text: "question"},
		{Kind: ItemAssistant, Text: "answer", Thinking: "first second"},
		{Kind: ItemNote, Text: "[Note carried back from a side conversation]\nthe note"},
	}
	if got := a.Transcript().Items; !reflect.DeepEqual(got, want) {
		t.Errorf("items = %+v\nwant %+v", got, want)
	}
}

func TestCopyTextSkipsToolTurns(t *testing.T) {
	a, s := newTestApp(t)
	appendMsg(t, s, provider.UserText("q"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("answer")}})
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockToolCall, ID: "c1", Name: "ls"}}})
	appendMsg(t, s, provider.Message{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("c1", "files", false)}})
	appendMsg(t, s, provider.UserText("next"))
	if got := a.CopyText(false); got != "answer" {
		t.Errorf("CopyText(false) = %q, want the last answer", got)
	}
	if got, want := a.CopyText(true), "## user\n\nq\n\n## assistant\n\nanswer\n\n## user\n\nnext\n\n"; got != want {
		t.Errorf("CopyText(true) = %q, want %q", got, want)
	}
}

// TestPathMessagesToolName checks that the tool name stands in only for an
// assistant message without text.
func TestPathMessagesToolName(t *testing.T) {
	a, s := newTestApp(t)
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		provider.Text("reading"), {Type: provider.BlockToolCall, ID: "c1", Name: "read"},
	}})
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant})
	got := a.PathMessages(provider.RoleAssistant)
	if len(got) != 2 || got[0].Text != "" || got[0].ToolName != "" || got[1].Text != "reading" || got[1].ToolName != "" {
		t.Errorf("path messages = %+v", got)
	}
}

// TestPathMessagesAcrossCompaction checks that entries without a message on
// the path, such as a compaction, do not hide the messages before them.
func TestPathMessagesAcrossCompaction(t *testing.T) {
	a, s := newTestApp(t)
	u1 := appendMsg(t, s, provider.UserText("one"))
	appendMsg(t, s, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text("answer")}})
	if _, err := s.Append(session.Entry{Type: session.TypeCompaction, Summary: "S", FirstKept: u1}); err != nil {
		t.Fatal(err)
	}
	u2 := appendMsg(t, s, provider.UserText("two"))
	got := a.PathMessages(provider.RoleUser)
	if len(got) != 2 || got[0].ID != u2 || got[1].ID != u1 {
		t.Errorf("user messages = %+v, want two then one", got)
	}
}

package prompt

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/provider"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testPaths(t *testing.T) config.Paths {
	home := t.TempDir()
	root := t.TempDir()
	cwd := filepath.Join(root, "sub", "dir")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	return config.Paths{Home: home, Cwd: cwd, ProjectRoot: root, ProjectDir: filepath.Join(root, ".rho")}
}

func TestAgentsFilesOrder(t *testing.T) {
	p := testPaths(t)
	write(t, filepath.Join(p.Home, "AGENTS.md"), "global")
	write(t, filepath.Join(p.ProjectRoot, "AGENTS.md"), "root")
	write(t, filepath.Join(p.Cwd, "AGENTS.md"), "leaf")
	files, err := AgentsFiles(p)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.Text)
	}
	if strings.Join(got, ",") != "global,root,leaf" {
		t.Errorf("order = %v", got)
	}
}

func TestBuildWrapsAgentsFiles(t *testing.T) {
	p := testPaths(t)
	path := filepath.Join(p.ProjectRoot, "AGENTS.md")
	write(t, path, "# Project\n\nUse tabs.\n")
	b, err := Build(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := "<project_context>\nThe following instruction files were loaded. Follow them.\n\n" +
		"<project_instructions path=\"" + path + "\">\n# Project\n\nUse tabs.\n</project_instructions>\n</project_context>"
	if !strings.HasSuffix(b.Text, want) {
		t.Errorf("project context:\n%s", b.Text)
	}
}

func TestBuildUsesSystemOverrideAndAppend(t *testing.T) {
	p := testPaths(t)
	write(t, filepath.Join(p.Home, "SYSTEM.md"), "global system")
	write(t, filepath.Join(p.ProjectDir, "SYSTEM.md"), "project system")
	write(t, filepath.Join(p.Home, "APPEND_SYSTEM.md"), "appended")
	b, err := Build(p, Options{Tools: []provider.ToolSpec{{Name: "read", Description: "Read a file. More."}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.Text, "project system") || strings.Contains(b.Text, "global system") {
		t.Errorf("project SYSTEM.md should win:\n%s", b.Text)
	}
	if !strings.Contains(b.Text, "appended") || !strings.Contains(b.Text, "- read: Read a file.") {
		t.Errorf("missing parts:\n%s", b.Text)
	}
	if strings.Contains(b.Text, "You are Rho") {
		t.Error("built-in prompt should be replaced")
	}
}

func TestBuiltinPromptIsShort(t *testing.T) {
	p := testPaths(t)
	b, err := Build(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if EstimateTokens(b.Text) > 1000 {
		t.Errorf("built-in prompt too long: %d tokens", EstimateTokens(b.Text))
	}
}

func TestSkillsAndTemplates(t *testing.T) {
	p := testPaths(t)
	write(t, filepath.Join(p.Home, "skills", "pdf", "SKILL.md"), "---\nname: pdf\ndescription: Work with PDF files\n---\nBody")
	write(t, filepath.Join(p.ProjectDir, "skills", "bad", "SKILL.md"), "---\nname: bad\n---\nno description")
	write(t, filepath.Join(p.ProjectDir, "prompts", "review.md"), "---\ndescription: Review code\n---\nReview $1 focusing on $2. All: $ARGS")
	skills, warnings := LoadSkills(p)
	if len(skills) != 3 || skills[0].Name != "pdf" || skills[1].Name != "rho-extensions" || skills[2].Name != "rho-usage" || len(warnings) != 1 {
		t.Errorf("skills=%+v warnings=%v", skills, warnings)
	}
	write(t, filepath.Join(p.Home, "skills", "rho-extensions", "SKILL.md"), "---\nname: rho-extensions\ndescription: mine\n---\nBody")
	if skills, _ := LoadSkills(p); len(skills) != 3 || skills[1].Description != "mine" {
		t.Errorf("a global skill should override the built-in one: %+v", skills)
	}
	tpls, _ := LoadTemplates(p)
	if len(tpls) != 1 || tpls[0].Description != "Review code" {
		t.Fatalf("templates = %+v", tpls)
	}
	got := tpls[0].Expand(`main.go "error handling"`)
	want := `Review main.go focusing on error handling. All: main.go "error handling"`
	if got != want {
		t.Errorf("Expand = %q, want %q", got, want)
	}
}

func TestExpandAppendsArgsWithoutPlaceholders(t *testing.T) {
	tpl := Template{Body: "Explain this."}
	if got := tpl.Expand("foo"); got != "Explain this.\n\nfoo" {
		t.Errorf("Expand = %q", got)
	}
}

func TestBuiltinPromptFollowsTools(t *testing.T) {
	specs := func(names ...string) []provider.ToolSpec {
		var out []provider.ToolSpec
		for _, n := range names {
			out = append(out, provider.ToolSpec{Name: n})
		}
		return out
	}
	const intro = "You are Rho, a coding agent working in the user's terminal. You help with software engineering tasks: understanding code, making changes, running commands, and debugging.\n\nGuidelines:\n"
	const edit = "- Read files before editing them. Use edit for targeted changes and write for new files or complete rewrites.\n- Keep changes focused on what was asked. Match the existing style of the code.\n"
	const verify = "- Verify your work when practical (build, run tests), and report failures honestly.\n"
	const tail = "- When requirements are unclear, ask instead of guessing.\n- Be concise. Refer to code by path, as path:line when a tool showed you the line number."
	tests := []struct {
		name  string
		tools []provider.ToolSpec
		want  string
	}{
		{"default tools", specs("read", "write", "edit", "bash"),
			intro + edit + "- Use read to look at files, not cat, sed or head. Use bash to search (rg, grep, find), build, test, and inspect git state. Prefer non-interactive commands.\n" + verify + tail},
		{"with search tools", specs("read", "write", "edit", "bash", "grep", "find", "ls"),
			intro + edit + "- Use read to look at files, not cat, sed or head. Use grep, find and ls to search and list files, and bash to build, test, and inspect git state. Prefer non-interactive commands.\n" + verify + tail},
		{"bash without read", specs("bash"),
			intro + "- Use bash to search (rg, grep, find), build, test, and inspect git state. Prefer non-interactive commands.\n" + verify + tail},
		{"read-only", specs("read", "grep", "find", "ls"),
			intro + "- Use grep, find and ls to search and list files.\n" + tail},
		{"read only", specs("read"), intro + tail},
		{"write without edit", specs("read", "write"), intro + edit + tail},
		{"one search tool", specs("bash", "grep"),
			intro + "- Use grep to search and list files, and bash to build, test, and inspect git state. Prefer non-interactive commands.\n" + verify + tail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := builtin(tt.tools); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestBuildIgnoresProjectAndUsesPromptFiles(t *testing.T) {
	p := testPaths(t)
	write(t, filepath.Join(p.Home, "AGENTS.md"), "global agents")
	write(t, filepath.Join(p.ProjectRoot, "AGENTS.md"), "project agents")
	write(t, filepath.Join(p.ProjectDir, "SYSTEM.md"), "project system")
	write(t, filepath.Join(p.ProjectDir, "APPEND_SYSTEM.md"), "project append")
	write(t, filepath.Join(p.Home, "APPEND_SYSTEM.md"), "global append")
	sys := filepath.Join(t.TempDir(), "reviewer.md")
	extra := filepath.Join(t.TempDir(), "extra.md")
	write(t, sys, "reviewer system")
	write(t, extra, "extra rules")

	p.NoProject = true
	b, err := Build(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"project agents", "project system", "project append"} {
		if strings.Contains(b.Text, s) {
			t.Errorf("project file loaded with NoProject: %q", s)
		}
	}
	for _, s := range []string{"global agents", "global append", "You are Rho"} {
		if !strings.Contains(b.Text, s) {
			t.Errorf("missing %q", s)
		}
	}

	p.NoProject = false
	b, err = Build(p, Options{SystemFile: sys, AppendFiles: []string{extra}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.Text, "project system") || !strings.HasPrefix(b.Text, "reviewer system") {
		t.Errorf("--system-file did not replace SYSTEM.md:\n%s", b.Text)
	}
	if i, j := strings.Index(b.Text, "project append"), strings.Index(b.Text, "extra rules"); i < 0 || j < i {
		t.Errorf("--append-system-file should follow APPEND_SYSTEM.md:\n%s", b.Text)
	}
	if _, err := Build(p, Options{SystemFile: filepath.Join(t.TempDir(), "missing.md")}); err == nil {
		t.Error("a missing --system-file should be an error")
	}
}

// TestBuildWholePrompt checks the whole assembled prompt and its parts,
// in order, with and without the optional sections.
func TestBuildWholePrompt(t *testing.T) {
	date := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	platform := "\n- Platform: " + runtime.GOOS + "/" + runtime.GOARCH + "\n- Date: 2026-11-29"

	// Nothing optional: no tools, no AGENTS.md, no skills, and the working
	// directory is the project root.
	p := testPaths(t)
	p.Cwd = p.ProjectRoot
	b, err := Build(p, Options{Date: date})
	if err != nil {
		t.Fatal(err)
	}
	env := "Environment:\n- Working directory: " + p.ProjectRoot + platform
	if want := builtin(nil) + "\n\n" + env; b.Text != want {
		t.Errorf("minimal prompt:\n%s\nwant\n%s", b.Text, want)
	}
	wantParts := []Part{
		{Name: "Built-in system prompt", Tokens: EstimateTokens(builtin(nil))},
		{Name: "Environment", Tokens: EstimateTokens(env)},
	}
	if !reflect.DeepEqual(b.Parts, wantParts) {
		t.Errorf("minimal parts = %+v, want %+v", b.Parts, wantParts)
	}

	// Everything.
	p = testPaths(t)
	write(t, filepath.Join(p.Home, "APPEND_SYSTEM.md"), "Be brief.")
	agents := filepath.Join(p.ProjectRoot, "AGENTS.md")
	write(t, agents, "Use tabs.\n")
	tools := []provider.ToolSpec{{Name: "read", Description: "Read a file. Long details."}, {Name: "ls", Description: "List a directory"}}
	skills := []Skill{{Name: "pdf", Description: "Work with PDF files", Path: "/skills/pdf/SKILL.md"}}
	b, err = Build(p, Options{Tools: tools, Skills: skills, Date: date})
	if err != nil {
		t.Fatal(err)
	}
	toolText := "Available tools:\n- read: Read a file.\n- ls: List a directory"
	env = "Environment:\n- Working directory: " + p.Cwd + "\n- Project root: " + p.ProjectRoot + platform
	context := "<project_context>\nThe following instruction files were loaded. Follow them.\n\n" +
		"<project_instructions path=\"" + agents + "\">\nUse tabs.\n</project_instructions>\n</project_context>"
	skillText := "# Skills\n\nSkills are instructions for specialized tasks. When a task matches a skill's description, read its file with the read tool before starting, and follow it.\n" +
		"\n- pdf: Work with PDF files (/skills/pdf/SKILL.md)"
	want := strings.Join([]string{builtin(tools), "Be brief.", toolText, env, context, skillText}, "\n\n")
	if b.Text != want {
		t.Errorf("full prompt:\n%s\nwant\n%s", b.Text, want)
	}
	wantParts = []Part{
		{Name: "Built-in system prompt", Tokens: EstimateTokens(builtin(tools))},
		{Name: "APPEND_SYSTEM.md", Path: filepath.Join(p.Home, "APPEND_SYSTEM.md"), Tokens: 3},
		{Name: "Tool list", Tokens: EstimateTokens(toolText)},
		{Name: "Environment", Tokens: EstimateTokens(env)},
		{Name: "AGENTS.md", Path: agents, Tokens: 3},
		{Name: "Skills", Tokens: EstimateTokens(skillText)},
	}
	if !reflect.DeepEqual(b.Parts, wantParts) {
		t.Errorf("full parts =\n %+v\nwant\n %+v", b.Parts, wantParts)
	}
}

func TestEstimateTokens(t *testing.T) {
	for s, want := range map[string]int{"": 0, "a": 1, "abcd": 1, "abcde": 2, "abcdefgh": 2} {
		if got := EstimateTokens(s); got != want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", s, got, want)
		}
	}
}

// TestAgentsFilesOnce checks that a file reached twice (the Rho home is
// the project root) is loaded once, and the files after it still are.
func TestAgentsFilesOnce(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	write(t, filepath.Join(root, "AGENTS.md"), "root")
	write(t, filepath.Join(sub, "AGENTS.md"), "sub")
	files, err := AgentsFiles(config.Paths{Home: root, Cwd: sub, ProjectRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	want := []File{{Path: filepath.Join(root, "AGENTS.md"), Text: "root"}, {Path: filepath.Join(sub, "AGENTS.md"), Text: "sub"}}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("files = %+v, want %+v", files, want)
	}
}

func TestLoadSkillsDirectories(t *testing.T) {
	p := testPaths(t)
	global := filepath.Join(p.Home, "skills")
	write(t, filepath.Join(global, "a.txt"), "not a skill")
	write(t, filepath.Join(global, "b", "SKILL.md"), "---\ndescription: Bee\n---\nBody")
	if err := os.MkdirAll(filepath.Join(global, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.ProjectDir, "skills", "p", "SKILL.md"), "---\nname: proj\ndescription: Project skill\n---\nBody")
	skills, warnings := LoadSkills(p)
	if len(warnings) > 0 {
		t.Errorf("warnings = %q", warnings)
	}
	// A skill without a name in its frontmatter is named after its
	// directory; a directory without SKILL.md is not a skill.
	var got []string
	for _, s := range skills {
		got = append(got, s.Name)
	}
	if strings.Join(got, " ") != "b proj rho-extensions rho-usage" {
		t.Fatalf("skills = %+v", skills)
	}
	if want := (Skill{Name: "b", Description: "Bee", Path: filepath.Join(global, "b", "SKILL.md")}); skills[0] != want {
		t.Errorf("b = %+v, want %+v", skills[0], want)
	}
	if want := (Skill{Name: "proj", Description: "Project skill", Path: filepath.Join(p.ProjectDir, "skills", "p", "SKILL.md")}); skills[1] != want {
		t.Errorf("proj = %+v, want %+v", skills[1], want)
	}

	// Project skills load without a global skills directory.
	p = testPaths(t)
	write(t, filepath.Join(p.ProjectDir, "skills", "p", "SKILL.md"), "---\nname: proj\ndescription: Project skill\n---\nBody")
	if skills, _ := LoadSkills(p); len(skills) != 3 || skills[0].Name != "proj" {
		t.Errorf("project skills without global ones = %+v", skills)
	}
}

func TestFrontmatter(t *testing.T) {
	tests := []struct {
		name, in string
		fm       map[string]any
		body     string
	}{
		{"none", "# Title\nbody", map[string]any{}, "# Title\nbody"},
		{"fields", "---\nname: x\n---\nbody", map[string]any{"name": "x"}, "body"},
		{"empty", "---\n\n---\nbody", map[string]any{}, "body"},
		{"crlf and bom", "\uFEFF---\r\nname: x\r\n---\r\nbody", map[string]any{"name": "x"}, "body"},
		{"not closed", "---\nname: x\nbody", map[string]any{}, "---\nname: x\nbody"},
	}
	for _, tt := range tests {
		fm, body, err := Frontmatter(tt.in)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if !reflect.DeepEqual(fm, tt.fm) || body != tt.body {
			t.Errorf("%s: Frontmatter = %v, %q; want %v, %q", tt.name, fm, body, tt.fm, tt.body)
		}
	}
	if _, _, err := Frontmatter("---\n: [\n---\nbody"); err == nil {
		t.Error("invalid frontmatter: no error")
	}
}

func TestLoadTemplatesDirectories(t *testing.T) {
	p := testPaths(t)
	dir := filepath.Join(p.Home, "prompts")
	long := strings.Repeat("x", 81)
	exact := strings.Repeat("y", 80)
	write(t, filepath.Join(dir, "0-notes.txt"), "not a template")
	write(t, filepath.Join(dir, "a-bad.md"), "---\n: [\n---\nbody")
	write(t, filepath.Join(dir, "b.md"), "global b")
	write(t, filepath.Join(dir, "c.md"), "\n\n## Fix the build\nDetails")
	write(t, filepath.Join(dir, "d.md"), long)
	write(t, filepath.Join(dir, "e.md"), exact)
	if err := os.MkdirAll(filepath.Join(dir, "sub.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.ProjectDir, "prompts", "b.md"), "---\ndescription: Project b\n---\nbody")
	tpls, warnings := LoadTemplates(p)
	// The project's b replaces the global one; without a description, the
	// first non-empty line stands in, cut to 80 bytes.
	want := []Template{
		{Name: "b", Description: "Project b", Path: filepath.Join(p.ProjectDir, "prompts", "b.md"), Body: "body"},
		{Name: "c", Description: "Fix the build", Path: filepath.Join(dir, "c.md"), Body: "\n\n## Fix the build\nDetails"},
		{Name: "d", Description: long[:80] + "\u2026", Path: filepath.Join(dir, "d.md"), Body: long},
		{Name: "e", Description: exact, Path: filepath.Join(dir, "e.md"), Body: exact},
	}
	if !reflect.DeepEqual(tpls, want) {
		t.Errorf("templates =\n %+v\nwant\n %+v", tpls, want)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], filepath.Join(dir, "a-bad.md")+": invalid frontmatter") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestExpandPositions(t *testing.T) {
	tpl := Template{Body: "[$0][$1][${2}][$3][${ARGS}]"}
	if got, want := tpl.Expand(" a b "), "[][a][b][][a b]"; got != want {
		t.Errorf("Expand = %q, want %q", got, want)
	}
}

func TestSplitArgs(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"a  b", []string{"a", "b"}},
		{"a\tb\nc", []string{"a", "b", "c"}},
		{`'x y' "z"`, []string{"x y", "z"}},
		{`""`, []string{""}},
		{`a"b c"d`, []string{"ab cd"}},
		{`"it's"`, []string{"it's"}},
	}
	for _, tt := range tests {
		if got := SplitArgs(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("SplitArgs(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestFirstLineCutsAtACharacter checks that a long template description
// is cut after 80 characters, never inside one.
func TestFirstLineCutsAtACharacter(t *testing.T) {
	tests := []struct{ in, want string }{
		{"# Short\nmore", "Short"},
		{strings.Repeat("a", 80), strings.Repeat("a", 80)},
		{strings.Repeat("a", 81), strings.Repeat("a", 80) + "\u2026"},
		{strings.Repeat("é", 81), strings.Repeat("é", 80) + "\u2026"},
		{strings.Repeat("a", 79) + "日本", strings.Repeat("a", 79) + "日\u2026"},
	}
	for _, tt := range tests {
		got := firstLine(tt.in)
		if got != tt.want || !utf8.ValidString(got) {
			t.Errorf("firstLine(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

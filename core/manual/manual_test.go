package manual

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/prompt"
)

func TestHeadings(t *testing.T) {
	body := "# Title\n\ntext\n\n## /tree\n\n````sh\n# not a heading\n```\n# still code\n````\n\n### Sub `x`\n#nospace\n####### seven\n~~~\n## in tilde\n~~~\n## Last"
	var got []string
	for _, h := range Headings(body) {
		got = append(got, strings.Repeat("#", h.Level)+" "+h.Text)
	}
	want := "# Title|## /tree|### Sub `x`|## Last"
	if strings.Join(got, "|") != want {
		t.Errorf("headings = %q, want %q", strings.Join(got, "|"), want)
	}
}

func testManual() Manual {
	return Manual{Pages: []Page{
		{Name: "overview", Title: "Rho docs", Aliases: []string{"help"}, Body: "# Rho docs\n\n## Keys\n"},
		{Name: "commands", Title: "Commands", Body: "# Commands\n\nintro\n\n## /tree\n\ntree text\n\n### Keys in the tree\n\nmore\n\n## /tree-like\n\n## /back\n\nback text\n"},
		{Name: "settings", Title: "Settings", Aliases: []string{"config"}, Body: "# Settings\n\n## General\n\n### `bash.timeout`\n\nseconds\n"},
	}}
}

func TestFind(t *testing.T) {
	m := testManual()
	tests := []struct {
		topic   string
		page    int
		heading string
		ok      bool
	}{
		{"commands", 1, "", true},
		{"Commands", 1, "", true},
		{"rho docs", 0, "", true},
		{"help", 0, "", true},
		{"config", 2, "", true},
		{"tree", 1, "/tree", true},
		{"/tree", 1, "/tree", true},
		{"/back", 1, "/back", true},
		{"bash.timeout", 2, "`bash.timeout`", true},
		{"timeout", 2, "`bash.timeout`", true},
		{"general", 2, "General", true},
		{"nothing like it", 0, "", false},
		{"", 0, "", false},
	}
	for _, tt := range tests {
		got, ok := m.Find(tt.topic)
		if ok != tt.ok || ok && (got.Page != tt.page || got.Heading != tt.heading) {
			t.Errorf("Find(%q) = %+v, %v; want page %d heading %q, %v", tt.topic, got, ok, tt.page, tt.heading, tt.ok)
		}
	}
}

func TestSection(t *testing.T) {
	m := testManual()
	body := m.Pages[1].Body
	tg, _ := m.Find("tree")
	if got, want := Section(body, tg), "## /tree\n\ntree text\n\n### Keys in the tree\n\nmore\n"; got != want {
		t.Errorf("Section(/tree) = %q, want %q", got, want)
	}
	tg, _ = m.Find("back")
	if got, want := Section(body, tg), "## /back\n\nback text\n"; got != want {
		t.Errorf("Section(/back) = %q, want %q", got, want)
	}
	if got := Section(body, Target{Page: 1}); got != body {
		t.Errorf("Section(page) = %q", got)
	}
}

// testSource is a running Rho with a global config in a temporary home.
func testSource(t *testing.T, global string) Source {
	t.Helper()
	dir := t.TempDir()
	p := config.Paths{Home: filepath.Join(dir, "home"), Cwd: dir, ProjectRoot: dir, ProjectDir: filepath.Join(dir, ".rho")}
	if err := os.MkdirAll(p.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.GlobalFile(), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("be nice"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, _ := config.Load(p)
	return Source{
		ColonCommands: cfg.TUI.Commands,
		Frontend: Frontend{
			Name: "TUI", Intro: "Move with the keys.", Quick: "- enter: send", Keys: "| key | action |\n|---|---|\n| enter | send |",
			Commands: []Command{{"model", "switch model"}, {"docs", "browse the docs"}},
		},
		Paths:     p,
		View:      config.LoadView(p),
		Model:     "m1",
		Templates: []prompt.Template{{Name: "review", Description: "review a file", Path: filepath.Join(dir, "review.md")}},
		Skills:    []prompt.Skill{{Name: "deploy", Description: "how to deploy", Path: filepath.Join(dir, "SKILL.md")}},
		Running:   true,
		Tools: []Tool{
			{Name: "read", Description: "Read a file.", ReadOnly: true},
			{Name: "search", Description: "Search the web.", Extension: "websearch"},
		},
		Extensions:  []Extension{{ID: "websearch", Name: "websearch", Kind: "go", Path: "/x/websearch.go", Status: "running", Tools: []string{"search"}, Commands: []Command{{"lint", "run the linter"}}, Hooks: []string{"turn_end"}}},
		ExtCommands: []ExtCommand{{Command{"lint", "run the linter"}, "websearch"}},
	}
}

const testConfig = `{
	"default_model": "m1",
	"bash": {"timeout": 77},
	"providers": {
		"local": {
			"base_url": "http://localhost:9931/v1",
			"api_key": "sk-secret-value",
			"headers": {"X-Token": "header-secret"},
			"models": [{"id": "m1", "context_window": 32000}],
		},
	},
	"tui": {"commands": {"diff": {"run": "git diff $ARGS | bat", "description": "show the diff"}, "log": {"run": "tig", "pause": false}}},
}`

func page(m Manual, name string) string {
	for _, p := range m.Pages {
		if p.Name == name {
			return p.Body
		}
	}
	return ""
}

func TestBuild(t *testing.T) {
	m := Build(testSource(t, testConfig))
	var names []string
	for _, p := range m.Pages {
		names = append(names, p.Name)
		if !strings.HasPrefix(p.Body, "# ") {
			t.Errorf("page %s does not start with its title: %.40q", p.Name, p.Body)
		}
	}
	if got, want := strings.Join(names, ","), "overview,commands,keys,settings,models,tools,context,your-extensions,config,config-example,extensions,gui,rpc,spec"; got != want {
		t.Errorf("pages = %s\nwant    %s", got, want)
	}
	checks := map[string][]string{
		"overview":        {"Move with the keys.", "- enter: send", "| /docs | browse the docs |", "| /lint | run the linter (websearch) |", "| /review | review a file (prompt template) |", "| :diff | show the diff |", "| :log | run tig |", "| settings |"},
		"commands":        {"## /tree", "## Prompt templates", "| /review | review a file |", "| /lint | run the linter | websearch |", "| :diff | show the diff | `git diff $ARGS \\| bat` | yes |", "| :log | run tig | `tig` | no |"},
		"keys":            {"| enter | send |"},
		"config-example":  {"# Example config", "`rho docs config example`", "```jsonc\n// Every Rho config key", "\"keep_recent\": 20000,"},
		"settings":        {"`rho docs config example`", "### `bash.timeout`", "- Now: `77` (set in the global config)", "- Default: `120`", "### `theme`", "## Providers", "### `base_url`", "## Model keys", "### `context_window`"},
		"models":          {"- In use: `m1`", "## local", "`http://localhost:9931/v1`", "the config file (in plain text)", "`X-Token`", "| `m1` (in use) | 32000 |"},
		"tools":           {"| read | built-in | yes |", "| search | websearch | no |", "## search\n\nSearch the web.", "Built-in tools not offered here: `write`, `edit`, `bash`, `grep`, `find`, `ls`.", "## grep\n\n*Not offered here: add it to `tools.enabled` to offer it. Read-only.*"},
		"context":         {"AGENTS.md", "| deploy | how to deploy |"},
		"your-extensions": {"## websearch", "- Status: running", "- Tools: search", "- Command /lint: run the linter", "- Hooks: turn_end"},
	}
	for name, wants := range checks {
		body := page(m, name)
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("%s page lacks %q:\n%s", name, w, body)
			}
		}
	}
	for _, p := range m.Pages {
		for _, secret := range []string{"sk-secret-value", "header-secret"} {
			if strings.Contains(p.Body, secret) {
				t.Errorf("page %s shows a secret", p.Name)
			}
		}
	}
}

// TestConfigTopics checks the topics that lead to the configuration guide
// and the example config.
func TestConfigTopics(t *testing.T) {
	m := Build(testSource(t, "{}"))
	for topic, want := range map[string]string{
		"config":         "config",
		"configuration":  "config",
		"config example": "config-example",
		"example config": "config-example",
		"config-example": "config-example",
	} {
		tg, ok := m.Find(topic)
		if !ok || tg.Heading != "" || m.Pages[tg.Page].Name != want {
			t.Errorf("Find(%q) = %+v, %v; want page %s", topic, tg, ok, want)
		}
	}
	if tg, _ := m.Find("config example"); m.Pages[tg.Page].File != "examples/config.jsonc" {
		t.Errorf("the example page shows file %q", m.Pages[tg.Page].File)
	}
}

// TestSettingsCoverEveryKey checks that the Settings page has a heading
// for every config key the settings forms know.
func TestSettingsCoverEveryKey(t *testing.T) {
	body := page(Build(testSource(t, "{}")), "settings")
	for _, fs := range [][]config.Field{config.FileFields, config.ProviderFields, config.ModelFields} {
		for _, f := range fs {
			if !strings.Contains(body, "### `"+f.Key+"`\n") {
				t.Errorf("no section for %s", f.Key)
			}
		}
	}
}

// TestNotRunning checks the pages rho docs shows, with no extensions
// started.
func TestNotRunning(t *testing.T) {
	s := testSource(t, "{}")
	p := s.Paths
	s = FromPaths(p, s.Frontend)
	m := Build(s)
	for name, want := range map[string]string{
		"commands":        "open the docs inside Rho (`/docs commands`)",
		"your-extensions": "Extensions start only inside Rho",
		"tools":           "| read | built-in | yes |",
	} {
		if body := page(m, name); !strings.Contains(body, want) {
			t.Errorf("%s page lacks %q:\n%s", name, want, body)
		}
	}
}

// TestToolsNotOffered checks that the Tools page describes the built-in
// tools that are not offered, and says which are turned off.
func TestToolsNotOffered(t *testing.T) {
	s := testSource(t, `{"tools": {"disabled": ["ls"]}}`)
	body := page(Build(FromPaths(s.Paths, s.Frontend)), "tools")
	for _, want := range []string{
		"| bash | built-in | no |",
		"Built-in tools not offered here: `grep`, `find`, `ls`.",
		"## find\n\n*Not offered here: add it to `tools.enabled` to offer it. Read-only.*",
		"## ls\n\n*Not offered here: turned off in `tools.disabled`. Read-only.*",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("tools page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "## bash\n\n*Not offered") {
		t.Error("bash is offered")
	}
}

func TestExtensionsOff(t *testing.T) {
	s := testSource(t, "{}")
	s.ExtensionsOff, s.Extensions, s.ExtCommands = true, nil, nil
	m := Build(s)
	for _, name := range []string{"commands", "your-extensions"} {
		if body := page(m, name); !strings.Contains(body, "Extensions are turned off for this run.") {
			t.Errorf("%s page:\n%s", name, body)
		}
	}
}

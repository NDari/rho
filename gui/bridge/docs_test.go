package bridge

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/NDari/rho"
	"github.com/NDari/rho/core/provider/fake"
)

func TestDocs(t *testing.T) {
	b, _ := newTestBridge(t, fake.Step{Text: "answer"})
	f := DocsFrontend{Intro: "intro", Quick: "- Enter: send", Keys: "keys", Commands: []Command{{Name: "open", Description: "open a folder"}}}
	v, err := b.Docs(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Pages) == 0 || v.Pages[0].Name != "overview" || v.Page != 0 || v.Heading != "" {
		t.Fatalf("docs = %d pages, page %d, heading %q", len(v.Pages), v.Page, v.Heading)
	}
	if body := v.Pages[0].Body; !strings.Contains(body, "intro") || !strings.Contains(body, "| /open | open a folder |") {
		t.Errorf("overview:\n%s", body)
	}
	if v, err = b.Docs(f, "/tree"); err != nil || v.Pages[v.Page].Name != "commands" || v.Heading != "/tree" {
		t.Errorf("Docs(/tree) = page %d, heading %q, %v", v.Page, v.Heading, err)
	}
	if _, err = b.Docs(f, "no such thing"); err == nil || !strings.Contains(err.Error(), "pages: overview, commands") {
		t.Errorf("unknown topic: %v", err)
	}
}

// TestGUICommandsDocumented checks that every built-in command of the GUI
// has a section in docs/commands.md.
func TestGUICommandsDocumented(t *testing.T) {
	app, err := os.ReadFile("../frontend/src/App.svelte")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(app), "const builtin: CommandInfo[] = [")
	list, _, _ = strings.Cut(list, "];")
	names := regexp.MustCompile(`name: "([a-z]+)"`).FindAllStringSubmatch(list, -1)
	if len(names) < 10 {
		t.Fatalf("found %d commands in App.svelte", len(names))
	}
	data, err := rho.Files.ReadFile("docs/commands.md")
	if err != nil {
		t.Fatal(err)
	}
	var sections []string
	for _, m := range regexp.MustCompile(`(?m)^## /(\S+)$`).FindAllStringSubmatch(string(data), -1) {
		sections = append(sections, m[1])
	}
	for _, n := range names {
		if !slices.Contains(sections, n[1]) {
			t.Errorf("docs/commands.md has no section for the GUI's /%s", n[1])
		}
	}
}

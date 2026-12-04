package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NDari/rho"
)

func docsPageName(m *Model) string { return m.docs.man.Pages[m.docs.page].Name }

// screen renders the view as plain text lines.
func screen(m *Model) []string {
	return strings.Split(stripANSI(m.View().Content), "\n")
}

// TestDocsTopics checks that /docs TOPIC opens a page or scrolls to a
// heading, and that an unknown topic says so.
func TestDocsTopics(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/docs settings")
	if m.docs == nil || docsPageName(m) != "settings" || m.docs.offset != 0 {
		t.Fatalf("docs = %+v", m.docs)
	}
	m.docs = nil
	m.runCommand("/docs tree")
	if m.docs == nil || docsPageName(m) != "commands" {
		t.Fatalf("docs = %+v", m.docs)
	}
	lines := screen(m)
	if !strings.HasPrefix(strings.TrimSpace(lines[0]), "## /tree") || m.docs.offset == 0 {
		t.Errorf("first line = %q, offset %d", lines[0], m.docs.offset)
	}
	m.docs = nil
	m.runCommand("/docs no such thing")
	if m.docs != nil || !strings.HasPrefix(lastNotice(m), `warn: nothing in the docs about "no such thing"; pages: overview, commands,`) {
		t.Errorf("unknown topic: docs %v, notice %q", m.docs, lastNotice(m))
	}
}

// TestDocsKeys checks paging, scrolling and leaving the viewer, which
// keeps the input as it was.
func TestDocsKeys(t *testing.T) {
	m, _ := newTestModel(t)
	typeText(m, "draft")
	m.runCommand("/docs")
	n := len(m.docs.man.Pages)
	m.handleKey(press("tab"))
	if docsPageName(m) != "commands" {
		t.Errorf("tab: %s", docsPageName(m))
	}
	m.handleKey(press("shift+tab"))
	m.handleKey(press("shift+tab"))
	if m.docs.page != n-1 {
		t.Errorf("shift+tab from the first page: page %d, want %d", m.docs.page, n-1)
	}
	m.handleKey(press("tab"))
	m.handleKey(press("tab"))
	m.handleKey(press("pgdown"))
	if m.docs.offset != m.docsHeight() {
		t.Errorf("pgdown: offset %d", m.docs.offset)
	}
	m.handleKey(press("up"))
	if m.docs.offset != m.docsHeight()-1 {
		t.Errorf("up: offset %d", m.docs.offset)
	}
	m.handleKey(press("end"))
	if lines := m.docsPage(m.docs.page); m.docs.offset != len(lines)-m.docsHeight() {
		t.Errorf("end: offset %d of %d lines", m.docs.offset, len(lines))
	}
	m.handleKey(press("home"))
	if m.docs.offset != 0 {
		t.Errorf("home: offset %d", m.docs.offset)
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.docs.offset != 3 {
		t.Errorf("wheel: offset %d", m.docs.offset)
	}
	m.handleKey(press("esc"))
	if m.docs != nil || m.input.Value() != "draft" {
		t.Errorf("after esc: docs %v, input %q", m.docs, m.input.Value())
	}
}

// TestDocsSearch checks that search covers every page, moves between
// matches across pages, and that esc closes the search before the viewer.
func TestDocsSearch(t *testing.T) {
	m, _ := newTestModel(t)
	m.width = 120
	m.runCommand("/docs")
	m.handleKey(press("ctrl+f"))
	typeText(m, "bash.max_timeout")
	s := m.docs.search
	if len(s.matches) < 2 {
		t.Fatalf("matches = %+v", s.matches)
	}
	pages := map[int]bool{}
	for _, mt := range s.matches {
		pages[mt.page] = true
	}
	if len(pages) < 2 {
		t.Errorf("matches on one page only: %+v", s.matches)
	}
	first := s.matches[s.idx]
	if docsPageName(m) != m.docs.man.Pages[first.page].Name {
		t.Errorf("not on the first match's page")
	}
	view := strings.Join(screen(m), "\n")
	if !strings.Contains(view, "bash.max_timeout") || !strings.Contains(view, "search: bash.max_timeout▏ · 1 of") {
		t.Errorf("screen:\n%s", view)
	}
	for range len(s.matches) {
		m.handleKey(press("enter"))
	}
	if s.idx != 0 {
		t.Errorf("enter did not go round the matches: idx %d", s.idx)
	}
	m.handleKey(press("shift+enter"))
	if s.idx != len(s.matches)-1 {
		t.Errorf("shift+enter: idx %d", s.idx)
	}
	m.handleKey(press("esc"))
	if m.docs == nil || m.docs.search != nil {
		t.Fatalf("first esc: docs %v", m.docs)
	}
	m.handleKey(press("esc"))
	if m.docs != nil {
		t.Error("second esc did not close the viewer")
	}
}

// TestDocsGoTo checks the list of pages and headings.
func TestDocsGoTo(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/docs")
	m.handleKey(press("ctrl+p"))
	if m.picker == nil {
		t.Fatal("no list")
	}
	if lines := screen(m); !strings.Contains(lines[0], "Go to") || len(lines) != m.height {
		t.Errorf("screen: %d lines, first %q", len(lines), lines[0])
	}
	typeText(m, "/rewind")
	m.handleKey(press("enter"))
	if m.picker != nil || m.docs == nil || docsPageName(m) != "commands" {
		t.Fatalf("after enter: picker %v, docs %+v", m.picker, m.docs)
	}
	if line := screen(m)[0]; !strings.HasPrefix(strings.TrimSpace(line), "## /rewind") {
		t.Errorf("first line = %q", line)
	}
	m.handleKey(press("g"))
	m.handleKey(press("esc"))
	if m.picker != nil || m.docs == nil {
		t.Error("esc in the list should close only the list")
	}
}

// TestDocsScreen checks the layout: the page list appears on wide
// terminals, and the screen fills the terminal exactly.
func TestDocsScreen(t *testing.T) {
	m, _ := newTestModel(t)
	m.runCommand("/docs")
	for _, w := range []int{80, 120} {
		m.width = w
		lines := screen(m)
		if len(lines) != m.height {
			t.Errorf("width %d: %d lines, want %d", w, len(lines), m.height)
		}
		hasList := strings.Contains(lines[0], "▸ Rho docs")
		if hasList != (w >= 100) {
			t.Errorf("width %d: page list shown = %v\n%s", w, hasList, strings.Join(lines, "\n"))
		}
		if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Docs · Rho docs (1/") {
			t.Errorf("width %d: status %q", w, last)
		}
	}
}

// TestCommandsDocumented checks that every built-in TUI command has a
// section in docs/commands.md, and that every section there is a
// command of the TUI or the GUI.
func TestCommandsDocumented(t *testing.T) {
	data, err := rho.Files.ReadFile("docs/commands.md")
	if err != nil {
		t.Fatal(err)
	}
	var sections []string
	for _, m := range regexp.MustCompile(`(?m)^## /(\S+)$`).FindAllStringSubmatch(string(data), -1) {
		sections = append(sections, m[1])
	}
	var names []string
	for _, c := range builtinCommands {
		names = append(names, c.name)
		if !slices.Contains(sections, c.name) {
			t.Errorf("docs/commands.md has no section for /%s", c.name)
		}
	}
	guiOnly := []string{"open"}
	for _, s := range sections {
		if !slices.Contains(names, s) && !slices.Contains(guiOnly, s) {
			t.Errorf("docs/commands.md describes /%s, which is not a command", s)
		}
	}
}

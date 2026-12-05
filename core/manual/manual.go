// Package manual builds Rho's docs as a list of markdown pages: the
// written guides built into the binary, and pages generated from the
// running Rho (its commands, settings, models, tools, context files and
// extensions). The TUI and GUI show the pages in a viewer and rho docs
// prints them; this package has no UI code.
package manual

import (
	"strings"
)

// Page is one page of the manual.
type Page struct {
	// Name identifies the page in /docs NAME and rho docs NAME.
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	// Aliases are other names /docs accepts for the page.
	Aliases []string `json:"aliases,omitempty"`
	// Generated pages describe the running Rho; the others are guides.
	Generated bool `json:"generated,omitempty"`
	// Body is the page as markdown, starting with its title.
	Body string `json:"body"`
	// File, if set, is the built-in file the page shows (see docs.Read);
	// rho docs prints the file itself rather than the page.
	File string `json:"file,omitempty"`
}

// Manual is the list of pages, in display order.
type Manual struct {
	Pages []Page `json:"pages"`
}

// Heading is a markdown heading of a page.
type Heading struct {
	Level int    `json:"level"`
	Text  string `json:"text"`
	// Line is the heading's line in the page body, counted from 0.
	Line int `json:"line"`
}

// Headings returns the headings of a markdown text, outside code blocks.
func Headings(body string) []Heading {
	var out []Heading
	fence := ""
	for i, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if f := fenceOf(t); f != "" {
			switch {
			case fence == "":
				fence = f
			case strings.HasPrefix(t, fence) && strings.TrimLeft(t, fence[:1]) == "":
				fence = ""
			}
			continue
		}
		if fence != "" || !strings.HasPrefix(line, "#") {
			continue
		}
		level := len(line) - len(strings.TrimLeft(line, "#"))
		if level > 6 || len(line) == level || line[level] != ' ' {
			continue
		}
		out = append(out, Heading{Level: level, Text: strings.TrimSpace(line[level:]), Line: i})
	}
	return out
}

// fenceOf returns the fence a line opens or closes (``` or ~~~, as long
// as written), or "".
func fenceOf(t string) string {
	for _, c := range []string{"`", "~"} {
		if strings.HasPrefix(t, c+c+c) {
			return c + c + c + strings.Repeat(c, len(t)-len(strings.TrimLeft(t, c))-3)
		}
	}
	return ""
}

// Target is where a topic leads: a page, and a heading in it (Heading is
// empty for the top of the page).
type Target struct {
	Page    int
	Heading string
	// Line is the heading's line in the page body (0 for the top).
	Line int
}

// Find looks a topic up: a page by name, title or alias, else a heading
// that matches the topic with or without its slash or code quotes (a
// heading that is the topic first, then one that contains it).
func (m Manual) Find(topic string) (Target, bool) {
	q := normalize(topic)
	if q == "" {
		return Target{}, false
	}
	for i, p := range m.Pages {
		if normalize(p.Name) == q || normalize(p.Title) == q {
			return Target{Page: i}, true
		}
		for _, a := range p.Aliases {
			if normalize(a) == q {
				return Target{Page: i}, true
			}
		}
	}
	for _, exact := range []bool{true, false} {
		for i, p := range m.Pages {
			for _, h := range Headings(p.Body) {
				if h.Level == 1 {
					continue
				}
				t := normalize(h.Text)
				if t == q || !exact && strings.Contains(t, q) {
					return Target{Page: i, Heading: h.Text, Line: h.Line}, true
				}
			}
		}
	}
	return Target{}, false
}

// Section returns the part of a page body that a heading starts, up to
// the next heading of the same or a higher level.
func Section(body string, t Target) string {
	if t.Heading == "" {
		return body
	}
	lines := strings.Split(body, "\n")
	level := 0
	for _, h := range Headings(body) {
		if h.Line == t.Line {
			level = h.Level
			continue
		}
		if level > 0 && h.Line > t.Line && h.Level <= level {
			return strings.TrimRight(strings.Join(lines[t.Line:h.Line], "\n"), "\n") + "\n"
		}
	}
	return strings.Join(lines[t.Line:], "\n")
}

// normalize lowers a topic or heading and drops what readers leave out:
// code quotes, a leading slash or colon, and the arguments a command
// heading may show.
func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "`", "")
	s = strings.TrimLeft(s, "/:")
	return strings.TrimSpace(s)
}

// Names lists the page names, for messages about unknown topics.
func (m Manual) Names() []string {
	out := make([]string, len(m.Pages))
	for i, p := range m.Pages {
		out[i] = p.Name
	}
	return out
}

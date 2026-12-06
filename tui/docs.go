package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/manual"
)

// docsQuick is the Overview page's list of the main keys and prefixes.
const docsQuick = `- enter: send · shift+enter, alt+enter, ctrl+j: new line
- while working: enter steers (interrupts after the current tool), alt+enter queues a follow-up, esc cancels
- ctrl+c: cancel / clear input / press twice to quit · ctrl+d on empty input: quit
- ctrl+o: expand tool output and diffs · ctrl+t: show thinking
- ctrl+f: search the transcript · pgup/pgdown, shift+↑/↓, mouse wheel: scroll · ctrl+end: follow
- ↑/↓ on the first/last line: prompt history · tab: accept completion
- @path attaches a file (completion matches paths fuzzily) · ./ and ../ complete plain paths · start a message with // to send a literal slash
- ! and a space at the start runs a shell command; its output goes to the model with your next message (esc leaves, ctrl+x removes the last output)
- :name runs a colon command (a shell line saved in tui.commands) · start a message with :: to send a literal colon
- Drag with the mouse to select text and copy it, or click in the input to move the cursor; shift+drag uses the terminal's own selection (or use /copy)`

// docsIntro says how to move around the docs viewer.
const docsIntro = "These pages describe Rho as it runs here: its commands, settings, models, tools and extensions, then the guides. " +
	"Tab and Shift+Tab move between pages, Ctrl+P (or g) lists every page and heading, Ctrl+F (or /) searches every page, and Esc returns to the session. " +
	"`/docs TOPIC` opens a page or the section about a command or setting, such as `/docs tree` or `/docs bash.timeout`."

// DocsFrontend is what the TUI adds to the manual: its keys and built-in
// commands. rho docs uses it too.
func DocsFrontend() manual.Frontend {
	cmds := make([]manual.Command, len(builtinCommands))
	for i, c := range builtinCommands {
		cmds[i] = manual.Command{Name: c.name, Description: c.desc}
	}
	return manual.Frontend{Name: "TUI", Intro: docsIntro, Quick: docsQuick, Keys: keyBindingsText(), Commands: cmds}
}

// docsView is the docs viewer: the manual's pages, one at a time.
type docsView struct {
	man    manual.Manual
	page   int
	offset int
	// target is a heading to scroll to once the page is rendered.
	target *manual.Target
	// rendered pages, at width with md; plain holds each line without
	// styles, lowered, with spaces made plain, for search.
	width    int
	md       *markdown
	rendered map[int][]string
	plain    map[int][]string
	search   *docsSearch
}

type docsSearch struct {
	query   string
	matches []docsMatch
	idx     int
}

type docsMatch struct{ page, line int }

// openDocs builds the manual and opens the viewer, at a topic if given.
func (m *Model) openDocs(topic string) {
	man := manual.Build(manual.FromApp(m.app, DocsFrontend()))
	v := &docsView{man: man}
	if topic = strings.TrimSpace(topic); topic != "" {
		t, ok := man.Find(topic)
		if !ok {
			m.notice("warn", fmt.Sprintf("nothing in the docs about %q; pages: %s", topic, strings.Join(man.Names(), ", ")))
			return
		}
		v.page = t.Page
		if t.Heading != "" {
			v.target = &t
		}
	}
	m.docs = v
	m.comp = nil
}

// docsLayout returns the width of the page list (0: none) and of the page.
func (m *Model) docsLayout() (listW, pageW int) {
	if m.width >= 100 {
		listW = 22
	}
	bodyW := m.width
	if listW > 0 {
		bodyW -= listW + 3
	}
	return listW, max(10, min(bodyW-1, 100))
}

func (m *Model) docsHeight() int { return max(1, m.height-1) }

// docsPage renders a page at the current width, cached.
func (m *Model) docsPage(i int) []string {
	v := m.docs
	_, w := m.docsLayout()
	if v.width != w || v.md != m.md || v.rendered == nil {
		v.width, v.md = w, m.md
		v.rendered, v.plain = map[int][]string{}, map[int][]string{}
	}
	if lines, ok := v.rendered[i]; ok {
		return lines
	}
	lines := m.md.Render(v.man.Pages[i].Body, w)
	plain := make([]string, len(lines))
	for j, l := range lines {
		plain[j] = plainLine(l)
	}
	v.rendered[i], v.plain[i] = lines, plain
	return lines
}

// plainLine is a rendered line as search sees it.
func plainLine(l string) string {
	return strings.ToLower(strings.ReplaceAll(stripANSI(l), " ", " "))
}

// resolveTarget scrolls to the pending heading: the first line of the
// page that shows it.
func (m *Model) resolveTarget() {
	v := m.docs
	if v.target == nil {
		return
	}
	t := *v.target
	v.target = nil
	m.docsPage(v.page)
	want := strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(t.Heading, "`", ""))), " ")
	for i, l := range v.plain[v.page] {
		text := strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(l), "#")), " ")
		if strings.HasPrefix(strings.TrimSpace(l), "#") && text == want {
			v.offset = i
			return
		}
	}
	v.offset = 0
}

func (m *Model) docsScroll(d int) {
	v := m.docs
	lines := m.docsPage(v.page)
	v.offset = min(max(0, v.offset+d), max(0, len(lines)-m.docsHeight()))
}

func (m *Model) docsGoPage(i int) {
	v := m.docs
	n := len(v.man.Pages)
	v.page = (i%n + n) % n
	v.offset = 0
	v.target = nil
}

// handleDocsKey handles a key while the viewer is open.
func (m *Model) handleDocsKey(msg tea.KeyPressMsg) tea.Cmd {
	v := m.docs
	h := m.docsHeight()
	key := msg.String()
	if s := v.search; s != nil {
		switch key {
		case "esc", "ctrl+c":
			v.search = nil
		case "enter", "down", "ctrl+n":
			m.docsJump(1)
		case "up", "shift+enter", "ctrl+p":
			m.docsJump(-1)
		case "pgup":
			m.docsScroll(-h)
		case "pgdown":
			m.docsScroll(h)
		case "backspace":
			if s.query != "" {
				r := []rune(s.query)
				s.query = string(r[:len(r)-1])
				m.docsFind()
			}
		default:
			if msg.Text != "" {
				s.query += msg.Text
				m.docsFind()
			}
		}
		return nil
	}
	switch key {
	case "esc", "ctrl+c", "q":
		m.docs = nil
		m.dirty = true
	case "up", "k":
		m.docsScroll(-1)
	case "down", "j":
		m.docsScroll(1)
	case "pgup", "b", "shift+space":
		m.docsScroll(-h)
	case "pgdown", "space", " ":
		m.docsScroll(h)
	case "home", "ctrl+home":
		v.offset = 0
	case "end", "ctrl+end", "G":
		m.docsScroll(len(m.docsPage(v.page)))
	case "tab", "right", "]":
		m.docsGoPage(v.page + 1)
	case "shift+tab", "left", "[":
		m.docsGoPage(v.page - 1)
	case "ctrl+p", "g":
		m.docsGoTo()
	case "ctrl+f", "/":
		v.search = &docsSearch{}
	}
	return nil
}

// docsFind finds the query in every page and shows the first match from
// the current position on.
func (m *Model) docsFind() {
	v := m.docs
	s := v.search
	s.matches, s.idx = nil, 0
	if s.query == "" {
		return
	}
	q := strings.ToLower(s.query)
	for p := range v.man.Pages {
		m.docsPage(p)
		for i, l := range v.plain[p] {
			if strings.Contains(l, q) {
				s.matches = append(s.matches, docsMatch{p, i})
			}
		}
	}
	for i, mt := range s.matches {
		if mt.page > v.page || mt.page == v.page && mt.line >= v.offset {
			s.idx = i
			break
		}
	}
	m.docsShowMatch()
}

func (m *Model) docsJump(d int) {
	s := m.docs.search
	if len(s.matches) == 0 {
		return
	}
	s.idx = (s.idx + d + len(s.matches)) % len(s.matches)
	m.docsShowMatch()
}

// docsShowMatch moves to the current match's page and line.
func (m *Model) docsShowMatch() {
	v := m.docs
	s := v.search
	if len(s.matches) == 0 {
		return
	}
	mt := s.matches[s.idx]
	v.page, v.target = mt.page, nil
	h := m.docsHeight()
	if mt.line < v.offset || mt.line >= v.offset+h {
		v.offset = max(0, mt.line-h/3)
	}
	m.docsScroll(0)
}

// docsGoTo opens a list of every page and heading.
func (m *Model) docsGoTo() {
	v := m.docs
	var items []pickerItem
	cursor := 0
	for i, p := range v.man.Pages {
		if i == v.page {
			cursor = len(items)
		}
		items = append(items, pickerItem{title: p.Title, detail: p.Summary, value: manual.Target{Page: i}})
		for _, h := range manual.Headings(p.Body) {
			if h.Level < 2 || h.Level > 3 {
				continue
			}
			items = append(items, pickerItem{title: strings.ReplaceAll(h.Text, "`", ""), detail: p.Title, depth: h.Level - 1, value: manual.Target{Page: i, Heading: h.Text, Line: h.Line}})
		}
	}
	p := newPicker("Go to", items, func(it pickerItem) tea.Cmd {
		if m.docs == nil {
			return nil
		}
		t := it.value.(manual.Target)
		m.docsGoPage(t.Page)
		if t.Heading != "" {
			m.docs.target = &t
		}
		return nil
	})
	p.cursor = cursor
	m.picker = p
}

// docsScreen renders the viewer: the page list, the page and a status
// line.
func (m *Model) docsScreen() []string {
	v := m.docs
	h := m.docsHeight()
	rc := m.renderCtx()
	if m.picker != nil {
		rc.width = m.width
		lines := m.picker.render(rc, h)
		for len(lines) < h {
			lines = append(lines, "")
		}
		return append(lines[:h], "")
	}
	m.resolveTarget()
	lines := m.docsPage(v.page)
	m.docsScroll(0)
	end := min(len(lines), v.offset+h)
	page := append([]string(nil), lines[v.offset:end]...)
	if s := v.search; s != nil && s.query != "" {
		page = m.docsHighlight(page, v.offset)
	}
	for len(page) < h {
		page = append(page, "")
	}
	listW, _ := m.docsLayout()
	out := page
	if listW > 0 {
		list := m.docsList(listW, h)
		out = make([]string, h)
		sep := m.st.border.Render(" │ ")
		for i := range h {
			out[i] = list[i] + sep + page[i]
		}
	}
	return append(out, m.docsStatus(len(lines), end))
}

// docsList renders the page list, padded to width w.
func (m *Model) docsList(w, h int) []string {
	v := m.docs
	counts := map[int]int{}
	if s := v.search; s != nil {
		for _, mt := range s.matches {
			counts[mt.page]++
		}
	}
	start := 0
	if v.page >= h {
		start = v.page - h + 1
	}
	out := make([]string, 0, h)
	for i := start; i < len(v.man.Pages) && len(out) < h; i++ {
		title := v.man.Pages[i].Title
		count := ""
		if n := counts[i]; n > 0 {
			count = fmt.Sprintf(" %d", n)
		}
		title = ansi.Truncate(title, w-2-len(count), "…")
		pad := strings.Repeat(" ", max(0, w-2-ansi.StringWidth(title)-len(count)))
		line := m.st.muted.Render(title) + pad + m.st.accent.Render(count)
		if i == v.page {
			line = m.st.accent.Render("▸ ") + m.st.selected.Render(title) + pad + m.st.accent.Render(count)
		} else {
			line = "  " + line
		}
		out = append(out, line)
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out
}

func (m *Model) docsHighlight(lines []string, offset int) []string {
	s := m.docs.search
	q := strings.ToLower(s.query)
	out := make([]string, len(lines))
	for i, l := range lines {
		plain := strings.ReplaceAll(stripANSI(l), " ", " ")
		idx := strings.Index(strings.ToLower(plain), q)
		if idx < 0 {
			out[i] = l
			continue
		}
		st := m.st.search
		if len(s.matches) > 0 {
			if mt := s.matches[s.idx]; mt.page == m.docs.page && mt.line == offset+i {
				st = st.Bold(true).Underline(true)
			}
		}
		out[i] = plain[:idx] + st.Render(plain[idx:idx+len(q)]) + plain[idx+len(q):]
	}
	return out
}

func (m *Model) docsStatus(total, end int) string {
	v := m.docs
	var text string
	if s := v.search; s != nil {
		count := "no matches"
		switch {
		case s.query == "":
			count = "type to search every page"
		case len(s.matches) > 0:
			count = fmt.Sprintf("%d of %d", s.idx+1, len(s.matches))
		}
		text = fmt.Sprintf("search: %s▏ · %s · enter next · shift+enter previous · esc close search", s.query, count)
	} else {
		pos := "all"
		if total > m.docsHeight() {
			pos = fmt.Sprintf("%d%%", end*100/max(1, total))
		}
		text = fmt.Sprintf("Docs · %s (%d/%d) · %s · tab next page · ctrl+p go to · ctrl+f search · esc back", v.man.Pages[v.page].Title, v.page+1, len(v.man.Pages), pos)
	}
	return m.st.subtle.Render(ansi.Truncate(text, m.width, "…"))
}

package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/NDari/rho/core/app"
)

// completion is the popup shown while typing /commands, @files or ./paths.
type completion struct {
	kind   string // "command" or "file"
	items  []pickerItem
	cursor int
	token  string // the text being completed (including / or @)
}

// commandInfo describes a slash command for completion and /docs.
type commandInfo struct {
	name string
	desc string
}

// computeCompletion inspects the text before the cursor: slash commands
// after "/" and the commands of tui.commands (colon) after ":" at the
// start, matched fuzzily, or paths: file references after "@" and plain
// paths starting with "./" or "../".
func computeCompletion(before string, isFirstLine bool, slash, colon []commandInfo, cwd string) *completion {
	if isFirstLine && !strings.ContainsAny(before, " \t\n") {
		var prefix string
		var cmds []commandInfo
		switch {
		case strings.HasPrefix(before, "/"):
			prefix, cmds = "/", slash
		case before == ":" || isColonCommand(before):
			prefix, cmds = ":", colon
		}
		if prefix != "" {
			var items []pickerItem
			for _, c := range matchCommands(before[1:], cmds) {
				items = append(items, pickerItem{title: prefix + c.name, detail: c.desc, value: prefix + c.name + " "})
			}
			if len(items) == 0 {
				return nil
			}
			return &completion{kind: "command", items: items, token: before}
		}
	}
	tok := before
	if i := strings.LastIndexAny(before, " \t\n"); i >= 0 {
		tok = before[i+1:]
	}
	var items []pickerItem
	switch {
	case strings.HasPrefix(tok, "@"):
		items = fileCandidates(cwd, tok[1:], "@")
	case strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../"):
		items = fileCandidates(cwd, tok, "")
	}
	if len(items) == 0 {
		return nil
	}
	return &completion{kind: "file", items: items, token: tok}
}

// fileCandidates lists the paths matching partial, each inserted after
// mark ("@" for a file reference, "" for a plain path).
func fileCandidates(cwd, partial, mark string) []pickerItem {
	var out []pickerItem
	for _, p := range app.FileCompletions(cwd, partial) {
		v := mark + p
		if !strings.HasSuffix(p, "/") {
			v += " "
		}
		out = append(out, pickerItem{title: p, value: v})
	}
	return out
}

func (c *completion) move(d int) {
	c.cursor = (c.cursor + d + len(c.items)) % len(c.items)
}

func (c *completion) render(rc *renderCtx, maxRows int) []string {
	start := 0
	if c.cursor >= maxRows {
		start = c.cursor - maxRows + 1
	}
	var out []string
	for i := start; i < len(c.items) && i < start+maxRows; i++ {
		it := c.items[i]
		line := it.title
		if it.detail != "" {
			line += "  " + rc.st.muted.Render(it.detail)
		}
		line = ansi.Truncate(line, rc.width-4, "…")
		if i == c.cursor {
			out = append(out, rc.st.accent.Render("▸ ")+rc.st.selected.Render(ansi.Truncate(it.title, rc.width-4, "…"))+
				ansi.Truncate(strings.TrimPrefix(line, it.title), max(0, rc.width-4-ansi.StringWidth(it.title)), "…"))
		} else {
			out = append(out, "  "+line)
		}
	}
	return out
}

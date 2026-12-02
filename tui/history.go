package tui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const historyMax = 500

// history stores submitted prompts in ~/.rho/history.jsonl.
type history struct {
	path    string
	entries []string
	pos     int // len(entries) means "not browsing"
	draft   string
	// prefix limits browsing to entries of the draft's kind: shell lines
	// ("! ") or commands (":"); empty for all.
	prefix string
}

func loadHistory(home string) *history {
	h := &history{path: filepath.Join(home, "history.jsonl")}
	f, err := os.Open(h.path)
	if err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var s string
			if json.Unmarshal(sc.Bytes(), &s) == nil && s != "" {
				h.entries = append(h.entries, s)
			}
		}
		f.Close()
	}
	if len(h.entries) > historyMax {
		h.entries = h.entries[len(h.entries)-historyMax:]
	}
	h.pos = len(h.entries)
	return h
}

func (h *history) add(s string) {
	if s == "" || (len(h.entries) > 0 && h.entries[len(h.entries)-1] == s) {
		h.pos = len(h.entries)
		return
	}
	h.entries = append(h.entries, s)
	h.pos = len(h.entries)
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	data, _ := json.Marshal(s)
	_, _ = f.Write(append(data, '\n'))
}

// prev returns the previous entry, saving the current draft first. When
// the draft starts with "! " or ":", only entries that start the same way
// are visited.
func (h *history) prev(current string) (string, bool) {
	if h.pos == len(h.entries) {
		h.prefix = historyPrefix(current)
	}
	for i := h.pos - 1; i >= 0; i-- {
		if strings.HasPrefix(h.entries[i], h.prefix) {
			if h.pos == len(h.entries) {
				h.draft = current
			}
			h.pos = i
			return h.entries[i], true
		}
	}
	return "", false
}

// historyPrefix is the kind of line s is, for browsing: "! " for shell
// lines, ":" for commands, and "" for messages.
func historyPrefix(s string) string {
	switch {
	case strings.HasPrefix(s, shellPrefix):
		return shellPrefix
	case strings.HasPrefix(s, ":"):
		return ":"
	}
	return ""
}

// showing reports whether s is the entry being browsed, unedited.
func (h *history) showing(s string) bool {
	return h.pos < len(h.entries) && h.entries[h.pos] == s
}

func (h *history) next() (string, bool) {
	if h.pos >= len(h.entries) {
		return "", false
	}
	for h.pos++; h.pos < len(h.entries); h.pos++ {
		if strings.HasPrefix(h.entries[h.pos], h.prefix) {
			return h.entries[h.pos], true
		}
	}
	return h.draft, true
}

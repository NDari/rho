package session

import (
	"bytes"
	"encoding/json"

	"github.com/NDari/rho/core/provider"
)

// withNormalArgs returns m with the arguments of its tool calls in the
// form they are written to the session file: no insignificant spaces, and
// &, < and > unescaped. Requests are built from the session, so a turn
// sends the same bytes live as after the session is reopened, and a
// provider's prompt cache still matches across a resume. Content is copied
// when anything changes; m's own blocks are left alone.
func withNormalArgs(m *provider.Message) *provider.Message {
	var out *provider.Message
	for i, b := range m.Content {
		if b.Type != provider.BlockToolCall || len(b.Args) == 0 {
			continue
		}
		args := normalArgs(b.Args)
		if bytes.Equal(args, b.Args) {
			continue
		}
		if out == nil {
			c := *m
			c.Content = append([]provider.Block(nil), m.Content...)
			out = &c
		}
		out.Content[i].Args = args
	}
	if out == nil {
		return m
	}
	return out
}

// normalArgs compacts raw JSON and undoes the &, < and >
// escapes Go's encoder writes, leaving invalid JSON as it is.
func normalArgs(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	src := buf.Bytes()
	if !bytes.Contains(src, []byte(`\u00`)) {
		return src
	}
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c != '\\' || i+1 >= len(src) {
			out = append(out, c)
			continue
		}
		// An escape: either \uXXXX or a two-byte one such as \\ or \".
		if src[i+1] == 'u' && i+6 <= len(src) {
			switch string(bytes.ToLower(src[i+2 : i+6])) {
			case "0026":
				out = append(out, '&')
				i += 5
				continue
			case "003c":
				out = append(out, '<')
				i += 5
				continue
			case "003e":
				out = append(out, '>')
				i += 5
				continue
			}
		}
		out = append(out, c, src[i+1])
		i++
	}
	return out
}

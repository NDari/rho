package yamlfile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tailscale/hujson"
	"go.yaml.in/yaml/v3"
)

// ConvertJSONC writes the JSONC file src as YAML to dst, when src exists
// and dst does not, carrying its comments over. It reports whether it
// wrote dst; src is left in place.
//
// Rho used JSONC files before it switched to YAML; this lets existing
// files keep working.
func ConvertJSONC(src, dst string) (bool, error) {
	data, err := os.ReadFile(src)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(dst); err == nil {
		return false, nil
	}
	out, err := FromJSONC(data)
	if err != nil {
		return false, fmt.Errorf("convert %s: %w", src, err)
	}
	header := "# Converted from " + filepath.Base(src) + ", which Rho no longer reads.\n\n"
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi, err := os.Stat(src); err == nil {
		_ = f.Chmod(fi.Mode().Perm())
	}
	if _, err := f.WriteString(header + string(out)); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, err
	}
	return true, f.Close()
}

// FromJSONC converts a JSONC document to YAML, keeping the order of its
// keys, its comments and the blank lines between entries.
func FromJSONC(data []byte) ([]byte, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []byte{}, nil
	}
	in := bytes.Clone(data)
	if !bytes.HasSuffix(in, []byte("\n")) {
		in = append(in, '\n') // hujson rejects a final line comment without one
	}
	v, err := hujson.Parse(in)
	if err != nil {
		return nil, err
	}
	c := converter{blank: map[*yaml.Node]bool{}}
	top, err := c.node(v.Value)
	if err != nil {
		return nil, err
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{top}}
	_, head, _ := splitExtra(v.BeforeExtra, false)
	doc.HeadComment = head
	if _, foot, _ := splitExtra(v.AfterExtra, false); foot != "" {
		doc.FootComment = foot
	}
	return encode(doc, c.blank)
}

type converter struct {
	blank map[*yaml.Node]bool
}

func (c *converter) node(v hujson.ValueTrimmed) (*yaml.Node, error) {
	switch v := v.(type) {
	case *hujson.Object:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		var prev *yaml.Node // the node a trailing comment goes on
		for _, m := range v.Members {
			key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: m.Name.Value.(hujson.Literal).String()}
			trailing, head, blank := splitExtra(m.Name.BeforeExtra, true)
			if prev == nil {
				head = join(trailing, head)
			}
			addLine(prev, trailing)
			key.HeadComment = head
			if blank {
				c.blank[key] = true
			}
			val, err := c.node(m.Value.Value)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, key, val)
			prev = lineTarget(key, val)
			// Comments between the colon and the value, or between the
			// value and the comma.
			for _, e := range []hujson.Extra{m.Value.BeforeExtra, m.Value.AfterExtra} {
				t, h, _ := splitExtra(e, true)
				addLine(prev, t)
				addLine(prev, h)
			}
		}
		c.closing(n, prev, v.AfterExtra)
		return n, nil
	case *hujson.Array:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		var prev *yaml.Node
		for _, e := range v.Elements {
			trailing, head, blank := splitExtra(e.BeforeExtra, true)
			if prev == nil {
				head = join(trailing, head)
			}
			addLine(prev, trailing)
			val, err := c.node(e.Value)
			if err != nil {
				return nil, err
			}
			val.HeadComment = head
			if blank {
				c.blank[val] = true
			}
			n.Content = append(n.Content, val)
			prev = lineTarget(nil, val)
			t, h, _ := splitExtra(e.AfterExtra, true)
			addLine(prev, t)
			addLine(prev, h)
		}
		c.closing(n, prev, v.AfterExtra)
		return n, nil
	case hujson.Literal:
		if v.Kind() == '0' {
			// A number keeps its digits (1000000, not 1e+06).
			tag := "!!int"
			if strings.ContainsAny(string(v), ".eE") {
				tag = "!!float"
			}
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: string(v)}, nil
		}
		var x any
		if err := json.Unmarshal(v, &x); err != nil {
			return nil, err
		}
		n := &yaml.Node{}
		if err := n.Encode(x); err != nil {
			return nil, err
		}
		return n, nil
	}
	return nil, fmt.Errorf("unexpected JSONC value %T", v)
}

// closing places the comments before a closing brace or bracket: a
// trailing one on the last entry's line, the rest after the last entry
// (or before the entries of an empty mapping or sequence's parent).
func (c *converter) closing(n, prev *yaml.Node, extra hujson.Extra) {
	trailing, rest, _ := splitExtra(extra, true)
	if prev == nil {
		rest = join(trailing, rest)
	}
	addLine(prev, trailing)
	if rest == "" {
		return
	}
	if len(n.Content) == 0 {
		n.LineComment = rest
		return
	}
	last := n.Content[len(n.Content)-1]
	if n.Kind == yaml.MappingNode {
		last = n.Content[len(n.Content)-2]
	}
	last.FootComment = join(last.FootComment, rest)
}

// lineTarget returns the node whose line comment prints at the end of an
// entry's first line: the value when it is a scalar or empty, else the key.
func lineTarget(key, val *yaml.Node) *yaml.Node {
	if key == nil || val.Kind == yaml.ScalarNode || len(val.Content) == 0 {
		return val
	}
	return key
}

func addLine(n *yaml.Node, comment string) {
	if n == nil || comment == "" {
		return
	}
	n.LineComment = join(n.LineComment, comment)
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n" + b
}

// splitExtra splits the whitespace and comments before a value. When
// trailing is true, the text starts right after a token (a comma or an
// opening brace), and a comment before the first line break ends that
// token's line. It returns that comment, the comments on lines of their
// own, both as YAML comments, and whether a blank line comes before the
// value or its own comments.
func splitExtra(extra hujson.Extra, trailing bool) (string, string, bool) {
	s := string(extra)
	var tail string
	if trailing {
		first, rest, found := strings.Cut(s, "\n")
		if !found {
			return yamlComments(first), "", false
		}
		tail = yamlComments(first)
		s = rest
	}
	blank := false
	lines := strings.Split(s, "\n")
	var kept []string
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			if i < len(lines)-1 && len(kept) == 0 {
				blank = true
			}
			continue
		}
		kept = append(kept, l)
	}
	return tail, yamlComments(strings.Join(kept, "\n")), blank
}

// yamlComments turns // and /* */ comments into # comments, one per line.
func yamlComments(s string) string {
	var out []string
	for s != "" {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "//"):
			line, rest, _ := strings.Cut(s[2:], "\n")
			out = append(out, "#"+spaced(strings.TrimRight(line, " \t\r")))
			s = rest
		case strings.HasPrefix(s, "/*"):
			body, rest, _ := strings.Cut(s[2:], "*/")
			for _, l := range strings.Split(body, "\n") {
				l = strings.TrimSpace(l)
				l = strings.TrimSpace(strings.TrimPrefix(l, "*"))
				if l != "" || len(out) > 0 {
					out = append(out, "#"+spaced(l))
				}
			}
			for len(out) > 0 && out[len(out)-1] == "#" {
				out = out[:len(out)-1]
			}
			s = rest
		default:
			s = ""
		}
	}
	return strings.Join(out, "\n")
}

func spaced(s string) string {
	if s == "" || strings.HasPrefix(s, " ") {
		return s
	}
	return " " + s
}

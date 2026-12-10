package yamlfile

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Op is one change to a YAML document. Path elements are mapping keys, or
// indexes into sequences; "-" as the last element appends to a sequence.
type Op struct {
	// Path is where the change goes.
	Path []string
	// Value is the new value at Path. nil removes the key or element
	// (unless From is set).
	Value any
	// From, when set, moves the value at From to Path instead.
	From []string
}

// Set returns data with the value at path set, or removed when value is
// nil. Mappings missing along the path are created. Comments and blank
// lines between entries are kept, and the result is formatted.
func Set(data []byte, path []string, value any) ([]byte, error) {
	return Apply(data, Op{Path: path, Value: value})
}

// Apply returns data with the changes made in order, each seeing the
// result of the ones before. Mappings missing along a path are created (a
// sequence when the next element is "-"); removing something that is not
// there does nothing. Comments are kept, also on a moved value, as are
// blank lines between entries, and the result is formatted.
func Apply(data []byte, ops ...Op) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, syntaxError(err, data)
	}
	if doc.Kind != yaml.DocumentNode {
		doc = yaml.Node{Kind: yaml.DocumentNode}
	}
	if len(doc.Content) == 0 {
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the file must hold a mapping of keys to values")
	}
	blank := blankBefore(&doc, data)
	changed := false
	for _, op := range ops {
		ok, err := apply(doc.Content[0], op)
		if err != nil {
			return nil, err
		}
		changed = changed || ok
	}
	if !changed {
		return data, nil
	}
	return encode(&doc, blank)
}

func apply(root *yaml.Node, op Op) (bool, error) {
	if len(op.Path) == 0 {
		return false, errEmptyPath
	}
	if op.Value == nil && op.From == nil {
		parent := lookup(root, op.Path[:len(op.Path)-1])
		return remove(parent, op.Path[len(op.Path)-1]) != nil, nil
	}
	var key, val *yaml.Node
	if op.From != nil {
		parent := lookup(root, op.From[:len(op.From)-1])
		k, v := detach(parent, op.From[len(op.From)-1])
		if v == nil {
			return false, fmt.Errorf("%s: nothing to move", dotted(op.From))
		}
		key, val = k, v
	} else {
		v, err := valueNode(op.Value)
		if err != nil {
			return false, fmt.Errorf("%s: %w", dotted(op.Path), err)
		}
		val = v
	}
	parent, err := containers(root, op.Path)
	if err != nil {
		return false, err
	}
	last := op.Path[len(op.Path)-1]
	switch parent.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(parent.Content); i += 2 {
			if parent.Content[i].Value == last {
				keepComments(val, parent.Content[i+1])
				parent.Content[i+1] = val
				return true, nil
			}
		}
		if key == nil {
			key = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
		}
		key.Value = last
		parent.Content = append(parent.Content, key, val)
	case yaml.SequenceNode:
		if last == "-" {
			parent.Content = append(parent.Content, val)
			return true, nil
		}
		i, err := strconv.Atoi(last)
		if err != nil || i < 0 || i >= len(parent.Content) {
			return false, fmt.Errorf("%s: no such element", dotted(op.Path))
		}
		keepComments(val, parent.Content[i])
		parent.Content[i] = val
	default:
		return false, fmt.Errorf("%s: not a mapping or sequence", dotted(op.Path[:len(op.Path)-1]))
	}
	return true, nil
}

// valueNode returns v as a YAML node, encoded as JSON would be (json tags
// name the keys of structs, whose fields keep their order).
func valueNode(v any) (*yaml.Node, error) {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	n := doc.Content[0]
	plain(n)
	return n, nil
}

// plain writes a value decoded from JSON in YAML's usual style: mappings
// and sequences in block style, except empty ones, and strings quoted
// only when they must be, or when an older YAML reader would take them
// for something else ("off", "yes").
func plain(n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		if len(n.Content) > 0 {
			n.Style = 0
		}
		for _, c := range n.Content {
			plain(c)
		}
	case yaml.ScalarNode:
		n.Style = 0
		if n.ShortTag() == "!!str" {
			var enc yaml.Node
			if err := enc.Encode(n.Value); err == nil {
				n.Style = enc.Style
			}
		}
	}
}

// keepComments gives the replacement of a value the comments of the old one.
func keepComments(n, old *yaml.Node) {
	if n.HeadComment == "" {
		n.HeadComment = old.HeadComment
	}
	if n.LineComment == "" {
		n.LineComment = old.LineComment
	}
	if n.FootComment == "" {
		n.FootComment = old.FootComment
	}
}

// lookup returns the node at path under root, or nil.
func lookup(n *yaml.Node, path []string) *yaml.Node {
	for _, p := range path {
		if n == nil {
			return nil
		}
		n = child(n, p)
	}
	return n
}

func child(n *yaml.Node, key string) *yaml.Node {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
	case yaml.SequenceNode:
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(n.Content) {
			return n.Content[i]
		}
	}
	return nil
}

// containers returns the parent of the last element of path, creating
// the mappings (or sequences, before "-") missing along the way.
func containers(root *yaml.Node, path []string) (*yaml.Node, error) {
	n := root
	unflow(n)
	for i := 0; i < len(path)-1; i++ {
		next := child(n, path[i])
		if next == nil {
			if n.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("%s: no such element", dotted(path[:i+1]))
			}
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if path[i+1] == "-" {
				next = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			}
			n.Style &^= yaml.FlowStyle
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[i]}, next)
		}
		n = next
		unflow(n)
	}
	return n, nil
}

// unflow writes an empty flow collection ({} or []) in block style, so
// that what is added to it goes on lines of its own. A flow collection
// that holds something stays as it was written.
func unflow(n *yaml.Node) {
	if len(n.Content) == 0 {
		n.Style &^= yaml.FlowStyle
	}
}

// remove deletes key from a mapping, or the element at index key from a
// sequence, and returns the removed value, or nil.
func remove(parent *yaml.Node, key string) *yaml.Node {
	_, v := detach(parent, key)
	return v
}

// detach removes and returns the key and value at key in parent. For a
// sequence the key is nil.
func detach(parent *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if parent == nil {
		return nil, nil
	}
	switch parent.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(parent.Content); i += 2 {
			if parent.Content[i].Value == key {
				k, v := parent.Content[i], parent.Content[i+1]
				parent.Content = slices.Delete(parent.Content, i, i+2)
				return k, v
			}
		}
	case yaml.SequenceNode:
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(parent.Content) {
			v := parent.Content[i]
			parent.Content = slices.Delete(parent.Content, i, i+1)
			return nil, v
		}
	}
	return nil, nil
}

// blankBefore returns the keys and sequence elements of doc that follow a
// blank line in data (above their comments, if any). The YAML library
// drops blank lines; encode puts these back.
func blankBefore(doc *yaml.Node, data []byte) map[*yaml.Node]bool {
	lines := strings.Split(string(data), "\n")
	out := map[*yaml.Node]bool{}
	var visit func(n *yaml.Node)
	mark := func(n *yaml.Node) {
		if l := firstLine(lines, n.Line); l > 0 && strings.TrimSpace(lines[l-1]) == "" {
			out[n] = true
		}
	}
	visit = func(n *yaml.Node) {
		switch n.Kind {
		case yaml.DocumentNode:
			for _, c := range n.Content {
				visit(c)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				mark(n.Content[i])
				visit(n.Content[i+1])
			}
		case yaml.SequenceNode:
			for _, c := range n.Content {
				mark(c)
				visit(c)
			}
		}
	}
	visit(doc)
	return out
}

// firstLine returns the index in lines of the first comment line directly
// above line (1-based), or of line itself.
func firstLine(lines []string, line int) int {
	l := line - 1
	if l < 0 || l >= len(lines) {
		return -1
	}
	for l > 0 && strings.HasPrefix(strings.TrimSpace(lines[l-1]), "#") {
		l--
	}
	return l
}

// encode writes doc with two-space indentation, with a blank line before
// each node in blank.
func encode(doc *yaml.Node, blank map[*yaml.Node]bool) ([]byte, error) {
	liftItemComments(doc)
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := b.Bytes()
	if string(out) == "{}\n" {
		return []byte{}, nil
	}
	paths := map[string]bool{}
	walkPaths(doc, "", func(n *yaml.Node, path string) {
		if blank[n] {
			paths[path] = true
		}
	})
	if len(paths) == 0 {
		return out, nil
	}
	var again yaml.Node
	if err := yaml.Unmarshal(out, &again); err != nil {
		return nil, err
	}
	lines := strings.Split(string(out), "\n")
	var at []int
	walkPaths(&again, "", func(n *yaml.Node, path string) {
		if !paths[path] {
			return
		}
		if l := firstLine(lines, n.Line); l > 0 && strings.TrimSpace(lines[l-1]) != "" {
			at = append(at, l)
		}
	})
	slices.Sort(at)
	at = slices.Compact(at)
	for i := len(at) - 1; i >= 0; i-- {
		lines = slices.Insert(lines, at[i], "")
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// liftItemComments moves the comments above the first key of a mapping in
// a sequence above the sequence element, where they are written above
// "- " rather than after it.
func liftItemComments(n *yaml.Node) {
	if n.Kind == yaml.SequenceNode {
		for _, item := range n.Content {
			if item.Kind == yaml.MappingNode && len(item.Content) > 0 && item.Content[0].HeadComment != "" {
				item.HeadComment = join(item.HeadComment, item.Content[0].HeadComment)
				item.Content[0].HeadComment = ""
			}
		}
	}
	for _, c := range n.Content {
		liftItemComments(c)
	}
}

// walkPaths calls f with each key and sequence element under n and its
// path.
func walkPaths(n *yaml.Node, path string, f func(*yaml.Node, string)) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			walkPaths(c, path, f)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := path + "\x00" + n.Content[i].Value
			f(n.Content[i], p)
			walkPaths(n.Content[i+1], p, f)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p := path + "\x00" + strconv.Itoa(i)
			f(c, p)
			walkPaths(c, p, f)
		}
	}
}

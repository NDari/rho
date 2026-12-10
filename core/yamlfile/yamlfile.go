// Package yamlfile reads and edits Rho's YAML files: the config, themes
// and extension manifests.
package yamlfile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Meta describes the keys a decoded file set.
type Meta struct {
	tree    any
	unknown []string
}

// Decode parses YAML data into v, which must point to a struct. Mapping
// keys match the fields' json tags exactly (case included). A file that
// is empty or holds only comments decodes as an empty mapping.
//
// A scalar is read as text wherever a string is expected, so `name: 1.10`
// gives "1.10". Where a bool or number is expected, a value of another
// kind is an error that names its line, rather than being guessed at.
func Decode(data []byte, v any) (Meta, error) {
	tree, err := Tree(data, v)
	if err != nil {
		return Meta{}, err
	}
	std, err := json.Marshal(tree)
	if err != nil {
		return Meta{}, err
	}
	if err := json.Unmarshal(std, v); err != nil {
		return Meta{}, err
	}
	var unknown []string
	walk(reflect.TypeOf(v), tree, nil, &unknown)
	slices.Sort(unknown)
	return Meta{tree: tree, unknown: slices.Compact(unknown)}, nil
}

// Tree parses YAML data into the values JSON decodes to (maps, slices,
// strings, float64 numbers, bools and nil). When hint is not nil, the type
// it points to guides how scalars are read, as in Decode.
func Tree(data []byte, hint any) (map[string]any, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return map[string]any{}, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: the file must hold a mapping of keys to values", root.Line)
	}
	var typ reflect.Type
	if hint != nil {
		typ = reflect.TypeOf(hint)
	}
	v, err := value(root, typ, nil)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var tree map[string]any
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, err
	}
	return tree, nil
}

// parse returns the top node of the first document in data, or nil when
// there is none.
func parse(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, syntaxError(err, data)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	return doc.Content[0], nil
}

// syntaxError adds a hint to a YAML syntax error caused by tabs, which
// YAML does not allow for indentation.
func syntaxError(err error, data []byte) error {
	if strings.Contains(err.Error(), "found character that cannot start any token") && bytes.Contains(data, []byte("\n\t")) {
		return fmt.Errorf("%w (YAML indents with spaces, not tabs)", err)
	}
	return err
}

// value converts n to JSON values, reading scalars as typ expects.
func value(n *yaml.Node, typ reflect.Type, path []string) (any, error) {
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch n.Kind {
	case yaml.AliasNode:
		return value(n.Alias, typ, path)
	case yaml.MappingNode:
		pairs, err := mappingPairs(n, path)
		if err != nil {
			return nil, err
		}
		obj := make(map[string]any, len(pairs))
		for _, p := range pairs {
			v, err := value(p.value, fieldType(typ, p.key), append(slices.Clip(path), p.key))
			if err != nil {
				return nil, err
			}
			obj[p.key] = v
		}
		return obj, nil
	case yaml.SequenceNode:
		var elem reflect.Type
		if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) {
			elem = typ.Elem()
		}
		arr := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := value(c, elem, path)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case yaml.ScalarNode:
		return scalar(n, typ, path)
	}
	return nil, fmt.Errorf("line %d: %s: unsupported YAML node", n.Line, dotted(path))
}

type pair struct {
	key   string
	value *yaml.Node
}

// mappingPairs returns the entries of a mapping, with those of merge keys
// (<<: *anchor) added where the mapping does not set them itself. A key
// set twice is an error.
func mappingPairs(n *yaml.Node, path []string) ([]pair, error) {
	var pairs []pair
	seen := map[string]int{}
	var merged []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind == yaml.AliasNode {
			k = k.Alias
		}
		if k.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("line %d: %s: a key must be plain text", k.Line, dotted(path))
		}
		if k.ShortTag() == "!!merge" {
			merged = append(merged, v)
			continue
		}
		if c := hidden(k, v); c != "" {
			return nil, fmt.Errorf("line %d: %s: %s is read as a comment, leaving the value empty; quote it: \"%s\"", k.Line, dotted(append(slices.Clip(path), k.Value)), c, c)
		}
		if line, ok := seen[k.Value]; ok {
			return nil, fmt.Errorf("line %d: %s: key %q is already set on line %d", k.Line, dotted(path), k.Value, line)
		}
		seen[k.Value] = k.Line
		pairs = append(pairs, pair{k.Value, v})
	}
	for _, m := range merged {
		if m.Kind == yaml.AliasNode {
			m = m.Alias
		}
		sources := []*yaml.Node{m}
		if m.Kind == yaml.SequenceNode {
			sources = m.Content
		}
		for _, s := range sources {
			if s.Kind == yaml.AliasNode {
				s = s.Alias
			}
			if s.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("line %d: %s: << must name a mapping", s.Line, dotted(path))
			}
			more, err := mappingPairs(s, path)
			if err != nil {
				return nil, err
			}
			for _, p := range more {
				if _, ok := seen[p.key]; !ok {
					seen[p.key] = 0
					pairs = append(pairs, p)
				}
			}
		}
	}
	return pairs, nil
}

// colorComment matches a comment that is a color, such as #2e3440.
var colorComment = regexp.MustCompile(`^#[0-9A-Fa-f]{3,8}$`)

// hidden returns the color that an empty value was probably meant to be
// (key: #2e3440, where YAML reads the color as a comment), or "".
func hidden(k, v *yaml.Node) string {
	if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!null" || v.Value != "" {
		return ""
	}
	for _, c := range []string{v.LineComment, k.LineComment} {
		if word, _, _ := strings.Cut(c, " "); colorComment.MatchString(word) {
			return word
		}
	}
	return ""
}

// scalar converts a scalar, as text where typ is a string. Where typ is a
// bool or number, a scalar of another kind is an error.
func scalar(n *yaml.Node, typ reflect.Type, path []string) (any, error) {
	if strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!") {
		// !x is a YAML tag, not text; Rho uses none.
		return nil, fmt.Errorf("line %d: %s: YAML reads %s as a tag; quote the value: \"%s %s\"", n.Line, dotted(path), n.Tag, n.Tag, n.Value)
	}
	tag := n.ShortTag()
	if tag == "!!null" {
		return nil, nil
	}
	bad := func(want string) error {
		hint := ""
		switch strings.ToLower(n.Value) {
		case "yes", "no", "on", "off", "y", "n":
			hint = " (YAML reads only true and false as booleans)"
		}
		return fmt.Errorf("line %d: %s: want %s, got %q%s", n.Line, dotted(path), want, n.Value, hint)
	}
	if typ != nil {
		switch typ.Kind() {
		case reflect.String:
			return n.Value, nil
		case reflect.Bool:
			if tag != "!!bool" {
				return nil, bad("true or false")
			}
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if tag != "!!int" {
				return nil, bad("a whole number")
			}
		case reflect.Float32, reflect.Float64:
			if tag != "!!int" && tag != "!!float" {
				return nil, bad("a number")
			}
		}
	}
	switch tag {
	case "!!str", "!!timestamp", "!!binary":
		return n.Value, nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, fmt.Errorf("line %d: %s: %w", n.Line, dotted(path), err)
	}
	if f, ok := v.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
		return nil, bad("a finite number")
	}
	return v, nil
}

// fieldType returns the type of the value at key in a value of type typ,
// or nil when it is not known.
func fieldType(typ reflect.Type, key string) reflect.Type {
	if typ == nil {
		return nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		for f := range typ.Fields() {
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name == key && name != "-" && f.IsExported() {
				return f.Type
			}
		}
	case reflect.Map:
		return typ.Elem()
	}
	return nil
}

func dotted(path []string) string {
	if len(path) == 0 {
		return "top level"
	}
	return strings.Join(path, ".")
}

// IsDefined reports whether the file set the key path (for example
// "bash", "timeout"), even to null.
func (m Meta) IsDefined(key ...string) bool {
	cur := m.tree
	for _, k := range key {
		obj, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = obj[k]; !ok {
			return false
		}
	}
	return true
}

// Keys returns the keys of the mapping at the key path, sorted, or nil
// when the file set no mapping there.
func (m Meta) Keys(key ...string) []string {
	cur := m.tree
	for _, k := range key {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[k]
	}
	obj, ok := cur.(map[string]any)
	if !ok {
		return nil
	}
	return sortedKeys(obj)
}

// Undecoded returns the keys that match no field, as dotted paths
// ("tui.colour"), in a stable order.
func (m Meta) Undecoded() []string { return m.unknown }

// walk reports the keys of val that typ has no field for.
func walk(typ reflect.Type, val any, path []string, unknown *[]string) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		obj, ok := val.(map[string]any)
		if !ok {
			return
		}
		fields := map[string]reflect.Type{}
		for f := range typ.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name != "" && name != "-" && f.IsExported() {
				fields[name] = f.Type
			}
		}
		for _, k := range sortedKeys(obj) {
			p := append(slices.Clip(path), k)
			ft, ok := fields[k]
			if !ok {
				*unknown = append(*unknown, strings.Join(p, "."))
				continue
			}
			walk(ft, obj[k], p, unknown)
		}
	case reflect.Map:
		obj, ok := val.(map[string]any)
		if !ok {
			return
		}
		for _, k := range sortedKeys(obj) {
			walk(typ.Elem(), obj[k], append(slices.Clip(path), k), unknown)
		}
	case reflect.Slice, reflect.Array:
		arr, ok := val.([]any)
		if !ok {
			return
		}
		for _, e := range arr {
			walk(typ.Elem(), e, path, unknown)
		}
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

var errEmptyPath = errors.New("empty path")

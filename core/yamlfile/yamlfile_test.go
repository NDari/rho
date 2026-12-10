package yamlfile

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type inner struct {
	Timeout int `json:"timeout"`
}

type doc struct {
	Name   string           `json:"name"`
	Inner  inner            `json:"inner"`
	Items  []inner          `json:"items"`
	ByName map[string]inner `json:"by_name"`
	Flag   *bool            `json:"flag"`
	Ratio  float64          `json:"ratio"`
	Tags   []string         `json:"tags"`
	Skip   int              `json:"-"`
}

func TestDecode(t *testing.T) {
	yes := true
	tests := []struct {
		name      string
		in        string
		want      doc
		defined   [][]string
		undefined [][]string
		unknown   []string
		err       string
	}{
		{name: "empty", in: " \n", undefined: [][]string{{"name"}}},
		{name: "only comments", in: "# nothing yet\n", undefined: [][]string{{"name"}}},
		{name: "block style with comments",
			in:      "# top\nname: x # note\ninner:\n  timeout: 3\n",
			want:    doc{Name: "x", Inner: inner{Timeout: 3}},
			defined: [][]string{{"name"}, {"inner", "timeout"}}, undefined: [][]string{{"inner", "other"}, {"flag"}}},
		{name: "JSON is YAML", in: `{"name": "x", "flag": true}`, want: doc{Name: "x", Flag: &yes}},
		{name: "null counts as defined", in: "flag:", defined: [][]string{{"flag"}}},
		{name: "scalars are text where text is expected", in: "name: 1.10\ntags: [off, 2026-01-01, 0755, true]",
			want: doc{Name: "1.10", Tags: []string{"off", "2026-01-01", "0755", "true"}}},
		{name: "a whole number where a number is expected", in: "ratio: 2", want: doc{Ratio: 2}},
		{name: "anchors and merge keys", in: "base: &b {timeout: 5}\ninner:\n  <<: *b\nby_name:\n  a: *b\n  b:\n    <<: *b\n    timeout: 6\n",
			want: doc{Inner: inner{Timeout: 5}, ByName: map[string]inner{"a": {Timeout: 5}, "b": {Timeout: 6}}}, unknown: []string{"base"}},
		{name: "unknown keys",
			in:      `{"nam": 1, "inner": {"timeout": 1, "x": 2}, "items": [{"y": 1}, {"y": 2}], "by_name": {"a": {"z": 1}}}`,
			want:    doc{Inner: inner{Timeout: 1}, Items: []inner{{}, {}}, ByName: map[string]inner{"a": {}}},
			unknown: []string{"by_name.a.z", "inner.x", "items.y", "nam"}},
		{name: "keys are case sensitive", in: "Name: x", unknown: []string{"Name"}},
		{name: "a field the decoder skips", in: `"-": 1`, unknown: []string{"-"}},
		{name: "syntax error", in: "name: [\n", err: "line"},
		{name: "tabs", in: "inner:\n\ttimeout: 1\n", err: "not tabs"},
		{name: "wrong type", in: "inner:\n  timeout: x\n", err: `line 2: inner.timeout: want a whole number, got "x"`},
		{name: "yes is not a bool", in: "flag: yes", err: "YAML reads only true and false as booleans"},
		{name: "quoted true is not a bool", in: `flag: "true"`, err: "want true or false"},
		{name: "not a mapping", in: "- 1", err: "mapping"},
		{name: "duplicate key", in: "name: a\nname: b\n", err: `line 2: top level: key "name" is already set on line 1`},
		{name: "unquoted color", in: "name: #2e3440\n", err: `name: #2e3440 is read as a comment, leaving the value empty; quote it: "#2e3440"`},
		{name: "a value starting with !", in: "name: !secret", err: `YAML reads !secret as a tag`},
		{name: "an empty value with a comment is fine", in: "name: # set later\n", undefined: [][]string{{"inner"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got doc
			md, err := Decode([]byte(tt.in), &got)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			for _, k := range tt.defined {
				if !md.IsDefined(k...) {
					t.Errorf("IsDefined(%v) = false", k)
				}
			}
			for _, k := range tt.undefined {
				if md.IsDefined(k...) {
					t.Errorf("IsDefined(%v) = true", k)
				}
			}
			if !reflect.DeepEqual(md.Undecoded(), tt.unknown) {
				t.Errorf("Undecoded() = %q, want %q", md.Undecoded(), tt.unknown)
			}
		})
	}
}

func TestTree(t *testing.T) {
	tree, err := Tree([]byte("name: 4\ninner: {timeout: 5}\nother: 2026-01-01\n"), &doc{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "4", "inner": map[string]any{"timeout": 5.0}, "other": "2026-01-01"}
	if !reflect.DeepEqual(tree, want) {
		t.Errorf("tree = %#v, want %#v", tree, want)
	}
}

func TestSet(t *testing.T) {
	tests := []struct {
		name, in string
		path     []string
		value    any
		want     string
	}{
		{"empty file", "", []string{"name"}, "x", "name: x\n"},
		{"replace keeps comments", "# top\nname: a # mine\n", []string{"name"}, "b", "# top\nname: b # mine\n"},
		{"blank lines are kept", "name: a\n\n# the inner part\ninner:\n  timeout: 1\n\nflag: true\n", []string{"inner", "timeout"}, 2,
			"name: a\n\n# the inner part\ninner:\n  timeout: 2\n\nflag: true\n"},
		{"nested keys are created", "name: a\n", []string{"inner", "timeout"}, 3, "name: a\ninner:\n  timeout: 3\n"},
		{"strings that read as other kinds are quoted", "", []string{"name"}, "off", "name: \"off\"\n"},
		{"remove", "name: a\nflag: true\n", []string{"name"}, nil, "flag: true\n"},
		{"remove what is not there", "name: a\n", []string{"flag"}, nil, "name: a\n"},
		{"append to a sequence", "tags:\n  - a\n", []string{"tags", "-"}, "b", "tags:\n  - a\n  - b\n"},
		{"replace an element", "tags: [a, b]\n", []string{"tags", "1"}, "c", "tags: [a, c]\n"},
		{"an empty mapping opens up", "inner: {}\n", []string{"inner", "timeout"}, 4, "inner:\n  timeout: 4\n"},
		{"structs use json tags and field order", "", []string{"items", "-"}, struct {
			B int `json:"b"`
			A int `json:"a"`
		}{1, 2}, "items:\n  - b: 1\n    a: 2\n"},
		{"empty values stay on one line", "", []string{"by_name"}, map[string]any{}, "by_name: {}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Set([]byte(tt.in), tt.path, tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestApply(t *testing.T) {
	in := "# providers\nproviders:\n  # the local one\n  local:\n    base_url: http://localhost:9931/v1 # tunnel\n    models:\n      # first\n      - id: a\n\n      - id: b\n"
	got, err := Apply([]byte(in),
		Op{From: []string{"providers", "local"}, Path: []string{"providers", "mac"}},
		Op{Path: []string{"providers", "mac", "models", "-"}, Value: map[string]any{"id": "c"}},
		Op{Path: []string{"default_model"}, Value: "c"},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := "# providers\nproviders:\n  # the local one\n  mac:\n    base_url: http://localhost:9931/v1 # tunnel\n    models:\n      # first\n      - id: a\n\n      - id: b\n      - id: c\ndefault_model: c\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := Apply([]byte(in), Op{From: []string{"providers", "none"}, Path: []string{"x"}}); err == nil || !strings.Contains(err.Error(), "nothing to move") {
		t.Errorf("move of nothing: %v", err)
	}
	if _, err := Apply([]byte("- 1\n"), Op{Path: []string{"x"}, Value: 1}); err == nil {
		t.Error("expected an error for a file that is not a mapping")
	}
	if out, err := Apply([]byte("name: a  # odd spacing\n"), Op{Path: []string{"flag"}}); err != nil || string(out) != "name: a  # odd spacing\n" {
		t.Errorf("a no-op rewrote the file: %q %v", out, err)
	}
}

func TestFromJSONC(t *testing.T) {
	in := `// Top comment.
// Second line.
{
	// The model.
	"default_model": "local", // trailing

	/* A block
	 * comment. */
	"providers": {
		"local": {"base_url": "http://localhost:9931/v1"},
	},
	"tools": {
		"enabled": [
			// first
			"read",
			"bash", // last
		],
		"disabled": [],
	},
	"theme": "off",
	"tui": {
		"commands": {} // none yet
	},
	"colors": {"accent": "#ff0000"},
	"models": [
		// A model.
		{"id": "a", "context_window": 1000000, "price": 0.25},
	],
	// The end.
}
`
	want := `# Top comment.
# Second line.

# The model.
default_model: local # trailing

# A block
# comment.
providers:
  local:
    base_url: http://localhost:9931/v1
tools:
  enabled:
    # first
    - read
    - bash # last
  disabled: []
theme: "off"
tui:
  commands: {} # none yet
colors:
  accent: '#ff0000'
models:
  # A model.
  - id: a
    context_window: 1000000
    price: 0.25
# The end.
`
	got, err := FromJSONC([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := Tree(got, nil); err != nil {
		t.Errorf("the result does not parse: %v", err)
	}
	if _, err := FromJSONC([]byte(`{"a": }`)); err == nil {
		t.Error("expected an error for broken JSONC")
	}
}

func TestConvertJSONC(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "config.jsonc"), filepath.Join(dir, "config.yml")
	if ok, err := ConvertJSONC(src, dst); ok || err != nil {
		t.Fatalf("no source: %v %v", ok, err)
	}
	if err := os.WriteFile(src, []byte(`{"theme": "nord"} // mine`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := ConvertJSONC(src, dst); !ok || err != nil {
		t.Fatalf("convert: %v %v", ok, err)
	}
	data, _ := os.ReadFile(dst)
	if want := "# Converted from config.jsonc, which Rho no longer reads.\n\ntheme: nord\n\n# mine\n"; string(data) != want {
		t.Errorf("converted file = %q, want %q", data, want)
	}
	// Windows has no Unix permissions to carry over.
	if fi, err := os.Stat(dst); runtime.GOOS != "windows" && (err != nil || fi.Mode().Perm() != 0o600) {
		t.Errorf("mode = %v, %v; want the source's 0600", fi.Mode(), err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the source was removed: %v", err)
	}
	// An existing YAML file is never replaced.
	if ok, err := ConvertJSONC(src, dst); ok || err != nil {
		t.Errorf("second convert: %v %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.jsonc"), []byte(`{"a": }`), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, err := ConvertJSONC(filepath.Join(dir, "bad.jsonc"), filepath.Join(dir, "bad.yml")); ok || err == nil {
		t.Errorf("broken source: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.yml")); err == nil {
		t.Error("a broken source left a file behind")
	}
}

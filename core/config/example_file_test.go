package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NDari/rho"
	"github.com/NDari/rho/core/jsonc"
)

// exampleFile is the example config with every key at its default.
const exampleFile = "examples/config.jsonc"

// treeOf turns v into JSON values.
func treeOf(t *testing.T, v any) map[string]any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// lookupKey finds a dotted key in a tree of JSON values.
func lookupKey(tree map[string]any, key string) (any, bool) {
	parts := strings.Split(key, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := tree[p].(map[string]any)
		if !ok {
			return nil, false
		}
		tree = next
	}
	v, ok := tree[parts[len(parts)-1]]
	return v, ok
}

// emptyValue reports whether v is a JSON zero value: null, "", 0, false,
// [] or {}.
func emptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case float64:
		return v == 0
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// sameDefault reports whether the example's value got is the default
// want; a missing default (null) matches any zero value.
func sameDefault(got, want any) bool {
	if emptyValue(want) && emptyValue(got) {
		return true
	}
	return reflect.DeepEqual(got, want)
}

// fieldDefaults returns the Default of each field that has one, as JSON
// values.
func fieldDefaults(t *testing.T, fields []Field) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, f := range fields {
		if f.Default != nil {
			out[f.Key] = treeOf(t, map[string]any{"v": f.Default})["v"]
		}
	}
	return out
}

// checkKeys checks that obj sets every key of keys, except skip, to its
// default: the field's Default, else the value in zero.
func checkKeys(t *testing.T, where string, obj map[string]any, keys []string, fields []Field, zero map[string]any, skip ...string) {
	t.Helper()
	defs := fieldDefaults(t, fields)
	for _, k := range keys {
		if slices.Contains(skip, k) {
			continue
		}
		got, ok := lookupKey(obj, k)
		if !ok {
			t.Errorf("%s: %s has no key %q", where, exampleFile, k)
			continue
		}
		want, ok := defs[k]
		if !ok {
			want, _ = lookupKey(zero, k)
		}
		if !sameDefault(got, want) {
			t.Errorf("%s: %s sets %q to %v; the default is %v", where, exampleFile, k, got, want)
		}
	}
}

// TestExampleConfigFile checks that examples/config.jsonc (printed by
// rho docs config example) loads without warnings and lists every config
// key with its default value, so it stays up to date with the code.
func TestExampleConfigFile(t *testing.T) {
	data, err := rho.Files.ReadFile(exampleFile)
	if err != nil {
		t.Fatal(err)
	}

	home, cwd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.jsonc"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, warnings, err := Load(Paths{Home: home, Cwd: cwd, ProjectRoot: cwd, ProjectDir: filepath.Join(cwd, ".rho")}); err != nil || len(warnings) > 0 {
		t.Fatalf("%s does not load cleanly: %v %q", exampleFile, err, warnings)
	}

	std, err := jsonc.Standardize(data)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(std, &file); err != nil {
		t.Fatal(err)
	}

	// Top-level keys, with the defaults of Defaults().
	checkKeys(t, "file", file, jsonKeys(reflect.TypeFor[Config](), "", true), FileFields, treeOf(t, Defaults()), "providers")
	for _, k := range []string{"tui.keybindings", "tui.commands"} {
		if _, ok := lookupKey(file, k); !ok {
			t.Errorf("%s has no key %q", exampleFile, k)
		}
	}

	// The built-in providers, as Defaults() sets them.
	provs, _ := file["providers"].(map[string]any)
	builtin := treeOf(t, Defaults())["providers"].(map[string]any)
	for name, pv := range builtin {
		ex, ok := provs[name].(map[string]any)
		if !ok {
			t.Errorf("%s does not show the built-in provider %q", exampleFile, name)
			continue
		}
		for k, want := range pv.(map[string]any) {
			if got, ok := ex[k]; (ok || !emptyValue(want)) && !sameDefault(got, want) {
				t.Errorf("%s: provider %q sets %q to %v; built in: %v", exampleFile, name, k, got, want)
			}
		}
	}

	// One more provider shows every provider key, and its model every
	// model key. api_key is left out because Rho warns about it, and
	// reasoning_effort has no value meaning "the model's default".
	var extra []string
	for name := range provs {
		if _, ok := builtin[name]; !ok {
			extra = append(extra, name)
		}
	}
	if len(extra) != 1 {
		t.Fatalf("%s should show one provider besides the built-in ones, has %q", exampleFile, extra)
	}
	prov := provs[extra[0]].(map[string]any)
	checkKeys(t, "provider", prov, jsonKeys(reflect.TypeFor[Provider](), "", false), ProviderFields, treeOf(t, Provider{}), "models", "api_key", "base_url")
	models, _ := prov["models"].([]any)
	if len(models) != 1 {
		t.Fatalf("%s: provider %q should list one model, has %d", exampleFile, extra[0], len(models))
	}
	model, _ := models[0].(map[string]any)
	checkKeys(t, "model", model, jsonKeys(reflect.TypeFor[Model](), "", false), ModelFields, treeOf(t, Model{Pricing: &Pricing{}}), "id", "name", "reasoning_effort")
	for _, k := range []string{"base_url", "id", "name"} {
		obj := model
		if k == "base_url" {
			obj = prov
		}
		if s, _ := obj[k].(string); s == "" {
			t.Errorf("%s: %q should hold an example value", exampleFile, k)
		}
	}
}

package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// jsonKeys lists the JSON keys of t's fields, with the fields of nested
// structs as dotted keys when nest is set.
func jsonKeys(t reflect.Type, prefix string, nest bool) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if nest && f.Type.Kind() == reflect.Struct {
			out = append(out, jsonKeys(f.Type, prefix+name+".", false)...)
			continue
		}
		out = append(out, prefix+name)
	}
	return out
}

// TestEveryKeyHasAField checks that the settings forms can set every
// config key, and that each condition names a field of the same form.
func TestEveryKeyHasAField(t *testing.T) {
	forms := []struct {
		name   string
		typ    reflect.Type
		fields []Field
		nest   bool
		// skip are keys edited elsewhere: providers and models have their
		// own forms, key bindings are not applied yet, and commands are
		// edited in the file.
		skip []string
	}{
		{"file", reflect.TypeFor[Config](), FileFields, true, []string{"providers", "tui.keybindings", "tui.commands"}},
		{"provider", reflect.TypeFor[Provider](), ProviderFields, false, []string{"models"}},
		{"model", reflect.TypeFor[Model](), ModelFields, false, nil},
	}
	for _, form := range forms {
		have := map[string]bool{}
		for _, f := range form.fields {
			have[f.Key] = true
		}
		for _, k := range jsonKeys(form.typ, "", form.nest) {
			if !have[k] && !slices.Contains(form.skip, k) {
				t.Errorf("%s key %q has no field in the settings forms", form.name, k)
			}
		}
		for _, f := range form.fields {
			if f.When == nil {
				continue
			}
			key := f.When.Key
			if form.nest {
				// A top-level field's condition is in its own section of the file.
				if i := strings.LastIndex(f.Key, "."); i >= 0 {
					key = f.Key[:i+1] + key
				}
			}
			if !have[key] || len(f.When.Is) == 0 || f.When.Why == "" {
				t.Errorf("%s field %q: bad condition %+v", form.name, f.Key, *f.When)
			}
		}
	}
}

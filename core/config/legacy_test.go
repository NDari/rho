package config

import (
	"encoding/json/v2"
	"reflect"
	"testing"

	"github.com/NDari/rho/core/jsonc"
)

// TestNestModels checks how a converted config.toml's top-level models
// move under their providers. Duplicate keys in the result fail to
// decode.
func TestNestModels(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"models move and the first becomes the default",
			`{"providers": {"local": {"base_url": "x"}}, "models": [{"id": "a", "provider": "local"}, {"id": "b", "provider": "openai"}]}`,
			`{"default_model": "a", "providers": {"local": {"base_url": "x", "models": [{"id": "a"}]}, "openai": {"models": [{"id": "b"}]}}}`},
		{"a default model is kept",
			`{"default_model": "b", "models": [{"id": "a", "provider": "local"}, {"id": "b", "provider": "local"}]}`,
			`{"default_model": "b", "providers": {"local": {"models": [{"id": "a"}, {"id": "b"}]}}}`},
		{"a model without a provider stays",
			`{"models": [{"id": "x"}, {"id": "y", "provider": "openai"}]}`,
			`{"default_model": "y", "providers": {"openai": {"models": [{"id": "y"}]}}, "models": [{"id": "x"}]}`},
		{"a provider that is not an object",
			`{"providers": {"local": "x"}, "models": [{"id": "m", "provider": "local"}, {"id": "n", "provider": "openai"}]}`,
			`{"default_model": "n", "providers": {"local": "x", "openai": {"models": [{"id": "n"}]}}, "models": [{"id": "m", "provider": "local"}]}`},
		{"a provider that is not a string",
			`{"models": [{"id": "m", "provider": 5}]}`,
			`{"models": [{"id": "m", "provider": 5}]}`},
		{"no models", `{"theme": "nord"}`, `{"theme": "nord"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := nestModels([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			std, err := jsonc.Standardize(out)
			if err != nil {
				t.Fatalf("result is not JSONC: %v\n%s", err, out)
			}
			var got, want any
			if err := json.Unmarshal(std, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got\n%s\nwant\n%s", out, tt.want)
			}
		})
	}
}

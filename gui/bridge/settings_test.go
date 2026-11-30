package bridge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
	"github.com/NDari/rho/core/secret"
)

func TestKeychainKey(t *testing.T) {
	secret.UseMemory()
	b, _ := newTestBridge(t)
	f, err := b.ConfigForm()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveConfig(false, f.Global.Version, []config.Edit{
		{Kind: config.EditProvider, Name: "local", Fields: map[string]any{"base_url": "http://localhost:9931/v1", "api_key_keyring": "local"}},
	}); err != nil {
		t.Fatal(err)
	}
	stored := func() KeyStatus {
		t.Helper()
		f, err := b.ConfigForm()
		if err != nil {
			t.Fatal(err)
		}
		return f.Keys["local"]
	}
	if k := stored(); k.Keyring != "local" || k.Stored {
		t.Errorf("before StoreKey: %+v", k)
	}
	if err := b.StoreKey("local", "sk-test"); err != nil {
		t.Fatal(err)
	}
	if k := stored(); !k.Stored {
		t.Errorf("after StoreKey: %+v", k)
	}
	if err := b.RemoveKey("local"); err != nil {
		t.Fatal(err)
	}
	if k := stored(); k.Stored {
		t.Errorf("after RemoveKey: %+v", k)
	}
}

func TestConfigFormAndSave(t *testing.T) {
	b, _ := newTestBridge(t)
	f, err := b.ConfigForm()
	if err != nil {
		t.Fatal(err)
	}
	if !f.Running || f.Global.Exists || len(f.Fields) == 0 || len(f.ProviderFields) == 0 || len(f.ModelFields) == 0 {
		t.Fatalf("form = %+v", f)
	}
	t.Setenv("RHO_TEST_KEY", "x")
	if _, err := b.SaveConfig(false, f.Global.Version, []config.Edit{
		{Kind: config.EditProvider, Name: "local", Fields: map[string]any{"base_url": "http://localhost:9931/v1", "api_key_env": "RHO_TEST_KEY"}},
		{Kind: config.EditModel, Provider: "local", Index: -1, Fields: map[string]any{"id": "m"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.core().Agent.Config().ResolveModel("m"); err != nil {
		t.Errorf("the open project didn't pick up the new model: %v", err)
	}
	f, _ = b.ConfigForm()
	if k := f.Keys["local"]; k.Env != "RHO_TEST_KEY" || !k.Set {
		t.Errorf("key status = %+v", k)
	}
	if _, err := b.SaveConfig(false, "stale", []config.Edit{{Kind: config.EditSet, Key: "max_retries", Value: 1.0}}); !errors.Is(err, config.ErrFileChanged) {
		t.Errorf("stale version: %v", err)
	}
}

func TestConfigFormOnTheStartupScreen(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	if err := os.WriteFile(filepath.Join(home, config.FileName), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := New(newFakeHost(), func(dir string, _ bool) (*app.App, error) { return app.New(app.Options{Cwd: dir, NoExtensions: true}) }, t.TempDir())
	t.Cleanup(b.close)
	if b.Startup().Error == "" {
		t.Fatal("start-up should fail without a model")
	}
	f, err := b.ConfigForm()
	if err != nil {
		t.Fatal(err)
	}
	if f.Running || !strings.Contains(f.Error, "no model configured") {
		t.Fatalf("running %v, error %q", f.Running, f.Error)
	}
	if _, err := b.SaveConfig(false, f.Global.Version, []config.Edit{
		{Kind: config.EditModel, Provider: "openai", Index: -1, Fields: map[string]any{"id": "m", "name": "gpt"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.Retry(); err != nil {
		t.Errorf("start-up still fails after the fix: %v", err)
	}
}

// optsOpener opens projects with o (Cwd set per project) and a fake
// provider with nothing to answer.
func optsOpener(o app.Options) Opener {
	return func(dir string, first bool) (*app.App, error) {
		o := o
		o.Cwd = dir
		if o.Model == "" {
			o.Model = "openai/test-model"
		}
		a, err := app.New(o)
		if err != nil {
			return nil, err
		}
		a.Registry.Set("openai", fake.New("openai"))
		return a, nil
	}
}

func TestKeyStatus(t *testing.T) {
	secret.UseMemory()
	t.Setenv("RHO_TEST_KEY_SET", "x")
	t.Setenv("RHO_TEST_KEY_UNSET", "")
	b, _ := newConfiguredBridge(t, map[string]string{
		"config.jsonc": `{"providers": {
			"env-set":   {"base_url": "http://localhost:9931/v1", "api_key_env": "RHO_TEST_KEY_SET"},
			"env-unset": {"base_url": "http://localhost:9931/v1", "api_key_env": "RHO_TEST_KEY_UNSET"},
			"raw":       {"base_url": "http://localhost:9931/v1", "api_key": "sk-test"},
			"keyring":   {"base_url": "http://localhost:9931/v1", "api_key_keyring": "rho-test-account"},
			"none":      {"base_url": "http://localhost:9931/v1"}
		}}`,
	})
	if err := b.StoreKey("rho-test-account", "sk-test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.RemoveKey("rho-test-account") })
	f, err := b.ConfigForm()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]KeyStatus{
		"env-set":   {Env: "RHO_TEST_KEY_SET", Set: true},
		"env-unset": {Env: "RHO_TEST_KEY_UNSET"},
		"raw":       {Raw: true},
		"keyring":   {Keyring: "rho-test-account", Stored: true},
		"none":      {},
	}
	for name, w := range want {
		if got, ok := f.Keys[name]; !ok || got != w {
			t.Errorf("%s: %+v (present %v), want %+v", name, got, ok, w)
		}
	}
}

func TestConfigFormProject(t *testing.T) {
	t.Setenv("RHO_HOME", t.TempDir())
	dir := t.TempDir()
	b := New(newFakeHost(), testOpener(), dir)
	t.Cleanup(b.close)
	f, err := b.ConfigForm()
	if err != nil {
		t.Fatal(err)
	}
	if f.ProjectRoot != dir || f.ProjectInGit || f.ProjectIgnored || f.Model != "openai/test-model" {
		t.Errorf("form: root %q, in git %v, ignored %v, model %q", f.ProjectRoot, f.ProjectInGit, f.ProjectIgnored, f.Model)
	}

	// Without project files there is no project config to describe.
	b2 := New(newFakeHost(), optsOpener(app.Options{NoExtensions: true, NoProjectContext: true}), t.TempDir())
	t.Cleanup(b2.close)
	if f, err := b2.ConfigForm(); err != nil || f.ProjectRoot != "" {
		t.Errorf("form without project files: root %q, %v", f.ProjectRoot, err)
	}
}

func TestSaveConfigExtensionsNote(t *testing.T) {
	const note = "extensions turned on or off start or stop on /reload"
	tests := []struct {
		name       string
		extensions bool
		edit       config.Edit
		want       string
	}{
		{"disabled changed", true, config.Edit{Kind: config.EditSet, Key: "extensions.disabled", Value: []any{"guard"}}, note},
		{"other setting", true, config.Edit{Kind: config.EditSet, Key: "max_retries", Value: 2.0}, ""},
		{"extensions off", false, config.Edit{Kind: config.EditSet, Key: "extensions.disabled", Value: []any{"guard"}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RHO_HOME", t.TempDir())
			b := New(newFakeHost(), optsOpener(app.Options{NoExtensions: !tc.extensions}), t.TempDir())
			t.Cleanup(b.close)
			f, err := b.ConfigForm()
			if err != nil {
				t.Fatal(err)
			}
			got, err := b.SaveConfig(false, f.Global.Version, []config.Edit{tc.edit})
			if err != nil || got != tc.want {
				t.Errorf("SaveConfig = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestTestProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object": "list", "data": [{"id": "small", "object": "model"}, {"id": "large", "object": "model"}]}`))
	}))
	t.Cleanup(srv.Close)
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(stall.Close)
	b, _ := newTestBridge(t)

	got, err := b.TestProvider(context.Background(), "local", map[string]any{"base_url": srv.URL + "/v1"})
	want := []provider.ServerModel{{ID: "small"}, {ID: "large"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("TestProvider = %+v, %v", got, err)
	}
	if _, err := b.TestProvider(context.Background(), "local", map[string]any{}); err == nil || err.Error() != "set the base URL first" {
		t.Errorf("without a base URL: %v", err)
	}
	// A server that doesn't answer in time gets a plain message.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := b.TestProvider(ctx, "local", map[string]any{"base_url": stall.URL + "/v1"}); err == nil || err.Error() != "the server did not answer within 15 seconds" {
		t.Errorf("stalled server: %v", err)
	}
}

func TestOpenConfigFile(t *testing.T) {
	b, h := newTestBridge(t)
	p := b.core().Paths
	if err := b.OpenConfigFile(true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.ProjectFile()); string(got) != "{\n}\n" {
		t.Errorf("new project file = %q", got)
	}
	// An existing file is opened as it is.
	if err := os.WriteFile(p.GlobalFile(), []byte(`{"max_retries": 2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.OpenConfigFile(false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.GlobalFile()); string(got) != `{"max_retries": 2}` {
		t.Errorf("global file = %q", got)
	}
	if !slices.Equal(h.opened, []string{p.ProjectFile(), p.GlobalFile()}) {
		t.Errorf("opened %q", h.opened)
	}

	b2 := New(newFakeHost(), optsOpener(app.Options{NoExtensions: true, NoProjectContext: true}), t.TempDir())
	t.Cleanup(b2.close)
	if err := b2.OpenConfigFile(true); err == nil || err.Error() != "project files are ignored for this run" {
		t.Errorf("project file without project context: %v", err)
	}
}

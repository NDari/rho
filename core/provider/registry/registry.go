// Package registry constructs providers from configuration.
package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/anthropic"
	"github.com/NDari/rho/core/provider/openaicompat"
	"github.com/NDari/rho/core/provider/ratelimit"
	"github.com/NDari/rho/core/secret"
)

// expandHome expands a leading "~/" in a path.
func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return path
}

// Registry caches provider instances by name.
type Registry struct {
	mu        sync.Mutex
	cfg       config.Config
	providers map[string]provider.Provider
}

// New creates a registry.
func New(cfg config.Config) *Registry {
	return &Registry{cfg: cfg, providers: map[string]provider.Provider{}}
}

// Get returns the named provider.
func (r *Registry) Get(name string) (provider.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.providers[name]; ok {
		return p, nil
	}
	pc, ok := r.cfg.Providers[name]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", name)
	}
	p, err := build(name, pc)
	if err != nil {
		return nil, err
	}
	if pc.RequestsPerMinute > 0 || pc.TokensPerMinute > 0 {
		p = ratelimit.Wrap(p, ratelimit.New(ratelimit.Limits{Requests: pc.RequestsPerMinute, Tokens: pc.TokensPerMinute}))
	}
	r.providers[name] = p
	return p, nil
}

// SetConfig switches to a new configuration (after the config file was
// edited). Providers whose settings changed or that are gone are built
// again on their next use; the others, and their rate limits, are kept.
func (r *Registry) SetConfig(cfg config.Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.providers {
		old, had := r.cfg.Providers[name]
		cur, has := cfg.Providers[name]
		if had && has && reflect.DeepEqual(old, cur) {
			continue
		}
		if had { // not one registered with Set
			delete(r.providers, name)
		}
	}
	r.cfg = cfg
}

// ListModels asks the server of a provider configured as pc which models
// it offers, for trying settings before they are saved.
func ListModels(ctx context.Context, name string, pc config.Provider) ([]provider.ServerModel, error) {
	p, err := build(name, pc)
	if err != nil {
		return nil, err
	}
	l, ok := p.(provider.ModelLister)
	if !ok {
		return nil, fmt.Errorf("provider %q can't list its models", name)
	}
	return l.ListModels(ctx)
}

// build creates the provider pc describes, without rate limits.
func build(name string, pc config.Provider) (provider.Provider, error) {
	key, err := apiKey(name, pc)
	if err != nil {
		return nil, err
	}
	opts := openaicompat.Options{
		Name:     name,
		BaseURL:  pc.BaseURL,
		APIKey:   key,
		Headers:  pc.Headers,
		Flavor:   pc.Flavor,
		DebugLog: expandHome(pc.DebugLog),
		// Zero keeps the provider's default.
		IdleTimeout: time.Duration(pc.StreamIdleTimeout) * time.Second,
	}
	var p provider.Provider
	switch pc.Type {
	case config.ProviderOpenAICompat, "":
		p = openaicompat.New(opts)
	case config.ProviderOpenAIResponses:
		p = openaicompat.NewResponses(opts)
	case config.ProviderAnthropic:
		p = anthropic.New(anthropic.Options{
			Name: opts.Name, BaseURL: opts.BaseURL, APIKey: opts.APIKey, Headers: opts.Headers,
			DebugLog: opts.DebugLog, IdleTimeout: opts.IdleTimeout,
		})
	default:
		return nil, fmt.Errorf("provider %q: unsupported type %q", name, pc.Type)
	}
	return p, nil
}

// Set registers a provider instance directly (used by tests).
func (r *Registry) Set(name string, p provider.Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[name] = p
}

// apiKey returns the key for the provider pc describes: api_key, else the
// api_key_env variable, else the key stored in the system keychain under
// api_key_keyring. The variable comes before the keychain so it can
// override a stored key (in CI, for example).
func apiKey(name string, pc config.Provider) (string, error) {
	if pc.APIKey != "" {
		return pc.APIKey, nil
	}
	if pc.APIKeyEnv != "" {
		if key := os.Getenv(pc.APIKeyEnv); key != "" {
			return key, nil
		}
	}
	if pc.APIKeyKeyring != "" {
		key, err := secret.Get(pc.APIKeyKeyring)
		if err == nil {
			return key, nil
		}
		if errors.Is(err, secret.ErrNotFound) {
			return "", fmt.Errorf("provider %q: %w; store one with: rho key set %s", name, err, pc.APIKeyKeyring)
		}
		if pc.APIKeyEnv != "" {
			return "", fmt.Errorf("provider %q: environment variable %s is not set, and the key could not be read: %w", name, pc.APIKeyEnv, err)
		}
		return "", fmt.Errorf("provider %q: %w; where there is no keychain (over SSH, in a container), use api_key_env", name, err)
	}
	if pc.APIKeyEnv != "" {
		return "", fmt.Errorf("provider %q: environment variable %s is not set", name, pc.APIKeyEnv)
	}
	return "", nil
}

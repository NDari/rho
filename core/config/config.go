// Package config loads and merges Rho's global and project configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NDari/rho/core/yamlfile"
)

// Provider types understood by the provider registry.
const (
	// ProviderOpenAICompat uses the Chat Completions API.
	ProviderOpenAICompat = "openai-compat"
	// ProviderOpenAIResponses uses the Responses API.
	ProviderOpenAIResponses = "openai-responses"
	// ProviderAnthropic uses the Anthropic Messages API.
	ProviderAnthropic = "anthropic"
)

// Config is the merged configuration.
type Config struct {
	DefaultModel string `json:"default_model"`
	// Theme is a theme name, or "system" to use ThemeDark or ThemeLight
	// to match the system (the terminal's background in the TUI).
	Theme      string              `json:"theme"`
	ThemeDark  string              `json:"theme_dark"`
	ThemeLight string              `json:"theme_light"`
	Providers  map[string]Provider `json:"providers"`
	// Models lists the models of every provider (providers.NAME.models),
	// global ones first, each file's providers in name order.
	Models     []Model    `json:"-"`
	Bash       Bash       `json:"bash"`
	TUI        TUI        `json:"tui"`
	Compaction Compaction `json:"compaction"`
	Extensions Extensions `json:"extensions"`
	Tools      Tools      `json:"tools"`
	Approval   Approval   `json:"approval"`
	// MaxRetries is the number of retries for transient provider errors.
	MaxRetries int `json:"max_retries"`
	// UpdateCheck lets Rho look for new releases once a day (default true).
	UpdateCheck *bool `json:"update_check"`
}

// UpdateCheckEnabled reports whether update checks are on.
func (c Config) UpdateCheckEnabled() bool { return c.UpdateCheck == nil || *c.UpdateCheck }

// Provider describes an API endpoint.
type Provider struct {
	// Type selects the adapter: "openai-compat" (Chat Completions, the
	// default), "openai-responses" (Responses API) or "anthropic"
	// (Messages API).
	Type string `json:"type"`
	// BaseURL is the API root, e.g. "http://localhost:9931/v1".
	BaseURL string `json:"base_url"`
	// APIKeyEnv names the environment variable that holds the API key.
	APIKeyEnv string `json:"api_key_env"`
	// APIKey is a raw key. Allowed, but discouraged (a warning is emitted).
	APIKey string `json:"api_key"`
	// APIKeyKeyring is the account the key is stored under in the system
	// keychain (service "rho"). It is used when api_key is not set and the
	// api_key_env variable is not set either.
	APIKeyKeyring string `json:"api_key_keyring"`
	// Flavor enables endpoint-specific handling. "gemini" is detected
	// automatically from the base URL.
	Flavor string `json:"flavor"`
	// Headers are extra HTTP headers sent with each request.
	Headers map[string]string `json:"headers"`
	// RequestsPerMinute and TokensPerMinute make Rho wait before sending
	// a request that would exceed them (0 means no limit).
	RequestsPerMinute int `json:"requests_per_minute"`
	TokensPerMinute   int `json:"tokens_per_minute"`
	// DebugLog is a file that receives one JSON line per request with the
	// exact payload and the response.
	DebugLog string `json:"debug_log"`
	// StreamIdleTimeout is how many seconds a response may go without
	// data (including the wait for the first data) before the request is
	// treated as stalled and retried. 0 means 300; negative disables it.
	StreamIdleTimeout int `json:"stream_idle_timeout"`
	// IdleCompaction compacts the conversation while the provider's
	// prompt cache is still warm, shortly before it expires, so the next
	// turn does not write the whole context to the cache again.
	IdleCompaction bool `json:"idle_compaction"`
	// IdleCompactionMinTokens is the smallest context idle compaction
	// compacts. 0 means DefaultIdleCompactionMinTokens.
	IdleCompactionMinTokens int `json:"idle_compaction_min_tokens"`
	// CacheTTL is how many seconds the provider keeps a prompt cached
	// after the request that last used it. 0 means DefaultCacheTTL.
	CacheTTL int `json:"cache_ttl"`
	// PromptCacheKey sends a key derived from the session id as
	// prompt_cache_key, so the server can route a session's requests to
	// the same cache (openai-compat and openai-responses only).
	PromptCacheKey bool `json:"prompt_cache_key"`

	// Defaults for this provider's models; see Model.
	ToolFormat     string `json:"tool_format"`
	SystemPromptIn string `json:"system_prompt_in"`
	HistoryIn      string `json:"history_in"`
	DecodeEntities string `json:"decode_entities"`
	StopSequences  *bool  `json:"stop_sequences"`

	// Models are the models used through this provider. Load moves them
	// to Config.Models.
	Models []Model `json:"models"`
}

// Defaults for the prompt cache settings of a provider.
const (
	DefaultIdleCompactionMinTokens = 50000
	DefaultCacheTTL                = 300
)

// IdleCompactionLead is how long before the prompt cache expires idle
// compaction starts, so its request reaches the server in time.
const IdleCompactionLead = 30 * time.Second

// IdleCompactionMin returns the smallest context idle compaction compacts.
func (p Provider) IdleCompactionMin() int {
	if p.IdleCompactionMinTokens > 0 {
		return p.IdleCompactionMinTokens
	}
	return DefaultIdleCompactionMinTokens
}

// CacheLifetime returns how long the provider keeps a prompt cached.
func (p Provider) CacheLifetime() time.Duration {
	if p.CacheTTL > 0 {
		return time.Duration(p.CacheTTL) * time.Second
	}
	return DefaultCacheTTL * time.Second
}

// Tool formats.
const (
	ToolFormatNative = "native"
	ToolFormatXML    = "xml"
)

// Model describes a model available through a provider.
type Model struct {
	// ID is the name used inside Rho (e.g. with --model or /model).
	ID string `json:"id"`
	// Name is the model name sent to the API. Defaults to ID.
	Name string `json:"name"`
	// Provider is the provider the model is listed under.
	Provider         string   `json:"-"`
	ContextWindow    int      `json:"context_window"`
	MaxOutput        int      `json:"max_output"`
	SupportsImages   bool     `json:"supports_images"`
	SupportsThinking bool     `json:"supports_thinking"`
	ReasoningEffort  string   `json:"reasoning_effort"`
	Pricing          *Pricing `json:"pricing"`
	// ThinkingBudget caps the tokens the model may think in one reply,
	// sent as thinking_budget_tokens (llama.cpp's llama-server; only
	// openai-compat providers). 0 sends no cap.
	ThinkingBudget int `json:"thinking_budget"`
	// CompactionReserve and CompactionKeepRecent replace compaction.reserve
	// and compaction.keep_recent for this model, so models with different
	// context windows can compact differently. 0 uses the global value.
	CompactionReserve    int `json:"compaction_reserve"`
	CompactionKeepRecent int `json:"compaction_keep_recent"`

	// ToolFormat is "native" (the API's tool calling, the default) or
	// "xml": tools are described in the prompt and the model calls them by
	// writing XML, for models or gateways without native tool calls.
	ToolFormat string `json:"tool_format"`
	// SystemPromptIn is "system" (default) or "user": put the system prompt
	// at the start of the first user message, for gateways that drop or
	// override system messages. Only used with tool_format "xml".
	SystemPromptIn string `json:"system_prompt_in"`
	// HistoryIn is "messages" (default) or "user": write the earlier turns
	// as a transcript at the start of the last user message, for gateways
	// that read only the last message. Only used with tool_format "xml".
	HistoryIn string `json:"history_in"`
	// DecodeEntities is "off" (default), "auto" or "always": decode
	// &lt; &gt; &amp; &quot; &apos; in XML tool arguments, for models that
	// escape them. "auto" decodes only values with no raw markup.
	DecodeEntities string `json:"decode_entities"`
	// StopSequences sends a stop sequence so the server ends the response
	// before the model writes a tool result itself (default true). Turn it
	// off if a gateway rejects the "stop" field.
	StopSequences *bool `json:"stop_sequences"`
}

// XMLTools reports whether the model uses XML tool calling.
func (m Model) XMLTools() bool { return m.ToolFormat == ToolFormatXML }

// SendStopSequences reports whether to send XML stop sequences.
func (m Model) SendStopSequences() bool { return m.StopSequences == nil || *m.StopSequences }

// APIName returns the model name to send to the provider.
func (m Model) APIName() string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

// Pricing is in US dollars per million tokens.
type Pricing struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// Bash configures the bash tool.
type Bash struct {
	// Timeout is the default timeout in seconds.
	Timeout int `json:"timeout"`
	// MaxTimeout caps the timeout the model may request, in seconds.
	MaxTimeout int `json:"max_timeout"`
	// Shell overrides the shell executable (useful on Windows).
	Shell string `json:"shell"`
}

// TUI configures the terminal frontend.
type TUI struct {
	// SideBySideWidth is the minimum terminal width for side-by-side diffs.
	SideBySideWidth int `json:"side_by_side_width"`
	// Keybindings maps action names to key strings.
	Keybindings map[string]string `json:"keybindings"`
	// ShowThinking starts with thinking expanded (ctrl+t toggles it).
	ShowThinking bool `json:"show_thinking"`
	// MouseSelect lets a mouse drag select transcript text and copies it
	// on release (default true). When false, use the terminal's own
	// selection (usually shift+drag).
	MouseSelect *bool `json:"mouse_select"`
	// Commands are ":name" commands that run a program in place of the
	// TUI, by name (global config only).
	Commands map[string]Command `json:"commands"`
}

// Command is a TUI ":name" command that runs a program in the terminal.
type Command struct {
	// Run is the command line, run by the user's shell. $ARGS, $1… and
	// ${1}… are replaced by the arguments as typed; without them, the
	// arguments go at the end.
	Run string `json:"run"`
	// Description is shown in completion and /docs.
	Description string `json:"description"`
	// Pause waits for a key after the program exits, so its output can be
	// read (default true). Interactive programs don't need it.
	Pause *bool `json:"pause"`
}

// PauseAfter reports whether to wait for a key after the program exits.
func (c Command) PauseAfter() bool { return c.Pause == nil || *c.Pause }

// MouseSelectEnabled reports whether mouse selection is on.
func (t TUI) MouseSelectEnabled() bool { return t.MouseSelect == nil || *t.MouseSelect }

// Compaction configures automatic compaction.
type Compaction struct {
	// Reserve is the number of tokens kept free below the context window.
	Reserve int `json:"reserve"`
	// KeepRecent is roughly how many recent tokens are kept verbatim.
	KeepRecent int `json:"keep_recent"`
	// Auto compacts before a turn that nears the context limit (default
	// true). When false, compaction runs only on /compact, or when the
	// server rejects a request as too long.
	Auto *bool `json:"auto"`
}

// AutoEnabled reports whether automatic compaction is on.
func (c Compaction) AutoEnabled() bool { return c.Auto == nil || *c.Auto }

// For returns the compaction settings for model m: its own reserve and
// keep_recent where it sets them, else these.
func (c Compaction) For(m Model) Compaction {
	if m.CompactionReserve > 0 {
		c.Reserve = m.CompactionReserve
	}
	if m.CompactionKeepRecent > 0 {
		c.KeepRecent = m.CompactionKeepRecent
	}
	return c
}

// Extensions configures the extension manager.
type Extensions struct {
	// Timeout is the per-call timeout in seconds.
	Timeout int `json:"timeout"`
	// Disabled lists extension names that should not be started.
	Disabled []string `json:"disabled"`
}

// Tools selects the tools offered to the model.
type Tools struct {
	// Enabled lists the built-in tools to offer; nil means read, write,
	// edit and bash. grep, find and ls are added whenever bash is not
	// offered.
	Enabled []string `json:"enabled"`
	// Disabled lists tools, built-in or from extensions, never to offer.
	Disabled []string `json:"disabled"`
}

// Approval says when Rho asks before a tool call runs (docs/approval.md).
type Approval struct {
	// Mode is ApprovalOff, ApprovalAuto (the default) or ApprovalStrict.
	Mode string `json:"mode"`
	// AllowTools names extension tools that never ask. Only the global
	// config may set it.
	AllowTools []string `json:"allow_tools"`
}

// Approval modes, from the least strict.
const (
	// ApprovalOff never asks.
	ApprovalOff = "off"
	// ApprovalAuto asks before bash, edits outside the project and
	// extension tools that are not read-only.
	ApprovalAuto = "auto"
	// ApprovalStrict also asks before reads and edits inside the project.
	ApprovalStrict = "strict"
)

// ApprovalModes are the approval modes, from the least strict.
var ApprovalModes = []string{ApprovalOff, ApprovalAuto, ApprovalStrict}

// Defaults returns the built-in configuration.
func Defaults() Config {
	return Config{
		Theme:      "system",
		ThemeDark:  "gruvbox-dark",
		ThemeLight: "github-light",
		Providers: map[string]Provider{
			"openai": {
				Type:      ProviderOpenAICompat,
				BaseURL:   "https://api.openai.com/v1",
				APIKeyEnv: "OPENAI_API_KEY",
			},
			"openrouter": {
				Type:      ProviderOpenAICompat,
				BaseURL:   "https://openrouter.ai/api/v1",
				APIKeyEnv: "OPENROUTER_API_KEY",
			},
			"gemini": {
				Type:      ProviderOpenAICompat,
				BaseURL:   "https://generativelanguage.googleapis.com/v1beta/openai/",
				APIKeyEnv: "GEMINI_API_KEY",
				Flavor:    "gemini",
			},
			"anthropic": {
				Type:      ProviderAnthropic,
				BaseURL:   "https://api.anthropic.com",
				APIKeyEnv: "ANTHROPIC_API_KEY",
			},
		},
		Bash:       Bash{Timeout: 120, MaxTimeout: 600},
		TUI:        TUI{SideBySideWidth: 160},
		Compaction: Compaction{Reserve: 16000, KeepRecent: 20000},
		Extensions: Extensions{Timeout: 30},
		Approval:   Approval{Mode: ApprovalAuto},
		MaxRetries: 3,
	}
}

// Paths holds the resolved locations used by Rho.
type Paths struct {
	// Home is the user-facing Rho directory (default ~/.rho, or $RHO_HOME).
	Home string
	// Cwd is the session working directory.
	Cwd string
	// ProjectRoot is the nearest ancestor of Cwd containing .git, or Cwd.
	ProjectRoot string
	// ProjectDir is ProjectRoot/.rho.
	ProjectDir string
	// NoProject ignores every Rho file the project provides: its .rho
	// directory (config, SYSTEM.md, APPEND_SYSTEM.md, COMPACT.md, skills,
	// prompts, extensions) and its AGENTS.md files.
	NoProject bool
}

// Project returns the path of elem inside the project's .rho directory,
// or "" when project files are ignored or there is no project directory
// apart from Home.
func (p Paths) Project(elem ...string) string {
	if p.NoProject || p.ProjectDir == "" || p.ProjectDir == p.Home {
		return ""
	}
	return filepath.Join(append([]string{p.ProjectDir}, elem...)...)
}

// ResolvePaths computes the standard paths for cwd.
func ResolvePaths(cwd string) (Paths, error) {
	home, err := HomeDir()
	if err != nil {
		return Paths{}, err
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return Paths{}, err
	}
	root := FindProjectRoot(abs)
	return Paths{Home: home, Cwd: abs, ProjectRoot: root, ProjectDir: filepath.Join(root, ".rho")}, nil
}

// HomeDir returns $RHO_HOME or ~/.rho.
func HomeDir() (string, error) {
	if h := os.Getenv("RHO_HOME"); h != "" {
		return filepath.Abs(h)
	}
	uh, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(uh, ".rho"), nil
}

// FindProjectRoot walks up from dir looking for a .git entry. It returns dir
// itself when none is found.
func FindProjectRoot(dir string) string {
	d := dir
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// FileName is the name of the global and project config files.
const FileName = "config.yml"

// legacyFileName is the JSONC config file Rho read before it used YAML.
const legacyFileName = "config.jsonc"

// Load reads the global and project config files and merges them over the
// defaults. Warnings describe ignored or discouraged settings.
func Load(p Paths) (Config, []string, error) {
	var warnings []string
	for _, f := range p.files() {
		if w := ConvertLegacy(f); w != "" {
			warnings = append(warnings, w)
		}
	}
	cfg, w, err := load(p, os.ReadFile)
	warnings = append(warnings, w...)
	if err != nil {
		return cfg, warnings, err
	}
	for name, prov := range cfg.Providers {
		if prov.APIKey != "" {
			warnings = append(warnings, fmt.Sprintf("provider %q stores a raw api_key in config; prefer api_key_env or api_key_keyring", name))
		}
	}
	return cfg, warnings, cfg.Validate()
}

// files returns the global config file and the project's, if any.
func (p Paths) files() []string {
	files := []string{p.GlobalFile()}
	if project := p.ProjectFile(); project != "" {
		files = append(files, project)
	}
	return files
}

// load merges the config files, read with read, over the defaults. The
// warnings describe settings that are ignored.
func load(p Paths, read func(string) ([]byte, error)) (Config, []string, error) {
	cfg := Defaults()
	var warnings []string
	for i, f := range p.files() {
		data, err := read(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return cfg, warnings, fmt.Errorf("read %s: %w", f, err)
		}
		if err := mergeFile(&cfg, f, data, i > 0, &warnings); err != nil {
			return cfg, warnings, err
		}
	}
	return cfg, warnings, nil
}

// restrictedProjectKeys may only be set in the global config, so a cloned
// repository can't redirect API keys, run commands, turn tools back on,
// silence update checks, remap keys or add commands that run programs. A project may add models to a
// configured provider, but not change the provider itself or redefine a
// model the global config defines.
var restrictedProjectKeys = []string{"bash.shell", "tools.enabled", "approval.allow_tools", "update_check", "tui.keybindings", "tui.commands"}

func mergeFile(cfg *Config, path string, data []byte, project bool, warnings *[]string) error {
	var file Config
	md, err := yamlfile.Decode(data, &file)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	for _, k := range md.Undecoded() {
		if k == "models" {
			*warnings = append(*warnings, fmt.Sprintf("%s: models now go under their provider (providers.NAME.models); the top-level models list is ignored", path))
			continue
		}
		*warnings = append(*warnings, fmt.Sprintf("%s: unknown key %q", path, k))
	}
	defined := func(key ...string) bool {
		if !md.IsDefined(key...) {
			return false
		}
		if project && slices.Contains(restrictedProjectKeys, strings.Join(key, ".")) {
			*warnings = append(*warnings, fmt.Sprintf("%s: %q can only be set in the global config; ignored", path, strings.Join(key, ".")))
			return false
		}
		return true
	}

	if defined("default_model") {
		cfg.DefaultModel = file.DefaultModel
	}
	if defined("theme") {
		cfg.Theme = file.Theme
	}
	if defined("theme_dark") {
		cfg.ThemeDark = file.ThemeDark
	}
	if defined("theme_light") {
		cfg.ThemeLight = file.ThemeLight
	}
	if defined("max_retries") {
		cfg.MaxRetries = file.MaxRetries
	}
	if defined("update_check") {
		cfg.UpdateCheck = file.UpdateCheck
	}
	if defined("providers") {
		names := make([]string, 0, len(file.Providers))
		for n := range file.Providers {
			names = append(names, n)
		}
		sort.Strings(names)
		listed := map[string]string{} // model id -> provider, in this file
		for _, n := range names {
			np := file.Providers[n]
			models := np.Models
			np.Models = nil
			if project {
				if _, ok := cfg.Providers[n]; !ok {
					*warnings = append(*warnings, fmt.Sprintf("%s: provider %q is not configured in the global config, and a project config cannot add one; ignored", path, n))
					continue
				}
				if slices.ContainsFunc(md.Keys("providers", n), func(k string) bool { return k != "models" }) {
					*warnings = append(*warnings, fmt.Sprintf("%s: provider %q: a project config can add models to it but not change its other settings; those are ignored", path, n))
				}
			} else {
				if base, ok := cfg.Providers[n]; ok {
					np = mergeProvider(base, np, func(k string) bool { return md.IsDefined("providers", n, k) })
				}
				if np.Type == "" {
					np.Type = ProviderOpenAICompat
				}
				cfg.Providers[n] = np
			}
			for _, m := range models {
				if prev, ok := listed[m.ID]; ok && m.ID != "" {
					if prev == n {
						return fmt.Errorf("%s: model %q is listed twice under provider %q", path, m.ID, n)
					}
					return fmt.Errorf("%s: model %q is listed under both provider %q and provider %q", path, m.ID, prev, n)
				}
				listed[m.ID] = n
				if project && slices.ContainsFunc(cfg.Models, func(g Model) bool { return g.ID == m.ID }) {
					*warnings = append(*warnings, fmt.Sprintf("%s: model %q is defined in the global config, and a project config can add models but not redefine them; ignored", path, m.ID))
					continue
				}
				m.Provider = n
				cfg.Models = upsertModel(cfg.Models, m)
			}
		}
	}
	if defined("bash", "timeout") {
		cfg.Bash.Timeout = file.Bash.Timeout
	}
	if defined("bash", "max_timeout") {
		// A project may lower the longest timeout, never raise it (0 or
		// less means no limit).
		cur, next := cfg.Bash.MaxTimeout, file.Bash.MaxTimeout
		if project && cur > 0 && (next <= 0 || next > cur) {
			*warnings = append(*warnings, fmt.Sprintf("%s: bash.max_timeout %d would raise the limit of %d; a project config can only lower it, so it is ignored", path, next, cur))
		} else {
			cfg.Bash.MaxTimeout = next
		}
	}
	if defined("bash", "shell") {
		cfg.Bash.Shell = file.Bash.Shell
	}
	if defined("tui", "side_by_side_width") {
		cfg.TUI.SideBySideWidth = file.TUI.SideBySideWidth
	}
	if defined("tui", "keybindings") {
		if cfg.TUI.Keybindings == nil {
			cfg.TUI.Keybindings = map[string]string{}
		}
		for k, v := range file.TUI.Keybindings {
			cfg.TUI.Keybindings[k] = v
		}
	}
	if defined("tui", "commands") {
		cfg.TUI.Commands = file.TUI.Commands
	}
	if defined("tui", "mouse_select") {
		cfg.TUI.MouseSelect = file.TUI.MouseSelect
	}
	if defined("tui", "show_thinking") {
		cfg.TUI.ShowThinking = file.TUI.ShowThinking
	}
	if defined("compaction", "auto") {
		cfg.Compaction.Auto = file.Compaction.Auto
	}
	if defined("compaction", "reserve") {
		cfg.Compaction.Reserve = file.Compaction.Reserve
	}
	if defined("compaction", "keep_recent") {
		cfg.Compaction.KeepRecent = file.Compaction.KeepRecent
	}
	if defined("extensions", "timeout") {
		cfg.Extensions.Timeout = file.Extensions.Timeout
	}
	if defined("extensions", "disabled") {
		cfg.Extensions.Disabled = append(cfg.Extensions.Disabled, file.Extensions.Disabled...)
	}
	if defined("tools", "enabled") {
		cfg.Tools.Enabled = file.Tools.Enabled
		if cfg.Tools.Enabled == nil {
			cfg.Tools.Enabled = []string{}
		}
	}
	if defined("tools", "disabled") {
		cfg.Tools.Disabled = append(cfg.Tools.Disabled, file.Tools.Disabled...)
	}
	if defined("approval", "mode") {
		// A project may make approval stricter, never looser.
		cur, next := slices.Index(ApprovalModes, cfg.Approval.Mode), slices.Index(ApprovalModes, file.Approval.Mode)
		if project && next >= 0 && next < cur {
			*warnings = append(*warnings, fmt.Sprintf("%s: approval.mode %q is less strict than %q; a project config can only make approval stricter, so it is ignored", path, file.Approval.Mode, cfg.Approval.Mode))
		} else {
			cfg.Approval.Mode = file.Approval.Mode
		}
	}
	if defined("approval", "allow_tools") {
		cfg.Approval.AllowTools = file.Approval.AllowTools
	}
	return nil
}

func mergeProvider(base, over Provider, defined func(string) bool) Provider {
	out := base
	if defined("type") {
		out.Type = over.Type
	}
	if defined("base_url") {
		out.BaseURL = over.BaseURL
	}
	if defined("api_key_env") {
		out.APIKeyEnv = over.APIKeyEnv
	}
	if defined("api_key") {
		out.APIKey = over.APIKey
	}
	if defined("api_key_keyring") {
		out.APIKeyKeyring = over.APIKeyKeyring
	}
	if defined("flavor") {
		out.Flavor = over.Flavor
	}
	if defined("headers") {
		out.Headers = over.Headers
	}
	if defined("requests_per_minute") {
		out.RequestsPerMinute = over.RequestsPerMinute
	}
	if defined("tokens_per_minute") {
		out.TokensPerMinute = over.TokensPerMinute
	}
	if defined("debug_log") {
		out.DebugLog = over.DebugLog
	}
	if defined("stream_idle_timeout") {
		out.StreamIdleTimeout = over.StreamIdleTimeout
	}
	if defined("idle_compaction") {
		out.IdleCompaction = over.IdleCompaction
	}
	if defined("idle_compaction_min_tokens") {
		out.IdleCompactionMinTokens = over.IdleCompactionMinTokens
	}
	if defined("cache_ttl") {
		out.CacheTTL = over.CacheTTL
	}
	if defined("prompt_cache_key") {
		out.PromptCacheKey = over.PromptCacheKey
	}
	if defined("tool_format") {
		out.ToolFormat = over.ToolFormat
	}
	if defined("system_prompt_in") {
		out.SystemPromptIn = over.SystemPromptIn
	}
	if defined("history_in") {
		out.HistoryIn = over.HistoryIn
	}
	if defined("decode_entities") {
		out.DecodeEntities = over.DecodeEntities
	}
	if defined("stop_sequences") {
		out.StopSequences = over.StopSequences
	}
	return out
}

func upsertModel(models []Model, m Model) []Model {
	for i := range models {
		if models[i].ID == m.ID {
			models[i] = m
			return models
		}
	}
	return append(models, m)
}

// Validate checks internal consistency.
func (c Config) Validate() error {
	var errs []error
	seen := map[string]bool{}
	for _, m := range c.Models {
		if m.ID == "" {
			errs = append(errs, errors.New("model with empty id"))
			continue
		}
		if seen[m.ID] {
			errs = append(errs, fmt.Errorf("model %q defined twice", m.ID))
		}
		seen[m.ID] = true
		p, ok := c.Providers[m.Provider]
		if !ok {
			errs = append(errs, fmt.Errorf("model %q: unknown provider %q", m.ID, m.Provider))
		}
		if m.ThinkingBudget < 0 || m.CompactionReserve < 0 || m.CompactionKeepRecent < 0 {
			errs = append(errs, fmt.Errorf("model %q: thinking_budget, compaction_reserve and compaction_keep_recent must not be negative", m.ID))
		}
		if ok && m.ThinkingBudget > 0 && p.Type != ProviderOpenAICompat {
			errs = append(errs, fmt.Errorf("model %q: thinking_budget is only sent to openai-compat providers, not %s", m.ID, p.Type))
		}
		errs = append(errs, checkToolOptions("model "+strconv.Quote(m.ID), m.ToolFormat, m.SystemPromptIn, m.HistoryIn, m.DecodeEntities)...)
	}
	if !slices.Contains(ApprovalModes, c.Approval.Mode) {
		errs = append(errs, fmt.Errorf("approval.mode must be one of %s, not %q", strings.Join(ApprovalModes, ", "), c.Approval.Mode))
	}
	for name, p := range c.Providers {
		if !slices.Contains([]string{ProviderOpenAICompat, ProviderOpenAIResponses, ProviderAnthropic}, p.Type) {
			errs = append(errs, fmt.Errorf("provider %q: unsupported type %q", name, p.Type))
		}
		if p.BaseURL == "" {
			errs = append(errs, fmt.Errorf("provider %q: base_url is required", name))
		}
		if p.RequestsPerMinute < 0 || p.TokensPerMinute < 0 {
			errs = append(errs, fmt.Errorf("provider %q: rate limits must not be negative", name))
		}
		if p.IdleCompactionMinTokens < 0 || p.CacheTTL < 0 {
			errs = append(errs, fmt.Errorf("provider %q: idle_compaction_min_tokens and cache_ttl must not be negative", name))
		}
		if p.IdleCompaction && p.CacheLifetime() <= IdleCompactionLead {
			errs = append(errs, fmt.Errorf("provider %q: idle_compaction needs a cache_ttl above %d seconds", name, int(IdleCompactionLead.Seconds())))
		}
		if p.PromptCacheKey && p.Type == ProviderAnthropic {
			errs = append(errs, fmt.Errorf("provider %q: prompt_cache_key is only sent to openai-compat and openai-responses providers", name))
		}
		errs = append(errs, checkToolOptions("provider "+strconv.Quote(name), p.ToolFormat, p.SystemPromptIn, p.HistoryIn, p.DecodeEntities)...)
	}
	return errors.Join(errs...)
}

func checkToolOptions(what, format, systemIn, historyIn, decode string) []error {
	var errs []error
	check := func(key, v string, allowed ...string) {
		if v != "" && !slices.Contains(allowed, v) {
			errs = append(errs, fmt.Errorf("%s: %s must be one of %s, not %q", what, key, strings.Join(allowed, ", "), v))
		}
	}
	check("tool_format", format, ToolFormatNative, ToolFormatXML)
	check("system_prompt_in", systemIn, "system", "user")
	check("history_in", historyIn, "messages", "user")
	check("decode_entities", decode, "off", "auto", "always")
	return errs
}

// inherit fills the model's unset tool options from its provider.
func (m Model) inherit(p Provider) Model {
	if m.ToolFormat == "" {
		m.ToolFormat = p.ToolFormat
	}
	if m.SystemPromptIn == "" {
		m.SystemPromptIn = p.SystemPromptIn
	}
	if m.HistoryIn == "" {
		m.HistoryIn = p.HistoryIn
	}
	if m.DecodeEntities == "" {
		m.DecodeEntities = p.DecodeEntities
	}
	if m.StopSequences == nil {
		m.StopSequences = p.StopSequences
	}
	return m
}

// Default values for models given only as "provider/name".
const (
	DefaultContextWindow = 128000
	DefaultMaxOutput     = 16384
)

func (m Model) withDefaults() Model {
	if m.ContextWindow <= 0 {
		m.ContextWindow = DefaultContextWindow
	}
	if m.MaxOutput <= 0 {
		m.MaxOutput = DefaultMaxOutput
	}
	return m
}

// ErrNoModel is returned when no model is configured or given.
var ErrNoModel = errors.New("no model configured: add one to a provider's models in " + FileName + ", or pass --model provider/name")

// ResolveModel finds a model by id. A spec of the form "provider/name" that
// doesn't match a configured id creates an ad-hoc model with defaults. An
// empty spec means default_model, or else the first configured model.
func (c Config) ResolveModel(spec string) (Model, error) {
	if spec == "" {
		spec = c.DefaultModel
	}
	if spec == "" {
		if len(c.Models) > 0 {
			return c.Models[0].withDefaults().inherit(c.Providers[c.Models[0].Provider]), nil
		}
		return Model{}, ErrNoModel
	}
	for _, m := range c.Models {
		if m.ID == spec {
			return m.withDefaults().inherit(c.Providers[m.Provider]), nil
		}
	}
	prov, name, ok := strings.Cut(spec, "/")
	if ok {
		if pc, exists := c.Providers[prov]; exists {
			return Model{
				ID:            spec,
				Name:          name,
				Provider:      prov,
				ContextWindow: DefaultContextWindow,
				MaxOutput:     DefaultMaxOutput,
			}.inherit(pc), nil
		}
	}
	return Model{}, fmt.Errorf("unknown model %q (use a configured id or provider/name)", spec)
}

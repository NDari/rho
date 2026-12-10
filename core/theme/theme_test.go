package theme

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

func TestBuiltins(t *testing.T) {
	s := Builtin()
	if n := len(s.Names()); n != 17 {
		t.Fatalf("got %d built-in themes, want 17: %v", n, s.Names())
	}
	light := map[string]bool{
		"gruvbox-light": true, "github-light": true, "catppuccin-latte": true, "tokyo-night-day": true,
		"rose-pine-dawn": true, "solarized-light": true, "kanagawa-lotus": true,
	}
	for _, name := range s.Names() {
		th, _ := s.Get(name)
		if _, ok := chromastyles.Registry[th.Chroma]; !ok {
			t.Errorf("%s: unknown chroma style %q", name, th.Chroma)
		}
		if th.IsDark() == light[name] {
			t.Errorf("%s: IsDark() = %v", name, th.IsDark())
		}
		// Every role is set after deriving, so no frontend sees an empty color.
		for k, v := range th.CSSVars() {
			if v == "" {
				t.Errorf("%s: --%s is empty", name, k)
			}
		}
		if th.SearchFg == "" || th.DiffAddEmph == "" || th.StatusFg == "" {
			t.Errorf("%s: derived roles missing: %+v", name, th)
		}
	}
}

func TestResolve(t *testing.T) {
	s := Builtin()
	tests := []struct {
		name, theme, dark, light string
		systemDark               bool
		want                     string
		warn                     bool
	}{
		{"named", "nord", "", "", false, "nord", false},
		{"old name dark", "dark", "", "", true, "gruvbox-dark", true},
		{"old name light", "light", "", "", false, "github-light", true},
		{"system dark default", "system", "", "", true, "gruvbox-dark", false},
		{"system light default", "", "", "", false, "github-light", false},
		{"system dark chosen", "system", "dracula", "solarized-light", true, "dracula", false},
		{"system light chosen", "system", "dracula", "solarized-light", false, "solarized-light", false},
		{"unknown", "nope", "", "", true, "gruvbox-dark", true},
		{"unknown system pick", "system", "nope", "", true, "gruvbox-dark", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, warn := s.Resolve(tt.theme, tt.dark, tt.light, tt.systemDark)
			if got.Name != tt.want || (warn != "") != tt.warn {
				t.Errorf("got %q, warning %q; want %q, warning %v", got.Name, warn, tt.want, tt.warn)
			}
		})
	}
}

func TestUserThemes(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "themes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"mine.yml":     "# mine\nbase: nord\naccent: \"#ff0000\"\n",
		"old.yml":      "base: github-light",
		"bad.yml":      "base: nope\nchroma: nope\ncolour: x\n",
		"broken.yml":   "accent: [",
		"unquoted.yml": "accent: #ff0000\n",
		"plain.yml":    "accent: '#00ff00'",
		"bgonly.yml":   `{"base": "nord", "background": "#000000"}`,
		"ansi256.yml":  "accent: 39",
		"legacy.jsonc": "// from before YAML\n{\"base\": \"nord\", \"accent\": \"#0000ff\",}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, warnings := Load(home)
	nord, _ := s.Get("nord")

	mine, ok := s.Get("mine")
	if !ok || mine.Accent != "#ff0000" || mine.Background != nord.Background || mine.Chroma != "nord" {
		t.Errorf("mine = %+v", mine)
	}
	// The accent stands in for the tool name only where the base left it
	// to be derived; nord sets its own.
	if mine.ToolName != nord.ToolName {
		t.Errorf("mine.ToolName = %q, want nord's %q", mine.ToolName, nord.ToolName)
	}
	if old, _ := s.Get("old"); old.Background != "#ffffff" {
		t.Errorf("base = \"github-light\" should start from it, got background %q", old.Background)
	}
	if plain, _ := s.Get("plain"); plain.Chroma != "gruvbox" {
		t.Errorf("a theme without base should start from gruvbox-dark, got chroma %q", plain.Chroma)
	}
	// A new background re-derives the roles nord leaves empty.
	if bg, _ := s.Get("bgonly"); bg.Muted == nord.Muted {
		t.Errorf("bgonly.Muted = %q, want it derived from the new background", bg.Muted)
	}
	if a, _ := s.Get("ansi256"); a.Accent != "39" || a.ToolName != "#d3869b" {
		t.Errorf("ansi256 = %q / %q", a.Accent, a.ToolName)
	}

	joined := strings.Join(warnings, "\n")
	if l, _ := s.Get("legacy"); l.Accent != "#0000ff" || l.Background != nord.Background {
		t.Errorf("legacy JSONC theme not converted: %+v", l)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "legacy.yml")); err != nil || !strings.Contains(string(data), "# from before YAML") {
		t.Errorf("legacy.yml not written with its comment: %q %v", data, err)
	}
	if _, ok := s.Get("unquoted"); ok {
		t.Error("a theme with an unquoted color was loaded")
	}
	for _, want := range []string{`unknown base theme "nope"`, `unknown chroma style "nope"`, `unknown key "colour"`, "broken.yml", `accent: #ff0000 is read as a comment`, "converted " + filepath.Join(dir, "legacy.jsonc")} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q lack %q", joined, want)
		}
	}
}

func TestMixAndContrast(t *testing.T) {
	if got := Mix("#000000", "#ffffff", 0.5); got != "#808080" {
		t.Errorf("Mix = %q", got)
	}
	if got := Mix("39", "#ffffff", 0.5); got != "" {
		t.Errorf("Mix with an ANSI color = %q, want empty", got)
	}
	if Contrast("#fabd2f") != "#000000" || Contrast("#1f2328") != "#ffffff" {
		t.Error("Contrast picked the wrong text color")
	}
}

func TestCSSRule(t *testing.T) {
	th, _ := Builtin().Get("github-light")
	r := th.CSSRule(":root")
	for _, want := range []string{":root { color-scheme: light;", "--bg: #ffffff;", "--hl-keyword: #cf222e;"} {
		if !strings.Contains(r, want) {
			t.Errorf("rule lacks %q: %s", want, r)
		}
	}
}

// TestDerive checks every role derived from a theme's main colors, on a
// dark and on a light background. Light themes get stronger added-line
// backgrounds.
func TestDerive(t *testing.T) {
	main := Theme{Text: "#ffffff", Background: "#000000", Accent: "#0000ff", Success: "#00ff00", Error: "#ff0000", Warning: "#ffff00"}
	dark := main
	dark.Surface, dark.UserBg, dark.Border, dark.Subtle, dark.Muted = "#0d0d0d", "#1a1a1a", "#333333", "#595959", "#999999"
	dark.Thinking, dark.LineNumber, dark.ToolName, dark.StatusBg, dark.StatusFg = "#999999", "#595959", "#0000ff", "#1a1a1a", "#999999"
	dark.DiffAddSign, dark.DiffDelSign = "#00ff00", "#ff0000"
	dark.DiffAddBg, dark.DiffDelBg, dark.DiffAddEmph, dark.DiffDelEmph = "#002400", "#240000", "#004700", "#470000"
	dark.SearchBg, dark.SearchFg = "#ffff00", "#000000"
	if got := derive(main); got != dark {
		t.Errorf("dark:\n got %+v\nwant %+v", got, dark)
	}

	main.Text, main.Background = "#000000", "#ffffff"
	light := main
	light.Surface, light.UserBg, light.Border, light.Subtle, light.Muted = "#f2f2f2", "#e6e6e6", "#cccccc", "#a6a6a6", "#666666"
	light.Thinking, light.LineNumber, light.ToolName, light.StatusBg, light.StatusFg = "#666666", "#a6a6a6", "#0000ff", "#e6e6e6", "#666666"
	light.DiffAddSign, light.DiffDelSign = "#00ff00", "#ff0000"
	light.DiffAddBg, light.DiffDelBg, light.DiffAddEmph, light.DiffDelEmph = "#d6ffd6", "#ffdbdb", "#adffad", "#ffb8b8"
	light.SearchBg, light.SearchFg = "#ffff00", "#000000"
	if got := derive(main); got != light {
		t.Errorf("light:\n got %+v\nwant %+v", got, light)
	}
}

// TestLuminance checks the WCAG relative luminance, which decides IsDark
// and Contrast: channels at or below 10 are on the linear part of the
// curve.
func TestLuminance(t *testing.T) {
	tests := []struct {
		r, g, b float64
		want    float64
	}{
		{0, 0, 0, 0},
		{255, 255, 255, 1},
		{128, 128, 128, 0.21586},
		{10, 10, 10, 0.0030353},
		{0, 0, 255, 0.0722},
		{255, 0, 0, 0.2126},
	}
	for _, tt := range tests {
		if got := luminance(tt.r, tt.g, tt.b); math.Abs(got-tt.want) > 1e-5 {
			t.Errorf("luminance(%v, %v, %v) = %v, want %v", tt.r, tt.g, tt.b, got, tt.want)
		}
	}
	if got := Contrast("#0a0a0a"); got != "#ffffff" {
		t.Errorf("Contrast(#0a0a0a) = %q, want white", got)
	}
}

func TestValid(t *testing.T) {
	s := Builtin()
	for name, want := range map[string]bool{"system": true, "nord": true, "nope": false, "": false} {
		if got := s.Valid(name); got != want {
			t.Errorf("Valid(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestBrokenLegacyTheme checks that a TOML theme that does not convert is
// reported and not loaded.
func TestBrokenLegacyTheme(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "themes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "old.jsonc")
	if err := os.WriteFile(src, []byte(`{"accent": }`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, warnings := Load(home)
	if _, ok := s.Get("old"); ok {
		t.Error("a broken legacy theme was loaded")
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], src+" is no longer read, and converting it failed: ") {
		t.Errorf("warnings = %q", warnings)
	}
}

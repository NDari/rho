package manual

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/docs"
	"github.com/NDari/rho/core/prompt"
	"github.com/NDari/rho/core/tools"
)

// guides are the written pages after the generated ones, by docs topic.
var guides = []struct {
	topic, title string
	aliases      []string
}{
	{"config", "Configuration guide", []string{"configuration", "configuration guide"}},
	{"extensions", "Writing extensions", []string{"writing extensions", "extension guide"}},
	{"gui", "Desktop app", []string{"desktop app", "rho-gui"}},
	{"rpc", "RPC mode", []string{"rpc mode"}},
	{"spec", "Design spec", []string{"design spec"}},
}

// Build makes the manual: the generated pages, then the guides.
func Build(s Source) Manual {
	var m Manual
	m.Pages = append(m.Pages,
		Page{Name: "commands", Title: "Commands", Summary: "every slash command (built-in, prompt template, extension) and colon command", Aliases: []string{"slash commands", "colon commands"}, Body: commandsPage(s)},
		Page{Name: "keys", Title: "Keys", Summary: "key bindings", Aliases: []string{"keybindings", "key bindings", "keys"}, Body: keysPage(s)},
		Page{Name: "settings", Title: "Settings", Summary: "every config key: what it does, its default and its value now", Body: settingsPage(s)},
		Page{Name: "models", Title: "Models", Summary: "the providers and models configured", Aliases: []string{"providers"}, Body: modelsPage(s)},
		Page{Name: "tools", Title: "Tools", Summary: "the tools offered to the model, and approval", Body: toolsPage(s)},
		Page{Name: "context", Title: "Context", Summary: "the system prompt files, AGENTS.md, skills and prompt templates in effect", Aliases: []string{"skills", "templates"}, Body: contextPage(s)},
		Page{Name: "your-extensions", Title: "Your extensions", Summary: "the extensions found and what they add", Body: extensionsPage(s)},
	)
	for i := range m.Pages {
		m.Pages[i].Generated = true
	}
	for _, g := range guides {
		var summary string
		for _, t := range docs.Topics {
			if t.Name == g.topic {
				summary = t.Summary
			}
		}
		data, err := docs.Read(g.topic)
		body := string(data)
		if err != nil {
			body = "# " + g.title + "\n\nThis guide is missing from this build: " + err.Error() + "\n"
		}
		m.Pages = append(m.Pages, Page{Name: g.topic, Title: g.title, Summary: summary, Aliases: g.aliases, Body: body})
		if g.topic == "config" {
			m.Pages = append(m.Pages, configExamplePage())
		}
	}
	overview := Page{Name: "overview", Title: "Rho docs", Summary: "keys, commands and the list of pages", Aliases: []string{"help", "index", "contents"}, Generated: true}
	overview.Body = overviewPage(s, m)
	m.Pages = append([]Page{overview}, m.Pages...)
	return m
}

// configExampleFile is the example config with every key at its default.
const configExampleFile = "examples/config.jsonc"

// configExamplePage shows the example config, after the configuration
// guide.
func configExamplePage() Page {
	p := Page{Name: "config-example", Title: "Example config", Summary: "every config key with its default value, to copy from",
		Aliases: []string{"config example", "example config"}, File: configExampleFile}
	data, err := docs.Read(configExampleFile)
	if err != nil {
		p.Body = "# Example config\n\nThe example is missing from this build: " + err.Error() + "\n"
		return p
	}
	p.Body = "# Example config\n\nEvery config key with its default value. Copy the keys you want to change into `~/.rho/config.jsonc` or the project's `.rho/config.jsonc`; a key left out keeps its default. " +
		"`rho docs config example` prints the file as is, and it is installed as `" + configExampleFile + "` with the docs. The Settings page describes each key and its value in effect here.\n\n```jsonc\n" +
		strings.TrimRight(string(data), "\n") + "\n```\n"
	return p
}

// cell makes text safe for a table cell.
func cell(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

// code quotes a value as inline code.
func code(s string) string {
	if strings.Contains(s, "`") {
		return "`` " + s + " ``"
	}
	return "`" + s + "`"
}

// home shortens a path under the user's home directory.
func home(p string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if rel, err := filepath.Rel(h, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(filepath.Join("~", rel))
		}
	}
	return p
}

// allCommands lists every command available here, in name order: the
// built-in ones, prompt templates and extension commands.
func allCommands(s Source) []Command {
	var out []Command
	out = append(out, s.Frontend.Commands...)
	for _, t := range s.Templates {
		out = append(out, Command{t.Name, t.Description + " (prompt template)"})
	}
	for _, c := range s.ExtCommands {
		out = append(out, Command{c.Name, c.Description + " (" + c.Extension + ")"})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func overviewPage(s Source, m Manual) string {
	var b strings.Builder
	b.WriteString("# Rho docs\n\n")
	if s.Frontend.Intro != "" {
		b.WriteString(strings.TrimSpace(s.Frontend.Intro) + "\n\n")
	}
	if s.Frontend.Quick != "" {
		b.WriteString("## Keys\n\n" + strings.TrimSpace(s.Frontend.Quick) + "\n\nThe Keys page lists every key.\n\n")
	}
	b.WriteString("## Commands\n\n| Command | What it does |\n|---|---|\n")
	for _, c := range allCommands(s) {
		fmt.Fprintf(&b, "| /%s | %s |\n", c.Name, cell(c.Description))
	}
	if cmds := colonCommands(s); len(cmds) > 0 {
		b.WriteString("\n**Colon commands** (`tui.commands`, run in the TUI)\n\n| Command | What it does |\n|---|---|\n")
		for _, c := range cmds {
			fmt.Fprintf(&b, "| :%s | %s |\n", c.Name, cell(c.Description))
		}
	}
	b.WriteString("\nThe Commands page says more about each.\n\n## Pages\n\n| Page | What it covers |\n|---|---|\n")
	for _, p := range m.Pages {
		fmt.Fprintf(&b, "| %s | %s |\n", p.Name, cell(p.Summary))
	}
	return b.String()
}

// colonCommand is a colon command with its command line.
type colonCommand struct {
	Name, Description, Run string
	Pause                  bool
}

func colonCommands(s Source) []colonCommand {
	var out []colonCommand
	for name, c := range s.ColonCommands {
		if c.Run == "" {
			continue // ignored, with a warning at start
		}
		desc := c.Description
		if desc == "" {
			desc = "run " + c.Run
		}
		out = append(out, colonCommand{name, desc, c.Run, c.Pause == nil || *c.Pause})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func commandsPage(s Source) string {
	data, err := docs.Read("commands")
	body := string(data)
	if err != nil {
		body = "# Commands\n"
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(body, "\n") + "\n")
	b.WriteString("\n## Prompt templates\n\n")
	if len(s.Templates) == 0 {
		b.WriteString("None. A markdown file in `~/.rho/prompts/` or `.rho/prompts/` becomes a command named after the file; its first line (or a `description` in its frontmatter) is the description.\n")
	} else {
		b.WriteString("| Command | What it does | File |\n|---|---|---|\n")
		for _, t := range s.Templates {
			fmt.Fprintf(&b, "| /%s | %s | %s |\n", t.Name, cell(t.Description), cell(home(t.Path)))
		}
	}
	b.WriteString("\n## Extension commands\n\n")
	switch {
	case !s.Running:
		b.WriteString("Extension commands are known once extensions run: open the docs inside Rho (`/docs commands`) to see them.\n")
	case s.ExtensionsOff:
		b.WriteString("Extensions are turned off for this run.\n")
	case len(s.ExtCommands) == 0:
		b.WriteString("None.\n")
	default:
		b.WriteString("| Command | What it does | Extension |\n|---|---|---|\n")
		for _, c := range s.ExtCommands {
			fmt.Fprintf(&b, "| /%s | %s | %s |\n", c.Name, cell(c.Description), cell(c.Extension))
		}
	}
	b.WriteString("\n## Colon commands\n\n")
	cmds := colonCommands(s)
	if len(cmds) == 0 {
		b.WriteString("None. `tui.commands` in the global config adds colon commands, shell lines saved under a name (`:name`) that run a program in the terminal (see the Colon commands section of the configuration guide).\n")
	} else {
		b.WriteString("Set in `tui.commands` of the global config; they run in the TUI. Type `:name` and any arguments.\n\n| Command | What it does | Runs | Waits for a key |\n|---|---|---|---|\n")
		for _, c := range cmds {
			wait := "yes"
			if !c.Pause {
				wait = "no"
			}
			fmt.Fprintf(&b, "| :%s | %s | %s | %s |\n", c.Name, cell(c.Description), cell(code(c.Run)), wait)
		}
	}
	return b.String()
}

func keysPage(s Source) string {
	if s.Frontend.Keys == "" {
		return "# Keys\n\nThe key bindings of the TUI and the GUI are listed when the docs are opened there (`/docs keys`).\n"
	}
	return "# Keys\n\n" + strings.TrimSpace(s.Frontend.Keys) + "\n"
}

// lookup finds a dotted key in a JSON tree.
func lookup(tree map[string]any, key string) (any, bool) {
	var cur any = tree
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// value shows a JSON value.
func value(v any) string {
	switch v := v.(type) {
	case nil:
		return "not set"
	case string:
		if v == "" {
			return "not set"
		}
		return code(v)
	case []any:
		if len(v) == 0 {
			return "none"
		}
		var parts []string
		for _, x := range v {
			parts = append(parts, value(x))
		}
		return strings.Join(parts, ", ")
	case float64:
		return code(fmt.Sprint(v))
	case bool:
		return code(fmt.Sprint(v))
	default:
		data, _ := json.Marshal(v)
		return code(string(data))
	}
}

// fieldDefault is the value that applies when no file sets a key.
func fieldDefault(f config.Field, defaults map[string]any) any {
	if f.Default != nil {
		data, _ := json.Marshal(f.Default)
		var v any
		_ = json.Unmarshal(data, &v)
		return v
	}
	if v, ok := lookup(defaults, f.Key); ok {
		return v
	}
	return nil
}

// kind describes a field's kind for the reference.
func kind(f config.Field) string {
	switch f.Kind {
	case "int":
		return "whole number"
	case "number":
		return "number"
	case "bool":
		return "true or false"
	case "choice":
		if len(f.Choices) > 0 {
			var cs []string
			for _, c := range f.Choices {
				cs = append(cs, code(c))
			}
			return "one of " + strings.Join(cs, ", ")
		}
		return "a name"
	case "list":
		if len(f.Choices) > 0 {
			var cs []string
			for _, c := range f.Choices {
				cs = append(cs, code(c))
			}
			return "a list of " + strings.Join(cs, ", ")
		}
		return "a list of names"
	case "headers":
		return "names and values"
	case "pricing":
		return "input, output, cache_read and cache_write prices"
	}
	return "text"
}

func fieldText(b *strings.Builder, f config.Field, heading string) {
	fmt.Fprintf(b, "%s %s\n\n", heading, code(f.Key))
	if f.Description != "" {
		b.WriteString(f.Description + "\n\n")
	}
	fmt.Fprintf(b, "- Kind: %s\n", kind(f))
	if f.GlobalOnly {
		b.WriteString("- Only the global config may set it.\n")
	}
	if f.When != nil {
		fmt.Fprintf(b, "- %s\n", f.When.Why)
	}
}

func settingsPage(s Source) string {
	v := s.View
	var b strings.Builder
	b.WriteString("# Settings\n\nEvery key of the config files, with what it does, its default and the value in effect here. `/config KEY VALUE` changes a setting and saves it in the global config; in the GUI, `/config` opens the settings window. The configuration guide explains the files, and `rho docs config example` (the Example config page) prints every key at its default.\n\n")
	fmt.Fprintf(&b, "- Global config: %s", code(home(v.Global.Path)))
	if !v.Global.Exists {
		b.WriteString(" (not created yet: `rho init` writes an example)")
	}
	b.WriteString("\n")
	if v.Project != nil {
		fmt.Fprintf(&b, "- Project config: %s", code(home(v.Project.Path)))
		if !v.Project.Exists {
			b.WriteString(" (none)")
		}
		b.WriteString("\n")
	} else {
		b.WriteString("- Project config: none for this directory\n")
	}
	if v.Error != "" {
		fmt.Fprintf(&b, "\n**The config does not load:** %s\n", v.Error)
	}
	for _, w := range v.Warnings {
		fmt.Fprintf(&b, "\n**Warning:** %s\n", w)
	}
	for _, sec := range config.Sections {
		fmt.Fprintf(&b, "\n## %s\n", sec)
		for _, f := range config.FileFields {
			if f.Section != sec {
				continue
			}
			b.WriteString("\n")
			fieldText(&b, f, "###")
			cur, _ := lookup(v.Effective, f.Key)
			def := fieldDefault(f, v.Defaults)
			if cur == nil {
				cur = def
			}
			where := "default"
			if v.Project != nil {
				if _, ok := lookup(v.Project.Values, f.Key); ok {
					where = "set in the project config"
				}
			}
			if where == "default" {
				if _, ok := lookup(v.Global.Values, f.Key); ok {
					where = "set in the global config"
				}
			}
			fmt.Fprintf(&b, "- Now: %s (%s)\n", value(cur), where)
			if where != "default" {
				fmt.Fprintf(&b, "- Default: %s\n", value(def))
			}
		}
	}
	b.WriteString("\n## Providers\n\nEach provider is an entry of `providers`, by name, such as `providers.local`. Its keys are below; the Models page shows the providers configured.\n")
	for _, f := range config.ProviderFields {
		b.WriteString("\n")
		fieldText(&b, f, "###")
		if d := fieldDefault(f, nil); d != nil {
			fmt.Fprintf(&b, "- Default: %s\n", value(d))
		}
	}
	b.WriteString("\n## Model keys\n\nEach provider lists its models in `models`; a model's keys are below. The XML tool options, when a model does not set them, come from its provider.\n")
	for _, f := range config.ModelFields {
		b.WriteString("\n")
		fieldText(&b, f, "###")
		if d := fieldDefault(f, nil); d != nil {
			fmt.Fprintf(&b, "- Default: %s\n", value(d))
		}
	}
	b.WriteString("\n## Edited in the file\n\n- `tui.commands`: your colon commands (`:name`); the Commands page lists them and the configuration guide explains them.\n- `tui.keybindings`: reserved, not applied yet.\n")
	return b.String()
}

func modelsPage(s Source) string {
	v := s.View
	var b strings.Builder
	b.WriteString("# Models\n\n")
	def, _ := v.Effective["default_model"].(string)
	if s.Model != "" {
		fmt.Fprintf(&b, "- In use: %s (`/model` switches)\n", code(s.Model))
	}
	if def != "" {
		fmt.Fprintf(&b, "- Default for new sessions: %s\n", code(def))
	} else {
		b.WriteString("- Default for new sessions: not set (the first model of the first provider by name)\n")
	}
	provs, _ := v.Effective["providers"].(map[string]any)
	names := make([]string, 0, len(provs))
	for n := range provs {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		b.WriteString("\nNo providers are configured. `rho init` writes an example config; the configuration guide explains providers.\n")
	}
	var empty []string
	for _, n := range names {
		p, _ := provs[n].(map[string]any)
		if models, _ := p["models"].([]any); len(models) == 0 {
			empty = append(empty, code(n))
			continue
		}
		str := func(k string) string { x, _ := p[k].(string); return x }
		fmt.Fprintf(&b, "\n## %s\n\n", n)
		typ := str("type")
		if typ == "" {
			typ = config.ProviderOpenAICompat
		}
		fmt.Fprintf(&b, "- Type: %s\n", code(typ))
		if u := str("base_url"); u != "" {
			fmt.Fprintf(&b, "- Base URL: %s\n", code(u))
		}
		var key []string
		if e := str("api_key_env"); e != "" {
			state := "not set"
			if os.Getenv(e) != "" {
				state = "set"
			}
			key = append(key, fmt.Sprintf("the variable %s (%s)", code(e), state))
		}
		if k := str("api_key_keyring"); k != "" {
			key = append(key, fmt.Sprintf("the keychain account %s", code(k)))
		}
		if str("api_key") != "" {
			key = append(key, "the config file (in plain text)")
		}
		if len(key) == 0 {
			b.WriteString("- API key: none\n")
		} else {
			fmt.Fprintf(&b, "- API key from: %s\n", strings.Join(key, ", then "))
		}
		if h, _ := p["headers"].(map[string]any); len(h) > 0 {
			hs := slices.Sorted(maps.Keys(h))
			for i := range hs {
				hs[i] = code(hs[i])
			}
			fmt.Fprintf(&b, "- Extra headers: %s\n", strings.Join(hs, ", "))
		}
		models, _ := p["models"].([]any)
		b.WriteString("\n| Model | Context | Max output | Thinking | Images | Tools |\n|---|---|---|---|---|---|\n")
		for _, x := range models {
			md, _ := x.(map[string]any)
			id, _ := md["id"].(string)
			label := code(id)
			if id == s.Model {
				label += " (in use)"
			}
			if name, _ := md["name"].(string); name != "" && name != id {
				label += " as " + code(name)
			}
			num := func(k string) string {
				if f, ok := md[k].(float64); ok && f > 0 {
					return fmt.Sprint(int(f))
				}
				return ""
			}
			yes := func(k string) string {
				if t, _ := md[k].(bool); t {
					return "yes"
				}
				return ""
			}
			tf, _ := md["tool_format"].(string)
			if tf == "" {
				tf, _ = p["tool_format"].(string)
			}
			if tf == "" {
				tf = config.ToolFormatNative
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", cell(label), num("context_window"), num("max_output"), yes("supports_thinking"), yes("supports_images"), tf)
		}
	}
	if len(empty) > 0 {
		fmt.Fprintf(&b, "\nProviders with no models listed: %s. Add models under a provider to use it.\n", strings.Join(empty, ", "))
	}
	return b.String()
}

func toolsPage(s Source) string {
	var b strings.Builder
	b.WriteString("# Tools\n\n")
	mode, _ := lookup(s.View.Effective, "approval.mode")
	if m, _ := mode.(string); m != "" {
		fmt.Fprintf(&b, "Approval: %s. `auto` asks before every bash command, edits outside the project and extension tools that are not read-only; `strict` also before reads and edits inside the project; `off` never asks. Change it with `/config approval.mode`.\n\n", code(m))
	}
	if !s.Running {
		b.WriteString("Extension tools are known once extensions run: open the docs inside Rho (`/docs tools`) to see them. The built-in tools offered here:\n\n")
	} else {
		b.WriteString("The tools offered to the model now:\n\n")
	}
	if len(s.Tools) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Tool | From | Read-only |\n|---|---|---|\n")
		for _, t := range s.Tools {
			from := "built-in"
			if t.Extension != "" {
				from = t.Extension
			}
			ro := "no"
			if t.ReadOnly {
				ro = "yes"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", t.Name, cell(from), ro)
		}
	}
	var disabled []string
	if d, _ := lookup(s.View.Effective, "tools.disabled"); d != nil {
		if l, _ := d.([]any); len(l) > 0 {
			fmt.Fprintf(&b, "\nTurned off in `tools.disabled`: %s.\n", value(d))
			for _, n := range l {
				if n, ok := n.(string); ok {
					disabled = append(disabled, n)
				}
			}
		}
	}
	// The built-in tools not offered, so every tool has a section.
	var off []tools.Tool
	var offNames []string
	for _, t := range tools.Builtins() {
		n := t.Spec().Name
		if !slices.ContainsFunc(s.Tools, func(o Tool) bool { return o.Name == n }) {
			off = append(off, t)
			offNames = append(offNames, code(n))
		}
	}
	if len(off) > 0 {
		fmt.Fprintf(&b, "\nBuilt-in tools not offered here: %s. Their sections below say how to offer them.\n", strings.Join(offNames, ", "))
	}
	b.WriteString("\n`tools.enabled` picks the built-in tools and `--tools` replaces it for one run; the Settings page has both. " +
		"Whenever `bash` is not offered, `grep`, `find` and `ls` are added unless turned off, and side conversations (`/aside`) get every read-only built-in tool that is not turned off.\n")
	for _, t := range s.Tools {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", t.Name, strings.TrimSpace(t.Description))
	}
	for _, t := range off {
		spec := t.Spec()
		state := "Not offered here: add it to `tools.enabled` to offer it."
		if slices.Contains(disabled, spec.Name) {
			state = "Not offered here: turned off in `tools.disabled`."
		}
		if t.ReadOnly() {
			state += " Read-only."
		}
		fmt.Fprintf(&b, "\n## %s\n\n*%s*\n\n%s\n", spec.Name, state, strings.TrimSpace(spec.Description))
	}
	return b.String()
}

func contextPage(s Source) string {
	p := s.Paths
	var b strings.Builder
	b.WriteString("# Context\n\nWhat Rho adds to the system prompt here, and the files it comes from. `/context` shows how many tokens each part takes, and `/reload` reads the files again after you change them.\n\n## System prompt files\n\n| File | Here |\n|---|---|\n")
	files := []struct{ name, path string }{
		{"SYSTEM.md (project, replaces the built-in prompt)", p.Project("SYSTEM.md")},
		{"SYSTEM.md (global, replaces the built-in prompt)", filepath.Join(p.Home, "SYSTEM.md")},
		{"APPEND_SYSTEM.md (global, added after it)", filepath.Join(p.Home, "APPEND_SYSTEM.md")},
		{"APPEND_SYSTEM.md (project, added after it)", p.Project("APPEND_SYSTEM.md")},
		{"COMPACT.md (project, the compaction prompt)", p.Project("COMPACT.md")},
		{"COMPACT.md (global, the compaction prompt)", filepath.Join(p.Home, "COMPACT.md")},
	}
	for _, f := range files {
		state := "none"
		switch {
		case f.path == "":
			state = "project files ignored"
		case exists(f.path):
			state = "found"
		}
		shown := f.path
		if shown == "" {
			shown = "-"
		} else {
			shown = code(home(shown))
		}
		fmt.Fprintf(&b, "| %s %s | %s |\n", cell(f.name), cell(shown), state)
	}
	b.WriteString("\n## AGENTS.md\n\n")
	agents, err := prompt.AgentsFiles(p)
	switch {
	case err != nil:
		fmt.Fprintf(&b, "Could not read them: %s\n", err)
	case len(agents) == 0:
		b.WriteString("None found. Rho reads `~/.rho/AGENTS.md`, then every `AGENTS.md` from the repository root down to the working directory.\n")
	default:
		b.WriteString("Loaded in this order:\n\n")
		for _, f := range agents {
			fmt.Fprintf(&b, "- %s\n", code(home(f.Path)))
		}
	}
	b.WriteString("\n## Skills\n\nThe model sees each skill's name and description and reads the file when it needs it. Skills live in `~/.rho/skills/NAME/SKILL.md` and `.rho/skills/NAME/SKILL.md`.\n\n")
	if len(s.Skills) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Skill | Description | File |\n|---|---|---|\n")
		for _, k := range s.Skills {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(k.Name), cell(k.Description), cell(home(k.Path)))
		}
	}
	b.WriteString("\n## Prompt templates\n\nThe Commands page lists them as commands.\n")
	for _, w := range s.Warnings {
		fmt.Fprintf(&b, "\n**Warning:** %s\n", w)
	}
	return b.String()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func extensionsPage(s Source) string {
	var b strings.Builder
	b.WriteString("# Your extensions\n\n")
	dirs := code(home(filepath.Join(s.Paths.Home, "extensions")))
	if d := s.Paths.Project("extensions"); d != "" {
		dirs += " and " + code(home(d))
	}
	fmt.Fprintf(&b, "Rho looks for extensions in %s. `/extensions` turns them on and off, `/reload` restarts them, and the Writing extensions page explains how to make one.\n\n", dirs)
	switch {
	case !s.Running:
		b.WriteString("Extensions start only inside Rho: open the docs there (`/docs your-extensions`) to see them.\n")
		return b.String()
	case s.ExtensionsOff:
		b.WriteString("Extensions are turned off for this run.\n")
		return b.String()
	case len(s.Extensions) == 0:
		b.WriteString("None found.\n")
		return b.String()
	}
	for _, e := range s.Extensions {
		fmt.Fprintf(&b, "## %s\n\n", e.Name)
		scope := "global"
		if e.Project {
			scope = "project"
		}
		fmt.Fprintf(&b, "- Status: %s\n- Kind: %s, %s\n- Path: %s\n", e.Status, e.Kind, scope, code(home(e.Path)))
		if e.ID != "" && e.ID != e.Name {
			fmt.Fprintf(&b, "- Found as: %s (the name `extensions.disabled` uses)\n", code(e.ID))
		}
		if e.Err != "" {
			fmt.Fprintf(&b, "- Error: %s\n", e.Err)
		}
		if len(e.Tools) > 0 {
			fmt.Fprintf(&b, "- Tools: %s\n", strings.Join(e.Tools, ", "))
		}
		for _, c := range e.Commands {
			fmt.Fprintf(&b, "- Command /%s: %s\n", c.Name, c.Description)
		}
		if len(e.Hooks) > 0 {
			fmt.Fprintf(&b, "- Hooks: %s\n", strings.Join(e.Hooks, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

package manual

import (
	"slices"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/ext"
	"github.com/NDari/rho/core/prompt"
	"github.com/NDari/rho/core/tools"
)

// Frontend is what the frontend showing the manual adds to it.
type Frontend struct {
	// Name is "TUI", "GUI" or "CLI".
	Name string
	// Intro is markdown at the top of the Overview page: how to move
	// around the manual in this frontend.
	Intro string
	// Quick is markdown for the Overview page: the main keys and
	// prefixes.
	Quick string
	// Keys is the Keys page's markdown: every key binding.
	Keys string
	// Commands are the frontend's built-in slash commands.
	Commands []Command
}

// Command is a slash command with its one-line description.
type Command struct {
	Name        string
	Description string
}

// Tool is a tool offered to the model.
type Tool struct {
	Name        string
	Description string
	ReadOnly    bool
	// Extension is the extension that adds the tool ("" for built-in).
	Extension string
}

// Extension is an extension that was found.
type Extension struct {
	ID, Name, Kind, Path string
	Project              bool
	Status, Err          string
	Tools                []string
	Commands             []Command
	Hooks                []string
}

// ExtCommand is a command an extension adds.
type ExtCommand struct {
	Command
	Extension string
}

// Source is what the generated pages describe.
type Source struct {
	Frontend Frontend
	Paths    config.Paths
	View     config.View
	// Model is the model in use ("" when nothing runs, as in rho docs).
	Model     string
	Templates []prompt.Template
	Skills    []prompt.Skill
	// ColonCommands are the colon commands of tui.commands.
	ColonCommands map[string]config.Command
	// Running is set when the source is a running Rho: its tools and
	// extensions are known.
	Running bool
	Tools   []Tool
	// ExtensionsOff is set when extensions are turned off for this run.
	ExtensionsOff bool
	Extensions    []Extension
	ExtCommands   []ExtCommand
	Warnings      []string
}

// FromApp describes a running Rho.
func FromApp(a *app.App, f Frontend) Source {
	s := Source{
		Frontend:      f,
		Paths:         a.Paths,
		View:          config.LoadView(a.Paths),
		Model:         a.Agent.Model().ID,
		Templates:     a.Templates,
		Skills:        a.Skills,
		ColonCommands: a.Config.TUI.Commands,
		Running:       true,
	}
	owner := map[string]string{}
	if a.Ext == nil {
		s.ExtensionsOff = true
	} else {
		for _, x := range a.Ext.Extensions() {
			s.Extensions = append(s.Extensions, extension(x))
		}
		for _, e := range s.Extensions {
			for _, t := range e.Tools {
				owner[t] = e.Name
			}
		}
		for _, c := range a.Ext.Commands() {
			s.ExtCommands = append(s.ExtCommands, ExtCommand{Command{c.Name, c.Description}, c.Extension})
		}
	}
	for _, t := range a.Agent.Tools() {
		spec := t.Spec()
		s.Tools = append(s.Tools, Tool{Name: spec.Name, Description: spec.Description, ReadOnly: t.ReadOnly(), Extension: owner[spec.Name]})
	}
	return s
}

func extension(x *ext.Extension) Extension {
	x.Lock()
	defer x.Unlock()
	e := Extension{
		ID: x.ID, Name: x.Name, Kind: x.Kind, Path: x.Path, Project: x.Project,
		Status: x.Status, Err: x.Err, Hooks: slices.Clone(x.Info.Hooks),
	}
	for _, t := range x.Info.Tools {
		e.Tools = append(e.Tools, t.Name)
	}
	for _, c := range x.Info.Commands {
		e.Commands = append(e.Commands, Command{c.Name, c.Description})
	}
	return e
}

// FromPaths describes Rho in a directory without running it (rho docs):
// the config, skills and templates are read, but no extension starts, so
// only the built-in tools are known.
func FromPaths(p config.Paths, f Frontend) Source {
	s := Source{Frontend: f, Paths: p, View: config.LoadView(p)}
	var w []string
	s.Templates, w = prompt.LoadTemplates(p)
	s.Warnings = append(s.Warnings, w...)
	s.Skills, w = prompt.LoadSkills(p)
	s.Warnings = append(s.Warnings, w...)
	if cfg, _, err := config.Load(p); err == nil {
		s.ColonCommands = cfg.TUI.Commands
		if ts, _, err := tools.Select(cfg.Tools.Enabled, cfg.Tools.Disabled); err == nil {
			for _, t := range ts {
				spec := t.Spec()
				s.Tools = append(s.Tools, Tool{Name: spec.Name, Description: spec.Description, ReadOnly: t.ReadOnly()})
			}
		}
	}
	return s
}

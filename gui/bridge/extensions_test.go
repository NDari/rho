package bridge

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/ext"
)

// tallyExtension offers two tools and a command that answers with a
// notice.
const tallyExtension = `package main

import "rho"

func main() {
	rho.Info("tally", "0.1.0")
	for _, name := range []string{"tally_count", "tally_reset"} {
		rho.RegisterTool(rho.Tool{
			Name:        name,
			Description: "A test tool",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			ReadOnly:    true,
			Execute: func(ctx *rho.ToolContext, args map[string]any) (string, error) {
				return "ok", nil
			},
		})
	}
	rho.RegisterCommand("middle", "Says that it ran", func(args string) error {
		rho.UI.Notify("middle ran with " + args)
		return nil
	})
}
`

// newExtBridge opens a project with the tally extension installed, a
// tool of it turned off and prompt templates around its command, and
// starts the extensions with Ready.
func newExtBridge(t *testing.T) (*Bridge, *fakeHost) {
	t.Helper()
	files := map[string]string{
		"config.yml":               `{"tools": {"disabled": ["tally_reset"]}}`,
		"extensions/tally/main.go": tallyExtension,
		"prompts/alpha.md":         "First.\n",
		"prompts/zulu.md":          "Last.\n",
	}
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	writeFiles(t, home, files)
	h := newFakeHost()
	b := New(h, optsOpener(app.Options{}), t.TempDir())
	t.Cleanup(b.close)
	if info := b.Startup(); info.Error != "" {
		t.Fatal(info.Error)
	}
	b.Ready()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if exts := b.Extensions(); len(exts) == 1 && exts[0].Status == ext.StatusRunning {
			return b, h
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the extension did not start: %+v", b.Extensions())
	return nil, nil
}

func TestExtensions(t *testing.T) {
	b, h := newExtBridge(t)
	want := []ExtensionInfo{{ID: "tally", Name: "tally", Kind: ext.KindGo, Status: ext.StatusRunning, Tools: 2, ToolsOff: 1, Commands: 1}}
	if got := b.Extensions(); !slices.Equal(got, want) {
		t.Errorf("Extensions = %+v", got)
	}
	if !b.State().Extensions {
		t.Error("state says extensions are off")
	}
	// Extension commands are listed with the templates, by name.
	wantCmds := []Command{
		{Name: "alpha", Description: "First.", Source: "template"},
		{Name: "middle", Description: "Says that it ran", Source: "tally"},
		{Name: "zulu", Description: "Last.", Source: "template"},
	}
	if got := b.Commands(); !slices.Equal(got, wantCmds) {
		t.Errorf("Commands = %+v", got)
	}
	ok, err := b.RunCommand(context.Background(), "middle", "now", false)
	if !ok || err != nil {
		t.Fatalf("RunCommand = %v, %v", ok, err)
	}
	ran := [2]string{"info", "middle ran with now"}
	h.waitUntil(t, "notice from the command", func(evs []map[string]any) bool { return slices.Contains(noticesOf(evs), ran) })

	if err := b.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantNotice := [2]string{"info", "reloaded extensions, skills, prompt templates and context files"}
	h.waitUntil(t, "notice after Reload", func(evs []map[string]any) bool { return slices.Contains(noticesOf(evs), wantNotice) })
}

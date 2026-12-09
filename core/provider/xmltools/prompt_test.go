package xmltools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
)

var (
	promptRead = provider.ToolSpec{Name: "read", Description: "  Read a file.\n", Parameters: json.RawMessage(
		`{"type":"object","properties":{"path":{"type":"string","description":" File to read. "},"limit":{"type":"integer"}},"required":["path"]}`)}
	promptEdit   = provider.ToolSpec{Name: "edit", Description: "Edit a file.", Parameters: json.RawMessage(editSchema)}
	promptConfig = provider.ToolSpec{Name: "config", Description: "Change settings.", Parameters: json.RawMessage(`{"type":"object","properties":{
		"mode":{"enum":["fast","slow"]},
		"level":{"const":3},
		"target":{"anyOf":[{"type":"string"},{"type":"integer"}]},
		"tags":{"type":"array","items":{"type":"string"}},
		"extra":{},
		"label":{"type":["string","null"]},
		"settings":{"properties":{"depth":{"type":"integer","description":"How deep."}},"required":["depth"]},
		"values":{"type":"array"}
	},"required":["mode"]}`)}
	promptNoop = provider.ToolSpec{Name: "noop", Description: "Do nothing.", Parameters: json.RawMessage(`{"type":"object"}`)}
)

const (
	editBlock = "### edit\nEdit a file.\nParameters:\n" +
		"- path (string, required)\n" +
		"- edits (list of objects, required)\n  Each item has:\n    - old_text (string, required)\n    - new_text (string, required)"
	readBlock   = "### read\nRead a file.\nParameters:\n- path (string, required): File to read.\n- limit (integer, optional)"
	configBlock = "### config\nChange settings.\nParameters:\n" +
		"- mode (one of: \"fast\", \"slow\", required)\n" +
		"- level (exactly 3, optional)\n" +
		"- target (string or integer, optional)\n" +
		"- tags (list of string, optional)\n" +
		"- extra (any, optional)\n" +
		"- label (string or null, optional)\n" +
		"- settings (object, optional)\n  Fields:\n    - depth (integer, required): How deep.\n" +
		"- values (list of values, optional)"
	noopBlock = "### noop\nDo nothing.\nParameters:\n(no parameters)"
)

// TestInstructionsToolList pins how tools are described to the model: the
// type, whether each parameter is required, nested fields, and the example
// call (read when offered, else the first tool and its first parameter).
func TestInstructionsToolList(t *testing.T) {
	tests := []struct {
		name  string
		tools []provider.ToolSpec
		want  string
	}{
		{"all kinds", []provider.ToolSpec{promptEdit, promptRead, promptConfig, promptNoop},
			editBlock + "\n\n" + readBlock + "\n\n" + configBlock + "\n\n" + noopBlock +
				"\n\n## Example\n\n<tool_call name=\"read\">\n<parameter name=\"path\">path/to/file</parameter>\n</tool_call>"},
		{"no read tool", []provider.ToolSpec{promptEdit, promptNoop},
			editBlock + "\n\n" + noopBlock + "\n\n## Example\n\n<tool_call name=\"edit\">\n<parameter name=\"path\">...</parameter>\n</tool_call>"},
		{"first tool without parameters", []provider.ToolSpec{promptNoop, promptEdit},
			noopBlock + "\n\n" + editBlock + "\n\n## Example\n\n<tool_call name=\"noop\">\n\n</tool_call>"},
		{"no tools", nil, "\n\n## Example\n\n<tool_call name=\"tool_name\">\n\n</tool_call>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Instructions(tc.tools)
			const marker = "## Available tools\n\n"
			head, tail, ok := strings.Cut(got, marker)
			if !ok || !strings.HasPrefix(head, "# Tool use\n\n") {
				t.Fatalf("unexpected layout:\n%s", got)
			}
			if tail != tc.want {
				t.Errorf("tool list:\n%s\nwant:\n%s", tail, tc.want)
			}
		})
	}
}

// TestInstructionsToolsConnected pins the note that the tools work, first
// in the section: models given tools as text next to native function
// declarations (added by some gateways) assumed the text tools were not
// connected.
func TestInstructionsToolsConnected(t *testing.T) {
	got := Instructions([]provider.ToolSpec{promptRead})
	opening, _, _ := strings.Cut(got, "\n\nTo call a tool, write a tool call block")
	want := "# Tool use\n\nYou can call tools to act on the user's machine. These tools are connected: " +
		"every tool call you write in the format below is run on the user's machine and its result is sent back to you. " +
		"They are described here as text instead of as function declarations, but they work the same way. " +
		"If other tools or functions are also offered to you, do not use them for reading or writing files, " +
		"running commands or searching the user's project; use the tools listed below."
	if opening != want {
		t.Errorf("opening:\n%s\nwant:\n%s", opening, want)
	}
}

func TestRewriteMessages(t *testing.T) {
	img := func(name string) provider.Block {
		return provider.Block{Type: provider.BlockImage, MIME: "image/png", Data: []byte(name)}
	}
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Block{img("u1"), provider.Text("look")}},
		provider.UserText("and this"),
		// A reply with only thinking (for example cut off) adds no turn.
		{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockThinking, Text: "hmm"}}},
		{Role: provider.RoleAssistant, Content: []provider.Block{
			provider.Text("  "),
			{Type: provider.BlockToolCall, ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a.png"}`)},
			{Type: provider.BlockToolCall, ID: "c2", Name: "bash", Args: json.RawMessage(`{"command":"ls"}`)},
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{
			{Type: provider.BlockToolResult, CallID: "c1", Content: []provider.Block{provider.Text("ok"), img("r1")}},
			provider.ToolResult("c2", "boom", true),
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{
			{Type: provider.BlockToolResult, CallID: "c3", Content: []provider.Block{provider.Text("x"), img("r3")}},
		}},
		{Role: provider.RoleUser, Content: []provider.Block{img("u2")}},
	}
	calls := "<tool_call name=\"read\">\n<parameter name=\"path\">a.png</parameter>\n</tool_call>\n\n" +
		"<tool_call name=\"bash\">\n<parameter name=\"command\">ls</parameter>\n</tool_call>"
	r2 := "<tool_result name=\"bash\" status=\"error\">\nboom\n</tool_result>"
	assistant := provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{provider.Text(calls)}}

	t.Run("without images", func(t *testing.T) {
		omitted := "\n[1 image(s) omitted: this model does not accept images]"
		want := []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Block{provider.Text("[image omitted]"), provider.Text("look\n\nand this")}},
			assistant,
			{Role: provider.RoleUser, Content: []provider.Block{provider.Text(
				"<tool_result name=\"read\" status=\"ok\">\nok" + omitted + "\n</tool_result>\n\n" + r2 + "\n\n" +
					"<tool_result name=\"\" status=\"ok\">\nx" + omitted + "\n</tool_result>\n\n[image omitted]")}},
		}
		if got := rewriteMessages(msgs, false); !reflect.DeepEqual(got, want) {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	})
	t.Run("with images", func(t *testing.T) {
		want := []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Block{img("u1"), provider.Text("look\n\nand this")}},
			assistant,
			{Role: provider.RoleUser, Content: []provider.Block{
				provider.Text("<tool_result name=\"read\" status=\"ok\">\nok\n</tool_result>"),
				img("r1"),
				provider.Text(r2 + "\n\n<tool_result name=\"\" status=\"ok\">\nx\n</tool_result>"),
				img("r3"),
				img("u2"),
			}},
		}
		if got := rewriteMessages(msgs, true); !reflect.DeepEqual(got, want) {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	})
}

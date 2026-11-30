package events

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMarshalAddsType(t *testing.T) {
	tests := []struct {
		ev   Event
		want string
	}{
		{TextDelta{Text: "hi"}, `{"type":"text_delta","text":"hi"}`},
		{TurnStart{}, `{"type":"turn_start"}`},
	}
	for _, tt := range tests {
		got, err := Marshal(tt.ev)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tt.want {
			t.Errorf("Marshal(%T) = %s, want %s", tt.ev, got, tt.want)
		}
		if !json.Valid(got) {
			t.Errorf("invalid JSON: %s", got)
		}
	}
}

func TestDescribe(t *testing.T) {
	// JSON strings of 4000 and 4001 bytes, which indenting leaves as they
	// are.
	atLimit := `"` + strings.Repeat("x", 3998) + `"`
	long := `"` + strings.Repeat("x", 3999) + `"`
	tests := []struct {
		name                   string
		req                    ApprovalRequest
		title, detail, session string
	}{
		{"bash", ApprovalRequest{Tool: "bash", Class: ClassBash, Command: "go test ./..."},
			"Run this command?", "go test ./...", "Yes, and every command this session (any command at all)"},
		{"edit outside", ApprovalRequest{Tool: "edit", Class: ClassEditOutside, Path: "/x/a.go"},
			"Change a file outside the project?", "/x/a.go", "Yes, and other changes outside the project this session"},
		{"edit inside", ApprovalRequest{Tool: "write", Class: ClassEditInside, Path: "/p/a.go"},
			"Change this file?", "/p/a.go", "Yes, and other changes inside the project this session"},
		{"read with a path", ApprovalRequest{Tool: "read", Class: ClassRead, Path: "/p/a.go", Args: json.RawMessage(`{"path":"a.go"}`)},
			"Allow read?", "/p/a.go", "Yes, and other reads this session"},
		{"read without a path shows the arguments", ApprovalRequest{Tool: "search", Class: ClassRead, Args: json.RawMessage(`{"q":"x","n":2}`)},
			"Allow search?", "{\n  \"n\": 2,\n  \"q\": \"x\"\n}", "Yes, and other reads this session"},
		{"extension tool", ApprovalRequest{Tool: "deploy", Class: ClassOther, Args: json.RawMessage(`{"env":"prod"}`)},
			"Run the extension tool deploy?", "{\n  \"env\": \"prod\"\n}", "Yes, and deploy for the rest of this session"},
		{"arguments that are not JSON", ApprovalRequest{Tool: "deploy", Class: ClassOther, Args: json.RawMessage(`{bad`)},
			"Run the extension tool deploy?", "{bad", "Yes, and deploy for the rest of this session"},
		{"arguments at the limit", ApprovalRequest{Tool: "deploy", Class: ClassOther, Args: json.RawMessage(atLimit)},
			"Run the extension tool deploy?", atLimit, "Yes, and deploy for the rest of this session"},
		{"long arguments are cut", ApprovalRequest{Tool: "deploy", Class: ClassOther, Args: json.RawMessage(long)},
			"Run the extension tool deploy?", long[:4000] + "\n...", "Yes, and deploy for the rest of this session"},
	}
	for _, tt := range tests {
		title, detail, session := tt.req.Describe()
		if title != tt.title || detail != tt.detail || session != tt.session {
			t.Errorf("%s: Describe() =\n %q, %q, %q\nwant\n %q, %q, %q", tt.name, title, detail, session, tt.title, tt.detail, tt.session)
		}
	}
}

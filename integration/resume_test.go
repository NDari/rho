package integration

import (
	"bytes"
	"reflect"
	"testing"
)

// TestContinueKeepsStartingModel resumes a session started with --model
// on a model other than default_model, after the server restarted: the
// next request must go to the same model, in its tool format, with the
// whole earlier conversation (seen with a gemma-3 session that came back
// on the default model and was refused by the server).
func TestContinueKeepsStartingModel(t *testing.T) {
	xmlCall := textReply("<tool_call name=\"bash\">\n<parameter name=\"command\">ls && echo done</parameter>\n</tool_call>")
	e := newEnv(t, xmlCall, textReply("Noted: BLUE-HERON."), textReply("BLUE-HERON"))
	first := e.run("list the files and remember BLUE-HERON", runOpts{model: "xml"})
	if first.err != nil {
		t.Fatalf("first run: %v\n%s", first.err, first.stderr)
	}
	second := e.run("what did I ask you to remember?", runOpts{cont: true})
	if second.err != nil {
		t.Fatalf("continued run: %v\n%s", second.err, second.stderr)
	}
	if second.path != first.path {
		t.Fatalf("continued %s, want %s", second.path, first.path)
	}

	reqs := e.srv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want 3", len(reqs))
	}
	last := reqs[2]
	if last["model"] != "gemma" {
		t.Errorf("continued request went to model %v, want gemma", last["model"])
	}
	if _, ok := last["tools"]; ok {
		t.Error("continued request has native tools; the XML model takes them in the prompt")
	}
	// Everything sent before, then the last reply and the new question.
	before, after := e.sentMessages(1), e.sentMessages(2)
	if len(after) != len(before)+2 {
		t.Fatalf("continued request has %d messages, want %d", len(after), len(before)+2)
	}
	if got := roles(reopen(t, second.path)); got != "user assistant(bash) tool_result assistant user assistant" {
		t.Errorf("session = %s", got)
	}
}

// TestContinueSendsTheSameBytes checks that a continued session sends
// its earlier tool calls exactly as the live session did, so a server's
// prompt cache still matches: arguments with spaces and &, < and > used to
// come back compacted and \u-escaped from the session file.
func TestContinueSendsTheSameBytes(t *testing.T) {
	e := newEnv(t,
		callReply("bash", `{"command": "echo a && echo b > out.txt"}`),
		textReply("Done."),
		textReply("Still done."),
	)
	first := e.run("write out.txt", runOpts{})
	if first.err != nil {
		t.Fatalf("first run: %v\n%s", first.err, first.stderr)
	}
	second := e.run("anything else?", runOpts{cont: true})
	if second.err != nil {
		t.Fatalf("continued run: %v\n%s", second.err, second.stderr)
	}
	live, resumed := e.sentMessages(1), e.sentMessages(2)
	if len(resumed) != len(live)+2 {
		t.Fatalf("continued request has %d messages, want %d", len(resumed), len(live)+2)
	}
	if !reflect.DeepEqual(resumed[:len(live)], live) {
		t.Errorf("continued request differs from the live one:\nlive:    %v\nresumed: %v", live, resumed[:len(live)])
	}
	data, err := readAll(second.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`echo a && echo b > out.txt`)) {
		t.Errorf("session file does not hold the command as written:\n%s", data)
	}
}

package xmltools

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

type splitCall struct {
	name, body string
	complete   bool
}

type splitResult struct {
	text   string
	calls  []splitCall
	halted bool
	order  []string
}

var fenceLeak = regexp.MustCompile("```tool_call[\\s>]")

// runSplit feeds text in pseudo-random chunks of 1 to 7 bytes and checks
// the invariants that must hold for any chunking.
func runSplit(t *testing.T, text string, seed int) splitResult {
	t.Helper()
	s := seed
	rnd := func() int {
		s = (s*1103515245 + 12345) & 0x7fffffff
		return s
	}
	sp := &splitter{}
	var events []splitEvent
	for i := 0; i < len(text); {
		n := 1 + rnd()%7
		end := min(i+n, len(text))
		events = append(events, sp.push(text[i:end])...)
		i = end
	}
	events = append(events, sp.finish()...)
	var r splitResult
	body := ""
	for _, e := range events {
		switch e.kind {
		case splitText:
			r.text += e.text
			if len(r.order) == 0 || r.order[len(r.order)-1] != "text" {
				r.order = append(r.order, "text")
			}
			if strings.Contains(e.text, "<tool_call ") || strings.Contains(e.text, "<tool_call>") || fenceLeak.MatchString(e.text) {
				t.Fatalf("seed %d: a tag leaked into text: %q", seed, e.text)
			}
		case splitToolStart:
			body = ""
		case splitToolDelta:
			body += e.text
			if e.body != body {
				t.Fatalf("seed %d: body %q != deltas %q", seed, e.body, body)
			}
			if strings.Contains(e.body, "</tool_call") {
				t.Fatalf("seed %d: body holds a fragment of the close tag: %q", seed, e.body)
			}
		case splitToolEnd:
			if e.complete && e.body != body {
				t.Fatalf("seed %d: final body %q != deltas %q", seed, e.body, body)
			}
			r.calls = append(r.calls, splitCall{e.name, e.body, e.complete})
			r.order = append(r.order, "tool")
		case splitHalt:
			r.halted = true
		}
	}
	return r
}

func forSeeds(t *testing.T, text string, check func(t *testing.T, r splitResult)) {
	t.Helper()
	for seed := 1; seed <= 200; seed++ {
		check(t, runSplit(t, text, seed))
	}
}

func TestSplitterPlainText(t *testing.T) {
	in := "Hello <b>world</b>, a < b and tool_call is a word. <tool_calls> too."
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		if r.text != in || len(r.calls) != 0 {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterTextCallText(t *testing.T) {
	in := "Let me look.\n<tool_call name=\"bash\">\n<parameter name=\"command\">ls -la</parameter>\n</tool_call>\nDone."
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		want := splitCall{"bash", "\n<parameter name=\"command\">ls -la</parameter>\n", true}
		if r.text != "Let me look.\n\nDone." || len(r.calls) != 1 || r.calls[0] != want || strings.Join(r.order, ",") != "text,tool,text" {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterMultipleCalls(t *testing.T) {
	in := "<tool_call name='read' id=\"1\"><parameter name=\"path\">a.go</parameter></tool_call>\n<tool_call name=\"read\"><parameter name=\"path\">b.go</parameter></tool_call>"
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		if len(r.calls) != 2 || r.calls[0].name != "read" || r.calls[1].name != "read" || strings.TrimSpace(r.text) != "" {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterHaltsOnInventedResult(t *testing.T) {
	in := "<tool_call name=\"bash\"><parameter name=\"command\">ls</parameter></tool_call>\n<tool_result name=\"bash\">fake</tool_result> more"
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		if len(r.calls) != 1 || !r.halted || strings.Contains(r.text, "fake") {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterUnterminatedCall(t *testing.T) {
	in := "ok <tool_call name=\"write\"><parameter name=\"path\">x</parameter><parameter name=\"content\">abc"
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		if len(r.calls) != 1 || r.calls[0].complete || !strings.HasSuffix(r.calls[0].body, "abc") {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterTrailingPrefixBecomesText(t *testing.T) {
	if r := runSplit(t, "see <tool_ca", 3); r.text != "see <tool_ca" {
		t.Fatalf("got %+v", r)
	}
}

// The fenced forms are verbatim Gemma 3 output seen with llama.cpp.
func TestSplitterFencedForms(t *testing.T) {
	tests := []struct {
		name, in, text string
		call           splitCall
		bodyHas        string
	}{
		{"attributes on the fence line", "```tool_call name=\"edit\">\n<parameter name=\"path\">app.go</parameter>\n</tool_call>\n```", "", splitCall{name: "edit", complete: true}, "\n<parameter name=\"path\">"},
		{"inner tool wrapper", "```tool_call\n<tool name=\"edit\">\n<parameter name=\"path\">app.go</parameter>\n</tool>\n```", "", splitCall{"", "<tool name=\"edit\">\n<parameter name=\"path\">app.go</parameter>\n", true}, ""},
		{"inner tool_call tag", "```tool_call\n<tool_call name=\"read\">\n<parameter name=\"path\">a.go</parameter>\n</tool_call>\n```", "", splitCall{complete: true}, "<tool_call name=\"read\">"},
		{"JSON ends at the fence", "```tool_call\n{\"name\": \"bash\", \"arguments\": {\"command\": \"ls\"}}\n```\nafter", "\nafter", splitCall{"", "{\"name\": \"bash\", \"arguments\": {\"command\": \"ls\"}}", true}, ""},
		{"text around", "Sure.\n```tool_call name=\"read\">\n<parameter name=\"path\">a</parameter>\n</tool_call>\n```\nDone.", "Sure.\n\nDone.", splitCall{name: "read", complete: true}, ""},
		{"backticks inside a value", "```tool_call name=\"write\">\n<parameter name=\"content\">\n```js\nx()\n```\n</parameter>\n</tool_call>\n```", "", splitCall{name: "write", complete: true}, "```js\nx()\n```"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			forSeeds(t, tc.in, func(t *testing.T, r splitResult) {
				if r.text != tc.text || len(r.calls) != 1 {
					t.Fatalf("got %+v", r)
				}
				c := r.calls[0]
				if c.name != tc.call.name || c.complete != tc.call.complete || (tc.call.body != "" && c.body != tc.call.body) || !strings.Contains(c.body, tc.bodyHas) {
					t.Fatalf("call = %+v, want %+v", c, tc.call)
				}
			})
		})
	}
}

func TestSplitterOrdinaryFencesPassThrough(t *testing.T) {
	in := "Example:\n```go\nx := 1\n```\nand ```tool_calls``` too."
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		if r.text != in || len(r.calls) != 0 {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestSplitterDropsCopiedClosingTag(t *testing.T) {
	in := "Checking.\n<tool_call name=\"bash\">\n<parameter name=\"command\">ls</parameter>\n</tool_call>\n</instructions>"
	for seed := 1; seed <= 200; seed++ {
		s := seed
		sp := &splitter{drop: []string{"</instructions>"}}
		var text string
		var calls int
		feed := func(evs []splitEvent) {
			for _, e := range evs {
				switch e.kind {
				case splitText:
					text += e.text
				case splitToolEnd:
					calls++
				}
			}
		}
		for i := 0; i < len(in); {
			s = (s*1103515245 + 12345) & 0x7fffffff
			end := min(i+1+s%7, len(in))
			feed(sp.push(in[i:end]))
			i = end
		}
		feed(sp.finish())
		if strings.Contains(text, "instructions") || calls != 1 || strings.TrimSpace(text) != "Checking." {
			t.Fatalf("seed %d: text %q, calls %d", seed, text, calls)
		}
	}
}

// collectSplit gathers the text and calls of events.
func collectSplit(evs []splitEvent, text *string, calls *[]splitCall, halted *bool) {
	for _, e := range evs {
		switch e.kind {
		case splitText:
			*text += e.text
		case splitToolEnd:
			*calls = append(*calls, splitCall{e.name, e.body, e.complete})
		case splitHalt:
			*halted = true
		}
	}
}

// TestSplitterWholeChunk feeds each input as one chunk, as a server that
// sends large deltas does, so several markers are in the buffer at once.
// pushText is the text that must stream before the response ends (only a
// possible start of a marker may wait for more data).
func TestSplitterWholeChunk(t *testing.T) {
	const (
		callA   = `<tool_call name="a"><parameter name="x">1</parameter></tool_call>`
		fencedB = "```tool_call name=\"b\">\n<parameter name=\"y\">2</parameter>\n</tool_call>"
	)
	bodyA := splitCall{"a", `<parameter name="x">1</parameter>`, true}
	bodyB := splitCall{"b", "\n<parameter name=\"y\">2</parameter>\n", true}
	tests := []struct {
		name, in       string
		drop           []string
		pushText, text string
		calls          []splitCall
		halted         bool
	}{
		{name: "call then invented result", in: callA + "\n<tool_result name=\"a\">fake</tool_result> more",
			pushText: "\n", text: "\n", calls: []splitCall{bodyA}, halted: true},
		{name: "call then copied closing tag", in: callA + "</instructions>Done.", drop: []string{"</instructions>"},
			pushText: "Done.", text: "Done.", calls: []splitCall{bodyA}},
		{name: "invented result before copied closing tag", in: "Done.<tool_result>x</tool_result></instructions>", drop: []string{"</instructions>"},
			pushText: "Done.", text: "Done.", halted: true},
		{name: "plain call then fenced call", in: callA + "\n" + fencedB + "\n```\nend",
			pushText: "\n\nend", text: "\n\nend", calls: []splitCall{bodyA, bodyB}},
		{name: "fenced call then plain call", in: fencedB + "\n```\n" + callA,
			pushText: "\n", text: "\n", calls: []splitCall{bodyB, bodyA}},
		// Only a fenced call's own closing fence is dropped, never an
		// ordinary code block that follows a call.
		{name: "plain call then code block", in: callA + "\n```go\nx := 1\n```",
			pushText: "\n```go\nx := 1\n", text: "\n```go\nx := 1\n```", calls: []splitCall{bodyA}},
		{name: "JSON fenced call then code block", in: "```tool_call\n{\"name\": \"bash\", \"arguments\": {\"command\": \"ls\"}}\n```\n```sh\nls\n```",
			pushText: "\n```sh\nls\n", text: "\n```sh\nls\n```", calls: []splitCall{{"", `{"name": "bash", "arguments": {"command": "ls"}}`, true}}},
		{name: "fenced call without its closing fence", in: fencedB + "\nDone. more",
			pushText: "\nDone. more", text: "\nDone. more", calls: []splitCall{bodyB}},
		{name: "fenced call then text", in: fencedB + "\n```\nDone.",
			pushText: "\nDone.", text: "\nDone.", calls: []splitCall{bodyB}},
		{name: "similar tag before a call", in: "<tool_calls> are not calls. " + callA,
			pushText: "<tool_calls> are not calls. ", text: "<tool_calls> are not calls. ", calls: []splitCall{bodyA}},
		// An opening tag that never closes is shown as the text it is.
		{name: "unfinished opening tag", in: `ok <tool_call name="x"`, pushText: "ok ", text: `ok <tool_call name="x"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sp := &splitter{drop: tc.drop}
			var text string
			var calls []splitCall
			var halted bool
			collectSplit(sp.push(tc.in), &text, &calls, &halted)
			if text != tc.pushText {
				t.Errorf("streamed text = %q, want %q", text, tc.pushText)
			}
			collectSplit(sp.finish(), &text, &calls, &halted)
			if text != tc.text || halted != tc.halted || !reflect.DeepEqual(calls, tc.calls) {
				t.Errorf("text %q, calls %+v, halted %v; want %q, %+v, %v", text, calls, halted, tc.text, tc.calls, tc.halted)
			}
		})
	}
}

func TestSplitterSkipsSimilarTag(t *testing.T) {
	in := "<tool_calls> are not calls. <tool_call name=\"read\"><parameter name=\"path\">a</parameter></tool_call>"
	forSeeds(t, in, func(t *testing.T, r splitResult) {
		want := splitCall{"read", `<parameter name="path">a</parameter>`, true}
		if r.text != "<tool_calls> are not calls. " || len(r.calls) != 1 || r.calls[0] != want {
			t.Fatalf("got %+v", r)
		}
	})
}

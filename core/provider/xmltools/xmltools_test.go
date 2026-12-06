package xmltools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

var testTools = []provider.ToolSpec{
	{Name: "read", Description: "Read a file.", Parameters: json.RawMessage(readSchema)},
	{Name: "edit", Description: "Edit a file.", Parameters: json.RawMessage(editSchema)},
}

func history() []provider.Message {
	return []provider.Message{
		provider.UserText("fix it"),
		{Role: provider.RoleAssistant, Content: []provider.Block{
			{Type: provider.BlockThinking, Text: "hmm", Provider: "fake"},
			provider.Text("Looking."),
			{Type: provider.BlockToolCall, ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a.go"}`)},
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("c1", "package a", false)}},
		provider.UserText("and hurry"),
	}
}

func TestRequestRewrite(t *testing.T) {
	for _, inUser := range []bool{false, true} {
		var got provider.Request
		fp := fake.New("fake", fake.Step{Text: "ok", Check: func(r provider.Request) { got = r }})
		p := Wrap(fp, Options{SystemInUser: inUser, StopSequences: true})
		if _, err := p.Stream(context.Background(), provider.Request{System: "BASE", Tools: testTools, Messages: history()}, func(provider.StreamEvent) {}); err != nil {
			t.Fatal(err)
		}
		if len(got.Tools) != 0 {
			t.Error("native tools were sent")
		}
		if len(got.Stop) != 1 || got.Stop[0] != "<tool_result" {
			t.Errorf("stop = %v", got.Stop)
		}
		if len(got.Messages) != 3 {
			t.Fatalf("messages = %d, want 3 (user, assistant, merged user): %+v", len(got.Messages), got.Messages)
		}
		first := got.Messages[0].TextContent()
		if inUser {
			if got.System != "" || !strings.HasPrefix(first, "<instructions>\nBASE\n\n# Tool use") || !strings.HasSuffix(first, "</instructions>\n\nfix it") {
				t.Errorf("system in user: system=%q first=%q", got.System, first)
			}
		} else if !strings.HasPrefix(got.System, "BASE\n\n# Tool use") || first != "fix it" {
			t.Errorf("system=%q first=%q", got.System, first)
		}
		asst := got.Messages[1]
		if asst.Content[0].Type != provider.BlockThinking {
			t.Error("thinking was not kept for the adapter")
		}
		if want := "Looking.\n\n<tool_call name=\"read\">\n<parameter name=\"path\">a.go</parameter>\n</tool_call>"; asst.TextContent() != want {
			t.Errorf("assistant = %q", asst.TextContent())
		}
		if want := "<tool_result name=\"read\" status=\"ok\">\npackage a\n</tool_result>\n\nand hurry"; got.Messages[2].TextContent() != want {
			t.Errorf("merged user = %q", got.Messages[2].TextContent())
		}
	}
}

func TestResponseParsing(t *testing.T) {
	text := "Reading it.\n<tool_call name=\"read\">\n<parameter name=\"path\">a.go</parameter>\n<parameter name=\"limit\">5</parameter>\n</tool_call>\n<tool_call name=\"edit\">\n<parameter name=\"path\">a.go</parameter>\n</tool_call>\n<tool_result name=\"read\">invented</tool_result>"
	fp := fake.New("fake", fake.Step{Thinking: "plan", Text: text})
	var streamed strings.Builder
	var starts []string
	resp, err := Wrap(fp, Options{}).Stream(context.Background(), provider.Request{Tools: testTools, Messages: []provider.Message{provider.UserText("hi")}}, func(e provider.StreamEvent) {
		switch e.Kind {
		case provider.EventTextDelta:
			streamed.WriteString(e.Text)
		case provider.EventToolCallStart:
			starts = append(starts, e.Name)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(streamed.String(), "tool_call") || strings.Contains(streamed.String(), "invented") {
		t.Errorf("streamed text = %q", streamed.String())
	}
	if strings.Join(starts, ",") != "read,edit" {
		t.Errorf("tool starts = %v", starts)
	}
	c := resp.Message.Content
	if len(c) != 4 || c[0].Type != provider.BlockThinking || c[1].Text != "Reading it." {
		t.Fatalf("content = %+v", c)
	}
	if c[2].Name != "read" || string(c[2].Args) != `{"path":"a.go","limit":5}` || c[2].ArgsError != "" {
		t.Errorf("read call = %+v", c[2])
	}
	if c[3].Name != "edit" || c[3].ArgsError != "" {
		// Missing required arguments are left to the tool's own validation.
		t.Errorf("edit call = %+v", c[3])
	}
	if resp.StopReason != provider.StopToolUse || resp.Message.Meta.StopReason != provider.StopToolUse {
		t.Errorf("stop = %s", resp.StopReason)
	}
}

func TestMalformedCallGetsAnError(t *testing.T) {
	fp := fake.New("fake", fake.Step{Text: "<tool_call>please read a.go</tool_call>"})
	resp, err := Wrap(fp, Options{}).Stream(context.Background(), provider.Request{Tools: testTools, Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 1 || !strings.Contains(calls[0].ArgsError, "no name") || !strings.Contains(calls[0].ArgsError, "please read a.go") {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestPlainAnswer(t *testing.T) {
	fp := fake.New("fake", fake.Step{Text: "All done."})
	resp, err := Wrap(fp, Options{}).Stream(context.Background(), provider.Request{Tools: testTools, Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
	if err != nil || resp.Message.TextContent() != "All done." || resp.StopReason != provider.StopEnd {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
}

func TestCopiedInstructionsTagIsStripped(t *testing.T) {
	text := "Done.\n</instructions>"
	for _, inUser := range []bool{true, false} {
		fp := fake.New("fake", fake.Step{Text: text})
		resp, err := Wrap(fp, Options{SystemInUser: inUser}).Stream(context.Background(), provider.Request{Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
		if err != nil {
			t.Fatal(err)
		}
		want := "Done."
		if !inUser {
			want = text // only stripped when the prompt uses the wrapper
		}
		if got := resp.Message.TextContent(); got != want {
			t.Errorf("inUser=%v: text = %q, want %q", inUser, got, want)
		}
	}
}

// chunked streams its reply text in the given pieces and, like the real
// adapters, stops with the partial reply and ctx.Err() once ctx is done.
type chunked struct {
	pieces []string
	stop   provider.StopReason
	err    error
	sent   int
	req    provider.Request
}

func (c *chunked) Name() string { return "chunked" }

func (c *chunked) Stream(ctx context.Context, req provider.Request, onEvent func(provider.StreamEvent)) (provider.Response, error) {
	c.req = req
	var text strings.Builder
	reply := func(stop provider.StopReason) provider.Response {
		msg := provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
			{Type: provider.BlockThinking, Text: "plan", Provider: "chunked"},
			provider.Text(text.String()),
		}, Meta: provider.Meta{Provider: "chunked", StopReason: stop}}
		return provider.Response{Message: msg, Usage: provider.Usage{InputTokens: 7, OutputTokens: 3}, StopReason: stop}
	}
	onEvent(provider.StreamEvent{Kind: provider.EventThinkingDelta, Text: "plan"})
	for _, p := range c.pieces {
		if ctx.Err() != nil {
			return reply(provider.StopCancelled), ctx.Err()
		}
		c.sent++
		text.WriteString(p)
		onEvent(provider.StreamEvent{Kind: provider.EventTextDelta, Text: p})
	}
	if ctx.Err() != nil {
		return reply(provider.StopCancelled), ctx.Err()
	}
	stop := c.stop
	if stop == "" {
		stop = provider.StopEnd
	}
	return reply(stop), c.err
}

type recorded struct {
	events []provider.StreamEvent
}

func (r *recorded) on(e provider.StreamEvent) { r.events = append(r.events, e) }

func (r *recorded) text() string {
	var b strings.Builder
	for _, e := range r.events {
		if e.Kind == provider.EventTextDelta {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func toolReq() provider.Request {
	return provider.Request{Tools: testTools, Messages: []provider.Message{provider.UserText("hi")}}
}

// TestStreamStopsAtInventedResult: once the model starts writing a tool
// result itself, the request is cancelled, and the cancel is not an error.
func TestStreamStopsAtInventedResult(t *testing.T) {
	inner := &chunked{pieces: []string{
		"I'll read it.\n",
		"<tool_call name=\"read\">\n<parameter name=\"path\">a.go</parameter>\n</tool_call>\n",
		"<tool_res",
		"ult name=\"read\">package a</tool_result>",
		"more text",
	}}
	var rec recorded
	resp, err := Wrap(inner, Options{}).Stream(context.Background(), toolReq(), rec.on)
	if err != nil {
		t.Fatal(err)
	}
	if inner.sent != 4 {
		t.Errorf("the inner request got %d pieces through, want 4 (stopped at the invented result)", inner.sent)
	}
	c := resp.Message.Content
	if len(c) != 3 || c[0].Type != provider.BlockThinking || c[0].Text != "plan" || !reflect.DeepEqual(c[1], provider.Text("I'll read it.")) ||
		c[2].Name != "read" || string(c[2].Args) != `{"path":"a.go"}` || c[2].ArgsError != "" {
		t.Fatalf("content = %+v", c)
	}
	if resp.StopReason != provider.StopToolUse || resp.Message.Meta.StopReason != provider.StopToolUse || resp.Message.Role != provider.RoleAssistant {
		t.Errorf("stop = %s / %s", resp.StopReason, resp.Message.Meta.StopReason)
	}
	if resp.Usage != (provider.Usage{InputTokens: 7, OutputTokens: 3}) {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if got := rec.text(); got != "I'll read it.\n" {
		t.Errorf("streamed text = %q", got)
	}
}

func TestStreamStopReasons(t *testing.T) {
	tests := []struct {
		name  string
		inner *chunked
		text  string
		want  provider.StopReason
	}{
		// The inner stop was the cancel that ended the invented result.
		{"invented result without a call", &chunked{pieces: []string{"Done.", "<tool_result>x</tool_result>"}}, "Done.", provider.StopEnd},
		{"tool use without a parsed call", &chunked{pieces: []string{"Nothing to run."}, stop: provider.StopToolUse}, "Nothing to run.", provider.StopEnd},
		{"no stop reason", &chunked{pieces: []string{"Hi."}, stop: ""}, "Hi.", provider.StopEnd},
		{"max tokens kept", &chunked{pieces: []string{"A long"}, stop: provider.StopMaxTokens}, "A long", provider.StopMaxTokens},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := Wrap(tc.inner, Options{}).Stream(context.Background(), toolReq(), func(provider.StreamEvent) {})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Message.TextContent() != tc.text || resp.StopReason != tc.want || resp.Message.Meta.StopReason != tc.want {
				t.Errorf("text %q, stop %s / %s; want %q, %s", resp.Message.TextContent(), resp.StopReason, resp.Message.Meta.StopReason, tc.text, tc.want)
			}
		})
	}
}

func TestStreamInnerError(t *testing.T) {
	boom := &provider.Error{Kind: provider.ErrTransient, StatusCode: 502, Message: "bad gateway"}
	inner := &chunked{pieces: []string{"Partial <tool_call name=\"read\">"}, err: boom}
	resp, err := Wrap(inner, Options{}).Stream(context.Background(), toolReq(), func(provider.StreamEvent) {})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the inner error", err)
	}
	// The inner response comes back as it was, not parsed.
	if resp.Message.TextContent() != "Partial <tool_call name=\"read\">" {
		t.Errorf("text = %q", resp.Message.TextContent())
	}
}

// TestStreamCancelled: a user cancel keeps what was parsed and reports
// the cancel, even when a complete call was already parsed.
func TestStreamCancelled(t *testing.T) {
	inner := &chunked{pieces: []string{
		"Reading.",
		`<tool_call name="read"><parameter name="path">a.go</parameter></tool_call>`,
		" more",
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := Wrap(inner, Options{}).Stream(ctx, toolReq(), func(e provider.StreamEvent) {
		if e.Kind == provider.EventToolCallStart {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	c := resp.Message.Content
	if len(c) != 3 || !reflect.DeepEqual(c[1], provider.Text("Reading.")) || c[2].Name != "read" || string(c[2].Args) != `{"path":"a.go"}` {
		t.Errorf("content = %+v", c)
	}
	if resp.StopReason != provider.StopCancelled || resp.Message.Meta.StopReason != provider.StopCancelled {
		t.Errorf("stop = %s / %s", resp.StopReason, resp.Message.Meta.StopReason)
	}
}

// TestStreamToolEvents checks the events the UI shows while calls stream:
// one index per call, the call's id, and its name as soon as it is known
// (from the opening tag, or from the body when the tag had none).
func TestStreamToolEvents(t *testing.T) {
	inner := &chunked{pieces: []string{
		`<tool_call name="read">`,
		`<parameter name="path">a.go</parameter>`,
		"</tool_call>\n<tool_call>\n<tool name=\"edit\">",
		`<parameter name="path">b.go</parameter></tool>`,
		"\n</tool_call>",
	}}
	var rec recorded
	resp, err := Wrap(inner, Options{}).Stream(context.Background(), toolReq(), rec.on)
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 2 || calls[0].Name != "read" || string(calls[0].Args) != `{"path":"a.go"}` || calls[1].Name != "edit" || string(calls[1].Args) != `{"path":"b.go"}` {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].ArgsError != "" || calls[1].ArgsError != "" || calls[0].ID == calls[1].ID || !strings.HasPrefix(calls[0].ID, "call_") {
		t.Errorf("calls = %+v", calls)
	}
	want := []provider.StreamEvent{
		{Kind: provider.EventThinkingDelta, Text: "plan"},
		{Kind: provider.EventToolCallStart, Index: 0, ID: calls[0].ID, Name: "read"},
		{Kind: provider.EventToolCallDelta, Index: 0, Name: "read", Text: `<parameter name="path">a.go</parameter>`},
		{Kind: provider.EventToolCallStart, Index: 1, ID: calls[1].ID},
		{Kind: provider.EventToolCallDelta, Index: 1, Name: "edit", Text: "\n<tool name=\"edit\">"},
		{Kind: provider.EventToolCallDelta, Index: 1, Name: "edit", Text: `<parameter name="path">b.go</parameter></tool>`},
		{Kind: provider.EventToolCallDelta, Index: 1, Name: "edit", Text: "\n"},
	}
	if !reflect.DeepEqual(rec.events, want) {
		t.Errorf("events:\n%+v\nwant:\n%+v", rec.events, want)
	}
}

// A file being written may hold tags such as <name>; they don't rename the
// call.
func TestStreamNameTagInValue(t *testing.T) {
	text := "<tool_call name=\"write\">\n<parameter name=\"path\">pom.xml</parameter>\n<parameter name=\"content\">\n<project>\n  <name>demo</name>\n</project>\n</parameter>\n</tool_call>"
	tools := []provider.ToolSpec{{Name: "write", Description: "Write a file.", Parameters: json.RawMessage(writeSchema)}}
	resp, err := Wrap(fake.New("fake", fake.Step{Text: text}), Options{}).Stream(context.Background(),
		provider.Request{Tools: tools, Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 1 || calls[0].Name != "write" || string(calls[0].Args) != `{"path":"pom.xml","content":"<project>\n  <name>demo</name>\n</project>"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

// TestRequestShaping covers what is sent to the inner provider in the
// cases TestRequestRewrite does not.
func TestRequestShaping(t *testing.T) {
	tests := []struct {
		name       string
		opts       Options
		req        provider.Request
		wantSystem string
		wantStop   []string
		firstUser  string
	}{
		{"no tools, no instructions", Options{StopSequences: true}, provider.Request{System: "BASE", Stop: []string{"END"}, Messages: []provider.Message{provider.UserText("hi")}},
			"BASE", []string{"END"}, "hi"},
		{"no stop sequence unless asked", Options{}, provider.Request{System: "BASE", Tools: testTools, Messages: []provider.Message{provider.UserText("hi")}},
			"BASE\n\n" + Instructions(testTools), nil, "hi"},
		{"own stop sequences kept", Options{StopSequences: true}, provider.Request{Tools: testTools, Stop: []string{"END"}, Messages: []provider.Message{provider.UserText("hi")}},
			Instructions(testTools), []string{"END", "<tool_result"}, "hi"},
		{"nothing to move into the user message", Options{SystemInUser: true}, provider.Request{Messages: []provider.Message{provider.UserText("hi")}},
			"", nil, "hi"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inner := &chunked{pieces: []string{"ok"}}
			stop := append([]string(nil), tc.req.Stop...)
			if _, err := Wrap(inner, tc.opts).Stream(context.Background(), tc.req, func(provider.StreamEvent) {}); err != nil {
				t.Fatal(err)
			}
			got := inner.req
			if got.System != tc.wantSystem || !reflect.DeepEqual(got.Stop, tc.wantStop) || got.Tools != nil {
				t.Errorf("system %q, stop %q, tools %v; want %q, %q", got.System, got.Stop, got.Tools, tc.wantSystem, tc.wantStop)
			}
			if len(got.Messages) != 1 || got.Messages[0].TextContent() != tc.firstUser {
				t.Errorf("messages = %+v", got.Messages)
			}
			if !reflect.DeepEqual(tc.req.Stop, stop) {
				t.Errorf("the caller's stop list changed: %q", tc.req.Stop)
			}
		})
	}
}

// A value that parses as a float JSON can't hold (NaN, infinity) makes the
// arguments unencodable, and every argument is then dropped without an
// error for the model.
func TestNonFiniteNumberKeepsArguments(t *testing.T) {
	text := "<tool_call name=\"bash\"><parameter name=\"command\">sleep 1</parameter><parameter name=\"timeout\">inf</parameter></tool_call>"
	tools := []provider.ToolSpec{{Name: "bash", Description: "Run.", Parameters: json.RawMessage(bashSchema)}}
	resp, err := Wrap(fake.New("fake", fake.Step{Text: text}), Options{}).Stream(context.Background(),
		provider.Request{Tools: tools, Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	c := resp.Message.ToolCalls()[0]
	if want := `{"command":"sleep 1","timeout":"inf"}`; string(c.Args) != want {
		t.Errorf("args = %s, want %s (the non-finite value kept as text, for the tool to reject)", c.Args, want)
	}
}

func TestHistoryInUser(t *testing.T) {
	transcript := "<conversation>\nThe conversation so far, oldest first. Answer the message after it.\n\n" +
		"<user>\nfix it\n</user>\n\n" +
		"<assistant>\nLooking.\n\n<tool_call name=\"read\">\n<parameter name=\"path\">a.go</parameter>\n</tool_call>\n</assistant>\n" +
		"</conversation>\n\n" +
		"<tool_result name=\"read\" status=\"ok\">\npackage a\n</tool_result>\n\nand hurry"
	for _, inUser := range []bool{false, true} {
		var got provider.Request
		fp := fake.New("fake", fake.Step{Text: "ok", Check: func(r provider.Request) { got = r }})
		p := Wrap(fp, Options{SystemInUser: inUser, HistoryInUser: true})
		if _, err := p.Stream(context.Background(), provider.Request{System: "BASE", Tools: testTools, Messages: history()}, func(provider.StreamEvent) {}); err != nil {
			t.Fatal(err)
		}
		if len(got.Messages) != 1 || got.Messages[0].Role != provider.RoleUser || len(got.Messages[0].Content) != 1 {
			t.Fatalf("inUser=%v: messages = %+v, want one user message", inUser, got.Messages)
		}
		want := transcript
		if inUser {
			want = "<instructions>\nBASE\n\n" + Instructions(testTools) + "\n</instructions>\n\n" + transcript
		}
		if text := got.Messages[0].TextContent(); text != want {
			t.Errorf("inUser=%v: message =\n%s\nwant:\n%s", inUser, text, want)
		}
	}
}

func TestFoldHistory(t *testing.T) {
	img := provider.Block{Type: provider.BlockImage, MIME: "image/png", Data: []byte{1}}
	single := []provider.Message{provider.UserText("hi")}
	if got := foldHistory(single); !reflect.DeepEqual(got, single) {
		t.Errorf("one message: %+v", got)
	}
	got := foldHistory([]provider.Message{
		{Role: provider.RoleUser, Content: []provider.Block{provider.Text("look"), img, provider.Text("at this")}},
		{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockThinking, Text: "hmm"}, provider.Text("A cat.")}},
		{Role: provider.RoleUser, Content: []provider.Block{provider.Text("and now"), img}},
	})
	head := "<conversation>\nThe conversation so far, oldest first. Answer the message after it.\n\n<user>\nlook"
	want := []provider.Message{{Role: provider.RoleUser, Content: []provider.Block{
		provider.Text(head), img,
		provider.Text("\n\nat this\n</user>\n\n<assistant>\nA cat.\n</assistant>\n</conversation>\n\nand now"), img,
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folded = %+v\nwant %+v", got, want)
	}
}

func TestCopiedTurnTagsAreStripped(t *testing.T) {
	text := "<assistant>\nDone.\n</assistant>"
	for _, fold := range []bool{true, false} {
		fp := fake.New("fake", fake.Step{Text: text})
		resp, err := Wrap(fp, Options{HistoryInUser: fold}).Stream(context.Background(), provider.Request{Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {})
		if err != nil {
			t.Fatal(err)
		}
		want := "Done."
		if !fold {
			want = text // only stripped when the history is written as a transcript
		}
		if got := resp.Message.TextContent(); got != want {
			t.Errorf("fold=%v: text = %q, want %q", fold, got, want)
		}
	}
}

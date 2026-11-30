package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/replay"
)

type eventLog []provider.StreamEvent

func (l *eventLog) on(e provider.StreamEvent) { *l = append(*l, e) }

func usageChunk(prompt, completion, cached int) string {
	u, _ := json.Marshal(map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion,
		"prompt_tokens_details": map[string]int{"cached_tokens": cached}})
	return `{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":` + string(u) + `}`
}

func streamChunks(t *testing.T, chunks ...string) (provider.Response, eventLog, error) {
	t.Helper()
	srv := sseServer(t, chunks, nil)
	defer srv.Close()
	var log eventLog
	resp, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), log.on)
	return resp, log, err
}

func callBlock(id, name, args string) provider.Block {
	return provider.Block{Type: provider.BlockToolCall, ID: id, Name: name, Args: json.RawMessage(args), Provider: "local"}
}

// TestChatToolCallChunks covers the ways servers split tool calls into
// chunks: parallel calls on separate indexes or sharing index 0 with new
// ids, an id that arrives after the name, extra_content that is null on
// a later chunk, a call without a name (dropped), and arguments that are
// empty or not JSON.
func TestChatToolCallChunks(t *testing.T) {
	resp, log, err := streamChunks(t,
		chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":"}, "extra_content":{"sig":"s1"}}]}`, ""),
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"a\"}"}, "extra_content":null}]}`, ""),
		chunk(`{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"ls","arguments":""}}]}`, ""),
		chunk(`{"tool_calls":[{"index":1,"type":"function","function":{"name":"bash","arguments":"{\"command\""}}]}`, ""),
		chunk(`{"tool_calls":[{"index":1,"id":"c3","function":{"arguments":" oops"}}]}`, ""),
		chunk(`{"tool_calls":[{"index":2,"id":"c4","function":{"arguments":"{}"}}]}`, "tool_calls"),
		usageChunk(10, 5, 0),
	)
	if err != nil {
		t.Fatal(err)
	}
	r1 := callBlock("c1", "read", `{"path":"a"}`)
	r1.Opaque = json.RawMessage(`{"sig":"s1"}`)
	want := []provider.Block{r1, callBlock("c2", "ls", `{}`), callBlock("c3", "bash", `"{\"command\" oops"`)}
	if !reflect.DeepEqual(resp.Message.Content, want) {
		t.Errorf("content:\n%+v\nwant\n%+v", resp.Message.Content, want)
	}
	wantEvents := eventLog{
		{Kind: provider.EventToolCallStart, Index: 0, ID: "c1", Name: "read"},
		{Kind: provider.EventToolCallDelta, Index: 0, Name: "read", Text: `{"path":`},
		{Kind: provider.EventToolCallDelta, Index: 0, Name: "read", Text: `"a"}`},
		{Kind: provider.EventToolCallStart, Index: 1, ID: "c2", Name: "ls"},
		{Kind: provider.EventToolCallStart, Index: 2, Name: "bash"},
		{Kind: provider.EventToolCallDelta, Index: 2, Name: "bash", Text: `{"command"`},
		{Kind: provider.EventToolCallDelta, Index: 2, Name: "bash", Text: " oops"},
		{Kind: provider.EventToolCallStart, Index: 3, ID: "c4"},
		{Kind: provider.EventToolCallDelta, Index: 3, Text: "{}"},
	}
	if !reflect.DeepEqual(log, wantEvents) {
		t.Errorf("events:\n%+v\nwant\n%+v", log, wantEvents)
	}
	if resp.StopReason != provider.StopToolUse || resp.Usage != (provider.Usage{InputTokens: 10, OutputTokens: 5}) {
		t.Errorf("stop %s, usage %+v", resp.StopReason, resp.Usage)
	}
}

func TestChatCallWithoutID(t *testing.T) {
	resp, _, err := streamChunks(t, chunk(`{"tool_calls":[{"index":0,"type":"function","function":{"name":"ls","arguments":"{}"}}]}`, "tool_calls"))
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 1 || len(calls[0].ID) != len("call_")+16 || !strings.HasPrefix(calls[0].ID, "call_") {
		t.Errorf("calls = %+v, want a generated call_ id", calls)
	}
}

func TestChatReplies(t *testing.T) {
	tests := []struct {
		name    string
		chunks  []string
		content []provider.Block
		stop    provider.StopReason
		usage   provider.Usage
		events  eventLog
	}{
		{"reasoning field", []string{
			chunk(`{"role":"assistant","reasoning_content":null,"reasoning":"think"}`, ""),
			chunk(`{"content":"Hi"}`, "stop"),
		}, []provider.Block{{Type: provider.BlockThinking, Text: "think", Provider: "local"}, provider.Text("Hi")}, provider.StopEnd, provider.Usage{},
			eventLog{{Kind: provider.EventThinkingDelta, Text: "think"}, {Kind: provider.EventTextDelta, Text: "Hi"}}},
		{"reasoning field alone", []string{chunk(`{"role":"assistant","reasoning":"hm"}`, ""), chunk(`{"content":"Hi"}`, "stop")},
			[]provider.Block{{Type: provider.BlockThinking, Text: "hm", Provider: "local"}, provider.Text("Hi")}, provider.StopEnd, provider.Usage{},
			eventLog{{Kind: provider.EventThinkingDelta, Text: "hm"}, {Kind: provider.EventTextDelta, Text: "Hi"}}},
		// A call the server never named is dropped; later calls are kept.
		{"nameless call first", []string{
			chunk(`{"tool_calls":[{"index":0,"id":"c1","function":{"arguments":"{}"}}]}`, ""),
			chunk(`{"tool_calls":[{"index":1,"id":"c2","type":"function","function":{"name":"ls","arguments":"{}"}}]}`, "tool_calls"),
		}, []provider.Block{callBlock("c2", "ls", `{}`)}, provider.StopToolUse, provider.Usage{}, eventLog{
			{Kind: provider.EventToolCallStart, Index: 0, ID: "c1"},
			{Kind: provider.EventToolCallDelta, Index: 0, Text: "{}"},
			{Kind: provider.EventToolCallStart, Index: 1, ID: "c2", Name: "ls"},
			{Kind: provider.EventToolCallDelta, Index: 1, Name: "ls", Text: "{}"},
		}},
		{"cut off at the limit", []string{chunk(`{"content":"A long"}`, "length"), usageChunk(12, 0, 0)},
			[]provider.Block{provider.Text("A long")}, provider.StopMaxTokens, provider.Usage{InputTokens: 12},
			eventLog{{Kind: provider.EventTextDelta, Text: "A long"}}},
		// Usage reported early is kept when later chunks have none.
		{"usage before the end", []string{chunk(`{"content":"Hi"}`, ""), usageChunk(10, 5, 4), chunk(`{}`, "stop")},
			[]provider.Block{provider.Text("Hi")}, provider.StopEnd, provider.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 4},
			eventLog{{Kind: provider.EventTextDelta, Text: "Hi"}}},
		{"output tokens only", []string{chunk(`{"content":"Hi"}`, "stop"), usageChunk(0, 3, 0)},
			[]provider.Block{provider.Text("Hi")}, provider.StopEnd, provider.Usage{OutputTokens: 3},
			eventLog{{Kind: provider.EventTextDelta, Text: "Hi"}}},
		{"empty reply", []string{chunk(`{"content":""}`, "stop")}, nil, provider.StopEnd, provider.Usage{}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, log, err := streamChunks(t, tc.chunks...)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(resp.Message.Content, tc.content) || resp.StopReason != tc.stop || resp.Message.Meta.StopReason != tc.stop || resp.Usage != tc.usage {
				t.Errorf("got %+v, stop %s, usage %+v", resp.Message.Content, resp.StopReason, resp.Usage)
			}
			if *resp.Message.Meta.Usage != tc.usage || resp.Message.Meta.Model != "m" || resp.Message.Meta.Provider != "local" || resp.Message.Role != provider.RoleAssistant {
				t.Errorf("meta = %+v", resp.Message.Meta)
			}
			if !reflect.DeepEqual(log, tc.events) {
				t.Errorf("events = %+v, want %+v", log, tc.events)
			}
		})
	}
}

// TestRecordedChatContent checks every block of the recorded replies, not
// only the tool call.
func TestRecordedChatContent(t *testing.T) {
	for _, file := range []string{"llamacpp_chat_text.sse", "llamacpp_chat_tool_call.sse"} {
		t.Run(file, func(t *testing.T) {
			srv := replay.New(replay.Reply{Body: replay.Recording(file)})
			defer srv.Close()
			var c collected
			resp, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), c.on)
			if err != nil {
				t.Fatal(err)
			}
			blocks := resp.Message.Content
			if len(blocks) < 2 || blocks[0].Type != provider.BlockThinking || blocks[0].Text != c.thinking.String() || blocks[0].Provider != "local" {
				t.Fatalf("content = %+v", blocks)
			}
			kinds := ""
			for _, b := range blocks {
				kinds += string(b.Type) + " "
			}
			want := "thinking text "
			if strings.Contains(file, "tool_call") {
				want = "thinking tool_call "
			}
			if kinds != want {
				t.Errorf("blocks = %s, want %s", kinds, want)
			}
		})
	}
}

// TestChatErrorReplies checks the classification and the message of HTTP
// error replies, including ones without the usual JSON error.
func TestChatErrorReplies(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		kind   provider.ErrorKind
		msg    string
	}{
		{"forbidden", 403, `{"error":{"message":"no access"}}`, provider.ErrAuth, "HTTP 403: no access"},
		{"overflow by code", 400, `{"error":{"message":"too big","code":"context_length_exceeded","type":"invalid_request_error"}}`, provider.ErrContextOverflow, "HTTP 400: too big"},
		{"server error", 500, `{"error":{"message":"oops"}}`, provider.ErrTransient, "HTTP 500: oops"},
		{"no message", 502, `<html>bad gateway</html>`, provider.ErrTransient, "HTTP 502: Bad Gateway"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := replay.New(replay.Reply{Status: tc.status, Body: []byte(tc.body)})
			defer srv.Close()
			_, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			var pe *provider.Error
			if !errors.As(err, &pe) || pe.Kind != tc.kind || pe.StatusCode != tc.status || err.Error() != tc.msg {
				t.Errorf("err = %v (%+v), want kind %d, %q", err, pe, tc.kind, tc.msg)
			}
		})
	}
}

func TestListModels(t *testing.T) {
	srv := replay.New(replay.Reply{Status: 401, Body: []byte(`{"error":{"message":"bad key"}}`)})
	defer srv.Close()
	for _, l := range []provider.ModelLister{New(Options{BaseURL: srv.URL}), NewResponses(Options{BaseURL: srv.URL})} {
		if _, err := l.ListModels(context.Background()); provider.KindOf(err) != provider.ErrAuth {
			t.Errorf("err = %v, want an auth error", err)
		}
		srv.Add(replay.Reply{Status: 401, Body: []byte(`{"error":{"message":"bad key"}}`)})
	}
}

// TestMidStreamErrorMessages checks the text of in-stream errors.
func TestMidStreamErrorMessages(t *testing.T) {
	start := replay.Events(replay.Recording("llamacpp_chat_text.sse"))[:5]
	tests := []struct {
		name, event string
		want        provider.Error
	}{
		{"numeric code is the status", `{"error":{"code":503,"message":"busy"}}`, provider.Error{Kind: provider.ErrTransient, StatusCode: 503, Message: "busy"}},
		{"string code", `{"error":{"code":"rate_limit_exceeded","message":"slow"}}`, provider.Error{Kind: provider.ErrTransient, Message: "slow"}},
		{"Gemini status", `{"error":{"message":"used up","status":"RESOURCE_EXHAUSTED"}}`, provider.Error{Kind: provider.ErrTransient, Message: "used up"}},
		{"plain string", `{"error":"upstream connect error"}`, provider.Error{Kind: provider.ErrOther, Message: "upstream connect error"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := append([]byte(strings.Join(func() []string {
				var s []string
				for _, e := range start {
					s = append(s, string(e))
				}
				return s
			}(), "")), []byte("data: "+tc.event+"\n\n")...)
			srv := replay.New(replay.Reply{Body: body})
			defer srv.Close()
			_, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			var pe *provider.Error
			if !errors.As(err, &pe) || pe.Kind != tc.want.Kind || pe.StatusCode != tc.want.StatusCode || pe.Message != tc.want.Message || pe.Err == nil {
				t.Errorf("err = %+v, want %+v", pe, tc.want)
			}
		})
	}
}

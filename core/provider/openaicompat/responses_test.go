package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/replay"
)

// rstream builds a Responses API event stream in the shape llama.cpp and
// OpenAI send (see recordings/llamacpp_responses_*.sse).
func rstream(events ...string) []byte {
	var b strings.Builder
	for _, e := range events {
		var typ struct{ Type string }
		_ = json.Unmarshal([]byte(e), &typ)
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", typ.Type, e)
	}
	return []byte(b.String())
}

func completed(output string, usage string) string {
	return `{"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":[` + output + `],"usage":` + usage + `}}`
}

const okUsage = `{"input_tokens":5,"output_tokens":1,"total_tokens":6}`

func TestResponsesRequestBody(t *testing.T) {
	enc := `{"type":"reasoning","id":"rs_1","encrypted_content":"abc","summary":[]}`
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Block{provider.Text("look"), png("u1")}},
		{Role: provider.RoleAssistant, Content: []provider.Block{
			{Type: provider.BlockThinking, Text: "plain", Provider: "local"},
			{Type: provider.BlockThinking, Text: "enc", Provider: "local", Opaque: json.RawMessage(enc)},
			{Type: provider.BlockThinking, Text: "theirs", Provider: "other", Opaque: json.RawMessage(`{"type":"reasoning","id":"rs_x"}`)},
			provider.Text(""),
			provider.Text("Reading."),
			{Type: provider.BlockToolCall, ID: "c1", Name: "read"},
			{Type: provider.BlockToolCall, ID: "c2", Name: "shot", Args: json.RawMessage(`{"n":1}`)},
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{
			provider.Text("stray"),
			{Type: provider.BlockToolResult, CallID: "c1"},
			{Type: provider.BlockToolResult, CallID: "c2", Content: []provider.Block{provider.Text("shot:"), png("r1")}},
		}},
		provider.UserText("thanks"),
	}
	req := provider.Request{Model: "m", System: "sys", MaxTokens: 100, ReasoningEffort: "high", Messages: msgs,
		Tools: []provider.ToolSpec{{Name: "read", Description: "Read a file.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}}}
	reply := rstream(completed(`{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`, okUsage))
	for _, images := range []bool{true, false} {
		t.Run(map[bool]string{true: "images", false: "no images"}[images], func(t *testing.T) {
			srv := replay.New(replay.Reply{Body: reply})
			defer srv.Close()
			r := req
			r.SupportsImages = images
			if _, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), r, func(provider.StreamEvent) {}); err != nil {
				t.Fatal(err)
			}
			user := `{"type":"input_image","image_url":"data:image/png;base64,` + b64["u1"] + `"}`
			c2 := "shot:[image attached below]"
			after := `,{"type":"message","role":"user","content":[{"type":"input_text","text":"Images returned by the tool call above:"},{"type":"input_image","image_url":"data:image/png;base64,` + b64["r1"] + `"}]}`
			if !images {
				user = `{"type":"input_text","text":"[image omitted: model does not support images]"}`
				c2, after = "shot:[image omitted: model does not support images]", ""
			}
			want := `{"model":"m","store":false,"stream":true,"instructions":"sys","max_output_tokens":100,
				"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto","effort":"high"},
				"tools":[{"type":"function","name":"read","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}],
				"input":[
					{"type":"message","role":"user","content":[{"type":"input_text","text":"look"},` + user + `]},
					` + enc + `,
					{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Reading."}]},
					{"type":"function_call","call_id":"c1","name":"read","arguments":"{}"},
					{"type":"function_call","call_id":"c2","name":"shot","arguments":"{\"n\":1}"},
					{"type":"function_call_output","call_id":"c1","output":"(no output)"},
					{"type":"function_call_output","call_id":"c2","output":"` + c2 + `"}` + after + `,
					{"type":"message","role":"user","content":[{"type":"input_text","text":"thanks"}]}
				]}`
			sameJSON(t, "request", srv.Requests()[0], want)
		})
	}
	t.Run("minimal", func(t *testing.T) {
		srv := replay.New(replay.Reply{Body: reply})
		defer srv.Close()
		if _, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(),
			provider.Request{Model: "m", Messages: []provider.Message{provider.UserText("hi")}}, func(provider.StreamEvent) {}); err != nil {
			t.Fatal(err)
		}
		sameJSON(t, "request", srv.Requests()[0], `{"model":"m","store":false,"stream":true,
			"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto"},
			"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	})
}

func TestResponsesReplies(t *testing.T) {
	reasoning := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Plan."}],"content":[{"type":"reasoning_text","text":"raw"}],"encrypted_content":"enc"}`
	tests := []struct {
		name    string
		body    []byte
		content []provider.Block
		stop    provider.StopReason
		usage   provider.Usage
		events  eventLog
	}{
		{"reasoning, text and a call", rstream(
			`{"type":"response.created","response":{"id":"resp_1","object":"response","status":"in_progress"}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`,
			`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"Plan."}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`,
			`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"Read"}`,
			`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"ing."}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"path\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"\"a\"}"}`,
			completed(reasoning+`,{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Reading."}]},`+
				`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":"{\"path\":\"a\"}"}`,
				`{"input_tokens":50,"output_tokens":20,"total_tokens":70,"input_tokens_details":{"cached_tokens":30}}`),
		), []provider.Block{
			{Type: provider.BlockThinking, Text: "Plan.", Provider: "local", Opaque: json.RawMessage(reasoning)},
			provider.Text("Reading."),
			callBlock("call_1", "read", `{"path":"a"}`),
		}, provider.StopToolUse, provider.Usage{InputTokens: 50, OutputTokens: 20, CacheReadTokens: 30}, eventLog{
			{Kind: provider.EventThinkingDelta, Text: "Plan."},
			{Kind: provider.EventTextDelta, Text: "Read"},
			{Kind: provider.EventTextDelta, Text: "ing."},
			{Kind: provider.EventToolCallStart, Index: 2, ID: "call_1", Name: "read"},
			{Kind: provider.EventToolCallDelta, Index: 2, Name: "read", Text: `{"path":`},
			{Kind: provider.EventToolCallDelta, Index: 2, Name: "read", Text: `"a"}`},
		}},
		// Local servers send the raw reasoning as content, with no summary
		// and nothing encrypted.
		{"raw reasoning, empty message", rstream(
			`{"type":"response.reasoning_text.delta","output_index":0,"delta":"raw"}`,
			completed(`{"type":"reasoning","id":"rs_1","summary":[],"content":[{"type":"reasoning_text","text":"ra"},{"type":"reasoning_text","text":"w"}],"encrypted_content":""},`+
				`{"type":"message","id":"msg_0","role":"assistant","content":[]},`+
				`{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"refusal","refusal":"no"},{"type":"output_text","text":"Hi"}]}`, okUsage),
		), []provider.Block{{Type: provider.BlockThinking, Text: "raw", Provider: "local"}, provider.Text("Hi")},
			provider.StopEnd, provider.Usage{InputTokens: 5, OutputTokens: 1}, eventLog{{Kind: provider.EventThinkingDelta, Text: "raw"}}},
		{"cut off at the limit", rstream(
			`{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"A long"}]}],"usage":` + okUsage + `}}`,
		), []provider.Block{provider.Text("A long")}, provider.StopMaxTokens, provider.Usage{InputTokens: 5, OutputTokens: 1}, nil},
		{"incomplete for another reason", rstream(
			`{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[{"type":"message","content":[{"type":"output_text","text":"A"}]}]}}`,
		), []provider.Block{provider.Text("A")}, provider.StopEnd, provider.Usage{}, nil},
		{"calls without an id or valid arguments", rstream(
			completed(`{"type":"function_call","name":"ls","arguments":""},{"type":"function_call","call_id":"c2","name":"bash","arguments":"{oops"}`, okUsage),
		), []provider.Block{callBlock("", "ls", `{}`), callBlock("c2", "bash", `"{oops"`)}, provider.StopToolUse, provider.Usage{InputTokens: 5, OutputTokens: 1}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := replay.New(replay.Reply{Body: tc.body})
			defer srv.Close()
			var log eventLog
			resp, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), provider.Request{Model: "m", Messages: []provider.Message{provider.UserText("hi")}}, log.on)
			if err != nil {
				t.Fatal(err)
			}
			got := resp.Message.Content
			// Generated ids are random; check their form, then compare the rest.
			for i := range got {
				if got[i].Type == provider.BlockToolCall && tc.content[i].ID == "" {
					if !strings.HasPrefix(got[i].ID, "call_") || len(got[i].ID) != len("call_")+16 {
						t.Errorf("generated id %q", got[i].ID)
					}
					got[i].ID = ""
				}
			}
			if !reflect.DeepEqual(got, tc.content) {
				t.Errorf("content:\n%+v\nwant\n%+v", got, tc.content)
			}
			if resp.StopReason != tc.stop || resp.Message.Meta.StopReason != tc.stop || resp.Usage != tc.usage || *resp.Message.Meta.Usage != tc.usage || resp.Message.Meta.Model != "m" {
				t.Errorf("stop %s, usage %+v, meta %+v", resp.StopReason, resp.Usage, resp.Message.Meta)
			}
			if !reflect.DeepEqual(log, tc.events) {
				t.Errorf("events:\n%+v\nwant\n%+v", log, tc.events)
			}
		})
	}
}

func TestResponsesFailureMessages(t *testing.T) {
	tests := []struct {
		name, event string
		want        provider.Error
	}{
		{"failed without details", `{"type":"response.failed","response":{"status":"failed"}}`, provider.Error{Kind: provider.ErrOther, Message: "the response failed"}},
		{"failed without a message", `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":""}}}`, provider.Error{Kind: provider.ErrTransient, Message: "the response failed"}},
		{"failed with a type", `{"type":"response.failed","response":{"status":"failed","error":{"code":null,"message":"busy","type":"overloaded_error"}}}`, provider.Error{Kind: provider.ErrTransient, Message: "busy"}},
		{"error event", `{"type":"error","code":"insufficient_quota","message":"pay up"}`, provider.Error{Kind: provider.ErrOther, Message: "pay up"}},
		{"error event with a numeric code", `{"type":"error","code":429,"message":"slow down"}`, provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "slow down"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := replay.New(replay.Reply{Body: rstream(`{"type":"response.output_text.delta","output_index":0,"delta":"Hi"}`, tc.event)})
			defer srv.Close()
			resp, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			var pe *provider.Error
			if !errors.As(err, &pe) || *pe != tc.want {
				t.Errorf("err = %#v, want %+v", pe, tc.want)
			}
			// What streamed before the failure is kept.
			if !reflect.DeepEqual(resp.Message.Content, []provider.Block{provider.Text("Hi")}) {
				t.Errorf("content = %+v", resp.Message.Content)
			}
		})
	}
}

func TestResponsesFailureKeepsThinking(t *testing.T) {
	srv := replay.New(replay.Reply{Body: rstream(
		`{"type":"response.reasoning_text.delta","output_index":0,"delta":"think"}`,
		`{"type":"response.failed","response":{"status":"failed"}}`,
	)})
	defer srv.Close()
	resp, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
	want := []provider.Block{{Type: provider.BlockThinking, Text: "think", Provider: "local"}}
	if err == nil || !reflect.DeepEqual(resp.Message.Content, want) {
		t.Errorf("err %v, content %+v", err, resp.Message.Content)
	}
}

func TestResponsesCancelKeepsStreamed(t *testing.T) {
	body := rstream(
		`{"type":"response.reasoning_text.delta","output_index":0,"delta":"think"}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"Hel"}`,
	)
	srv := replay.New(replay.Reply{Body: body, Stall: true})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(ctx, request(), func(e provider.StreamEvent) {
		if e.Kind == provider.EventTextDelta {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	want := []provider.Block{{Type: provider.BlockThinking, Text: "think", Provider: "local"}, provider.Text("Hel")}
	if !reflect.DeepEqual(resp.Message.Content, want) || resp.StopReason != provider.StopCancelled || resp.Message.Meta.StopReason != provider.StopCancelled {
		t.Errorf("resp = %+v", resp)
	}
}

// TestRecordedResponsesContent checks the thinking and usage of the
// recorded Responses replies.
func TestRecordedResponsesContent(t *testing.T) {
	tests := []struct {
		file  string
		usage provider.Usage
	}{
		{"llamacpp_responses_tool_call.sse", provider.Usage{InputTokens: 281, OutputTokens: 176, CacheReadTokens: 277}},
	}
	for _, tc := range tests {
		srv := replay.New(replay.Reply{Body: replay.Recording(tc.file)})
		var c collected
		var log eventLog
		resp, err := NewResponses(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), request(), func(e provider.StreamEvent) {
			c.on(e)
			log.on(e)
		})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		b := resp.Message.Content
		if len(b) != 2 || b[0].Type != provider.BlockThinking || b[0].Text == "" || b[0].Text != c.thinking.String() || b[0].Replayed() {
			t.Fatalf("%s: content = %+v", tc.file, b)
		}
		if resp.Usage != tc.usage {
			t.Errorf("%s: usage = %+v, want %+v", tc.file, resp.Usage, tc.usage)
		}
		var args strings.Builder
		for _, e := range log {
			switch e.Kind {
			case provider.EventToolCallStart:
				if e.ID != b[1].ID || e.Name != "read" || e.Index != 1 {
					t.Errorf("start event = %+v", e)
				}
			case provider.EventToolCallDelta:
				if e.Name != "read" || e.Index != 1 {
					t.Errorf("delta event = %+v", e)
				}
				args.WriteString(e.Text)
			}
		}
		if args.String() != string(b[1].Args) {
			t.Errorf("streamed args %q, final %s", args.String(), b[1].Args)
		}
	}
}

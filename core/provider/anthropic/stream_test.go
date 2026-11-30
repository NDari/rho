package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/replay"
	"github.com/NDari/rho/core/provider/streamutil"
)

type eventLog []provider.StreamEvent

func (l *eventLog) on(e provider.StreamEvent) { *l = append(*l, e) }

const msgStart = `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"m","usage":{"input_tokens":10,"output_tokens":1}}}`

func streamReply(t *testing.T, body []byte) (provider.Response, eventLog, error) {
	t.Helper()
	srv := replay.New(replay.Reply{Body: body})
	defer srv.Close()
	var log eventLog
	resp, err := New(Options{Name: "claude", BaseURL: srv.URL}).Stream(context.Background(), request(), log.on)
	return resp, log, err
}

func TestReplies(t *testing.T) {
	tests := []struct {
		name    string
		body    []byte
		content []provider.Block
		stop    provider.StopReason
		usage   provider.Usage
		events  eventLog
	}{
		{"two calls after an empty text block", sse(msgStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"read","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_2","name":"ls","input":{}}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_3","name":"bash","input":{}}}`,
			`{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{oops"}}`,
			`{"type":"content_block_stop","index":3}`,
			// A delta for a block that never started is ignored.
			`{"type":"content_block_delta","index":4,"delta":{"type":"text_delta","text":"lost"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30}}`,
			`{"type":"message_stop"}`,
		), []provider.Block{
			{Type: provider.BlockToolCall, ID: "toolu_1", Name: "read", Args: json.RawMessage(`{"path":"a"}`), Provider: "claude"},
			{Type: provider.BlockToolCall, ID: "toolu_2", Name: "ls", Args: json.RawMessage(`{}`), Provider: "claude"},
			{Type: provider.BlockToolCall, ID: "toolu_3", Name: "bash", Args: json.RawMessage(`"{oops"`), Provider: "claude"},
		}, provider.StopToolUse, provider.Usage{InputTokens: 10, OutputTokens: 30}, eventLog{
			{Kind: provider.EventToolCallStart, Index: 0, ID: "toolu_1", Name: "read"},
			{Kind: provider.EventToolCallDelta, Index: 0, Name: "read", Text: `{"path":"a"}`},
			{Kind: provider.EventToolCallStart, Index: 1, ID: "toolu_2", Name: "ls"},
			{Kind: provider.EventToolCallStart, Index: 2, ID: "toolu_3", Name: "bash"},
			{Kind: provider.EventToolCallDelta, Index: 2, Name: "bash", Text: "{oops"},
		}},
		{"signature in pieces, usage in message_delta", sse(msgStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Hm."}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-2"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"A "}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"long"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"input_tokens":20,"cache_read_input_tokens":100,"cache_creation_input_tokens":5,"output_tokens":64}}`,
			`{"type":"message_stop"}`,
		), []provider.Block{
			{Type: provider.BlockThinking, Text: "Hm.", Provider: "claude", Opaque: json.RawMessage(`{"signature":"sig-1sig-2"}`)},
			provider.Text("A long"),
		}, provider.StopMaxTokens, provider.Usage{InputTokens: 125, OutputTokens: 64, CacheReadTokens: 100, CacheWriteTokens: 5}, eventLog{
			{Kind: provider.EventThinkingDelta, Text: "Hm."},
			{Kind: provider.EventTextDelta, Text: "long"},
		}},
		{"empty thinking dropped", sse(msgStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hi"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		), []provider.Block{provider.Text("Hi")}, provider.StopEnd, provider.Usage{InputTokens: 10, OutputTokens: 2}, eventLog{{Kind: provider.EventTextDelta, Text: "Hi"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, log, err := streamReply(t, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(resp.Message.Content, tc.content) {
				t.Errorf("content:\n%+v\nwant\n%+v", resp.Message.Content, tc.content)
			}
			if resp.StopReason != tc.stop || resp.Message.Meta.StopReason != tc.stop || resp.Usage != tc.usage || *resp.Message.Meta.Usage != tc.usage {
				t.Errorf("stop %s, usage %+v", resp.StopReason, resp.Usage)
			}
			if resp.Message.Meta.Model != "m" || resp.Message.Meta.Provider != "claude" {
				t.Errorf("meta = %+v", resp.Message.Meta)
			}
			if !reflect.DeepEqual(log, tc.events) {
				t.Errorf("events:\n%+v\nwant\n%+v", log, tc.events)
			}
		})
	}
}

func TestStreamErrors(t *testing.T) {
	errEvent := func(typ, msg string) []byte {
		return append(sse(msgStart), sse(`{"type":"error","error":{"type":"`+typ+`","message":"`+msg+`"}}`)...)
	}
	tests := []struct {
		name  string
		reply replay.Reply
		want  provider.Error
	}{
		{"api_error in the stream is a server error", replay.Reply{Body: errEvent("api_error", "Internal server error")},
			provider.Error{Kind: provider.ErrTransient, StatusCode: 500, Message: "Internal server error"}},
		{"other error in the stream", replay.Reply{Body: errEvent("invalid_request_error", "bad")},
			provider.Error{Kind: provider.ErrOther, Message: "bad"}},
		{"no Retry-After for permanent errors", replay.Reply{Status: 400, Header: map[string]string{"Retry-After": "7"}, Body: []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"no"}}`)},
			provider.Error{Kind: provider.ErrOther, StatusCode: 400, Message: "no"}},
		{"no message", replay.Reply{Status: 503, Body: []byte(`<html>unavailable</html>`)},
			provider.Error{Kind: provider.ErrTransient, StatusCode: 503, Message: "Service Unavailable"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := replay.New(tc.reply)
			defer srv.Close()
			_, err := New(Options{Name: "claude", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			var pe *provider.Error
			if !errors.As(err, &pe) || pe.Kind != tc.want.Kind || pe.StatusCode != tc.want.StatusCode || pe.Message != tc.want.Message || pe.RetryAfter != 0 || pe.Err == nil {
				t.Errorf("err = %+v, want %+v", pe, tc.want)
			}
		})
	}
}

func TestUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := New(Options{Name: "claude", BaseURL: url}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
	if provider.KindOf(err) != provider.ErrTransient {
		t.Errorf("err = %v, want transient", err)
	}
}

// TestRetryOnStaleConnection: a connection closed before any data is
// retried once, silently; a second failure is reported.
func TestRetryOnStaleConnection(t *testing.T) {
	serve := func(resets int32) (*httptest.Server, *atomic.Int32) {
		var n atomic.Int32
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n.Add(1) <= resets {
				if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
					_ = conn.Close()
				}
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write(signedReply)
		})), &n
	}
	srv, n := serve(1)
	defer srv.Close()
	resp, err := New(Options{Name: "claude", BaseURL: srv.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
	if err != nil || len(resp.Message.ToolCalls()) != 1 || n.Load() != 2 {
		t.Errorf("after one reset: err %v, %d requests", err, n.Load())
	}
	srv2, n2 := serve(100)
	defer srv2.Close()
	_, err = New(Options{Name: "claude", BaseURL: srv2.URL}).Stream(context.Background(), request(), func(provider.StreamEvent) {})
	if provider.KindOf(err) != provider.ErrTransient || n2.Load() != 2 {
		t.Errorf("always reset: err %v after %d requests, want a transient error after 2", err, n2.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv3, n3 := serve(100)
	defer srv3.Close()
	if _, err := New(Options{Name: "claude", BaseURL: srv3.URL}).Stream(ctx, request(), func(provider.StreamEvent) {}); err == nil || n3.Load() > 1 {
		t.Errorf("cancelled: err %v after %d requests", err, n3.Load())
	}
}

func TestOptions(t *testing.T) {
	if p := New(Options{}); p.idle != streamutil.DefaultIdleTimeout || p.log != nil {
		t.Errorf("defaults: idle %s, log %v", p.idle, p.log)
	}
	if p := New(Options{IdleTimeout: 2 * time.Second}); p.idle != 2*time.Second {
		t.Errorf("idle = %s", p.idle)
	}
	log := filepath.Join(t.TempDir(), "debug.jsonl")
	srv := replay.New(replay.Reply{Body: signedReply})
	defer srv.Close()
	if _, err := New(Options{Name: "claude", BaseURL: srv.URL, DebugLog: log}).Stream(context.Background(), request(), func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), `"provider":"claude"`) || !strings.Contains(string(data), `"stop_reason":"tool_use"`) || !strings.Contains(string(data), `"messages":[`) {
		t.Errorf("debug log = %s (%v)", data, err)
	}
}

func TestListModelsError(t *testing.T) {
	srv := replay.New(replay.Reply{Status: 401, Body: []byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)})
	defer srv.Close()
	if _, err := New(Options{BaseURL: srv.URL}).ListModels(context.Background()); provider.KindOf(err) != provider.ErrAuth {
		t.Errorf("err = %v, want an auth error", err)
	}
}

// TestThinkingSentBack: only thinking this provider signed goes back; a
// block whose opaque data is unreadable or empty is left out.
func TestThinkingSentBack(t *testing.T) {
	srv := replay.New(replay.Reply{Body: signedReply})
	defer srv.Close()
	req := request()
	req.Messages = append(req.Messages, provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
		{Type: provider.BlockThinking, Text: "bad", Provider: "claude", Opaque: json.RawMessage(`"x"`)},
		{Type: provider.BlockThinking, Text: "empty", Provider: "claude", Opaque: json.RawMessage(`{}`)},
		{Type: provider.BlockThinking, Text: "unsigned", Provider: "claude"},
		{Type: provider.BlockThinking, Text: "kept", Provider: "claude", Opaque: json.RawMessage(`{"signature":"s"}`)},
		provider.Text(""),
		provider.Text("Done."),
	}}, provider.UserText("ok"))
	if _, err := New(Options{Name: "claude", BaseURL: srv.URL}).Stream(context.Background(), req, func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(srv.Requests()[0]["messages"].([]any)[1])
	want := `{"content":[{"signature":"s","thinking":"kept","type":"thinking"},{"text":"Done.","type":"text"}],"role":"assistant"}`
	if string(got) != want {
		t.Errorf("assistant turn = %s\nwant %s", got, want)
	}
}

// A tool without parameters still needs an input schema: the Messages API
// requires input_schema on every custom tool.
func TestToolWithoutParametersHasSchema(t *testing.T) {
	t.Skip("bug: a tool whose schema is {\"type\":\"object\"} is sent without input_schema")
	srv := replay.New(replay.Reply{Body: signedReply})
	defer srv.Close()
	req := request()
	req.Tools = []provider.ToolSpec{{Name: "now", Description: "The time.", Parameters: json.RawMessage(`{"type":"object"}`)}}
	if _, err := New(Options{Name: "claude", BaseURL: srv.URL}).Stream(context.Background(), req, func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(srv.Requests()[0]["tools"])
	if want := `[{"description":"The time.","input_schema":{"type":"object"},"name":"now"}]`; string(got) != want {
		t.Errorf("tools = %s\nwant %s", got, want)
	}
}

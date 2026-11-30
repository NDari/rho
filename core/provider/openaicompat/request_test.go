package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/replay"
)

// jsonOf decodes a hand-written JSON value for comparison.
func jsonOf(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("bad JSON in test: %v\n%s", err, s)
	}
	return v
}

func sameJSON(t *testing.T, what string, got any, want string) {
	t.Helper()
	g, _ := json.Marshal(got)
	if !reflect.DeepEqual(jsonOf(t, string(g)), jsonOf(t, want)) {
		t.Errorf("%s:\n got %s\nwant %s", what, g, want)
	}
}

func png(name string) provider.Block {
	return provider.Block{Type: provider.BlockImage, MIME: "image/png", Data: []byte(name)}
}

// b64 is the base64 of the png() data used below.
var b64 = map[string]string{"u1": "dTE=", "r1": "cjE=", "r2": "cjI="}

// TestChatRequestBody checks the whole Chat Completions request for a
// conversation with every kind of content.
func TestChatRequestBody(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Block{provider.Text("look"), png("u1")}},
		{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockThinking, Text: "only thinking"}}},
		{Role: provider.RoleAssistant, Content: []provider.Block{
			{Type: provider.BlockThinking, Text: "hmm"},
			provider.Text("Reading."),
			{Type: provider.BlockToolCall, ID: "c1", Name: "read", Provider: "local"},
			{Type: provider.BlockToolCall, ID: "c2", Name: "shot", Args: json.RawMessage(`{"n":1}`), Provider: "local", Opaque: json.RawMessage(`{"k":"v"}`)},
			{Type: provider.BlockToolCall, ID: "c3", Name: "ls", Args: json.RawMessage(`{}`), Provider: "other", Opaque: json.RawMessage(`{"x":1}`)},
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{
			provider.Text("stray"),
			{Type: provider.BlockToolResult, CallID: "c1"},
			{Type: provider.BlockToolResult, CallID: "c2", Content: []provider.Block{provider.Text("shot:"), png("r1")}},
		}},
		{Role: provider.RoleToolResult, Content: []provider.Block{{Type: provider.BlockToolResult, CallID: "c3", Content: []provider.Block{png("r2")}}}},
		{Role: provider.RoleAssistant, Content: []provider.Block{{Type: provider.BlockToolCall, ID: "c4", Name: "ls", Args: json.RawMessage(`{}`)}}},
		{Role: provider.RoleToolResult, Content: []provider.Block{provider.ToolResult("c4", "a.go", false)}},
		provider.UserText("thanks"),
	}
	req := provider.Request{
		Model: "m", System: "sys", Messages: msgs, MaxTokens: 100, ReasoningEffort: "high", Stop: []string{"<tool_result"},
		Tools: []provider.ToolSpec{
			{Name: "read", Description: "Read a file.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
			{Name: "noop", Description: "Nothing."},
		},
	}
	for _, images := range []bool{true, false} {
		t.Run(map[bool]string{true: "images", false: "no images"}[images], func(t *testing.T) {
			var bodies []map[string]any
			srv := sseServer(t, []string{chunk(`{"content":"ok"}`, "stop")}, &bodies)
			defer srv.Close()
			r := req
			r.SupportsImages = images
			if _, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(context.Background(), r, func(provider.StreamEvent) {}); err != nil {
				t.Fatal(err)
			}
			user := `[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64["u1"] + `"}}]`
			c2, c3 := "shot:[image attached below]", "[image attached below]"
			after := `,{"role":"user","content":[{"type":"text","text":"Images returned by the tool calls above:"},` +
				`{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64["r1"] + `"}},` +
				`{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64["r2"] + `"}}]}`
			if !images {
				omit := "[image omitted: model does not support images]"
				user = `[{"type":"text","text":"look"},{"type":"text","text":"` + omit + `"}]`
				c2, c3, after = "shot:"+omit, omit, ""
			}
			want := `{
				"model":"m","stream":true,"stream_options":{"include_usage":true},
				"max_tokens":100,"reasoning_effort":"high","stop":["<tool_result"],
				"tools":[
					{"type":"function","function":{"name":"read","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}},
					{"type":"function","function":{"name":"noop","description":"Nothing."}}
				],
				"messages":[
					{"role":"system","content":"sys"},
					{"role":"user","content":` + user + `},
					{"role":"assistant","content":"Reading.","tool_calls":[
						{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}},
						{"id":"c2","type":"function","function":{"name":"shot","arguments":"{\"n\":1}"},"extra_content":{"k":"v"}},
						{"id":"c3","type":"function","function":{"name":"ls","arguments":"{}"}}
					]},
					{"role":"tool","tool_call_id":"c1","content":"(no output)"},
					{"role":"tool","tool_call_id":"c2","content":"` + c2 + `"},
					{"role":"tool","tool_call_id":"c3","content":"` + c3 + `"}` + after + `,
					{"role":"assistant","tool_calls":[{"id":"c4","type":"function","function":{"name":"ls","arguments":"{}"}}]},
					{"role":"tool","tool_call_id":"c4","content":"a.go"},
					{"role":"user","content":"thanks"}
				]}`
			sameJSON(t, "request", bodies[0], want)
		})
	}
}

func TestChatRequestOptions(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		req     provider.Request
		want    map[string]any // fields that must be present
		absent  []string
	}{
		{"defaults", "", provider.Request{Model: "m"}, nil, []string{"max_tokens", "max_completion_tokens", "reasoning_effort", "stop", "tools", "prompt_cache_key"}},
		{"OpenAI takes max_completion_tokens", "https://api.openai.com/v1", provider.Request{Model: "m", MaxTokens: 1},
			map[string]any{"max_completion_tokens": 1.0}, []string{"max_tokens"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{Name: "local", BaseURL: tc.baseURL})
			params, err := p.buildParams(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			js, _ := json.Marshal(params)
			var got map[string]any
			_ = json.Unmarshal(js, &got)
			for k, v := range tc.want {
				if !reflect.DeepEqual(got[k], v) {
					t.Errorf("%s = %v, want %v (%s)", k, got[k], v, js)
				}
			}
			for _, k := range tc.absent {
				if _, ok := got[k]; ok {
					t.Errorf("%s sent: %s", k, js)
				}
			}
		})
	}
}

func TestChatRequestErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	p := New(Options{Name: "local", BaseURL: srv.URL})
	for name, req := range map[string]provider.Request{
		"bad schema":   {Model: "m", Tools: []provider.ToolSpec{{Name: "read", Parameters: json.RawMessage(`{"type":`)}}},
		"unknown role": {Model: "m", Messages: []provider.Message{{Role: "system", Content: []provider.Block{provider.Text("x")}}}},
	} {
		if _, err := p.Stream(context.Background(), req, func(provider.StreamEvent) {}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests sent for invalid input", calls.Load())
	}
}

func TestNewOptions(t *testing.T) {
	tests := []struct {
		name, baseURL, flavor, want string
	}{
		{"Gemini found from the URL", "https://generativelanguage.googleapis.com/v1beta/openai/", "", FlavorGemini},
		{"explicit flavor kept", "https://generativelanguage.googleapis.com/v1beta/openai/", "other", "other"},
		{"plain server", "http://localhost:9931/v1", "", ""},
	}
	for _, tc := range tests {
		if got := New(Options{BaseURL: tc.baseURL, Flavor: tc.flavor}).flavor; got != tc.want {
			t.Errorf("%s: flavor = %q, want %q", tc.name, got, tc.want)
		}
	}
	if p := New(Options{}); p.idle <= 0 || p.log != nil {
		t.Errorf("defaults: idle %s, log %v", p.idle, p.log)
	}
}

// TestHeadersAndDebugLog checks the key (a placeholder for keyless local
// servers), extra headers and the debug log.
func TestHeadersAndDebugLog(t *testing.T) {
	var auth, extra []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		extra = append(extra, r.Header.Get("X-Extra"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + chunk(`{"content":"ok"}`, "stop") + "\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	log := filepath.Join(t.TempDir(), "debug.jsonl")
	req := provider.Request{Model: "m", Messages: []provider.Message{provider.UserText("hi")}}
	for _, o := range []Options{
		{Name: "local", BaseURL: srv.URL},
		{Name: "local", BaseURL: srv.URL, APIKey: "sk-test", Headers: map[string]string{"X-Extra": "1"}, DebugLog: log},
	} {
		if _, err := New(o).Stream(context.Background(), req, func(provider.StreamEvent) {}); err != nil {
			t.Fatal(err)
		}
		if _, err := NewResponses(o).Stream(context.Background(), req, func(provider.StreamEvent) {}); err == nil {
			t.Fatal("a Chat Completions reply is not a Responses stream")
		}
	}
	if want := []string{"Bearer none", "Bearer none", "Bearer sk-test", "Bearer sk-test"}; !reflect.DeepEqual(auth, want) {
		t.Errorf("Authorization = %q, want %q", auth, want)
	}
	if want := []string{"", "", "1", "1"}; !reflect.DeepEqual(extra, want) {
		t.Errorf("X-Extra = %q, want %q", extra, want)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"text":"ok"`) || !strings.Contains(lines[0], `"messages":[{"content":"hi","role":"user"}]`) ||
		!strings.Contains(lines[1], `"error":`) || !strings.Contains(lines[1], `"input":[`) {
		t.Errorf("debug log:\n%s", data)
	}
}

// resetServer closes the connection without a reply for the first
// resets requests, as a server does with a stale keep-alive connection,
// then replies with body.
func resetServer(t *testing.T, resets int32, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= resets {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	return srv, &n
}

// TestRetryOnStaleConnection: a connection closed before any data is
// retried once, silently; a second failure is reported.
func TestRetryOnStaleConnection(t *testing.T) {
	for _, r := range recordings[:4:4] {
		if r.file != "llamacpp_chat_text.sse" && r.file != "llamacpp_responses_text.sse" {
			continue
		}
		t.Run(r.file, func(t *testing.T) {
			body := replay.Recording(r.file)
			srv, n := resetServer(t, 1, body)
			defer srv.Close()
			resp, err := newStreamer(r, srv.URL, 0).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			if err != nil || !strings.Contains(resp.Message.TextContent(), "391") || n.Load() != 2 {
				t.Errorf("after one reset: err %v, text %q, %d requests", err, resp.Message.TextContent(), n.Load())
			}

			srv2, n2 := resetServer(t, 100, body)
			defer srv2.Close()
			_, err = newStreamer(r, srv2.URL, 0).Stream(context.Background(), request(), func(provider.StreamEvent) {})
			if provider.KindOf(err) != provider.ErrTransient || n2.Load() != 2 {
				t.Errorf("always reset: err %v, %d requests, want a transient error after 2", err, n2.Load())
			}
		})
	}
}

func TestRetryNotAfterCancel(t *testing.T) {
	srv, n := resetServer(t, 100, nil)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(Options{Name: "local", BaseURL: srv.URL}).Stream(ctx, request(), func(provider.StreamEvent) {})
	if err == nil || n.Load() > 1 {
		t.Errorf("err %v after %d requests", err, n.Load())
	}
}

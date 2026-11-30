package streamutil

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/provider"
)

// sendThrough runs a request with body through the middleware and returns
// the body the next handler read.
func sendThrough(t *testing.T, d *DebugLog, ctx context.Context, body io.Reader) string {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost:9931/v1/chat/completions", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sk-test-secret")
	var seen string
	resp, err := d.Middleware(req, func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			seen = string(b)
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return seen
}

type debugRecord struct {
	Time       time.Time       `json:"time"`
	Provider   string          `json:"provider"`
	StopReason string          `json:"stop_reason"`
	Error      string          `json:"error"`
	Usage      provider.Usage  `json:"usage"`
	Text       string          `json:"text"`
	Thinking   string          `json:"thinking"`
	ToolCalls  []debugCall     `json:"tool_calls"`
	Request    json.RawMessage `json:"request"`
}

type debugCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

func readLog(t *testing.T, path string) ([]debugRecord, string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs []debugRecord
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		var r debugRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad log line %q: %v", sc.Text(), err)
		}
		recs = append(recs, r)
	}
	return recs, string(data)
}

func TestNewDebugLogOff(t *testing.T) {
	if d := NewDebugLog(""); d != nil {
		t.Fatalf("NewDebugLog(\"\") = %v, want nil", d)
	}
	var d *DebugLog
	parent := context.Background()
	ctx, c := d.Start(parent)
	if ctx != parent || c != nil {
		t.Fatalf("nil log Start = %v, %v; want the parent context and no capture", ctx, c)
	}
	// A request still goes through with its body intact.
	if got := sendThrough(t, d, ctx, strings.NewReader(`{"a":1}`)); got != `{"a":1}` {
		t.Errorf("body = %q", got)
	}
	d.Write("p", c, provider.Response{}, nil) // must not panic
}

func TestDebugLogWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "debug.jsonl")
	d := NewDebugLog(path)

	before := time.Now().UTC().Add(-time.Second)
	ctx, c := d.Start(context.Background())
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	if got := sendThrough(t, d, ctx, strings.NewReader(body)); got != body {
		t.Fatalf("next saw body %q, want %q", got, body)
	}
	resp := provider.Response{
		Message: provider.Message{Role: provider.RoleAssistant, Content: []provider.Block{
			{Type: provider.BlockThinking, Text: "first "},
			provider.Text("Hello"),
			{Type: provider.BlockToolCall, ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a.go"}`)},
			{Type: provider.BlockThinking, Text: "second"},
			provider.Text(" there"),
			{Type: provider.BlockToolCall, ID: "c2", Name: "ls", Args: json.RawMessage(`{}`)},
		}},
		Usage:      provider.Usage{InputTokens: 120, OutputTokens: 30, CacheReadTokens: 100, CacheWriteTokens: 7},
		StopReason: provider.StopToolUse,
	}
	d.Write("local", c, resp, nil)

	// A failed request: the error replaces the stop reason, and a body
	// that is not JSON is left out.
	ctx2, c2 := d.Start(context.Background())
	sendThrough(t, d, ctx2, strings.NewReader("not json"))
	d.Write("local", c2, provider.Response{StopReason: provider.StopError}, errors.New("HTTP 500: boom"))
	after := time.Now().UTC().Add(time.Second)

	recs, raw := readLog(t, path)
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2:\n%s", len(recs), raw)
	}
	if strings.Contains(raw, "sk-test-secret") || strings.Contains(raw, "Authorization") {
		t.Errorf("log holds the auth header:\n%s", raw)
	}

	r := recs[0]
	if r.Time.Before(before) || r.Time.After(after) || r.Time.Location() != time.UTC {
		t.Errorf("time = %v, want a UTC time between %v and %v", r.Time, before, after)
	}
	if r.Provider != "local" || r.StopReason != "tool_use" || r.Error != "" {
		t.Errorf("provider, stop, error = %q, %q, %q", r.Provider, r.StopReason, r.Error)
	}
	if r.Usage != resp.Usage {
		t.Errorf("usage = %+v, want %+v", r.Usage, resp.Usage)
	}
	if r.Text != "Hello there" || r.Thinking != "first second" {
		t.Errorf("text, thinking = %q, %q", r.Text, r.Thinking)
	}
	wantCalls := []debugCall{{"read", json.RawMessage(`{"path":"a.go"}`)}, {"ls", json.RawMessage(`{}`)}}
	if len(r.ToolCalls) != len(wantCalls) {
		t.Fatalf("tool calls = %+v, want %+v", r.ToolCalls, wantCalls)
	}
	for i, w := range wantCalls {
		if r.ToolCalls[i].Name != w.Name || string(r.ToolCalls[i].Args) != string(w.Args) {
			t.Errorf("tool call %d = %s %s, want %s %s", i, r.ToolCalls[i].Name, r.ToolCalls[i].Args, w.Name, w.Args)
		}
	}
	if string(r.Request) != body {
		t.Errorf("request = %s, want %s", r.Request, body)
	}

	r = recs[1]
	if r.StopReason != "" || r.Error != "HTTP 500: boom" || r.Request != nil || r.Text != "" || r.ToolCalls != nil {
		t.Errorf("failed request record = %+v", r)
	}
}

func TestDebugLogNoCapture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "debug.jsonl")
	d := NewDebugLog(path)
	// A request made without Start's context is not captured.
	if got := sendThrough(t, d, context.Background(), strings.NewReader(`{"a":1}`)); got != `{"a":1}` {
		t.Errorf("body = %q", got)
	}
	d.Write("p", nil, provider.Response{}, nil)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a write without a capture created the log (stat err %v)", err)
	}

	// A request without a body logs no request.
	ctx, c := d.Start(context.Background())
	sendThrough(t, d, ctx, nil)
	d.Write("p", c, provider.Response{StopReason: provider.StopEnd}, nil)
	recs, raw := readLog(t, path)
	if len(recs) != 1 || recs[0].Request != nil || recs[0].StopReason != "end" {
		t.Errorf("log = %s", raw)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

func TestDebugLogBodyReadError(t *testing.T) {
	d := NewDebugLog(filepath.Join(t.TempDir(), "debug.jsonl"))
	ctx, _ := d.Start(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost:9931/v1", failingReader{})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	resp, err := d.Middleware(req, func(*http.Request) (*http.Response, error) {
		called = true
		return &http.Response{Body: http.NoBody}, nil
	})
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || err.Error() != "disk on fire" || resp != nil || called {
		t.Errorf("Middleware = %v, %v (next called %v); want the read error and no request sent", resp, err, called)
	}
}

func TestDebugLogUnwritable(t *testing.T) {
	// Logging must never break a request: a log in a missing directory
	// is skipped without a panic.
	d := NewDebugLog(filepath.Join(t.TempDir(), "missing", "debug.jsonl"))
	ctx, c := d.Start(context.Background())
	sendThrough(t, d, ctx, strings.NewReader(`{}`))
	d.Write("p", c, provider.Response{}, nil)
}

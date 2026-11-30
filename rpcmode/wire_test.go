package rpcmode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/ext"
	"github.com/NDari/rho/core/ext/rpc"
)

// rawClient drives Run with JSON lines, as another program would.
type rawClient struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan string // everything Run writes except events
}

func startRaw(t *testing.T) *rawClient {
	t.Helper()
	home := t.TempDir()
	t.Setenv("RHO_HOME", home)
	srv := chatServer(t)
	cfg := fmt.Sprintf(`{
	"default_model": "m",
	"providers": {"test": {
		"base_url": %q,
		"models":   [{"id": "m", "context_window": 32000}, {"id": "n", "context_window": 8000}],
	}},
}`, srv.URL)
	if err := os.WriteFile(filepath.Join(home, "config.jsonc"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), app.Options{Cwd: t.TempDir(), NoExtensions: true, Version: "test"}, inR, outW)
		_ = outW.Close()
	}()
	c := &rawClient{t: t, in: inW, lines: make(chan string, 100)}
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			if !strings.HasPrefix(sc.Text(), `{"jsonrpc":"2.0","method":"event"`) {
				c.lines <- sc.Text()
			}
		}
		close(c.lines)
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run after stdin closed = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run did not return after stdin closed")
		}
	})
	return c
}

// call sends a request line and returns the reply line.
func (c *rawClient) call(line string) string {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
	select {
	case l, ok := <-c.lines:
		if !ok {
			c.t.Fatal("the connection closed")
		}
		return l
	case <-time.After(10 * time.Second):
		c.t.Fatalf("no reply to %s", line)
		return ""
	}
}

// TestWireReplies checks the exact replies of the requests that do not
// start a turn, and the errors for bad requests.
func TestWireReplies(t *testing.T) {
	c := startRaw(t)
	var init struct {
		Result InitializeResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(c.call(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)), &init); err != nil {
		t.Fatal(err)
	}
	wantMethods := []string{"initialize", "prompt", "steer", "follow_up", "cancel", "wait", "session/info", "session/messages", "session/new", "set_model", "set_tools", "compact", "shutdown", "exit"}
	if r := init.Result; r.ProtocolVersion != 1 || r.RhoVersion != "test" || r.Session.Model != "m" || r.Session.ID == "" || !slices.Equal(r.Methods, wantMethods) {
		t.Errorf("initialize = %+v", r)
	}
	firstID := init.Result.Session.ID

	tests := []struct {
		req, want string
	}{
		{`{"jsonrpc":"2.0","id":2,"method":"set_tools","params":{"tools":["read"]}}`, `{"jsonrpc":"2.0","id":2,"result":{}}`},
		// No params: back to the configured set.
		{`{"jsonrpc":"2.0","id":3,"method":"set_tools"}`, `{"jsonrpc":"2.0","id":3,"result":{}}`},
		{`{"jsonrpc":"2.0","id":4,"method":"set_tools","params":{"tools":"read"}}`, `{"jsonrpc":"2.0","id":4,"error":{"code":-32602,"message":"tools must be a list of names"}}`},
		{`{"jsonrpc":"2.0","id":5,"method":"prompt","params":{}}`, `{"jsonrpc":"2.0","id":5,"error":{"code":-32602,"message":"text is required"}}`},
		{`{"jsonrpc":"2.0","id":6,"method":"steer"}`, `{"jsonrpc":"2.0","id":6,"error":{"code":-32602,"message":"text is required"}}`},
		{`{"jsonrpc":"2.0","id":7,"method":"follow_up","params":{"text":""}}`, `{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"text is required"}}`},
		{`{"jsonrpc":"2.0","id":8,"method":"steer","params":{"text":"faster"}}`, `{"jsonrpc":"2.0","id":8,"error":{"code":-32603,"message":"the agent is idle"}}`},
		{`{"jsonrpc":"2.0","id":9,"method":"follow_up","params":{"text":"then"}}`, `{"jsonrpc":"2.0","id":9,"error":{"code":-32603,"message":"the agent is idle"}}`},
		{`{"jsonrpc":"2.0","id":10,"method":"set_model","params":{}}`, `{"jsonrpc":"2.0","id":10,"error":{"code":-32602,"message":"model is required"}}`},
		{`{"jsonrpc":"2.0","id":11,"method":"set_model","params":{"model":"n"}}`, `{"jsonrpc":"2.0","id":11,"result":{}}`},
		{`{"jsonrpc":"2.0","id":12,"method":"cancel"}`, `{"jsonrpc":"2.0","id":12,"result":{}}`},
		{`{"jsonrpc":"2.0","id":13,"method":"session/messages"}`, `{"jsonrpc":"2.0","id":13,"result":{"messages":[]}}`},
		{`{"jsonrpc":"2.0","id":14,"method":"no/such"}`, `{"jsonrpc":"2.0","id":14,"error":{"code":-32601,"message":"unknown method no/such"}}`},
	}
	for _, tt := range tests {
		if got := c.call(tt.req); got != tt.want {
			t.Errorf("reply to %s\n got  %s\n want %s", tt.req, got, tt.want)
		}
	}

	var info struct {
		Result ext.SessionInfo `json:"result"`
	}
	if err := json.Unmarshal([]byte(c.call(`{"jsonrpc":"2.0","id":20,"method":"session/info"}`)), &info); err != nil {
		t.Fatal(err)
	}
	if info.Result.Model != "n" || info.Result.ID != firstID || info.Result.Busy {
		t.Errorf("session/info = %+v, want model n in session %s", info.Result, firstID)
	}
	if err := json.Unmarshal([]byte(c.call(`{"jsonrpc":"2.0","id":21,"method":"session/new"}`)), &info); err != nil {
		t.Fatal(err)
	}
	if info.Result.ID == "" || info.Result.ID == firstID {
		t.Errorf("session/new = %+v, want a new session", info.Result)
	}
	if got, want := c.call(`{"jsonrpc":"2.0","id":22,"method":"shutdown"}`), `{"jsonrpc":"2.0","id":22,"result":{}}`; got != want {
		t.Errorf("shutdown\n got  %s\n want %s", got, want)
	}
}

// TestClientUIDeclined checks that a client's answer of no, or of
// cancelled, is not taken as yes or as a value.
func TestClientUIDeclined(t *testing.T) {
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	server := rpc.NewConn(toServer, fromServer, nil)
	_ = rpc.NewConn(toClient, fromClient, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "ui/confirm" {
			return map[string]bool{"confirmed": false}, nil
		}
		return map[string]any{"value": "ignored", "cancelled": true}, nil
	})
	defer func() { _ = fromClient.Close(); _ = fromServer.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ui := clientUI{server}
	if ok, err := ui.Confirm(ctx, "t", "m"); ok || err != nil {
		t.Errorf("Confirm = %v, %v; want no", ok, err)
	}
	if v, err := ui.Select(ctx, "t", []string{"a"}); v != "" || err == nil || err.Error() != "cancelled" {
		t.Errorf("Select = %q, %v; want cancelled", v, err)
	}
	if v, err := ui.Input(ctx, "t", "p"); v != "" || err == nil || err.Error() != "cancelled" {
		t.Errorf("Input = %q, %v; want cancelled", v, err)
	}
}

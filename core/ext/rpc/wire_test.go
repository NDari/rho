package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// peer is the raw other end of a Conn: it writes lines to the Conn and
// reads the lines the Conn writes.
type peer struct {
	t    *testing.T
	in   *io.PipeWriter // to the Conn
	out  *bufio.Reader  // from the Conn
	conn *Conn
}

func newPeer(t *testing.T, h Handler) *peer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &peer{t: t, in: inW, out: bufio.NewReader(outR), conn: NewConn(inR, outW, h)}
	t.Cleanup(func() {
		_ = inW.Close()
		<-p.conn.Done()
		_ = outR.Close()
	})
	return p
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

// line reads the next line the Conn wrote, without its newline.
func (p *peer) line() string {
	p.t.Helper()
	got := make(chan string, 1)
	go func() {
		l, err := p.out.ReadString('\n')
		if err != nil {
			l = "read error: " + err.Error()
		}
		got <- strings.TrimSuffix(l, "\n")
	}()
	select {
	case l := <-got:
		return l
	case <-time.After(5 * time.Second):
		p.t.Fatal("no line from the connection")
		return ""
	}
}

// TestServeReplies checks the exact reply written for each way a handler
// can answer a request.
func TestServeReplies(t *testing.T) {
	h := func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "echo":
			return params, nil
		case "invalid":
			return nil, &Error{Code: CodeInvalidParams, Message: "text is required"}
		case "wrapped":
			return nil, errors.Join(errors.New("context"), &Error{Code: CodeMethodNotFound, Message: "inner"})
		case "fail":
			return nil, errors.New("disk full")
		case "unencodable":
			return make(chan int), nil
		case "nothing":
			return nil, nil
		}
		return nil, &Error{Code: CodeMethodNotFound, Message: "unknown method " + method}
	}
	p := newPeer(t, h)
	tests := []struct {
		req, want string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"echo","params":{"a":[1,2]}}`, `{"jsonrpc":"2.0","id":1,"result":{"a":[1,2]}}`},
		{`{"jsonrpc":"2.0","id":2,"method":"invalid"}`, `{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"text is required"}}`},
		{`{"jsonrpc":"2.0","id":3,"method":"wrapped"}`, `{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"inner"}}`},
		{`{"jsonrpc":"2.0","id":4,"method":"fail"}`, `{"jsonrpc":"2.0","id":4,"error":{"code":-32603,"message":"disk full"}}`},
		{`{"jsonrpc":"2.0","id":5,"method":"unencodable"}`, `{"jsonrpc":"2.0","id":5,"error":{"code":-32603,"message":"json: unsupported type: chan int"}}`},
		{`{"jsonrpc":"2.0","id":6,"method":"nothing"}`, `{"jsonrpc":"2.0","id":6,"result":null}`},
		{`{"jsonrpc":"2.0","id":0,"method":"nope"}`, `{"jsonrpc":"2.0","id":0,"error":{"code":-32601,"message":"unknown method nope"}}`},
	}
	for _, tt := range tests {
		p.send(tt.req)
		if got := p.line(); got != tt.want {
			t.Errorf("reply to %s\n got  %s\n want %s", tt.req, got, tt.want)
		}
	}
}

// TestServeWithoutHandler checks that a Conn with no handler answers
// requests with "method not found" and ignores notifications.
func TestServeWithoutHandler(t *testing.T) {
	p := newPeer(t, nil)
	p.send(`{"jsonrpc":"2.0","method":"note"}`)
	p.send(`{"jsonrpc":"2.0","id":7,"method":"anything"}`)
	if got, want := p.line(), `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"no handler"}}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestReadLoopSkipsNoiseAndOrdersNotifications sends garbage, blank lines
// and a reply nobody waits for between notifications: the noise is
// ignored, and the notifications reach the handler in the order sent.
func TestReadLoopSkipsNoiseAndOrdersNotifications(t *testing.T) {
	var mu sync.Mutex
	var got []string
	h := func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if method == "ping" {
			return "pong", nil
		}
		mu.Lock()
		got = append(got, method+" "+string(params))
		mu.Unlock()
		return nil, nil
	}
	p := newPeer(t, h)
	p.send(`{"jsonrpc":"2.0","method":"n1","params":1}`)
	p.send(`stray print from a debugger`)
	p.send(``)
	p.send(`{"jsonrpc":"2.0","id":99,"result":{}}`)
	p.send(`{"jsonrpc":"2.0","method":"n2","params":"x"}`)
	p.send(`{"jsonrpc":"2.0","method":"n3"}`)
	// A request after them is served once they have been handled.
	p.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if got, want := p.line(), `{"jsonrpc":"2.0","id":1,"result":"pong"}`; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"n1 1", `n2 "x"`, "n3 "}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("notifications = %q, want %q", got, want)
	}
}

// TestCallWire checks the requests and notifications a Conn writes and
// how it reads the replies.
func TestCallWire(t *testing.T) {
	p := newPeer(t, nil)
	ctx := context.Background()

	type res struct {
		N int `json:"n"`
	}
	var r res
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(ctx, "first", map[string]int{"a": 1}, &r) }()
	if got, want := p.line(), `{"jsonrpc":"2.0","id":1,"method":"first","params":{"a":1}}`; got != want {
		t.Errorf("request\n got  %s\n want %s", got, want)
	}
	p.send(`{"jsonrpc":"2.0","id":1,"result":{"n":42}}`)
	if err := <-done; err != nil || r.N != 42 {
		t.Errorf("Call = %v, result %+v; want n 42", err, r)
	}

	// The next id; an error reply comes back as *Error.
	go func() { done <- p.conn.Call(ctx, "second", nil, nil) }()
	if got, want := p.line(), `{"jsonrpc":"2.0","id":2,"method":"second","params":null}`; got != want {
		t.Errorf("request\n got  %s\n want %s", got, want)
	}
	p.send(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"model is required"}}`)
	var re *Error
	if err := <-done; !errors.As(err, &re) || re.Code != CodeInvalidParams || re.Message != "model is required" {
		t.Errorf("Call error = %#v, want the reply's error", err)
	}

	// An empty result leaves result untouched.
	r = res{N: 5}
	go func() { done <- p.conn.Call(ctx, "third", struct{}{}, &r) }()
	_ = p.line()
	p.send(`{"jsonrpc":"2.0","id":3}`)
	if err := <-done; err != nil || r.N != 5 {
		t.Errorf("Call = %v, result %+v; want no error and n 5", err, r)
	}

	// A result that does not fit is an error.
	go func() { done <- p.conn.Call(ctx, "fourth", struct{}{}, &r) }()
	_ = p.line()
	p.send(`{"jsonrpc":"2.0","id":4,"result":{"n":"many"}}`)
	if err := <-done; err == nil {
		t.Error("a result of the wrong type should be an error")
	}

	go func() { done <- p.conn.Notify("tool/progress", map[string]string{"call_id": "c1"}) }()
	if got, want := p.line(), `{"jsonrpc":"2.0","method":"tool/progress","params":{"call_id":"c1"}}`; got != want {
		t.Errorf("notification\n got  %s\n want %s", got, want)
	}
	if err := <-done; err != nil {
		t.Errorf("Notify = %v", err)
	}
}

// TestCallWithoutWithdraw checks that a plain Call whose context ends
// returns the context's error and sends nothing more.
func TestCallWithoutWithdraw(t *testing.T) {
	p := newPeer(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(ctx, "slow", nil, nil) }()
	_ = p.line()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Call = %v, want context.Canceled", err)
	}
	// The late reply is dropped, and the next line is the next call.
	p.send(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	go func() { _ = p.conn.Notify("next", nil) }()
	if got, want := p.line(), `{"jsonrpc":"2.0","method":"next","params":null}`; got != want {
		t.Errorf("after the cancel\n got  %s\n want %s", got, want)
	}
}

// TestClose checks what happens when the other side closes: waiting calls
// and later calls fail with ErrClosed (later ones with ErrNotSent), Done is
// closed by the time a waiting call returns, and Err says the stream ended.
func TestClose(t *testing.T) {
	p := newPeer(t, nil)
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(context.Background(), "pending", nil, nil) }()
	_ = p.line()
	_ = p.in.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) || errors.Is(err, ErrNotSent) {
			t.Errorf("waiting call = %v, want ErrClosed", err)
		}
		select {
		case <-p.conn.Done():
		default:
			t.Error("a waiting call returned before Done was closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a waiting call was not ended by the close")
	}
	<-p.conn.Done()
	if err := p.conn.Err(); !errors.Is(err, io.EOF) {
		t.Errorf("Err = %v, want io.EOF", err)
	}
	if err := p.conn.Call(context.Background(), "later", nil, nil); !errors.Is(err, ErrNotSent) || !errors.Is(err, ErrClosed) {
		t.Errorf("call after the close = %v, want ErrNotSent", err)
	}
	p.conn.pmu.Lock()
	n := len(p.conn.pending)
	p.conn.pmu.Unlock()
	if n != 0 {
		t.Errorf("%d calls still pending after the close", n)
	}
}

// TestReadError checks that Err reports a read failure that is not the
// end of the stream.
func TestReadError(t *testing.T) {
	r, w := io.Pipe()
	boom := errors.New("connection reset")
	_ = w.CloseWithError(boom)
	c := NewConn(r, io.Discard, nil)
	<-c.Done()
	if err := c.Err(); !errors.Is(err, boom) {
		t.Errorf("Err = %v, want %v", err, boom)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestCallWriteError checks that a request that cannot be written fails at
// once, names the method and is not left pending.
func TestCallWriteError(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	c := NewConn(r, failWriter{}, nil)
	err := c.Call(context.Background(), "initialize", struct{}{}, nil)
	if err == nil || err.Error() != "initialize: broken pipe" {
		t.Errorf("Call = %v, want %q", err, "initialize: broken pipe")
	}
	c.pmu.Lock()
	n := len(c.pending)
	c.pmu.Unlock()
	if n != 0 {
		t.Errorf("%d calls pending after a failed write", n)
	}
	if err := c.Notify("note", make(chan int)); err == nil {
		t.Error("Notify with params that cannot be encoded should fail")
	}
	if err := c.Call(context.Background(), "bad", make(chan int), nil); err == nil {
		t.Error("Call with params that cannot be encoded should fail")
	}
}

// TestLongLine checks that a message much larger than the initial line
// buffer, such as a large tool result, is read whole.
func TestLongLine(t *testing.T) {
	got := make(chan int, 1)
	p := newPeer(t, func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var s string
		_ = json.Unmarshal(params, &s)
		got <- len(s)
		return nil, nil
	})
	line := `{"jsonrpc":"2.0","method":"big","params":"` + strings.Repeat("x", 300<<10) + `"}` + "\n"
	go func() { _, _ = io.WriteString(p.in, line) }()
	select {
	case n := <-got:
		if n != 300<<10 {
			t.Errorf("got %d bytes, want %d", n, 300<<10)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the long line was not handled")
	}
}

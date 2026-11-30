package streamutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/NDari/rho/core/provider"
)

func TestClassifyFailure(t *testing.T) {
	tests := []struct {
		name           string
		msg, code, typ string
		status         int
		want           provider.Error
	}{
		{name: "nothing known", want: provider.Error{Kind: provider.ErrOther, Message: "the server reported an error while streaming"}},
		{name: "message from code and type", code: "server_error", typ: "api_error",
			want: provider.Error{Kind: provider.ErrTransient, Message: "server_error api_error"}},
		{name: "message from type alone", typ: "overloaded_error",
			want: provider.Error{Kind: provider.ErrTransient, Message: "overloaded_error"}},
		{name: "overflow in message", msg: "This model's maximum context length is 8192 tokens", typ: "invalid_request_error",
			want: provider.Error{Kind: provider.ErrContextOverflow, Message: "This model's maximum context length is 8192 tokens"}},
		{name: "overflow in code", msg: "bad request", code: "context_length_exceeded",
			want: provider.Error{Kind: provider.ErrContextOverflow, Message: "bad request"}},
		{name: "overflow in type", msg: "bad request", typ: "exceed_context_size_error", status: 400,
			want: provider.Error{Kind: provider.ErrContextOverflow, StatusCode: 400, Message: "bad request"}},
		{name: "quota beats 429", msg: "You exceeded your current Quota", status: 429,
			want: provider.Error{Kind: provider.ErrOther, StatusCode: 429, Message: "You exceeded your current Quota"}},
		{name: "insufficient_quota code", msg: "billing", code: "insufficient_quota", typ: "rate_limit_error",
			want: provider.Error{Kind: provider.ErrOther, Message: "billing"}},
		{name: "numeric code is the status", msg: "slow down", code: "429",
			want: provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "slow down"}},
		{name: "numeric code does not replace a status", msg: "bad", code: "503", status: 400,
			want: provider.Error{Kind: provider.ErrOther, StatusCode: 400, Message: "bad"}},
		{name: "500 is transient", msg: "boom", status: 500,
			want: provider.Error{Kind: provider.ErrTransient, StatusCode: 500, Message: "boom"}},
		{name: "499 is not transient", msg: "boom", status: 499,
			want: provider.Error{Kind: provider.ErrOther, StatusCode: 499, Message: "boom"}},
		{name: "code matched without case", msg: "limited", code: "Rate_Limit_Exceeded",
			want: provider.Error{Kind: provider.ErrTransient, Message: "limited"}},
		{name: "code alone", msg: "took too long", code: "timeout",
			want: provider.Error{Kind: provider.ErrTransient, Message: "took too long"}},
		{name: "type alone", msg: "down", typ: "SERVICE_UNAVAILABLE",
			want: provider.Error{Kind: provider.ErrTransient, Message: "down"}},
		{name: "overloaded in message", msg: "Server is Overloaded, try later", code: "x", typ: "y",
			want: provider.Error{Kind: provider.ErrTransient, Message: "Server is Overloaded, try later"}},
		{name: "401 is auth", msg: "bad key", status: 401,
			want: provider.Error{Kind: provider.ErrAuth, StatusCode: 401, Message: "bad key"}},
		{name: "403 is auth", msg: "forbidden", status: 403,
			want: provider.Error{Kind: provider.ErrAuth, StatusCode: 403, Message: "forbidden"}},
		{name: "404 is other", msg: "no model", code: "model_not_found", status: 404,
			want: provider.Error{Kind: provider.ErrOther, StatusCode: 404, Message: "no model"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyFailure(tt.msg, tt.code, tt.typ, tt.status)
			if *got != tt.want {
				t.Errorf("ClassifyFailure(%q, %q, %q, %d) = %+v, want %+v", tt.msg, tt.code, tt.typ, tt.status, *got, tt.want)
			}
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	date := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	tests := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{name: "nil header", h: nil, want: 0},
		{name: "no header", h: http.Header{}, want: 0},
		{name: "milliseconds", h: http.Header{"Retry-After-Ms": {"1500"}}, want: 1500 * time.Millisecond},
		{name: "fractional milliseconds", h: http.Header{"Retry-After-Ms": {"2.5"}}, want: 2500 * time.Microsecond},
		{name: "milliseconds win over seconds", h: http.Header{"Retry-After-Ms": {"250"}, "Retry-After": {"5"}}, want: 250 * time.Millisecond},
		{name: "zero milliseconds", h: http.Header{"Retry-After-Ms": {"0"}}, want: 0},
		{name: "negative milliseconds", h: http.Header{"Retry-After-Ms": {"-20"}}, want: 0},
		{name: "seconds", h: http.Header{"Retry-After": {"5"}}, want: 5 * time.Second},
		{name: "fractional seconds", h: http.Header{"Retry-After": {"0.5"}}, want: 500 * time.Millisecond},
		{name: "zero seconds", h: http.Header{"Retry-After": {"0"}}, want: 0},
		{name: "negative seconds", h: http.Header{"Retry-After": {"-3"}}, want: 0},
		{name: "http date", h: http.Header{"Retry-After": {date(30 * time.Second)}}, want: 30 * time.Second},
		{name: "http date in the past", h: http.Header{"Retry-After": {date(-time.Minute)}}, want: 0},
		{name: "capped", h: http.Header{"Retry-After": {"7200"}}, want: time.Hour},
		{name: "exactly the cap", h: http.Header{"Retry-After": {"3600"}}, want: time.Hour},
		{name: "just under the cap", h: http.Header{"Retry-After": {"3599"}}, want: 3599 * time.Second},
		{name: "garbage", h: http.Header{"Retry-After": {"soon"}}, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseRetryAfter(tt.h, now); got != tt.want {
				t.Errorf("ParseRetryAfter(%v) = %v, want %v", tt.h, got, tt.want)
			}
		})
	}
}

func TestIsConnReset(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"eof", io.EOF, true},
		{"wrapped unexpected eof", fmt.Errorf("read body: %w", io.ErrUnexpectedEOF), true},
		{"econnreset", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, true},
		{"closed", fmt.Errorf("write: %w", net.ErrClosed), true},
		{"reset text", errors.New("read tcp 127.0.0.1:50000->127.0.0.1:9931: connection reset by peer"), true},
		{"idle text", errors.New("http: server closed idle connection"), true},
		{"closed text", errors.New("read: use of closed network connection"), true},
		{"eof suffix", errors.New(`Post "http://localhost:9931/v1/chat/completions": EOF`), true},
		{"eof not at the end", errors.New("EOF while reading the reply: bad gateway"), false},
		{"refused", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, false},
		{"cancelled", context.Canceled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsConnReset(tt.err); got != tt.want {
				t.Errorf("IsConnReset(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestWatchDisabled(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		parent := context.Background()
		ctx, w, stop := Watch(parent, d)
		if ctx != parent || w != nil {
			t.Fatalf("Watch(%v) = %v, %v; want the parent context and no watchdog", d, ctx, w)
		}
		w.Kick() // a nil watchdog ignores kicks
		stop()
		if ctx.Err() != nil {
			t.Fatalf("Watch(%v): stop cancelled the parent context", d)
		}
	}
}

func TestWatchStalls(t *testing.T) {
	ctx, w, stop := Watch(context.Background(), time.Millisecond)
	defer stop()
	if w == nil {
		t.Fatal("Watch returned no watchdog")
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the watchdog never ended the request")
	}
	if !Stalled(ctx) {
		t.Errorf("Stalled = false after the watchdog fired (cause %v)", context.Cause(ctx))
	}
}

func TestWatchStop(t *testing.T) {
	ctx, w, stop := Watch(context.Background(), time.Hour)
	w.Kick()
	if ctx.Err() != nil {
		t.Fatal("context done before stop")
	}
	stop()
	if ctx.Err() == nil {
		t.Fatal("stop did not cancel the derived context")
	}
	if Stalled(ctx) {
		t.Error("Stalled = true for a stream that was stopped normally")
	}
	if Stalled(context.Background()) {
		t.Error("Stalled = true for a context without a watchdog")
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want provider.Error
	}{
		{"stalled", StalledError(90 * time.Second), provider.Error{Kind: provider.ErrTransient, Message: "no data from the server for 1m30s; the connection may have stalled"}},
		{"truncated", ErrTruncated(), provider.Error{Kind: provider.ErrTransient, Message: "the stream ended before the response was complete"}},
	}
	for _, tt := range tests {
		var pe *provider.Error
		if !errors.As(tt.err, &pe) || *pe != tt.want {
			t.Errorf("%s: got %#v, want %+v", tt.name, tt.err, tt.want)
		}
	}
}

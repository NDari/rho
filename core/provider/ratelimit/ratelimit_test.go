package ratelimit

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

// clock is a fake clock whose sleep advances time.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.t = c.t.Add(d)
	return nil
}

func newTest(l Limits) (*Limiter, *clock) {
	c := &clock{t: time.Unix(1000, 0)}
	lim := New(l)
	lim.now, lim.sleep = c.now, c.sleep
	return lim, c
}

func TestRequestLimitWaitsForTheWindow(t *testing.T) {
	lim, c := newTest(Limits{Requests: 2})
	start := c.t
	ctx := context.Background()
	for range 2 {
		if _, err := lim.acquire(ctx, 10, func(time.Duration) {}); err != nil {
			t.Fatal(err)
		}
		c.t = c.t.Add(10 * time.Second)
	}
	var waits []time.Duration
	if _, err := lim.acquire(ctx, 10, func(d time.Duration) { waits = append(waits, d) }); err != nil {
		t.Fatal(err)
	}
	// The third request goes when the first leaves the window.
	if got := c.t.Sub(start); got != Window {
		t.Errorf("sent after %s, want %s", got, Window)
	}
	if len(waits) == 0 || waits[0] != 40*time.Second || waits[len(waits)-1] != 0 {
		t.Errorf("waits = %v", waits)
	}
}

func TestTokenLimitUsesReportedUsage(t *testing.T) {
	lim, c := newTest(Limits{Tokens: 1000})
	ctx := context.Background()
	r, _ := lim.acquire(ctx, 400, func(time.Duration) {}) // estimated 100 tokens
	r.settle(provider.Usage{InputTokens: 100, OutputTokens: 850})
	start := c.t
	if _, err := lim.acquire(ctx, 400, func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	if c.t.Sub(start) != Window {
		t.Errorf("waited %s, want the full window (950 of 1000 tokens used)", c.t.Sub(start))
	}
}

func TestOversizedRequestGoesWhenWindowIsEmpty(t *testing.T) {
	lim, c := newTest(Limits{Tokens: 10})
	start := c.t
	if _, err := lim.acquire(context.Background(), 4000, func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	if c.t != start {
		t.Error("an oversized request into an empty window waited")
	}
}

func TestWaitIsCancellable(t *testing.T) {
	lim, _ := newTest(Limits{Requests: 1})
	_, _ = lim.acquire(context.Background(), 1, func(time.Duration) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lim.acquire(ctx, 1, func(time.Duration) {}); err == nil {
		t.Fatal("expected cancellation")
	}
}

func TestRetries429ThenSucceeds(t *testing.T) {
	lim, c := newTest(Limits{Requests: 100})
	rate := &provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "Too Many Requests"}
	fp := fake.New("fake", fake.Step{Err: rate}, fake.Step{Err: rate}, fake.Step{Text: "ok"})
	var statuses []string
	start := c.t
	resp, err := Wrap(fp, lim).Stream(context.Background(), provider.Request{}, func(e provider.StreamEvent) {
		if e.Kind == provider.EventStatus {
			statuses = append(statuses, e.Text)
		}
	})
	if err != nil || resp.Message.TextContent() != "ok" {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	if len(fp.Requests) != 3 || c.t.Sub(start) < 10*time.Second {
		t.Errorf("requests = %d, waited %s", len(fp.Requests), c.t.Sub(start))
	}
	if len(statuses) == 0 || statuses[len(statuses)-1] != "" {
		t.Errorf("status was not cleared: %q", statuses)
	}
}

func TestQuotaErrorsAreNotRetried(t *testing.T) {
	lim, _ := newTest(Limits{Requests: 100})
	quota := &provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "insufficient_quota: check your billing"}
	fp := fake.New("fake", fake.Step{Err: quota})
	if _, err := Wrap(fp, lim).Stream(context.Background(), provider.Request{}, func(provider.StreamEvent) {}); err == nil {
		t.Fatal("expected the quota error")
	}
	if len(fp.Requests) != 1 {
		t.Errorf("requests = %d, want 1", len(fp.Requests))
	}
}

// TestTokenWindow checks which earlier requests must leave the window
// before a request fits the token budget.
func TestTokenWindow(t *testing.T) {
	tests := []struct {
		name   string
		used   []int // tokens of earlier requests, 10s apart
		need   int
		wait   time.Duration // after the last earlier request
		limits Limits
	}{
		{"fits exactly", []int{600}, 400, 0, Limits{Tokens: 1000}},
		{"one over", []int{601}, 400, 60 * time.Second, Limits{Tokens: 1000}},
		// The two oldest must both leave: the wait is for the second.
		{"two must leave", []int{100, 500, 300}, 400, 50 * time.Second, Limits{Tokens: 1000}},
		{"oldest is enough", []int{500, 100, 300}, 400, 40 * time.Second, Limits{Tokens: 1000}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lim, c := newTest(tc.limits)
			for i, n := range tc.used {
				if i > 0 {
					c.t = c.t.Add(10 * time.Second)
				}
				lim.entries = append(lim.entries, &entry{at: c.t, tokens: n})
			}
			if got := lim.waitTime(tc.need); got != tc.wait {
				t.Errorf("wait = %s, want %s", got, tc.wait)
			}
		})
	}
}

func TestEstimateAndSettle(t *testing.T) {
	tests := []struct {
		name       string
		chars      int
		usage      provider.Usage
		estimate   int
		tokens     int
		perChar    float64
		rejectedAs bool
	}{
		{"usage replaces the estimate", 400, provider.Usage{InputTokens: 200, OutputTokens: 50}, 100, 250, (0.25 + 0.5) / 2, false},
		{"no usage keeps the estimate", 401, provider.Usage{}, 101, 101, 0.25, false},
		{"output only", 400, provider.Usage{OutputTokens: 9}, 100, 9, 0.25, false},
		{"ratio capped at 1", 100, provider.Usage{InputTokens: 1000}, 25, 1000, (0.25 + 1) / 2, false},
		{"ratio at least 0.05", 1000, provider.Usage{InputTokens: 1}, 250, 1, (0.25 + 0.05) / 2, false},
		{"empty request learns nothing", 0, provider.Usage{InputTokens: 50}, 0, 50, 0.25, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lim, _ := newTest(Limits{Tokens: 100000})
			r, err := lim.acquire(context.Background(), tc.chars, func(time.Duration) {})
			if err != nil {
				t.Fatal(err)
			}
			if r.e.tokens != tc.estimate {
				t.Errorf("estimate = %d, want %d", r.e.tokens, tc.estimate)
			}
			r.settle(tc.usage)
			if r.e.tokens != tc.tokens || lim.tokensPerChar != tc.perChar {
				t.Errorf("tokens %d, per char %v; want %d, %v", r.e.tokens, lim.tokensPerChar, tc.tokens, tc.perChar)
			}
		})
	}
}

// TestRequestSizeCounted: the estimate counts the system prompt and the
// messages as sent.
func TestRequestSizeCounted(t *testing.T) {
	lim, _ := newTest(Limits{Tokens: 100000})
	req := provider.Request{System: "sys!", Messages: []provider.Message{provider.UserText("hello")}}
	js, _ := json.Marshal(req.Messages)
	if _, err := Wrap(fake.New("fake", fake.Step{Text: "ok"}), lim).Stream(context.Background(), req, func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	if want := int(math.Ceil(float64(4+len(js)) * 0.25)); len(lim.entries) != 1 || lim.entries[0].tokens != want {
		t.Errorf("entries = %+v, want one of %d tokens", lim.entries, want)
	}
}

// errAfterData streams a delta and then fails.
type errAfterData struct {
	err   error
	calls int
}

func (p *errAfterData) Name() string { return "e" }
func (p *errAfterData) Stream(_ context.Context, _ provider.Request, onEvent func(provider.StreamEvent)) (provider.Response, error) {
	p.calls++
	onEvent(provider.StreamEvent{Kind: provider.EventTextDelta, Text: "par"})
	return provider.Response{}, p.err
}

func TestWhatIsNotRetried(t *testing.T) {
	rate := &provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "Too Many Requests"}
	t.Run("429 after data", func(t *testing.T) {
		lim, _ := newTest(Limits{Requests: 100})
		inner := &errAfterData{err: rate}
		if _, err := Wrap(inner, lim).Stream(context.Background(), provider.Request{}, func(provider.StreamEvent) {}); !errors.Is(err, rate) || inner.calls != 1 {
			t.Errorf("err %v after %d requests", err, inner.calls)
		}
	})
	for name, e := range map[string]error{
		"plain error":  errors.New("boom"),
		"server error": &provider.Error{Kind: provider.ErrTransient, StatusCode: 500, Message: "oops"},
	} {
		t.Run(name, func(t *testing.T) {
			lim, _ := newTest(Limits{Requests: 100})
			fp := fake.New("fake", fake.Step{Err: e})
			if _, err := Wrap(fp, lim).Stream(context.Background(), provider.Request{}, func(provider.StreamEvent) {}); !errors.Is(err, e) || len(fp.Requests) != 1 {
				t.Errorf("err %v after %d requests", err, len(fp.Requests))
			}
		})
	}
}

// TestRetriesStop: a 429 is retried MaxRetries times, then returned.
func TestRetriesStop(t *testing.T) {
	lim, c := newTest(Limits{Requests: 100})
	rate := &provider.Error{Kind: provider.ErrTransient, StatusCode: 429, Message: "Too Many Requests"}
	var steps []fake.Step
	for range MaxRetries + 2 {
		steps = append(steps, fake.Step{Err: rate})
	}
	fp := fake.New("fake", steps...)
	var statuses []string
	start := c.t
	_, err := Wrap(fp, lim).Stream(context.Background(), provider.Request{}, func(e provider.StreamEvent) { statuses = append(statuses, e.Text) })
	if !errors.Is(err, rate) || len(fp.Requests) != MaxRetries+1 {
		t.Fatalf("err %v after %d requests, want %d", err, len(fp.Requests), MaxRetries+1)
	}
	// Every request was rejected, so the quota is used elsewhere: back off
	// 5s, 10s, 20s, 40s, then the window.
	if got, want := c.t.Sub(start), (5+10+20+40+60)*time.Second; got != want {
		t.Errorf("waited %s, want %s", got, want)
	}
	if statuses[0] != "rate limited by the server, sending in 5s (Esc cancels)" || statuses[len(statuses)-1] != "" {
		t.Errorf("statuses = %q", statuses)
	}
}

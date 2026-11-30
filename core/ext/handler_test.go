package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/ext/rpc"
	"github.com/NDari/rho/core/provider"
)

// recAgent records what extensions ask the agent to do.
type recAgent struct {
	mu       sync.Mutex
	busy     bool
	calls    []string
	toolsErr error
}

func (a *recAgent) record(s string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, s)
}

func (a *recAgent) Busy() bool { return a.busy }
func (a *recAgent) Prompt(m provider.Message) error {
	a.record("prompt " + m.TextContent())
	return nil
}
func (a *recAgent) FollowUp(s string) error  { a.record("follow_up " + s); return nil }
func (a *recAgent) SetModel(id string) error { a.record("set_model " + id); return nil }
func (a *recAgent) SetActiveTools(names []string) error {
	if names == nil {
		a.record("set_tools <configured>")
	} else {
		a.record("set_tools " + strings.Join(names, "+"))
	}
	return a.toolsErr
}
func (a *recAgent) CancelBy(by string)            { a.record("cancel by " + by) }
func (a *recAgent) Compact(context.Context) error { a.record("compact"); return nil }
func (a *recAgent) Info() SessionInfo             { return SessionInfo{ID: "s1", Tools: []string{"read", "grep"}} }
func (a *recAgent) Messages() []SessionEntry      { return nil }

// TestHandlerAgentRequests checks how the session/ and agent/ requests of
// an extension reach the agent, and which are refused.
func TestHandlerAgentRequests(t *testing.T) {
	invalid := func(msg string) error { return &rpc.Error{Code: rpc.CodeInvalidParams, Message: msg} }
	tests := []struct {
		name    string
		busy    bool
		method  string
		params  string
		want    []string // agent calls
		wantErr error
	}{
		{"append and trigger while idle starts a turn", false, "session/append_message", `{"text":"hi","trigger":true}`, []string{"prompt hi"}, nil},
		{"append without trigger is a follow-up", false, "session/append_message", `{"text":"hi"}`, []string{"follow_up hi"}, nil},
		{"append while busy is a follow-up", true, "session/append_message", `{"text":"hi","trigger":true}`, []string{"follow_up hi"}, nil},
		{"append without text", false, "session/append_message", `{"trigger":true}`, nil, invalid("text is required")},
		{"append with bad params", false, "session/append_message", `[1]`, nil, invalid("text is required")},
		{"set model", false, "agent/set_model", `{"model":"big"}`, []string{"set_model big"}, nil},
		{"set model without a model", false, "agent/set_model", `{}`, nil, invalid("model is required")},
		{"set model with bad params", false, "agent/set_model", `"big"`, nil, invalid("model is required")},
		{"set tools", false, "agent/set_tools", `{"tools":["read","grep"]}`, []string{"set_tools read+grep"}, nil},
		{"set tools without params goes back", false, "agent/set_tools", ``, []string{"set_tools <configured>"}, nil},
		{"set tools with null tools goes back", false, "agent/set_tools", `{"tools":null}`, []string{"set_tools <configured>"}, nil},
		{"set tools with bad params", false, "agent/set_tools", `{"tools":"read"}`, nil, invalid("tools must be a list of names")},
		{"cancel names the extension", false, "agent/cancel", `{}`, []string{"cancel by extension planner"}, nil},
		{"compact", false, "agent/compact", ``, []string{"compact"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ag := &recAgent{busy: tt.busy}
			m := NewManager(Options{Config: config.Defaults(), Agent: ag})
			h := m.handler(&Extension{Candidate: Candidate{Name: "planner"}})
			var params json.RawMessage
			if tt.params != "" {
				params = json.RawMessage(tt.params)
			}
			_, err := h(context.Background(), tt.method, params)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("error = %v", err)
			}
			if tt.wantErr != nil {
				var re, want *rpc.Error
				if !errors.As(tt.wantErr, &want) || !errors.As(err, &re) || *re != *want {
					t.Errorf("error = %#v, want %#v", err, want)
				}
			}
			if got := strings.Join(ag.calls, ","); got != strings.Join(tt.want, ",") {
				t.Errorf("agent calls = %q, want %q", got, strings.Join(tt.want, ","))
			}
		})
	}
}

// TestHandlerWithoutAgent checks that agent requests fail cleanly before
// the agent is set.
func TestHandlerWithoutAgent(t *testing.T) {
	m := NewManager(Options{Config: config.Defaults()})
	h := m.handler(&Extension{Candidate: Candidate{Name: "x"}})
	for _, method := range []string{"session/append_message", "session/info", "agent/set_model"} {
		if _, err := h(context.Background(), method, json.RawMessage(`{"text":"hi","model":"m"}`)); err == nil || err.Error() != "no agent" {
			t.Errorf("%s without an agent: error = %v, want no agent", method, err)
		}
	}
}

// TestSetToolsNotice checks that a successful agent/set_tools, and only
// that, tells the user which tools the extension set.
func TestSetToolsNotice(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		toolsErr error
		want     string
	}{
		{"set tools", "agent/set_tools", nil, "info: extension plan set the tools: read, grep"},
		{"set tools refused", "agent/set_tools", errors.New("unknown tool nope"), ""},
		{"set model", "agent/set_model", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var notices []string
			sink := func(e events.Event) {
				if n, ok := e.(events.Notice); ok {
					notices = append(notices, n.Level+": "+n.Text)
				}
			}
			m := NewManager(Options{Config: config.Defaults(), Agent: &recAgent{toolsErr: tt.toolsErr}, Sink: sink})
			h := m.handler(&Extension{Candidate: Candidate{Name: "plan"}})
			_, err := h(context.Background(), tt.method, json.RawMessage(`{"tools":["read","grep"],"model":"m"}`))
			if (err != nil) != (tt.toolsErr != nil) {
				t.Errorf("error = %v, want %v", err, tt.toolsErr)
			}
			if got := strings.Join(notices, "\n"); got != tt.want {
				t.Errorf("notices = %q, want %q", got, tt.want)
			}
		})
	}
}

// answerUI answers every prompt with the same value and error, and
// records notifications and status texts.
type answerUI struct {
	ok     bool
	value  string
	err    error
	mu     sync.Mutex
	shown  []string
	asked  []string
	ctxErr error // the prompt context's error while the prompt was open
}

func (u *answerUI) note(s string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.shown = append(u.shown, s)
}
func (u *answerUI) Confirm(ctx context.Context, title, message string) (bool, error) {
	u.asked = append(u.asked, "confirm "+title+": "+message)
	u.ctxErr = ctx.Err()
	return u.ok, u.err
}
func (u *answerUI) Select(ctx context.Context, title string, options []string) (string, error) {
	u.asked = append(u.asked, "select "+title+": "+strings.Join(options, "/"))
	return u.value, u.err
}
func (u *answerUI) Input(ctx context.Context, title, placeholder string) (string, error) {
	u.asked = append(u.asked, "input "+title+": "+placeholder)
	return u.value, u.err
}
func (u *answerUI) Notify(level, text string) { u.note("notify " + level + " " + text) }
func (u *answerUI) SetStatus(key, text string) {
	u.note("status " + key + " " + text)
}

// TestHandlerUI checks the answers an extension gets to its UI requests,
// from a frontend and without one.
func TestHandlerUI(t *testing.T) {
	failed := errors.New("dismissed")
	tests := []struct {
		name   string
		ui     *answerUI // nil: no frontend
		method string
		params string
		want   string // the JSON result
		asked  string
	}{
		{"confirm yes", &answerUI{ok: true}, "ui/confirm", `{"title":"Run?","message":"rm -rf build"}`, `{"confirmed":true}`, "confirm Run?: rm -rf build"},
		{"confirm no", &answerUI{ok: false}, "ui/confirm", `{"title":"Run?"}`, `{"confirmed":false}`, "confirm Run?: "},
		{"confirm that failed is no", &answerUI{ok: true, err: failed}, "ui/confirm", `{"title":"Run?"}`, `{"confirmed":false}`, "confirm Run?: "},
		{"confirm without a frontend", nil, "ui/confirm", `{"title":"Run?"}`, `{"confirmed":false}`, ""},
		{"select", &answerUI{value: "b"}, "ui/select", `{"title":"Pick","options":["a","b"]}`, `{"value":"b","cancelled":false}`, "select Pick: a/b"},
		{"select dismissed", &answerUI{value: "b", err: failed}, "ui/select", `{"title":"Pick","options":["a"]}`, `{"value":"b","cancelled":true}`, "select Pick: a"},
		{"select without a frontend", nil, "ui/select", `{"title":"Pick"}`, `{"value":"","cancelled":true}`, ""},
		{"input", &answerUI{value: "typed"}, "ui/input", `{"title":"Name","placeholder":"you"}`, `{"value":"typed","cancelled":false}`, "input Name: you"},
		{"input dismissed", &answerUI{err: failed}, "ui/input", `{"title":"Name"}`, `{"value":"","cancelled":true}`, "input Name: "},
		{"input without a frontend", nil, "ui/input", `{"title":"Name"}`, `{"value":"","cancelled":true}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := Options{Config: config.Defaults()}
			if tt.ui != nil {
				o.UI = tt.ui
			}
			m := NewManager(o)
			e := &Extension{Candidate: Candidate{Name: "x"}}
			res, err := m.handler(e)(context.Background(), tt.method, json.RawMessage(tt.params))
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(res)
			if string(data) != tt.want {
				t.Errorf("result = %s, want %s", data, tt.want)
			}
			if tt.ui != nil {
				if got := strings.Join(tt.ui.asked, "|"); got != tt.asked {
					t.Errorf("asked %q, want %q", got, tt.asked)
				}
				if tt.ui.ctxErr != nil {
					t.Errorf("the prompt's context was already done: %v", tt.ui.ctxErr)
				}
			}
			// The answered prompt is forgotten.
			e.mu.Lock()
			open := len(e.prompts)
			e.mu.Unlock()
			if open != 0 {
				t.Errorf("%d prompts still open", open)
			}
		})
	}
}

// TestHandlerNotifyAndStatus checks where ui/notify and ui/status go, and
// their defaults: level info, and the extension's name as the status key.
func TestHandlerNotifyAndStatus(t *testing.T) {
	tests := []struct {
		name    string
		withUI  bool
		method  string
		params  string
		shown   string // what the frontend got
		notices string // what the event sink got
	}{
		{"notify", true, "ui/notify", `{"level":"warn","text":"low disk"}`, "notify warn low disk", ""},
		{"notify without a frontend", false, "ui/notify", `{"level":"warn","text":"low disk"}`, "", "warn: lint: low disk"},
		{"notify without a frontend or level", false, "ui/notify", `{"text":"done"}`, "", "info: lint: done"},
		{"status", true, "ui/status", `{"key":"k","text":"3 issues"}`, "status k 3 issues", ""},
		{"status without a key", true, "ui/status", `{"text":"3 issues"}`, "status lint 3 issues", ""},
		{"status without a frontend", false, "ui/status", `{"text":"3 issues"}`, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var notices []string
			o := Options{Config: config.Defaults(), Sink: func(e events.Event) {
				if n, ok := e.(events.Notice); ok {
					notices = append(notices, n.Level+": "+n.Text)
				}
			}}
			ui := &answerUI{}
			if tt.withUI {
				o.UI = ui
			}
			m := NewManager(o)
			if _, err := m.handler(&Extension{Candidate: Candidate{Name: "lint"}})(context.Background(), tt.method, json.RawMessage(tt.params)); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(ui.shown, "|"); got != tt.shown {
				t.Errorf("frontend got %q, want %q", got, tt.shown)
			}
			if got := strings.Join(notices, "|"); got != tt.notices {
				t.Errorf("notices = %q, want %q", got, tt.notices)
			}
		})
	}
}

// TestHandlerLogAndProgress checks that log lines are kept for
// /extensions and progress reaches the running call it names.
func TestHandlerLogAndProgress(t *testing.T) {
	m := NewManager(Options{Config: config.Defaults()})
	e := &Extension{Candidate: Candidate{Name: "x"}}
	h := m.handler(e)
	var got []string
	m.progress.Store("c1", func(s string) { got = append(got, s) })
	for _, p := range []string{`{"call_id":"c1","text":"10%"}`, `{"call_id":"other","text":"lost"}`, `{"call_id":"c1","text":"done"}`} {
		if _, err := h(context.Background(), "tool/progress", json.RawMessage(p)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != "10%,done" {
		t.Errorf("progress = %q", got)
	}
	if _, err := h(context.Background(), "log", json.RawMessage(`{"level":"warn","message":"slow start"}`)); err != nil {
		t.Fatal(err)
	}
	if logs := e.lastLogs(5); strings.Join(logs, "|") != "[warn] slow start" {
		t.Errorf("logs = %q", logs)
	}
}

// TestLogKeepsLast200 checks that an extension's log keeps its latest
// lines, and lastLogs the latest n of them.
func TestLogKeepsLast200(t *testing.T) {
	e := &Extension{}
	for i := range 250 {
		e.log(fmt.Sprint("line ", i))
	}
	e.mu.Lock()
	n, first := len(e.logs), e.logs[0]
	e.mu.Unlock()
	if n != 200 || first != "line 50" {
		t.Errorf("kept %d lines starting %q, want 200 starting with line 50", n, first)
	}
	if got := e.lastLogs(2); strings.Join(got, ",") != "line 248,line 249" {
		t.Errorf("lastLogs(2) = %q", got)
	}
	if got := e.lastLogs(500); len(got) != 200 || got[199] != "line 249" {
		t.Errorf("lastLogs(500) has %d lines", len(got))
	}
}

// TestTimeout checks the call timeout taken from extensions.timeout.
func TestTimeout(t *testing.T) {
	tests := []struct {
		seconds int
		want    time.Duration
	}{
		{0, 30 * time.Second},
		{-5, 30 * time.Second},
		{1, time.Second},
		{90, 90 * time.Second},
	}
	for _, tt := range tests {
		cfg := config.Defaults()
		cfg.Extensions.Timeout = tt.seconds
		if got := NewManager(Options{Config: cfg}).timeout(); got != tt.want {
			t.Errorf("timeout %d = %s, want %s", tt.seconds, got, tt.want)
		}
	}
	// SetConfig changes it at once.
	m := NewManager(Options{Config: config.Defaults()})
	cfg := config.Defaults()
	cfg.Extensions.Timeout = 7
	m.SetConfig(cfg)
	if got := m.timeout(); got != 7*time.Second {
		t.Errorf("after SetConfig: %s, want 7s", got)
	}
}

// TestToolSpec checks the spec an extension tool offers the model.
func TestToolSpec(t *testing.T) {
	tests := []struct {
		params string
		want   string
	}{
		{"", `{"type":"object","properties":{}}`},
		{`{"type":"object","properties":{"path":{"type":"string"}}}`, `{"type":"object","properties":{"path":{"type":"string"}}}`},
	}
	for _, tt := range tests {
		tool := &extTool{info: ToolInfo{Name: "count", Description: "Count words", Parameters: json.RawMessage(tt.params), ReadOnly: true}}
		s := tool.Spec()
		if s.Name != "count" || s.Description != "Count words" || string(s.Parameters) != tt.want || !tool.ReadOnly() {
			t.Errorf("spec = %+v (%s), read-only %v; want parameters %s", s, s.Parameters, tool.ReadOnly(), tt.want)
		}
	}
}

// TestWireResults checks the conversion of tool results to and from the
// protocol.
func TestWireResults(t *testing.T) {
	blocks := []provider.Block{provider.Text("a"), {Type: provider.BlockImage, MIME: "image/png", Data: []byte{1, 2}}, provider.Text("b")}
	w := toWire(blocks, true)
	data, _ := json.Marshal(w)
	if want := `{"content":[{"type":"text","text":"a"},{"type":"image","mime":"image/png","data":"AQI="},{"type":"text","text":"b"}],"is_error":true}`; string(data) != want {
		t.Errorf("toWire = %s\nwant %s", data, want)
	}
	back, isErr := fromWire(w)
	if !isErr || len(back) != 3 || back[0].Text != "a" || back[1].Type != provider.BlockImage || back[1].MIME != "image/png" || string(back[1].Data) != "\x01\x02" || back[2].Text != "b" {
		t.Errorf("fromWire = %+v, %v", back, isErr)
	}
	// An empty result still tells the model something.
	if got, isErr := fromWire(ToolResult{}); isErr || len(got) != 1 || got[0].Text != "(no output)" {
		t.Errorf("fromWire(empty) = %+v, %v", got, isErr)
	}
}

// Package agent implements the agent loop: it sends the conversation to the
// model, executes tool calls, and records everything in the session.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NDari/rho/core/compact"
	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/prompt"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/xmltools"
	"github.com/NDari/rho/core/session"
	"github.com/NDari/rho/core/tools"
)

// Hooks let extensions observe and modify the loop. All methods may be
// called from the agent goroutine.
type Hooks interface {
	// BeforeToolCall may replace the arguments or block the call by
	// returning a non-empty reason.
	BeforeToolCall(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, string)
	// AfterToolCall may modify the result.
	AfterToolCall(ctx context.Context, name string, args json.RawMessage, res tools.Result) tools.Result
	// TurnEnd is called when control returns to the user.
	TurnEnd(ctx context.Context)
	// BeforeCompaction may supply its own summary ("" for none). An
	// error stops the compaction.
	BeforeCompaction(ctx context.Context, msgs []provider.Message) (string, error)
	// UserMessage may rewrite the text the user wrote before the message
	// is saved, or block it by returning a non-empty reason. attachments
	// are the texts attached to it (@file contents, shell-line output),
	// which are kept as they are.
	UserMessage(ctx context.Context, text string, attachments []string) (string, string)
	// BeforeRequest may replace the system prompt and messages of one
	// model request. The session is not changed.
	// tools names the tools offered; returning a subset narrows them for
	// this request (nil keeps them). An error stops the request.
	BeforeRequest(ctx context.Context, system string, msgs []provider.Message, tools []string, aside bool) (string, []provider.Message, []string, error)
	// MessageEnd and ToolEnd report a saved message and a finished tool
	// call. They must not block.
	MessageEnd(entryID string, m provider.Message)
	ToolEnd(name string, args json.RawMessage, res tools.Result)
}

// ProviderSource returns providers by name.
type ProviderSource interface {
	Get(name string) (provider.Provider, error)
}

// Options configure an Agent.
type Options struct {
	Config    config.Config
	Paths     config.Paths
	Session   *session.Session
	Providers ProviderSource
	Model     config.Model
	Tools     []tools.Tool
	Skills    []prompt.Skill
	Sink      events.Sink
	Hooks     Hooks
	// SystemFile and AppendSystemFiles are the --system-file and
	// --append-system-file prompt files (see prompt.Options).
	SystemFile        string
	AppendSystemFiles []string
	// MaxSteps, if positive, ends a turn with ErrMaxSteps once it has had
	// that many model responses.
	MaxSteps int
	// RetryDelay is the first wait before retrying a transient provider
	// error; it doubles per attempt up to 15 times its value. 0 means 2s.
	// Tests set it low.
	RetryDelay time.Duration
	// Approval is ApprovalAsk (ask the Approver, see SetApprover),
	// ApprovalAllow or ApprovalDeny: what happens to a tool call that the
	// configured approval mode asks about.
	Approval string
}

// TurnStats describes the current or last turn.
type TurnStats struct {
	// Steps is the number of model responses.
	Steps int
	// Usage and Cost add up every model request of the turn, compaction
	// included. Cost is 0 when the model has no pricing.
	Usage provider.Usage
	Cost  float64
	// Duration is how long the turn took, set when it ends.
	Duration time.Duration
	// CutOff is set when the turn ended on a response cut off at the
	// output token limit, so its answer is incomplete or missing.
	CutOff bool
}

// ErrBlocked ends a turn whose message an extension blocked.
var ErrBlocked = errors.New("the message was blocked by an extension")

// ErrMaxSteps ends a turn that reached Options.MaxSteps.
var ErrMaxSteps = errors.New("the turn reached its step limit")

// ErrBusy is returned when a command needs the agent to be idle.
var ErrBusy = errors.New("the agent is busy")

// ErrNothingToCompact is returned when the conversation is too short to
// compact further.
var ErrNothingToCompact = errors.New("nothing to compact yet")

// Agent runs turns. Its methods are safe for concurrent use.
type Agent struct {
	mu        sync.Mutex
	cfg       config.Config
	paths     config.Paths
	sess      *session.Session
	providers ProviderSource
	model     config.Model
	tools     []tools.Tool
	skills    []prompt.Skill
	sink      events.Sink
	hooks     Hooks
	// systemFile, appendFiles and maxSteps are fixed for the agent's life.
	systemFile  string
	appendFiles []string
	maxSteps    int
	retryDelay  time.Duration
	turn        TurnStats
	// toolOverride, when not nil, replaces the configured tool set (see
	// SetActiveTools).
	toolOverride []string
	// prompts holds the system prompts built so far, by promptKey. A
	// prompt is built once and reused, so edits to AGENTS.md or the
	// date changing don't alter the request prefix, which would void the
	// provider's prompt cache and drop earlier thinking blocks. It is
	// cleared when the prefix changes anyway: compaction, a model or
	// session switch, new tools, and /reload (SetSkills).
	prompts map[string]prompt.Built

	busy      bool
	cancel    context.CancelCauseFunc
	done      chan struct{}
	steering  []Queued
	followUps []Queued
	cost      float64
	cache     provider.CacheStats
	lastErr   error

	// Idle compaction (idle.go). lastSent is when the last request of a
	// turn went out; idleTimer fires shortly before the prompt cache it
	// warmed expires. idleGen invalidates timers that fired late, and
	// idleRun marks the run in progress (busy is set too) as an idle
	// compaction, which a new turn cancels. closed stops scheduling once
	// the frontend shuts down.
	lastSent  time.Time
	idleTimer *time.Timer
	idleGen   uint64
	idleRun   bool
	closed    bool

	// Approval (approval.go): the policy from Options.Approval, who asks,
	// one prompt at a time, the open prompt's cancel (a steering message
	// answers it), the session's "yes for the session" grants (in memory
	// only), and whether the user declined a call and ended the turn.
	approvalPolicy string
	approver       Approver
	approveMu      sync.Mutex
	cancelApproval context.CancelCauseFunc
	grants         map[string]bool
	declined       bool
}

// New creates an agent.
func New(o Options) *Agent {
	a := &Agent{
		cfg:       o.Config,
		paths:     o.Paths,
		sess:      o.Session,
		providers: o.Providers,
		model:     o.Model,
		tools:     o.Tools,
		skills:    o.Skills,
		sink:      o.Sink,
		hooks:     o.Hooks,

		systemFile:  o.SystemFile,
		appendFiles: o.AppendSystemFiles,
		maxSteps:    o.MaxSteps,
		retryDelay:  o.RetryDelay,

		approvalPolicy: o.Approval,
	}
	if a.retryDelay <= 0 {
		a.retryDelay = 2 * time.Second
	}
	if a.sink == nil {
		a.sink = func(events.Event) {}
	}
	a.adoptSessionModel()
	c, cs := a.sessionCost(), sessionCache(a.Session().Entries())
	a.mu.Lock()
	a.cost, a.cache = c, cs
	a.mu.Unlock()
	return a
}

func (a *Agent) emit(e events.Event) {
	a.mu.Lock()
	sink := a.sink
	a.mu.Unlock()
	sink(e)
}

// Emit sends an event to the current sink (used by components such as the
// extension manager that report through the agent's event stream).
func (a *Agent) Emit(e events.Event) { a.emit(e) }

// SetSink replaces the event sink.
func (a *Agent) SetSink(s events.Sink) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sink = s
}

// SetHooks replaces the hooks.
func (a *Agent) SetHooks(h Hooks) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hooks = h
}

// SetTools replaces the tool set (e.g. after extensions reload).
func (a *Agent) SetTools(ts []tools.Tool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.EqualFunc(toolSpecs(a.tools), toolSpecs(ts), func(x, y provider.ToolSpec) bool {
		return x.Name == y.Name && x.Description == y.Description && bytes.Equal(x.Parameters, y.Parameters)
	}) {
		a.prompts = nil
	}
	a.tools = ts
}

// SetSkills replaces the skills list (for /reload). The next request
// rebuilds the system prompt, rereading AGENTS.md and the other files.
func (a *Agent) SetSkills(s []prompt.Skill) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.skills = s
	a.prompts = nil
}

// Tools returns the full tool set.
func (a *Agent) Tools() []tools.Tool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tools
}

// Session returns the current session.
func (a *Agent) Session() *session.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sess
}

// Model returns the active model.
func (a *Agent) Model() config.Model {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

// Config returns the configuration.
func (a *Agent) Config() config.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// SetConfig replaces the configuration used for later requests, tool
// calls and compaction. The current model stays selected, with its
// settings from c.
func (a *Agent) SetConfig(c config.Config) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = c
	if m, err := c.ResolveModel(a.model.ID); err == nil {
		a.model = m
	}
}

// Paths returns the resolved paths.
func (a *Agent) Paths() config.Paths { return a.paths }

// Busy reports whether a turn is running. An idle compaction does not
// count: starting a turn cancels it.
func (a *Agent) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy && !a.idleRun
}

// Cost returns the accumulated session cost in US dollars.
func (a *Agent) Cost() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cost
}

// SetSession switches to another session (for /new, /resume, /fork).
func (a *Agent) SetSession(s *session.Session) error {
	a.stopIdle()
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return ErrBusy
	}
	old := a.sess
	a.sess = s
	a.prompts = nil
	a.grants = nil // grants are for one session
	a.mu.Unlock()
	if old != nil && old != s {
		_ = old.Close()
	}
	a.adoptSessionModel()
	c, cs := a.sessionCost(), sessionCache(s.Entries())
	a.mu.Lock()
	a.cost, a.cache = c, cs
	a.mu.Unlock()
	a.emitSessionChanged()
	a.reportSessionProblems()
	if msg := a.SessionModelProblem(); msg != "" {
		a.emit(events.Notice{Level: "warn", Text: msg})
	}
	return nil
}

// reportSessionProblems warns about damage found when the session file
// was opened (see session.Open).
func (a *Agent) reportSessionProblems() {
	if msg := SessionProblems(a.Session()); msg != "" {
		a.emit(events.Notice{Level: "warn", Text: msg})
	}
}

// SessionProblems describes damage found when s was opened, or "".
func SessionProblems(s *session.Session) string {
	probs := s.Problems()
	if len(probs) == 0 {
		return ""
	}
	return fmt.Sprintf("session file %s is damaged, probably by an interrupted write; Rho loaded what it could:\n%s", filepath.Base(s.Path()), strings.Join(probs, "\n"))
}

func (a *Agent) emitSessionChanged() {
	s := a.Session()
	cv := s.BuildContext()
	a.emit(events.SessionChanged{SessionID: s.ID(), Path: s.Path(), Aside: cv.Aside})
	a.emitUsage(cv, provider.Usage{})
}

// adoptSessionModel switches to the model recorded in the session, if any.
// A recorded model that is no longer configured leaves the current one in
// place (see SessionModelProblem).
func (a *Agent) adoptSessionModel() {
	cv := a.Session().BuildContext()
	if cv.Model == "" {
		return
	}
	if m, err := a.Config().ResolveModel(cv.Model); err == nil {
		a.mu.Lock()
		a.model = m
		a.mu.Unlock()
	}
}

// SessionModelProblem says when the session's model is no longer
// configured and another one is used instead, or returns "".
func (a *Agent) SessionModelProblem() string {
	cv := a.Session().BuildContext()
	if cv.Model == "" {
		return ""
	}
	if _, err := a.Config().ResolveModel(cv.Model); err == nil {
		return ""
	}
	return fmt.Sprintf("this session used model %s, which is not configured; using %s", cv.Model, a.Model().ID)
}

// recordModel records the model a turn runs on when the conversation does
// not name it yet (a new session, or one whose model is gone from the
// config), so the session resumes on the same model even if
// default_model changes later.
func (a *Agent) recordModel() error {
	m := a.Model()
	if a.Session().BuildContext().Model == m.ID {
		return nil
	}
	if _, err := a.Session().Append(session.Entry{Type: session.TypeModelChange, Provider: m.Provider, Model: m.ID}); err != nil {
		return fmt.Errorf("save session: %w", err)
	}
	return nil
}

// SetModel switches the model for subsequent requests and records it.
func (a *Agent) SetModel(id string) error {
	a.stopIdle()
	if a.Busy() {
		return ErrBusy
	}
	m, err := a.Config().ResolveModel(id)
	if err != nil {
		return err
	}
	if _, err := a.providers.Get(m.Provider); err != nil {
		return err
	}
	if _, err := a.Session().Append(session.Entry{Type: session.TypeModelChange, Provider: m.Provider, Model: m.ID}); err != nil {
		return err
	}
	a.mu.Lock()
	a.model = m
	a.prompts = nil
	a.mu.Unlock()
	a.emit(events.ModelChanged{Model: m.ID})
	a.emitUsage(a.Session().BuildContext(), provider.Usage{})
	return nil
}

// Prompt starts a turn in the background.
func (a *Agent) Prompt(msg provider.Message) error {
	ctx, err := a.start()
	if err != nil {
		return err
	}
	go a.runTurn(ctx, msg)
	return nil
}

// Run runs a turn and waits for it to finish. It returns the error that
// ended the turn, if any.
func (a *Agent) Run(ctx context.Context, msg provider.Message) error {
	tctx, err := a.start()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, a.Cancel)
	defer stop()
	a.runTurn(tctx, msg)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastErr
}

func (a *Agent) start() (context.Context, error) {
	a.stopIdle()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return nil, ErrBusy
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	a.busy = true
	a.cancel = cancel
	a.done = make(chan struct{})
	a.lastErr = nil
	a.turn = TurnStats{}
	a.declined = false
	return ctx, nil
}

// Wait blocks until the current turn (if any) finishes.
func (a *Agent) Wait() {
	a.mu.Lock()
	done := a.done
	a.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Cancel aborts the current turn on the user's behalf.
func (a *Agent) Cancel() { a.CancelBy(events.ByUser) }

// CancelBy aborts the current turn, recording who or what cancelled it
// (for example events.ByRPCClient or "extension guard"), so tool results,
// turn_end and closed prompts can say so.
func (a *Agent) CancelBy(by string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if by == events.ByShutdown {
		a.closed = true
		a.idleGen++
		if a.idleTimer != nil {
			a.idleTimer.Stop()
		}
	}
	if a.cancel != nil {
		a.cancel(&events.Cancelled{By: by})
	}
}

// Steer queues a message that interrupts the agent after the current tool.
func (a *Agent) Steer(text string) error { return a.SteerWith(text, nil) }

// SteerWith is Steer with blocks attached after the text (command output,
// for example). The text may be empty when something is attached.
func (a *Agent) SteerWith(text string, attach []provider.Block) error {
	a.mu.Lock()
	if !a.busy || a.idleRun {
		a.mu.Unlock()
		return errors.New("the agent is idle")
	}
	a.steering = append(a.steering, Queued{Text: text, Attach: attach})
	if a.cancelApproval != nil {
		// The message answers the open approval prompt.
		a.cancelApproval(errSteered)
	}
	a.mu.Unlock()
	a.emitQueue()
	return nil
}

// FollowUp queues a message delivered when the agent finishes.
func (a *Agent) FollowUp(text string) error { return a.FollowUpWith(text, nil) }

// FollowUpWith is FollowUp with blocks attached after the text.
func (a *Agent) FollowUpWith(text string, attach []provider.Block) error {
	a.mu.Lock()
	if !a.busy || a.idleRun {
		a.mu.Unlock()
		return errors.New("the agent is idle")
	}
	a.followUps = append(a.followUps, Queued{Text: text, Attach: attach})
	a.mu.Unlock()
	a.emitQueue()
	return nil
}

// TakeQueue removes and returns all queued messages (e.g. to put them back
// in the editor after a cancel).
// What is attached to them is dropped; TakeQueued keeps it.
func (a *Agent) TakeQueue() []string {
	var out []string
	for _, q := range a.TakeQueued() {
		if q.Text != "" {
			out = append(out, q.Text)
		}
	}
	return out
}

// TakeQueued removes and returns all queued messages with their
// attachments, steering messages first.
func (a *Agent) TakeQueued() []Queued {
	a.mu.Lock()
	out := append(append([]Queued(nil), a.steering...), a.followUps...)
	a.steering, a.followUps = nil, nil
	a.mu.Unlock()
	a.emitQueue()
	return out
}

// Queued is a steering or follow-up message waiting to be sent.
type Queued struct {
	Text string
	// Attach is sent after the text, in the same user message.
	Attach []provider.Block
}

// label is how the queue event shows a queued message.
func (q Queued) label() string {
	switch {
	case len(q.Attach) == 0:
		return q.Text
	case q.Text == "":
		return fmt.Sprintf("(%d attached)", len(q.Attach))
	}
	return fmt.Sprintf("%s (+%d attached)", q.Text, len(q.Attach))
}

func (a *Agent) emitQueue() {
	a.mu.Lock()
	q := events.Queue{Steering: []string{}, FollowUps: []string{}}
	for _, s := range a.steering {
		q.Steering = append(q.Steering, s.label())
	}
	for _, f := range a.followUps {
		q.FollowUps = append(q.FollowUps, f.label())
	}
	a.mu.Unlock()
	a.emit(q)
}

func (a *Agent) popSteering() []Queued {
	a.mu.Lock()
	out := a.steering
	a.steering = nil
	a.mu.Unlock()
	if len(out) > 0 {
		a.emitQueue()
	}
	return out
}

func (a *Agent) hasSteering() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steering) > 0
}

func (a *Agent) popFollowUps() []Queued {
	a.mu.Lock()
	out := a.followUps
	a.followUps = nil
	a.mu.Unlock()
	if len(out) > 0 {
		a.emitQueue()
	}
	return out
}

func (a *Agent) runTurn(ctx context.Context, first provider.Message) {
	var err error
	promptID := "" // the saved prompt's entry
	start := time.Now()
	defer func() {
		reason := "done"
		switch {
		case ctx.Err() != nil:
			reason = "cancelled"
		case errors.Is(err, ErrBlocked):
			reason = "blocked" // the notice already says why
		case err != nil:
			reason = "error"
			a.emit(events.Error{Message: err.Error()})
		}
		unanswered, cancelledBy := "", ""
		if reason == "cancelled" {
			cancelledBy = events.CancelledBy(ctx)
		}
		if reason == "cancelled" || reason == "error" {
			unanswered = a.withdrawUnanswered(promptID)
		}
		if h := a.getHooks(); h != nil {
			h.TurnEnd(context.Background())
		}
		took := time.Since(start)
		a.mu.Lock()
		a.busy = false
		a.cancel = nil
		a.turn.Duration = took
		if ctx.Err() == nil {
			a.lastErr = err
		} else {
			a.lastErr = context.Cause(ctx)
		}
		done := a.done
		a.mu.Unlock()
		a.emit(events.TurnEnd{Reason: reason, Unanswered: unanswered, CancelledBy: cancelledBy, Duration: took})
		close(done)
		a.scheduleIdle()
	}()
	a.emit(events.TurnStart{})
	first, ok := a.filterUser(ctx, first)
	if !ok {
		err = ErrBlocked
		return
	}
	if err = a.recordModel(); err != nil {
		return
	}
	if err = a.appendMessage(first); err != nil {
		return
	}
	promptID = a.Session().Leaf()
	err = a.guardedLoop(ctx)
}

// guardedLoop runs the loop and turns a panic into an error that ends the
// turn, so the agent stays usable and the session is kept.
func (a *Agent) guardedLoop(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			a.emit(events.Notice{Level: "error", Text: fmt.Sprintf("internal error: %v (this is a bug; please report it with this stack)\n%s", r, debug.Stack())})
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	return a.loop(ctx)
}

// withdrawUnanswered moves the conversation back to before the prompt
// with entry id when nothing was saved after it (the turn failed or was
// cancelled before any reply), so sending it again, edited or not, does
// not stack a second copy. The prompt stays in the file on its own
// branch. It returns the prompt text for the editor, or "" if the prompt
// was answered.
func (a *Agent) withdrawUnanswered(id string) string {
	s := a.Session()
	if id == "" || s.Leaf() != id {
		return ""
	}
	e, ok := s.Get(id)
	if !ok || e.Message == nil {
		return ""
	}
	text := promptText(*e.Message)
	if text == "" {
		return ""
	}
	if err := s.Checkout(e.Parent); err != nil {
		return ""
	}
	a.emitUsage(s.BuildContext(), provider.Usage{})
	return text
}

// promptText is the typed text of a user message: its first text block,
// without the contents of attached files.
func promptText(m provider.Message) string {
	for _, b := range m.Content {
		if b.Type == provider.BlockText {
			return b.Text
		}
	}
	return ""
}

func (a *Agent) getHooks() Hooks {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hooks
}

func (a *Agent) appendMessage(m provider.Message) error {
	e, err := a.Session().AppendMessage(m)
	if err != nil {
		return fmt.Errorf("save session: %w", err)
	}
	a.emit(events.MessageEnd{EntryID: e.ID, Message: m})
	if h := a.getHooks(); h != nil {
		h.MessageEnd(e.ID, m)
	}
	return nil
}

func (a *Agent) loop(ctx context.Context) error {
	overflowRetried, cutoffRetried := false, false
	for {
		if err := a.maybeCompact(ctx); err != nil && !errors.Is(err, ErrNothingToCompact) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.emit(events.Notice{Level: "warn", Text: "automatic compaction failed: " + err.Error()})
		}
		if a.maxSteps > 0 && a.LastTurn().Steps >= a.maxSteps {
			unit := "responses"
			if a.maxSteps == 1 {
				unit = "response"
			}
			return fmt.Errorf("%w: stopped after %d model %s", ErrMaxSteps, a.maxSteps, unit)
		}
		req, prov, err := a.buildRequest(ctx)
		if err != nil {
			return err
		}
		resp, err := a.streamWithRetry(ctx, prov, req)
		if err != nil {
			if ctx.Err() != nil {
				a.recordPartial(resp)
				return ctx.Err()
			}
			if provider.KindOf(err) == provider.ErrContextOverflow && !overflowRetried {
				overflowRetried = true
				a.emit(events.Notice{Level: "warn", Text: "context window exceeded; compacting and retrying"})
				if cerr := a.compact(ctx, "overflow"); cerr == nil {
					continue
				} else if ctx.Err() != nil {
					return ctx.Err()
				}
			}
			return err
		}
		a.addCost(resp.Usage)
		a.mu.Lock()
		a.turn.Steps++
		a.mu.Unlock()
		// A response cut off at a lowered output limit may have had room
		// after compaction: compact and send the request again, once.
		if resp.StopReason == provider.StopMaxTokens && req.MaxTokens < a.Model().MaxOutput && !cutoffRetried && a.compactionRaisesLimit(req.MaxTokens) {
			cutoffRetried = true
			a.emit(events.Notice{Level: "warn", Text: fmt.Sprintf("the response was cut off at an output limit lowered to %d tokens to fit the context window; compacting and retrying", req.MaxTokens)})
			if cerr := a.compact(ctx, "auto"); cerr == nil {
				continue
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
			// Compaction failed or had nothing to do: keep the response.
		}
		resp.Message.Meta.Model = a.Model().ID
		if err := a.appendMessage(resp.Message); err != nil {
			return err
		}
		a.emitUsage(a.Session().BuildContext(), resp.Usage)

		calls := resp.Message.ToolCalls()
		if len(calls) == 0 {
			// The turn ends here unless steering or a follow-up comes in,
			// in which case a later response decides.
			a.mu.Lock()
			a.turn.CutOff = resp.StopReason == provider.StopMaxTokens
			a.mu.Unlock()
			switch {
			case resp.StopReason == provider.StopMaxTokens:
				a.emit(events.Notice{Level: "warn", Text: fmt.Sprintf("the response was cut off at the output token limit (%d tokens)", req.MaxTokens)})
			case strings.TrimSpace(resp.Message.TextContent()) == "":
				a.emit(events.Notice{Level: "warn", Text: "the model returned no answer and no tool calls"})
			}
			if steer := a.popSteering(); len(steer) > 0 {
				if sent, err := a.appendUserTexts(ctx, steer); err != nil {
					return err
				} else if sent {
					continue
				}
			}
			if fu := a.popFollowUps(); len(fu) > 0 {
				if sent, err := a.appendUserTexts(ctx, fu); err != nil {
					return err
				} else if sent {
					continue
				}
			}
			return nil
		}
		if err := a.runTools(ctx, calls, req.Tools); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.takeDeclined() {
			// The user said no and ended the turn, unless they also sent a
			// message, which goes to the model.
			steer := a.popSteering()
			if len(steer) == 0 {
				return nil
			}
			if _, err := a.appendUserTexts(ctx, steer); err != nil {
				return err
			}
			continue
		}
		if steer := a.popSteering(); len(steer) > 0 {
			if _, err := a.appendUserTexts(ctx, steer); err != nil {
				return err
			}
		}
	}
}

// appendUserTexts saves queued messages as one user message: the texts,
// then everything attached to them. sent is false when an extension
// blocked it.
func (a *Agent) appendUserTexts(ctx context.Context, queued []Queued) (sent bool, err error) {
	var texts []string
	var attach []provider.Block
	for _, q := range queued {
		if q.Text != "" {
			texts = append(texts, q.Text)
		}
		attach = append(attach, q.Attach...)
	}
	msg := provider.Message{Role: provider.RoleUser}
	if len(texts) > 0 || len(attach) == 0 {
		msg = provider.UserText(strings.Join(texts, "\n\n"))
	}
	msg.Content = append(msg.Content, attach...)
	m, ok := a.filterUser(ctx, msg)
	if !ok {
		return false, nil
	}
	return true, a.appendMessage(m)
}

// filterUser runs the user_message hook on a user message before it is
// saved. The text the user wrote may be replaced; attachments are kept in
// place. ok is false when an extension blocked it, and a notice says why.
func (a *Agent) filterUser(ctx context.Context, m provider.Message) (provider.Message, bool) {
	h := a.getHooks()
	if h == nil || m.Role != provider.RoleUser {
		return m, true
	}
	var text strings.Builder
	var attachments []string
	for i, b := range m.Content {
		switch {
		case provider.IsAttachment(i, b):
			attachments = append(attachments, b.Text)
		case b.Type == provider.BlockText:
			text.WriteString(b.Text)
		}
	}
	repl, reason := h.UserMessage(ctx, text.String(), attachments)
	if reason != "" {
		a.emit(events.Notice{Level: "warn", Text: "message not sent: " + reason})
		return m, false
	}
	if repl == text.String() {
		return m, true
	}
	out := m
	out.Content = nil
	replaced := false
	for i, b := range m.Content {
		switch {
		case b.Type != provider.BlockText || provider.IsAttachment(i, b):
			out.Content = append(out.Content, b)
		case !replaced:
			out.Content = append(out.Content, provider.Text(repl))
			replaced = true
		}
	}
	if !replaced {
		out.Content = append([]provider.Block{provider.Text(repl)}, out.Content...)
	}
	return out, true
}

// recordPartial saves the text streamed before a cancel, without tool calls.
func (a *Agent) recordPartial(resp provider.Response) {
	var kept []provider.Block
	for _, b := range resp.Message.Content {
		if b.Type == provider.BlockText || b.Type == provider.BlockThinking {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 {
		return
	}
	m := resp.Message
	m.Content = kept
	m.Meta.StopReason = provider.StopCancelled
	m.Meta.Model = a.Model().ID
	_ = a.appendMessage(m)
}

// activeTools are the tools offered for the next request. A side
// conversation gets the read-only tools, plus the read-only built-ins
// (read, grep, find, ls) that are not disabled, even when the main
// conversation does not offer them.
func (a *Agent) activeTools(aside bool) []tools.Tool {
	ts := a.Tools()
	a.mu.Lock()
	override := a.toolOverride
	a.mu.Unlock()
	if override != nil {
		ts = filterTools(a.toolPool(), override)
	}
	if !aside {
		return ts
	}
	out := tools.ReadOnlyTools(ts)
	disabled := a.Config().Tools.Disabled
	for _, t := range tools.ReadOnlyTools(tools.Builtins()) {
		name := t.Spec().Name
		if !slices.Contains(disabled, name) && !slices.ContainsFunc(ts, func(o tools.Tool) bool { return o.Spec().Name == name }) {
			out = append(out, t)
		}
	}
	return out
}

// buildRequest assembles the next model request.
func (a *Agent) buildRequest(ctx context.Context) (provider.Request, provider.Provider, error) {
	model := a.Model()
	prov, err := a.providerFor(model)
	if err != nil {
		return provider.Request{}, nil, err
	}
	cv := a.Session().BuildContext()
	ts := a.activeTools(cv.Aside)
	req, err := a.requestWith(cv.Messages, cv.Aside, ts)
	if err != nil {
		return req, prov, err
	}
	tokens, estimated := a.estimateContext(cv)
	if h := a.getHooks(); h != nil {
		// Count what the hook added (or removed) toward the output limit.
		before := requestTokens(req.System, req.Messages)
		sent := req.System
		sys, msgs, keep, err := h.BeforeRequest(ctx, req.System, req.Messages, tools.Names(ts), cv.Aside)
		if err != nil {
			if ctx.Err() != nil {
				return req, prov, ctx.Err()
			}
			return req, prov, err
		}
		if narrowed := filterTools(ts, keep); keep != nil && len(narrowed) < len(ts) {
			if sys == sent {
				// Rebuild the prompt so its tool list and guidance match.
				rebuilt, err := a.requestWith(cv.Messages, cv.Aside, narrowed)
				if err != nil {
					return req, prov, err
				}
				sys = rebuilt.System
			}
			req.Tools = toolSpecs(narrowed)
		}
		req.System, req.Messages = sys, RepairToolPairs(msgs)
		delta := requestTokens(req.System, req.Messages) - before
		tokens += delta
		if delta > 0 {
			estimated += delta
		}
	}
	req.MaxTokens = compact.OutputLimit(model.MaxOutput, model.ContextWindow, tokens, estimated)
	return req, prov, nil
}

// requestTokens estimates the tokens of a system prompt and messages.
func requestTokens(system string, msgs []provider.Message) int {
	n := prompt.EstimateTokens(system)
	for _, m := range msgs {
		n += m.EstimateTokens()
	}
	return n
}

// providerFor returns the model's provider, with XML tool calling when the
// model uses it.
func (a *Agent) providerFor(model config.Model) (provider.Provider, error) {
	prov, err := a.providers.Get(model.Provider)
	if err != nil || !model.XMLTools() {
		return prov, err
	}
	return xmltools.Wrap(prov, xmltools.Options{
		SystemInUser:  model.SystemPromptIn == "user",
		HistoryInUser: model.HistoryIn == "user",
		Decode:        model.DecodeEntities,
		StopSequences: model.SendStopSequences(),
	}), nil
}

// requestFor builds a request with the current system prompt and tools for
// the given messages.
func (a *Agent) requestFor(msgs []provider.Message, aside bool) (provider.Request, error) {
	return a.requestWith(msgs, aside, a.activeTools(aside))
}

// requestWith builds a request offering the tools ts.
func (a *Agent) requestWith(msgs []provider.Message, aside bool, ts []tools.Tool) (provider.Request, error) {
	model := a.Model()
	specs := toolSpecs(ts)
	sys, err := a.systemPrompt(specs, aside)
	if err != nil {
		return provider.Request{}, err
	}
	return provider.Request{
		Model:           model.APIName(),
		System:          sys.Text,
		Messages:        RepairToolPairs(msgs),
		Tools:           specs,
		MaxTokens:       model.MaxOutput,
		ReasoningEffort: model.ReasoningEffort,
		ThinkingBudget:  model.ThinkingBudget,
		SupportsImages:  model.SupportsImages,
		Thinking:        model.SupportsThinking,
		CacheKey:        a.cacheKey(model),
	}, nil
}

// systemPrompt returns the system prompt for the tools specs, building it
// the first time it is asked for (see Agent.prompts).
func (a *Agent) systemPrompt(specs []provider.ToolSpec, aside bool) (prompt.Built, error) {
	key := promptKey(specs, aside)
	a.mu.Lock()
	b, ok := a.prompts[key]
	skills := a.skills
	a.mu.Unlock()
	if ok {
		return b, nil
	}
	b, err := prompt.Build(a.paths, prompt.Options{Tools: specs, Skills: skills, Aside: aside, SystemFile: a.systemFile, AppendFiles: a.appendFiles})
	if err != nil {
		return b, err
	}
	a.mu.Lock()
	if a.prompts == nil {
		a.prompts = map[string]prompt.Built{}
	}
	a.prompts[key] = b
	a.mu.Unlock()
	return b, nil
}

// promptKey identifies a system prompt by the tools it lists and whether
// it is for a side conversation.
func promptKey(specs []provider.ToolSpec, aside bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%t", aside)
	for _, s := range specs {
		sb.WriteString("\x00")
		sb.WriteString(s.Name)
	}
	return sb.String()
}

// RepairToolPairs makes sure every tool call has a result and every result
// has a call, which providers require. Gaps can appear after crashes.
func RepairToolPairs(msgs []provider.Message) []provider.Message {
	out := make([]provider.Message, 0, len(msgs))
	pending := map[string]bool{}
	var order []string
	flush := func() {
		if len(order) == 0 {
			return
		}
		for _, id := range order {
			if pending[id] {
				out = append(out, provider.Message{Role: provider.RoleToolResult, Content: []provider.Block{
					provider.ToolResult(id, "The tool call was interrupted and produced no result.", true)}})
			}
		}
		pending = map[string]bool{}
		order = nil
	}
	for _, m := range msgs {
		switch m.Role {
		case provider.RoleToolResult:
			keep := false
			for _, b := range m.Content {
				if b.Type == provider.BlockToolResult && pending[b.CallID] {
					pending[b.CallID] = false
					keep = true
				}
			}
			if keep {
				out = append(out, m)
			}
		case provider.RoleAssistant:
			flush()
			out = append(out, m)
			for _, c := range m.ToolCalls() {
				pending[c.ID] = true
				order = append(order, c.ID)
			}
		default:
			flush()
			out = append(out, m)
		}
	}
	flush()
	return out
}

func (a *Agent) streamWithRetry(ctx context.Context, prov provider.Provider, req provider.Request) (provider.Response, error) {
	maxRetries := a.Config().MaxRetries
	for attempt := 0; ; attempt++ {
		a.emit(events.MessageStart{Model: a.Model().ID})
		a.mu.Lock()
		a.lastSent = time.Now()
		a.mu.Unlock()
		resp, err := prov.Stream(ctx, req, func(e provider.StreamEvent) {
			switch e.Kind {
			case provider.EventTextDelta:
				a.emit(events.TextDelta{Text: e.Text})
			case provider.EventThinkingDelta:
				a.emit(events.ThinkingDelta{Text: e.Text})
			case provider.EventToolCallStart, provider.EventToolCallDelta:
				a.emit(events.ToolCallDelta{Index: e.Index, Name: e.Name})
			case provider.EventStatus:
				a.emit(events.Status{Key: "provider", Text: e.Text})
			}
		})
		if err == nil || ctx.Err() != nil {
			return resp, err
		}
		if provider.KindOf(err) != provider.ErrTransient || attempt >= maxRetries {
			return resp, err
		}
		delay, ok := a.retryWait(attempt, provider.RetryAfterOf(err))
		if !ok {
			return resp, fmt.Errorf("%w (the server asked to wait %s before retrying)", err, provider.RetryAfterOf(err).Round(time.Second))
		}
		a.emit(events.Retry{Attempt: attempt + 1, Max: maxRetries, Delay: delay, Error: err.Error()})
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// maxRetryAfter is the longest Retry-After wait the agent sits through;
// a server asking for more (e.g. a daily quota) is not retried.
const maxRetryAfter = 2 * time.Minute

// retryWait is the wait before retry attempt+1: exponential backoff with
// up to 20% jitter, so clients that failed together do not retry together,
// stretched to the server's Retry-After. ok is false when the server asks
// for longer than maxRetryAfter.
func (a *Agent) retryWait(attempt int, retryAfter time.Duration) (_ time.Duration, ok bool) {
	if retryAfter > maxRetryAfter {
		return 0, false
	}
	delay := min(a.retryDelay<<min(attempt, 10), 15*a.retryDelay)
	delay += time.Duration(rand.Int64N(int64(delay)/5 + 1))
	return max(delay, retryAfter), true
}

func (a *Agent) runTools(ctx context.Context, calls []provider.Block, offered []provider.ToolSpec) error {
	cv := a.Session().BuildContext()
	ts := a.activeTools(cv.Aside)
	// Only the tools this request offered may run.
	byName := map[string]tools.Tool{}
	for _, t := range ts {
		name := t.Spec().Name
		if slices.ContainsFunc(offered, func(s provider.ToolSpec) bool { return s.Name == name }) {
			byName[name] = t
		}
	}
	model := a.Model()
	bash := a.Config().Bash
	env := &tools.Env{
		Cwd:            a.paths.Cwd,
		SupportsImages: model.SupportsImages,
		BashTimeout:    bash.Timeout,
		BashMaxTimeout: bash.MaxTimeout,
		Shell:          bash.Shell,
	}
	hooks := a.getHooks()
	for i := 0; i < len(calls); {
		// Consecutive calls to concurrent tools run together; any other
		// call runs alone.
		j := i + 1
		if concurrent(byName, calls[i]) {
			for j < len(calls) && j-i < maxParallelTools && concurrent(byName, calls[j]) {
				j++
			}
		}
		batch := calls[i:j]
		i = j
		runs := make([]toolRun, len(batch))
		var wg sync.WaitGroup
		for k, call := range batch {
			a.emit(events.ToolStart{ID: call.ID, Name: call.Name, Args: call.Args})
			runs[k].args = call.Args
			switch {
			case ctx.Err() != nil:
				runs[k].res = tools.Result{Content: []provider.Block{provider.Text("Cancelled by " + events.CancelledBy(ctx) + ".")}, IsError: true}
			case a.hasSteering():
				runs[k].res = tools.Result{Content: []provider.Block{provider.Text("Skipped: the user interrupted with a new message.")}, IsError: true}
			case a.declinedTurn():
				runs[k].res = tools.Result{Content: []provider.Block{provider.Text("Skipped: the user declined an earlier call and ended the turn.")}, IsError: true}
			default:
				wg.Add(1)
				go func(r *toolRun, call provider.Block) {
					defer wg.Done()
					start := time.Now()
					r.res, r.args, r.approval = a.execute(ctx, byName, call, env, cv.Aside)
					r.dur = time.Since(start)
					a.finishTool(hooks, call, *r)
				}(&runs[k], call)
				continue
			}
			a.finishTool(hooks, call, runs[k])
		}
		wg.Wait()
		// Results are saved in call order, whatever order they finished in.
		for k, call := range batch {
			r := runs[k]
			block := provider.Block{Type: provider.BlockToolResult, CallID: call.ID, Content: r.res.Content, IsError: r.res.IsError}
			msg := provider.Message{Role: provider.RoleToolResult, Content: []provider.Block{block}}
			entry := session.Entry{Type: session.TypeMessage, Message: &msg}
			if r.res.Display != nil {
				entry.Display, _ = json.Marshal(r.res.Display)
			}
			entry.Approval = r.approval
			e, err := a.Session().Append(entry)
			if err != nil {
				return fmt.Errorf("save session: %w", err)
			}
			a.emit(events.MessageEnd{EntryID: e.ID, Message: msg})
			if hooks != nil {
				hooks.MessageEnd(e.ID, msg)
			}
		}
	}
	return nil
}

// SetActiveTools replaces the tools offered from the next request on with
// names, which may be any configured tool or any built-in tool that is not
// disabled. nil goes back to the configured set. It is not saved.
func (a *Agent) SetActiveTools(names []string) error {
	if names != nil {
		pool := tools.Names(a.toolPool())
		for _, n := range names {
			if !slices.Contains(pool, n) {
				return fmt.Errorf("unknown or disabled tool %q (available: %s)", n, strings.Join(pool, ", "))
			}
		}
		names = slices.Clone(names)
	}
	a.mu.Lock()
	a.toolOverride = names
	a.mu.Unlock()
	return nil
}

// ActiveTools names the tools the next request offers.
func (a *Agent) ActiveTools() []string {
	return tools.Names(a.activeTools(a.Session().BuildContext().Aside))
}

// toolPool is every tool that may be offered: the configured tools, then
// the built-in tools not taken by name, never one in tools.disabled.
func (a *Agent) toolPool() []tools.Tool {
	disabled := a.Config().Tools.Disabled
	out := tools.Without(a.Tools(), disabled)
	for _, t := range tools.Builtins() {
		name := t.Spec().Name
		if !slices.Contains(disabled, name) && !slices.Contains(tools.Names(out), name) {
			out = append(out, t)
		}
	}
	return out
}

// filterTools keeps the tools of ts named in names, in ts's order (all of
// them when names is nil).
func filterTools(ts []tools.Tool, names []string) []tools.Tool {
	if names == nil {
		return ts
	}
	var out []tools.Tool
	for _, t := range ts {
		if slices.Contains(names, t.Spec().Name) {
			out = append(out, t)
		}
	}
	return out
}

func toolSpecs(ts []tools.Tool) []provider.ToolSpec {
	specs := make([]provider.ToolSpec, len(ts))
	for i, t := range ts {
		specs[i] = t.Spec()
	}
	return specs
}

// maxParallelTools caps how many concurrent tool calls run at once.
const maxParallelTools = 8

// toolRun is the outcome of one tool call.
type toolRun struct {
	res  tools.Result
	args json.RawMessage
	dur  time.Duration
	// approval records how the call was allowed or declined.
	approval string
}

// concurrent reports whether a call may run alongside others.
func concurrent(byName map[string]tools.Tool, call provider.Block) bool {
	t, ok := byName[call.Name]
	return ok && call.ArgsError == "" && tools.IsConcurrent(t)
}

// finishTool reports a finished (or skipped) call as soon as it ends.
func (a *Agent) finishTool(hooks Hooks, call provider.Block, r toolRun) {
	if hooks != nil {
		hooks.ToolEnd(call.Name, r.args, r.res)
	}
	block := provider.Block{Type: provider.BlockToolResult, CallID: call.ID, Content: r.res.Content, IsError: r.res.IsError}
	a.emit(events.ToolEnd{ID: call.ID, Name: call.Name, Result: block, Display: r.res.Display, Duration: r.dur, Approval: r.approval})
}

// execute runs one tool call and returns its result, the arguments it
// ran with (a before_tool_call hook may have rewritten them) and how it
// was approved (see approve).
func (a *Agent) execute(ctx context.Context, byName map[string]tools.Tool, call provider.Block, env *tools.Env, aside bool) (tools.Result, json.RawMessage, string) {
	args := call.Args
	if call.ArgsError != "" {
		return tools.Result{Content: []provider.Block{provider.Text(call.ArgsError)}, IsError: true}, args, ""
	}
	t, ok := byName[call.Name]
	if !ok {
		if aside {
			return tools.Result{Content: []provider.Block{provider.Text(fmt.Sprintf("Tool %q is not available in a side conversation (read-only).", call.Name))}, IsError: true}, args, ""
		}
		return tools.Result{Content: []provider.Block{provider.Text(fmt.Sprintf("Unknown tool %q.", call.Name))}, IsError: true}, args, ""
	}
	hooks := a.getHooks()
	var reason string
	if hooks != nil {
		var newArgs json.RawMessage
		newArgs, reason = hooks.BeforeToolCall(ctx, call.Name, args)
		if reason == "" && len(newArgs) > 0 {
			args = newArgs
		}
	}
	// The turn may have been cancelled while a hook waited (an extension
	// asking the user); a cancelled call must not run.
	if ctx.Err() != nil {
		return tools.Result{Content: []provider.Block{provider.Text("Cancelled by " + events.CancelledBy(ctx) + ".")}, IsError: true}, args, ""
	}
	if reason != "" {
		return tools.Result{Content: []provider.Block{provider.Text("Blocked: " + reason)}, IsError: true}, args, ""
	}
	// Approval comes after the hooks, so it sees the arguments the call
	// will run with.
	ap := a.approve(ctx, t, call, args, env)
	if ap.declined != nil {
		return *ap.declined, args, ap.record
	}
	res := a.runTool(ctx, t, env, call, args)
	if hooks != nil {
		res = hooks.AfterToolCall(ctx, call.Name, args, res)
	}
	return res, args, ap.record
}

// runTool executes t. A panic in the tool is turned into an error result
// and a notice, so one broken tool does not take down the whole program
// (and, in the TUI, leave the terminal unusable).
func (a *Agent) runTool(ctx context.Context, t tools.Tool, env *tools.Env, call provider.Block, args json.RawMessage) (res tools.Result) {
	defer func() {
		if r := recover(); r != nil {
			stack := string(debug.Stack())
			a.emit(events.Notice{Level: "error", Text: fmt.Sprintf("the %s tool crashed: %v (this is a bug; please report it with this stack)\n%s", call.Name, r, stack)})
			res = tools.Result{Content: []provider.Block{provider.Text(fmt.Sprintf("The %s tool failed with an internal error: %v", call.Name, r))}, IsError: true}
		}
	}()
	return t.Execute(ctx, env, args, func(s string) {
		a.emit(events.ToolOutput{ID: call.ID, Text: s})
	})
}

// Compact compacts the conversation now.
func (a *Agent) Compact(ctx context.Context) error {
	tctx, err := a.start()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, a.Cancel)
	defer stop()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.cancel = nil
		done := a.done
		a.mu.Unlock()
		close(done)
	}()
	return a.compact(tctx, "manual")
}

func (a *Agent) maybeCompact(ctx context.Context) error {
	cv := a.Session().BuildContext()
	tokens := a.EstimateContext(cv)
	model := a.Model()
	cc := a.Config().Compaction.For(model)
	if !cc.AutoEnabled() || !compact.ShouldCompact(tokens, model.ContextWindow, cc.Reserve) {
		return nil
	}
	return a.compact(ctx, "auto")
}

// summaryGuess is roughly how many tokens a compaction summary takes.
const summaryGuess = 2000

// compactionRaisesLimit reports whether compacting would likely leave room
// for an output limit above limit. A context already near the size
// compaction keeps would not.
func (a *Agent) compactionRaisesLimit(limit int) bool {
	model := a.Model()
	cc := a.Config().Compaction.For(model)
	tokens, _ := a.estimateContext(a.Session().BuildContext())
	after := min(tokens, compact.KeepTokens(cc.KeepRecent, model.ContextWindow, cc.Reserve)+1500+summaryGuess)
	return compact.OutputLimit(model.MaxOutput, model.ContextWindow, after, after) > limit
}

func (a *Agent) compact(ctx context.Context, reason string) error {
	sess := a.Session()
	cv := sess.BuildContext()
	before := a.EstimateContext(cv)
	model := a.Model()
	cc := a.Config().Compaction.For(model)
	keep := compact.KeepTokens(cc.KeepRecent, model.ContextWindow, cc.Reserve)
	if reason == "overflow" {
		keep /= 2
	}
	cut, ok := compact.FindCut(cv.Messages, cv.EntryIDs, keep)
	if ok && cv.Compaction != nil && cut <= 1 {
		ok = false // only the previous summary would be summarized again
	}
	if !ok {
		return ErrNothingToCompact
	}
	a.emit(events.CompactionStart{Reason: reason, Tokens: before})
	toSummarize := cv.Messages[:cut]
	var summary string
	if h := a.getHooks(); h != nil {
		s, err := h.BeforeCompaction(ctx, toSummarize)
		if err != nil {
			a.emit(events.CompactionEnd{TokensBefore: before, TokensAfter: before, Error: compactionError(ctx, err)})
			return err
		}
		summary = s
	}
	if summary == "" {
		prov, err := a.providerFor(model)
		if err != nil {
			a.emit(events.CompactionEnd{TokensBefore: before, Error: compactionError(ctx, err)})
			return err
		}
		s, err := a.summarize(ctx, prov, model, toSummarize, cv.Aside)
		if err != nil {
			a.emit(events.CompactionEnd{TokensBefore: before, TokensAfter: before, Error: compactionError(ctx, err)})
			return err
		}
		summary = s
	}
	e, err := sess.Append(session.Entry{
		Type:         session.TypeCompaction,
		Summary:      summary,
		FirstKept:    cv.EntryIDs[cut],
		TokensBefore: before,
	})
	if err != nil {
		return err
	}
	// The kept turns now follow a summary, so the prefix changed anyway:
	// pick up edits to AGENTS.md and the other files.
	a.mu.Lock()
	a.prompts = nil
	a.mu.Unlock()
	ncv := sess.BuildContext()
	after := a.EstimateContext(ncv)
	a.emit(events.CompactionEnd{EntryID: e.ID, TokensBefore: before, TokensAfter: after})
	a.emitUsage(ncv, provider.Usage{})
	return nil
}

// compactionError is the error text for events.CompactionEnd: "cancelled"
// when ctx was cancelled.
func compactionError(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
	return err.Error()
}

// summarize asks for the summary at the end of the conversation (so the
// provider's prompt cache applies), falling back to a plain transcript if
// the model calls a tool, returns nothing, or the context overflows.
func (a *Agent) summarize(ctx context.Context, prov provider.Provider, model config.Model, msgs []provider.Message, aside bool) (string, error) {
	instructions := compact.Instructions(a.paths)
	req, err := a.requestFor(msgs, aside)
	if err != nil {
		return "", err
	}
	s, usage, err := compact.SummarizeInContext(ctx, prov, model, req, instructions)
	a.addCost(usage)
	if err == nil || ctx.Err() != nil {
		return s, err
	}
	if !errors.Is(err, compact.ErrNotASummary) && provider.KindOf(err) != provider.ErrContextOverflow {
		return "", err
	}
	a.emit(events.Notice{Level: "info", Text: "compaction: " + err.Error() + "; retrying with a transcript"})
	s, usage, err = compact.Summarize(ctx, prov, model, msgs, instructions)
	a.addCost(usage)
	return s, err
}

// EstimateContext estimates the tokens the context will use: the last
// reported usage plus a rough estimate for newer messages.
func (a *Agent) EstimateContext(cv session.Context) int {
	total, _ := a.estimateContext(cv)
	return total
}

// droppedThinking reports whether m has thinking that later requests leave
// out.
func droppedThinking(m provider.Message) bool {
	return slices.ContainsFunc(m.Content, func(b provider.Block) bool {
		return b.Type == provider.BlockThinking && !b.Replayed()
	})
}

// estimateContext returns the EstimateContext total and the part of it
// counted from characters rather than reported by the provider.
func (a *Agent) estimateContext(cv session.Context) (total, estimated int) {
	sess := a.Session()
	var compactionTS time.Time
	if cv.Compaction != nil {
		compactionTS = cv.Compaction.TS
	}
	for i := len(cv.Messages) - 1; i >= 0; i-- {
		m := cv.Messages[i]
		if m.Role != provider.RoleAssistant || m.Meta.Usage == nil || m.Meta.Usage.Total() == 0 {
			continue
		}
		if cv.EntryIDs[i] == "" {
			continue
		}
		e, ok := sess.Get(cv.EntryIDs[i])
		if !ok || e.TS.Before(compactionTS) {
			break
		}
		for _, later := range cv.Messages[i+1:] {
			estimated += later.EstimateTokens()
		}
		if !droppedThinking(m) {
			return m.Meta.Usage.Total() + estimated, estimated
		}
		// The response's output tokens include thinking that is not sent
		// again (with a thinking model, often most of them): count the
		// rest of the response by estimate instead.
		estimated += m.EstimateTokens()
		return m.Meta.Usage.InputTokens + estimated, estimated
	}
	estimated = 1500 // system prompt and tool definitions, roughly
	for _, m := range cv.Messages {
		estimated += m.EstimateTokens()
	}
	return estimated, estimated
}

func (a *Agent) emitUsage(cv session.Context, u provider.Usage) {
	model := a.Model()
	a.emit(events.Usage{
		Usage:         u,
		ContextTokens: a.EstimateContext(cv),
		ContextWindow: model.ContextWindow,
		SessionCost:   a.Cost(),
		SessionCache:  a.CacheStats(),
	})
}

func (a *Agent) addCost(u provider.Usage) {
	c := cost(a.Model(), u)
	a.mu.Lock()
	a.cost += c
	a.cache.Add(u)
	a.turn.Cost += c
	a.turn.Usage.InputTokens += u.InputTokens
	a.turn.Usage.OutputTokens += u.OutputTokens
	a.turn.Usage.CacheReadTokens += u.CacheReadTokens
	a.turn.Usage.CacheWriteTokens += u.CacheWriteTokens
	a.mu.Unlock()
}

// LastError returns the error that ended the last turn (nil if it
// finished, or while a turn runs).
func (a *Agent) LastError() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return nil
	}
	return a.lastErr
}

// LastTurn returns the statistics of the current or last turn.
func (a *Agent) LastTurn() TurnStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.turn
}

func cost(m config.Model, u provider.Usage) float64 {
	if m.Pricing == nil {
		return 0
	}
	p := m.Pricing
	uncached := u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens
	if uncached < 0 {
		uncached = 0
	}
	return (float64(uncached)*p.Input +
		float64(u.CacheReadTokens)*p.CacheRead +
		float64(u.CacheWriteTokens)*p.CacheWrite +
		float64(u.OutputTokens)*p.Output) / 1e6
}

// sessionCost sums the cost of all assistant messages in the session.
func (a *Agent) sessionCost() float64 {
	total := 0.0
	cfg := a.Config()
	for _, e := range a.Session().Entries() {
		if e.Type != session.TypeMessage || e.Message == nil || e.Message.Meta.Usage == nil {
			continue
		}
		m, err := cfg.ResolveModel(e.Message.Meta.Model)
		if err != nil {
			continue
		}
		total += cost(m, *e.Message.Meta.Usage)
	}
	return total
}

// ContextReport describes what is sent to the model, for /context.
type ContextReport struct {
	Parts         []prompt.Part
	ToolTokens    int
	MessageTokens int
	Messages      int
	Total         int
	Window        int
	Compacted     bool
}

// ContextReport builds a report of the current context.
func (a *Agent) ContextReport() (ContextReport, error) {
	cv := a.Session().BuildContext()
	ts := a.activeTools(cv.Aside)
	specs := make([]provider.ToolSpec, len(ts))
	toolTokens := 0
	for i, t := range ts {
		specs[i] = t.Spec()
		toolTokens += prompt.EstimateTokens(specs[i].Name + specs[i].Description + string(specs[i].Parameters))
	}
	sys, err := a.systemPrompt(specs, cv.Aside)
	if err != nil {
		return ContextReport{}, err
	}
	r := ContextReport{Parts: sys.Parts, ToolTokens: toolTokens, Messages: len(cv.Messages), Window: a.Model().ContextWindow, Compacted: cv.Compaction != nil}
	for _, m := range cv.Messages {
		r.MessageTokens += m.EstimateTokens()
	}
	for _, p := range sys.Parts {
		r.Total += p.Tokens
	}
	r.Total += r.ToolTokens + r.MessageTokens
	return r, nil
}

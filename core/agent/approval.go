package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/tools"
)

// Approval policies for Options.Approval: whether a tool call that the
// configured mode asks about is asked, run or declined.
const (
	// ApprovalAsk asks the Approver (the TUI and GUI).
	ApprovalAsk = ""
	// ApprovalAllow runs every call without asking (headless, by default).
	ApprovalAllow = "allow"
	// ApprovalDeny declines every call that would ask (rho -p --approval
	// deny).
	ApprovalDeny = "deny"
)

// Approver asks the user whether a tool call may run. It may block until
// the user answers or ctx ends.
type Approver interface {
	Approve(ctx context.Context, req events.ApprovalRequest) (events.ApprovalAnswer, error)
}

// SetApprover sets who answers approval requests. Without one, calls that
// need approval are declined.
func (a *Agent) SetApprover(ap Approver) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.approver = ap
}

// approval is the outcome of checking one call.
type approval struct {
	// record is how the call was allowed or declined (events.ApprovedUser
	// and the others), or "" when approval is off.
	record string
	// declined, when set, is the result to give the model instead of
	// running the call.
	declined *tools.Result
}

// approve decides whether call, with its final arguments, may run, asking
// the user when the policy says so. aside calls are classed like any
// other.
func (a *Agent) approve(ctx context.Context, t tools.Tool, call provider.Block, args json.RawMessage, env *tools.Env) approval {
	a.mu.Lock()
	policy, approver := a.approvalPolicy, a.approver
	a.mu.Unlock()
	cfg := a.Config().Approval
	if cfg.Mode == config.ApprovalOff || cfg.Mode == "" || policy == ApprovalAllow {
		return approval{}
	}
	req := a.classify(t, call, args)
	switch {
	case !asks(cfg.Mode, req.Class):
		return approval{record: events.ApprovedPolicy}
	case req.Class == events.ClassOther && slices.Contains(cfg.AllowTools, req.Tool):
		return approval{record: events.ApprovedConfig}
	case a.granted(grantKey(req)):
		return approval{record: events.ApprovedSession}
	case policy == ApprovalDeny || approver == nil:
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.DeclinedHeadless})
		return approval{record: events.DeclinedHeadless, declined: declinedResult("Declined: this call needs the user's approval, and no one can answer here.")}
	}

	// One prompt at a time, even when calls run in parallel (strict mode
	// asks about reads too).
	a.approveMu.Lock()
	defer a.approveMu.Unlock()
	// A steering message while the prompt is open answers it (see Steer).
	actx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a.mu.Lock()
	a.cancelApproval = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.cancelApproval = nil
		a.mu.Unlock()
	}()
	if a.hasSteering() {
		cancel(errSteered)
	}
	if p, ok := t.(tools.Previewer); ok {
		// Show what an edit or write would change.
		if r := p.Preview(env, args); r.IsError {
			req.PreviewError = resultText(r)
		} else {
			req.Display = r.Display
		}
	}
	a.emit(req)
	ans, err := approver.Approve(actx, req)
	switch {
	case ctx.Err() != nil:
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.Declined})
		return approval{record: events.Declined, declined: declinedResult("Cancelled by " + events.CancelledBy(ctx) + ".")}
	case errors.Is(context.Cause(actx), errSteered):
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.Declined, Reason: "the user sent a message instead"})
		return approval{record: events.Declined, declined: declinedResult("Not run: the user sent a message instead of answering.")}
	case err != nil:
		// A prompt the user dismissed counts as no.
		ans = events.ApprovalAnswer{Answer: events.AnswerNo}
	}
	switch ans.Answer {
	case events.AnswerYes:
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.ApprovedUser})
		return approval{record: events.ApprovedUser}
	case events.AnswerSession:
		a.grant(grantKey(req))
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.ApprovedSession})
		return approval{record: events.ApprovedSession}
	case events.AnswerReason:
		reason := strings.TrimSpace(ans.Reason)
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.Declined, Reason: reason})
		text := "Declined by the user."
		if reason != "" {
			text = "Declined by the user: " + reason
		}
		return approval{record: events.Declined, declined: declinedResult(text)}
	default:
		a.emit(events.ApprovalEnd{ID: req.ID, Decision: events.Declined})
		a.mu.Lock()
		a.declined = true
		a.mu.Unlock()
		return approval{record: events.Declined, declined: declinedResult("Declined by the user, who ended the turn.")}
	}
}

// errSteered is the cause of an approval prompt closed by a steering
// message.
var errSteered = errors.New("the user sent a message")

// resultText joins the text blocks of a tool result.
func resultText(r tools.Result) string {
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

func declinedResult(text string) *tools.Result {
	return &tools.Result{Content: []provider.Block{provider.Text(text)}, IsError: true}
}

// asks reports whether mode asks before calls of class.
func asks(mode, class string) bool {
	switch class {
	case events.ClassRead, events.ClassEditInside:
		return mode == config.ApprovalStrict
	default:
		return mode == config.ApprovalAuto || mode == config.ApprovalStrict
	}
}

// grantKey is what a "yes for the session" covers: the class, or for
// extension tools the one tool.
func grantKey(req events.ApprovalRequest) string {
	if req.Class == events.ClassOther {
		return "tool:" + req.Tool
	}
	return req.Class
}

func (a *Agent) granted(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.grants[key]
}

func (a *Agent) grant(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.grants == nil {
		a.grants = map[string]bool{}
	}
	a.grants[key] = true
}

// declinedTurn reports whether the user declined a call and ended the
// turn, so the calls after it are skipped.
func (a *Agent) declinedTurn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.declined
}

// takeDeclined reports whether the user declined a call and ended the
// turn, and clears it.
func (a *Agent) takeDeclined() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.declined
	a.declined = false
	return d
}

// classify describes call for an approval request.
func (a *Agent) classify(t tools.Tool, call provider.Block, args json.RawMessage) events.ApprovalRequest {
	req := events.ApprovalRequest{ID: call.ID, Tool: call.Name, Args: args}
	var a2 struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	_ = json.Unmarshal(args, &a2)
	switch t.(type) {
	case tools.Bash:
		req.Class, req.Command = events.ClassBash, a2.Command
		return req
	case tools.Edit, tools.Write:
		req.Path = tools.ResolvePath(a.paths.Cwd, a2.Path)
		req.Class = events.ClassEditOutside
		if inside(a.paths.ProjectRoot, req.Path) {
			req.Class = events.ClassEditInside
		}
		return req
	}
	if t.ReadOnly() {
		req.Class = events.ClassRead
		if a2.Path != "" {
			req.Path = tools.ResolvePath(a.paths.Cwd, a2.Path)
		}
		return req
	}
	req.Class = events.ClassOther
	return req
}

// inside reports whether path is in root, after resolving symbolic links,
// so a link inside the project that points elsewhere counts as outside. A
// path that does not exist yet is judged by its nearest existing parent.
func inside(root, path string) bool {
	if root == "" {
		return false
	}
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		r = root
	}
	rel, err := filepath.Rel(r, resolveExisting(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveExisting resolves the symbolic links of the longest existing part
// of path and appends the rest.
func resolveExisting(path string) string {
	rest := ""
	p := path
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
		if _, err := os.Lstat(p); err != nil && !os.IsNotExist(err) {
			return path
		}
	}
}

package turn

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)

var (
	ErrSessionID     = errors.New("turn: empty session ID")
	ErrNoRunExecutor = errors.New("turn: no run executor")
)

// RunExecutor executes one normalized turn without knowing its surface.
//
// started, when non-nil, must be called with the run's ID as soon as that ID
// exists and before the agent runs. The run ID is assigned by whatever the
// executor persists into, not by Submit: an executor backed by the run store
// only learns it once the row is created. Submit needs it before it publishes
// anything, because every event it emits is keyed by run ID and a consumer
// that saw turn_started under one ID and turn_completed under another would
// treat them as two different runs.
type RunExecutor interface {
	Run(ctx context.Context, req TurnRequest, started func(runID string)) (*agent.Result, error)
}

// ForegroundLocker serializes foreground turns for one session.
type ForegroundLocker interface {
	Lock(context.Context, string) (func(), error)
}

// ApprovalGate reports an unresolved approval for a session.
type ApprovalGate interface {
	Pending(context.Context, string) (*ToolApprovalRequest, error)
}

// WaitingError reports an executor transition to approval wait.
//
// Cause keeps whatever the executor actually raised. An executor translating
// its own gate error into this one would otherwise destroy the execution state
// a surface needs to resume past the gate — the session snapshot in
// tool.RequiresActionError above all, which Request deliberately does not
// carry because Request is what surfaces render, not how a run resumes.
// Preserving it means errors.As still reaches the original.
type WaitingError struct {
	Request *ToolApprovalRequest
	// Resume is the execution state the surface needs to continue past the
	// gate. The executor fills it in, since only it has the snapshot.
	Resume *ApprovalResumeState
	Cause  error
}

func (e *WaitingError) Error() string { return "turn: waiting for approval" }

func (e *WaitingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Submit runs the canonical normal-turn path.
func (s *Service) Submit(ctx context.Context, req TurnRequest, sink EventSink) (TurnOutcome, error) {
	if req.SessionID == "" {
		return TurnOutcome{Status: TurnFailed, Error: ErrSessionID}, ErrSessionID
	}
	if s == nil || s.runner == nil {
		return TurnOutcome{SessionID: req.SessionID, Status: TurnFailed, Error: ErrNoRunExecutor}, ErrNoRunExecutor
	}
	// The configuration sync runs before anything else the turn does — no
	// queueing, no approval read, no run (plan 187): a turn that cannot adopt
	// the current configuration does not start, and the error goes back to
	// whoever submitted it.
	if s.configSync != nil {
		if err := s.configSync(ctx); err != nil {
			return TurnOutcome{SessionID: req.SessionID, Status: TurnFailed, Error: err}, err
		}
	}
	if s.approval != nil {
		pending, err := s.approval.Pending(ctx, req.SessionID)
		if err != nil {
			return TurnOutcome{SessionID: req.SessionID, Status: TurnFailed, Error: err}, err
		}
		if pending != nil {
			out := TurnOutcome{SessionID: req.SessionID, RunID: pending.RunID, Status: TurnWaitingApproval, Approval: pending}
			s.publish(ctx, sink, event.RunEvent{RunID: out.RunID, SessionID: req.SessionID, Type: event.RunEventApprovalReq})
			return out, nil
		}
	}
	// Any turn reaching the session supersedes a continuation still waiting
	// on a usage limit: the conversation has moved on without it.
	s.autoContinue.turnStarting(ctx, req.SessionID)
	s.suggestions.turnStarting(ctx, req)
	unlock := func() {}
	if s.locker != nil {
		var err error
		unlock, err = s.locker.Lock(ctx, req.SessionID)
		if err != nil {
			return TurnOutcome{SessionID: req.SessionID, Status: TurnFailed, Error: err}, err
		}
	}
	defer unlock()

	// Batch admission. A conversation that is a task execution starts the
	// execution's turn here, under the session lock, so two entries racing for
	// it end with exactly one running; the store repeats the transition inside
	// its own transaction, so a competing process still loses cleanly. The
	// preview is read-only, so a refusal leaves the execution exactly as it
	// was — still pending, still ready for the turn that retries properly.
	batchTurn := false
	// The execution this turn admitted, carried to the frame that announces it
	// running: the store's own post-transition row, not the preview's.
	var batchAdmission BatchAdmission
	if s.batchTasks != nil {
		admission, err := s.admitBatchTurn(ctx, req)
		if err != nil {
			return TurnOutcome{SessionID: req.SessionID, Status: TurnFailed, Error: err}, err
		}
		if admission.Kind != "" {
			batchTurn = true
			batchAdmission = admission
			// Nobody is watching a batch turn: a usage limit ends it for good,
			// and no continuation timer ever follows it.
			req.Unattended = true
			// A turn that carried nothing of its own runs on what the engine
			// admitted — the task's fixed input for a new execution, the
			// continue prompt for a stopped one. A turn that prepared inputs
			// keeps them: its attachments are already in its parts.
			if strings.TrimSpace(req.UserText) == "" && (req.BatchInput == nil || !req.BatchInput.HasAttachments) {
				req.UserText = admission.Input
				req.RawInput = admission.Input
			}
		}
	}
	runID := req.ExistingRunID
	// endBatch settles the execution this turn ran, whatever way it ends. It
	// runs on a context that outlives the turn's cancellation: a cancelled
	// execution still has to be recorded as stopped, still has its outputs
	// collected, and still reaches whoever waits for its end.
	endBatch := func(status, code string, cause error) {
		if !batchTurn {
			return
		}
		s.endBatchExecution(context.WithoutCancel(ctx), req, runID, status, code, cause)
	}
	startedAt := time.Now()
	// turn_started is published from inside the executor's callback rather than
	// before the call, so it carries the run ID the executor actually persisted
	// under. An executor that failed before it created a run reports none, and
	// the turn has none: an invented ID would name a run no store holds, which
	// every reference to it — an event, a transcript row — is refused for.
	var announced bool
	announce := func(id string) {
		if announced {
			return
		}
		announced = true
		if id = strings.TrimSpace(id); id != "" {
			runID = id
		}
		s.publish(ctx, sink, event.RunEvent{RunID: runID, SessionID: req.SessionID, Type: event.RunEventTurnStarted})
		// The turn's own record, in the log both surfaces read. Identity comes
		// from the request rather than the context's scope: the terminal's
		// contexts carry one, the gateway's detached turns do not, and an
		// explicit attribute wins over the scope either way, so every surface's
		// records land with the same shape. A start the executor announced
		// without a run (its early failure, below) still records, without a run
		// attribute naming a run no store holds. The input previewed is what
		// the person sent: the raw command for a slash turn, the plain message
		// itself when there is no separate raw form.
		input := req.RawInput
		if input == "" {
			input = req.UserText
		}
		startedAttrs := []slog.Attr{
			slog.String("session", req.SessionID),
			slog.String("channel", string(req.Origin.Surface)),
			slog.Int("input_bytes", len(input)),
			slog.String("preview", llm.TruncateBytes(input, 512, "...")),
		}
		if id := strings.TrimSpace(runID); id != "" {
			startedAttrs = append(startedAttrs, slog.String("run", id))
		}
		telemetry.Emit(ctx, slog.LevelInfo, "turn", "turn started", startedAttrs...)
		// The execution's own state moves with the turn that made it: the
		// engine committed the transition before the run existed, and the run
		// now names the execution it belongs to. A turn that never got a run
		// has nothing running to tell the pages, and its ending follows
		// immediately from the epilogue.
		if batchTurn && runID != "" {
			s.publishBatchExecution(ctx, runID, event.BatchExecutionPayload{
				TaskID:    batchAdmission.Task.ID,
				SessionID: req.SessionID,
				Seq:       batchAdmission.Execution.Seq,
				Status:    state.TaskStatusRunning,
				StartedAt: batchAdmission.Execution.StartedAt,
			})
		}
	}
	// The turn's first output, measured once per run: the moment the model
	// began answering this turn. The sink only fires for the foreground
	// response — an internal call (compaction, a goal evaluator) is muted through
	// WithMutedForegroundStream and never reaches this wrapper — so the wait is
	// the user's, not the plumbing's. A turn with no streaming sink is not
	// measured: there is no first output to observe.
	if store := s.firstTokens; store != nil {
		if sink := llm.StreamSinkFrom(ctx); sink != nil {
			wrapped := *sink
			original := sink.OnResponseStarted
			var once sync.Once
			wrapped.OnResponseStarted = func() {
				if original != nil {
					original()
				}
				once.Do(func() {
					wait := time.Since(startedAt)
					id := strings.TrimSpace(runID)
					if id != "" {
						_ = store.StampRunFirstToken(context.WithoutCancel(ctx), id, wait)
					}
					if req.OnFirstToken != nil {
						req.OnFirstToken(id, wait)
					}
				})
			}
			ctx = llm.WithStreamSink(ctx, &wrapped)
		}
	}
	result, err := s.runner.Run(ctx, req, announce)
	// An executor that failed before it ever had a run ID still owes the
	// caller a turn_started, so the event stream stays well-formed.
	announce("")
	out := TurnOutcome{SessionID: req.SessionID, RunID: runID, Duration: time.Since(startedAt)}
	if result != nil && result.LastResponseUsage != nil {
		out.Usage = *result.LastResponseUsage
	}
	var waiting *WaitingError
	switch {
	case errors.As(err, &waiting):
		s.autoContinue.turnEnded(ctx, req, runID, nil)
		// A batch turn must never park on an approval: its tools are all
		// pre-approved (plan 150). Reaching this branch means that policy is
		// not in force, so the execution is failed with the reason rather than
		// left running with nobody to answer the gate.
		endBatch(state.TaskStatusFailed, "approval_required", err)
		out.Status = TurnWaitingApproval
		out.Approval = waiting.Request
		out.Resume = waiting.Resume
		s.publish(ctx, sink, event.RunEvent{RunID: runID, SessionID: req.SessionID, Type: event.RunEventApprovalReq})
		telemetry.Emit(ctx, slog.LevelInfo, "turn", "turn awaiting approval",
			slog.String("session", req.SessionID), slog.String("run", runID),
			slog.String("channel", string(req.Origin.Surface)),
			slog.String("action_id", waiting.Request.ActionID))
		return out, nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.autoContinue.turnEnded(ctx, req, runID, nil)
		endBatch(state.TaskStatusStopped, "", err)
		out.Status = TurnCancelled
		out.Error = err
		// The turn's own writes are its deliverables even when the model
		// presented none (deliverables.go), and every surface's closing frame
		// reads the rows when this returns: settle them before the terminal
		// event goes out, and let the turn's own cancellation through — the
		// files already landed. A stopped turn tops up no earlier version:
		// its own rows are never drawn either (owner 2026-11-23).
		if pt, root := s.deliverableScope(ctx, req.SessionID); root != "" {
			s.collectTurnDeliverables(ctx, req.SessionID, runID, pt, root, false)
		}
		s.publish(ctx, sink, event.RunEvent{RunID: runID, SessionID: req.SessionID, Type: event.RunEventTurnCancelled})
		telemetry.Emit(ctx, slog.LevelInfo, "turn", "turn cancelled",
			slog.String("session", req.SessionID), slog.String("run", runID),
			slog.String("channel", string(req.Origin.Surface)),
			slog.String("elapsed", time.Since(startedAt).String()))
		return out, err
	case err != nil:
		out.Status = TurnFailed
		out.Error = err
		endBatch(state.TaskStatusFailed, "", err)
		// A failed turn still wrote what it wrote, and its error frame lists the
		// turn's deliverables: settle before the event goes out. It tops up
		// no earlier version — its own rows are never drawn either.
		if pt, root := s.deliverableScope(ctx, req.SessionID); root != "" {
			s.collectTurnDeliverables(ctx, req.SessionID, runID, pt, root, false)
		}
		s.publish(ctx, sink, event.RunEvent{RunID: runID, SessionID: req.SessionID, Type: event.RunEventTurnError})
		telemetry.Emit(ctx, slog.LevelError, "turn", "turn failed",
			slog.String("session", req.SessionID), slog.String("run", runID),
			slog.String("channel", string(req.Origin.Surface)),
			slog.String("elapsed", time.Since(startedAt).String()),
			slog.Any("err", err))
		// A turn stopped by a spent usage allowance is continued by the
		// runtime once the allowance returns. It is decided here, below every
		// surface, so the terminal and the web schedule, show and cancel the
		// same continuation.
		s.autoContinue.turnEnded(ctx, req, runID, err)
		s.suggestions.turnEnded(ctx, req, runID)
		// A refusal that names a paid twin is not a wait but a choice, and the
		// same branch is where the reader's answer reaches every surface.
		s.offerPaidTier(ctx, req, runID, err)
		return out, err
	default:
		s.autoContinue.turnEnded(ctx, req, runID, nil)
		s.suggestions.turnEnded(ctx, req, runID)
		endBatch(state.TaskStatusCompleted, "", nil)
		out.Status = TurnCompleted
		out.Result = result
		// The completed frame is where a coding turn's list comes from: settle
		// the turn's writes before the event that carries it goes out. This is
		// also the one ending that tops up the versions the stopped turns
		// before it left unshown (owner 2026-12-05).
		if pt, root := s.deliverableScope(ctx, req.SessionID); root != "" {
			s.collectTurnDeliverables(ctx, req.SessionID, runID, pt, root, true)
		}
		s.publish(ctx, sink, event.RunEvent{RunID: runID, SessionID: req.SessionID, Type: event.RunEventTurnCompleted})
		// The answer's size and preview come from the result the run produced
		// (its text parts, nil-safe); a run that said nothing omits both rather
		// than record an empty answer.
		answer := result.TextContent()
		completedAttrs := []slog.Attr{
			slog.String("session", req.SessionID), slog.String("run", runID),
			slog.String("channel", string(req.Origin.Surface)),
			slog.String("elapsed", time.Since(startedAt).String()),
		}
		if answer != "" {
			completedAttrs = append(completedAttrs,
				slog.Int("assistant_bytes", len(answer)),
				slog.String("preview", llm.TruncateBytes(answer, 512, "...")))
		}
		telemetry.Emit(ctx, slog.LevelInfo, "turn", "turn completed", completedAttrs...)
		return out, nil
	}
}

func (s *Service) publish(ctx context.Context, sink EventSink, evt event.RunEvent) {
	if sink != nil {
		_ = sink.Publish(ctx, evt)
	}
}

// Auto-continue: a session stopped by a spent usage allowance resumes by itself
// once the allowance returns.

// AutoContinuePrompt is the user turn the runtime submits when the wait ends.
//
// It is a real turn in the transcript rather than a silent retry of the failed
// request: the failure already persisted whatever the stopped turn produced,
// and a turn of its own is what the reader sees start, what a resume replays,
// and what tells the model why the conversation picks up without a new
// request. It is a constant, provider-neutral and byte-stable, like every other
// runtime text that reaches the model.
const AutoContinuePrompt = "The previous response was interrupted by a usage limit that has since reset. Continue from where you left off."

// Reasons a pending continuation ends without firing, carried on
// auto_continue_cancelled.
const (
	// AutoContinueCancelledByUser is an explicit cancel: Esc, typing into the
	// composer, or the web's cancel control.
	AutoContinueCancelledByUser = "user"
	// AutoContinueSuperseded is a new turn reaching the session first. The
	// conversation has moved on, so continuing the old one would be wrong.
	AutoContinueSuperseded = "superseded"
	// AutoContinueUnavailable is a surface that could not start the turn when
	// the wait ended — it was closed, or it had switched to another session.
	AutoContinueUnavailable = "unavailable"
)

const (
	// defaultAutoContinueGrace is how long after the provider's stated reset
	// the continuation is sent. A clock a few seconds ahead of the provider's
	// would otherwise spend the continuation on a request refused again.
	defaultAutoContinueGrace = 5 * time.Second
	// defaultAutoContinueMinDelay floors the wait. A reset already in the past
	// — a stale stamp, a misread zone — must not turn into a request loop.
	defaultAutoContinueMinDelay = 10 * time.Second
	// defaultAutoContinueMaxAttempts caps continuations in a row that keep
	// being refused. Past it the provider's reset times are not to be trusted,
	// and the error on screen is left for the person to act on.
	defaultAutoContinueMaxAttempts = 5
	// autoContinueCheckInterval bounds each timer slice. The wait is checked
	// against the wall clock rather than trusted to one long timer, whose
	// monotonic clock stops while a laptop sleeps: a machine that wakes after
	// the reset continues within this interval instead of hours late.
	autoContinueCheckInterval = 30 * time.Second
)

// ErrAutoContinueUnavailable is what a surface returns when the wait ended but
// it cannot run the continuation; the engine reports it as a cancellation.
var ErrAutoContinueUnavailable = errors.New("turn: auto-continue unavailable")

// AutoContinuePlan is one scheduled continuation: which session stopped, why,
// and when it picks up again.
type AutoContinuePlan struct {
	// SessionID is the conversation the turn belongs to: what the lifecycle
	// events are filed under and what a surface routes by. It is the
	// conversation's session id even for a subagent's continuation.
	SessionID string
	// RunID is the run the usage limit stopped. The lifecycle events are
	// filed under it, since the continuation's own run does not exist yet.
	RunID  string
	Origin Origin
	// AgentKey and WorkerSessionID identify the subagent this continuation
	// belongs to, and are empty for the conversation's own continuation.
	// AgentKey is the subagent's roster key: it rides on the events so a
	// surface draws the notice in that subagent's view. WorkerSessionID is
	// the subagent's own session, the plan's key.
	AgentKey        string
	WorkerSessionID string
	// Code is the llm explanation code of the failure.
	Code string
	Plan string
	// ResetAt is the provider's stated reset; ContinueAt is when the
	// continuation is submitted, a grace period after it.
	ResetAt    time.Time
	ContinueAt time.Time
	// Attempt counts the continuations in a row this one would be, from 1.
	Attempt int
}

// key is the identity of one continuation: the worker session for a subagent,
// the conversation session for a primary turn. Two subagents of one
// conversation and the conversation itself each have their own.
func (p AutoContinuePlan) key() string {
	if k := strings.TrimSpace(p.AgentKey); k != "" {
		return strings.TrimSpace(p.WorkerSessionID)
	}
	return strings.TrimSpace(p.SessionID)
}

// Payload is the plan as the auto_continue_scheduled event carries it. The
// gateway also sends it when a client binds, so a page opened mid-wait shows
// the same notice a page that saw the event does.
func (p AutoContinuePlan) Payload() event.AutoContinueScheduledPayload {
	out := event.AutoContinueScheduledPayload{
		ContinueAt: p.ContinueAt.UTC().Format(time.RFC3339),
		Code:       p.Code,
		Plan:       p.Plan,
		Attempt:    p.Attempt,
		AgentID:    strings.TrimSpace(p.AgentKey),
	}
	if !p.ResetAt.IsZero() {
		out.ResetAt = p.ResetAt.UTC().Format(time.RFC3339)
	}
	return out
}

// AutoContinueFunc is a surface's port for running the continuation. It is
// called once the wait ends, off any caller's goroutine, with the prompt to
// submit. The surface runs the turn the way it runs any other — the terminal
// through its own event loop so the turn renders, the gateway as a detached
// run whose events reach every page watching the session — and returns
// ErrAutoContinueUnavailable (or any error) when it cannot.
type AutoContinueFunc func(ctx context.Context, plan AutoContinuePlan, prompt string) error

// AutoContinueConfig installs auto-continue on a Service.
type AutoContinueConfig struct {
	// Continue runs the continuation. Nil disables auto-continue.
	Continue AutoContinueFunc
	// Events receives the auto_continue_* lifecycle. A continuation is armed
	// and fired outside any Submit call, so it cannot use Submit's sink.
	Events EventSink
	// Surfaces limits auto-continue to turns from these surfaces; empty means
	// every surface. A surface with no one to cancel the wait — a channel
	// integration — should not be listed.
	Surfaces []Surface

	// Overridable in tests.
	grace       time.Duration
	minDelay    time.Duration
	maxAttempts int
	now         func() time.Time
	afterFunc   func(time.Duration, func()) func() bool
}

// WithAutoContinue arms a continuation whenever a turn from a listed surface
// fails because a usage allowance is spent and the provider said when it
// returns.
func WithAutoContinue(cfg AutoContinueConfig) Option {
	return func(s *Service) {
		if s == nil || cfg.Continue == nil {
			return
		}
		s.autoContinue = newAutoContinuer(cfg)
	}
}

// SetAutoContinue installs auto-continue after construction, for a surface
// whose continuation port closes over the surface itself (see SetRunExecutor).
func (s *Service) SetAutoContinue(cfg AutoContinueConfig) {
	if s == nil || cfg.Continue == nil {
		return
	}
	s.autoContinue = newAutoContinuer(cfg)
}

// PendingAutoContinue reports the continuation waiting for a plan key — a
// conversation's own session id, or a subagent's worker session id — if any.
func (s *Service) PendingAutoContinue(key string) (AutoContinuePlan, bool) {
	if s == nil || s.autoContinue == nil {
		return AutoContinuePlan{}, false
	}
	return s.autoContinue.pendingPlan(strings.TrimSpace(key))
}

// PendingAutoContinuePlans returns every continuation waiting in a
// conversation: the conversation's own first, then each of its subagents', so
// a surface binding to the conversation can show each wait in the view it
// belongs to.
func (s *Service) PendingAutoContinuePlans(sessionID string) []AutoContinuePlan {
	if s == nil || s.autoContinue == nil {
		return nil
	}
	return s.autoContinue.pendingPlans(strings.TrimSpace(sessionID))
}

// CancelAutoContinue stops a plan key's pending continuation and reports
// whether there was one. key is a conversation's own session id, or a
// subagent's worker session id; reason is one of the AutoContinue* reasons.
func (s *Service) CancelAutoContinue(ctx context.Context, key, reason string) bool {
	if s == nil || s.autoContinue == nil {
		return false
	}
	return s.autoContinue.cancel(ctx, strings.TrimSpace(key), reason)
}

// CancelAutoContinueForAgent stops the continuation waiting for one subagent of
// a conversation, named by its roster key. The scheduler holds the plan, which
// names the subagent's worker session, so a surface cancels by the key it has
// without resolving the worker session id itself.
func (s *Service) CancelAutoContinueForAgent(ctx context.Context, sessionID, agentKey, reason string) bool {
	if s == nil || s.autoContinue == nil {
		return false
	}
	return s.autoContinue.cancelAgent(ctx, strings.TrimSpace(sessionID), strings.TrimSpace(agentKey), reason)
}

// SubagentExecutionEnd reports one finished execution of a subagent to the
// scheduler. The scheduler decides from Err whether that execution stopped on
// a usage limit and, if so, arms the subagent's own continuation — by the same
// rules a primary turn is armed by.
type SubagentExecutionEnd struct {
	// ConversationSessionID is the conversation the subagent belongs to: the
	// session the continuation's lifecycle events are filed under and the
	// surface routes by.
	ConversationSessionID string
	// WorkerSessionID is the subagent's own session, which keys its
	// continuation.
	WorkerSessionID string
	// AgentKey is the subagent's roster key, carried on the events so the
	// surface draws the notice in that subagent's view.
	AgentKey string
	// RunID is the run the usage limit stopped.
	RunID string
	// Origin is the surface the subagent's conversation belongs to.
	Origin Origin
	// Err is how the execution ended; nil when it succeeded.
	Err error
	// AwaitedByDispatcher is true when a blocking call of the dispatching
	// agent was waiting for this execution (subagent_run, subagent_fanout,
	// subagent_continue). That agent receives the failure and owns the
	// continuation, so the scheduler arms none for the subagent itself.
	AwaitedByDispatcher bool
}

// SubagentExecutionStarting supersedes a subagent's pending continuation: a
// new execution reaching it — the user's message, the model's
// subagent_continue — moves its conversation on.
func (s *Service) SubagentExecutionStarting(ctx context.Context, workerSessionID string) {
	if s == nil || s.autoContinue == nil {
		return
	}
	s.autoContinue.subagentExecutionStarting(ctx, strings.TrimSpace(workerSessionID))
}

// SubagentExecutionEnded arms a subagent's continuation when its execution
// stopped on a usage limit with a known reset, by the same rules a primary
// turn is armed by, and otherwise closes the subagent's run of continuations —
// except for an execution its dispatching agent awaited, whose failure that
// agent continues.
func (s *Service) SubagentExecutionEnded(ctx context.Context, end SubagentExecutionEnd) {
	if s == nil || s.autoContinue == nil {
		return
	}
	s.autoContinue.subagentExecutionEnded(ctx, end)
}

// StopAutoContinue drops every pending continuation without firing it. A
// process that is shutting down calls it so no timer outlives the runtime it
// would submit into.
func (s *Service) StopAutoContinue() {
	if s == nil || s.autoContinue == nil {
		return
	}
	s.autoContinue.stop()
}

type autoContinuer struct {
	cfg AutoContinueConfig

	mu      sync.Mutex
	pending map[string]*pendingContinuation
	// fired counts, per session, the continuations fired since a turn last
	// ended in anything but a usage limit. It is what makes Attempt count
	// continuations in a row, and what stops a provider whose reset times are
	// wrong from being asked forever.
	fired  map[string]int
	seq    uint64
	closed bool
}

type pendingContinuation struct {
	plan  AutoContinuePlan
	id    uint64
	timer func() bool
}

func newAutoContinuer(cfg AutoContinueConfig) *autoContinuer {
	if cfg.grace <= 0 {
		cfg.grace = defaultAutoContinueGrace
	}
	if cfg.minDelay <= 0 {
		cfg.minDelay = defaultAutoContinueMinDelay
	}
	if cfg.maxAttempts <= 0 {
		cfg.maxAttempts = defaultAutoContinueMaxAttempts
	}
	if cfg.now == nil {
		// Round(0) strips the monotonic reading, so every comparison below is
		// against the wall clock the provider's reset time is written on.
		cfg.now = func() time.Time { return time.Now().Round(0) }
	}
	if cfg.afterFunc == nil {
		cfg.afterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	return &autoContinuer{
		cfg:     cfg,
		pending: map[string]*pendingContinuation{},
		fired:   map[string]int{},
	}
}

func (a *autoContinuer) accepts(origin Origin) bool {
	if len(a.cfg.Surfaces) == 0 {
		return true
	}
	for _, surface := range a.cfg.Surfaces {
		if surface == origin.Surface {
			return true
		}
	}
	return false
}

// turnStarting is called as a turn is submitted. A pending continuation is
// superseded by any turn that is not the continuation itself: the person moved
// the conversation on, so it must not resume where the failed turn stopped.
// The continuation's own turn finds nothing pending — firing removed it.
func (a *autoContinuer) turnStarting(ctx context.Context, sessionID string) {
	if a == nil {
		return
	}
	if a.cancel(ctx, sessionID, AutoContinueSuperseded) {
		a.mu.Lock()
		delete(a.fired, sessionID)
		a.mu.Unlock()
	}
}

// turnEnded arms a continuation when err is a usage limit with a known reset,
// and otherwise closes the session's run of continuations.
func (a *autoContinuer) turnEnded(ctx context.Context, req TurnRequest, runID string, err error) {
	if a == nil {
		return
	}
	plan, ok := a.planFor(req, runID, err)
	if !ok {
		a.closeRun(strings.TrimSpace(req.SessionID))
		return
	}
	a.arm(ctx, plan.key(), plan)
}

// subagentExecutionStarting supersedes a subagent's pending continuation: a
// new execution reaching it moves its conversation on.
func (a *autoContinuer) subagentExecutionStarting(ctx context.Context, workerSessionID string) {
	if a == nil {
		return
	}
	if a.cancel(ctx, workerSessionID, AutoContinueSuperseded) {
		a.closeRun(workerSessionID)
	}
}

// subagentExecutionEnded arms a subagent's continuation when its execution
// stopped on a usage limit with a known reset, and otherwise closes the
// subagent's run of continuations. A successful execution reaches the same
// closing path a primary turn's does: it is what makes Attempt count
// continuations in a row.
func (a *autoContinuer) subagentExecutionEnded(ctx context.Context, end SubagentExecutionEnd) {
	if a == nil {
		return
	}
	if end.AwaitedByDispatcher {
		// The agent that dispatched and awaited this execution was handed its
		// failure and continues the subagent itself; a continuation of the
		// subagent's own would resume it beside that one.
		a.closeRun(strings.TrimSpace(end.WorkerSessionID))
		return
	}
	plan, ok := a.continuationFor(strings.TrimSpace(end.ConversationSessionID), end.RunID, end.Origin, end.Err)
	if !ok {
		a.closeRun(strings.TrimSpace(end.WorkerSessionID))
		return
	}
	plan.AgentKey = strings.TrimSpace(end.AgentKey)
	plan.WorkerSessionID = strings.TrimSpace(end.WorkerSessionID)
	a.arm(ctx, plan.key(), plan)
}

// planFor decides whether a failed primary turn gets a continuation, and when.
func (a *autoContinuer) planFor(req TurnRequest, runID string, err error) (AutoContinuePlan, bool) {
	// An unattended turn's usage limit ends it for good: nobody is watching
	// to want it resumed, and the next trigger comes on schedule or by a
	// person. A child run is not this session's own turn either — this keeps
	// a primary Submit from adopting its subagent's run as its own. Both fall
	// through to the ordinary close below.
	if strings.TrimSpace(req.ParentRunID) != "" || req.Unattended {
		return AutoContinuePlan{}, false
	}
	return a.continuationFor(req.SessionID, runID, req.Origin, err)
}

// continuationFor decides whether a failure from origin earns a continuation
// and when. It is the single decision the primary turn path and the subagent
// path share, so a usage limit is read and timed identically for both.
func (a *autoContinuer) continuationFor(sessionID, runID string, origin Origin, err error) (AutoContinuePlan, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if err == nil || sessionID == "" || !a.accepts(origin) {
		return AutoContinuePlan{}, false
	}
	explanation, ok := llm.Explain(err)
	if !ok || explanation.ResetAt.IsZero() {
		return AutoContinuePlan{}, false
	}
	switch explanation.Code {
	case llm.ExplainRateLimitQuota, llm.ExplainRateLimitThrottle:
	default:
		return AutoContinuePlan{}, false
	}
	now := a.cfg.now()
	resetAt := explanation.ResetAt.Round(0)
	continueAt := resetAt.Add(a.cfg.grace)
	if floor := now.Add(a.cfg.minDelay); continueAt.Before(floor) {
		continueAt = floor
	}
	return AutoContinuePlan{
		SessionID:  sessionID,
		RunID:      strings.TrimSpace(runID),
		Origin:     origin,
		Code:       string(explanation.Code),
		Plan:       explanation.Plan,
		ResetAt:    resetAt,
		ContinueAt: continueAt,
	}, true
}

// arm schedules plan as key's pending continuation and publishes the
// lifecycle event. Attempt is one past the count key last fired, so a provider
// whose reset times are wrong is not asked forever.
func (a *autoContinuer) arm(ctx context.Context, key string, plan AutoContinuePlan) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	plan.Attempt = a.fired[key] + 1
	if plan.Attempt > a.cfg.maxAttempts {
		// Refused again right after every reset: stop here and start the
		// count afresh, so the next failure — necessarily a turn the person
		// sent — is armed as a first attempt.
		delete(a.fired, key)
		a.mu.Unlock()
		return
	}
	if prev := a.pending[key]; prev != nil && prev.timer != nil {
		prev.timer()
	}
	a.seq++
	entry := &pendingContinuation{plan: plan, id: a.seq}
	a.pending[key] = entry
	a.armLocked(entry)
	a.mu.Unlock()
	a.publish(ctx, plan, "scheduled", event.RunEventAutoContinueScheduled, plan.Payload())
}

// closeRun drops a key's run-of-continuations count without arming anything:
// an execution that ended without a usage limit is the boundary the count is
// measured since.
func (a *autoContinuer) closeRun(key string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	delete(a.fired, key)
	a.mu.Unlock()
}

// armLocked starts the next timer slice for entry. Caller holds a.mu.
func (a *autoContinuer) armLocked(entry *pendingContinuation) {
	wait := entry.plan.ContinueAt.Sub(a.cfg.now())
	if wait > autoContinueCheckInterval {
		wait = autoContinueCheckInterval
	}
	if wait < 0 {
		wait = 0
	}
	sessionID, id := entry.plan.key(), entry.id
	entry.timer = a.cfg.afterFunc(wait, func() { a.tick(sessionID, id) })
}

// tick runs when a timer slice ends: it re-arms while the wall clock is short
// of the continuation time, and fires once it is not.
func (a *autoContinuer) tick(key string, id uint64) {
	a.mu.Lock()
	entry := a.pending[key]
	if a.closed || entry == nil || entry.id != id {
		a.mu.Unlock()
		return
	}
	if a.cfg.now().Before(entry.plan.ContinueAt) {
		a.armLocked(entry)
		a.mu.Unlock()
		return
	}
	delete(a.pending, key)
	a.fired[key] = entry.plan.Attempt
	a.mu.Unlock()

	ctx := context.Background()
	plan := entry.plan
	if err := a.deliver(ctx, plan, AutoContinuePrompt); err != nil {
		a.mu.Lock()
		delete(a.fired, key)
		a.mu.Unlock()
	}
}

// deliver hands one continuation turn to the surface's own port and says so in
// the lifecycle. It is what the timer does when the wait ends, and what the
// paid-tier switch does when the reader takes the paid rate: one place, so both
// resends are the same turn.
func (a *autoContinuer) deliver(ctx context.Context, plan AutoContinuePlan, prompt string) error {
	if a == nil || a.cfg.Continue == nil {
		return ErrAutoContinueUnavailable
	}
	a.publish(ctx, plan, "started", event.RunEventAutoContinueStarted, event.AutoContinueStartedPayload{Attempt: plan.Attempt, Prompt: prompt, AgentID: plan.AgentKey})
	if err := a.cfg.Continue(ctx, plan, prompt); err != nil {
		payload := event.AutoContinueCancelledPayload{Reason: AutoContinueUnavailable, AgentID: plan.AgentKey}
		if !errors.Is(err, ErrAutoContinueUnavailable) {
			payload.Error = err.Error()
		}
		a.publish(ctx, plan, "cancelled", event.RunEventAutoContinueCancelled, payload)
		return err
	}
	return nil
}

func (a *autoContinuer) cancel(ctx context.Context, key, reason string) bool {
	if a == nil || key == "" {
		return false
	}
	a.mu.Lock()
	entry := a.pending[key]
	if entry == nil {
		a.mu.Unlock()
		return false
	}
	delete(a.pending, key)
	if entry.timer != nil {
		entry.timer()
	}
	if reason == AutoContinueCancelledByUser {
		// An explicit cancel ends the run of continuations; the next usage
		// limit is a fresh first attempt.
		delete(a.fired, key)
	}
	a.mu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = AutoContinueCancelledByUser
	}
	a.publish(ctx, entry.plan, "cancelled", event.RunEventAutoContinueCancelled, event.AutoContinueCancelledPayload{Reason: reason, AgentID: entry.plan.AgentKey})
	return true
}

func (a *autoContinuer) pendingPlan(key string) (AutoContinuePlan, bool) {
	if a == nil || key == "" {
		return AutoContinuePlan{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.pending[key]
	if entry == nil {
		return AutoContinuePlan{}, false
	}
	return entry.plan, true
}

// pendingPlans lists the continuations waiting in a conversation: its own
// first, then its subagents' in roster-key order, so a surface binding to the
// conversation shows each in the view it belongs to.
func (a *autoContinuer) pendingPlans(sessionID string) []AutoContinuePlan {
	if a == nil || sessionID == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var primary *pendingContinuation
	subagents := make([]AutoContinuePlan, 0, len(a.pending))
	for _, entry := range a.pending {
		if entry.plan.SessionID != sessionID {
			continue
		}
		if entry.plan.AgentKey == "" {
			primary = entry
			continue
		}
		subagents = append(subagents, entry.plan)
	}
	sort.Slice(subagents, func(i, j int) bool { return subagents[i].AgentKey < subagents[j].AgentKey })
	out := make([]AutoContinuePlan, 0, len(subagents)+1)
	if primary != nil {
		out = append(out, primary.plan)
	}
	return append(out, subagents...)
}

// cancelAgent stops the continuation waiting for one subagent of a
// conversation, named by its roster key. The plan's own key is looked up from
// the pending map, so a surface cancels by the key it holds without resolving
// the subagent's worker session id itself.
func (a *autoContinuer) cancelAgent(ctx context.Context, sessionID, agentKey, reason string) bool {
	if a == nil || sessionID == "" || agentKey == "" {
		return false
	}
	a.mu.Lock()
	key := ""
	for k, entry := range a.pending {
		if entry.plan.SessionID == sessionID && entry.plan.AgentKey == agentKey {
			key = k
			break
		}
	}
	a.mu.Unlock()
	if key == "" {
		return false
	}
	return a.cancel(ctx, key, reason)
}

func (a *autoContinuer) stop() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for id, entry := range a.pending {
		if entry.timer != nil {
			entry.timer()
		}
		delete(a.pending, id)
	}
}

// publish files one lifecycle event under the stopped run. The event id is
// derived from the plan, so a sink that deduplicates by id (the terminal's
// session log does) sees one event per transition of one continuation.
func (a *autoContinuer) publish(ctx context.Context, plan AutoContinuePlan, phase, eventType string, payload any) {
	if a == nil || a.cfg.Events == nil {
		return
	}
	// The lifecycle outlives the turn that triggered it: a failed or
	// superseding turn's context may already be done, and the event must still
	// reach the session log.
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithoutCancel(ctx)
	id := "autocontinue-" + plan.SessionID + "-" + plan.RunID + "-" +
		strconv.FormatInt(plan.ContinueAt.Unix(), 10) + "-" + strconv.Itoa(plan.Attempt) + "-" + phase
	_ = a.cfg.Events.Publish(ctx, event.NewRunEvent(id, plan.RunID, plan.SessionID, eventType, payload, a.cfg.now()))
}

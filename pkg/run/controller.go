// The run controller: lifecycle, cancellation, and resume claiming.
package run

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// Phase is a run lifecycle state.
type Phase string

const (
	Running   Phase = "running"
	Waiting   Phase = "waiting_approval"
	Finishing Phase = "finishing"
	Finished  Phase = "finished"
)

var (
	ErrRunID     = errors.New("run: empty run ID")
	ErrSessionID = errors.New("run: empty session ID")
	ErrActive    = errors.New("run: active foreground run")
	ErrMissing   = errors.New("run: not found")
)

// Input is a queued user message.
type Input struct {
	Text        string
	Parts       []llm.ContentPart
	Attachments []string
	// MentionImages are the workspace-relative image paths the surface's @
	// picker attached. They stay paths while the message waits, so it can be
	// handed back to the composer or sent exactly as the user attached it;
	// the surface resolves them into image parts when it sends the message.
	MentionImages []string
	Rejected      bool
	// Seq orders this message against everything else queued in the same
	// conversation. The queue stamps it from its shared enqueue clock; the
	// lanes are separate FIFOs, so without it "newest queued" is only a
	// guess. Meaningless (zero) for a message that never sat in a queue.
	Seq int
	// Display is the message as its sender wrote it — the composer's line, its
	// slash command and image chips included — for a surface to draw when the
	// message is delivered, and for the user row to keep. Text is only the
	// queue's preview (whitespace collapsed) and the model's fallback; Parts
	// are what the model reads. A skill command steers with the command in
	// Display and only its request in Parts, so a surface drawing Parts would
	// lose the command. Empty for producers that keep none; the parts' text
	// then stands in.
	Display string
	// Payload is the surface's own record of the message — what it shows and
	// what it hands back to the composer. The queue never reads it; it
	// travels with the message so a recalled, released or restored message
	// comes back whole.
	Payload any
	// SkillName and SkillPath carry a trusted explicit skill selection when
	// the message is a skill command the user typed in a subagent's view: the
	// execution that consumes it activates that skill. Empty for an ordinary
	// message. They are the subagent counterpart of the skill fields on a
	// dispatched turn, and serve as the single-skill fallback when Skills is
	// empty.
	SkillName string
	SkillPath string
	// Skills carries every explicit skill the message activates, in order.
	// Empty keeps the single SkillName/SkillPath behavior.
	Skills []SkillSelection
	// Origin names who wrote this message on the person's behalf when it was
	// not the person (state.MessageOrigin*): a peer session's message reaches
	// the model as a meta message carrying that origin. Empty for everything a
	// person typed here.
	Origin string
}

// Preview is the input state visible to adapters.
type Preview struct {
	Steers   []Input
	Rejected []Input
	FollowUp []Input
}

// RunKind separates the runs one controller holds. A conversation's own turn
// and a subagent's child execution share c.runs, so without a kind neither an
// enumeration nor a cancel can tell them apart: Current() could hand a child
// run to the user's Esc, and a per-session cancel could reach a worker session
// instead of the conversation it named.
type RunKind string

const (
	// RunKindPrimary is a conversation's own turn: its SessionID is the
	// conversation id.
	RunKindPrimary RunKind = "primary"
	// RunKindSubagent is a subagent's child run: its SessionID is the worker
	// session, and ParentSessionID names the conversation that dispatched it.
	RunKindSubagent RunKind = "subagent"
)

// RunState is the concurrency-safe state of one foreground run.
//
// Its fields are guarded by two locks, and the split is deliberate. The
// controller's lock (c.mu) guards what a run IS — the session it belongs to
// — because that is the key the controller's own tables are built on. The
// run's own lock (s.mu) guards what a run IS DOING: its phase, its
// cancellation, its input queue. The two are never held together: a method
// takes one, lets it go, and takes the other. Two locks taken in opposite
// orders by two methods is a deadlock waiting for the right pair of
// goroutines, and a run registered while an enumeration walks the table is
// exactly that pair.
type RunState struct {
	ID string
	// SessionID is the session this run belongs to. It is written when the
	// run is registered and read under the controller's lock, never under
	// the run's own: it is what the controller's tables are keyed by, and
	// a reader that held the run's lock while taking the controller's
	// would be the other half of the deadlock above.
	SessionID string
	// AgentID is the primary-agent tenant this run belongs to. Like SessionID
	// it is written and read under the controller's lock, never under s.mu.
	AgentID string

	// kind and parentSessionID record what this run is: see RunKind. The
	// registration that creates the state says what it is, and only a child
	// registration can say so afterwards — see track.
	kind            RunKind
	parentSessionID string

	mu     sync.Mutex
	ctx    context.Context
	phase  Phase
	cancel context.CancelCauseFunc
	stop   func(error)
	locked bool
	input  *InputQueue
}

// Phase returns the current lifecycle phase.
func (s *RunState) Phase() Phase {
	if s == nil {
		return Finished
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase
}

// Context is cancelled when the run is cancelled.
func (s *RunState) Context() context.Context {
	if s == nil || s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// Controller coordinates foreground runs. A session holds at most one.
type Controller struct {
	mu       sync.Mutex
	runs     map[string]*RunState
	sessions map[string]chan struct{}
	inputs   map[string]*InputQueue
}

// NewController creates an empty controller.
func NewController() *Controller {
	return &Controller{runs: make(map[string]*RunState), sessions: make(map[string]chan struct{}), inputs: make(map[string]*InputQueue)}
}

// sessionQueue returns the conversation's input queue, creating it on first
// use. The queue outlives any one run: it is what the conversation's user
// queued while turns come and go, so a run only ever references it.
func (c *Controller) sessionQueue(sessionID string) *InputQueue {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionQueueLocked(sessionID)
}

func (c *Controller) sessionQueueLocked(sessionID string) *InputQueue {
	q := c.inputs[sessionID]
	if q == nil {
		q = NewInputQueue()
		c.inputs[sessionID] = q
	}
	return q
}

// Begin acquires the session foreground slot and creates a running state.
func (c *Controller) Begin(ctx context.Context, runID, sessionID string) (*RunState, error) {
	if c == nil {
		return nil, ErrMissing
	}
	if runID == "" {
		return nil, ErrRunID
	}
	if sessionID == "" {
		return nil, ErrSessionID
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if _, ok := c.runs[runID]; ok {
		c.mu.Unlock()
		return nil, ErrActive
	}
	lock := c.sessionLock(sessionID)
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-lock:
	}
	ctx, cancel := context.WithCancelCause(ctx)
	state := &RunState{ID: runID, SessionID: sessionID, kind: RunKindPrimary, ctx: ctx, phase: Running, cancel: cancel, stop: func(err error) { cancel(err) }, locked: true, input: c.sessionQueue(sessionID)}
	state.input.Attach(NewTurnInputRuntime())
	c.mu.Lock()
	if _, ok := c.runs[runID]; ok {
		c.mu.Unlock()
		lock <- struct{}{}
		return nil, ErrActive
	}
	c.runs[runID] = state
	c.mu.Unlock()
	return state, nil
}

// Track registers an adapter-owned execution for cancellation. It does not
// acquire a session slot because the adapter already owns that lifecycle.
// Callers that know the owning primary-agent tenant pass its agentID; the
// variadic tail keeps older surface call sites source-compatible.
func (c *Controller) Track(runID, sessionID string, cancel context.CancelFunc, agentID ...string) bool {
	return c.track(runID, sessionID, cancel, nil, RunKindPrimary, "", firstAgentID(agentID))
}

// TrackRuntime registers an adapter-owned execution and its input runtime.
func (c *Controller) TrackRuntime(runID, sessionID string, cancel context.CancelFunc, rt *TurnInputRuntime, agentID ...string) bool {
	return c.track(runID, sessionID, cancel, rt, RunKindPrimary, "", firstAgentID(agentID))
}

// TrackChild registers a subagent's child run. It is tracked under the worker
// session — the session whose queue carries the child's input — and tagged
// RunKindSubagent with the conversation that dispatched it, so an enumeration
// can name a conversation's children without mistaking them for its own turns.
// conversationSessionID is a conversation id, never a worker session id: the
// caller reads it off the dispatching context's conversation session, which
// stays the conversation across the subagent bridge. agentID is the owning
// primary-agent tenant passed by the dispatcher.
func (c *Controller) TrackChild(runID, workerSessionID, conversationSessionID string, cancel context.CancelFunc, agentID ...string) bool {
	return c.track(runID, workerSessionID, cancel, nil, RunKindSubagent, conversationSessionID, firstAgentID(agentID))
}

func firstAgentID(ids []string) string {
	for _, id := range ids {
		if t := strings.TrimSpace(id); t != "" {
			return t
		}
	}
	return ""
}

func (c *Controller) track(runID, sessionID string, cancel context.CancelFunc, rt *TurnInputRuntime, kind RunKind, parentSessionID, agentID string) bool {
	if c == nil || runID == "" || cancel == nil {
		return false
	}
	parent := strings.TrimSpace(parentSessionID)
	sid := strings.TrimSpace(sessionID)
	// The controller's lock first: the run's identity and the session it
	// belongs to live under it, and the run's own lock is not held here.
	c.mu.Lock()
	state := c.runs[runID]
	if state == nil {
		state = &RunState{ID: runID, SessionID: sessionID, kind: kind, parentSessionID: parent, ctx: context.Background(), phase: Running}
		c.runs[runID] = state
	}
	if sid != "" {
		state.SessionID = sid
	}
	if agentID != "" {
		state.AgentID = agentID
	}
	trackedSession := state.SessionID
	c.mu.Unlock()
	// The run's own lock next, with the controller's released: a run that is
	// already over is not revived, and the queue it already holds is read
	// here rather than resolved under a lock the run does not own.
	state.mu.Lock()
	if state.phase == Finished {
		state.mu.Unlock()
		return false
	}
	existing := state.input
	state.mu.Unlock()
	// The queue is resolved with both locks released: the session's queue
	// belongs to the controller, and the run's lock must not be held while
	// the controller's is taken.
	q := existing
	if q == nil {
		q = c.sessionQueue(trackedSession)
	}
	// The queue is installed with the controller's lock released, and the
	// run's own lock decides: a session never ends up with two queues,
	// because a queue another registration already installed wins, and a
	// run that ended in the meantime is not revived.
	state.mu.Lock()
	if state.phase == Finished {
		state.mu.Unlock()
		return false
	}
	// A run's kind says what it is, and only the registration that knows it is
	// a child can say so: an adapter re-registering the same run for its input
	// runtime does not turn a subagent's execution into a conversation turn.
	if kind == RunKindSubagent {
		state.kind = kind
		if parent != "" {
			state.parentSessionID = parent
		}
	}
	state.phase = Running
	state.stop = func(error) { cancel() }
	if state.input == nil {
		state.input = q
	}
	q = state.input
	state.mu.Unlock()
	if rt == nil {
		rt = NewTurnInputRuntime()
	}
	q.Attach(rt)
	return true
}

// Untrack removes an adapter-owned execution without releasing a session slot.
func (c *Controller) Untrack(runID string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if ok {
		delete(c.runs, runID)
	}
	c.mu.Unlock()
	if !ok {
		return false
	}
	state.mu.Lock()
	state.phase = Finished
	state.mu.Unlock()
	return true
}

func (c *Controller) sessionLock(sessionID string) chan struct{} {
	lock := c.sessions[sessionID]
	if lock != nil {
		return lock
	}
	lock = make(chan struct{}, 1)
	lock <- struct{}{}
	c.sessions[sessionID] = lock
	return lock
}

// Get returns the active run state.
func (c *Controller) Get(runID string) (*RunState, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.runs[runID]
	return state, ok
}

// Queue returns the input queue and session for an active run.
func (c *Controller) Queue(runID string) (*InputQueue, string, bool) {
	if c == nil {
		return nil, "", false
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return nil, "", false
	}
	sessionID := state.SessionID
	c.mu.Unlock()
	state.mu.Lock()
	q := state.input
	phase := state.phase
	state.mu.Unlock()
	if phase == Finished || q == nil {
		return nil, "", false
	}
	return q, sessionID, true
}

// SessionQueue returns the conversation's input queue, creating it on first
// use. Surfaces operate the conversation's queue semantics through it.
func (c *Controller) SessionQueue(sessionID string) *InputQueue {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionQueueLocked(sessionID)
}

// forgetSession drops the input queue of a session nothing reaches any more.
// A queue is created on demand, so the entry is only worth keeping while
// something holds it: a run of that session, a channel of that session, or a
// message queued in it.
func (c *Controller) forgetSession(sessionID string) {
	if c == nil {
		return
	}
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	c.forgetSessionLocked(sessionID)
}

// forgetSessionLocked is forgetSession with the channel table's lock held, so
// no channel can appear for this session while the entry is dropped.
//
// The queue object itself belongs to the controller, and the subagent channel
// of the same worker session holds the same object: while that channel
// exists, the two must agree on one queue, or the controller would hand a
// later caller a different one.
func (c *Controller) forgetSessionLocked(sessionID string) {
	if c == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.inputs[sessionID]
	if q == nil {
		return
	}
	if _, held := subagentChannels[sessionID]; held {
		return
	}
	// A run of this session still holds the queue as its input. The run's
	// session is read under the controller's lock, where it is written, so
	// this check and the drop below are one decision: a run registered
	// while the check runs either is in the table the check read, or its
	// registration waits for this lock and finds the queue gone.
	for _, state := range c.runs {
		if state.SessionID == sessionID {
			return
		}
	}
	if q.Runtime() != nil {
		return
	}
	preview := q.Preview()
	if len(preview.Steers) > 0 || len(preview.Rejected) > 0 || len(preview.FollowUp) > 0 {
		return
	}
	delete(c.inputs, sessionID)
}

// Release closes a finishing run's input and decides what follows it: the
// run's turn runtime is detached, then the boundary b is applied to the
// conversation's queue. The run stops owning the queue in the same step, so
// nothing can arrive for the run after the decision and be dropped with it —
// a late steer or queued message is refused, and its sender keeps it.
func (c *Controller) Release(runID string, b Boundary) (send, restore []Input) {
	state, ok := c.Get(runID)
	if !ok {
		return nil, nil
	}
	state.mu.Lock()
	q := state.input
	state.input = nil
	state.mu.Unlock()
	if q == nil {
		return nil, nil
	}
	q.Detach()
	return q.Next(b)
}

// Active returns the number of foreground runs.
func (c *Controller) Active() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.runs)
}

// LiveRun is one run the controller holds right now, as an outside reader
// sees it. The controller's map is private: what a surface needs is the list,
// each run's identity, and what kind of run it is.
type LiveRun struct {
	RunID     string
	SessionID string
	AgentID   string
	// ParentSessionID is set for a subagent's child run only: the conversation
	// that dispatched it. It is never a worker session id.
	ParentSessionID string
	Phase           Phase
	Kind            RunKind
}

// IsLivePhase reports whether a run in this phase is still doing work. A run
// that is stopping (Finishing) or over (Finished) is not, even while the
// controller still holds it: the cancel that asked for the stop is what the
// run's own executor settles, and the work it was doing is already given up.
// A list of what this process is still working on must not name it (owner
// 2026-12-12).
func IsLivePhase(phase Phase) bool {
	return phase != Finishing && phase != Finished
}

// LiveRuns snapshots every run this process holds, so a surface can show what
// is running beyond the conversation it displays. The list is ordered by run
// ID and a run leaves it when it is finished or untracked; an empty controller
// answers nil.
func (c *Controller) LiveRuns() []LiveRun {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	held := c.heldRunsLocked()
	c.mu.Unlock()
	return liveRunsOf(held)
}

// heldRun is one run the controller holds, as the controller's tables see it:
// the run's id and the session it belongs to, both read under the
// controller's lock. The run's own state is read later, under the run's own
// lock — the two locks are never held at the same time.
type heldRun struct {
	runID     string
	sessionID string
	agentID   string
	state     *RunState
}

// heldRunsLocked snapshots the runs the controller holds. The caller holds
// c.mu.
func (c *Controller) heldRunsLocked() []heldRun {
	if len(c.runs) == 0 {
		return nil
	}
	held := make([]heldRun, 0, len(c.runs))
	for id, state := range c.runs {
		held = append(held, heldRun{runID: id, sessionID: state.SessionID, agentID: state.AgentID, state: state})
	}
	return held
}

// liveRunsOf reads the given runs' own state, each under the run's own lock
// and never with the controller's lock held. The order is part of the
// contract: a map iterates randomly, and every consumer of this list names a
// run to act on, so the same controller has to answer the same way twice.
func liveRunsOf(held []heldRun) []LiveRun {
	if len(held) == 0 {
		return nil
	}
	live := make([]LiveRun, 0, len(held))
	for _, r := range held {
		r.state.mu.Lock()
		live = append(live, LiveRun{
			RunID:           r.runID,
			SessionID:       r.sessionID,
			AgentID:         r.agentID,
			ParentSessionID: r.state.parentSessionID,
			Phase:           r.state.phase,
			Kind:            r.state.kind,
		})
		r.state.mu.Unlock()
	}
	sort.Slice(live, func(i, j int) bool { return live[i].RunID < live[j].RunID })
	return live
}

// Current returns the active run to act on when the caller has no run ID of
// its own. A conversation's own turn wins over a subagent's child run, and
// runs of the same kind are taken in run-ID order: the controller holds both
// kinds in one map, and an arbitrary pick here is what could hand the user's
// Esc to some worker session's execution. Adapters with more than one
// foreground run should address runs by ID instead.
func (c *Controller) Current() (runID, sessionID string, phase Phase, ok bool) {
	if c == nil {
		return "", "", Finished, false
	}
	live := c.LiveRuns()
	for _, r := range live {
		if r.Kind == RunKindPrimary {
			return r.RunID, r.SessionID, r.Phase, true
		}
	}
	if len(live) == 0 {
		return "", "", Finished, false
	}
	return live[0].RunID, live[0].SessionID, live[0].Phase, true
}

// Find returns the active run for sessionID.
func (c *Controller) Find(sessionID string) (runID string, phase Phase, ok bool) {
	sessionID = strings.TrimSpace(sessionID)
	if c == nil || sessionID == "" {
		return "", Finished, false
	}
	c.mu.Lock()
	held := c.heldRunsLocked()
	c.mu.Unlock()
	for _, r := range held {
		if r.sessionID != sessionID {
			continue
		}
		r.state.mu.Lock()
		p := r.state.phase
		r.state.mu.Unlock()
		return r.runID, p, true
	}
	return "", Finished, false
}

// WaitApproval moves a running state behind its approval gate.
func (c *Controller) WaitApproval(runID string) bool { return c.setPhase(runID, Running, Waiting) }

// Resume moves an approved state back to running.
func (c *Controller) Resume(runID string) bool { return c.setPhase(runID, Waiting, Running) }

// ClaimResume atomically claims an approval resume. A missing state is restored
// as running so a persisted run can resume after a process restart.
func (c *Controller) ClaimResume(runID, sessionID string) bool {
	if c == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	c.mu.Lock()
	state := c.runs[runID]
	if state == nil {
		state = &RunState{ID: runID, SessionID: sid, kind: RunKindPrimary, ctx: context.Background(), phase: Running, input: c.sessionQueueLocked(sid)}
		state.input.Attach(NewTurnInputRuntime())
		c.runs[runID] = state
		c.mu.Unlock()
		return true
	}
	c.mu.Unlock()
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.phase != Waiting {
		return false
	}
	state.phase = Running
	return true
}

func (c *Controller) setPhase(runID string, from, to Phase) bool {
	state, ok := c.Get(runID)
	if !ok {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.phase != from {
		return false
	}
	state.phase = to
	return true
}

// Cancel cancels a run once. A repeated cancel is a no-op.
func (c *Controller) Cancel(runID string, cause error) bool {
	state, ok := c.Get(runID)
	if !ok {
		return false
	}
	state.mu.Lock()
	if state.phase == Finishing || state.phase == Finished {
		state.mu.Unlock()
		return false
	}
	state.phase = Finishing
	cancel := state.cancel
	stop := state.stop
	state.mu.Unlock()
	if stop != nil {
		stop(cause)
	} else if cancel != nil {
		cancel(cause)
	}
	return true
}

// LiveRunsForAgent lists the live runs belonging to one primary-agent tenant,
// ordered like LiveRuns. Runs tracked without an AgentID are not guessed into
// a tenant.
func (c *Controller) LiveRunsForAgent(agentID string) []LiveRun {
	agentID = strings.TrimSpace(agentID)
	if c == nil || agentID == "" {
		return nil
	}
	all := c.LiveRuns()
	out := make([]LiveRun, 0, len(all))
	for _, r := range all {
		if r.AgentID == agentID {
			out = append(out, r)
		}
	}
	return out
}

// CancelForAgent cancels every run of one primary-agent tenant (its primary
// turns and its child runs alike) and returns how many cancellations landed.
// Other tenants' runs are untouched.
func (c *Controller) CancelForAgent(agentID string, cause error) int {
	if c == nil {
		return 0
	}
	count := 0
	for _, r := range c.LiveRunsForAgent(agentID) {
		if c.Cancel(r.RunID, cause) {
			count++
		}
	}
	return count
}

// InterruptToSend is Esc's "interrupt and send immediately" for the
// conversation's own turn: the run stops its current model call and goes on
// carrying the steers queued behind it. It is the primary counterpart of
// InterruptSubagentToSend — same meaning, same one-run contract: the run does
// not end, so the surface keeps one clock and shows no "Worked for".
//
// It reports false when the run is unknown, finished, parked on an approval,
// or has nothing waiting, which is what leaves the surface its other meaning
// for Esc: stop the run. A parked run's Submit has returned — no executor is
// left to carry the steer and no call or tool is in flight to abandon — so
// reporting true there would swallow Esc with nothing to interrupt and no
// boundary to deliver at (the plan review answering the gate keeps running,
// the queue keeps waiting). The stop meaning settles the gate and resubmits
// the queue at the interrupted boundary.
func (c *Controller) InterruptToSend(runID string) bool {
	if c == nil {
		return false
	}
	state, ok := c.Get(runID)
	if !ok {
		return false
	}
	state.mu.Lock()
	q := state.input
	phase := state.phase
	state.mu.Unlock()
	if q == nil || phase == Finished || phase == Waiting {
		return false
	}
	rt := q.Runtime()
	if rt == nil {
		return false
	}
	return rt.InterruptToSend()
}

// Finish releases the foreground slot and removes the active state.
func (c *Controller) Finish(runID string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return false
	}
	delete(c.runs, runID)
	sessionID := state.SessionID
	c.mu.Unlock()
	state.mu.Lock()
	state.phase = Finished
	state.input = nil
	locked := state.locked
	kind := state.kind
	state.mu.Unlock()
	c.mu.Lock()
	lock := c.sessions[sessionID]
	c.mu.Unlock()
	if locked && lock != nil {
		lock <- struct{}{}
	}
	// A subagent's worker session keeps its queue only as long as its run
	// does: the queue is created on demand, so the entry can go once the run
	// is over and the queue is settled. A conversation's own queue outlives
	// its turns — that is what a conversation is — so it stays.
	if kind == RunKindSubagent {
		c.forgetSession(sessionID)
	}
	return true
}

// Steer queues an interrupting message while the turn is live. A turn parked
// on its approval gate is still live: the steer waits for the next model call
// after the approval, exactly as the person's own steer does (InputQueue.Steer).
// A winding-down or finished run takes nothing; the caller falls back to its
// own next-turn path.
func (c *Controller) Steer(runID string, in Input) bool {
	state, ok := c.Get(runID)
	if !ok {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.phase == Finishing || state.phase == Finished {
		return false
	}
	return state.input != nil && state.input.Steer(in)
}

// FollowUp queues a message to execute after the current run.
func (c *Controller) FollowUp(runID string, in Input) bool {
	state, ok := c.Get(runID)
	if !ok {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.phase == Finishing || state.phase == Finished {
		return false
	}
	return state.input != nil && state.input.FollowUp(in)
}

type RunOverrides struct {
	UserContext    map[string]string
	SystemContext  map[string]string
	ToolUseContext map[string]string
	Messages       []llm.Message
}

type CreateSubagentContextParams struct {
	CacheSafe      *CacheSafeParams
	PromptMessages []llm.Message
	Overrides      *RunOverrides
}

type SubagentContext struct {
	SystemPrompt    string
	UserContext     map[string]string
	SystemContext   map[string]string
	ToolUseContext  map[string]string
	InitialMessages []llm.Message
}

func CreateSubagentContext(p CreateSubagentContextParams) (*SubagentContext, error) {
	if p.CacheSafe == nil {
		return nil, fmt.Errorf("nil cache safe params")
	}
	systemPrompt := strings.TrimSpace(p.CacheSafe.RenderedSystemPrompt)
	if systemPrompt == "" {
		systemPrompt = strings.TrimSpace(p.CacheSafe.SystemPrompt)
	}
	if systemPrompt == "" {
		return nil, fmt.Errorf("empty system prompt")
	}
	initialMessages := cloneMessages(p.CacheSafe.ParentMessages)
	if len(initialMessages) == 0 {
		initialMessages = cloneMessages(p.CacheSafe.ForkContextMessages)
	}
	if len(initialMessages) == 0 && p.CacheSafe.ParentAssistantToolMessage != nil {
		initialMessages = cloneMessages([]llm.Message{*p.CacheSafe.ParentAssistantToolMessage})
	}
	ctx := &SubagentContext{
		SystemPrompt:    systemPrompt,
		UserContext:     cloneStringMap(p.CacheSafe.UserContext),
		SystemContext:   cloneStringMap(p.CacheSafe.SystemContext),
		ToolUseContext:  cloneStringMap(p.CacheSafe.ToolUseContext),
		InitialMessages: initialMessages,
	}
	if len(p.PromptMessages) > 0 {
		ctx.InitialMessages = append(ctx.InitialMessages, cloneMessages(p.PromptMessages)...)
	}
	if p.Overrides != nil {
		if p.Overrides.UserContext != nil {
			ctx.UserContext = cloneStringMap(p.Overrides.UserContext)
		}
		if p.Overrides.SystemContext != nil {
			ctx.SystemContext = cloneStringMap(p.Overrides.SystemContext)
		}
		if p.Overrides.ToolUseContext != nil {
			ctx.ToolUseContext = cloneStringMap(p.Overrides.ToolUseContext)
		}
		if p.Overrides.Messages != nil {
			ctx.InitialMessages = cloneMessages(p.Overrides.Messages)
		}
	}
	ctx.InitialMessages = stripOrphanedToolCalls(ctx.InitialMessages)
	return ctx, nil
}

// stripOrphanedToolCalls removes ToolCalls from any assistant message that
// is not followed by matching tool-result messages. The fork runtime snapshot
// captures the parent session after the assistant message is appended but
// before tool results are written, leaving orphaned tool_calls that the API
// rejects. This sanitizes the tail so every assistant tool_calls entry has
// corresponding tool messages after it.
func stripOrphanedToolCalls(msgs []llm.Message) []llm.Message {
	if len(msgs) == 0 {
		return msgs
	}
	satisfied := make(map[string]bool, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		switch msgs[i].Role {
		case llm.RoleTool:
			if msgs[i].ToolCallID != "" {
				satisfied[msgs[i].ToolCallID] = true
			}
		case llm.RoleAssistant:
			if len(msgs[i].ToolCalls) > 0 {
				allSatisfied := true
				for _, tc := range msgs[i].ToolCalls {
					if !satisfied[tc.ID] {
						allSatisfied = false
						break
					}
				}
				if !allSatisfied {
					msgs[i].ToolCalls = nil
				}
			}
		}
	}
	return msgs
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneMessages(in []llm.Message) []llm.Message {
	if len(in) == 0 {
		return nil
	}
	out := make([]llm.Message, len(in))
	copy(out, in)
	return out
}

func effectiveToolsForContext(ctx context.Context, tools []*llm.Tool) []*llm.Tool {
	if len(tools) == 0 {
		return nil
	}
	// List gate of the one-level rule: subagent_* tools are invisible inside
	// any subagent run, regardless of subtype (a fork child carries none).
	out := dropSubagentManagementTools(ctx, tools)
	if subtype := strings.TrimSpace(tool.SubagentTypeFromContext(ctx)); subtype != "" {
		return filterToolsForSubagentSubtype(ctx, subtype, out)
	}
	return out
}

// PartialSessionCapture holds the orchestration LLM's accumulated session at
// the point a run is cancelled. The orchestration loop updates it after every
// session mutation; a cancelled run's dispatcher reads the snapshot and
// persists the already-completed messages (assistant tool_calls + tool
// results) so they are not lost.
//
// Only the captured messages that completed BEFORE the cancellation are
// present - a response that was mid-stream when the context was cancelled is
// never appended to the orchestration session, so it does not appear here as a
// half-finished assistant message. The streamed partial text is accumulated
// separately by the StreamSink (see prepareTUIAgentBase).
type PartialSessionCapture struct {
	mu      sync.Mutex
	session []llm.Message
}

// NewPartialSessionCapture creates an empty capture.
func NewPartialSessionCapture() *PartialSessionCapture {
	return &PartialSessionCapture{}
}

// Set stores a defensive copy of the given session as the current partial
// snapshot. Safe for concurrent use.
func (c *PartialSessionCapture) Set(session []llm.Message) {
	if c == nil {
		return
	}
	cp := make([]llm.Message, len(session))
	copy(cp, session)
	c.mu.Lock()
	c.session = cp
	c.mu.Unlock()
}

// Snapshot returns a defensive copy of the captured session.
func (c *PartialSessionCapture) Snapshot() []llm.Message {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.session) == 0 {
		return nil
	}
	out := make([]llm.Message, len(c.session))
	copy(out, c.session)
	return out
}

type partialSessionCaptureKey struct{}

// WithPartialSessionCapture injects a capture into the context so the
// orchestration LLM can update it. Returns ctx unchanged when capture is nil.
func WithPartialSessionCapture(ctx context.Context, capture *PartialSessionCapture) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if capture == nil {
		return ctx
	}
	return context.WithValue(ctx, partialSessionCaptureKey{}, capture)
}

// PartialSessionCaptureFromContext returns the capture injected into ctx, or
// nil when none is present.
func PartialSessionCaptureFromContext(ctx context.Context) *PartialSessionCapture {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(partialSessionCaptureKey{}).(*PartialSessionCapture)
	return v
}

// The chat session: construction, config reload, permissions, and shell input.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func runnerProjectKey(r *run.Runner) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.ProjectKey)
}

// runnerProjectRoot is the project root of the runner a session runs on, which
// is what locates the project's plans/ directory. A project-less runner (a
// workshop conversation) yields "", and plans fall back to the state root.
func runnerProjectRoot(r *run.Runner) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.ProjectRoot)
}

// planProjectRoot is the ONE answer to "which project's plans/ directory does
// this conversation plan into": the root of the runner that conversation runs
// on, not the environment's. The plan directory the model is told to write into
// (AgentContextForProject below), the directory the write guard admits, and the
// directory approval, review and status read back must all be this value — a
// conversation bound to a project other than the surface's own would otherwise
// plan into one directory and be approved from another (plan 395 §3.6).
func (s *ChatSession) planProjectRoot(sessionID string) string {
	if s == nil {
		return ""
	}
	return runnerProjectRoot(s.conversationRunner(sessionID))
}

// runUsageCarrier shuttles per-turn token usage from the supervisorrun result
// into the deferred RunEndedMsg emission. Phase 2 Tracker subscribes to those
// fields to fold provider-reported tokens into the session counter snapshot.
type runUsageCarrier struct {
	runID string
	in    int
	out   int
}

var projectContextGetwd = os.Getwd

func shouldEmitRunEndedOnRequiresAction(attached bool) bool {
	return !attached
}

type ChatSession struct {
	// Env owns every path, config and store this session runs on. The session
	// used to hold a second copy of each (Home/Config/Sandbox/SQL/MemoryStore/
	// SessStore/ActionSvc/Runner/Pipe/RunSvc/CtxHook); it now reads through the
	// accessors below instead. A config reload swaps run.Deps.Config() for a new
	// pointer and re-points every holder, so a duplicate field here would keep
	// serving the pre-reload value -- which is exactly what P2-8 removes.
	Env *process.Environment
	// cards is the facts-first card renderer this session renders tool bodies
	// with; Open fills it beside Env.StepCards(), and a bare test session sets
	// it directly.
	cards tool.StepCardViews
	Core  *turn.Service
	// WorkingDir is the TUI launch cwd, captured once at start. Under the
	// project model it IS the session's project root: the directory the TUI
	// was started in is the project, never a walk up to a .git ancestor
	// (R2). Its memory scope, the runner's project root and the project row
	// all name this directory.
	WorkingDir    string
	LaunchProject safety.ProjectContext
	// ProjectID is the fb_projects row this session's conversations are filed
	// under: the project bound to WorkingDir for the active primary agent
	// (AdoptLaunchProject), or the resumed conversation's own project
	// (ResumeOnLaunchProject). /resume lists this project's conversations,
	// and new sessions are born under it. Empty when the surface has no
	// project registry (a bare test fixture).
	ProjectID string
	tuiMu     sync.Mutex
	uiNotify  func(any)
	// uiSessionID is the conversation this surface is currently looking at.
	// Events the event funnel receives for any other session are persisted
	// to their own log but never painted here: a process-wide reaper and
	// async subagents of other conversations would otherwise draw ghosts on
	// whichever screen happens to be open. Empty while no session is
	// attached — boot-time events still paint, as they always did.
	uiSessionID string
	// uiDispatch* serializes notification delivery independently of the caller.
	// Producers only enqueue, so a slow or blocked surface callback can never
	// stall an agent/tool StepHook. The worker reads uiNotify under tuiMu at
	// delivery time, which lets Set/Prepend/Clear update the sink safely.
	uiDispatchMu    sync.Mutex
	uiDispatchQueue []any
	// uiDispatchScopeOf holds one entry per queued message: the conversation
	// its producer named for it, "" when it named none (plan 522 B2). It is the
	// queue's own metadata, so the surface callback still receives the message
	// itself and nothing that reads notifications sees an envelope it never saw
	// before. Kept in lockstep with uiDispatchQueue.
	uiDispatchScopeOf []string
	// uiDispatchScope is the conversation the message the worker is delivering
	// right now belongs to (plan 522 B2). It is set under uiDispatchMu for the
	// length of one callback, which is how the surface callback can stamp the
	// message for the loop that consumes it later.
	uiDispatchScope   string
	uiDispatchWake    chan struct{}
	uiDispatchStop    chan struct{}
	uiDispatchStarted bool
	uiDispatchStopped bool
	// uiDispatchDelivering is 1 while the worker is inside the surface
	// callback for one item and 0 otherwise, so a flush can tell an idle
	// worker from one that has taken an item it has not handed over yet.
	uiDispatchDelivering int

	// mcpWatch* hold the one MCP startup subscription this session has open.
	// It is re-armed per session id (see WatchMCPStartup), so the fields record
	// which conversation the live subscription belongs to and how to end it.
	// mcpWatchRunner records which runner that subscription reads: a session
	// whose binding changed runners (first bind, an agent switch) must not be
	// short-circuited by the session-id match alone.
	mcpWatchMu      sync.Mutex
	mcpWatchSession string
	mcpWatchRunner  *run.Runner
	mcpWatchCancel  func()

	// mcpOwner* name the conversation that owns the failures of one MCP startup
	// generation: the one that was open when the generation was first seen. A
	// generation belongs to the Runner, not to a conversation (see
	// run.Runner.startOrReplayMCPSegmentLocked: a generation is rebuilt only
	// when the MCP server list changes), so a failure observed after a session
	// switch is a standing failure of that earlier generation, and no other
	// conversation's history may claim it.
	//
	// mcpOwnerMu is its own lock on purpose, NOT mcpWatchMu: the subscribe
	// callback that claims a generation runs inside the registry's delivery
	// lock, while WatchMCPStartup calls the unsubscribe (which takes that same
	// lock) with mcpWatchMu held — sharing the mutex would invert the lock order.
	//
	// Two slots, not one: a delivery from the generation that was current before
	// the latest one can still be in flight when the newer one is claimed, and
	// reading it as a brand-new generation would hand the older generation's
	// failures to whoever is open now — the very misattribution this exists to
	// prevent. A generation older than the two most recent ones can only be a
	// delivery even further behind, and falls back to the pre-attribution
	// behaviour rather than a third slot.
	mcpOwnerMu         sync.Mutex
	mcpOwnerGeneration string
	mcpOwnerSession    string
	mcpPrevGeneration  string
	mcpPrevSession     string

	// shownEvents* remember which events carrying a derived (stable) identity
	// this surface has already painted, keyed per conversation. They are the
	// publishing half's counterpart of the store's UNIQUE(session_id,event_id)
	// for the window where no session row exists yet to arbitrate: a
	// subscription that replays its snapshot redelivers the same fact, and
	// without this memory the pre-session path would paint it again on every
	// delivery. See markEventShownOnce for the exact contract.
	shownEventsMu sync.Mutex
	shownEvents   map[string]struct{}

	// skillDraftNotes live on the per-session tuiTurnState (plan 522 A3): the
	// drafts the workshop wrote during the current turn of one conversation
	// (plan 037). The tool-step hook records each skill write's structured
	// output — the name and the draft directory — and the turn's end drains the
	// list and leaves one "Draft <name> saved (/skills to publish)" line per
	// draft that is still there and still publishable (plan 425).

	approvalMu sync.Mutex
	// approvalPending is the approvals this process is holding, one slot per
	// conversation: the key is the conversation that raised the gate. A
	// background conversation's gate stays on its own key, so a gate raised
	// while another conversation is on screen never displaces that
	// conversation's own approval, and switching back finds it again (plan
	// 469).
	approvalPending map[string]*chatApprovalResume
	// approvalSeq counts the approvals this process has parked, so the one
	// parked last can be told from the others: the plan review it answers is
	// process-wide while the slot is per conversation (plan 469).
	approvalSeq uint64
	// approvalRecovered names the sessions whose durable approval outbox this
	// process has already drained, keyed by session id because the drain is
	// scoped to the conversation the surface has open.
	approvalRecoveryMu sync.Mutex
	approvalRecovered  map[string]bool
	// stopAbandonedRunReaper ends this process's share of abandoned-run
	// reaping (and its approval-continuation recovery pass). Close stops it
	// before the environment: the owner lease must outlive the reaper that
	// may still report on this process's behalf.
	stopAbandonedRunReaper func()
	// stopPeers ends this process's peer registration (plan 195): Close
	// stops it with the reaper, before the environment it reads from goes
	// away.
	stopPeers func()
	// stopBrowser ends this process's browser bridge (plan 547): Close stops
	// it with the peer registration.
	stopBrowser func()
	// peerEnv is the environment that registration belongs to: a conversation
	// coming on screen changes what other processes count in this tree, so it
	// is what SetViewingSession asks to write the record now (plan 466).
	peerEnv *process.Environment

	// planReviewerFactory overrides how a reviewer is built for a chosen model.
	// Left nil outside tests, where the shared reviewer in pkg/process is used.
	// The reviews themselves are not surface state: they live on the
	// conversation's plan_reviewed events, read back through
	// turn.PlanReviewsForAction, so a restart or another surface serves them.
	planReviewerFactory func(turn.Model) (turn.Reviewer, error)

	tuiRunMu      sync.Mutex
	tuiControl    *run.Controller
	tuiUserShells map[string][]*userShellExecution

	// tuiTurnStates holds one conversation's slice of the surface's turn state
	// (plan 522 A3). The slots it replaces used to be single fields shared by
	// every conversation, so two conversations running at once overwrote each
	// other's runtime, hooks and run id. Guarded by tuiTurnStatesMu; each entry
	// carries its own mutex for its fields.
	tuiTurnStatesMu sync.Mutex
	tuiTurnStates   map[string]*tuiTurnState

	// approvalAsking names the conversations whose parked approval a switch-back
	// is putting on screen right now (plan 522 B3). One conversation owes one
	// answer, so a second switch before the first question is answered must not
	// ask it twice — nor may a worker Finish and an adoption both restore it.
	approvalAskingMu sync.Mutex
	approvalAsking   map[string]bool

	// backgroundTurns is the work this surface owes the conversations it is not
	// showing: detached peer wakes that belong to a background conversation, and
	// the parked wakes a switch handed over instead of dropping (plan 522 B1).
	// One FIFO per conversation, drained by one worker, so a conversation's
	// wakes run in the order they were accepted; different conversations drain
	// in parallel, because they hold different Foreground slots. Guarded by
	// backgroundTurnMu; an entry exists exactly while it holds work or a worker
	// is draining it.
	backgroundTurnMu     sync.Mutex
	backgroundTurnQueues map[string]*backgroundTurnQueue
	backgroundTurnWG     sync.WaitGroup

	// lifecycleCtx is the session's lifetime context: a background approval
	// resume waits on it for the session's Foreground slot, and Close cancels
	// it so a queued wait cannot outlive the session (plan 522 A1/A2).
	lifecycleMu     sync.Mutex
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	// tuiAsyncResumeWG tracks the lifecycle-bound resume goroutines so a test
	// can wait for a cancelled or finished resume to unwind.
	tuiAsyncResumeWG sync.WaitGroup
	// asyncResumeMu guards the per-conversation in-flight lifecycle-bound
	// resumes and the channel a waiter blocks on until they settle. An
	// approval loop must let the resume a decision started consume its gate
	// before reading the gate again, or it asks the same question twice
	// (plan 522 A2/B3).
	asyncResumeMu       sync.Mutex
	asyncResumeInFlight map[string]int
	asyncResumeSettled  map[string]chan struct{}

	toolApprovalMu   sync.Mutex
	toolApprovalSink turn.ToolApprovalDecisionSink
	// subagentApprovalMu keeps the overlay single-file while several subagents
	// run at once: subagent_fanout dispatches its children concurrently, so two
	// of them can reach an approval gate in the same instant and the user must
	// answer them one after another rather than have one overlay replace the
	// other mid-question.
	subagentApprovalMu sync.Mutex
	userHooks          *hook.Runtime

	// There is no config reload seam here (plan 189): a changed configuration
	// reaches a running session one way — process.Environment.SyncConfigFromDB
	// at the turn boundary — and a hand-edited forebrain.yaml takes effect on
	// restart. The session owns no apply lock because it no longer applies a
	// configuration of its own.
}

// approvalResumeOwner is the process identity the approval-continuation
// lease is claimed under. It is the same owner that vouches for this
// process's runs: one process has one answer to "is it still alive", so the
// continuation fence and the run lease can never disagree about it.
func (s *ChatSession) approvalResumeOwner() string {
	if s == nil || s.runSvc() == nil {
		return ""
	}
	return s.runSvc().Owner
}

// tuiTurnState is one conversation's slice of the surface's turn state (plan
// 522 A3). The fields it replaces were single slots shared by every
// conversation: with two conversations running at once an old turn's cleanup
// detached the new turn's runtime, one turn's hook overwrote another's, and
// every conversation filed its records under whichever run id was noted last.
// One entry per conversation keeps them apart.
type tuiTurnState struct {
	// mu guards every field below. It is also the per-session field lock the
	// run id lives under.
	mu sync.Mutex

	// Turn-scoped state, installed by a turn and cleared at that turn's
	// locked-body end before its foreground lock is released.
	turnBeforeAgent   *tuiTurnHook
	tuiPartialCapture *run.PartialSessionCapture
	tuiStreamAccum    *turn.StreamPartial
	skillDraftNotes   []skillDraftNote

	// Dispatch-scoped state, kept across an approval gate and cleared at the
	// end of the whole dispatch+approval while the foreground lock is still
	// held. An offscreen turn that parked on an approval gate keeps it until
	// the final resume or the cancel retires it.
	inputRT          *run.TurnInputRuntime
	inputQueue       *run.InputQueue
	planReviewCancel *planReviewCancelState

	// turnRunID is the run id the engine assigned to this conversation's
	// latest turn. noteTUIRunID records it before any tool or usage event for
	// that run reaches the surface; the canonical records this surface files
	// itself read it to name the run that produced them. It is NOT cleared at
	// the turn boundary: the final delivered-steer drain runs after the
	// dispatch returned and still belongs to that run. releaseTUIRunID
	// compare-and-deletes it once that drain has finished.
	turnRunID string

	// sideQuestionNotices are unkept /btw outcomes not yet displayed in this
	// conversation. Unlike turn-scoped fields they survive the turn and an
	// offscreen session switch until applySideQuestionOutcomeForRequest acks
	// them or openBtwPanel drains them (plan 541).
	sideQuestionNotices []turn.SideQuestionOutcome
	// sideQuestionNoticeDrained is the bounded tombstone list for outcomes
	// drained through /btw before their queued SideQuestionMsg arrives.
	sideQuestionNoticeDrained []string
}

// tuiTurnHook wraps one turn's before-agent hook so its owner can clear it
// without a function comparison (Go funcs are not comparable).
type tuiTurnHook struct {
	fn func(ctx context.Context, runID string) error
}

// planReviewCancelState wraps a plan review's cancel func the same way.
type planReviewCancelState struct {
	actionID string
	cancel   context.CancelFunc
}

// tuiTurnStateFor returns the state for one conversation, creating it lazily.
func (s *ChatSession) tuiTurnStateFor(sessionID string) *tuiTurnState {
	sid := strings.TrimSpace(sessionID)
	s.tuiTurnStatesMu.Lock()
	defer s.tuiTurnStatesMu.Unlock()
	if s.tuiTurnStates == nil {
		s.tuiTurnStates = map[string]*tuiTurnState{}
	}
	st := s.tuiTurnStates[sid]
	if st == nil {
		st = &tuiTurnState{}
		s.tuiTurnStates[sid] = st
	}
	return st
}

// peekTUISessionState returns the state for one conversation without creating
// one.
func (s *ChatSession) peekTUISessionState(sessionID string) *tuiTurnState {
	if s == nil {
		return nil
	}
	s.tuiTurnStatesMu.Lock()
	defer s.tuiTurnStatesMu.Unlock()
	return s.tuiTurnStates[strings.TrimSpace(sessionID)]
}

// LiveRunFor reports the run this process is still executing for one
// conversation, when it is running: the run a switch back attaches to (plan 522
// B3). A run parked on an approval is not one of these — it has no executor to
// attach to, and the approval re-ask is what reaches it.
func (s *ChatSession) LiveRunFor(sessionID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return "", false
	}
	ctl := s.tuiController()
	if ctl == nil {
		return "", false
	}
	runID, phase, ok := ctl.Find(sid)
	if !ok || phase != run.Running || strings.TrimSpace(runID) == "" {
		return "", false
	}
	return strings.TrimSpace(runID), true
}

// WaitForLiveRun blocks until the run this conversation adopted is no longer
// running, or the wait is cancelled. It starts nothing: the run it waits for
// already has its executor, outside this loop (plan 522 B3).
func (s *ChatSession) WaitForLiveRun(ctx context.Context, sessionID, runID string) error {
	runID = strings.TrimSpace(runID)
	if s == nil || runID == "" {
		return nil
	}
	ticker := time.NewTicker(attachedRunPollInterval)
	defer ticker.Stop()
	for {
		if current, ok := s.LiveRunFor(sessionID); !ok || current != runID {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// beginParkedApprovalAsk claims the right to put one conversation's parked
// approval on screen, reporting false when another restore already holds it.
func (s *ChatSession) beginParkedApprovalAsk(sessionID string) bool {
	if s == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	s.approvalAskingMu.Lock()
	defer s.approvalAskingMu.Unlock()
	if s.approvalAsking == nil {
		s.approvalAsking = map[string]bool{}
	}
	if s.approvalAsking[sid] {
		return false
	}
	s.approvalAsking[sid] = true
	return true
}

// endParkedApprovalAsk releases the claim a finished restore held, so a later
// switch back can ask about a gate that arrived since.
func (s *ChatSession) endParkedApprovalAsk(sessionID string) {
	if s == nil {
		return
	}
	s.approvalAskingMu.Lock()
	defer s.approvalAskingMu.Unlock()
	delete(s.approvalAsking, strings.TrimSpace(sessionID))
}

// backgroundTurnQueue is one conversation's FIFO of detached wakes and the
// worker draining it (plan 522 B1). pending is empty and worker false exactly
// when the conversation has no entry in backgroundTurnQueues.
type backgroundTurnQueue struct {
	pending []process.PeerPrompt
	// worker is true while a goroutine is draining this queue. A wake that
	// arrives meanwhile is appended behind what is already running, so one
	// conversation's wakes never run side by side.
	worker bool
}

// StartBackgroundPeerTurn queues one detached wake for a conversation this
// terminal is not showing and starts that conversation's worker when none is
// draining it (plan 522 B1). It reports false when this surface cannot run one
// — no attached UI, or a closed lifetime — which leaves the caller's
// drop-and-log as the answer.
//
// The wake runs through DispatchPeerTurn, the same entry the on-screen peer turn
// uses, so it takes the conversation's Foreground slot, writes the prompt row
// with the sender's origin, and files its records under the conversation. No
// second executor exists: a conversation's turns are serialized by its own
// Foreground slot, and this queue is only the order they enter it.
func (s *ChatSession) StartBackgroundPeerTurn(prompt process.PeerPrompt) bool {
	if s == nil {
		return false
	}
	sid := strings.TrimSpace(prompt.SessionID)
	if sid == "" {
		return false
	}
	s.tuiMu.Lock()
	attached := s.uiNotify != nil
	s.tuiMu.Unlock()
	if !attached {
		// Nothing could paint it and nothing would reach the loop that owns the
		// transcript: a surface with no UI runs no background turn.
		return false
	}
	prompt.SessionID = sid
	s.backgroundTurnMu.Lock()
	if s.backgroundTurnQueues == nil {
		s.backgroundTurnQueues = map[string]*backgroundTurnQueue{}
	}
	q := s.backgroundTurnQueues[sid]
	if q == nil {
		q = &backgroundTurnQueue{}
		s.backgroundTurnQueues[sid] = q
	}
	q.pending = append(q.pending, prompt)
	if q.worker {
		s.backgroundTurnMu.Unlock()
		return true
	}
	q.worker = true
	s.backgroundTurnMu.Unlock()
	ctx := s.sessionLifecycleContext()
	s.backgroundTurnWG.Add(1)
	go s.drainBackgroundPeerTurns(ctx, sid)
	return true
}

// drainBackgroundPeerTurns runs one conversation's queued wakes in arrival
// order until the queue is empty, then removes the conversation's entry and
// leaves. The exit is decided under the same mutex an enqueue takes, so a wake
// that arrives while the worker is deciding is either queued behind a worker
// that stays, or starts a fresh one — never left waiting for a worker that has
// already gone.
func (s *ChatSession) drainBackgroundPeerTurns(ctx context.Context, sessionID string) {
	defer s.backgroundTurnWG.Done()
	for {
		s.backgroundTurnMu.Lock()
		q := s.backgroundTurnQueues[sessionID]
		if q == nil || len(q.pending) == 0 {
			if q != nil {
				q.worker = false
			}
			delete(s.backgroundTurnQueues, sessionID)
			s.backgroundTurnMu.Unlock()
			return
		}
		prompt := q.pending[0]
		q.pending = q.pending[1:]
		if len(q.pending) == 0 {
			q.pending = nil
		}
		s.backgroundTurnMu.Unlock()
		if err := s.DispatchPeerTurn(ctx, sessionID, prompt.Text, prompt.Origin); err != nil {
			// The sender was answered as delivered when the wake was accepted,
			// so the log line is the only account of a turn that did not run.
			slog.Warn("background peer turn failed",
				"msg_id", prompt.MsgID, "session_id", sessionID, "err", err)
		}
	}
}

// pendingBackgroundPeerTurns reports how many wakes one conversation still has
// queued or running. Tests read it; production only ever queues.
func (s *ChatSession) pendingBackgroundPeerTurns(sessionID string) int {
	if s == nil {
		return 0
	}
	s.backgroundTurnMu.Lock()
	defer s.backgroundTurnMu.Unlock()
	q := s.backgroundTurnQueues[strings.TrimSpace(sessionID)]
	if q == nil {
		return 0
	}
	return len(q.pending)
}

// waitBackgroundPeerTurns blocks until every background worker has left. It is
// the test's way to settle the queue; Close does not wait, because a worker
// waiting on a Foreground slot is released by the lifetime context it holds.
func (s *ChatSession) waitBackgroundPeerTurns() {
	if s == nil {
		return
	}
	s.backgroundTurnWG.Wait()
}

// IsBackgroundConversation reports whether one conversation is work this
// process is still doing: its own turn is live, a subagent it dispatched is
// live, or a background process it started is still running (plan 522 B1).
// It is the second half of the off-screen wake predicate — the first being the
// prompt's own BackgroundWork — so a wake for a conversation nobody is looking
// at runs when it is work this process owes, and is dropped otherwise.
func (s *ChatSession) IsBackgroundConversation(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return false
	}
	if ctl := s.tuiController(); ctl != nil {
		for _, live := range ctl.LiveRuns() {
			if !run.IsLivePhase(live.Phase) {
				continue
			}
			// A conversation's own turn, or the child runs it dispatched: a
			// subagent's run is tagged with the conversation it serves, never
			// with the worker session it runs in.
			if strings.TrimSpace(live.SessionID) == sid || strings.TrimSpace(live.ParentSessionID) == sid {
				return true
			}
		}
	}
	return s.runningProcessIn(sid)
}

// runningProcessIn reports whether a background process this harness process
// started for sessionID is still running (plan 518). An exited process is not
// running, so a completion note cannot ride this: it rides the prompt's own
// BackgroundWork instead.
//
// ListBackgroundProcesses is the read-only 518 view of every running process
// across the base runner and the pooled project runners — the conversations of
// this process that no single tool state holds.
func (s *ChatSession) runningProcessIn(sessionID string) bool {
	if s == nil || s.Env == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	for _, info := range s.Env.ListBackgroundProcesses() {
		if info.Running && strings.TrimSpace(info.SessionID) == sid {
			return true
		}
	}
	return false
}

// tuiTurnStatesSnapshot returns the per-conversation states currently tracked,
// for the few operations that answer for every conversation at once (an
// unscoped cancel, and finding the conversation a plan review answers).
func (s *ChatSession) tuiTurnStatesSnapshot() []*tuiTurnState {
	s.tuiTurnStatesMu.Lock()
	defer s.tuiTurnStatesMu.Unlock()
	out := make([]*tuiTurnState, 0, len(s.tuiTurnStates))
	for _, st := range s.tuiTurnStates {
		if st != nil {
			out = append(out, st)
		}
	}
	return out
}

// sessionLifecycleContext is the context background resumes wait on, created
// on first use and cancelled by Close.
func (s *ChatSession) sessionLifecycleContext() context.Context {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.lifecycleCtx == nil {
		s.lifecycleCtx, s.lifecycleCancel = context.WithCancel(context.Background())
	}
	return s.lifecycleCtx
}

// cancelSessionLifecycle ends every wait this session still has outstanding.
// Close calls it before tearing the environment down; a test that drives an
// async resume calls it to cancel the wait the way closing the TUI does.
func (s *ChatSession) cancelSessionLifecycle() {
	if s == nil {
		return
	}
	s.lifecycleMu.Lock()
	cancel := s.lifecycleCancel
	s.lifecycleMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// OpenChatSessionWithConfigForProject opens a session using a fixed launch cwd,
// deriving trust-based sandbox defaults before startup checks and Runner.Load.
func OpenChatSessionWithConfigForProject(ctx context.Context, cfg appcfg.Root, cwd string) (*ChatSession, error) {
	return openProcessChatSession(ctx, &cfg, cwd, nil)
}

// OpenChatSessionForProject opens a session whose configuration the runtime
// composes itself — the file's startup sections plus the database's runtime
// sections (plan 187). The interactive surface used to hand Resolve()'s file
// copy in to save a parse; once the legacy import empties the file that copy
// holds only the startup sections, so the session (and its per-turn
// configuration sync) runs on the composed source instead.
func OpenChatSessionForProject(ctx context.Context, cwd string) (*ChatSession, error) {
	return openProcessChatSession(ctx, nil, cwd, nil)
}

// ErrResumeForeignProject reports a resume for a conversation bound to a
// project other than this process's launch directory.
type ErrResumeForeignProject struct {
	Name string
	Root string
}

func (e ErrResumeForeignProject) Error() string {
	return "resume: conversation belongs to project " + strings.TrimSpace(e.Name) +
		" at " + strings.TrimSpace(e.Root)
}

// ErrResumeProjectMissing reports a resume whose conversation's project
// directory is gone from disk.
type ErrResumeProjectMissing struct {
	Root string
}

func (e ErrResumeProjectMissing) Error() string {
	return "resume: project directory is gone: " + strings.TrimSpace(e.Root)
}

// ErrResumeNoProject reports a resume for a project-less conversation: on the
// interactive surface only a primary-agent skill-workshop task is born without
// a project.
type ErrResumeNoProject struct {
	SessionID string
}

func (e ErrResumeNoProject) Error() string {
	return "resume: conversation has no project: " + strings.TrimSpace(e.SessionID)
}

// projectStoreFor builds the project store for the active primary agent, or
// nil when this surface has no project registry (a bare test fixture).
func (s *ChatSession) projectStoreFor() *state.ProjectStore {
	if s == nil || s.Env == nil || s.Env.SQL == nil {
		return nil
	}
	return state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName)
}

// SessionProjectType is the type a conversation was born with, coding when
// it cannot be read.
func (s *ChatSession) SessionProjectType(sessionID string) string {
	store := s.projectStoreFor()
	if store == nil {
		return state.ProjectTypeCoding
	}
	pt, err := store.SessionProjectType(context.Background(), sessionID)
	if err != nil || strings.TrimSpace(pt) == "" {
		return state.ProjectTypeCoding
	}
	return pt
}

// batchSession reports whether a conversation is a batch execution: a
// conversation in a batch project is one nobody types into (plan 152).
func (s *ChatSession) batchSession(sessionID string) bool {
	return s.SessionProjectType(sessionID) == state.ProjectTypeBatch
}

// BatchProject reports whether the launch project is a batch project. The
// project's current type is what it says, not a conversation's frozen one: the
// viewer's read-only rule is the project's, and a project whose type was
// edited away stops being one.
func (s *ChatSession) BatchProject(ctx context.Context) bool {
	if s == nil {
		return false
	}
	projectID := strings.TrimSpace(s.ProjectID)
	if projectID == "" {
		return false
	}
	store := s.projectStoreFor()
	if store == nil {
		return false
	}
	p, err := store.Get(ctx, projectID)
	if err != nil {
		return false
	}
	return state.NormalizeProjectType(p.ProjectType) == state.ProjectTypeBatch
}

// ProjectTypeSnapshot is what /project shows: the launch project as it stands
// now and the type the conversation on screen was born with. Born is false
// while that conversation has no session row: it has frozen nothing and follows
// the project's current type.
type ProjectTypeSnapshot struct {
	ProjectID, Name, ProjectType string
	SessionType                  string
	Born                         bool
}

// ProjectTypeState reads the snapshot /project displays. A surface with no
// project registry has nothing to show, and says so with an error rather than
// an empty snapshot.
func (s *ChatSession) ProjectTypeState(ctx context.Context, sessionID string) (ProjectTypeSnapshot, error) {
	store := s.projectStoreFor()
	if store == nil {
		return ProjectTypeSnapshot{}, fmt.Errorf("this session has no project registry")
	}
	projectID := strings.TrimSpace(s.ProjectID)
	if projectID == "" {
		return ProjectTypeSnapshot{}, nil
	}
	p, err := store.Get(ctx, projectID)
	if err != nil {
		return ProjectTypeSnapshot{}, err
	}
	sessionType, born, err := store.SessionProjectTypeKnown(ctx, sessionID)
	if err != nil {
		return ProjectTypeSnapshot{}, err
	}
	st := ProjectTypeSnapshot{
		ProjectID:   p.ID,
		Name:        p.Name,
		ProjectType: state.NormalizeProjectType(p.ProjectType),
		Born:        born,
	}
	if born {
		st.SessionType = state.NormalizeProjectType(sessionType)
	}
	return st, nil
}

// SetProjectType changes the project's type and answers what to tell the
// operator. A conversation that has not started is re-bound to the new type's
// runner: its first turn freezes the project's current type in its row, so the
// runner that serves it has to be that type's as well. A conversation that is
// already born keeps the runner it froze with — the change reaches the
// conversations started after it.
//
// Nothing here writes a trust record, and nothing checks for one: a batch
// project needs none (owner 2026-11-25).
func (s *ChatSession) SetProjectType(ctx context.Context, sessionID, projectType string) (string, error) {
	store := s.projectStoreFor()
	if store == nil {
		return "", fmt.Errorf("this session has no project registry")
	}
	projectID := strings.TrimSpace(s.ProjectID)
	if projectID == "" {
		return "", fmt.Errorf("this conversation has no project")
	}
	current, err := store.Get(ctx, projectID)
	if err != nil {
		return "", fmt.Errorf("project type was not changed: %w", err)
	}
	sandboxDefault := appcfg.BatchSection{}.EffectiveSandboxDefault()
	if cfg := s.cfg(); cfg != nil {
		sandboxDefault = cfg.Batch.EffectiveSandboxDefault()
	}
	in, err := process.ProjectTypeInput(current.ProjectType, projectType, sandboxDefault)
	if err != nil {
		return "", fmt.Errorf("project type was not changed: %w", err)
	}
	// Read before the write: if a transaction creates the row between the two
	// (a queued follow-up message), that row freezes the NEW type, and only a
	// re-bind keeps the runner consistent with it. Reading after the write would
	// take such a conversation for a born one and leave it on the old entry.
	sessionType, born, err := store.SessionProjectTypeKnown(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("project type was not changed: %w", err)
	}
	updated, err := store.Update(ctx, projectID, in)
	if err != nil {
		return "", fmt.Errorf("project type was not changed: %w", err)
	}
	if !born {
		r, bindErr := s.Env.RebindConversation(ctx, sessionID, projectID)
		if bindErr != nil {
			err = fmt.Errorf("project type changed, but the conversation's runtime was not re-bound: %w", bindErr)
		} else if r != nil {
			_ = r.ReconcileSessionMCP()
			s.WatchMCPStartup(sessionID)
		}
	}
	return projectTypeReply(sessionType, born, state.NormalizeProjectType(updated.ProjectType)), err
}

// BatchFolderProject reports whether dir is the root of a batch project this
// agent has registered (plans/216 §3.5). The launch asks before the folder is
// adopted as a project, so the answer comes from the registry by root rather
// than from the launch project the session does not have yet.
func (s *ChatSession) BatchFolderProject(dir string) bool {
	if s == nil || strings.TrimSpace(dir) == "" {
		return false
	}
	store := s.projectStoreFor()
	if store == nil {
		return false
	}
	root, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return false
	}
	p, ok, err := store.GetByRoot(context.Background(), filepath.Clean(root))
	if err != nil || !ok {
		return false
	}
	return state.NormalizeProjectType(p.ProjectType) == state.ProjectTypeBatch
}

// LatestBatchExecution is the session of the most recently updated task's
// latest execution in the launch project, "" when there is none. It is what
// the terminal opens with in a batch project: the newest thing that happened,
// replayed read-only.
func (s *ChatSession) LatestBatchExecution(ctx context.Context) string {
	if s == nil {
		return ""
	}
	projectID := strings.TrimSpace(s.ProjectID)
	if projectID == "" {
		return ""
	}
	store := s.projectStoreFor()
	if store == nil {
		return ""
	}
	// The task list is ordered by the task's own activity, so the first row is
	// the task that moved last and its latest execution is that activity.
	rows, _, err := store.ListTasksPage(ctx, projectID, state.ListTasksOptions{}, 1, 0)
	if err != nil || len(rows) == 0 {
		return ""
	}
	return strings.TrimSpace(rows[0].Latest.SessionID)
}

// AdoptLaunchProject registers this session's launch directory as a project
// for the active primary agent (creating the row when none exists) and points
// the session and its session-store default at it: conversations started here
// are filed under the directory they were launched in, and /resume lists that
// project's conversations.
//
// The directory is taken as given — the same boundary the launch resolved
// (R2). It is called at launch and after every primary-agent switch, because
// each primary agent is its own tenant and holds its own project rows.
func (s *ChatSession) AdoptLaunchProject(ctx context.Context) error {
	if s == nil || s.Env == nil || strings.TrimSpace(s.WorkingDir) == "" {
		return nil
	}
	store := s.projectStoreFor()
	if store == nil {
		return nil
	}
	project, _, err := store.FindOrCreateByRoot(ctx, strings.TrimSpace(s.WorkingDir), state.CreateProjectInput{
		ResourceAccess: true,
	})
	if err != nil {
		return err
	}
	s.ProjectID = project.ID
	if sessStore := s.sessStore(); sessStore != nil {
		sessStore.ConfigureProjectDefault(project.ID)
	}
	return nil
}

// ResumeOnLaunchProject verifies a conversation being resumed belongs to this
// process's launch directory and adopts its project, so /resume lists that
// project's conversations and new sessions in this surface are filed under it.
//
// It returns nil when the conversation may be resumed, including for a session
// id with no row: that case has no project to check, and the ordinary resume
// path reports the missing session itself. A typed refusal means the launch
// must stop instead.
func (s *ChatSession) ResumeOnLaunchProject(ctx context.Context, sessionID string) error {
	if s == nil || s.Env == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	sessStore := s.sessStore()
	if sessStore == nil {
		return nil
	}
	exists, err := sessStore.HasSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	store := s.projectStoreFor()
	if store == nil {
		return nil
	}
	project, ok, err := store.ProjectForSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrResumeNoProject{SessionID: sessionID}
	}
	if !sameProjectContextPath(project.Root, s.WorkingDir) {
		return ErrResumeForeignProject{Name: project.Name, Root: project.Root}
	}
	if info, statErr := os.Stat(strings.TrimSpace(project.Root)); statErr != nil || !info.IsDir() {
		return ErrResumeProjectMissing{Root: project.Root}
	}
	s.ProjectID = project.ID
	sessStore.ConfigureProjectDefault(project.ID)
	return nil
}

// WorkspaceTrustPending reports whether the launch folder still needs a trust
// decision, and which folder that is. A recorded decision either way — trusted,
// or declined on the project page — ends the question.
func (s *ChatSession) WorkspaceTrustPending() (folder string, pending bool, err error) {
	if s == nil {
		return "", false, nil
	}
	folder = strings.TrimSpace(s.LaunchProject.Project.Root)
	if folder == "" {
		return "", false, nil
	}
	level, err := safety.TrustLevel(s.home(), safety.Project{Root: folder})
	if err != nil {
		return "", false, err
	}
	return folder, level == safety.LevelUnknown, nil
}

// TrustWorkspace records the launch folder as trusted and has the environment
// adopt the decision, so what was derived from "not decided yet" (a read-only
// sandbox among it) is derived again.
func (s *ChatSession) TrustWorkspace() error {
	if s == nil {
		return nil
	}
	folder := strings.TrimSpace(s.LaunchProject.Project.Root)
	if folder == "" {
		return nil
	}
	if err := safety.MarkTrusted(s.home(), safety.Project{Root: folder}); err != nil {
		return err
	}
	if err := s.Env.AdoptLaunchTrust(); err != nil {
		return err
	}
	s.LaunchProject = s.Env.LaunchProject
	s.refreshSandboxRuntime()
	return nil
}

func (s *ChatSession) projectContextPreHook(ctx context.Context, phase string, hc hook.HookContext, text string) (hook.PreHookResult, error) {
	out := hook.PreHookResult{Text: text}
	if s == nil {
		return out, nil
	}
	cwd := strings.TrimSpace(s.WorkingDir)
	if cwd == "" {
		return out, nil
	}
	// Under the project model the launch directory IS the project root (R2):
	// it is taken as given, never walked up to a .git ancestor.
	projectRoot := cwd
	currentWorkingDir, ok := terminalCurrentWorkingDir()
	if !ok {
		return out, nil
	}
	lines := []string{
		"<project_context>",
		"project_root: " + projectRoot,
		"current_working_directory: " + currentWorkingDir,
		"Use project_root for project-relative shell commands and file paths. Do not assume /workspace/forebrain or any other container path unless it is explicitly shown here.",
		"Pasted screenshots and images are saved under " + filepath.Join(projectRoot, ".forebrain", "attachments") + " (not ~/.forebrain/attachments). To re-open a user's screenshot from disk, use its [Image: source: ...] path or that directory; never guess ~/.forebrain/attachments.",
	}
	if sameProjectContextPath(currentWorkingDir, projectRoot) {
		lines = append(lines, "The terminal is already at project_root; run project-root commands without `cd "+projectRoot+" &&`.")
	}
	lines = append(lines, "</project_context>")
	out.SystemAddendum = strings.Join(lines, "\n")
	return out, nil
}

func terminalCurrentWorkingDir() (string, bool) {
	wd, err := projectContextGetwd()
	if err != nil || strings.TrimSpace(wd) == "" {
		return "", false
	}
	return wd, true
}

func sameProjectContextPath(a, b string) bool {
	aa := normalizeProjectContextPath(a)
	bb := normalizeProjectContextPath(b)
	return aa != "" && bb != "" && aa == bb
}

func normalizeProjectContextPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if runtime.GOOS == "darwin" {
		switch {
		case path == "/var":
			path = "/private/var"
		case strings.HasPrefix(path, "/var/"):
			path = "/private" + path
		case path == "/tmp":
			path = "/private/tmp"
		case strings.HasPrefix(path, "/tmp/"):
			path = "/private" + path
		case path == "/etc":
			path = "/private/etc"
		case strings.HasPrefix(path, "/etc/"):
			path = "/private" + path
		}
	}
	if eval, err := filepath.EvalSymlinks(path); err == nil && strings.TrimSpace(eval) != "" {
		path = filepath.Clean(eval)
	}
	return path
}

func (s *ChatSession) ResumeSession(ctx context.Context, sessionID string) (string, string, string, error) {
	if s == nil || s.sessStore() == nil {
		return "", "", "", fmt.Errorf("session store unavailable")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", "", "", fmt.Errorf("session id required")
	}
	ok, err := s.sessStore().HasSession(ctx, sid)
	if err != nil {
		return "", "", "", err
	}
	if !ok {
		return "", "", "", fmt.Errorf("resume: no session matches %q", sid)
	}
	title := sid
	if t, err := s.sessStore().SessionTitle(ctx, sid); err == nil && t != "" {
		title = t
	}
	if err := s.sessStore().Ensure(ctx, sid, title); err != nil {
		return "", "", "", err
	}
	warning, err := s.ActivateSessionModel(ctx, sid)
	if err != nil {
		return "", "", "", err
	}
	return sid, title, warning, nil
}

// ActivateSessionModel puts the runner on sessionID's own model selection:
// a stored choice is restored exactly, a session without one resets to the
// config default, and a stored choice the config no longer offers falls back
// to the default with a non-fatal warning. Every fatal path restores the
// outgoing selection first, so an aborted switch leaves the outgoing session
// and its runtime intact.
//
// Entering a conversation is a session opening, so the model choice and the
// MCP half are settled in the same load: the servers the configuration
// changed are reconciled in the conversation being entered rather than one
// session later.
func (s *ChatSession) ActivateSessionModel(ctx context.Context, sessionID string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("session unavailable")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", fmt.Errorf("session id required")
	}
	store := s.sessStore()
	r := s.runner()
	if store == nil || r == nil {
		// A surface assembled without a runner (or a store) is the documented
		// no-op configuration run.Run also accepts: there is no live model to
		// activate and no stored selection to restore.
		return "", nil
	}
	outgoing := run.PrimaryModelSelection(r)
	sel, hasRow, err := store.SessionModelSelection(ctx, sid)
	if err != nil {
		return "", err
	}
	if !hasRow {
		// The engine's one row-less rule: a conversation that has not started
		// opens on the model its first turn will adopt, an older session on
		// the live configured default. A session outside the D8 scope opens on
		// the config default, as it always did.
		if sel := run.RowLessSessionModel(r, store, sid); sel.Set {
			if err := r.OpenSession(sel); err != nil {
				return "", s.restoreAfterActivationFailure(r, outgoing, err)
			}
			return "", nil
		}
		if err := r.OpenSession(run.PrimaryModelState{}); err != nil {
			return "", s.restoreAfterActivationFailure(r, outgoing, err)
		}
		return "", nil
	}
	err = r.OpenSession(run.PrimaryModelState{Set: true, Provider: sel.Provider, Model: sel.Model, Effort: sel.Effort})
	if err == nil {
		return "", nil
	}
	if !run.IsPrimaryModelNotConfigured(err) {
		return "", s.restoreAfterActivationFailure(r, outgoing, err)
	}
	// The stored pair is gone from the config. The conversation still opens —
	// on the config's default, which is resolvable (a dangling default_model
	// never passes the loader) — so /model stays reachable and the user can
	// re-choose. The stored row is NOT overwritten: the choice is the user's,
	// and the next message fails at turn entry with the same diagnosis rather
	// than silently changing models under them.
	if resetErr := r.OpenSession(run.PrimaryModelState{}); resetErr != nil {
		return "", s.restoreAfterActivationFailure(r, outgoing, fmt.Errorf("%v (opening on the default then failed: %w)", err, resetErr))
	}
	slog.Error("session model no longer configured; the session opens on the default and the next message will be refused",
		"session_id", sid,
		"stored_provider", strings.TrimSpace(sel.Provider),
		"stored_model", strings.TrimSpace(sel.Model),
		"hint", "re-select with /model")
	return fmt.Sprintf("The model saved for this conversation (%s / %s) is no longer configured; your next message will be refused until you choose one with /model.", sel.Provider, sel.Model), nil
}

// restoreAfterActivationFailure rebuilds the outgoing selection a fatal
// activation error interrupted, wrapping the original error as
// runtime-uncertain when even that restoration fails.
func (s *ChatSession) restoreAfterActivationFailure(r *run.Runner, outgoing run.PrimaryModelState, cause error) error {
	var restoreErr error
	if outgoing.Set {
		effort := outgoing.Effort
		restoreErr = r.SetPrimaryModel(outgoing.Provider, outgoing.Model, &effort)
	} else {
		restoreErr = r.ResetPrimaryModel()
	}
	if restoreErr == nil {
		return cause
	}
	return run.NewRuntimeUncertainError(cause, restoreErr)
}

// PendingProjectServers lists the project's MCP servers and language servers
// that nobody has decided about yet — MCP first, in file order, then language
// servers by id — for the project-servers panel. A surface asks for them
// before it enters a conversation, because the answer is what the
// conversation's own reconcile reads: an entry allowed here is up in the
// session being entered rather than one session later.
func (s *ChatSession) PendingProjectServers() []projectServerItem {
	r := s.runner()
	deps := s.deps()
	if r == nil || deps == nil {
		return nil
	}
	var items []projectServerItem
	for _, entry := range process.PendingProjectMCPConsents(r.WorkspaceRoot, deps.LaunchProject) {
		items = append(items, projectServerItem{
			Kind:        projectServerMCP,
			Name:        entry.Name,
			Detail:      entry.Detail,
			Fingerprint: entry.Fingerprint,
		})
	}
	for _, entry := range process.PendingProjectLSPConsents(r.WorkspaceRoot, deps.LaunchProject) {
		items = append(items, projectServerItem{
			Kind:        projectServerLSP,
			Name:        entry.ID,
			Detail:      entry.Detail,
			Fingerprint: entry.Fingerprint,
		})
	}
	return items
}

// DecideProjectServers records the panel's answer for exactly the items it
// showed, bound to the fingerprints they had.
func (s *ChatSession) DecideProjectServers(items []projectServerItem, answer projectServersAnswer) error {
	r := s.runner()
	deps := s.deps()
	if r == nil || deps == nil {
		return nil
	}
	if len(answer.Allowed) != len(items) {
		return fmt.Errorf("project servers answer covers %d of %d items", len(answer.Allowed), len(items))
	}
	d := process.ProjectServersDecision{AlwaysAllow: answer.AlwaysAllow}
	for i, item := range items {
		choice := process.ProjectServerChoice{Name: item.Name, Fingerprint: item.Fingerprint, Allow: answer.Allowed[i]}
		switch item.Kind {
		case projectServerMCP:
			d.MCP = append(d.MCP, choice)
		case projectServerLSP:
			d.LSP = append(d.LSP, choice)
		}
	}
	return process.DecideProjectServers(r.WorkspaceRoot, deps.LaunchProject, d)
}

// ReconcileSessionMCP reconciles the MCP half of the conversation's runner
// (sessionRunner): the servers that are up keep their connection and the ones
// that are not are started, so a conversation that is being opened sees the
// configuration as it stands now.
func (s *ChatSession) ReconcileSessionMCP() error {
	r := s.sessionRunner()
	if r == nil {
		return nil
	}
	return r.ReconcileSessionMCP()
}

const tuiBrowseStateSurface = "tui"

func (s *ChatSession) SaveSurfaceBrowseState(ctx context.Context, sessionID string, browse RendererBrowseState) error {
	if s == nil || s.sessStore() == nil {
		return nil
	}
	raw, err := json.Marshal(browse)
	if err != nil {
		return err
	}
	return s.sessStore().SaveSessionUIState(ctx, sessionID, tuiBrowseStateSurface, raw)
}

func (s *ChatSession) LoadSurfaceBrowseState(ctx context.Context, sessionID string) (RendererBrowseState, bool, error) {
	if s == nil || s.sessStore() == nil {
		return RendererBrowseState{}, false, nil
	}
	raw, ok, err := s.sessStore().LoadSessionUIState(ctx, sessionID, tuiBrowseStateSurface)
	if err != nil || !ok {
		return RendererBrowseState{}, ok, err
	}
	var browse RendererBrowseState
	if err := json.Unmarshal(raw, &browse); err != nil {
		return RendererBrowseState{}, false, err
	}
	return browse, true, nil
}

// The session's dependencies all live on process.Environment, which is their
// single owner (P2-8). These accessors are the only way the TUI reaches them,
// so a reload that re-points Environment.Deps is seen everywhere at once.
//
// Each tolerates a nil session and a nil environment because the TUI builds
// partial sessions before Open succeeds and tears them down after Close nils
// Env out; that is the same contract the zero-valued fields used to give.

func (s *ChatSession) deps() *run.Deps {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Deps
}

func (s *ChatSession) home() string {
	d := s.deps()
	if d == nil {
		return ""
	}
	return d.Home
}

// cfg returns the live configuration -- the one the environment owns, not a
// copy. Returning a fabricated empty Root when there is no environment would
// silently swallow every write through it, so a session without one gets nil
// and fails loudly instead.
func (s *ChatSession) cfg() *appcfg.Root {
	d := s.deps()
	if d == nil {
		return nil
	}
	return d.Config()
}

// CopyOnSelectEnabled reports features.copy_on_select as the composed
// configuration resolves it (unset means on). The surface reads it once at
// startup to seed the renderer's flag; later values arrive through
// CopyOnSelectMsg at the turn boundaries.
func (s *ChatSession) CopyOnSelectEnabled() bool {
	return s.cfg().EffectiveFeatures().CopyOnSelect
}

// syncConfigAtBoundary is the turn boundary's configuration sync: it adopts
// the composed configuration and then reports where features.copy_on_select
// now stands. The report is unconditional — even when the composed snapshot
// matches the adopted one and the adoption itself short-circuits — because a
// /config write moves the renderer flag without an adoption, and the boundary
// is where the adopted value gets the last word.
func (s *ChatSession) syncConfigAtBoundary(ctx context.Context) error {
	if err := s.Env.SyncConfigFromDB(ctx); err != nil {
		return err
	}
	s.notifyUI(CopyOnSelectMsg{Enabled: s.cfg().EffectiveFeatures().CopyOnSelect})
	return nil
}

func (s *ChatSession) sandbox() *safety.Manager {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Sandbox
}

func (s *ChatSession) memoryStore() *memory.Store {
	d := s.deps()
	if d == nil {
		return nil
	}
	return d.MemoryStore
}

func (s *ChatSession) sessStore() *state.SessionStore {
	d := s.deps()
	if d == nil {
		return nil
	}
	return d.SessionStore
}

func (s *ChatSession) actionSvc() *state.ActionService {
	d := s.deps()
	if d == nil {
		return nil
	}
	return d.Actions
}

func (s *ChatSession) runner() *run.Runner {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Runner
}

// conversationRunner is the runner sessionID's conversation runs on: its
// project's runner once bound (BindConversationRuntime), else the
// environment's own — a harness with no project registry, or a test fixture.
// Everything that shows or acts on a conversation's MCP servers and language
// servers reads this, never runner(): the environment's own runner hosts none.
func (s *ChatSession) conversationRunner(sessionID string) *run.Runner {
	if s == nil || s.Env == nil {
		return s.runner()
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return s.runner()
	}
	if r, ok := s.Env.BoundRunnerForSession(context.Background(), sid); ok && r != nil {
		return r
	}
	return s.runner()
}

// sessionRunner is conversationRunner for the conversation on screen.
func (s *ChatSession) sessionRunner() *run.Runner {
	return s.conversationRunner(s.currentSessionID())
}

// BindConversationRuntime binds sessionID to this surface's project and makes
// sure its runner exists — which starts its MCP servers — then reconciles that
// runner's MCP half the way a conversation that is beginning does, so a
// configuration change lands here rather than one conversation later.
func (s *ChatSession) BindConversationRuntime(ctx context.Context, sessionID string) error {
	if s == nil || s.Env == nil || s.Env.SQL == nil || strings.TrimSpace(s.ProjectID) == "" {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	r, err := s.Env.BindConversation(ctx, sid, s.ProjectID)
	if err != nil {
		return err
	}
	return r.ReconcileSessionMCP()
}

func (s *ChatSession) pipe() *hook.AgentPipeline {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Hooks
}

func (s *ChatSession) runSvc() *state.RunStore {
	d := s.deps()
	if d == nil {
		return nil
	}
	return d.RunRT
}

// RewindEngine builds the shared rewind engine's dependencies for /rewind: the
// conversation and run stores, and the tool state whose history directory
// holds a rewind's undo snapshots. ResolveScope answers the conversation's
// project scope so the engine can gate the file half: a batch conversation, a
// rootless one, or one whose root directory is gone rewinds the conversation
// alone.
func (s *ChatSession) RewindEngine() *turn.RewindStore {
	if s == nil {
		return nil
	}
	store := s.sessStore()
	if store == nil {
		return nil
	}
	var snap turn.SnapshotWriter
	if r := s.runner(); r != nil {
		if t := r.Tools(); t != nil {
			snap = t
		}
	}
	return &turn.RewindStore{
		Store: store,
		Runs:  s.runSvc(),
		Snap:  snap,
		ResolveScope: func(ctx context.Context, sessionID string) (string, string, error) {
			pt := ""
			ps := s.projectStoreFor()
			if ps != nil {
				if st, born, err := ps.SessionProjectTypeKnown(ctx, sessionID); err == nil && born {
					pt = st
				}
			}
			if pt == "" {
				if r := s.conversationRunner(sessionID); r != nil {
					pt = r.ProjectType()
				} else {
					pt = "coding"
				}
			}
			root := ""
			if ps != nil && strings.TrimSpace(s.ProjectID) != "" {
				if p, err := ps.Get(ctx, s.ProjectID); err == nil {
					root = strings.TrimSpace(p.Root)
				}
			}
			if root == "" {
				root = runnerProjectRoot(s.conversationRunner(sessionID))
			}
			if root != "" {
				if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
					return pt, "", nil
				}
			}
			return pt, root, nil
		},
	}
}

func (s *ChatSession) ctxHook() *assembly.Hook {
	if s == nil {
		return nil
	}
	return s.Env.ContextHook()
}

func (s *ChatSession) Close() error {
	if s == nil {
		return nil
	}
	// A continuation still waiting on a usage limit dies with the terminal:
	// nothing would be left to show it or to run it into.
	if s.Core != nil {
		s.Core.StopAutoContinue()
	}
	// A background resume still waiting for a session's foreground slot dies
	// with the session: nothing would be left to resume into (plan 522 A1).
	s.cancelSessionLifecycle()
	s.ClearUINotify()
	s.stopUINotificationDispatcher()
	// The reaper speaks through this session's publishers; stop it before the
	// environment it reads from and writes to goes away.
	if s.stopAbandonedRunReaper != nil {
		s.stopAbandonedRunReaper()
		s.stopAbandonedRunReaper = nil
	}
	// The peer registration reads the same environment; it goes with the
	// reaper.
	if s.stopPeers != nil {
		s.stopPeers()
		s.stopPeers = nil
	}
	// The browser bridge names this process in its record; it closes before
	// the environment does.
	if s.stopBrowser != nil {
		s.stopBrowser()
		s.stopBrowser = nil
	}
	var errs []error
	if s.Env != nil {
		s.Env.Close()
		s.Env = nil
	}
	return errors.Join(errs...)
}

func (s *ChatSession) ensureSessionStartHooks(sessionID string) {
	if s == nil || s.userHooks == nil || s.sessStore() == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	turns, err := s.sessStore().ListRecentMessages(context.Background(), sid, 1)
	if err != nil || len(turns) > 0 {
		return
	}
	transcriptPath, err := hook.WriteSessionTranscriptArtifact(s.userHooks.StateRoot(), s.sessStore(), sid)
	if err != nil {
		return
	}
	out, err := s.userHooks.ExecuteSessionStart(context.Background(), hook.SessionStartInput{
		BaseInput: hook.BaseInput{
			HookEventName:  hook.EventSessionStart,
			SessionID:      sid,
			TranscriptPath: transcriptPath,
			Cwd:            s.home(),
		},
		Source: "startup",
	})
	if err != nil {
		return
	}
	if strings.TrimSpace(out.InitialUserMessage) != "" {
		_, _ = s.sessStore().Append(context.Background(), sid, "assistant", out.InitialUserMessage)
	}
}

func (s *ChatSession) PrependUINotify(fn func(any)) {
	if s == nil || fn == nil {
		return
	}
	s.tuiMu.Lock()
	prev := s.uiNotify
	s.uiNotify = func(m any) {
		fn(m)
		if prev != nil {
			prev(m)
		}
	}
	s.tuiMu.Unlock()
}

// StartApprovalRecovery drains the decisions of one conversation that were
// committed before a TUI process exited. The durable wait is the continuation
// outbox; the surface calls this once it has opened a session, so recovery both
// has somewhere to send its notifications and knows whose they are.
//
// The session id is the whole point of the entry: recovery does not silently
// tidy rows, it fails the run it recovers and tells the user an approval of
// theirs was interrupted. Draining the machine-wide outbox here greeted a fresh
// session with another conversation's interrupted subagent, and — had the
// continuation been resumable rather than uncertain — would have replayed
// another conversation's tool call into it. Continuations of other sessions
// stay in the outbox for the surface that opens them.
//
// Recovery runs once per session per process: switching to another session
// drains that one, and switching back does not repeat the pass.
func (s *ChatSession) StartApprovalRecovery(sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.approvalRecoveryMu.Lock()
	if s.approvalRecovered == nil {
		s.approvalRecovered = map[string]bool{}
	}
	already := s.approvalRecovered[sid]
	s.approvalRecovered[sid] = true
	s.approvalRecoveryMu.Unlock()
	if already {
		return
	}
	go func() {
		s.recoverResolvedApprovalWaitsOnce(sid)
		timer := time.NewTimer(state.WaitResumeLease + 250*time.Millisecond)
		defer timer.Stop()
		<-timer.C
		s.recoverResolvedApprovalWaitsOnce(sid)
	}()
}

func (s *ChatSession) recoverResolvedApprovalWaitsOnce(sessionID string) {
	if s == nil || s.runSvc() == nil || s.actionSvc() == nil {
		return
	}
	ids, err := s.runSvc().ListResolvedWaitActionIDs(context.Background(), sessionID, 0)
	if err != nil {
		return
	}
	if uncertain, uncertainErr := s.runSvc().ListUncertainResolvedWaits(context.Background(), sessionID, 0); uncertainErr == nil {
		for _, wait := range uncertain {
			s.interruptUncertainTUIApproval(sessionID, wait)
		}
	}
	for _, actionID := range ids {
		action, err := s.actionSvc().Get(context.Background(), actionID)
		if err != nil || action == nil {
			continue
		}
		switch action.Status {
		case state.ActionApproved, state.ActionAnswered:
			s.resumeAfterApproval(context.Background(), actionID)
		case state.ActionDenied:
			s.resumeAfterDenial(context.Background(), actionID)
		case state.ActionCancelled:
			s.abortPendingApproval(sessionID, actionID)
		case state.ActionExpired:
			reason := strings.TrimSpace(action.Error)
			if reason == "" {
				reason = "approval ttl expired"
			}
			s.failRecoveredApproval(sessionID, actionID, reason)
		case state.ActionError:
			s.failRecoveredApproval(sessionID, actionID, action.Error)
		}
	}
}

func (s *ChatSession) interruptUncertainTUIApproval(sessionID string, wait state.Wait) {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(wait.RunID) == "" {
		return
	}
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	bg := context.Background()
	if err := s.runSvc().MarkWaitResumeUncertain(bg, wait.RunID, wait.ActionID); err != nil {
		return
	}
	_ = s.runSvc().SetStatus(bg, wait.RunID, state.RunStatusFailed)
	// This run ends here, with no turn end of its own to settle it: register
	// what it wrote before the frame that lists it. A subagent's run is the
	// seam's own guard's business (it settles nothing for a child).
	if s.Core != nil {
		s.Core.CollectRunDeliverables(bg, sessionID, wait.RunID)
	}
	_ = s.publishTUIRunEvent(bg, sessionID, wait.RunID, "turn_error", event.TurnErrorPayload{Error: reason, Message: reason})
	if strings.TrimSpace(wait.AgentID) != "" {
		run, _ := s.runSvc().GetRun(bg, wait.RunID)
		parentRunID, sid := "", ""
		if run != nil {
			parentRunID, sid = run.ParentRunID, run.SessionID
		}
		_ = s.publishRunEvent(bg, event.NewRunEvent(
			"approval-uncertain:"+wait.ActionID, wait.RunID, sid, event.RunEventSubagentEnded,
			event.SubagentEndedPayload{AgentID: wait.AgentID, AgentType: wait.SubagentType, TaskID: wait.AgentID, Status: "interrupted", Error: reason, ParentRunID: parentRunID, ExecutionID: wait.RunID}, time.Now(),
		))
	}
	s.tuiController().Cancel(wait.RunID, errors.New(reason))
	s.tuiController().Finish(wait.RunID)
}

func (s *ChatSession) failRecoveredApproval(sessionID, actionID, reason string) {
	if s == nil || s.runSvc() == nil {
		return
	}
	runID, _, err := s.runSvc().FindRunByAction(context.Background(), strings.TrimSpace(actionID))
	if err != nil || strings.TrimSpace(runID) == "" {
		return
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "approval action failed"
	}
	bg := context.Background()
	_ = s.runSvc().ClearWait(bg, runID)
	_ = s.runSvc().SetStatus(bg, runID, state.RunStatusFailed)
	// An expired or failed gate leaves this run no later turn end, so its
	// deliverables are settled before the error frame that lists them.
	if s.Core != nil {
		s.Core.CollectRunDeliverables(bg, sessionID, runID)
	}
	// Publishing the turn error is what draws it, live as on replay.
	_ = s.publishTUIRunEvent(bg, sessionID, runID, "turn_error", event.TurnErrorPayload{Error: reason, Message: reason})
	s.tuiController().Cancel(runID, errors.New(reason))
	s.tuiController().Finish(runID)
	s.clearPendingApproval(sessionID)
}

func (s *ChatSession) ClearUINotify() {
	if s == nil {
		return
	}
	s.tuiMu.Lock()
	s.uiNotify = nil
	s.tuiMu.Unlock()
}

// SetViewingSession records the conversation this surface is attached to.
// The event funnel consults it to keep other sessions' events off this
// screen (they still land in their own session's log).
func (s *ChatSession) SetViewingSession(sessionID string) {
	if s == nil {
		return
	}
	s.tuiMu.Lock()
	s.uiSessionID = strings.TrimSpace(sessionID)
	s.tuiMu.Unlock()
	// A conversation coming on screen changes what this process offers to its
	// peers — its record lists the agents of the conversation it shows — so it
	// is written now rather than on the next heartbeat (plan 466). The call is
	// a non-blocking hand-off to the peer loop, never work done here.
	s.peerEnv.RequestPeerRefresh()
}

// currentSessionID is the conversation this surface is painting: the one its
// footer, its /status and the rows it writes describe.
func (s *ChatSession) currentSessionID() string {
	if s == nil {
		return ""
	}
	s.tuiMu.Lock()
	defer s.tuiMu.Unlock()
	return strings.TrimSpace(s.uiSessionID)
}

// sessionModelState is what one conversation runs on, resolved the way its
// next request resolves it: its own stored choice against the live config,
// else the rule a row-less session follows (run.RowLessSessionModel) on the
// runner that turn will run on. A surface that answered this from the base
// runner alone named a model the conversation's requests never go to.
func (s *ChatSession) sessionModelState(sessionID string) run.PrimaryModelState {
	if s == nil || s.Env == nil {
		return run.PrimaryModelState{}
	}
	sid := strings.TrimSpace(sessionID)
	return run.PrimaryModelStateForSession(s.conversationRunner(sid), s.sessStore(), sid)
}

// currentModelNames is the provider/model pair this conversation's requests go
// to — what the footer and /model print.
func (s *ChatSession) currentModelNames() (string, string) {
	st := s.sessionModelState(s.currentSessionID())
	return st.Provider, st.Model
}

// notifyUI appends a foreground-visible notification to ChatSession's
// serialized, nonblocking UI dispatcher. Producers never invoke the surface
// callback directly, so a slow UI sink cannot stall tool execution. FIFO order
// is the order in which producers acquire uiDispatchMu.
func (s *ChatSession) notifyUI(msg any) {
	if s == nil {
		return
	}
	// Preserve the no-sink behavior of the previous direct path: do not retain
	// notifications emitted before a surface installs a callback.
	s.tuiMu.Lock()
	hasSink := s.uiNotify != nil
	s.tuiMu.Unlock()
	if !hasSink {
		return
	}
	s.enqueueUINotification(msg)
}

// notifyUIScoped emits one UI message as belonging to the conversation that
// produced it (plan 522 B2). The conversation rides the surface's notification
// queue beside the message — it is readable through the dispatch scope while
// the message is being delivered — and the main loop stamps it and checks the
// stamp again when it consumes the message: a message queued while its own
// conversation was being looked at cannot land in another one the reader
// switched to in between, which is the case a producer-side check cannot see.
func (s *ChatSession) notifyUIScoped(sessionID string, msg any) {
	if s == nil {
		return
	}
	// Preserve the no-sink behavior of the direct path: do not retain
	// notifications emitted before a surface installs a callback.
	s.tuiMu.Lock()
	hasSink := s.uiNotify != nil
	s.tuiMu.Unlock()
	if !hasSink {
		return
	}
	s.enqueueUINotificationScope(strings.TrimSpace(sessionID), msg)
}

// notifyUIForSession paints one event-funnel message when it belongs to the
// conversation this surface is looking at. Empty sessionID (an event from
// before any conversation started) and an unattached surface paint as they
// always did; anything else for another session stays in that session's log
// alone.
//
// The drop here is the fast path of the consumer-time filter, not the only
// defense (plan 522 B2): the message that does pass is stamped with its
// conversation, and the main loop checks the stamp again when it consumes the
// message — by then the person may have switched to another conversation.
func (s *ChatSession) notifyUIForSession(sessionID string, msg any) {
	s.tuiMu.Lock()
	viewing := s.uiSessionID
	s.tuiMu.Unlock()
	sid := strings.TrimSpace(sessionID)
	if viewing != "" && sid != "" && sid != viewing {
		return
	}
	s.notifyUIScoped(sid, msg)
}

func (s *ChatSession) enqueueUINotification(msg any) {
	s.enqueueUINotificationScope("", msg)
}

// enqueueUINotificationScope queues one message together with the conversation
// it was produced for ("" when the producer named none). The scope is the queue
// entry's own field: the surface callback still receives the message itself, so
// nothing that reads notifications sees an envelope it never saw before
// (plan 522 B2).
func (s *ChatSession) enqueueUINotificationScope(sessionID string, msg any) {
	if s == nil {
		return
	}
	s.uiDispatchMu.Lock()
	if s.uiDispatchStopped {
		s.uiDispatchMu.Unlock()
		return
	}
	if !s.uiDispatchStarted {
		s.uiDispatchWake = make(chan struct{}, 1)
		s.uiDispatchStop = make(chan struct{})
		s.uiDispatchStarted = true
		go s.runUINotificationDispatcher(s.uiDispatchWake, s.uiDispatchStop)
	}
	if coalesceQueuedToolOutput(s.uiDispatchQueue, msg) {
		// A coalesced delta is the same step, run and agent as the entry it
		// merged into, so that entry's conversation is already its own.
		s.uiDispatchMu.Unlock()
		return
	}
	s.uiDispatchQueue = append(s.uiDispatchQueue, msg)
	s.uiDispatchScopeOf = append(s.uiDispatchScopeOf, strings.TrimSpace(sessionID))
	wake := s.uiDispatchWake
	s.uiDispatchMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// CurrentUINotificationSession names the conversation the notification being
// delivered right now belongs to, or "" when its producer named none. The
// surface callback reads it while it holds the message, which is what lets a
// queue in front of the loop carry the stamp the loop checks at consume time
// (plan 522 B2). It is exact for the synchronous callback the dispatcher runs
// one message at a time.
func (s *ChatSession) CurrentUINotificationSession() string {
	if s == nil {
		return ""
	}
	s.uiDispatchMu.Lock()
	defer s.uiDispatchMu.Unlock()
	return s.uiDispatchScope
}

const (
	maxQueuedLiveOutputBytes = 32 * 1024
	maxUIDispatchQueueItems  = 4096
)

// coalesceQueuedToolOutput replaces an older, not-yet-delivered live preview
// for the same tool step. Output deltas are state snapshots; lifecycle and
// approval notifications are control messages and remain strictly lossless.
func coalesceQueuedToolOutput(queue []any, incoming any) bool {
	msg, ok := incoming.(NewMessageMsg)
	if !ok || !msg.Msg.ToolOutputDelta {
		return false
	}
	stepID := strings.TrimSpace(msg.Msg.StepID)
	runID := strings.TrimSpace(msg.Msg.RunID)
	agentID := strings.TrimSpace(msg.Msg.AgentID)
	for i := len(queue) - 1; i >= 0; i-- {
		current, currentOK := queue[i].(NewMessageMsg)
		if !currentOK || !current.Msg.ToolOutputDelta {
			continue
		}
		if strings.TrimSpace(current.Msg.StepID) != stepID || strings.TrimSpace(current.Msg.RunID) != runID || strings.TrimSpace(current.Msg.AgentID) != agentID {
			continue
		}
		content := current.Msg.Content + msg.Msg.Content
		if len(content) > maxQueuedLiveOutputBytes {
			content = "[queued live output coalesced]\n" + content[len(content)-maxQueuedLiveOutputBytes:]
		}
		msg.Msg.Content = content
		queue[i] = msg
		return true
	}
	// Under an already-overloaded UI, a fresh live preview may be skipped. The
	// bounded completed event will still finalize the tool card.
	return len(queue) >= maxUIDispatchQueueItems
}

func (s *ChatSession) runUINotificationDispatcher(wake <-chan struct{}, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-wake:
		}
		for {
			s.uiDispatchMu.Lock()
			if s.uiDispatchStopped || len(s.uiDispatchQueue) == 0 {
				s.uiDispatchMu.Unlock()
				break
			}
			msg := s.uiDispatchQueue[0]
			s.uiDispatchQueue[0] = nil
			s.uiDispatchQueue = s.uiDispatchQueue[1:]
			scope := ""
			if len(s.uiDispatchScopeOf) > 0 {
				scope = s.uiDispatchScopeOf[0]
				s.uiDispatchScopeOf[0] = ""
				s.uiDispatchScopeOf = s.uiDispatchScopeOf[1:]
			}
			s.uiDispatchDelivering++
			s.uiDispatchScope = scope
			s.uiDispatchMu.Unlock()
			s.dispatchUINotification(msg)
			s.uiDispatchMu.Lock()
			s.uiDispatchDelivering--
			s.uiDispatchScope = ""
			s.uiDispatchMu.Unlock()
		}
	}
}

// FlushUINotifications waits until the worker has handed the surface callback
// every notification enqueued so far. A producer that has finished its work
// calls it before reporting completion, so "the producer is done" and "its
// notifications are no longer in flight" are the same moment for the reader
// on the other side — the surface's own queue, which the callback feeds, is
// then the only place they can still be. It returns early when ctx ends, so a
// surface callback that never returns cannot hang the caller for good.
func (s *ChatSession) FlushUINotifications(ctx context.Context) {
	if s == nil {
		return
	}
	for {
		s.uiDispatchMu.Lock()
		idle := len(s.uiDispatchQueue) == 0 && s.uiDispatchDelivering == 0
		s.uiDispatchMu.Unlock()
		if idle {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Millisecond):
		}
	}
}

func (s *ChatSession) dispatchUINotification(msg any) {
	if s == nil {
		return
	}
	s.tuiMu.Lock()
	fn := s.uiNotify
	s.tuiMu.Unlock()
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			telemetry.Log(s.home(), "tui.ChatSession.uiNotificationDispatcher", r)
		}
	}()
	fn(msg)
}

// stopUINotificationDispatcher prevents future enqueueing and asks the worker
// to stop. It deliberately does not wait: an external UI callback may itself
// be blocked, and Close must never deadlock on that callback.
func (s *ChatSession) stopUINotificationDispatcher() {
	if s == nil {
		return
	}
	s.uiDispatchMu.Lock()
	if s.uiDispatchStopped {
		s.uiDispatchMu.Unlock()
		return
	}
	s.uiDispatchStopped = true
	s.uiDispatchQueue = nil
	s.uiDispatchScopeOf = nil
	stop := s.uiDispatchStop
	started := s.uiDispatchStarted
	s.uiDispatchMu.Unlock()
	if started && stop != nil {
		close(stop)
	}
}

func (s *ChatSession) tuiControlLocked() *run.Controller {
	if s.tuiControl == nil {
		s.tuiControl = run.NewController()
	}
	return s.tuiControl
}

func (s *ChatSession) tuiController() *run.Controller {
	if s == nil {
		return nil
	}
	s.tuiRunMu.Lock()
	defer s.tuiRunMu.Unlock()
	return s.tuiControlLocked()
}

func (s *ChatSession) tuiRunIDLocked(sessionID string) string {
	ctl := s.tuiControlLocked()
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		id, _, ok := ctl.Find(sessionID)
		if ok {
			return id
		}
		return ""
	}
	id, _, _, ok := ctl.Current()
	if ok {
		return id
	}
	return ""
}

func (s *ChatSession) tuiFinish(runID string) {
	if s == nil {
		return
	}
	s.tuiRunMu.Lock()
	ctl := s.tuiControlLocked()
	sessionID := ""
	if st, ok := ctl.Get(runID); ok && st != nil {
		sessionID = strings.TrimSpace(st.SessionID)
	}
	var runRT *run.TurnInputRuntime
	if q, _, ok := ctl.Queue(runID); ok && q != nil {
		runRT = q.Runtime()
	}
	finished := ctl.Finish(runID)
	s.tuiRunMu.Unlock()
	if finished {
		// Only the finished run's own conversation is retired, and only the
		// runtime that run was attached to: a newer turn's runtime for the
		// same conversation is never detached by an old run's finish (plan
		// 522 A3).
		s.discardTUITurnInput(sessionID, runRT)
	}
}

// tuiWait ends the executing run without discarding the queued turn
// input. A tool approval is not a pause in place: the run that hit the gate
// returns RequiresAction and is resumed under the same run ID after the user
// decides. Messages the user queued during that run are held in
// tuiTurnInputRT, so tearing it down here would drop them - they would never
// reach the model, and the composer's queue preview would empty itself as soon
// as it reconciled against the resumed run's fresh runtime. The queue is
// instead discarded at the surface-turn boundary (see DispatchSurfaceTurn).
func (s *ChatSession) tuiWait(runID string) {
	if s == nil {
		return
	}
	s.tuiRunMu.Lock()
	s.tuiControlLocked().WaitApproval(runID)
	s.tuiRunMu.Unlock()
}

// CancelActiveRun stops the work of the conversation this surface shows: its
// own run, the plan review answering its approval gate, and its user shells.
//
// The conversation is the one SetViewingSession recorded. A surface that never
// recorded one runs a single conversation, so there is nothing to scope
// against and every live run of the process is that conversation's.
func (s *ChatSession) CancelActiveRun() bool {
	if s == nil {
		return false
	}
	return s.cancelConversation(s.currentSessionID(), s.currentSessionID() != "")
}

// CancelSessionRun stops one conversation's work — its run, its plan review
// and its user shells — and leaves every other conversation alone. This is the
// per-conversation stop a surface with more than one conversation needs;
// CancelActiveRun is the same thing for the conversation on screen.
func (s *ChatSession) CancelSessionRun(sessionID string) bool {
	return s.cancelConversation(strings.TrimSpace(sessionID), true)
}

// cancelConversation stops one conversation's work. An unscoped cancel (no
// recorded conversation) reaches the process's current run and every user
// shell, which is what a single-conversation surface means; a scoped one
// reaches only what carries that conversation's id.
func (s *ChatSession) cancelConversation(sessionID string, scoped bool) bool {
	if s == nil {
		return false
	}
	// A named cancel with no conversation to name stops nothing: falling back
	// to the process's current run here would cancel a conversation the
	// caller never asked about.
	if sessionID = strings.TrimSpace(sessionID); scoped && sessionID == "" {
		return false
	}
	// The plan review's conversation is read before tuiRunMu is taken: the
	// approval slot has its own lock, and this keeps the two from ever
	// nesting. Both the review's cancel and the input runtime are per
	// conversation state now (plan 522 A3), so the review slot is read for the
	// conversation this cancel names.
	var reviewCancels []context.CancelFunc
	if scoped {
		if cancel := s.planReviewCancelFor(sessionID); cancel != nil {
			reviewCancels = append(reviewCancels, cancel)
		}
	} else {
		reviewCancels = s.allPlanReviewCancels()
	}
	s.tuiRunMu.Lock()
	ctl := s.tuiControlLocked()
	runID := s.tuiRunIDLocked(sessionID)
	var shellCancels []context.CancelFunc
	if scoped {
		shellCancels = userShellCancels(s.tuiUserShells[sessionID])
	} else {
		// The registry is keyed per conversation; with no conversation named,
		// every entry belongs to the one this surface runs.
		for _, executions := range s.tuiUserShells {
			shellCancels = append(shellCancels, userShellCancels(executions)...)
		}
	}
	s.tuiRunMu.Unlock()
	cancelled := false
	if runID != "" {
		// The durable close-out, transcript repair and event all need the
		// conversation the run belongs to. An unscoped cancel names none.
		conv := sessionID
		p := s.parkedApprovalForRun(sessionID, runID)
		if p != nil && strings.TrimSpace(p.SessionID) != "" {
			conv = strings.TrimSpace(p.SessionID)
		} else if conv == "" {
			conv = runSessionFor(ctl, runID)
		}
		viewed := !scoped || sessionID == s.currentSessionID()
		if parkedPhase(ctl, runID) == run.Waiting {
			// A parked run has no executor: cancelling only the controller entry
			// would leave it Finishing forever while its durable wait re-parks the
			// conversation's next turn. Settle it through the parked path.
			if viewed && p != nil {
				cancelled = s.abortPendingApproval(conv, p.ActionID)
			} else {
				cancelled = s.abandonParkedConversation(conv, runID, p, viewed)
			}
			if !cancelled {
				// The gate was answered between the phase check and the settle,
				// so the run is no longer parked and its executor is back: the
				// ordinary cancel is what is left.
				cancelled = ctl.Cancel(runID, context.Canceled)
			}
		} else {
			cancelled = ctl.Cancel(runID, context.Canceled)
		}
	} else if scoped {
		// The conversation's own turn is over, but the subagents it dispatched
		// are still running: those child runs are its remaining work, and there
		// is no own run left for the branch above to cancel.
		for _, live := range ctl.LiveRuns() {
			if live.Kind != run.RunKindSubagent || strings.TrimSpace(live.ParentSessionID) != sessionID {
				continue
			}
			if live.Phase == run.Waiting {
				// A child parked on its gate has no executor, exactly like a
				// parked primary: plain Cancel would leave it Finishing forever.
				if run.AbandonParkedRun(context.Background(), ctl, s.runSvc(), live.RunID) {
					cancelled = true
				}
				continue
			}
			if ctl.Cancel(live.RunID, context.Canceled) {
				cancelled = true
			}
		}
	}
	if len(reviewCancels) > 0 {
		for _, cancel := range reviewCancels {
			cancel()
		}
		cancelled = true
	}
	for _, cancel := range shellCancels {
		cancel()
		cancelled = true
	}
	return cancelled
}

func userShellCancels(executions []*userShellExecution) []context.CancelFunc {
	var out []context.CancelFunc
	for _, exec := range executions {
		if exec != nil && exec.cancel != nil {
			out = append(out, exec.cancel)
		}
	}
	return out
}

// parkedPhase is runID's live phase, or Finished when the controller no longer
// holds it.
func parkedPhase(ctl *run.Controller, runID string) run.Phase {
	if ctl == nil {
		return run.Finished
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID == runID {
			return live.Phase
		}
	}
	return run.Finished
}

// runSessionFor is the conversation a live run belongs to, or "" when the
// controller no longer holds it. An unscoped cancel has no conversation to
// name; the run's durable close-out and transcript repair still need one.
func runSessionFor(ctl *run.Controller, runID string) string {
	if ctl == nil {
		return ""
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID == runID {
			return strings.TrimSpace(live.SessionID)
		}
	}
	return ""
}

// parkedApprovalForRun is the in-memory approval record for a run. The slot is
// per conversation; with no conversation named the surface runs one, so the
// last parked gate is that conversation's.
func (s *ChatSession) parkedApprovalForRun(sessionID, runID string) *chatApprovalResume {
	var p *chatApprovalResume
	if strings.TrimSpace(sessionID) != "" {
		p = s.pendingApprovalFor(sessionID)
	} else {
		p = s.newestPendingApproval()
	}
	if p == nil || strings.TrimSpace(p.RunID) != strings.TrimSpace(runID) {
		return nil
	}
	return p
}

// tuiRunActiveFor reports whether one conversation is mid-turn on this
// surface: its own run is Running, or it has a user shell going. What another
// conversation is doing never counts here.
//
// An empty sessionID keeps the older, wider meaning: a surface that never
// recorded which conversation it shows runs exactly one, so any live run of
// the process is its run.
//
// Scoping this to the conversation is a deliberate narrowing (plan 468
// Approach D), and it weakens the /compact, /rewind and /migrate guard: an
// async subagent detached from its dispatching turn keeps writing to this
// conversation's session while the conversation itself is idle, and those
// commands are now accepted while it runs. The guard that replaced was worse —
// it looked at whichever run Go's map order handed back, so it refused an
// idle conversation because some unrelated worker was live, and let a busy one
// through when it did not. A guard with a stated scope can be reasoned about;
// the compensation for the narrower one is the background-session panel (plan
// 469), which makes those detached subagents visible and stoppable.
//
// A run parked on an approval gate is Waiting, not Running, and does not make
// the conversation busy here: what a parked run needs is the gate, and the
// gate is the user's answer, not more model work. The slash gate asks the
// wider question instead — tuiRunBusyFor counts Waiting as busy, so the
// commands that write this conversation's history wait for the gate to be
// answered (plan 469).
func (s *ChatSession) tuiRunActiveFor(sessionID string) bool {
	if s == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	s.tuiRunMu.Lock()
	defer s.tuiRunMu.Unlock()
	if sid == "" {
		if _, _, phase, active := s.tuiControlLocked().Current(); active && phase == run.Running {
			return true
		}
		// The shell registry is written under tuiRunMu by the shells
		// themselves, so it is read under it too.
		for _, executions := range s.tuiUserShells {
			if len(executions) > 0 {
				return true
			}
		}
		return false
	}
	if _, phase, ok := s.tuiControlLocked().Find(sid); ok && phase == run.Running {
		return true
	}
	return len(s.tuiUserShells[sid]) > 0
}

// tuiRunBusyFor reports whether one conversation is busy on this surface: its
// own run is Running, its own run is parked on an approval gate (Waiting), or
// it has a user shell going. It is tuiRunActiveFor's scope with one more
// phase counted: a run waiting on the user's answer is still a task in
// flight, and the commands that write the conversation's own history must
// not race it (plan 469).
//
// The empty sessionID keeps the older, wider meaning, the way
// tuiRunActiveFor keeps it: a surface that never recorded which
// conversation it shows runs exactly one, so any live run of the process is
// its run.
func (s *ChatSession) tuiRunBusyFor(sessionID string) bool {
	if s == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	s.tuiRunMu.Lock()
	defer s.tuiRunMu.Unlock()
	if sid == "" {
		if _, _, phase, active := s.tuiControlLocked().Current(); active && (phase == run.Running || phase == run.Waiting) {
			return true
		}
		// The shell registry is written under tuiRunMu by the shells
		// themselves, so it is read under it too.
		for _, executions := range s.tuiUserShells {
			if len(executions) > 0 {
				return true
			}
		}
		return false
	}
	if _, phase, ok := s.tuiControlLocked().Find(sid); ok && (phase == run.Running || phase == run.Waiting) {
		return true
	}
	return len(s.tuiUserShells[sid]) > 0
}

// BackgroundConversation is one conversation this process is still working on
// after the user left it: what its run is doing and the subagents it
// dispatched. It is what makes a left-behind conversation visible and
// stoppable (plan 469).
type BackgroundConversation struct {
	// SessionID is the conversation this row names.
	SessionID string
	// Title is the conversation's own title, its id when it has none yet.
	Title string
	// Phase is what the conversation's run is doing: "running", "waiting"
	// for an approval answer, or "idle".
	Phase string
	// ActiveAgo is how long since this conversation's run last wrote
	// anything, in the same words the peer roster uses ("just now", "45m").
	// Empty when the run has left nothing behind yet.
	ActiveAgo string
	// RunID is the conversation's own run; empty when that turn is over and
	// only the subagents it dispatched still run.
	RunID string
	// Subagents are the subagents the conversation dispatched and still has
	// running, each with the ids stopping it answers to.
	Subagents []BackgroundSubagent
}

// BackgroundSubagent is one subagent a background conversation dispatched.
type BackgroundSubagent struct {
	// TaskID is the subagent's task id, the id stopping it answers to.
	TaskID string
	// RunID is the run the subagent executes in.
	RunID string
	// Title is the short name the dispatching agent gave the task.
	Title string
}

// What a background conversation's run is doing, as the panel reads it.
const (
	backgroundPhaseRunning = "running"
	backgroundPhaseWaiting = "waiting"
	backgroundPhaseIdle    = "idle"
)

func backgroundPhaseFor(phase run.Phase) string {
	switch phase {
	case run.Running:
		return backgroundPhaseRunning
	case run.Waiting:
		return backgroundPhaseWaiting
	default:
		return backgroundPhaseIdle
	}
}

// backgroundPhaseRank orders what a conversation's children are doing when
// they disagree: running beats waiting, and idle is the floor.
func backgroundPhaseRank(phase string) int {
	switch phase {
	case backgroundPhaseRunning:
		return 2
	case backgroundPhaseWaiting:
		return 1
	}
	return 0
}

// strongestChildPhase is what a conversation's still-running subagents are
// doing, as one phase: the strongest of their child runs.
func strongestChildPhase(live []run.LiveRun, conversationSessionID string) string {
	best := backgroundPhaseIdle
	for _, r := range live {
		if r.Kind != run.RunKindSubagent || strings.TrimSpace(r.ParentSessionID) != conversationSessionID {
			continue
		}
		if phase := backgroundPhaseFor(r.Phase); backgroundPhaseRank(phase) > backgroundPhaseRank(best) {
			best = phase
		}
	}
	return best
}

// BackgroundConversations lists the conversations this process is still
// working on, other than the one on screen: each is a conversation whose own
// run is live, with the subagents it dispatched. The list is ordered by
// conversation id, so the same process answers the same way twice.
//
// A conversation is in the list while its run is live, whatever the phase: a
// run parked on an approval gate is waiting for the user, not finished. A run
// that is stopping is not live work: the stop was asked for, and the run's own
// executor is what releases it, so a conversation the user just stopped leaves
// the list at once instead of lingering until that executor unwinds (owner
// 2026-12-12).

// A conversation whose own turn has ended but whose dispatched subagents still
// run is in the list too: those child runs are the work this process still has
// for that conversation, and a conversation nobody can see is a conversation
// nobody can stop.
//
// The boundary of the list is what this process holds. A turn the run
// controller never tracked — a run whose cancel func was not handed over — is
// not in the controller's list and is not here either, and another process's
// runs are not this process's business (plan 469).
func (s *ChatSession) BackgroundConversations(sessionID string) []BackgroundConversation {
	if s == nil {
		return nil
	}
	ctl := s.tuiController()
	if ctl == nil {
		return nil
	}
	current := strings.TrimSpace(sessionID)
	live := ctl.LiveRuns()
	conversations := map[string]*BackgroundConversation{}
	var ids []string
	// Every conversation whose own turn is live.
	for _, r := range live {
		if r.Kind != run.RunKindPrimary {
			continue
		}
		if !run.IsLivePhase(r.Phase) {
			continue
		}
		sid := strings.TrimSpace(r.SessionID)
		if sid == "" || sid == current {
			continue
		}
		if _, seen := conversations[sid]; seen {
			continue
		}
		conversations[sid] = &BackgroundConversation{
			SessionID: sid,
			Title:     s.backgroundConversationTitle(sid),
			Phase:     backgroundPhaseFor(r.Phase),
			RunID:     r.RunID,
			ActiveAgo: s.backgroundConversationAge(),
		}
		ids = append(ids, sid)
	}
	// A conversation whose own turn ended while the subagents it dispatched
	// still run. A child run is tagged with the conversation it serves
	// (ParentSessionID), never with the worker session it runs in, so the
	// conversation is still work this process is doing: it stays visible and
	// stoppable. RunID is empty - there is no turn of its own left to cancel.
	for _, r := range live {
		if r.Kind != run.RunKindSubagent {
			continue
		}
		if !run.IsLivePhase(r.Phase) {
			continue
		}
		sid := strings.TrimSpace(r.ParentSessionID)
		if sid == "" || sid == current {
			continue
		}
		if _, seen := conversations[sid]; seen {
			continue
		}
		conversations[sid] = &BackgroundConversation{
			SessionID: sid,
			Title:     s.backgroundConversationTitle(sid),
			Phase:     strongestChildPhase(live, sid),
			RunID:     "",
			ActiveAgo: s.backgroundConversationAge(),
		}
		ids = append(ids, sid)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	out := make([]BackgroundConversation, 0, len(ids))
	for _, sid := range ids {
		bg := conversations[sid]
		bg.Subagents = s.backgroundConversationSubagents(sid)
		out = append(out, *bg)
	}
	return out
}

// backgroundConversationAge is how long since this process's own registration
// last said anything about itself, in the words the peer roster uses.
//
// The age of an agent is the age of the record that speaks for it, and a
// background conversation of this process is spoken for by this process's own
// registration — the same record another machine's peer roster reads when it
// lists this process's agents. So the number here is the number that roster
// shows, not a second measurement of the same thing (owner 2026-12-12).
//
// Empty when this process is not registered: a surface with no registration
// has no age to show.
func (s *ChatSession) backgroundConversationAge() string {
	if s == nil || s.Env == nil {
		return ""
	}
	return s.Env.SelfActiveAgo()
}

// backgroundConversationTitle is the conversation's own title, its id when it
// has none yet.
func (s *ChatSession) backgroundConversationTitle(sessionID string) string {
	if store := s.sessStore(); store != nil {
		if title, err := store.SessionTitle(context.Background(), sessionID); err == nil {
			if title = strings.TrimSpace(title); title != "" {
				return title
			}
		}
	}
	return sessionID
}

// backgroundConversationSubagents lists the subagents one conversation
// dispatched and still has running, with the ids stopping them needs.
func (s *ChatSession) backgroundConversationSubagents(sessionID string) []BackgroundSubagent {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	var out []BackgroundSubagent
	for _, entry := range agent.RegistryFor(s.stateRoot()).List(agent.Query{SessionID: sessionID, Limit: -1}) {
		taskID := strings.TrimSpace(entry.TaskID)
		runID := strings.TrimSpace(entry.RunID)
		if taskID == "" && runID == "" {
			continue
		}
		out = append(out, BackgroundSubagent{
			TaskID: taskID,
			RunID:  runID,
			Title:  strings.TrimSpace(entry.Title),
		})
	}
	return out
}

func (s *ChatSession) ensureTUITurnInputRuntime(sessionID string) *run.TurnInputRuntime {
	if s == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	s.tuiRunMu.Lock()
	q := s.tuiControlLocked().SessionQueue(sid)
	s.tuiRunMu.Unlock()
	st := s.tuiTurnStateFor(sid)
	st.mu.Lock()
	if st.inputRT == nil {
		st.inputRT = run.NewTurnInputRuntime()
	}
	rt := st.inputRT
	st.inputQueue = q
	st.mu.Unlock()
	// The queue belongs to the conversation; the runtime belongs to this
	// turn. Connecting them here is what makes a steer enqueued from the
	// surface reach this turn's tool boundaries, including the window after
	// the turn began but before the engine registered its run.
	q.Attach(rt)
	// Delivery moves a steer from the queue onto its delivered list; the
	// change hook is what tells the surface to render that message into the
	// transcript instead of leaving the pending preview claiming it is still
	// editable.
	channel := "tui"
	q.SetChangeHook(func() {
		s.notifyUI(InputQueueChangedMsg{
			SessionID: sid,
			Channel:   channel,
		})
		// The preview the surface shows is what a reload must show too, so the
		// queue files it here. The hook is a read of the queue's current
		// pending/refused/follow-up lanes; the delivered list is left for the
		// UI loop, which owns rendering those into the transcript.
		s.persistPendingInput(sid, q)
	})
	return rt
}

// tuiTurnInputRuntimeFor is the turn input runtime currently installed for one
// conversation, nil when it has none.
func (s *ChatSession) tuiTurnInputRuntimeFor(sessionID string) *run.TurnInputRuntime {
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.inputRT
}

// discardTUITurnInput drops the queued turn input for one conversation at the
// boundary that retires its dispatch-scoped runtime (plan 522 A3). Runs no
// longer own the queue outright (tuiWait keeps it alive across an approval
// gate), so this is the boundary that guarantees input queued for one turn
// cannot be delivered into the next one - which would duplicate the copy the
// surface restores into its composer.
//
// When rt is non-nil only the runtime installed by the turn that owns it is
// retired: an old turn's deferred boundary must never detach the runtime a
// newer turn already installed for the same conversation. It operates on the
// named conversation alone.
func (s *ChatSession) discardTUITurnInput(sessionID string, rt *run.TurnInputRuntime) {
	if s == nil {
		return
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return
	}
	st.mu.Lock()
	if rt != nil && st.inputRT != rt {
		st.mu.Unlock()
		return
	}
	cur := st.inputRT
	q := st.inputQueue
	st.inputRT = nil
	st.inputQueue = nil
	st.mu.Unlock()
	// Undelivered steers stay in the queue — the turn's boundary decides what
	// follows them — but without a runtime they can no longer reach any model,
	// so the next turn's fresh runtime can never deliver them. The queue is
	// only detached while it still carries the runtime this boundary retired.
	if q != nil && q.Runtime() == cur {
		q.Detach()
	}
}

// SurfaceInputQueue returns the conversation's input queue. All queue
// semantics — admission, recall, boundary decisions, preview — live in it;
// the surface never picks among queued messages itself.
func (s *ChatSession) SurfaceInputQueue(sessionID string) *run.InputQueue {
	if s == nil {
		return nil
	}
	return s.tuiController().SessionQueue(strings.TrimSpace(sessionID))
}

// SubagentRunning reports whether this subagent has an execution in flight. It
// only reads the channel this process holds, so a view may ask on every paint.
func (s *ChatSession) SubagentRunning(sessionID, agentKey string) bool {
	return run.SubagentRunning(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
}

// SendToSubagent hands what the user typed in a subagent's own view to that
// subagent through the engine's channel: a steer that reaches it at its next
// tool boundary. An idle subagent refuses it (run.ErrSubagentNotRunning). The
// surface frames each execution it starts with the same tool-audit step hook a
// turn installs, and turns what an execution never took into a UI message.
func (s *ChatSession) SendToSubagent(sessionID, agentKey string, submission ComposerSubmission) (run.SubagentDelivery, error) {
	r := s.runner()
	if r == nil {
		return "", errors.New("no runner")
	}
	in := run.Input{
		Text:      composerSubmissionPreview(submission),
		Display:   strings.TrimSpace(submission.DisplayText),
		Parts:     append([]llm.ContentPart(nil), submission.Parts...),
		Payload:   submission,
		SkillName: strings.TrimSpace(submission.SkillName),
		SkillPath: strings.TrimSpace(submission.SkillPath),
		Skills:    runSkillSelectionsFromTurn(turnSkillSelectionsForSubmission(submission)),
	}
	if in.Text == "" {
		in.Text = strings.Join(strings.Fields(llm.TextContent(submission.Parts...)), " ")
	}
	return run.SendToSubagent(context.Background(), r, s.subagentSurface(sessionID), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey), in)
}

// SubagentInputPreview is the subagent's queued input as its own view shows it.
func (s *ChatSession) SubagentInputPreview(sessionID, agentKey string) ComposerPendingInputPreview {
	preview := run.SubagentInputPreview(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
	return ComposerPendingInputPreview{
		PendingSteers:  preview.Steers,
		RejectedSteers: preview.Rejected,
		QueuedMessages: preview.FollowUp,
		Editable:       preview.Editable,
	}
}

// RecallSubagentInput pulls the subagent's newest queued message back out for
// editing, whole.
func (s *ChatSession) RecallSubagentInput(sessionID, agentKey string) (ComposerSubmission, bool) {
	in, ok := run.RecallSubagentInput(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
	if !ok {
		return ComposerSubmission{}, false
	}
	return submissionFromQueuedInput(in)
}

// InterruptSubagentToSend stops the subagent's running execution to send the
// steers queued behind it (Esc's second meaning in its view).
func (s *ChatSession) InterruptSubagentToSend(sessionID, agentKey string) bool {
	return run.InterruptSubagentToSend(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
}

// PauseSubagent stops the subagent's running attempt and holds its execution
// for the user's next message (Ctrl+C in its view).
func (s *ChatSession) PauseSubagent(sessionID, agentKey string) bool {
	return run.PauseSubagent(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
}

// SubagentPaused reports whether the subagent's execution waits for the user.
func (s *ChatSession) SubagentPaused(sessionID, agentKey string) bool {
	return run.SubagentPaused(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
}

// InterruptToSend is Esc's "interrupt and send immediately" in the
// conversation's own view: the engine stops the model call in flight and the
// turn goes on carrying the steers, exactly as a subagent's does. It reads the
// controller that holds this conversation's TUI runs — the one CancelActiveRun
// resolves through — which a session without an environment owns separately
// from the runner's.
func (s *ChatSession) InterruptToSend(sessionID string) bool {
	if s == nil {
		return false
	}
	s.tuiRunMu.Lock()
	ctl := s.tuiControlLocked()
	runID := s.tuiRunIDLocked(strings.TrimSpace(sessionID))
	s.tuiRunMu.Unlock()
	if runID == "" {
		return false
	}
	return ctl.InterruptToSend(runID)
}

// DiscardSubagentInput empties the subagent's queued input and returns how many
// messages were dropped — the same discard the conversation's own queue gets
// when its conversation is left.
func (s *ChatSession) DiscardSubagentInput(sessionID, agentKey string) int {
	return run.DiscardSubagentInput(s.runner(), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
}

// SubagentContextReport answers /context for the subagent whose view it is run
// from: the same report as the conversation's, fed the subagent's own worker
// session, model and occupancy.
func (s *ChatSession) SubagentContextReport(sessionID, agentKey string) (string, bool) {
	r := s.conversationRunner(sessionID)
	if r == nil {
		return "context: unavailable", true
	}
	workerSessionID, modelID, provider, model, used, explicitLimit, err := run.SubagentContextGauge(context.Background(), r, strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
	if err != nil {
		return "context: " + err.Error(), true
	}
	src := turn.ContextSources{
		Snapshots: s.Env.Tools(),
		Filtering: tool.CompressorFor(r.StateRoot(), s.sessStore().DB()).Store(),
	}
	if runs := s.runSvc(); runs != nil {
		src.Compactions = runs
	}
	src.Gauge = turn.ContextGaugeOf(modelID, provider, model, used, explicitLimit)
	return turn.ContextReport(context.Background(), src, workerSessionID), true
}

// SubagentComposerTokenStats is the subagent's own footer gauge — how much of
// that subagent's context window is left, computed on the model it runs on.
func (s *ChatSession) SubagentComposerTokenStats(sessionID, agentKey string) ComposerTokenStats {
	payload, ok := run.SubagentContextBudget(context.Background(), s.conversationRunner(sessionID), strings.TrimSpace(sessionID), strings.TrimSpace(agentKey))
	if !ok {
		return ComposerTokenStats{}
	}
	return composerTokenStatsFromBudget(tokenBudgetMsgFromPayload(payload))
}

// subagentSurface frames each execution the user drives from a subagent's view
// and hands the queue's boundary decision back to the loop.
//
// The step hook is built with a nil predecessor on purpose: a subagent's tool
// steps carry their roster key on the context, so this hook publishes them
// itself, and chaining the process-wide (conversation) hook would publish the
// same step a second time.
func (s *ChatSession) subagentSurface(sessionID string) run.SubagentSurface {
	hook := s.runAuditStepHook(sessionID, func() tool.StepHook { return nil })
	return run.SubagentSurface{
		Frame: func(ctx context.Context) context.Context {
			if hook == nil {
				return ctx
			}
			return tool.WithStepHook(ctx, hook)
		},
		OnReturned: func(agentKey string, returned []run.Input) {
			s.notifyUI(SubagentInputReturnedMsg{
				AgentKey: strings.TrimSpace(agentKey),
				Returned: subagentSubmissions(returned),
			})
		},
		// The view reads the queue itself on every paint, so the preview the
		// engine passes is not needed — only the nudge to paint. notifyUI just
		// enqueues, which is all this hook may do under the channel's lock.
		OnQueueChanged: func(agentKey string, _ run.QueuePreview) {
			s.notifyUI(SubagentQueueChangedMsg{
				SessionID: strings.TrimSpace(sessionID),
				AgentKey:  strings.TrimSpace(agentKey),
			})
		},
	}
}

// subagentSubmissions recovers the surface's own records from a slice of the
// engine's queue inputs, so a recalled, released or restored message comes back
// whole (text, attachments, folded pastes and all).
func subagentSubmissions(inputs []run.Input) []ComposerSubmission {
	if len(inputs) == 0 {
		return nil
	}
	out := make([]ComposerSubmission, 0, len(inputs))
	for _, in := range inputs {
		if sub, ok := submissionFromQueuedInput(in); ok {
			out = append(out, sub)
		}
	}
	return out
}

// submissionFromQueuedInput is the surface's own record of one queued entry:
// the payload when the entry carries it, or — for a foreign or legacy producer
// with no record of its own — a submission rebuilt from the queue's words so
// the message is still editable. It serves every recall path: the conversation
// and the subagent view.
func submissionFromQueuedInput(in run.Input) (ComposerSubmission, bool) {
	if sub, ok := in.Payload.(ComposerSubmission); ok {
		return sub, true
	}
	// A message without our payload (a foreign or legacy producer) is rebuilt
	// from the queue's own record so it is still editable.
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return ComposerSubmission{}, false
	}
	return ComposerSubmission{Text: text, DisplayText: text, Parts: append([]llm.ContentPart(nil), in.Parts...)}, true
}

func (s *ChatSession) NewSessionID(prefix string) string {
	return session.NewID(prefix)
}

func (s *ChatSession) submitAskUserQuestionApproval(ctx context.Context, sub ApprovalSubmit) {
	actionID := strings.TrimSpace(sub.ActionID)
	service := turn.ApprovalService{Actions: s.actionSvc()}
	result, err := service.Decide(ctx, actionID, turn.ApprovalReply{AskAnswerJSON: sub.AskAnswerJSON})
	if err != nil {
		s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: fmt.Sprintf("failed to submit ask answer: %v", err), Timestamp: time.Now()}})
		return
	}
	if result.Idempotent {
		return
	}
	s.recordAskUserQuestionDecision(ctx, result.Action)
	if sub.InPlace {
		// The question was answered where the call asked it: the answer is
		// recorded, and the waiting call reads it — no resume to dispatch and
		// nothing to abort.
		return
	}
	if result.Cancelled {
		s.abortPendingApproval(result.Action.SessionID, actionID)
		return
	}
	s.resumeAfterApproval(ctx, actionID)
}

// RecordApprovalGate persists the approval question as display history. The
// sink calls it before the overlay is drawn, so the question the user is looking
// at is already in the log by the time they answer it - including when they
// answer by quitting the process.
func (s *ChatSession) RecordApprovalGate(req turn.ToolApprovalRequest) {
	actionID := strings.TrimSpace(req.ActionID)
	if s == nil || actionID == "" {
		return
	}
	s.appendApprovalDisplayRecord("approval-requested:"+actionID, strings.TrimSpace(req.SessionID), strings.TrimSpace(req.RunID),
		event.RunEventApprovalReq, event.ApprovalRequestedPayload{
			ActionID: actionID, ActionKind: strings.TrimSpace(req.ActionKind),
			AgentID:      strings.TrimSpace(req.AgentID),
			SubagentType: strings.TrimSpace(req.SubagentType),
			ToolStepID:   strings.TrimSpace(req.ToolStepID),
			Message:      firstNonEmpty(strings.TrimSpace(req.Description), strings.TrimSpace(req.Reason)),
		})
}

// RecordApprovalDecision persists the answer together with the confirmation line
// the sink is about to print, so resume replays the sentence the user read
// instead of one reconstructed from the action.
//
// The request's agent is carried verbatim: a subagent's approval belongs to that
// subagent's view, and this record is written first, so a stripped agent id here
// would route the child's own decision back into the conversation.
func (s *ChatSession) RecordApprovalDecision(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision, confirmation string) {
	actionID := strings.TrimSpace(req.ActionID)
	if s == nil || actionID == "" {
		return
	}
	previousReviewID := ""
	if req.PreviousPlanReview != nil {
		previousReviewID = strings.TrimSpace(req.PreviousPlanReview.ReviewID)
	}
	id, reported, ok := approvalDisplayRecord(actionID, req.ActionKind, decision, previousReviewID)
	if !ok {
		return
	}
	s.appendApprovalDisplayRecord(id, strings.TrimSpace(req.SessionID), strings.TrimSpace(req.RunID),
		event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: actionID, ActionKind: strings.TrimSpace(req.ActionKind),
			Decision:     reported,
			Reason:       strings.TrimSpace(decision.DenyReason),
			AgentID:      strings.TrimSpace(req.AgentID),
			SubagentType: strings.TrimSpace(req.SubagentType),
			ToolStepID:   strings.TrimSpace(req.ToolStepID),
			Confirmation: confirmation,
		})
}

// recordAskUserQuestionDecision persists the display record for an answered
// AskUserQuestion. Its overlay paints no confirmation line and the sink has no
// decision hook for it, so without this the log would show a question was asked
// and never that it was answered - only the canceled ones would survive. The
// status is the action's own, so a question that was resolved some other way
// (the action cancelled underneath the answer) is recorded as what it is.
func (s *ChatSession) recordAskUserQuestionDecision(ctx context.Context, act *state.Action) {
	if s == nil || act == nil {
		return
	}
	actionID := strings.TrimSpace(act.ID)
	if actionID == "" {
		return
	}
	status := strings.TrimSpace(string(act.Status))
	if status == "" || status == string(state.ActionPending) {
		status = string(state.ActionAnswered)
	}
	runID := ""
	if s.runSvc() != nil {
		if found, _, err := s.runSvc().FindRunByAction(ctx, actionID); err == nil {
			runID = strings.TrimSpace(found)
		}
	}
	agentID, subagentType := turn.ActionSubagent(act)
	sessionID := act.SessionID
	if sessionID == "" {
		// The action carries the session it was raised for; when it does not,
		// the surface still knows which conversation is holding this gate, and
		// the record belongs there rather than nowhere.
		if p := s.peekPendingApproval(); p != nil {
			sessionID = strings.TrimSpace(p.SessionID)
		}
	}
	s.appendApprovalDisplayRecord(approvalResolvedEventID(actionID, status), sessionID, runID,
		event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: actionID, ActionKind: strings.TrimSpace(act.Kind), Decision: status,
			AgentID: agentID, SubagentType: subagentType,
		})
}

// appendApprovalDisplayRecord writes one approval display record. It is
// append-only by construction - the store keeps the first event for an id, so a
// second writer of the same record is a no-op - and it never borrows the turn's
// cancellable context: a display record has to survive the cancellation that
// often follows it.
func (s *ChatSession) appendApprovalDisplayRecord(id, sessionID, runID, eventType string, payload any) {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = s.runSvc().AppendSessionEvent(context.Background(), state.SessionEvent{
		ID: id, RunID: strings.TrimSpace(runID), SessionID: strings.TrimSpace(sessionID),
		Type: eventType, Payload: raw, CreatedAt: time.Now(),
	})
}

func (s *ChatSession) ApproveCallback() ApproveFn {
	if s == nil || s.actionSvc() == nil {
		return nil
	}
	return func(sub ApprovalSubmit) {
		actionID := strings.TrimSpace(sub.ActionID)
		telemetry.Emit(context.Background(), slog.LevelDebug, "log", "tool approval submitted",
			slog.Bool("approved", sub.Approved),
			slog.Bool("cancelled", sub.Cancelled),
			slog.String("key_chord", sub.KeyChord),
			slog.String("action_id", actionID),
			slog.String("policy_kind", strings.TrimSpace(sub.PolicyKind)),
			slog.String("reason", strings.TrimSpace(sub.Reason)),
			slog.String("detail_preview", strings.TrimSpace(sub.DetailPreview)))
		decision := turn.ToolApprovalDecision{Approved: sub.Approved, Cancelled: sub.Cancelled, DenyReason: sub.Reason, AskAnswerJSON: sub.AskAnswerJSON}
		if err := s.completeSurfaceApproval(context.Background(), actionID, decision, &sub); err != nil {
			s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: fmt.Sprintf("tool approval failed: %v", err), Timestamp: time.Now()}})
		}
	}
}

func (s *ChatSession) slashCommandResult(ctx context.Context, sessionID, channel, line string) (turn.Result, bool) {
	if !strings.HasPrefix(line, "/") {
		return turn.Result{}, false
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return turn.Result{}, false
	}
	if llm.LeadingTokenLooksLikeFilesystemPath(toks[0]) {
		return turn.Result{}, false
	}
	slashCtx, err := s.slashContext(ctx, sessionID, channel)
	if err != nil {
		return turn.Result{Handled: true, Reply: err.Error()}, true
	}
	command := turn.ExecuteSlashCommand
	if s.Core != nil {
		command = s.Core.ExecuteSlashCommand
	}
	return command(slashCtx, line), true
}

// slashContext is what a slash command, or a choice made in the picker one
// offered, runs with on this surface.
func (s *ChatSession) slashContext(ctx context.Context, sessionID, channel string) (turn.Context, error) {
	channel = strings.TrimSpace(channel)
	runID := ""
	if strings.EqualFold(channel, "tui") {
		s.tuiRunMu.Lock()
		runID = s.tuiRunIDLocked(sessionID)
		s.tuiRunMu.Unlock()
	}
	surface, err := slashExecutionSurfaceForChannel(channel)
	if err != nil {
		return turn.Context{}, err
	}
	return turn.Context{
		CommandContext: ctx,
		Home:           s.home(),
		StateRoot:      s.stateRoot(),
		ProjectKey:     runnerProjectKey(s.runner()),
		SessionID:      sessionID,
		Channel:        channel,
		Surface:        surface,
		SessionSource:  memory.SessionSourceTUI,
		RunID:          runID,
		DuringRun:      strings.EqualFold(channel, "tui") && s.tuiRunBusyFor(sessionID),
		Sessions:       s.sessStore(),
		Compact:        s,
		Clear:          s,
		ContextDebug:   s,
		Status:         s,
		Permissions:    s,
		MCP:            s,
		LSP:            s,
		Sandbox:        s,
		Model:          s,
		Agent:          s,
		Memories:       s,
		SideQuestion:   s,
	}, nil
}

func (s *ChatSession) ExecuteSurfaceSlash(ctx context.Context, sessionID string, line string) (turn.SlashOutcome, bool) {
	return s.slashCommandResult(ctx, strings.TrimSpace(sessionID), "tui", strings.TrimSpace(line))
}

// ChooseSurfaceSlash applies a choice made in the picker a slash command
// offered.
func (s *ChatSession) ChooseSurfaceSlash(ctx context.Context, sessionID string, choice turn.SlashChoice) turn.SlashOutcome {
	slashCtx, err := s.slashContext(ctx, strings.TrimSpace(sessionID), "tui")
	if err != nil {
		return turn.SlashOutcome{Handled: true, Reply: err.Error()}
	}
	return turn.Choose(slashCtx, choice)
}

func slashExecutionSurfaceForChannel(channel string) (turn.Surface, error) {
	channel = strings.TrimSpace(channel)
	switch strings.ToLower(channel) {
	case "webchat":
		return turn.SurfaceWebChat, nil
	case "tui":
		return turn.SurfaceTUI, nil
	default:
		return "", fmt.Errorf("unsupported slash channel %q", channel)
	}
}

// requiresActionErrorFromOutcome reconstructs the *tool.RequiresActionError
// that errors.As used to find directly on the run's error chain before
// Core.Submit started reporting an approval gate as a TurnOutcome instead.
// Submit splits that gate into two typed pieces: Resume is execution state
// (ActionID, ToolName, the session snapshot needed to continue) and
// deliberately carries nothing else, while Approval is the surface-facing
// request and is where the tool's real input JSON, AgentID and SubagentType
// still live. Rebuilding the error from Resume alone silently drops those —
// downstream, attachRunWaitForRequiresAction re-marshals rae.ToolInput, and
// marshaling the resulting nil interface succeeds with the literal JSON text
// "null" rather than failing, so the approval overlay renders "Command: null"
// and, because the parsed input no longer carries a real command, offers only
// the fallback cancel option instead of the tool's real decision set.
func requiresActionErrorFromOutcome(outcome turn.TurnOutcome) *tool.RequiresActionError {
	if outcome.Status != turn.TurnWaitingApproval || outcome.Resume == nil {
		return nil
	}
	// RunID prefers Approval's over the top-level outcome's: for a gate raised
	// inside a subagent, run.Run tags the RAE with the subagent's own run ID
	// before it ever reaches the top-level run (tagRAEWithRunID only fills an
	// empty field), and waitingError in process/run_executor.go carries that
	// same value into Approval.RunID. outcome.RunID is always the top-level
	// run instead, so preferring it here would silently forget which run
	// actually owns the paused tool call - the run resumeAgentContext needs
	// to recover the subagent's WorkerSessionID and continue its own session
	// scope instead of falling back to the top-level chat session.
	runID := outcome.RunID
	if outcome.Approval != nil {
		if approvalRunID := strings.TrimSpace(outcome.Approval.RunID); approvalRunID != "" {
			runID = approvalRunID
		}
	}
	rae := &tool.RequiresActionError{
		RunID:           runID,
		ActionID:        outcome.Resume.ActionID,
		ToolName:        outcome.Resume.ToolName,
		SessionSnapshot: outcome.Resume.SessionSnapshot,
	}
	if outcome.Approval != nil {
		rae.ActionKind = outcome.Approval.ActionKind
		rae.AgentID = outcome.Approval.AgentID
		rae.SubagentType = outcome.Approval.SubagentType
		rae.ToolInput = json.RawMessage(outcome.Approval.ToolInputJSON)
	}
	return rae
}

func (s *ChatSession) attachRunWaitForRequiresAction(runID, sessionID, channel, input string, rae *tool.RequiresActionError, turnStartedAt time.Time) {
	if s == nil || rae == nil || s.runSvc() == nil || strings.TrimSpace(runID) == "" {
		return
	}
	toolIn := "{}"
	if b, jerr := json.Marshal(rae.ToolInput); jerr == nil {
		toolIn = string(b)
	}
	_ = s.runSvc().SetWaitingAction(context.Background(), runID, state.Wait{
		RunID:           runID,
		ActionID:        rae.ActionID,
		ToolName:        rae.ToolName,
		ToolInputJSON:   toolIn,
		SessionSnapshot: append([]llm.Message(nil), rae.SessionSnapshot...),
		AgentID:         rae.AgentID,
		SubagentType:    rae.SubagentType,
		// Persisted (not just kept in the in-memory pending approval) so a
		// resume reconstructed after a process restart can still recover the
		// subagent's WorkerSessionID via agent.GetMerged, which reads the
		// durable subagent-history ledger startSubagent writes at spawn time.
		SubagentRunID: strings.TrimSpace(rae.RunID),
	})
	s.setPendingApproval(&chatApprovalResume{
		ActionID: rae.ActionID,
		RunID:    runID,
		// SubagentRunID is rae.RunID, not runID: when the gate was raised
		// inside a subagent, run.Run tags the RAE with that subagent's own
		// run ID (see requiresActionErrorFromOutcome), which is how
		// resumeAgentContext finds its way back to the subagent's live
		// registry entry and its WorkerSessionID. runID here is always the
		// top-level run driving Submit/ExistingRunID, which for a
		// subagent-originated gate is a different run entirely.
		SubagentRunID:   strings.TrimSpace(rae.RunID),
		SessionID:       sessionID,
		Channel:         channel,
		Input:           input,
		ToolStepID:      originatingApprovalToolStepID(rae),
		ToolName:        rae.ToolName,
		AgentID:         rae.AgentID,
		SubagentType:    rae.SubagentType,
		SessionSnapshot: rae.SessionSnapshot,
		TurnStartedAt:   turnStartedAt,
	})
}

func originatingApprovalToolStepID(rae *tool.RequiresActionError) string {
	if rae == nil {
		return ""
	}
	if id := strings.TrimSpace(rae.OriginatingToolCallID); id != "" {
		return id
	}
	return turn.PendingApprovalToolStepID(rae.SessionSnapshot, rae.ToolName)
}

func (s *ChatSession) persistRequiresActionSnapshot(sessionID, runID string, snapshot []llm.Message) {
	if s == nil || s.sessStore() == nil || len(snapshot) == 0 {
		return
	}
	// Non-fatal on purpose — the gate has already opened — but never silent: a
	// store that refuses this write is a conversation no longer being saved.
	if err := s.sessStore().AppendMessageSequenceForRun(
		context.Background(),
		sessionID,
		runID,
		snapshot,
		cliResultModel(s, sessionID),
		"",
	); err != nil {
		slog.Error("persist the approval gate's message snapshot", "session_id", sessionID, "run_id", runID, "err", err)
	}
}

// persistReplayResults writes the tool-result messages captured during a
// resume replay to the session state. persistRequiresActionSnapshot saved the
// RAE snapshot (which includes the assistant tool_calls row but no tool result)
// when the approval gate fired. During resume, the orchestration LLM replays
// the tool and produces a result, but that result lives only in its internal
// session and would be discarded. Without persisting it here, the store is left
// with a dangling tool_calls row that RepairDanglingToolResults strips on the
// next turn - causing the LLM to lose knowledge that the tool was called and
// approved (e.g. exit_plan_mode).
//
// It reconciles through the sequence append rather than writing blindly: the
// orchestration now writes each block as it ends, so on a resume that runs to
// completion the replayed result is already in the transcript, and appending it
// a second time would duplicate the row (and, by breaking the stored tail, make
// the turn's own finish append the answer again too). A tool result is
// identified by the call it answers, so the reconciliation keeps exactly one.
func (s *ChatSession) persistReplayResults(sessionID, runID string, capture *tool.ReplayResultCapture) {
	if s == nil || s.sessStore() == nil || capture == nil {
		return
	}
	entries := capture.Entries()
	if len(entries) == 0 {
		return
	}
	msgs := make([]llm.Message, 0, len(entries))
	for _, e := range entries {
		msg := llm.ToolResultMessage(e.ToolCallID, llm.Text(e.Content))
		if e.ToolDisplay != nil {
			display := *e.ToolDisplay
			msg.ToolDisplay = &display
		}
		if e.Timing.Valid() {
			timing := e.Timing
			msg.ToolExecutionTiming = &timing
		}
		msgs = append(msgs, msg)
	}
	// The replayed results are already on screen, so a refused write must not
	// abort the resume; it must be visible, because it also means the transcript
	// this resume reconciled against is not the one the next turn will read.
	if err := s.sessStore().AppendMessageSequenceForRun(
		context.Background(),
		sessionID,
		runID,
		msgs,
		cliResultModel(s, sessionID),
		"",
	); err != nil {
		slog.Error("persist the replayed tool results", "session_id", sessionID, "run_id", runID, "err", err)
	}
}

// persistCancelledTurnOutcome writes the partial content a cancelled run
// already produced and displayed to the user, so it is not lost from the
// transcript DB. It combines:
//   - the orchestration's partial session (completed assistant tool_calls +
//     tool results captured before the cancellation), and
//   - the streamed partial assistant text + reasoning (which never entered
//     the orchestration session because the LLM call was interrupted).
//
// The two sources must not overlap. The streamed-text buffer is cleared each
// time the orchestration loop appends a finished response to the session (see
// StreamSink.OnResponseCompleted), so by the time a cancel lands it holds
// only the interrupted call's text and the capture owns everything before it.
// Without that boundary the buffer would span the whole turn and every
// assistant message would be written twice — once inside the capture and again
// as the trailing plain-text row, which is what resume replay then showed.
//
// RepairDanglingToolResults then strips any assistant tool_calls row whose
// results did not arrive (e.g. the tool was mid-execution at cancel time),
// keeping the transcript valid for the next round.
func (s *ChatSession) persistCancelledTurnOutcome(sessionID, runID string, completion turnCompletion) {
	if s == nil || s.sessStore() == nil {
		return
	}
	capture, accum := s.tuiTurnScope(sessionID)
	var captured []llm.Message
	if cap := capture; cap != nil {
		captured = cap.Snapshot()
	}
	var partialText, partialReasoning, partialCarry, partialCarryModel string
	if acc := accum; acc != nil {
		partialText = acc.Content()
		partialReasoning = acc.Reasoning()
		partialCarry, partialCarryModel = acc.ReasoningCarry()
	}
	turn.PersistCancelledTurn(context.Background(), s.sessStore(), turn.CancelledTurn{
		SessionID:         sessionID,
		RunID:             runID,
		Captured:          captured,
		PartialText:       partialText,
		PartialReasoning:  partialReasoning,
		PartialCarry:      partialCarry,
		PartialCarryModel: partialCarryModel,
		Model:             cliResultModel(s, sessionID),
		End:               completion.runEnd(),
		OnRepairError: func(err error) {
			telemetry.Emit(context.Background(), slog.LevelWarn, "log", "dangling tool calls repair failed",
				slog.String("session", sessionID), slog.Any("err", err))
		},
	})
}

// dispatchUserTurnContent runs one user/peer turn of a conversation. It is a
// locked body: the caller must already hold the conversation's Foreground slot
// (withForegroundExecution, plan 522 A1). Two conversations therefore run
// side by side, while one conversation's turns and resumes stay serial without
// a second process-wide lock.
func (s *ChatSession) dispatchUserTurnContent(ctx context.Context, sessionID, channel, modelText string, content string, rawInput string, inputParts []llm.ContentPart, userPartsJSON string, imageRefusal error, goalObjective string, skillName string, skillPath string, skills []turn.SkillSelection, batchInput *turn.BatchTurnInput, callerRendersReturnedError bool, trigger string, out io.Writer) (retErr error) {
	// Turn-scoped state of this conversation is retired at the end of the
	// locked body, before the foreground lock is released (plan 522 A3).
	defer s.clearTUITurnScope(sessionID)
	foreground := foregroundTurnFrom(ctx)
	// Durable transcript work — the dangling-tool-call repair, the user row
	// itself and the withdrawal cleanup — must never be interrupted
	// half-applied: a partial rewrite both corrupts the transcript and forks the
	// provider's cached prompt prefix earlier than the message being withdrawn.
	// This is the context those steps already ran on before withdrawal existed;
	// Esc is observed at the boundaries between them instead of inside them.
	durable := context.WithoutCancel(ctx)
	var userRowID int64
	var persistErr error
	t0 := time.Now()
	var runUsage runUsageCarrier
	var completion turnCompletion
	emitRunEnded := true
	// runStarted records that this dispatch handed a run to the engine. The
	// turnBeforeAgent hook below is called once the run row exists and at no
	// other time, so it is the one place that can say so.
	//
	// A dispatch that returns before that — the session refused because another
	// live process owns its turn, a run already parked on an approval, a
	// context that was cancelled before the turn began — owns no run and owes
	// no run-end notification. Emitting one closes a turn that never started
	// with a "Worked for" line, and the only number it could report is the time
	// the refusal took to come back: the reader is told a turn they never got
	// cost them three seconds.
	runStarted := false
	defer func() {
		if !emitRunEnded || !runStarted {
			return
		}
		s.emitSkillDraftNotes(sessionID)
		s.notifyUIScoped(sessionID, RunEndedMsg{
			turn:           foreground,
			RunID:          runUsage.runID,
			WorkedDuration: completion.Duration,
			InputTokens:    runUsage.in,
			OutputTokens:   runUsage.out,
			// The run's delivered rows — presented and engine-topped-up alike
			// — close the turn's group together with what the steps showed
			// live; the same rows the web's frame carries. Only a run that
			// finished its work draws them.
			RunArtifacts:  s.runArtifacts(context.Background(), runUsage.runID),
			ClosesTurn:    true,
			EndedNormally: s.runEndedNormally(context.Background(), runUsage.runID),
		})
	}()
	// This runs before RunEnded and before either ownership lock is released.
	// Cancellation must not cancel the durable cleanup itself.
	defer func() {
		if !foreground.finish() {
			return
		}
		retErr = nil
		var cause error
		if userRowID > 0 {
			cause = s.sessStore().WithdrawUserTurn(durable, sessionID, userRowID)
		} else if persistErr != nil {
			cause = persistErr
		}
		if cause == nil {
			return
		}
		// The user sees one sentence saying what is and is not true; the store's
		// own error text is a transport detail and belongs in the log, not the
		// transcript.
		telemetry.Emit(context.Background(), slog.LevelError, "log", "withdraw failed",
			slog.String("session", sessionID), slog.Int64("row_id", userRowID), slog.Any("err", cause))
		retErr = errWithdrawNotDurable
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.hasPendingToolApproval() {
		return nil
	}
	if s.runSvc() != nil {
		waiting, werr := s.runSvc().SessionHasRunWaitingOnToolApproval(durable, sessionID)
		if werr == nil && waiting {
			return nil
		}
	}
	// A cancelled run or a dismissed tool approval can leave the persisted
	// transcript ending in an assistant message whose tool_calls were never
	// answered. Re-sending that to the provider fails with "An assistant message
	// with 'tool_calls' must be followed by tool messages responding to each
	// 'tool_call_id'." Repair the transcript before it is read for this turn.
	if s.sessStore() != nil {
		if repaired, rerr := s.sessStore().RepairDanglingToolResults(durable, sessionID); rerr != nil {
			telemetry.Emit(durable, slog.LevelWarn, "log", "dangling tool calls repair failed",
				slog.String("session", sessionID), slog.Any("err", rerr))
		} else if repaired > 0 {
			telemetry.Emit(durable, slog.LevelInfo, "log", "dangling tool calls repaired",
				slog.String("session", sessionID), slog.Int("rows", repaired))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The pre-turn compaction runs on the turn's own context, so Esc stops it
	// along with the turn it was making room for. Stopping it cannot leave
	// half a rewrite behind — the checkpoint commits in one transaction or not
	// at all — and the history stays as it was until the next turn compacts.
	// A message whose image the session model refuses sends no request, so
	// there is nothing to make room for; the next turn compacts as usual.
	if imageRefusal == nil {
		if cerr := s.maybeAutoCompactBeforeAppend(ctx, sessionID, channel, modelText, rawInput); cerr != nil {
			telemetry.Emit(ctx, slog.LevelDebug, "log", "auto compact skipped",
				slog.String("session", sessionID), slog.Any("err", cerr))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.userHooks != nil {
		transcriptPath, terr := hook.WriteSessionTranscriptArtifact(s.userHooks.StateRoot(), s.sessStore(), sessionID)
		if terr != nil {
			return terr
		}
		hookOut, herr := s.userHooks.ExecuteUserPromptSubmit(durable, hook.UserPromptSubmitInput{
			BaseInput: hook.BaseInput{
				HookEventName:  hook.EventUserPromptSubmit,
				SessionID:      strings.TrimSpace(sessionID),
				TranscriptPath: transcriptPath,
				Cwd:            s.home(),
				PermissionMode: "on-request",
			},
			Prompt: modelText,
		})
		if herr != nil {
			return herr
		}
		modelText = hook.AppendAdditionalContext(modelText, hookOut.AdditionalContext)
		if hookOut.Blocked {
			msg := strings.TrimSpace(hookOut.StopReason)
			if msg == "" {
				msg = strings.TrimSpace(hookOut.SystemMessage)
			}
			if msg == "" {
				msg = "Operation stopped by hook"
			}
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A slash command (e.g. /plan foo) reaches here with input = the expanded
	// prompt fed to the model and rawInput = the original command the user typed.
	// The model context is reconstructed from PartsJSON, not content (see
	// ParseMessageParts, which prefers parts and treats content as a fallback), so
	// the row's content field is display-only for user turns. Store the raw
	// command there so resume replay shows what the user actually typed, while
	// PartsJSON keeps carrying the expanded prompt for the model.
	if imageRefusal != nil && s.runSvc() != nil {
		// A refused message is kept without starting a run, so the run row's
		// own busy check never sees it: ask the store first, and refuse the
		// message the way a busy session refuses any message rather than write
		// it into a conversation another surface is running.
		if err := s.runSvc().SessionBusy(durable, sessionID); err != nil {
			return err
		}
	}
	userRowID, persistErr = turn.PersistUserTurn(durable, s.sessStore(), turn.UserTurn{
		SessionID:  sessionID,
		ModelInput: content,
		RawInput:   rawInput,
		Parts:      inputParts,
		PartsJSON:  userPartsJSON,
	})
	if persistErr != nil {
		return persistErr
	}
	if imageRefusal != nil {
		// The session model cannot take an image this request would carry,
		// attached now or already in the conversation. The message stays in
		// the conversation — it is what the user said, and after /model a
		// "continue" shows every image to a model that can see it — but no run
		// starts for it, so no request the provider would reject is sent.
		return imageRefusal
	}
	// From here the turn is cancellable again: agBase carries this dispatch's
	// context so a withdrawal decided before the run is registered still stops it.
	agBase := process.AgentContextForProject(ctx, s.stateRoot(), sessionID, runnerProjectKey(s.conversationRunner(sessionID)), s.planProjectRoot(sessionID))
	if list := runSkillSelectionsFromTurn(skills); len(list) > 0 {
		agBase = run.WithExplicitSkillSelections(agBase, list)
	} else {
		agBase = run.WithExplicitSkillSelection(agBase, skillName, skillPath)
	}
	agWrapped, streamFlag, cleanup := s.prepareTUIAgentBase(sessionID, agBase)
	defer cleanup()
	var runIDOut string
	s.setTUITurnBeforeAgent(sessionID, func(agentCtx context.Context, runID string) error {
		// The run exists from here on: this dispatch owes it a run-end
		// notification, and the line that closes it is the turn's own.
		runStarted = true
		// Set the reducer/tracker active run before any tool or usage event for
		// this run can reach it, so per-run counters (the "Worked for" tools/
		// tokens line) key off the real run ID instead of falling back to "".
		if err := agentCtx.Err(); err != nil {
			return err
		}
		// The surface files its own canonical records for this run — a
		// per-response budget, a delivered steer — under this id.
		s.noteTUIRunID(sessionID, runID)
		// The message was stored before the engine created the run it starts.
		// It is that run's first row all the same: a run that ends before
		// writing anything of its own closes after it on replay.
		if err := s.sessStore().BindMessageToRun(durable, sessionID, userRowID, runID); err != nil {
			telemetry.Emit(durable, slog.LevelError, "log", "bind user row failed",
				slog.String("session", sessionID), slog.Int64("row_id", userRowID),
				slog.String("run", runID), slog.Any("err", err))
		}
		// The run's start, in the log both surfaces read: the gateway records
		// its own turns the same way. The fixed id keeps a continuation past an
		// approval — the same run — from recording a second start.
		s.persistRunEvent(agentCtx, event.NewRunEvent("turn-started:"+runID, runID, sessionID, event.RunEventTurnStarted, event.TurnStartedPayload{}, time.Now()))
		s.notifyUIScoped(sessionID, RunStartedMsg{RunID: runID, turn: foreground})
		return nil
	})
	outcome, err := s.Core.Submit(agWrapped, turn.TurnRequest{
		SessionID:     sessionID,
		Origin:        turn.Origin{Surface: turn.SurfaceTUI, ChannelID: channel},
		UserText:      modelText,
		RawInput:      rawInput,
		Parts:         inputParts,
		GoalObjective: strings.TrimSpace(goalObjective),
		SkillName:     skillName,
		SkillPath:     skillPath,
		Skills:        skills,
		BatchInput:    batchInput,
		// Trigger names what caused the turn to hooks and telemetry. Empty is
		// an ordinary message the person sent; a peer message says so.
		Trigger: trigger,
	}, nil)
	res := outcome.Result
	runIDOut = outcome.RunID
	// Also closes the window for non-streamed outcomes before publication or
	// persistence; the stream callback normally acknowledged much earlier.
	if foreground.finish() {
		// The request went out and was billed even though nothing is shown for
		// it, so its usage still reaches the tracker through RunEndedMsg. Only
		// conversation rows are withdrawn; token accounting stays complete,
		// which is what the session totals and the prompt-cache hit-rate
		// numbers are computed from.
		runUsage.runID = strings.TrimSpace(runIDOut)
		if res != nil && res.Summary != nil {
			runUsage.in = res.Summary.Usage.InputTokens
			runUsage.out = res.Summary.Usage.OutputTokens
		}
		s.hydrateRunUsage(&runUsage)
		return nil
	}
	// Submit reports an approval gate as a pause with typed resume state; the
	// rest of this function still reasons in terms of that state, so unwrap it
	// back into the same shape the branches below expect.
	var rae *tool.RequiresActionError
	if r := requiresActionErrorFromOutcome(outcome); r != nil {
		rae = r
		err = rae
	}
	if errors.As(err, &rae) {
		runID := strings.TrimSpace(runIDOut)
		if runID == "" && rae != nil {
			runID = strings.TrimSpace(rae.RunID)
		}
		s.tuiWait(runID)
	}
	// No tuiFinish here: the executor owns the finished-transition and calls
	// it through RunExecutorOptions.Finish, so it has already run by now.
	completion = completeTurn(t0)
	runUsage.runID = strings.TrimSpace(runIDOut)
	if res != nil && res.Summary != nil {
		runUsage.in = res.Summary.Usage.InputTokens
		runUsage.out = res.Summary.Usage.OutputTokens
	}
	s.hydrateRunUsage(&runUsage)
	streamAssistantViaTUI := streamFlag != nil && *streamFlag
	if err != nil {
		var rae *tool.RequiresActionError
		if errors.As(err, &rae) && rae != nil && s.runSvc() != nil {
			rid := strings.TrimSpace(runIDOut)
			if rid == "" {
				rid = strings.TrimSpace(rae.RunID)
			}
			if rid != "" {
				s.persistRequiresActionSnapshot(sessionID, rid, rae.SessionSnapshot)
				s.attachRunWaitForRequiresAction(rid, sessionID, channel, modelText, rae, t0)
				s.emitPartialAssistantFromRAE(rae, streamAssistantViaTUI)
				emitRunEnded = shouldEmitRunEndedOnRequiresAction(true)
				return nil
			}
		}
		if errors.Is(err, state.ErrSessionBusy) {
			// The session was refused: another live process owns its turn, so
			// no run of this message exists and none may be recorded for it.
			// The user row written on the way in comes back out the same way
			// Esc takes a message out of the conversation, and the caller
			// takes the submission back rather than reporting a failed run.
			if userRowID > 0 {
				if werr := s.sessStore().WithdrawUserTurn(durable, sessionID, userRowID); werr != nil {
					telemetry.Emit(durable, slog.LevelError, "log", "withdraw refused-turn row failed",
						slog.String("session", sessionID), slog.Int64("row_id", userRowID), slog.Any("err", werr))
				}
			}
			return err
		}
		s.clearPendingApproval(sessionID)
		// A refusal without words ends the turn exactly where the user stopped
		// it — answered where the call asked (plan 127) or resumed (129): the
		// refusal results are already written, so this is a cancel's finish —
		// no error card, the run ends cancelled.
		if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {
			// Persist what the user already saw: completed tool calls/results
			// (from the partial session capture) and the streamed partial
			// assistant text/reasoning. Without this a cancelled run loses every
			// message it produced - the next round and /resume only see the
			// pre-run user message.
			s.persistCancelledTurnOutcome(sessionID, runUsage.runID, completion)
			s.notifyUIScoped(sessionID, StreamResetMsg{turn: foreground})
			return nil
		}
		// Persist the partial session capture (completed tool calls/results
		// from the last successful iteration) so the next turn or /resume
		// does not lose context. Without this a transient LLM error (429,
		// network, etc.) drops every message the assistant produced in this
		// turn — the session store only has the user message, and the LLM
		// rebuilds context from scratch on the next attempt, losing the
		// work already done (tool calls executed, files read, etc.).
		s.persistCancelledTurnOutcome(sessionID, runUsage.runID, completion)
		// An explicit skill load that failed already showed its own Skill
		// failure card before the first LLM request; a generic error card
		// would repeat the same news twice.
		var skillLoadErr *run.ExplicitSkillLoadError
		if errors.As(err, &skillLoadErr) {
			// Kept here rather than sunk into the engine (plan 307): a failed
			// skill load happens before Submit, so the engine never saw this
			// turn and has no record of it — this call is the only witness.
			telemetry.Emit(ctx, slog.LevelError, "turn", "turn failed",
				slog.String("session", sessionID), slog.String("skill", skillLoadErr.SkillName),
				slog.String("elapsed", time.Since(t0).String()), slog.Any("err", err),
				slog.String("reason", "skill_load"))
			return err
		}
		explained := llm.ExplainError(err)
		if !callerRendersReturnedError {
			s.notifyUIScoped(sessionID, NewMessageMsg{Msg: Message{
				Kind:      MsgKindError,
				Content:   explained,
				Timestamp: time.Now(),
			}})
		}
		s.persistRunTurnError(sessionID, runUsage.runID, explained)
		return err
	}
	s.clearPendingApproval(sessionID)
	s.appendAssistantOutcome(sessionID, runIDOut, channel, modelText, completion, res, streamAssistantViaTUI, out)
	return nil
}

func (s *ChatSession) preferredSessionID() string {
	if s == nil {
		return "default"
	}
	sid := strings.TrimSpace(s.PreferredSurfaceTranscriptSessionID(context.Background()))
	if sid == "" {
		sid = "default"
	}
	return sid
}

// SyncConfig adopts the configuration a surface has just written, without
// waiting for the next turn boundary. Connect uses this seam: the wizard wrote
// the new provider to the state database, and the session it was launched from
// must see that provider before the model it configured can be adopted.
//
// The read-back is the turn boundary's own path — Environment.SyncConfigFromDB
// composes the file's startup sections with the database's runtime sections and
// applies the result only when the snapshot moved — so there is no second way
// for a configuration to reach a running session. A hand-edited
// forebrain.yaml is not a source here at all: it takes effect on restart
// (plan 189).
func (s *ChatSession) SyncConfig(ctx context.Context) error {
	if s == nil || s.Env == nil {
		return fmt.Errorf("chat session unavailable")
	}
	return s.Env.SyncConfigFromDB(ctx)
}

// adoptConfig re-points the config pointers the session itself owns. An
// application swaps run.Deps.Config() for a freshly composed value rather than
// overwriting it in place, so every holder has to be told: the environment
// re-points its own hooks and the runner, and these are the TUI's.
func (s *ChatSession) adoptConfig(next *appcfg.Root) {
	if s == nil || next == nil {
		return
	}
	if s.userHooks != nil {
		s.userHooks.Cfg = next
	}
}

// PermissionPresets lists the built-in presets described under this
// session's settings, and names the one the session is running under — the
// shared reading (Runner.SessionPresetFor): the persisted row first, the
// in-process preset when no row exists, "" when neither names one.
func (s *ChatSession) PermissionPresets(sessionID string) ([]safety.ApprovalPreset, string) {
	presets := safety.BuiltinApprovalPresets()
	for i := range presets {
		presets[i].Description = presets[i].DescriptionFor(s.cfg())
	}
	return presets, s.runner().SessionPresetFor(context.Background(), sessionID).Current
}

// errYOLOPresetFixed refuses a preset change in a --yolo process, where every
// conversation runs with full access whatever its own row says.
var errYOLOPresetFixed = errors.New("permissions: yolo_preset_fixed — --yolo runs every conversation with full access")

// ApplyPermissionPreset switches the session to one of the built-in approval
// presets and reports the resulting state.
//
// Both halves of the preset are scoped to this session in the permission
// store, and the choice is persisted as the session's own row before it is
// applied — the row is what the web surface, a resumed session and the next
// process restore. Nothing is written to forebrain.yaml or to the live
// config: a preset picked to get through one task governs neither the other
// conversations of this process nor a new session, and a reload of the
// config cannot undo it. Editing forebrain.yaml is what a default for every
// conversation is for.
func (s *ChatSession) ApplyPermissionPreset(sessionID, presetID string) (string, error) {
	if s == nil || s.runner() == nil {
		return "", fmt.Errorf("permissions: unavailable")
	}
	preset, ok := safety.ApprovalPresetByID(presetID)
	if !ok {
		return "", fmt.Errorf("permissions: unknown preset %q", strings.TrimSpace(presetID))
	}
	// A batch task's posture is the task sandbox with no approvals, which its
	// project type decides (plans/150): the picker cannot change it, and a row
	// written here would describe a session that never runs that way.
	if r := s.runner(); r != nil && r.ProjectType() == state.ProjectTypeBatch {
		return "", fmt.Errorf("permissions: batch_preset_fixed — a batch project's tasks always run limited to their own workspace with no approvals")
	}
	// --yolo outranks every session's row for the life of the process, so a
	// row written here would be reported as switched while nothing changed.
	if safety.RuntimeYOLOEnabled() {
		return "", errYOLOPresetFixed
	}
	// Persist first, apply second — a choice that failed to persist never
	// ran only in memory either.
	if r := s.runner(); r != nil && r.Deps != nil && r.Deps.SessionStore != nil {
		if _, err := r.Deps.SessionStore.SaveSessionPermissionPreset(context.Background(), sessionID, preset.ID, state.SessionPresetSourcePicker); err != nil {
			slog.Error("persist session approval preset", "session_id", sessionID, "err", err)
			s.notifyUI(NewMessageMsg{Msg: Message{
				Kind:      MsgKindError,
				Content:   "preset not saved: " + err.Error(),
				Timestamp: time.Now(),
			}})
		}
	}
	for _, update := range preset.SessionUpdatesForLaunch(sessionID, s.runner().Config(), s.runner().LaunchProject) {
		s.runner().ApplyPermissionUpdate(update)
	}
	cfg := safety.ConfigForSnapshot(s.cfg(), s.runner().PermissionSnapshotForSession(sessionID))
	return preset.Label + " for this session: " + preset.DescriptionFor(cfg), nil
}

type userShellExecution struct {
	cancel    context.CancelFunc
	auxiliary bool
}

func (s *ChatSession) RunSurfaceShellCommand(ctx context.Context, sessionID string, channel string, rawInput string) error {
	if s == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = "tui"
	}
	command := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawInput), "!"))
	if command == "" {
		return nil
	}
	return s.runSurfaceUserShellCommand(ctx, sid, ch, command, rawInput)
}

func (s *ChatSession) runSurfaceUserShellCommand(ctx context.Context, sessionID string, channel string, command string, rawInput string) error {
	auxiliary := false
	if strings.EqualFold(channel, "tui") {
		auxiliary = s.tuiRunActiveFor(sessionID)
	}
	runCtx, cancel := context.WithCancel(ctx)
	exec := s.beginUserShellExecution(sessionID, cancel, auxiliary)
	defer s.endUserShellExecution(sessionID, exec)

	turnStartedAt := time.Now()
	if !auxiliary {
		s.notifyUI(RunStartedMsg{RunID: userShellRunID(command)})
		defer func() {
			completion := completeTurn(turnStartedAt)
			s.notifyUI(RunEndedMsg{
				RunID:          userShellRunID(command),
				WorkedDuration: completion.Duration,
				ClosesTurn:     true,
			})
		}()
	}

	startedAt := time.Now()
	stepID := userShellStepID(command)
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    stepID,
		ToolName:  "shell",
		Summary:   "running " + strings.TrimSpace(command),
		Timestamp: startedAt,
		ToolMeta: tool.ToolMeta{
			ToolName:   "shell",
			Status:     "running",
			Purpose:    "Run a shell command requested by the user.",
			Invocation: strings.TrimSpace(command),
			Input: map[string]any{
				"command": strings.TrimSpace(command),
			},
		},
	}})

	onOutput := func(_ safety.OutputStream, chunk []byte) {
		if len(chunk) == 0 {
			return
		}
		s.notifyUI(NewMessageMsg{Msg: Message{
			Kind:            MsgKindTool,
			StepID:          stepID,
			ToolName:        "shell",
			Content:         string(chunk),
			Summary:         "running " + strings.TrimSpace(command),
			ToolOutputDelta: true,
			Timestamp:       time.Now(),
			ToolMeta: tool.ToolMeta{
				ToolName:   "shell",
				Status:     "running",
				Purpose:    "Run a shell command requested by the user.",
				Invocation: strings.TrimSpace(command),
				Input:      map[string]any{"command": strings.TrimSpace(command)},
			},
		}})
	}
	res, meta, err := s.executeUserShellCommand(runCtx, command, onOutput)
	timing := res.ExecutionTiming
	body := formatUserShellResultForHistory(command, res, timing.StartedAt, timing.CompletedAt, err)
	if s.sessStore() != nil {
		// Each append upserts the session row in its own transaction.
		if strings.TrimSpace(rawInput) != "" {
			_, _ = s.sessStore().Append(context.Background(), sessionID, "user", strings.TrimSpace(rawInput))
		}
		metaJSON := mustMarshalUserShellMeta(meta)
		_, _ = s.sessStore().AppendShellCommandTurn(context.Background(), sessionID, body, metaJSON, timing)
	}

	content := renderUserShellResultForUI(res, err)
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    stepID,
		ToolName:  "shell",
		Content:   content,
		Summary:   userShellSummary(command, res, err),
		Duration:  timing.Duration,
		Timestamp: timing.CompletedAt,
		ToolMeta:  meta,
	}})

	return err
}

func (s *ChatSession) executeUserShellCommand(ctx context.Context, command string, onOutput func(safety.OutputStream, []byte)) (safety.CommandResult, tool.ToolMeta, error) {
	if s != nil {
		s.refreshSandboxRuntime()
	}
	manager := safety.NewManager()
	if s != nil && s.sandbox() != nil {
		manager = s.sandbox()
	}
	cfg := s.cfg()
	workDir, _ := os.Getwd()
	env := homepkg.SafeSubprocessEnv(os.Environ(), homepkg.Options{
		ExplicitEnv: map[string]string{
			"FOREBRAIN_HOME":       strings.TrimSpace(s.home()),
			"FOREBRAIN_SESSION_ID": strings.TrimSpace(s.preferredSessionID()),
		},
	})
	res, decision, err := manager.RunCommand(ctx, cfg, safety.CommandRequest{
		ToolKind: safety.ToolKindUserShell,
		Command:  strings.TrimSpace(command),
		WorkDir:  workDir,
		Timeout:  time.Hour,
		Env:      env,
		OnOutput: onOutput,
	})
	meta := tool.ToolMeta{
		ToolName:   "shell",
		Status:     userShellStatus(err, res.ExitCode),
		Purpose:    "Run a shell command requested by the user.",
		Invocation: strings.TrimSpace(command),
		Input: map[string]any{
			"command":      strings.TrimSpace(command),
			"sandbox_mode": decision.ModeString(),
		},
	}
	return res, meta, err
}

func (s *ChatSession) beginUserShellExecution(sessionID string, cancel context.CancelFunc, auxiliary bool) *userShellExecution {
	if s == nil {
		return nil
	}
	s.tuiRunMu.Lock()
	defer s.tuiRunMu.Unlock()
	if s.tuiUserShells == nil {
		s.tuiUserShells = make(map[string][]*userShellExecution)
	}
	exec := &userShellExecution{cancel: cancel, auxiliary: auxiliary}
	s.tuiUserShells[strings.TrimSpace(sessionID)] = append(s.tuiUserShells[strings.TrimSpace(sessionID)], exec)
	return exec
}

func (s *ChatSession) endUserShellExecution(sessionID string, exec *userShellExecution) {
	if s == nil || exec == nil {
		return
	}
	s.tuiRunMu.Lock()
	defer s.tuiRunMu.Unlock()
	key := strings.TrimSpace(sessionID)
	items := s.tuiUserShells[key]
	if len(items) == 0 {
		return
	}
	next := items[:0]
	for _, item := range items {
		if item != exec {
			next = append(next, item)
		}
	}
	if len(next) == 0 {
		delete(s.tuiUserShells, key)
		return
	}
	s.tuiUserShells[key] = next
}

func mustMarshalUserShellMeta(meta tool.ToolMeta) string {
	if strings.TrimSpace(meta.ToolName) == "" {
		return ""
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return ""
	}
	return string(b)
}

func formatUserShellResultForHistory(command string, res safety.CommandResult, startedAt time.Time, finishedAt time.Time, err error) string {
	var out strings.Builder
	out.WriteString("<user_shell_command>\n")
	out.WriteString("<command>\n")
	out.WriteString(strings.TrimSpace(command))
	out.WriteString("\n</command>\n")
	out.WriteString("<result>\n")
	out.WriteString(fmt.Sprintf("Exit code: %d\n", res.ExitCode))
	out.WriteString(fmt.Sprintf("Duration: %.4f seconds\n", finishedAt.Sub(startedAt).Seconds()))
	body := strings.TrimSpace(strings.TrimSpace(res.Stdout + "\n" + res.Stderr))
	if body == "" && err != nil {
		body = strings.TrimSpace(err.Error())
	}
	if body != "" {
		out.WriteString("Output:\n")
		out.WriteString(body)
		out.WriteString("\n")
	}
	out.WriteString("</result>\n")
	out.WriteString("</user_shell_command>")
	return out.String()
}

func renderUserShellResultForUI(res safety.CommandResult, err error) string {
	body := strings.TrimSpace(strings.TrimSpace(res.Stdout + "\n" + res.Stderr))
	if body == "" && err != nil {
		return strings.TrimSpace(err.Error())
	}
	return body
}

func userShellSummary(command string, res safety.CommandResult, err error) string {
	if err != nil {
		return "failed: " + strings.TrimSpace(command)
	}
	if res.ExitCode != 0 {
		return fmt.Sprintf("ran %s exit %d", strings.TrimSpace(command), res.ExitCode)
	}
	return "ran " + strings.TrimSpace(command)
}

func userShellStatus(err error, exitCode int) string {
	if err != nil || exitCode != 0 {
		return "failed"
	}
	return "completed"
}

func userShellRunID(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "user-shell"
	}
	return "user-shell:" + command
}

func userShellStepID(command string) string {
	return userShellRunID(command) + ":tool"
}

// --- panel support (/status, /mcp interactive panels) ---

// NotifyUIMessage posts one UI notification through the session's serialized
// dispatcher. The main loop wires it into surfaces that must reach the loop
// from outside its goroutine (approval sink → panel close).
func (s *ChatSession) NotifyUIMessage(msg any) {
	if s == nil {
		return
	}
	s.notifyUI(msg)
}

// PanelStatusReport assembles the /status projection for the panel.
func (s *ChatSession) PanelStatusReport(sessionID string) (turn.StatusReport, error) {
	cfg := mcpConfigFromChatSession(s)
	if cfg == nil || s.runner() == nil {
		return turn.StatusReport{}, errPanelUnavailable
	}
	return turn.BuildStatusReport(context.Background(), s.statusSource(cfg, sessionID, false)), nil
}

// PanelMCPInventory assembles the /mcp projection for the panel. It never
// waits on an MCP startup in flight.
func (s *ChatSession) PanelMCPInventory() (*turn.MCPInventory, error) {
	if s == nil || s.sessionRunner() == nil {
		return nil, errPanelUnavailable
	}
	inv := turn.BuildMCPInventory(s.mcpInventorySource())
	return &inv, nil
}

// PanelAuthenticateMCP runs the local OAuth flow for one server off the main
// loop, reporting the URL to open and then the outcome as MCPAuthMsg.
func (s *ChatSession) PanelAuthenticateMCP(serverName string) {
	go func() {
		url, err := s.startMCPLocalOAuth(serverName, func(result string) {
			s.notifyUI(MCPAuthMsg{Server: serverName, Result: result})
		})
		if err != nil {
			s.notifyUI(MCPAuthMsg{Server: serverName, Result: err.Error()})
			return
		}
		s.notifyUI(MCPAuthMsg{Server: serverName, URL: url})
	}()
}

// PanelSetMCPDisabled records a server's Disable/Enable choice for the next
// session in the agent's store, the same action the web runs. The user's YAML
// is never rewritten, and this session's servers and tool table do not move.
func (s *ChatSession) PanelSetMCPDisabled(serverName string, disable bool) (string, error) {
	r := s.sessionRunner()
	if r == nil {
		return "", errPanelUnavailable
	}
	return turn.SetMCPServerDisabled(r.WorkspaceRoot, r.MCPServers, r.MCPDisabled, serverName, disable)
}

// PanelListMCPResources fetches one server's resource list off the main loop
// and reports it as MCPResourcesMsg.
func (s *ChatSession) PanelListMCPResources(serverName string) {
	r := s.sessionRunner()
	go func() {
		msg := MCPResourcesMsg{Server: serverName}
		reg := r.MCPRegistry()
		if reg == nil {
			msg.Err = "mcp: no live connection"
			s.notifyUI(msg)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		items, err := reg.ResourceInfos(ctx, serverName)
		if err != nil {
			msg.Err = err.Error()
		}
		msg.Items = items
		s.notifyUI(msg)
	}()
}

// SubscribeMCPStatusTick forwards MCP startup state changes to the UI loop so
// an open /mcp panel repaints in place. The callback only posts a message; it
// never blocks the registry. The tool table is published after the last
// server settles, so a settled snapshot also posts one more tick once the
// table is there — the panel's tool counts would otherwise wait for a key.
func (s *ChatSession) SubscribeMCPStatusTick() (func(), bool) {
	r := s.sessionRunner()
	if r == nil {
		return nil, false
	}
	cancel := r.MCPStartup().Subscribe(func(snap run.MCPSnapshot) {
		s.notifyUI(MCPStatusTickMsg{})
		if !snap.Pending {
			go func() {
				_ = r.LoadedTools()
				s.notifyUI(MCPStatusTickMsg{})
			}()
		}
	})
	return cancel, true
}

var errPanelUnavailable = errors.New("panel unavailable")

// lspControl is the /lsp panel's slice of the session's runner: nil when this
// runtime has no language servers.
func (s *ChatSession) lspControl() tool.CodeIntelControl {
	r := s.sessionRunner()
	if r == nil {
		return nil
	}
	return r.CodeIntelControl
}

// PanelLSPSnapshot answers what /lsp shows. The snapshot never blocks on a
// probe or an install: both report through SubscribeLSPStatus.
func (s *ChatSession) PanelLSPSnapshot() (event.LSPSnapshot, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return event.LSPSnapshot{}, errPanelUnavailable
	}
	return ctl.Snapshot(), nil
}

// PanelSetLSPEnabled enables or disables one server. The reply is the sentence
// the panel shows; the control plane owns what the change does.
func (s *ChatSession) PanelSetLSPEnabled(serverID string, enabled bool) (string, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return "", errPanelUnavailable
	}
	if err := ctl.SetEnabled(serverID, enabled); err != nil {
		return "", err
	}
	if enabled {
		return "Enabled. Diagnostics start with the next edit; the lsp tool appears in new sessions.", nil
	}
	return "Disabled. Its instances in this project have stopped.", nil
}

// PanelRestartLSP restarts one server's instances in this project.
func (s *ChatSession) PanelRestartLSP(serverID string) (string, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return "", errPanelUnavailable
	}
	if err := ctl.Restart(serverID); err != nil {
		return "", err
	}
	return "Restarting…", nil
}

// PanelInstallLSP starts the server's install recipe off the main loop. Every
// call returns at once; output and outcome arrive through the snapshot.
func (s *ChatSession) PanelInstallLSP(serverID string) (string, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return "", errPanelUnavailable
	}
	command := ""
	for _, srv := range ctl.Snapshot().Servers {
		if srv.ID == serverID {
			command = srv.InstallCommand
			break
		}
	}
	go func() { _ = ctl.Install(context.Background(), serverID, nil) }()
	return "Installing: " + command, nil
}

// PanelResetLSPRecommendations turns recommendations back on.
func (s *ChatSession) PanelResetLSPRecommendations() (string, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return "", errPanelUnavailable
	}
	if err := ctl.ResetRecommendations(); err != nil {
		return "", err
	}
	return "Recommendations are back on.", nil
}

// SubscribeLSPStatus forwards language-server snapshot changes to the UI loop
// so an open /lsp panel repaints in place. The callback only posts a message.
func (s *ChatSession) SubscribeLSPStatus() (func(), bool) {
	ctl := s.lspControl()
	if ctl == nil {
		return nil, false
	}
	return ctl.Subscribe(func(event.LSPSnapshot) { s.notifyUI(LSPStatusTickMsg{}) }), true
}

// PanelProcesses lists the background processes running in this harness
// process right now (plan 520): the base runner and the pooled project runners
// of the environment, across conversations — a subagent's process rides its
// conversation's runner, so the same snapshot covers it. Another harness
// process or gateway replica is not reached.
func (s *ChatSession) PanelProcesses() ([]tool.ProcessInfo, error) {
	if s == nil || s.Env == nil {
		return nil, errPanelUnavailable
	}
	return s.Env.ListBackgroundProcesses(), nil
}

// SubscribeProcessChanges adapts the environment's process-change subscription
// to the watcher's channel shape (plan 654, mirroring SubscribePeerTree): a
// cap-1 channel coalesces a burst of starts/exits into one re-read. A session
// with no environment answers a channel that never fires.
func (s *ChatSession) SubscribeProcessChanges(_ context.Context) (<-chan struct{}, func()) {
	silent := make(chan struct{})
	if s == nil || s.Env == nil {
		return silent, func() {}
	}
	notify := make(chan struct{}, 1)
	cancel := s.Env.SubscribeProcessChanges(func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	return notify, cancel
}

// PanelStopProcess stops one background process by id through the engine's one
// stop helper: the exit wake is suppressed, the process group killed, and the
// wait bounded. The answer is the engine's snapshot — running:false is the only
// answer the panel removes a row for; ErrProcessStillRunning keeps it listed
// and marked stopping.
func (s *ChatSession) PanelStopProcess(id int, reason string) (tool.ProcessInfo, error) {
	if s == nil || s.Env == nil {
		return tool.ProcessInfo{}, errPanelUnavailable
	}
	return s.Env.KillBackgroundProcess(id, reason)
}

// PanelProcessLog reads one process's bounded log tail through the engine (the
// same tail the REST endpoint serves: at most 2000 lines and 64 KiB). The
// process may be running or already exited.
func (s *ChatSession) PanelProcessLog(id, tail int) (tool.ProcessLogView, error) {
	if s == nil || s.Env == nil {
		return tool.ProcessLogView{}, errPanelUnavailable
	}
	return s.Env.BackgroundProcessLog(id, tail)
}

// DecideLSPRecommendation applies the user's answer and returns the line
// the transcript shows for it ("" when there is nothing to say).
func (s *ChatSession) DecideLSPRecommendation(rec event.LSPRecommendation, choice event.LSPRecommendationChoice) (string, error) {
	ctl := s.lspControl()
	if ctl == nil {
		return "", errPanelUnavailable
	}
	if choice == event.LSPChoiceInstall {
		// Decide first, watch after: the decision is what starts the
		// install, and the watcher's subscription must never observe the
		// pre-start snapshot of a retry (a previous attempt's failure).
		if err := ctl.DecideRecommendation(rec.ID, choice); err != nil {
			return "", err
		}
		s.watchLSPInstall(ctl, rec)
		return "Installing " + rec.DisplayName + ": " + rec.InstallCommand, nil
	}
	if err := ctl.DecideRecommendation(rec.ID, choice); err != nil {
		return "", err
	}
	switch choice {
	case event.LSPChoiceEnable:
		return rec.DisplayName + " enabled for " + strings.Join(rec.Languages, ", ") + ". Diagnostics start with the next edit.", nil
	case event.LSPChoiceNotNow:
		if ctl.Snapshot().RecommendationsDisabled {
			return "Language server recommendations are now off (dismissed 5 times in a row). Turn them back on in /lsp.", nil
		}
		return "Not now. No language server will be suggested again in this session.", nil
	case event.LSPChoiceNever:
		return rec.ServerID + " will not be suggested again. /lsp can still enable it.", nil
	case event.LSPChoiceDisableAll:
		return "Language server recommendations are off. Turn them back on in /lsp.", nil
	}
	return "", nil
}

// watchLSPInstall follows the install a recommendation started: every new
// output line becomes the transient status line, and the outcome — the
// enabled line or the failure tail — becomes one transcript frame. The
// snapshot is the same one every surface reads, so the /lsp panel shows the
// same install this reports. The returned stop ends the watch early.
func (s *ChatSession) watchLSPInstall(ctl tool.CodeIntelControl, rec event.LSPRecommendation) (stop func()) {
	var (
		lastLine   string
		wasRunning bool
		done       bool
		mu         sync.Mutex
	)
	var cancel func()
	cancel = ctl.Subscribe(func(snap event.LSPSnapshot) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		for _, srv := range snap.Servers {
			if srv.ID != rec.ServerID {
				continue
			}
			if srv.Installing {
				wasRunning = true
				if n := len(srv.InstallLog); n > 0 && srv.InstallLog[n-1] != lastLine {
					lastLine = srv.InstallLog[n-1]
					s.notifyUI(LSPInstallProgressMsg{ServerID: srv.ID, Line: lastLine})
				}
				return
			}
			if srv.InstallError != "" && !wasRunning {
				// The install finished (or never truly started) between two
				// snapshots: the failure it carries is already terminal. Report
				// it without having seen Installing — otherwise the watch would
				// wait for an end that already happened.
				done = true
				cancel()
				s.notifyUI(LSPInstallDoneMsg{ServerID: srv.ID, Err: srv.InstallError})
				return
			}
			if wasRunning {
				done = true
				cancel()
				if srv.InstallError != "" {
					s.notifyUI(LSPInstallDoneMsg{ServerID: srv.ID, Err: srv.InstallError})
				} else {
					s.notifyUI(LSPInstallDoneMsg{ServerID: srv.ID, Text: rec.DisplayName + " installed and enabled for " + strings.Join(rec.Languages, ", ") + ". Diagnostics start with the next edit."})
				}
			}
			return
		}
	})
	return func() {
		mu.Lock()
		done = true
		mu.Unlock()
		cancel()
	}
}

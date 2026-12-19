package turn

import (
	"context"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

type RunEventStore interface {
	GetRun(ctx context.Context, id string) (*state.Run, error)
	ListRunEvents(ctx context.Context, runID string, limit int) ([]state.SessionEvent, error)
	ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]state.Run, error)
}

type ChildRunStore interface {
	ListChildRuns(ctx context.Context, parentRunID string, limit int, statuses ...state.RunStatus) ([]state.Run, error)
}

// FirstTokenStore records the one first-token wait each run keeps: how long the
// turn waited for the model's first output. It is written once per run — a
// continuation past an approval is the same run — and a run that never produced
// output keeps nothing.
type FirstTokenStore interface {
	StampRunFirstToken(ctx context.Context, runID string, wait time.Duration) error
}

type SessionRepository interface {
	Ensure(ctx context.Context, id string, title string) error
	EnsureAt(ctx context.Context, id, title string, birth state.SessionBirth) error
	SetTitle(ctx context.Context, id string, title string) error
	ListRecentMessages(ctx context.Context, sessionID string, limit int) ([]state.Message, error)
}

type PermissionFacade interface {
	PermissionSnapshot() safety.Snapshot
	PermissionSnapshotForSession(sessionID string) safety.Snapshot
	EvaluatePermission(toolName, input string) safety.Decision
	EvaluatePermissionForSession(sessionID, toolName, input string) safety.Decision
	ExplainPermission(toolName, input string) safety.ExplainResult
	ExplainPermissionForSession(sessionID, toolName, input string) safety.ExplainResult
	ApplyPermissionUpdate(update safety.PermissionUpdate)
}

type Service struct {
	workspaceRoot      string
	runEventStore      RunEventStore
	childRunStore      ChildRunStore
	sessionStore       SessionRepository
	permissionFacade   PermissionFacade
	inputHistoryReader InputHistoryReader
	runner             RunExecutor
	locker             ForegroundLocker
	sessionSource      string
	approval           ApprovalGate
	commands           CommandService
	chatgptModels      ChatGPTModelsSource
	opencodeModels     OpenCodeModelsSource
	autoContinue       *autoContinuer
	// suggestions offers the idle composer's next-step ghost text after a turn
	// ends (suggestion.go). Nil leaves every turn without an offer.
	suggestions *suggester
	// sideQuestions keeps each conversation's side questions (/btw) and runs
	// the request one is answered by (side_question.go). Nil answers /btw with
	// the sentence that says it cannot run here.
	sideQuestions *sideQuestionBoard
	// paidTier is the choice a spent free tier offers (paid_tier.go): the
	// sibling of auto-continue, holding the offers waiting for the reader's
	// answer per conversation.
	paidTier     *paidTierBoard
	paidTierOnce sync.Once
	firstTokens  FirstTokenStore
	// batchTasks is the engine's view of a batch execution: which task a
	// conversation is, and the transition that starts it. Nil leaves every
	// turn on the ordinary path.
	batchTasks BatchTaskStore
	// batchArtifacts is the artifact store the engine registers deliverables
	// through: the batch outputs scan and the coding turn-end top-up share it,
	// so both read the same session-level version check.
	batchArtifacts BatchArtifactStore
	// batchOnEnd is told how every execution ended. A surface that notifies an
	// integrating system passes it.
	batchOnEnd func(context.Context, BatchExecutionEnd)
	// runEventPublisher carries the execution's own state to wherever the
	// conversation's frames are kept: the durable event log when a surface has
	// one, so a page that binds mid-run replays the state instead of asking
	// the task over and over. Nil is a service whose surface has no such log
	// and needs none (the terminal renders its own session in process).
	runEventPublisher func(context.Context, event.RunEvent) error
	// configSync runs at the turn boundary, before any queueing or execution:
	// the one place a running process adopts a new configuration (plan 187).
	// Nil — a service whose runtime has no composed configuration to re-read —
	// keeps every turn on the configuration it already holds.
	configSync func(context.Context) error
}

type Option func(*Service)

// WithWorkspaceRoot sets the active primary agent's workspace directory. The
// per-agent stores this service reads (currently the subagent ledger) hang off
// it, so passing FOREBRAIN_HOME here would serve one agent's history to every
// agent — and would miss the ledger the runner actually writes.
func WithWorkspaceRoot(root string) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.workspaceRoot = root
	}
}

func WithRunEventStore(store RunEventStore) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.runEventStore = store
	}
}

// WithRunEventPublisher installs where a run's own events are sent when the
// engine is the producer: today the batch execution's state. A surface with a
// durable event log passes its publish (the gateway's, which records the event
// and fans it out to every page watching the session); a surface without one
// passes nothing, and the engine then tells nobody but the onEnd hook.
func WithRunEventPublisher(publish func(context.Context, event.RunEvent) error) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.runEventPublisher = publish
	}
}

func WithChildRunStore(store ChildRunStore) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.childRunStore = store
	}
}

func WithSessionStore(store SessionRepository) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.sessionStore = store
	}
}

// WithChatGPTModels installs the ChatGPT subscription model source used by
// live model-catalog listings. Without it, listings answer from the static
// catalog and report ChatGPT as unconfigured.
func WithChatGPTModels(src ChatGPTModelsSource) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.chatgptModels = src
	}
}

// WithOpenCodeModels installs the OpenCode model source used by live
// model-catalog listings. Without it, no OpenCode block is queried at all: the
// OpenAI-compatible surfaces have no entry in the static catalog, so there
// would be nothing to answer with.
func WithOpenCodeModels(src OpenCodeModelsSource) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.opencodeModels = src
	}
}

// WithConfigSync installs the per-turn configuration sync Submit runs before
// any queueing or execution (plan 187). The runtime hands its
// SyncConfigFromDB here: a running turn never sees its configuration move,
// and a change one surface wrote becomes effective on every surface's next
// turn. A sync error fails the turn — the write side validated before
// storing, so a read that errors means the store itself is broken.
func WithConfigSync(sync func(context.Context) error) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.configSync = sync
	}
}

func WithPermissionFacade(facade PermissionFacade) Option {
	return func(s *Service) {
		if s == nil {
			return
		}
		s.permissionFacade = facade
	}
}

// WithRunExecutor installs the agent-run port used by Submit.
func WithRunExecutor(runner RunExecutor) Option {
	return func(s *Service) {
		if s != nil {
			s.runner = runner
		}
	}
}

// WithFirstTokenStore installs the port that records how long each run waited
// for the model's first output. Without it the engine measures nothing.
func WithFirstTokenStore(store FirstTokenStore) Option {
	return func(s *Service) {
		if s != nil {
			s.firstTokens = store
		}
	}
}

// SetRunExecutor installs the agent-run port after construction.
//
// A surface whose executor options close over the surface itself cannot pass
// WithRunExecutor to New, because the surface does not exist yet at that point.
// The TUI assigns a whole replacement Service for the same reason; the gateway
// hands its Server to the Core, so it needs to fill this one field in.
func (s *Service) SetRunExecutor(runner RunExecutor) {
	if s == nil {
		return
	}
	s.runner = runner
}

// WithForegroundLocker installs the per-session foreground lock port.
func WithForegroundLocker(locker ForegroundLocker) Option {
	return func(s *Service) {
		if s != nil {
			s.locker = locker
		}
	}
}

// WithSessionSource sets the ID source used for new sessions.
func WithSessionSource(source string) Option {
	return func(s *Service) {
		if s != nil {
			s.sessionSource = source
		}
	}
}

// WithApprovalGate installs the pending-approval gate port.
func WithApprovalGate(gate ApprovalGate) Option {
	return func(s *Service) {
		if s != nil {
			s.approval = gate
		}
	}
}

func New(opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

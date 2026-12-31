package agentws

import (
	"context"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// Deps carries engine and cross-replica capabilities injected by the gateway
// package, keeping agentws free of an import cycle with package gateway.
type Deps struct {
	Env *process.Environment
	// RunRT is the shared run store (DB truth for runs, leases, dedup).
	RunRT *state.RunStore
	// SyncConfig syncs composed config from the DB (env.SyncConfigFromDB).
	SyncConfig func(ctx context.Context) error
	// AgentExists reports whether agentID is a defined primary agent in the
	// freshly synced config.
	AgentExists func(agentID string) bool
	// SessionAgentID reads fb_sessions.agent_id bypassing ownership gate.
	SessionAgentID func(ctx context.Context, sessionID string) (string, error)
	// SessionStore returns the immutable per-tenant session store.
	SessionStore func(agentID string) *state.SessionStore
	// TenantWorkspace returns the primary agent's workspace root.
	TenantWorkspace func(agentID string) string
	// TenantRunner resolves the runner serving a session.
	TenantRunner func(ctx context.Context, sessionID string) *run.Runner
	// CoreForTenant returns a turn.Service bound to this tenant's store.
	CoreForTenant func(agentID string) *turn.Service
	// WithTurnStreamSink installs a foreground stream sink on the turn context
	// (run.EventStreamSink -> gateway run-event bus) so main-turn assistant and
	// reasoning deltas and first-token notices reach RunEvents subscribers.
	WithTurnStreamSink func(ctx context.Context, runID, sessionID string, onFirstToken func()) context.Context
	// WithTurnStepHook installs a tool step hook on the turn context publishing
	// canonical tool run events to the gateway run-event bus.
	WithTurnStepHook func(ctx context.Context, runID, sessionID string) context.Context
	// SettleRun finalizes controller/run-row lifecycle after Submit returns.
	SettleRun func(ctx context.Context, sessionID, runID string, status state.RunStatus)
	// PublishRunEvent publishes one canonical run event into the gateway bus.
	PublishRunEvent func(ctx context.Context, evt event.RunEvent) error
	// SubscribeSessionEvents subscribes deliver to live bus events of sessionID
	// (all run IDs on that session; subscriber filters runId).
	SubscribeSessionEvents func(sessionID string, deliver func(event.RunEvent)) (cancel func(), ok bool)
	// CancelLocalRun cancels a run executing on this replica (s.cancelRun).
	CancelLocalRun func(ctx context.Context, sessionID, runID string) (invoked bool)
	// ForwardInternalOp forwards an internal agentws op to the replica that
	// owns runID (or the session's live run owner when runID is empty).
	// forwarded=false with nil error means no other replica owns it (act local).
	ForwardInternalOp func(ctx context.Context, runID, sessionID, op string, body any) (forwarded bool, status int, respBody []byte, err error)
	// CompactLocalSession runs manual compaction locally on this replica.
	CompactLocalSession func(ctx context.Context, sessionID string) (compacted bool, reason string, err error)
	// UpdateAgentsSection runs a read-modify-write of config section "agents"
	// through ConfigStore.UpdateSection (validator enforced).
	UpdateAgentsSection func(ctx context.Context, fn func(*appcfg.AgentsSection) error) error
	// AgentsChanged propagates a local agents-section write to local runtime
	// state and rebuilds cached tenant base runners (sibling recompute).
	AgentsChanged func(ctx context.Context, agentID string)
	// ListModels returns model catalog rows (same source as GET /api/models).
	ListModels func(ctx context.Context) ([]turn.ModelRecord, error)
}

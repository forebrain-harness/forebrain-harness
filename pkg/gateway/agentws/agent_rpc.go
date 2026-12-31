package agentws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/google/uuid"
)

const (
	defaultAgentTimeoutSeconds = 604800
	minAgentTimeoutSeconds     = 1
	maxAgentTimeoutSeconds     = 2146999

	pollInitialBackoff = 250 * time.Millisecond
	pollMaxBackoff     = 2 * time.Second
	liveDBPollInterval = 500 * time.Millisecond
	sessionEventBufCap = 2048
	// watchdogAbortGrace bounds how long a run that ignored internal abort is
	// awaited before this connection emits its own timeout terminal.
	watchdogAbortGrace = 30 * time.Second
)

var agentRPCAllowedParams = map[string]bool{
	"message": true, "extraSystemPrompt": true, "sessionKey": true,
	"createSessionIfMissing": true, "model": true, "timeout": true,
	"idempotencyKey": true,
}

type agentParams struct {
	Message                string
	ExtraSystemPrompt      string
	SessionKey             string
	CreateSessionIfMissing bool
	TimeoutSeconds         int64
	IdempotencyKey         string
}

func parseAgentParams(raw json.RawMessage) (agentParams, *ErrorBody) {
	var m map[string]json.RawMessage
	if len(raw) == 0 {
		return agentParams{}, Errf(CodeInvalidRequest, "agent params are required", nil)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return agentParams{}, Errf(CodeInvalidRequest, "invalid agent params JSON", nil)
	}
	for k := range m {
		if !agentRPCAllowedParams[k] {
			return agentParams{}, Errf(CodeInvalidRequest, "unknown agent param: "+k, nil)
		}
	}
	var p agentParams
	p.TimeoutSeconds = defaultAgentTimeoutSeconds
	if b, ok := m["message"]; ok {
		_ = json.Unmarshal(b, &p.Message)
	}
	if p.Message == "" {
		return agentParams{}, Errf(CodeInvalidRequest, "message is required", nil)
	}
	if b, ok := m["extraSystemPrompt"]; ok {
		if err := json.Unmarshal(b, &p.ExtraSystemPrompt); err != nil {
			return agentParams{}, Errf(CodeInvalidRequest, "extraSystemPrompt must be a string", nil)
		}
	}
	if b, ok := m["sessionKey"]; ok {
		_ = json.Unmarshal(b, &p.SessionKey)
	}
	p.SessionKey = strings.TrimSpace(p.SessionKey)
	if _, ok := agentIDFromSessionKey(p.SessionKey); !ok {
		return agentParams{}, Errf(CodeInvalidRequest, "sessionKey must have at least 3 colon-separated segments with an agent segment", nil)
	}
	if b, ok := m["createSessionIfMissing"]; ok {
		_ = json.Unmarshal(b, &p.CreateSessionIfMissing)
	}
	if b, ok := m["idempotencyKey"]; ok {
		_ = json.Unmarshal(b, &p.IdempotencyKey)
	}
	p.IdempotencyKey = strings.TrimSpace(p.IdempotencyKey)
	if p.IdempotencyKey == "" {
		return agentParams{}, Errf(CodeInvalidRequest, "idempotencyKey is required", nil)
	}
	if strings.HasPrefix(p.IdempotencyKey, execApprovalFollowupPrefix) {
		return agentParams{}, Errf(CodeInvalidRequest, "reserved idempotencyKey prefix "+execApprovalFollowupPrefix, nil)
	}
	if b, ok := m["timeout"]; ok {
		var sec int64
		if err := json.Unmarshal(b, &sec); err != nil {
			return agentParams{}, Errf(CodeInvalidRequest, "timeout must be integer seconds", nil)
		}
		if sec < minAgentTimeoutSeconds || sec > maxAgentTimeoutSeconds {
			return agentParams{}, Errf(CodeInvalidRequest, "timeout seconds must be in 1..2146999", nil)
		}
		p.TimeoutSeconds = sec
	}
	return p, nil
}

func agentIDFromSessionKey(sessionKey string) (string, bool) {
	parts := strings.Split(strings.TrimSpace(sessionKey), ":")
	if len(parts) < 3 {
		return "", false
	}
	id := strings.TrimSpace(parts[1])
	return id, id != ""
}

// handlerAgentState holds shared session poller state, preset seeding cache
// and tunable clocks (zero values read defaults). Fields initialized under
// Handler.astateOnce, so reads after agentState() need no extra lock except
// for mutable tunables which tests set before starting traffic.
type handlerAgentState struct {
	once          sync.Once
	waitReg       *sessionWaitRegistry
	presetSeeded  sync.Map
	activePollers atomic.Int64
	runningMu     sync.Mutex
	running       map[string]context.CancelCauseFunc

	pollInitialBackoff time.Duration
	pollMaxBackoff     time.Duration
	livePollInterval   time.Duration
	watchdogGrace      time.Duration
	eventBufCap        int
}

type sessionWaitRegistry struct {
	mu     sync.Mutex
	groups map[string]*sessionPollGroup
}

type sessionPollGroup struct {
	reg       *sessionWaitRegistry
	sessionID string
	refs      int
	changed   chan struct{}
	stopCh    chan struct{}
}

func (h *Handler) agentState() *handlerAgentState {
	h.astateOnce.Do(func() { h.astate = &handlerAgentState{} })
	return h.astate
}

func (s *handlerAgentState) registry() *sessionWaitRegistry {
	s.once.Do(func() {
		s.waitReg = &sessionWaitRegistry{groups: make(map[string]*sessionPollGroup)}
	})
	return s.waitReg
}

func (s *handlerAgentState) initialBackoff() time.Duration {
	if s.pollInitialBackoff > 0 {
		return s.pollInitialBackoff
	}
	return pollInitialBackoff
}

func (s *handlerAgentState) maxBackoff() time.Duration {
	if s.pollMaxBackoff > 0 {
		return s.pollMaxBackoff
	}
	return pollMaxBackoff
}

func (s *handlerAgentState) livePoll() time.Duration {
	if s.livePollInterval > 0 {
		return s.livePollInterval
	}
	return liveDBPollInterval
}

func (s *handlerAgentState) grace() time.Duration {
	if s.watchdogGrace > 0 {
		return s.watchdogGrace
	}
	return watchdogAbortGrace
}

// activePollerCount reports live shared DB-poll goroutines (N5 load metric).
func (h *Handler) activePollerCount() int64 {
	return h.agentState().activePollers.Load()
}

// ActivePollerCount exports the live shared DB-poller count for load benchmarks
// and operational observation (N5 resource bound).
func (h *Handler) ActivePollerCount() int64 {
	return h.activePollerCount()
}

func (s *handlerAgentState) bufCap() int {
	if s.eventBufCap > 0 {
		return s.eventBufCap
	}
	return sessionEventBufCap
}

func (st *handlerAgentState) registerRun(runID string, cancel context.CancelCauseFunc) {
	st.runningMu.Lock()
	if st.running == nil {
		st.running = make(map[string]context.CancelCauseFunc)
	}
	st.running[runID] = cancel
	st.runningMu.Unlock()
}

func (st *handlerAgentState) unregisterRun(runID string) {
	st.runningMu.Lock()
	delete(st.running, runID)
	st.runningMu.Unlock()
}

// acquireSessionPoller joins the per-session shared DB poller. The first
// waiter of a session starts one poller goroutine; the last leaver stops it.
func (h *Handler) acquireSessionPoller(sessionID string) *sessionPollGroup {
	st := h.agentState()
	reg := st.registry()
	reg.mu.Lock()
	g, ok := reg.groups[sessionID]
	if !ok {
		g = &sessionPollGroup{reg: reg, sessionID: sessionID, changed: make(chan struct{}), stopCh: make(chan struct{})}
		reg.groups[sessionID] = g
	}
	g.refs++
	if g.refs == 1 {
		st.activePollers.Add(1)
		go h.runSessionPoller(g, st)
	}
	reg.mu.Unlock()
	return g
}

func (h *Handler) releaseSessionPoller(g *sessionPollGroup) {
	if g == nil {
		return
	}
	st := h.agentState()
	reg := st.registry()
	reg.mu.Lock()
	if g.refs > 0 {
		g.refs--
	}
	last := g.refs == 0
	if last {
		delete(reg.groups, g.sessionID)
	}
	reg.mu.Unlock()
	if last {
		close(g.stopCh)
	}
}

func (g *sessionPollGroup) changedChan() <-chan struct{} {
	g.reg.mu.Lock()
	defer g.reg.mu.Unlock()
	return g.changed
}

func (h *Handler) runSessionPoller(g *sessionPollGroup, st *handlerAgentState) {
	defer st.activePollers.Add(-1)
	backoff := st.initialBackoff()
	minB, maxB := st.initialBackoff(), st.maxBackoff()
	if minB > maxB {
		minB = maxB
	}
	for {
		select {
		case <-g.stopCh:
			return
		default:
		}
		live, err := h.sessionHasLiveRun(g.sessionID)
		if err != nil {
			slog.Warn("agentws session busy poll read failed", "session", g.sessionID, "err", err)
		}
		st.registry().mu.Lock()
		ch := g.changed
		g.changed = make(chan struct{})
		st.registry().mu.Unlock()
		close(ch)

		wait := minB
		if live {
			wait = backoff
			backoff *= 2
			if backoff > maxB {
				backoff = maxB
			}
		} else {
			backoff = minB
		}
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-g.stopCh:
			t.Stop()
			return
		}
	}
}

func (h *Handler) sessionHasLiveRun(sessionID string) (bool, error) {
	rs := h.runStore()
	if rs == nil {
		return false, errors.New("run store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return rs.SessionHasLiveRun(ctx, sessionID)
}

// ---- Handler accessor helpers with Env fallbacks ----

func (h *Handler) runStore() *state.RunStore {
	if h.Deps.RunRT != nil {
		return h.Deps.RunRT
	}
	if h.Deps.Env != nil && h.Deps.Env.Deps != nil {
		return h.Deps.Env.Deps.RunRT
	}
	return nil
}

func (h *Handler) syncConfig(ctx context.Context) error {
	if h.Deps.SyncConfig != nil {
		return h.Deps.SyncConfig(ctx)
	}
	if h.Deps.Env != nil {
		return h.Deps.Env.SyncConfigFromDB(ctx)
	}
	return nil
}

func (h *Handler) agentExists(agentID string) bool {
	if h.Deps.AgentExists != nil {
		return h.Deps.AgentExists(agentID)
	}
	if h.Deps.Env != nil {
		cfg := h.Deps.Env.Deps.Config()
		if resolver, err := appcfg.NewResolver(h.Deps.Env.Root, cfg); err == nil {
			for _, item := range resolver.All() {
				if item.ID == agentID {
					return true
				}
			}
		}
		return false
	}
	return true
}

func (h *Handler) sessionAgentID(ctx context.Context, sid string) (string, error) {
	if h.Deps.SessionAgentID != nil {
		return h.Deps.SessionAgentID(ctx, sid)
	}
	if h.Deps.Env != nil {
		return h.Deps.Env.SessionAgentID(ctx, sid)
	}
	if rs := h.runStore(); rs != nil {
		return state.NewSessionStore(rs.DB, "").SessionAgentID(ctx, sid)
	}
	return "", nil
}

func (h *Handler) sessionStoreForAgent(agentID string) *state.SessionStore {
	if h.Deps.SessionStore != nil {
		return h.Deps.SessionStore(agentID)
	}
	if h.Deps.Env != nil {
		return h.Deps.Env.Tenant(agentID).SessionStore
	}
	return nil
}

func (h *Handler) tenantWorkspace(agentID string) string {
	if h.Deps.TenantWorkspace != nil {
		return h.Deps.TenantWorkspace(agentID)
	}
	if h.Deps.Env != nil {
		return h.Deps.Env.Tenant(agentID).Summary.WorkspaceRoot
	}
	return ""
}

func (h *Handler) lastAssistantTextForRun(ctx context.Context, agentID, runID string) string {
	ss := h.sessionStoreForAgent(agentID)
	if ss == nil {
		return ""
	}
	txt, err := ss.LastAssistantTextForRun(ctx, runID)
	if err != nil {
		return ""
	}
	return txt
}

func (h *Handler) cancelLocal(ctx context.Context, sessionID, runID string) bool {
	st := h.agentState()
	st.runningMu.Lock()
	cancelFn := st.running[runID]
	st.runningMu.Unlock()
	mapHit := false
	if cancelFn != nil {
		cancelFn(context.Canceled)
		mapHit = true
	}
	if h.Deps.CancelLocalRun != nil {
		return h.Deps.CancelLocalRun(ctx, sessionID, runID) || mapHit
	}
	invoked := false
	if h.Deps.Env != nil && h.Deps.Env.Control != nil {
		invoked = h.Deps.Env.Control.Cancel(runID, context.Canceled)
	}
	if rs := h.runStore(); rs != nil {
		turn.FinalizeCancel(context.WithoutCancel(ctx), rs, runID)
	}
	return invoked || mapHit
}

func (h *Handler) coreForTenant(agentID string) *turn.Service {
	if h.Deps.CoreForTenant != nil {
		return h.Deps.CoreForTenant(agentID)
	}
	return nil
}

func (h *Handler) publishRunEvent(ctx context.Context, evt event.RunEvent) error {
	if h.Deps.PublishRunEvent != nil {
		return h.Deps.PublishRunEvent(ctx, evt)
	}
	return nil
}

func (h *Handler) subscribeSessionEvents(sessionID string, deliver func(event.RunEvent)) func() {
	if h.Deps.SubscribeSessionEvents != nil {
		cancel, _ := h.Deps.SubscribeSessionEvents(sessionID, deliver)
		if cancel != nil {
			return cancel
		}
	}
	return func() {}
}

func (h *Handler) settleRun(ctx context.Context, sessionID, runID string, status state.RunStatus) {
	bg := context.WithoutCancel(ctx)
	if h.Deps.SettleRun != nil {
		h.Deps.SettleRun(bg, sessionID, runID, status)
		return
	}
	if rs := h.runStore(); rs != nil {
		_ = rs.SetStatus(bg, runID, status)
	}
}

// ---- agent RPC ----

func (h *Handler) handleAgentRPC(ctx context.Context, c *Conn, id json.RawMessage, rawParams json.RawMessage) {
	p, perr := parseAgentParams(rawParams)
	if perr != nil {
		_ = c.SendError(id, perr)
		return
	}
	agentID, _ := agentIDFromSessionKey(p.SessionKey)
	runID := p.IdempotencyKey

	// B3: sync config from DB before agent/workspace/session resolution so an
	// agent created on another replica is visible on first touch here.
	if err := h.syncConfig(ctx); err != nil {
		slog.Warn("agentws config sync failed", "err", err)
	}
	if !h.agentExists(agentID) {
		// Exact signature Java matches (isAgentMissingSignature): it then
		// invalidates memory, ensureAgent's, and retries once with a new key.
		_ = c.SendError(id, Errf(CodeInvalidRequest, "Agent \""+agentID+"\" no longer exists in configuration", nil))
		return
	}
	// Uniform tenant gate (M3): existing session's agent_id must equal key's
	// agent segment. Routing isolation, not a security boundary vs operator.
	ss := h.sessionStoreForAgent(agentID)
	if ss == nil {
		_ = c.SendError(id, Errf(CodeUnavailable, "session store unavailable", nil))
		return
	}
	ownerAgent, err := h.sessionAgentID(ctx, p.SessionKey)
	if err != nil {
		_ = c.SendError(id, Errf(CodeUnavailable, "session ownership read failed", nil))
		return
	}
	if ownerAgent != "" && ownerAgent != agentID {
		_ = c.SendError(id, ReasonErr(CodeForbidden, "tenant_mismatch", "session belongs to a different primary agent"))
		return
	}
	if ownerAgent == "" && !p.CreateSessionIfMissing {
		_ = c.SendError(id, ReasonErr(CodeInvalidRequest, "not_found", "session does not exist and createSessionIfMissing is false"))
		return
	}
	tenantWS := h.tenantWorkspace(agentID)
	if err := ss.EnsureAt(ctx, p.SessionKey, p.SessionKey, state.SessionBirth{Source: "agentws", Cwd: tenantWS}); err != nil {
		_ = c.SendError(id, Errf(CodeUnavailable, "ensure session failed: "+err.Error(), nil))
		return
	}
	// Non-interactive agentws sessions run with full_access so they never park
	// approvals; seeded once per session per process (row persists).
	st := h.agentState()
	if _, seen := st.presetSeeded.LoadOrStore(p.SessionKey, true); !seen {
		if _, err := ss.SaveSessionPermissionPreset(ctx, p.SessionKey, string(appcfg.ApprovalPresetFullAccess), state.SessionPresetSourcePicker); err != nil {
			slog.Warn("agentws preset seed failed", "session", p.SessionKey, "err", err)
		}
	}

	rs := h.runStore()
	if rs == nil {
		_ = c.SendError(id, Errf(CodeUnavailable, "run store unavailable", nil))
		return
	}

	startedAt := time.Now()
	budget := time.Duration(p.TimeoutSeconds) * time.Second
	acceptedSent := false
	sendAccepted := func() bool {
		if acceptedSent {
			return true
		}
		acceptedSent = true
		return c.SendResponse(id, map[string]any{
			"runId": runID, "sessionKey": p.SessionKey, "agentId": agentID,
			"status": "accepted", "acceptedAt": time.Now().UnixMilli(),
		}) == nil
	}
	// Pre-admission rejects are one ok:false res (Java's first-response future
	// fails immediately). Once accepted, Java's barrier waits for BOTH a
	// lifecycle end/error frame and the same-id terminal res, so failures emit
	// both, in that order.
	reject := func(rpcErr *ErrorBody) {
		if !acceptedSent {
			_ = c.SendError(id, rpcErr)
			return
		}
		_ = c.Send(EventFrame("agent", map[string]any{
			"runId": runID, "seq": 0, "stream": "lifecycle",
			"data": map[string]any{"phase": "error", "error": rpcErr.Message},
		}))
		_ = c.SendError(id, rpcErr)
	}

	var heldGroup *sessionPollGroup
	defer func() {
		if heldGroup != nil {
			h.releaseSessionPoller(heldGroup)
		}
	}()

	for {
		adm, err := admitRunByID(context.WithoutCancel(ctx), rs, runID, p.SessionKey, p.Message, time.Now())
		if err != nil {
			reject(Errf(CodeUnavailable, "run admission failed: "+err.Error(), nil))
			return
		}
		switch adm.kind {
		case admitReject:
			reject(adm.rpcErr)
			return
		case admitReplayDone, admitReplayCancelled, admitReplayFailed:
			if !sendAccepted() {
				return
			}
			text, errText := "", ""
			if adm.kind == admitReplayFailed {
				errText = h.lastRunErrorText(context.WithoutCancel(ctx), runID)
			} else {
				text = h.lastAssistantTextForRun(context.WithoutCancel(ctx), agentID, runID)
			}
			lc, payload, rerr := terminalFrames(runID, adm.run.Status, text, errText)
			h.sendTerminalFrames(c, id, runID, 1, lc, payload, rerr)
			return
		case admitLive:
			if !sendAccepted() {
				return
			}
			h.attachLiveRun(ctx, c, id, runID, p.SessionKey, agentID, budget-time.Since(startedAt), st)
			return
		case admitSessionBusy:
			if !sendAccepted() {
				return
			}
			if heldGroup == nil {
				heldGroup = h.acquireSessionPoller(p.SessionKey)
			}
			rem := budget - time.Since(startedAt)
			if rem <= 0 {
				reject(Errf(CodeAgentTimeout, "session busy queue timeout", nil))
				return
			}
			t := time.NewTimer(rem)
			select {
			case <-heldGroup.changedChan():
				t.Stop()
			case <-t.C:
				reject(Errf(CodeAgentTimeout, "session busy queue timeout", nil))
				return
			}
			continue
		case admitExecute:
			if !sendAccepted() {
				return
			}
			if heldGroup != nil {
				h.releaseSessionPoller(heldGroup)
				heldGroup = nil
			}
			h.executeAndStream(context.WithoutCancel(ctx), c, id, runID, p.SessionKey, agentID, p, budget, st)
			return
		}
	}
}

func (h *Handler) sendTerminalFrames(c *Conn, reqID json.RawMessage, runID string, seq int64, lc map[string]any, payload any, rerr *ErrorBody) {
	_ = c.Send(EventFrame("agent", map[string]any{
		"runId": runID, "seq": seq, "stream": "lifecycle", "data": lc,
	}))
	if rerr != nil {
		_ = c.SendError(reqID, rerr)
	} else {
		_ = c.SendResponse(reqID, payload)
	}
}

func (h *Handler) sendAgentStream(c *Conn, runID string, seq *int64, stream string, data any) bool {
	*seq++
	return c.Send(EventFrame("agent", map[string]any{
		"runId": runID, "seq": *seq, "stream": stream, "data": data,
	})) == nil
}

type turnRunResult struct {
	status  state.RunStatus
	text    string
	errText string
}

type sinkFunc func(context.Context, event.RunEvent) error

func (f sinkFunc) Publish(ctx context.Context, evt event.RunEvent) error {
	return f(ctx, evt)
}

// runAgentTurn runs the canonical turn path detached from the socket
// lifetime (external-agent orphan semantics: client disconnect never cancels an
// in-flight run). It also settles run row/controller status itself so a run
// whose socket already closed still finishes its DB lifecycle.
func (h *Handler) runAgentTurn(runCtx context.Context, sessionKey, agentID, runID, message, extraPrompt string) turnRunResult {
	ctx := runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	ss := h.sessionStoreForAgent(agentID)
	if ss != nil {
		if _, err := turn.PersistUserTurn(ctx, ss, turn.UserTurn{
			SessionID: sessionKey, RunID: runID, ModelInput: message, RawInput: message,
		}); err != nil {
			slog.Error("agentws persist user turn failed", "session", sessionKey, "run_id", runID, "err", err)
		}
	}
	core := h.coreForTenant(agentID)
	if core == nil {
		h.settleRun(ctx, sessionKey, runID, state.RunStatusFailed)
		return turnRunResult{status: state.RunStatusFailed, errText: "turn core unavailable for tenant"}
	}
	agCtx := run.WithExtraSystemPrompt(ctx, extraPrompt)
	if ws := strings.TrimSpace(h.tenantWorkspace(agentID)); ws != "" {
		// Project-less agentws sessions resolve relative tool paths against the
		// tenant's own workspace root (tool.WorkingDir reads ProjectRoot from ctx),
		// never the gateway process directory.
		agCtx = tool.WithProjectRoot(agCtx, ws)
	}
	if h.Deps.WithTurnStreamSink != nil {
		var once sync.Once
		onFirst := func() {
			once.Do(func() {
				_ = h.publishRunEvent(context.WithoutCancel(ctx), event.NewRunEvent("", runID, sessionKey, event.RunEventFirstToken, event.FirstTokenPayload{}, time.Now()))
			})
		}
		agCtx = h.Deps.WithTurnStreamSink(agCtx, runID, sessionKey, onFirst)
	}
	if h.Deps.WithTurnStepHook != nil {
		agCtx = h.Deps.WithTurnStepHook(agCtx, runID, sessionKey)
	}
	sink := sinkFunc(func(sctx context.Context, evt event.RunEvent) error {
		if evt.ID == "" {
			evt.ID = uuid.NewString()
		}
		if evt.CreatedAt.IsZero() {
			evt.CreatedAt = time.Now().UTC()
		}
		if evt.RunID == "" {
			evt.RunID = runID
		}
		if evt.SessionID == "" {
			evt.SessionID = sessionKey
		}
		return h.publishRunEvent(sctx, evt)
	})
	turnReq := turn.TurnRequest{
		SessionID:     sessionKey,
		Origin:        turn.Origin{Surface: turn.SurfaceWebChat, ChannelID: "agentws"},
		UserText:      message,
		RawInput:      message,
		ExistingRunID: runID,
		Unattended:    true,
		// AgentContextIsRunContext stays false so runExecutor builds its own
		// project context (preserving agCtx values such as ExtraSystemPrompt).
	}
	outcome, err := core.Submit(agCtx, turnReq, sink)

	status := state.RunStatusFailed
	switch outcome.Status {
	case turn.TurnCompleted:
		status = state.RunStatusDone
	case turn.TurnCancelled:
		status = state.RunStatusCancelled
	default:
		status = state.RunStatusFailed
	}
	h.settleRun(ctx, sessionKey, runID, status)

	// DB run status is cross-replica truth (e.g. a peer's cancelRun wrote
	// cancelled via FinalizeCancel); read back and prefer terminal DB status.
	text := ""
	if outcome.Result != nil {
		text = outcome.Result.TextContent()
	}
	errText := ""
	if outcome.Error != nil {
		errText = outcome.Error.Error()
	} else if err != nil {
		errText = err.Error()
	}
	if rs := h.runStore(); rs != nil {
		if rn, gerr := rs.GetRun(ctx, runID); gerr == nil && rn != nil && !isRunLiveStatus(rn.Status) {
			status = rn.Status
		}
	}
	if status == state.RunStatusCancelled {
		// Cancelled must never report error status to Java.
		errText = ""
	} else if status == state.RunStatusDone {
		if text == "" {
			text = h.lastAssistantTextForRun(ctx, agentID, runID)
		}
	} else if errText == "" {
		errText = h.lastRunErrorText(ctx, runID)
		if errText == "" {
			errText = "run failed"
		}
	}
	return turnRunResult{status: status, text: text, errText: errText}
}

func (h *Handler) lastRunErrorText(ctx context.Context, runID string) string {
	rs := h.runStore()
	if rs == nil {
		return ""
	}
	evts, err := rs.ListRunEventsOfTypes(ctx, runID, event.RunEventTurnError, event.RunEventTurnFailed)
	if err != nil || len(evts) == 0 {
		return ""
	}
	last := evts[len(evts)-1]
	var p event.TurnErrorPayload
	if json.Unmarshal(last.Payload, &p) == nil {
		if p.Error != "" {
			return p.Error
		}
		if p.Message != "" {
			return p.Message
		}
	}
	return ""
}

func (h *Handler) handleRunBusEvent(c *Conn, runID, modelName string, seq *int64, evt event.RunEvent, includeTools bool) bool {
	if evt.RunID != runID {
		return true
	}
	switch evt.Type {
	case event.RunEventTurnStarted:
		return h.sendAgentStream(c, runID, seq, "lifecycle", map[string]any{
			"phase": "start", "startedAt": eventCreatedMillis(evt),
		})
	case event.RunEventFirstToken:
		return h.sendAgentStream(c, runID, seq, "lifecycle", map[string]any{
			"phase": "model", "provider": "", "model": modelName,
		})
	case event.RunEventAssistantDelta:
		var p event.AssistantDeltaPayload
		if json.Unmarshal(evt.Payload, &p) != nil || p.Text == "" {
			return true
		}
		return h.sendAgentStream(c, runID, seq, "assistant", map[string]any{
			"delta": p.Text, "itemId": runID + ":1",
		})
	case event.RunEventReasoningDelta:
		var p event.ReasoningDeltaPayload
		if json.Unmarshal(evt.Payload, &p) != nil || p.Text == "" {
			return true
		}
		return h.sendAgentStream(c, runID, seq, "thinking", map[string]any{
			"delta": p.Text,
		})
	case event.RunEventReasoningDone:
		return h.sendAgentStream(c, runID, seq, "thinking", map[string]any{
			"phase": "persisted",
		})
	case event.RunEventToolStarted:
		if !includeTools {
			return true
		}
		var p event.ToolCallStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return true
		}
		args := p.Input
		if args == nil {
			args = map[string]any{}
		}
		return h.sendAgentStream(c, runID, seq, "tool", map[string]any{
			"phase": "start", "toolCallId": p.StepID, "name": p.ToolName, "args": args,
		})
	case event.RunEventToolCompleted:
		if !includeTools {
			return true
		}
		var p event.ToolCallCompletedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return true
		}
		txt := toolResultText(p)
		return h.sendAgentStream(c, runID, seq, "tool", map[string]any{
			"phase": "result", "toolCallId": p.StepID, "name": p.ToolName,
			"result": map[string]any{
				"content": []any{map[string]any{"type": "text", "text": txt}},
			},
		})
	default:
		// usage / item / plan / approval / command_output / bus terminal frames
		// are not streamed here: terminal frames come from run outcome / DB.
		return true
	}
}

func eventCreatedMillis(evt event.RunEvent) int64 {
	if evt.CreatedAt.IsZero() {
		return time.Now().UnixMilli()
	}
	return evt.CreatedAt.UnixMilli()
}

// toolResultText implements N2: Output map string "text" wins, otherwise JSON
// marshal of the Output map; non-empty error replaces with error text.
func toolResultText(p event.ToolCallCompletedPayload) string {
	if strings.TrimSpace(p.Error) != "" {
		return p.Error
	}
	if p.Output != nil {
		if t, ok := p.Output["text"].(string); ok {
			return t
		}
	}
	if b, err := json.Marshal(p.Output); err == nil && string(b) != "null" {
		if string(b) != "{}" || p.Data == "" {
			return string(b)
		}
	}
	if p.Data != "" {
		return p.Data
	}
	return "{}"
}

func (h *Handler) executeAndStream(runCtx context.Context, c *Conn, id json.RawMessage, runID, sessionKey, agentID string, p agentParams, budget time.Duration, st *handlerAgentState) {
	ctx := context.WithoutCancel(runCtx)
	evCh := make(chan event.RunEvent, st.bufCap())
	var overflow atomic.Bool
	unsub := h.subscribeSessionEvents(sessionKey, func(evt event.RunEvent) {
		if evt.RunID != runID {
			return
		}
		select {
		case evCh <- evt:
		default:
			overflow.Store(true)
		}
	})
	defer unsub()

	includeTools := c.HasCap("tool-events")
	var seq int64
	modelName := h.defaultModelLabel(agentID)

	// Detached from socket lifetime but cancellable via chat.abort. Cleanup is
	// owned by the run goroutine itself, never by socket write failures on the
	// streaming loop: a client disconnect must not cancel the orphan run.
	turnCtx, cancelTurn := context.WithCancelCause(context.WithoutCancel(ctx))
	st.registerRun(runID, cancelTurn)
	runDone := make(chan turnRunResult, 1)
	go func() {
		defer st.unregisterRun(runID)
		defer cancelTurn(nil)
		runDone <- h.runAgentTurn(turnCtx, sessionKey, agentID, runID, p.Message, p.ExtraSystemPrompt)
	}()

	// Watchdog: on expiry trigger internal abort (never mutates engine budget);
	// then bound post-abort wait by grace so this socket never hangs forever.
	budgetDur := budget
	if budgetDur <= 0 {
		budgetDur = time.Duration(defaultAgentTimeoutSeconds) * time.Second
	}
	watchdog := time.NewTimer(budgetDur)
	defer watchdog.Stop()
	watchdogC := watchdog.C
	var graceC <-chan time.Time

	drain := func() {
		for {
			select {
			case evt := <-evCh:
				_ = h.handleRunBusEvent(c, runID, modelName, &seq, evt, includeTools)
			default:
				return
			}
		}
	}
	sendFinish := func(res turnRunResult) {
		drain()
		// Bus overflow degraded mode: supply full answer as a replace snapshot
		// so Java still ends with the complete assistant text.
		if overflow.Load() && res.text != "" && res.status == state.RunStatusDone {
			_ = h.sendAgentStream(c, runID, &seq, "assistant", map[string]any{
				"text": res.text, "itemId": runID + ":1", "replace": true,
			})
		}
		lc, payload, rerr := terminalFrames(runID, res.status, res.text, res.errText)
		h.sendTerminalFrames(c, id, runID, seq+1, lc, payload, rerr)
	}

	for {
		select {
		case evt := <-evCh:
			if !h.handleRunBusEvent(c, runID, modelName, &seq, evt, includeTools) {
				// Socket write failed (disconnect): unsubscribe and leave the
				// detached run to finish on its own (orphan semantics). The
				// runAgentTurn goroutine still settles DB/controller status.
				return
			}
		case res := <-runDone:
			sendFinish(res)
			return
		case <-watchdogC:
			watchdogC = nil
			_, _ = h.doAbort(ctx, sessionKey, runID)
			graceC = time.NewTimer(st.grace()).C
		case <-graceC:
			rejectMsg := "agent timeout: run did not settle after abort"
			h.sendTerminalFrames(c, id, runID, seq+1,
				map[string]any{"phase": "error", "error": rejectMsg},
				nil, Errf(CodeAgentTimeout, rejectMsg, nil))
			return
		}
	}
}

func (h *Handler) defaultModelLabel(agentID string) string {
	if h.Deps.Env != nil && h.Deps.Env.Deps != nil {
		if m := appcfg.EffectiveDefaultLLMFor(h.Deps.Env.Deps.Config(), agentID); m != nil {
			return m.Model
		}
	}
	return ""
}

// attachLiveRun handles a duplicate idempotencyKey while the original run is
// still live (no second execution). Streams local bus frames if the run is on
// this replica and polls GetRun until terminal so a run on another replica
// still completes with terminal lifecycle + res (DB text fallback, contract
// allows). Cross-replica path sends no fabricated streaming frames.
func (h *Handler) attachLiveRun(runCtx context.Context, c *Conn, id json.RawMessage, runID, sessionKey, agentID string, budget time.Duration, st *handlerAgentState) {
	ctx := context.WithoutCancel(runCtx)
	evCh := make(chan event.RunEvent, st.bufCap())
	var overflow atomic.Bool
	unsub := h.subscribeSessionEvents(sessionKey, func(evt event.RunEvent) {
		if evt.RunID != runID {
			return
		}
		select {
		case evCh <- evt:
		default:
			overflow.Store(true)
		}
	})
	defer unsub()

	includeTools := c.HasCap("tool-events")
	var seq int64
	modelName := h.defaultModelLabel(agentID)
	rs := h.runStore()
	pollEvery := st.livePoll()

	interval := pollEvery
	if interval <= 0 {
		interval = 50 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	timeoutTimer := time.NewTimer(budget)
	defer timeoutTimer.Stop()

	checkTerminal := func() (bool, turnRunResult) {
		if rs == nil {
			return false, turnRunResult{}
		}
		r, err := rs.GetRun(ctx, runID)
		if err != nil || r == nil || isRunLiveStatus(r.Status) {
			return false, turnRunResult{}
		}
		out := turnRunResult{status: r.Status}
		if r.Status == state.RunStatusDone {
			out.text = h.lastAssistantTextForRun(ctx, agentID, runID)
		} else if r.Status == state.RunStatusFailed {
			out.errText = h.lastRunErrorText(ctx, runID)
			if out.errText == "" {
				out.errText = "run failed"
			}
		}
		return true, out
	}

	// Check immediately in case run finished between admission and subscribe.
	if done, out := checkTerminal(); done {
		lc, payload, rerr := terminalFrames(runID, out.status, out.text, out.errText)
		h.sendTerminalFrames(c, id, runID, seq+1, lc, payload, rerr)
		return
	}

	for {
		select {
		case evt := <-evCh:
			if !h.handleRunBusEvent(c, runID, modelName, &seq, evt, includeTools) {
				return
			}
		case <-ticker.C:
			if done, out := checkTerminal(); done {
				// Drain remaining local bus frames before terminal frames.
				for {
					select {
					case e2 := <-evCh:
						_ = h.handleRunBusEvent(c, runID, modelName, &seq, e2, includeTools)
					default:
						lc, payload, rerr := terminalFrames(runID, out.status, out.text, out.errText)
						h.sendTerminalFrames(c, id, runID, seq+1, lc, payload, rerr)
						return
					}
				}
			}
		case <-timeoutTimer.C:
			msg := "live duplicate attach timeout"
			h.sendTerminalFrames(c, id, runID, seq+1,
				map[string]any{"phase": "error", "error": msg}, nil, Errf(CodeAgentTimeout, msg, nil))
			return
		}
	}
}

// CancelLocalNow cancels a run executing on this Handler's replica through
// the same internal path chat.abort uses (used by the gateway's internal
// peer-forwarded abort handler so active socket loops see the cancel too).
func (h *Handler) CancelLocalNow(ctx context.Context, sessionID, runID string) bool {
	return h.cancelLocal(ctx, sessionID, runID)
}

// ---- chat.abort ----

func (h *Handler) handleChatAbort(ctx context.Context, c *Conn, id json.RawMessage, rawParams json.RawMessage) {
	var p struct {
		SessionKey string `json:"sessionKey"`
		RunID      string `json:"runId"`
	}
	if len(rawParams) > 0 {
		if err := json.Unmarshal(rawParams, &p); err != nil {
			_ = c.SendError(id, Errf(CodeInvalidRequest, "invalid chat.abort params", nil))
			return
		}
	}
	p.SessionKey = strings.TrimSpace(p.SessionKey)
	p.RunID = strings.TrimSpace(p.RunID)
	if p.RunID == "" {
		_ = c.SendError(id, Errf(CodeInvalidRequest, "runId is required", nil))
		return
	}
	rs := h.runStore()
	var sessID = p.SessionKey
	if rs != nil {
		rn, err := rs.GetRun(ctx, p.RunID)
		if err == nil && rn != nil {
			if p.SessionKey != "" && rn.SessionID != p.SessionKey {
				_ = c.SendError(id, ReasonErr(CodeForbidden, "tenant_mismatch", "run does not belong to sessionKey"))
				return
			}
			sessID = rn.SessionID
		}
	}
	// Tenant gate (M3): run/session agent must equal key's agent segment.
	ownerAgent, err := h.sessionAgentID(ctx, sessID)
	if err == nil && ownerAgent != "" {
		keyAgent := ""
		if p.SessionKey != "" {
			keyAgent, _ = agentIDFromSessionKey(p.SessionKey)
		}
		if keyAgent != "" && ownerAgent != keyAgent {
			_ = c.SendError(id, ReasonErr(CodeForbidden, "tenant_mismatch", "run belongs to a different primary agent"))
			return
		}
	}

	invoked, ferr := h.doAbort(ctx, sessID, p.RunID)
	if ferr != nil {
		_ = c.SendError(id, Errf(CodeUnavailable, ferr.Error(), nil))
		return
	}
	// Single res per chat.abort (Java waits one ack on this request).
	_ = c.SendResponse(id, map[string]any{"ok": true, "cancelled": invoked})
}

// doAbort performs one abort: forwarded to the run's owning replica when
// another replica owns it, otherwise executed locally via cancelRun semantics.
func (h *Handler) doAbort(ctx context.Context, sessionKey, runID string) (bool, error) {
	bg := context.WithoutCancel(ctx)
	if h.Deps.ForwardInternalOp != nil {
		body := map[string]any{"sessionKey": sessionKey, "runId": runID}
		fwd, status, _, err := h.Deps.ForwardInternalOp(bg, runID, sessionKey, "agentws_abort", body)
		if err != nil {
			return false, err
		}
		if fwd {
			if status >= 400 {
				return false, errors.New("owner replica refused abort")
			}
			return true, nil
		}
	}
	return h.cancelLocal(bg, sessionKey, runID), nil
}

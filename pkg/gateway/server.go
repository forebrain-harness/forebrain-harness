package gateway

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/gateway/agentws"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/gorilla/websocket"
)

type Server struct {
	Home   string
	Core   *turn.Service
	Runner *run.Runner
	Env    *process.Environment
	// LaunchProject is the frozen launch-project trust decision of the process
	// this server runs in. The global skill routes act on it (their project
	// scope writes there), so a request never has to ask where the process was
	// started — a gateway serving several projects reaches each of them
	// through the project-scoped routes instead. Empty when the composition
	// root did not supply one (an embedded or test server).
	LaunchProject safety.ProjectContext
	// Projects is the project store for the active primary agent. Sessions
	// created in a project are bound through it, and the runner pool reads
	// the same binding when serving a session's turns.
	Projects         *state.ProjectStore
	Actions          *state.ActionService
	RunRT            *state.RunStore
	Files            *state.FileStore
	MemoryStore      *memory.Store
	Sessions         *state.SessionStore
	Hooks            *hook.AgentPipeline
	SkillHub         *skill.Hub
	Channels         *channel.Registry
	Notifier         *event.Notifier
	NotificationHook tool.NotificationHook

	// enableStandingWork gates the cron/heartbeat scheduler binding at
	// startup (AttachREST) and on a primary-agent switch. The per-window app
	// server runs none; only the network gateway schedules standing work.
	enableStandingWork bool

	// clientIP attributes a request to its caller for the access log, the
	// stranger rate limiter and the sign-in rejection log. ServeHTTPChain
	// builds it once from the configured trusted proxies and stores it before
	// the listener starts; its zero value trusts nobody and names the TCP peer,
	// so a server driven without the chain keeps the safe default.
	clientIP telemetry.ClientIPResolver

	StaticDist string
	StaticFS   fs.FS

	runControlMu     sync.Mutex
	runControl       *run.Controller
	runStartedAt     sync.Map
	approvalRecovery sync.Once

	// inboundWG counts the inbound channel messages PublishInbound has accepted
	// but not finished processing. That work runs in a goroutine on purpose —
	// nothing on an inbound path may block on a turn — so this counter is the
	// only thing that makes the acceptance waitable. Whatever takes away what
	// the work reads (the state database, a session directory) has to wait on
	// it first, through QuiesceInbound, or it races the goroutine (plan 220).
	inboundWG sync.WaitGroup

	mcpOAuthPKCEMu sync.Mutex
	mcpOAuthPKCE   map[string]gatewayMcpPKCE

	// authLoginMu guards authLogins, the web sign-ins this server is running or
	// has just finished. It is per-server state like the MCP PKCE map above: a
	// login belongs to the process serving the page that started it, and the
	// map dies with the server instead of outliving it.
	authLoginMu sync.Mutex
	authLogins  map[string]*gatewayAuthLogin

	runEventsOnce sync.Once
	runEvents     *runEventBus

	agentWSOnce    sync.Once
	agentWSHandler *agentws.Handler

	// observedOriginMu guards observedOrigin, the address a browser last
	// reached this gateway at. It mirrors the gateway.observed_origin row that
	// batch notification links are built from (plan 206 §3.1): the row is the
	// truth, and this only spares a database read per notification.
	observedOriginMu sync.Mutex
	observedOrigin   string

	streamPartsOnce  sync.Once
	streamPartsCache *streamParts
}

// streamParts is the gateway's in-memory record of what the runs this process
// is executing are producing right now. It is created on first use so a Server
// assembled field-by-field never has to remember to build it, and it is the one
// the bus and every streaming surface share.
func (s *Server) streamParts() *streamParts {
	if s == nil {
		return nil
	}
	s.streamPartsOnce.Do(func() {
		s.streamPartsCache = newStreamParts()
	})
	return s.streamPartsCache
}

// pushStreamPartials sends the in-flight text and tool output of every stream
// this process is running in a conversation, so a page that arrives mid-turn —
// a reconnect, a fresh binding — draws what the durable replay cannot carry:
// the deltas that built the running answer and reasoning block and each running
// tool's output are push-only and stored nowhere. Each is a legacy op, not a
// fact about the conversation: it is what is on this process's screen now, it
// is never stored, and a page that already shows the same text replaces it
// rather than appending a second copy.
func (s *Server) pushStreamPartials(writeMsg func(wsServerMsg), requestID, sessionID string) {
	parts := s.streamParts()
	if parts == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	for _, snap := range parts.sessionSnapshots(sid) {
		writeMsg(wsServerMsg{
			Op:        "stream_partial",
			RequestID: requestID,
			RunID:     snap.RunID,
			SessionID: sid,
			Data: map[string]any{
				"agent_id":     snap.AgentID,
				"content":      snap.Content,
				"reasoning":    snap.Reasoning,
				"tool_outputs": snap.Tools,
			},
		})
	}
}

// runnerFor resolves the Runner one session's requests must run on. A session
// bound to a project gets that project's pooled runner — its own frozen MCP
// list, project skills, and instruction snapshot — while everything else runs
// on the agent-level base Runner. Callers without a session (rosters, model
// listings, telemetry) keep using s.Runner directly: those read agent-level
// state that is identical across the pool.
func (s *Server) runnerFor(ctx context.Context, sessionID string) *run.Runner {
	if s == nil {
		return nil
	}
	if s.Env != nil {
		return s.Env.RunnerForSession(ctx, strings.TrimSpace(sessionID))
	}
	return s.Runner
}

// reconcileSessionMCP reconciles the MCP half of the Runner the bound session
// runs on: a conversation that was just opened re-resolves the server list and
// starts whatever is not connected, while connections that are already up stay
// untouched. It is asynchronous on purpose — a socket bind must not wait for a
// server's startup timeout — and the Runner's own ready barrier keeps the
// conversation's first request behind the tool table it is still building.
// A bind with nothing to do costs one resolution and returns.
func (s *Server) reconcileSessionMCP(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || sid == "default" {
		return
	}
	r := s.runnerFor(context.Background(), sid)
	if r == nil {
		return
	}
	go func() {
		if err := r.ReconcileSessionMCP(); err != nil {
			slog.Warn("mcp reconcile on session bind", "session", sid, "err", err)
		}
	}()
}

// runnerForTurn resolves the Runner one conversation's turn must run on. Unlike
// runnerFor it never falls back to the base runner for a conversation with a
// project: an unresolvable turn is refused with an error the caller reports.
func (s *Server) runnerForTurn(ctx context.Context, sessionID string) (*run.Runner, error) {
	if s == nil {
		return nil, process.ErrSessionHasNoProject
	}
	if s.Env != nil {
		return s.Env.RunnerForTurn(ctx, strings.TrimSpace(sessionID))
	}
	// A server with no environment has no project registry to resolve against
	// (a bare test fixture). The turn proceeds on the server's own runner; the
	// session-busy and attachment checks downstream decide whether it can run.
	return s.Runner, nil
}

// gatewayTurnRunnerError maps a turn-runner refusal to the stable code and the
// sentence a client shows. Both refusals are facts about the conversation, not
// the provider, so they carry a code the page can render in the viewer's own
// language. The text is the same fixed bilingual sentence in either language.
func gatewayTurnRunnerError(err error) (code, text string) {
	var missing process.ErrSessionDirectoryMissing
	switch {
	case errors.As(err, &missing):
		dir := strings.TrimSpace(missing.Dir)
		return "session_directory_missing",
			"这个对话所在的目录已不存在：" + dir + "。无法继续。 / This conversation's directory no longer exists: " + dir + ". Cannot continue."
	case errors.Is(err, process.ErrSessionHasNoProject):
		return "session_has_no_project",
			"这个对话不属于任何项目，无法运行。 / This conversation belongs to no project and cannot run."
	default:
		return "", err.Error()
	}
}

// projectStore lazily builds the project store for the active agent.
func (s *Server) projectStore() *state.ProjectStore {
	if s == nil {
		return nil
	}
	if s.Projects != nil {
		return s.Projects
	}
	// The store is scoped to the primary agent, so it is built from the
	// runner's name: a server without one (a test harness, a handler reached
	// before the environment is wired) has no tenant to scope by and answers
	// nil rather than dereferencing nothing.
	if s.Env != nil && s.Env.SQL != nil && s.Runner != nil {
		s.Projects = state.NewProjectStore(s.Env.SQL, s.Runner.AgentName)
	}
	return s.Projects
}

// projectChannelStore builds the project-channel store for one primary agent.
// Channels are project data, so every read and write is scoped to the agent
// whose projects they belong to.
func (s *Server) projectChannelStore(agentID string) *state.ProjectChannelStore {
	if s == nil || s.Env == nil || s.Env.SQL == nil {
		return nil
	}
	return state.NewProjectChannelStore(s.Env.SQL, agentID)
}

// approvalResumeOwner is the process identity the approval-continuation
// lease is claimed under. It is the same owner that vouches for this
// process's runs: one process has one answer to "is it still alive", so the
// continuation fence and the run lease can never disagree about it. RunRT is
// that very store in every composition (serve_run wires both from one
// process.Open).
func (s *Server) approvalResumeOwner() string {
	if s == nil || s.RunRT == nil {
		return ""
	}
	return s.RunRT.Owner
}

// bindSchedulerTo points the runtime's standing work at one primary agent.
// Cron jobs and heartbeats are tenant data, so they are rebound on a switch the
// same way the channel registry is: the previous agent's jobs stop before this
// agent's start.
func (s *Server) bindSchedulerTo(ctx context.Context, active config.Summary) {
	if s == nil || s.Env == nil {
		return
	}
	s.Env.Cron().Bind(ctx, strings.TrimSpace(active.ID), process.ScheduledTurns{
		StartHeartbeat: s.startHeartbeatTurn,
		StartFire:      s.startCronFire,
	})
}

// cron is the shared standing-work service. The surfaces do not own it: it
// lives in the runtime so the terminal and the web read and write the same
// jobs, with the same rules about when they fire.
func (s *Server) cron() *process.CronService {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Cron()
}

// RunEvents is the sink the runner publishes its run-event stream into, and the
// bus every websocket connection takes its share of that stream from. It is
// created on first use so a Server assembled field-by-field (tests, and the
// serve entrypoint alike) never has to remember to build it.
func (s *Server) RunEvents() *runEventBus {
	if s == nil {
		return nil
	}
	s.runEventsOnce.Do(func() {
		s.runEvents = newRunEventBus(s.RunRT)
		// The bus feeds the in-flight registry every event it carries, so the
		// runs streaming through it know what a mid-turn page is missing.
		s.runEvents.streams = s.streamParts()
		if s.Env != nil {
			// No Env, no cron service: without one there is nothing a run's
			// end settles, so the hook is not installed.
			s.runEvents.onRunEnded = s.settleScheduledFire
		}
	})
	return s.runEvents
}

// CurrentBoundSession is the conversation a page of this process is bound to
// right now, the most recently bound one — the app-server's "conversation on
// screen" — or "" when no page is bound.
func (s *Server) CurrentBoundSession() string {
	if s == nil {
		return ""
	}
	sessions := s.RunEvents().boundSessions()
	if len(sessions) == 0 {
		return ""
	}
	return sessions[0]
}

// PeerSurface is this server's half of a process.PeerSurface for a surface
// that registers: the conversation a page is bound to, where it works, the
// run-event funnel a held peer message is published through, and the detached
// turn a peer prompt wakes (plan 464). The gateway itself never registers —
// StartPeers returns before using any of it for kind "gateway" — so the one
// construction serves both callers.
func (s *Server) PeerSurface(kind string, surface turn.Surface) process.PeerSurface {
	return process.PeerSurface{
		Kind:           kind,
		CurrentSession: s.CurrentBoundSession,
		SessionRoot: func(sessionID string) string {
			// sessionDisplayRoot answers "/" for a session whose project it
			// cannot name; that is "unknown", not a tree that holds everyone.
			if root := s.sessionDisplayRoot(context.Background(), sessionID); root != string(filepath.Separator) {
				return root
			}
			return ""
		},
		Publish: s.publishGatewayRunEvent,
		Wake: func(ctx context.Context, p process.PeerPrompt) error {
			return s.wakePeerTurn(ctx, p, surface)
		},
	}
}

func (s *Server) runController() *run.Controller {
	if s == nil {
		return nil
	}
	if s.Env != nil && s.Env.Control != nil {
		return s.Env.Control
	}
	s.runControlMu.Lock()
	defer s.runControlMu.Unlock()
	if s.runControl == nil {
		s.runControl = run.NewController()
	}
	return s.runControl
}

func (s *Server) sessionOwned(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.Sessions == nil {
		return true, nil
	}
	return s.Sessions.HasSession(ctx, strings.TrimSpace(sessionID))
}

func (s *Server) approvalService() turn.ApprovalService {
	var policy turn.ApprovalPolicy
	if s != nil && s.Runner != nil {
		policy = s.Runner
	}
	return turn.ApprovalService{Actions: s.Actions, Policy: policy}
}

func actionPayloadBool(raw, key string) bool {
	var payload map[string]any
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return false
	}
	value, _ := payload[key].(bool)
	return value
}

func gatewayToolMetaPayload(meta tool.ToolMeta) map[string]any {
	if strings.TrimSpace(meta.ToolName) == "" &&
		strings.TrimSpace(meta.Status) == "" &&
		strings.TrimSpace(meta.Purpose) == "" &&
		strings.TrimSpace(meta.Invocation) == "" &&
		len(meta.Input) == 0 &&
		meta.SubagentCall == nil {
		return nil
	}
	out := map[string]any{}
	if v := strings.TrimSpace(meta.ToolName); v != "" {
		out["tool_name"] = v
	}
	if v := strings.TrimSpace(meta.Status); v != "" {
		out["status"] = v
	}
	if v := strings.TrimSpace(meta.Purpose); v != "" {
		out["purpose"] = v
	}
	if v := strings.TrimSpace(meta.Invocation); v != "" {
		out["invocation"] = v
	}
	if len(meta.Input) > 0 {
		out["input"] = meta.Input
	}
	// SubagentCall is the card facts of a subagent_* call (plan 012). It rides
	// the same meta the history rows carry; without this copy the live web
	// path drops it and the call renders as a generic tool card instead of
	// the subagent card both surfaces otherwise draw from the same facts.
	if meta.SubagentCall != nil {
		out["subagent_call"] = meta.SubagentCall
	}
	// The refusal's own words, for the card that shows the refusal (plan 135);
	// they ride the same meta the history rows carry.
	if v := strings.TrimSpace(meta.DenyFeedback); v != "" {
		out["deny_feedback"] = v
	}
	if v := strings.TrimSpace(meta.AgentID); v != "" {
		out["agent_id"] = v
	}
	if v := strings.TrimSpace(meta.AgentType); v != "" {
		out["agent_type"] = v
	}
	if v := strings.TrimSpace(meta.AgentKind); v != "" {
		out["agent_kind"] = v
	}
	if v := strings.TrimSpace(meta.Category); v != "" {
		out["category"] = v
	}
	if v := strings.TrimSpace(meta.SkillName); v != "" {
		out["skill_name"] = v
	}
	if v := strings.TrimSpace(meta.SkillPath); v != "" {
		out["skill_path"] = v
	}
	// A publish's version is a fact the card's head names, so it rides the same
	// meta the history rows carry; without this copy the live head would say
	// "Published skill x" and the replayed one "Published skill x v3".
	if meta.SkillVersion > 0 {
		out["skill_version"] = meta.SkillVersion
	}
	// Image preview facts ride the same meta the history rows carry, so a live
	// step draws the same thumbnail a replayed row draws. Never base64: only
	// the path and its facts.
	if v := strings.TrimSpace(meta.PreviewKind); v != "" {
		out["preview_kind"] = v
	}
	if v := strings.TrimSpace(meta.PreviewPath); v != "" {
		out["preview_path"] = v
	}
	if v := strings.TrimSpace(meta.PreviewMIME); v != "" {
		out["preview_mime"] = v
	}
	if meta.PreviewWidth > 0 {
		out["preview_width"] = meta.PreviewWidth
	}
	if meta.PreviewHeight > 0 {
		out["preview_height"] = meta.PreviewHeight
	}
	if meta.PreviewBytes > 0 {
		out["preview_bytes"] = meta.PreviewBytes
	}
	if meta.PreviewScaled {
		out["preview_scaled"] = true
	}
	if meta.StartedAtMs > 0 {
		out["started_at_ms"] = meta.StartedAtMs
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func gatewayToolStartedStepData(stepID, description, toolName string, input map[string]any, meta tool.ToolMeta) map[string]any {
	data := map[string]any{
		"kind":          event.RunEventToolStarted,
		"step_id":       strings.TrimSpace(stepID),
		"description":   strings.TrimSpace(description),
		"tool_name":     strings.TrimSpace(toolName),
		"current_query": "",
	}
	if len(input) > 0 {
		data["input"] = input
	}
	if toolMeta := gatewayToolMetaPayload(meta); len(toolMeta) > 0 {
		data["tool_meta"] = toolMeta
	}
	return data
}

func gatewayToolCompletedStepData(stepID, description, toolName string, output map[string]any, errText string, actionID string, actionKind string, meta tool.ToolMeta) map[string]any {
	data := map[string]any{
		"kind":             event.RunEventToolCompleted,
		"step_id":          strings.TrimSpace(stepID),
		"description":      strings.TrimSpace(description),
		"duration_seconds": 0,
		"tool_name":        strings.TrimSpace(toolName),
		"error":            strings.TrimSpace(errText),
	}
	if len(output) > 0 {
		data["output"] = output
	}
	if errType := event.ClassifyToolError(errText); errType != "" {
		data["error_type"] = errType
	}
	if v := strings.TrimSpace(actionID); v != "" {
		data["action_id"] = v
	}
	if v := strings.TrimSpace(actionKind); v != "" {
		data["action_kind"] = v
	}
	if toolMeta := gatewayToolMetaPayload(meta); len(toolMeta) > 0 {
		data["tool_meta"] = toolMeta
	}
	return data
}

func anyMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func (s *Server) liveCfg() *config.Root {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.Deps.Config()
}

// stateRoot returns the active primary agent's per-agent state root (its
// workspace root), onto which the mode/plan/todo stores join "state". Every
// gateway seam touching per-agent state must use this so a non-main primary
// agent gets its own isolated state and the allowed plan path matches the one
// the agent runtime resolves.
func (s *Server) stateRoot() string {
	if s == nil {
		return ""
	}
	return config.ActiveStateRoot(s.Home, s.liveCfg()) // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
}

// sessionProjectKey resolves one conversation's project key: the identity its
// plan files and project memories live under (state.ProjectKeyForRoot of the
// session's project root), or "" when the conversation belongs to no project.
//
// Every gateway context and plan read must resolve its key this way, per
// session. The gateway process was started with no project of its own
// (OpenOptions.NoLaunchProject), so its base Runner.ProjectKey is empty while
// each session runs on a project runner whose key is set; a context wired from
// the base runner's key would name a plan directory other than the one the
// session writes to, and every plan write would be rejected.
// sessionProjectKey is the key a session's project-scoped state lives under.
func (s *Server) sessionProjectKey(ctx context.Context, sessionID string) string {
	if s == nil {
		return ""
	}
	return projectKeyForSession(ctx, s.Projects, sessionID)
}

// sessionProjectRoot is the root of the project a session belongs to, which is
// what resolves the plans/ directory plan mode writes into. It reads the same
// store as sessionProjectKey, so the key and the directory never disagree.
func (s *Server) sessionProjectRoot(ctx context.Context, sessionID string) string {
	if s == nil {
		return ""
	}
	return projectRootForSession(ctx, s.Projects, sessionID)
}

// projectKeyForSession is the resolution behind sessionProjectKey, over an
// explicit store so the approval gate built before the Server exists
// (RunServeBlocking) resolves the same key by the same rule.
func projectKeyForSession(ctx context.Context, projects *state.ProjectStore, sessionID string) string {
	project, ok := projectForSession(ctx, projects, sessionID)
	if !ok {
		return ""
	}
	return state.ProjectKeyForRoot(project.Root)
}

// projectRootForSession is projectKeyForSession's twin for the project root
// itself, which is what locates the project's plans/ directory.
func projectRootForSession(ctx context.Context, projects *state.ProjectStore, sessionID string) string {
	project, ok := projectForSession(ctx, projects, sessionID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(project.Root)
}

// projectForSession is the one lookup both resolutions share: the key and the
// root must never come from two different answers about the same session.
func projectForSession(ctx context.Context, projects *state.ProjectStore, sessionID string) (state.Project, bool) {
	if projects == nil {
		return state.Project{}, false
	}
	project, ok, err := projects.ProjectForSession(ctx, strings.TrimSpace(sessionID))
	if err != nil || !ok {
		return state.Project{}, false
	}
	return project, true
}

func (s *Server) bus() channel.Bus {
	return channelBus{s: s}
}

type channelBus struct {
	s *Server
}

func (s *Server) DeliverChannelOutbound(ctx context.Context, channelID, sessionID, text string) {
	if s == nil {
		return
	}
	channelBus{s: s}.deliverOutbound(ctx, channelID, sessionID, text)
}

// deliverOutbound hands a reply to the registry, which owns channel resolution
// and transport, after unwrapping the channel-prefixed session ID. The reply is
// the reply: nothing rewrites an answer on its way out.
//
// Unwrapping needs pkg/state, which is Layer 1 like channel, so the layer
// ceiling would permit it inside channel — keeping it out is a choice, to avoid
// a same-layer sibling dependency of the kind C7 forbids for skill/memory. If
// that ever stops being worth it, the honest move is to give pkg/channel the
// channel-session prefix helpers outright (they are about channel identity, and
// pkg/state uses them nowhere else) rather than to have channel import state.
func (b channelBus) deliverOutbound(ctx context.Context, channelID string, sessionID string, text string) {
	chID := strings.TrimSpace(channelID)
	if chID == "" || strings.TrimSpace(text) == "" || b.s == nil || b.s.Channels == nil {
		return
	}
	projectID, rawSession := state.UnwrapProjectChannelSession(chID, sessionID)
	err := b.s.Channels.Deliver(ctx, channel.Outbound{
		ChannelID: chID,
		ProjectID: projectID,
		SessionID: rawSession,
		Text:      text,
	})
	// An unbound or inbound-only channel is a normal outcome (an agent switch
	// can retire a channel between a reply being produced and being sent), and
	// the pre-move code dropped both silently. Keep that, and keep the log
	// reserved for a send that actually failed.
	if err != nil && !errors.Is(err, channel.ErrNoSuchChannel) && !errors.Is(err, channel.ErrNotOutbound) {
		slog.Error("channel outbound", "channel", chID, "err", err)
	}
}

func (b channelBus) PublishInbound(ctx context.Context, m channel.Inbound) error {
	if b.s != nil {
		b.s.inboundWG.Add(1)
	}
	go func() {
		if b.s != nil {
			defer b.s.inboundWG.Done()
		}
		ch := strings.TrimSpace(m.ChannelID)
		if ch == "" {
			ch = "wecom"
		}
		sid := state.WrapProjectChannelSession(ch, m.ProjectID, m.SessionID)
		if sid == "" {
			slog.Warn("drop inbound message with empty session id", "channel", ch)
			return
		}
		projectID := strings.TrimSpace(m.ProjectID)
		// A batch project's channel carries tasks, not a conversation: every
		// message opens a task of its own and is answered by the execution's
		// end notification, so nothing below this point (slash commands, the
		// conversation that grows across messages, the answer delivered
		// straight back) applies to it (plan 151).
		if b.s != nil && projectID != "" {
			if p, err := b.s.projectStore().Get(ctx, projectID); err == nil && state.NormalizeProjectType(p.ProjectType) == state.ProjectTypeBatch {
				b.s.startChannelTask(ctx, ch, projectID, sid, m.Text)
				return
			}
		}
		sc := parseSlashCommand(b.s, sid, ch, m.Text)
		if sc.ModeChanged {
			slog.Info("mode changed", "session", sid, "mode", sc.Mode, "phase", sc.Phase, "source", "channel")
		}
		if sc.ShouldContinueRun {
			input := strings.TrimSpace(sc.ContinueInput)
			if input == "" {
				input = strings.TrimSpace(m.Text)
			}
			if cerr := b.s.autoCompactBeforeUserAppend(context.Background(), sid, ch, input, m.Text); cerr != nil {
				slog.Debug("channel auto compact skipped", "session", sid, "channel", ch, "err", cerr)
			}
			outcome, ok := b.s.submitChannelTurn(context.Background(), ch, projectID, sid, input, m.Text, sc.SkillName, sc.SkillPath)
			if !ok {
				return
			}
			res, runID := outcome.Result, outcome.RunID
			{
				ctxBg := context.Background()
				out := res.TextContent()
				finishedAt := time.Now()
				b.s.finishSuccessfulTurn(ctxBg, gatewayPostTurnOptions{
					SessionID:       sid,
					ChannelID:       ch,
					RunID:           runID,
					AssistantText:   out,
					AssistantResult: res,
					AppendAssistant: true,
					RunStartedAt:    finishedAt.Add(-outcome.Duration),
					RunFinishedAt:   finishedAt,
					WorkedMs:        outcome.Duration.Milliseconds(),
				})
				b.deliverOutbound(context.Background(), ch, sid, out)
			}
			return
		}
		if sc.Handled {
			reply := sc.Reply
			b.deliverOutbound(context.Background(), ch, sid, reply)
			return
		}
		input := m.Text
		if cerr := b.s.autoCompactBeforeUserAppend(context.Background(), sid, ch, input, ""); cerr != nil {
			slog.Debug("channel auto compact skipped", "session", sid, "channel", ch, "err", cerr)
		}
		if b.s.Sessions != nil {
			transcriptPath, terr := hook.WriteSessionTranscriptArtifact(b.s.stateRoot(), b.s.Sessions, sid)
			if terr != nil {
				slog.Error("channel hook transcript", "session", sid, "channel", ch, "err", terr)
				return
			}
			rt := &hook.Runtime{
				Home:          b.s.Home,
				WorkspaceRoot: b.s.stateRoot(),
				Cfg:           b.s.liveCfg(), // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
				Sess:          b.s.Sessions,
				NewPromptRunner: func(label string) (hook.PromptRun, error) {
					fac := run.Factory{
						Home:          b.s.Home,
						AgentName:     b.s.Runner.AgentName,
						WorkspaceRoot: b.s.Runner.StateRoot(),
						ProjectRoot:   b.s.Runner.ProjectRoot,
						MemoryStore:   b.s.MemoryStore,
						AppCfg:        b.s.liveCfg(), // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
					}
					rr := fac.NewIsolatedRunner(label)
					if rr == nil {
						return nil, fmt.Errorf("nil isolated runner")
					}
					if err := rr.Load(); err != nil {
						return nil, err
					}
					return func(ctx context.Context, input string) (string, error) {
						return run.RunText(rr, ctx, input)
					}, nil
				},
				RunAgentHook: b.s.Runner.RunAgentHook,
				SessionID:    llm.AgentSessionIDFromContext,
				ToolUseID:    tool.ToolUseIDFromContext,
			}
			hookOut, herr := rt.ExecuteUserPromptSubmit(context.Background(), hook.UserPromptSubmitInput{
				BaseInput: hook.BaseInput{
					HookEventName:  hook.EventUserPromptSubmit,
					SessionID:      sid,
					TranscriptPath: transcriptPath,
					Cwd:            b.s.Home,
					PermissionMode: "on-request",
				},
				Prompt: input,
			})
			if herr != nil {
				slog.Error("channel submit hook", "session", sid, "channel", ch, "err", herr)
				return
			}
			input = hook.AppendAdditionalContext(input, hookOut.AdditionalContext)
			if hookOut.Blocked {
				msg := strings.TrimSpace(hookOut.StopReason)
				if msg == "" {
					msg = strings.TrimSpace(hookOut.SystemMessage)
				}
				if msg == "" {
					msg = "Operation stopped by hook"
				}
				b.deliverOutbound(context.Background(), ch, m.SessionID, msg)
				return
			}
		}
		outcome, ok := b.s.submitChannelTurn(context.Background(), ch, projectID, sid, input, "", "", "")
		if !ok {
			return
		}
		res, runID := outcome.Result, outcome.RunID
		{
			ctxBg := context.Background()
			out := res.TextContent()
			finishedAt := time.Now()
			b.s.finishSuccessfulTurn(ctxBg, gatewayPostTurnOptions{
				SessionID:       sid,
				ChannelID:       ch,
				RunID:           runID,
				AssistantText:   out,
				AssistantResult: res,
				AppendAssistant: true,
				RunStartedAt:    finishedAt.Add(-outcome.Duration),
				RunFinishedAt:   finishedAt,
				WorkedMs:        outcome.Duration.Milliseconds(),
			})
			b.deliverOutbound(context.Background(), ch, m.SessionID, out)
		}
	}()
	return nil
}

// QuiesceInbound waits until every inbound channel message this server has
// accepted has finished processing. PublishInbound promises the message will be
// handled and returns before that work even starts, so whatever tears down what
// the work reads — closing the state database, removing a session directory —
// must call this first: without the wait the teardown races the goroutine and
// the pipeline reports a closed database or writes into a directory that is
// already gone (plan 220).
func (s *Server) QuiesceInbound() {
	if s == nil {
		return
	}
	s.inboundWG.Wait()
}

func (s *Server) AttachREST(srv *RestServer) {
	ctx := context.Background()
	ok := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}
	srv.Get("/health", ok)
	srv.Get("/healthz", ok)
	srv.Get("/readyz", ok)

	attachAdminShutdownRoute(srv)
	s.AttachExtraRoutes(srv)
	// Channels are mounted on the registry's own route table rather than this
	// router, because they have to be replaceable when the primary agent
	// changes: a router registration cannot be withdrawn, so a switched-away
	// agent's inbound endpoints would keep answering.
	if active, err := s.activePrimarySummary(); err == nil {
		s.bindChannelsTo(ctx, active)
		if s.enableStandingWork {
			s.bindSchedulerTo(ctx, active)
		}
	} else {
		slog.Error("channel bind: resolve active primary agent", "err", err)
	}
	s.attachStaticUI(srv)
}

// attachAdminShutdownRoute mounts POST /admin/shutdown, the endpoint
// `forebrain gateway stop` calls. Auth is the control-plane middleware's: the
// path is neither exempt nor an anonymous GET, so it needs the token. The
// response is written before RequestShutdown: waiting for Shutdown inside the
// handler would hold its own request open until the 15-second timeout.
func attachAdminShutdownRoute(srv *RestServer) {
	srv.Post("/admin/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		srv.RequestShutdown()
	})
}

// The default origin check applies: a browser handshake must come from the
// same host it shares the session cookie with.
var upgrader = websocket.Upgrader{}

type wsClientMsg struct {
	Op              string `json:"op"`
	ProtocolVersion string `json:"protocol_version"`
	Type            string `json:"type"`
	RequestID       string `json:"request_id"`
	RunID           string `json:"run_id"`
	ActionID        string `json:"action_id"`
	SessionID       string `json:"session_id"`
	// AgentID names the subagent a client op targets, for the ops that act on
	// one subagent of a conversation (cancelling its auto-continue). Empty
	// means the conversation itself.
	AgentID             string                             `json:"agent_id"`
	CreateBy            string                             `json:"create_by"`
	ModelID             string                             `json:"model_id"`
	Mode                string                             `json:"mode"`
	Phase               string                             `json:"phase"`
	Answers             any                                `json:"answers"`
	ApprovalDecision    string                             `json:"approval_decision"`
	ExecPolicyAmendment safety.ExecPolicyAmendment         `json:"execpolicy_amendment"`
	RequestPermissions  *safety.RequestPermissionsResponse `json:"request_permissions_response"`
	Request             event.GatewayControlPayload        `json:"request"`
	Message             wsClientMessage                    `json:"message"`
	Content             string                             `json:"content"`
	Cursor              int64                              `json:"cursor"`
}

// wsClientMessage is the user turn a web client submits.
type wsClientMessage struct {
	// Choice is set when the message answers a picker a slash command
	// offered; Content is then that command.
	Choice      *turn.SlashChoice `json:"choice,omitempty"`
	Content     string            `json:"content"`
	Role        string            `json:"role"`
	Attachments []string          `json:"attachments"`
	// MentionImages are workspace-relative paths the composer's @ picker
	// resolved to images. They are sent explicitly rather than parsed back out
	// of the text: a path in a prompt is just a path, on every surface, and the
	// server re-validates these before attaching them.
	MentionImages []string `json:"mention_images"`
	// SkillName/SkillPath activate one skill for this turn — the web workshop's
	// way of doing what the terminal's slash handoff does. The path is
	// validated against the live skill set before the turn starts; a slash
	// command naming a skill still wins.
	SkillName string `json:"skill_name,omitempty"`
	SkillPath string `json:"skill_path,omitempty"`
}

type wsServerMsg struct {
	Op        string `json:"op"`
	RequestID string `json:"request_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TraceID   string `json:"trace_id,omitempty"`
	Text      string `json:"text,omitempty"`
	Message   string `json:"message,omitempty"`
	Data      any    `json:"data,omitempty"`
	Error     string `json:"error,omitempty"`
	// The run's checklist facts, on the three operations that end a run.
	// writeMsg fills them, so no ending can leave them out.
	event.RunPlanFacts
	// The run's delivered files, on the same three operations: the structured
	// result an integrating system reads off the stream.
	event.RunArtifacts
}

// withToolHeader returns the event with its tool card header added (a no-op for
// any other event): the web draws the terminal's wording for the same call.
func (s *Server) withToolHeader(ctx context.Context, evt event.RunEvent) event.RunEvent {
	if evt.Type != event.RunEventToolStarted && evt.Type != event.RunEventToolCompleted {
		return evt
	}
	evt.Payload = toolEventPayloadWithHeader(s.sessionDisplayRoot(ctx, evt.SessionID), evt.Type, evt.Payload)
	return evt
}

func runEventToWSMessage(requestID, traceID string, evt event.RunEvent) wsServerMsg {
	return wsServerMsg{
		Op:        "run_event",
		RequestID: strings.TrimSpace(requestID),
		RunID:     strings.TrimSpace(evt.RunID),
		SessionID: strings.TrimSpace(evt.SessionID),
		TraceID:   strings.TrimSpace(traceID),
		Data:      evt,
	}
}

// wsConnOptions is how one chat socket differs by who opened it (plan 213 §3.2).
// A browser socket authenticates here and may start runs; an internal socket
// came from another replica's relay, already authenticated by the internal
// endpoint, and may only drive the one conversation it names.
type wsConnOptions struct {
	internal bool
	// session is the conversation an internal socket is confined to.
	session string
	// stdio marks a socket carried by an app-server's stdio channel rather
	// than a network upgrade: a local parent/child pipe, already trusted, so
	// neither the control-plane origin check nor replica confinement applies.
	stdio bool
}

// WSDuplex is exactly the slice of a WebSocket connection the chat socket
// uses. The network path passes *websocket.Conn; the app server passes a
// socket that reads queued frames and writes notifications over its JSON-RPC
// channel. Behavior is the same either way: a 75s read deadline renewed by a
// pong, ping controls, overflow close codes, and JSON frames.
type WSDuplex interface {
	ReadMessage() (int, []byte, error)
	WriteJSON(v any) error
	WriteControl(messageType int, data []byte, deadline time.Time) error
	SetReadLimit(limit int64)
	SetReadDeadline(t time.Time) error
	SetPongHandler(h func(appData string) error)
	Close() error
}

// wsContextHolder lets the socket loop keep writing r.Context() while it now
// runs over any duplex: the holder's context is the socket's lifetime context.
type wsContextHolder struct{ ctx context.Context }

func (h wsContextHolder) Context() context.Context { return h.ctx }

// relayPeerForSession returns the other replica that owns the conversation's
// live run, or nil when the conversation is not being driven elsewhere: no live
// run, a run this process owns, a terminal's run (a terminal serves no internal
// endpoint), or a replica that registered no address.
func (s *Server) relayPeerForSession(ctx context.Context, sessionID string) *state.ReplicaPeer {
	if s == nil || s.RunRT == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	peer, err := s.RunRT.LiveRunPeer(ctx, sessionID)
	if err != nil {
		slog.Warn("gateway relay: read the run owner", "session", sessionID, "err", err)
		return nil
	}
	return peer
}

// ForwardAgentWSInternalRunOp exposes the replica forwarding transport
// (runOwnerOfRun / relayPeerForSession + postRunOp) to the agentws
// agentws package without leaking unexported gateway types. forwarded
// is false (with nil error) when no other replica owns the run/session, so the
// caller runs the operation locally.
func (s *Server) ForwardAgentWSInternalRunOp(ctx context.Context, runID, sessionID, op string, body []byte) (forwarded bool, status int, respBody []byte, err error) {
	if s == nil || s.RunRT == nil {
		return false, 0, nil, nil
	}
	var peer *state.ReplicaPeer
	if strings.TrimSpace(runID) != "" {
		peer = s.runOwnerOfRun(ctx, runID)
	} else if strings.TrimSpace(sessionID) != "" {
		peer = s.relayPeerForSession(ctx, sessionID)
	}
	if peer == nil || peer.InternalAddr == "" || (peer.Owner != "" && peer.Owner == s.RunRT.Owner) {
		return false, 0, nil, nil
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, internalRunOpPath, bytes.NewReader(body))
	if err != nil {
		return false, 0, nil, err
	}
	req := internalRunOpRequest{Op: op, RunID: strings.TrimSpace(runID), Body: json.RawMessage(body)}
	answer, st, err := s.postRunOp(httpReq, *peer, req)
	if err != nil {
		return true, 0, nil, err
	}
	return true, st, answer.body.Bytes(), nil
}

// relaySessionID names the conversation an operation points at: bind_session
// names the session itself, resume_connection the run it resumes.
func (s *Server) relaySessionID(ctx context.Context, m wsClientMsg) (string, bool) {
	if m.Op == "resume_connection" {
		rid := strings.TrimSpace(m.RunID)
		if rid == "" || s == nil || s.RunRT == nil {
			return "", false
		}
		rn, err := s.RunRT.GetRun(ctx, rid)
		if err != nil || rn == nil {
			return "", false
		}
		return strings.TrimSpace(rn.SessionID), true
	}
	sid := strings.TrimSpace(m.SessionID)
	if sid == "" {
		sid = "default"
	}
	return sid, true
}

// internalWSURL is the address a peer's internal socket answers at: the
// registered internal address with the scheme that speaks WebSocket.
func internalWSURL(addr, session string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(addr))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("replica internal address %q is not a URL", addr)
	}
	if strings.EqualFold(u.Scheme, "https") {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = internalWSPath
	u.RawQuery = url.Values{"session": {session}}.Encode()
	return u.String(), nil
}

// wsRelay is a browser socket's transparent pipe to the replica that owns the
// conversation's live run (plan 213 §3.2). The entry replica forwards the
// operations the browser sends exactly as they came and writes the owner's
// messages back exactly as they arrived: nothing is stored on the way, because
// the streamed text and tool output are pushed and never stored, and the owner
// is the one that commits the conversation's events.
//
// A socket relays one conversation at a time, which is also how the protocol
// behaves — a bind_session names one session — so a browser that switches
// conversations simply re-points or ends the relay.
type wsRelay struct {
	s       *Server
	browser *websocket.Conn
	writeMu *sync.Mutex

	mu      sync.Mutex
	sendMu  sync.Mutex
	peer    *websocket.Conn
	session string
	addr    string
}

func newWSRelay(s *Server, browser *websocket.Conn, writeMu *sync.Mutex) *wsRelay {
	return &wsRelay{s: s, browser: browser, writeMu: writeMu}
}

// handoff attempts to serve one inbound operation through a relay, reporting
// whether it did. The operations a relay never takes — connect, bind_session,
// resume_connection, start_run — are the ones that open or re-point a socket or
// start work here; everything else in wsSessionOps is forwarded whenever a relay
// is live.
func (r *wsRelay) handoff(ctx context.Context, raw []byte, m wsClientMsg) bool {
	if r == nil {
		return false
	}
	switch m.Op {
	case "bind_session", "resume_connection":
		return r.bind(ctx, raw, m)
	case "start_run":
		// The next turn belongs to the replica the browser is connected to, so
		// the relay ends before the local path starts it.
		r.stop()
		return false
	}
	if _, ok := wsSessionOps[m.Op]; !ok {
		// connect and anything else that is not a session operation is
		// answered by this socket's own loop.
		return false
	}
	if !r.active() {
		return false
	}
	if err := r.forward(raw); err != nil {
		slog.Warn("gateway relay: forward an operation", "err", err)
		r.stop()
		r.warn("正在运行该对话的副本已不可达，后续操作不再转发。")
		return true
	}
	return true
}

// bind points the relay at a conversation, forwarding the browser's own bind to
// the owning replica so that replica answers it. It reports whether the bind was
// forwarded; false means this replica serves the socket.
func (r *wsRelay) bind(ctx context.Context, raw []byte, m wsClientMsg) bool {
	sid, ok := r.s.relaySessionID(ctx, m)
	if !ok {
		r.stop()
		return false
	}
	peer := r.s.relayPeerForSession(ctx, sid)
	if peer == nil {
		r.stop()
		return false
	}
	if r.active() && r.session == sid && r.addr == peer.InternalAddr {
		return r.forward(raw) == nil
	}
	r.stop()
	if err := r.dial(ctx, peer, sid); err != nil {
		slog.Warn("gateway relay: dial the owning replica", "owner", peer.Owner, "addr", peer.InternalAddr, "err", err)
		// The conversation's events are durable, so the socket still shows the
		// history; only the live deltas are lost, and the person is told so
		// rather than left with a conversation that quietly stopped moving.
		r.warn("无法连接正在运行该对话的副本（" + peer.InternalAddr + "），本连接只显示已保存的内容。")
		return false
	}
	if err := r.forward(raw); err != nil {
		slog.Warn("gateway relay: forward the bind", "err", err)
		r.stop()
		r.warn("正在运行该对话的副本已不可达，后续操作不再转发。")
		return false
	}
	return true
}

// dial opens the peer's internal socket and starts the pump that writes its
// messages to the browser.
func (r *wsRelay) dial(ctx context.Context, peer *state.ReplicaPeer, session string) error {
	cfg := r.s.liveCfg()
	if cfg == nil {
		return errors.New("gateway has no live configuration")
	}
	token := strings.TrimSpace(cfg.Gateway.Auth.Token)
	if token == "" {
		return errors.New("gateway has no token to authenticate a peer with")
	}
	target, err := internalWSURL(peer.InternalAddr, session)
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, resp, err := dialer.DialContext(ctx, target, header)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("%w (status %d)", err, resp.StatusCode)
		}
		return err
	}
	conn.SetReadLimit(4 << 20)
	r.mu.Lock()
	r.peer = conn
	r.session = session
	r.addr = peer.InternalAddr
	r.mu.Unlock()
	go r.pump(conn)
	return nil
}

// pump writes the owning replica's messages to the browser and ends the relay
// when the run it exists for ends.
func (r *wsRelay) pump(peer *websocket.Conn) {
	for {
		_, data, err := peer.ReadMessage()
		if err != nil {
			if r.stopIf(peer) {
				r.warn("与正在运行该对话的副本的连接已断开，后续内容将只来自已保存的记录。")
			}
			return
		}
		var msg struct {
			Op    string `json:"op"`
			RunID string `json:"run_id"`
		}
		if json.Unmarshal(data, &msg) == nil && wsRunEndOps[msg.Op] && strings.TrimSpace(msg.RunID) != "" {
			// The run this relay was opened for has ended. Forwarding stops
			// before the ending is handed to the browser, so the socket is
			// already served here by the time the page can answer it; the next
			// turn then starts on this replica.
			r.stopIf(peer)
			r.writeRaw(data)
			return
		}
		r.writeRaw(data)
	}
}

// writeRaw writes one message from the owning replica to the browser unchanged.
func (r *wsRelay) writeRaw(data []byte) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_ = r.browser.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_ = r.browser.WriteMessage(websocket.TextMessage, data)
}

// warn tells the browser, in words it can show, that the relay is gone.
func (r *wsRelay) warn(text string) {
	if r == nil || r.browser == nil {
		return
	}
	payload, err := json.Marshal(wsServerMsg{
		Op:      "run_warning",
		Message: "replica_relay_unavailable",
		Text:    text,
		Error:   text,
	})
	if err != nil {
		return
	}
	r.writeRaw(payload)
}

// forward writes one operation to the owning replica as the browser sent it.
func (r *wsRelay) forward(raw []byte) error {
	r.mu.Lock()
	peer := r.peer
	r.mu.Unlock()
	if peer == nil {
		return errors.New("no peer relay")
	}
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	_ = peer.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return peer.WriteMessage(websocket.TextMessage, raw)
}

func (r *wsRelay) active() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.peer != nil
}

// stopIf ends the relay if peer is still the socket it relays to.
func (r *wsRelay) stopIf(peer *websocket.Conn) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	current := r.peer
	if current != peer {
		r.mu.Unlock()
		return false
	}
	r.peer = nil
	r.session = ""
	r.addr = ""
	r.mu.Unlock()
	_ = peer.Close()
	return true
}

func (r *wsRelay) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	peer := r.peer
	r.peer = nil
	r.session = ""
	r.addr = ""
	r.mu.Unlock()
	if peer != nil {
		_ = peer.Close()
	}
}

func (s *Server) HandleChatWS(w http.ResponseWriter, r *http.Request) {
	s.handleChatWS(w, r, wsConnOptions{})
}

// handleInternalChatWS serves the socket a relayed browser connection speaks
// through. It is the same protocol as /ws/chat, opened by a peer rather than by
// a browser, so the control-plane handshake has already happened.
func (s *Server) handleInternalChatWS(w http.ResponseWriter, r *http.Request) {
	s.handleChatWS(w, r, wsConnOptions{
		internal: true,
		session:  strings.TrimSpace(r.URL.Query().Get("session")),
	})
}

// applyWSScope confines a peer's socket to the conversation it was opened for.
// An internal socket is a relay's mouthpiece, so every operation must name that
// conversation and none may start a run: start_run is what the replica the
// browser is talking to does, not something a peer does on its behalf.
func applyWSScope(m *wsClientMsg, session string) error {
	if m.Op == "start_run" {
		return errors.New("start_run 不是会话内操作：运行在浏览器所连的副本上启动")
	}
	sid := strings.TrimSpace(session)
	if sid == "" {
		return errors.New("内部端点必须指定会话")
	}
	if _, ok := wsSessionOps[m.Op]; !ok {
		return fmt.Errorf("内部端点不支持该操作: %s", m.Op)
	}
	// resume_connection names one run rather than a session; the run's own
	// session is checked against the confinement before it is replayed.
	if m.Op != "resume_connection" {
		if own := strings.TrimSpace(m.SessionID); own != "" && own != sid {
			return fmt.Errorf("内部端点只服务会话 %s", sid)
		}
		m.SessionID = sid
	}
	return nil
}

func (s *Server) handleChatWS(w http.ResponseWriter, r *http.Request, opts wsConnOptions) {
	if !opts.internal && s != nil && s.Env != nil && s.Env.Deps.Config() != nil {
		if origin, err := authorizeControlPlane(r, s.Env.Deps.Config()); err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		} else if origin != "" {
			s.noteWebOrigin(origin)
		}
	}
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.serveChatSocket(r.Context(), c, opts)
}

// requestPeerRefresh writes this process's peer record now instead of on the
// next heartbeat: the conversation a socket is bound to is what the record
// lists, so binding or dropping one changes what every other process counts in
// this tree (plan 466). A gateway that registers nothing has nothing to write,
// and the request is dropped.
func (s *Server) requestPeerRefresh() {
	if s == nil || s.Env == nil {
		return
	}
	s.Env.RequestPeerRefresh()
}

// peerTreeFingerprint is what a page would draw from a roster: one line per
// agent with its name, status and task. Two reads that agree here are not news,
// so the page is not told (plan 466).
func peerTreeFingerprint(peers []tool.WorkTreePeer) string {
	if len(peers) == 0 {
		return ""
	}
	var b strings.Builder
	for _, peer := range peers {
		b.WriteString(peer.Name)
		b.WriteByte(0)
		b.WriteString(peer.Kind)
		b.WriteByte(0)
		b.WriteString(peer.Status)
		b.WriteByte(0)
		b.WriteString(peer.Task)
		b.WriteByte('\n')
	}
	return b.String()
}

// processesFingerprint is what a page would draw from the session's running
// background processes: the rows marshalled in their stable start-time order.
// Two reads that agree here are not news. An empty list marshals to a non-empty
// fingerprint — the banner hiding is a change the page must hear (plan 654).
func processesFingerprint(infos []tool.ProcessInfo) string {
	data, err := json.Marshal(infos)
	if err != nil {
		return ""
	}
	return string(data)
}

// ServeStdioChatSocket serves one chat socket carried on an app-server's stdio
// channel. The parent/child pipe is local trust: no control-plane origin check,
// no replica confinement, and no relay (a window's process registers as a
// terminal owner that serves no internal endpoint).
func (s *Server) ServeStdioChatSocket(ctx context.Context, c WSDuplex) {
	s.serveChatSocket(ctx, c, wsConnOptions{stdio: true})
}

// toolStepHookInput renders one tool step's user notification, facts first
// (plan 521C): when this process composes the card renderer, the step's facts
// are what the notification carries and what its message was rendered from;
// a process assembled without one — a test, or a wiring that predates the
// injection — keeps the legacy producer, whose message the renderer's parity
// contract pins. Either way the input carries the step's facts from 521A's
// double write on.
func (s *Server) toolStepHookInput(sessionID, runID string, evt tool.StepEvent) (tool.NotificationHookInput, bool) {
	if cards := s.Env.StepCards(); cards != nil {
		if rendered, ok := cards.ToolStepNotification(sessionID, runID, "webchat", evt); ok {
			return rendered.Input, true
		}
	}
	if s != nil && s.Env != nil {
		if cards := s.Env.StepCards(); cards != nil {
			rendered, ok := cards.ToolStepNotification(sessionID, runID, "webchat", evt)
			return rendered.Input, ok
		}
	}
	return tool.BuildToolStepHookInput(sessionID, runID, "webchat", evt)
}

func (s *Server) serveChatSocket(ctx context.Context, c WSDuplex, opts wsConnOptions) {
	r := wsContextHolder{ctx: ctx}
	defer c.Close()
	c.SetReadLimit(4 << 20)
	_ = c.SetReadDeadline(time.Now().Add(75 * time.Second))
	c.SetPongHandler(func(string) error {
		return c.SetReadDeadline(time.Now().Add(75 * time.Second))
	})

	notifCtx, notifCancel := context.WithCancel(context.Background())
	defer notifCancel()
	notifQ := event.New[event.TaskEvent]()
	notifCh := notifQ.Start(notifCtx)
	// Canonical events are durable before fan-out, so this connection can use a
	// bounded queue. A slow reader is disconnected with an explicit resync hint
	// and can replay from its cursor instead of growing the gateway heap without
	// bound. Task notifications keep their older queue because they do not yet
	// have the durable cursor contract run events have.
	type queuedRunEvent struct {
		event      event.RunEvent
		generation uint64
		// flushed makes the entry a barrier instead of an event: it is closed
		// once everything queued ahead of it has been written.
		flushed chan struct{}
	}
	var runEventBinding atomic.Uint64
	runEvtCh := make(chan queuedRunEvent, 512)
	runEvtOverflow := make(chan queuedRunEvent, 1)
	runEvtSub := s.RunEvents().Subscribe(func(evt event.RunEvent) {
		queued := queuedRunEvent{event: evt, generation: runEventBinding.Load()}
		select {
		case runEvtCh <- queued:
		default:
			select {
			case runEvtOverflow <- queued:
			default:
			}
		}
	})
	defer runEvtSub.Close()
	var wsSid string
	var unsubWS func()
	// Unsubscribe on every exit path, not just the readErrors branch; the
	// subscription closure is idempotent and is re-pointed on rebind.
	defer func() {
		if unsubWS != nil {
			unsubWS()
		}
	}()
	// The MCP status subscription is per bound session, like unsubWS, and is
	// re-pointed on every switch so a socket only ever hears about the servers of
	// the session it is showing. The callback enqueues rather than writes: it runs
	// on the goroutine a status change came from, and the socket write belongs to
	// this loop.
	var unsubMCPStatus func()
	// mcpBoundSession is which session the MCP subscription is on. It is tracked
	// separately from wsSid because the two are bound by different things: the
	// notification binding only moves when there is a Notifier to subscribe to,
	// and an MCP watch that keyed off it would re-subscribe on every bind for a
	// socket that has none.
	mcpBoundSession := ""
	// The queue dies with the connection: it is started on the same context as
	// the notification queue, so its pump and the writer below exit when this
	// handler returns instead of outliving every socket the process ever served.
	type mcpStatusUpdate struct {
		sessionID string
		snapshot  run.MCPSnapshot
	}
	mcpStatusQ := event.New[mcpStatusUpdate]()
	mcpStatusCh := mcpStatusQ.Start(notifCtx)
	defer func() {
		if unsubMCPStatus != nil {
			unsubMCPStatus()
		}
	}()
	// pushMCPStatusSnapshot sends the generation's current state and then
	// subscribes for later changes, in that order: the snapshot is what the
	// client missed while it was not bound, and subscribing first would only
	// reorder the same two facts.
	//
	// The session id travels with each update rather than being read at write
	// time: the subscription replays immediately, before the bind has finished
	// recording which session this socket is on, and labelling that first
	// snapshot with the session the socket is leaving would file it under the
	// wrong conversation.
	pushMCPStatusSnapshot := func(sid string) {
		if unsubMCPStatus != nil {
			unsubMCPStatus()
			unsubMCPStatus = nil
		}
		runner := s.runnerFor(context.Background(), sid)
		if runner == nil {
			return
		}
		unsubMCPStatus = runner.MCPStartup().Subscribe(func(snapshot run.MCPSnapshot) {
			mcpStatusQ.Push(mcpStatusUpdate{sessionID: sid, snapshot: snapshot})
		})
	}
	// The footer's ⇄ N on a page follows the directory the way the terminal's
	// does. The watcher only signals — it runs on the directory's goroutine and
	// must not read the roster, which takes the registration's lock — and this
	// loop reads the roster for the session this socket is bound to and writes
	// the op when it changed. Like MCP status it is an outbound op, never a
	// session-log event. The queue dies with the connection, so the writer
	// goroutine does not outlive the socket (plan 466).
	peerTreeQ := event.New[struct{}]()
	peerTreeCh := peerTreeQ.Start(notifCtx)
	var unsubPeerTree func()
	if s.Env != nil && s.Env.Deps.Peers != nil {
		unsubPeerTree = s.Env.SubscribePeerTree(func() { peerTreeQ.Push(struct{}{}) })
	}
	defer func() {
		if unsubPeerTree != nil {
			unsubPeerTree()
		}
	}()
	// The session this socket shows, readable from the writer goroutine: wsSid
	// itself is written by this loop.
	var peerTreeSid atomic.Value
	peerTreeSid.Store("")
	peerTreeLast := ""
	// The chat page's background-process banner follows the same shape as the
	// roster writer (plan 654): the registry's change hook only signals, and
	// this socket's writer reads the session-scoped snapshot and writes the op
	// when what the page would draw changed. Unlike the roster op it carries
	// the rows, so the page applies them directly; the processes panel keeps
	// its own REST read of the full environment list.
	processesQ := event.New[struct{}]()
	processesCh := processesQ.Start(notifCtx)
	var unsubProcesses func()
	if s.Env != nil {
		unsubProcesses = s.Env.SubscribeProcessChanges(func() { processesQ.Push(struct{}{}) })
	}
	defer func() {
		if unsubProcesses != nil {
			unsubProcesses()
		}
	}()
	var processesSid atomic.Value
	processesSid.Store("")
	processesLast := ""
	var currentRunID string
	var currentTraceID atomic.Value
	currentTraceID.Store("")
	loadCurrentTraceID := func() string {
		traceID, _ := currentTraceID.Load().(string)
		return traceID
	}
	var runEventCancel func()
	connectionID := "conn-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	requestCache := map[string]wsRequestCacheEntry{}
	var writeMu sync.Mutex
	// Binding changes and queued event writes share this lock. It prevents an
	// event already queued for session A from being written after the same
	// socket has acknowledged a switch to session B, without making publishers
	// wait on websocket I/O.
	// commandCancel stops what the connection is doing with a message before
	// its run exists — the slash command, then the compaction the turn waits
	// on. That work runs on the connection's loop, so the stop reaches it
	// through the reader, which keeps reading while the loop is busy.
	var commandMu sync.Mutex
	var commandCancel context.CancelFunc
	var runEventBindingMu sync.Mutex
	boundRunEventSession := ""
	// bindRunEvents points the socket's live run events at a session. Binding
	// to the session it is already bound to changes nothing, so an event the
	// session published in between is not dropped as belonging to an older
	// binding.
	bindRunEvents := func(sid string) {
		sid = strings.TrimSpace(sid)
		runEventBindingMu.Lock()
		defer runEventBindingMu.Unlock()
		if sid == boundRunEventSession {
			return
		}
		boundRunEventSession = sid
		runEventBinding.Add(1)
		runEvtSub.Bind(sid)
		// The conversation a socket shows is what this process's peer record
		// lists, so binding one is a change other processes count: it is
		// written now, not on the next heartbeat. The roster writer follows the
		// same binding — it is the session this socket is fed from, whatever
		// else it has been told (plan 466).
		s.requestPeerRefresh()
		peerTreeSid.Store(sid)
		processesSid.Store(sid)
		processesQ.Push(struct{}{})
	}
	doneCh := make(chan struct{})
	defer close(doneCh)
	// flushRunEvents returns once every run event queued so far has been
	// written. A command's events are queued as it publishes them, but written
	// by their own goroutine; a reply that ends the command is written after
	// them, or the client — which stops reading at the reply — never sees how
	// the command's work ended.
	flushRunEvents := func() {
		flushed := make(chan struct{})
		select {
		case runEvtCh <- queuedRunEvent{flushed: flushed}:
		case <-doneCh:
			return
		}
		select {
		case <-flushed:
		case <-doneCh:
		}
	}
	defer func() {
		if runEventCancel != nil {
			runEventCancel()
		}
	}()
	writeMsg := func(m wsServerMsg) {
		if traceID := loadCurrentTraceID(); m.TraceID == "" && traceID != "" {
			m.TraceID = traceID
		}
		if wsRunEndOps[m.Op] && strings.TrimSpace(m.RunID) != "" {
			m.RunPlanFacts = s.runPlanFacts(context.Background(), m.RunID)
			m.RunArtifacts = turn.RunArtifactsOf(context.Background(), s.Sessions, m.RunID)
		}
		canonical := canonicalRunEventsFromWS(m)
		writeMu.Lock()
		defer writeMu.Unlock()
		for _, evt := range canonical {
			// Commit before either this legacy-compatible operation or the
			// canonical bus fan-out can become visible. If durability fails, end
			// the client stream explicitly instead of presenting state resume
			// cannot reconstruct.
			if strings.TrimSpace(evt.SessionID) == "" {
				continue
			}
			if err := s.RunEvents().Publish(context.Background(), evt); err != nil {
				_ = c.WriteJSON(wsServerMsg{
					Op: "run_error", RequestID: m.RequestID, RunID: m.RunID, SessionID: m.SessionID,
					Message: "session_event_persistence_failed", Error: err.Error(),
				})
				return
			}
		}
		_ = c.WriteJSON(m)
	}
	writeConnected := func() {
		writeMsg(wsServerMsg{
			Op:      "connected",
			Message: "ok",
			Data: map[string]any{
				"connection_id":      connectionID,
				"canonical_protocol": "websocket",
				"protocol_version":   wsProtocolVersion,
			},
		})
	}
	writeSessionEventSnapshot := func(requestID, sessionID string, cursor int64) (ok, resyncRequired bool) {
		if s == nil {
			return false, false
		}
		sid := strings.TrimSpace(sessionID)
		if sid == "" {
			return false, false
		}
		owned, ownershipErr := s.sessionOwned(context.Background(), sid)
		if ownershipErr != nil || !owned {
			return false, false
		}
		runEventBindingMu.Lock()
		defer runEventBindingMu.Unlock()
		boundRunEventSession = sid
		runEventBinding.Add(1)
		peerTreeSid.Store(sid)
		processesSid.Store(sid)
		processesQ.Push(struct{}{})
		if s.RunRT == nil {
			runEvtSub.Bind(sid)
			s.requestPeerRefresh()
			bound := wsServerMsg{Op: "session_bound", RequestID: requestID, SessionID: sid, Message: "subscribed"}
			if plans := s.autoContinuePlans(sid); len(plans) > 0 || len(s.peerHeldRows(sid)) > 0 {
				bound.Data = s.sessionBoundData(sid, 0, 0, plans)
			}
			writeMsg(bound)
			return true, false
		}
		runEvtSub.BindBuffered(sid)
		s.requestPeerRefresh()
		highWater, err := s.RunRT.SessionEventHighWater(context.Background(), sid)
		if err != nil {
			runEvtSub.Unbind()
			s.requestPeerRefresh()
			return false, false
		}
		// A continuation waiting on a usage limit is live state, not history:
		// the page is told whether any are pending now — the conversation's
		// own and each of its subagents' — and the auto-continue events it
		// replays up to highWater only draw what already happened. They are
		// read after highWater, and the engine records a change before it
		// publishes the event, so the snapshot is at least as new as every
		// event the replay holds; anything later arrives live after it.
		autoContinuePlans := s.autoContinuePlans(sid)
		writeMsg(wsServerMsg{
			Op:        "session_bound",
			RequestID: requestID,
			SessionID: sid,
			Message:   "subscribed",
			Data:      s.sessionBoundData(sid, cursor, highWater, autoContinuePlans),
		})
		next := cursor
		for next < highWater {
			page, pageErr := s.RunRT.ListSessionEvents(context.Background(), sid, next, highWater, 1000)
			if pageErr != nil {
				runEvtSub.Unbind()
				s.requestPeerRefresh()
				return false, false
			}
			for _, evt := range s.withoutSupersededAbandonedErrors(context.Background(), page.Events) {
				writeMsg(runEventToWSMessage(requestID, loadCurrentTraceID(), s.withToolHeader(context.Background(), turn.RunEventFromRecord(evt))))
			}
			if page.NextCursor <= next || !page.HasMore {
				next = highWater
				break
			}
			next = page.NextCursor
		}
		if !runEvtSub.ResumeAfter(highWater) {
			// The bounded snapshot-tail buffer overflowed while the durable
			// prefix was being written. Every omitted event remains in the
			// session log, but this connection must reconnect from its last
			// applied cursor before it can safely observe more live events.
			return false, true
		}
		return true, false
	}
	resumeRunEvents := func(requestID, runID string, cursor int64) (ok, resyncRequired bool) {
		if s == nil || s.RunRT == nil {
			return false, false
		}
		rid := strings.TrimSpace(runID)
		if rid == "" {
			return false, false
		}
		rn, err := s.RunRT.GetRun(context.Background(), rid)
		if err != nil || rn == nil {
			return false, false
		}
		// An internal socket speaks for one conversation. A resume that named a
		// run of another one would re-point the socket outside the confinement
		// it was opened with, so it is refused rather than served.
		if opts.internal && strings.TrimSpace(rn.SessionID) != strings.TrimSpace(opts.session) {
			return false, false
		}
		if runEventCancel != nil {
			runEventCancel()
			runEventCancel = nil
		}
		wsSid = strings.TrimSpace(rn.SessionID)
		currentRunID = rid
		if ok, resyncRequired := writeSessionEventSnapshot(requestID, wsSid, cursor); !ok {
			return false, resyncRequired
		}
		return true, false
	}
	if !opts.internal {
		// A peer's socket has nobody to announce itself to: the relay that
		// opened it is already past its handshake, and the browser it speaks
		// for has one connected event of its own.
		writeConnected()
	}
	// A relay forwards to another replica's live run; a stdio socket belongs to
	// an app-server window that registers as a terminal owner and serves no
	// internal endpoint, so it never relays.
	var relay *wsRelay
	if !opts.stdio {
		if browser, ok := c.(*websocket.Conn); ok {
			relay = newWSRelay(s, browser, &writeMu)
			defer relay.stop()
		}
	}

	go func() {
		tk := time.NewTicker(20 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-tk.C:
				writeMu.Lock()
				_ = c.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(5*time.Second))
				writeMu.Unlock()
			}
		}
	}()

	go func() {
		for evt := range notifCh {
			if b, err := json.Marshal(evt); err == nil {
				writeMsg(wsServerMsg{Op: "task_notification", Data: json.RawMessage(b)})
			}
		}
	}()

	// MCP status is its own outbound op, not a run event: it describes live
	// state, so it is written to the socket and never to the session's log. The
	// writer belongs to the socket, and the JSON encoding happens here rather
	// than inside the subscription callback, which runs under a registry's
	// delivery lock and must not do work that can block.
	go func() {
		for item := range mcpStatusCh {
			writeMsg(wsServerMsg{
				Op:        "mcp_status_event",
				SessionID: item.sessionID,
				Data:      mcpStatusEventData(item.snapshot),
			})
		}
	}()

	// The same-tree roster's writer: a change in the directory is read for the
	// session this socket shows, and the page is told only when what it would
	// draw changed — a record rewritten with the same rows is not news. The op
	// carries no rows: the peers directory read is the authoritative list, and
	// a page keeps one reader for both the drawer and the footer (plan 466).
	go func() {
		for range peerTreeCh {
			sid, _ := peerTreeSid.Load().(string)
			if sid == "" {
				continue
			}
			peers := []tool.WorkTreePeer(nil)
			if root := s.sessionDisplayRoot(context.Background(), sid); root != string(filepath.Separator) {
				peers = s.Env.Deps.Peers.WorkTreePeers(context.Background(), root)
			}
			fingerprint := peerTreeFingerprint(peers)
			if fingerprint == "" || fingerprint == peerTreeLast {
				continue
			}
			peerTreeLast = fingerprint
			writeMsg(wsServerMsg{Op: "peer_tree_event", SessionID: sid})
		}
	}()

	// The background-process writer (plan 654): a start or exit is read for
	// the session this socket shows, and the page is told only when the rows
	// changed. An empty list is news too — it is what hides the banner after
	// the last process exits — so only a failed fingerprint is skipped.
	go func() {
		for range processesCh {
			sid, _ := processesSid.Load().(string)
			if sid == "" || s.Env == nil {
				continue
			}
			infos := s.Env.SessionBackgroundProcesses(sid)
			if infos == nil {
				infos = []tool.ProcessInfo{}
			}
			fp := processesFingerprint(infos)
			if fp == "" || fp == processesLast {
				continue
			}
			processesLast = fp
			writeMsg(wsServerMsg{Op: "processes_event", SessionID: sid, Data: map[string]any{"processes": infos}})
		}
	}()

	go func() {
		for {
			select {
			case <-doneCh:
				return
			case queued := <-runEvtOverflow:
				runEventBindingMu.Lock()
				if queued.generation != runEventBinding.Load() || queued.event.SessionID != boundRunEventSession {
					runEventBindingMu.Unlock()
					continue
				}
				writeMsg(wsServerMsg{Op: "run_warning", SessionID: boundRunEventSession, Message: "session_event_backpressure_resync_required"})
				writeMu.Lock()
				_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "reconnect with cursor"), time.Now().Add(5*time.Second))
				writeMu.Unlock()
				runEventBindingMu.Unlock()
				return
			case queued := <-runEvtCh:
				if queued.flushed != nil {
					close(queued.flushed)
					continue
				}
				runEventBindingMu.Lock()
				if queued.generation != runEventBinding.Load() || queued.event.SessionID != boundRunEventSession {
					runEventBindingMu.Unlock()
					continue
				}
				if queued.event.Type == event.RunEventFirstToken {
					// The subagent twin of the op the turn's own OnFirstToken
					// callback sends: the same live wait, on the same op, with the
					// agent id naming whose execution waited. Like the
					// conversation's it is live state only — the push-only event
					// never reaches the session log, and the durable copy rides the
					// subagent_ended payload.
					var p event.FirstTokenPayload
					_ = json.Unmarshal(queued.event.Payload, &p)
					writeMsg(wsServerMsg{
						Op:        "first_token",
						RunID:     strings.TrimSpace(queued.event.RunID),
						SessionID: strings.TrimSpace(queued.event.SessionID),
						Data:      map[string]any{"first_token_ms": p.FirstTokenMs, "agent_id": p.AgentID},
					})
					runEventBindingMu.Unlock()
					continue
				}
				// writeMsg stamps the connection's current trace id.
				writeMsg(runEventToWSMessage("", "", s.withToolHeader(context.Background(), queued.event)))
				runEventBindingMu.Unlock()
			}
		}
	}()

	inbox := newWSInbox()
	readErrors := make(chan error, 1)
	// clientGone closes when the client leaves. The loop below is busy for the
	// whole of a send, so it learns of a departure only by looking.
	clientGone := make(chan struct{})
	leave := func(err error) {
		close(clientGone)
		readErrors <- err
	}
	go func() {
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				leave(err)
				return
			}
			var message wsClientMsg
			if json.Unmarshal(data, &message) != nil {
				continue
			}
			message = normalizeWSClientMessage(message)
			if opts.internal {
				if scopeErr := applyWSScope(&message, opts.session); scopeErr != nil {
					writeMsg(wsServerMsg{
						Op: "run_error", RequestID: message.RequestID, SessionID: message.SessionID,
						Message: "internal_scope", Error: scopeErr.Error(),
					})
					continue
				}
			} else if relay != nil && relay.handoff(r.Context(), data, message) {
				// A conversation whose live run belongs to another replica is
				// driven through a relay: only that replica holds the streaming
				// deltas, which are pushed and never stored.
				continue
			}
			if message.Op == "cancel_command" {
				// Answered here rather than by the loop, which is the one
				// busy with the message and cannot take another until it ends.
				commandMu.Lock()
				stop := commandCancel
				commandMu.Unlock()
				if stop != nil {
					stop()
				}
				continue
			}
			if message.Op == wsOpCancelAutoContinue {
				if validationErr := validateWSClientMessage(message); validationErr != nil {
					writeMsg(wsServerMsg{Op: wsOpAutoContinueCancelAck, RequestID: message.RequestID, SessionID: message.SessionID, Error: validationErr.Error()})
					continue
				}
				writeMsg(s.handleCancelAutoContinueMessage(r.Context(), message))
				continue
			}
			if message.Op == wsOpUsePaidTier || message.Op == wsOpDismissPaidTier {
				if validationErr := validateWSClientMessage(message); validationErr != nil {
					writeMsg(wsServerMsg{Op: wsOpPaidTierAck, RequestID: message.RequestID, SessionID: message.SessionID, Error: validationErr.Error()})
					continue
				}
				writeMsg(s.handlePaidTierMessage(r.Context(), message))
				continue
			}
			if message.Op == "approve_action" || message.Op == "deny_action" {
				if validationErr := validateWSClientMessage(message); validationErr != nil {
					writeMsg(wsServerMsg{Op: "run_error", RequestID: message.RequestID, Error: validationErr.Error()})
					continue
				}
				approvalErr := s.handleGatewayApprovalMessage(r.Context(), message)
				if approvalErr != nil {
					writeMsg(wsServerMsg{Op: "run_error", RequestID: message.RequestID, Error: approvalErr.Error()})
					continue
				}
				responseOp := "action_approved"
				if message.Op == "deny_action" || strings.EqualFold(strings.TrimSpace(message.ApprovalDecision), "decline") {
					responseOp = "action_denied"
				} else if strings.EqualFold(strings.TrimSpace(message.ApprovalDecision), "cancel") {
					responseOp = "action_cancelled"
				}
				writeMsg(wsServerMsg{Op: responseOp, RequestID: message.RequestID, Data: map[string]any{"action_id": message.ActionID}})
				continue
			}
			if !inbox.put(message) {
				leave(fmt.Errorf("client is %d messages ahead of the connection", wsInboxLimit))
				return
			}
		}
	}()

	for {
		m, ok := inbox.take()
		if !ok {
			select {
			case <-readErrors:
				if unsubWS != nil {
					unsubWS()
				}
				// notifCancel (deferred) stops the lossless queue's pump, which
				// closes notifCh and lets the forwarder goroutine exit.
				return
			case <-inbox.ready:
			}
			continue
		}
		op := m.Op
		if err := validateWSClientMessage(m); err != nil {
			if strings.TrimSpace(m.Type) == event.GatewayControlTypeRequest {
				writeMsg(wsServerMsg{
					Op:        event.GatewayControlTypeResponse,
					RequestID: m.RequestID,
					RunID:     m.RunID,
					SessionID: m.SessionID,
					Data:      event.NewGatewayControlErrorResponse(m.RequestID, err.Error()),
				})
				continue
			}
			writeMsg(wsServerMsg{
				Op:        "run_error",
				RequestID: m.RequestID,
				RunID:     m.RunID,
				SessionID: m.SessionID,
				Message:   "validation_error",
				Error:     err.Error(),
			})
			continue
		}
		controlRequest := op == "control_request"
		if controlRequest && strings.TrimSpace(m.Request.Subtype) == "interrupt" {
			op = "cancel_run"
		}
		if op == "ping" {
			writeMsg(wsServerMsg{
				Op:        "pong",
				RequestID: m.RequestID,
			})
			continue
		}
		if op == "connect" {
			writeConnected()
			continue
		}
		if op == "bind_session" {
			sid := strings.TrimSpace(m.SessionID)
			if sid == "" {
				sid = "default"
			}
			if ok, resyncRequired := writeSessionEventSnapshot(m.RequestID, sid, m.Cursor); !ok {
				message := "session_event_snapshot_unavailable"
				if resyncRequired {
					message = "session_event_backpressure_resync_required"
				}
				writeMsg(wsServerMsg{Op: "run_warning", RequestID: m.RequestID, SessionID: sid, Message: message})
				if resyncRequired {
					writeMu.Lock()
					_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "reconnect with cursor"), time.Now().Add(5*time.Second))
					writeMu.Unlock()
					return
				}
				continue
			}
			// The MCP status follows the binding: the snapshot is sent before the
			// incremental subscription so a client that just bound sees the
			// startup already in progress, and a switch drops the old
			// subscription so it stops hearing about another session's servers.
			if sid != mcpBoundSession {
				pushMCPStatusSnapshot(sid)
				mcpBoundSession = sid
			}
			// Every bind reconciles the session's MCP half, not only the
			// first one: a consent answered just now needs the rebind that
			// follows it to connect the server it allowed.
			s.reconcileSessionMCP(sid)
			if sid != wsSid && s.Notifier != nil {
				if unsubWS != nil {
					unsubWS()
				}
				wsSid = sid
				unsubWS = s.Notifier.Subscribe(sid, func(evt event.TaskEvent) {
					// Lossless enqueue: the Notifier marks an event "delivered"
					// as soon as a subscriber handler exists and then calls it,
					// so a dropped send here loses the event permanently (it
					// never enters Notifier.pending for Drain to recover). Push
					// never blocks on the slow WS writer, so no notification is
					// lost when the client falls behind.
					notifQ.Push(evt)
				})
				for _, evt := range s.Notifier.Drain(sid) {
					notifQ.Push(evt)
				}
			}
			wsRequestCacheSet(requestCache, m.RequestID, wsServerMsg{
				Op:        "session_bound",
				RequestID: m.RequestID,
				SessionID: sid,
				Message:   "bound",
			}, 2*time.Minute, time.Now())
			// The durable snapshot is out; now the in-flight text and tool
			// output this process holds for the conversation, which the log no
			// longer carries. A fresh page fills its running turn from here.
			s.pushStreamPartials(writeMsg, m.RequestID, sid)
			continue
		}
		if op == "resume_connection" {
			if ok, resyncRequired := resumeRunEvents(m.RequestID, m.RunID, m.Cursor); ok {
				// The durable tail is replayed; the in-flight pieces the
				// reconnect missed — the answer being written, the running
				// tool's output — follow from memory.
				if wsSid != "" {
					s.pushStreamPartials(writeMsg, m.RequestID, wsSid)
				}
				continue
			} else if resyncRequired {
				writeMsg(wsServerMsg{
					Op:        "run_warning",
					RequestID: m.RequestID,
					RunID:     m.RunID,
					SessionID: m.SessionID,
					Message:   "session_event_backpressure_resync_required",
				})
				writeMu.Lock()
				_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "reconnect with cursor"), time.Now().Add(5*time.Second))
				writeMu.Unlock()
				return
			}
			writeMsg(wsServerMsg{
				Op:        "run_warning",
				RequestID: m.RequestID,
				RunID:     m.RunID,
				SessionID: m.SessionID,
				Message:   "resume_not_available",
			})
			continue
		}
		if op == "switch_mode" {
			sid := strings.TrimSpace(m.SessionID)
			if sid == "" {
				if wsSid != "" {
					sid = wsSid
				} else {
					sid = "default"
				}
			}
			mode := strings.ToLower(strings.TrimSpace(m.Mode))
			// Switch derives the phase and keeps the plan bookkeeping (pre-plan
			// mode, exited-plan flag) that a full-record Set would erase.
			// A batch task's mode is fixed: it runs non-interactively, and a
			// plan phase would leave it waiting for an approval nobody gives.
			if store := s.projectStore(); store != nil {
				if ptype, pErr := store.SessionProjectType(r.Context(), sid); pErr == nil && ptype == state.ProjectTypeBatch {
					refused := turn.BatchRefusal{Code: turn.BatchCodeModeFixed, Message: "a batch task always runs in agent mode"}
					writeMsg(wsServerMsg{
						Op:        "run_error",
						RequestID: m.RequestID,
						SessionID: sid,
						Error:     refused.Error(),
						Data:      map[string]any{"code": refused.Code},
					})
					continue
				}
			}
			next, _ := state.Switch(s.stateRoot(), sid, state.CoerceMode(mode))
			if clientPhase := strings.TrimSpace(m.Phase); clientPhase != "" && next.Mode == state.ModePlan && clientPhase != next.Phase {
				next.Phase = clientPhase
				_ = state.Set(s.stateRoot(), sid, next)
			}
			phase := next.Phase
			writeMsg(wsServerMsg{
				Op:        "mode_changed",
				RequestID: m.RequestID,
				SessionID: sid,
				Data: map[string]any{
					"mode":  string(next.Mode),
					"phase": phase,
				},
			})
			wsRequestCacheSet(requestCache, m.RequestID, wsServerMsg{
				Op:        "mode_changed",
				RequestID: m.RequestID,
				SessionID: sid,
				Data: map[string]any{
					"mode":  string(next.Mode),
					"phase": phase,
				},
			}, 2*time.Minute, time.Now())
			continue
		}
		if op == "query_mode" {
			sid := strings.TrimSpace(m.SessionID)
			if sid == "" {
				if wsSid != "" {
					sid = wsSid
				} else {
					sid = "default"
				}
			}
			st, err := state.Get(s.stateRoot(), sid)
			if err != nil {
				writeMsg(wsServerMsg{Op: "run_error", RequestID: m.RequestID, Error: err.Error()})
				continue
			}
			if st.Mode == "" {
				st.Mode = state.ModeAgent
			}
			writeMsg(wsServerMsg{
				Op:        "mode_state",
				RequestID: m.RequestID,
				SessionID: sid,
				Data: map[string]any{
					"mode":       string(st.Mode),
					"phase":      st.Phase,
					"updated_at": st.UpdatedAt,
				},
			})
			continue
		}
		if op == "submit_answer" && s.Actions != nil {
			id := strings.TrimSpace(m.ActionID)
			if id != "" {
				ans := state.AskAnswer{}
				if m.Answers != nil {
					b, _ := json.Marshal(map[string]any{"answers": m.Answers})
					_ = json.Unmarshal(b, &ans)
				}
				raw, _ := json.Marshal(ans)
				if err := s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{AskAnswerJSON: string(raw)}); err == nil {
					writeMsg(wsServerMsg{Op: "ask_answered", RequestID: m.RequestID, Data: map[string]any{"action_id": id}})
				} else {
					writeMsg(wsServerMsg{Op: "run_error", RequestID: m.RequestID, Error: err.Error()})
				}
			}
			continue
		}
		if op == "cancel_run" {
			target := strings.TrimSpace(m.RunID)
			if target == "" {
				target = strings.TrimSpace(currentRunID)
			}
			invoked, parked := false, false
			if target != "" {
				invoked, parked = s.cancelRun(r.Context(), wsSid, target)
			}
			if !invoked {
				if rid := strings.TrimSpace(m.RunID); rid != "" && rid != strings.TrimSpace(currentRunID) {
					writeMsg(wsServerMsg{
						Op:        "run_error",
						RequestID: m.RequestID,
						SessionID: wsSid,
						Error:     "unknown run_id for cancel",
					})
				}
				continue
			}
			if parked {
				// A parked run's queue went back as it was finished; the
				// client hears that before it hears the run is over.
				flushRunEvents()
			}
			writeMsg(wsServerMsg{
				Op:        "run_cancelled",
				RequestID: m.RequestID,
				RunID:     target,
				SessionID: wsSid,
				Message:   "cancelled",
			})
			if controlRequest {
				writeMsg(wsServerMsg{
					Op:        event.GatewayControlTypeResponse,
					RequestID: m.RequestID,
					RunID:     target,
					SessionID: wsSid,
					Data: event.NewGatewayControlSuccessResponse(m.RequestID, map[string]any{
						"interrupted": true,
						"run_id":      target,
					}),
				})
			}
			continue
		}
		content := strings.TrimSpace(m.Message.Content)
		attachments := m.Message.Attachments
		mentionImages := m.Message.MentionImages
		if content == "" {
			content = strings.TrimSpace(m.Content)
		}
		// A batch execution's turn is admitted before anything is prepared for
		// it. The engine's table decides whether this conversation takes a turn
		// at all — a finished execution, a running one, a stopped one that was
		// sent text — and a refusal must not leave a run, a prepared
		// attachment or a stored message behind.
		batchSession := false
		var batchInput *turn.BatchTurnInput
		if sid := strings.TrimSpace(m.SessionID); sid != "" {
			if store := s.projectStore(); store != nil {
				if ptype, pErr := store.SessionProjectType(r.Context(), sid); pErr == nil && ptype == state.ProjectTypeBatch {
					batchSession = true
					if name, ok := slashCommandName(content); ok && turn.IsBuiltinName(name) {
						// A batch task runs unattended: no built-in command may
						// switch its mode, clear its history or move it to
						// another conversation. A skill's own command is not a
						// built-in and stays available.
						refusal := turn.BatchRefusal{Code: turn.BatchCodeCommandRefused, Message: "built-in commands are not available in a batch task"}
						writeMsg(wsServerMsg{
							Op:        "turn_withdrawn",
							RequestID: m.RequestID,
							SessionID: sid,
							Error:     refusal.Error(),
							Data:      map[string]any{"code": refusal.Code},
						})
						wsRequestCacheSet(requestCache, m.RequestID, wsServerMsg{
							Op:        "turn_withdrawn",
							RequestID: m.RequestID,
							SessionID: sid,
							Error:     refusal.Error(),
							Data:      map[string]any{"code": refusal.Code},
						}, 2*time.Minute, time.Now())
						continue
					}
					// The turn's own text, before the engine replaces it: a new
					// execution runs on the task's fixed input, a stopped one on
					// the continue prompt, and Send records which it was.
					batchInput = &turn.BatchTurnInput{Text: content, HasAttachments: len(attachments)+len(mentionImages) > 0}
					adm, admErr := turn.AdmitBatchTurn(r.Context(), store, sid, content, batchInput.HasAttachments)
					if admErr != nil {
						code := turn.BatchCodeNoTask
						var refusal *turn.BatchRefusal
						if errors.As(admErr, &refusal) {
							code = refusal.Code
						}
						withdrawn := wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: admErr.Error(), Data: map[string]any{"code": code}}
						writeMsg(withdrawn)
						wsRequestCacheSet(requestCache, m.RequestID, withdrawn, 2*time.Minute, time.Now())
						continue
					}
					content = adm.Input
				}
			}
		}
		if content == "" && len(attachments) == 0 && len(mentionImages) == 0 {
			continue
		}
		originalContent := content
		if rid := strings.TrimSpace(m.RequestID); rid != "" {
			if hit, ok := wsRequestCacheGet(requestCache, rid, time.Now()); ok {
				// This is an idempotent response replay, not a second lifecycle
				// transition. Writing it through writeMsg would mint and persist a
				// fresh canonical event ID for the same logical completion.
				if traceID := loadCurrentTraceID(); hit.TraceID == "" && traceID != "" {
					hit.TraceID = traceID
				}
				writeMu.Lock()
				_ = c.WriteJSON(hit)
				writeMu.Unlock()
				continue
			}
		}
		sid := m.SessionID
		if sid == "" {
			sid = session.NewForSurface("webchat", "")
		}
		// The client learns of the session the moment it is bound and asks for
		// everything session-scoped at once — its approvals, its roster, its
		// workspace — and a slash command may write into it before any turn
		// does (/plan records its mode change in the session's log). So the
		// session is established here, for a minted id and for one the client
		// named alike, and a session another primary agent owns is refused
		// before anything is done in it. A refused message never became a turn
		// in that session, so it is withdrawn back to the composer with the
		// reason — an op that is not recorded in the session's log, which is
		// not this agent's to write, or not there to write to.
		if s.Sessions != nil {
			if err := s.Sessions.Ensure(r.Context(), sid, sid); err != nil {
				reason := err.Error()
				if errors.Is(err, state.ErrSessionNotOwned) {
					reason = "Session belongs to another primary agent"
				}
				writeMsg(wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: reason})
				continue
			}
		}
		// A slash command can publish events of its own while it runs — /compact
		// publishes its whole lifecycle — so the socket listens to the session
		// before the command starts, not after it has finished. A command that
		// switches sessions re-binds below.
		bindRunEvents(sid)
		commandCtx, stopCommand := context.WithCancel(context.Background())
		commandMu.Lock()
		commandCancel = stopCommand
		commandMu.Unlock()
		// A batch execution runs no built-in command (they were refused above),
		// so its turn is only dispatched when the message starts with a slash —
		// that is how a skill's own command is activated. Plain text goes
		// straight to the engine, which is what a task's own words are.
		sc := slashCommandResult{}
		if !batchSession || strings.HasPrefix(content, "/") {
			sc = parseSlashCommandWithOptions(s, sid, "webchat", content, turn.Context{
				DuringRun:      strings.TrimSpace(currentRunID) != "",
				RunID:          strings.TrimSpace(currentRunID),
				CommandContext: commandCtx,
			}, m.Message.Choice)
		}
		commandMu.Lock()
		commandCancel = nil
		commandMu.Unlock()
		stopCommand()
		if sc.SessionSwitched && strings.TrimSpace(sc.SessionID) != "" {
			// The move a command names meets the boundary the message it ran
			// under already met: it happens only into a session this primary
			// agent owns. A refused move never switched, so the turn is
			// withdrawn in the conversation it was submitted to and the socket
			// stays bound where it was — never to a conversation it must not
			// see the events of.
			newSid := strings.TrimSpace(sc.SessionID)
			if s.Sessions != nil {
				if err := s.Sessions.Ensure(r.Context(), newSid, newSid); err != nil {
					reason := err.Error()
					if errors.Is(err, state.ErrSessionNotOwned) {
						reason = "Session belongs to another primary agent"
					}
					writeMsg(wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: reason})
					continue
				}
			}
			sid = newSid
		}
		sessionBoundMsg := wsServerMsg{
			Op:        "session_bound",
			RequestID: m.RequestID,
			SessionID: sid,
		}
		if sc.SessionSwitched {
			sessionBoundMsg.Message = strings.TrimSpace(sc.Reply)
			sessionBoundMsg.Data = map[string]any{
				"session_switched": true,
			}
		}
		writeMsg(sessionBoundMsg)
		bindRunEvents(sid)
		if sid != wsSid && s.Notifier != nil {
			if unsubWS != nil {
				unsubWS()
			}
			wsSid = sid
			unsubWS = s.Notifier.Subscribe(sid, func(evt event.TaskEvent) {
				// Lossless enqueue - see comment at the first Subscribe site.
				notifQ.Push(evt)
			})
			for _, evt := range s.Notifier.Drain(sid) {
				notifQ.Push(evt)
			}
		}
		if sc.Handled && sc.SessionSwitched {
			wsRequestCacheSet(requestCache, m.RequestID, sessionBoundMsg, 2*time.Minute, time.Now())
			continue
		}
		if sc.ModeChanged {
			writeMsg(wsServerMsg{
				Op:        "mode_changed",
				RequestID: m.RequestID,
				SessionID: sid,
				Data: map[string]any{
					"mode":  sc.Mode,
					"phase": sc.Phase,
				},
			})
		}
		rawContentForRetrieval := ""
		// goalObjective is set by /goal so the post-success continuation loop runs
		// toward the objective on the webchat surface, same as the TUI path.
		goalObjective := strings.TrimSpace(sc.GoalObjective)
		skillName := strings.TrimSpace(sc.SkillName)
		skillPath := strings.TrimSpace(sc.SkillPath)
		if skillName == "" && skillPath == "" {
			// A client may name the skill for this turn directly (the workshop
			// does); a slash handoff above still takes precedence.
			if requestedName, requestedPath := strings.TrimSpace(m.Message.SkillName), strings.TrimSpace(m.Message.SkillPath); requestedName != "" || requestedPath != "" {
				resolvedName, resolvedPath, err := s.resolveExplicitSkillSelection(requestedName, requestedPath)
				if err != nil {
					writeMsg(wsServerMsg{Op: "run_error", RequestID: m.RequestID, SessionID: sid, Error: err.Error()})
					return
				}
				skillName, skillPath = resolvedName, resolvedPath
			}
		}
		if sc.ShouldContinueRun {
			rawContentForRetrieval = originalContent
			content = sc.ContinueInput
			if strings.TrimSpace(content) == "" {
				content = originalContent
			}
		} else if sc.Handled {
			// Slash replies are UI output only (R-model): never appended to the
			// transcript, never sent to the model, no run lifecycle. One dedicated
			// slash_reply message; the client renders it as a system notice card,
			// and a page refresh drops it with the session.
			flushRunEvents()
			reply := wsServerMsg{
				Op:        "slash_reply",
				RequestID: m.RequestID,
				SessionID: sid,
				Text:      sc.Reply,
			}
			if sc.Picker != nil {
				reply.Data = map[string]any{"picker": sc.Picker}
			}
			writeMsg(reply)
			continue
		}
		// A turn belongs to a conversation, and every conversation runs on its
		// project's runner (R1). Resolve that runner before the run row exists:
		// a conversation whose project directory is gone, or which belongs to no
		// project, has no runner to start on, and the refusal must not leave a
		// run behind for a turn that never ran.
		turnRunner, turnRunnerErr := s.runnerForTurn(r.Context(), sid)
		if turnRunnerErr != nil {
			code, message := gatewayTurnRunnerError(turnRunnerErr)
			refusal := wsServerMsg{
				Op:        "run_error",
				RequestID: m.RequestID,
				SessionID: sid,
				Message:   code,
				Error:     message,
				Data:      map[string]any{"code": code},
			}
			writeMsg(refusal)
			wsRequestCacheSet(requestCache, m.RequestID, refusal, 2*time.Minute, time.Now())
			continue
		}
		// The same gate the terminal applies (run.ImageTurnRefusal), judged on
		// this conversation's own runner and model: a text-only model refuses a
		// turn whose request would carry an image, attached now or already in
		// the conversation. The message is still kept; only the request is
		// withheld.
		imageRefusal := run.ImageTurnRefusal(r.Context(), turnRunner, sid, s.webMessageAttachesImage(r.Context(), attachments, mentionImages))
		runStart := time.Now()
		currentTraceID.Store("trace-" + strconv.FormatInt(time.Now().UnixNano(), 10))
		// A client that stops while the conversation is being compacted for
		// its turn — before the turn has started — withdraws the turn, as Esc
		// does in the terminal: the compaction stops with it, its checkpoint
		// is never written, and the message is neither recorded nor answered.
		// The stop is the client's cancel_command, or the client leaving.
		preflightCtx, stopPreflight := context.WithCancel(r.Context())
		commandMu.Lock()
		commandCancel = stopPreflight
		commandMu.Unlock()
		go func() {
			select {
			case <-clientGone:
				stopPreflight()
			case <-preflightCtx.Done():
			}
		}()
		var cerr error
		if imageRefusal == nil {
			// A refused message sends no request, so there is nothing to make
			// room for; the next turn compacts as usual.
			cerr = s.autoCompactBeforeUserAppend(preflightCtx, sid, "webchat", content, rawContentForRetrieval)
		}
		withdrawn := preflightCtx.Err() != nil
		commandMu.Lock()
		commandCancel = nil
		commandMu.Unlock()
		stopPreflight()
		if cerr != nil {
			slog.Debug("gateway auto compact skipped", "session", sid, "err", cerr)
		}
		select {
		case <-clientGone:
			continue
		default:
		}
		if withdrawn {
			// The compaction's cancelled event reaches the client before the
			// reply that ends its send.
			flushRunEvents()
			writeMsg(wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid})
			continue
		}
		if s.Sessions != nil {
			transcriptPath, terr := hook.WriteSessionTranscriptArtifact(s.stateRoot(), s.Sessions, sid)
			if terr != nil {
				writeMsg(wsServerMsg{
					Op:        "run_completed",
					RequestID: m.RequestID,
					SessionID: sid,
					Message:   terr.Error(),
				})
				continue
			}
			rt := &hook.Runtime{
				Home:          s.Home,
				WorkspaceRoot: s.stateRoot(),
				Cfg:           s.liveCfg(), // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
				Sess:          s.Sessions,
				NewPromptRunner: func(label string) (hook.PromptRun, error) {
					fac := run.Factory{
						Home:          s.Home,
						AgentName:     s.Runner.AgentName,
						WorkspaceRoot: s.Runner.StateRoot(),
						ProjectRoot:   s.Runner.ProjectRoot,
						MemoryStore:   s.MemoryStore,
						AppCfg:        s.liveCfg(), // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
					}
					rr := fac.NewIsolatedRunner(label)
					if rr == nil {
						return nil, fmt.Errorf("nil isolated runner")
					}
					if err := rr.Load(); err != nil {
						return nil, err
					}
					return func(ctx context.Context, input string) (string, error) {
						return run.RunText(rr, ctx, input)
					}, nil
				},
				RunAgentHook: s.Runner.RunAgentHook,
				SessionID:    llm.AgentSessionIDFromContext,
				ToolUseID:    tool.ToolUseIDFromContext,
			}
			hookOut, herr := rt.ExecuteUserPromptSubmit(r.Context(), hook.UserPromptSubmitInput{
				BaseInput: hook.BaseInput{
					HookEventName:  hook.EventUserPromptSubmit,
					SessionID:      sid,
					TranscriptPath: transcriptPath,
					Cwd:            s.Home,
					PermissionMode: "on-request",
				},
				Prompt: content,
			})
			if herr != nil {
				writeMsg(wsServerMsg{
					Op:        "run_completed",
					RequestID: m.RequestID,
					SessionID: sid,
					Message:   herr.Error(),
				})
				continue
			}
			content = hook.AppendAdditionalContext(content, hookOut.AdditionalContext)
			if hookOut.Blocked {
				msg := strings.TrimSpace(hookOut.StopReason)
				if msg == "" {
					msg = strings.TrimSpace(hookOut.SystemMessage)
				}
				if msg == "" {
					msg = "Operation stopped by hook"
				}
				writeMsg(wsServerMsg{
					Op:        "run_completed",
					RequestID: m.RequestID,
					SessionID: sid,
					Message:   msg,
				})
				continue
			}
		}
		// The session was established (or refused) when the message arrived; a
		// slash command that switched it created or checked the one it switched
		// to. The user row is written further down, once the run it belongs to
		// exists.
		// What the message attaches is made available before its turn exists:
		// a file that cannot be never leaves the turn half-sent. The message
		// goes back to the composer whole, with the error that stopped it.
		turnInput, attachErr := s.prepareWebTurnInput(r.Context(), sid, content, attachments, mentionImages)
		if attachErr != nil {
			writeMsg(wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: attachErr.Error()})
			continue
		}
		if imageRefusal != nil {
			// A refused message is kept without a run, so the run row's busy
			// check never sees it: a session another surface is running refuses
			// it the way it refuses any message, back to the composer.
			if s.RunRT != nil {
				if busy := s.RunRT.SessionBusy(r.Context(), sid); busy != nil {
					withdrawn := wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: busy.Error()}
					if code := state.SessionBusyCode(busy); code != "" {
						withdrawn.Data = map[string]any{"code": code}
					}
					writeMsg(withdrawn)
					continue
				}
			}
			if s.Sessions != nil {
				if _, err := turn.PersistUserTurn(r.Context(), s.Sessions, turn.UserTurn{
					SessionID:  sid,
					ModelInput: turnInput.text,
					RawInput:   firstNonBlank(rawContentForRetrieval, turnInput.display),
					PartsJSON:  turnInput.partsJSON,
				}); err != nil {
					writeMsg(wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: err.Error()})
					continue
				}
			}
			refused := wsServerMsg{Op: "turn_refused", RequestID: m.RequestID, SessionID: sid, Error: imageRefusal.Error()}
			var detail *run.ImageInputRefusedError
			if errors.As(imageRefusal, &detail) {
				// Two facts, two codes: the catalog says the model cannot take
				// images, or this conversation already paid for that model
				// refusing one. The page says whichever it was, in the viewer's
				// language, and both point at /model.
				data := map[string]any{
					"code":     detail.Code(),
					"provider": detail.Provider,
					"model":    detail.Model,
				}
				if name := llm.ListingDisplayName(detail.Provider, detail.Model); name != "" {
					data["model_name"] = name
				}
				if reason := strings.TrimSpace(detail.Reason); reason != "" {
					data["reason"] = reason
				}
				refused.Data = data
			}
			writeMsg(refused)
			wsRequestCacheSet(requestCache, m.RequestID, refused, 2*time.Minute, time.Now())
			continue
		}
		// With a run store the turn is its run row, and a run that could not be
		// recorded is a turn that did not start: an invented id would name a
		// run the store does not hold, and every event and transcript row
		// written under it would be refused, silently. The message goes back to
		// the composer whole, with the store's error. Without a store the turn
		// is tracked in memory only, under an id of its own.
		runID := "ws-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if s.RunRT != nil {
			rr, err := s.RunRT.CreateRun(r.Context(), sid, content)
			if err != nil {
				// A session-busy refusal carries its stable code beside the
				// sentence, so the page can say it in the viewer's own language
				// instead of the store's English.
				withdrawn := wsServerMsg{Op: "turn_withdrawn", RequestID: m.RequestID, SessionID: sid, Error: err.Error()}
				if code := state.SessionBusyCode(err); code != "" {
					withdrawn.Data = map[string]any{"code": code}
				}
				writeMsg(withdrawn)
				continue
			}
			runID = rr.ID
		}
		s.runStartedAt.Store(runID, runStart)
		currentRunID = runID
		runCtx, cancelCause := context.WithCancelCause(context.Background())
		cancelFn := context.CancelFunc(func() { cancelCause(context.Canceled) })
		s.runController().Track(runID, sid, cancelFn, s.sessionTenantAgentID(r.Context(), sid))
		turnInputRT := (*run.TurnInputRuntime)(nil)
		if q, _, ok := s.runController().Queue(runID); ok {
			s.watchRunQueue(q, runID, sid)
			turnInputRT = q.Runtime()
		}
		writeMsg(wsServerMsg{
			Op:        "run_started",
			RequestID: m.RequestID,
			RunID:     runID,
			SessionID: sid,
		})
		if msg, data, ok := s.runtimeDangerWarning(); ok {
			writeMsg(wsServerMsg{
				Op:        "run_warning",
				RequestID: m.RequestID,
				RunID:     runID,
				SessionID: sid,
				Message:   msg,
				Data:      data,
			})
		}
		modeState, _ := state.Get(s.stateRoot(), sid)
		if modeState.Mode == "" {
			modeState.Mode = state.ModeAgent
		}
		writeMsg(wsServerMsg{
			Op:        "mode_changed",
			RequestID: m.RequestID,
			RunID:     runID,
			SessionID: sid,
			Data: map[string]any{
				"mode":  string(modeState.Mode),
				"phase": modeState.Phase,
			},
		})
		wsRequestCacheSet(requestCache, m.RequestID, wsServerMsg{
			Op:        "run_started",
			RequestID: m.RequestID,
			RunID:     runID,
			SessionID: sid,
		}, 2*time.Minute, time.Now())
		input := turnInput.text
		// Same rule as the terminal: the row's content is display-only and
		// carries what the user typed, while PartsJSON carries what the model
		// is sent. The model is sent exactly what the row replays as, so this
		// request and every later one carry the same message.
		inputParts := run.UserInputParts(r.Context(), turnRunner.FileResolver, turnInput.partsJSON, nativeMediaFor(r.Context(), turnRunner, sid))
		if s.Sessions != nil {
			turn.PersistUserTurn(r.Context(), s.Sessions, turn.UserTurn{
				SessionID:  sid,
				RunID:      runID,
				ModelInput: input,
				RawInput:   firstNonBlank(rawContentForRetrieval, turnInput.display),
				PartsJSON:  turnInput.partsJSON,
			})
		}
		hc := hook.HookContext{SessionID: sid, Channel: "webchat", Trigger: "user", RawInput: rawContentForRetrieval}
		agCtx := llm.WithAgentSessionID(runCtx, sid)
		agCtx = tool.WithConversationSessionID(agCtx, sid)
		agCtx = tool.WithRunID(agCtx, runID)
		agCtx = run.WithExplicitSkillSelection(agCtx, skillName, skillPath)
		// Inject PartialSessionCapture so a cancelled webchat run can persist
		// already-completed tool calls/results to the transcript DB.
		gatewayPartialCapture := run.NewPartialSessionCapture()
		agCtx = run.WithPartialSessionCapture(agCtx, gatewayPartialCapture)
		var streamed bool
		streamPartial := &turn.StreamPartial{}
		agCtx = s.withAnswerStream(agCtx, runID, sid, &streamed, streamPartial)
		if turnInputRT != nil {
			agCtx = run.WithTurnInputRuntime(agCtx, turnInputRT)
		}
		if tools := s.Env.Tools(); tools != nil {
			// One wiring for mode + allowed plan path, shared with every other
			// turn. Re-deriving it here is how this path came to allow writes to
			// <stateRoot>/plans while the plan-mode reminder pointed the model at
			// <stateRoot>/plans/<project>, so every plan write was rejected.
			agCtx = process.AgentContextForProject(agCtx, s.stateRoot(), sid, s.sessionProjectKey(agCtx, sid), s.sessionProjectRoot(agCtx, sid))
		}
		if s.RunRT != nil && s.Runner != nil {
			if err := s.Runner.Load(); err == nil {
				if tools := s.Env.Tools(); tools != nil {
					// A subagent this turn dispatches gets its approvals put to
					// this websocket's user the same way, so a fanout child's
					// gate pauses that child instead of failing its task.
					agCtx = tool.WithSubagentApprovalHook(agCtx, func(approvalCtx context.Context, rae *tool.RequiresActionError) (context.Context, error) {
						return s.promptGatewaySubagentApproval(approvalCtx, rae, m.RequestID, sid, writeMsg)
					})
					// The primary agent's own gates are put to this websocket the same
					// way, answered where the call is while the turn keeps running
					// (plan 127).
					agCtx = tool.WithInlineApprovalHook(agCtx, func(approvalCtx context.Context, rae *tool.RequiresActionError) (context.Context, error) {
						return s.promptGatewayInlineApproval(approvalCtx, rae, m.RequestID, sid, writeMsg)
					})
					agCtx = tool.WithStepHook(agCtx, func(stepCtx context.Context, evt tool.StepEvent) {
						rid := tool.RunIDFromContext(stepCtx)
						if rid == "" {
							return
						}
						if strings.TrimSpace(tool.HookAgentIDFromContext(stepCtx)) != "" {
							if canonical, ok := tool.RunEventFromStep(stepCtx, sid, rid, "webchat", evt); ok {
								_ = s.RunEvents().Publish(stepCtx, canonical)
								return
							}
						}
						// An explicit skill step has no transcript tool row, so the
						// ordinary step message below would be lost on reload.
						// Publishing the canonical event persists it to the session
						// event log and delivers the same card live to every
						// subscriber of this session.
						if strings.EqualFold(strings.TrimSpace(evt.Category), "skill") {
							if canonical, ok := tool.RunEventFromStep(stepCtx, sid, rid, "webchat", evt); ok {
								_ = s.RunEvents().Publish(stepCtx, canonical)
								return
							}
						}
						stepID := evt.StepID
						if stepID == "" {
							stepID = fmt.Sprintf("%s:%d", evt.ToolName, time.Now().UnixNano())
						}
						if evt.Kind == event.RunEventPlanUpdated && evt.PlanUpdate != nil {
							s.publishGatewayPlanStep(stepCtx, sid, rid, evt)
							return
						}
						if !tool.ToolStepUserVisible(evt) {
							return
						}
						if evt.Kind == event.RunEventToolStarted {
							if tool.ToolStepRendersAsPlan(evt) {
								return
							}
							meta := tool.EnrichToolMeta(stepCtx, tool.BuildToolMeta(evt))
							writeMsg(wsServerMsg{
								Op:        "step",
								RequestID: m.RequestID,
								RunID:     rid,
								SessionID: sid,
								Data:      withCardFacts(gatewayToolStartedStepData(stepID, fmt.Sprintf("tool %s", evt.ToolName), evt.ToolName, evt.Input, meta), tool.CardFactsJSON(evt)),
							})
							return
						}
						if evt.Kind == event.RunEventToolCompleted {
							if tool.ToolStepRendersAsPlan(evt) {
								return
							}
							if s.NotificationHook != nil {
								if in, ok := s.toolStepHookInput(sid, rid, evt); ok {
									_ = s.NotificationHook.Notify(stepCtx, in)
								}
							}
							meta := tool.EnrichToolMeta(stepCtx, tool.BuildToolMeta(evt))
							writeMsg(wsServerMsg{
								Op:        "step",
								RequestID: m.RequestID,
								RunID:     rid,
								SessionID: sid,
								Data: withCardFacts(gatewayToolCompletedStepData(
									stepID,
									fmt.Sprintf("tool %s", evt.ToolName),
									evt.ToolName,
									evt.Output,
									evt.Error,
									evt.ActionID,
									evt.ActionKind,
									meta,
								), tool.CardFactsJSON(evt)),
							})
							return
						}
					})
				}
			}
		}
		var res *agent.Result
		var agentErr error
		if s.RunRT != nil {
			// P5-12: the websocket turn goes through the canonical turn path.
			// The run already exists (this handler created and tracked it), so
			// ExistingRunID names it and AgentContextIsRunContext tells the
			// executor to use agCtx as-is rather than wrapping it -- wrapping
			// would register a second cancel and orphan the one the controller
			// tracks. Supplying ExistingRunID also leaves the finished
			// transition to this handler, which finalises its queued input
			// first.
			outcome, err := s.Core.Submit(agCtx, turn.TurnRequest{
				SessionID:                sid,
				Origin:                   turn.Origin{Surface: turn.SurfaceWebChat, ChannelID: "webchat"},
				UserText:                 input,
				RawInput:                 rawContentForRetrieval,
				Parts:                    inputParts,
				GoalObjective:            goalObjective,
				SkillName:                skillName,
				SkillPath:                skillPath,
				Skills:                   sc.Skills,
				ExistingRunID:            runID,
				BatchInput:               batchInput,
				AgentContextIsRunContext: true,
				// The turn's first token reaches this socket as a legacy op —
				// live state that never enters the session log
				// (canonicalRunEventsFromWS drops an op it does not know) — so
				// the running status line can name the wait before the run ends.
				OnFirstToken: func(rid string, wait time.Duration) {
					writeMsg(wsServerMsg{
						Op:        "first_token",
						RequestID: m.RequestID,
						RunID:     rid,
						SessionID: sid,
						Data:      map[string]any{"first_token_ms": wait.Milliseconds()},
					})
				},
			}, nil)
			res = outcome.Result
			agentErr = err
			if outcome.Status == turn.TurnWaitingApproval && outcome.Resume != nil {
				agentErr = &tool.RequiresActionError{
					RunID:           outcome.RunID,
					ActionID:        outcome.Resume.ActionID,
					ToolName:        outcome.Resume.ToolName,
					SessionSnapshot: outcome.Resume.SessionSnapshot,
				}
			}
		} else {
			res, _, agentErr = run.RunPipeline(agCtx, turnRunner, s.Hooks, hc, input, inputParts)
		}
		runFinishedAt := time.Now()
		runElapsed := runFinishedAt.Sub(runStart)
		if runElapsed < 0 {
			runElapsed = 0
		}
		if agentErr != nil {
			var rae *tool.RequiresActionError
			if errors.As(agentErr, &rae) {
				stepID := fmt.Sprintf("tool:%s", rae.ToolName)
				desc := fmt.Sprintf("tool %s requires approval", rae.ToolName)
				gateStep := tool.StepEvent{
					Kind:       tool.StepKindToolCompleted,
					ToolName:   rae.ToolName,
					Input:      anyMap(rae.ToolInput),
					Output:     map[string]any{"requires_action": true},
					ActionID:   rae.ActionID,
					ActionKind: rae.ActionKind,
				}
				meta := tool.BuildToolMeta(gateStep)
				approvalData := approvalWSData(s.sessionPermissions(r.Context(), sid), sid, rae.ActionID, rae.ActionKind, rae.ToolName, rae.ToolInput)
				approvalData = withApprovalToolStepID(approvalData, rae)
				writeMsg(wsServerMsg{
					Op:        "step",
					RequestID: m.RequestID,
					RunID:     runID,
					SessionID: sid,
					Data: withCardFacts(gatewayToolCompletedStepData(
						stepID,
						desc,
						rae.ToolName,
						map[string]any{
							"requires_action": map[string]any{
								"id":   rae.ActionID,
								"kind": rae.ActionKind,
							},
						},
						rae.Error(),
						rae.ActionID,
						rae.ActionKind,
						meta,
					), tool.CardFactsJSON(gateStep)),
				})
				if s.RunRT != nil {
					if s.Sessions != nil && len(rae.SessionSnapshot) > 0 {
						// The gate below still opens: the approval is recorded
						// whether or not this snapshot could be stored. What
						// silence would hide is that the conversation stopped
						// persisting, and every later save fails the same way.
						if err := s.Sessions.AppendMessageSequenceForRun(
							agCtx,
							sid,
							runID,
							rae.SessionSnapshot,
							"",
							"",
						); err != nil {
							slog.Error("persist the approval gate's message snapshot", "session_id", sid, "run_id", runID, "err", err)
						}
					}
					inb, _ := json.Marshal(rae.ToolInput)
					_ = s.RunRT.SetWaitingAction(agCtx, runID, state.Wait{
						RunID:           runID,
						ActionID:        rae.ActionID,
						ToolName:        rae.ToolName,
						ToolInputJSON:   string(inb),
						SessionSnapshot: append([]llm.Message(nil), rae.SessionSnapshot...),
						AgentID:         rae.AgentID,
						SubagentType:    rae.SubagentType,
						// rae.RunID is the subagent's own run when this gate
						// was raised inside one (run.Run tags it before the
						// error ever reaches here); persisting it is what lets
						// a resume reconstructed after a restart find the
						// subagent's WorkerSessionID again instead of
						// silently continuing under the top-level session.
						SubagentRunID: strings.TrimSpace(rae.RunID),
					})
				}
				// From here the run is parked: whatever it does next, after the
				// decision, reaches the client only as events. Everything this
				// handler mirrored so far reaches it first, so the client can
				// stop setting the mirror aside once it hears the run parked.
				flushRunEvents()
				writeMsg(wsServerMsg{
					Op:        "requires_action",
					RequestID: m.RequestID,
					RunID:     runID,
					SessionID: sid,
					Data:      approvalData,
					Message:   "Awaiting approval or authorization to continue",
				})
				s.runController().WaitApproval(runID)
				continue
			}
			// A refusal without words ends the turn exactly where the user
			// stopped it (plans 129/127): the refusal results are already
			// written, so this is a cancel's finish, not an error's.
			if errors.Is(agentErr, context.Canceled) || errors.Is(agentErr, run.ErrTurnStoppedByRejection) {
				// Persist already-completed tool calls/results so the
				// transcript DB stays consistent with what the webchat user
				// saw during the run. Without this, the next round and
				// /resume replay lose all messages from the cancelled turn.
				s.persistCancelledGatewayTurn(sid, runID, turn.RunEnd{StartedAt: runStart, FinishedAt: runFinishedAt, Worked: runElapsed}, gatewayPartialCapture, streamPartial)
				if s.RunRT != nil {
					_ = s.RunRT.CancelRunningDescendants(agCtx, runID)
				}
				s.finishRun(context.Background(), sid, runID, state.RunStatusCancelled)
				flushRunEvents()
				writeMsg(wsServerMsg{
					Op:        "run_cancelled",
					RequestID: m.RequestID,
					RunID:     runID,
					SessionID: sid,
					Message:   "cancelled",
				})
				continue
			}
			// Persist already-completed tool calls/results so the transcript
			// DB stays consistent with what the webchat user saw during the
			// run. Without this, a transient LLM error (429, network, etc.)
			// drops every message the assistant produced in this turn.
			s.persistCancelledGatewayTurn(sid, runID, turn.RunEnd{StartedAt: runStart, FinishedAt: runFinishedAt, Worked: runElapsed}, gatewayPartialCapture, streamPartial)
			// An explicit skill load that failed already delivered its Skill
			// failure card through the step hook; a run_error bubble would repeat
			// the same news twice.
			var skillLoadErr *run.ExplicitSkillLoadError
			if errors.As(agentErr, &skillLoadErr) {
				slog.Error("gateway skill load failed", "run_id", runID, "session_id", sid, "skill", skillLoadErr.SkillName, "err", agentErr)
				if s.RunRT != nil {
					_ = s.RunRT.FailRunningDescendants(agCtx, runID)
				}
				s.finishRun(context.Background(), sid, runID, state.RunStatusFailed)
				continue
			}
			// The webchat shows what the gateway sends, live and on replay, so
			// the provider failure is described here rather than dumped as the
			// transport error it arrived as. The raw error stays in the log.
			slog.Error("gateway turn failed", "run_id", runID, "session_id", sid, "err", agentErr)
			agentErrText := llm.ExplainError(agentErr)
			agentErrDetail := newTurnErrorDetail(agentErr)
			// Data is an interface: assigning a nil *TurnErrorDetail to it would
			// still serialize a "data": null the clients have to step over.
			var agentErrData any
			if agentErrDetail != nil {
				agentErrData = agentErrDetail
			}
			if s.RunRT != nil {
				_ = s.RunRT.FailRunningDescendants(agCtx, runID)
			}
			s.finishRun(context.Background(), sid, runID, state.RunStatusFailed)
			flushRunEvents()
			writeMsg(wsServerMsg{
				Op:        "run_error",
				RequestID: m.RequestID,
				RunID:     runID,
				SessionID: sid,
				Error:     agentErrText,
				Data:      agentErrData,
			})
			wsRequestCacheSet(requestCache, m.RequestID, wsServerMsg{
				Op:        "run_error",
				RequestID: m.RequestID,
				RunID:     runID,
				SessionID: sid,
				Error:     agentErrText,
				Data:      agentErrData,
			}, 2*time.Minute, time.Now())
			continue
		}
		out := ""
		if res != nil {
			out = res.TextContent()
		}
		s.finishSuccessfulTurn(r.Context(), gatewayPostTurnOptions{
			SessionID:       sid,
			ChannelID:       "webchat",
			RunID:           runID,
			AssistantText:   out,
			RunStartedAt:    runStart,
			RunFinishedAt:   runFinishedAt,
			WorkedMs:        runElapsed.Milliseconds(),
			AssistantResult: res,
			AppendAssistant: true,
		})
		if out != "" && !streamed {
			// An answer that was not streamed — the provider sent it whole, or
			// the output guardrail had to see it whole — reaches the page once,
			// as the event its stream would have been.
			_ = s.RunEvents().Publish(context.Background(), event.NewRunEvent("", runID, sid, event.RunEventAssistantDelta,
				event.AssistantDeltaPayload{Text: out, FirstDeltaMS: time.Since(runStart).Milliseconds()}, time.Now()))
		}
		msg := wsServerMsg{
			Op:        "run_completed",
			RequestID: m.RequestID,
			RunID:     runID,
			SessionID: sid,
			Text:      out,
			Data: map[string]any{
				"elapsed_ms": runElapsed.Milliseconds(),
			},
		}
		// What the run never took goes back before anything reports its end.
		s.finishRun(context.Background(), sid, runID, state.RunStatusDone)
		flushRunEvents()
		writeMsg(msg)
		wsRequestCacheSet(requestCache, m.RequestID, msg, 2*time.Minute, time.Now())
	}
}

// slashCommandResult is a slash command's outcome as the engine reports it.
type slashCommandResult = turn.Result

// slashCommandName is the command a message starts with, when it starts with
// one. It mirrors the engine's own parse (one leading "/", then fields) so the
// gateway's batch refusal names exactly the command the engine would have run.
func slashCommandName(content string) (string, bool) {
	line := strings.TrimSpace(content)
	if !strings.HasPrefix(line, "/") {
		return "", false
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return "", false
	}
	name := strings.TrimPrefix(strings.ToLower(toks[0]), "/")
	if name == "" {
		return "", false
	}
	return name, true
}

func parseSlashCommand(s *Server, sessionID, channel, content string) slashCommandResult {
	return parseSlashCommandWithOptions(s, sessionID, channel, content, turn.Context{}, nil)
}

// parseSlashCommandWithOptions runs a slash command — or, when choice is set,
// applies a choice made in the picker a command offered — through the engine.
func parseSlashCommandWithOptions(s *Server, sessionID, channel, content string, opts turn.Context, choice *turn.SlashChoice) slashCommandResult {
	if s == nil {
		return slashCommandResult{}
	}
	channel = strings.TrimSpace(channel)
	execCtx := turn.Context{
		Home:             s.Home,
		StateRoot:        s.stateRoot(),
		SessionID:        sessionID,
		Channel:          channel,
		SessionSource:    memory.SessionSourceWebchat,
		RunID:            opts.RunID,
		DuringRun:        opts.DuringRun,
		SideConversation: opts.SideConversation,
		CommandContext:   opts.CommandContext,
		Sessions:         s.Sessions,
		Compact:          s,
		Clear:            s,
		ContextDebug:     s,
		Status:           s,
		Permissions:      s,
		MCP:              s,
		LSP:              s,
		Sandbox:          s,
		Model:            s,
		Agent:            s,
		Memories:         s,
		SideQuestion:     s,
	}
	if opts.SessionSource != "" {
		execCtx.SessionSource = opts.SessionSource
	}
	if opts.SessionSource == "" {
		fields := strings.Fields(content)
		if len(fields) > 0 && strings.EqualFold(fields[0], "/btw") {
			sourceCtx := opts.CommandContext
			if sourceCtx == nil {
				sourceCtx = context.Background()
			}
			source, sourceErr := s.sessionSource(sourceCtx, sessionID)
			if sourceErr != nil && !errors.Is(sourceErr, sql.ErrNoRows) {
				return slashCommandResult{Handled: true, Reply: "Could not read the conversation type: " + sourceErr.Error()}
			}
			if sourceErr == nil && strings.TrimSpace(source) != "" {
				execCtx.SessionSource = source
			}
		}
	}
	surface, err := slashExecutionSurfaceForChannel(channel)
	if err != nil {
		if !isChannelAdapterSlashChannel(channel) {
			return slashCommandResult{Handled: true, Reply: err.Error()}
		}
		return turn.ExecuteDynamicOnly(execCtx, content)
	}
	execCtx.Surface = surface
	if choice != nil {
		return turn.Choose(execCtx, *choice)
	}
	if s.Core != nil {
		return s.Core.ExecuteSlashCommand(execCtx, content)
	}
	return turn.ExecuteSlashCommand(execCtx, content)
}

func isChannelAdapterSlashChannel(channel string) bool {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "telegram",
		"discord",
		"slack",
		"whatsapp",
		"signal",
		"mattermost",
		"matrix",
		"homeassistant",
		"email",
		"sms",
		"webhook",
		"bluebubbles",
		"wecom",
		"wecom_callback",
		"weixin",
		"feishu",
		"dingtalk",
		"qq",
		"httpbridge",
		"wsbridge":
		return true
	default:
		return false
	}
}

func slashExecutionSurfaceForChannel(channel string) (turn.Surface, error) {
	channel = strings.TrimSpace(channel)
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "webchat":
		return turn.SurfaceWebChat, nil
	case "tui":
		return turn.SurfaceTUI, nil
	default:
		return "", fmt.Errorf("unsupported slash channel %q", channel)
	}
}

func slashDiscoverySurfaceForChannel(channel string) (turn.Surface, error) {
	channel = strings.TrimSpace(channel)
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "webchat":
		return turn.SurfaceWebChat, nil
	case "tui":
		return turn.SurfaceTUI, nil
	default:
		return "", fmt.Errorf("slash discovery is not available for channel %q", channel)
	}
}

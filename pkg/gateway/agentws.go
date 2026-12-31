package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/gateway/agentws"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// agentWS returns the lazily assembled external agent WS endpoint.
func (s *Server) agentWS() *agentws.Handler {
	if s == nil {
		return nil
	}
	s.agentWSOnce.Do(func() {
		s.agentWSHandler = &agentws.Handler{
			Config: s.liveCfg,
			Home:   s.Home,
			Deps:   s.agentWSDeps(),
		}
	})
	return s.agentWSHandler
}

// agentWSDeps wires the gateway's internal seams into the agentws package.
func (s *Server) agentWSDeps() agentws.Deps {
	return agentws.Deps{
		Env:   s.Env,
		RunRT: s.runRTForAgentWS(),
		SyncConfig: func(ctx context.Context) error {
			if s.Env != nil {
				return s.Env.SyncConfigFromDB(ctx)
			}
			return nil
		},
		AgentExists: func(agentID string) bool {
			home := s.Home
			if home == "" && s.Env != nil {
				home = s.Env.Root
			}
			resolver, err := appcfg.NewResolver(home, s.liveCfg())
			if err != nil {
				return false
			}
			for _, item := range resolver.All() {
				if item.ID == agentID {
					return true
				}
			}
			return false
		},
		SessionAgentID: func(ctx context.Context, sid string) (string, error) {
			if s.Env != nil {
				return s.Env.SessionAgentID(ctx, sid)
			}
			if s.Sessions != nil {
				return s.Sessions.SessionAgentID(ctx, sid)
			}
			return "", nil
		},
		SessionStore: func(agentID string) *state.SessionStore {
			if s.Env != nil {
				return s.Env.Tenant(agentID).SessionStore
			}
			return s.Sessions
		},
		TenantWorkspace: func(agentID string) string {
			if s.Env == nil {
				return ""
			}
			// Resolve workspace path from config without building a base
			// runner (fs ops and pre-sync dir creation need no runner Load).
			if resolver, err := appcfg.NewResolver(s.Env.Root, s.liveCfg()); err == nil {
				for _, item := range resolver.All() {
					if item.ID == agentID {
						_ = appcfg.EnsurePrimaryAgentDirs(item)
						return item.WorkspaceRoot
					}
				}
			}
			t := s.Env.Tenant(agentID)
			_ = appcfg.EnsurePrimaryAgentDirs(t.Summary)
			return t.Summary.WorkspaceRoot
		},
		TenantRunner: func(ctx context.Context, sessionID string) *run.Runner {
			return s.runnerFor(ctx, sessionID)
		},
		CoreForTenant: func(agentID string) *turn.Service {
			return s.agentWSCoreForTenant(agentID)
		},
		SettleRun: func(ctx context.Context, sessionID, runID string, status state.RunStatus) {
			s.finishRun(ctx, sessionID, runID, status)
		},
		PublishRunEvent: func(ctx context.Context, evt event.RunEvent) error {
			return s.RunEvents().Publish(ctx, evt)
		},
		SubscribeSessionEvents: func(sessionID string, deliver func(event.RunEvent)) (func(), bool) {
			bus := s.RunEvents()
			if bus == nil || deliver == nil {
				return nil, false
			}
			sub := bus.Subscribe(deliver)
			sub.Bind(sessionID)
			return sub.Close, sub != nil
		},
		CancelLocalRun: func(ctx context.Context, sessionID, runID string) bool {
			invoked, _ := s.cancelRun(ctx, sessionID, runID)
			return invoked
		},
		UpdateAgentsSection: func(ctx context.Context, fn func(*appcfg.AgentsSection) error) error {
			store, err := s.Env.ConfigStore()
			if err != nil {
				return err
			}
			return store.UpdateSection(ctx, "agents", func(cur json.RawMessage) (json.RawMessage, error) {
				var ag appcfg.AgentsSection
				if len(cur) > 0 {
					if uerr := json.Unmarshal(cur, &ag); uerr != nil {
						return nil, uerr
					}
				}
				if err := fn(&ag); err != nil {
					return nil, err
				}
				return json.Marshal(ag)
			})
		},
		AgentsChanged: func(ctx context.Context, agentID string) {
			if s.Env != nil {
				if err := s.Env.SyncConfigFromDB(ctx); err == nil {
					s.Env.RefreshTenantsForAgentsChange(agentID)
				}
			}
		},
		WithTurnStreamSink: func(ctx context.Context, runID, sessionID string, onFirstToken func()) context.Context {
			var streamed bool
			sink := run.EventStreamSink(context.WithoutCancel(ctx), s.RunEvents(), runID, sessionID, "", &streamed, onFirstToken)
			return llm.WithStreamSink(ctx, sink)
		},
		WithTurnStepHook: func(ctx context.Context, runID, sessionID string) context.Context {
			return tool.WithStepHook(ctx, func(stepCtx context.Context, evt tool.StepEvent) {
				rid := tool.RunIDFromContext(stepCtx)
				if strings.TrimSpace(rid) == "" {
					rid = runID
				}
				if canonical, ok := tool.RunEventFromStep(stepCtx, sessionID, rid, "agentws", evt); ok {
					_ = s.RunEvents().Publish(stepCtx, canonical)
				}
			})
		},
		ListModels: func(ctx context.Context) ([]turn.ModelRecord, error) {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			var listing turn.ModelCatalogListing
			if s.Core != nil {
				listing = s.Core.ListModelCatalogLive(cctx, turn.ModelCatalogQuery{})
			} else {
				listing = turn.ListModelCatalogLive(cctx, nil, turn.ModelCatalogQuery{})
			}
			if listing.Records == nil {
				listing.Records = []turn.ModelRecord{}
			}
			return listing.Records, nil
		},
		CompactLocalSession: func(ctx context.Context, sessionID string) (bool, string, error) {
			return s.compactSessionLocal(ctx, sessionID)
		},
		ForwardInternalOp: func(ctx context.Context, runID, sessionID, op string, body any) (bool, int, []byte, error) {
			raw, err := json.Marshal(body)
			if err != nil {
				return false, 0, nil, err
			}
			return s.ForwardAgentWSInternalRunOp(ctx, runID, sessionID, op, raw)
		},
	}
}

func (s *Server) runRTForAgentWS() *state.RunStore {
	if s.RunRT != nil {
		return s.RunRT
	}
	if s.Env != nil && s.Env.Deps != nil {
		return s.Env.Deps.RunRT
	}
	return nil
}

// agentWSCoreForTenant builds a turn.Service bound to the given tenant's
// immutable SessionStore and per-tenant run executor, sharing the process's
// foreground lock so concurrent tenants do not write through the active
// tenant's fixed store pointers.
func (s *Server) agentWSCoreForTenant(agentID string) *turn.Service {
	if s.Env == nil || s.Env.Deps == nil || (s.Env.Hooks == nil && s.Core != nil) {
		return s.Core
	}
	t := s.Env.Tenant(agentID)
	runner := t.BaseRunner
	if runner == nil {
		runner = s.Runner
	}
	core := turn.New(
		turn.WithConfigSync(s.Env.SyncConfigFromDB),
		turn.WithPermissionFacade(runner),
		turn.WithRunEventStore(s.runRTForAgentWS()),
		turn.WithSessionStore(t.SessionStore),
		turn.WithFirstTokenStore(t.SessionStore),
		turn.WithForegroundLocker(s.Env.Foreground),
		turn.WithSessionSource("agentws"),
	)
	core.SetRunExecutor(s.Env.NewRunExecutor("webchat", process.RunExecutorOptions{
		PreviewMax:        4096,
		FailOnRequiredMCP: true,
	}))
	return core
}

// HandleAgentWS upgrades one external agent WS WebSocket. The endpoint
// is mounted only when gateway.agent_ws_enabled is true and the request path
// equals gateway.agent_ws_path exactly; authentication happens inside the
// connect frame (token auth.token), never headers or query strings.
func (s *Server) HandleAgentWS(w http.ResponseWriter, r *http.Request) {
	h := s.agentWS()
	if h == nil || !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	h.ServeWS(w, r)
}

// HandleAgentWSFS serves the two HTTP workspace fs endpoints
// (upload/download). Auth is enforced on every call by Bearer token inside
// the handler (never cookie or query token).
func (s *Server) HandleAgentWSFS(w http.ResponseWriter, r *http.Request) {
	h := s.agentWS()
	if h == nil || !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	fsBase := h.FSPrefix() + "/api/workspace/fs"
	switch r.URL.Path {
	case fsBase + "/upload":
		h.ServeUpload(w, r)
	case fsBase + "/download":
		h.ServeDownload(w, r)
	default:
		http.NotFound(w, r)
	}
}

// attachAgentWSFSRoutes mounts the two HTTP fs paths on the control-plane
// router too (ServeHTTPChain also mounts them ahead of middleware so custom
// prefixes never depend on /api prefix rules).
func (s *Server) attachAgentWSFSRoutes(routes Routes) {
	if s == nil || routes == nil || s.liveCfg() == nil {
		return
	}
	fsBase := s.liveCfg().Gateway.AgentWSFSPathPrefix() + "/api/workspace/fs"
	routes.Post(fsBase+"/upload", s.HandleAgentWSFS)
	routes.Get(fsBase+"/download", s.HandleAgentWSFS)
}

// handleAgentWSInternalAbort performs a forwarded chat.abort on the replica
// that owns the run (internalRunOps entry agentws_abort).
func (s *Server) handleAgentWSInternalAbort(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionKey string `json:"sessionKey"`
		RunID      string `json:"runId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var invoked bool
	if h := s.agentWS(); h != nil {
		invoked = h.CancelLocalNow(r.Context(), req.SessionKey, req.RunID)
	} else {
		invoked, _ = s.cancelRun(r.Context(), req.SessionKey, req.RunID)
	}
	if !invoked && s.runRTForAgentWS() != nil {
		turn.FinalizeCancel(r.Context(), s.runRTForAgentWS(), req.RunID)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "cancelled": invoked})
}

// compactSessionLocal runs manual compaction for sessionID using its owning
// tenant's session store and session runner (does not preempt a live run; the
// caller only invokes it between rounds per client contract).
func (s *Server) compactSessionLocal(ctx context.Context, sessionID string) (bool, string, error) {
	if s.Env == nil {
		return false, "environment unavailable", errors.New("environment unavailable")
	}
	_ = s.Env.SyncConfigFromDB(ctx)
	agentID, _ := s.Env.SessionAgentID(ctx, sessionID)
	if agentID == "" {
		agentID = s.Env.ActiveTenantID()
	}
	t := s.Env.Tenant(agentID)
	runner := s.Env.RunnerForSession(ctx, sessionID)
	if runner == nil {
		runner = t.BaseRunner
	}
	res, err := run.CompactionService(runner, t.SessionStore).ManualCompactSession(ctx, sessionID, "agentws")
	if err != nil {
		return false, err.Error(), err
	}
	compacted := res.BoundaryID != "" || res.ReplacedTurns > 0
	return compacted, res.Reason, nil
}

// handleAgentWSInternalCompact executes a compact forwarded by a peer replica
// to this session's run owner (internalRunOps entry agentws_compact).
func (s *Server) handleAgentWSInternalCompact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Key) == "" {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	compacted, reason, err := s.compactSessionLocal(r.Context(), req.Key)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "compacted": false, "reason": reason})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "compacted": compacted, "reason": reason})
}

// agentWSPathMatch reports whether path is the exact configured external agent
// WS upgrade path (regardless of switch; HandleAgentWS answers 404 when the
// switch is off so disabled deployments never reach the control plane's 401
// or a redirect on that path).
func agentWSPathMatch(env *process.Environment, path string) bool {
	if env == nil || env.Deps.Config() == nil {
		return false
	}
	gw := env.Deps.Config().Gateway
	return strings.TrimSpace(path) == gw.EffectiveAgentWSPath()
}

// agentWSRateLimitExempt exempts the configured external agent WS path from the
// stranger IP rate limiter: External agent clients send no header credentials on
// upgrade (token lives in the connect frame) and open one short connection
// per run from the same Java backend IP. Auth is still enforced in connect.
func agentWSRateLimitExempt(env *process.Environment, path string) bool {
	if env == nil || env.Deps.Config() == nil {
		return false
	}
	return appcfg.GatewayRateLimitExemptPath(env.Deps.Config().Gateway, path)
}

// sessionTenantAgentID resolves a session's owning primary agent for
// controller tracking (falls back to the server's runner tenant when the
// session row is not readable).
func (s *Server) sessionTenantAgentID(ctx context.Context, sessionID string) string {
	if s != nil && s.Env != nil {
		if aid, err := s.Env.SessionAgentID(ctx, sessionID); err == nil && aid != "" {
			return aid
		}
	}
	if s != nil && s.Runner != nil {
		return s.Runner.AgentName
	}
	return ""
}

// agentWSFSRouteMatch reports whether path is one of the two configured HTTP
// fs endpoints (mounted ahead of control-plane middleware because customer
// prefixes such as /chatibsharness2 are not under /api and Java authenticates
// via Bearer header checked in HandleAgentWSFS).
func agentWSFSRouteMatch(env *process.Environment, path string) bool {
	if env == nil || env.Deps == nil || env.Deps.Config() == nil {
		return false
	}
	fsBase := env.Deps.Config().Gateway.AgentWSFSPathPrefix() + "/api/workspace/fs"
	return path == fsBase+"/upload" || path == fsBase+"/download"
}

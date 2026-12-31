package gateway

import (
	"context"
	"net/http"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/gateway/openclawrpc"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
)

// openclaw returns the lazily assembled OpenClaw compatibility endpoint.
func (s *Server) openclaw() *openclawrpc.Handler {
	if s == nil {
		return nil
	}
	s.openclawOnce.Do(func() {
		s.openclawRPC = &openclawrpc.Handler{
			Config: s.liveCfg,
			Home:   s.Home,
			Deps:   s.openclawDeps(),
		}
	})
	return s.openclawRPC
}

// openclawDeps wires the gateway's internal seams into the openclawrpc package.
func (s *Server) openclawDeps() openclawrpc.Deps {
	return openclawrpc.Deps{}
}

// HandleOpenclawWS upgrades one OpenClaw compatibility WebSocket. The endpoint
// is mounted only when gateway.openclaw_compat is true and the request path
// equals gateway.openclaw_path exactly; authentication happens inside the
// connect frame (token auth.token), never headers or query strings.
func (s *Server) HandleOpenclawWS(w http.ResponseWriter, r *http.Request) {
	h := s.openclaw()
	if h == nil || !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	h.ServeWS(w, r)
}

// openclawWSPathMatch reports whether path is the exact configured OpenClaw
// WS upgrade path (regardless of switch; HandleOpenclawWS answers 404 when the
// switch is off so disabled deployments never reach the control plane's 401
// or a redirect on that path).
func openclawWSPathMatch(env *process.Environment, path string) bool {
	if env == nil || env.Deps.Config() == nil {
		return false
	}
	gw := env.Deps.Config().Gateway
	return strings.TrimSpace(path) == gw.EffectiveOpenclawPath()
}

// openclawRateLimitExempt exempts the configured OpenClaw WS path from the
// stranger IP rate limiter: OpenClaw clients send no header credentials on
// upgrade (token lives in the connect frame) and open one short connection
// per run from the same Java backend IP. Auth is still enforced in connect.
func openclawRateLimitExempt(env *process.Environment, path string) bool {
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

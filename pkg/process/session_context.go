package process

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// AgentContext seeds the context with the active session's mode and, in plan
// mode, the allowed plan path. Prefer AgentContextForProject when a launch
// project's root is available.
func AgentContext(base context.Context, stateRoot, sid string) context.Context {
	return AgentContextForProject(base, stateRoot, sid, "", "")
}

// AgentContextForProject seeds the context with the active session's mode and,
// in plan mode, the allowed plan path. stateRoot is the per-agent state root (a
// workspace root) onto which the mode store joins "state" — callers must pass
// the SAME root every other per-agent seam resolves (via
// primaryagent.ActiveStateRoot), or the allowed plan path here won't match the
// path the model is told to edit / GuardWrite permits. projectKey is the
// session's launch-project identity (memories.ProjectKey).
//
// projectRoot is the session's project root; it must be passed explicitly
// because the base context does not carry one yet (WithProjectRoot is set on
// the run's execution context, after this base is built). The allowed plan path
// is that project's plans/ directory — the one place in the project plan mode
// may write, shared with the improve skill's backlog — or <stateRoot>/plans when
// the session has no project. state.PlanDir resolves a plans/ symlink that
// leaves the project back to the fallback: the guard admits whatever this
// returns, so it must stay inside the project.
func AgentContextForProject(base context.Context, stateRoot, sid, projectKey, projectRoot string) context.Context {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		sid = "default"
	}
	projectKey = strings.TrimSpace(projectKey)
	if base == nil {
		base = context.Background()
	}
	agCtx := llm.WithAgentSessionID(base, sid)
	agCtx = tool.WithProjectKey(agCtx, projectKey)
	cacheKey := llm.PromptCacheKeyFromContext(base)
	if cacheKey == "" {
		cacheKey = sid
	}
	agCtx = llm.WithPromptCacheKey(agCtx, cacheKey)
	ms, err := state.Get(stateRoot, sid)
	if err != nil {
		return tool.WithMode(agCtx, string(state.ModeAgent))
	}
	modeName := strings.TrimSpace(string(ms.Mode))
	agCtx = tool.WithMode(agCtx, modeName)
	// The plan directory is writable in every mode, not only plan mode. In plan
	// mode it is the ONLY writable region of the project; outside plan mode it
	// is the one path in the project that GuardWrite's rules must not reject, so
	// that the agent can record the plan's implementation status back into the
	// plan file after the work is done. agCtx already carries the agent session
	// id (and, when the caller set one, the conversation id), so
	// PlanSessionIDFromContext resolves the conversation this context belongs
	// to — a subagent inherits its parent conversation's ownership and plan
	// directory.
	agCtx = tool.WithAllowedPlanPath(agCtx, state.PlanDir(projectRoot, stateRoot))
	return agCtx
}

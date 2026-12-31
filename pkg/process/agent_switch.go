// Package agentswitch owns the act of making a primary agent active.
//
// Switching primaries is an isolation boundary, not a label change: the file
// tools' allowed roots, the sibling-workspace denial list, runtime permission
// grants, and the sandbox manager's view of those permissions must all move
// together. Each surface used to re-implement that sequence, which is how they
// drifted — one aborted when the runner failed to reload while the other logged
// and carried on with a half-switched runner. Every surface now calls Apply so
// the boundary is rebuilt the same way no matter who asked.
package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// AgentDeps are the process-wide objects a switch rebinds. Runner is required;
// the rest are optional so a surface only supplies what it owns.
type AgentDeps struct {
	Home    string
	Cfg     *appcfg.Root
	Runner  *run.Runner
	Sandbox *safety.Manager
	// Env is the multi-active environment this switch belongs to. When set,
	// ApplyAgent pointer-swaps the environment's active stores to the
	// target tenant's immutable instances and keeps other tenants' runners
	// and in-flight runs untouched.
	Env *Environment

	// OnApplied runs after the boundary is rebuilt, for surface-owned state
	// that also follows the active agent (upload roots, caches, notifications).
	// It must not fail the switch, so it returns nothing.
	OnApplied func(active appcfg.Summary)
}

// Switch makes the agent matching query active and rebinds every per-agent
// seam to it. The active agent is persisted first so a failure to rebuild
// leaves the recorded state and the runtime agreeing on the same target.
func SwitchAgent(deps AgentDeps, query string) (appcfg.Summary, error) {
	resolver, err := appcfg.NewResolver(strings.TrimSpace(deps.Home), deps.Cfg)
	if err != nil {
		return appcfg.Summary{}, err
	}
	active, err := resolver.Switch(query)
	if err != nil {
		return appcfg.Summary{}, err
	}
	if err := ApplyAgent(deps, active); err != nil {
		return appcfg.Summary{}, err
	}
	return active, nil
}

// Apply points the process's active preference at an already-resolved primary
// agent and ensures that tenant's own runtime exists.
//
// Multi-active semantics (plan 649 Step 2): no shared store is rebound in place
// and no in-flight runner is rebuilt underneath a running turn. With deps.Env
// set, ApplyAgent pointer-swaps env.Deps.SessionStore/MemoryStore to the target
// tenant's immutable store instances, ensures the tenant's own BaseRunner, and
// updates the process-level sandbox report's sibling list. With a bare
// AgentDeps (tests or callers holding only a Runner), it still swaps the
// runner's store pointers to fresh tenant instances rather than mutating the
// store's agent id.
func ApplyAgent(deps AgentDeps, active appcfg.Summary) error {
	active.ID = strings.TrimSpace(active.ID)
	workspace := strings.TrimSpace(active.WorkspaceRoot)
	if workspace == "" {
		return fmt.Errorf("agentswitch: primary agent %q has no workspace root", active.ID)
	}
	if active.ID == "" {
		return fmt.Errorf("agentswitch: primary agent id is empty")
	}
	if deps.Env != nil {
		return applyEnvironmentAgent(deps, active)
	}

	runner := deps.Runner
	if runner != nil {
		runner.ResetRuntimePermissionGrants()
		if runner.Deps != nil {
			if runner.SessionStore != nil && runner.SessionStore.DB() != nil {
				runner.Deps.SessionStore = state.NewSessionStore(runner.SessionStore.DB(), active.ID)
			}
			if runner.MemoryStore != nil {
				runner.Deps.MemoryStore = memory.NewStore(runner.MemoryStore.DB, active.ID)
			}
		}
		runner.AgentName = active.ID
		runner.WorkspaceRoot = workspace
		// LoadSession rebuilds allowed roots, the sibling-workspace boundary and
		// reconciles MCP for this agent's own definition.
		if err := runner.LoadSession(); err != nil {
			return fmt.Errorf("agentswitch: reload runner for %q: %w", active.ID, err)
		}
		updateSwitchSandbox(deps.Sandbox, deps.Home, deps.Cfg, runner.PermissionSnapshot(), active)
	} else if deps.Sandbox != nil {
		deps.Sandbox.SetIsolatedPeerRoots(siblingWorkspaces(deps.Home, deps.Cfg, active))
	}

	if deps.OnApplied != nil {
		deps.OnApplied(active)
	}
	return nil
}

func updateSwitchSandbox(sbx *safety.Manager, home string, cfg *appcfg.Root, snap safety.Snapshot, active appcfg.Summary) {
	if sbx == nil {
		return
	}
	safety.UpdateManagerWithLocalConfig(sbx, strings.TrimSpace(home), cfg, snap, nil, strings.TrimSpace(active.WorkspaceRoot))
	sbx.SetIsolatedPeerRoots(siblingWorkspaces(home, cfg, active))
}

func applyEnvironmentAgent(deps AgentDeps, active appcfg.Summary) error {
	env := deps.Env
	cfg := deps.Cfg
	if cfg == nil {
		cfg = env.deps().Config()
	}
	t, err := env.tenantRuntime(active.ID, cfg, true)
	if err != nil && t.BaseRunner == nil {
		return fmt.Errorf("agentswitch: ensure tenant %q runtime: %w", active.ID, err)
	}
	env.SetActiveTenantID(active.ID)
	// Pointer swap on the process-level active store handles only; immutable
	// per-tenant instances are never mutated in place.
	if env.Deps != nil {
		if t.SessionStore != nil {
			env.Deps.SessionStore = t.SessionStore
		}
		if t.MemoryStore != nil {
			env.Deps.MemoryStore = t.MemoryStore
		}
		env.Deps.AgentName = active.ID
		env.Deps.WorkspaceRoot = t.Summary.WorkspaceRoot
	}
	// Active base runner pointer swap (never mutate an existing base runner
	// in place): env.Runner now points at the active tenant's own base runner,
	// while an in-flight run holding a previous base runner keeps its pointer
	// and its per-runner stores.
	if t.BaseRunner != nil {
		env.Runner = t.BaseRunner
		updateSwitchSandbox(deps.Sandbox, deps.Home, cfg, t.BaseRunner.PermissionSnapshot(), active)
	} else {
		updateSwitchSandbox(deps.Sandbox, deps.Home, cfg, safety.Snapshot{}, active)
	}

	if deps.OnApplied != nil {
		deps.OnApplied(active)
	}
	return nil
}

// TenantRuntime is one primary-agent tenant's immutable store bundle and its
// base runner. SessionStore, MemoryStore and ProjectStore are bound to
// Summary.ID once at construction and never rebound.
type TenantRuntime struct {
	Summary      appcfg.Summary
	SessionStore *state.SessionStore
	MemoryStore  *memory.Store
	ProjectStore *state.ProjectStore
	BaseRunner   *run.Runner
}

type tenantSlot struct {
	summary      appcfg.Summary
	sessionStore *state.SessionStore
	memoryStore  *memory.Store
	projectStore *state.ProjectStore

	mu         sync.Mutex
	baseRunner *run.Runner
	cfgStamp   string
}

// Tenant returns the immutable store bundle and base runner of one primary
// agent, building and caching them on first use. agentID "" resolves the
// environment's active tenant. Per-tenant store binding never changes after
// construction (plan 649 N5 signature).
func (env *Environment) Tenant(agentID string) TenantRuntime {
	if env == nil {
		return TenantRuntime{}
	}
	t, err := env.tenantRuntime(agentID, nil, false)
	if err != nil {
		slog.Warn("tenant base runner build failed", "agent_id", agentID, "err", err)
	}
	return t
}

func (env *Environment) activeTenantConfig(override *appcfg.Root) *appcfg.Root {
	if override != nil {
		return override
	}
	if cfg := env.deps().Config(); cfg != nil {
		return cfg
	}
	raw := env.RawConfigValue()
	return &raw
}

func tenantCfgStamp(cfg *appcfg.Root) string {
	if cfg == nil {
		return ""
	}
	b, _ := json.Marshal(struct {
		Agents appcfg.AgentsSection    `json:"agents"`
		Models []appcfg.LLMModelConfig `json:"models"`
		Preset appcfg.ApprovalPresetID `json:"preset"`
	}{cfg.Agents, cfg.LLMModels, cfg.ApprovalPreset})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func tenantSummary(home string, cfg *appcfg.Root, agentID string) appcfg.Summary {
	agentID = strings.TrimSpace(agentID)
	if resolver, err := appcfg.NewResolver(strings.TrimSpace(home), cfg); err == nil {
		for _, item := range resolver.All() {
			if item.ID == agentID {
				return item
			}
		}
	}
	ws := filepath.Join(strings.TrimSpace(home), "workspaces", agentID)
	if agentID == "main" {
		ws = filepath.Join(strings.TrimSpace(home), "workspace")
	}
	return appcfg.Summary{
		ID:                agentID,
		WorkspaceRoot:     ws,
		PrivateSkillsRoot: filepath.Join(ws, "skills"),
		SharedSkillsRoots: []string{
			filepath.Join(home, ".forebrain", "skills"),
			filepath.Join(home, "skills"),
			filepath.Join(home, ".agents", "skills"),
			filepath.Join(home, "skills", ".system"),
		},
	}
}

func (env *Environment) tenantStoreRuntime(agentID string) TenantRuntime {
	if env == nil {
		return TenantRuntime{}
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		agentID = env.ActiveTenantID()
	}
	slot, err := env.tenantStores(agentID, nil)
	if slot == nil {
		_ = err
		return TenantRuntime{}
	}
	return TenantRuntime{
		Summary:      slot.summary,
		SessionStore: slot.sessionStore,
		MemoryStore:  slot.memoryStore,
		ProjectStore: slot.projectStore,
	}
}

func (env *Environment) tenantStores(agentID string, cfgOverride *appcfg.Root) (*tenantSlot, error) {
	env.tenantsMu.Lock()
	defer env.tenantsMu.Unlock()
	if env.tenants == nil {
		env.tenants = make(map[string]*tenantSlot)
	}
	cfg := env.activeTenantConfig(cfgOverride)
	slot := env.tenants[agentID]
	if slot != nil {
		return slot, nil
	}
	sum := tenantSummary(env.Root, cfg, agentID)
	ss, ms, ps := env.newTenantStores(sum.ID, cfg)
	// Reuse the active tenant's existing immutable store instances when they
	// are already bound to the same agent id (pointer equality on env.Deps).
	if agentID == env.ActiveTenantID() {
		if cur := env.deps().SessionStore; cur != nil && cur.AgentID() == agentID {
			ss = cur
		}
		if cur := env.deps().MemoryStore; cur != nil && cur.AgentID() == agentID {
			ms = cur
		}
	}
	var initialBase *run.Runner
	if agentID == env.ActiveTenantID() {
		initialBase = env.Runner
	}
	slot = &tenantSlot{summary: sum, sessionStore: ss, memoryStore: ms, projectStore: ps, baseRunner: initialBase}
	env.tenants[agentID] = slot
	return slot, nil
}

func (env *Environment) tenantRuntime(agentID string, cfgOverride *appcfg.Root, rebuildBase bool) (TenantRuntime, error) {
	if env == nil {
		return TenantRuntime{}, fmt.Errorf("nil environment")
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		agentID = env.ActiveTenantID()
	}
	if agentID == "" {
		return TenantRuntime{}, fmt.Errorf("no primary agent tenant")
	}
	cfg := env.activeTenantConfig(cfgOverride)
	sum := tenantSummary(env.Root, cfg, agentID)
	slot, err := env.tenantStores(agentID, cfg)
	if err != nil || slot == nil {
		return TenantRuntime{}, err
	}

	out := TenantRuntime{
		Summary:      slot.summary,
		SessionStore: slot.sessionStore,
		MemoryStore:  slot.memoryStore,
		ProjectStore: slot.projectStore,
	}
	slot.mu.Lock()
	stamp := tenantCfgStamp(cfg)
	needBuild := rebuildBase || slot.baseRunner == nil
	var oldRunner *run.Runner
	var buildErr error
	if needBuild {
		if dirErr := appcfg.EnsurePrimaryAgentDirs(sum); dirErr != nil {
			buildErr = fmt.Errorf("prepare tenant workspace: %w", dirErr)
		} else {
			mgr, lspTool := env.newTenantLSPManager(sum, cfg)
			rb := &run.Runner{
				Deps:    tenantRunnerDeps(env, sum, cfg, slot.sessionStore, slot.memoryStore, mgr, lspTool, safety.ProjectContext{TrustLevel: safety.LevelTrusted}),
				Control: env.Control,
				Events:  env.eventSink(),
				SkillCommands: run.SkillCommandHooks{
					Refresh:   turn.RefreshSkills,
					IsBuiltin: turn.IsBuiltinName,
				},
			}
			if err := rb.Load(); err != nil && !run.IsModelSetupIncomplete(err) {
				buildErr = fmt.Errorf("load tenant base runner: %w", err)
			} else {
				if err != nil {
					slog.Warn("tenant base runner has no usable model yet", "agent_id", sum.ID, "err", err)
				}
				env.wireRunner(rb)
				oldRunner = slot.baseRunner
				slot.baseRunner = rb
				slot.cfgStamp = stamp
				// Only move env.Runner when it already pointed at the base runner
				// we just replaced (or an active slot had no base runner while a
				// non-nil env.Runner exists). A fixture/surface env whose
				// env.Runner was nil must stay nil.
				if (oldRunner != nil && env.Runner == oldRunner) ||
					(oldRunner == nil && env.Runner != nil && agentID == env.ActiveTenantID()) {
					env.Runner = rb
				}
			}
			if buildErr != nil && mgr != nil {
				mgr.Close()
			}
		}
	}
	out.BaseRunner = slot.baseRunner
	slot.mu.Unlock()

	if oldRunner != nil && oldRunner != out.BaseRunner {
		env.retireTenantBaseRunner(oldRunner)
	}
	if buildErr != nil {
		slog.Warn("tenant base runner kept previous or missing instance", "agent_id", sum.ID, "err", buildErr)
		return out, buildErr
	}
	return out, nil
}

func (env *Environment) newTenantStores(agentID string, cfg *appcfg.Root) (*state.SessionStore, *memory.Store, *state.ProjectStore) {
	if env.SQL == nil {
		return nil, nil, nil
	}
	ss := state.NewSessionStore(env.SQL, agentID)
	src := strings.TrimSpace(env.sessionSource)
	if src == "" {
		src = memory.SessionSourceWebchat
	}
	dir := strings.TrimSpace(env.LaunchDir)
	if dir == "" {
		dir = filepath.Join(env.Root, "workspace")
	}
	ss.ConfigureMemoryDefaults(memory.SessionModeFor(cfg), src, dir, memory.GitBranch(dir))
	ss.SetApprovalPresetDefault(string(cfg.ApprovalPreset.Effective()))
	ms := memory.NewStore(env.SQL, agentID)
	ps := state.NewProjectStore(env.SQL, agentID)
	return ss, ms, ps
}

func (env *Environment) newTenantLSPManager(sum appcfg.Summary, cfg *appcfg.Root) (*lsp.Manager, bool) {
	if env.LSP == nil {
		return nil, false
	}
	lspOpts := lsp.ManagerOptions{
		Home:           env.Root,
		AgentID:        sum.ID,
		AgentWorkspace: sum.WorkspaceRoot,
		Trusted:        true,
	}
	ws := sum.WorkspaceRoot
	lspOpts.AutoAllowProject = func() bool {
		return mcp.ProjectAutoAllowed(ws, "")
	}
	lspOpts.ToolRegistered = lsp.ToolEnabled(cfg, lspOpts)
	mgr := env.LSP.NewManager(lspOpts)
	return mgr, lspOpts.ToolRegistered
}

func tenantRunnerDeps(env *Environment, sum appcfg.Summary, cfg *appcfg.Root, ss *state.SessionStore, ms *memory.Store, lspMgr *lsp.Manager, lspTool bool, launch safety.ProjectContext) *run.Deps {
	base := env.deps()
	frozenServers := base.MCPServers
	deps := &run.Deps{
		Home:              env.Root,
		WorkspaceRoot:     sum.WorkspaceRoot,
		ProjectRoot:       strings.TrimSpace(launch.Project.Root),
		ProjectKey:        "",
		AgentName:         sum.ID,
		Actions:           base.Actions,
		PageCount:         base.PageCount,
		MCPServers:        frozenServers,
		MCPProject:        base.MCPProject,
		MCPDisabled:       base.MCPDisabled,
		LaunchProject:     launch,
		MemoryStore:       ms,
		SessionStore:      ss,
		RunRT:             base.RunRT,
		ProcessExitNote:   base.ProcessExitNote,
		ProcessChangeHook: base.ProcessChangeHook,
		PeerDisplay:       base.PeerDisplay,
		Browser:           base.Browser,
		Peers:             base.Peers,
		CodeIntelTool:     lspTool,
	}
	// Tenant definitions (including DB-only agents created via RPC) live in the
	// composed config `cfg`; the raw file/rawConfig snapshot may predate a DB
	// agents write and would fail loadLocked with `agent not found in yaml`.
	raw := env.RawConfigValue()
	if cfg != nil {
		raw = *cfg
	}
	deps.SetConfig(effectiveFor(raw, launch))
	if lspMgr != nil {
		deps.CodeIntel = lspMgr
		deps.CodeIntelControl = lspMgr
	}
	return deps
}

func (env *Environment) eventSink() event.Sink {
	if env != nil && env.Runner != nil {
		return env.Runner.Events
	}
	return nil
}

// retireTenantBaseRunner queues a superseded base runner for close on process
// Exit (Environment.Close already drains retiredBaseRunners). It never closes a
// runner in the background: an in-flight turn or surface holding the old pointer
// keeps running to completion, matching the scoped multi-active contract.
func (env *Environment) retireTenantBaseRunner(r *run.Runner) {
	if env == nil || r == nil {
		return
	}
	env.retiredRunnersMu.Lock()
	env.retiredBaseRunners = append(env.retiredBaseRunners, r)
	env.retiredRunnersMu.Unlock()
}

// RefreshTenantsForAgentsChange refreshes cached tenant runtimes after an
// agents-section write without tearing down other tenants' base runners:
// the changed agent gets a fresh base runner (old one retired to Exit), while
// other cached tenants get their config pointer and sibling workspace boundary
// updated in place (O(1), no MCP/session reload). Callers run SyncConfigFromDB first.
func (env *Environment) RefreshTenantsForAgentsChange(agentID string) {
	if env == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	cfg := env.activeTenantConfig(nil)
	if cfg == nil {
		return
	}
	if agentID != "" {
		_, _ = env.tenantRuntime(agentID, cfg, true)
	}
	env.tenantsMu.Lock()
	slots := make(map[string]*tenantSlot, len(env.tenants))
	for id, slot := range env.tenants {
		slots[id] = slot
	}
	env.tenantsMu.Unlock()
	for id, slot := range slots {
		if id == agentID || slot == nil {
			continue
		}
		slot.mu.Lock()
		rb := slot.baseRunner
		sum := slot.summary
		slot.mu.Unlock()
		if rb == nil || rb.Deps == nil {
			continue
		}
		rb.Deps.SetConfig(effectiveFor(*cfg, rb.LaunchProject))
		if tools := rb.Tools(); tools != nil {
			tools.SetPrimaryWorkspaceBoundary(rb.Home, sum.WorkspaceRoot, siblingWorkspaces(env.Root, cfg, sum))
		}
	}
}

// ActiveTenantID returns the process's current foreground/active primary agent
// preference. Multi-active pools and session paths do NOT use this to pick a
// session's runner; they use SessionAgentID.
func (env *Environment) ActiveTenantID() string {
	if env == nil {
		return ""
	}
	if v, ok := env.activeTenant.Load().(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if d := env.deps(); d != nil && strings.TrimSpace(d.AgentName) != "" {
		return strings.TrimSpace(d.AgentName)
	}
	return appcfg.ActiveID(env.Root, env.activeTenantConfig(nil))
}

// SetActiveTenantID records the process's active primary-agent preference.
func (env *Environment) SetActiveTenantID(agentID string) {
	if env == nil {
		return
	}
	if id := strings.TrimSpace(agentID); id != "" {
		env.activeTenant.Store(id)
	}
}

// SessionAgentID reads fb_sessions.agent_id for sessionID without the store's
// tenant ownership gate ("" and nil error when the row does not exist). The
// caller establishes why it is resolving the session before using it.
func (env *Environment) SessionAgentID(ctx context.Context, sessionID string) (string, error) {
	if env == nil || env.SQL == nil {
		return "", nil
	}
	ss := env.deps().SessionStore
	if ss == nil {
		ss = state.NewSessionStore(env.SQL, "")
	}
	return ss.SessionAgentID(ctx, sessionID)
}

func (env *Environment) tenantIDForSession(ctx context.Context, sessionID string) string {
	if aid, err := env.SessionAgentID(ctx, sessionID); err == nil && strings.TrimSpace(aid) != "" {
		return strings.TrimSpace(aid)
	}
	return env.ActiveTenantID()
}

func (env *Environment) sessionStoreFor(ctx context.Context, sessionID string) *state.SessionStore {
	if env == nil {
		return nil
	}
	t := env.tenantStoreRuntime(env.tenantIDForSession(ctx, sessionID))
	if t.SessionStore != nil {
		return t.SessionStore
	}
	return env.deps().SessionStore
}

func (env *Environment) allTenantSessionStores() []*state.SessionStore {
	if env == nil {
		return nil
	}
	env.tenantsMu.Lock()
	defer env.tenantsMu.Unlock()
	out := make([]*state.SessionStore, 0, len(env.tenants))
	for _, slot := range env.tenants {
		if slot != nil && slot.sessionStore != nil {
			out = append(out, slot.sessionStore)
		}
	}
	return out
}

// InvalidateTenantBaseRunner rebuilds one tenant's base runner from current
// config (e.g. after agents.create changed sibling workspaces or MCP settings)
// without touching other tenants or any in-flight run's runner pointer.
func (env *Environment) InvalidateTenantBaseRunner(ctx context.Context, agentID string) {
	if env == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	_, _ = env.tenantRuntime(agentID, env.activeTenantConfig(nil), true)
}

// InvalidateAllTenantBaseRunners rebuilds every cached tenant base runner
// from current config (used after agents.create so every tenant's sibling
// workspace list includes the new agent). In-flight runs keep their runner.
func (env *Environment) InvalidateAllTenantBaseRunners(ctx context.Context) {
	if env == nil {
		return
	}
	env.tenantsMu.Lock()
	ids := make([]string, 0, len(env.tenants))
	for id := range env.tenants {
		ids = append(ids, id)
	}
	env.tenantsMu.Unlock()
	for _, id := range ids {
		env.InvalidateTenantBaseRunner(ctx, id)
	}
}

// SiblingWorkspaceRootsFor lists the workspaces of every primary agent other
// than agentID under the current config (recomputed after agents.create).
func (env *Environment) SiblingWorkspaceRootsFor(agentID string) []string {
	if env == nil {
		return nil
	}
	cfg := env.activeTenantConfig(nil)
	sum := tenantSummary(env.Root, cfg, agentID)
	return siblingWorkspaces(env.Root, cfg, sum)
}

// ApplySandboxIsolation denies the other primaries' workspaces without
// rebuilding the runner. Startup paths use it: the runner is already loaded for
// the active agent, but the sandbox has not yet been told which workspaces are
// off limits, and that denial must exist before the first shell command runs.
func ApplySandboxIsolation(deps AgentDeps, active appcfg.Summary) {
	if deps.Sandbox == nil {
		return
	}
	deps.Sandbox.SetIsolatedPeerRoots(siblingWorkspaces(deps.Home, deps.Cfg, active))
}

// siblingWorkspaces lists the workspaces of every primary agent other than
// active. A resolution failure yields nothing rather than a partial list: a
// half-populated deny list would look like isolation while leaving a workspace
// reachable, so callers pair this with the file tools' own boundary.
func siblingWorkspaces(home string, cfg *appcfg.Root, active appcfg.Summary) []string {
	resolver, err := appcfg.NewResolver(strings.TrimSpace(home), cfg)
	if err != nil {
		return nil
	}
	out := make([]string, 0, 4)
	for _, item := range resolver.All() {
		if item.ID == active.ID {
			continue
		}
		if root := strings.TrimSpace(item.WorkspaceRoot); root != "" {
			out = append(out, root)
		}
	}
	return out
}

// The sandbox manager and workspace metadata protection.
package safety

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

type Manager struct {
	mu             sync.RWMutex
	cfg            *appcfg.Root
	sources        []SourceSettings
	snapshot       Snapshot
	cwd            string
	originalCwd    string
	tempDir        string
	additionalDirs []string
	// isolatedPeerRoots are workspaces belonging to other primary agents. They
	// are denied outright so the boundary holds for anything the sandbox
	// governs — a shell command included — not just for the file tools whose
	// allowed-roots list is filtered separately.
	isolatedPeerRoots []string
	runtimeConfig     RuntimeConfig
}

func NewManager() *Manager { return &Manager{} }

func (m *Manager) Close() {}

func profileForSandboxMode(cfg *appcfg.Root) Profile {
	if cfg != nil && cfg.SandboxMode == appcfg.SandboxModeWorkspaceWrite {
		return ProfileWorkspaceWrite
	}
	// When the user explicitly opts into read-only mode, honour that.
	if cfg != nil && cfg.SandboxMode == appcfg.SandboxModeReadOnly {
		return ProfileReadOnly
	}
	// A context-free config has no project-trust decision. Callers that know the
	// launch project must pass EffectiveConfig; raw config fails closed.
	return ProfileReadOnly
}

func ProfileForConfig(cfg *appcfg.Root) Profile {
	return profileForSandboxMode(cfg)
}

func sandboxTypeForPlatform(platform Platform) SandboxType {
	switch platform {
	case PlatformDarwin:
		return SandboxTypeMacosSeatbelt
	case PlatformLinux, PlatformWSL:
		return SandboxTypeLinuxSeccomp
	case PlatformWindows:
		return SandboxTypeWindowsRestrictedToken
	default:
		return SandboxTypeNone
	}
}

func (m *Manager) UpdateConfig(cfg *appcfg.Root, sources []SourceSettings, snap Snapshot, cwd, originalCwd, tempDir string, additionalDirs []string) RuntimeConfig {
	if m == nil {
		return RuntimeConfig{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg
	m.sources = append([]SourceSettings(nil), sources...)
	m.snapshot = clonePermissionSnapshot(snap)
	m.cwd = strings.TrimSpace(cwd)
	m.originalCwd = strings.TrimSpace(originalCwd)
	m.tempDir = strings.TrimSpace(tempDir)
	m.additionalDirs = append([]string(nil), additionalDirs...)
	m.runtimeConfig = m.convertLocked()
	return m.runtimeConfig
}

// SetIsolatedPeerRoots denies the workspaces of every other primary agent.
//
// Multi-primary isolation cannot rest on the file tools alone: those filter
// their own allowed roots, while a shell command reaches the filesystem through
// the sandbox. Recording the peers here puts them on the sandbox's deny lists
// so agent A cannot read or write agent B's workspace by any route.
func (m *Manager) SetIsolatedPeerRoots(roots []string) RuntimeConfig {
	if m == nil {
		return RuntimeConfig{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isolatedPeerRoots = normalizeIsolatedRoots(roots)
	m.runtimeConfig = m.convertLocked()
	return m.runtimeConfig
}

// convertLocked rebuilds the runtime config and re-applies the peer denials,
// which must survive every refresh: a config reload that dropped them would
// silently reopen another agent's workspace.
func (m *Manager) convertLocked() RuntimeConfig {
	out := ConvertToRuntimeConfig(m.sources, m.snapshot, m.cwd, m.originalCwd, m.tempDir, m.additionalDirs)
	for _, root := range m.isolatedPeerRoots {
		out.Filesystem.AllowWrite = removePath(out.Filesystem.AllowWrite, root)
		out.Filesystem.AllowRead = removePath(out.Filesystem.AllowRead, root)
		out.Filesystem.DenyWrite = appendUniquePath(out.Filesystem.DenyWrite, root)
		out.Filesystem.DenyRead = appendUniquePath(out.Filesystem.DenyRead, root)
	}
	return out
}

func normalizeIsolatedRoots(roots []string) []string {
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		out = appendUniquePath(out, filepath.Clean(root))
	}
	return out
}

// removePath drops root and anything nested under it, so an allow entry cannot
// re-open a denied peer workspace through a subdirectory.
func removePath(list []string, root string) []string {
	if len(list) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		clean := filepath.Clean(strings.TrimSpace(item))
		if clean == root || strings.HasPrefix(clean, root+string(filepath.Separator)) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (m *Manager) RefreshConfig() RuntimeConfig {
	if m == nil {
		return RuntimeConfig{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runtimeConfig = m.convertLocked()
	return m.runtimeConfig
}

func (m *Manager) RuntimeConfig() RuntimeConfig {
	if m == nil {
		return RuntimeConfig{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneRuntimeConfig(m.runtimeConfig)
}

func (m *Manager) DecideShellCommand(cfg *appcfg.Root, _ string, sandboxPermissions SandboxPermissions, profile Profile, allowNetwork bool) SandboxDecision {
	cfg = m.cfgOrCached(cfg)
	if profile == "" {
		profile = profileForSandboxMode(cfg)
	}
	profile = profile.normalized()
	sandboxPermissions = sandboxPermissions.Normalized()
	if cfg == nil {
		return SandboxDecision{Mode: ModeSandboxed, Profile: profile, UseSandbox: false, Reason: "sandbox_unavailable", Backend: backendForPlatform(detectPlatform()), SandboxType: sandboxTypeForPlatform(detectPlatform()), UnavailableReason: "sandbox configuration unavailable"}
	}
	if cfg.DangerFullAccessEnabled() {
		return SandboxDecision{Mode: ModeDangerFullAccess, Profile: profile, UseSandbox: false, Reason: "danger_full_access", Backend: BackendHost, SandboxType: SandboxTypeNone}
	}
	if sandboxPermissions == SandboxPermissionsRequireEscalated {
		return SandboxDecision{Mode: ModeDangerFullAccess, Profile: profile, UseSandbox: false, Reason: "require_escalated", Backend: BackendHost, SandboxType: SandboxTypeNone, RequiresPermission: true}
	}
	platform := detectPlatform()
	if reason := backendUnavailableReason(platform); reason != "" {
		return SandboxDecision{Mode: ModeSandboxed, Profile: profile, UseSandbox: false, Reason: "sandbox_unavailable", Backend: backendForPlatform(platform), SandboxType: sandboxTypeForPlatform(platform), UnavailableReason: reason}
	}
	return SandboxDecision{Mode: ModeSandboxed, Profile: profile, UseSandbox: true, Reason: string(cfg.SandboxMode), Backend: backendForPlatform(platform), SandboxType: sandboxTypeForPlatform(platform)}
}

func (m *Manager) Decide(cfg *appcfg.Root, kind ToolKind) SandboxDecision {
	cfg = m.cfgOrCached(cfg)
	if kind == ToolKindUserShell {
		return SandboxDecision{Mode: ModeDangerFullAccess, UseSandbox: false, Reason: "user_shell", Backend: BackendHost, SandboxType: SandboxTypeNone}
	}
	if kind == ToolKindShell {
		return m.DecideShellCommand(cfg, "", SandboxPermissionsUseDefault, profileForSandboxMode(cfg), false)
	}
	if cfg == nil {
		return SandboxDecision{Mode: ModeSandboxed, UseSandbox: false, Reason: "sandbox_unavailable", Backend: backendForPlatform(detectPlatform()), UnavailableReason: "sandbox configuration unavailable"}
	}
	if cfg.DangerFullAccessEnabled() {
		return SandboxDecision{Mode: ModeDangerFullAccess, UseSandbox: false, Reason: "danger_full_access", Backend: BackendHost, SandboxType: SandboxTypeNone}
	}
	platform := detectPlatform()
	if reason := backendUnavailableReason(platform); reason != "" {
		return SandboxDecision{Mode: ModeSandboxed, UseSandbox: false, Reason: "sandbox_unavailable", Backend: backendForPlatform(platform), SandboxType: sandboxTypeForPlatform(platform), UnavailableReason: reason}
	}
	return SandboxDecision{Mode: ModeSandboxed, UseSandbox: true, Reason: string(cfg.SandboxMode), Backend: backendForPlatform(platform), SandboxType: sandboxTypeForPlatform(platform)}
}

func (m *Manager) Status(cfg *appcfg.Root) Status {
	cfg = m.cfgOrCached(cfg)
	platform := detectPlatform()
	st := Status{
		Platform: platform,
		Backend:  backendForPlatform(platform),
	}
	if cfg == nil {
		st.Mode = ModeDangerFullAccess
		st.EffectiveEnabled = false
		st.UnavailableReason = "missing_config"
		return st
	}
	st.SettingsLocked = AreSandboxSettingsLockedByPolicy(m.settingsSources())
	decision := m.Decide(cfg, ToolKindShell)
	st.Mode = decision.Mode
	st.Backend = decision.Backend
	st.UnavailableReason = decision.UnavailableReason
	st.EffectiveEnabled = decision.UseSandbox
	return st
}

// Doctor reports the platform facts an operator checks: the backend in use, a
// missing or unusable dependency, and the platform's own caveats.
func (m *Manager) Doctor(cfg *appcfg.Root) DoctorReport {
	platform := detectPlatform()
	rep := DoctorReport{
		Platform: platform,
		Backend:  backendForPlatform(platform),
	}
	if reason := backendUnavailableReason(platform); reason != "" {
		rep.DependencyErrors = append(rep.DependencyErrors, reason)
	}
	if platform == PlatformLinux || platform == PlatformWSL {
		rep.DependencyWarning = append(rep.DependencyWarning, "linux_glob_limits_apply")
	}
	if platform == PlatformWindows {
		// Said plainly rather than left to be discovered: the Windows sandbox
		// bounds writes but cannot bound reads (plan 206 §3.3).
		rep.DependencyWarning = append(rep.DependencyWarning, "windows_batch_reads_not_isolated")
	}
	return rep
}

// preparedCommand is one command after the policy that governs it has been
// resolved: the config merged in, the sandbox decision made, the working
// directory absolute. RunCommand waits on what it describes and StartCommand
// keeps a handle to it, and both must be governed by the same resolution.
type preparedCommand struct {
	cfg      *appcfg.Root
	req      CommandRequest
	decision SandboxDecision
	workDir  string
}

// sandboxStarter is this platform's spawn half — the very spawn its backend's
// waiting function performs, reached without the wait. Each backend file names
// it; a platform whose sandbox is a stub leaves it nil, and a background start
// is then refused exactly as a foreground one is.
var sandboxStarter func(ctx context.Context, cfg *appcfg.Root, req CommandRequest, workDir string) (*startedCommand, error)

// sandboxCommandRunner is the waiting half; tests replace it to stand a
// sandbox start failure in the place of a backend that cannot be asked to
// fail on demand.
var sandboxCommandRunner = runSandboxCommand

func (m *Manager) prepareCommand(cfg *appcfg.Root, req CommandRequest) (preparedCommand, error) {
	cfg = m.cfgOrCached(cfg)
	if strings.TrimSpace(req.Command) == "" {
		return preparedCommand{cfg: cfg, req: req}, nil
	}
	if req.Timeout <= 0 {
		req.Timeout = 10 * time.Second
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return preparedCommand{}, err
		}
		req.WorkDir = wd
	}
	workDirAbs, err := filepath.Abs(strings.TrimSpace(req.WorkDir))
	if err != nil {
		return preparedCommand{}, err
	}
	decision := m.Decide(cfg, req.ToolKind)
	if req.ToolKind == ToolKindShell {
		decision = m.DecideShellCommand(cfg, req.Command, req.SandboxPermissions, req.Profile, req.AllowNetwork)
		req.Profile = decision.Profile
	}
	if decision.UnavailableReason != "" {
		// This machine has no usable sandbox, so the command runs uncontained —
		// the same way it runs in full access (owner 2026-10-31, plan 215 §0.1).
		// Refusing here was the "no sandbox, no command" rule the owner ended: a
		// missing backend is a fact about the host, not a reason to stop working.
		// What a conversation may do is still the permission engine's answer, and
		// an unattended batch task is still confined to its own workspace.
		decision.UseSandbox = false
	}
	if !decision.UseSandbox {
		return preparedCommand{cfg: cfg, req: req, decision: decision, workDir: workDirAbs}, nil
	}
	runtimeCfg := m.runtimeConfigForCommand(cfg, workDirAbs, req)
	req, err = applyRuntimeConfigToRequest(req, runtimeCfg, workDirAbs)
	if err != nil {
		return preparedCommand{decision: decision}, err
	}
	req = constrainRequestToFilesystemProfile(req, workDirAbs)
	// The network decision is final at this point: the runtime config has been
	// merged in and the filesystem profile cannot widen it. Recording it here
	// is what lets a later network failure be blamed on the sandbox instead of
	// on the host — a command that could not resolve a name inside a sandbox
	// that has no network has no other explanation.
	decision.NetworkBlocked = !req.AllowNetwork
	return preparedCommand{cfg: cfg, req: req, decision: decision, workDir: workDirAbs}, nil
}

func (m *Manager) RunCommand(ctx context.Context, cfg *appcfg.Root, req CommandRequest) (result CommandResult, decision SandboxDecision, err error) {
	startedAt := time.Now()
	defer func() {
		result.ExecutionTiming = llm.NewExecutionTiming(startedAt, time.Now())
	}()

	prepared, err := m.prepareCommand(cfg, req)
	if err != nil {
		return CommandResult{}, prepared.decision, err
	}
	if strings.TrimSpace(prepared.req.Command) == "" {
		return CommandResult{}, SandboxDecision{}, nil
	}
	cfg, req, decision = prepared.cfg, prepared.req, prepared.decision
	workDirAbs := prepared.workDir
	if !decision.UseSandbox {
		res, err := runHostCommand(ctx, workDirAbs, req.Timeout, req.Command, req.Env, "", req.OnOutput, req.OutputSpoolDir)
		finalized, finalizeErr := finalizeCommandResult(res, err)
		return finalized, decision, finalizeErr
	}
	if reason := shellSandboxIncompatibleReason(); reason != "" {
		// The configured shell cannot start inside this backend (MSYS2's
		// shared objects are not reachable through a write-restricted token).
		// The command still has to run: the approval policy already decided
		// what the conversation may do, and the result says plainly that this
		// one command ran without the sandbox.
		slog.Warn("sandboxed shell cannot start on this platform; running the command on the host",
			"reason", reason, "command", req.Command)
		decision.UseSandbox = false
		decision.Reason = "sandbox_unavailable"
		decision.UnavailableReason = reason
		res, err := runHostCommand(ctx, workDirAbs, req.Timeout, req.Command, req.Env, "", req.OnOutput, req.OutputSpoolDir)
		finalized, finalizeErr := finalizeCommandResult(res, err)
		return finalized, decision, finalizeErr
	}
	res, err := sandboxCommandRunner(ctx, decision.Backend, cfg, req, workDirAbs)
	if startErr, ok := sandboxStartFailure(err); ok {
		// The backend could not create the process (a token, desktop or job
		// object the host refuses), so nothing ran. A sandbox this machine
		// cannot start is not a reason to make the command unavailable: run it
		// on the host and say which sandbox start failed.
		slog.Warn("sandbox could not start; running the command on the host",
			"reason", startErr.Reason, "err", startErr.Err, "command", req.Command)
		decision.UseSandbox = false
		decision.Reason = "sandbox_unavailable"
		decision.UnavailableReason = startErr.Reason
		res, err = runHostCommand(ctx, workDirAbs, req.Timeout, req.Command, req.Env, "", req.OnOutput, req.OutputSpoolDir)
	}
	finalized, finalizeErr := finalizeCommandResult(res, err)
	if finalizeErr != nil {
		return finalized, decision, finalizeErr
	}
	if IsLikelySandboxDenied(decision, finalized) {
		return finalized, decision, &DeniedError{Result: finalized}
	}
	return finalized, decision, nil
}

// StartCommand starts a command and hands back the handle that owns it, before
// the command has finished: it is what a server needs, where RunCommand's
// deadline turns one into a timeout. The policy is the same one RunCommand
// resolves — same config, same sandbox decision, same backend, same request —
// because a background process is not a reason to weaken containment.
//
// The handle outlives this call, so the command must not inherit the caller's
// cancellation: the tool call that starts a server returns long before the
// server does. Ending it is the handle's Kill, its runner's teardown, or the
// next launch's orphan reap.
func (m *Manager) StartCommand(ctx context.Context, cfg *appcfg.Root, req CommandRequest) (*ProcessHandle, error) {
	prepared, err := m.prepareCommand(cfg, req)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prepared.req.Command) == "" {
		return nil, errors.New("command is required")
	}
	req, decision, workDirAbs := prepared.req, prepared.decision, prepared.workDir
	lifetime := context.WithoutCancel(ctx)
	if !decision.UseSandbox || shellSandboxIncompatibleReason() != "" {
		if decision.UseSandbox {
			slog.Warn("sandboxed shell cannot start on this platform; starting the process on the host",
				"reason", shellSandboxIncompatibleReason(), "command", req.Command)
		}
		sc, err := startHostCommand(lifetime, workDirAbs, 0, req.Command, req.Env, "", req.OnOutput, req.OutputSpoolDir)
		if err != nil {
			return nil, err
		}
		return newProcessHandle(sc), nil
	}
	sc, err := startSandboxedCommand(lifetime, 0, cfg, req, workDirAbs)
	if startErr, ok := sandboxStartFailure(err); ok {
		slog.Warn("sandbox could not start; starting the process on the host",
			"reason", startErr.Reason, "err", startErr.Err, "command", req.Command)
		sc, err = startHostCommand(lifetime, workDirAbs, 0, req.Command, req.Env, "", req.OnOutput, req.OutputSpoolDir)
	}
	if err != nil {
		return nil, err
	}
	return newProcessHandle(sc), nil
}

// startSandboxedCommand spawns a sandboxed command through this platform's
// spawn half. A non-zero timeout bounds the command's life; zero means it runs
// until something ends it, which is what a background start asks for.
func startSandboxedCommand(ctx context.Context, timeout time.Duration, cfg *appcfg.Root, req CommandRequest, workDir string) (*startedCommand, error) {
	if sandboxStarter == nil {
		return nil, &UnavailableError{Reason: "sandbox_backend_unsupported"}
	}
	var runCtx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	sc, err := sandboxStarter(runCtx, cfg, req, workDir)
	if err != nil {
		cancel()
		return nil, err
	}
	sc.ctx, sc.cancel = runCtx, cancel
	return sc, nil
}

func applyRuntimeConfigToRequest(req CommandRequest, runtimeCfg RuntimeConfig, cwd string) (CommandRequest, error) {
	// A request that resolved its own write set keeps exactly that set. The
	// configured roots are the workspace's ambient policy, and such a request
	// has already decided against them: it states the exceptions to a strict
	// boundary, so adding the workspace back would erase the boundary the
	// exceptions were carved out of. Denials are not affected - they apply to
	// whatever the request writes, granted or not.
	writeRoots := runtimeCfg.Filesystem.AllowWrite
	if req.ExclusiveWritablePaths {
		writeRoots = nil
	}
	for _, path := range writeRoots {
		req.AdditionalWritablePaths = appendUniquePath(req.AdditionalWritablePaths, path)
	}
	for _, path := range runtimeCfg.Filesystem.DenyWrite {
		req.DeniedWritablePaths = appendUniquePath(req.DeniedWritablePaths, path)
	}
	// The configured read set joins whatever the request stated. A deny-list
	// request reads the whole filesystem already, so adding to it is a no-op
	// there; denials and the platform runtime defaults are unaffected - the
	// first still narrows, the second is the OS, not the user's data.
	for _, path := range runtimeCfg.Filesystem.AllowRead {
		req.AdditionalReadablePaths = appendUniquePath(req.AdditionalReadablePaths, path)
	}
	for _, path := range runtimeCfg.Filesystem.DenyRead {
		req.DeniedReadablePaths = appendUniquePath(req.DeniedReadablePaths, path)
	}
	for _, pattern := range runtimeCfg.Filesystem.DenyReadPatterns {
		req.DeniedReadablePatterns = appendUniqueString(req.DeniedReadablePatterns, pattern)
	}
	if len(req.DeniedReadablePatterns) > 0 {
		expanded, err := ExpandDeniedReadPatterns(req.DeniedReadablePatterns, cwd, runtimeCfg.Filesystem.GlobScanMaxDepth)
		if err != nil {
			return CommandRequest{}, err
		}
		for _, path := range expanded {
			req.DeniedReadablePaths = appendUniquePath(req.DeniedReadablePaths, path)
		}
	}
	req.IncludePlatformDefaults = req.IncludePlatformDefaults || runtimeCfg.Filesystem.IncludePlatformDefaults
	req.AllowNetwork = req.AllowNetwork || runtimeCfg.NetworkEnabled
	req.AllowLoopback = req.AllowLoopback || runtimeCfg.NetworkLoopback
	return req, nil
}

func (m *Manager) cfgOrCached(cfg *appcfg.Root) *appcfg.Root {
	if cfg != nil || m == nil {
		return cfg
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func clonePermissionSnapshot(in Snapshot) Snapshot {
	out := Snapshot{
		Mode:             in.Mode,
		ApprovalPolicy:   in.ApprovalPolicy,
		Rules:            map[PermissionSource]map[PermissionBehavior][]PermissionRuleValue{},
		FileSystemGrants: cloneFilesystemGrants(in.FileSystemGrants),
		NetworkGrants:    append([]NetworkPermissionGrant(nil), in.NetworkGrants...),
	}
	for src, byBehavior := range in.Rules {
		out.Rules[src] = map[PermissionBehavior][]PermissionRuleValue{}
		for behavior, rules := range byBehavior {
			cp := make([]PermissionRuleValue, 0, len(rules))
			for _, rule := range rules {
				rule.CommandPrefix = append([]string(nil), rule.CommandPrefix...)
				cp = append(cp, rule)
			}
			out.Rules[src][behavior] = cp
		}
	}
	return out
}

func cloneFilesystemGrants(grants []FileSystemPermissionGrant) []FileSystemPermissionGrant {
	out := make([]FileSystemPermissionGrant, 0, len(grants))
	for _, grant := range grants {
		if grant.Entry.Path.Value != nil {
			value := *grant.Entry.Path.Value
			grant.Entry.Path.Value = &value
		}
		if grant.GlobScanMaxDepth != nil {
			depth := *grant.GlobScanMaxDepth
			grant.GlobScanMaxDepth = &depth
		}
		out = append(out, grant)
	}
	return out
}

func cloneRuntimeConfig(in RuntimeConfig) RuntimeConfig {
	return RuntimeConfig{
		Filesystem: FilesystemConfig{
			AllowWrite:              append([]string(nil), in.Filesystem.AllowWrite...),
			DenyWrite:               append([]string(nil), in.Filesystem.DenyWrite...),
			AllowRead:               append([]string(nil), in.Filesystem.AllowRead...),
			DenyRead:                append([]string(nil), in.Filesystem.DenyRead...),
			DenyReadPatterns:        append([]string(nil), in.Filesystem.DenyReadPatterns...),
			GlobScanMaxDepth:        cloneInt(in.Filesystem.GlobScanMaxDepth),
			IncludePlatformDefaults: in.Filesystem.IncludePlatformDefaults,
		},
		NetworkEnabled: in.NetworkEnabled,
	}
}

func cloneInt(value *int) *int {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func finalizeCommandResult(res CommandResult, runErr error) (CommandResult, error) {
	if res.AggregatedOutput == "" && (res.Stdout != "" || res.Stderr != "") {
		res.AggregatedOutput = res.Stdout + res.Stderr
	}
	return res, runErr
}

func (m *Manager) runtimeConfigForCommand(cfg *appcfg.Root, workDir string, req CommandRequest) RuntimeConfig {
	if m == nil {
		return RuntimeConfig{}
	}
	m.mu.RLock()
	cached := cloneRuntimeConfig(m.runtimeConfig)
	sources := append([]SourceSettings(nil), m.sources...)
	snapshot := clonePermissionSnapshot(m.snapshot)
	originalCwd := m.originalCwd
	tempDir := m.tempDir
	additionalDirs := append([]string(nil), m.additionalDirs...)
	m.mu.RUnlock()

	for _, p := range req.AdditionalWritablePaths {
		additionalDirs = appendUniquePath(additionalDirs, p)
	}
	if len(cached.Filesystem.AllowWrite) == 0 && len(cached.Filesystem.DenyWrite) == 0 {
		if tempDir == "" {
			tempDir = os.TempDir()
		}
		if len(sources) == 0 && cfg != nil {
			sources = LocalConfigSources(workDir, cfg)
		}
		cached = ConvertToRuntimeConfig(sources, snapshot, workDir, originalCwdOr(workDir, originalCwd), tempDir, additionalDirs)
	}
	for _, p := range req.AdditionalWritablePaths {
		cached.Filesystem.AllowWrite = appendUniquePath(cached.Filesystem.AllowWrite, p)
	}
	for _, p := range req.DeniedWritablePaths {
		cached.Filesystem.DenyWrite = appendUniquePath(cached.Filesystem.DenyWrite, p)
	}
	return cached
}

func (m *Manager) settingsSources() []SourceSettings {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]SourceSettings(nil), m.sources...)
}

func originalCwdOr(workDir, original string) string {
	original = strings.TrimSpace(original)
	if original != "" {
		return original
	}
	return workDir
}

// startHostCommand spawns a command with no sandbox around it. It owns the
// context that bounds the command, so the waiting path and the background path
// differ only in whether anybody waits.
func startHostCommand(ctx context.Context, workDir string, timeout time.Duration, command string, explicitEnv []string, shellPref string, onOutput func(OutputStream, []byte), spoolDirs ...string) (*startedCommand, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var runCtx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	cmd := hostShellCommand(runCtx, command, shellPref)
	cmd.Dir = workDir
	cmd.Env = home.SafeSubprocessEnv(nil, home.Options{ExplicitEnv: explicitCommandEnv(explicitEnv, nil)})
	spoolDir := ""
	if len(spoolDirs) > 0 {
		spoolDir = spoolDirs[0]
	}
	req := CommandRequest{OnOutput: onOutput, OutputSpoolDir: spoolDir}
	capture := newCommandCapture(req)
	cmd.Stdout = capture.writer(OutputStreamStdout)
	cmd.Stderr = capture.writer(OutputStreamStderr)
	setupProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = capture.result()
		cancel()
		return nil, err
	}
	sc := &startedCommand{ctx: runCtx, cancel: cancel, cmd: cmd, capture: capture, pid: cmd.Process.Pid}
	return sc, nil
}

func runHostCommand(ctx context.Context, workDir string, timeout time.Duration, command string, explicitEnv []string, shellPref string, onOutput func(OutputStream, []byte), spoolDirs ...string) (CommandResult, error) {
	sc, err := startHostCommand(ctx, workDir, timeout, command, explicitEnv, shellPref, onOutput, spoolDirs...)
	if err != nil {
		return CommandResult{ExitCode: 1}, err
	}
	return newProcessHandle(sc).Wait(ctx)
}

func explicitCommandEnv(explicitEnv []string, extra map[string]string) map[string]string {
	explicit := map[string]string{}
	for _, item := range explicitEnv {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		explicit[k] = v
	}
	for k, v := range extra {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		explicit[k] = v
	}
	return explicit
}

// sandboxStartFailure unwraps the backend's "the process was never created"
// answer. Errors after a process exists are command errors, not this type, so
// falling back on it can never run a command twice.
func sandboxStartFailure(err error) (*SandboxStartError, bool) {
	var startErr *SandboxStartError
	if errors.As(err, &startErr) {
		return startErr, true
	}
	return nil, false
}

func runSandboxCommand(ctx context.Context, backend BackendName, cfg *appcfg.Root, req CommandRequest, workDir string) (CommandResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	switch backend {
	case BackendSeatbelt:
		return runSeatbeltCommand(runCtx, cfg, req, workDir)
	case BackendBubblewrap:
		return runBubblewrapCommand(runCtx, cfg, req, workDir)
	case BackendWindows:
		return runWindowsSandboxCommand(runCtx, cfg, req, workDir)
	default:
		return CommandResult{}, &UnavailableError{Reason: "sandbox_backend_unsupported"}
	}
}

// protectedMetadataDirNames are the workspace directories no command may write
// into. They are exactly the places agent configuration and project skills
// live: forebrain loads instructions and skills out of .forebrain, .agents, .claude
// and .codex, so a command that could write there could rewrite the
// instructions the model is about to be given.
var protectedMetadataDirNames = []string{".agents", ".forebrain", ".claude", ".codex"}

// gitExecutionSurfaces are the paths inside a repository whose contents git
// turns into commands. Hooks are scripts git executes on ordinary operations,
// the config files carry keys that name a program to run (core.pager,
// core.sshCommand, core.hooksPath, filter.*.clean, alias.*), and .git/modules
// holds each submodule's own copy of both. A payload written there runs on the
// host with the user's full privileges the next time anyone runs git, outside
// the sandbox and without passing an approval, so these stay denied.
//
// The rest of .git is deliberately writable. Index locks, refs, objects and
// logs are what builds, tests and commits actually touch, and denying them
// turned every test run into an approval prompt. Nothing in an ordinary build
// writes the surfaces below: they change when someone deliberately runs git
// config, installs a hook manager, or updates a submodule, each worth its one
// approval.
var gitExecutionSurfaces = []string{"hooks", "config", "config.worktree", "modules"}

// protectedWritePaths returns the paths to deny writes to, resolved against
// every workspace root a command can be launched from.
func protectedWritePaths(cwd, originalCwd string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, rawRoot := range []string{cwd, originalCwd} {
		root := strings.TrimSpace(rawRoot)
		if root == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		for _, name := range protectedMetadataDirNames {
			out = appendUniquePath(out, filepath.Join(abs, name))
		}
		// The repository directory is <root>/.git for an ordinary checkout, and
		// a path named by that file for a worktree or submodule checkout, which
		// also shares a common directory with the repository it came from.
		gitDirs := append([]string{filepath.Join(abs, ".git")}, gitDirsFromWorktreeFile(abs)...)
		for _, dir := range gitDirs {
			for _, surface := range gitExecutionSurfaces {
				out = appendUniquePath(out, filepath.Join(dir, surface))
			}
		}
	}
	return out
}

// gitDirsFromWorktreeFile resolves the repository directory and the common
// directory a "gitdir:" file points at. A worktree of a repository elsewhere on
// disk resolves outside the workspace, where the writable roots already refuse
// the write; a submodule resolves back inside it, where this is what protects
// the submodule's hooks.
func gitDirsFromWorktreeFile(root string) []string {
	data, err := os.ReadFile(filepath.Join(root, ".git"))
	if err != nil {
		return nil
	}
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
		return nil
	}
	gitDir := strings.TrimSpace(line[len("gitdir:"):])
	if gitDir == "" {
		return nil
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(root, gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	out := []string{gitDir}
	if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		if raw := strings.TrimSpace(string(data)); raw != "" {
			common := filepath.Clean(raw)
			if !filepath.IsAbs(common) {
				common = filepath.Clean(filepath.Join(gitDir, raw))
			}
			if common != gitDir {
				out = append(out, common)
			}
		}
	}
	return out
}

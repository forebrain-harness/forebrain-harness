package safety

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
)

func TestDecideShell(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	d := m.Decide(cfg, ToolKindShell)
	if d.Mode != ModeSandboxed {
		t.Fatalf("expected sandboxed shell, got %+v", d)
	}
	if d.UnavailableReason != "" {
		if d.UseSandbox {
			t.Fatalf("expected unavailable sandbox to stay disabled, got %+v", d)
		}
	} else if !d.UseSandbox {
		t.Fatalf("expected sandboxed shell, got %+v", d)
	}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess
	d = m.Decide(cfg, ToolKindShell)
	if d.UseSandbox || d.Mode != ModeDangerFullAccess {
		t.Fatalf("expected host shell mode, got %+v", d)
	}
}

// A sandbox this machine cannot start is not a reason to make the command
// unavailable: the Windows backend reports the process was never created, and
// the manager runs the command on the host with the failure in the decision.
func TestSandboxStartFailureRunsTheCommandOnTheHost(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the fallback pins the Windows backend")
	}
	if reason := windowsSandboxUnavailableReason(); reason != "" {
		t.Skipf("this machine has no Windows sandbox API: %s", reason)
	}
	// Settle the cached shell-compatibility probe on "usable", so the request
	// reaches the sandbox starter instead of taking the MSYS fallback.
	_ = shellSandboxIncompatibleReason()
	previousReason := windowsShellCompat.reason
	windowsShellCompat.reason = ""
	t.Cleanup(func() { windowsShellCompat.reason = previousReason })

	previousRunner := sandboxCommandRunner
	sandboxCommandRunner = func(context.Context, BackendName, *appcfg.Root, CommandRequest, string) (CommandResult, error) {
		return CommandResult{}, &SandboxStartError{Reason: "windows_sandbox_start_failed", Err: errors.New("token refused")}
	}
	t.Cleanup(func() { sandboxCommandRunner = previousRunner })

	result, decision, err := NewManager().RunCommand(context.Background(), &appcfg.Root{
		SandboxMode: appcfg.SandboxModeWorkspaceWrite,
	}, CommandRequest{
		Command: "echo host-ran", ToolKind: ToolKindShell, Timeout: 10 * time.Second, WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if !strings.Contains(result.Stdout, "host-ran") {
		t.Fatalf("the command did not run on the host: stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}
	if decision.UseSandbox || decision.Reason != "sandbox_unavailable" || decision.UnavailableReason != "windows_sandbox_start_failed" {
		t.Fatalf("decision = %+v, want the host fallback with the start failure named", decision)
	}
}

func TestMissingSandboxConfigFailsClosed(t *testing.T) {
	decision := NewManager().DecideShellCommand(nil, "pwd", SandboxPermissionsUseDefault, ProfileWorkspaceWrite, false)
	if decision.UseSandbox || decision.Mode != ModeSandboxed || decision.Reason != "sandbox_unavailable" || decision.UnavailableReason == "" {
		t.Fatalf("missing config must not fall back to host execution: %+v", decision)
	}
}

func TestProfileForConfigRawOmissionFailsClosed(t *testing.T) {
	if got := ProfileForConfig(&appcfg.Root{}); got != ProfileReadOnly {
		t.Fatalf("raw omitted config profile = %q", got)
	}
	trusted := EffectiveConfig(appcfg.Root{}, ProjectContext{Project: Project{VersionControlled: true}, TrustLevel: LevelTrusted})
	if got := ProfileForConfig(&trusted); got != ProfileWorkspaceWrite {
		t.Fatalf("resolved trusted config profile = %q", got)
	}
	if got := ProfileForConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly}); got != ProfileReadOnly {
		t.Fatalf("explicit read-only profile = %q", got)
	}
}

func TestDecideShellCommandRequireEscalated(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	d := m.DecideShellCommand(cfg, "go test ./...", SandboxPermissionsRequireEscalated, ProfileWorkspaceWrite, false)
	if d.UseSandbox || d.Mode != ModeDangerFullAccess || d.Reason != "require_escalated" {
		t.Fatalf("expected escalated execution to use the host, got %+v", d)
	}
	if !d.RequiresPermission {
		t.Fatalf("expected escalated execution to require approval, got %+v", d)
	}
}

func TestUserShellAlwaysUsesFullAccess(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly}
	d := m.Decide(cfg, ToolKindUserShell)
	if d.UseSandbox || d.Mode != ModeDangerFullAccess || d.Reason != "user_shell" {
		t.Fatalf("user shell must use full access, got %+v", d)
	}
}

func TestDecideReportsUnavailableReasonWhenSandboxBackendMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The Windows backend is the process's own restricted token: it needs
		// no program on PATH, so emptying PATH cannot make it unavailable.
		t.Skip("the Windows sandbox backend needs no PATH program")
	}

	t.Setenv("PATH", "")
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	d := m.Decide(cfg, ToolKindShell)
	if !strings.Contains(d.UnavailableReason, "_not_found") {
		t.Fatalf("expected *_not_found, got %+v", d)
	}
}

func TestRunCommandReturnsExecutorTimingOnSuccessAndFailure(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess

	res, _, err := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf ok",
		WorkDir:  t.TempDir(),
		// A login shell has to start first (and on a loaded machine that is
		// seconds); this case pins the timing facts, not the startup cost.
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("success RunCommand: %v", err)
	}
	if !res.ExecutionTiming.Valid() {
		t.Fatalf("success timing invalid: %#v", res.ExecutionTiming)
	}

	res, _, err = m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "sleep 5",
		WorkDir:  t.TempDir(),
		Timeout:  50 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("expected command error")
	}
	if !res.ExecutionTiming.Valid() {
		t.Fatalf("failure timing invalid: %#v", res.ExecutionTiming)
	}
}

func TestRunCommandStreamsOutputBeforeCompletion(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess

	firstChunk := make(chan string, 1)
	done := make(chan CommandResult, 1)
	errs := make(chan error, 1)
	go func() {
		res, _, err := m.RunCommand(context.Background(), cfg, CommandRequest{
			ToolKind: ToolKindShell,
			Command:  "printf first; sleep 0.5; printf second >&2",
			WorkDir:  t.TempDir(),
			Timeout:  30 * time.Second,
			OnOutput: func(stream OutputStream, chunk []byte) {
				select {
				case firstChunk <- string(stream) + ":" + string(chunk):
				default:
				}
			},
		})
		done <- res
		errs <- err
	}()

	select {
	case got := <-firstChunk:
		if got != "stdout:first" {
			t.Fatalf("first streamed chunk = %q, want stdout:first", got)
		}
	case <-done:
		t.Fatal("command completed before its first output was streamed")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live command output")
	}

	res := <-done
	if err := <-errs; err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if res.Stdout != "first" || res.Stderr != "second" {
		t.Fatalf("complete output changed: stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
}

// A machine with no sandbox runs the command anyway: the backend being missing
// is a fact about the host, not a refusal (owner 2026-10-31, plan 215 §0.1).
// What a conversation may do is the permission engine's answer, made before
// this call.
func TestRunCommandRunsOnTheHostWhenTheBackendIsUnavailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The forced-unavailable seam drives the helper-based backends; the
		// Windows backend is present by construction.
		t.Skip("the Windows sandbox backend cannot be made unavailable this way")
	}

	t.Setenv("PATH", "")
	restore := SetSandboxAvailableForTest(false)
	defer restore()
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	res, decision, err := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf ran-uncontained",
		WorkDir:  t.TempDir(),
		Timeout:  10 * time.Second,
	})
	if decision.UnavailableReason == "" || decision.UseSandbox {
		t.Fatalf("decision = %+v, want an unusable sandbox and no containment", decision)
	}
	if err != nil {
		t.Fatalf("a missing backend must not fail the command: %v", err)
	}
	if res.Stdout != "ran-uncontained" {
		t.Fatalf("stdout = %q, want the command's own output", res.Stdout)
	}
}

func TestRunCommandUsesConfiguredProfileWhenRequestOmitsIt(t *testing.T) {
	t.Setenv("PATH", "")
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly}
	_, decision, _ := NewManager().RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "pwd",
		WorkDir:  t.TempDir(),
	})
	if decision.Profile != ProfileReadOnly {
		t.Fatalf("profile=%q want=%q", decision.Profile, ProfileReadOnly)
	}
}

func TestApplyRuntimeConfigToRequestCarriesCompleteFilesystemPolicy(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(root, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	depth := 2
	req, err := applyRuntimeConfigToRequest(CommandRequest{}, RuntimeConfig{
		Filesystem: FilesystemConfig{
			AllowRead:               []string{root},
			AllowWrite:              []string{filepath.Join(root, "out")},
			DenyRead:                []string{secret},
			DenyWrite:               []string{filepath.Join(root, "locked")},
			DenyReadPatterns:        []string{filepath.Join(root, "sec*")},
			GlobScanMaxDepth:        &depth,
			IncludePlatformDefaults: true,
		},
		NetworkEnabled: true,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, req.AdditionalReadablePaths, root)
	assertContains(t, req.AdditionalWritablePaths, filepath.Join(root, "out"))
	assertContains(t, req.DeniedReadablePaths, secret)
	assertContains(t, req.DeniedWritablePaths, filepath.Join(root, "locked"))
	assertContains(t, req.DeniedReadablePatterns, filepath.Join(root, "sec*"))
	if !req.IncludePlatformDefaults || !req.AllowNetwork {
		t.Fatalf("request=%+v", req)
	}
}

// A request that resolved its own write set must keep exactly that set. The
// caller that does this promotes a read-only request to the managed profile to
// name the exceptions to a strict boundary, and the configured workspace the
// boundary exists to exclude must not come back in through the merge.
func TestApplyRuntimeConfigToRequestKeepsAnExclusiveWriteSet(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	cache := filepath.Join(root, "cache", "go")
	locked := filepath.Join(root, "locked")
	runtimeCfg := RuntimeConfig{Filesystem: FilesystemConfig{
		AllowWrite: []string{workspace, filepath.Clean(os.TempDir())},
		AllowRead:  []string{root},
		DenyWrite:  []string{locked},
		DenyRead:   []string{locked},
	}}

	exclusive, err := applyRuntimeConfigToRequest(CommandRequest{
		AdditionalWritablePaths: []string{cache},
		ExclusiveWritablePaths:  true,
	}, runtimeCfg, root)
	if err != nil {
		t.Fatalf("applyRuntimeConfigToRequest: %v", err)
	}
	if len(exclusive.AdditionalWritablePaths) != 1 || exclusive.AdditionalWritablePaths[0] != cache {
		t.Fatalf("exclusive write set = %v, want just %q", exclusive.AdditionalWritablePaths, cache)
	}
	// Reads and denials are the boundary being kept, so they still apply.
	assertContains(t, exclusive.AdditionalReadablePaths, root)
	assertContains(t, exclusive.DeniedWritablePaths, locked)

	// Without the flag the configured roots are what the request runs with.
	inherited, err := applyRuntimeConfigToRequest(CommandRequest{
		AdditionalWritablePaths: []string{cache},
	}, runtimeCfg, root)
	if err != nil {
		t.Fatalf("applyRuntimeConfigToRequest: %v", err)
	}
	assertContains(t, inherited.AdditionalWritablePaths, cache)
	assertContains(t, inherited.AdditionalWritablePaths, workspace)
	assertContains(t, inherited.AdditionalWritablePaths, filepath.Clean(os.TempDir()))
}

func TestStatusReflectsSandboxMode(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	st := m.Status(cfg)
	if !st.EffectiveEnabled && st.UnavailableReason == "" {
		t.Fatalf("unexpected status flags: %+v", st)
	}
}

func TestStatusReportsSandboxSettingsLockedByPolicy(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	UpdateManagerWithLocalConfig(m, t.TempDir(), cfg, Snapshot{}, nil, t.TempDir())
	if st := m.Status(cfg); st.SettingsLocked {
		t.Fatalf("local settings alone must not lock sandbox UI: %+v", st)
	}

	m.UpdateConfig(cfg, []SourceSettings{{
		Source:      SourcePolicySettings,
		RootPath:    t.TempDir(),
		SandboxMode: appcfg.SandboxModeWorkspaceWrite,
	}}, Snapshot{}, t.TempDir(), t.TempDir(), t.TempDir(), nil)
	if st := m.Status(cfg); !st.SettingsLocked {
		t.Fatalf("policy sandbox settings must be reported as locked: %+v", st)
	}
}

func TestDoctorReportsPlatformAndWarnings(t *testing.T) {
	m := NewManager()
	rep := m.Doctor(&appcfg.Root{})
	if rep.Platform == "" {
		t.Fatalf("expected platform in doctor report: %+v", rep)
	}
	if rep.Backend == "" {
		t.Fatalf("expected backend in doctor report: %+v", rep)
	}
}

func TestUpdateConfigAndRefreshConfigCacheRuntimeConfig(t *testing.T) {
	m := NewManager()
	home := t.TempDir()
	cfg := &appcfg.Root{}
	cfg.SandboxWorkspaceWrite.WritableRoots = []string{"./cache"}
	snap := Snapshot{}
	rc := UpdateManagerWithLocalConfig(m, home, cfg, snap, nil, home)
	if len(rc.Filesystem.AllowWrite) == 0 {
		t.Fatalf("expected allow_write entries, got %+v", rc)
	}
	cfg.SandboxWorkspaceWrite.WritableRoots = []string{"./cache2"}
	rc = m.UpdateConfig(cfg, LocalConfigSources(home, cfg), snap, home, home, t.TempDir(), nil)
	refreshed := m.RefreshConfig()
	if len(refreshed.Filesystem.AllowWrite) == 0 || len(rc.Filesystem.AllowWrite) == 0 {
		t.Fatalf("expected refreshed runtime config, got rc=%+v refreshed=%+v", rc, refreshed)
	}
}

func TestStatusUsesCachedConfigWhenNilProvided(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	UpdateManagerWithLocalConfig(m, t.TempDir(), cfg, Snapshot{}, nil, t.TempDir())
	st := m.Status(nil)
	if st.Mode != ModeSandboxed {
		t.Fatalf("expected cached status to report sandboxed mode, got %+v", st)
	}
}

// TestRunHostCommandCancellation verifies that cancelling the context during
// a host shell command terminates the process group (including child processes)
// and returns the context error promptly, not after the child process finishes.
func TestRunHostCommandCancellation(t *testing.T) {
	if detectPlatform() != PlatformDarwin && detectPlatform() != PlatformLinux && detectPlatform() != PlatformWSL {
		t.Skip("process group cancel test requires Unix process groups")
	}
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess

	ctx, cancel := context.WithCancel(context.Background())
	// Run a command that spawns a grandchild that sleeps for a long time.
	// If process-group kill works, the cancel should return quickly (< 2s).
	// If only the direct shell is killed, Wait would block for the sleep.
	done := make(chan struct{})
	go func() {
		_, _, err := m.RunCommand(ctx, cfg, CommandRequest{
			ToolKind: ToolKindShell,
			Command:  "sh -c 'sleep 30 & sleep 30 & wait'",
			WorkDir:  t.TempDir(),
			Timeout:  60 * time.Second,
		})
		if err == nil {
			t.Error("expected cancellation error")
		} else if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got %v", err)
		}
		close(done)
	}()

	// Give the command a moment to start its children.
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case <-done:
		// Good — returned promptly.
	case <-time.After(5 * time.Second):
		t.Fatal("RunCommand did not return within 5s after cancellation — " +
			"child processes may not have been killed")
	}
}

// TestRunHostCommandCancellationBeforeStart verifies that when the context is
// already cancelled before the command starts, RunCommand returns immediately
// without executing anything.
func TestRunHostCommandCancellationBeforeStart(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel before RunCommand.

	_, _, err := m.RunCommand(ctx, cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf should-not-run",
		WorkDir:  t.TempDir(),
		Timeout:  10 * time.Second,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// TestRunHostCommandTimeout verifies that a timeout (DeadlineExceeded) is
// returned when the command exceeds its timeout and the process group is
// properly terminated.
func TestRunHostCommandTimeout(t *testing.T) {
	m := NewManager()
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeDangerFullAccess

	_, _, err := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "sleep 60",
		WorkDir:  t.TempDir(),
		Timeout:  100 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

// TestSandboxStatusLineReadsTheEffectiveStatus pins the /status sandbox row to
// the status /sandbox reports: a full-access configuration is never shown as
// enforced by the platform backend, and its mode — which already means "no
// sandbox" — is not repeated as "not enforced". A sandbox that should be
// running and cannot still names why.
func TestSandboxStatusLineReadsTheEffectiveStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		// An empty PATH does not disable the Windows backend (a restricted
		// token), so the "not enforced" line is unreachable there.
		t.Skip("the Windows sandbox backend is not driven by PATH")
	}

	full := &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}
	if got := SandboxStatusLine(full); got != "danger-full-access" {
		t.Fatalf("full access line = %q", got)
	}
	if got := SandboxModeLabel(full); got != string(appcfg.SandboxModeDangerFullAccess) {
		t.Fatalf("label = %q", got)
	}

	t.Setenv("PATH", "")
	blocked := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	if got := SandboxStatusLine(blocked); !strings.HasPrefix(got, "workspace-write not enforced: ") {
		t.Fatalf("unavailable sandbox line = %q, want the mode and the reason", got)
	}
}

// TestDenyListRequestKeepsItsBoundaryAcrossTheMerge pins the merge a batch
// task's boundary survives (plans/216): the configured read set joins a
// deny-list request without changing its meaning — the request already reads
// "/" — the write set stays the task workspace alone, the boundary roots reach
// the backend untouched, and the configured deny_read entry is still appended
// as a narrowing of the result.
func TestDenyListRequestKeepsItsBoundaryAcrossTheMerge(t *testing.T) {
	cwd := t.TempDir()
	runtimeCfg := RuntimeConfig{}
	runtimeCfg.Filesystem.AllowRead = []string{string(filepath.Separator)}
	runtimeCfg.Filesystem.AllowWrite = []string{cwd}
	runtimeCfg.Filesystem.DenyRead = []string{filepath.Join(cwd, "private")}
	workspace := filepath.Join(cwd, "tasks", "T", "1")
	home := filepath.Join(cwd, "home")

	merged, err := applyRuntimeConfigToRequest(CommandRequest{
		AdditionalWritablePaths: []string{workspace},
		ExclusiveWritablePaths:  true,
		AdditionalReadablePaths: []string{string(filepath.Separator)},
		DeniedReadableRoots:     []string{home},
		ReadableExceptions:      []string{workspace},
	}, runtimeCfg, cwd)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(merged.AdditionalWritablePaths) != 1 || merged.AdditionalWritablePaths[0] != workspace {
		t.Fatalf("writable = %#v, want only the task workspace", merged.AdditionalWritablePaths)
	}
	if len(merged.DeniedReadableRoots) != 1 || merged.DeniedReadableRoots[0] != filepath.Clean(home) {
		t.Fatalf("denied roots = %#v, want the boundary untouched", merged.DeniedReadableRoots)
	}
	if len(merged.ReadableExceptions) != 1 || merged.ReadableExceptions[0] != filepath.Clean(workspace) {
		t.Fatalf("exceptions = %#v, want the workspace", merged.ReadableExceptions)
	}
	if !containsPath(merged.DeniedReadablePaths, filepath.Join(cwd, "private")) {
		t.Fatalf("denied = %#v, want the configured deny kept", merged.DeniedReadablePaths)
	}
}

func containsPath(paths []string, want string) bool {
	want = filepath.Clean(want)
	for _, path := range paths {
		if filepath.Clean(path) == want {
			return true
		}
	}
	return false
}

// Loopback arrives through the same single resolution point as the network
// setting, so no backend has to reason about precedence (plans/357).
func TestApplyRuntimeConfigToRequestCarriesLoopback(t *testing.T) {
	root := t.TempDir()
	req, err := applyRuntimeConfigToRequest(CommandRequest{}, RuntimeConfig{NetworkLoopback: true}, root)
	if err != nil {
		t.Fatal(err)
	}
	if !req.AllowLoopback || req.AllowNetwork {
		t.Fatalf("request=%+v, want loopback only", req)
	}
	// A request that already asked for it keeps it.
	kept, err := applyRuntimeConfigToRequest(CommandRequest{AllowLoopback: true}, RuntimeConfig{}, root)
	if err != nil {
		t.Fatal(err)
	}
	if !kept.AllowLoopback {
		t.Fatalf("request=%+v, want the request's own loopback grant kept", kept)
	}
}

// Full network access implies loopback, so turning the loopback setting off
// cannot take localhost away from a command that may reach the internet.
func TestApplyRuntimeConfigToRequestNetworkEnabledSurvivesLoopbackOff(t *testing.T) {
	root := t.TempDir()
	req, err := applyRuntimeConfigToRequest(CommandRequest{}, RuntimeConfig{
		NetworkEnabled:  true,
		NetworkLoopback: false,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	if !req.AllowNetwork {
		t.Fatalf("request=%+v, want the network to stay on", req)
	}
}

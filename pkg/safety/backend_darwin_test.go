//go:build darwin

package safety

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

func TestNormalizeSeatbeltPathsIncludesPrivateVarVariant(t *testing.T) {
	paths := normalizeSeatbeltPaths([]string{"/var/folders/example/T"})

	assertContains(t, paths, filepath.Clean("/var/folders/example/T"))
	assertContains(t, paths, filepath.Clean("/private/var/folders/example/T"))
}

func TestNormalizeSeatbeltPathsIncludesEvalSymlinkVariant(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	testkit.SymlinkOrSkip(t, target, link)

	paths := normalizeSeatbeltPaths([]string{link})
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatalf("eval target: %v", err)
	}

	assertContains(t, paths, link)
	assertContains(t, paths, resolvedTarget)
}

func TestSeatbeltProfileAllowsDevNullWrites(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{Profile: ProfileReadOnly}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, `(allow file-write-data`) || !strings.Contains(profile, `(path "/dev/null")`) {
		t.Fatalf("expected /dev/null write allow in profile:\n%s", profile)
	}
}

func TestSeatbeltProfileEnforcesDenyRead(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		DeniedReadablePaths:     []string{"/etc/secret"},
		AdditionalReadablePaths: []string{"/etc", "/etc/secret/public"},
	}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/etc") (require-not (literal "/etc/secret")) (require-not (subpath "/etc/secret"))))`) {
		t.Fatalf("expected denied path excluded from its readable parent:\n%s", profile)
	}
	if !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/etc/secret/public")))`) {
		t.Fatalf("expected allow_read carve-out re-allowed:\n%s", profile)
	}
}

func TestSeatbeltProfileUsesClosedDefaultAndExplicitReadRoots(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:                 ProfileReadOnly,
		AdditionalReadablePaths: []string{"/etc/secret/public"},
	}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, "(deny default)") || !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/etc/secret/public")))`) {
		t.Fatalf("expected closed default with an explicit read root:\n%s", profile)
	}
}

func TestSeatbeltProfileAddsMinimalRuntimeAndDenyGlob(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:                 ProfileManaged,
		IncludePlatformDefaults: true,
		DeniedReadablePaths:     []string{"/etc/secret"},
		DeniedReadablePatterns:  []string{"/workspace/**/.env"},
	}, "/workspace")
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, `(subpath "/usr/lib")`) {
		t.Fatalf("expected minimal runtime reads:\n%s", profile)
	}
	if !strings.Contains(profile, `(deny file-read* (regex #"^/workspace/(.*/)?\.env$"))`) {
		t.Fatalf("expected deny glob regex:\n%s", profile)
	}
	if !strings.Contains(profile, `(allow file-write* (require-all (subpath "/tmp")`) {
		t.Fatalf("expected minimal runtime scratch write access:\n%s", profile)
	}
	if !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/etc") (require-not (literal "/etc/secret")) (require-not (subpath "/etc/secret"))))`) {
		t.Fatalf("expected explicit deny to narrow platform default roots:\n%s", profile)
	}
}

func TestDarwinSeatbeltIntegrationReleaseGate(t *testing.T) {
	if os.Getenv("FOREBRAIN_SANDBOXRT_INTEGRATION") != "1" {
		t.Skip("set FOREBRAIN_SANDBOXRT_INTEGRATION=1 to run live sandbox-exec checks")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skipf("sandbox-exec unavailable: %v", err)
	}
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	m := NewManager()
	workDir := t.TempDir()
	blockedDir := filepath.Join(workDir, "blocked")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatalf("mkdir blocked: %v", err)
	}
	tmpFile := filepath.Join(os.TempDir(), "forebrain-seatbelt-integration-"+time.Now().Format("20060102150405.000000000")+".txt")
	defer os.Remove(tmpFile)

	cwdRes, cwdDecision, cwdErr := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf ok > allowed.txt",
		WorkDir:  workDir,
		Timeout:  15 * time.Second,
	})
	if cwdErr != nil || !cwdDecision.UseSandbox || cwdRes.ExitCode != 0 {
		t.Fatalf("cwd write failed: decision=%+v res=%+v err=%v", cwdDecision, cwdRes, cwdErr)
	}
	if data, err := os.ReadFile(filepath.Join(workDir, "allowed.txt")); err != nil || strings.TrimSpace(string(data)) != "ok" {
		t.Fatalf("cwd write content mismatch: data=%q err=%v", data, err)
	}

	// The project's own repository metadata is an ordinary part of the
	// workspace: git has to take index locks and move refs for builds, tests and
	// commits, so a .git write must succeed inside the sandbox without an
	// escalation prompt. The places git executes from — its hooks and config —
	// and the agent configuration directories stay denied.
	if err := os.MkdirAll(filepath.Join(workDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	gitRes, gitDecision, gitErr := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf lock > .git/index.lock",
		WorkDir:  workDir,
		Timeout:  15 * time.Second,
	})
	if gitErr != nil || !gitDecision.UseSandbox || gitRes.ExitCode != 0 {
		t.Fatalf(".git write failed: decision=%+v res=%+v err=%v", gitDecision, gitRes, gitErr)
	}
	if data, err := os.ReadFile(filepath.Join(workDir, ".git", "index.lock")); err != nil || strings.TrimSpace(string(data)) != "lock" {
		t.Fatalf(".git write content mismatch: data=%q err=%v", data, err)
	}

	for _, blocked := range []string{".git/hooks/pre-commit", ".git/config", ".forebrain/skill.md"} {
		blockedRes, blockedDecision, blockedErr := m.RunCommand(context.Background(), cfg, CommandRequest{
			ToolKind: ToolKindShell,
			Command:  "printf evil > " + blocked,
			WorkDir:  workDir,
			Timeout:  15 * time.Second,
		})
		if blockedDecision.UseSandbox && blockedRes.ExitCode == 0 {
			t.Fatalf("write to %s was not blocked: decision=%+v res=%+v err=%v", blocked, blockedDecision, blockedRes, blockedErr)
		}
	}

	tmpRes, tmpDecision, tmpErr := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "printf tmpok > " + shellQuote(tmpFile),
		WorkDir:  workDir,
		Timeout:  15 * time.Second,
	})
	if tmpErr != nil || !tmpDecision.UseSandbox || tmpRes.ExitCode != 0 {
		t.Fatalf("tmp write failed: decision=%+v res=%+v err=%v", tmpDecision, tmpRes, tmpErr)
	}
	if data, err := os.ReadFile(tmpFile); err != nil || strings.TrimSpace(string(data)) != "tmpok" {
		t.Fatalf("tmp write content mismatch: data=%q err=%v", data, err)
	}

	denyRes, denyDecision, denyErr := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind:            ToolKindShell,
		Command:             "printf blocked > blocked/nope.txt",
		WorkDir:             workDir,
		Timeout:             15 * time.Second,
		DeniedWritablePaths: []string{blockedDir},
	})
	var denied *DeniedError
	if !errors.As(denyErr, &denied) || !denyDecision.UseSandbox || denyRes.ExitCode == 0 {
		t.Fatalf("deny write did not fail as expected: decision=%+v res=%+v err=%v", denyDecision, denyRes, denyErr)
	}
	if _, err := os.Stat(filepath.Join(blockedDir, "nope.txt")); err == nil {
		t.Fatalf("deny write created blocked file")
	}

	netRes, netDecision, netErr := m.RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "curl -I https://example.com -m 5",
		WorkDir:  workDir,
		Timeout:  15 * time.Second,
	})
	if !netDecision.UseSandbox || netRes.ExitCode == 0 {
		t.Fatalf("default network was not blocked: decision=%+v res=%+v err=%v", netDecision, netRes, netErr)
	}

}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// A live seatbelt proves the network classification end to end: with
// network_access off, a real curl reports a name it cannot resolve, and the run
// is classified as sandbox-denied — so the shell tool can offer to run the same
// command outside the sandbox instead of handing the model a bare network error.
func TestDarwinSeatbeltIntegrationNetworkDenialIsClassified(t *testing.T) {
	if os.Getenv("FOREBRAIN_SANDBOXRT_INTEGRATION") != "1" {
		t.Skip("set FOREBRAIN_SANDBOXRT_INTEGRATION=1 to run live sandbox-exec checks")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skipf("sandbox-exec unavailable: %v", err)
	}
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	cfg.SandboxWorkspaceWrite.NetworkAccess = appcfg.BoolPtr(false)
	res, decision, err := NewManager().RunCommand(context.Background(), cfg, CommandRequest{
		ToolKind: ToolKindShell,
		// The shell chain the model usually writes: it absorbs the failure, so
		// the exit status alone says nothing about what happened.
		Command: "curl -sS -m 4 -o /dev/null https://example.com || echo NETFAIL",
		WorkDir: t.TempDir(),
		Timeout: 30 * time.Second,
	})
	if !decision.UseSandbox || !decision.NetworkBlocked {
		t.Fatalf("expected a sandboxed run with no network: decision=%+v", decision)
	}
	if !IsLikelySandboxDenied(decision, res) {
		t.Fatalf("network failure was not classified as a denial: exit=%d out=%q err=%v", res.ExitCode, res.AggregatedOutput, err)
	}
	if got := SandboxDenialDetail(decision, res); !strings.Contains(got, "Could not resolve host") {
		t.Fatalf("denial detail = %q, want the resolver failure line", got)
	}

	// The same command with the network allowed is a plain failure, not a denial.
	allowed := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	allowed.SandboxWorkspaceWrite.NetworkAccess = appcfg.BoolPtr(true)
	okRes, okDecision, _ := NewManager().RunCommand(context.Background(), allowed, CommandRequest{
		ToolKind: ToolKindShell,
		Command:  "curl -sS -m 10 -o /dev/null -w '%{http_code}' https://example.com",
		WorkDir:  t.TempDir(),
		Timeout:  30 * time.Second,
	})
	if okDecision.NetworkBlocked || IsLikelySandboxDenied(okDecision, okRes) {
		t.Fatalf("an allowed network was reported as blocked: decision=%+v out=%q", okDecision, okRes.AggregatedOutput)
	}
}

// seatbeltWriteAllowLines returns the profile's write-allow lines that grant
// path, in any spelling the profile may use for it. A path that only appears
// inside a rule's require-not clause is a denial rather than a grant, so those
// clauses are removed before matching.
func seatbeltWriteAllowLines(profile, path string) []string {
	var out []string
	for _, line := range strings.Split(profile, "\n") {
		if !strings.HasPrefix(line, "(allow file-write*") {
			continue
		}
		stripped := line
		for _, spelling := range normalizeSeatbeltPaths([]string{path}) {
			quoted := `"` + spelling + `"`
			stripped = strings.ReplaceAll(stripped, "(require-not (literal "+quoted+"))", "")
			stripped = strings.ReplaceAll(stripped, "(require-not (subpath "+quoted+"))", "")
			if strings.Contains(stripped, quoted) {
				out = append(out, line)
				break
			}
		}
	}
	return out
}

// TestBatchSeatbeltHasNoWholeHomeOrTmpWrite pins the profile a batch request
// produces (plans/150, plans/216): the whole filesystem stays readable, the
// task workspace is writable, the Forebrain home it was carved out of is
// neither read nor written apart from the named exceptions, and no system temp
// space is writable.
func TestBatchSeatbeltHasNoWholeHomeOrTmpWrite(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "tasks", "T", "1")
	home := "/Users/batch-task-home"
	skillRoot := filepath.Join(home, "skills", "demo")
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:                 ProfileWorkspaceWrite,
		AdditionalWritablePaths: []string{workspace},
		ExclusiveWritablePaths:  true,
		AdditionalReadablePaths: []string{string(filepath.Separator)},
		DeniedReadableRoots:     []string{home},
		ReadableExceptions:      []string{workspace, skillRoot},
		IncludePlatformDefaults: true,
		AllowNetwork:            true,
	}, workspace)
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if lines := seatbeltWriteAllowLines(profile, workspace); len(lines) == 0 {
		t.Fatalf("expected the task workspace to stay writable:\n%s", profile)
	}
	if lines := seatbeltWriteAllowLines(profile, home); len(lines) != 0 {
		t.Fatalf("the home must not be writable:\n%s", strings.Join(lines, "\n"))
	}
	for _, path := range []string{os.TempDir(), "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"} {
		if lines := seatbeltWriteAllowLines(profile, path); len(lines) != 0 {
			t.Fatalf("%s must not be writable for a batch task:\n%s", path, strings.Join(lines, "\n"))
		}
	}
	if !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/usr/lib")`) {
		t.Fatalf("expected the OS runtime to stay readable:\n%s", profile)
	}
	if !strings.Contains(profile, `(allow file-read* file-test-existence (require-all (subpath "/etc")`) {
		t.Fatalf("expected /etc to stay readable:\n%s", profile)
	}
}

// TestBatchSeatbeltWorkspaceUnderTmpRemainsWritable pins the other half: a task
// workspace that happens to live under a temp root keeps its own exact write
// rule while the temp root around it stays unwritable, which is why the fix is
// to drop the temp grants instead of denying the parent directory.
func TestBatchSeatbeltWorkspaceUnderTmpRemainsWritable(t *testing.T) {
	workspace := filepath.Join("/tmp", "batch-tasks", "tasks", "T", "1")
	exclusive, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:                 ProfileWorkspaceWrite,
		AdditionalWritablePaths: []string{workspace},
		ExclusiveWritablePaths:  true,
		AdditionalReadablePaths: []string{workspace},
		IncludePlatformDefaults: true,
	}, workspace)
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if lines := seatbeltWriteAllowLines(exclusive, workspace); len(lines) == 0 {
		t.Fatalf("expected the workspace under /tmp to stay writable:\n%s", exclusive)
	}
	if lines := seatbeltWriteAllowLines(exclusive, "/tmp"); len(lines) != 0 {
		t.Fatalf("the parent /tmp must not be writable:\n%s", strings.Join(lines, "\n"))
	}

	// The same request without the exclusive bits is the ordinary workspace-write
	// profile, which keeps its scratch grants: the difference is the exclusive
	// flag, not a global removal.
	ordinary, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:                 ProfileWorkspaceWrite,
		AdditionalWritablePaths: []string{workspace},
		AdditionalReadablePaths: []string{workspace},
		IncludePlatformDefaults: true,
	}, workspace)
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if lines := seatbeltWriteAllowLines(ordinary, "/tmp"); len(lines) == 0 {
		t.Fatalf("an ordinary workspace-write profile keeps its /tmp write grant:\n%s", ordinary)
	}
}

// Full network access already includes localhost, so the loopback rules must
// never be emitted beside it (plans/357).
func TestSeatbeltProfileAllowsNetworkWithoutLoopbackRules(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:       ProfileWorkspaceWrite,
		AllowNetwork:  true,
		AllowLoopback: true,
	}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, "(allow network-outbound)") {
		t.Fatalf("expected full network access:\n%s", profile)
	}
	if strings.Contains(profile, seatbeltLoopbackPolicy) {
		t.Fatalf("loopback rules were emitted beside full network access:\n%s", profile)
	}
}

// A command that may not reach the internet may still reach a server the same
// sandbox started (plans/357): the profile grants binding and local traffic and
// nothing else.
func TestSeatbeltProfileAllowsLoopbackWithoutInternet(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{
		Profile:       ProfileWorkspaceWrite,
		AllowLoopback: true,
	}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, seatbeltLoopbackPolicy) {
		t.Fatalf("expected the loopback rules:\n%s", profile)
	}
	if strings.Contains(profile, "(allow network-outbound)\n") {
		t.Fatalf("an unfiltered outbound grant reached a loopback-only profile:\n%s", profile)
	}
	// The rules a network client needs to resolve names must not come with it:
	// a literal 127.0.0.1 resolves nothing, and these grants are what reaching
	// the internet needs.
	if strings.Contains(profile, "com.apple.networkd") || strings.Contains(profile, "DNSConfiguration") {
		t.Fatalf("platform network services reached a loopback-only profile:\n%s", profile)
	}
}

func TestSeatbeltProfileDeniesBothNetworks(t *testing.T) {
	profile, err := seatbeltProfile(&appcfg.Root{}, CommandRequest{Profile: ProfileWorkspaceWrite}, t.TempDir())
	if err != nil {
		t.Fatalf("seatbeltProfile: %v", err)
	}
	for _, rule := range []string{"(allow network-outbound)\n", "local ip", "remote ip"} {
		if strings.Contains(profile, rule) {
			t.Fatalf("a no-network profile granted %q:\n%s", rule, profile)
		}
	}
}

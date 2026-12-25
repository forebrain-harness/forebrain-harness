package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// POST /admin/shutdown is what `forebrain gateway stop` calls: the route
// answers 202 and ends Run without waiting for a signal.
func TestAdminShutdownEndpointEndsRun(t *testing.T) {
	srv := NewRestServer("127.0.0.1:0")
	attachAdminShutdownRoute(srv)

	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(func(a net.Addr) { addrCh <- a.String() })
	}()
	var addr string
	select {
	case addr = <-addrCh:
	case err := <-errCh:
		t.Fatalf("Run returned before it was ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run never became ready")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post("http://"+addr+"/admin/shutdown", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /admin/shutdown: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("body = %q, want %q", body, `{"ok":true}`)
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5s of POST /admin/shutdown")
	}
}

func TestRestServerRunReportsBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer ln.Close()

	srv := NewRestServer(ln.Addr().String())
	err = srv.Run(nil)
	if err == nil {
		t.Fatal("Run on a busy port must return an error")
	}
	if !strings.Contains(err.Error(), "gateway listen on") {
		t.Fatalf("error = %q, want it to name the listen failure", err)
	}
}

func bannerAddr(t *testing.T, s string) net.Addr {
	t.Helper()
	addr, err := net.ResolveTCPAddr("tcp", s)
	if err != nil {
		t.Fatalf("resolve %s: %v", s, err)
	}
	return addr
}

func TestWriteStartupBannerGolden(t *testing.T) {
	var buf bytes.Buffer
	writeStartupBanner(&buf, startupBanner{
		Version:     "v0.3.0",
		Addr:        bannerAddr(t, "127.0.0.1:6060"),
		SignInToken: "tok",
		WebUI:       true,
	})

	want := bannerArt +
		"Forebrain Harness Gateway v0.3.0\n" +
		"\n" +
		"Web UI       http://127.0.0.1:6060/\n" +
		"Sign in      http://127.0.0.1:6060/login#token=tok\n" +
		"Token        tok\n" +
		"Listening on http://127.0.0.1:6060\n"
	if buf.String() != want {
		t.Fatalf("banner mismatch:\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
}

// A configured token is free text; the link must carry it so the sign-in
// page's decodeURIComponent (which, like PathUnescape, decodes only %XX)
// reads back exactly the token, with nothing cutting the fragment short.
func TestSignInFragmentValueRoundTripsFreeTextTokens(t *testing.T) {
	for _, token := range []string{"tok", "a&b#c", "100% sure", "x+y=z", "日本"} {
		encoded := signInFragmentValue(token)
		if strings.ContainsAny(encoded, "&# +") {
			t.Fatalf("encoded %q = %q still carries a fragment delimiter", token, encoded)
		}
		decoded, err := url.PathUnescape(encoded)
		if err != nil || decoded != token {
			t.Fatalf("round trip %q -> %q -> %q (%v)", token, encoded, decoded, err)
		}
	}
}

func TestWriteStartupBannerOmitsSignInWithoutToken(t *testing.T) {
	var buf bytes.Buffer
	writeStartupBanner(&buf, startupBanner{
		Version: "v0.3.0",
		Addr:    bannerAddr(t, "127.0.0.1:6060"),
	})
	if strings.Contains(buf.String(), "Sign in") || strings.Contains(buf.String(), "Token  ") {
		t.Fatalf("banner must omit the sign-in and token lines without a token:\n%s", buf.String())
	}
	// Captured output still says a token is required, without carrying one.
	if !strings.Contains(buf.String(), "Auth         token\n") {
		t.Fatalf("banner must name the auth mode when it prints no token:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "Web UI") {
		t.Fatalf("banner must omit the Web UI line when no UI is served:\n%s", buf.String())
	}
}

func TestWriteStartupBannerUnspecifiedHost(t *testing.T) {
	var buf bytes.Buffer
	writeStartupBanner(&buf, startupBanner{
		Version: "v0.3.0",
		Addr:    bannerAddr(t, "0.0.0.0:6060"),
		WebUI:   true,
	})
	if !strings.Contains(buf.String(), "Web UI       http://127.0.0.1:6060/") {
		t.Fatalf("clickable URLs must use 127.0.0.1 for an unspecified bind:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "Listening on http://0.0.0.0:6060") {
		t.Fatalf("the listening line must name the actual bind address:\n%s", buf.String())
	}
}

func TestWriteStartupBannerNoVersion(t *testing.T) {
	var buf bytes.Buffer
	writeStartupBanner(&buf, startupBanner{
		Addr: bannerAddr(t, "127.0.0.1:6060"),
	})
	if !strings.Contains(buf.String(), "Forebrain Harness Gateway\n") {
		t.Fatalf("version-less banner must still name the product:\n%s", buf.String())
	}
}

func TestFS(t *testing.T) {
	fsys, ok := FS()
	if fsys == nil {
		t.Fatal("FS returned nil filesystem")
	}
	if !ok {
		t.Skip("frontend not built (placeholder only); skipping embedded asset checks")
	}
	// When the frontend is built, index.html and the assets dir must be present.
	if _, err := fs.Stat(fsys, "index.html"); err != nil {
		t.Fatalf("index.html missing from embedded FS: %v", err)
	}
	entries, err := fs.ReadDir(fsys, "assets")
	if err != nil {
		t.Fatalf("assets dir missing from embedded FS: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("embedded assets dir is empty")
	}
}

// --- gateway status/stop person-readable output ---

// useGatewayTestHome points the process config at an isolated home whose
// forebrain.yaml sets the gateway HTTP address, resetting the process-level
// Resolve cache around the test (it is global state).
func useGatewayTestHome(t *testing.T, addr string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "forebrain.yaml"),
		[]byte("gateway:\n  http_addr: \""+addr+"\"\n"), 0o600); err != nil {
		t.Fatalf("write test config: %v", err)
	}
	t.Setenv("FOREBRAIN_HOME", dir)
	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
}

// warmResolve loads the isolated home's config once, before the output under
// test runs, so startup-time resolve work cannot leak into the probe-path
// silence assertions.
func warmResolve(t *testing.T) {
	t.Helper()
	if _, err := process.Resolve(); err != nil {
		t.Fatalf("resolve test home: %v", err)
	}
}

// captureDefaultSlog records everything logged through the default logger,
// restoring the previous one on cleanup.
func captureDefaultSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	return captureDefaultSlogAt(t, slog.LevelInfo)
}

// captureDefaultSlogAt is captureDefaultSlog down to level: the access log
// reports a successful read at DEBUG (plan 285), so a test about which
// requests were reported has to keep DEBUG records.
func captureDefaultSlogAt(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// refusedAddr returns a loopback address verified to refuse connections.
// Binding :0 and closing only *hopes* the port stays free: under the full
// parallel test run (make test), sibling package binaries churn ephemeral
// ports and can grab the candidate between the close and the probe, turning
// the "not running" fixture into a flake. So each candidate is verified by
// dialing it: only an address whose dial fails with ECONNREFUSED is returned.
func refusedAddr(t *testing.T) string {
	t.Helper()
	const attempts = 8
	for i := 0; i < attempts; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("open probe port: %v", err)
		}
		addr := ln.Addr().String()
		if err := ln.Close(); err != nil {
			t.Fatalf("close probe port: %v", err)
		}
		conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if err == nil {
			// Another process grabbed the port between close and dial.
			_ = conn.Close()
			continue
		}
		if refusedDialError(err) {
			return addr
		}
		// Unexpected dial failure (e.g. timeout): try a fresh candidate.
	}
	t.Fatalf("no loopback candidate refused a dial in %d attempts", attempts)
	return ""
}

// refusedDialError reports a dial the peer refused. Windows delivers errno
// 10061 (WSAECONNREFUSED), which is not syscall.ECONNREFUSED on that platform.
func refusedDialError(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
}

func TestGatewayHealthTextNotRunning(t *testing.T) {
	addr := refusedAddr(t)
	useGatewayTestHome(t, addr)
	warmResolve(t)
	logs := captureDefaultSlog(t)

	var out bytes.Buffer
	if err := GatewayHealthText(context.Background(), &out); err != nil {
		t.Fatalf("GatewayHealthText: %v", err)
	}
	want := "Gateway is not running (optional — the terminal works without it).\n" +
		"  Address    http://" + addr + "\n" +
		"  Reach      nothing is listening on " + addr + "\n" +
		"  Start it with `forebrain gateway start`\n"
	if out.String() != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
	if logs.Len() > 0 {
		t.Fatalf("a not-running probe is the command's answer, not a log event; got:\n%s", logs.String())
	}
}

func TestGatewayHealthTextRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	useGatewayTestHome(t, addr)
	warmResolve(t)

	var out bytes.Buffer
	if err := GatewayHealthText(context.Background(), &out); err != nil {
		t.Fatalf("GatewayHealthText: %v", err)
	}
	want := "Gateway is running.\n" +
		"  Address    http://" + addr + "\n" +
		"  Health     ok (HTTP 200)\n" +
		"  Web UI     http://" + addr + "/\n"
	if out.String() != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
}

func TestGatewayHealthTextUnhealthyStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	useGatewayTestHome(t, addr)
	warmResolve(t)

	var out bytes.Buffer
	if err := GatewayHealthText(context.Background(), &out); err != nil {
		t.Fatalf("GatewayHealthText: %v", err)
	}
	want := "Gateway is reachable but the health check failed.\n" +
		"  Address    http://" + addr + "\n" +
		"  Health     HTTP 500\n"
	if out.String() != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
}

func TestGatewayShutdownRequestNotRunning(t *testing.T) {
	addr := refusedAddr(t)
	useGatewayTestHome(t, addr)
	warmResolve(t)
	logs := captureDefaultSlog(t)

	var out bytes.Buffer
	if err := GatewayShutdownRequest(context.Background(), &out); err != nil {
		t.Fatalf("GatewayShutdownRequest: %v", err)
	}
	want := "Gateway is not running — nothing to stop.\n" +
		"  Address    http://" + addr + "\n" +
		"  Reach      nothing is listening on " + addr + "\n"
	if out.String() != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
	if logs.Len() > 0 {
		t.Fatalf("a not-running probe is the command's answer, not a log event; got:\n%s", logs.String())
	}
}

func TestGatewayShutdownRequestAccepted(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	useGatewayTestHome(t, addr)
	warmResolve(t)

	var out bytes.Buffer
	if err := GatewayShutdownRequest(context.Background(), &out); err != nil {
		t.Fatalf("GatewayShutdownRequest: %v", err)
	}
	want := "Shutdown requested — the gateway at http://" + addr + " is stopping.\n"
	if out.String() != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
	if gotMethod != http.MethodPost || gotPath != "/admin/shutdown" {
		t.Fatalf("probe hit %s %s, want POST /admin/shutdown", gotMethod, gotPath)
	}
}

type fakeTimeoutError struct{}

func (fakeTimeoutError) Error() string   { return "probe timed out" }
func (fakeTimeoutError) Timeout() bool   { return true }
func (fakeTimeoutError) Temporary() bool { return true }

func TestReachOutcomeClassification(t *testing.T) {
	refused, reason := reachOutcome(
		fmt.Errorf("Get %q: %w", "http://127.0.0.1:6060/healthz", syscall.ECONNREFUSED),
		"127.0.0.1:6060")
	if !refused || reason != "nothing is listening on 127.0.0.1:6060" {
		t.Fatalf("ECONNREFUSED → (%v, %q), want (true, %q)", refused, reason, "nothing is listening on 127.0.0.1:6060")
	}

	wantTimeout := fmt.Sprintf("no response within %ds", int(gatewayProbeTimeout.Seconds()))
	refused, reason = reachOutcome(fakeTimeoutError{}, "127.0.0.1:6060")
	if refused || reason != wantTimeout {
		t.Fatalf("timeout → (%v, %q), want (false, %q)", refused, reason, wantTimeout)
	}

	refused, reason = reachOutcome(errors.New("weird probe failure"), "127.0.0.1:6060")
	if refused || reason != "weird probe failure" {
		t.Fatalf("passthrough → (%v, %q), want (false, %q)", refused, reason, "weird probe failure")
	}
}

func TestDisplayBaseURLMatchesDisplayHost(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{addr: "0.0.0.0:6060", want: "http://127.0.0.1:6060"},
		{addr: ":6060", want: "http://127.0.0.1:6060"},
		{addr: "[::]:6060", want: "http://127.0.0.1:6060"},
		{addr: "127.0.0.1:6060", want: "http://127.0.0.1:6060"},
		{addr: "localhost", want: "http://localhost"}, // no port: passthrough
	}
	for _, tc := range cases {
		if got := displayBaseURL(tc.addr); got != tc.want {
			t.Fatalf("displayBaseURL(%q) = %q, want %q", tc.addr, got, tc.want)
		}
		// displayHost is the single mapping source; the URL must agree with it.
		if got, want := displayBaseURL(tc.addr), "http://"+displayHost(tc.addr); got != want {
			t.Fatalf("displayBaseURL(%q) = %q, want %q (displayHost agreement)", tc.addr, got, want)
		}
	}
}

// The server's own error reports — a panicking handler's stack among them —
// are wired through slog at construction time, not left on raw stderr.
func TestNewRestServerRoutesHTTPErrorsThroughSlog(t *testing.T) {
	if NewRestServer("127.0.0.1:0").ErrorLog == nil {
		t.Fatal("ErrorLog = nil, want the server's error reports routed through slog")
	}
}

// ---- savepoint end-to-end (plan 565) ----
// These tests drive the whole stack the way a turn does: a shell tool writes
// files under a stamped conversation context, the ledger records them, and
// the rewind engine restores the savepoint — over a git work tree and a
// plain directory alike.

// savepointFixture is one conversation with everything the rewind engine and
// the shell tool need: a real state store, a project bound to the session,
// and a tool state whose history dir and recorder are wired to it.
type savepointFixture struct {
	ctx      context.Context
	db       *sql.DB
	store    *state.SessionStore
	projects *state.ProjectStore
	tools    *tool.State
	eng      *turn.RewindStore
	root     string
	sid      string
}

func setupSavepointSession(t *testing.T, projectType string, nonGit bool) *savepointFixture {
	t.Helper()
	if !nonGit {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not available")
		}
	}
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	projects := state.NewProjectStore(db, "main")
	root := t.TempDir()
	// One spelling for everything: git and the snapshot walker both report
	// the symlink-resolved root (macOS /var -> /private/var).
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if !nonGit {
		gitRun := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		gitRun("init", "-q")
		gitRun("config", "user.email", "t@t")
		gitRun("config", "user.name", "t")
		if err := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun("add", "-A")
		gitRun("commit", "-qm", "init")
	}
	sid := "s-save-" + strings.ReplaceAll(t.Name(), "/", "-")
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	project, err := projects.Create(ctx, state.CreateProjectInput{Name: "p-" + sid, Root: root, ProjectType: projectType})
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, sid, project.ID); err != nil {
		t.Fatal(err)
	}
	// Freeze the session's project type the way session creation does.
	if _, err := db.ExecContext(ctx, `UPDATE fb_sessions SET project_type=? WHERE id=?`, projectType, sid); err != nil {
		t.Fatal(err)
	}

	tools := tool.NewState(root)
	tools.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	tools.SetFileChangeRecorder(store)
	eng := &turn.RewindStore{Store: store, Runs: &state.RunStore{DB: db}, Snap: tools, ProjectType: projectType, ProjectRoot: root}
	t.Cleanup(tool.CloseShellDiffRepos)
	return &savepointFixture{ctx: ctx, db: db, store: store, projects: projects, tools: tools, eng: eng, root: root, sid: sid}
}

// turnCtx stamps a user turn's context the way the runner does, so the shell
// tool's ledger rows carry the conversation and the anchor.
func (f *savepointFixture) turnCtx(t *testing.T, anchor int64) context.Context {
	t.Helper()
	return tool.WithTurnAnchorMessageID(tool.WithConversationSessionID(
		tool.WithProjectRoot(tool.WithProjectType(context.Background(), f.eng.ProjectType), f.root), f.sid), anchor)
}

// appendUser appends one visible user message, the anchor a turn records
// against.
func (f *savepointFixture) appendUser(t *testing.T, text string) int64 {
	t.Helper()
	id, err := f.store.AppendMessageForRun(f.ctx, f.sid, "", "user", text, "", "", state.MessageExecTiming{})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// runShell runs one command through the real shell tool with the fixture's
// own tool state, so its writes land in the ledger the rewind reads.
func (f *savepointFixture) runShell(t *testing.T, ctx context.Context, command string) (string, error) {
	t.Helper()
	shellTool, err := tool.NewShellTool(f.tools, &tool.AgentToolRuntime{
		Home: t.TempDir(),
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	out, err := shellTool.Handle(ctx, `{"command":`+mustJSONString(t, command)+`}`)
	text := ""
	if out != nil {
		text, _ = out.(string)
	}
	return text, err
}

func mustJSONString(t *testing.T, v string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRewindSavepointShellEndToEnd(t *testing.T) {
	cases := []struct {
		name       string
		projectTyp string
		nonGit     bool
	}{
		{name: "non-git coding", projectTyp: state.ProjectTypeCoding, nonGit: true},
		{name: "non-git office", projectTyp: state.ProjectTypeOffice, nonGit: true},
		{name: "git coding", projectTyp: state.ProjectTypeCoding, nonGit: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setupSavepointSession(t, tc.projectTyp, tc.nonGit)
			existing := filepath.Join(f.root, "existing.sh")
			if err := os.WriteFile(existing, []byte("old\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			u1 := f.appendUser(t, "first task")
			ctx1 := f.turnCtx(t, u1)
			// Turn M1's shell: create three files, one executable.
			if _, err := f.runShell(t, ctx1, "printf 'line1\\n' > made.txt && printf 'echo hi\\n' > script.sh && chmod 755 script.sh"); err != nil {
				t.Fatalf("turn 1 shell: %v", err)
			}
			if tc.nonGit {
				if _, err := os.Stat(filepath.Join(f.root, ".git")); !os.IsNotExist(err) {
					t.Fatalf("the standalone watcher must never create <root>/.git: stat err = %v", err)
				}
			}

			u2 := f.appendUser(t, "second task")
			ctx2 := f.turnCtx(t, u2)
			// Turn M2's shell: extend, overwrite, create, and strip the
			// executable bit; a failing command still records its write.
			if _, err := f.runShell(t, ctx2, "echo line2 >> made.txt && printf 'changed\\n' > existing.sh && echo extra > extra.txt && printf 'dirty\\n' > dirty.txt && chmod 644 script.sh"); err != nil {
				t.Fatalf("turn 2 shell: %v", err)
			}
			if _, err := f.runShell(t, ctx2, "printf 'more\\n' > fail.txt; exit 3"); err != nil {
				t.Logf("failing command returned: %v (its writes still land)", err)
			}

			preview, err := turn.PreviewRewind(f.ctx, f.eng, f.sid, u2)
			if err != nil {
				t.Fatal(err)
			}
			if !preview.SavepointSupported {
				t.Fatal("a live project root must support the savepoint")
			}
			names := func(files []turn.RewindFile) map[string]bool {
				out := map[string]bool{}
				for _, file := range files {
					out[file.Path] = true
				}
				return out
			}
			want := []string{"made.txt", "existing.sh", "extra.txt", "dirty.txt", "fail.txt", "script.sh"}
			got := names(preview.Files)
			for _, name := range want {
				path := filepath.Join(f.root, name)
				if !got[path] {
					t.Fatalf("preview misses %s (files: %v)", path, got)
				}
			}

			if _, err := turn.Rewind(f.ctx, f.eng, f.sid, u2, turn.RewindModeBoth, nil); err != nil {
				t.Fatal(err)
			}
			mustRead := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(f.root, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if got := mustRead("made.txt"); got != "line1\n" {
				t.Fatalf("made.txt = %q, want the M1 state", got)
			}
			for _, name := range []string{"extra.txt", "dirty.txt", "fail.txt"} {
				if _, err := os.Stat(filepath.Join(f.root, name)); !os.IsNotExist(err) {
					t.Fatalf("%s still exists after the rewind", name)
				}
			}
			if got := mustRead("existing.sh"); got != "old\n" {
				t.Fatalf("existing.sh = %q, want the savepoint bytes", got)
			}
			fi, err := os.Stat(existing)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o755 {
				t.Fatalf("existing.sh perm = %o, want the savepoint's 0755", fi.Mode().Perm())
			}
			// The mode-only chmod is undone: script.sh is executable again.
			scriptFi, err := os.Stat(filepath.Join(f.root, "script.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if scriptFi.Mode().Perm() != 0o755 {
				t.Fatalf("script.sh perm = %o, want 0755 restored after the chmod 644", scriptFi.Mode().Perm())
			}
			msgs, err := f.store.ListVisibleUserMessages(f.ctx, f.sid, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 1 || msgs[0].RowID != u1 {
				t.Fatalf("visible user messages after rewind = %+v, want only the first", msgs)
			}

			// Undo puts M2's world back, including script.sh's 0644.
			if err := turn.UndoRewind(f.ctx, f.eng, f.sid); err != nil {
				t.Fatal(err)
			}
			if got := mustRead("made.txt"); !strings.Contains(got, "line2") {
				t.Fatalf("made.txt after undo = %q, want line2 back", got)
			}
			for _, name := range []string{"extra.txt", "dirty.txt", "fail.txt"} {
				if _, err := os.Stat(filepath.Join(f.root, name)); err != nil {
					t.Fatalf("%s missing after undo: %v", name, err)
				}
			}
			scriptFi, err = os.Stat(filepath.Join(f.root, "script.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if scriptFi.Mode().Perm() != 0o644 {
				t.Fatalf("script.sh perm after undo = %o, want the pre-rewind 0644", scriptFi.Mode().Perm())
			}
			msgs, err = f.store.ListVisibleUserMessages(f.ctx, f.sid, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 2 {
				t.Fatalf("visible user messages after undo = %d, want both", len(msgs))
			}

			// A code rewind to the very first message removes what the
			// conversation created while keeping every message visible.
			if _, err := turn.Rewind(f.ctx, f.eng, f.sid, u1, turn.RewindModeCode, nil); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"made.txt", "script.sh"} {
				if _, err := os.Stat(filepath.Join(f.root, name)); !os.IsNotExist(err) {
					t.Fatalf("%s still exists after the code rewind to u1", name)
				}
			}
			msgs, err = f.store.ListVisibleUserMessages(f.ctx, f.sid, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 2 {
				t.Fatalf("a code rewind must never hide messages, got %d visible", len(msgs))
			}
			if err := turn.UndoRewind(f.ctx, f.eng, f.sid); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(f.root, "made.txt")); err != nil {
				t.Fatalf("made.txt missing after the undone code rewind: %v", err)
			}
			msgs, err = f.store.ListVisibleUserMessages(f.ctx, f.sid, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 2 {
				t.Fatalf("messages must stay visible through a code rewind and its undo, got %d", len(msgs))
			}
		})
	}
}

func TestRewindSavepointNonGatedAndGapsEndToEnd(t *testing.T) {
	t.Run("non-gated batch session", func(t *testing.T) {
		f := setupSavepointSession(t, state.ProjectTypeBatch, true)
		u1 := f.appendUser(t, "batch work")
		ctx := f.turnCtx(t, u1)
		if _, err := f.runShell(t, ctx, "printf 'b\\n' > b.txt"); err != nil {
			t.Fatalf("shell: %v", err)
		}
		rows, err := f.store.AllFileChanges(f.ctx, f.sid)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("a batch session recorded %+v, want no ledger rows", rows)
		}
		if _, err := turn.Rewind(f.ctx, f.eng, f.sid, u1, turn.RewindModeBoth, nil); !errors.Is(err, turn.ErrSavepointUnsupported) {
			t.Fatalf("batch rewind both err = %v, want ErrSavepointUnsupported", err)
		}
		if _, err := turn.Rewind(f.ctx, f.eng, f.sid, u1, turn.RewindModeChat, nil); err != nil {
			t.Fatalf("batch chat rewind: %v", err)
		}
		if err := turn.UndoRewind(f.ctx, f.eng, f.sid); err != nil {
			t.Fatalf("batch chat undo: %v", err)
		}
	})

	t.Run("gaps round-trip and clear on revert", func(t *testing.T) {
		f := setupSavepointSession(t, state.ProjectTypeCoding, true)
		u1 := f.appendUser(t, "gap work")
		tracked := filepath.Join(f.root, "tracked.txt")
		if err := os.WriteFile(tracked, []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		snap, err := f.tools.SnapshotBeforeWrite(f.turnCtx(t, u1), tracked, []byte("v1\n"), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.RecordFileChange(f.ctx, state.FileChange{
			SessionID: f.sid, AnchorMessageID: u1, Path: tracked,
			ExistedBefore: true, BeforeSnapshot: snap, BeforeMode: 0o100644,
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.store.RecordSavepointGaps(f.ctx, f.sid, []state.SavepointGap{
			{Path: filepath.Join(f.root, "big.bin"), Reason: "large_or_unreadable", AnchorMessageID: u1},
			{Path: tracked, Reason: "snapshot_failed", AnchorMessageID: u1},
		}); err != nil {
			t.Fatal(err)
		}
		preview, err := turn.PreviewRewind(f.ctx, f.eng, f.sid, u1)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, g := range preview.Gaps {
			if g.Path == filepath.Join(f.root, "big.bin") && g.Reason == "large_or_unreadable" {
				found = true
			}
		}
		if !found {
			t.Fatalf("preview gaps = %+v, want big.bin", preview.Gaps)
		}
		if _, err := turn.Rewind(f.ctx, f.eng, f.sid, u1, turn.RewindModeBoth, nil); err != nil {
			t.Fatalf("rewind beside a gap: %v", err)
		}
		// Reverting the tracked path clears its ledger row and its gap.
		if err := turn.RevertFile(f.ctx, f.eng, f.sid, tracked); err != nil {
			t.Fatalf("revert: %v", err)
		}
		gaps, err := f.store.SavepointGapsForSession(f.ctx, f.sid)
		if err != nil {
			t.Fatal(err)
		}
		// RevertFile clears the reverted path's own gap; the other path's
		// gap stays until its own revert.
		if len(gaps) != 1 || gaps[0].Path != filepath.Join(f.root, "big.bin") {
			t.Fatalf("gaps after revert = %+v, want only big.bin left", gaps)
		}
		rows, err := f.store.AllFileChanges(f.ctx, f.sid)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("rows after revert = %+v, want none", rows)
		}
	})
}

// TestServeSPAStaticAssetCaching verifies the cache policy of the embedded UI:
// content-hashed files under assets/ are immutable, everything else (notably
// index.html, which names the current hashes) must be revalidated.
func TestServeSPAStaticAssetCaching(t *testing.T) {
	index := "<!doctype html><title>ui</title>"
	asset := strings.Repeat("console.log('hashed asset');\n", 64)
	fsys := fstest.MapFS{
		"index.html":         {Data: []byte(index)},
		"assets/app-HASH.js": {Data: []byte(asset)},
	}

	cases := []struct {
		path     string
		wantCode int
		wantBody string
		wantCC   string
	}{
		{"/", http.StatusOK, index, "no-cache"},
		{"/assets/app-HASH.js", http.StatusOK, asset, "public, max-age=31536000, immutable"},
	}
	for _, c := range cases {
		rr := httptest.NewRecorder()
		serveSPA(rr, httptest.NewRequest(http.MethodGet, c.path, nil), fsys)
		if rr.Code != c.wantCode {
			t.Fatalf("%s: code=%d want %d", c.path, rr.Code, c.wantCode)
		}
		if got := rr.Header().Get("Cache-Control"); got != c.wantCC {
			t.Fatalf("%s: Cache-Control=%q want %q", c.path, got, c.wantCC)
		}
		if rr.Body.String() != c.wantBody {
			t.Fatalf("%s: body=%q want %q", c.path, rr.Body.String(), c.wantBody)
		}
		if got := rr.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("%s: Vary=%q want Accept-Encoding", c.path, got)
		}
	}
}

// TestServeSPAGzipNegotiation verifies that text assets are gzip-compressed
// only when the client asks for it, and stay intact otherwise.
func TestServeSPAGzipNegotiation(t *testing.T) {
	asset := strings.Repeat("console.log('hashed asset');\n", 64)
	fsys := fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>ui</title>")},
		"assets/app-HASH.js": {Data: []byte(asset)},
	}

	compressed := httptest.NewRequest(http.MethodGet, "/assets/app-HASH.js", nil)
	compressed.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	serveSPA(rr, compressed, fsys)
	if rr.Code != http.StatusOK {
		t.Fatalf("gzip request: code=%d want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding=%q want gzip", got)
	}
	if got := rr.Header().Get("Content-Length"); got != strconv.Itoa(rr.Body.Len()) {
		t.Fatalf("Content-Length=%q want %d", got, rr.Body.Len())
	}
	if got := rr.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary=%q want Accept-Encoding", got)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	if string(out) != asset {
		t.Fatalf("decompressed body differs from source (%d vs %d bytes)", len(out), len(asset))
	}

	identity := httptest.NewRequest(http.MethodGet, "/assets/app-HASH.js", nil)
	identity.Header.Set("Accept-Encoding", "identity")
	rr = httptest.NewRecorder()
	serveSPA(rr, identity, fsys)
	if rr.Code != http.StatusOK {
		t.Fatalf("identity request: code=%d want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding=%q want none for identity", got)
	}
	if rr.Body.String() != asset {
		t.Fatalf("uncompressed body differs from source (%d vs %d bytes)", rr.Body.Len(), len(asset))
	}
	if got := rr.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary=%q want Accept-Encoding", got)
	}
}

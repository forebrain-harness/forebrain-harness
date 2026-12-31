package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// TestBuildCoreServerKeepsTheGatewayDefaults is the extraction's equivalence
// check: the builder RunServeBlocking calls is the assembly it used to inline,
// so the gateway still binds its scheduler and serves its health route.
func TestBuildCoreServerKeepsTheGatewayDefaults(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("FOREBRAIN_HOME", home)
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	core, err := BuildCoreServer(ctx, CoreOptions{
		OpenOptions: process.OpenOptions{
			EnableUploads:     true,
			EnableChannels:    true,
			EnableTelemetry:   true,
			EnableApprovalTTL: false,
			SessionSource:     "webchat",
			ReplicaKind:       state.RunOwnerKindGateway,
			NoLaunchProject:   true,
		},
		TurnSessionSource:  "web",
		RunSurface:         turn.SurfaceWebChat,
		ExecutorLabel:      "webchat",
		PeerKind:           "gateway",
		EnableStandingWork: true,
		FailOnRequiredMCP:  true,
	})
	if err != nil {
		t.Fatalf("BuildCoreServer: %v", err)
	}
	defer core.Close()

	srv := NewRestServer("")
	core.Server.AttachREST(srv)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health = %d %q, want 200", rec.Code, rec.Body.String())
	}
	if got := core.Env.Cron().AgentID(); got != "main" {
		t.Fatalf("cron agent = %q, want the active primary %q", got, "main")
	}
	var kind, addr string
	err = core.Env.SQL.QueryRowContext(ctx,
		`SELECT kind, internal_addr FROM fb_run_owners WHERE owner=?`,
		core.Env.Runner.Deps.RunRT.Owner).Scan(&kind, &addr)
	if err != nil {
		t.Fatalf("read replica row: %v", err)
	}
	if kind != state.RunOwnerKindGateway || addr == "" {
		t.Fatalf("replica kind=%q addr=%q, want gateway with an address", kind, addr)
	}
}

// TestBuildCoreServerKeepsAbandonedRunReaperRunning pins the CoreServer lifecycle
// contract: BuildCoreServer's returned loops must still be alive after it returns
// (outer defer stopReaper used to cancel the reaper at startup). An orphan run of
// an already-expired owner must be reaped to failed by the live server.
func TestBuildCoreServerKeepsAbandonedRunReaperRunning(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n"
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})

	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(ctx, state.StateDBPath(home))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	ss := state.NewSessionStore(db, "main")
	sid := "sess-orphan-reaper-649"
	if err := ss.EnsureAt(ctx, sid, "t", state.SessionBirth{Source: "agentws"}); err != nil {
		t.Fatalf("EnsureAt: %v", err)
	}
	rs := &state.RunStore{DB: db, Owner: "stale-owner-reaper-649"}
	if err := rs.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://127.0.0.1:19999", "stale-host"); err != nil {
		t.Fatalf("RegisterReplica: %v", err)
	}
	rn, err := rs.CreateRun(ctx, sid, "orphan work")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	staleMs := time.Now().Add(-3 * state.RunOwnerLease).UnixMilli()
	if _, err := db.ExecContext(ctx, `UPDATE fb_run_owners SET heartbeat_at_ms=? WHERE owner=?`, staleMs, "stale-owner-reaper-649"); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}
	_ = db.Close()

	beforeG := countAbandonedReaperGoroutines()
	core, err := BuildCoreServer(ctx, CoreOptions{
		OpenOptions: process.OpenOptions{
			Home: home, ConfigPath: cfgPath,
			NoLaunchProject: true, SessionSource: "webchat", ReplicaKind: state.RunOwnerKindGateway,
		},
		TurnSessionSource: "webchat", RunSurface: turn.SurfaceWebChat,
		ExecutorLabel: "webchat", PeerKind: "gateway",
	})
	if err != nil {
		t.Fatalf("BuildCoreServer: %v", err)
	}
	defer core.Close()
	// Deterministic lifecycle assertion (no 60s lease-ticker sleep): the reaper
	// goroutine started by BuildCoreServer must still be alive after return and
	// exit on core.Close(). Outer `defer stopReaper()` in BuildCoreServer failed this.
	afterG := countAbandonedReaperGoroutines()
	if afterG <= beforeG {
		t.Fatalf("BuildCoreServer's reaper goroutine exited before BuildCoreServer returned: before=%d after=%d", beforeG, afterG)
	}

	deadline := time.Now().Add(15 * time.Second)
	gotStatus := ""
	for time.Now().Before(deadline) {
		var st string
		if err := core.Env.SQL.QueryRowContext(ctx, `SELECT status FROM fb_runs WHERE id=?`, rn.ID).Scan(&st); err != nil {
			t.Fatalf("read run status: %v", err)
		}
		if st == string(state.RunStatusFailed) {
			gotStatus = st
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if gotStatus != string(state.RunStatusFailed) {
		t.Fatalf("abandoned run was not reaped to failed by BuildCoreServer's reaper after return: status=%q", gotStatus)
	}
}

func countAbandonedReaperGoroutines() int {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "AbandonedRunReaper.Start")
}

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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

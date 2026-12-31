// The processes API (plan 520): GET /api/v1/processes, POST
// /api/v1/processes/:id/stop and GET /api/v1/processes/:id/log, registered on
// the production route table and behind the control plane's own token.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

const processAPIGatewayToken = "process-test-gateway-token"

// processAPIFixture is a real opened Environment (the gateway's own shape:
// NoLaunchProject) plus the production route table the processes endpoints are
// registered on. Processes are started through the process tool over the
// runners' own tool states, exactly as the model's start action does.
type processAPIFixture struct {
	t      *testing.T
	env    *process.Environment
	routes *RestServer
	rt     *tool.AgentToolRuntime
	dir    string
	token  string
}

func newProcessAPIFixture(t *testing.T) *processAPIFixture {
	t.Helper()
	t.Setenv(safety.EnvYOLO, "1")
	t.Setenv("FOREBRAIN_GATEWAY_TOKEN", processAPIGatewayToken)
	t.Setenv("FOREBRAIN_GATEWAY_PROJECT_KEY", "test-key")
	ctx := context.Background()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "gateway:\n  auth:\n    token: ${FOREBRAIN_GATEWAY_TOKEN}\n" +
		"agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-start\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(raw), 0o600))
	// The runner loads against a model row in the state table: the processes
	// API test drives the base runner's real tool state, which needs a loaded
	// agent.
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	seedDB, err := state.OpenStateFromHome(ctx, home, "")
	require.NoError(t, err)
	_, err = (&state.LLMModelStore{DB: seedDB}).Create(ctx, state.LLMModel{
		ID: "llm-start", Provider: "deepseek", Model: "deepseek-v4",
		APIKey: "sk-process-test", BaseURL: "http://127.0.0.1:9/v1",
	})
	require.NoError(t, err)
	require.NoError(t, seedDB.Close())
	env, err := process.Open(ctx, process.OpenOptions{Home: home, ConfigPath: cfgPath, NoLaunchProject: true, SessionSource: "webchat"})
	require.NoError(t, err)
	t.Cleanup(func() {
		env.Close()
		// Open installs process-wide handles over this home that outlive the
		// environment; clearing them keeps a later test in this binary from
		// resolving anything out of a home that is already gone.
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})
	require.NotNil(t, env.Runner, "the opened environment has no base runner")
	if env.Runner.Tools() == nil {
		// A NoLaunchProject process leaves its base runner unloaded until it is
		// first used; load it here so the test drives a real runner tool state.
		require.NoError(t, env.Runner.Load())
	}
	require.NotNil(t, env.Runner.Tools(), "the opened base runner has no tool state")
	workspace := filepath.Join(home, "workspace")
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	f := &processAPIFixture{
		t: t, env: env, dir: t.TempDir(), token: strings.TrimSpace(env.Deps.Config().Gateway.Auth.Token),
		rt: &tool.AgentToolRuntime{
			Home: home, WorkspaceRoot: workspace,
			Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
		},
	}
	require.NotEmpty(t, f.token, "the fixture's gateway token did not resolve")
	s := &Server{Home: home, Env: env, Runner: env.Runner}
	f.routes = NewRestServer("127.0.0.1:0")
	s.AttachExtraRoutes(f.routes)
	return f
}

// startProcess starts a real background process on st through the process tool
// and returns its id.
func (f *processAPIFixture) startProcess(st *tool.State, sessionID, command string) int {
	f.t.Helper()
	tl, err := tool.NewProcessTool(st, f.rt)
	require.NoError(f.t, err)
	raw, err := json.Marshal(map[string]any{"action": "start", "command": command, "work_dir": f.dir})
	require.NoError(f.t, err)
	ctx := tool.WithConversationSessionID(tool.WithProjectRoot(context.Background(), f.dir), sessionID)
	res, err := tl.Handle(ctx, string(raw))
	require.NoError(f.t, err)
	text, _ := res.(string)
	var payload map[string]any
	require.NoError(f.t, json.Unmarshal([]byte(text), &payload))
	id, _ := payload["id"].(float64)
	require.Greater(f.t, id, 0.0, "start returned no process id: %s", text)
	return int(id)
}

// pooledToolState builds a project runner through the pool for a session bound
// to a new project and returns its tool state.
func (f *processAPIFixture) pooledToolState(sessionID string) *tool.State {
	f.t.Helper()
	ctx := context.Background()
	require.NoError(f.t, f.env.Deps.SessionStore.Ensure(ctx, sessionID, sessionID))
	projects := state.NewProjectStore(f.env.SQL, f.env.Deps.AgentName)
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "process-api-pool", Root: f.t.TempDir()})
	require.NoError(f.t, err)
	require.NoError(f.t, projects.BindSession(ctx, sessionID, proj.ID))
	runner := f.env.RunnerForSession(ctx, sessionID)
	require.NotNil(f.t, runner)
	require.NotSame(f.t, f.env.Runner, runner, "the bound session did not resolve to a pooled project runner")
	require.NotNil(f.t, runner.Tools())
	require.NotSame(f.t, f.env.Runner.Tools(), runner.Tools())
	return runner.Tools()
}

// do sends one request through the production route table.
func (f *processAPIFixture) do(method, target, body, token string) *httptest.ResponseRecorder {
	f.t.Helper()
	reader := strings.NewReader(body)
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.routes.Server.Handler.ServeHTTP(rec, req)
	return rec
}

func decodeProcessBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body %q", rec.Body.String())
	return body
}

// The list covers the base runner and the pooled project runners of this
// harness process, only what is running, ordered by start time and id — each
// row carrying the facts the panel draws.
func TestProcessesAPIListCoversMainAndPooledRunners(t *testing.T) {
	f := newProcessAPIFixture(t)
	mainID := f.startProcess(f.env.Runner.Tools(), "sess-api-main", "sleep 30")
	pooledState := f.pooledToolState("sess-api-pooled")
	pooledID := f.startProcess(pooledState, "sess-api-pooled", "sleep 31")
	finishedID := f.startProcess(f.env.Runner.Tools(), "sess-api-main", "true")
	waitProcessGone(t, f, finishedID)

	rec := f.do(http.MethodGet, "/api/v1/processes", "", f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decodeProcessBody(t, rec)
	require.Equal(t, float64(2), body["count"], "body %s", rec.Body.String())
	rows, ok := body["processes"].([]any)
	require.True(t, ok, "body %s", rec.Body.String())
	require.Len(t, rows, 2)
	seen := map[int]map[string]any{}
	var prev float64
	for i, rawRow := range rows {
		row, ok := rawRow.(map[string]any)
		require.True(t, ok)
		id := int(row["id"].(float64))
		seen[id] = row
		require.Equal(t, true, row["running"], "a listed row is not running: %+v", row)
		require.NotEmpty(t, row["command"])
		require.NotEmpty(t, row["log"])
		require.NotZero(t, row["pid"])
		require.Greater(t, row["started_ms"].(float64), 0.0)
		if i > 0 {
			require.GreaterOrEqual(t, row["started_ms"].(float64), prev, "rows are not ordered by start time")
		}
		prev = row["started_ms"].(float64)
	}
	mainRow, ok := seen[mainID]
	require.True(t, ok, "the main runner's process is missing: %s", rec.Body.String())
	require.Equal(t, "sleep 30", mainRow["command"])
	require.Equal(t, "sess-api-main", mainRow["session"])
	pooledRow, ok := seen[pooledID]
	require.True(t, ok, "the pooled runner's process is missing: %s", rec.Body.String())
	require.Equal(t, "sleep 31", pooledRow["command"])
	require.Equal(t, "sess-api-pooled", pooledRow["session"])
	require.NotContains(t, seen, finishedID, "an exited process was listed")

	// Cleanup through the API itself: both stops answer running:false.
	for _, id := range []int{mainID, pooledID} {
		stopRec := f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), "", f.token)
		require.Equal(t, http.StatusOK, stopRec.Code, stopRec.Body.String())
		require.Equal(t, false, decodeProcessBody(t, stopRec)["running"])
	}
	after := decodeProcessBody(t, f.do(http.MethodGet, "/api/v1/processes", "", f.token))
	require.Equal(t, float64(0), after["count"], "body %v", after)
	require.Empty(t, after["processes"], "an empty list is [], not null: %v", after["processes"])
}

// waitProcessGone waits until id has left the running list: the `true` process
// exited on its own and the list only carries what is running.
func waitProcessGone(t *testing.T, f *processAPIFixture, id int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		body := decodeProcessBody(t, f.do(http.MethodGet, "/api/v1/processes", "", f.token))
		rows, _ := body["processes"].([]any)
		found := false
		for _, raw := range rows {
			if row, ok := raw.(map[string]any); ok && int(row["id"].(float64)) == id {
				found = true
			}
		}
		if !found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d never left the running list", id)
}

// A stop kills the process, records the trimmed reason and answers the final
// snapshot; repeating it is an idempotent success. The log stays readable for
// the exited process, bounded by lines and bytes.
func TestProcessesAPIStopRecordsReasonAndLogStaysReadable(t *testing.T) {
	f := newProcessAPIFixture(t)
	id := f.startProcess(f.env.Runner.Tools(), "sess-api-stop", "sleep 30")
	rec := f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"  stopped by the test  "}`, f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decodeProcessBody(t, rec)
	require.Equal(t, float64(id), body["id"])
	require.Equal(t, false, body["running"])
	require.Equal(t, "stopped by the test", body["kill_reason"])
	require.Equal(t, "sleep 30", body["command"])

	// Idempotent: stopping the exited process again is the state asked for.
	again := f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"again"}`, f.token)
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	require.Equal(t, false, decodeProcessBody(t, again)["running"])

	// The log of the exited process is still readable.
	logRec := f.do(http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log", id), "", f.token)
	require.Equal(t, http.StatusOK, logRec.Code, logRec.Body.String())
	logBody := decodeProcessBody(t, logRec)
	require.Equal(t, false, logBody["running"])
	require.Equal(t, float64(id), logBody["id"])
	require.Equal(t, "sleep 30", logBody["command"])
	require.NotEmpty(t, logBody["log"])
	require.Contains(t, logBody, "truncated")

	// The stop recorded the reason where `process list` shows it too.
	listed := f.do(http.MethodGet, "/api/v1/processes", "", f.token)
	require.Equal(t, float64(0), decodeProcessBody(t, listed)["count"])
}

// Every refusal has its documented status and the one JSON error shape: 400
// for an invalid id or parameter, 404 for an id this harness does not hold,
// and 409 for a process that survives its stop.
func TestProcessesAPIErrorsAreTypedAndConsistent(t *testing.T) {
	f := newProcessAPIFixture(t)
	id := f.startProcess(f.env.Runner.Tools(), "sess-api-errors", "sleep 30")
	defer f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), "", f.token)

	errorOf := func(rec *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		body := decodeProcessBody(t, rec)
		code, _ := body["error"].(string)
		message, _ := body["message"].(string)
		return code, message
	}

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
		status int
		code   string
	}{
		{"stop non-numeric id", http.MethodPost, "/api/v1/processes/abc/stop", "", http.StatusBadRequest, "invalid_process_id"},
		{"stop zero id", http.MethodPost, "/api/v1/processes/0/stop", "", http.StatusBadRequest, "invalid_process_id"},
		{"stop negative id", http.MethodPost, "/api/v1/processes/-4/stop", "", http.StatusBadRequest, "invalid_process_id"},
		{"log non-numeric id", http.MethodGet, "/api/v1/processes/abc/log", "", http.StatusBadRequest, "invalid_process_id"},
		{"log tail zero", http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log?tail=0", id), "", http.StatusBadRequest, "invalid_tail"},
		{"log tail negative", http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log?tail=-5", id), "", http.StatusBadRequest, "invalid_tail"},
		{"log tail not a number", http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log?tail=lots", id), "", http.StatusBadRequest, "invalid_tail"},
		{"log tail over the cap", http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log?tail=%d", id, tool.ProcessLogMaxTailLines+1), "", http.StatusBadRequest, "invalid_tail"},
		{"stop unknown id", http.MethodPost, "/api/v1/processes/999999/stop", "", http.StatusNotFound, "process_not_found"},
		{"log unknown id", http.MethodGet, "/api/v1/processes/999999/log", "", http.StatusNotFound, "process_not_found"},
		{"stop blank reason", http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"   "}`, http.StatusBadRequest, "invalid_reason"},
		{"stop reason too long", http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"` + strings.Repeat("x", 4097) + `"}`, http.StatusBadRequest, "invalid_reason"},
		{"stop malformed body", http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":`, http.StatusBadRequest, "invalid_body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(tc.method, tc.target, tc.body, f.token)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			code, message := errorOf(rec)
			require.Equal(t, tc.code, code, rec.Body.String())
			require.NotEmpty(t, message, "a refusal carries a reader sentence: %s", rec.Body.String())
			require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		})
	}

	// The process survived every refused stop: still listed and running.
	body := decodeProcessBody(t, f.do(http.MethodGet, "/api/v1/processes", "", f.token))
	require.Equal(t, float64(1), body["count"], "a refused stop must not touch the process")
}

// A process that survives its bounded stop is a 409 carrying its snapshot —
// the row stays and is shown as stopping, never removed as a success. The
// engine answers ErrProcessStillRunning for that case; this pins the gateway's
// mapping of it.
func TestProcessesAPIStopConflictCarriesTheRunningProcess(t *testing.T) {
	rec := httptest.NewRecorder()
	info := tool.ProcessInfo{ID: 9, PID: 1234, Command: "stubborn", Running: true, KillReason: "stop it"}
	writeProcessStopFailure(rec, 9, info, tool.ErrProcessStillRunning)
	require.Equal(t, http.StatusConflict, rec.Code)
	body := decodeProcessBody(t, rec)
	require.Equal(t, "process_still_running", body["error"])
	require.NotEmpty(t, body["message"])
	processRow, ok := body["process"].(map[string]any)
	require.True(t, ok, "the 409 carries the process snapshot: %s", rec.Body.String())
	require.Equal(t, true, processRow["running"])
	require.Equal(t, "stubborn", processRow["command"])

	// The other two mappings of the same helper: 404 and 500.
	notFound := httptest.NewRecorder()
	writeProcessStopFailure(notFound, 77, tool.ProcessInfo{}, fmt.Errorf("wrapped: %w", tool.ErrProcessNotFound))
	require.Equal(t, http.StatusNotFound, notFound.Code)
	require.Equal(t, "process_not_found", decodeProcessBody(t, notFound)["error"])
	failed := httptest.NewRecorder()
	writeProcessStopFailure(failed, 77, tool.ProcessInfo{}, errors.New("kill refused"))
	require.Equal(t, http.StatusInternalServerError, failed.Code)
	require.Equal(t, "process_stop_failed", decodeProcessBody(t, failed)["error"])
}

// The processes routes sit behind the control plane's own token: without it
// every verb is refused 401, with it they answer. No second ACL exists.
func TestProcessesAPIRequiresControlPlaneAuth(t *testing.T) {
	f := newProcessAPIFixture(t)
	id := f.startProcess(f.env.Runner.Tools(), "sess-api-auth", "sleep 30")
	defer f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), "", f.token)

	chain := ControlPlaneHTTPMiddleware(f.env, nil, f.routes.Server.Handler)
	send := func(method, target, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range []struct {
		method, target, body string
	}{
		{http.MethodGet, "/api/v1/processes", ""},
		{http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"hi"}`},
		{http.MethodGet, fmt.Sprintf("/api/v1/processes/%d/log", id), ""},
	} {
		rec := send(tc.method, tc.target, tc.body, "")
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s without a token: %s", tc.method, tc.target, rec.Body.String())
		wrong := send(tc.method, tc.target, tc.body, "not-the-token")
		require.Equal(t, http.StatusUnauthorized, wrong.Code, "%s %s with the wrong token: %s", tc.method, tc.target, wrong.Body.String())
		ok := send(tc.method, tc.target, tc.body, f.token)
		require.NotEqual(t, http.StatusUnauthorized, ok.Code, "%s %s with the token: %s", tc.method, tc.target, ok.Body.String())
	}
	// The stop still went through the authenticated path and ended the process.
	after := decodeProcessBody(t, send(http.MethodGet, "/api/v1/processes", "", f.token))
	require.Equal(t, float64(0), after["count"], "body %v", after)
}

// F3 (plan 641): the stop body's wire budget covers the worst JSON spelling of
// a full-size reason, and the body is one JSON document: a reason under the
// ceiling spelled in \uXXXX escapes is accepted, trailing content is refused,
// and a body past the wire budget is a 413 in the API's own error shape.
func TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	f := newProcessAPIFixture(t)
	id := f.startProcess(f.env.Runner.Tools(), "sess-api-body-budget", "sleep 30")
	stop := fmt.Sprintf("/api/v1/processes/%d/stop", id)

	// A reason under the ceiling whose JSON spells every rune as an escape is
	// a body the 8 KiB wire limit this endpoint used to hold refused before
	// the reason was ever measured.
	reason := strings.Repeat("中", processStopReasonLimit/3)
	wire := `{"reason":"` + strings.Repeat(`\u4e2d`, processStopReasonLimit/3) + `"}`
	require.LessOrEqual(t, len(reason), processStopReasonLimit)
	require.Greater(t, len(wire), 8<<10, "the escaped reason did not outgrow the old wire limit")
	rec := f.do(http.MethodPost, stop, wire, f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, reason, decodeProcessBody(t, rec)["kill_reason"], "the decoded reason did not survive the wire budget")

	// One JSON document and nothing after it: the refusal keeps the API's own
	// error shape.
	for _, body := range []string{`{"reason":"stop it"}{"reason":"again"}`, `{"reason":"stop it"} {}`, `{"reason":"stop it"} tail`} {
		rec := f.do(http.MethodPost, stop, body, f.token)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, "application/json", rec.Header().Get("Content-Type"), body)
		answer := decodeProcessBody(t, rec)
		require.Equal(t, "invalid_body", answer["error"], body)
		require.Equal(t, "trailing JSON content", answer["message"], body)
	}

	// Trailing whitespace is not a second document.
	rec = f.do(http.MethodPost, stop, "{\"reason\":\"bye\"}\n", f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "bye", decodeProcessBody(t, rec)["kill_reason"])

	// A body past the wire budget is a 413 in the same error shape, never a
	// 400 about a malformed body.
	huge := `{"reason":"` + strings.Repeat(`\u4e2d`, 40000) + `"}`
	require.Greater(t, len(huge), 6*processStopReasonLimit+(1<<16))
	rec = f.do(http.MethodPost, stop, huge, f.token)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	answer := decodeProcessBody(t, rec)
	require.Equal(t, "body_too_large", answer["error"])
	require.Equal(t, "request body too large", answer["message"])
}

// F3 regression (plan 654): the bind snapshot carries the session's running
// processes even with zero pending auto-continue plans — the processes field
// is read before sessionBoundData's no-plans early return.
func TestSessionBoundDataCarriesProcesses(t *testing.T) {
	f := newProcessAPIFixture(t)
	s := &Server{Env: f.env}
	id := f.startProcess(f.env.Runner.Tools(), "sess-bound-proc", "sleep 30")
	defer func() {
		_, _ = f.env.KillBackgroundProcess(id, "test cleanup")
	}()

	data := s.sessionBoundData("sess-bound-proc", 0, 0, nil)
	rows, ok := data["processes"].([]tool.ProcessInfo)
	require.True(t, ok, "bind snapshot with no plans carries no processes: %#v", data)
	require.Len(t, rows, 1)
	require.Equal(t, id, rows[0].ID)
	require.Equal(t, "sess-bound-proc", rows[0].SessionID)
	require.True(t, rows[0].Running)

	// Another conversation's bind never carries this session's processes.
	other := s.sessionBoundData("sess-bound-other", 0, 0, nil)
	_, has := other["processes"]
	require.False(t, has, "another session's bind leaked processes: %#v", other)
}

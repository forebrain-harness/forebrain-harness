// The side questions API (plan 540), end to end on the production wiring: the
// REST routes on the production route table, the engine's board behind them,
// the request on the conversation's own runner, and the slash port a /btw line
// reaches on the chat socket.
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// gatewaySideQuestionModel is the provider a side question reaches in the
// wiring test: it answers from script and records each request.
type gatewaySideQuestionModel struct {
	mu       sync.Mutex
	requests [][]llm.Message
	answer   string
}

func (m *gatewaySideQuestionModel) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.requests = append(m.requests, append([]llm.Message(nil), msgs...))
	m.mu.Unlock()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.answer)})
	return &llm.Result{Message: &msg}, nil
}

func TestBuildCoreServerServesSideQuestions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	model := &gatewaySideQuestionModel{answer: "a side answer"}
	restore := run.SetLLMOverrideForTest(model)
	defer restore()
	// The production shape (the processes API fixture's): a model row in the
	// state table the agent's default_model names, and a process that serves
	// many projects — whose base runner stays unloaded until first used.
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-start\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedDB, err := state.OpenStateFromHome(ctx, home, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&state.LLMModelStore{DB: seedDB}).Create(ctx, state.LLMModel{
		ID: "llm-start", Provider: "deepseek", Model: "deepseek-v4",
		APIKey: "sk-btw-test", BaseURL: "http://127.0.0.1:9/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatal(err)
	}
	core, err := BuildCoreServer(ctx, CoreOptions{
		OpenOptions: process.OpenOptions{
			Home:            home,
			ConfigPath:      cfgPath,
			NoLaunchProject: true,
			SessionSource:   "webchat",
			ReplicaKind:     state.RunOwnerKindGateway,
		},
		TurnSessionSource: "web",
		RunSurface:        turn.SurfaceWebChat,
		ExecutorLabel:     "webchat",
		PeerKind:          "gateway",
	})
	if err != nil {
		t.Fatalf("BuildCoreServer: %v", err)
	}
	t.Cleanup(func() {
		core.Close()
		// Open installs process-wide handles over this home that outlive the
		// environment; clearing them keeps a later test in this binary from
		// resolving anything out of a home that is already gone.
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})
	// A served ordinary conversation needs a real project, just as it needs
	// one for a normal turn. The process still starts with no project of its own.
	projectRoot := t.TempDir()
	if err := core.Server.Sessions.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	projects := state.NewProjectStore(core.Env.SQL, "main")
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "btw-project", Root: projectRoot, ProjectKey: state.ProjectKeyForRoot(projectRoot)})
	if err != nil {
		t.Fatal(err)
	}
	core.Env.EnsureRunnerPool()
	if err := projects.BindSession(ctx, "s1", proj.ID); err != nil {
		t.Fatal(err)
	}
	srv := NewRestServer("")
	core.Server.AttachREST(srv)

	const path = "/api/chat/sessions/s1/side-questions"
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	askOn := func(sessionID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		path := "/api/chat/sessions/" + sessionID + "/side-questions"
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"question":"why?"}`)))
		return rec
	}

	// The first question of a conversation nobody has run uses the same
	// bound project runner that its first turn would use.
	rec := call(http.MethodPost, `{"question":"why this approach?"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d %q, want 200", rec.Code, rec.Body.String())
	}
	var out turn.SideQuestionOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != turn.SideQuestionAnswered || !out.Kept || out.Response != "a side answer" || out.Question != "why this approach?" || out.ID == "" {
		t.Fatalf("outcome = %+v", out)
	}

	// The kept exchange reads back, with nothing in flight.
	rec = call(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %q", rec.Code, rec.Body.String())
	}
	var snap turn.SideQuestionSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Exchanges) != 1 || snap.Exchanges[0].Question != "why this approach?" || snap.InFlight != nil {
		t.Fatalf("snapshot = %+v", snap)
	}

	// A /btw line that reached the chat socket as a message is answered
	// through the same port, and its request reads the first exchange.
	// The gateway's own slash path — the one the chat socket runs a message
	// through — with the port the server installs itself.
	line := parseSlashCommandWithOptions(core.Server, "s1", "webchat", "/btw and the second one?", turn.Context{CommandContext: ctx}, nil)
	if !line.Handled || line.Reply != "a side answer" {
		t.Fatalf("slash line = %+v", line)
	}
	if len(model.requests) != 2 {
		t.Fatalf("the model received %d requests, want 2", len(model.requests))
	}
	tail := model.requests[1][len(model.requests[1])-3:]
	if tail[0].Role != llm.RoleUser || tail[0].TextContent() != "why this approach?" ||
		tail[1].Role != llm.RoleAssistant || tail[1].TextContent() != "a side answer" ||
		!strings.HasSuffix(tail[2].TextContent(), "\n\nand the second one?") {
		t.Fatalf("the second request's tail = %+v", tail)
	}

	// A surface's clear empties the history.
	if rec := call(http.MethodDelete, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("DELETE = %d %q", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"exchanges":[]`) {
		t.Fatalf("GET after the clear = %d %q", rec.Code, rec.Body.String())
	}

	// A persisted Workshop session reaches the production slash context with
	// its real source, so /btw stays an ordinary skill-turn input and never
	// reaches the side-question port.
	if err := core.Server.Sessions.EnsureAt(ctx, "s-workshop", "s-workshop", state.SessionBirth{Source: state.SessionSourceWorkshop}); err != nil {
		t.Fatal(err)
	}
	workshopLine := parseSlashCommandWithOptions(core.Server, "s-workshop", "webchat", "/btw why?", turn.Context{CommandContext: ctx}, nil)
	if workshopLine.Handled || len(model.requests) != 2 {
		t.Fatalf("Workshop line = %+v, provider requests = %d", workshopLine, len(model.requests))
	}

	// RunnerForTurn's refusal chain is shared, never bypassed with the base
	// runner: no project, a missing directory and a broken project runner all
	// fail before the provider.
	if err := core.Server.Sessions.Ensure(ctx, "s-no-project", "s-no-project"); err != nil {
		t.Fatal(err)
	}
	if rec := askOn("s-no-project"); !strings.Contains(rec.Body.String(), "project") || len(model.requests) != 2 {
		t.Fatalf("project-less POST = %d %q, requests = %d", rec.Code, rec.Body.String(), len(model.requests))
	}
	bind := func(sessionID, root string) {
		t.Helper()
		if err := core.Server.Sessions.Ensure(ctx, sessionID, sessionID); err != nil {
			t.Fatal(err)
		}
		project, createErr := projects.Create(ctx, state.CreateProjectInput{Name: "proj-" + sessionID, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
		if createErr != nil {
			t.Fatal(createErr)
		}
		if bindErr := projects.BindSession(ctx, sessionID, project.ID); bindErr != nil {
			t.Fatal(bindErr)
		}
	}
	missingRoot := t.TempDir()
	bind("s-missing-dir", missingRoot)
	if err := os.RemoveAll(missingRoot); err != nil {
		t.Fatal(err)
	}
	if rec := askOn("s-missing-dir"); !strings.Contains(rec.Body.String(), "session directory missing") || len(model.requests) != 2 {
		t.Fatalf("missing-directory POST = %d %q, requests = %d", rec.Code, rec.Body.String(), len(model.requests))
	}
	brokenRoot := t.TempDir()
	bind("s-broken-runner", brokenRoot)
	// Force buildEntryLocked's real no-config error, then restore before any
	// assertion or later use of the core.
	cfg := core.Env.Deps.Config()
	core.Env.Deps.SetConfig(nil)
	brokenRec := askOn("s-broken-runner")
	core.Env.Deps.SetConfig(cfg)
	if !strings.Contains(brokenRec.Body.String(), "API error") || len(model.requests) != 2 {
		t.Fatalf("broken-runner POST = %d %q, requests = %d", brokenRec.Code, brokenRec.Body.String(), len(model.requests))
	}

	// The refusals: a missing or blank question, a method the route lacks.
	for _, body := range []string{`{}`, `{"question":"   "}`, ``} {
		if rec := call(http.MethodPost, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_question"`) {
			t.Fatalf("POST %q = %d %q, want 400 invalid_question", body, rec.Code, rec.Body.String())
		}
	}
	if rec := call(http.MethodPut, `{"question":"why?"}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT = %d, want 405", rec.Code)
	}
}

// TestSideQuestionsAPIWithoutAnEngine: a server with no turn engine answers
// 503 on every side-question route rather than panicking.
func TestSideQuestionsAPIWithoutAnEngine(t *testing.T) {
	s := &Server{}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	for method, path := range map[string]string{
		http.MethodPost:   "/api/chat/sessions/s1/side-questions",
		http.MethodGet:    "/api/chat/sessions/s1/side-questions",
		http.MethodDelete: "/api/chat/sessions/s1/side-questions",
	} {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{"question":"why?"}`)))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "engine_unavailable") {
			t.Fatalf("%s = %d %q, want 503 engine_unavailable", method, rec.Code, rec.Body.String())
		}
	}
	// The slash port says the same thing a surface with no port says.
	out := s.AskSideQuestion(context.Background(), "s1", "why?")
	if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
}

// F2 (plan 641): the ask body's wire budget covers the worst JSON spelling of
// a full-size question, and the body is one JSON document: a question at the
// content ceiling spelled in \uXXXX escapes is answered, trailing content is
// refused, and a body past the wire budget is a 413 rather than a bad request.
func TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	s := &Server{Core: &turn.Service{}}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	ask := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/chat/sessions/s1/side-questions", strings.NewReader(body))
		srv.Handler.ServeHTTP(rr, req)
		return rr
	}
	errorOf := func(rec *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		var answer struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), "refusal is not the JSON error shape: %q", rec.Body.String())
		return answer.Error, answer.Message
	}

	// A question at the content ceiling whose JSON spells every byte as an
	// escape outgrows the 64 KiB wire limit this endpoint used to hold; the
	// question itself is legal, so it is decoded and sent on.
	full := strings.Repeat("<", sideQuestionMaxBytes)
	escaped, err := json.Marshal(map[string]string{"question": full})
	require.NoError(t, err)
	require.Greater(t, len(escaped), 64<<10, "the escaped question did not outgrow the old wire limit")
	rr := ask(string(escaped))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out turn.SideQuestionOutcome
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out), rr.Body.String())
	require.Equal(t, full, out.Question, "the decoded question did not survive the wire budget")

	// The content ceiling itself is unchanged, and it is still a bad request.
	tooLong, err := json.Marshal(map[string]string{"question": strings.Repeat("x", sideQuestionMaxBytes+1)})
	require.NoError(t, err)
	rr = ask(string(tooLong))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	code, message := errorOf(rr)
	require.Equal(t, "invalid_body", code)
	require.Equal(t, fmt.Sprintf("question is longer than %d bytes", sideQuestionMaxBytes), message)

	// One JSON document and nothing after it.
	for _, body := range []string{`{"question":"why?"}{"question":"again"}`, `{"question":"why?"} {}`, `{"question":"why?"} tail`} {
		rr := ask(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		code, message := errorOf(rr)
		require.Equal(t, "invalid_body", code, body)
		require.Equal(t, "trailing JSON content", message, body)
	}

	// Trailing whitespace is not a second document.
	rr = ask("{\"question\":\"why?\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// A body past the wire budget answers the 413 sentence the other
	// endpoints answer, never a 400 about a malformed body.
	huge, err := json.Marshal(map[string]string{"question": strings.Repeat("<", 40<<10)})
	require.NoError(t, err)
	require.Greater(t, len(huge), 6*sideQuestionMaxBytes+(1<<16))
	rr = ask(string(huge))
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	code, message = errorOf(rr)
	require.Equal(t, "body_too_large", code)
	require.Equal(t, "request body too large", message)
}

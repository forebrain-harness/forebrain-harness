package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

func TestPrimaryAgentsAPIListsAndSwitches(t *testing.T) {
	home := t.TempDir()
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-1"},
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace")}).WithConfig(cfg)}
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(cfg)
	env.ConfigPath = filepath.Join(home, "forebrain.yaml")
	_ = os.WriteFile(env.ConfigPath, []byte("agents:\n  definitions:\n    main:\n      primary: true\n"), 0o600)
	s := &Server{Home: home, Env: env, Runner: runner}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/agents/primary", nil)
	s.handlePrimaryAgents(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"active_id":"main"`)
	require.Contains(t, rr.Body.String(), filepath.ToSlash(filepath.Join(home, "workspace")))

	body, _ := json.Marshal(map[string]string{"agent_id": "review"})
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/agents/primary/switch", bytes.NewReader(body))
	s.handlePrimaryAgentSwitch(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"active_id":"review"`)
	// Multi-active ApplyAgent pointer-swaps env.Runner/Server.Runner to the
	// target tenant's base runner; pre-switch runner instances are not mutated.
	require.Equal(t, "review", s.Runner.AgentName)
	require.Equal(t, filepath.Join(home, "workspaces", "review"), s.Runner.WorkspaceRoot)
	require.Equal(t, "main", runner.AgentName, "old base runner must not be mutated in place")

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/agents/primary", nil)
	s.handlePrimaryAgents(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"active_id":"review"`)
}

func TestAgentRosterIncludesPrimaryAndLiveSubagent(t *testing.T) {
	home := t.TempDir()
	cfg := &appcfg.Root{}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main": {},
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(cfg)
	env.ConfigPath = filepath.Join(home, "forebrain.yaml")
	_ = os.WriteFile(env.ConfigPath, []byte("agents:\n  definitions:\n    main:\n      primary: true\n"), 0o600)
	s := &Server{Home: home, Env: env}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := agent.RegistryFor(s.stateRoot()).Start(agent.HistoryEntry{
		AgentID:     "agent-1",
		TaskID:      "task-1",
		RunID:       "run-1",
		SessionID:   "roster-session",
		Task:        "review API",
		Status:      agent.StatusRunning,
		StartedAt:   time.Now().Unix(),
		UpdatedAt:   time.Now().Unix(),
		AgentType:   "verification",
		RuntimeKind: "typed_subagent",
	}, cancel)
	t.Cleanup(func() {
		h.Finish(agent.HistoryEntry{
			AgentID:   "agent-1",
			TaskID:    "task-1",
			RunID:     "run-1",
			SessionID: "roster-session",
			Status:    agent.StatusCancelled,
			UpdatedAt: time.Now().Unix(),
		})
	})
	_ = ctx

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/agents/roster?session_id=roster-session", nil)
	s.handleAgentRoster(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"kind":"primary"`)
	require.Contains(t, rr.Body.String(), `"id":"main"`)
	require.Contains(t, rr.Body.String(), `"kind":"subagent"`)
	require.Contains(t, rr.Body.String(), `"id":"agent-1"`)
	require.Contains(t, rr.Body.String(), `"run_id":"run-1"`)
}

// TestAgentRosterExcludesChildConversations pins that the agent roster lists
// only the primary agent and live subagents, not the conversation's child
// sessions. A migrated subagent transcript (or a fork) is a child conversation
// with source ” and a parent link; listing it as an "available" subagent row
// painted a ghost the reader could not open — its id is a session id, not an
// agent view key. Those conversations stay reachable through /subagents.
func TestAgentRosterExcludesChildConversations(t *testing.T) {
	home := t.TempDir()
	cfg := &appcfg.Root{}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {}}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(cfg)
	env.ConfigPath = filepath.Join(home, "forebrain.yaml")
	_ = os.WriteFile(env.ConfigPath, []byte("agents:\n  definitions:\n    main:\n      primary: true\n"), 0o600)
	s := &Server{Home: home, Env: env, Sessions: state.NewSessionStore(db, "main")}

	// A child conversation of the roster session, as a migrated subagent
	// transcript lands: source '' (a plain conversation) under a parent link.
	require.NoError(t, s.Sessions.Ensure(context.Background(), "roster-session", "the conversation"))
	require.NoError(t, s.Sessions.Ensure(context.Background(), "cli-roster-session-agent-a1", "Cold-read plans 484 and 485"))
	require.NoError(t, s.Sessions.SetParentSessionID(context.Background(), "cli-roster-session-agent-a1", "roster-session"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = ctx
	h := agent.RegistryFor(s.stateRoot()).Start(agent.HistoryEntry{
		AgentID: "agent-live", TaskID: "task-live", RunID: "run-live",
		SessionID: "roster-session", Task: "write plans", Status: agent.StatusRunning,
		StartedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
		AgentType: "general-purpose", RuntimeKind: "typed_subagent",
	}, cancel)
	t.Cleanup(func() {
		h.Finish(agent.HistoryEntry{AgentID: "agent-live", TaskID: "task-live", RunID: "run-live", SessionID: "roster-session", Status: agent.StatusCancelled, UpdatedAt: time.Now().Unix()})
	})

	rr := httptest.NewRecorder()
	s.handleAgentRoster(rr, httptest.NewRequest(http.MethodGet, "/api/agents/roster?session_id=roster-session", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `"id":"agent-live"`)
	require.NotContains(t, body, "cli-roster-session-agent-a1")
	require.NotContains(t, body, `"status":"available"`)
}

// TestAgentRosterPagesRunningRowsWithSessionTitles pins the subagent page's
// answer: the running-only filter and the search run on the server, the
// longest-running subagent leads, each row names the conversation it ran in —
// the dispatcher's session, whose title it carries — and a page-bearing
// request counts every matching row.
func TestAgentRosterPagesRunningRowsWithSessionTitles(t *testing.T) {
	home := t.TempDir()
	cfg := &appcfg.Root{}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {}}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(cfg)
	env.ConfigPath = filepath.Join(home, "forebrain.yaml")
	_ = os.WriteFile(env.ConfigPath, []byte("agents:\n  definitions:\n    main:\n      primary: true\n"), 0o600)
	s := &Server{
		Home:     home,
		Env:      env,
		Sessions: state.NewSessionStore(db, "main"),
	}
	now := time.Now().Unix()
	for _, entry := range []agent.HistoryEntry{
		{
			AgentID: "agent-long", RunID: "run-long", SessionID: "parent-long", WorkerSessionID: "ws-long",
			AgentType: "verification", Title: "review the API",
			Status: agent.StatusRunning, StartedAt: now - 300, UpdatedAt: now,
		},
		{
			AgentID: "agent-short", RunID: "run-short", SessionID: "parent-short", WorkerSessionID: "ws-short",
			AgentType: "explore", Title: "read the logs",
			Status: agent.StatusRunning, StartedAt: now - 60, UpdatedAt: now,
		},
	} {
		cancel := func() {}
		handle := agent.RegistryFor(s.stateRoot()).Start(entry, cancel)
		t.Cleanup(func() {
			handle.Finish(agent.HistoryEntry{
				AgentID: entry.AgentID, RunID: entry.RunID,
				Status: agent.StatusCancelled, UpdatedAt: time.Now().Unix(),
			})
		})
	}
	// The conversation each subagent ran in, titled differently from the
	// worker session it was given: the row's title must be the parent's.
	require.NoError(t, s.Sessions.Ensure(context.Background(), "parent-long", "Review thread"))
	require.NoError(t, s.Sessions.Ensure(context.Background(), "parent-short", "Log thread"))
	require.NoError(t, s.Sessions.Ensure(context.Background(), "ws-long", "Plan review"))
	require.NoError(t, s.Sessions.Ensure(context.Background(), "ws-short", "Log triage"))

	type answer struct {
		Records []struct {
			ID              string `json:"id"`
			Kind            string `json:"kind"`
			Label           string `json:"label"`
			SessionID       string `json:"session_id"`
			ParentSessionID string `json:"parent_session_id"`
			SessionTitle    string `json:"session_title"`
			ElapsedSeconds  int    `json:"elapsed_seconds"`
		} `json:"records"`
		Total    int `json:"total"`
		Page     int `json:"page"`
		PageSize int `json:"page_size"`
	}
	list := func(target string) answer {
		t.Helper()
		rr := httptest.NewRecorder()
		s.handleAgentRoster(rr, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out answer
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		return out
	}

	// The primary agent is not at work here, so the running rows are the two
	// subagents; the one that started first has been at work longest and
	// leads.
	first := list("/api/agents/roster?page=1&page_size=1&running=1")
	require.Equal(t, 2, first.Total)
	require.Equal(t, 1, first.Page)
	require.Equal(t, 1, first.PageSize)
	require.Len(t, first.Records, 1)
	require.Equal(t, "agent-long", first.Records[0].ID)
	require.Equal(t, "ws-long", first.Records[0].SessionID)
	require.Equal(t, "parent-long", first.Records[0].ParentSessionID)
	require.Equal(t, "Review thread", first.Records[0].SessionTitle)
	require.Greater(t, first.Records[0].ElapsedSeconds, 100)

	second := list("/api/agents/roster?page=2&page_size=1&running=1")
	require.Equal(t, 2, second.Page)
	require.Len(t, second.Records, 1)
	require.Equal(t, "agent-short", second.Records[0].ID)
	require.Equal(t, "parent-short", second.Records[0].ParentSessionID)
	require.Equal(t, "Log thread", second.Records[0].SessionTitle)

	// The search box reads the label and the task's short name.
	searched := list("/api/agents/roster?page=1&page_size=10&running=1&q=logs")
	require.Equal(t, 1, searched.Total)
	require.Equal(t, "agent-short", searched.Records[0].ID)

	// Without a page the whole roster is still there, primary agent included,
	// and no paging fields beside it.
	whole := list("/api/agents/roster")
	require.Len(t, whole.Records, 3)
	require.Equal(t, 0, whole.Total)
	kinds := []string{}
	for _, row := range whole.Records {
		kinds = append(kinds, row.Kind)
	}
	require.Equal(t, []string{"primary", "subagent", "subagent"}, kinds)
}

func TestAgentAPICancelsLiveSubagentByStableID(t *testing.T) {
	home := t.TempDir()
	s := &Server{Home: home}
	called := false
	ctx, cancel := context.WithCancel(context.Background())
	h := agent.RegistryFor(s.stateRoot()).Start(agent.HistoryEntry{
		AgentID:   "agent-cancel",
		TaskID:    "task-cancel",
		RunID:     "run-cancel",
		SessionID: "session-cancel",
		Status:    agent.StatusRunning,
		UpdatedAt: time.Now().Unix(),
	}, func() {
		called = true
		cancel()
	})
	t.Cleanup(func() {
		h.Finish(agent.HistoryEntry{
			AgentID:   "agent-cancel",
			TaskID:    "task-cancel",
			RunID:     "run-cancel",
			SessionID: "session-cancel",
			Status:    agent.StatusCancelled,
			UpdatedAt: time.Now().Unix(),
		})
	})
	_ = ctx

	cancelled, err := s.cancelSubagent("agent-cancel")

	require.NoError(t, err)
	require.True(t, cancelled)
	require.True(t, called)
}

// crudServer builds a Server whose persisted config is a temp forebrain.yaml,
// so the write paths exercise real save + reload like production.
var crudHome string

func crudServer(t *testing.T) (*Server, string) {
	t.Helper()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n      - provider: openai\n        model: gpt-5\n        api_key: ${TEST_KEY}\n        base_url: http://127.0.0.1:9/v1\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(seed), 0o600))
	cfg, err := loadPersistedDocumentForTest(cfgPath)
	require.NoError(t, err)
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, cfg)
	crudHome = home
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(&cfg)
	env.ConfigPath = cfgPath
	s := &Server{Home: home, Env: env}
	t.Cleanup(func() {})
	return s, cfgPath
}

func postJSON(t *testing.T, s *Server, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	s.handlePrimaryAgentCreate(rr, req)
	return rr
}

// withID puts a router-style :id param into the request context the way the
// real router would, for handlers tested outside a routed server.
func withID(r *http.Request, id string) *http.Request {
	return withNamedParam(r, "id", id)
}

func withNamedParam(r *http.Request, name, value string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ParamsKey, Params{{Key: name, Value: value}}))
}

func TestPrimaryAgentCreatePersistsDefinition(t *testing.T) {
	s, cfgPath := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "helper", "name": "Helper", "description": "extra hands",
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"id":"helper"`)
	require.Contains(t, rr.Body.String(), `"name":"Helper"`)

	// The definition lands in the agents section (plan 188), and the seeded
	// file is not touched by a section write.
	stored := configSectionRow(t, s.Env.SQL, "agents")
	require.Contains(t, stored, "\"helper\":")
	require.Contains(t, stored, "\"display_name\":\"Helper\"")
	before := mustRead(t, cfgPath)
	require.NotContains(t, before, "helper:")
	// Workspace subdirectories are materialised for the new tenant at its
	// conventional root.
	require.DirExists(t, filepath.Join(home(), "workspaces", "helper", "skills"))
}

// The unified create's subagent role (P3): primary false lands the definition
// with the body it runs on, and the listing answers without it — the response
// is the primary agents' listing, which a subagent definition is not part of.
func TestPrimaryAgentCreateSubagentDefinition(t *testing.T) {
	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]any{
		"id":            "repo-auditor",
		"description":   "audits one repository area",
		"primary":       false,
		"system_prompt": "You audit repositories.",
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	// The listing is the primary agents' alone: the new definition plays the
	// subagent role, which no primary listing carries.
	require.NotContains(t, rr.Body.String(), "repo-auditor")

	stored := configSectionRow(t, s.Env.SQL, "agents")
	require.Contains(t, stored, `"repo-auditor":{"primary":false,"description":"audits one repository area","system_prompt":"You audit repositories."}`)
	// A subagent definition owns no workspace: none is materialised for it.
	_, err := os.Stat(filepath.Join(home(), "workspaces", "repo-auditor"))
	require.True(t, os.IsNotExist(err))
}

// The lifecycle key a subagent definition used to carry is not part of the
// write contract: a create carrying it is refused by the strict decode before
// the definition is judged, on a body that would otherwise create one.
func TestPrimaryAgentWriteRefusesRetiredLifecycleKey(t *testing.T) {
	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]any{
		"id":            "repo-auditor",
		"primary":       false,
		"system_prompt": "You audit repositories.",
		"continuable":   false,
	})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "unknown field")
	require.NotContains(t, configSectionRow(t, s.Env.SQL, "agents"), `"repo-auditor":`,
		"a refused create writes no definition")
}

// The subagent role's create refusals: a body nobody wrote (the write-path
// requirement the shared routes carry too), a workspace it cannot own, and a
// subagent body beside primary true.
func TestPrimaryAgentCreateSubagentRefusals(t *testing.T) {
	s, _ := crudServer(t)
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "no system prompt",
			body: map[string]any{"id": "repo-auditor", "primary": false},
			want: "system_prompt required",
		},
		{
			name: "a workspace root it cannot own",
			body: map[string]any{"id": "repo-auditor", "primary": false, "system_prompt": "p", "workspace_root": "/tmp/elsewhere"},
			want: "no workspace root of its own",
		},
		{
			name: "a subagent body beside primary true",
			body: map[string]any{"id": "helper", "system_prompt": "p"},
			want: "carries no subagent body",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", tc.body)
			require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
			require.Contains(t, rr.Body.String(), tc.want)
			require.NotContains(t, configSectionRow(t, s.Env.SQL, "agents"), `"`+tc.body["id"].(string)+`":`,
				"a refused create writes no definition")
		})
	}
}

// The update judges the request by the stored role (P3): a subagent
// definition's body is replaced whole and its role, display name and order
// stay; a primary's page refuses the body fields.
func TestPrimaryAgentUpdateSubagentBody(t *testing.T) {
	s, _ := crudServer(t)
	seed := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]any{
		"id": "repo-auditor", "primary": false, "system_prompt": "You audit repositories.",
	})
	require.Equal(t, http.StatusOK, seed.Code, seed.Body.String())

	raw, _ := json.Marshal(map[string]any{"system_prompt": "You audit everything."})
	rr := httptest.NewRecorder()
	req := withID(httptest.NewRequest(http.MethodPut, "/api/agents/primary/repo-auditor", bytes.NewReader(raw)), "repo-auditor")
	s.handlePrimaryAgentUpdate(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	stored := configSectionRow(t, s.Env.SQL, "agents")
	require.Contains(t, stored, `"repo-auditor":{"primary":false,"system_prompt":"You audit everything."}`)
	require.NotContains(t, stored, "You audit repositories.")

	// A primary's update refuses the body fields.
	raw, _ = json.Marshal(map[string]any{"system_prompt": "p"})
	rr = httptest.NewRecorder()
	req = withID(httptest.NewRequest(http.MethodPut, "/api/agents/primary/main", bytes.NewReader(raw)), "main")
	s.handlePrimaryAgentUpdate(rr, req)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "carries no subagent body")
}

func TestPrimaryAgentCreateRejectsDuplicateID(t *testing.T) {
	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "main",
	})
	require.Equal(t, http.StatusConflict, rr.Code)
}

// A built-in subagent type is not a primary agent: its definitions key is the
// type's install-wide default, which IsEffectivePrimaryAgent never treats as a
// primary agent however it is flagged. Creating one is refused before anything
// is written, with the verdict the /config panel's creation flow gives (plan
// 313), and a real id still goes through. The six reserved keys are the four the
// model may dispatch and the two the system dispatches itself (P3 ruling #8).
func TestPrimaryAgentCreateRejectsBuiltInSubagentTypeIDs(t *testing.T) {
	for _, id := range []string{"explore", "plan", "general-purpose", "verification", "plan-reviewer", "goal-evaluator"} {
		t.Run(id, func(t *testing.T) {
			s, _ := crudServer(t)
			rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{"id": id})
			require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
			require.Contains(t, rr.Body.String(), "names a built-in subagent type")
			require.NotContains(t, configSectionRow(t, s.Env.SQL, "agents"), `"`+id+`":`,
				"a refused create writes no definition")
		})
	}

	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{"id": "review-agent"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, configSectionRow(t, s.Env.SQL, "agents"), `"review-agent":`)
}

// The workspace root is derived from the agent id. A caller's expected root
// is checked against it — not merely for existing somewhere — and a mismatch
// is refused before anything is written.
func TestPrimaryAgentCreateChecksExpectedWorkspaceRoot(t *testing.T) {
	s, _ := crudServer(t)
	elsewhere := t.TempDir()
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "ghost", "workspace_root": elsewhere,
	})
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "derived from the agent id")
	require.NotContains(t, configSectionRow(t, s.Env.SQL, "agents"), "ghost:")

	// The derived root is accepted even though it does not exist yet; the
	// create is what materialises it.
	rr = postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "ghost", "workspace_root": filepath.Join(home(), "workspaces", "ghost"),
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	// Every write answers with the listing, active agent included.
	require.Contains(t, rr.Body.String(), `"active_id":"main"`)
}

func TestPrimaryAgentUpdateChangesOnlyPresentation(t *testing.T) {
	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "helper", "name": "Helper",
	})
	require.Equal(t, http.StatusOK, rr.Code)

	raw, _ := json.Marshal(map[string]string{"name": "Renamed", "description": "new desc"})
	rr = httptest.NewRecorder()
	req := withID(httptest.NewRequest(http.MethodPut, "/api/agents/primary/helper", bytes.NewReader(raw)), "helper")
	s.handlePrimaryAgentUpdate(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"name":"Renamed"`)

	// The definition's other fields (primary flag) are untouched: a created
	// tenant stays a tenant.
	persisted, err := s.persistedConfig(context.Background())
	require.NoError(t, err)
	def := persisted.Agents.Definitions["helper"]
	require.Equal(t, "Renamed", def.DisplayName)
	require.Equal(t, "new desc", def.Description)
	require.True(t, def.Primary)
}

func TestPrimaryAgentDeleteGuards(t *testing.T) {
	s, _ := crudServer(t)
	rr := postJSON(t, s, http.MethodPost, "/api/agents/primary", map[string]string{
		"id": "helper",
	})
	require.Equal(t, http.StatusOK, rr.Code)

	// The built-in default agent cannot be deleted — and as the active one it
	// is refused twice over.
	req := withID(httptest.NewRequest(http.MethodDelete, "/api/agents/primary/main", nil), "main")
	rr = httptest.NewRecorder()
	s.handlePrimaryAgentDelete(rr, req)
	require.Equal(t, http.StatusConflict, rr.Code)

	// Deleting a non-default, non-active agent removes it from the listing.
	rr = httptest.NewRecorder()
	req = withID(httptest.NewRequest(http.MethodDelete, "/api/agents/primary/helper", nil), "helper")
	s.handlePrimaryAgentDelete(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), `"id":"helper"`)
}

// home returns the temp home the CRUD fixture rooted its config in.
func home() string {
	return crudHome
}

// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model an entry names, with the row ids llm-1,
// llm-2, … in order. A definition names one of them with default_model.
// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model an entry names — `model: [a, b]` expanding
// the way a provider list used to — with the row ids llm-1, llm-2, … in order.
// A definition names one of them with default_model; a built-in subagent type
// names one in agents.subagent_models.<type>.
func modelRowsForTest(entries ...appcfg.AgentLLMProviderConfig) []appcfg.LLMModelConfig {
	var rows []appcfg.LLMModelConfig
	for _, entry := range entries {
		models := append(appcfg.StringList(nil), entry.Models...)
		if len(models) == 0 && entry.Model != "" {
			models = appcfg.StringList{entry.Model}
		}
		if len(models) == 0 {
			models = appcfg.StringList{""}
		}
		for _, model := range models {
			rows = append(rows, appcfg.LLMModelConfig{
				ID:          fmt.Sprintf("llm-%d", len(rows)+1),
				Provider:    entry.Provider,
				Model:       model,
				BaseURL:     entry.BaseURL,
				APIPath:     entry.APIPath,
				APIKey:      entry.APIKey,
				Params:      append(appcfg.LLMRequestParams(nil), entry.Params...),
				URLVerbatim: entry.URLVerbatim,
			})
		}
	}
	return rows
}

// TestPrimaryAgentCreateAcceptsModelRowReferences pins the section-write
// contract (owner 2026-11-19, reported bug): the agents section is written on
// its own, so the root handed to the validator carries no model table. A global
// row that references a model-table row id must still validate — the reference
// resolves against the install's table, not against the empty section root.
func TestPrimaryAgentCreateAcceptsModelRowReferences(t *testing.T) {
	f := newSubagentRootFixture(t, nil)
	rowID := seedGlobalModelRow(t, f, "anthropic", "claude-sonnet-4-5")
	seedAgentsSection(t, f, func(a *appcfg.AgentsSection) {
		a.GoalEvaluator = appcfg.SubagentConfig{Model: rowID, ReasoningEffort: "high"}
	})

	rec := f.do(t, http.MethodPost, "/api/agents/primary", map[string]any{"id": "e2e-probe", "name": "E2E probe"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// TestPrimaryAgentCreateAdoptsItsWrite pins the second half of the create bug
// (owner 2026-11-19). The section lands in the state database, but the process
// keeps running the snapshot it loaded until a reload composes it again: a
// create that is not adopted answers 200 while the very next call still reports
// the agent as unknown — exactly what the switch that follows a create does.
//
// The environment is opened the way a process opens it (ComposedPersistedConfig
// over the state database), because a hand-built environment answers nothing
// about adoption: its configuration is set directly rather than composed.
func TestPrimaryAgentCreateAdoptsItsWrite(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-start\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(raw), 0o600))
	// An install that would create an agent runs on a model: the row lives in
	// the table, which exists before the process opens its configuration.
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	seedDB, err := state.OpenStateFromHome(ctx, home, "")
	require.NoError(t, err)
	_, err = (&state.LLMModelStore{DB: seedDB}).Create(ctx, state.LLMModel{
		ID: "llm-start", Provider: "deepseek", Model: "deepseek-v4",
		APIKey: "sk-adopt-start", BaseURL: "http://127.0.0.1:9/v1",
	})
	require.NoError(t, err)
	require.NoError(t, seedDB.Close())
	env, err := process.Open(ctx, process.OpenOptions{Home: home, ConfigPath: cfgPath, NoLaunchProject: true, SessionSource: "webchat"})
	require.NoError(t, err)
	defer env.Close()
	// Open installs three process-wide handles over this home — the section
	// validator, the model catalog overrides and the OAuth overlay store — and
	// they outlive the environment. Clearing them keeps a later test in this
	// binary from resolving anything out of a home that is already gone.
	t.Cleanup(func() {
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})

	s := &Server{Home: home, Env: env, Runner: env.Runner, Sessions: env.Deps.SessionStore, RunRT: env.Deps.RunRT}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	body := strings.NewReader(`{"id":"e2e-probe","name":"E2E probe"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/agents/primary", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Server.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The running configuration — what a switch reads — must already know it.
	lists, err := run.LoadAgentConfigsFromRoot(s.liveCfg())
	require.NoError(t, err)
	_, found := lists["e2e-probe"]
	require.True(t, found, "the created agent is missing from the running configuration")
}

// TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument: the primary
// agent write body is read through the shared budget, so a body past it is 413
// and a second document is 400 trailing JSON content instead of the first one
// being applied.
func TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument(t *testing.T) {
	var req primaryAgentWriteRequest
	rec := httptest.NewRecorder()
	oversize := `{"id":"` + strings.Repeat("a", 1<<17) + `"}`
	if decodePrimaryAgentBody(rec, httptest.NewRequest(http.MethodPost, "/api/agents/primary", strings.NewReader(oversize)), &req) {
		t.Fatal("an oversize body decoded")
	}
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	require.Equal(t, "request body too large", strings.TrimSpace(rec.Body.String()))

	rec = httptest.NewRecorder()
	trailing := httptest.NewRequest(http.MethodPost, "/api/agents/primary", strings.NewReader(`{"id":"a"}{"id":"b"}`))
	if decodePrimaryAgentBody(rec, trailing, &req) {
		t.Fatal("a trailing document decoded")
	}
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()))
}

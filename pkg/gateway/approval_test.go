package gateway

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// mustGatewaySession creates the conversation row a test's runs and actions
// reference; the foreign keys require both to belong to one.
func mustGatewaySession(t *testing.T, db *sql.DB, sid string) {
	t.Helper()
	if err := state.NewSessionStore(db, "main").Ensure(context.Background(), sid, sid); err != nil {
		t.Fatal(err)
	}
}

func TestDetachedApprovalResumePublishesToolAndNestedApprovalHistory(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	runs := &state.RunStore{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "conversation-1", "conversation-1"))
	mustGatewaySession(t, db, "conversation-1")
	runRecord, err := runs.CreateRun(ctx, "conversation-1", "resume")
	require.NoError(t, err)
	s := &Server{RunRT: runs}

	runCtx := tool.WithConversationSessionID(tool.WithRunID(ctx, runRecord.ID), "conversation-1")
	runCtx = s.withDetachedGatewayApprovalHooks(runCtx, "conversation-1", runRecord.ID)
	stepHook := tool.StepHookFromContext(runCtx, nil)
	require.NotNil(t, stepHook)
	stepHook(runCtx, tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-1", ToolName: "read_file",
		Output: map[string]any{"content": "done"},
	})
	s.publishDetachedGatewayApprovalRequest(ctx, "conversation-1", &tool.RequiresActionError{
		RunID: runRecord.ID, ActionID: "action-2", ActionKind: "shell", ToolName: "shell",
		AgentID: "agent-2", SubagentType: "explore", ToolInput: map[string]any{"command": "git status"},
	})

	page, err := runs.ListSessionEvents(ctx, "conversation-1", 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 2)
	require.Equal(t, event.RunEventToolCompleted, page.Events[0].Type)
	require.Equal(t, event.RunEventApprovalReq, page.Events[1].Type)
	var approval event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(page.Events[1].Payload, &approval))
	require.Equal(t, "action-2", approval.ActionID)
	require.Equal(t, "agent-2", approval.AgentID)
	require.Equal(t, "explore", approval.SubagentType)
}

// The detached approval path names the gated call on the event it writes,
// the same way the socket path does, so a web-initiated session's reload
// anchors the gate's records at the right call too.
func TestDetachedApprovalRequestNamesTheGatedCall(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	runs := &state.RunStore{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "conversation-1", "conversation-1"))
	mustGatewaySession(t, db, "conversation-1")
	runRecord, err := runs.CreateRun(ctx, "conversation-1", "resume")
	require.NoError(t, err)
	s := &Server{RunRT: runs}

	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("plan")),
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-exit-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: "{}"}},
		),
	}
	s.publishDetachedGatewayApprovalRequest(ctx, "conversation-1", &tool.RequiresActionError{
		RunID: runRecord.ID, ActionID: "action-exit", ActionKind: "exit_plan_mode", ToolName: "exit_plan_mode",
		ToolInput: map[string]any{}, SessionSnapshot: snapshot,
	})

	page, err := runs.ListSessionEvents(ctx, "conversation-1", 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	require.Equal(t, event.RunEventApprovalReq, page.Events[0].Type)
	var approval event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(page.Events[0].Payload, &approval))
	require.Equal(t, "call-exit-1", approval.ToolStepID)
	require.Equal(t, "exit_plan_mode", approval.ActionKind)
}

// A refused call's step reaches the detached path's session event log the
// same way an executed tool's does — the detached hook and the socket hook
// both run through pkg/tool's functions, so this never needed a change to
// gateway source, only this test proves it. Without the denied boundary on
// the event id, the idempotent log would keep the "awaiting approval"
// completion and drop the refusal silently.
// The detached approval continuation files a step's turn-diff companion too,
// not only the step itself: the file change a resumed tool made reaches the
// conversation's log as the same pair the request socket writes, so a web
// reload draws the diff card for a resumed turn.
func TestDetachedApprovalResumeFilesTheTurnDiffCompanion(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	runs := &state.RunStore{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "conversation-1", "conversation-1"))
	mustGatewaySession(t, db, "conversation-1")
	runRecord, err := runs.CreateRun(ctx, "conversation-1", "resume")
	require.NoError(t, err)
	s := &Server{RunRT: runs}

	runCtx := tool.WithConversationSessionID(tool.WithRunID(ctx, runRecord.ID), "conversation-1")
	runCtx = s.withDetachedGatewayApprovalHooks(runCtx, "conversation-1", runRecord.ID)
	stepHook := tool.StepHookFromContext(runCtx, nil)
	require.NotNil(t, stepHook)
	stepHook(runCtx, tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-1", ToolName: "write_file",
		Output: map[string]any{
			"status": "ok",
			"turn_diff": map[string]any{
				"path":         "a.go",
				"added":        1,
				"deleted":      1,
				"unified_diff": "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	})

	page, err := runs.ListSessionEvents(ctx, "conversation-1", 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 2, "the step event and its turn-diff companion")
	require.Equal(t, event.RunEventToolCompleted, page.Events[0].Type)
	require.Equal(t, event.DiffEventTurnUpdated, page.Events[1].Type)
	var diff event.TurnDiffUpdatedPayload
	require.NoError(t, json.Unmarshal(page.Events[1].Payload, &diff))
	require.Len(t, diff.Files, 1)
	require.Equal(t, "a.go", diff.Files[0].Path)
}

func TestHTTPApprovalRejectsWidenedExecPolicyAmendment(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "shell", map[string]any{
		"command": "npm run build", "session_id": "session-1",
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{
		"decision":             "accept_with_execpolicy_amendment",
		"execpolicy_amendment": []string{"npm", "run"},
	})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
	require.Nil(t, s.Runner.EvaluatePermission("Bash", "npm run test").Matched)
}

func TestHTTPApprovalRejectsActionOwnedByAnotherPrimaryAgent(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	otherSessions := state.NewSessionStore(db, "other-agent")
	require.NoError(t, otherSessions.Ensure(ctx, "other-session", "private"))
	currentSessions := state.NewSessionStore(db, "current-agent")
	require.NoError(t, currentSessions.Ensure(ctx, "current-session", "mine"))
	actions := &state.ActionService{DB: db}
	action, err := actions.CreatePending(ctx, "other-session", "shell", map[string]any{
		"command": "cat private.txt", "session_id": "other-session",
	})
	require.NoError(t, err)
	s := &Server{
		Actions: actions, Sessions: currentSessions,
		Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}},
	}

	rr := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "accept"})
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	stored, err := actions.Get(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
}

func TestScopedPendingActionsAreFilteredBeforeTheGlobalDisplayLimit(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	sessions := state.NewSessionStore(db, "current-agent")
	require.NoError(t, sessions.Ensure(ctx, "target-session", "target"))
	require.NoError(t, sessions.Ensure(ctx, "other-session", "other"))
	actions := &state.ActionService{DB: db}
	_, err = db.ExecContext(ctx, `
INSERT INTO fb_actions(id,session_id,kind,status,payload_json,answer_json,error,created_at,updated_at)
VALUES('target-action','target-session','shell','pending','{"session_id":"target-session"}','','',1,1)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 501)
INSERT INTO fb_actions(id,session_id,kind,status,payload_json,answer_json,error,created_at,updated_at)
SELECT printf('noise-%04d',i),'other-session','shell','pending','{"session_id":"other-session"}','','',i+10,i+10 FROM n`)
	require.NoError(t, err)

	s := &Server{Home: t.TempDir(), Actions: actions, Sessions: sessions}
	req := httptest.NewRequest(http.MethodGet, "/api/actions?status=pending&session_id=target-session&limit=10", nil)
	rr := httptest.NewRecorder()
	s.handleActions(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var rows []actionListRow
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "target-action", rows[0].ID)
}

func TestHTTPPatchApprovalIsScopedToOwningSession(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "apply_patch", map[string]any{
		"resolved_paths": []string{"/repo/a.go", "/repo/b.go"}, "session_id": "session-1",
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "accept_for_session"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	for _, path := range []string{"/repo/a.go", "/repo/b.go"} {
		owning := s.Runner.EvaluatePermissionForSession("session-1", "apply_patch", path)
		require.NotNil(t, owning.Matched)
		require.True(t, owning.BypassSandbox)
		other := s.Runner.EvaluatePermissionForSession("session-2", "apply_patch", path)
		require.Nil(t, other.Matched)
		require.False(t, other.BypassSandbox)
	}
}

func TestHTTPRequestPermissionsDecisionControlsScope(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "request_permissions", map[string]any{
		"session_id": "session-1",
		"cwd":        approvalTestCWD(runtime.GOOS),
		"permissions": map[string]any{
			"network": map[string]any{"enabled": true},
		},
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "grant_for_session"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	var response safety.RequestPermissionsResponse
	require.NoError(t, json.Unmarshal([]byte(stored.AnswerJSON), &response))
	require.Equal(t, safety.GrantScopeSession, response.Scope)
	require.NotNil(t, response.Permissions.Network)
	require.True(t, response.Permissions.Network.AllowsNetwork())
}

func TestConcurrentHTTPApprovalLoserCannotApplyRememberedRule(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "shell", map[string]any{
		"command": "npm run build", "session_id": "session-1",
	})
	require.NoError(t, err)

	first := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "accept"})
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	second := postApprovalDecision(t, s, action.ID, map[string]any{
		"decision":             "accept_with_execpolicy_amendment",
		"execpolicy_amendment": []string{"npm", "run", "build"},
	})
	require.Equal(t, http.StatusConflict, second.Code, second.Body.String())
	require.Nil(t, s.Runner.EvaluatePermission("Bash", "npm run build -- --watch").Matched)
}

func TestConcurrentHTTPRequestPermissionsDecisionReturnsConflict(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "request_permissions", map[string]any{
		"session_id": "session-1", "cwd": approvalTestCWD(runtime.GOOS),
		"permissions": map[string]any{"network": map[string]any{"enabled": true}},
	})
	require.NoError(t, err)

	first := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "grant_for_turn"})
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	second := postApprovalDecision(t, s, action.ID, map[string]any{"decision": "decline"})
	require.Equal(t, http.StatusConflict, second.Code, second.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionApproved, stored.Status)
}

func TestHTTPApprovalRejectsTrailingJSON(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "shell", map[string]any{
		"command": "go test ./...", "session_id": "session-1",
	})
	require.NoError(t, err)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/actions/"+action.ID+"/approve",
		bytes.NewBufferString(`{"decision":"accept"} {"decision":"cancel"}`),
	)
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{{Key: "id", Value: action.ID}}))
	rr := httptest.NewRecorder()
	s.handleActionsApprove(rr, req)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
}

func TestHTTPApprovalRejectsClearContextOutsideExitPlan(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "shell", map[string]any{
		"command": "go test ./...", "session_id": "session-1",
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{"clear_context": true})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
}

func TestHTTPExitPlanApprovalAcceptsClearContextWithoutPermissionUpdate(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "exit_plan_mode", map[string]any{
		"action": "exit", "session_id": "session-1",
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{"clear_context": true})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionApproved, stored.Status)
	var answer struct {
		ClearContext bool `json:"clear_context"`
	}
	require.NoError(t, json.Unmarshal([]byte(stored.AnswerJSON), &answer))
	require.True(t, answer.ClearContext)
	require.Equal(t, safety.ModeOnRequest, s.Runner.PermissionSnapshotForSession("session-1").Mode)
}

func TestHTTPRequestPermissionsRequiresServerDecision(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreatePending(context.Background(), "session-1", "request_permissions", map[string]any{
		"session_id": "session-1", "cwd": approvalTestCWD(runtime.GOOS),
		"permissions": map[string]any{"network": map[string]any{"enabled": true}},
	})
	require.NoError(t, err)

	rr := postApprovalDecision(t, s, action.ID, map[string]any{
		"request_permissions_response": map[string]any{
			"scope": "session", "permissions": map[string]any{"network": map[string]any{"enabled": true}},
		},
	})
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	stored, err := actions.Get(context.Background(), action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
}

func newApprovalHTTPServer(t *testing.T) (*Server, *state.ActionService) {
	t.Helper()
	db, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	sessions := state.NewSessionStore(db, "main")
	for _, sid := range []string{"session-1", "session-2", "other-session", "current-session"} {
		require.NoError(t, sessions.Ensure(context.Background(), sid, sid))
	}
	actions := &state.ActionService{DB: db}
	return &Server{Actions: actions, Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}}, actions
}

// approvalTestCWD is an absolute working directory in the host's spelling: the
// request_permissions validator requires one, and "/repo" has no volume on
// Windows.
func approvalTestCWD(goos string) string {
	if goos == "windows" {
		return `C:\repo`
	}
	return "/repo"
}

func postApprovalDecision(t *testing.T, s *Server, actionID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/actions/"+actionID+"/approve", bytes.NewReader(raw))
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{{Key: "id", Value: actionID}}))
	rr := httptest.NewRecorder()
	s.handleActionsApprove(rr, req)
	return rr
}

// postActionAnswer posts one serialized ask answer straight at the answer
// handler with the action id in the route params, the way the router would
// have delivered it. It takes the body already encoded and never touches
// testing.T, so a goroutine may call it.
func postActionAnswer(s *Server, actionID, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/actions/"+actionID+"/answer", bytes.NewBufferString(body))
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{{Key: "id", Value: actionID}}))
	rr := httptest.NewRecorder()
	s.handleActionsAnswer(rr, req)
	return rr
}

// postActionDeny is postActionAnswer for the deny endpoint.
func postActionDeny(s *Server, actionID, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/actions/"+actionID+"/deny", bytes.NewBufferString(body))
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{{Key: "id", Value: actionID}}))
	rr := httptest.NewRecorder()
	s.handleActionsDeny(rr, req)
	return rr
}

// doRoutedAction sends a POST through the router AttachExtraRoutes built, so
// the request passes the real registration and route params instead of a
// hand-injected ParamsKey.
func doRoutedAction(routes *RestServer, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rr, req)
	return rr
}

func TestHTTPActionsAnswerSubmitsAskAnswer(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreateAsk(ctx, state.AskForm{
		SessionID: "session-1",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Ship it?",
			Options: []state.AskOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
		}},
	})
	require.NoError(t, err)

	rr := postActionAnswer(s, action.ID, `{"answers":[{"question_id":"q1","option_ids":["no"]}]}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Header().Get("Content-Type"), "application/json")

	var returned state.Action
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &returned), rr.Body.String())
	require.Equal(t, state.ActionAnswered, returned.Status)
	stored, err := actions.Get(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionAnswered, stored.Status)

	var fromResponse, fromStore state.AskAnswer
	require.NoError(t, json.Unmarshal([]byte(returned.AnswerJSON), &fromResponse))
	require.NoError(t, json.Unmarshal([]byte(stored.AnswerJSON), &fromStore))
	require.Equal(t, fromStore, fromResponse)
	require.Len(t, fromStore.Answers, 1)
	require.Equal(t, "q1", fromStore.Answers[0].QuestionID)
	require.Equal(t, []string{"no"}, fromStore.Answers[0].OptionIDs)
}

func TestHTTPActionsDenyRecordsReason(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{
		"command": "rm -rf build", "session_id": "session-1",
	})
	require.NoError(t, err)

	rr := postActionDeny(s, action.ID, `{"reason":"not safe"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var returned state.Action
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &returned), rr.Body.String())
	require.Equal(t, state.ActionDenied, returned.Status)
	require.Equal(t, "not safe", returned.Error)
	stored, err := actions.Get(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionDenied, stored.Status)
	require.Equal(t, "not safe", stored.Error)

	again := postActionDeny(s, action.ID, `{"reason":"second guess"}`)
	require.Contains(t, []int{http.StatusOK, http.StatusConflict}, again.Code, again.Body.String())
	stored, err = actions.Get(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionDenied, stored.Status)
	require.Equal(t, "not safe", stored.Error, "a later denial must not overwrite the first reason")
}

func TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes(t *testing.T) {
	ctx := context.Background()
	s, actions := newApprovalHTTPServer(t)
	routes := NewRestServer("")
	s.AttachExtraRoutes(routes)

	ask, err := actions.CreateAsk(ctx, state.AskForm{
		SessionID: "session-1",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Proceed?",
			Options: []state.AskOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
		}},
	})
	require.NoError(t, err)
	answerRec := doRoutedAction(routes, "/api/actions/"+ask.ID+"/answer",
		`{"answers":[{"question_id":"q1","option_ids":["yes"]}]}`)
	require.Equal(t, http.StatusOK, answerRec.Code, answerRec.Body.String())
	var answered state.Action
	require.NoError(t, json.Unmarshal(answerRec.Body.Bytes(), &answered), answerRec.Body.String())
	require.Equal(t, state.ActionAnswered, answered.Status)
	storedAsk, err := actions.Get(ctx, ask.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionAnswered, storedAsk.Status)
	var answer state.AskAnswer
	require.NoError(t, json.Unmarshal([]byte(storedAsk.AnswerJSON), &answer))
	require.Len(t, answer.Answers, 1)
	require.Equal(t, "q1", answer.Answers[0].QuestionID)
	require.Equal(t, []string{"yes"}, answer.Answers[0].OptionIDs)

	pending, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{
		"command": "make deploy", "session_id": "session-1",
	})
	require.NoError(t, err)
	denyRec := doRoutedAction(routes, "/api/actions/"+pending.ID+"/deny", `{"reason":"off limits"}`)
	require.Equal(t, http.StatusOK, denyRec.Code, denyRec.Body.String())
	var denied state.Action
	require.NoError(t, json.Unmarshal(denyRec.Body.Bytes(), &denied), denyRec.Body.String())
	require.Equal(t, state.ActionDenied, denied.Status)
	storedPending, err := actions.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionDenied, storedPending.Status)
	require.Equal(t, "off limits", storedPending.Error)
}

func TestHTTPActionsAnswerAndDenyForwardToOwningReplica(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	// The owning replica serves the internal endpoint over the same chain the
	// gateway installs; the wrapper records each forwarded operation before
	// the chain handles it, so forwarding is observed rather than inferred
	// from the shared database's final state.
	owner := newReplicaTestServer(t, db, home, "gateway-owner", "gw-secret", "http://127.0.0.1:1")
	forwarded := make(chan struct{}, 4)
	chain, err := ServeHTTPChain(owner.Env, owner, http.HandlerFunc(http.NotFound))
	require.NoError(t, err)
	ownerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == internalRunOpPath {
			forwarded <- struct{}{}
		}
		chain.ServeHTTP(w, r)
	}))
	t.Cleanup(ownerServer.Close)
	require.NoError(t, owner.RunRT.RegisterReplica(ctx, state.RunOwnerKindGateway, ownerServer.URL, "host-owner"))
	_, err = owner.RunRT.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)

	entry := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://127.0.0.1:2")
	routes := NewRestServer("")
	entry.AttachExtraRoutes(routes)

	actions := &state.ActionService{DB: db}
	ask, err := actions.CreateAsk(ctx, state.AskForm{
		SessionID: "sid",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Continue?",
			Options: []state.AskOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
		}},
	})
	require.NoError(t, err)
	answerRec := doRoutedAction(routes, "/api/actions/"+ask.ID+"/answer",
		`{"answers":[{"question_id":"q1","option_ids":["no"]}]}`)
	require.Equal(t, http.StatusOK, answerRec.Code, answerRec.Body.String())
	var answered state.Action
	require.NoError(t, json.Unmarshal(answerRec.Body.Bytes(), &answered), answerRec.Body.String())
	require.Equal(t, ask.ID, answered.ID)
	require.Equal(t, state.ActionAnswered, answered.Status)
	storedAsk, err := actions.Get(ctx, ask.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionAnswered, storedAsk.Status)
	var answer state.AskAnswer
	require.NoError(t, json.Unmarshal([]byte(storedAsk.AnswerJSON), &answer))
	require.Len(t, answer.Answers, 1)
	require.Equal(t, "q1", answer.Answers[0].QuestionID)
	require.Equal(t, []string{"no"}, answer.Answers[0].OptionIDs)
	require.Len(t, forwarded, 1, "the answer reached the owning replica's internal endpoint")

	pending, err := actions.CreatePending(ctx, "sid", "shell", map[string]any{
		"command": "make deploy", "session_id": "sid",
	})
	require.NoError(t, err)
	denyRec := doRoutedAction(routes, "/api/actions/"+pending.ID+"/deny", `{"reason":"not today"}`)
	require.Equal(t, http.StatusOK, denyRec.Code, denyRec.Body.String())
	var denied state.Action
	require.NoError(t, json.Unmarshal(denyRec.Body.Bytes(), &denied), denyRec.Body.String())
	require.Equal(t, pending.ID, denied.ID)
	require.Equal(t, state.ActionDenied, denied.Status)
	storedPending, err := actions.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionDenied, storedPending.Status)
	require.Equal(t, "not today", storedPending.Error)
	require.Len(t, forwarded, 2, "the denial reached the owning replica's internal endpoint")
}

func TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	otherSessions := state.NewSessionStore(db, "other-agent")
	require.NoError(t, otherSessions.Ensure(ctx, "other-session", "private"))
	currentSessions := state.NewSessionStore(db, "current-agent")
	require.NoError(t, currentSessions.Ensure(ctx, "current-session", "mine"))
	actions := &state.ActionService{DB: db}
	action, err := actions.CreatePending(ctx, "other-session", "shell", map[string]any{
		"command": "cat private.txt", "session_id": "other-session",
	})
	require.NoError(t, err)
	s := &Server{
		Actions: actions, Sessions: currentSessions,
		Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}},
	}

	// Ownership is checked before the answer is applied: an empty answer must
	// still be refused as not found, not parsed into a bad request.
	answerRec := postActionAnswer(s, action.ID, `{"answers":[]}`)
	require.Equal(t, http.StatusNotFound, answerRec.Code, answerRec.Body.String())
	denyRec := postActionDeny(s, action.ID, `{"reason":"mine now"}`)
	require.Equal(t, http.StatusNotFound, denyRec.Code, denyRec.Body.String())

	stored, err := actions.Get(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, stored.Status)
	require.Empty(t, stored.AnswerJSON)
	require.Empty(t, stored.Error)
}

func TestHTTPActionsAnswerAndDenyRejectUnknownID(t *testing.T) {
	s, _ := newApprovalHTTPServer(t)

	answerMissing := postActionAnswer(s, "missing-action-id", `{"answers":[]}`)
	require.Equal(t, http.StatusNotFound, answerMissing.Code, answerMissing.Body.String())
	denyMissing := postActionDeny(s, "missing-action-id", `{"reason":"gone"}`)
	require.Equal(t, http.StatusNotFound, denyMissing.Code, denyMissing.Body.String())

	answerEmpty := postActionAnswer(s, "", `{"answers":[]}`)
	require.Equal(t, http.StatusNotFound, answerEmpty.Code, answerEmpty.Body.String())
	denyEmpty := postActionDeny(s, "", `{"reason":"gone"}`)
	require.Equal(t, http.StatusNotFound, denyEmpty.Code, denyEmpty.Body.String())
}

func TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner(t *testing.T) {
	ctx := context.Background()
	s, actions := newApprovalHTTPServer(t)
	action, err := actions.CreateAsk(ctx, state.AskForm{
		SessionID: "session-1",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Ship it?",
			Options: []state.AskOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
		}},
	})
	require.NoError(t, err)

	type outcome struct {
		kind string
		rec  *httptest.ResponseRecorder
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, 2)
	go func() {
		<-start
		outcomes <- outcome{kind: "answer", rec: postActionAnswer(s, action.ID, `{"answers":[{"question_id":"q1","option_ids":["yes"]}]}`)}
	}()
	go func() {
		<-start
		outcomes <- outcome{kind: "deny", rec: postActionDeny(s, action.ID, `{"reason":"refused"}`)}
	}()
	close(start)

	var winners []string
	losers := 0
	for i := 0; i < 2; i++ {
		got := <-outcomes
		switch got.rec.Code {
		case http.StatusOK:
			winners = append(winners, got.kind)
		case http.StatusBadRequest, http.StatusConflict:
			losers++
		default:
			t.Fatalf("%s returned unexpected status %d: %s", got.kind, got.rec.Code, got.rec.Body.String())
		}
	}
	require.Len(t, winners, 1, "exactly one of the two different decisions must win")
	require.Equal(t, 1, losers)

	stored, err := actions.Get(ctx, action.ID)
	require.NoError(t, err)
	switch winners[0] {
	case "answer":
		require.Equal(t, state.ActionAnswered, stored.Status)
		require.Empty(t, stored.Error)
		var answer state.AskAnswer
		require.NoError(t, json.Unmarshal([]byte(stored.AnswerJSON), &answer))
		require.Len(t, answer.Answers, 1)
		require.Equal(t, "q1", answer.Answers[0].QuestionID)
		require.Equal(t, []string{"yes"}, answer.Answers[0].OptionIDs)
	case "deny":
		require.Equal(t, state.ActionDenied, stored.Status)
		require.Equal(t, "refused", stored.Error)
	default:
		t.Fatalf("unexpected winner %q", winners[0])
	}
}

func (s *Server) applyGatewayApprovalDecision(action *state.Action, choice string, exec safety.ExecPolicyAmendment) error {
	effect, err := s.approvalService().Prepare(action, turn.ApprovalReply{Choice: choice, Exec: exec})
	if err == nil {
		effect()
	}
	return err
}

func TestApprovalWSDataIncludesPermissionSuggestion(t *testing.T) {
	data := approvalWSData(fakePermissionEvaluator{}, "session-1", "a1", "shell", "shell", map[string]any{
		"command":             "npm run build",
		"sandbox_permissions": "require_escalated",
	})
	if data["id"] != "a1" || data["kind"] != "shell" {
		t.Fatalf("unexpected base action payload: %#v", data)
	}
	raw, ok := data["permission_suggestion"].(map[string]any)
	if !ok {
		t.Fatalf("expected permission suggestion payload: %#v", data)
	}
	if raw["permission_tool_name"] != "Bash" {
		t.Fatalf("unexpected permission tool name: %#v", raw["permission_tool_name"])
	}
	if raw["prefix_rule_content"] != "npm run build:*" {
		t.Fatalf("unexpected prefix rule content: %#v", raw["prefix_rule_content"])
	}
	if raw["bypass_sandbox"] != true {
		t.Fatalf("expected sandbox bypass suggestion for host-approved shell action: %#v", raw)
	}
	opts, ok := raw["destination_options"].([]safety.PermissionDestination)
	if !ok {
		t.Fatalf("unexpected destination options payload: %#v", raw["destination_options"])
	}
	if len(opts) != 1 || opts[0] != safety.DestinationOperatorRules {
		t.Fatalf("unexpected destination options: %#v", opts)
	}
}

func TestApprovalWSDataSuppressesExecAmendmentAfterPolicyMatch(t *testing.T) {
	data := approvalWSData(matchedPermissionEvaluator{}, "session-1", "a-policy", "shell", "shell", map[string]any{
		"command": "npm run build",
	})
	raw := data["permission_suggestion"].(map[string]any)
	if options, ok := raw["destination_options"].([]safety.PermissionDestination); !ok || len(options) != 0 {
		t.Fatalf("destination_options=%#v", raw["destination_options"])
	}
	if _, ok := raw["proposed_execpolicy_amendment"]; ok {
		t.Fatalf("matched policy exposed an exec amendment: %#v", raw)
	}
	decisions, ok := raw["available_decisions"].([]any)
	if !ok || len(decisions) != 2 || decisions[0] != "accept" || decisions[1] != "cancel" {
		t.Fatalf("available_decisions=%#v", raw["available_decisions"])
	}
}

// An approval card is judged by the runner the conversation runs on: a rule
// that session holds shapes its card, whatever the gateway's own runner holds.
func TestApprovalCardsAreJudgedByTheSessionsOwnRunner(t *testing.T) {
	facade := &run.Runner{Deps: &run.Deps{}}
	sessionRunner := &run.Runner{Deps: &run.Deps{}}
	sessionRunner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationSession, SessionID: "session-1", Behavior: safety.BehaviorAsk,
		Rules: []safety.PermissionRuleValue{{ToolName: "Bash", CommandPrefix: []string{"npm", "run", "build"}}},
	})
	s := &Server{Core: turn.New(turn.WithPermissionFacade(facade)), Runner: facade, Env: &process.Environment{Runner: sessionRunner}}
	action := state.Action{ID: "a-session", Kind: "shell", SessionID: "session-1", PayloadJSON: `{"command":"npm run build"}`}

	raw := s.actionPermissionSuggestion(context.Background(), action)
	require.NotNil(t, raw)
	_, proposed := raw["proposed_execpolicy_amendment"]
	require.False(t, proposed, "the session's own ask rule decided this card: %#v", raw)
	options, _ := raw["destination_options"].([]safety.PermissionDestination)
	require.Empty(t, options)
}

func TestApprovalWSDataIncludesMCPSuggestion(t *testing.T) {
	toolName := "mcp__code_review_graph__get_minimal_context_tool"
	data := approvalWSData(fakePermissionEvaluator{}, "session-1", "a2", toolName, toolName, map[string]any{
		"repo_root": "/tmp/repo",
	})
	raw, ok := data["permission_suggestion"].(map[string]any)
	if !ok {
		t.Fatalf("expected mcp permission suggestion payload: %#v", data)
	}
	if raw["permission_tool_name"] != toolName {
		t.Fatalf("unexpected permission tool name: %#v", raw["permission_tool_name"])
	}
	exact, _ := raw["exact_rule_content"].(string)
	if exact != "*" || raw["prefix_rule_content"] != "" {
		t.Fatalf("unexpected mcp rule suggestions: %#v", raw)
	}
}

func TestApprovalWSDataRestrictsPromptMCPToOneShot(t *testing.T) {
	toolName := "mcp__demo__write"
	data := approvalWSData(fakePermissionEvaluator{}, "session-1", "a3", toolName, toolName, map[string]any{
		"mcp_approval_mode": "writes",
	})
	raw := data["permission_suggestion"].(map[string]any)
	if raw["one_shot_only"] != true || raw["suggested_destination"] != safety.PermissionDestination("") {
		t.Fatalf("suggestion=%#v", raw)
	}
	if options, ok := raw["destination_options"].([]safety.PermissionDestination); !ok || len(options) != 0 {
		t.Fatalf("destination_options=%#v", raw["destination_options"])
	}
}

func TestGatewayExecPolicyDecisionOnlyAppliesProposedAmendment(t *testing.T) {
	home := t.TempDir()
	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	s := &Server{Runner: runner}
	payload, _ := json.Marshal(map[string]any{"command": "go test ./...", "session_id": "s1"})
	action := &state.Action{SessionID: "s1", Kind: "shell", PayloadJSON: string(payload)}

	if err := s.applyGatewayApprovalDecision(action, "accept_with_execpolicy_amendment", safety.ExecPolicyAmendment{"go"}); err == nil {
		t.Fatal("expected a widened amendment to be rejected")
	}
	if err := s.applyGatewayApprovalDecision(action, "accept_with_execpolicy_amendment", safety.ExecPolicyAmendment{"go", "test"}); err != nil {
		t.Fatal(err)
	}
	decision := runner.EvaluatePermissionForSession("s1", "Bash", "go test ./pkg/tui -run TestX")
	if decision.Behavior != safety.BehaviorAllow || !decision.BypassSandbox || decision.Matched == nil || decision.Matched.Source != safety.SourceOperatorRules {
		t.Fatalf("expected the remembered operator amendment to allow and bypass the sandbox, got %+v", decision)
	}
	if other := runner.EvaluatePermissionForSession("s2", "Bash", "go test ./pkg/tui -run TestX"); other.Behavior != safety.BehaviorAllow || !other.BypassSandbox {
		t.Fatalf("persisted command rule must cover other conversations of this agent: %+v", other)
	}
	// A brand-new permission runtime (app-server restart) reloads from disk.
	rt := safety.NewRuntime()
	rt.LoadFromDisk(runner.Config(), safety.Paths{Home: home, WorkspaceRoot: filepath.Join(home, "workspace")})
	if after := rt.Evaluate("post-restart", "Bash", "go test ./pkg/tui -run TestX", runner.Config(), false); after.Behavior != safety.BehaviorAllow || !after.BypassSandbox {
		t.Fatalf("after restart command memory was lost: %+v", after)
	}
	if _, err := os.Stat(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")); !os.IsNotExist(err) {
		t.Fatalf("command memory must not be persisted to local settings: err=%v", err)
	}
}

func TestGatewayExecPolicyDecisionRejectsExistingPolicyMatch(t *testing.T) {
	runner := &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}
	runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings,
		Behavior: safety.BehaviorAsk,
		Rules:    []safety.PermissionRuleValue{{ToolName: "Bash", CommandPrefix: []string{"npm", "run", "build"}}},
	})
	s := &Server{Runner: runner}
	payload, _ := json.Marshal(map[string]any{"command": "npm run build", "session_id": "s1"})
	action := &state.Action{Kind: "shell", PayloadJSON: string(payload)}
	if err := s.applyGatewayApprovalDecision(
		action, "accept_with_execpolicy_amendment", safety.ExecPolicyAmendment{"npm", "run", "build"},
	); err == nil {
		t.Fatal("expected an exec amendment driven by an existing policy match to be rejected")
	}
}

func TestGatewayPatchSessionDecisionDoesNotCrossSessions(t *testing.T) {
	runner := &run.Runner{Deps: &run.Deps{}}
	s := &Server{Runner: runner}
	payload, _ := json.Marshal(map[string]any{"resolved_paths": []string{"/repo/a.go", "/repo/b.go"}, "session_id": "s1"})
	action := &state.Action{SessionID: "s1", Kind: "apply_patch", PayloadJSON: string(payload)}
	if err := s.applyGatewayApprovalDecision(action, "accept_for_session", nil); err != nil {
		t.Fatal(err)
	}
	if decision := runner.EvaluatePermissionForSession("s1", "apply_patch", "/repo/a.go"); decision.Matched == nil || !decision.BypassSandbox {
		t.Fatalf("expected patch approval in owning session, got %+v", decision)
	}
	if decision := runner.EvaluatePermissionForSession("s2", "apply_patch", "/repo/a.go"); decision.Matched != nil || decision.BypassSandbox {
		t.Fatalf("patch approval leaked across sessions: %+v", decision)
	}
}

// A command with no derivable prefix is offered as itself, so a remote client
// sees the same persistent choice the terminal does.
func TestApprovalWSDataOffersExactCommandWhenNoPrefixDerivable(t *testing.T) {
	data := approvalWSData(fakePermissionEvaluator{}, "session-1", "a-exact", "shell", "shell", map[string]any{
		"command": "gofmt -w internal/a.go && go mod tidy",
	})
	raw := data["permission_suggestion"].(map[string]any)
	if _, ok := raw["proposed_execpolicy_amendment"]; ok {
		t.Fatalf("a compound command must not propose a prefix: %#v", raw)
	}
	decisions, ok := raw["available_decisions"].([]any)
	if !ok || len(decisions) != 3 {
		t.Fatalf("available_decisions=%#v", raw["available_decisions"])
	}
	// The row has to say what remembering covers, so the remember decision
	// carries the server-derived scope rather than only its name: the web
	// words its own sentence from it instead of guessing.
	entry, ok := decisions[1].(map[string]any)
	if !ok {
		t.Fatalf("decisions[1]=%#v", decisions[1])
	}
	body, ok := entry["accept_and_remember"].(map[string]any)
	if !ok {
		t.Fatalf("decisions[1]=%#v", decisions[1])
	}
	scope, ok := body["command_scope"].(safety.CommandApprovalScope)
	if !ok || scope.Kind != safety.CommandApprovalScopeCommandWithVariants ||
		len(scope.Prefixes) != 1 || scope.Prefixes[0] != "go mod" {
		t.Fatalf("command_scope=%#v", body["command_scope"])
	}
	options, ok := raw["destination_options"].([]safety.PermissionDestination)
	if !ok || len(options) != 1 || options[0] != safety.DestinationOperatorRules {
		t.Fatalf("destination_options=%#v", raw["destination_options"])
	}
}

func TestGatewayRememberDecisionRemembersTheExactCommandInSession(t *testing.T) {
	runner := &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}
	s := &Server{Runner: runner}
	command := "gofmt -w internal/a.go && go mod tidy"
	payload, _ := json.Marshal(map[string]any{"command": command, "session_id": "s1"})
	action := &state.Action{SessionID: "s1", Kind: "shell", PayloadJSON: string(payload)}

	if err := s.applyGatewayApprovalDecision(action, "accept_and_remember", nil); err != nil {
		t.Fatal(err)
	}
	decision := runner.EvaluatePermissionForSession("s1", "Bash", command)
	if decision.Behavior != safety.BehaviorAllow || !decision.BypassSandbox || decision.Matched == nil {
		t.Fatalf("remembered command was not applied with sandbox bypass: %+v", decision)
	}
	if other := runner.EvaluatePermissionForSession("s1", "Bash", "go mod tidy"); other.Behavior != safety.BehaviorAllow || !other.BypassSandbox {
		t.Fatalf("clause prefix in remembered set was not applied: %+v", other)
	}
	if other := runner.EvaluatePermissionForSession("s1", "Bash", command+" && rm -rf /tmp/x"); other.Behavior == safety.BehaviorAllow {
		t.Fatalf("exact rule leaked to a longer command: %+v", other)
	}
	if other := runner.EvaluatePermissionForSession("s2", "Bash", command); other.Behavior != safety.BehaviorAllow || !other.BypassSandbox {
		t.Fatalf("remembered command must cover other conversations of this agent: %+v", other)
	}
}

func TestGatewayRememberDecisionPersistsWebFetchDomain(t *testing.T) {
	runner := &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}
	s := &Server{Runner: runner}
	payload, _ := json.Marshal(map[string]any{"url": "https://example.com/docs", "session_id": "s1"})
	action := &state.Action{Kind: "WebFetch", PayloadJSON: string(payload)}

	if err := s.applyGatewayApprovalDecision(action, "accept_and_remember", nil); err != nil {
		t.Fatal(err)
	}
	if decision := runner.EvaluatePermission("WebFetch", "https://example.com/other"); decision.Behavior != safety.BehaviorAllow {
		t.Fatalf("remembered domain was not applied: %+v", decision)
	}
	if decision := runner.EvaluatePermission("WebFetch", "https://elsewhere.example/other"); decision.Matched != nil {
		t.Fatalf("domain rule leaked to another host: %+v", decision)
	}
}

// Remembering is only offered where the service proposed a rule; a client
// cannot invent one for a tool that never had one.
func TestGatewayRememberDecisionRejectsToolsWithNothingProposed(t *testing.T) {
	s := &Server{Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}}
	payload, _ := json.Marshal(map[string]any{"query": "golang generics", "session_id": "s1"})
	action := &state.Action{Kind: "WebSearch", PayloadJSON: string(payload)}
	if err := s.applyGatewayApprovalDecision(action, "accept_and_remember", nil); err == nil {
		t.Fatal("expected accept_and_remember to be unavailable for WebSearch")
	}
}

// A local allow rule without sandbox bypass still produces an escalation
// prompt. Choosing "don't ask again" on that prompt adds a session rule that
// lifts the sandbox for this session, while the agent-writable local rule
// itself still never widens the sandbox.
func TestGatewayExecPolicyDecisionAllowsUpgradingAMatchedAllowRule(t *testing.T) {
	runner := &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}
	runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings,
		Behavior: safety.BehaviorAllow,
		Rules:    []safety.PermissionRuleValue{{ToolName: "Bash", CommandPrefix: []string{"go", "test"}}},
	})
	s := &Server{Runner: runner}
	payload, _ := json.Marshal(map[string]any{"command": "go test ./...", "session_id": "s1"})
	action := &state.Action{SessionID: "s1", Kind: "shell", PayloadJSON: string(payload)}
	if err := s.applyGatewayApprovalDecision(
		action, "accept_with_execpolicy_amendment", safety.ExecPolicyAmendment{"go", "test"},
	); err != nil {
		t.Fatal(err)
	}
	if decision := runner.EvaluatePermissionForSession("s1", "Bash", "go test ./..."); decision.Behavior != safety.BehaviorAllow ||
		decision.Matched == nil || !decision.BypassSandbox {
		t.Fatalf("session rule did not upgrade the local allow with sandbox bypass: %+v", decision)
	}
}

type fakePermissionEvaluator struct{}

func (fakePermissionEvaluator) EvaluatePermissionForSession(sessionID, toolName, input string) safety.Decision {
	return safety.Decision{
		Behavior: safety.BehaviorAsk,
		Mode:     safety.ModeOnRequest,
		Reason:   "default_ask",
	}
}

type matchedPermissionEvaluator struct{}

func (matchedPermissionEvaluator) EvaluatePermissionForSession(sessionID, toolName, input string) safety.Decision {
	return safety.Decision{
		Behavior: safety.BehaviorAsk,
		Mode:     safety.ModeOnRequest,
		Reason:   "matched_ask_rule",
		Matched: &safety.PermissionRule{
			Behavior: safety.BehaviorAsk,
			Value:    safety.PermissionRuleValue{ToolName: toolName, CommandPrefix: []string{"npm", "run", "build"}},
			Source:   safety.SourceLocalSettings,
		},
	}
}

// The web surface answers a subagent's gate where the subagent is running, so
// a fanout child pauses on a question instead of being reported as a failed
// task. This is the same behaviour the terminal has; both go through pkg/turn.
func TestGatewaySubagentApprovalResumesTheChildInPlace(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{
		"command": "git grep -l todo", "session_id": "session-1", "subagent_type": "plan",
	})
	require.NoError(t, err)

	rae := &tool.RequiresActionError{
		RunID: "child-run-1", ActionID: action.ID, ActionKind: "shell", ToolName: "shell",
		SubagentType: "plan", AgentID: "task-1",
		ToolInput:       map[string]any{"command": "git grep -l todo"},
		SessionSnapshot: []llm.Message{llm.UserMessage(llm.Text("investigate"))},
	}

	var published []wsServerMsg
	var mu sync.Mutex
	go func() {
		// Stands in for the person clicking Approve in the web UI.
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(published) > 0
		}, 2*time.Second, 5*time.Millisecond)
		_, err := actions.Approve(context.Background(), action.ID, "web")
		require.NoError(t, err)
	}()

	resumeCtx, err := s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", func(msg wsServerMsg) {
		mu.Lock()
		published = append(published, msg)
		mu.Unlock()
	})
	require.NoError(t, err)
	require.NotNil(t, resumeCtx)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, published)
	require.Equal(t, "requires_action", published[0].Op)
	require.Contains(t, published[0].Message, "plan")

	require.Equal(t, action.ID, tool.ApprovedActionIDFromContext(resumeCtx))
	resume := tool.ToolApprovalResumeFromContext(resumeCtx)
	require.NotNil(t, resume)
	require.False(t, resume.Denied)
	require.Len(t, resume.Session, 1)
}

// A denial is an answer, not a failure: the child continues and adapts, with
// the person's feedback in front of it.
func TestGatewaySubagentApprovalDenialResumesWithFeedback(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "rm -rf /", "session_id": "session-1"})
	require.NoError(t, err)
	rae := &tool.RequiresActionError{
		RunID: "child-run-1", ActionID: action.ID, ActionKind: "shell", ToolName: "shell",
		SessionSnapshot: []llm.Message{llm.UserMessage(llm.Text("investigate"))},
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Deny(context.Background(), action.ID, "read the file instead")
		require.NoError(t, err)
	}()

	resumeCtx, err := s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
	require.NoError(t, err)
	resume := tool.ToolApprovalResumeFromContext(resumeCtx)
	require.NotNil(t, resume)
	require.True(t, resume.Denied)
	require.Equal(t, "read the file instead", resume.DenyReason)
}

// Cancelling ends the child's run: there is no answer to continue from.
func TestGatewaySubagentApprovalCancelEndsTheChild(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "ls", "session_id": "session-1"})
	require.NoError(t, err)
	rae := &tool.RequiresActionError{RunID: "child-run-1", ActionID: action.ID, ActionKind: "shell", ToolName: "shell"}
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Cancel(context.Background(), action.ID, "not now")
		require.NoError(t, err)
	}()

	_, err = s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cancelled while waiting for tool approval")
}

// The live subagent gate names its gated call on the request, the same call the
// detached and inline paths and the terminal now name (the ask branch made the
// terminal's subagent approval carry tool_step_id). A surface anchors the gate's
// records to that call; without it a web-dispatched subagent gate cannot place them.
func TestGatewaySubagentApprovalRequestNamesTheGatedCall(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "ls", "session_id": "session-1"})
	require.NoError(t, err)
	rae := &tool.RequiresActionError{
		RunID: "child-run-1", ActionID: action.ID, ActionKind: "shell", ToolName: "shell",
		OriginatingToolCallID: "call-sub-1",
	}
	var captured wsServerMsg
	writeMsg := func(m wsServerMsg) { captured = m }
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Cancel(context.Background(), action.ID, "not now")
		require.NoError(t, err)
	}()
	_, err = s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", writeMsg)
	require.Error(t, err)
	require.Equal(t, "requires_action", captured.Op)
	data, ok := captured.Data.(map[string]any)
	require.True(t, ok, "requires_action data must be a map")
	require.Equal(t, "call-sub-1", data["tool_step_id"], "the live subagent gate must name its gated call")
}

// A gate whose call nothing names carries no tool_step_id: neither an
// originating id nor a snapshot pending call. The key is absent, not empty.
func TestGatewaySubagentApprovalRequestOmitsUnnamedCall(t *testing.T) {
	s, actions := newApprovalHTTPServer(t)
	ctx := context.Background()
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "ls", "session_id": "session-1"})
	require.NoError(t, err)
	rae := &tool.RequiresActionError{RunID: "child-run-1", ActionID: action.ID, ActionKind: "shell", ToolName: "shell"}
	var captured wsServerMsg
	writeMsg := func(m wsServerMsg) { captured = m }
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Cancel(context.Background(), action.ID, "not now")
		require.NoError(t, err)
	}()
	_, err = s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", writeMsg)
	require.Error(t, err)
	data, ok := captured.Data.(map[string]any)
	require.True(t, ok)
	_, present := data["tool_step_id"]
	require.False(t, present, "an unnamed call must not carry a tool_step_id key")
}

// The live dispatcher owns the resume before the request goes out, while the
// durable wait remains available for restart recovery.
func TestGatewaySubagentApprovalReleasesTheParkBeforeAsking(t *testing.T) {
	db, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx := context.Background()
	actions := &state.ActionService{DB: db}
	// The resume claim is taken under the process owner; a test server's
	// store carries one the way process.Open gives the real one.
	runs := &state.RunStore{DB: db, Owner: "gateway-test"}
	s := &Server{Actions: actions, RunRT: runs, Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}}

	mustGatewaySession(t, db, "session-1")
	child, err := runs.CreateRun(ctx, "session-1", "investigate")
	require.NoError(t, err)
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "ls", "session_id": "session-1"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, child.ID, state.Wait{
		RunID: child.ID, ActionID: action.ID, ToolName: "shell", ToolInputJSON: `{"command":"ls"}`,
	}))
	s.runController().TrackRuntime(child.ID, "session-1", func() {}, nil)
	require.True(t, s.runController().WaitApproval(child.ID))

	rae := &tool.RequiresActionError{RunID: child.ID, ActionID: action.ID, ActionKind: "shell", ToolName: "shell"}
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Approve(context.Background(), action.ID, "web")
		require.NoError(t, err)
	}()
	resumeCtx, err := s.promptGatewaySubagentApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
	require.NoError(t, err)

	// The process owner marker plus controller CAS stop a second continuation;
	// the row is intentionally retained until the resumed attempt settles.
	foundRun, wait, findErr := runs.FindRunByAction(ctx, action.ID)
	require.NoError(t, findErr)
	require.Equal(t, child.ID, foundRun)
	require.Equal(t, s.approvalResumeOwner(), wait.ResumeOwner)
	rn, err := runs.GetRun(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, rn.Status, "an answered child is running again, whether the answer was yes or no")
	require.False(t, s.runController().ClaimResume(child.ID, "session-1"), "the run phase must no longer be claimable")
	resume := tool.ToolApprovalResumeFromContext(resumeCtx)
	require.NotNil(t, resume)
	require.NotNil(t, resume.BeginContinuation)
	require.NotNil(t, resume.EndContinuation)

	// The fence is the replay's, not the decision's: it opens when the approved
	// call runs and closes with it, so nothing outside that window looks like a
	// tool whose outcome is unknown.
	require.NoError(t, resume.BeginContinuation(ctx))
	_, fenced, err := runs.FindRunByAction(ctx, action.ID)
	require.NoError(t, err)
	require.Equal(t, state.WaitResumePhaseExecutionStarted, fenced.ResumePhase)
	resume.EndContinuation(ctx)
	stored, err := runs.GetWaitForRun(ctx, child.ID)
	require.NoError(t, err)
	require.Nil(t, stored, "the replay is over, so its continuation is too")
}

func TestGatewayRecoveryDoesNotContinueCancelledApproval(t *testing.T) {
	db, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx := context.Background()
	actions := &state.ActionService{DB: db}
	runs := &state.RunStore{DB: db}
	s := &Server{Actions: actions, RunRT: runs, Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}}

	mustGatewaySession(t, db, "session-1")
	rn, err := runs.CreateRun(ctx, "session-1", "do not continue")
	require.NoError(t, err)
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "rm nope", "session_id": "session-1"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: action.ID, ToolName: "shell"}))
	_, err = actions.Cancel(ctx, action.ID, "cancelled while gateway was down")
	require.NoError(t, err)

	s.resumeGatewayRun(action.ID, false)
	_, _, err = runs.FindRunByAction(ctx, action.ID)
	require.ErrorIs(t, err, state.ErrRunNotFound)
	stored, err := runs.GetRun(ctx, rn.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusCancelled, stored.Status)
}

func TestGatewayApprovalExpiryIsDurableVisibleAndTerminal(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	actions := &state.ActionService{DB: db}
	runs := &state.RunStore{DB: db}
	s := &Server{Actions: actions, RunRT: runs}

	mustGatewaySession(t, db, "session-expiry")
	runRecord, err := runs.CreateRun(ctx, "session-expiry", "wait for approval")
	require.NoError(t, err)
	action, err := actions.CreatePending(ctx, "session-expiry", "shell", map[string]any{"session_id": "session-expiry"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, runRecord.ID, state.Wait{
		RunID: runRecord.ID, ActionID: action.ID, ToolName: "shell",
	}))
	expired, err := actions.ExpireIfPending(ctx, action.ID, "approval ttl expired")
	require.NoError(t, err)
	require.True(t, expired)

	s.expireGatewayApproval(ctx, action.ID)

	stored, err := runs.GetRun(ctx, runRecord.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusFailed, stored.Status)
	_, _, err = runs.FindRunByAction(ctx, action.ID)
	require.ErrorIs(t, err, state.ErrRunNotFound)
	page, err := runs.ListSessionEvents(ctx, "session-expiry", 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 2)
	require.Equal(t, event.RunEventApprovalResolved, page.Events[0].Type)
	require.Equal(t, event.RunEventTurnError, page.Events[1].Type)
	var resolved event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(page.Events[0].Payload, &resolved))
	require.Equal(t, "expired", resolved.Decision)
}

// Every way a run ends carries its checklist facts — a cancelled or failed
// run closes with the same worked line a completed one does — and a
// subagent's checklist recorded under the run is never what it reports.
func TestRunEndingsCarryTheRunsChecklistFacts(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	runs := &state.RunStore{DB: db}
	s := &Server{RunRT: runs}

	mustGatewaySession(t, db, "session-plan")
	rn, err := runs.CreateRun(ctx, "session-plan", "work through a checklist")
	require.NoError(t, err)
	require.NoError(t, s.RunEvents().Publish(ctx, event.NewRunEvent("plan-1", rn.ID, "session-plan", event.RunEventPlanUpdated,
		event.PlanUpdatedPayload{Completed: 2, Total: 5, Items: []event.PlanUpdateItem{{ID: "3", Content: "wire the API", Status: "in_progress"}}}, time.Now())))
	require.NoError(t, s.RunEvents().Publish(ctx, event.NewRunEvent("plan-sub", rn.ID, "session-plan", event.RunEventPlanUpdated,
		event.PlanUpdatedPayload{Completed: 9, Total: 9, AgentID: "worker-1"}, time.Now())))

	require.NoError(t, s.publishGatewayRunEvent(ctx, "session-plan", rn.ID, event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"}))
	require.NoError(t, s.publishGatewayRunEvent(ctx, "session-plan", rn.ID, event.RunEventTurnError, event.TurnErrorPayload{Error: "boom", Message: "boom"}))

	want := event.RunPlanFacts{PlanDone: 2, PlanTotal: 5}
	cancelled, err := runs.ListRunEventsOfTypes(ctx, rn.ID, event.RunEventTurnCancelled)
	require.NoError(t, err)
	require.Len(t, cancelled, 1)
	var cancelledPayload event.TurnCancelledPayload
	require.NoError(t, json.Unmarshal(cancelled[0].Payload, &cancelledPayload))
	require.Equal(t, want, cancelledPayload.RunPlanFacts)

	failed, err := runs.ListRunEventsOfTypes(ctx, rn.ID, event.RunEventTurnError)
	require.NoError(t, err)
	require.Len(t, failed, 1)
	var failedPayload event.TurnErrorPayload
	require.NoError(t, json.Unmarshal(failed[0].Payload, &failedPayload))
	require.Equal(t, want, failedPayload.RunPlanFacts)
}

// A run reaped as abandoned while its process was alive goes on to report its
// real ending. The web history keeps one error block per run and the first one
// wins, so the reap's guess must not be served when the real error exists.
func TestSupersededAbandonedErrorIsNotServed(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	runs := &state.RunStore{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "c1", "c1"))
	mustGatewaySession(t, db, "c1")
	withReal, err := runs.CreateRun(ctx, "c1", "a")
	require.NoError(t, err)
	onlyReap, err := runs.CreateRun(ctx, "c1", "b")
	require.NoError(t, err)
	s := &Server{RunRT: runs}
	abandoned := event.TurnErrorPayload{Error: turn.AbandonedRunReason, Detail: &event.TurnErrorDetail{Code: "run_abandoned"}}
	require.NoError(t, s.publishGatewayRunEvent(ctx, "c1", withReal.ID, event.RunEventTurnError, abandoned))
	require.NoError(t, s.publishGatewayRunEvent(ctx, "c1", withReal.ID, event.RunEventTurnError, event.TurnErrorPayload{Error: "no such host"}))
	require.NoError(t, s.publishGatewayRunEvent(ctx, "c1", onlyReap.ID, event.RunEventTurnError, abandoned))

	page, err := runs.ListSessionEvents(ctx, "c1", 0, 0, 10)
	require.NoError(t, err)
	got := s.withoutSupersededAbandonedErrors(ctx, page.Events)
	require.Len(t, got, 2)
	require.Contains(t, string(got[0].Payload), "no such host")
	require.Equal(t, onlyReap.ID, got[1].RunID)
}

// rejectedStopExecutor stands where the real run executor does: it records
// the approval-resume state the dispatch carried and answers the way the
// orchestration answers a stopped resume — run.ErrTurnStoppedByRejection,
// verified separately in pkg/run — so no model request stands between the
// refusal and the run's ending.
type rejectedStopExecutor struct {
	mu     sync.Mutex
	states []rejectedStopResumeRecord
}

// rejectedStopResumeRecord is the resume state's test-visible half. The state
// itself carries a sync.Once, so it is read where it lives rather than copied.
type rejectedStopResumeRecord struct {
	stopped  bool
	denied   bool
	messages int
}

func (x *rejectedStopExecutor) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	if started != nil {
		started(req.ExistingRunID)
	}
	x.mu.Lock()
	if st := tool.ToolApprovalResumeFromContext(ctx); st != nil {
		x.states = append(x.states, rejectedStopResumeRecord{stopped: st.Stopped, denied: st.Denied, messages: len(st.Session)})
	}
	x.mu.Unlock()
	return nil, run.ErrTurnStoppedByRejection
}

func (x *rejectedStopExecutor) recorded() []rejectedStopResumeRecord {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]rejectedStopResumeRecord(nil), x.states...)
}

func newRejectedStopGateway(t *testing.T) (*Server, *state.RunStore, *state.ActionService, *rejectedStopExecutor) {
	t.Helper()
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	mustGatewaySession(t, db, "s1")
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db, Owner: "gateway-test"}
	actions := &state.ActionService{DB: db}
	executor := &rejectedStopExecutor{}
	s := &Server{
		RunRT: runs, Actions: actions, Sessions: sessions,
		Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}},
		Core: turn.New(
			turn.WithRunEventStore(runs), turn.WithSessionStore(sessions),
			turn.WithRunExecutor(executor),
		),
	}
	return s, runs, actions, executor
}

// A cancelled gate of the primary agent's own turn records the refusal before
// the run ends (plan 129): one continuation carries the stopped resume state
// with the wait's snapshot, the run finishes cancelled, no model request and
// no error event stand behind it, and the wait row is gone.
func TestGatewayPrimaryGateCancelRunsTheRejectedStopResume(t *testing.T) {
	s, runs, actions, executor := newRejectedStopGateway(t)
	ctx := context.Background()
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "ls", "session_id": "s1"})
	require.NoError(t, err)
	rn, err := runs.CreateRun(ctx, "s1", "run them")
	require.NoError(t, err)
	snapshot := []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`},
	})}
	require.NoError(t, runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"ls"}`, SessionSnapshot: snapshot,
	}))
	_, err = actions.Cancel(ctx, act.ID, "not now")
	require.NoError(t, err)
	stored, err := actions.Get(ctx, act.ID)
	require.NoError(t, err)

	s.abortGatewayRunForAction(stored)

	require.Eventually(t, func() bool {
		got, getErr := runs.GetRun(ctx, rn.ID)
		return getErr == nil && got.Status == state.RunStatusCancelled
	}, 2*time.Second, 10*time.Millisecond, "the refusal ends the run as a cancel")

	states := executor.recorded()
	require.Len(t, states, 1, "exactly one continuation, the stopped resume")
	require.True(t, states[0].stopped)
	require.False(t, states[0].denied)
	require.Equal(t, 1, states[0].messages, "the wait's snapshot travels with the refusal")

	wait, err := runs.GetWaitForRun(ctx, rn.ID)
	require.NoError(t, err)
	require.Nil(t, wait, "the run is no longer parked on the refused action")
	page, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 10)
	require.NoError(t, err)
	for _, evt := range page.Events {
		require.NotEqual(t, event.RunEventTurnError, evt.Type, "a refusal without words is not a failure: %s", evt.Type)
	}
}

// A subagent's own gate keeps the direct cancel: there is no primary turn to
// stop, so no continuation is dispatched at all (plan 129 leaves the child's
// semantics alone).
func TestGatewaySubagentGateCancelKeepsTheDirectAbort(t *testing.T) {
	s, runs, actions, executor := newRejectedStopGateway(t)
	ctx := context.Background()
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "ls", "session_id": "s1", "agent_id": "agent-7", "subagent_type": "explore",
	})
	require.NoError(t, err)
	rn, err := runs.CreateRun(ctx, "s1", "child work")
	require.NoError(t, err)
	snapshot := []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`},
	})}
	require.NoError(t, runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"ls"}`, SessionSnapshot: snapshot,
	}))
	_, err = actions.Cancel(ctx, act.ID, "not now")
	require.NoError(t, err)
	stored, err := actions.Get(ctx, act.ID)
	require.NoError(t, err)

	s.abortGatewayRunForAction(stored)

	require.Eventually(t, func() bool {
		got, getErr := runs.GetRun(ctx, rn.ID)
		return getErr == nil && got.Status == state.RunStatusCancelled
	}, 2*time.Second, 10*time.Millisecond)
	require.Empty(t, executor.recorded(), "a subagent's cancel must not dispatch a continuation")
}

// ---- plan 127: the primary agent's gates answered in place over the wire ----

// newInlineApprovalServer builds a server the inline approval loop can run on:
// a run store with an owner token (the lease this process holds), an action
// service, and a core so the generic resume paths are real code under test.
func newInlineApprovalServer(t *testing.T) (*Server, *state.RunStore, *state.ActionService) {
	t.Helper()
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	actions := &state.ActionService{DB: db}
	runs := &state.RunStore{DB: db, Owner: "gateway-inline-test"}
	mustGatewaySession(t, db, "session-1")
	s := &Server{Actions: actions, RunRT: runs, Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}, Core: turn.New()}
	return s, runs, actions
}

// inlinePrimaryGate parks one primary run on a shell approval with the parked
// call in its snapshot, the shape the action hook leaves behind.
func inlinePrimaryGate(t *testing.T, runs *state.RunStore, actions *state.ActionService) (*state.Run, *state.Action, *tool.RequiresActionError) {
	t.Helper()
	ctx := context.Background()
	runRow, err := runs.CreateRun(ctx, "session-1", "inline gate")
	require.NoError(t, err)
	action, err := actions.CreatePending(ctx, "session-1", "shell", map[string]any{"command": "echo hi", "session_id": "session-1"})
	require.NoError(t, err)
	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("go")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "call-inline", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}}),
	}
	require.NoError(t, runs.SetWaitingAction(ctx, runRow.ID, state.Wait{
		RunID: runRow.ID, ActionID: action.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"echo hi"}`, SessionSnapshot: snapshot,
	}))
	return runRow, action, &tool.RequiresActionError{
		RunID: runRow.ID, ActionID: action.ID, ActionKind: "shell", ToolName: "shell",
		OriginatingToolCallID: "call-inline",
		ToolInput:             map[string]any{"command": "echo hi"}, SessionSnapshot: snapshot,
	}
}

// The web answers the primary agent's own gate where the call is: the request
// reaches the websocket with the parked call's tool step, the approve endpoint
// resolves the action, and the generic resume path is fenced off by the live
// loop's lease — the turn continues in the one run it always was.
func TestGatewayInlineApprovalApprovesInTheSameRun(t *testing.T) {
	s, runs, actions := newInlineApprovalServer(t)
	ctx := context.Background()
	runRow, action, rae := inlinePrimaryGate(t, runs, actions)

	var published []wsServerMsg
	var mu sync.Mutex
	// The approver answers beside the gate: as soon as the gate publishes, it
	// approves, and the gate unblocks. It is bounded by the test — a goroutine
	// still inside Approve after the test returns races the TempDir cleanup
	// (seen under -race) — and reports through t.Error, because FailNow is
	// legal only on the test's own goroutine.
	var approver sync.WaitGroup
	approver.Add(1)
	t.Cleanup(approver.Wait)
	go func() {
		defer approver.Done()
		deadline := time.Now().Add(5 * time.Second)
		for {
			mu.Lock()
			publishedCount := len(published)
			mu.Unlock()
			if publishedCount > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Error("the inline gate never published its requires_action message")
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := actions.Approve(context.Background(), action.ID, "web"); err != nil {
			t.Errorf("approve the inline action: %v", err)
		}
	}()

	resumeCtx, err := s.promptGatewayInlineApproval(ctx, rae, "req-1", "session-1", func(msg wsServerMsg) {
		mu.Lock()
		published = append(published, msg)
		mu.Unlock()
	})
	require.NoError(t, err)
	require.Equal(t, action.ID, tool.ApprovedActionIDFromContext(resumeCtx))
	// The answered call's fence renews the continuation lease in a goroutine of
	// its own, writing to the state database every third of a lease. This test
	// never replays the call, so it releases the fence the way the turn does
	// after the replay: left open, that renewal outlives the test and writes into
	// a state database the test is about to close and remove under it.
	t.Cleanup(func() { tool.EndApprovalContinuation(resumeCtx) })

	mu.Lock()
	require.NotEmpty(t, published)
	require.Equal(t, "requires_action", published[0].Op)
	require.Equal(t, "call-inline", anyMap(published[0].Data)["tool_step_id"])
	mu.Unlock()

	list, err := runs.ListRunsBySession(ctx, "session-1", 10)
	require.NoError(t, err)
	require.Len(t, list, 1, "no second run: the turn continued in place")

	// The endpoint's resume dispatch cannot claim the continuation this live
	// loop holds, whichever door it tries. It runs the real continuation in this
	// test's own goroutine: production starts the dispatch on one that outlives
	// the response, and under -race and full-suite load that resume was still
	// reading the state database — opening a connection, and with it the WAL
	// sidecar files — while the test's TempDir cleanup removed the directory,
	// which failed the test with "directory not empty".
	previous := dispatchGatewayResume
	dispatchGatewayResume = func(srv *Server, actionID string, clearedContext bool) {
		srv.resumeGatewayRun(actionID, clearedContext)
	}
	t.Cleanup(func() { dispatchGatewayResume = previous })
	s.resumeGatewayRunIfParked(ctx, action.ID, false)
	claimed, err := runs.ClaimWaitResume(ctx, runRow.ID, action.ID, "another-process")
	require.NoError(t, err)
	require.False(t, claimed, "a second process must not resume past a live in-place loop")
}

// A denial answers the one call and the turn keeps going: the resume carries
// the denial and the user's words.
func TestGatewayInlineApprovalDenialRefusesOnlyThatCall(t *testing.T) {
	s, runs, actions := newInlineApprovalServer(t)
	ctx := context.Background()
	_, action, rae := inlinePrimaryGate(t, runs, actions)
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, err := actions.Deny(context.Background(), action.ID, "use read-only tools")
		require.NoError(t, err)
	}()
	resumeCtx, err := s.promptGatewayInlineApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
	require.NoError(t, err)
	// The answered call's fence renews the lease in a goroutine of its own; the
	// call is never replayed here, so the test releases it before the state
	// database it writes to is closed.
	t.Cleanup(func() { tool.EndApprovalContinuation(resumeCtx) })
	resume := tool.ToolApprovalResumeFromContext(resumeCtx)
	require.NotNil(t, resume)
	require.True(t, resume.Denied)
	require.Equal(t, "use read-only tools", resume.DenyReason)
}

// A cancellation is the refusal without words: the loop hands back the stop
// error, the run is left alive for the turn to finish as a cancel, and no
// rejected-stop continuation runs beside the live loop.
func TestGatewayInlineApprovalCancelStopsInPlace(t *testing.T) {
	s, runs, actions := newInlineApprovalServer(t)
	ctx := context.Background()
	runRow, action, rae := inlinePrimaryGate(t, runs, actions)
	go func() {
		time.Sleep(20 * time.Millisecond)
		next, err := actions.Cancel(context.Background(), action.ID, "not now")
		require.NoError(t, err)
		// The generic cancel handling must not touch the live loop's run.
		s.abortGatewayRunForAction(next)
	}()
	_, err := s.promptGatewayInlineApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
	require.ErrorIs(t, err, tool.ErrApprovalRejectedStop)
	require.Eventually(t, func() bool {
		rn, rerr := runs.GetRun(ctx, runRow.ID)
		return rerr == nil && rn != nil && rn.Status != state.RunStatusCancelled && rn.Status != state.RunStatusFailed
	}, 2*time.Second, 10*time.Millisecond, "the run stays alive: the turn itself finishes the refusal")
	list, err := runs.ListRunsBySession(ctx, "session-1", 10)
	require.NoError(t, err)
	require.Len(t, list, 1, "no rejected-stop continuation run beside the live turn")
}

// Expiry while the loop owns the gate leaves the run to the loop: the durable
// expiry is visible, but the run is not failed underneath a live turn.
func TestGatewayInlineApprovalExpiryLeavesTheLiveLoopInCharge(t *testing.T) {
	s, runs, actions := newInlineApprovalServer(t)
	ctx := context.Background()
	runRow, action, rae := inlinePrimaryGate(t, runs, actions)
	loopDone := make(chan error, 1)
	go func() {
		_, err := s.promptGatewayInlineApproval(ctx, rae, "req-1", "session-1", func(wsServerMsg) {})
		loopDone <- err
	}()
	require.Eventually(t, func() bool {
		wait, err := runs.GetWaitForRun(ctx, runRow.ID)
		return err == nil && wait != nil && wait.ResumeOwner == s.approvalResumeOwner()
	}, 2*time.Second, 5*time.Millisecond, "the live loop must hold the lease first")

	expired, err := actions.ExpireIfPending(ctx, action.ID, "approval ttl expired")
	require.NoError(t, err)
	require.True(t, expired)
	s.expireGatewayApproval(ctx, action.ID)

	select {
	case err := <-loopDone:
		require.Error(t, err)
		require.Contains(t, err.Error(), "cancelled while waiting for tool approval")
	case <-time.After(5 * time.Second):
		t.Fatal("the in-place loop never observed the expiration")
	}
	rn, err := runs.GetRun(ctx, runRow.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusWaitingAction, rn.Status, "the expired gate did not fail the live run")
}

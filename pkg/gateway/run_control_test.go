package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestHandleRunSubagentsUsesAppCore(t *testing.T) {
	workspace := t.TempDir()
	require.NoError(t, agent.AppendHistory(workspace, agent.HistoryEntry{
		TaskID:      "task-1",
		RunID:       "child-1",
		ParentRunID: "parent-1",
		SessionID:   "session-1",
		Task:        "first",
		Status:      agent.StatusRunning,
		StartedAt:   10,
		UpdatedAt:   20,
	}))

	core := turn.New(
		turn.WithWorkspaceRoot(workspace),
		turn.WithChildRunStore(stubGatewayChildRunStore{
			list: []state.Run{
				{ID: "child-1", ParentRunID: "parent-1", SessionID: "session-1", Status: state.RunStatusRunning, UpdatedAt: 20},
				{ID: "child-2", ParentRunID: "parent-1", SessionID: "session-1", Status: state.RunStatusDone, UpdatedAt: 15},
			},
		}),
	)
	s := &Server{Core: core}
	req := httptest.NewRequest(http.MethodGet, "/api/runs/parent-1/subagents?status=running", nil)
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{
		{Key: "id", Value: "parent-1"},
	}))
	rr := httptest.NewRecorder()

	s.handleRunSubagents(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var body struct {
		RunID   string               `json:"run_id"`
		Runs    []state.Run          `json:"runs"`
		Records []agent.HistoryEntry `json:"records"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	require.Equal(t, "parent-1", body.RunID)
	require.Len(t, body.Runs, 1)
	require.Equal(t, "child-1", body.Runs[0].ID)
	require.Len(t, body.Records, 1)
	require.Equal(t, "task-1", body.Records[0].TaskID)
}

type stubGatewayChildRunStore struct {
	list []state.Run
}

func (s stubGatewayChildRunStore) ListChildRuns(ctx context.Context, parentRunID string, limit int, statuses ...state.RunStatus) ([]state.Run, error) {
	allowed := map[state.RunStatus]struct{}{}
	for _, status := range statuses {
		allowed[status] = struct{}{}
	}
	out := make([]state.Run, 0, len(s.list))
	for _, run := range s.list {
		if parentRunID != "" && run.ParentRunID != parentRunID {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[run.Status]; !ok {
				continue
			}
		}
		out = append(out, run)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type stubGatewayRunEventStore struct {
	run    *state.Run
	events []state.SessionEvent
}

func (s stubGatewayRunEventStore) GetRun(ctx context.Context, id string) (*state.Run, error) {
	return s.run, nil
}

func (s stubGatewayRunEventStore) ListRunEvents(ctx context.Context, runID string, limit int) ([]state.SessionEvent, error) {
	return append([]state.SessionEvent(nil), s.events...), nil
}

func (s stubGatewayRunEventStore) ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]state.Run, error) {
	if s.run == nil || s.run.SessionID != sessionID {
		return nil, nil
	}
	return []state.Run{*s.run}, nil
}

// The run events endpoint reads the durable log through the engine's core; the
// rows it returns are the stored events themselves, in the order they were
// recorded, stamped with the current wire schema version.
func TestHandleRunEventsUsesAppCore(t *testing.T) {
	core := turn.New(turn.WithRunEventStore(stubGatewayRunEventStore{
		run: &state.Run{ID: "r1", SessionID: "s1"},
		events: []state.SessionEvent{
			{ID: "evt-1", Sequence: 1, RunID: "r1", SessionID: "s1", Type: event.RunEventAssistantDelta, Payload: json.RawMessage(`{"text":"hi"}`)},
			{ID: "evt-2", Sequence: 2, RunID: "r1", SessionID: "s1", Type: event.RunEventToolCompleted, Payload: json.RawMessage(`{"tool_name":"read_file"}`)},
		},
	}))
	s := &Server{Core: core}
	req := httptest.NewRequest(http.MethodGet, "/api/runs/r1/events?limit=5", nil)
	req = req.WithContext(context.WithValue(req.Context(), ParamsKey, Params{{Key: "id", Value: "r1"}}))
	rr := httptest.NewRecorder()

	s.handleRunEvents(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var body struct {
		RunID     string           `json:"run_id"`
		SessionID string           `json:"session_id"`
		Events    []event.RunEvent `json:"events"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	require.Equal(t, "r1", body.RunID)
	require.Equal(t, "s1", body.SessionID)
	require.Len(t, body.Events, 2)
	require.Equal(t, event.RunEventAssistantDelta, body.Events[0].Type)
	require.Equal(t, event.RunEventToolCompleted, body.Events[1].Type)
	require.Equal(t, event.RunEventSchemaVersion, body.Events[0].SchemaVersion)
}

// TestHandleRunCancelLeavesARunningRunToItsDriver pins that cancelling a run
// in flight only stops it: whatever drives the run ends it, and it is that end
// which hands the queue back, so the hand-back is always reported before the
// run's end on the driver's own connection rather than racing it from here.
func TestHandleRunCancelLeavesARunningRunToItsDriver(t *testing.T) {
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(context.Background(), "sid", "work")
	require.NoError(t, err)

	called := false
	require.True(t, s.runController().Track(rr.ID, "sid", func() { called = true }))
	q, _, ok := s.runController().Queue(rr.ID)
	require.True(t, ok)
	require.True(t, q.FollowUp(run.Input{Text: "next", MentionImages: []string{"shots/a.png"}}))

	w := cancelRunRequest(t, s, rr.ID)
	var out struct {
		OK      bool `json:"ok"`
		Preview struct {
			Queued []string `json:"queued_messages"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.True(t, out.OK)
	require.True(t, called)
	require.Equal(t, []string{"next"}, out.Preview.Queued, "the queue is still the run's until it ends")
	require.Equal(t, 1, s.runController().Active())
	require.Empty(t, releasedInputSteps(t, s, rr.ID))

	// The driver ends the run.
	s.finishRun(context.Background(), "sid", rr.ID, state.RunStatusCancelled)
	require.Zero(t, s.runController().Active())
	require.Equal(t, []event.QueuedInputReleasedPayload{{Inputs: []event.ReleasedInput{{Text: "next", MentionImages: []string{"shots/a.png"}}}}}, releasedInputSteps(t, s, rr.ID))

	got, err := s.RunRT.GetRun(context.Background(), rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusCancelled, got.Status)
}

// TestHandleRunCancelFinishesARunParkedOnApproval pins the other case: a run
// waiting on an approval has nothing driving it, so the cancel ends it — its
// queue handed back first, then the run's end reported, since nothing else
// would report it.
func TestHandleRunCancelFinishesARunParkedOnApproval(t *testing.T) {
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(context.Background(), "sid", "work")
	require.NoError(t, err)
	require.True(t, s.runController().Track(rr.ID, "sid", func() {}))
	q, _, ok := s.runController().Queue(rr.ID)
	require.True(t, ok)
	require.True(t, q.FollowUp(run.Input{Text: "next", Attachments: []string{"file-1"}}))
	require.True(t, s.runController().WaitApproval(rr.ID))

	cancelRunRequest(t, s, rr.ID)

	require.Zero(t, s.runController().Active())
	require.Equal(t, []event.QueuedInputReleasedPayload{{Inputs: []event.ReleasedInput{{Text: "next", Attachments: []string{"file-1"}}}}}, releasedInputSteps(t, s, rr.ID))
	events, err := s.RunRT.ListRunEvents(context.Background(), rr.ID, 100)
	require.NoError(t, err)
	var order []string
	for _, evt := range events {
		if evt.Type == event.RunEventQueuedInputReleased || evt.Type == event.RunEventTurnCancelled {
			order = append(order, evt.Type)
		}
	}
	require.Equal(t, []string{event.RunEventQueuedInputReleased, event.RunEventTurnCancelled}, order)
}

// newDeliverableGateway builds a gateway server on a coding project's
// conversation with the deliverable engine wired the way the process wires it,
// so a cancel path's frame can be read back with the rows the top-up settled.
type deliverableGateway struct {
	server   *Server
	runs     *state.RunStore
	actions  *state.ActionService
	sessions *state.SessionStore
	root     string
}

func newDeliverableGateway(t *testing.T) *deliverableGateway {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	projects := state.NewProjectStore(db, "main")
	project, err := projects.Create(ctx, state.CreateProjectInput{
		Name: "demo", Root: root, ProjectType: state.ProjectTypeCoding,
	})
	require.NoError(t, err)
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.EnsureAt(ctx, "sid", "sid", state.SessionBirth{ProjectID: project.ID}))
	runs := &state.RunStore{DB: db, Owner: "gateway-test"}
	actions := &state.ActionService{DB: db}
	s := &Server{
		Home:     home,
		RunRT:    runs,
		Actions:  actions,
		Sessions: sessions,
		Core: turn.New(
			turn.WithSessionStore(sessions),
			turn.WithRunEventStore(runs),
			turn.WithBatchTasks(nil, sessions, nil),
		),
	}
	return &deliverableGateway{server: s, runs: runs, actions: actions, sessions: sessions, root: root}
}

// writeTracked writes one file into the project and records the write in the
// conversation's ledger, the way a file tool does.
func (e *deliverableGateway) writeTracked(t *testing.T, runID, rel string) string {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("written by the run\n"), 0o644))
	require.NoError(t, e.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: "sid", RunID: runID, Path: path,
	}))
	return path
}

// frameRelPaths reads back the delivered files one persisted terminal frame
// carries.
func (e *deliverableGateway) frameRelPaths(t *testing.T, runID, eventType string) []string {
	t.Helper()
	records, err := e.runs.ListRunEventsOfTypes(context.Background(), runID, eventType)
	require.NoError(t, err)
	require.NotEmpty(t, records, "run %s has no %s frame", runID, eventType)
	// The terminal payloads embed RunArtifacts, so the files ride the frame at
	// the top level.
	var payload struct {
		Artifacts []event.Artifact `json:"artifacts"`
	}
	last := records[len(records)-1]
	require.NoError(t, json.Unmarshal(last.Payload, &payload), "decode %s payload: %s", eventType, string(last.Payload))
	out := make([]string, 0, len(payload.Artifacts))
	for _, a := range payload.Artifacts {
		out = append(out, a.RelPath)
	}
	return out
}

func (e *deliverableGateway) runArtifacts(t *testing.T, runID string) []state.Artifact {
	t.Helper()
	rows, err := e.sessions.ListArtifactsForRun(context.Background(), runID)
	require.NoError(t, err)
	return rows
}

// TestCancelParkedRunFrameCarriesSettledDeliverables pins the parked cancel's
// frame: cancelRun ends a run nothing is driving, so it settles the run's
// deliverables before the turn_cancelled frame that lists them.
func TestCancelParkedRunFrameCarriesSettledDeliverables(t *testing.T) {
	env := newDeliverableGateway(t)
	ctx := context.Background()
	run, err := env.runs.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	env.writeTracked(t, run.ID, ".worktrees/demo/src/a.go")
	require.True(t, env.server.runController().Track(run.ID, "sid", func() {}))
	require.True(t, env.server.runController().WaitApproval(run.ID))

	cancelRunRequest(t, env.server, run.ID)

	rows := env.runArtifacts(t, run.ID)
	require.Len(t, rows, 1, "the parked run's write is a deliverable")
	require.Equal(t, state.ArtifactOriginFallback, rows[0].Origin)
	require.Equal(t, []string{".worktrees/demo/src/a.go"}, env.frameRelPaths(t, run.ID, event.RunEventTurnCancelled))
}

// TestCancelledApprovalRecoveryFrameCarriesSettledDeliverables pins the other
// direct ending: a cancelled gate's run goes through cancelGatewayRunDirect,
// which never reaches cancelRun, so it settles before its own frame.
func TestCancelledApprovalRecoveryFrameCarriesSettledDeliverables(t *testing.T) {
	env := newDeliverableGateway(t)
	ctx := context.Background()
	run, err := env.runs.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	env.writeTracked(t, run.ID, ".worktrees/demo/pkg/a.go")
	action, err := env.actions.CreatePending(ctx, "sid", "shell", map[string]any{"command": "go build", "session_id": "sid"})
	require.NoError(t, err)
	require.NoError(t, env.runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: action.ID, ToolName: "shell",
	}))
	_, err = env.actions.Cancel(ctx, action.ID, "not now")
	require.NoError(t, err)
	stored, err := env.actions.Get(ctx, action.ID)
	require.NoError(t, err)

	env.server.abortGatewayRunForAction(stored)

	rows := env.runArtifacts(t, run.ID)
	require.Len(t, rows, 1, "the cancelled gate's run is still a deliverable")
	require.Equal(t, state.ArtifactOriginFallback, rows[0].Origin)
	require.Equal(t, []string{".worktrees/demo/pkg/a.go"}, env.frameRelPaths(t, run.ID, event.RunEventTurnCancelled))
}

func cancelRunRequest(t *testing.T, s *Server, runID string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/cancel", nil)
	req.SetPathValue("id", runID)
	w := httptest.NewRecorder()
	s.handleRunCancel(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w
}

func releasedInputSteps(t *testing.T, s *Server, runID string) []event.QueuedInputReleasedPayload {
	t.Helper()
	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var out []event.QueuedInputReleasedPayload
	for _, evt := range events {
		if evt.Type != event.RunEventQueuedInputReleased {
			continue
		}
		raw, err := json.Marshal(evt.Payload)
		require.NoError(t, err)
		var payload event.QueuedInputReleasedPayload
		require.NoError(t, json.Unmarshal(raw, &payload))
		out = append(out, payload)
	}
	return out
}

// A peer message a finished run never took is not handed to the page: the
// gateway runs it itself as a detached peer turn once the ended run's lock is
// gone, so the page never sends it as something the person typed. What the
// person queued is still published, and nothing is dropped with the run.
func TestFinishRunKeepsTheQueuedPeerMessageForItsOwnTurn(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-release-peer"
	q := trackedQueue(t, s, runID)
	// A live runtime is what a running turn's queue has; the released batch is
	// one boundary's worth of steers, the person's and the peer's together.
	q.Attach(run.NewTurnInputRuntime())

	envelope := `<cross-session-message from="uds:/tmp/peer.sock" from-name="router-peer" from-mode="bypass">` +
		"\nplease confirm the plan\n</cross-session-message>"
	peerIn := run.Input{
		Text:   envelope,
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
		Payload: process.PeerPrompt{
			SessionID: "sid",
			Text:      envelope,
			Origin:    state.MessageOriginPeer,
			MsgID:     "msg-1",
			FromName:  "router-peer",
		},
	}
	personIn := run.Input{Text: "typed follow-up"}

	require.True(t, q.Steer(peerIn))
	require.True(t, q.Steer(personIn))
	s.finishRun(context.Background(), "sid", runID, state.RunStatusDone)

	require.Equal(t, []event.QueuedInputReleasedPayload{{
		Next: []event.ReleasedInput{{Text: "typed follow-up"}},
	}}, releasedInputSteps(t, s, runID), "only the person's message is handed to the page")
	require.False(t, q.Preview().Visible(), "the release took both entries out of the queue")

	// The reported case: the peer message is the queued follow-up when the run
	// ends. It leaves the queue without a release event, because the gateway
	// runs it — the page would draw it as the person's own turn.
	rr, err := s.RunRT.CreateRun(context.Background(), "sid", "the next turn")
	require.NoError(t, err)
	require.True(t, s.runController().Track(rr.ID, "sid", func() {}))
	followUp, _, ok := s.runController().Queue(rr.ID)
	require.True(t, ok)
	require.True(t, followUp.FollowUp(peerIn))
	s.finishRun(context.Background(), "sid", rr.ID, state.RunStatusDone)

	require.Empty(t, releasedInputSteps(t, s, rr.ID), "a peer message is never published as the person's next turn")
	require.False(t, followUp.Preview().Visible(), "the peer message left the queue for its own turn")
}

func TestSplitReleasedInputsSeparatesPeerMessages(t *testing.T) {
	typed := run.Input{Text: "typed"}
	typedLater := run.Input{Text: "typed later"}
	peer := run.Input{Text: "<cross-session-message>hi</cross-session-message>", Origin: state.MessageOriginPeer}
	peerNote := run.Input{Text: "what became of it", Origin: state.MessageOriginPeerStatus}

	cases := []struct {
		name string
		in   []run.Input
		want []run.Input
		peer []run.Input
	}{
		{name: "empty"},
		{name: "person only", in: []run.Input{typed}, want: []run.Input{typed}},
		{name: "peer only", in: []run.Input{peer}, peer: []run.Input{peer}},
		{name: "mixed keeps the order", in: []run.Input{typed, peer, typedLater}, want: []run.Input{typed, typedLater}, peer: []run.Input{peer}},
		{name: "a delivery note is not the person's either", in: []run.Input{peerNote}, peer: []run.Input{peerNote}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			person, peer := splitReleasedInputs(tc.in)
			require.Equal(t, tc.want, person)
			require.Equal(t, tc.peer, peer)
		})
	}
}

func TestRunControllerUsesProcessControl(t *testing.T) {
	ctl := run.NewController()
	s := &Server{Env: &process.Environment{Control: ctl}}
	require.Same(t, ctl, s.runController())
}

func queue(t *testing.T, s *Server, runID string) *run.InputQueue {
	t.Helper()
	ctl := s.runController()
	require.True(t, ctl.Track(runID, "sid", func() {}))
	t.Cleanup(func() { ctl.Untrack(runID) })
	q, _, ok := ctl.Queue(runID)
	require.True(t, ok)
	return q
}

func TestHandleRunInputSteerAndQueueExposePendingInputPreview(t *testing.T) {
	s := &Server{}
	runID := "run-active"
	queue(t, s, runID)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"please adjust"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var steerResp struct {
		Accepted bool `json:"accepted"`
		Preview  struct {
			PendingSteers  []string `json:"pending_steers"`
			RejectedSteers []string `json:"rejected_steers"`
			QueuedMessages []string `json:"queued_messages"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &steerResp))
	require.True(t, steerResp.Accepted)
	require.Equal(t, []string{"please adjust"}, steerResp.Preview.PendingSteers)

	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"message":"next turn"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var queueResp struct {
		Preview struct {
			PendingSteers  []string `json:"pending_steers"`
			RejectedSteers []string `json:"rejected_steers"`
			QueuedMessages []string `json:"queued_messages"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &queueResp))
	require.Equal(t, []string{"please adjust"}, queueResp.Preview.PendingSteers)
	require.Equal(t, []string{"next turn"}, queueResp.Preview.QueuedMessages)
}

// A web steer with nothing attached reaches the model with its own line
// breaks: the queue's text is only a preview, whitespace collapsed, and a
// multi-line message must not reach the model as one line.
func TestRunInputKeepsLineBreaksForAMessageWithNothingAttached(t *testing.T) {
	s := &Server{}
	runID := "run-multiline"
	q := queue(t, s, runID)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"first\nsecond"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	snapshot := q.Runtime().Snapshot()
	require.Len(t, snapshot, 1)
	require.Equal(t, "first\nsecond", llm.TextContent(snapshot[0].Parts...))
}

func TestHandleRunQueuedInputEditLastQueuedMessage(t *testing.T) {
	s := &Server{}
	runID := "run-edit"
	queue(t, s, runID)

	for _, body := range []string{`{"message":"first"}`, `{"message":"second"}`} {
		req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(body))
		req.SetPathValue("id", runID)
		rr := httptest.NewRecorder()
		s.handleRunQueuedInput(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"action":"edit_last"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp struct {
		Message string `json:"message"`
		Preview struct {
			QueuedMessages []string `json:"queued_messages"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.Equal(t, "second", resp.Message)
	require.Equal(t, []string{"first"}, resp.Preview.QueuedMessages)
}

func TestHandleRunQueuedInputEditLastQueuedMessageFallsBackToRejectedSteer(t *testing.T) {
	s := &Server{}
	runID := "run-edit-rejected"
	q := queue(t, s, runID)

	// The run cannot take a steer (no turn runtime is attached), so the
	// message is kept as a refused steer — still recallable for editing.
	q.Detach()

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"retry at end"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"action":"edit_last"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp struct {
		Message string `json:"message"`
		Preview struct {
			RejectedSteers []string `json:"rejected_steers"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.Equal(t, "retry at end", resp.Message)
	require.Empty(t, resp.Preview.RejectedSteers)
}

// TestHandleRunQueuedInputKeepsWhatTheMessageAttached pins that a message
// queued during a run comes back whole when the user recalls it to edit — its
// text, its uploaded files and the workspace images its @ picker attached —
// and that recalling the only queued message leaves the run taking input. A
// steer's attachments are pinned by TestWebSteerCarriesItsImagesAndTheirFiles.
func TestHandleRunQueuedInputKeepsWhatTheMessageAttached(t *testing.T) {
	post := func(s *Server, runID, path, body string, handler func(http.ResponseWriter, *http.Request)) map[string]any {
		req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+path, strings.NewReader(body))
		req.SetPathValue("id", runID)
		rr := httptest.NewRecorder()
		handler(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		return out
	}
	const attached = `{"message":"look at these","attachments":["file-1"],"mention_images":["shots/a.png","shots/b.png"]}`

	s := &Server{}
	runID := "run-recall"
	queue(t, s, runID)
	post(s, runID, "/queued-input", attached, s.handleRunQueuedInput)
	got := post(s, runID, "/queued-input", `{"action":"edit_last"}`, s.handleRunQueuedInput)
	require.Equal(t, true, got["accepted"])
	require.Equal(t, "look at these", got["message"])
	require.Equal(t, []any{"file-1"}, got["attachments"])
	require.Equal(t, []any{"shots/a.png", "shots/b.png"}, got["mention_images"])

	// The queue emptied, but the run is still going and still takes input.
	again := post(s, runID, "/queued-input", attached, s.handleRunQueuedInput)
	require.Equal(t, true, again["accepted"], "recalling the last queued message closed the run to input")
}

// edit_last recalls the newest queued message by the shared enqueue clock —
// the rule that replaced steer-first precedence, which recalled an older
// steer whenever the newest message happened to be an ordinary follow-up.
func TestHandleRunQueuedInputEditLastRetractsPendingSteer(t *testing.T) {
	s := &Server{}
	runID := "run-edit-steer"
	q := queue(t, s, runID)

	// One accepted steer + one queued follow-up.
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"please adjust"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"message":"next turn"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// The follow-up was queued after the steer, so it is the one that comes
	// back; the older steer keeps waiting for the run's next tool boundary.
	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"action":"edit_last"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp struct {
		Accepted bool   `json:"accepted"`
		Message  string `json:"message"`
		Preview  struct {
			PendingSteers  []string `json:"pending_steers"`
			QueuedMessages []string `json:"queued_messages"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.True(t, resp.Accepted)
	require.Equal(t, "next turn", resp.Message)
	require.Equal(t, []string{"please adjust"}, resp.Preview.PendingSteers)
	require.Empty(t, resp.Preview.QueuedMessages)

	// With the follow-up gone, the steer is the newest message left: recall
	// hands it back too, retracting the run's copy so it cannot also be
	// delivered to the model.
	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"action":"edit_last"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.True(t, resp.Accepted)
	require.Equal(t, "please adjust", resp.Message)
	require.Empty(t, resp.Preview.PendingSteers)
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			t.Fatalf("recalled steer must be retracted from the run's runtime: %#v", entry)
		}
	}
}

// A steer the run took for a model call that has not begun answering still
// shows in the page's queue, so edit_last must hand it back — and the call
// carrying it must not commit it.
func TestHandleRunQueuedInputEditLastRetractsInFlightSteer(t *testing.T) {
	s := &Server{}
	runID := "run-edit-in-flight"
	q := queue(t, s, runID)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"please adjust"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery, "the run takes the steer for its next model call")

	req = httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/queued-input", strings.NewReader(`{"action":"edit_last"}`))
	req.SetPathValue("id", runID)
	rr = httptest.NewRecorder()
	s.handleRunQueuedInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp struct {
		Accepted bool   `json:"accepted"`
		Message  string `json:"message"`
		Preview  struct {
			PendingSteers []string `json:"pending_steers"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.True(t, resp.Accepted, "a steer still shown in the queue must come back")
	require.Equal(t, "please adjust", resp.Message)
	require.Empty(t, resp.Preview.PendingSteers)
	require.True(t, delivery.Retracted())
	require.False(t, delivery.Commit(), "the call that carried a recalled steer must not commit it")
}

// Each completed run releases one batch of the conversation's queue as the
// next turn's input, oldest follow-up first; the turn after that takes the
// next one. (The engine's own boundary table is pinned in pkg/run; this is
// the gateway-side shape: release per run, in run order.)
func TestRunInputDrainNextFollowUpStartsWithOldestQueuedMessage(t *testing.T) {
	s := &Server{}
	ctl := s.runController()
	require.True(t, ctl.Track("run-drain-1", "sid", func() {}))
	q, _, ok := ctl.Queue("run-drain-1")
	require.True(t, ok)

	require.True(t, q.FollowUp(run.Input{Text: "first"}))
	require.True(t, q.FollowUp(run.Input{Text: "second"}))

	send, restore := ctl.Release("run-drain-1", run.BoundaryCompleted)
	require.Empty(t, restore)
	require.Len(t, send, 1)
	require.Equal(t, "first", send[0].Text)

	require.True(t, ctl.Track("run-drain-2", "sid", func() {}))
	send, restore = ctl.Release("run-drain-2", run.BoundaryCompleted)
	require.Empty(t, restore)
	require.Len(t, send, 1)
	require.Equal(t, "second", send[0].Text)

	require.True(t, ctl.Track("run-drain-3", "sid", func() {}))
	send, _ = ctl.Release("run-drain-3", run.BoundaryCompleted)
	require.Empty(t, send)
}

// Steers the ended turn never delivered run as the next turn's input, ahead
// of the ordinary follow-up queued behind them.
func TestRunInputDrainNextMergesRejectedSteersBeforeQueuedMessage(t *testing.T) {
	s := &Server{}
	runID := "run-drain-rejected"
	q := queue(t, s, runID)

	for _, msg := range []string{"steer one", "steer two"} {
		req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"`+msg+`"}`))
		req.SetPathValue("id", runID)
		rr := httptest.NewRecorder()
		s.handleRunInput(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	}
	require.True(t, q.FollowUp(run.Input{Text: "queued turn"}))

	send, restore := s.runController().Release(runID, run.BoundaryCompleted)
	require.Empty(t, restore)
	require.Len(t, send, 2)
	require.Equal(t, "steer one", send[0].Text)
	require.Equal(t, "steer two", send[1].Text)

	// The follow-up the first release left behind is the next turn's input.
	require.True(t, s.runController().Track("run-drain-rejected-2", "sid", func() {}))
	send, restore = s.runController().Release("run-drain-rejected-2", run.BoundaryCompleted)
	require.Empty(t, restore)
	require.Len(t, send, 1)
	require.Equal(t, "queued turn", send[0].Text)
}

// TestGatewayDoesNotEmitOrPersistIndependentRunPlans keeps the gateway from
// growing its own run-plan path again: plans belong to the shared runtime, and
// a second one here would emit plan steps the other surfaces never see.
//
// It scans every production file in the package rather than a hand-listed
// pair. The list version went stale the moment supervised_run.go was deleted
// (P8-3 moved channel inbound onto TurnService.Submit), failing on a missing
// file instead of on what it is meant to guard — and it would equally have
// missed the forbidden code appearing in any file nobody remembered to add.
func TestGatewayDoesNotEmitOrPersistIndependentRunPlans(t *testing.T) {
	forbidden := []string{
		`Op:        "plan"`,
		"SetRunPlanMeta",
		"runPlanPayload(",
		"mergePlannerSteps(",
	}
	var scanned int
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		scanned++
		src := string(b)
		for _, f := range forbidden {
			if strings.Contains(src, f) {
				t.Errorf("%s still contains an independent run-plan path %q", path, f)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatal("scanned no gateway production files; this test would pass vacuously")
	}
	if _, err := os.Stat("planner_run.go"); err == nil {
		t.Fatal("planner_run.go must be removed")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat planner_run.go: %v", err)
	}
}

// An attachment-only queued message must be recallable like any other. The
// response carries both Message and Attachments, so the client can restore the
// composer either way; skipping it made an image with no caption the one queued
// message the user could never take back.
func TestPopLatestEditableRecallsAttachmentOnlyMessage(t *testing.T) {
	q := run.NewInputQueue()
	if !q.FollowUp(run.Input{Attachments: []string{"/tmp/shot.png"}}) {
		t.Fatal("expected the attachment-only message to be queued")
	}

	item, ok := q.Recall()

	if !ok {
		t.Fatal("expected the attachment-only message to be recallable")
	}
	if len(item.Attachments) != 1 || item.Attachments[0] != "/tmp/shot.png" {
		t.Fatalf("recall lost the attachment: %#v", item)
	}
	if preview := q.Preview(); len(preview.FollowUp) != 0 {
		t.Fatalf("recalled message must leave the queue: %#v", preview.FollowUp)
	}
}

// Recall hands back the newest message by the shared enqueue clock — a later
// ordinary message before an earlier refused steer — and reports nothing once
// every message has come back.
func TestPopLatestEditablePrefersNewestOrdinaryMessage(t *testing.T) {
	q := run.NewInputQueue()
	q.FollowUp(run.Input{Text: "rejected", Rejected: true})
	q.FollowUp(run.Input{Text: "first"})
	q.FollowUp(run.Input{Text: "second"})

	item, popped := q.Recall()
	if !popped || item.Text != "second" {
		t.Fatalf("expected the newest ordinary message, got %#v", item)
	}
	if item, popped = q.Recall(); !popped || item.Text != "first" {
		t.Fatalf("expected the remaining ordinary message, got %#v", item)
	}
	if item, popped = q.Recall(); !popped || item.Text != "rejected" {
		t.Fatalf("expected the rejected steer last, got %#v", item)
	}
	if _, popped = q.Recall(); popped {
		t.Fatal("expected an empty queue to report nothing to recall")
	}
}

func newRunInputTestServer(t *testing.T) *Server {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(context.Background(), "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	return &Server{Home: home, RunRT: &state.RunStore{DB: db}}
}

func pendingInputSteps(t *testing.T, s *Server, runID string) []event.PendingInputUpdatedPayload {
	t.Helper()
	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	out := make([]event.PendingInputUpdatedPayload, 0, len(events))
	for _, evt := range events {
		if evt.Type != event.RunEventPendingInputUpdated {
			continue
		}
		var payload event.PendingInputUpdatedPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &payload), "pending_input_updated payload should decode")
		out = append(out, payload)
	}
	return out
}

func trackedQueue(t *testing.T, s *Server, runID string) *run.InputQueue {
	t.Helper()
	seedRun(t, s.RunRT, "sid", runID)
	ctl := s.runController()
	require.True(t, ctl.Track(runID, "sid", func() {}))
	t.Cleanup(func() { ctl.Untrack(runID) })
	q, sid, ok := ctl.Queue(runID)
	require.True(t, ok)
	s.watchRunQueue(q, runID, sid)
	return q
}

// A steer the run hands its model is drawn into the conversation as the user's
// own message, ahead of the queue preview that no longer lists it — and only
// once, however often the queue changes afterwards.
func TestRunQueuePublishesDeliveredSteerOnce(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered"
	q := trackedQueue(t, s, runID)
	require.True(t, q.Steer(run.Input{Text: "also run lint", Attachments: []string{"file-1"}}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())
	require.True(t, q.FollowUp(run.Input{Text: "a later change to the queue"}))

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var order []string
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		switch evt.Type {
		case event.RunEventInputDelivered:
			var p event.InputDeliveredPayload
			require.NoError(t, json.Unmarshal(evt.Payload, &p))
			delivered = append(delivered, p)
			order = append(order, "delivered")
		case event.RunEventPendingInputUpdated:
			order = append(order, "preview")
		}
	}
	require.Len(t, delivered, 1, "each delivered steer is drawn once")
	require.Equal(t, "also run lint", delivered[0].Text)
	require.Equal(t, []string{"file-1"}, delivered[0].Attachments)
	at := -1
	for i, kind := range order {
		if kind == "delivered" {
			at = i
		}
	}
	require.True(t, at >= 0 && at+1 < len(order) && order[at+1] == "preview",
		"the message is drawn before the preview that drops it: %v", order)
	require.Empty(t, q.TakeDelivered(), "the hook drains what it publishes")
}

// A peer message delivered into a running turn is that session's letter, so the
// delivery carries the words inside the envelope as well as the sender: the page
// draws Text nowhere, and Text is still the envelope the model reads (plan 246
// §3.4). The envelope names an attribute this build does not know — the case
// that used to reach the page as raw markup.
func TestRunQueueDeliveredPeerCarriesTheLetterBody(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-peer"
	q := trackedQueue(t, s, runID)
	envelope := `<cross-session-message from="uds:/tmp/a.sock" from-name="forebrain-harness-28" from-lease="l-42">` +
		"\nplease **review** line 12\n</cross-session-message>"
	require.True(t, q.Steer(run.Input{Text: envelope, Origin: state.MessageOriginPeer}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var p event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &p))
		delivered = append(delivered, p)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, state.MessageOriginPeer, delivered[0].Origin)
	require.Equal(t, "forebrain-harness-28", delivered[0].FromName)
	require.Equal(t, "please **review** line 12", delivered[0].PeerBody)
	require.Contains(t, delivered[0].Text, "<cross-session-message", "the model's own copy is the envelope it read")
}

// A peer message still waiting its turn is shown by its words: the preview is a
// display copy, while the queue keeps the envelope it will hand the model (plan
// 246 §3.5).
func TestPendingInputPreviewUnwrapsAPeerEnvelope(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-pending-peer"
	q := trackedQueue(t, s, runID)
	envelope := `<cross-session-message from="uds:/tmp/a.sock" from-name="forebrain-harness-28" from-lease="l-42">` +
		"\nplease **review** line 12\n</cross-session-message>"
	require.True(t, q.Steer(run.Input{Text: envelope, Origin: state.MessageOriginPeer}))
	require.True(t, q.FollowUp(run.Input{Text: "a message the person typed"}))

	steps := pendingInputSteps(t, s, runID)
	require.NotEmpty(t, steps)
	last := steps[len(steps)-1]
	require.Equal(t, []string{"please **review** line 12"}, last.PendingSteers)
	require.Equal(t, []string{"a message the person typed"}, last.QueuedMessages)
	require.Contains(t, q.Preview().Steers[0], "<cross-session-message",
		"the queue still holds what the model reads")
}

// The queue's change hook runs on whichever goroutine changed the queue: the
// run's stream when a steer is committed, a request handler when the user
// queues or recalls. A second invocation slipping in while the first is still
// publishing could take the steer the first one moved and publish it after the
// run had gone on to the answer, so the web would draw the answer's first words
// before the message it answers. Invocations publish one change at a time.
func TestRunQueueHookPublishesOneChangeAtATime(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-serialized"
	q := trackedQueue(t, s, runID)
	require.True(t, q.Steer(run.Input{Text: "also run lint"}))
	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)

	// Hold the commit's hook in the middle of its publishing: its
	// input_delivered event is stored, the preview after it is not yet.
	held := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	sub := s.RunEvents().Subscribe(func(evt event.RunEvent) {
		if evt.Type != event.RunEventInputDelivered {
			return
		}
		holdOnce.Do(func() {
			close(held)
			<-release
		})
	})
	require.NotNil(t, sub)
	sub.Bind("sid")
	t.Cleanup(sub.Close)

	countEvents := func() int {
		events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
		require.NoError(t, err)
		return len(events)
	}

	committed := make(chan struct{})
	go func() {
		defer close(committed)
		delivery.Commit()
	}()
	<-held
	before := countEvents()

	queued := make(chan struct{})
	go func() {
		defer close(queued)
		q.FollowUp(run.Input{Text: "a change from another request"})
	}()
	time.Sleep(100 * time.Millisecond)
	stored := countEvents()
	close(release)
	<-committed
	<-queued

	require.Equal(t, before, stored, "another change was published while the commit's hook was still publishing")
	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var order []string
	for _, evt := range events {
		switch evt.Type {
		case event.RunEventInputDelivered:
			order = append(order, "delivered")
		case event.RunEventPendingInputUpdated:
			order = append(order, "preview")
		}
	}
	require.GreaterOrEqual(t, len(order), 3, "order: %v", order)
	require.Equal(t, []string{"delivered", "preview", "preview"}, order[len(order)-3:],
		"the commit's preview follows its delivered steer before the next change: %v", order)
}

// An approval gate ends the run that hit it; the decision starts a new run over
// the same run ID. The messages the user queued before the approval belong to
// the turn, not to that first run, so the resumed run has to inherit the queue -
// otherwise they are never handed to the model and the client keeps promising a
// delivery that never happens.
func TestResumedRunAfterApprovalInheritsQueuedTurnInput(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-approval-resume"
	q := trackedQueue(t, s, runID)
	rt := q.Runtime()
	accepted := q.Steer(run.Input{Text: "also update the README"})
	require.True(t, accepted)

	require.True(t, s.runController().WaitApproval(runID))
	require.True(t, s.runController().Resume(runID))
	resumeCtx := run.WithTurnInputRuntime(context.Background(), rt)
	resumeRT := run.TurnInputRuntimeFromContext(resumeCtx)
	require.Same(t, rt, resumeRT, "the resumed run must drain the queue the suspended run collected")

	entries := resumeRT.DrainSteers()
	require.Len(t, entries, 1)
	require.Equal(t, "also update the README", llm.TextContent(entries[0].Parts...))
}

// Delivery is invisible to the client on its own: the agent loop takes the
// steer at a tool boundary and nothing else reports it. Without a published
// preview the message stays on screen as "submitted after next tool call" for
// the rest of the turn, even though it was already submitted.
func TestDeliveredSteerPublishesRefreshedPendingInputPreview(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-steer-delivery"
	q := trackedQueue(t, s, runID)
	rt := q.Runtime()
	accepted := q.Steer(run.Input{Text: "first steer"})
	require.True(t, accepted)
	accepted = q.FollowUp(run.Input{Text: "next turn"})
	require.True(t, accepted)
	// Enqueues publish through the queue's change hook as well as over their
	// own response; each publication carries the settled preview.
	steps := pendingInputSteps(t, s, runID)
	require.Len(t, steps, 2)
	require.Equal(t, []string{"first steer"}, steps[0].PendingSteers)
	require.Equal(t, []string{"next turn"}, steps[1].QueuedMessages)

	require.Len(t, rt.DrainSteers(), 1)

	published := pendingInputSteps(t, s, runID)
	require.Len(t, published, 3)
	require.Empty(t, published[2].PendingSteers, "the delivered steer must leave the preview")
	require.Equal(t, []string{"next turn"}, published[2].QueuedMessages, "untouched queued input must stay")
}

// The queue's change hook is the one publication path for preview changes:
// it fires for enqueues and deliveries alike, each time with the queue's
// settled state — never a half-applied transition in the middle of a step.
func TestRejectingPendingSteersDoesNotPublishIntermediatePreview(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-steer-reject"
	q := trackedQueue(t, s, runID)
	accepted := q.Steer(run.Input{Text: "undelivered steer"})
	require.True(t, accepted)

	// Every hook publication carries a state the client can act on: after
	// the enqueue the steer is pending, and the turn's boundary consuming it
	// is one settled step.
	require.Len(t, pendingInputSteps(t, s, runID), 1)
	require.Equal(t, []string{"undelivered steer"}, pendingInputSteps(t, s, runID)[0].PendingSteers)
}

// The helpers below were production functions that only the tests in this
// package ever called. They live here so the production files carry no
// unused code while the tests keep exercising the live code they wrap.

// The web conversation shows the primary agent's answer as it is written: each
// piece is published on the conversation's event log as it arrives, the same
// event a subagent's stream is, and kept so a cancelled turn persists what the
// page already showed. Every answer streams; no answer is held back to be
// judged whole.
func TestWebAnswerStreamsAsItIsWritten(t *testing.T) {
	ctx := context.Background()
	s := cronTestServer(t)
	s.Sessions = state.NewSessionStore(s.Env.SQL, "main")
	seedRun(t, s.RunRT, "s1", "r1")
	partial := &turn.StreamPartial{}
	var streamed bool
	sink := llm.StreamSinkFrom(s.withAnswerStream(ctx, "r1", "s1", &streamed, partial))
	require.NotNil(t, sink)
	sink.OnReasoningDelta("thinking")
	sink.OnDelta("Hel")
	sink.OnDelta("lo")

	records, err := s.RunRT.ListSessionEventsOfType(ctx, "s1", event.RunEventAssistantDelta, 10)
	require.NoError(t, err)
	// A stream fragment is pushed and stored nowhere: the words live in the
	// transcript (written as each block ends), and the partial keeps what a
	// cancel persists. The run's event log carries no delta.
	require.Empty(t, records, "a stream fragment must never reach the session log")
	require.Equal(t, "Hello", partial.Content())
	require.Equal(t, "thinking", partial.Reasoning())

	started := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	s.persistCancelledGatewayTurn("s1", "r1", turn.RunEnd{StartedAt: started, FinishedAt: started.Add(4 * time.Second), Worked: 4 * time.Second}, nil, partial)
	turns, err := s.Sessions.ListAllMessages(ctx, "s1", 0)
	require.NoError(t, err)
	var kept []string
	for _, row := range turns {
		kept = append(kept, row.Role+":"+row.Content)
		// What the stopped run wrote is the run's, and carries its clock.
		require.Equal(t, "r1", row.RunID, row.Role)
		require.Equal(t, int64(4_000), row.RunWorkedMs, row.Role)
	}
	require.Contains(t, strings.Join(kept, "|"), "assistant:Hello", "a cancelled turn keeps the answer the page was shown")

	// Every answer streams: nothing judges one whole before it is shown.
	second := s.withAnswerStream(ctx, "r2", "s1", &streamed, &turn.StreamPartial{})
	require.NotNil(t, llm.StreamSinkFrom(second), "the answer stream must always be installed")
}

// recordingRunExecutor answers every turn with a fixed outcome and remembers
// what it was asked to run.
type recordingRunExecutor struct {
	mu       sync.Mutex
	requests []turn.TurnRequest
	err      error
	answer   string
	waiting  *turn.WaitingError
	// delay holds the turn open long enough for its worked clock to reach a
	// whole millisecond, which is the precision runs keep.
	delay time.Duration
}

func (x *recordingRunExecutor) Run(_ context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	if started != nil {
		started(req.ExistingRunID)
	}
	x.mu.Lock()
	x.requests = append(x.requests, req)
	err, answer, delay := x.err, x.answer, x.delay
	if x.waiting != nil {
		err = x.waiting
	}
	x.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if err != nil {
		return nil, err
	}
	return &agent.Result{Parts: []llm.ContentPart{llm.Text(answer)}}, nil
}

func (x *recordingRunExecutor) last() turn.TurnRequest {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.requests) == 0 {
		return turn.TurnRequest{}
	}
	return x.requests[len(x.requests)-1]
}

// count answers how many turns the executor has recorded. Reads go through
// the lock: a run can still be appending on its own goroutine while a test
// polls this from the test goroutine.
func (x *recordingRunExecutor) count() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return len(x.requests)
}

func usageLimitResettingAt(resetAt time.Time) error {
	return &llm.APIError{
		StatusCode: http.StatusTooManyRequests,
		Type:       "usage_limit_reached",
		RateLimit:  &llm.RateLimit{Quota: true, Plan: "plus", Reason: "usage_limit_reached", ResetAt: resetAt},
	}
}

type autoContinueGateway struct {
	server    *Server
	sessions  *state.SessionStore
	executor  *recordingRunExecutor
	cronStore *state.CronStore
	projectID string
	url       string
}

func newAutoContinueGateway(t *testing.T) *autoContinueGateway {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "session-ws", "session-ws"))
	// The gateway's run store owns its runs: a process identity plus the
	// lease that vouches for it, the way the served gateway is composed.
	runStore := &state.RunStore{DB: db, Owner: "gateway-fixture"}
	stopLease, err := runStore.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stopLease)
	executor := &recordingRunExecutor{answer: "picked up where it left off"}
	// The web turn path resolves attachments through the session's runner.
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main", APIKey: "test-key", BaseURL: "http://127.0.0.1:9/v1",
	})}
	// An Env turns the control plane's auth on, and token auth is the only
	// authentication there is (plan 206): the fixture's pages present the token
	// the way a browser presents its cookie.
	cfg.Gateway.Auth.Token = "gw-secret"
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {
		Primary:      true,
		DefaultModel: "llm-1",
	}}
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg)}
	require.NoError(t, runner.Load())
	// This fixture predates R1 (its session carries no project row). It is a
	// process with a project of its own rather than the project-less gateway,
	// so the conversation runs on the base runner these tests drive. RawConfig
	// is the underived config a project runner would derive its effective form
	// from.
	env := (&process.Environment{Root: home, SQL: db, Runner: runner,
		Deps: &run.Deps{Home: home, AgentName: "main", SessionStore: sessions, RunRT: runStore}}).WithRawConfig(*cfg).WithDepsConfig(cfg)
	s := &Server{
		Home: home, Sessions: sessions, RunRT: runStore, Runner: runner,
		Core: turn.New(turn.WithRunEventStore(runStore), turn.WithSessionStore(sessions), turn.WithRunExecutor(executor)),
		Env:  env,
	}
	runner.Events = s.RunEvents()
	s.Core.SetAutoContinue(s.autoContinueConfig())
	t.Cleanup(s.Core.StopAutoContinue)
	env.Cron().Bind(ctx, "main", process.ScheduledTurns{StartHeartbeat: s.startHeartbeatTurn, StartFire: s.startCronFire})
	t.Cleanup(env.Cron().Stop)
	// A fire runs in its job's project, so the fixture has one.
	projRoot := filepath.Join(home, "project")
	require.NoError(t, os.MkdirAll(projRoot, 0o755))
	proj, err := state.NewProjectStore(db, "main").Create(ctx, state.CreateProjectInput{Name: "p", Root: projRoot})
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(s.HandleChatWS))
	t.Cleanup(server.Close)
	return &autoContinueGateway{server: s, sessions: sessions, executor: executor, cronStore: &state.CronStore{DB: db}, projectID: proj.ID, url: "ws" + strings.TrimPrefix(server.URL, "http")}
}

// autoContinueGatewayHeaders carries the fixture's gateway token: its Env has a
// token configured, so the handshake has to present one.
func autoContinueGatewayHeaders() http.Header {
	header := http.Header{}
	header.Set("Authorization", "Bearer gw-secret")
	return header
}

// bind opens a page on the session and returns it with its session_bound reply.
func (g *autoContinueGateway) bind(t *testing.T) (*websocket.Conn, wsServerMsg) {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(g.url, autoContinueGatewayHeaders())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	var connected wsServerMsg
	require.NoError(t, conn.ReadJSON(&connected))
	require.NoError(t, conn.WriteJSON(wsClientMsg{Op: "bind_session", RequestID: "bind", SessionID: "session-ws"}))
	for {
		var msg wsServerMsg
		require.NoError(t, conn.ReadJSON(&msg))
		if msg.Op == "session_bound" {
			return conn, msg
		}
	}
}

func readOp(t *testing.T, conn *websocket.Conn, op string) wsServerMsg {
	t.Helper()
	for {
		var msg wsServerMsg
		require.NoError(t, conn.ReadJSON(&msg))
		if msg.Op == op {
			return msg
		}
	}
}

func boundAutoContinue(t *testing.T, bound wsServerMsg) (event.AutoContinueScheduledPayload, bool) {
	t.Helper()
	data, _ := bound.Data.(map[string]any)
	raw, ok := data["auto_continue"]
	if !ok {
		return event.AutoContinueScheduledPayload{}, false
	}
	b, err := json.Marshal(raw)
	require.NoError(t, err)
	var payload event.AutoContinueScheduledPayload
	require.NoError(t, json.Unmarshal(b, &payload))
	return payload, true
}

// A web turn stopped by a usage limit schedules its continuation below the
// surface: every page on the session hears it, a page opened later is told on
// binding, and any page can cancel it.
func TestWebTurnStoppedByUsageLimitSchedulesAContinuationEveryPageCanCancel(t *testing.T) {
	g := newAutoContinueGateway(t)
	resetAt := time.Now().Add(3 * time.Hour).Truncate(time.Second)
	g.executor.err = usageLimitResettingAt(resetAt)

	conn, bound := g.bind(t)
	_, pending := boundAutoContinue(t, bound)
	require.False(t, pending, "nothing is waiting before any turn failed")

	var send wsClientMsg
	send.RequestID = "req-turn"
	send.SessionID = "session-ws"
	send.Message.Content = "summarize the repo"
	require.NoError(t, conn.WriteJSON(send))

	scheduled := readRunEventOfType(t, conn, event.RunEventAutoContinueScheduled)
	var payload event.AutoContinueScheduledPayload
	require.NoError(t, json.Unmarshal(scheduled.Payload, &payload))
	require.Equal(t, resetAt.Add(5*time.Second).UTC().Format(time.RFC3339), payload.ContinueAt)
	require.Equal(t, resetAt.UTC().Format(time.RFC3339), payload.ResetAt)
	require.Equal(t, string(llm.ExplainRateLimitQuota), payload.Code)
	require.Equal(t, "plus", payload.Plan)
	require.Equal(t, 1, payload.Attempt)
	readOp(t, conn, "run_error")

	// A page opened mid-wait learns of it from the binding itself.
	other, otherBound := g.bind(t)
	snapshot, pending := boundAutoContinue(t, otherBound)
	require.True(t, pending, "a page opened during the wait must be told about it")
	require.Equal(t, payload.ContinueAt, snapshot.ContinueAt)

	require.NoError(t, other.WriteJSON(wsClientMsg{Op: wsOpCancelAutoContinue, RequestID: "cancel-1", SessionID: "session-ws"}))
	ack := readOp(t, other, wsOpAutoContinueCancelAck)
	require.Empty(t, ack.Error)
	require.Equal(t, map[string]any{"cancelled": true}, ack.Data)

	// The first page hears the cancellation it did not send.
	cancelled := readRunEventOfType(t, conn, event.RunEventAutoContinueCancelled)
	var reason event.AutoContinueCancelledPayload
	require.NoError(t, json.Unmarshal(cancelled.Payload, &reason))
	require.Equal(t, turn.AutoContinueCancelledByUser, reason.Reason)
	_, stillPending := g.server.Core.PendingAutoContinue("session-ws")
	require.False(t, stillPending)

	_, laterBound := g.bind(t)
	_, pending = boundAutoContinue(t, laterBound)
	require.False(t, pending, "a cancelled wait must not be offered to a page that binds afterwards")
}

func TestCancelAutoContinueNeedsASession(t *testing.T) {
	g := newAutoContinueGateway(t)
	conn, _ := g.bind(t)
	require.NoError(t, conn.WriteJSON(wsClientMsg{Op: wsOpCancelAutoContinue, RequestID: "cancel-1"}))
	ack := readOp(t, conn, wsOpAutoContinueCancelAck)
	require.Contains(t, ack.Error, "session_id required")
}

// The continuation itself runs as a detached web turn: pages that did not
// send the stopped turn — or were opened long after it — watch it through the
// session's event log, and the transcript records it like any other turn.
func TestAutoContinuationRunsAsADetachedWebTurn(t *testing.T) {
	g := newAutoContinueGateway(t)
	conn, _ := g.bind(t)

	plan := turn.AutoContinuePlan{SessionID: "session-ws", RunID: "stopped-run", Origin: turn.Origin{Surface: turn.SurfaceWebChat}, Attempt: 1}
	require.NoError(t, g.server.continueAfterUsageLimit(context.Background(), plan, turn.AutoContinuePrompt))

	started := readRunEventOfType(t, conn, event.RunEventTurnStarted)
	completed := readRunEventOfType(t, conn, event.RunEventTurnCompleted)
	require.Equal(t, started.RunID, completed.RunID)
	var done event.TurnCompletedPayload
	require.NoError(t, json.Unmarshal(completed.Payload, &done))
	// The completion record carries no answer any more: the words live in the
	// transcript, written as each block ended.
	require.Empty(t, done.Text, "a completion record carries no answer")

	req := g.executor.last()
	require.Equal(t, turn.AutoContinuePrompt, req.UserText)
	require.Equal(t, autoContinueTrigger, req.Trigger)
	require.Equal(t, turn.SurfaceWebChat, req.Origin.Surface)
	require.Equal(t, started.RunID, req.ExistingRunID)
	require.True(t, req.AgentContextIsRunContext)
	require.False(t, req.Unattended, "a continued web turn must be able to continue again")

	messages, err := g.sessions.ListRecentMessages(context.Background(), "session-ws", 10)
	require.NoError(t, err)
	var roles, contents []string
	for _, m := range messages {
		roles = append(roles, m.Role)
		contents = append(contents, m.Content)
	}
	require.Equal(t, []string{"user", "assistant"}, roles)
	require.Equal(t, turn.AutoContinuePrompt, contents[0])
	require.Equal(t, "picked up where it left off", contents[1], "the answer is in the transcript, where the completion no longer carries it")
	require.Eventually(t, func() bool { return g.server.runController().Active() == 0 }, 5*time.Second, 10*time.Millisecond)
}

// recordingSubagentExecutor is the composition root's subagent executor for the
// gateway tests: it records what each execution was asked to do.
type recordingSubagentExecutor struct {
	mu    sync.Mutex
	tasks []string
}

func (e *recordingSubagentExecutor) RunSubagentExec(_ context.Context, req run.SubagentExecRequest) (string, error) {
	e.mu.Lock()
	e.tasks = append(e.tasks, req.Task)
	e.mu.Unlock()
	return "answered", nil
}

func (e *recordingSubagentExecutor) PersistSubagentTurn(context.Context, run.SubagentTurn) {}

func (e *recordingSubagentExecutor) SubagentExecutionStarting(context.Context, string) {}

func (e *recordingSubagentExecutor) SubagentExecutionEnded(context.Context, run.SubagentExecutionEnd) {
}

func (e *recordingSubagentExecutor) last() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.tasks) == 0 {
		return ""
	}
	return e.tasks[len(e.tasks)-1]
}

// A subagent stopped by a usage limit is continued by a message the engine
// sends that subagent, not by a turn in the conversation: the web turn path is
// never reached, and the subagent's own execution receives the prompt.
func TestGatewayContinuesASubagentAfterItsUsageLimit(t *testing.T) {
	g := newAutoContinueGateway(t)
	rec := &recordingSubagentExecutor{}
	g.server.Runner.SubagentExecutor = rec
	// A worker session id unique to this test: the engine's channels are
	// process-global and keyed by it, so sharing one with another test would
	// leave a stale execution in front of this continuation.
	now := time.Now().Unix()
	require.NoError(t, agent.AppendHistory(filepath.Join(g.server.Home, "workspace"), agent.HistoryEntry{
		AgentID: "task-limit", TaskID: "task-limit", SessionID: "session-ws", RunID: "run-limit",
		WorkerSessionID: "worker-limit", AgentKind: "typed", AgentType: "general-purpose",
		Title: "usage limit probe", Task: "answer briefly", Status: agent.StatusOK,
		StartedAt: now, UpdatedAt: now, FinishedAt: now,
	}))

	err := g.server.continueAfterUsageLimit(context.Background(), turn.AutoContinuePlan{
		SessionID: "session-ws", AgentKey: "task-limit", Origin: turn.Origin{Surface: turn.SurfaceWebChat}, Attempt: 1,
	}, turn.AutoContinuePrompt)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return strings.Contains(rec.last(), "usage limit") }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, turn.TurnRequest{}, g.executor.last(), "a subagent's continuation must not run as a conversation turn")
}

// occupySessionWithAnotherOwner leaves, on the fixture's own database, the
// state another live forebrain process leaves behind: a run store with its
// own owner and a lease it keeps renewing, holding the session's primary run
// in the given state. The gateway's CreateRun must refuse beside it — that is
// the cross-process rule, not an in-memory precheck.
func (g *autoContinueGateway) occupySessionWithAnotherOwner(t *testing.T, status state.RunStatus) {
	t.Helper()
	other := &state.RunStore{DB: g.server.RunRT.DB, Owner: "other-process"}
	stop, err := other.HoldOwnerLease(context.Background())
	require.NoError(t, err)
	t.Cleanup(stop)
	rr, err := other.CreateRun(context.Background(), "session-ws", "in flight")
	require.NoError(t, err)
	if status != state.RunStatusRunning {
		require.NoError(t, other.SetStatus(context.Background(), rr.ID, status))
	}
}

func TestAutoContinuationStandsDownWhenTheSessionIsBusy(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.occupySessionWithAnotherOwner(t, state.RunStatusRunning)
	err := g.server.continueAfterUsageLimit(context.Background(), turn.AutoContinuePlan{SessionID: "session-ws"}, turn.AutoContinuePrompt)
	require.ErrorIs(t, err, turn.ErrAutoContinueUnavailable)
	require.Equal(t, 0, g.executor.count(), "a second run must not start beside the one in flight")
}

// An executor that fails before run.Run ever started (a required MCP server
// that never came up, say) leaves the ending to the gateway's own funnel. The
// funnel sets the run's status before it reports the end, so the moment a
// page reads the failure the database already agrees the run is over — and
// the person's very next message is not refused by the run that just told
// them it ended.
func TestADetachedTurnThatFailsBeforeTheExecutorRanIsFailedBeforeItsEndIsReported(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.executor.err = errors.New("a required MCP server did not come up")
	conn, _ := g.bind(t)

	require.NoError(t, g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?"))
	failed := readRunEventOfType(t, conn, event.RunEventTurnError)
	rr, err := g.server.RunRT.GetRun(context.Background(), failed.RunID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusFailed, rr.Status, "the run is terminal in the store before its end reaches the page")

	// The next unattended turn in the same session starts: the failed run no
	// longer holds the session.
	g.executor.err = nil
	g.executor.answer = "after the failure"
	require.NoError(t, g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?"))
	completed := readRunEventOfType(t, conn, event.RunEventTurnCompleted)
	require.NotEqual(t, failed.RunID, completed.RunID)
	require.Eventually(t, func() bool { return g.server.runController().Active() == 0 }, 5*time.Second, 10*time.Millisecond)
}

// startGatewayReaper wires the fixture exactly the way RunServeBlocking
// does, so these tests observe the production composition.
func (g *autoContinueGateway) startGatewayReaper() func() {
	reaper := turn.AbandonedRunReaper{
		Runs:    g.server.RunRT,
		Publish: g.server.publishGatewayRunEvent,
		Recover: func(context.Context) { g.server.recoverResolvedApprovalWaitsOnce() },
	}
	// Start's own first pass runs in the background, so a caller does not hold
	// its startup for it. A test that asserts on that pass — either the ending
	// it reports or the run it deliberately leaves alone — takes the pass here,
	// where it is finished before the assertion runs. The reap is a
	// compare-and-swap, so the loop's own first pass then finds nothing.
	reaper.ReapOnce(context.Background())
	return reaper.Start(context.Background())
}

// ageIntoAbandonment moves a run and its owner's last heartbeat into the
// past, the state a process leaves behind when it dies while driving a run:
// it started the run, kept renewing for a while, then stopped, and its lease
// has since lapsed.
func (g *autoContinueGateway) ageIntoAbandonment(t *testing.T, runID, owner string) {
	t.Helper()
	now := time.Now().Unix()
	_, err := g.server.RunRT.DB.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(g.server.RunRT.DB), `UPDATE fb_runs SET created_at=?, updated_at=? WHERE id=?`), now-120, now-70, runID)
	require.NoError(t, err)
	_, err = g.server.RunRT.DB.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(g.server.RunRT.DB), `UPDATE fb_run_owners SET heartbeat_at_ms=? WHERE owner=?`), (now-70)*1000, owner)
	require.NoError(t, err)
}

// A run whose owner stopped renewing is ended by whichever process reaps it,
// and its ending reaches the bound page the way every ending does — through
// the session's own event funnel — with the run's clock stamped so history
// closes it with its worked line.
func TestTheGatewayReaperReportsAnAbandonedRunToItsBoundPage(t *testing.T) {
	g := newAutoContinueGateway(t)
	conn, _ := g.bind(t)
	ctx := context.Background()

	other := &state.RunStore{DB: g.server.RunRT.DB, Owner: "dead-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	rr, err := other.CreateRun(ctx, "session-ws", "write me a long report")
	require.NoError(t, err)
	_, err = turn.PersistUserTurn(ctx, g.sessions, turn.UserTurn{SessionID: "session-ws", RunID: rr.ID, ModelInput: "write me a long report"})
	require.NoError(t, err)
	g.ageIntoAbandonment(t, rr.ID, "dead-process")
	stop()

	stopReaper := g.startGatewayReaper()
	defer stopReaper()

	failed := readRunEventOfType(t, conn, event.RunEventTurnError)
	require.Equal(t, rr.ID, failed.RunID)
	var payload event.TurnErrorPayload
	require.NoError(t, json.Unmarshal(failed.Payload, &payload))
	require.Equal(t, turn.AbandonedRunReason, payload.Message)
	require.NotNil(t, payload.Detail)
	require.Equal(t, "run_abandoned", payload.Detail.Code)

	got, err := g.server.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusFailed, got.Status)

	// The history API closes the reaped run with its worked line, the way it
	// closes every run that ended.
	rec := cronRequest(t, g.server, http.MethodGet, "/api/chat/sessions/session-ws/messages", nil, g.server.handleChatMessages, "id", "session-ws")
	var rows []struct {
		Role     string `json:"role"`
		RunID    string `json:"run_id"`
		WorkedMs int64  `json:"worked_duration_ms"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rows))
	var worked *struct {
		Role     string `json:"role"`
		RunID    string `json:"run_id"`
		WorkedMs int64  `json:"worked_duration_ms"`
	}
	for i := range rows {
		if rows[i].Role == "worked" && rows[i].RunID == rr.ID {
			worked = &rows[i]
		}
	}
	require.NotNil(t, worked, "the reaped run has no worked line in history")
	require.Greater(t, worked.WorkedMs, int64(0))
}

// A run that died in the middle of an approval continuation keeps its wait
// row, so the reaper leaves it alone: the continuation recovery owns it and
// knows whether its tool ran. Both run in the same cycle, and the ending is
// reported once, in the recovery's own words.
func TestTheReaperLeavesAnUncertainContinuationToItsRecovery(t *testing.T) {
	g := newAutoContinueGateway(t)
	actions := &state.ActionService{DB: g.server.RunRT.DB}
	g.server.Actions = actions
	ctx := context.Background()
	act, err := actions.CreatePending(ctx, "session-ws", "tool", nil)
	require.NoError(t, err)
	_, err = actions.Approve(ctx, act.ID, "test")
	require.NoError(t, err)

	other := &state.RunStore{DB: g.server.RunRT.DB, Owner: "dead-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	rr, err := other.CreateRun(ctx, "session-ws", "resume me")
	require.NoError(t, err)
	require.NoError(t, other.SetWaitingAction(ctx, rr.ID, state.Wait{ActionID: act.ID, ToolName: "shell"}))
	require.NoError(t, other.SetStatus(ctx, rr.ID, state.RunStatusRunning))
	won, err := other.ClaimWaitResume(ctx, rr.ID, act.ID, "dead-process")
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, other.BeginWaitResumeExecution(ctx, rr.ID, act.ID, "dead-process"))
	// Both leases lapse: the continuation's and the owner's.
	_, err = g.server.RunRT.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(g.server.RunRT.DB), `UPDATE fb_run_waits SET resume_claimed_at_ms=?`), (time.Now().Unix()-30)*1000)
	require.NoError(t, err)
	g.ageIntoAbandonment(t, rr.ID, "dead-process")

	stopReaper := g.startGatewayReaper()
	defer stopReaper()

	got, err := g.server.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusFailed, got.Status)
	wait, err := g.server.RunRT.GetWaitForRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.WaitResumePhaseUncertain, wait.ResumePhase, "the recovery classified the continuation, not the reaper")

	// Exactly one ending was reported, and it is the recovery's sentence.
	events, err := g.server.RunRT.ListRunEventsOfTypes(ctx, rr.ID, event.RunEventTurnError)
	require.NoError(t, err)
	require.Len(t, events, 1)
	var payload event.TurnErrorPayload
	require.NoError(t, json.Unmarshal(events[0].Payload, &payload))
	require.Contains(t, payload.Message, "uncertain")
	require.NotEqual(t, turn.AbandonedRunReason, payload.Message)
}

// A continuation held by a fresh lease belongs to a live process: the
// periodic recovery pass must not take it over, and the run stays running.
func TestTheRecoveryDoesNotTakeOverAFreshlyLeasedContinuation(t *testing.T) {
	g := newAutoContinueGateway(t)
	actions := &state.ActionService{DB: g.server.RunRT.DB}
	g.server.Actions = actions
	ctx := context.Background()
	act, err := actions.CreatePending(ctx, "session-ws", "tool", nil)
	require.NoError(t, err)

	other := &state.RunStore{DB: g.server.RunRT.DB, Owner: "live-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	rr, err := other.CreateRun(ctx, "session-ws", "resume me")
	require.NoError(t, err)
	require.NoError(t, other.SetWaitingAction(ctx, rr.ID, state.Wait{ActionID: act.ID, ToolName: "shell"}))
	require.NoError(t, other.SetStatus(ctx, rr.ID, state.RunStatusRunning))
	won, err := other.ClaimWaitResume(ctx, rr.ID, act.ID, "live-process")
	require.NoError(t, err)
	require.True(t, won)
	// The fence is crossed and the lease is fresh: the process is executing
	// the tool right now.
	require.NoError(t, other.BeginWaitResumeExecution(ctx, rr.ID, act.ID, "live-process"))

	stopReaper := g.startGatewayReaper()
	defer stopReaper()

	got, err := g.server.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, got.Status, "a live process's continuation was taken over")
	wait, err := g.server.RunRT.GetWaitForRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.WaitResumePhaseExecutionStarted, wait.ResumePhase)
	events, err := g.server.RunRT.ListRunEventsOfTypes(ctx, rr.ID, event.RunEventTurnError)
	require.NoError(t, err)
	require.Empty(t, events, "a live continuation was reported as ended")
}

// A heartbeat is a real turn of its conversation: every page watching the
// session sees what began it and the answer it got, the transcript keeps both
// rows under the run that ran them, and the run closes with its clock.
func TestHeartbeatRunsAsATurnOfItsConversation(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.executor.delay = 5 * time.Millisecond
	conn, _ := g.bind(t)

	require.NoError(t, g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?"))

	fired := readRunEventOfType(t, conn, event.RunEventHeartbeatFired)
	var hb event.HeartbeatFiredPayload
	require.NoError(t, json.Unmarshal(fired.Payload, &hb))
	require.Equal(t, "anything new?", hb.Prompt)
	started := readRunEventOfType(t, conn, event.RunEventTurnStarted)
	completed := readRunEventOfType(t, conn, event.RunEventTurnCompleted)
	require.Equal(t, fired.RunID, started.RunID)
	require.Equal(t, started.RunID, completed.RunID)

	req := g.executor.last()
	require.Equal(t, heartbeatTrigger, req.Trigger)
	require.Equal(t, "heartbeat", req.Origin.ChannelID)
	require.Equal(t, turn.SurfaceWebChat, req.Origin.Surface)
	require.Equal(t, "anything new?", req.UserText)

	rows, err := g.sessions.ListRecentMessages(context.Background(), "session-ws", 10)
	require.NoError(t, err)
	var roles []string
	for _, m := range rows {
		roles = append(roles, m.Role)
	}
	require.Equal(t, []string{"user", "assistant"}, roles)
	require.Equal(t, "heartbeat", state.MessageOrigin(rows[0].PartsJSON))
	require.Equal(t, "anything new?", rows[0].Content)
	require.Equal(t, started.RunID, rows[0].RunID)
	require.Equal(t, started.RunID, rows[1].RunID)
	require.Greater(t, rows[1].RunWorkedMs, int64(0), "the run closes with its worked clock")

	require.Eventually(t, func() bool { return g.server.runController().Active() == 0 }, 5*time.Second, 10*time.Millisecond)
}

func TestHeartbeatStandsDownWhenTheSessionIsBusy(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.occupySessionWithAnotherOwner(t, state.RunStatusRunning)
	err := g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?")
	require.ErrorIs(t, err, state.ErrSessionBusy)
	require.Equal(t, 0, g.executor.count(), "a heartbeat must not interrupt the run in flight")
	rows, rerr := g.sessions.ListRecentMessages(context.Background(), "session-ws", 10)
	require.NoError(t, rerr)
	require.Empty(t, rows, "a beat that did not fire must leave no row behind")
}

func TestHeartbeatStandsDownWhenTheSessionIsParked(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.occupySessionWithAnotherOwner(t, state.RunStatusWaitingAction)
	err := g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?")
	require.ErrorIs(t, err, state.ErrSessionBusy)
	// Another process holds the parked run, so the heartbeat's store is told
	// the approval is on the other surface.
	require.ErrorIs(t, err, state.ErrSessionAwaitingApprovalElsewhere)
	require.Equal(t, 0, g.executor.count())
	rows, rerr := g.sessions.ListRecentMessages(context.Background(), "session-ws", 10)
	require.NoError(t, rerr)
	require.Empty(t, rows, "a beat beside a parked approval must leave no row behind")
}

// A heartbeat's turn is unattended: nobody is watching the conversation
// when it fires, so a usage limit it hits ends it for good rather than
// being continued by a timer nobody can see.
func TestHeartbeatTurnsAreUnattended(t *testing.T) {
	g := newAutoContinueGateway(t)
	require.NoError(t, g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?"))
	require.Eventually(t, func() bool {
		req := g.executor.last()
		return req.Trigger == heartbeatTrigger && req.Unattended
	}, 5*time.Second, 10*time.Millisecond, "the heartbeat's turn never carried the unattended flag")
	require.Eventually(t, func() bool { return g.server.runController().Active() == 0 }, 5*time.Second, 10*time.Millisecond)
}

// A detached run parked on an approval writes its pre-gate snapshot under its
// own run id, so a replay attributes those rows to the run that wrote them.
func TestDetachedRunParkedOnApprovalBindsItsSnapshotRows(t *testing.T) {
	g := newAutoContinueGateway(t)
	conn, _ := g.bind(t)
	g.executor.waiting = &turn.WaitingError{
		Request: &turn.ToolApprovalRequest{ActionID: "a1", ToolName: "shell"},
		Resume:  &turn.ApprovalResumeState{ActionID: "a1", ToolName: "shell", SessionSnapshot: []llm.Message{llm.AssistantMessage([]llm.ContentPart{llm.Text("running it")})}},
	}

	require.NoError(t, g.server.startHeartbeatTurn(context.Background(), "session-ws", "anything new?"))
	readRunEventOfType(t, conn, event.RunEventApprovalReq)

	rows, err := g.sessions.ListAllMessages(context.Background(), "session-ws", 0)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rows), 2, "the prompt row and the snapshot row are both there")
	runID := rows[0].RunID
	require.NotEmpty(t, runID)
	for _, row := range rows {
		require.Equal(t, runID, row.RunID, row.Role)
	}
}

func TestAutoContinueRESTReportsAndCancelsTheWait(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.executor.err = usageLimitResettingAt(time.Now().Add(time.Hour))
	_, _ = g.server.Core.Submit(context.Background(), turn.TurnRequest{SessionID: "session-ws", Origin: turn.Origin{Surface: turn.SurfaceWebChat}}, nil)

	call := func(method string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "/api/auto-continue?session_id=session-ws", nil)
		rec := httptest.NewRecorder()
		g.server.handleAutoContinue(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body
	}
	got := call(http.MethodGet)
	require.Equal(t, true, got["pending"])
	require.NotEmpty(t, got["auto_continue"].(map[string]any)["continue_at"])

	require.Equal(t, true, call(http.MethodDelete)["cancelled"])
	require.Equal(t, false, call(http.MethodGet)["pending"])
	require.Equal(t, false, call(http.MethodDelete)["cancelled"])

	req := httptest.NewRequest(http.MethodGet, "/api/auto-continue?session_id=someone-else", nil)
	rec := httptest.NewRecorder()
	g.server.handleAutoContinue(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code, "another agent's session is not this page's to inspect")
}

// failingChannelExecutor creates a real run, takes a moment, and fails — a
// channel turn the provider refused.
type failingChannelExecutor struct {
	runs  *state.RunStore
	runID string
	err   error
}

func (x *failingChannelExecutor) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	run, err := x.runs.CreateRun(ctx, req.SessionID, req.UserText)
	if err != nil {
		return nil, err
	}
	x.runID = run.ID
	if started != nil {
		started(run.ID)
	}
	time.Sleep(5 * time.Millisecond)
	return nil, x.err
}

// A channel turn that fails keeps what every surface keeps: the user's message,
// bound to the run it started, and the run's clock — so the conversation can
// be read back with its failed turn in it rather than without the message.
func TestFailedChannelTurnKeepsTheMessageBoundToItsTimedRun(t *testing.T) {
	ctx := context.Background()
	s := cronTestServer(t)
	s.Sessions = state.NewSessionStore(s.Env.SQL, "main")
	executor := &failingChannelExecutor{runs: s.RunRT, err: errors.New("connection reset by peer")}
	s.Core = turn.New(turn.WithSessionStore(s.Sessions), turn.WithRunExecutor(executor))

	_, ok := s.submitChannelTurn(ctx, "wecom", "", "wecom:u1", "the expanded prompt", "/plan ship it", "", "")
	require.False(t, ok)

	rows, err := s.Sessions.ListAllMessages(ctx, "wecom:u1", 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "/plan ship it", rows[0].Content, "the row shows what the user sent")
	require.Equal(t, executor.runID, rows[0].RunID)
	require.Greater(t, rows[0].RunWorkedMs, int64(0))
	require.Contains(t, turn.RunWorkedLines(rows), 0)
}

// outboundRecorderChannel is a channel handler that records what the gateway
// delivered, so a test can read what a channel user was told.
type outboundRecorderChannel struct {
	mu    sync.Mutex
	texts []string
}

func (c *outboundRecorderChannel) ID() string { return "wecom" }

func (c *outboundRecorderChannel) Start(context.Context, channel.RouteAdder, channel.Bus) error {
	return nil
}

func (c *outboundRecorderChannel) Stop(context.Context) error { return nil }

func (c *outboundRecorderChannel) DeliverOutbound(_ context.Context, out channel.Outbound) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, out.Text)
	return nil
}

func (c *outboundRecorderChannel) delivered() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

// A channel user whose session another live process holds a turn in is told
// the refusal's own sentence: ExplainError has no code for it and passes the
// store's wording through, and no run is created beside the live one.
func TestChannelTurnRefusedByABusySessionTellsTheUserTheSentence(t *testing.T) {
	ctx := context.Background()
	s := cronTestServer(t)
	s.Sessions = state.NewSessionStore(s.Env.SQL, "main")
	require.NoError(t, s.Sessions.Ensure(ctx, "wecom:u1", "wecom:u1"))
	rec := &outboundRecorderChannel{}
	reg := channel.NewRegistry()
	require.NoError(t, reg.Bind(ctx, "main", []channel.Handler{rec}, channelBus{s: s}))
	t.Cleanup(func() { _ = reg.Stop(ctx) })
	s.Channels = reg
	// Another live process holds the session's turn.
	other := &state.RunStore{DB: s.Env.SQL, Owner: "other-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	_, err = other.CreateRun(ctx, "wecom:u1", "in flight")
	require.NoError(t, err)

	blocked := &failingChannelExecutor{runs: s.RunRT}
	s.Core = turn.New(turn.WithSessionStore(s.Sessions), turn.WithRunExecutor(blocked))

	_, ok := s.submitChannelTurn(ctx, "wecom", "", "wecom:u1", "hello", "hello", "", "")
	require.False(t, ok)
	require.Empty(t, blocked.runID, "no run was created beside the live one")
	require.Equal(t, []string{"This conversation is already running a turn; send again when it finishes."}, rec.delivered())
}

// fireGatewayChannel records what a fire delivers, the way a real channel
// handler would.
type fireGatewayChannel struct {
	mu   sync.Mutex
	sent []string
}

func (f *fireGatewayChannel) ID() string { return "firetest" }

func (f *fireGatewayChannel) Start(context.Context, channel.RouteAdder, channel.Bus) error {
	return nil
}

func (f *fireGatewayChannel) Stop(context.Context) error { return nil }

func (f *fireGatewayChannel) DeliverOutbound(_ context.Context, o channel.Outbound) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, o.Text)
	return nil
}

func (f *fireGatewayChannel) delivered() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

// fireAJobNow creates a job through the service and fires it now, then waits
// for its record: the session a fire runs in is named by the fire itself.
func fireAJobNow(t *testing.T, g *autoContinueGateway, in process.CronJobInput) (state.CronJob, state.CronRun) {
	t.Helper()
	ctx := context.Background()
	if strings.TrimSpace(in.ProjectID) == "" {
		in.ProjectID = g.projectID
	}
	job, err := g.server.Env.Cron().CreateJob(ctx, "main", in)
	require.NoError(t, err)
	require.NoError(t, g.server.Env.Cron().RunJobNow(ctx, "main", job.ID))
	var fire state.CronRun
	require.Eventually(t, func() bool {
		runs, err := g.cronStore.ListRuns(ctx, job.ID, 5)
		if err != nil || len(runs) != 1 {
			return false
		}
		fire = runs[0]
		return true
	}, 5*time.Second, 10*time.Millisecond)
	return job, fire
}

// fireRunRecord reads the job's single fire record.
func fireRunRecord(t *testing.T, g *autoContinueGateway, jobID string) state.CronRun {
	t.Helper()
	runs, err := g.cronStore.ListRuns(context.Background(), jobID, 5)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	return runs[0]
}

func fireSessionEventOfType(t *testing.T, g *autoContinueGateway, sessionID, eventType string) state.SessionEvent {
	t.Helper()
	evts, err := g.server.RunRT.ListSessionEventsOfType(context.Background(), sessionID, eventType, 5)
	require.NoError(t, err)
	require.NotEmpty(t, evts, "no %s event on %s", eventType, sessionID)
	return evts[0]
}

// fireWaitsFor waits until the job's single fire satisfies done, and returns it.
//
// A fire settles in three writes, and a caller that wants a later one has to
// wait for that one rather than for the status: settle closes the run record
// first (FinishRun, one CAS that also writes the answer — the claim that keeps
// two closers from delivering twice), then hands the answer to the channel and
// records where it went (MarkFireDelivered), then writes the job's own summary
// (recordOutcome). The delivery has to come after the claim, and its record has
// to come after the delivery, so the three cannot be one statement (plan 221).
func fireWaitsFor(t *testing.T, g *autoContinueGateway, jobID string, done func(state.CronRun) bool) state.CronRun {
	t.Helper()
	var rec state.CronRun
	require.Eventually(t, func() bool {
		runs, err := g.cronStore.ListRuns(context.Background(), jobID, 5)
		if err != nil || len(runs) != 1 {
			return false
		}
		rec = runs[0]
		return done(rec)
	}, 5*time.Second, 10*time.Millisecond)
	return rec
}

// fireWaitsForStatus waits until the job's record reaches the status and
// returns it. That is the first of the three writes above: the delivery and the
// job row's own summary land after it, so a caller asserting either has to wait
// for it through fireWaitsFor.
func fireWaitsForStatus(t *testing.T, g *autoContinueGateway, jobID, status string) state.CronRun {
	t.Helper()
	return fireWaitsFor(t, g, jobID, func(rec state.CronRun) bool { return rec.Status == status })
}

// TestCronFireRunsAsItsOwnConversation pins the shape the whole change is
// for: a fire is a full conversation — a session born a cron session, named
// for the job and the moment, whose prompt row is the task's, whose turn
// runs exactly as a web turn does, and whose record closes with the answer
// once the run really ended.
func TestCronFireRunsAsItsOwnConversation(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	enabled := true
	job, fire := fireAJobNow(t, g, process.CronJobInput{
		Name: "nightly brief", Schedule: "every 1h", Prompt: "summarise the inbox", Enabled: &enabled,
	})
	require.True(t, strings.HasPrefix(fire.SessionID, "cron-"+job.ID+"-"), "fire session %q", fire.SessionID)

	rec := fireWaitsForStatus(t, g, job.ID, state.CronStatusOK)
	require.Equal(t, "picked up where it left off", rec.Output)
	require.Equal(t, state.CronStatusOK, rec.Status)
	// The run record closes first and the job's own summary is written after
	// it (settle's recordOutcome runs at settle's end), so the job row settles
	// a moment after the record fireWaitsForStatus saw.
	var saved state.CronJob
	require.Eventually(t, func() bool {
		j, err := g.server.Env.Cron().Job(ctx, "main", job.ID)
		if err != nil {
			return false
		}
		saved = j
		return saved.LastStatus == state.CronStatusOK
	}, 5*time.Second, 10*time.Millisecond)

	// The session is born a cron session, named for the job.
	var source, title string
	require.NoError(t, g.server.Env.SQL.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(g.server.Env.SQL), `SELECT source, title FROM fb_sessions WHERE id=?`), fire.SessionID).Scan(&source, &title))
	require.Equal(t, state.SessionSourceCron, source)
	require.True(t, strings.HasPrefix(title, "nightly brief"), "fire session title %q", title)

	// The turn runs exactly as a web turn does, from a channel-like origin.
	req := g.executor.last()
	require.Equal(t, "summarise the inbox", req.UserText)
	require.Equal(t, cronTrigger, req.Trigger)
	require.Equal(t, turn.SurfaceChannel, req.Origin.Surface)
	require.Equal(t, cronTrigger, req.Origin.ChannelID)

	// The conversation holds the task's prompt and the answer.
	rows, err := g.sessions.ListRecentMessages(ctx, fire.SessionID, 10)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rows), 2, "the fire's conversation holds both rows")
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "summarise the inbox", rows[0].Content)
	require.Equal(t, state.MessageOriginCron, state.MessageOrigin(rows[0].PartsJSON))
	var roles []string
	for _, r := range rows {
		roles = append(roles, r.Role)
	}
	require.Contains(t, roles, "assistant")

	// The turn began and ended as events, in that order.
	started := fireSessionEventOfType(t, g, fire.SessionID, event.RunEventTurnStarted)
	completed := fireSessionEventOfType(t, g, fire.SessionID, event.RunEventTurnCompleted)
	require.Less(t, started.Sequence, completed.Sequence)
}

// TestProjectCronFireRunsInItsProject pins that a job bound to a project
// fires a conversation of that project: born in the project's root and bound
// to it, so the pool serves the fire's turns with the project's runner.
func TestProjectCronFireRunsInItsProject(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	root := t.TempDir()
	p, err := state.NewProjectStore(g.server.Env.SQL, "main").Create(ctx, state.CreateProjectInput{Name: "api", Root: root})
	require.NoError(t, err)
	enabled := true
	job, fire := fireAJobNow(t, g, process.CronJobInput{
		Name: "project brief", Schedule: "every 1h", Prompt: "summarise the project", ProjectID: p.ID, Enabled: &enabled,
	})
	fireWaitsForStatus(t, g, job.ID, state.CronStatusOK)

	var projectID, cwd string
	require.NoError(t, g.server.Env.SQL.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(g.server.Env.SQL), `SELECT project_id, cwd FROM fb_sessions WHERE id=?`), fire.SessionID).Scan(&projectID, &cwd))
	require.Equal(t, p.ID, projectID)
	require.Equal(t, root, cwd)
}

// TestCronFireParkedOnApprovalSettlesWhenItsRunEnds pins the D4 rule: a fire
// parked on an approval keeps its record open, refuses a second "run now",
// and warns the job's delivery target; when the approval is answered and the
// run ends, the fire settles and the answer is delivered — once.
func TestCronFireParkedOnApprovalSettlesWhenItsRunEnds(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	out := &fireGatewayChannel{}
	g.server.Env.Channels = channel.NewRegistry()
	require.NoError(t, g.server.Env.Channels.BindProjects(ctx, "main", []channel.BoundChannel{{ProjectID: g.projectID, Handler: out}}, nil))
	g.executor.waiting = &turn.WaitingError{
		Request: &turn.ToolApprovalRequest{ActionID: "a-fire", ToolName: "write_file"},
		Resume: &turn.ApprovalResumeState{ActionID: "a-fire", ToolName: "write_file",
			SessionSnapshot: []llm.Message{llm.AssistantMessage([]llm.ContentPart{llm.Text("about to write")})}},
	}
	enabled := true
	job, fire := fireAJobNow(t, g, process.CronJobInput{
		Name: "writes a report", Schedule: "every 1h", Prompt: "write the report", Deliver: "firetest", Enabled: &enabled,
	})

	// The fire parks: its record stays open and "run it now" is refused.
	require.Eventually(t, func() bool { return g.executor.count() == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, state.CronStatusRunning, fireRunRecord(t, g, job.ID).Status)
	err := g.server.Env.Cron().RunJobNow(ctx, "main", job.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "already running")

	// The job's delivery target was told the fire is waiting on a person.
	require.Eventually(t, func() bool { return len(out.delivered()) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Contains(t, out.delivered()[0], "Waiting for approval to run write_file")

	// The approval is answered; the run finishes, and the fire settles with
	// the answer and delivers it.
	runID, err := g.server.RunRT.FirstPrimaryRunID(ctx, fire.SessionID)
	require.NoError(t, err)
	require.NotEmpty(t, runID)
	// The run's answer is in the transcript (written as each block ends, as it
	// is now); the completion event carries none, so the fire reads it back
	// from there.
	_, err = g.server.Sessions.AppendMessageForRun(ctx, fire.SessionID, runID, "assistant", "done", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	require.NoError(t, g.server.RunRT.SetStatus(ctx, runID, state.RunStatusDone))
	_ = g.server.publishGatewayRunEvent(ctx, fire.SessionID, runID, event.RunEventTurnCompleted, event.TurnCompletedPayload{})

	// The answer is delivered and its target recorded after the status the
	// record closes with, so this waits for the delivery itself.
	rec := fireWaitsFor(t, g, job.ID, func(rec state.CronRun) bool {
		return rec.Status == state.CronStatusOK && rec.DeliveredTo == "firetest"
	})
	require.Equal(t, "done", rec.Output)
	require.Equal(t, "firetest", rec.DeliveredTo)
	require.Equal(t, []string{out.delivered()[0], "done"}, out.delivered())
}

// TestCronFireFailureIsRecordedExplained pins the unattended-run contract at
// the fire's own level: a run that stops before the model — here, a required
// MCP server that never came up — fails the fire, and the record carries the
// failure where the person will read it. This is the invariant the deleted
// one-shot-entry tests held before fires became conversations.
func TestCronFireFailureIsRecordedExplained(t *testing.T) {
	g := newAutoContinueGateway(t)
	g.executor.err = errors.New(`required MCP server "required-docs" did not come up`)
	enabled := true
	job, _ := fireAJobNow(t, g, process.CronJobInput{
		Name: "needs its tools", Schedule: "every 1h", Prompt: "read the docs", Enabled: &enabled,
	})

	rec := fireWaitsForStatus(t, g, job.ID, state.CronStatusFailed)
	require.Contains(t, rec.Error, "required-docs")
	require.Equal(t, "run_failed", rec.ErrorCode)
	// The run record closes first and the job's own summary is written after
	// it (settle's recordOutcome runs at settle's end), so the job row settles
	// a moment after the record fireWaitsForStatus saw.
	var saved state.CronJob
	require.Eventually(t, func() bool {
		j, err := g.server.Env.Cron().Job(context.Background(), "main", job.ID)
		if err != nil {
			return false
		}
		saved = j
		return saved.LastStatus == state.CronStatusFailed
	}, 5*time.Second, 10*time.Millisecond)
}

// A crash mid-fire leaves an open record and a run nobody vouches for. The
// two tests below cover both ways it is settled: the gateway's own reaper
// reporting through the bus, and another process's reap that the bus never
// saw, settled from the persisted ending alone.
func TestCronFireAbandonedByACrashIsSettled(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	enabled := true
	job, err := g.server.Env.Cron().CreateJob(ctx, "main", process.CronJobInput{ProjectID: g.projectID,
		Name: "long report", Schedule: "every 1h", Prompt: "write a long report", Enabled: &enabled,
	})
	require.NoError(t, err)

	// A fire of this job started under a process that then died mid-run.
	sid := "cron-" + job.ID + "-1790000000"
	require.NoError(t, g.sessions.Ensure(ctx, sid, sid))
	dead := &state.RunStore{DB: g.server.Env.SQL, Owner: "dead-fire-process"}
	stop, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	rr, err := dead.CreateRun(ctx, sid, "write a long report")
	require.NoError(t, err)
	_, err = g.cronStore.StartRun(ctx, state.CronRun{JobID: job.ID, AgentID: "main", SessionID: sid, Trigger: "schedule"})
	require.NoError(t, err)
	g.ageIntoAbandonment(t, rr.ID, "dead-fire-process")
	stop()

	stopReaper := g.startGatewayReaper()
	defer stopReaper()

	rec := fireWaitsForStatus(t, g, job.ID, state.CronStatusFailed)
	require.Equal(t, turn.AbandonedRunReason, rec.Error)
	require.Equal(t, "run_abandoned", rec.ErrorCode)
}

func TestCronFireReapedElsewhereIsSettledByTheTick(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	enabled := true
	job, err := g.server.Env.Cron().CreateJob(ctx, "main", process.CronJobInput{ProjectID: g.projectID,
		Name: "long report elsewhere", Schedule: "every 1h", Prompt: "write a long report", Enabled: &enabled,
	})
	require.NoError(t, err)

	sid := "cron-" + job.ID + "-1790000001"
	require.NoError(t, g.sessions.Ensure(ctx, sid, sid))
	dead := &state.RunStore{DB: g.server.Env.SQL, Owner: "dead-fire-process"}
	stop, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	rr, err := dead.CreateRun(ctx, sid, "write a long report")
	require.NoError(t, err)
	_, err = g.cronStore.StartRun(ctx, state.CronRun{JobID: job.ID, AgentID: "main", SessionID: sid, Trigger: "schedule"})
	require.NoError(t, err)
	g.ageIntoAbandonment(t, rr.ID, "dead-fire-process")
	stop()

	// Another process — the TUI, say — reaps the run and records the ending
	// itself. The gateway's bus never sees it; the ending is on the store.
	tui := &state.RunStore{DB: g.server.Env.SQL, Owner: "tui-process"}
	require.NoError(t, tui.SetStatus(ctx, rr.ID, state.RunStatusFailed))
	_, err = tui.AppendSessionEvent(ctx, state.SessionEvent{
		ID: "evt-tui-reap", RunID: rr.ID, SessionID: sid,
		Type: event.RunEventTurnError,
		Payload: event.EncodePayload(event.TurnErrorPayload{
			Error: turn.AbandonedRunReason, Message: turn.AbandonedRunReason,
			Detail: &event.TurnErrorDetail{Code: "run_abandoned"},
		}),
	})
	require.NoError(t, err)

	// The next settle pass reads the persisted ending and closes the fire —
	// the same pass the scheduler's tick runs.
	g.server.Env.Cron().SettleFire(ctx, sid)
	rec := fireWaitsForStatus(t, g, job.ID, state.CronStatusFailed)
	require.Equal(t, turn.AbandonedRunReason, rec.Error)
	require.Equal(t, "run_abandoned", rec.ErrorCode)
}

// TestRunEndingOfAnOrdinarySessionTouchesNoFire pins the boundary: a run's
// end settles only the fire that ran in that session, and an ordinary
// conversation's turn ending leaves every fire alone.
func TestRunEndingOfAnOrdinarySessionTouchesNoFire(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	enabled := true
	job, err := g.server.Env.Cron().CreateJob(ctx, "main", process.CronJobInput{ProjectID: g.projectID,
		Name: "quiet job", Schedule: "every 1h", Prompt: "x", Enabled: &enabled,
	})
	require.NoError(t, err)
	sid := "cron-" + job.ID + "-1790000002"
	require.NoError(t, g.sessions.Ensure(ctx, sid, sid))
	_, err = g.cronStore.StartRun(ctx, state.CronRun{JobID: job.ID, AgentID: "main", SessionID: sid, Trigger: "schedule"})
	require.NoError(t, err)

	seedRun(t, g.server.RunRT, "session-ws", "r-ordinary")
	require.NoError(t, g.server.publishGatewayRunEvent(ctx, "session-ws", "r-ordinary",
		event.RunEventTurnCompleted, event.TurnCompletedPayload{Text: "an ordinary answer"}))
	fireSessionEventOfType(t, g, "session-ws", event.RunEventTurnCompleted)

	require.Never(t, func() bool {
		return fireRunRecord(t, g, job.ID).Status != state.CronStatusRunning
	}, 300*time.Millisecond, 20*time.Millisecond, "an ordinary session's ending must not settle a fire")
}

// TestSubagentEndingDoesNotSettleAFire pins that only a primary run's end
// settles anything: a subagent's run ending in the fire's session is part of
// the conversation's turn, not the turn's end.
func TestSubagentEndingDoesNotSettleAFire(t *testing.T) {
	g := newAutoContinueGateway(t)
	ctx := context.Background()
	enabled := true
	job, err := g.server.Env.Cron().CreateJob(ctx, "main", process.CronJobInput{ProjectID: g.projectID,
		Name: "dispatches work", Schedule: "every 1h", Prompt: "x", Enabled: &enabled,
	})
	require.NoError(t, err)
	sid := "cron-" + job.ID + "-1790000003"
	require.NoError(t, g.sessions.Ensure(ctx, sid, sid))
	_, err = g.cronStore.StartRun(ctx, state.CronRun{JobID: job.ID, AgentID: "main", SessionID: sid, Trigger: "schedule"})
	require.NoError(t, err)

	seedRun(t, g.server.RunRT, sid, "r-fire-parent")
	child, err := g.server.RunRT.CreateSubagentRun(ctx, "r-fire-parent", sid, "a child's task")
	require.NoError(t, err)
	require.NoError(t, g.server.publishGatewayRunEvent(ctx, sid, child.ID,
		event.RunEventTurnError, event.TurnErrorPayload{Error: "child failed", Message: "child failed"}))
	fireSessionEventOfType(t, g, sid, event.RunEventTurnError)

	require.Never(t, func() bool {
		return fireRunRecord(t, g, job.ID).Status != state.CronStatusRunning
	}, 300*time.Millisecond, 20*time.Millisecond, "a subagent's end must not settle a fire")
}

// gatewayToolchainHome is the toolchain's home as it was before TestMain
// moved HOME to a scratch directory. The fixture is built with it so the
// build uses the developer's own module and build caches: with the scratch
// home it would be a cold build that downloads every dependency again.
var gatewayToolchainHome = func() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return os.TempDir()
}()

// buildGatewayMCPFixture builds a stdio MCP server the test can start as a
// real process. The reconcile's "already connected" half can only be proven
// against a server that actually answers.
func buildGatewayMCPFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(mainPath, []byte(gatewayMCPFixtureSource), 0o600))
	exe := filepath.Join(dir, "mcp-fixture")
	if runtime.GOOS == "windows" {
		// go build writes the name exactly as given, but exec.LookPath only
		// accepts an executable through its PATHEXT spelling, so a command
		// without the suffix is "not found" however the file is marked.
		exe += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", exe, mainPath)
	cmd.Dir = repoRootForGatewayTest(t)
	cmd.Env = append(os.Environ(), "HOME="+gatewayToolchainHome, "USERPROFILE="+gatewayToolchainHome)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build fixture: %s", out)
	return exe
}

// repoRootForGatewayTest finds the module the fixture is built in: the file
// lives in a temp directory, but its import has to resolve against this
// module's dependencies.
func repoRootForGatewayTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// TestBindSessionReconcilesTheSessionsRunner pins what a bind does to the MCP
// half of the conversation it binds: the session's runner re-resolves its
// server list, the server that was not connected is started, and a server that
// is already connected keeps its connection when the client binds again.
func TestBindSessionReconcilesTheSessionsRunner(t *testing.T) {
	ctx := context.Background()
	stub := appcfg.MCPServerConfig{Name: "stub", Transport: "stdio", Command: buildGatewayMCPFixture(t)}

	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "session-ws", "session-ws"))

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main", APIKey: "test-key", BaseURL: "http://127.0.0.1:9/v1",
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	var resolves atomic.Int64
	runner := &run.Runner{Deps: (&run.Deps{
		Home:      home,
		AgentName: "main",

		SessionStore: sessions,
		MCPResolve: func(string, string, safety.ProjectContext) (run.MCPServersResolution, error) {
			resolves.Add(1)
			return run.MCPServersResolution{Servers: []appcfg.MCPServerConfig{stub}}, nil
		},
	}).WithConfig(cfg)}
	require.NoError(t, runner.Load())
	t.Cleanup(func() { _ = runner.Close() })
	// The tool table the runner published before any bind: the MCP tool the
	// reconcile brings is the one that grows it.
	baseTools := len(runner.MCPStartup().PublishedTools())
	require.Greater(t, baseTools, 0)

	s := &Server{Home: home, Sessions: sessions, Runner: runner}
	httpServer := httptest.NewServer(http.HandlerFunc(s.HandleChatWS))
	t.Cleanup(httpServer.Close)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	var connected wsServerMsg
	require.NoError(t, conn.ReadJSON(&connected))
	require.Equal(t, "connected", connected.Op)

	bind := func(requestID string) {
		t.Helper()
		require.NoError(t, conn.WriteJSON(wsClientMsg{Op: "bind_session", RequestID: requestID, SessionID: "session-ws"}))
		for {
			var msg wsServerMsg
			require.NoError(t, conn.ReadJSON(&msg))
			if msg.Op == "session_bound" {
				return
			}
		}
	}

	bind("bind-1")

	// The bind reached the runner's MCP half: the effective list was resolved
	// again instead of being replayed from the cache.
	require.Eventually(t, func() bool { return resolves.Load() > 0 }, 5*time.Second, 10*time.Millisecond,
		"binding a session must reconcile its MCP list")
	// And the server that was not connected is started by that reconcile. The
	// generation has to settle before the next bind: until it does, the
	// runner's cached segment is still the previous one, which has no entry
	// for this server.
	require.Eventually(t, func() bool {
		return len(runner.MCPStartup().PublishedTools()) > baseTools
	}, 15*time.Second, 20*time.Millisecond, "the bind must start the server that was not connected")
	var connectedAt *time.Time
	require.Eventually(t, func() bool {
		rec, ok := runner.MCPRegistry().StatusOf("stub")
		if !ok || rec.ConnStatus != mcp.ConnStatusConnected || rec.ConnectedAt == nil {
			return false
		}
		connectedAt = rec.ConnectedAt
		return true
	}, 15*time.Second, 20*time.Millisecond, "the bind must start the server that was not connected")
	generation := runner.MCPStartup().Snapshot().Generation
	require.NotEmpty(t, generation)

	// Binding again must not start what is already connected. A reconcile that
	// decides to work resolves the list twice (the peek plus the load it
	// triggers), so a fourth resolution is the signal that the repeated bind
	// went on to restart the server.
	bind("bind-2")
	require.Eventually(t, func() bool { return resolves.Load() > 2 }, 5*time.Second, 10*time.Millisecond,
		"a repeated bind must reconcile the session's MCP list again")
	require.Never(t, func() bool { return resolves.Load() > 3 }, 500*time.Millisecond, 20*time.Millisecond,
		"a repeated bind must not restart the server that is already connected")

	rec, ok := runner.MCPRegistry().StatusOf("stub")
	require.True(t, ok)
	require.Equal(t, mcp.ConnStatusConnected, rec.ConnStatus)
	require.NotNil(t, rec.ConnectedAt)
	require.Equal(t, connectedAt.UTC(), rec.ConnectedAt.UTC(), "the connected server must keep its connection")
	require.Equal(t, generation, runner.MCPStartup().Snapshot().Generation,
		"a repeated bind must not start a new MCP generation")
}

// gatewayMCPFixtureSource is a stdio MCP server that answers initialize and
// tools/list, so a test can prove that a server really connected.
const gatewayMCPFixtureSource = `package main

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type echoInput struct {
	Text string ` + "`json:\"text\"`" + `
}

type echoOutput struct {
	Text string ` + "`json:\"text\"`" + `
}

func main() {
	server := mcp.NewServer(&mcp.Implementation{Name: "gateway-fixture", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "echo text"}, func(ctx context.Context, req *mcp.CallToolRequest, in echoInput) (*mcp.CallToolResult, echoOutput, error) {
		return nil, echoOutput{Text: in.Text}, nil
	})
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		panic(err)
	}
}
`

// wsReadUntil reads frames until one matches, so a test ignores the connected
// banner and any event beside the answer it asked for.
func wsReadUntil(t *testing.T, conn *websocket.Conn, match func(wsServerMsg) bool) wsServerMsg {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		var msg wsServerMsg
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("read: %v", err)
		}
		if match(msg) {
			return msg
		}
	}
}

func TestBatchWebsocketRefusals(t *testing.T) {
	s, _, _ := newProjectsTestServer(t)
	project := batchTestProject(t, s)
	srv := httptest.NewServer(http.HandlerFunc(s.HandleChatWS))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	wsReadUntil(t, conn, func(m wsServerMsg) bool { return m.Op == "connected" })

	startRun := func(requestID, sessionID, content string) wsServerMsg {
		t.Helper()
		require := wsClientMsg{Op: "start_run", RequestID: requestID, SessionID: sessionID}
		require.Message.Content = content
		if err := conn.WriteJSON(require); err != nil {
			t.Fatal(err)
		}
		return wsReadUntil(t, conn, func(m wsServerMsg) bool {
			return m.RequestID == requestID && (m.Op == "turn_withdrawn" || m.Op == "run_error")
		})
	}
	codeOf := func(m wsServerMsg) string {
		t.Helper()
		data, ok := m.Data.(map[string]any)
		if !ok {
			return ""
		}
		code, _ := data["code"].(string)
		return code
	}

	// A finished execution takes no more turns.
	ctx := context.Background()
	finished := batchTestExecution(t, s, project, "s-finished")
	fixBatchInput(t, s, finished)
	if err := s.Projects.MarkExecutionEnded(ctx, finished.SessionID, state.TaskStatusCompleted, "", ""); err != nil {
		t.Fatal(err)
	}
	msg := startRun("req-finished", finished.SessionID, "again")
	if msg.Op != "turn_withdrawn" || codeOf(msg) != "batch_execution_finished" {
		t.Fatalf("finished execution: %+v (code %q)", msg, codeOf(msg))
	}

	// A new execution whose task already has its input takes none of its own.
	task := batchTestTask(t, s, project)
	inputExec := batchTestExecutionForTask(t, s, project, task, "s-input-first")
	fixBatchInput(t, s, inputExec)
	withInput := batchTestExecutionForTask(t, s, project, task, "s-input")
	msg = startRun("req-input", withInput.SessionID, "something else")
	if msg.Op != "turn_withdrawn" || codeOf(msg) != "batch_task_input_fixed" {
		t.Fatalf("new execution with input: %+v (code %q)", msg, codeOf(msg))
	}

	// A stopped execution continues without new input.
	stopped := batchTestExecution(t, s, project, "s-stopped")
	fixBatchInput(t, s, stopped)
	if err := s.Projects.MarkExecutionEnded(ctx, stopped.SessionID, state.TaskStatusStopped, "", ""); err != nil {
		t.Fatal(err)
	}
	msg = startRun("req-stopped", stopped.SessionID, "here is more")
	if msg.Op != "turn_withdrawn" || codeOf(msg) != "batch_takes_no_input" {
		t.Fatalf("stopped execution with input: %+v (code %q)", msg, codeOf(msg))
	}

	// A built-in command is not available in a task; a skill's command is.
	running := batchTestExecution(t, s, project, "s-builtin")
	msg = startRun("req-builtin", running.SessionID, "/plan do it")
	if msg.Op != "turn_withdrawn" || codeOf(msg) != "batch_command_not_allowed" {
		t.Fatalf("built-in command: %+v (code %q)", msg, codeOf(msg))
	}

	// The mode is fixed.
	if err := conn.WriteJSON(wsClientMsg{Op: "switch_mode", RequestID: "req-mode", SessionID: running.SessionID, Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	msg = wsReadUntil(t, conn, func(m wsServerMsg) bool { return m.RequestID == "req-mode" })
	if msg.Op != "run_error" || codeOf(msg) != "batch_mode_fixed" {
		t.Fatalf("switch_mode on a batch session: %+v (code %q)", msg, codeOf(msg))
	}
	// The mode really did not change.
	if mode, err := state.Get(s.stateRoot(), running.SessionID); err != nil || mode.Mode == state.ModePlan {
		t.Fatalf("switch_mode changed a batch session's mode: %+v %v", mode, err)
	}
}

// TestDetachedBatchTurnCarriesItsTaskInput pins the scheduled and detached
// path: a batch execution's turn reaches Submit with the task text and no
// watcher, while an ordinary conversation is left exactly as it was.
func TestDetachedBatchTurnCarriesItsTaskInput(t *testing.T) {
	s, _, _ := newProjectsTestServer(t)
	project := batchTestProject(t, s)
	exec := batchTestExecution(t, s, project, "s-detached")

	turn := detachedTurn{SessionID: exec.SessionID, Prompt: "count the rows"}
	batch, err := s.admitDetachedBatchTurn(context.Background(), exec.SessionID, &turn)
	if err != nil {
		t.Fatal(err)
	}
	if !batch || turn.BatchInput == nil || turn.BatchInput.Text != "count the rows" {
		t.Fatalf("detached batch turn = %v, %+v", batch, turn.BatchInput)
	}

	plain := detachedTurn{SessionID: "s-plain", Prompt: "hello"}
	if err := s.Sessions.Ensure(context.Background(), "s-plain", "s-plain"); err != nil {
		t.Fatal(err)
	}
	batch, err = s.admitDetachedBatchTurn(context.Background(), "s-plain", &plain)
	if err != nil {
		t.Fatal(err)
	}
	if batch || plain.BatchInput != nil {
		t.Fatalf("an ordinary detached turn was treated as a batch one: %v %+v", batch, plain.BatchInput)
	}
}

// TestBatchSessionIsReadOnlyOverTheAPI pins the gateway half of plans/216 §3.4:
// every request that would change a batch task execution's conversation is
// refused, and the reads that make it a record stay open.
//
// The page hides these controls as well. This is the layer that makes the rule
// true for any client: the conversation is the business system's record of what
// the task did, and no client may rewrite it.
func TestBatchSessionIsReadOnlyOverTheAPI(t *testing.T) {
	ctx := context.Background()
	s, projects, _ := newProjectsTestServer(t)
	project := batchTestProject(t, s)
	sessionID := state.NewID("sess-batch")
	batchTestExecution(t, s, project, sessionID)
	if got, err := projects.SessionProjectType(ctx, sessionID); err != nil || got != state.ProjectTypeBatch {
		t.Fatalf("session type = %q err=%v, want a batch execution", got, err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/title", map[string]any{"title": "renamed"}},
		{http.MethodPut, "/api/chat/sessions/" + sessionID + "/model", map[string]any{"model": "deepseek/deepseek-v4-flash"}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/compact", map[string]any{}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/rewind", map[string]any{"message_row": 1}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/rewind/undo", map[string]any{}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/file-changes/revert", map[string]any{}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/interrupt-send", map[string]any{"message": "hi"}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/subagents/worker/input", map[string]any{"message": "hi"}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/subagents/worker/queued-input", map[string]any{"message": "hi"}},
		{http.MethodPost, "/api/chat/sessions/" + sessionID + "/subagents/worker/pause", map[string]any{}},
	} {
		rec := doJSON(t, s, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "batch_session_read_only") {
			t.Fatalf("%s %s = %d %s, want a batch read-only refusal", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Reading the conversation — what the read-only viewer exists for — is
	// untouched: the message log, the task's todos, and the deliverables.
	for _, path := range []string{
		"/api/chat/sessions/" + sessionID,
		"/api/chat/sessions/" + sessionID + "/messages",
		"/api/chat/sessions/" + sessionID + "/todos",
		"/api/chat/sessions/" + sessionID + "/artifacts",
	} {
		if rec := doJSON(t, s, http.MethodGet, path, nil); rec.Code == http.StatusConflict {
			t.Fatalf("GET %s = %d %s, want the read to stay open", path, rec.Code, rec.Body.String())
		}
	}
}

// TestEditingAnOrdinarySessionIsUnaffected pins the other direction of the same
// wrapper: a conversation that is not a batch execution keeps every one of
// these routes.
func TestEditingAnOrdinarySessionIsUnaffected(t *testing.T) {
	s, projects, _ := newProjectsTestServer(t)
	root := projectTempRoot(t)
	project, err := projects.Create(context.Background(), state.CreateProjectInput{
		Name: "coding", Root: root, ProjectKey: state.ProjectKeyForRoot(root), ProjectType: state.ProjectTypeCoding,
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	sessionID := state.NewID("sess-coding")
	if err := s.Sessions.EnsureAt(context.Background(), sessionID, "chat", state.SessionBirth{
		Cwd: project.Root, ProjectID: project.ID, Source: state.SessionSourceConversation,
	}); err != nil {
		t.Fatalf("create the conversation: %v", err)
	}
	rec := doJSON(t, s, http.MethodPost, "/api/chat/sessions/"+sessionID+"/title", map[string]any{"title": "renamed"})
	if rec.Code != http.StatusOK {
		t.Fatalf("renaming an ordinary conversation = %d %s", rec.Code, rec.Body.String())
	}
}

// TestRunBoundRoutesForwardToTheOwningReplica pins plan 213 §3.2 for the HTTP
// surface: a request that reaches a replica which is not running the
// conversation is forwarded to the one that is, and the answer — status and body
// — comes back unchanged. The route comes from AttachExtraRoutes, so the
// registration is under test, not just a hand-called wrapper.
func TestRunBoundRoutesForwardToTheOwningReplica(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	// The owning replica serves the internal endpoint over the same chain the
	// gateway installs, so the peer authentication is exercised too.
	owner := newReplicaTestServer(t, db, home, "gateway-owner", "gw-secret", "http://127.0.0.1:1")
	ownerChain, err := ServeHTTPChain(owner.Env, owner, http.HandlerFunc(http.NotFound))
	require.NoError(t, err)
	ownerServer := httptest.NewServer(ownerChain)
	defer ownerServer.Close()
	require.NoError(t, owner.RunRT.RegisterReplica(ctx, state.RunOwnerKindGateway, ownerServer.URL, "host-owner"))
	rn, err := owner.RunRT.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)

	// The entry replica: it serves the browser and does not own the run.
	entry := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://127.0.0.1:2")
	routes := NewRestServer("")
	entry.AttachExtraRoutes(routes)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+rn.ID+"/cancel", nil)
	req.Header.Set("Authorization", "Bearer gw-secret")
	rec := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var answer struct {
		OK        bool `json:"ok"`
		Cancelled bool `json:"cancelled"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), rec.Body.String())
	require.True(t, answer.OK)

	// The owner is the one that ended the run: the cancel reached the replica
	// holding it, not the one the request arrived at.
	got, err := owner.RunRT.GetRun(ctx, rn.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusCancelled, got.Status)
}

// TestRunBoundRoutesServeLocallyWithoutAnOwner pins the other half: with no live
// run anywhere else, the request is served here, exactly as before replicas
// existed.
func TestRunBoundRoutesServeLocallyWithoutAnOwner(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	s := newReplicaTestServer(t, db, home, "gateway-only", "gw-secret", "http://127.0.0.1:1")
	rn, err := s.RunRT.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)
	routes := NewRestServer("")
	s.AttachExtraRoutes(routes)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+rn.ID+"/cancel", nil)
	rec := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got, err := s.RunRT.GetRun(ctx, rn.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusCancelled, got.Status)
}

// TestForwardedRunOpReportsAnUnreachableOwner pins that a forward that cannot be
// delivered says so: the caller gets a 502 it can show, not a success that
// changed nothing.
func TestForwardedRunOpReportsAnUnreachableOwner(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	s := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://127.0.0.1:2")
	// An owner that is heartbeating but whose address nobody answers, holding
	// the run this replica is asked to cancel.
	gone := &state.RunStore{DB: db, Owner: "gateway-gone"}
	stop, err := gone.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, gone.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://127.0.0.1:1", "host-gone"))
	rn, err := gone.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)

	routes := NewRestServer("")
	s.AttachExtraRoutes(routes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+rn.ID+"/cancel", nil)
	rec := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "replica_unreachable")
}

// TestForwardedPeerUnauthorizedIsNotForwarded pins the auth-failure path of
// forwarding (plan 226): a peer answering 401 refused the replicas' own
// handshake, so its answer belongs in this replica's log and not in the browser.
// The caller is told the operation did not happen — 502 and a neutral sentence —
// never the peer's status or body: replaying those signs the user out of a page
// whose credentials were never in question.
func TestForwardedPeerUnauthorizedIsNotForwarded(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized","message":"peer-only-body"}`))
	}))
	defer peer.Close()

	// A heartbeating owner holding the run, whose endpoint refuses the forward.
	owner := &state.RunStore{DB: db, Owner: "gateway-owner"}
	stop, err := owner.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, owner.RegisterReplica(ctx, state.RunOwnerKindGateway, peer.URL, "host-owner"))
	rn, err := owner.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)

	s := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://127.0.0.1:2")
	routes := NewRestServer("")
	s.AttachExtraRoutes(routes)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+rn.ID+"/cancel", nil)
	req.Header.Set("Authorization", "Bearer gw-secret")
	rec := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "peer-only-body",
		"the peer's body must not be replayed to the browser")
	require.NotContains(t, rec.Body.String(), "unauthorized",
		"the peer's refusal must not be replayed as the browser's own status")
	require.Contains(t, rec.Body.String(), gatewayPeerRefusedText)
}

// TestRunOwnerOfActionFindsTheOwningReplica pins the lookup the approval routes
// use: the action row names the conversation, and the conversation's live run
// names the replica that will resume it.
func TestRunOwnerOfActionFindsTheOwningReplica(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))

	owner := &state.RunStore{DB: db, Owner: "gateway-owner"}
	stop, err := owner.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, owner.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://10.4.4.4:8787", "host-owner"))
	_, err = owner.CreateRun(ctx, "sid", "hello")
	require.NoError(t, err)

	entry := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://10.4.4.5:8787")
	action, err := entry.Actions.CreatePending(ctx, "sid", "tool_approval", map[string]any{"tool": "shell"})
	require.NoError(t, err)

	peer := entry.runOwnerOfAction(ctx, action.ID)
	require.NotNil(t, peer)
	require.Equal(t, "gateway-owner", peer.Owner)
	require.Equal(t, "http://10.4.4.4:8787", peer.InternalAddr)

	// Nothing parked, nothing forwarded.
	require.Nil(t, entry.runOwnerOfAction(ctx, "no-such-action"))
}

// TestCancelAllFoldsInWhatEveryReplicaCancelled pins the replica-wide operations:
// an operation that belongs to no single conversation is asked of every live
// replica, and the answers are folded into one — this replica's and the peers'.
func TestCancelAllFoldsInWhatEveryReplicaCancelled(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"main":1,"subagents":2}`))
	}))
	defer peer.Close()

	s := newReplicaTestServer(t, db, home, "gateway-entry", "gw-secret", "http://127.0.0.1:2")
	other := &state.RunStore{DB: db, Owner: "gateway-other"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, other.RegisterReplica(ctx, state.RunOwnerKindGateway, peer.URL, "host-other"))

	routes := NewRestServer("")
	s.AttachExtraRoutes(routes)
	rec := httptest.NewRecorder()
	routes.Server.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/agents/cancel-all", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var answer struct {
		OK        bool `json:"ok"`
		Main      int  `json:"main"`
		Subagents int  `json:"subagents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), rec.Body.String())
	require.True(t, answer.OK)
	require.Equal(t, 1, answer.Main, "the peer's cancels must be in the answer")
	require.Equal(t, 2, answer.Subagents)
}

// A steer joins the running turn as the message a new turn would send for the
// same words and attachments: each image, and the line naming its file so the
// model can open it and look closer. It used to reach the model as its words
// alone.
func TestWebSteerCarriesItsImagesAndTheirFiles(t *testing.T) {
	home, workspace := newMentionWorkspace(t)
	s, sid := scopedMentionServer(t, home, workspace)
	ctl := s.runController()
	require.True(t, ctl.Track("run-images", sid, func() {}))
	t.Cleanup(func() { ctl.Untrack("run-images") })
	q, _, ok := ctl.Queue("run-images")
	require.True(t, ok)
	rt := run.NewTurnInputRuntime()
	q.Attach(rt)

	steer := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/runs/run-images/input", strings.NewReader(body))
		req.SetPathValue("id", "run-images")
		rr := httptest.NewRecorder()
		s.handleRunInput(rr, req)
		return rr
	}
	rr := steer(`{"message":"look at this","mention_images":["docs/shot.png"]}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	entries := rt.Snapshot()
	require.Len(t, entries, 1)
	parts := entries[0].Parts
	require.Len(t, parts, 3, "%#v", parts)
	require.Equal(t, "look at this", parts[0].Text)
	require.Equal(t, llm.ContentTypeImageBase64, parts[1].Type)
	// The note names the image by an absolute path in the host's spelling
	// ("/…" on unix, "C:\…" on Windows) and ends with the relative mention.
	source := strings.TrimSuffix(strings.TrimPrefix(parts[2].Text, "[Image: source: "), "]")
	require.True(t, filepath.IsAbs(source) && strings.HasSuffix(source, filepath.Join("docs", "shot.png")), parts[2].Text)

	// The queue still shows the message the user wrote.
	require.Equal(t, []string{"look at this"}, toPendingInputPreview(q.Preview()).PendingSteers)

	// An image that cannot be read does not lose the message, as with a new
	// turn: the steer says which picture is missing and why.
	missing := steer(`{"message":"and this","mention_images":["docs/missing.png"]}`)
	require.Equal(t, http.StatusOK, missing.Code, missing.Body.String())
	entries = rt.Snapshot()
	require.Len(t, entries, 2)
	require.Contains(t, entries[1].Parts[0].Text, "docs/missing.png")
	require.Contains(t, entries[1].Parts[0].Text, "not sent")
}

// paidTierRefusal is the failure a product that sells a free tier and its paid
// twin answers with, as the plugin hands it to the engine.
func paidTierRefusal(resetAt time.Time) error {
	return &llm.PaidTierError{
		Provider: "paidgw", FreeModel: "hy4free", PaidModel: "hy4std", DisplayName: "Hy4", ResetAt: resetAt,
		Err: &llm.APIError{
			StatusCode: http.StatusBadRequest, Code: "6004", Type: "quota_exhausted",
			Message: "免费额度已用尽，可在 " + resetAt.Format(time.RFC3339) + " 重置",
		},
	}
}

// gatewayPaidTier records what the switch was asked to write.
type gatewayPaidTier struct {
	free  string
	reset time.Time
	calls int
}

func (g *gatewayPaidTier) UsePaidTier(_ context.Context, freeModel string, resetAt time.Time) error {
	g.calls++
	g.free, g.reset = freeModel, resetAt
	return nil
}

func TestPaidTierRESTOffersTakesAndDismisses(t *testing.T) {
	stub := &gatewayPaidTier{}
	llm.RegisterPaidTier("paidgw", stub)
	t.Cleanup(func() { llm.RegisterPaidTier("paidgw", nil) })

	g := newAutoContinueGateway(t)
	reset := time.Now().Add(time.Hour).Round(time.Second)
	refuse := func() {
		g.executor.err = paidTierRefusal(reset)
		_, _ = g.server.Core.Submit(context.Background(), turn.TurnRequest{
			SessionID: "session-ws", Origin: turn.Origin{Surface: turn.SurfaceWebChat},
		}, nil)
	}
	call := func(method, action string) (int, map[string]any) {
		t.Helper()
		target := "/api/paid-tier-offer?session_id=session-ws"
		if action != "" {
			target += "&action=" + action
		}
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		g.server.handlePaidTierOffer(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	refuse()
	code, body := call(http.MethodGet, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, body["pending"])
	offer, ok := body["offer"].(map[string]any)
	require.True(t, ok, "the offer travels with the answer: %v", body)
	require.Equal(t, "hy4free", offer["free_model"])
	require.Equal(t, "hy4std", offer["paid_model"])
	require.Equal(t, "Hy4", offer["display_name"])

	code, body = call(http.MethodPost, "dismiss")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, body["dismissed"])
	_, body = call(http.MethodGet, "")
	require.Equal(t, false, body["pending"])
	_, body = call(http.MethodPost, "dismiss")
	require.Equal(t, false, body["dismissed"], "a second dismiss drops nothing")

	// The switch: the choice is recorded and the turn is resent, which is what
	// the page sees as a new run on the same session.
	refuse()
	code, body = call(http.MethodPost, "use")
	require.Equal(t, http.StatusOK, code, "%v", body)
	require.Equal(t, true, body["used"])
	require.Equal(t, 1, stub.calls)
	require.Equal(t, "hy4free", stub.free)
	require.True(t, stub.reset.Equal(reset), "the recorded window is the offer's: %v", stub.reset)

	// The resend runs off this goroutine — the gateway starts a detached turn and
	// answers the page without joining it — and this fixture's executor refuses
	// every turn, so the choice lands on the table again: the switch does not
	// swallow the second offer. The page's own answer is the only visible
	// ordering (the turn is recorded before the refusal ends it, and the offer is
	// filed after that), so wait for that answer rather than for the turn to start.
	require.Eventually(t, func() bool {
		_, answer := call(http.MethodGet, "")
		return answer["pending"] == true
	}, 5*time.Second, 10*time.Millisecond, "the resent turn's refusal put no offer back on the table")
	_, body = call(http.MethodGet, "")
	require.Equal(t, true, body["pending"])
	offer, ok = body["offer"].(map[string]any)
	require.True(t, ok, "the second offer travels with the answer: %v", body)
	require.Equal(t, "hy4free", offer["free_model"])
	require.Equal(t, turn.AutoContinuePrompt, g.executor.last().UserText, "the resent turn never ran")

	_, _ = call(http.MethodPost, "dismiss")
	// Nothing left on the table: the answer says so rather than pretending.
	code, _ = call(http.MethodPost, "use")
	require.Equal(t, http.StatusConflict, code)

	req := httptest.NewRequest(http.MethodGet, "/api/paid-tier-offer?session_id=someone-else", nil)
	rec := httptest.NewRecorder()
	g.server.handlePaidTierOffer(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code, "another agent's session is not this page's to answer")
}

// suggestionBackoffStub lets the REST face's accept be seen reaching the engine:
// Accept clears the install-wide unused-offer streak, Dismiss leaves it standing.
type suggestionBackoffStub struct {
	mu     sync.Mutex
	streak int
}

func (s *suggestionBackoffStub) Streak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streak
}
func (s *suggestionBackoffStub) SetStreak(v int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streak = v
}
func (s *suggestionBackoffStub) FirstStart() time.Time { return time.Time{} }

func TestPromptSuggestionRESTAcceptsAndDismisses(t *testing.T) {
	g := newAutoContinueGateway(t)
	backoff := &suggestionBackoffStub{streak: 20}
	g.server.Core.SetPromptSuggestions(turn.PromptSuggestionConfig{
		Generate: func(_ context.Context, _, _ string) (string, error) { return "run the tests", nil },
		Enabled:  true,
		Surfaces: []turn.Surface{turn.SurfaceWebChat},
		Backoff:  backoff,
	})
	call := func(method, target string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		g.server.handlePromptSuggestion(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	// Accept reaches the engine: the install-wide unused-offer streak clears at
	// once, the way the terminal's Tab does (CC clears the backoff at accept time).
	code, body := call(http.MethodPost, "/api/prompt-suggestion?session_id=session-ws&action=accept")
	require.Equal(t, http.StatusOK, code, "%v", body)
	require.Equal(t, true, body["accepted"])
	require.Equal(t, "session-ws", body["session_id"])
	require.Equal(t, 0, backoff.Streak(), "accept clears the unused-offer backoff")

	// Dismiss is a different answer: it hides the ghost but is not an ignore, so
	// the streak standing is left untouched.
	backoff.SetStreak(20)
	code, body = call(http.MethodPost, "/api/prompt-suggestion?session_id=session-ws&action=dismiss")
	require.Equal(t, http.StatusOK, code, "%v", body)
	require.Equal(t, true, body["dismissed"])
	require.Equal(t, 20, backoff.Streak(), "dismiss is not an ignore: the streak stands")

	// The face validates its inputs before touching the engine.
	code, _ = call(http.MethodPost, "/api/prompt-suggestion?session_id=session-ws&action=bogus")
	require.Equal(t, http.StatusBadRequest, code)
	code, _ = call(http.MethodPost, "/api/prompt-suggestion?action=accept")
	require.Equal(t, http.StatusBadRequest, code, "a message without its session is refused")
	code, _ = call(http.MethodGet, "/api/prompt-suggestion?session_id=session-ws&action=accept")
	require.Equal(t, http.StatusMethodNotAllowed, code, "the ghost is push-only: there is no GET")
	code, _ = call(http.MethodPost, "/api/prompt-suggestion?session_id=someone-else&action=accept")
	require.Equal(t, http.StatusNotFound, code, "another agent's session is not this page's to answer")

	// A gateway with no engine still answers the face rather than panicking.
	bare := &Server{Sessions: g.sessions}
	req := httptest.NewRequest(http.MethodPost, "/api/prompt-suggestion?session_id=session-ws&action=accept", nil)
	rec := httptest.NewRecorder()
	bare.handlePromptSuggestion(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, false, body["accepted"])
	require.Equal(t, false, body["dismissed"])
}

func TestPaidTierSocketOpsAckTheChoice(t *testing.T) {
	g := newAutoContinueGateway(t)
	reset := time.Now().Add(time.Hour).Round(time.Second)
	g.executor.err = paidTierRefusal(reset)
	_, _ = g.server.Core.Submit(context.Background(), turn.TurnRequest{
		SessionID: "session-ws", Origin: turn.Origin{Surface: turn.SurfaceWebChat},
	}, nil)

	// A message without the session it acts on is refused before anything else.
	missing := wsClientMsg{Op: wsOpUsePaidTier, RequestID: "r1"}
	require.Error(t, validateWSClientMessage(missing))

	reply := g.server.handlePaidTierMessage(context.Background(), wsClientMsg{Op: wsOpDismissPaidTier, RequestID: "r2", SessionID: "session-ws"})
	require.Equal(t, wsOpPaidTierAck, reply.Op)
	require.Equal(t, "r2", reply.RequestID)
	require.Empty(t, reply.Error)
	require.False(t, g.server.Core.DismissPaidTierOffer("session-ws"), "the socket op dismissed the offer")

	// Dismissing again is not an error the page must show as a crash, but the ack
	// says nothing was there.
	reply = g.server.handlePaidTierMessage(context.Background(), wsClientMsg{Op: wsOpDismissPaidTier, RequestID: "r3", SessionID: "session-ws"})
	require.Equal(t, wsOpPaidTierAck, reply.Op)
	require.NotEmpty(t, reply.Error)

	// An unknown session is not this page's to answer.
	reply = g.server.handlePaidTierMessage(context.Background(), wsClientMsg{Op: wsOpUsePaidTier, RequestID: "r4", SessionID: "someone-else"})
	require.Equal(t, wsOpPaidTierAck, reply.Op)
	require.Equal(t, "unknown session", reply.Error)
}

// A subagent's report delivered into a running turn rides the in-process
// agent-message element (pkg/process's subagentReportEnvelope): the delivery
// carries the roster key and the report's words, while Text stays the element
// the model reads.
func TestRunQueueDeliveredAgentMessageCarriesTheLetterBody(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-agent-message"
	q := trackedQueue(t, s, runID)
	letter := `<agent-message from="subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f">` +
		"\nYour subagent finished successfully.\n\nIts final report:\n\nprobe report\n</agent-message>"
	require.True(t, q.Steer(run.Input{Text: letter, Origin: state.MessageOriginPeer}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var p event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &p))
		delivered = append(delivered, p)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, state.MessageOriginPeer, delivered[0].Origin)
	require.Equal(t, "subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f", delivered[0].FromName)
	// The queue keeps a peer letter's newlines (plan 397), so the body is the
	// report as written; what matters is that its words — not the element they
	// travelled in — are the body.
	require.Equal(t, "Your subagent finished successfully.\n\nIts final report:\n\nprobe report", delivered[0].PeerBody)
	require.NotContains(t, delivered[0].PeerBody, "<agent-message")
	require.Contains(t, delivered[0].Text, "<agent-message", "the model's own copy is the element it read")
}

// A queued interjection previews by its words: the display copy is unwrapped,
// while the queue keeps the element it will hand the model.
func TestPendingInputPreviewUnwrapsAgentMessage(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-pending-agent-message"
	q := trackedQueue(t, s, runID)
	letter := `<agent-message from="subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f">` +
		"\nplease **review** line 12\n</agent-message>"
	require.True(t, q.Steer(run.Input{Text: letter, Origin: state.MessageOriginPeer}))
	require.True(t, q.FollowUp(run.Input{Text: "a message the person typed"}))

	steps := pendingInputSteps(t, s, runID)
	require.NotEmpty(t, steps)
	last := steps[len(steps)-1]
	require.Equal(t, []string{"please **review** line 12"}, last.PendingSteers)
	require.Equal(t, []string{"a message the person typed"}, last.QueuedMessages)
	require.Contains(t, q.Preview().Steers[0], "<agent-message",
		"the queue still holds what the model reads")
}

// registerProbeSkillCommand registers the skill command the gateway tests type,
// in the shape a real skill registers with: the request rides inline and the
// handler only answers what the command expands into.
func registerProbeSkillCommand(t *testing.T) {
	t.Helper()
	registerProbeSkillCommands(t, "probe-skill")
}

func registerProbeSkillCommands(t *testing.T, names ...string) {
	t.Helper()
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	commands := make([]turn.DynamicCommand, 0, len(names))
	for _, name := range names {
		skillName := name
		commands = append(commands, turn.DynamicCommand{
			Command: turn.Command{
				Name: skillName, Description: "probe", Category: turn.SkillCategory,
				AllowedSurfaces:    []turn.Surface{turn.SurfaceTUI, turn.SurfaceWebChat},
				SupportsInlineArgs: true, ArgumentHint: "[request]", Visibility: turn.VisibilityPublic,
			},
			SkillPath: "/skills/" + skillName + "/SKILL.md",
			Handler: func(_ turn.Context, _ string, toks []string) turn.Result {
				request := ""
				if len(toks) > 1 {
					request = strings.TrimSpace(strings.Join(toks[1:], " "))
				}
				return turn.Result{
					Handled: true, ShouldContinueRun: true, ContinueInput: "use " + skillName + ": " + request,
					SkillName: skillName, SkillPath: "/skills/" + skillName + "/SKILL.md",
				}
			},
		})
	}
	require.NoError(t, turn.ReplaceDynamicSource("gw-run-input-test", commands))
}

// A skill command typed into the web conversation while its run is live steers
// with the skill selected — the same rule the terminal follows in either view:
// the model reads the prompt the command expanded into, while the line as typed
// is what the queue previews and the transcript draws.
func TestRunInputSteersASkillCommandWithItsSelection(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-skill-steer"
	q := trackedQueue(t, s, runID)
	registerProbeSkillCommand(t)

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"/probe-skill go"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp struct {
		Accepted bool `json:"accepted"`
		Preview  struct {
			PendingSteers []string `json:"pending_steers"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.True(t, resp.Accepted)
	require.Equal(t, []string{"/probe-skill go"}, resp.Preview.PendingSteers)

	entries := q.Runtime().Snapshot()
	require.Len(t, entries, 1)
	require.Equal(t, "probe-skill", entries[0].SkillName)
	require.Equal(t, "/skills/probe-skill/SKILL.md", entries[0].SkillPath)
	require.Equal(t, "/probe-skill go", entries[0].Display)
	require.Len(t, entries[0].Parts, 1)
	require.Equal(t, "use probe-skill: go", entries[0].Parts[0].Text,
		"the model reads what the command expanded into")
}

// A built-in command and a plain line steer as they always did: nothing here
// executes a built-in or rewrites an ordinary message.
func TestRunInputLeavesBuiltinAndPlainLinesAlone(t *testing.T) {
	s := newRunInputTestServer(t)
	registerProbeSkillCommand(t)
	cases := []struct{ name, message string }{
		{name: "built-in", message: "/model"},
		{name: "plain", message: "plain text"},
	}
	for _, tc := range cases {
		runID := "run-" + tc.name
		q := trackedQueue(t, s, runID)
		body, err := json.Marshal(map[string]string{"message": tc.message})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(string(body)))
		req.SetPathValue("id", runID)
		rr := httptest.NewRecorder()
		s.handleRunInput(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		entries := q.Runtime().Snapshot()
		require.Len(t, entries, 1, tc.name)
		require.Empty(t, entries[0].SkillName, tc.name)
		require.Empty(t, entries[0].SkillPath, tc.name)
		require.Empty(t, entries[0].Skills, tc.name)
		require.Len(t, entries[0].Parts, 1, tc.name)
		require.Equal(t, tc.message, entries[0].Parts[0].Text, tc.name)
	}
}

func skillSelectionNames(skills []run.SkillSelection) []string {
	names := make([]string, 0, len(skills))
	for _, sel := range skills {
		names = append(names, sel.Name)
	}
	return names
}

func TestRunInputSteersInlineSkillReferencesAlongsidePlainText(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-inline-skills"
	q := trackedQueue(t, s, runID)
	registerProbeSkillCommands(t, "probe-skill", "probe-two")

	const message = "请用 /probe-skill 和 /probe-two 处理"
	body, err := json.Marshal(map[string]string{"message": message})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(string(body)))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	entries := q.Runtime().Snapshot()
	require.Len(t, entries, 1)
	require.Equal(t, []string{"probe-skill", "probe-two"}, skillSelectionNames(entries[0].Skills))
	require.Len(t, entries[0].Parts, 1)
	require.Equal(t, message, entries[0].Parts[0].Text)
}

func TestRunInputSteersLeadingSkillWithInlineReferences(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-leading-inline-skills"
	q := trackedQueue(t, s, runID)
	registerProbeSkillCommands(t, "probe-skill", "probe-two")

	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+runID+"/input", strings.NewReader(`{"message":"/probe-skill 请 /probe-two 一起"}`))
	req.SetPathValue("id", runID)
	rr := httptest.NewRecorder()
	s.handleRunInput(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	entries := q.Runtime().Snapshot()
	require.Len(t, entries, 1)
	require.Equal(t, "probe-skill", entries[0].SkillName)
	require.Equal(t, []string{"probe-skill", "probe-two"}, skillSelectionNames(entries[0].Skills))
	require.Len(t, entries[0].Parts, 1)
	require.Equal(t, "use probe-skill: 请 /probe-two 一起", entries[0].Parts[0].Text)
}

func TestSkillCommandPromptSetsSkillsOnInput(t *testing.T) {
	s := newRunInputTestServer(t)
	registerProbeSkillCommands(t, "probe-skill", "probe-two")
	in := run.Input{Text: "/probe-skill 顺带 /probe-two"}
	prompt := s.skillCommandPrompt(&in)
	require.Equal(t, "use probe-skill: 顺带 /probe-two", prompt)
	require.Equal(t, []string{"probe-skill", "probe-two"}, skillSelectionNames(in.Skills))

	builtin := run.Input{Text: "/model", Skills: []run.SkillSelection{{Name: "keep", Path: "/keep"}}}
	require.Empty(t, s.skillCommandPrompt(&builtin))
	require.Equal(t, []run.SkillSelection{{Name: "keep", Path: "/keep"}}, builtin.Skills)
}

func TestSubagentInputSteersInlineAndLeadingMultiSkills(t *testing.T) {
	s, ws := newSubagentViewTestServer(t)
	seedSubagentRecord(t, ws, "sid", "agent-1")
	release := holdSubagentRunning(t, s)
	defer func() {
		close(release)
		require.Eventually(t, func() bool {
			return !run.SubagentRunning(s.Runner, "sid", "agent-1")
		}, 5*time.Second, 20*time.Millisecond)
	}()
	registerProbeSkillCommands(t, "probe-skill", "probe-two")

	send := func(message string) run.Input {
		t.Helper()
		body, err := json.Marshal(map[string]string{"message": message})
		require.NoError(t, err)
		req := subagentViewRequest(http.MethodPost, "sid", "agent-1", string(body))
		w := httptest.NewRecorder()
		s.handleSubagentInput(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		steer, ok := run.RecallSubagentInput(s.Runner, "sid", "agent-1")
		require.True(t, ok, "the queued steer must be there to recall")
		return steer
	}

	inline := send("请用 /probe-skill 再 /probe-two")
	require.Equal(t, []string{"probe-skill", "probe-two"}, skillSelectionNames(inline.Skills))
	require.Len(t, inline.Parts, 1)
	require.Equal(t, "请用 /probe-skill 再 /probe-two", inline.Parts[0].Text)

	leading := send("/probe-skill 请 /probe-two")
	require.Equal(t, "probe-skill", leading.SkillName)
	require.Equal(t, []string{"probe-skill", "probe-two"}, skillSelectionNames(leading.Skills))
	require.Len(t, leading.Parts, 1)
	require.Equal(t, "use probe-skill: 请 /probe-two", leading.Parts[0].Text)
}

func TestIdleWebSocketStartRunCarriesInlineSkillReferences(t *testing.T) {
	g := newAutoContinueGateway(t)
	registerProbeSkillCommands(t, "probe-skill", "probe-two")
	conn, _ := g.bind(t)

	msg := wsClientMsg{Op: "start_run", RequestID: "req-inline-skills", SessionID: "session-ws"}
	msg.Message.Content = "请用 /probe-skill 和 /probe-two 处理"
	require.NoError(t, conn.WriteJSON(msg))
	require.Eventually(t, func() bool { return g.executor.count() >= 1 }, 5*time.Second, 20*time.Millisecond)
	last := g.executor.last()
	var names []string
	for _, sel := range last.Skills {
		names = append(names, sel.Name)
	}
	require.Equal(t, []string{"probe-skill", "probe-two"}, names)
	require.Equal(t, "请用 /probe-skill 和 /probe-two 处理", last.UserText)
}

// A delivered steer reaches the page as the line the person typed, its line
// breaks kept: the queue's own text is only a whitespace-collapsed preview.
func TestWatchRunQueuePublishesDeliveredSteerAsWritten(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-typed"
	q := trackedQueue(t, s, runID)
	require.True(t, q.Steer(run.Input{Text: "a b", Display: "a\nb"}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var payload event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &payload))
		delivered = append(delivered, payload)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, "a\nb", delivered[0].Text)
}

// What a queued message hands back — a released follow-up for the client to
// resend, a recall for the composer — is the line as written, so a multi-line
// message keeps its breaks across the round trip.
func TestReleasedAndRecalledInputsKeepTheTypedLine(t *testing.T) {
	in := run.Input{Text: "a b", Display: "a\nb"}
	require.Equal(t, "a\nb", releasedInput(in).Text)
	reply := queuedInputReply(in, true, turn.PendingInputPreview{})
	require.Equal(t, "a\nb", reply["message"])
	require.Equal(t, "a b", queuedInputReply(run.Input{Text: "a b"}, true, turn.PendingInputPreview{})["message"],
		"a message with no line of its own falls back to its text")
}

// ---- plan 420: delivery notes and forwarded notices as a person reads them ----

// settleTurnExecutor ends a detached turn at once. These cases assert what the
// gateway stored for the turn before it ran — its row and its origin — not what
// a model said, so no provider is involved.
type settleTurnExecutor struct{}

func (settleTurnExecutor) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	if started != nil {
		started(req.ExistingRunID)
	}
	return &agent.Result{}, nil
}

// detachedPeerServer is a server a peer wake can run on: a real session store,
// the run store and a turn service whose executor finishes immediately.
func detachedPeerServer(t *testing.T) *Server {
	t.Helper()
	s := cronTestServer(t)
	s.Sessions = state.NewSessionStore(s.Env.SQL, "main")
	s.Actions = &state.ActionService{DB: s.Env.SQL}
	s.Core = turn.New(turn.WithSessionStore(s.Sessions), turn.WithRunExecutor(settleTurnExecutor{}))
	return s
}

// awaitStoredUserOrigin waits for the turn's own row. A detached turn writes it
// on its own goroutine, so nothing here may assert synchronously.
func awaitStoredUserOrigin(t *testing.T, sessions *state.SessionStore, sid string) string {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for {
		rows, err := sessions.ListAllMessages(ctx, sid, 0)
		require.NoError(t, err)
		for _, row := range rows {
			if row.Role == "user" {
				return state.MessageOrigin(row.PartsJSON)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the turn never stored its row")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

const planDeliveryNote = "<system-reminder>\nPeer message delivery update:\n" +
	"- to proj-eb: held by the receiving session; it has not seen your message yet.\n" +
	"</system-reminder>"

// A delivery note a finished run released from its queue is not a letter from
// anyone: it runs as the note it is, and the row it leaves says so, so a page
// replaying the conversation draws the receipt list rather than the
// system-reminder wrapper the model read (plan 420).
func TestStartReleasedPeerTurnsKeepsNoteOrigin(t *testing.T) {
	ctx := context.Background()
	s := detachedPeerServer(t)
	const sid = "peer-released-note"
	require.NoError(t, s.Sessions.Ensure(ctx, sid, sid))

	s.startReleasedPeerTurns(ctx, sid, []run.Input{{Text: planDeliveryNote, Origin: state.MessageOriginPeerStatus}})
	require.Equal(t, state.MessageOriginPeerStatus, awaitStoredUserOrigin(t, s.Sessions, sid),
		"a released delivery note stored as a letter replays as one")

	// The letter in the same lane still runs as a letter.
	const letterSID = "peer-released-letter"
	require.NoError(t, s.Sessions.Ensure(ctx, letterSID, letterSID))
	s.startReleasedPeerTurns(ctx, letterSID, []run.Input{{Text: peerLetterForTest("builder", "please review a.go"), Origin: state.MessageOriginPeer}})
	require.Equal(t, state.MessageOriginPeer, awaitStoredUserOrigin(t, s.Sessions, letterSID))
}

// The same is true of the other door a peer prompt enters by: the wake that
// starts a conversation's turn while it is idle.
func TestPeerWakeKeepsTheNoteOrigin(t *testing.T) {
	s := detachedPeerServer(t)
	const sid = "peer-wake-note"
	require.NoError(t, s.Sessions.Ensure(context.Background(), sid, sid))

	require.NoError(t, s.wakePeerTurn(context.Background(), process.PeerPrompt{
		SessionID: sid, Text: planDeliveryNote, Origin: state.MessageOriginPeerStatus,
	}, turn.SurfaceWebChat))
	require.Equal(t, state.MessageOriginPeerStatus, awaitStoredUserOrigin(t, s.Sessions, sid),
		"a woken delivery note stored as a letter replays as one")

	const letterSID = "peer-wake-letter"
	require.NoError(t, s.Sessions.Ensure(context.Background(), letterSID, letterSID))
	require.NoError(t, s.wakePeerTurn(context.Background(), process.PeerPrompt{
		SessionID: letterSID, Text: peerLetterForTest("builder", "please review a.go"), Origin: state.MessageOriginPeer,
	}, turn.SurfaceWebChat))
	require.Equal(t, state.MessageOriginPeer, awaitStoredUserOrigin(t, s.Sessions, letterSID))
}

// peerLetterForTest is a real envelope, built by the protocol: a hand-written
// one is not what a receiver parses.
func peerLetterForTest(name, body string) string {
	return peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: name, Body: body})
}

// A queued delivery note and a queued forwarded-message notice are transport
// text: the page's queue shows what they say in one line each, never the
// system-reminder wrapper (plan 420). A letter still shows its sender's words —
// including a letter whose own text quotes a note — and anything else is shown
// as it arrived.
func TestPeerQueuedLinesShowsDeliveryNotePlain(t *testing.T) {
	forwarded := "<system-reminder>\nA peer message addressed to your subagent builder arrived after that subagent finished, " +
		"so it is delivered to you. Decide whether to continue the subagent with subagent_continue or to answer the sender yourself.\n" +
		"</system-reminder>"
	letter := peerLetterForTest("builder", "please **review** line 12")
	quoted := peerLetterForTest("builder", planDeliveryNote)
	typed := "please reword:\n- to builder: nothing delivered"

	got := peerQueuedLines([]string{planDeliveryNote, forwarded, letter, quoted, typed})
	want := []string{
		"Delivery update: proj-eb (Waiting for release)",
		"Message for builder forwarded to you",
		"please **review** line 12",
		// The envelope is read first, deliberately: a letter that quotes a
		// note is still the sender's letter.
		planDeliveryNote,
		typed,
	}
	require.Equal(t, want, got)
	for _, line := range got[:2] {
		require.NotContains(t, line, "system-reminder")
		require.NotContains(t, line, "Peer message delivery update:")
	}
	require.Nil(t, peerQueuedLines(nil))
}

// A delivery note handed to a running turn carries its rows, so the page draws
// the same card live that a reload reads from the transcript, instead of an
// empty card until the page is reloaded (plan 420). A letter still carries its
// sender and body, and the forwarded notice carries its sentence.
func TestWatchRunQueuePublishesDeliveryNoteReceipts(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-note"
	q := trackedQueue(t, s, runID)
	require.True(t, q.Steer(run.Input{Text: planDeliveryNote, Origin: state.MessageOriginPeerStatus}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var p event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &p))
		delivered = append(delivered, p)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, state.MessageOriginPeerStatus, delivered[0].Origin)
	require.Len(t, delivered[0].PeerReceipts, 1)
	require.Equal(t, "proj-eb", delivered[0].PeerReceipts[0].Name)
	require.Equal(t, "held", delivered[0].PeerReceipts[0].Status)
	require.NotEmpty(t, delivered[0].PeerReceipts[0].Mark, "the identity block is the engine's derivation")
	require.Empty(t, delivered[0].PeerBody, "a note is not a letter")
}

// A forwarded notice handed to a running turn carries the sentence a person
// reads, so the page never falls back to the wrapper in Text (plan 420).
func TestWatchRunQueuePublishesForwardedNoticeBody(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-forwarded"
	q := trackedQueue(t, s, runID)
	forwarded := "<system-reminder>\nA peer message addressed to your subagent builder arrived after that subagent finished, " +
		"so it is delivered to you. Decide whether to continue the subagent with subagent_continue or to answer the sender yourself.\n" +
		"</system-reminder>"
	require.True(t, q.Steer(run.Input{Text: forwarded, Origin: state.MessageOriginPeer}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var p event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &p))
		delivered = append(delivered, p)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, "A peer message for builder arrived after that subagent finished; it was delivered to you.", delivered[0].PeerBody)
	require.NotContains(t, delivered[0].PeerBody, "system-reminder")
	require.Empty(t, delivered[0].FromName, "the notice names no sender; the letter that follows says who wrote")
}

// A subagent's queue preview is a display copy too: a peer letter waiting for
// it is the sender's words, so the page does not paint the envelope the model
// will read (plan 420). The letter is steered exactly the way the peer
// pipeline steers one.
func TestSubagentInputPreviewUnwrapsPeerLetter(t *testing.T) {
	s, ws := newSubagentViewTestServer(t)
	seedSubagentRecord(t, ws, "sid", "agent-1")
	release := holdSubagentRunning(t, s)

	envelope := peerLetterForTest("builder", "please **review** line 12")
	got, err := run.SteerLiveSubagent(s.Runner, "sid", "agent-1", run.Input{
		Text: envelope, Parts: []llm.ContentPart{llm.Text(envelope)}, Origin: state.MessageOriginPeer,
	})
	require.NoError(t, err)
	require.Equal(t, run.SubagentDeliverySteered, got)

	preview := subagentInputPreview(s.Runner, "sid", "agent-1")
	require.Equal(t, []string{"please **review** line 12"}, preview.PendingSteers)

	close(release)
	require.Eventually(t, func() bool {
		return !run.SubagentRunning(s.Runner, "sid", "agent-1")
	}, 5*time.Second, 20*time.Millisecond, "the held execution never ended")
}

// A background process's exit note waking an idle conversation runs as a turn
// of its own and announces the exit it woke for (plan 518): the row's origin is
// the process's, and the page watching the run it did not start draws the same
// card a reload reads from the transcript.
func TestProcessExitWakeStoresTheOriginAndAnnouncesTheExit(t *testing.T) {
	s := detachedPeerServer(t)
	const sid = "process-exit-wake"
	require.NoError(t, s.Sessions.Ensure(context.Background(), sid, sid))
	note := process.ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 7, PID: 42, Command: "sh -c 'sleep 1; echo done'", SessionID: sid,
		LogPath: filepath.Join(t.TempDir(), "7.log"), ExitCode: 0,
	})
	require.NoError(t, s.wakePeerTurn(context.Background(), process.PeerPrompt{
		SessionID: sid, Text: note, Origin: state.MessageOriginProcess, MsgID: "process-exit:7",
	}, turn.SurfaceWebChat))
	require.Equal(t, state.MessageOriginProcess, awaitStoredUserOrigin(t, s.Sessions, sid))

	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	var fired event.ProcessExitFiredPayload
	found := false
	for !found {
		runs, err := s.RunRT.ListRunsBySession(ctx, sid, 10)
		require.NoError(t, err)
		for _, rr := range runs {
			events, err := s.RunRT.ListRunEvents(ctx, rr.ID, 100)
			require.NoError(t, err)
			for _, evt := range events {
				if evt.Type != event.RunEventProcessExitFired {
					continue
				}
				require.NoError(t, json.Unmarshal(evt.Payload, &fired))
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the process exit wake published no process_exit_fired event")
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.Contains(t, fired.ProcessExitBody, "`sh -c 'sleep 1; echo done'`")
	require.Contains(t, fired.ProcessExitBody, "0 — exited cleanly")
	require.False(t, fired.ProcessExitFailed)
	require.Equal(t, 0, fired.ProcessExitCode)
	require.NotContains(t, fired.ProcessExitBody, "system-reminder")
}

// A process exit note steered into a running turn carries the card's fields on
// input_delivered, so the live page draws the card a reloaded one draws from
// the transcript (plan 518).
func TestWatchRunQueuePublishesProcessExitCard(t *testing.T) {
	s := newRunInputTestServer(t)
	runID := "run-delivered-process-exit"
	q := trackedQueue(t, s, runID)
	note := process.ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 9, PID: 43, Command: "make test", SessionID: "sid",
		LogPath: filepath.Join(t.TempDir(), "9.log"), ExitCode: 2,
	})
	require.True(t, q.Steer(run.Input{Text: note, Origin: state.MessageOriginProcess}))

	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	require.NotNil(t, delivery)
	require.True(t, delivery.Commit())

	events, err := s.RunRT.ListRunEvents(context.Background(), runID, 100)
	require.NoError(t, err)
	var delivered []event.InputDeliveredPayload
	for _, evt := range events {
		if evt.Type != event.RunEventInputDelivered {
			continue
		}
		var p event.InputDeliveredPayload
		require.NoError(t, json.Unmarshal(evt.Payload, &p))
		delivered = append(delivered, p)
	}
	require.Len(t, delivered, 1)
	require.Equal(t, state.MessageOriginProcess, delivered[0].Origin)
	require.True(t, delivered[0].ProcessExitFailed)
	require.Equal(t, 2, delivered[0].ProcessExitCode)
	require.Contains(t, delivered[0].ProcessExitBody, "`make test`")
	require.NotContains(t, delivered[0].ProcessExitBody, "system-reminder")
	require.Contains(t, delivered[0].Text, "Background process 9 exited", "the model's own copy is the note it read")
}

type gatewayRunWriteLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *gatewayRunWriteLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *gatewayRunWriteLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *gatewayRunWriteLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureGatewayRunWriteLogs(t *testing.T) *gatewayRunWriteLogBuffer {
	t.Helper()
	buf := &gatewayRunWriteLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestFinishRunLogsStatusWriteFailure(t *testing.T) {
	ctx := context.Background()
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	_, err = s.RunRT.DB.ExecContext(ctx, "CREATE TRIGGER trg_plan479_gw_finish BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected gateway finish status failure'); END")
	require.NoError(t, err)
	if err := s.RunRT.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected gateway finish status failure") {
		t.Fatalf("positive control: trigger did not reject SetStatus, got %v", err)
	}
	gotBefore, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, gotBefore.Status)
	require.True(t, s.runController().Track(rr.ID, "sid", func() {}))

	logs := captureGatewayRunWriteLogs(t)
	logs.Reset()
	s.finishRun(ctx, "sid", rr.ID, state.RunStatusDone)

	_, tracked := s.runController().Get(rr.ID)
	require.False(t, tracked, "finishRun must still release and finish the run after a failed SetStatus")
	gotAfter, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, gotAfter.Status, "injected failure must have blocked the status UPDATE")
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "session_id=sid") || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected gateway finish status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("finishRun swallowed SetStatus error without error log (want one set run status line):\n%s", out)
	}
}

func TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	logs := captureGatewayRunWriteLogs(t)
	logs.Reset()

	s.finishRun(ctx, "sid", rr.ID, state.RunStatusDone)
	got, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusDone, got.Status)
	if out := logs.String(); out != "" {
		t.Fatalf("successful finishRun SetStatus logged an error:\n%s", out)
	}

	rr2, err := s.RunRT.CreateRun(ctx, "sid", "second turn")
	require.NoError(t, err)
	require.NoError(t, s.RunRT.SetStatus(ctx, rr2.ID, state.RunStatusDone))
	logs.Reset()
	s.finishRun(ctx, "sid", rr2.ID, state.RunStatusCancelled)
	got2, err := s.RunRT.GetRun(ctx, rr2.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusDone, got2.Status, "run ends once: 0-row refusal leaves terminal status alone")
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal 0-row SetStatus refusal must not log an error:\n%s", out)
	}
}

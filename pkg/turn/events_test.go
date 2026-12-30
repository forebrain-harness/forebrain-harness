package turn

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

// One completed tool step that changed a file produces both rows the surfaces
// record for it: the step's own event, and the turn-diff companion the diff
// card is drawn from. The companion's id is the step's with a "-diff" suffix,
// so a re-observed step writes neither row twice.
func TestCanonicalEventsFromStepCarriesTheTurnDiffCompanion(t *testing.T) {
	events := CanonicalEventsFromStep(context.Background(), "s1", "r1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-1",
		ToolName: "write_file",
		Output: map[string]any{
			"status": "ok",
			"turn_diff": map[string]any{
				"path":         "a.go",
				"added":        2,
				"deleted":      1,
				"unified_diff": "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	})
	require.Len(t, events, 2)
	require.Equal(t, event.RunEventToolCompleted, events[0].Type)
	require.NotEmpty(t, events[0].ID)
	require.Equal(t, events[0].ID+"-diff", events[1].ID, "the companion keeps the step event's identity")
	require.Equal(t, event.DiffEventTurnUpdated, events[1].Type)
	require.Equal(t, "r1", events[1].RunID)
	require.Equal(t, "s1", events[1].SessionID)
	var diff event.TurnDiffUpdatedPayload
	require.NoError(t, json.Unmarshal(events[1].Payload, &diff))
	require.Len(t, diff.Files, 1)
	require.Equal(t, "a.go", diff.Files[0].Path)
	require.NotEmpty(t, diff.Files[0].Hunks)
}

// A step whose output carries no turn diff produces only its own event; there
// is no companion to record.
func TestCanonicalEventsFromStepHasNoCompanionWithoutATurnDiff(t *testing.T) {
	events := CanonicalEventsFromStep(context.Background(), "s1", "r1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-1",
		ToolName: "read_file",
		Output:   map[string]any{"content": "done"},
	})
	require.Len(t, events, 1)
	require.Equal(t, event.RunEventToolCompleted, events[0].Type)
}

// A step the surfaces never show produces no events at all.
func TestCanonicalEventsFromStepSkipsAHiddenStep(t *testing.T) {
	events := CanonicalEventsFromStep(context.Background(), "s1", "r1", "tui", tool.StepEvent{
		Kind:       event.RunEventToolCompleted,
		StepID:     "call-1",
		ToolName:   "read_file",
		SuppressUI: true,
	})
	require.Empty(t, events)
}

func TestExtractTurnDiffPayloadIncludesStatsAndHunks(t *testing.T) {
	payload, ok := ExtractTurnDiffPayload(map[string]any{
		"kind":      event.RunEventToolCompleted,
		"step_id":   "write_file-1",
		"tool_name": "write_file",
		"output": map[string]any{
			"status": "ok",
			"turn_diff": map[string]any{
				"path":         "/tmp/demo.txt",
				"added":        1,
				"deleted":      1,
				"unified_diff": "--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	})
	require.True(t, ok)
	require.Len(t, payload.Files, 1)
	f := payload.Files[0]
	require.Equal(t, "/tmp/demo.txt", f.Path)
	require.Equal(t, 1, f.Added)
	require.Equal(t, 1, f.Deleted)
	require.NotEmpty(t, payload.Summary)
	require.NotEmpty(t, f.Hunks)
	var hasAdd, hasDel bool
	for _, l := range f.Hunks[0].Lines {
		switch l.Kind {
		case event.DiffLineAdd:
			hasAdd = true
		case event.DiffLineDelete:
			hasDel = true
		}
	}
	require.True(t, hasAdd && hasDel)
}

func TestExtractTurnDiffPayloadHasNoRawDiffKey(t *testing.T) {
	payload, ok := ExtractTurnDiffPayload(map[string]any{
		"output": map[string]any{
			"turn_diff": map[string]any{
				"path":         "file.go",
				"added":        2,
				"deleted":      1,
				"unified_diff": "diff --git a/file.go b/file.go\nindex a..b 100644\n--- a/file.go\n+++ b/file.go\n@@ -1,3 +1,4 @@\n ctx\n-old\n+new\n+extra\n",
			},
		},
	})
	require.True(t, ok)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	_, present := decoded["diff"]
	require.False(t, present, "raw diff string must not appear in payload")
}

func TestExtractTurnDiffPayloadRejectsPayloadWithoutTurnDiff(t *testing.T) {
	_, ok := ExtractTurnDiffPayload(map[string]any{"output": map[string]any{"status": "ok"}})
	require.False(t, ok)
}

type stubRunEventStore struct {
	run    *state.Run
	events []state.SessionEvent
}

func (s stubRunEventStore) GetRun(ctx context.Context, id string) (*state.Run, error) {
	return s.run, nil
}

func (s stubRunEventStore) ListRunEvents(ctx context.Context, runID string, limit int) ([]state.SessionEvent, error) {
	if limit <= 0 || limit >= len(s.events) {
		return append([]state.SessionEvent(nil), s.events...), nil
	}
	return append([]state.SessionEvent(nil), s.events[:limit]...), nil
}

func (s stubRunEventStore) ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]state.Run, error) {
	if s.run == nil || s.run.SessionID != sessionID {
		return nil, nil
	}
	return []state.Run{*s.run}, nil
}

// The run events API reads the durable log, not a projection of a step ledger:
// every stored row of the run reaches the wire in order, stamped with the
// current schema version the row no longer carries.
func TestListRunEventsReturnsStoredEventsInOrder(t *testing.T) {
	svc := New(WithRunEventStore(stubRunEventStore{
		run: &state.Run{ID: "r1", SessionID: "s1"},
		events: []state.SessionEvent{
			{ID: "evt-1", Sequence: 1, RunID: "r1", SessionID: "s1", Type: event.RunEventToolStarted, Payload: json.RawMessage(`{"tool_name":"Bash"}`)},
			{ID: "evt-2", Sequence: 2, RunID: "r1", SessionID: "s1", Type: event.RunEventAssistantDelta, Payload: json.RawMessage(`{"text":"hello"}`)},
			{ID: "evt-3", Sequence: 3, RunID: "r1", SessionID: "s1", Type: event.RunEventApprovalReq, Payload: json.RawMessage(`{"action_id":"a1"}`)},
		},
	}))

	events, err := svc.ListRunEvents(context.Background(), "r1", 100)
	require.NoError(t, err)
	require.Len(t, events, 3)
	require.Equal(t, event.RunEventToolStarted, events[0].Type)
	require.Equal(t, event.RunEventAssistantDelta, events[1].Type)
	require.Equal(t, event.RunEventApprovalReq, events[2].Type)
	require.Equal(t, "s1", events[0].SessionID)
	require.Equal(t, "r1", events[0].RunID)
	require.Equal(t, event.RunEventSchemaVersion, events[0].SchemaVersion)
	require.EqualValues(t, 2, events[1].Sequence)
}

// --- Abandoned-run reaping ---------------------------------------------------

// TestAbandonedRunReaperReportsEachEndingOnce seeds one expired primary run
// and one expired child run with a spawned event on record, and pins what
// ReapOnce publishes: a turn_error for the primary, a subagent_ended carrying
// the spawned event's facts plus the stamped finish, and nothing at all on a
// second pass.
func TestAbandonedRunReaperReportsEachEndingOnce(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	require.NoError(t, sessions.Ensure(ctx, "s2", "s2"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stop, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	primary, err := dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	// The abandoned subagent lives in its own conversation: a parent and its
	// children share a session, and no session holds two primary runs.
	parent, err := dead.CreateRun(ctx, "s2", "parent")
	require.NoError(t, err)
	child, err := dead.CreateSubagentRun(ctx, parent.ID, "s2", "child task")
	require.NoError(t, err)
	spawned := event.SubagentSpawnedPayload{
		AgentID: "agent-7", AgentType: "general-purpose", TaskID: "agent-7",
		WorkerSessionID: "worker-7", ParentRunID: parent.ID, ParentToolCallID: "call-9",
		TaskIndex: 2, ExecutionID: child.ID,
	}
	_, _, err = dead.AppendSessionEventOnce(ctx, state.SessionEvent{
		RunID: child.ID, SessionID: "s2", Type: event.RunEventSubagentSpawned,
		Payload: mustMarshalTurnEvent(t, spawned), CreatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	// The owner dies: its lease row goes away with it.
	stop()

	type published struct {
		sessionID, runID, eventType string
		payload                     any
	}
	var got []published
	recoveries := 0
	mapEventsByRun := func(items []published) map[string]string {
		out := map[string]string{}
		for _, p := range items {
			out[p.runID] = p.eventType
		}
		return out
	}
	reaper := AbandonedRunReaper{
		Runs: dead,
		Publish: func(ctx context.Context, sessionID, runID, eventType string, payload any) error {
			got = append(got, published{sessionID, runID, eventType, payload})
			return nil
		},
		Recover: func(context.Context) { recoveries++ },
	}
	reaper.ReapOnce(ctx)
	// The dead process left three runs: the primary in s1, and in s2 a parent
	// (itself a primary run of that conversation) and its child.
	require.Len(t, got, 3)
	require.Equal(t, recoveries, 1)

	var turnErr *event.TurnErrorPayload
	var ended *event.SubagentEndedPayload
	for _, p := range got {
		switch p.eventType {
		case event.RunEventTurnError:
			if tp, ok := p.payload.(event.TurnErrorPayload); ok {
				turnErr = &tp
			}
		case event.RunEventSubagentEnded:
			if ep, ok := p.payload.(event.SubagentEndedPayload); ok {
				ended = &ep
			}
		}
	}
	require.NotNil(t, turnErr, "the primary run's ending must be published: %+v", got)
	require.Equal(t, map[string]string{
		primary.ID: event.RunEventTurnError,
		parent.ID:  event.RunEventTurnError,
		child.ID:   event.RunEventSubagentEnded,
	}, mapEventsByRun(got))
	require.Equal(t, AbandonedRunReason, turnErr.Error)
	require.NotNil(t, turnErr.Detail)
	require.Equal(t, "run_abandoned", turnErr.Detail.Code)

	require.NotNil(t, ended, "the child run's ending must be published: %+v", got)
	require.Equal(t, spawned.AgentID, ended.AgentID)
	require.Equal(t, spawned.AgentType, ended.AgentType)
	require.Equal(t, spawned.TaskID, ended.TaskID)
	require.Equal(t, spawned.WorkerSessionID, ended.WorkerSessionID)
	require.Equal(t, spawned.ParentRunID, ended.ParentRunID)
	require.Equal(t, spawned.ParentToolCallID, ended.ParentToolCallID)
	require.Equal(t, spawned.TaskIndex, ended.TaskIndex)
	require.Equal(t, spawned.ExecutionID, ended.ExecutionID)
	require.Equal(t, "failed", ended.Status)
	require.Equal(t, AbandonedRunReason, ended.Error)
	// The finish is the dead owner's last heartbeat window, recorded on the
	// run the reap stamped — not the moment this process noticed.
	var finishedAt int64
	require.NoError(t, db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT finished_at_ms FROM fb_runs WHERE id=?`), child.ID).Scan(&finishedAt))
	require.NotZero(t, finishedAt)
	require.Equal(t, finishedAt, ended.FinishedAtMs)

	got = nil
	reaper.ReapOnce(ctx)
	require.Empty(t, got, "a reaped run is reported exactly once")
}

func mustMarshalTurnEvent(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return json.RawMessage(b)
}

// stubPlanEventStore is the engine-level counterpart of the gateway's own stub:
// it answers the run checklist lookup out of a fixed slice so the folded facts
// can be pinned without a database.
type stubPlanEventStore struct {
	events []state.SessionEvent
	err    error
}

func (s *stubPlanEventStore) ListRunEventsOfTypes(_ context.Context, runID string, types ...string) ([]state.SessionEvent, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []state.SessionEvent
	for _, evt := range s.events {
		if evt.RunID != runID {
			continue
		}
		for _, want := range types {
			if evt.Type == want {
				out = append(out, evt)
				break
			}
		}
	}
	return out, nil
}

func lastPlanEvent(t *testing.T, runID string, payload event.PlanUpdatedPayload) state.SessionEvent {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return state.SessionEvent{ID: "evt-" + runID, RunID: runID, Type: event.RunEventPlanUpdated, Payload: raw, CreatedAt: time.Now()}
}

// TestLastPlanProgressOfRun pins the engine-level lookup both surfaces close a
// run with: the last checklist update's counters, zeros for a run that has no
// checklist, and zeros (not a panic) for a nil store.
func TestLastPlanProgressOfRun(t *testing.T) {
	t.Parallel()
	store := &stubPlanEventStore{events: []state.SessionEvent{
		lastPlanEvent(t, "run-1", event.PlanUpdatedPayload{Completed: 1, Total: 3}),
		lastPlanEvent(t, "run-1", event.PlanUpdatedPayload{Completed: 2, Total: 3, Items: []event.PlanUpdateItem{
			{ID: "1", Content: "done", Status: "completed"},
			{ID: "2", Content: "short", Status: "in_progress"},
		}}),
		lastPlanEvent(t, "run-2", event.PlanUpdatedPayload{Completed: 9, Total: 9}),
	}}
	got := LastPlanProgressOfRun(context.Background(), store, "run-1")
	require.Equal(t, 2, got.Done)
	require.Equal(t, 3, got.Total)
	// A run with no checklist reports zeros, not a stale other-run value.
	require.Equal(t, event.PlanProgress{}, LastPlanProgressOfRun(context.Background(), store, "run-3"))
	// No store at all is the same silence rather than a nil dereference.
	require.Equal(t, event.PlanProgress{}, LastPlanProgressOfRun(context.Background(), nil, "run-1"))
}

// TestPlanProgressAtRunEnds pins the fold the terminal's replay closes every
// run with: the state its own last update left, an earlier run keeping the
// state it ended on, a run that updated nothing inheriting what the runs before
// it left (its live line read the same tracker state), and a subagent's
// checklist never moving the conversation's counters.
func TestPlanProgressAtRunEnds(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC()
	planEvent := func(runID string, payload event.PlanUpdatedPayload) event.RunEvent {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		return event.RunEvent{ID: "plan-" + runID, RunID: runID, Type: event.RunEventPlanUpdated, Payload: raw, CreatedAt: at}
	}
	runEvent := func(runID, typ string) event.RunEvent {
		return event.RunEvent{ID: typ + "-" + runID, RunID: runID, Type: typ, CreatedAt: at}
	}
	events := []event.RunEvent{
		planEvent("run-1", event.PlanUpdatedPayload{Completed: 1, Total: 3}),
		planEvent("run-1", event.PlanUpdatedPayload{Completed: 2, Total: 3, Items: []event.PlanUpdateItem{
			{ID: "1", Content: "done", Status: "completed"},
			{ID: "2", Content: "short", Status: "in_progress"},
		}}),
		runEvent("run-1", event.RunEventTurnCompleted),
		runEvent("run-2", event.RunEventTurnCompleted),
		planEvent("run-2", event.PlanUpdatedPayload{Completed: 9, Total: 9, AgentID: "sub-1"}),
		runEvent("run-2", event.RunEventTurnCompleted),
	}

	got := PlanProgressAtRunEnds(events)
	require.Equal(t, event.PlanProgress{Done: 2, Total: 3}, got["run-1"])
	// run-2 updated no conversation checklist of its own: it reports what its
	// live line read when it closed, not zeros and not the subagent's list.
	require.Equal(t, got["run-1"], got["run-2"])
	require.Len(t, got, 2)

	// A record with no run id stamps no run, and no events is an empty answer
	// rather than a nil map or a panic.
	require.Empty(t, PlanProgressAtRunEnds(nil))
	require.NotContains(t, PlanProgressAtRunEnds([]event.RunEvent{planEvent("", event.PlanUpdatedPayload{Completed: 1, Total: 1})}), "")
}

func TestExtractTurnDiffPayloadCoversApplyPatchFiles(t *testing.T) {
	payload, ok := ExtractTurnDiffPayload(map[string]any{
		"output": map[string]any{
			"apply_patch": true,
			"files": []any{
				map[string]any{
					"abs_path":  "/repo/b.txt",
					"operation": "add",
					"turn_diff": map[string]any{
						"path":         "/repo/b.txt",
						"added":        2,
						"deleted":      0,
						"unified_diff": "--- b:before\n+++ b:after\n@@ -1 +1,3 @@\n+x\n+y\n",
					},
				},
				map[string]any{
					"abs_path":  "/repo/a.txt",
					"operation": "update",
					"turn_diff": map[string]any{
						"path":         "/repo/a.txt",
						"added":        1,
						"deleted":      1,
						"unified_diff": "--- a:before\n+++ a:after\n@@ -1 +1 @@\n-old\n+new\n",
					},
				},
			},
		},
	})
	require.True(t, ok)
	require.Len(t, payload.Files, 2)
	require.Equal(t, "/repo/b.txt", payload.Files[0].Path)
	require.Equal(t, "added", payload.Files[0].Status)
	require.Equal(t, "/repo/a.txt", payload.Files[1].Path)
	require.Equal(t, "modified", payload.Files[1].Status)
	for _, f := range payload.Files {
		require.NotEmpty(t, f.Hunks, "each file must carry parsed hunks")
	}
	require.Equal(t, "2 files (+3/-1)", payload.Summary)
}

func TestExtractTurnDiffPayloadCoversShellEditDiff(t *testing.T) {
	payload, ok := ExtractTurnDiffPayload(map[string]any{
		"output": map[string]any{
			"shell_edit_diff": map[string]any{
				"files": []any{
					map[string]any{
						"path":         "/repo/a.txt",
						"display_path": "a.txt",
						"status":       "created",
						"added":        2,
						"deleted":      0,
						"unified_diff": "--- a:before\n+++ a:after\n@@ -1 +1,3 @@\n+x\n+y\n",
					},
					map[string]any{
						"path":    "/repo/old.txt",
						"status":  "deleted",
						"added":   0,
						"deleted": 1,
					},
				},
			},
		},
	})
	require.True(t, ok)
	require.Len(t, payload.Files, 2)
	require.Equal(t, "added", payload.Files[0].Status)
	require.Equal(t, "deleted", payload.Files[1].Status)
	require.Equal(t, "2 files (+2/-1)", payload.Summary)

	// A skipped or empty watch produces no turn-diff event.
	_, ok = ExtractTurnDiffPayload(map[string]any{
		"output": map[string]any{
			"shell_edit_diff": map[string]any{"skipped": true},
		},
	})
	require.False(t, ok)
	_, ok = ExtractTurnDiffPayload(map[string]any{
		"output": map[string]any{
			"shell_edit_diff": map[string]any{"files": []any{}},
		},
	})
	require.False(t, ok)
}

// stubArtifactLister hands RunArtifactsOf the rows the store would return.
type stubArtifactLister struct {
	rows   []state.Artifact
	runIDs []string
	err    error
}

func (s *stubArtifactLister) ListArtifactsForRun(ctx context.Context, runID string) ([]state.Artifact, error) {
	s.runIDs = append(s.runIDs, runID)
	return s.rows, s.err
}

// TestRunArtifactsOfConvertsRows pins the engine-level lookup both surfaces
// close a run with: every delivered file, field for field; and silence — not
// a panic — for a nil lister, an empty run id or a failing read.
func TestRunArtifactsOfConvertsRows(t *testing.T) {
	t.Parallel()
	row := state.Artifact{
		ID: "art-1", AgentID: "main", SessionID: "s1", RunID: "run-1", ToolCallID: "toolu-1",
		Path: "/work/proj/out/report.docx", RelPath: "out/report.docx", Name: "report.docx",
		Title: "Q3 report", Description: "The quarterly operating review",
		MIME: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		Kind: "document", Preview: "docx", Size: 1259520, MTimeNS: 1793000000_000000000,
		SHA256: "abc123", Origin: "model", CreatedAt: 1793000000,
	}
	got := RunArtifactsOf(context.Background(), &stubArtifactLister{rows: []state.Artifact{row, {ID: "art-2", SessionID: "s1", Name: "deck.pptx", Kind: "presentation"}}}, "run-1")
	require.Len(t, got.Artifacts, 2)
	first := got.Artifacts[0]
	require.Equal(t, row.ID, first.ID)
	require.Equal(t, row.SessionID, first.SessionID)
	require.Equal(t, row.RunID, first.RunID)
	require.Equal(t, row.ToolCallID, first.ToolCallID)
	require.Equal(t, row.Name, first.Name)
	require.Equal(t, row.Title, first.Title)
	require.Equal(t, row.Description, first.Description)
	require.Equal(t, row.Path, first.Path)
	require.Equal(t, row.RelPath, first.RelPath)
	require.Equal(t, row.MIME, first.MIME)
	require.Equal(t, row.Kind, first.Kind)
	require.Equal(t, row.Preview, first.Preview)
	require.Equal(t, row.Size, first.Size)
	require.Equal(t, row.SHA256, first.SHA256)
	require.Equal(t, row.Origin, first.Origin)
	require.Equal(t, row.CreatedAt, first.CreatedAt)
	// No lister and no run id are the same silence; a failing read never ends
	// the run with an error of its own.
	require.Equal(t, event.RunArtifacts{}, RunArtifactsOf(context.Background(), nil, "run-1"))
	require.Equal(t, event.RunArtifacts{}, RunArtifactsOf(context.Background(), &stubArtifactLister{rows: []state.Artifact{row}}, "  "))
	failing := &stubArtifactLister{err: context.DeadlineExceeded}
	require.Equal(t, event.RunArtifacts{}, RunArtifactsOf(context.Background(), failing, "run-1"))
}

// TestAbandonedRunReaperSettlesDeliverablesBeforeTheEnding pins the crash path:
// a process that died mid-turn never reached its turn end, so the reap settles
// that run's deliverables before it publishes the ending whose frame lists
// them — and settles nothing for a subagent, whose writes the parent's own
// run-tree settle covers.
func TestAbandonedRunReaperSettlesDeliverablesBeforeTheEnding(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	require.NoError(t, sessions.Ensure(ctx, "s2", "s2"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stop, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	primary, err := dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	parent, err := dead.CreateRun(ctx, "s2", "parent")
	require.NoError(t, err)
	child, err := dead.CreateSubagentRun(ctx, parent.ID, "s2", "child task")
	require.NoError(t, err)
	_, _, err = dead.AppendSessionEventOnce(ctx, state.SessionEvent{
		RunID: child.ID, SessionID: "s2", Type: event.RunEventSubagentSpawned,
		Payload: mustMarshalTurnEvent(t, event.SubagentSpawnedPayload{
			AgentID: "agent-7", AgentType: "general-purpose", TaskID: "agent-7",
			ParentRunID: parent.ID, ExecutionID: child.ID,
		}),
		CreatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	// The owner dies: its lease row goes away with it.
	stop()

	var mu sync.Mutex
	var order []string
	reaper := AbandonedRunReaper{
		Runs: dead,
		Settle: func(_ context.Context, _, runID string) {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, "settle:"+runID)
		},
		Publish: func(_ context.Context, _, runID, eventType string, _ any) error {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, "publish:"+runID+":"+eventType)
			return nil
		},
	}
	reaper.ReapOnce(ctx)

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, order, "publish:"+primary.ID+":"+event.RunEventTurnError, "the abandoned primary run must really be reaped: %v", order)
	require.Contains(t, order, "publish:"+parent.ID+":"+event.RunEventTurnError, "the abandoned parent run must really be reaped: %v", order)
	require.NotContains(t, order, "settle:"+child.ID, "a subagent's writes ride the parent's settle: %v", order)
	for _, runID := range []string{primary.ID, parent.ID} {
		settleAt, publishAt := -1, -1
		for i, step := range order {
			switch step {
			case "settle:" + runID:
				settleAt = i
			case "publish:" + runID + ":" + event.RunEventTurnError:
				publishAt = i
			}
		}
		require.NotEqual(t, -1, settleAt, "run %s was published without being settled: %v", runID, order)
		require.Less(t, settleAt, publishAt, "run %s was settled after its ending went out: %v", runID, order)
	}
}

// TestCollectRunDeliverablesSettlesOnlyTopLevelRuns pins the seam's guard: a
// surface settling a subagent's parked run must register nothing, because the
// parent's own turn-end settle covers those writes — and the version check is
// per conversation and path, so a child settling first would make the parent
// skip the very bytes it is supposed to deliver.
func TestCollectRunDeliverablesSettlesOnlyTopLevelRuns(t *testing.T) {
	env := newDeliverableEnv(t, state.ProjectTypeCoding)
	ctx := context.Background()
	parent, err := env.runs.CreateRun(ctx, env.session, "parent work")
	if err != nil {
		t.Fatal(err)
	}
	child, err := env.runs.CreateSubagentRun(ctx, parent.ID, env.session, "child work")
	if err != nil {
		t.Fatal(err)
	}
	written := env.write(t, "src/a.go", "package a\n")
	env.recordChange(t, child.ID, written, false)
	svc := New(
		WithSessionStore(env.sessions),
		WithRunEventStore(env.runs),
		WithBatchTasks(nil, env.sessions, nil),
	)

	svc.CollectRunDeliverables(ctx, env.session, child.ID)
	if rows := env.runArtifacts(t, child.ID); len(rows) != 0 {
		t.Fatalf("a subagent run settled %+v, want nothing", rows)
	}

	svc.CollectRunDeliverables(ctx, env.session, parent.ID)
	rows := env.runArtifacts(t, parent.ID)
	if len(rows) != 1 || rows[0].RelPath != "src/a.go" || rows[0].RunID != parent.ID {
		t.Fatalf("parent artifacts = %+v, want its subagent's write under the parent run", rows)
	}
}

// TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass pins the owner's
// 2026-11-21 choice: settling a dead process's deliverables can take up to the
// top-up's own ceiling per run, so Start hands the first pass to its loop
// instead of running it on the caller's goroutine. A process must come up even
// while another one's runs are still being settled.
func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stopLease, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	_, err = dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	stopLease()

	settling := make(chan struct{})
	release := make(chan struct{})
	reaper := AbandonedRunReaper{
		Runs: dead,
		Settle: func(context.Context, string, string) {
			close(settling)
			<-release
		},
		Publish: func(context.Context, string, string, string, any) error { return nil },
	}
	started := make(chan struct{})
	var stop func()
	go func() {
		defer close(started)
		stop = reaper.Start(ctx)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Start blocked on its first pass")
	}
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never ran in the background")
	}
	close(release)
	stop()
}

// TestAbandonedRunReaperStopInterruptsItsFirstPass 钉住 stop() 的契约：
// 它取消的是回收器自己的 loopCtx，所以首轮也必须跑在那个 ctx 上——
// 否则一次 stop() 要等一个它管不着的调用方 ctx 才能返回。
//
// 注意这里断言的不是「stop() 立刻返回」：Settle 转发到的
// CollectRunDeliverables 用 context.WithoutCancel 刻意脱离取消
// （deliverables.go 的 top-up 入口），一个被取消的 turn 已经写下的文件仍然是用户该收到的。
// 本测试的 Settle 自己尊重 ctx，所以它验的是 ReapOnce 把哪个 ctx 交了下来。
func TestAbandonedRunReaperStopInterruptsItsFirstPass(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stopLease, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	_, err = dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	stopLease()

	settling := make(chan struct{})
	var once sync.Once
	reaper := AbandonedRunReaper{
		Runs: dead,
		Settle: func(settleCtx context.Context, _, _ string) {
			once.Do(func() { close(settling) })
			// 尊重交下来的 ctx：这正是本测试要观察的那个 ctx。
			<-settleCtx.Done()
		},
		Publish: func(context.Context, string, string, string, any) error { return nil },
	}

	// Start 的调用方 ctx 永远不会被取消（Background），所以只有 loopCtx
	// 能让 Settle 返回。
	stop := reaper.Start(ctx)
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never reached Settle")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop() waited on a first pass it should have been able to interrupt")
	}
}

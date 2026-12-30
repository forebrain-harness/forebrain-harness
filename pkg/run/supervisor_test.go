package run

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// A session the database already holds a live primary run in refuses a second
// one — from any process — and the refusal reaches the caller as the sentence
// the store wrote for the person. Wrapping it in a "create run:" prefix would
// bury both the sentence and the code a surface localises it by.
func TestRunReturnsTheSessionBusyRefusalAsItIs(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	// Another live process: it holds a lease and its run is in flight.
	other := &state.RunStore{DB: db, Owner: "other-process"}
	stop, err := other.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatalf("HoldOwnerLease error: %v", err)
	}
	defer stop()
	if _, err := other.CreateRun(ctx, "sid", "in flight"); err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	mine := &state.RunStore{DB: db, Owner: "this-process"}
	_, _, err = Run(Options{
		RunRT:  mine,
		Runner: &Runner{},
		Hooks:  hook.NewAgentPipeline(),
		HC:     hook.HookContext{SessionID: "sid"},
		Input:  "hello",
	})
	if !errors.Is(err, state.ErrSessionBusy) {
		t.Fatalf("error = %v, want the session-busy family", err)
	}
	if !errors.Is(err, state.ErrSessionRunningElsewhere) {
		t.Fatalf("error = %v, want the running-elsewhere member", err)
	}
	const sentence = "This conversation is running on another surface (the terminal or the web); send again when it finishes there."
	if err.Error() != sentence {
		t.Fatalf("error text = %q, want the store's own sentence %q", err.Error(), sentence)
	}
}

// A hook's agent is a nested call, not a turn of this conversation: what it
// says is the hook's result, and the conversation never shows it. The hook
// runs on the dispatching turn's context, so without a muted stream the
// foreground sink would paint the hook's thinking and its answer as the
// conversation's own — the same cross-talk a subagent causes when it inherits
// that sink.
func TestRunAgentHookDoesNotStreamIntoTheDispatchingTurn(t *testing.T) {
	home := t.TempDir()
	forkLLM := &speakingLLMForTest{}
	owner := &Runner{
		Deps:    &Deps{Home: home, WorkspaceRoot: home, AgentName: "main"},
		forkLLM: forkLLM,
		mainCfg: AgentConfigYAML{Description: "main system"},
	}

	// The dispatching turn's own sink, the one the conversation paints from.
	turn := &dispatchingTurnSinkProbe{}
	turnCtx := llm.WithStreamSink(context.Background(), turn.sink())

	out, err := owner.RunAgentHook(turnCtx, "summarize the change")
	if err != nil {
		t.Fatalf("RunAgentHook: %v", err)
	}
	if out != "the fork's answer" {
		t.Fatalf("hook result = %q, want the hook agent's own answer", out)
	}
	if forkLLM.reasoned == 0 {
		t.Fatal("the hook's agent was never called")
	}

	reasoning, deltas := turn.seen()
	if len(reasoning) != 0 || len(deltas) != 0 {
		t.Fatalf("the hook's stream reached the dispatching turn's sink: reasoning=%v deltas=%v, want none", reasoning, deltas)
	}
}

// runWriteLogBuffer is a mutex-guarded destination for slog's text handler so
// log-capturing tests stay race-free even when other code logs concurrently.
type runWriteLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *runWriteLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *runWriteLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *runWriteLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// captureRunWriteLogs points the process default slog logger at a fresh buffer
// for one serial test and restores the previous logger on cleanup.
func captureRunWriteLogs(t *testing.T) *runWriteLogBuffer {
	t.Helper()
	buf := &runWriteLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func newRunWriteTestStore(t *testing.T) *state.RunStore {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &state.RunStore{DB: db, Owner: "plan479-test"}
}

func createPrimaryRunForWriteTest(t *testing.T, runs *state.RunStore, sid string) *state.Run {
	t.Helper()
	ctx := context.Background()
	if err := state.NewSessionStore(runs.DB, "main").Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("Ensure session %s: %v", sid, err)
	}
	rr, err := runs.CreateRun(ctx, sid, "work")
	if err != nil {
		t.Fatalf("CreateRun(%s): %v", sid, err)
	}
	return rr
}

func parkRunForWriteTest(t *testing.T, runs *state.RunStore, runID, sid string) {
	t.Helper()
	ctx := context.Background()
	act, err := (&state.ActionService{DB: runs.DB}).CreatePending(ctx, sid, "tool_approval", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending action: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, runID, state.Wait{RunID: runID, ActionID: act.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction(%s): %v", runID, err)
	}
	w, err := runs.GetWaitForRun(ctx, runID)
	if err != nil || w == nil {
		t.Fatalf("expected durable wait row for %s, got w=%v err=%v", runID, w, err)
	}
	assertRunStatusForWriteTest(t, runs, runID, state.RunStatusWaitingAction)
}

func execRunWriteSQL(t *testing.T, runs *state.RunStore, query string) {
	t.Helper()
	if _, err := runs.DB.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("exec SQL failed: %v\nSQL: %s", err, query)
	}
}

func assertRunStatusForWriteTest(t *testing.T, runs *state.RunStore, runID string, want state.RunStatus) {
	t.Helper()
	got, err := runs.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("GetRun(%s): %v", runID, err)
	}
	if got.Status != want {
		t.Fatalf("run %s status = %q, want %q", runID, got.Status, want)
	}
}

func TestSettleRunErrorLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-clear-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-clear-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_clear_wait BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w == nil {
		t.Fatalf("positive control: failed ClearWait removed the wait row: w=%v err=%v", w, err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("turn boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want run's own error %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "clear run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one clear run wait line):\n%s", out)
	}
}

func TestSettleRunErrorLogsCancelledStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-cancel-status")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-cancel-status", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_cancel_status BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'cancelled' BEGIN SELECT RAISE(FAIL, 'injected cancel status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusCancelled); err == nil || !strings.Contains(err.Error(), "injected cancel status failure") {
		t.Fatalf("positive control: trigger did not reject cancelled SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusCancelled)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=cancelled") || !strings.Contains(out, "injected cancel status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status cancelled line):\n%s", out)
	}
}

func TestSettleRunErrorLogsCancelRunningDescendantsFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-cancel-desc")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-cancel-desc", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_cancel_desc BEFORE UPDATE ON fb_runs WHEN OLD.parent_run_id = '"+rr.ID+"' AND NEW.status = 'cancelled' BEGIN SELECT RAISE(FAIL, 'injected cancel descendants failure'); END")
	if err := runs.CancelRunningDescendants(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected cancel descendants failure") {
		t.Fatalf("positive control: trigger did not reject CancelRunningDescendants, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusCancelled)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)
	out := logs.String()
	if !strings.Contains(out, "cancel running descendants") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected cancel descendants failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one cancel running descendants line):\n%s", out)
	}
}

func TestSettleRunErrorLogsFailedStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fail-status")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-fail-status", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fail_status BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'failed' BEGIN SELECT RAISE(FAIL, 'injected fail status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusFailed); err == nil || !strings.Contains(err.Error(), "injected fail status failure") {
		t.Fatalf("positive control: trigger did not reject failed SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=failed") || !strings.Contains(out, "injected fail status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status failed line):\n%s", out)
	}
}

func TestSettleRunErrorLogsFailRunningDescendantsFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fail-desc")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-fail-desc", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fail_desc BEFORE UPDATE ON fb_runs WHEN OLD.parent_run_id = '"+rr.ID+"' AND NEW.status = 'failed' BEGIN SELECT RAISE(FAIL, 'injected fail descendants failure'); END")
	if err := runs.FailRunningDescendants(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected fail descendants failure") {
		t.Fatalf("positive control: trigger did not reject FailRunningDescendants, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)
	out := logs.String()
	if !strings.Contains(out, "fail running descendants") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected fail descendants failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one fail running descendants line):\n%s", out)
	}
}

func TestFinishSupervisedRunLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fin-clear")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-fin-clear")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fin_clear BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected finish clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected finish clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	_, _, err := (Options{RunRT: runs}).finishSupervisedRun(ctx, rr.ID, "sid-sup-fin-clear", goalState{}, nil, hook.PreHookResult{}, nil)
	if err != nil {
		t.Fatalf("finishSupervisedRun returned %v, want nil on successful run", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusDone)
	out := logs.String()
	if !strings.Contains(out, "clear run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected finish clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one finish clear run wait line):\n%s", out)
	}
}

func TestFinishSupervisedRunLogsDoneStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fin-done")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-fin-done")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fin_done BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected done status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected done status failure") {
		t.Fatalf("positive control: trigger did not reject done SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	_, _, err := (Options{RunRT: runs}).finishSupervisedRun(ctx, rr.ID, "sid-sup-fin-done", goalState{}, nil, hook.PreHookResult{}, nil)
	if err != nil {
		t.Fatalf("finishSupervisedRun returned %v, want nil on successful run", err)
	}
	if w, werr := runs.GetWaitForRun(ctx, rr.ID); werr != nil || w != nil {
		t.Fatalf("expected ClearWait to have removed wait row, got w=%v err=%v", w, werr)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected done status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status done line):\n%s", out)
	}
}

func TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	logs := captureRunWriteLogs(t)
	o := Options{RunRT: runs}

	r1 := createPrimaryRunForWriteTest(t, runs, "sid-sup-ok-1")
	want1 := errors.New("boom")
	if got := o.settleRunError(ctx, r1.ID, want1); !errors.Is(got, want1) {
		t.Fatalf("settleRunError returned %v, want %v", got, want1)
	}
	assertRunStatusForWriteTest(t, runs, r1.ID, state.RunStatusFailed)
	if out := logs.String(); out != "" {
		t.Fatalf("successful settleRunError logged an error:\n%s", out)
	}

	r2 := createPrimaryRunForWriteTest(t, runs, "sid-sup-ok-2")
	parkRunForWriteTest(t, runs, r2.ID, "sid-sup-ok-2")
	if got := o.settleRunError(ctx, r2.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, r2.ID, state.RunStatusCancelled)
	if w, err := runs.GetWaitForRun(ctx, r2.ID); err != nil || w != nil {
		t.Fatalf("expected wait cleared on cancel settle, got w=%v err=%v", w, err)
	}
	if out := logs.String(); out != "" {
		t.Fatalf("successful cancel settleRunError logged an error:\n%s", out)
	}

	r3 := createPrimaryRunForWriteTest(t, runs, "sid-sup-terminal")
	if err := runs.SetStatus(ctx, r3.ID, state.RunStatusDone); err != nil {
		t.Fatalf("seed terminal status: %v", err)
	}
	logs.Reset()
	want3 := errors.New("late failure")
	if got := o.settleRunError(ctx, r3.ID, want3); !errors.Is(got, want3) {
		t.Fatalf("settleRunError on already-terminal run returned %v, want %v", got, want3)
	}
	if _, _, ferr := o.finishSupervisedRun(ctx, r3.ID, "sid-sup-terminal", goalState{}, nil, hook.PreHookResult{}, nil); ferr != nil {
		t.Fatalf("finishSupervisedRun on already-terminal run returned %v, want nil", ferr)
	}
	assertRunStatusForWriteTest(t, runs, r3.ID, state.RunStatusDone)
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal 0-row refusal must return nil and log nothing, got:\n%s", out)
	}
}

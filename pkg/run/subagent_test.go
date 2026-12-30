package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// dispatchProbe captures what every subagent dispatch must produce, whoever
// started it: a spawn notification the roster builds a row from, a live handle
// the roster can stop, and an end notification that removes the row.
type dispatchProbe struct {
	spawned []spawnedMsg
	ended   []endedMsg
	endedCh chan endedMsg
}

type spawnedMsg struct {
	AgentID, AgentType, TaskID, Task string
	// The model this execution runs on, as the spawn announced it.
	Provider, Model, Effort string
}

type endedMsg struct {
	AgentID, AgentType, TaskID, Status, Error string
}

func (p *dispatchProbe) Publish(_ context.Context, evt event.RunEvent) error {
	switch evt.Type {
	case event.RunEventSubagentSpawned:
		var m event.SubagentSpawnedPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.spawned = append(p.spawned, spawnedMsg{
				AgentID: m.AgentID, AgentType: m.AgentType, TaskID: m.TaskID, Task: m.Task,
				Provider: m.ModelProvider, Model: m.Model, Effort: m.ReasoningEffort,
			})
		}
	case event.RunEventSubagentEnded:
		var m event.SubagentEndedPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			row := endedMsg{AgentID: m.AgentID, AgentType: m.AgentType, TaskID: m.TaskID, Status: m.Status, Error: m.Error}
			p.ended = append(p.ended, row)
			if p.endedCh != nil {
				p.endedCh <- row
			}
		}
	}
	return nil
}

func newDispatchFactory(t *testing.T) (Factory, *dispatchProbe) {
	t.Helper()
	probe := &dispatchProbe{}
	home := t.TempDir()
	owner := &Runner{Deps: &Deps{Home: home}, Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	return Factory{AgentName: "main", Home: home, Owner: owner}, probe
}

func dispatchTestCtx() context.Context {
	return llm.WithAgentSessionID(context.Background(), "session-1")
}

// An addressless subagent_* query acts on the newest subagent of the asking
// run. The executor has to name that task before the tool's own lookup runs —
// the started card goes out first — so the address comes from the same ledger
// lookup the tool uses, and only for the tools whose lookup has that
// latest-scoped fallback.
func TestAddresslessSubagentQueryTargetAddress(t *testing.T) {
	f := newPeerFixture(t, state.ProjectTypeCoding)
	ctx := llm.WithAgentSessionID(primaryContext("conv-addr"), "conv-addr")
	appendEntry := func(taskID, runID string, updatedAt int64) {
		entry := agent.HistoryEntry{
			TaskID: taskID, RunID: runID, ExecutionID: runID, AgentType: "explore",
			SessionID: "conv-addr", WorkerSessionID: "ws-" + taskID, Status: agent.StatusRunning,
			Title: "Map the router", StartedAt: updatedAt, UpdatedAt: updatedAt,
		}
		if err := agent.AppendHistory(f.root, entry); err != nil {
			t.Fatalf("append history: %v", err)
		}
	}

	if taskID, runID := subagentQueryTargetAddress(ctx, f.fac, "subagent_wait", map[string]any{}); taskID != "" || runID != "" {
		t.Fatalf("no subagent yet resolved to %q/%q", taskID, runID)
	}
	appendEntry("task-older", "run-older", 100)
	appendEntry("task-newer", "run-newer", 200)
	if taskID, runID := subagentQueryTargetAddress(ctx, f.fac, "subagent_wait", map[string]any{"timeout_ms": 5}); taskID != "task-newer" || runID != "run-newer" {
		t.Fatalf("addressless wait resolved to %q/%q, want task-newer/run-newer", taskID, runID)
	}
	// A call that names its own target keeps the address the model gave.
	if taskID, runID := subagentQueryTargetAddress(ctx, f.fac, "subagent_wait", map[string]any{"task_id": "task-x"}); taskID != "" || runID != "" {
		t.Fatalf("an addressed wait was restamped to %q/%q", taskID, runID)
	}
	if taskID, runID := subagentQueryTargetAddress(ctx, f.fac, "subagent_wait", map[string]any{"run_id": "run-x"}); taskID != "" || runID != "" {
		t.Fatalf("a run-addressed wait was restamped to %q/%q", taskID, runID)
	}
	// subagent_close requires an address and the dispatch tools name their own
	// tasks: neither is ever stamped.
	for _, name := range []string{"subagent_close", "subagent_send", "subagent_run", "subagent_fanout", "subagent_list", "shell"} {
		if taskID, runID := subagentQueryTargetAddress(ctx, f.fac, name, map[string]any{}); taskID != "" || runID != "" {
			t.Fatalf("%s was stamped with %q/%q", name, taskID, runID)
		}
	}
	for _, name := range []string{"subagent_status", "subagent_continue"} {
		if taskID, _ := subagentQueryTargetAddress(ctx, f.fac, name, map[string]any{}); taskID != "task-newer" {
			t.Fatalf("%s resolved to %q, want task-newer", name, taskID)
		}
	}
}

// The blocking path: output comes back governed, and the roster sees the run
// open and close.
func TestDispatchSubagentAnnouncesAndFinishes(t *testing.T) {
	fac, probe := newDispatchFactory(t)
	prep, out, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-sync",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
		run: func(runCtx context.Context, _ Factory, prep preparedSubagent) (string, error) {
			// The run is tagged for its own view before the executor is called.
			if got := toolpkg.HookAgentIDFromContext(subagentExecContext(prep)); got != prep.entry.TaskID {
				t.Errorf("roster key = %q, want %q", got, prep.entry.TaskID)
			}
			return runSubagentExecution(runCtx, fac, prep.entry, "", func(context.Context) (string, error) {
				return "findings", nil
			})
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if out != "findings" || prep.entry.TaskID != "task-sync" {
		t.Fatalf("out=%q entry=%#v", out, prep.entry)
	}
	if len(probe.spawned) != 1 || probe.spawned[0].AgentID != "task-sync" || probe.spawned[0].Task != "investigate" {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
	if len(probe.ended) != 1 || probe.ended[0].AgentID != "task-sync" ||
		!strings.EqualFold(probe.ended[0].Status, string(agent.StatusOK)) {
		t.Fatalf("end notifications = %#v", probe.ended)
	}
}

// A failing run still closes its row, and reports the failure rather than an
// empty success.
func TestDispatchSubagentReportsFailureAndStillClosesTheRow(t *testing.T) {
	fac, probe := newDispatchFactory(t)
	_, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-fail",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
		run: func(context.Context, Factory, preparedSubagent) (string, error) {
			return "", errors.New("upstream 429")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "upstream 429") {
		t.Fatalf("err = %v", err)
	}
	if len(probe.ended) != 1 || !strings.EqualFold(probe.ended[0].Status, string(agent.StatusFailed)) {
		t.Fatalf("end notifications = %#v", probe.ended)
	}
	var failed *subagentFailure
	if !errors.As(err, &failed) || failed.record.TaskID != "task-fail" || failed.record.Status != agent.StatusFailed {
		t.Fatalf("err = %#v, want the failed execution's record carried with it", err)
	}
}

func TestDispatchSubagentDoesNotRunWhenDurableRunCreationFails(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	probe := &dispatchProbe{}
	called := false
	fac := Factory{
		AgentName: "main",
		Home:      t.TempDir(),
		Owner: &Runner{
			Deps:    &Deps{RunRT: &state.RunStore{DB: db}},
			Control: NewController(),
			Events:  probe,
		},
	}
	_, _, err = dispatchSubagent(
		toolpkg.WithRunID(dispatchTestCtx(), "parent-run"),
		fac,
		subagentDispatch{
			taskID: "task-store-failure", task: "investigate", resolve: agent.ResolvePublicSubtype,
			run: func(context.Context, Factory, preparedSubagent) (string, error) {
				called = true
				return "must not run", nil
			},
		},
	)
	if err == nil || !strings.Contains(err.Error(), "persist subagent run") {
		t.Fatalf("err = %v", err)
	}
	if called || len(probe.spawned) != 0 {
		t.Fatalf("unrecoverable subagent was exposed: called=%v spawned=%#v", called, probe.spawned)
	}
}

// TestSubagentDispatchBirthsItsWorkerSession pins what a dispatch owes its
// subagent before the work starts: a worker session row born with the
// session-purpose "subagent" and the dispatching conversation as its parent.
// Every message row the execution writes and every run row a nested dispatch
// of its own writes carry this session as a foreign key — plan 013's
// real-device run died here ("persist subagent run: FOREIGN KEY constraint
// failed") because nested dispatches referenced a worker session that had
// never been born.
func TestSubagentDispatchBirthsItsWorkerSession(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	home := t.TempDir()
	store := state.NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure conversation: %v", err)
	}
	probe := &dispatchProbe{}
	fac := Factory{
		AgentName: "main",
		Home:      home,
		Owner: &Runner{
			Deps:             &Deps{Home: home, SessionStore: store},
			Events:           probe,
			SubagentExecutor: &fixedSubagentExecutor{output: "done"},
		},
	}
	prep, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-birth",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
		run: func(runCtx context.Context, _ Factory, prep preparedSubagent) (string, error) {
			return runSubagentExecution(runCtx, fac, prep.entry, "", func(context.Context) (string, error) {
				return "findings", nil
			})
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	var source, parent string
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db),
		`SELECT source, parent_session_id FROM fb_sessions WHERE id = ?`), prep.entry.WorkerSessionID).
		Scan(&source, &parent); err != nil {
		t.Fatalf("worker session row: %v", err)
	}
	if source != state.SessionSourceSubagent || parent != "session-1" {
		t.Fatalf("worker session = source %q parent %q, want %q/session-1", source, parent, state.SessionSourceSubagent)
	}
	if len(probe.spawned) != 1 {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
}

// A panic inside a subagent must not take the calling turn down with it.
func TestDispatchSubagentTurnsAPanicIntoAnError(t *testing.T) {
	fac, probe := newDispatchFactory(t)
	_, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-panic",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
		run: func(context.Context, Factory, preparedSubagent) (string, error) {
			panic("boom")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("err = %v, want the panic reported as an error", err)
	}
	if len(probe.ended) != 1 || !strings.EqualFold(probe.ended[0].Status, string(agent.StatusFailed)) {
		t.Fatalf("panic did not close the lifecycle as failed: %#v", probe.ended)
	}
	if _, ok := agent.RegistryFor(fac.subagentScopeRoot()).Get(agent.Query{TaskID: "task-panic"}); ok {
		t.Fatal("panic left a live subagent registry handle")
	}
}

// The registry handle exists for the whole run: that is what the roster's stop
// acts on.
func TestDispatchSubagentHandleIsLiveWhileRunning(t *testing.T) {
	fac, _ := newDispatchFactory(t)
	live := false
	_, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-live",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
		run: func(context.Context, Factory, preparedSubagent) (string, error) {
			_, live = agent.RegistryFor(fac.subagentScopeRoot()).Get(agent.Query{TaskID: "task-live"})
			return "ok", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if !live {
		t.Fatal("no live registry handle during the run; the roster could not stop it")
	}
}

// A reserved definition is reachable by an internal dispatcher and refused for
// the tool paths, which resolve against the public set.
func TestDispatchSubagentResolverGatesReservedDefinitions(t *testing.T) {
	fac, _ := newDispatchFactory(t)
	_, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-public",
		task:    "review",
		subtype: PlanReviewSubagentType,
		resolve: agent.ResolvePublicSubtype,
		run:     func(context.Context, Factory, preparedSubagent) (string, error) { return "", nil },
	})
	if err == nil {
		t.Fatal("the public resolver must refuse a reserved definition")
	}

	_, out, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-internal",
		task:    "review",
		subtype: PlanReviewSubagentType,
		resolve: agent.ResolveSubtype,
		run:     func(context.Context, Factory, preparedSubagent) (string, error) { return "verdict", nil },
	})
	if err != nil || out != "verdict" {
		t.Fatalf("internal dispatch of a reserved definition failed: out=%q err=%v", out, err)
	}
}

// The background path announces the run when the execution takes the channel,
// not when the dispatch is prepared — a prepared execution that still has to
// wait is not running yet — and closes the row when the run finishes.
func TestStartSubagentThenFinishClosesTheRowLater(t *testing.T) {
	fac, probe := newDispatchFactory(t)
	d := subagentDispatch{
		taskID:  "task-async",
		task:    "investigate",
		subtype: "explore",
		resolve: agent.ResolvePublicSubtype,
	}
	prep, handle, err := startSubagent(dispatchTestCtx(), fac, d)
	if err != nil {
		t.Fatalf("startSubagent: %v", err)
	}
	defer prep.cancel()
	if len(probe.spawned) != 0 {
		t.Fatalf("preparing a dispatch must not announce it: %#v", probe.spawned)
	}
	if len(probe.ended) != 0 {
		t.Fatalf("nothing has ended yet: %#v", probe.ended)
	}

	if _, err := runSubagentExecution(dispatchTestCtx(), fac, prep.entry, "", func(context.Context) (string, error) {
		return "findings", nil
	}); err != nil {
		t.Fatalf("runSubagentExecution: %v", err)
	}
	if len(probe.spawned) != 1 || probe.spawned[0].AgentID != "task-async" {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}

	final := finishSubagent(fac, d, prep, handle, "findings", nil)
	if final.Status != agent.StatusOK || final.Output != "findings" {
		t.Fatalf("final entry = %#v", final)
	}
	if len(probe.ended) != 1 || probe.ended[0].AgentID != "task-async" {
		t.Fatalf("end notifications = %#v", probe.ended)
	}
}

// A continuation queued behind a running execution is not announced when it is
// dispatched: that announcement reset the subagent's clock and opened its view
// ahead of the execution it was waiting for. It is announced when it takes the
// channel.
func TestQueuedExecutionAnnouncesSpawnOnlyWhenItTakesTheChannel(t *testing.T) {
	fac, probe := newDispatchFactory(t)
	entry := agent.HistoryEntry{
		TaskID: "task-queued-spawn", AgentID: "task-queued-spawn", AgentType: "explore",
		Title: "queued", Task: "wait for the running execution",
		SessionID: "session-queued-spawn", WorkerSessionID: "worker-queued-spawn",
		RunID: "run-queued-spawn", ExecutionID: "exec-queued-spawn",
	}
	ch := subagentChannelFor(fac, entry)
	t.Cleanup(func() { evictIdleSubagentChannel(ch) })
	ch.exec <- struct{}{} // another execution of this subagent holds the slot
	ran := make(chan error, 1)
	go func() {
		_, err := runSubagentExecution(dispatchTestCtx(), fac, entry, "", func(context.Context) (string, error) {
			return "the continuation", nil
		})
		ran <- err
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		ch.mu.Lock()
		attached := ch.executions
		ch.mu.Unlock()
		if attached > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the execution never reached the channel")
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if got := probe.spawned; len(got) != 0 {
		t.Fatalf("a queued execution must not be announced: %#v", got)
	}

	<-ch.exec // the running execution ends; the queued one takes the slot
	select {
	case err := <-ran:
		if err != nil {
			t.Fatalf("runSubagentExecution: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued execution did not run after the slot freed")
	}
	if len(probe.spawned) != 1 || probe.spawned[0].AgentID != entry.TaskID {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
}

// The report of an execution a continuation waited behind is not lost: the
// record the continuation was dispatched with predates that execution's finish,
// so its output is read again from the ledger when the continuation finishes.
func TestSubagentPriorOutputReadsTheExecutionThatFinishedWhileItWaited(t *testing.T) {
	fac, _ := newDispatchFactory(t)
	root := fac.subagentScopeRoot()
	if root == "" {
		t.Fatal("test factory has no scope root")
	}
	record := agent.HistoryEntry{
		TaskID: "task-prior-output", SessionID: "session-prior-output",
		WorkerSessionID: "worker-prior-output", ExecutionID: "exec-background",
		Status: agent.StatusRunning, UpdatedAt: time.Now().Add(-time.Minute).Unix(),
	}
	if err := agent.AppendHistory(root, record); err != nil {
		t.Fatalf("append the dispatch-time record: %v", err)
	}
	if got := subagentPriorOutput(fac, record, "exec-continuation"); got != "" {
		t.Fatalf("prior output before the earlier execution finished = %q, want empty", got)
	}

	finished := record
	finished.Status = agent.StatusOK
	finished.Output = "the first report"
	finished.UpdatedAt = time.Now().Unix()
	if err := agent.AppendHistory(root, finished); err != nil {
		t.Fatalf("append the finished record: %v", err)
	}
	if got := subagentPriorOutput(fac, record, "exec-continuation"); got != "the first report" {
		t.Fatalf("prior output = %q, want the finished execution's report", got)
	}
	merged := mergeContinuationOutput(subagentPriorOutput(fac, record, "exec-continuation"), "the follow-up")
	for _, want := range []string{"the first report", "Continuation result:", "the follow-up"} {
		if !strings.Contains(merged, want) {
			t.Fatalf("merged continuation = %q, want it to contain %q", merged, want)
		}
	}
	// A re-read that races this execution's own append falls back to the
	// dispatch snapshot instead of reporting the row it just wrote.
	own := finished
	own.ExecutionID = "exec-continuation"
	own.Output = merged
	own.UpdatedAt = time.Now().Unix() + 1
	if err := agent.AppendHistory(root, own); err != nil {
		t.Fatalf("append the continuation's own record: %v", err)
	}
	if got := subagentPriorOutput(fac, record, "exec-continuation"); got != record.Output {
		t.Fatalf("prior output with this execution already appended = %q, want the dispatch snapshot %q", got, record.Output)
	}
}

// A blocking continuation queued behind a background execution owns that
// execution's report: the end event says the dispatcher is already covered, so
// no peer message is sent and the continuation's own result carries the earlier
// report forward.
func TestSubagentExecutionEndSkipsReportWhenAnAwaitedExecutionIsQueued(t *testing.T) {
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-report-await-queued", "conv-report-await-queued", agent.StatusRunning)
	rec := &recordingSchedulerExecutor{persistingSubagentExecutor: &persistingSubagentExecutor{}}
	f.fac.Owner.SubagentExecutor = rec

	ch := subagentChannelFor(f.fac, entry)
	ch.attachExecution(true) // the continuation is waiting for this execution's slot
	defer ch.detachExecution(true)

	out, err := runSubagentExecution(context.Background(), f.fac, entry, "",
		func(context.Context) (string, error) { return "the first report", nil })
	if err != nil || out != "the first report" {
		t.Fatalf("runSubagentExecution = (%q, %v)", out, err)
	}
	_, ends := rec.reports()
	if len(ends) != 1 {
		t.Fatalf("ends = %d, want 1", len(ends))
	}
	if !ends[0].DispatcherWaiting {
		t.Fatalf("end = %+v, want DispatcherWaiting while an awaited execution is queued", ends[0])
	}
	if ends[0].AwaitedByDispatcher {
		t.Fatalf("end = %+v, the background execution was not awaited", ends[0])
	}
}

// A channel with an execution waiting for its slot survives the sweep: dropping
// it would let a second execution start on the same worker session beside the
// one already queued.
func TestSweepKeepsAChannelWithAnExecutionWaitingForItsSlot(t *testing.T) {
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-waiting", "conv-sweep-waiting", agent.StatusRunning)
	ch := subagentChannelFor(f.fac, entry)
	ch.attachExecution(false)
	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("the sweep dropped a channel an execution is waiting on")
	}
	ch.detachExecution(false)
	SweepIdleSubagentChannels()
	if channelHeld(entry.WorkerSessionID) {
		t.Fatal("the channel must go once nothing reaches it")
	}
}

// subagentsEnabledConfig returns the minimum configuration under which the
// subagent_* tool family exists at all. Registration is gated on
// agents.defaults.enable_subagent, so a test that exercises those tools has to
// switch them on the same way a real session does.
func subagentsEnabledConfig() *appcfg.Root {
	on := true
	return &appcfg.Root{Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{EnableSubagent: &on},
	}}
}

// The switch governs the tool surface first. With subagents off the model must
// not be handed subagent_* at all: a registered tool that could only ever
// answer with a refusal still costs prompt tokens and still invites the call.
func TestRegisterSubagentToolOmitsTheFamilyWhenSubagentsAreDisabled(t *testing.T) {
	family := []string{
		"subagent_run", "subagent_fanout", "subagent_send", "subagent_list",
		"subagent_status", "subagent_wait", "subagent_continue", "subagent_close",
	}
	register := func(t *testing.T, cfg *appcfg.Root) (*agent.Agent, *toolpkg.State) {
		t.Helper()
		a, err := agent.New(noopLLM{}, "main", "main")
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		st := toolpkg.NewState(t.TempDir())
		if err := RegisterSubagentTool(a, Factory{
			Home:  t.TempDir(),
			Tools: st,
			Owner: &Runner{Deps: (&Deps{}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
		}); err != nil {
			t.Fatalf("RegisterSubagentTool: %v", err)
		}
		return a, st
	}

	// An absent switch is off, which is what a default configuration carries.
	a, st := register(t, &appcfg.Root{})
	for _, name := range family {
		if _, ok := aToolByName(a, name); ok {
			t.Fatalf("%s is offered to the model while enable_subagent is off", name)
		}
		if _, ok := st.ToolMetaByName(name); ok {
			t.Fatalf("%s is listed in the tool catalog while enable_subagent is off", name)
		}
	}

	a, st = register(t, subagentsEnabledConfig())
	for _, name := range family {
		if _, ok := aToolByName(a, name); !ok {
			t.Fatalf("%s is missing while enable_subagent is on", name)
		}
		if _, ok := st.ToolMetaByName(name); !ok {
			t.Fatalf("%s has no catalog entry while enable_subagent is on", name)
		}
	}
}

// Plan review is dispatched because the user asked for it, so it runs with
// agents.defaults.enable_subagent unset (which means off).
func TestRunPlanReviewSubagentRunsWithSubagentsDisabled(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		},
	}}
	probe := &dispatchProbe{}
	runner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg), Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "verdict"}}

	if _, err := runner.RunPlanReviewSubagent(dispatchTestCtx(), "review the plan", SubagentModelOverride{
		Provider: "openai", Model: "gpt-4o",
	}, nil); err != nil {
		t.Fatalf("plan review must run with subagents disabled: %v", err)
	}
	if len(probe.spawned) != 1 {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
}

// awaitedRecordingSubagentExecutor keeps every execution end it was told about,
// so a test can read the flag the composition root decides delivery on.
type awaitedRecordingSubagentExecutor struct {
	*fixedSubagentExecutor
	mu   sync.Mutex
	ends []SubagentExecutionEnd
}

func (e *awaitedRecordingSubagentExecutor) SubagentExecutionEnded(_ context.Context, end SubagentExecutionEnd) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ends = append(e.ends, end)
}

func (e *awaitedRecordingSubagentExecutor) recordedEnds() []SubagentExecutionEnd {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]SubagentExecutionEnd(nil), e.ends...)
}

// A plan review is a blocking dispatch: the exit-plan approval's call waits for
// the review and its verdict is that call's result. The end therefore says it
// was awaited, which is what keeps the same report from being sent into the
// dispatcher's conversation a second time as a peer message.
func TestPlanReviewEndIsAwaitedByDispatcher(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		},
	}}
	executor := &awaitedRecordingSubagentExecutor{fixedSubagentExecutor: &fixedSubagentExecutor{output: "verdict"}}
	runner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg), SubagentExecutor: executor}

	out, err := runner.RunPlanReviewSubagent(dispatchTestCtx(), "review the plan", SubagentModelOverride{
		Provider: "openai", Model: "gpt-4o",
	}, nil)
	if err != nil || out != "verdict" {
		t.Fatalf("plan review must return its report to the blocking call: out=%q err=%v", out, err)
	}
	ends := executor.recordedEnds()
	if len(ends) != 1 {
		t.Fatalf("end notifications = %d, want exactly 1", len(ends))
	}
	if !ends[0].AwaitedByDispatcher {
		t.Fatal("a plan review's end is awaited: its dispatcher read the report from the blocking call")
	}
}

// The model a plan review runs on is a property of its execution: the user
// picked it in the approval overlay, so it is neither the reviewer type's
// configuration (it has none) nor the conversation's. The spawn announces it
// — with the effort that model's own configuration gives it — and the history
// entry carries it, which is where the announcement read it from.
func TestPlanReviewSpawnEventNamesTheChosenModel(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{
		Provider: "zhipuai", Model: "glm-5.3-flash", APIKey: "key", BaseURL: "https://example.invalid",
		Params: appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`),
	}), Agents: appcfg.AgentsSection{
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		},
	}}
	probe := &dispatchProbe{}
	runner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg), Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "verdict"}}

	if _, err := runner.RunPlanReviewSubagent(dispatchTestCtx(), "review the plan", SubagentModelOverride{
		Provider: "zhipuai", Model: "glm-5.3-flash",
	}, nil); err != nil {
		t.Fatalf("plan review: %v", err)
	}
	if len(probe.spawned) != 1 {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
	spawn := probe.spawned[0]
	if spawn.Model != "glm-5.3-flash" || spawn.Provider != "zhipuai" {
		t.Fatalf("spawned model = %q/%q, want the override the user picked", spawn.Provider, spawn.Model)
	}
	if spawn.Effort != "high" {
		t.Fatalf("spawned effort = %q, want the one that model's configuration gives it", spawn.Effort)
	}
	if spawn.AgentType != PlanReviewSubagentType {
		t.Fatalf("spawned type = %q, want the plan reviewer", spawn.AgentType)
	}
}

// A review's reproduction workspace is added to the task the reviewer runs: the
// brief names the scratch directory and worktree the round may write in, and the
// rules for using them are in the coding reviewer's system prompt.
func TestPlanReviewBriefReachesTheTask(t *testing.T) {
	scope := toolpkg.NewReviewWriteScope("/tmp/scratch", "/repo/.git/worktrees", "/repo/.worktrees/r1")

	task := planReviewTask("  review the plan  ", scope)
	if strings.TrimSpace(task) != task {
		t.Fatalf("task %q keeps surrounding space", task)
	}
	if !strings.Contains(task, scope.Scratch()) {
		t.Fatalf("task %q does not name the scratch directory", task)
	}

	// The trimming is unconditional: the worker trims what it stores and sends
	// whether or not the review has a workspace.
	if task := planReviewTask("  review the plan  ", nil); task != "review the plan" {
		t.Fatalf("task = %q, want it trimmed", task)
	}

	if task := planReviewTask("review the plan", scope); task != "review the plan"+planReviewWorkspaceBrief(scope) {
		t.Fatalf("task = %q, want the task plus the workspace brief", task)
	}
}

// The subagent ledger has one writer — agentrun, through
// Factory.subagentHistoryRoot — and readers in three packages that each resolve
// the root on their own: agentrun's own lifecycle tools, appcore (handed
// Runner.StateRoot by serve_run), and gateway (Server.stateRoot). A drift
// between any of them does not error; listing just returns nothing, so the
// history quietly empties out. Pin the write and the read to one file.
func TestSubagentLedgerWriterAndReaderShareRoot(t *testing.T) {
	home := t.TempDir()
	r := &Runner{Deps: &Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspaces", "acme")}}

	writer := r.subagentFactory().subagentScopeRoot()
	// Runner.StateRoot is what serve_run hands appcore and what gateway's
	// stateRoot resolves to for the same active agent.
	reader := r.StateRoot()
	if writer != reader {
		t.Fatalf("ledger written under %s but read from %s", writer, reader)
	}

	err := agent.AppendHistory(writer, agent.HistoryEntry{
		TaskID:    "task-1",
		SessionID: "ledger-isolation-s1",
		Task:      "delegated work",
		Status:    agent.StatusOK,
		UpdatedAt: 1,
	})
	if err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	got, err := agent.ListHistory(reader, agent.Query{SessionID: "ledger-isolation-s1", Limit: 10})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 1 || got[0].TaskID != "task-1" {
		t.Fatalf("reader did not see the writer's entry: %+v", got)
	}

	// The ledger carries delegated task text and subagent output verbatim, so
	// it must not exist in the tree every primary agent can read.
	if _, err := os.Stat(filepath.Join(home, "state", "subagent-history.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("ledger leaked into the shared home state tree (stat err=%v)", err)
	}
}

// Two primary agents sharing a home keep separate ledgers.
func TestSubagentLedgersAreDisjointAcrossAgents(t *testing.T) {
	home := t.TempDir()
	acme := (&Runner{Deps: &Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspaces", "acme")}}).subagentFactory()
	globex := (&Runner{Deps: &Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspaces", "globex")}}).subagentFactory()

	if acme.subagentScopeRoot() == globex.subagentScopeRoot() {
		t.Fatalf("both agents share the ledger root %s", acme.subagentScopeRoot())
	}

	err := agent.AppendHistory(acme.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:    "acme-secret",
		SessionID: "ledger-disjoint-s1",
		Task:      "acme's confidential delegation",
		Status:    agent.StatusOK,
		UpdatedAt: 1,
	})
	if err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	leaked, err := agent.ListHistory(globex.subagentScopeRoot(), agent.Query{Limit: 10})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(leaked) != 0 {
		t.Fatalf("globex can read acme's delegations: %+v", leaked)
	}
}

func TestSubagentModeMatrixToolVisibility(t *testing.T) {
	exploreInner := &captureToolsLLM{}
	exploreLLM := wrapTypedSubagentToolFilterLLM(exploreInner)
	if _, err := exploreLLM.Execute(toolpkg.WithSubagentType(context.Background(), "explore"), nil, []*llm.Tool{
		mustNamedTool(t, "read_file"),
		mustNamedTool(t, "shell"),
		mustNamedTool(t, "write_file"),
	}); err != nil {
		t.Fatalf("explore execute: %v", err)
	}
	exploreNames := toolNamesOnly(exploreInner.tools)
	if !containsName(exploreNames, "shell") || containsName(exploreNames, "write_file") {
		t.Fatalf("explore leaked blocked tools: %v", exploreNames)
	}

	mainInner := &captureToolsLLM{}
	mainLLM := wrapTypedSubagentToolFilterLLM(mainInner)
	_, err := mainLLM.Execute(
		WithQuerySource(context.Background(), "repl_main_thread"),
		nil,
		[]*llm.Tool{mustNamedTool(t, "read_file"), mustNamedTool(t, "shell"), mustNamedTool(t, "write_file"), mustNamedTool(t, "subagent_send"), mustNamedTool(t, "subagent_wait")},
	)
	if err != nil {
		t.Fatalf("main execute: %v", err)
	}
	mainNames := toolNamesOnly(mainInner.tools)
	for _, want := range []string{"read_file", "shell", "write_file", "subagent_send", "subagent_wait"} {
		if !containsName(mainNames, want) {
			t.Fatalf("main thread tool set missing %s: %v", want, mainNames)
		}
	}
}

func TestSubagentModeMatrixContinuationAccepted(t *testing.T) {
	home := t.TempDir()
	// Seed and read through the same resolver production uses; Factory
	// delegates to the owner, so the owner carries the home too.
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}, SubagentExecutor: &fixedSubagentExecutor{output: "second round"}}}
	if err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:      "task-plan",
		RunID:       "child-plan",
		ParentRunID: "parent-1",
		SessionID:   "session-1",
		Task:        "plan work",
		Status:      agent.StatusOK,
		Output:      "done",
		StartedAt:   10,
		UpdatedAt:   20,
		FinishedAt:  20,
		AgentKind:   "typed",
		AgentType:   "plan",
		RuntimeKind: "typed_subagent",
		DefSource:   "built-in",
	}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	final, err := continueSubagentExecution(
		toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1"),
		fac,
		&SubagentContinueInput{TaskID: "task-plan", Message: "continue"},
	)
	if err != nil {
		t.Fatalf("a plan record must continue: %v", err)
	}
	if final.Status != agent.StatusOK {
		t.Fatalf("continued record status = %q, want %q", final.Status, agent.StatusOK)
	}
}

// collectingUINotify records all uinotify messages received by the owner runner.
type collectingUINotify struct {
	mu       sync.Mutex
	messages []any
}

type spawnMsg struct {
	AgentID, AgentType, TaskID, Title, Task string
	ParentToolCallID                        string
	TaskIndex                               int
	CreatedAt                               time.Time
}

type endMsg struct {
	AgentID, AgentType, TaskID, Status, Error string
	ParentToolCallID                          string
	TaskIndex                                 int
	FinishedAtMs                              int64
	FirstTokenMs                              int64
}

func (c *collectingUINotify) Publish(_ context.Context, evt event.RunEvent) error {
	var msg any
	switch evt.Type {
	case event.RunEventSubagentSpawned:
		var p event.SubagentSpawnedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil
		}
		msg = spawnMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Title: p.Title, Task: p.Task,
			ParentToolCallID: p.ParentToolCallID, TaskIndex: p.TaskIndex, CreatedAt: evt.CreatedAt}
	case event.RunEventSubagentEnded:
		var p event.SubagentEndedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil
		}
		msg = endMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Status: p.Status, Error: p.Error,
			ParentToolCallID: p.ParentToolCallID, TaskIndex: p.TaskIndex, FinishedAtMs: p.FinishedAtMs, FirstTokenMs: p.FirstTokenMs}
	default:
		return nil
	}
	c.mu.Lock()
	c.messages = append(c.messages, msg)
	c.mu.Unlock()
	return nil
}

func (c *collectingUINotify) spawnMsgs() []spawnMsg {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []spawnMsg
	for _, m := range c.messages {
		if s, ok := m.(spawnMsg); ok {
			out = append(out, s)
		}
	}
	return out
}

func (c *collectingUINotify) endMsgs() []endMsg {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []endMsg
	for _, m := range c.messages {
		if s, ok := m.(endMsg); ok {
			out = append(out, s)
		}
	}
	return out
}

// A dispatched subagent is named by the title its dispatcher gave it: that is
// what a roster row and a task card show, and it is the reason the title field
// is required on every subagent tool. A dispatcher that ignores the field still
// has to leave the record with a name, so the prompt's opening line stands in —
// but never the whole prompt, which belongs to the subagent's own view.
func TestSubagentSpawnCarriesTheTitleItWasNamedWith(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	owner := &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}, Control: NewController(), Events: notifier}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{Home: t.TempDir(), Owner: owner}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	fanout, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}

	const untitled = "Read-only investigation in /Users/doudou/workspace/forebrain.\nDetermine where RenderFrame is called."
	args, err := json.Marshal(map[string]any{
		"max_parallel": 2,
		"tasks": []map[string]string{
			{"title": "Trace RenderFrame callers", "prompt": "Find every caller of RenderFrame and report them.", "subagent_type": "explore"},
			{"prompt": untitled, "subagent_type": "explore"},
		},
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	callCtx := toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)
	if _, err := fanout.Handle(callCtx, string(args)); err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}

	titles := map[string]bool{}
	for _, spawn := range notifier.spawnMsgs() {
		titles[spawn.Title] = true
		if strings.Contains(spawn.Title, "\n") {
			t.Fatalf("a title must be one line, got %q", spawn.Title)
		}
	}
	if !titles["Trace RenderFrame callers"] {
		t.Fatalf("the dispatcher's title did not reach the spawn event: %#v", notifier.spawnMsgs())
	}
	if !titles["Read-only investigation in /Users/doudou/workspace/forebrain."] {
		t.Fatalf("an untitled task must fall back to the prompt's opening line: %#v", notifier.spawnMsgs())
	}
}

// TestFanoutSendsDirectSpawnNotificationForEveryTask verifies that every task
// in a fanout gets a SubagentSpawnedMsg via the reliable direct path, not just
// the first maxParallel batch. This is the regression test for the bug where
// the 4th task's spawn event was lost because it only went through the
// unreliable run-event mirror (which silently dropped events when the
// subscriber buffer was full).
func TestFanoutSendsDirectSpawnNotificationForEveryTask(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	executor := &fixedSubagentExecutor{output: "ok"}
	owner := &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor, Control: NewController(), Events: notifier}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Owner: owner,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}

	const n = 4
	tasks := make([]map[string]string, 0, n)
	for i := 0; i < n; i++ {
		tasks = append(tasks, map[string]string{
			"prompt":        "work",
			"subagent_type": "general-purpose",
		})
	}
	args, err := json.Marshal(map[string]any{"tasks": tasks, "max_parallel": n})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	callCtx := toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)
	if _, err := tool.Handle(callCtx, string(args)); err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}

	// Every task must get a SubagentSpawnedMsg via the direct path.
	spawns := notifier.spawnMsgs()
	if len(spawns) != n {
		t.Fatalf("expected %d SubagentSpawnedMsg (one per task via direct path), got %d", n, len(spawns))
	}
	ends := notifier.endMsgs()
	if len(ends) != n {
		t.Fatalf("expected %d SubagentEndedMsg (one per task via direct path), got %d", n, len(ends))
	}
}

// TestSpawnAsyncSubagentSendsDirectSpawnNotification verifies that the
// subagent_send path also sends a SubagentSpawnedMsg via the reliable direct
// path, not just through the run-event mirror.
func TestSpawnAsyncSubagentSendsDirectSpawnNotification(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: &fixedSubagentExecutor{output: "done"}, Control: NewController(), Events: notifier}
	entry, err := spawnAsyncSubagent(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-async-spawn",
		"short title",
		"verify direct spawn",
		"general-purpose",
		"",
	)
	if err != nil {
		t.Fatalf("spawnAsyncSubagent: %v", err)
	}

	// The direct spawn notification should arrive before the async goroutine
	// even starts running. Wait a brief moment for the end notification.
	time.Sleep(200 * time.Millisecond)

	spawns := notifier.spawnMsgs()
	if len(spawns) != 1 {
		t.Fatalf("expected 1 SubagentSpawnedMsg via direct path, got %d", len(spawns))
	}
	if spawns[0].TaskID != entry.TaskID {
		t.Fatalf("spawn TaskID=%q, want %q", spawns[0].TaskID, entry.TaskID)
	}
	ends := notifier.endMsgs()
	if len(ends) != 1 {
		t.Fatalf("expected 1 SubagentEndedMsg via direct path, got %d", len(ends))
	}
	if ends[0].TaskID != entry.TaskID {
		t.Fatalf("end TaskID=%q, want %q", ends[0].TaskID, entry.TaskID)
	}
}

// A subagent_send dispatch must name the tool call that dispatched it: the
// call id is the only fact a surface has to draw the agent into that call's
// card, and the async execution leaves the dispatching context behind.
func TestSubagentSendLifecycleNamesItsDispatchingCall(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	owner := &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "done"}, Control: NewController(), Events: notifier}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{Home: t.TempDir(), Owner: owner}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	sendTool, ok := aToolByName(a, "subagent_send")
	if !ok {
		t.Fatal("subagent_send not registered")
	}
	args, err := json.Marshal(map[string]any{
		"title":         "Async dispatch check",
		"task":          "verify the dispatch carries its call id",
		"subagent_type": "general-purpose",
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	callCtx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), "call-send-1")
	if _, err := sendTool.Handle(callCtx, string(args)); err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}

	// The dispatch runs in the background, so the spawn is published when its
	// execution takes the channel: wait for that moment rather than assume it
	// happened inside Handle.
	deadline := time.Now().Add(5 * time.Second)
	for len(notifier.spawnMsgs()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the dispatch never announced its spawn")
		}
		time.Sleep(5 * time.Millisecond)
	}
	spawns := notifier.spawnMsgs()
	if len(spawns) != 1 {
		t.Fatalf("expected 1 SubagentSpawnedMsg, got %d", len(spawns))
	}
	if spawns[0].ParentToolCallID != "call-send-1" {
		t.Fatalf("spawn ParentToolCallID=%q, want call-send-1", spawns[0].ParentToolCallID)
	}
	if spawns[0].TaskIndex != 0 {
		t.Fatalf("spawn TaskIndex=%d, want 0", spawns[0].TaskIndex)
	}
}

// stepHookRecorder is a step hook that records what it is handed, so a test can
// tell the dispatcher's own hook apart from merely some non-nil function.
type stepHookRecorder struct {
	mu     sync.Mutex
	events []toolpkg.StepEvent
}

func (r *stepHookRecorder) hook(_ context.Context, evt toolpkg.StepEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, evt)
}

func (r *stepHookRecorder) recorded() []toolpkg.StepEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]toolpkg.StepEvent(nil), r.events...)
}

// dispatchHarness is one dispatching turn: a persisted parent run for the child
// to hang off, the dispatch context that names it, the registered
// subagent_send tool so a test dispatches the way the agent does, and the
// executor that captures the context the child's execution actually runs under.
type dispatchHarness struct {
	dispatch context.Context
	parent   string
	send     *llm.Tool
	executor *ctxCaptureSubagentExecutor
	factory  Factory
}

func newDispatchHarness(t *testing.T) *dispatchHarness {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	executor := &ctxCaptureSubagentExecutor{reached: make(chan context.Context, 1)}
	owner := &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor, Control: NewController()}
	fac := Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	send, ok := aToolByName(a, "subagent_send")
	if !ok {
		t.Fatal("subagent_send not registered")
	}
	return &dispatchHarness{
		dispatch: toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		parent:   parent.ID,
		send:     send,
		executor: executor,
		factory:  fac,
	}
}

// dispatchAsync calls subagent_send the way the dispatching agent's tool call
// does: everything a surface froze into that turn rides on the call's context,
// which is all the handler is handed before the execution outlives it.
func (h *dispatchHarness) dispatchAsync(t *testing.T, ctx context.Context) {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"title":         "Async dispatch",
		"task":          "run a tool",
		"subagent_type": "general-purpose",
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	if _, err := h.send.Handle(ctx, string(args)); err != nil {
		t.Fatalf("subagent_send: %v", err)
	}
}

// A subagent_send dispatch outlives the turn that started it, so its execution
// context is rebuilt from a background context. Everything the child needs from
// that turn has to cross the boundary explicitly, the run-scoped hooks above
// all: a step hook the child does not carry produces no tool event at all, so
// its view shows its answers and its thinking and never a tool card, and a
// missing approval hook makes a gated call inside the child fail the whole
// execution instead of asking.
func TestAsyncSubagentExecutionKeepsTheDispatchingRunsHooks(t *testing.T) {
	h := newDispatchHarness(t)
	recorder := &stepHookRecorder{}
	dispatch := toolpkg.WithStepHook(h.dispatch, recorder.hook)
	dispatch = toolpkg.WithSubagentApprovalHook(dispatch, func(ctx context.Context, _ *toolpkg.RequiresActionError) (context.Context, error) {
		return ctx, nil
	})
	dispatch = toolpkg.WithInlineApprovalHook(dispatch, func(ctx context.Context, _ *toolpkg.RequiresActionError) (context.Context, error) {
		return ctx, nil
	})

	h.dispatchAsync(t, dispatch)
	captured := h.executor.await(t)

	step := toolpkg.StepHookFromContext(captured, nil)
	if step == nil {
		t.Fatal("the async subagent execution context carries no step hook: none of its tool steps produces an event, so its view shows no tool card and the event log records none")
	}
	if toolpkg.SubagentApprovalHookFromContext(captured, nil) == nil {
		t.Fatal("the async subagent execution context carries no subagent approval hook: a gated call inside it fails the whole execution instead of pausing")
	}
	if toolpkg.InlineApprovalHookFromContext(captured, nil) == nil {
		t.Fatal("the async subagent execution context carries no inline approval hook: one of its own gates cannot be answered where the call is")
	}

	// The hook has to be the dispatching turn's own, not merely some function:
	// the event handed to it must land where that turn's hook records.
	step(captured, toolpkg.StepEvent{Kind: toolpkg.StepKindToolStarted, StepID: "step-async-hooks", ToolName: "read_file"})
	recorded := recorder.recorded()
	if len(recorded) != 1 || recorded[0].StepID != "step-async-hooks" {
		t.Fatalf("recorded step events = %#v, want the one sent through the captured hook", recorded)
	}
}

// Rebuilding the execution context from a background context must carry the
// dispatch's identity with it: the conversation the child reports into, the
// prompt-cache key its calls are priced with, the run it hangs off, and the call
// that draws it into a card.
func TestAsyncSubagentContextKeepsTheDispatchIdentity(t *testing.T) {
	h := newDispatchHarness(t)
	dispatch := llm.WithPromptCacheKey(h.dispatch, "cache-key-async")
	dispatch = toolpkg.WithToolUseID(dispatch, "call-async-1")

	h.dispatchAsync(t, dispatch)
	captured := h.executor.await(t)

	if got := llm.AgentSessionIDFromContext(captured); got != "session-1" {
		t.Fatalf("execution session = %q, want session-1", got)
	}
	if got := llm.PromptCacheKeyFromContext(captured); got != "cache-key-async" {
		t.Fatalf("execution prompt-cache key = %q, want cache-key-async", got)
	}
	if got := toolpkg.RunIDFromContext(captured); got != h.parent {
		t.Fatalf("execution run id = %q, want the dispatching run %q", got, h.parent)
	}
	if got := toolpkg.ToolUseIDFromContext(captured); got != "call-async-1" {
		t.Fatalf("execution tool-use id = %q, want the dispatching call call-async-1", got)
	}
}

// Every path that executes a subagent owes its child the dispatching turn's step
// hook. Two of them carry that duty: the blocking dispatch subagent_run and
// subagent_fanout share, and the background dispatch subagent_send uses. A path
// that rebuilds its context without the hook loses every tool event of its
// children silently — no error, just no cards.
func TestSubagentDispatchKernelsKeepTheDispatchingRunsHooks(t *testing.T) {
	kernels := []struct {
		name string
		run  func(t *testing.T, h *dispatchHarness, dispatch context.Context)
	}{
		{"execGeneralSubagent", func(t *testing.T, h *dispatchHarness, dispatch context.Context) {
			if _, err := execGeneralSubagent(dispatch, h.factory, "task-kernel-sync", "kernels", "run a tool", "general-purpose", ""); err != nil {
				t.Fatalf("execGeneralSubagent: %v", err)
			}
		}},
		{"subagent_send", func(t *testing.T, h *dispatchHarness, dispatch context.Context) {
			h.dispatchAsync(t, dispatch)
		}},
	}
	for _, k := range kernels {
		t.Run(k.name, func(t *testing.T) {
			h := newDispatchHarness(t)
			recorder := &stepHookRecorder{}
			k.run(t, h, toolpkg.WithStepHook(h.dispatch, recorder.hook))

			captured := h.executor.await(t)
			step := toolpkg.StepHookFromContext(captured, nil)
			if step == nil {
				t.Fatalf("%s handed the child no step hook: every tool step it takes loses its event and its card", k.name)
			}
			step(captured, toolpkg.StepEvent{Kind: toolpkg.StepKindToolStarted, StepID: "step-" + k.name})
			if recorded := recorder.recorded(); len(recorded) != 1 || recorded[0].StepID != "step-"+k.name {
				t.Fatalf("%s: recorded step events = %#v, want the one sent through the captured hook", k.name, recorded)
			}
		})
	}
}

// A finished execution says when it stopped: the ended event carries its own
// finish time, and that time is not before the spawn it closes.
func TestSubagentEndedCarriesItsFinishTime(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	owner := &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "done"}, Control: NewController(), Events: notifier}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{Home: t.TempDir(), Owner: owner}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	runTool, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	args, err := json.Marshal(map[string]any{
		"title":         "Blocking run check",
		"task":          "verify the ended event carries its finish time",
		"subagent_type": "general-purpose",
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	callCtx := toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)
	if _, err := runTool.Handle(callCtx, string(args)); err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}

	spawns := notifier.spawnMsgs()
	if len(spawns) != 1 {
		t.Fatalf("expected 1 SubagentSpawnedMsg, got %d", len(spawns))
	}
	ends := notifier.endMsgs()
	if len(ends) != 1 {
		t.Fatalf("expected 1 SubagentEndedMsg, got %d", len(ends))
	}
	if ends[0].FinishedAtMs <= 0 {
		t.Fatalf("ended FinishedAtMs=%d, want the execution's own stop time", ends[0].FinishedAtMs)
	}
	if ends[0].FinishedAtMs < spawns[0].CreatedAt.UnixMilli() {
		t.Fatalf("ended FinishedAtMs=%d predates the spawn at %d", ends[0].FinishedAtMs, spawns[0].CreatedAt.UnixMilli())
	}
}

func TestSpawnAsyncSubagentTurnsPanicIntoDurableFailure(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	probe := &dispatchProbe{endedCh: make(chan endedMsg, 1)}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: panickingSubagentExecutor{}, Control: NewController(), Events: probe}
	fac := Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}
	entry, err := spawnAsyncSubagent(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		fac,
		"task-async-panic",
		"short title",
		"exercise panic cleanup",
		"general-purpose",
		"",
	)
	if err != nil {
		t.Fatalf("spawnAsyncSubagent: %v", err)
	}

	select {
	case ended := <-probe.endedCh:
		if ended.Status != string(agent.StatusFailed) || !strings.Contains(ended.Error, "panic") {
			t.Fatalf("ended = %#v", ended)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("async panic did not emit a terminal lifecycle event")
	}
	if _, ok := agent.RegistryFor(fac.subagentScopeRoot()).Get(agent.Query{TaskID: entry.TaskID}); ok {
		t.Fatal("async panic left a live subagent registry handle")
	}
	runRecord, err := runSvc.GetRun(ctx, entry.RunID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if runRecord.Status != state.RunStatusFailed {
		t.Fatalf("run = %#v", runRecord)
	}
}

// A background dispatch outlives the turn that made it, and the agent roster's
// "x" is how the user stops it afterwards. The roster row carries what the
// spawn announced — the roster key and the execution id — and the surface's
// cancel asks the registry by that run id first (ChatSession.CancelSubagent),
// so the stop is proven on that very query once the dispatching turn's context
// is gone: the execution ends as cancelled, its ended event says so, its run
// record closes as cancelled and nothing is left in the live registry.
func TestSpawnAsyncSubagentIsStoppedFromTheRosterAfterItsTurnEnded(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	probe := &channelEventProbe{}
	ex := &channelTestExecutor{hold: true, release: make(chan struct{}), started: make(chan struct{}, 1)}
	// A real workspace root: the ledger and the live registry are both keyed
	// by it, and the settled record is read back from the ledger.
	owner := &Runner{Deps: &Deps{RunRT: runSvc, WorkspaceRoot: t.TempDir()}, SubagentExecutor: ex, Control: NewController(), Events: probe}
	fac := Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}
	turnCtx, endTurn := context.WithCancel(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID))
	entry, err := spawnAsyncSubagent(turnCtx, fac, "task-async-stop", "short title", "hold until stopped", "general-purpose", "")
	if err != nil {
		t.Fatalf("spawnAsyncSubagent: %v", err)
	}
	// The dispatching turn ends while the subagent is still running.
	endTurn()
	select {
	case <-ex.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the background dispatch never started running")
	}
	spawned := probe.ofType(event.RunEventSubagentSpawned)
	if len(spawned) != 1 {
		t.Fatalf("spawn events = %d, want 1", len(spawned))
	}
	var spawn event.SubagentSpawnedPayload
	if err := json.Unmarshal(spawned[0].Payload, &spawn); err != nil || spawn.AgentID != entry.TaskID || spawn.ExecutionID != entry.ExecutionID {
		t.Fatalf("spawn = %#v (err=%v), want the roster key %q and execution %q", spawn, err, entry.TaskID, entry.ExecutionID)
	}

	// What the roster row carries from that event, and the query the surface's
	// cancel asks the registry first.
	reg := agent.RegistryFor(fac.subagentScopeRoot())
	if !reg.Cancel(agent.Query{RunID: spawn.ExecutionID}) {
		t.Fatal("the roster could not stop the background subagent by its execution id")
	}
	if got := lastSubagentEndedStatus(t, probe); got != string(agent.StatusCancelled) {
		t.Fatalf("ended status = %q, want cancelled", got)
	}
	if record := waitSubagentRecordSettled(t, fac, entry.SessionID, entry.TaskID); record.Status != agent.StatusCancelled {
		t.Fatalf("record status = %q, want cancelled", record.Status)
	}
	if _, ok := reg.Get(agent.Query{TaskID: entry.TaskID}); ok {
		t.Fatal("the stopped dispatch is still in the live registry")
	}
	runRecord, err := runSvc.GetRun(ctx, entry.RunID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if runRecord.Status != state.RunStatusCancelled {
		t.Fatalf("run status = %q, want %q", runRecord.Status, state.RunStatusCancelled)
	}
}

type namedScriptLLM struct {
	name  string
	calls int
}

func (n *namedScriptLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	n.calls++
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(n.name)})
	return &llm.Result{Message: &msg}, nil
}

func TestSubagentModelOverrideRoutesOnlyPinnedRuns(t *testing.T) {
	inner := &namedScriptLLM{name: "inner"}
	pinned := &namedScriptLLM{name: "pinned"}
	builds := 0
	wrapped := wrapSubagentModelOverrideLLM(inner, func(SubagentModelOverride) (llm.LLM, error) {
		builds++
		return pinned, nil
	})

	res, err := wrapped.Execute(context.Background(), nil, nil)
	if err != nil || res == nil || res.Message.TextContent() != "inner" {
		t.Fatalf("an unpinned run must use the session's own model: res=%v err=%v", res, err)
	}
	if builds != 0 {
		t.Fatal("no client should be built for an unpinned run")
	}

	ctx := WithSubagentModelOverride(context.Background(), SubagentModelOverride{Provider: "openai", Model: "gpt-4o"})
	for i := 0; i < 3; i++ {
		res, err = wrapped.Execute(ctx, nil, nil)
		if err != nil || res == nil || res.Message.TextContent() != "pinned" {
			t.Fatalf("pinned run must use the chosen model: res=%v err=%v", res, err)
		}
	}
	// Every step of the reviewer's tool loop reuses one client.
	if builds != 1 {
		t.Fatalf("client builds=%d, want the client cached across the run", builds)
	}
	if pinned.calls != 3 || inner.calls != 1 {
		t.Fatalf("call routing wrong: pinned=%d inner=%d", pinned.calls, inner.calls)
	}
}

func TestSubagentModelOverrideFailsRatherThanFallingBack(t *testing.T) {
	inner := &namedScriptLLM{name: "inner"}
	wrapped := wrapSubagentModelOverrideLLM(inner, func(SubagentModelOverride) (llm.LLM, error) {
		return nil, errors.New("no credentials")
	})
	ctx := WithSubagentModelOverride(context.Background(), SubagentModelOverride{Provider: "openai", Model: "gpt-4o"})
	if _, err := wrapped.Execute(ctx, nil, nil); err == nil || !strings.Contains(err.Error(), "no credentials") {
		t.Fatalf("err=%v, want the run to fail instead of answering with another model", err)
	}
	if inner.calls != 0 {
		t.Fatal("a failed override must not silently fall through to the session's model")
	}
}

func TestSubagentModelOverrideIgnoresAnEmptyModel(t *testing.T) {
	ctx := WithSubagentModelOverride(context.Background(), SubagentModelOverride{Provider: "openai"})
	if _, ok := SubagentModelOverrideFromContext(ctx); ok {
		t.Fatal("an override without a model must not pin the run")
	}
}

func TestConfiguredModelClientRequiresTheExactPair(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}
	if _, err := ConfiguredModelClient(cfg, "main", "openai", "gpt-4o"); err != nil {
		t.Fatalf("configured pair rejected: %v", err)
	}
	if _, err := ConfiguredModelClient(cfg, "main", "anthropic", "gpt-4o"); err == nil {
		t.Fatal("a provider that is not configured for this model must be refused")
	}
	if _, err := ConfiguredModelClient(cfg, "main", "openai", "o3"); err == nil {
		t.Fatal("an unconfigured model must be refused, not swapped for another")
	}
	if _, err := ConfiguredModelClient(cfg, "main", "", ""); err == nil {
		t.Fatal("an empty model must be refused")
	}
}

// One resolver answers every model question; these are the three selectors and
// the single rule they share — a model this agent has no credentials for is
// never silently swapped for another.
func TestResolveAgentProviderSelectors(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}

	primary, err := resolveAgentProvider(cfg, "main", modelSelector{})
	if err != nil || primary.Model != "gpt-4o" {
		t.Fatalf("primary = %#v err=%v, want the chain's first entry", primary, err)
	}
	byModel, err := resolveAgentProvider(cfg, "main", modelSelector{model: "claude-sonnet-4"})
	if err != nil || byModel.Provider != "anthropic" {
		t.Fatalf("by model = %#v err=%v", byModel, err)
	}
	byPair, err := resolveAgentProvider(cfg, "main", modelSelector{provider: "openai", model: "gpt-4o"})
	if err != nil || byPair.Provider != "openai" {
		t.Fatalf("by pair = %#v err=%v", byPair, err)
	}
	if _, err := resolveAgentProvider(cfg, "main", modelSelector{provider: "anthropic", model: "gpt-4o"}); !errors.Is(err, errModelNotConfigured) {
		t.Fatalf("mismatched pair err = %v, want errModelNotConfigured", err)
	}
	// Matching by model alone deliberately widens: a catalog model served by a
	// provider this agent has configured resolves even when the chain does not
	// list it, which is how a mid-session model switch reaches its client.
	widened, err := resolveAgentProvider(cfg, "main", modelSelector{model: "o3"})
	if err != nil || !strings.EqualFold(widened.Provider, "openai") || widened.Model != "o3" {
		t.Fatalf("widened = %#v err=%v, want o3 served by the configured openai entry", widened, err)
	}
	// Naming both halves does not widen.
	if _, err := resolveAgentProvider(cfg, "main", modelSelector{provider: "anthropic", model: "o3"}); !errors.Is(err, errModelNotConfigured) {
		t.Fatalf("mismatched pair err = %v, want errModelNotConfigured", err)
	}
	// A model no catalog provider serves has nowhere to widen to.
	if _, err := resolveAgentProvider(cfg, "main", modelSelector{model: "not-a-real-model"}); !errors.Is(err, errModelNotConfigured) {
		t.Fatalf("unknown model err = %v, want errModelNotConfigured", err)
	}
	// An unresolvable agent has no primary either.
	if _, err := resolveAgentProvider(&appcfg.Root{}, "main", modelSelector{}); !errors.Is(err, errModelNotConfigured) {
		t.Fatalf("empty config err = %v, want errModelNotConfigured", err)
	}
}

// The wrappers keep the degradation their callers depend on: an auxiliary model
// user treats "not configured" as "feature off", while an explicit user choice
// gets an error.
func TestModelResolverWrappersKeepTheirOwnFallbacks(t *testing.T) {
	empty := &appcfg.Root{}
	if client, err := NewLLMForAgentType(empty, "goal-evaluator"); client != nil || err != nil {
		t.Fatalf("NewLLMForAgentType = (%v,%v), want the feature reported as disabled", client, err)
	}
	if provider, client, err := NewLLMForAgentModel(empty, "main", "gpt-4o"); provider != "" || client != nil || err != nil {
		t.Fatalf("NewLLMForAgentModel = (%q,%v,%v), want compaction skipped", provider, client, err)
	}
	if _, err := ConfiguredModelClient(empty, "main", "openai", "gpt-4o"); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("ConfiguredModelClient err = %v, want an explicit refusal", err)
	}
}

// The descriptions the model and the catalog are handed for the subagent
// dispatch tools are the stable text the prompt prefix is built from.
// subagent_run and subagent_fanout carry two each — the provider-facing tool
// description and the catalog's — and subagent_send one both share.
func TestSubagentToolDescriptionsAreTheStableText(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
		Tools: st,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	for _, tt := range []struct {
		tool  string
		descA string
		descB string
	}{
		{
			tool:  "subagent_run",
			descA: "Run a bounded isolated agent for a subtask and return its final text output. Blocks your whole loop with no timeout until the child finishes, so peer messages wait. Reserve for short subtasks you must have back before any other step; for anything long, parallel or peer-interactive, prefer subagent_send (returns immediately and reports back on completion).",
			descB: "Use for a short, tightly bounded subtask whose result you need immediately: runs an isolated agent and returns its final text output. Blocks with no timeout and delays peer and user messages until done. For long tasks, or to stay responsive to peer messages, prefer subagent_send (returns immediately; the report arrives on its own and wakes you if your turn ended).",
		},
		{
			tool:  "subagent_send",
			descA: "Start a subagent in the background so you keep working: launches an asynchronous isolated subagent and returns immediately with task and run identifiers. The subagent reports its final result to you proactively as a message on completion (waking you even if your turn has ended). Do not chain subagent_wait right after subagent_send: continue other work or end your turn and stay responsive to peer messages.",
			descB: "Start a subagent in the background so you keep working: launches an asynchronous isolated subagent and returns immediately with task and run identifiers. The subagent reports its final result to you proactively as a message on completion (waking you even if your turn has ended). Do not chain subagent_wait right after subagent_send: continue other work or end your turn and stay responsive to peer messages.",
		},
		{
			tool:  "subagent_fanout",
			descA: "Run multiple subtasks concurrently in isolated agents and aggregate results. Returns a JSON array of results. This call blocks until all subtasks finish; to stay responsive to peer messages, prefer multiple subagent_send dispatches (returns immediately, each reports back on its own).",
			descB: "Run several independent subtasks concurrently and aggregate their results. Blocks until all subtasks finish, delaying peer messages meanwhile; for long tasks or peer responsiveness prefer multiple subagent_send dispatches instead (each returns immediately and reports back on completion).",
		},
		{
			tool:  "subagent_continue",
			descA: "Continue an existing subagent by task_id or run_id with a self-contained brief. By default blocks until the follow-up finishes; pass run_in_background=true to return immediately and run it like subagent_send (proactive report on completion, self-continuation on usage limits). Prefer run_in_background=true for non-trivial follow-ups to stay responsive to peer messages.",
			descB: "Continue an existing subagent by task_id or run_id with a self-contained brief. By default blocks until the follow-up finishes; pass run_in_background=true to return immediately and run it like subagent_send (proactive report on completion, self-continuation on usage limits). Prefer run_in_background=true for non-trivial follow-ups to stay responsive to peer messages.",
		},
	} {
		registered, ok := aToolByName(a, tt.tool)
		if !ok {
			t.Fatalf("%s is not registered", tt.tool)
		}
		if got := registered.Description(); got != tt.descA {
			t.Fatalf("%s provider description =\n%q\nwant\n%q", tt.tool, got, tt.descA)
		}
		meta, ok := st.ToolMetaByName(tt.tool)
		if !ok {
			t.Fatalf("%s has no catalog entry", tt.tool)
		}
		if meta.Description != tt.descB {
			t.Fatalf("%s catalog description =\n%q\nwant\n%q", tt.tool, meta.Description, tt.descB)
		}
	}
}

type backgroundContinueExecutor struct {
	noopSubagentExecutor
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	ends    []SubagentExecutionEnd
}

func (e *backgroundContinueExecutor) RunSubagentExec(ctx context.Context, _ SubagentExecRequest) (string, error) {
	e.started <- struct{}{}
	select {
	case <-e.release:
		return "background continuation report", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (e *backgroundContinueExecutor) SubagentExecutionEnded(_ context.Context, end SubagentExecutionEnd) {
	e.mu.Lock()
	e.ends = append(e.ends, end)
	e.mu.Unlock()
}

func (e *backgroundContinueExecutor) recordedEnds() []SubagentExecutionEnd {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]SubagentExecutionEnd(nil), e.ends...)
}

// A background subagent_continue must return as soon as the continuation's
// handle is live (surviving past the tool call's own context), run with
// AwaitedByDispatcher=false so its report arrives as a peer message and usage
// limits self-continue, and refuse invalid targets synchronously.
func TestSubagentContinueRunInBackgroundReturnsImmediately(t *testing.T) {
	t.Run("returns at once, survives parent tool context, reports unawaited end", func(t *testing.T) {
		f := newPeerFixture(t, state.ProjectTypeCoding)
		f.record(t, "task-bg-cont", "conv-bg-cont", agent.StatusOK)
		exec := &backgroundContinueExecutor{
			started: make(chan struct{}, 4),
			release: make(chan struct{}),
		}
		f.owner.SubagentExecutor = exec

		// The tool call's own context is cancelled the moment it returns; a
		// background continuation inheriting it would die before its first step.
		parentCtx, cancelTool := context.WithCancel(WithTurnInputRuntime(
			toolpkg.WithToolUseID(primaryContext("conv-bg-cont"), "call-bg-cont-1"), NewTurnInputRuntime()))
		registered, ok := aToolByName(f.agent, "subagent_continue")
		if !ok {
			t.Fatal("subagent_continue not registered")
		}
		if contMeta, ok := f.fac.Tools.ToolMetaByName("subagent_continue"); !ok ||
			!strings.Contains(string(contMeta.InputSchema), `"run_in_background"`) {
			t.Fatalf("subagent_continue schema must expose run_in_background: %#v", contMeta.InputSchema)
		}

		type outcome struct {
			text string
			err  error
		}
		returned := make(chan outcome, 1)
		go func() {
			raw, err := registered.Handle(parentCtx, `{"task_id":"task-bg-cont","message":"follow up now","run_in_background":true}`)
			text, _ := raw.(string)
			returned <- outcome{text: text, err: err}
		}()
		var ack map[string]any
		select {
		case res := <-returned:
			if res.err != nil {
				t.Fatalf("background subagent_continue: %v", res.err)
			}
			if err := json.Unmarshal([]byte(res.text), &ack); err != nil {
				t.Fatalf("decode ack: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("run_in_background=true subagent_continue blocked on the running continuation")
		}
		cancelTool()

		if ack["background"] != true {
			t.Fatalf("ack = %#v, want background=true", ack)
		}
		rec, _ := ack["record"].(map[string]any)
		if rec == nil || rec["status"] != string(agent.StatusRunning) || rec["execution_id"] == "" {
			t.Fatalf("ack record = %#v, want a running record with execution_id", rec)
		}
		if _, finished := rec["finished_at"]; finished {
			t.Fatalf("running ack record must not carry finished_at: %#v", rec)
		}

		select {
		case <-exec.started:
		case <-time.After(2 * time.Second):
			t.Fatal("background continuation never reached the executor after tool context ended")
		}
		close(exec.release) // let it finish cleanly

		wantExecID := rec["execution_id"].(string)
		deadline := time.Now().Add(3 * time.Second)
		for {
			ends := exec.recordedEnds()
			if len(ends) > 0 {
				if len(ends) != 1 || ends[0].AwaitedByDispatcher || ends[0].Err != nil ||
					ends[0].Output != "background continuation report" || ends[0].ExecutionID != wantExecID {
					t.Fatalf("end notification = %#v, want one unawaited successful end with the continuation's report", ends)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no SubagentExecutionEnded notification for the finished background continuation")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("subagent_close reaches a running background continuation", func(t *testing.T) {
		f := newPeerFixture(t, state.ProjectTypeCoding)
		f.record(t, "task-bg-close", "conv-bg-close", agent.StatusOK)
		exec := &backgroundContinueExecutor{
			started: make(chan struct{}, 4),
			release: make(chan struct{}), // never closed: only stop ends it
		}
		defer close(exec.release) // unblocks even if the assertion fails
		f.owner.SubagentExecutor = exec
		ctx := toolpkg.WithToolUseID(primaryContext("conv-bg-close"), "call-bg-close")

		_, err := f.call(t, ctx, "subagent_continue", map[string]any{
			"task_id": "task-bg-close", "message": "work", "run_in_background": true,
		})
		if err != nil {
			t.Fatalf("background continue: %v", err)
		}
		select {
		case <-exec.started:
		case <-time.After(2 * time.Second):
			t.Fatal("background continuation never started")
		}
		if _, err := f.call(t, primaryContext("conv-bg-close"), "subagent_close", map[string]any{
			"task_id": "task-bg-close",
		}); err != nil {
			t.Fatalf("subagent_close on running background continuation: %v", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for len(exec.recordedEnds()) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("background continuation did not stop when subagent_close cancelled its handle")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("preflight refusal returns synchronously", func(t *testing.T) {
		f := newPeerFixture(t, state.ProjectTypeCoding)
		_, err := f.call(t, primaryContext("conv-bg-cont"), "subagent_continue", map[string]any{
			"task_id": "task-does-not-exist", "message": "x", "run_in_background": true,
		})
		if err == nil || !strings.Contains(err.Error(), "subagent not found") {
			t.Fatalf("background continue on unknown subagent err = %v, want subagent not found", err)
		}
	})
}

func TestSubagentToolSchemasExposeSubtypeGuideToLLMAndToolMeta(t *testing.T) {
	state := toolpkg.NewState(t.TempDir())
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
		Tools: state,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}

	for _, tt := range []struct {
		toolName  string
		path      []string
		ownerPath []string
	}{
		{
			toolName: "subagent_run",
			path:     []string{"properties", "subagent_type"},
		},
		{
			toolName: "subagent_send",
			path:     []string{"properties", "subagent_type"},
		},
		{
			toolName:  "subagent_fanout",
			path:      []string{"properties", "tasks", "items", "properties", "subagent_type"},
			ownerPath: []string{"properties", "tasks", "items"},
		},
	} {
		t.Run(tt.toolName, func(t *testing.T) {
			tool, ok := aToolByName(a, tt.toolName)
			if !ok {
				t.Fatalf("%s not registered", tt.toolName)
			}
			requireSubtypeGuide(t, tool.InputSchema(), tt.path...)
			requireSubtypeOptional(t, tool.InputSchema(), tt.ownerPath...)

			meta, ok := state.ToolMetaByName(tt.toolName)
			if !ok {
				t.Fatalf("%s meta not registered", tt.toolName)
			}
			var metaSchema map[string]any
			if err := json.Unmarshal(meta.InputSchema, &metaSchema); err != nil {
				t.Fatalf("unmarshal %s meta schema: %v", tt.toolName, err)
			}
			requireSubtypeGuide(t, metaSchema, tt.path...)
			requireSubtypeOptional(t, metaSchema, tt.ownerPath...)
		})
	}
}

func requireSubtypeOptional(t *testing.T, schema map[string]any, ownerPath ...string) {
	t.Helper()
	cur := any(schema)
	for _, key := range ownerPath {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("optional owner path %v reached non-map %#v", ownerPath, cur)
		}
		cur = m[key]
	}
	owner, ok := cur.(map[string]any)
	if !ok {
		t.Fatalf("optional owner path %v = %#v", ownerPath, cur)
	}
	raw, _ := owner["required"].([]any)
	for _, item := range raw {
		if fmt.Sprint(item) == "subagent_type" {
			t.Fatalf("required at %v unexpectedly contains subagent_type: %#v", ownerPath, raw)
		}
	}
}

func requireSubtypeGuide(t *testing.T, schema map[string]any, path ...string) {
	t.Helper()
	cur := any(schema)
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("schema path %v reached non-map %#v", path, cur)
		}
		cur = m[key]
	}
	m, ok := cur.(map[string]any)
	if !ok {
		t.Fatalf("schema path %v = %#v", path, cur)
	}
	raw, ok := m["enum"].([]any)
	if !ok {
		t.Fatalf("schema path %v enum = %#v", path, m["enum"])
	}
	wantNames := agent.PublicTypeNames()
	gotNames := make([]string, 0, len(raw))
	for _, item := range raw {
		gotNames = append(gotNames, fmt.Sprint(item))
	}
	if fmt.Sprint(gotNames) != fmt.Sprint(wantNames) {
		t.Fatalf("enum = %#v, want %#v", gotNames, wantNames)
	}
	desc, _ := m["description"].(string)
	for _, want := range []string{
		"general-purpose: bounded independent implementation",
		"explore: read-only investigation",
		"plan: independent read-only critique",
		"verification: falsify or verify",
		"Omit subagent_type to fork the current agent.",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q:\n%s", want, desc)
		}
	}
}

func TestPrepareSubagentExecutionForksWhenSubtypeIsOmitted(t *testing.T) {
	fac := Factory{
		Home:  t.TempDir(),
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
		Tools: toolpkg.NewState(t.TempDir()),
	}
	for _, subtype := range []string{"", "   "} {
		prep, err := prepareSubagentExecution(context.Background(), fac, "task-id", "inspect", subtype)
		if err != nil {
			t.Fatalf("prepareSubagentExecution(%q): %v", subtype, err)
		}
		defer prep.cancel()
		defer prep.detach()
		if prep.agentKind != "fork" || prep.runtimeKind != "fork_subagent" || prep.agentType != "fork" {
			t.Fatalf("subtype %q produced kind/type/runtime = %q/%q/%q", subtype, prep.agentKind, prep.agentType, prep.runtimeKind)
		}
	}

	typed, err := prepareSubagentExecution(context.Background(), fac, "task-id", "inspect", "explore")
	if err != nil {
		t.Fatalf("prepareSubagentExecution typed: %v", err)
	}
	defer typed.cancel()
	defer typed.detach()
	if typed.agentKind != "typed" || typed.agentType != "explore" {
		t.Fatalf("typed subtype produced kind/type = %q/%q", typed.agentKind, typed.agentType)
	}

	if _, err := prepareSubagentExecution(context.Background(), fac, "task-id", "inspect", "fork"); err == nil {
		t.Fatal(`subagent_type "fork" must be rejected; omit subagent_type to fork`)
	}
	if _, err := prepareSubagentExecution(context.Background(), fac, "task-id", "inspect", "not-real"); err == nil {
		t.Fatal("unknown typed subagent succeeded")
	}
	for _, cavecrewPrivate := range []string{"cavecrew-investigator", "cavecrew-builder", "cavecrew-reviewer"} {
		if _, err := prepareSubagentExecution(context.Background(), fac, "task-id", "inspect", cavecrewPrivate); err == nil {
			t.Fatalf("general subagent tool accepted cavecrew-private subtype %q", cavecrewPrivate)
		}
	}
}

type noopSubagentExecutor struct{}

func (noopSubagentExecutor) RunSubagentExec(_ context.Context, _ SubagentExecRequest) (string, error) {
	return "", nil
}

func TestSubagentToolsRejectWhenCoordinatedExecutionCapacityZero(t *testing.T) {
	limit := 0
	cfg := &appcfg.Root{Agents: appcfg.AgentsSection{Defaults: appcfg.AgentDefaults{
		Execution: appcfg.ExecutionConfig{MaxParallelSubagents: &limit},
	}}}
	if err := guardSubagentTool(context.Background(), Factory{AppCfg: cfg}, "subagent_run"); err == nil {
		t.Fatal("subagent_run succeeded at zero capacity")
	}
}

func TestContinueSubagentExecutionAppendsUpdatedHistory(t *testing.T) {
	home := t.TempDir()
	// Factory.workspaceRoot delegates to the owner, so the owner has to resolve
	// to the same root or the seeded ledger is written where nothing reads it.
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}}}
	err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-1",
		RunID:           "child-1",
		ParentRunID:     "parent-1",
		SessionID:       "session-1",
		WorkerSessionID: "session-1",
		Task:            "research auth",
		Status:          agent.StatusOK,
		Output:          "found auth.go:12",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentType:       "fork",
		RuntimeKind:     "fork_subagent",
		DefSource:       "parent",
	})
	if err != nil {
		t.Fatalf("append history: %v", err)
	}
	executor := &fixedSubagentExecutor{output: "fixed auth.go"}
	fac.Owner.SubagentExecutor = executor
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")
	record, err := continueSubagentExecution(ctx, fac, &SubagentContinueInput{
		TaskID:  "task-1",
		Message: "apply the fix",
	})
	if err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	got, ok, err := agent.GetMerged(fac.subagentScopeRoot(), agent.Query{TaskID: "task-1", SessionID: "session-1", ParentRunID: "parent-1", Limit: 1})
	if err != nil {
		t.Fatalf("GetMerged: %v", err)
	}
	if !ok {
		t.Fatal("expected updated merged history")
	}
	if got.Output != record.Output || got.Status != agent.StatusOK {
		t.Fatalf("history not updated after continue: %+v", got)
	}
}

// A continue call's lifecycle events must speak of the continue call itself:
// its call id with its own task index (a continue dispatches one task), never
// the original dispatch's call id and index.
func TestSubagentContinueLifecycleIndexIsItsOwnCall(t *testing.T) {
	home := t.TempDir()
	notifier := &collectingUINotify{}
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}, SubagentExecutor: &fixedSubagentExecutor{output: "continued"}, Events: notifier}}
	err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-cont",
		RunID:           "child-cont",
		ParentRunID:     "parent-1",
		SessionID:       "session-1",
		WorkerSessionID: "session-1",
		Task:            "research auth",
		Status:          agent.StatusOK,
		Output:          "found auth.go:12",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentType:       "fork",
		RuntimeKind:     "fork_subagent",
		// The record was dispatched as a fanout's third task; the continue
		// call that reads it is a dispatch of its own with a single task.
		TaskIndex: 2,
	})
	if err != nil {
		t.Fatalf("append history: %v", err)
	}
	ctx := toolpkg.WithToolUseID(
		toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1"),
		"call-cont-1",
	)
	if _, err := continueSubagentExecution(ctx, fac, &SubagentContinueInput{
		TaskID:  "task-cont",
		Message: "apply the fix",
	}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	spawns := notifier.spawnMsgs()
	if len(spawns) != 1 {
		t.Fatalf("expected 1 SubagentSpawnedMsg, got %d", len(spawns))
	}
	if spawns[0].ParentToolCallID != "call-cont-1" || spawns[0].TaskIndex != 0 {
		t.Fatalf("spawn ParentToolCallID=%q TaskIndex=%d, want call-cont-1 and 0", spawns[0].ParentToolCallID, spawns[0].TaskIndex)
	}
	ends := notifier.endMsgs()
	if len(ends) != 1 {
		t.Fatalf("expected 1 SubagentEndedMsg, got %d", len(ends))
	}
	if ends[0].ParentToolCallID != "call-cont-1" || ends[0].TaskIndex != 0 {
		t.Fatalf("end ParentToolCallID=%q TaskIndex=%d, want call-cont-1 and 0", ends[0].ParentToolCallID, ends[0].TaskIndex)
	}
}

// The JSON these tools return to the model is their contract; the card facts
// are derived beside it, never reshaped through it. This pins the field sets
// so a display change cannot leak into what the model sees.
func TestSubagentToolResultsKeepTheirShape(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	notifier := &collectingUINotify{}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home, RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "done"}, Control: NewController(), Events: notifier}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{Home: home, Owner: owner}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	if err := agent.AppendHistory(Factory{Home: home}.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-shape",
		RunID:           "child-shape",
		ParentRunID:     parent.ID,
		SessionID:       "session-1",
		WorkerSessionID: "session-1",
		Task:            "keep the shape",
		Status:          agent.StatusOK,
		Output:          "done",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentType:       "fork",
		RuntimeKind:     "fork_subagent",
	}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	callCtx := toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)

	sendTool, ok := aToolByName(a, "subagent_send")
	if !ok {
		t.Fatal("subagent_send not registered")
	}
	args, err := json.Marshal(map[string]any{
		"title":         "Shape check",
		"task":          "keep the result shape",
		"subagent_type": "general-purpose",
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	out, err := sendTool.Handle(callCtx, string(args))
	if err != nil {
		t.Fatalf("subagent_send: %v", err)
	}
	var send map[string]any
	if err := json.Unmarshal([]byte(out.(string)), &send); err != nil {
		t.Fatalf("decode subagent_send result: %v", err)
	}
	wantSend := []string{
		"agent_id", "task_id", "run_id", "parent_run_id", "session_id", "worker_session_id",
		"query_source", "status", "started_at", "agent_kind", "agent_type", "runtime_kind",
	}
	if len(send) != len(wantSend) {
		t.Fatalf("subagent_send result keys = %v, want exactly %v", mapKeys(send), wantSend)
	}
	for _, key := range wantSend {
		if _, ok := send[key]; !ok {
			t.Fatalf("subagent_send result is missing %q: %v", key, mapKeys(send))
		}
	}

	contTool, ok := aToolByName(a, "subagent_continue")
	if !ok {
		t.Fatal("subagent_continue not registered")
	}
	out, err = contTool.Handle(callCtx, `{"task_id":"task-shape","message":"keep going"}`)
	if err != nil {
		t.Fatalf("subagent_continue: %v", err)
	}
	var cont map[string]any
	if err := json.Unmarshal([]byte(out.(string)), &cont); err != nil {
		t.Fatalf("decode subagent_continue result: %v", err)
	}
	if len(cont) != 1 {
		t.Fatalf("subagent_continue result keys = %v, want exactly [record]", mapKeys(cont))
	}
	if _, ok := cont["record"]; !ok {
		t.Fatalf("subagent_continue result is missing \"record\": %v", mapKeys(cont))
	}
}

// failingSubagentExecutor is the fixed executor whose next runs fail with the
// queued errors, the way a provider refusal stops a real subagent; once the
// queue is empty its runs succeed.
type failingSubagentExecutor struct {
	*fixedSubagentExecutor
	mu   sync.Mutex
	errs []error
}

func (f *failingSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	f.mu.Lock()
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	f.mu.Unlock()
	if err != nil {
		return "", err
	}
	return f.fixedSubagentExecutor.RunSubagentExec(ctx, req)
}

func (f *failingSubagentExecutor) failNext(errs ...error) {
	f.mu.Lock()
	f.errs = append(f.errs, errs...)
	f.mu.Unlock()
}

func newFailingSubagentTools(t *testing.T) (*agent.Agent, *failingSubagentExecutor, context.Context) {
	t.Helper()
	exec := &failingSubagentExecutor{fixedSubagentExecutor: &fixedSubagentExecutor{output: "probe answered"}}
	a, _, ctx := newSubagentToolsFor(t, exec)
	return a, exec, ctx
}

// newSubagentToolsFor registers the subagent tools on a main agent whose
// subagents run on exec, and returns the factory they were registered with
// and the context a call of one of them runs under.
func newSubagentToolsFor(t *testing.T, exec SubagentExecutor) (*agent.Agent, Factory, context.Context) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home, RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: exec, Control: NewController(), Events: &collectingUINotify{}}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	fac := Factory{Home: home, Owner: owner}
	if err := RegisterSubagentTool(a, fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	return a, fac, toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)
}

// stoppingSubagentExecutor is the fixed executor whose next run is stopped
// while it works, the way the agent roster's "x" stops it: through the live
// registry, by the subagent's key. The run then holds until the stop reaches
// it; once no stop is queued its runs succeed.
type stoppingSubagentExecutor struct {
	*fixedSubagentExecutor
	root string
	// endTurn, when set, ends the dispatching turn instead: every run calls it
	// and holds until that reaches it.
	endTurn func()
	mu      sync.Mutex
	stop    int
}

func (s *stoppingSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	if s.endTurn != nil {
		s.endTurn()
		<-ctx.Done()
		return "", ctx.Err()
	}
	s.mu.Lock()
	stop := s.stop > 0
	if stop {
		s.stop--
	}
	s.mu.Unlock()
	if !stop {
		return s.fixedSubagentExecutor.RunSubagentExec(ctx, req)
	}
	reg := agent.RegistryFor(s.root)
	for _, entry := range reg.List(agent.Query{Limit: -1}) {
		StopSubagent(s.root, SubagentStopTarget{TaskID: entry.TaskID}, true)
	}
	<-ctx.Done()
	return "", ctx.Err()
}

func (s *stoppingSubagentExecutor) stopNext(n int) {
	s.mu.Lock()
	s.stop += n
	s.mu.Unlock()
}

// newStoppingSubagentTools is newFailingSubagentTools with an executor whose
// runs the test can have stopped.
func newStoppingSubagentTools(t *testing.T) (*agent.Agent, *stoppingSubagentExecutor, context.Context) {
	t.Helper()
	exec := &stoppingSubagentExecutor{fixedSubagentExecutor: &fixedSubagentExecutor{output: "probe answered"}}
	a, fac, ctx := newSubagentToolsFor(t, exec)
	exec.root = fac.subagentScopeRoot()
	return a, exec, ctx
}

// A subagent the user stopped while its dispatcher awaited it is answered as
// stopped — not as a bare "context canceled", which the model read as a
// transient error and retried, restarting at once the subagent the user had
// just stopped — on each of the three calls that await one, and the card
// settles each task as cancelled.
func TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped(t *testing.T) {
	a, exec, callCtx := newStoppingSubagentTools(t)
	cardTasks := func(name, args, out string) []event.SubagentCallTask {
		t.Helper()
		var input map[string]any
		if err := json.Unmarshal([]byte(args), &input); err != nil {
			t.Fatal(err)
		}
		call, ok := toolpkg.SubagentCallFromStep(toolpkg.StepEvent{
			Kind: toolpkg.StepKindToolCompleted, ToolName: name, Input: input,
			Output: map[string]any{"output": out},
		})
		if !ok {
			t.Fatalf("%s: no card facts", name)
		}
		return call.Tasks
	}

	runTool, _ := aToolByName(a, "subagent_run")
	runArgs := `{"title":"Probe","task":"answer briefly","subagent_type":"general-purpose"}`
	exec.stopNext(1)
	out, err := runTool.Handle(callCtx, runArgs)
	if err != nil {
		t.Fatalf("subagent_run = %v, want the stop answered as a result", err)
	}
	var run map[string]any
	if err := json.Unmarshal([]byte(out.(string)), &run); err != nil {
		t.Fatal(err)
	}
	taskID, _ := run["task_id"].(string)
	if run["status"] != string(agent.StatusCancelled) || run["next"] != subagentStoppedAdvice || !strings.HasPrefix(taskID, "subagent-") {
		t.Fatalf("subagent_run result = %v", run)
	}
	if tasks := cardTasks("subagent_run", runArgs, out.(string)); len(tasks) != 1 || tasks[0].Status != "cancelled" {
		t.Fatalf("subagent_run card tasks = %+v, want one cancelled", tasks)
	}

	contTool, _ := aToolByName(a, "subagent_continue")
	contArgs := `{"task_id":"` + taskID + `","message":"keep going"}`
	exec.stopNext(1)
	out, err = contTool.Handle(callCtx, contArgs)
	if err != nil {
		t.Fatalf("subagent_continue = %v, want the stop answered as a result", err)
	}
	if !strings.Contains(out.(string), subagentStoppedAdvice) {
		t.Fatalf("subagent_continue result = %s, want the stop advice", out)
	}
	if tasks := cardTasks("subagent_continue", contArgs, out.(string)); len(tasks) != 1 || tasks[0].Status != "cancelled" {
		t.Fatalf("subagent_continue card tasks = %+v, want one cancelled", tasks)
	}

	// fail_fast does not stop the other task: a stop is not a failure.
	fanTool, _ := aToolByName(a, "subagent_fanout")
	fanArgs := `{"tasks":[{"title":"Stopped","prompt":"a","subagent_type":"general-purpose"},{"title":"Kept","prompt":"b","subagent_type":"general-purpose"}],"max_parallel":1,"fail_fast":true}`
	exec.stopNext(1)
	fanCtx := toolpkg.WithToolCompletionCapture(callCtx)
	out, err = fanTool.Handle(fanCtx, fanArgs)
	if err != nil {
		t.Fatalf("subagent_fanout = %v", err)
	}
	report := out.(string)
	for _, want := range []string{
		"2 tasks",
		"1 cancelled",
		"## [1/2] Stopped cancelled",
		"next: " + subagentStoppedAdvice,
		"## [2/2] Kept ok",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("fanout report missing %q:\n%s", want, report)
		}
	}
	// The card settles from the sidecar the tool captured beside the report,
	// the same Output the engine puts on the step event.
	captured, ok := toolpkg.ToolCompletionFromContext(fanCtx)
	if !ok {
		t.Fatal("subagent_fanout captured no tool completion")
	}
	fanInput := map[string]any{}
	if err := json.Unmarshal([]byte(fanArgs), &fanInput); err != nil {
		t.Fatal(err)
	}
	facts, ok := toolpkg.SubagentCallFromStep(toolpkg.StepEvent{
		Kind: toolpkg.StepKindToolCompleted, ToolName: "subagent_fanout",
		Input: fanInput, Output: captured.Output,
	})
	if !ok {
		t.Fatal("subagent_fanout card facts")
	}
	if len(facts.Tasks) != 2 || facts.Tasks[0].Status != "cancelled" || facts.Tasks[1].Status != "done" {
		t.Fatalf("fanout card tasks = %+v, want cancelled then done", facts.Tasks)
	}
}

// The dispatching turn ending is not a stop of its subagent: the awaited call
// still ends in the plain cancellation the turn's own abort expects.
func TestAwaitedSubagentCancelledWithItsTurnIsNotAStop(t *testing.T) {
	a, exec, callCtx := newStoppingSubagentTools(t)
	turnCtx, endTurn := context.WithCancel(callCtx)
	exec.endTurn = endTurn
	runTool, _ := aToolByName(a, "subagent_run")
	_, err := runTool.Handle(turnCtx, `{"title":"Probe","task":"answer briefly","subagent_type":"general-purpose"}`)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("subagent_run = %v, want the turn's cancellation", err)
	}
	var stopped *subagentStopped
	if errors.As(err, &stopped) {
		t.Fatal("a subagent cancelled with its turn was reported as stopped by the user")
	}
}

// usageLimitError is a provider's spent-allowance refusal with a known reset.
func usageLimitError(resetAt time.Time) error {
	return &llm.APIError{
		StatusCode: 429,
		Message:    "您已达到每周/每月使用上限，您的限额将在 2026-11-01 06:09:05 重置。",
		RateLimit:  &llm.RateLimit{Quota: true, Reason: "usage_limit_reached", ResetAt: resetAt},
	}
}

// A subagent that ran and then failed is handed to the agent that awaited it
// as an account it can act on — which task, how long it ran, why it stopped —
// and the task_id in that account is the one subagent_continue resumes.
func TestSubagentRunTellsTheDispatcherHowItsSubagentFailed(t *testing.T) {
	a, exec, callCtx := newFailingSubagentTools(t)
	resetAt := time.Date(2026, 10, 31, 22, 9, 5, 0, time.UTC)
	limit := usageLimitError(resetAt)
	exec.failNext(limit)

	runTool, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	_, err := runTool.Handle(callCtx, `{"title":"Probe","task":"answer briefly","subagent_type":"general-purpose"}`)
	if err == nil {
		t.Fatal("subagent_run succeeded, want the failure reported")
	}
	text := err.Error()
	for _, want := range []string{
		subagentFailedLead,
		"\nsubagent_type: general-purpose\n",
		"\ntitle: Probe\n",
		"\nran_for: ",
		"\nerror: " + strings.Join(strings.Fields(llm.ExplainError(limit)), " ") + "\n",
		"\nresets_at: 2026-10-31T22:09:05Z\n",
		subagentWorkKept,
		subagentContinueAdvice + " " + subagentResetAdvice,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the dispatcher's account lacks %q:\n%s", want, text)
		}
	}
	m := regexp.MustCompile(`\ntask_id: (subagent-[0-9a-f-]+)\n`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("the dispatcher's account names no task_id:\n%s", text)
	}
	taskID := m[1]

	contTool, ok := aToolByName(a, "subagent_continue")
	if !ok {
		t.Fatal("subagent_continue not registered")
	}
	// A continuation that fails again is accounted for the same way, under
	// the same task.
	exec.failNext(limit)
	_, err = contTool.Handle(callCtx, `{"task_id":"`+taskID+`","message":"keep going"}`)
	if err == nil || !strings.Contains(err.Error(), subagentFailedLead) ||
		!strings.Contains(err.Error(), "\ntask_id: "+taskID+"\n") {
		t.Fatalf("failed continuation = %v, want the same account for %s", err, taskID)
	}
	// Once the limit is gone, the same task_id picks the subagent up.
	out, err := contTool.Handle(callCtx, `{"task_id":"`+taskID+`","message":"keep going"}`)
	if err != nil {
		t.Fatalf("continuing the failed subagent: %v", err)
	}
	if !strings.Contains(out.(string), "probe answered") {
		t.Fatalf("continuation result = %s, want the subagent's answer", out)
	}
}

// A subagent that ran and then failed is handed to the agent that awaited it
// as an account it can act on whatever type it was: a plan subagent that
// failed mid-task is continued with subagent_continue and keeps its work, the
// same as any other.
func TestSubagentRunPlanFailureOffersContinuation(t *testing.T) {
	a, exec, callCtx := newFailingSubagentTools(t)
	resetAt := time.Date(2026, 10, 31, 22, 9, 5, 0, time.UTC)
	limit := usageLimitError(resetAt)
	exec.failNext(limit)

	runTool, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	_, err := runTool.Handle(callCtx, `{"title":"Planner","task":"critique the plan","subagent_type":"plan"}`)
	if err == nil {
		t.Fatal("subagent_run succeeded, want the failure reported")
	}
	text := err.Error()
	for _, want := range []string{
		subagentFailedLead,
		"\nsubagent_type: plan\n",
		"\ntitle: Planner\n",
		"\nresets_at: 2026-10-31T22:09:05Z\n",
		subagentWorkKept,
		subagentContinueAdvice + " " + subagentResetAdvice,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the dispatcher's account lacks %q:\n%s", want, text)
		}
	}
}

// subagent_fanout gives each task that ran and failed the same facts, and a
// fail_fast stop on such a task is that task's account.
func TestFanoutTellsTheDispatcherHowEachSubagentFailed(t *testing.T) {
	a, exec, callCtx := newFailingSubagentTools(t)
	resetAt := time.Date(2026, 10, 31, 22, 9, 5, 0, time.UTC)
	limit := usageLimitError(resetAt)
	fanTool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	args := `{"tasks":[{"title":"Probe","prompt":"answer briefly","subagent_type":"general-purpose"}],"max_parallel":1}`

	exec.failNext(limit)
	out, err := fanTool.Handle(callCtx, args)
	if err != nil {
		t.Fatalf("subagent_fanout: %v", err)
	}
	report := out.(string)
	for _, want := range []string{
		"## [1/1] Probe failed",
		"error: " + strings.Join(strings.Fields(llm.ExplainError(limit)), " "),
		"resets_at: 2026-10-31T22:09:05Z",
		"next: " + subagentContinueAdvice + " " + subagentResetAdvice,
		"task_id=subagent-",
		"ran_for=",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("failed task account missing %q:\n%s", want, report)
		}
	}

	exec.failNext(limit)
	_, err = fanTool.Handle(callCtx, `{"tasks":[{"title":"Probe","prompt":"answer briefly","subagent_type":"general-purpose"}],"max_parallel":1,"fail_fast":true}`)
	if err == nil || !strings.Contains(err.Error(), subagentFailedLead) {
		t.Fatalf("fail_fast error = %v, want the failed task's account", err)
	}
}

// A successful fanout task reports the time it actually ran, not the few
// microseconds between execGeneralSubagent returning and RanFor being read.
func TestFanoutReportsHowLongASuccessfulTaskRan(t *testing.T) {
	exec := &fixedSubagentExecutor{output: "probe answered", delay: 150 * time.Millisecond}
	a, _, callCtx := newSubagentToolsFor(t, exec)
	fanTool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	args := `{"tasks":[{"title":"Probe","prompt":"answer briefly","subagent_type":"general-purpose"},{"title":"Second","prompt":"answer briefly","subagent_type":"general-purpose"}],"max_parallel":2}`
	out, err := fanTool.Handle(callCtx, args)
	if err != nil {
		t.Fatalf("subagent_fanout: %v", err)
	}
	report, ok := out.(string)
	if !ok {
		t.Fatalf("subagent_fanout output = %T, want string", out)
	}
	for _, prefix := range []string{"## [1/2] Probe ok", "## [2/2] Second ok"} {
		found := false
		for _, line := range strings.Split(report, "\n") {
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			found = true
			_, ran, hasRan := strings.Cut(line, " ran_for=")
			if !hasRan {
				t.Fatalf("successful task section has no ran_for: %q", line)
			}
			d, parsed := toolpkg.ParseDuration(ran)
			if !parsed || d < 100*time.Millisecond {
				t.Fatalf("successful task has ran_for=%s, want a duration >= 100ms (parsed %v, ok=%v)", ran, d, parsed)
			}
		}
		if !found {
			t.Fatalf("report missing section %q:\n%s", prefix, report)
		}
	}
	summary := strings.SplitN(report, "\n", 2)[0]
	const summaryPrefix = "2 tasks 2 ok 0 failed "
	rest := strings.TrimPrefix(summary, summaryPrefix)
	if rest == summary {
		t.Fatalf("fanout summary line = %q, want prefix %q plus a duration", summary, summaryPrefix)
	}
	d, parsed := toolpkg.ParseDuration(rest)
	if !parsed || d < 100*time.Millisecond {
		t.Fatalf("fanout summary duration = %q, want a duration >= 100ms (parsed %v, ok=%v)", rest, d, parsed)
	}
}

// fanoutSummaryLine takes the longest parseable task duration and spells it
// the engine's own way ("1m 30s"); "<0.1s" never enters longest.
func TestFanoutSummaryLineTakesTheLongestTask(t *testing.T) {
	line := fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "1m30s"}, {OK: true, RanFor: "12s"}, {OK: false, RanFor: "<0.1s"}})
	if !strings.Contains(line, "1m 30s") {
		t.Fatalf("fanoutSummaryLine = %q, want it to contain the longest task's 1m 30s", line)
	}
	short := fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "<0.1s"}})
	if strings.Contains(short, "0.1s") {
		t.Fatalf("fanoutSummaryLine = %q, want no duration when every task reports <0.1s", short)
	}
	if toolpkg.FormatDuration(0) != "" {
		t.Fatalf("toolpkg.FormatDuration(0) = %q, want empty string", toolpkg.FormatDuration(0))
	}
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestPrepareSubagentExecutionSetsQuerySourceAndLineage(t *testing.T) {
	owner := &Runner{Deps: &Deps{}, SubagentExecutor: noopSubagentExecutor{}}
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")

	prep, err := prepareSubagentExecution(ctx, Factory{
		AgentName: "main",
		Owner:     owner,
	}, "task-1", "do work", "")
	if err != nil {
		t.Fatalf("prepareSubagentExecution: %v", err)
	}
	defer prep.cancel()

	if prep.entry.QuerySource != "agent:builtin:fork" {
		t.Fatalf("query source=%q", prep.entry.QuerySource)
	}
	if prep.entry.ParentRunID != "parent-1" {
		t.Fatalf("parent run id=%q", prep.entry.ParentRunID)
	}
	if prep.entry.SessionID != "session-1" {
		t.Fatalf("session id=%q", prep.entry.SessionID)
	}
	if prep.entry.WorkerSessionID == "" || !strings.Contains(prep.entry.WorkerSessionID, prep.entry.AgentID) {
		t.Fatalf("worker session id=%q (expected to contain agent id %q)", prep.entry.WorkerSessionID, prep.entry.AgentID)
	}
	if got := llm.PromptCacheKeyFromContext(prep.ctx); got != "session-1" {
		t.Fatalf("prompt cache key=%q want parent session", got)
	}
	parts := strings.Split(prep.entry.WorkerSessionID, ":")
	if len(parts) != 4 {
		t.Fatalf("worker session id=%q expected 4 colon-separated segments (<agent name>:<session id>:<subagent id>:<uuid>)", prep.entry.WorkerSessionID)
	}
	if prep.entry.AgentType != "fork" {
		t.Fatalf("agent type=%q", prep.entry.AgentType)
	}
	if prep.entry.RuntimeKind != "fork_subagent" {
		t.Fatalf("runtime kind=%q", prep.entry.RuntimeKind)
	}
	if prep.entry.AgentID == "" {
		t.Fatal("expected agent id")
	}
}

type fixedSubagentExecutor struct {
	mu              sync.Mutex
	output          string
	task            string
	superviseID     string
	parentRunID     string
	sessionID       string
	workerSessionID string
	subagentType    string
	model           string
	pinnedModel     string
	forkChild       bool
	hookAgentID     string
	delay           time.Duration
}

type panickingSubagentExecutor struct{}

func (panickingSubagentExecutor) RunSubagentExec(context.Context, SubagentExecRequest) (string, error) {
	panic("async boom")
}

type concurrencyRecordingSubagentExecutor struct {
	mu        sync.Mutex
	active    int
	maxActive int
	block     chan struct{}
	release   chan struct{}
}

func newConcurrencyRecordingSubagentExecutor() *concurrencyRecordingSubagentExecutor {
	return &concurrencyRecordingSubagentExecutor{
		block:   make(chan struct{}, 64),
		release: make(chan struct{}),
	}
}

func (h *concurrencyRecordingSubagentExecutor) RunSubagentExec(ctx context.Context, _ SubagentExecRequest) (string, error) {
	h.mu.Lock()
	h.active++
	if h.active > h.maxActive {
		h.maxActive = h.active
	}
	h.mu.Unlock()
	h.block <- struct{}{}
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	h.mu.Lock()
	h.active--
	h.mu.Unlock()
	return "done", nil
}

type forkCaptureLLMForTest struct {
	messages []llm.Message
	// ctx is the context the fork's own request went out on: what the run was
	// tagged with at dispatch is only real if it survives to here.
	ctx context.Context
}

func (f *forkCaptureLLMForTest) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	f.ctx = ctx
	f.messages = deepCloneMessages(messages)
	return &llm.Result{
		Message: &llm.Message{
			Role:  llm.RoleAssistant,
			Parts: []llm.ContentPart{llm.Text("fork done")},
		},
		Usage: &llm.Usage{InputTokens: 3, OutputTokens: 2},
	}, nil
}

func (h *fixedSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	if h.delay > 0 {
		time.Sleep(h.delay)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.task = req.Task
	h.superviseID = req.SuperviseRunID
	h.parentRunID = req.ParentRunID
	h.sessionID = req.SessionID
	h.workerSessionID = req.WorkerSessionID
	h.subagentType = req.SubagentType
	h.model = req.Model
	if pin, ok := SubagentModelOverrideFromContext(ctx); ok {
		h.pinnedModel = pin.Model
	}
	h.forkChild = toolpkg.IsForkChildFromContext(ctx)
	h.hookAgentID = toolpkg.HookAgentIDFromContext(ctx)
	return h.output, nil
}

func TestExecGeneralTypedSubagentWritesLifecycleToChildRun(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: &fixedSubagentExecutor{output: "child complete"}, Control: NewController()}
	// The child's lifecycle reaches the durable log through the surface the
	// runner serves; here that surface is the store itself.
	owner.Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
		_, appendErr := runSvc.AppendSessionEvent(context.Background(), state.SessionEvent{
			ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
			Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
		})
		return appendErr
	})

	res, err := execGeneralSubagent(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-1",
		"short title",
		"do work",
		"general-purpose",
		"",
	)
	if err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}
	if res.RunID == "" {
		t.Fatal("expected child run id")
	}

	run, err := runSvc.GetRun(ctx, res.RunID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != state.RunStatusDone {
		t.Fatalf("child run status=%q", run.Status)
	}

	events, err := runSvc.ListRunEvents(ctx, res.RunID, 20)
	if err != nil {
		t.Fatalf("ListRunEvents: %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("expected lifecycle events, got %d", len(events))
	}
	if events[0].Type != event.RunEventSubagentSpawned {
		t.Fatalf("first event=%q", events[0].Type)
	}
	if events[len(events)-1].Type != event.RunEventSubagentEnded {
		t.Fatalf("last event=%q", events[len(events)-1].Type)
	}
}

// TestExecGeneralSubagentExecCtxCarriesRosterKeyAsHookAgentID guards the
// live-display routing for nested (executor-dispatched) subagent tool calls. The
// shared StepHook emits per-agent tool messages keyed by HookAgentID, and the
// TUI roster/fanout are keyed by the roster key, which is the task_id the spawn
// event carries. The executor dispatch path must therefore thread the task_id as
// HookAgentID, NOT the internal uuid AgentID, or the third-level tool calls
// never route to the subagent's view.
func TestExecGeneralSubagentExecCtxCarriesRosterKeyAsHookAgentID(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	executor := &fixedSubagentExecutor{output: "child complete"}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: executor, Control: NewController()}

	if _, err := execGeneralSubagent(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-roster-key",
		"short title",
		"do work",
		"explore",
		"",
	); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}

	if executor.hookAgentID != "task-roster-key" {
		t.Fatalf("executor ctx HookAgentID=%q, want the roster task id %q so nested tool calls route to the subagent view", executor.hookAgentID, "task-roster-key")
	}
}

// ctxCaptureSubagentExecutor records the context handed to RunSubagentExec so a
// test can assert on which context values crossed the subagent boundary.
type ctxCaptureSubagentExecutor struct {
	captured context.Context
	// reached, when set, hands the captured context to the test: an
	// asynchronous dispatch runs on its own goroutine, so the test has to wait
	// for the capture instead of reading it after the call returns.
	reached chan context.Context
}

func (h *ctxCaptureSubagentExecutor) RunSubagentExec(ctx context.Context, _ SubagentExecRequest) (string, error) {
	h.captured = ctx
	if h.reached != nil {
		select {
		case h.reached <- ctx:
		default:
		}
	}
	return "ok", nil
}

// await returns the context the execution was handed, waiting for an
// asynchronous one to start.
func (h *ctxCaptureSubagentExecutor) await(t *testing.T) context.Context {
	t.Helper()
	if h.reached == nil {
		if h.captured == nil {
			t.Fatal("the subagent execution never started")
		}
		return h.captured
	}
	select {
	case captured := <-h.reached:
		return captured
	case <-time.After(10 * time.Second):
		t.Fatal("the subagent execution never started")
		return nil
	}
}

// TestSubagentContextDoesNotInheritPrimarySteerRuntime reproduces the bug
// where a user steer enqueued while a subagent is running gets drained into
// the subagent's agent loop instead of staying queued for the primary agent.
// The primary agent's TurnInputRuntime must be stripped from the context
// before it crosses into any subagent execution path.
func TestSubagentContextDoesNotInheritPrimarySteerRuntime(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	executor := &ctxCaptureSubagentExecutor{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: executor, Control: NewController()}

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("steer meant for primary agent")})
	parentCtx := WithTurnInputRuntime(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		rt,
	)

	if _, err := execGeneralSubagent(
		parentCtx,
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-steer-isolation",
		"short title",
		"do work",
		"explore",
		"",
	); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}

	if executor.captured == nil {
		t.Fatal("expected executor to capture the subagent context")
	}
	// The subagent runs under its own channel runtime now, never the primary
	// agent's: inheriting the parent's would let a user steer meant for the
	// primary agent be drained into the subagent's loop.
	if got := TurnInputRuntimeFromContext(executor.captured); got == nil {
		t.Fatal("expected the subagent context to carry its own TurnInputRuntime")
	} else if got == rt {
		t.Fatal("subagent context must not carry the primary agent's TurnInputRuntime; user steers would be drained into the subagent loop")
	}
	// The steer must still be queued for the primary agent to drain after
	// the subagent tool call returns.
	if !rt.HasSteers() {
		t.Fatal("expected user steer to remain queued for the primary agent, but it was drained")
	}
}

// TestSubagentDispatchDoesNotInheritTheDispatchTurnsSkill is the skill half of
// the boundary TestSubagentContextDoesNotInheritPrimarySteerRuntime pins for
// the steer runtime: a skill belongs to the message that selected it, never to
// the conversation that dispatched the child. A dispatching turn whose message
// wrote `/improve` must not hand that skill to the subagent it dispatched —
// the child would load it in its own worker session and inject another
// conversation's SKILL.md into every request it makes.
func TestSubagentDispatchDoesNotInheritTheDispatchTurnsSkill(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	executor := &ctxCaptureSubagentExecutor{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: executor, Control: NewController()}

	// The dispatching turn exactly as a surface builds it: the message selected
	// probe-skill, so the turn's context carries the selection and the skill it
	// already loaded.
	parentCtx := toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID)
	parentCtx = WithExplicitSkillSelection(parentCtx, "probe-skill", writeProbeSkill(t))
	parentCtx = WithExplicitSkillActivation(parentCtx, "probe-skill", probeSkillBody)

	if _, err := execGeneralSubagent(
		parentCtx,
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-skill-isolation",
		"short title",
		"do work",
		"general-purpose",
		"",
	); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}

	captured := executor.captured
	if captured == nil {
		t.Fatal("expected executor to capture the subagent context")
	}
	if selections, ok := explicitSkillSelectionsFromContext(captured); ok {
		t.Fatalf("child context still carries the dispatch turn's skill selection %v: the subagent would load and inject a SKILL.md the user selected for another conversation", selections)
	}
	if activations, ok := explicitSkillActivationsFromContext(captured); ok {
		t.Fatalf("child context still carries the dispatch turn's loaded skill %v: every subagent request would inline another conversation's SKILL.md", activations)
	}
}

// TestSubagentContinueDoesNotInheritTheDispatchTurnsSkill covers the second
// door to the same leak: the model's subagent_continue runs on the tool call's
// context, which is the dispatching turn's. A continuation must not load that
// turn's skill either — no Skill card, no activation message in its requests.
func TestSubagentContinueDoesNotInheritTheDispatchTurnsSkill(t *testing.T) {
	skillPath := writeProbeSkill(t)
	fix := newPersistenceFixture(t, "worker system", "worker answered")
	workerID := "main:conv-skillskip:worker:eeeeeeee-1111-2222-3333-444444444444"
	fix.seedWorker(t, "conv-skillskip", workerID, []llm.Message{
		llm.UserMessage(llm.Text("first directive")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")}),
	})
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-skillskip",
		AgentID:         "typed-skillskip-agent",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-skillskip",
		WorkerSessionID: workerID,
		Task:            "first directive",
		Status:          agent.StatusOK,
		Output:          "first answer",
		AgentType:       "general-purpose",
		AgentKind:       "typed",
		RuntimeKind:     "typed_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}

	var steps []toolpkg.StepEvent
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-skillskip"), "parent-1")
	ctx = toolpkg.WithStepHook(ctx, func(_ context.Context, evt toolpkg.StepEvent) { steps = append(steps, evt) })
	ctx = WithExplicitSkillSelection(ctx, "probe-skill", skillPath)

	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-skillskip", Message: "carry on"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}

	for _, evt := range steps {
		if strings.TrimSpace(evt.SkillName) != "" || evt.ToolName == "skill" {
			t.Fatalf("the continuation loaded the dispatch turn's skill (%s skill=%q): the subagent drew a Skill card for a skill its own message never selected", evt.Kind, evt.SkillName)
		}
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	carried := false
	for _, request := range requests {
		for _, msg := range request {
			if strings.Contains(msg.TextContent(), probeSkillBody) || strings.Contains(msg.TextContent(), "The user selected the") {
				t.Fatalf("a continuation request carries the dispatch turn's skill activation: %q", msg.TextContent())
			}
			if msg.TextContent() == "carry on" {
				carried = true
			}
		}
	}
	if !carried {
		t.Fatal("no request carried the continuation's own message: the run did not happen")
	}
}

// streamProbe records the run events a subagent's own stream sink republishes.
type streamProbe struct {
	assistant      []event.AssistantDeltaPayload
	reasoning      []event.ReasoningDeltaPayload
	usage          []event.UsageDeltaPayload
	toolStarted    []event.ToolCallStartedPayload
	toolCompleted  []event.ToolCallCompletedPayload
	transportRetry []event.TransportRetryPayload
	firstToken     []event.FirstTokenPayload
}

func (p *streamProbe) Publish(_ context.Context, evt event.RunEvent) error {
	switch evt.Type {
	case event.RunEventAssistantDelta:
		var m event.AssistantDeltaPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.assistant = append(p.assistant, m)
		}
	case event.RunEventReasoningDelta:
		var m event.ReasoningDeltaPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.reasoning = append(p.reasoning, m)
		}
	case event.RunEventTransportRetry:
		var m event.TransportRetryPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.transportRetry = append(p.transportRetry, m)
		}
	case event.RunEventUsageDelta:
		var m event.UsageDeltaPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.usage = append(p.usage, m)
		}
	case event.RunEventToolStarted:
		var m event.ToolCallStartedPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.toolStarted = append(p.toolStarted, m)
		}
	case event.RunEventToolCompleted:
		var m event.ToolCallCompletedPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.toolCompleted = append(p.toolCompleted, m)
		}
	case event.RunEventFirstToken:
		var m event.FirstTokenPayload
		if json.Unmarshal(evt.Payload, &m) == nil {
			p.firstToken = append(p.firstToken, m)
		}
	}
	return nil
}

// TestSubagentProviderWebSearchIsPublishedAsATaggedToolStep covers the one piece
// of a subagent's work that never becomes a tool step on its own: a
// provider-executed web search has no client-side call, so it reaches a surface
// only through the stream sink. It has to be published as the tool card every
// surface already renders, tagged with the roster key so it lands in the
// subagent's view rather than the conversation — or being detached from the
// dispatching agent's sink would simply lose it.
func TestSubagentProviderWebSearchIsPublishedAsATaggedToolStep(t *testing.T) {
	probe := &streamProbe{}
	ctx := subagentRunContext(context.Background(), nil, probe, "child-run-1", "session-1", agent.HistoryEntry{TaskID: "task-search-1"})
	sink := llm.StreamSinkFrom(ctx)
	if sink == nil || sink.OnWebSearch == nil {
		t.Fatal("subagent stream sink must report provider web search")
	}

	sink.OnWebSearch("ws-1", "", false)
	sink.OnWebSearch("ws-1", "forebrain subagent routing", true)

	if len(probe.toolStarted) != 1 {
		t.Fatalf("tool_call_started events = %#v, want one for the running search", probe.toolStarted)
	}
	started := probe.toolStarted[0]
	if started.ToolName != toolpkg.ProviderWebSearchToolName || started.ToolMeta.AgentID != "task-search-1" {
		t.Fatalf("started = %#v, want a web_search step tagged with the roster key", started)
	}
	if len(probe.toolCompleted) != 1 {
		t.Fatalf("tool_call_completed events = %#v, want one for the finished search", probe.toolCompleted)
	}
	done := probe.toolCompleted[0]
	if done.StepID != started.StepID {
		t.Fatalf("completed step id = %q, want the running step %q so the card is replaced, not duplicated", done.StepID, started.StepID)
	}
	if done.ToolMeta.AgentID != "task-search-1" || done.Description != "Searched the web for forebrain subagent routing" {
		t.Fatalf("completed = %#v, want the tagged, query-bearing summary", done)
	}

	// The direct constructor writes the facts too: the running search carries
	// its identity, the finished one its query — no family facts, since the
	// provider's answer never reaches this boundary as a result.
	facts, ok := toolpkg.ParseCardFacts(started.DisplayFacts)
	if !ok {
		t.Fatalf("started display_facts do not parse: %s", started.DisplayFacts)
	}
	if facts.Tool != toolpkg.ProviderWebSearchToolName || facts.Status != "running" {
		t.Fatalf("started facts = %+v, want a running web_search", facts)
	}
	if facts.Result == nil || facts.Result.Meta == nil || facts.Result.Web != nil {
		t.Fatalf("started facts = %+v, want the meta alone while the search runs", facts.Result)
	}
	facts, ok = toolpkg.ParseCardFacts(done.DisplayFacts)
	if !ok {
		t.Fatalf("completed display_facts do not parse: %s", done.DisplayFacts)
	}
	if facts.Status != "completed" || facts.Target != "forebrain subagent routing" {
		t.Fatalf("completed facts = %+v, want the completed search naming its query", facts)
	}
	if facts.Result == nil || facts.Result.Web == nil || facts.Result.Web.Query != "forebrain subagent routing" {
		t.Fatalf("completed facts = %+v, want the query on the web branch", facts.Result)
	}
}

// TestSubagentFirstTokenIsMeasuredOnce pins the wait a subagent view shows: the
// execution's stream sink stamps it when the model first begins answering, and
// a later turn of the same execution must not overwrite it — a resumed attempt
// keeps the wait its first answer had, the rule the main turn's FirstTokenStore
// applies. The window itself belongs to the execution: a new one starts its own
// clock and the old execution's wait is no longer readable.
func TestSubagentFirstTokenIsMeasuredOnce(t *testing.T) {
	record := agent.HistoryEntry{
		TaskID: "task-ft-once", AgentType: "general-purpose",
		WorkerSessionID: "ws-ft-once-1", SessionID: "session-1",
	}
	owner := &Runner{Deps: &Deps{}}
	fac := Factory{AgentName: "main", Home: t.TempDir(), Owner: owner}
	ch := subagentChannelFor(fac, record)
	ch.openFirstTokenWindow("exec-ft-once-1")
	probe := &streamProbe{}
	ctx := subagentRunContext(context.Background(), owner, probe, "child-run-ft-1", "session-1", record)
	sink := llm.StreamSinkFrom(ctx)
	if sink == nil || sink.OnResponseStarted == nil {
		t.Fatal("subagent stream sink must observe the model's first output")
	}

	time.Sleep(2 * time.Millisecond)
	firstTurn := false
	llm.NotifyResponseStarted(sink, &firstTurn)
	time.Sleep(2 * time.Millisecond)
	// A second turn of the same execution answers again; the wait stays the
	// first answer's.
	secondTurn := false
	llm.NotifyResponseStarted(sink, &secondTurn)

	wait := ch.firstTokenWaitOf("exec-ft-once-1")
	if wait <= 0 {
		t.Fatalf("first-token wait = %v, want a positive wait", wait)
	}
	if want := 2 * time.Millisecond; wait >= 4*want {
		t.Fatalf("first-token wait = %v, want the first answer's wait, not a later overwrite", wait)
	}
	if len(probe.firstToken) != 1 {
		t.Fatalf("first_token events = %#v, want exactly one for the execution", probe.firstToken)
	}
	ft := probe.firstToken[0]
	if ft.AgentID != subagentRosterKey(record) {
		t.Fatalf("first_token agent id = %q, want the roster key %q", ft.AgentID, subagentRosterKey(record))
	}
	if ft.FirstTokenMs != wait.Milliseconds() {
		t.Fatalf("first_token ms = %d, want the stamped wait %d", ft.FirstTokenMs, wait.Milliseconds())
	}

	// The next execution of the same channel opens its own window: the old
	// execution's wait is gone, and the new one measures from its own start.
	ch.openFirstTokenWindow("exec-ft-once-2")
	if got := ch.firstTokenWaitOf("exec-ft-once-1"); got != 0 {
		t.Fatalf("previous execution's wait = %v, want 0 once the window moved on", got)
	}
	if _, ok := ch.observeFirstToken(); !ok {
		t.Fatal("a fresh window must stamp a first token again")
	}
}

// TestSubagentEndedCarriesFirstToken pins the durable half: the ended payload
// carries the wait its channel measured, and an execution that produced no
// model output carries none — the views show no "0s" for it.
func TestSubagentEndedCarriesFirstToken(t *testing.T) {
	record := agent.HistoryEntry{
		TaskID: "task-ft-ended", AgentType: "general-purpose",
		WorkerSessionID: "ws-ft-ended-1", SessionID: "session-1", RunID: "child-run-ft-2",
		ExecutionID: "exec-ft-e1",
	}
	owner := &Runner{Deps: &Deps{}, Events: &collectingUINotify{}}
	fac := Factory{AgentName: "main", Home: t.TempDir(), Owner: owner}
	ch := subagentChannelFor(fac, record)
	ch.openFirstTokenWindow("exec-ft-e1")
	time.Sleep(2 * time.Millisecond)
	wait, ok := ch.observeFirstToken()
	if !ok || wait <= 0 {
		t.Fatalf("observeFirstToken = (%v, %v), want a stamped wait", wait, ok)
	}

	notifySubagentEndedDirect(fac, record)
	notifier := owner.Events.(*collectingUINotify)
	ends := notifier.endMsgs()
	if len(ends) != 1 {
		t.Fatalf("ended events = %d, want one", len(ends))
	}
	if ends[0].FirstTokenMs != wait.Milliseconds() {
		t.Fatalf("ended FirstTokenMs = %d, want the measured %d", ends[0].FirstTokenMs, wait.Milliseconds())
	}

	// An execution with no model output carries no wait, and a later
	// execution's window never leaks into another execution's payload.
	silent := record
	silent.ExecutionID = "exec-ft-e2"
	ch.openFirstTokenWindow("exec-ft-e2")
	notifySubagentEndedDirect(fac, silent)
	ends = notifier.endMsgs()
	if len(ends) != 2 {
		t.Fatalf("ended events = %d, want two", len(ends))
	}
	if ends[1].FirstTokenMs != 0 {
		t.Fatalf("silent execution FirstTokenMs = %d, want 0", ends[1].FirstTokenMs)
	}
}

// TestTypedSubagentDoesNotStreamThroughTheDispatchingAgentsSink guards where a
// subagent's spoken output is displayed. The surface installs one StreamSink
// for the primary conversation and it carries no AgentID, so a child that
// inherits it has its assistant and reasoning text attributed to the primary
// agent — the child's closing answer most visibly, because nothing follows it
// inside the child to flush the surface's buffer, so the whole of its text
// lands in the main transcript instead of the subagent's own view. The executor
// dispatch must hand the child a sink of its own that republishes the stream
// tagged with the roster key.
func TestTypedSubagentDoesNotStreamThroughTheDispatchingAgentsSink(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	executor := &ctxCaptureSubagentExecutor{}
	probe := &streamProbe{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: executor, Control: NewController(), Events: probe}

	// The surface's sink: what the primary conversation is rendered from.
	var parentText []string
	parentStreamed := false
	parentSink := &llm.StreamSink{
		Streamed: &parentStreamed,
		OnDelta:  func(text string) { parentText = append(parentText, text) },
	}
	parentCtx := llm.WithStreamSink(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		parentSink,
	)

	res, err := execGeneralSubagent(
		parentCtx,
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-stream-routing",
		"short title",
		"do work",
		"explore",
		"",
	)
	if err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}
	if executor.captured == nil {
		t.Fatal("expected executor to capture the subagent context")
	}
	childSink := llm.StreamSinkFrom(executor.captured)
	if childSink == nil {
		t.Fatal("subagent context carries no stream sink")
	}
	if childSink == parentSink {
		t.Fatal("subagent inherited the dispatching agent's stream sink; its assistant text would be retained in the primary transcript instead of its own view")
	}
	if childSink.Streamed == parentSink.Streamed {
		t.Fatal("subagent shares the parent turn's streamed flag; a streaming child would suppress the parent's own final message")
	}

	childSink.OnDelta("the subagent's conclusion")
	childSink.OnReasoningDelta("weighing the evidence")
	childSink.OnUsage(120, 30)

	if len(parentText) != 0 {
		t.Fatalf("subagent text reached the primary conversation sink: %q", parentText)
	}
	if len(probe.assistant) != 1 ||
		probe.assistant[0].Text != "the subagent's conclusion" ||
		probe.assistant[0].AgentID != "task-stream-routing" {
		t.Fatalf("assistant deltas = %#v, want one tagged with the roster key", probe.assistant)
	}
	if len(probe.reasoning) != 1 || probe.reasoning[0].AgentID != "task-stream-routing" {
		t.Fatalf("reasoning deltas = %#v, want one tagged with the roster key", probe.reasoning)
	}
	if len(probe.usage) != 1 || probe.usage[0].AgentID != "task-stream-routing" {
		t.Fatalf("usage deltas = %#v, want one tagged with the roster key", probe.usage)
	}
	// The events name the child's own run, which is what lets a surface attach
	// them to the subagent rather than to the turn that dispatched it.
	if probe.assistant[0].AgentID == "" || res.RunID == "" {
		t.Fatalf("expected a child run id and a tagged delta, got run=%q delta=%#v", res.RunID, probe.assistant[0])
	}
}

func TestContinueSubagentExecutionReusesChildRunAndPreviousOutput(t *testing.T) {
	home := t.TempDir()
	// Factory.workspaceRoot delegates to the owner, so the owner has to resolve
	// to the same root or the seeded ledger is written where nothing reads it.
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}}}
	err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-1",
		RunID:           "child-1",
		ParentRunID:     "parent-1",
		SessionID:       "session-1",
		WorkerSessionID: "session-1",
		Task:            "research auth",
		Status:          agent.StatusOK,
		Output:          "found auth.go:12",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentType:       "fork",
		RuntimeKind:     "fork_subagent",
		DefSource:       "parent",
	})
	if err != nil {
		t.Fatalf("append history: %v", err)
	}
	executor := &fixedSubagentExecutor{output: "fixed auth.go"}
	fac.Owner.SubagentExecutor = executor
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")

	record, err := continueSubagentExecution(ctx, fac, &SubagentContinueInput{
		TaskID:  "task-1",
		Message: "apply the fix",
	})
	if err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	if executor.superviseID != "child-1" {
		t.Fatalf("supervise id=%q", executor.superviseID)
	}
	if executor.subagentType != "" {
		t.Fatalf("subagent type=%q", executor.subagentType)
	}
	if !executor.forkChild {
		t.Fatalf("expected fork child context")
	}
	for _, want := range []string{"research auth", "found auth.go:12", "apply the fix"} {
		if !strings.Contains(executor.task, want) {
			t.Fatalf("continued prompt missing %q: %s", want, executor.task)
		}
	}
	if !strings.Contains(record.Output, "Continuation result:") || !strings.Contains(record.Output, "fixed auth.go") {
		t.Fatalf("continuation output not merged: %q", record.Output)
	}
}

func TestSubagentRunGovernedOutputUsesUnifiedContextTruncation(t *testing.T) {
	home := t.TempDir()
	toolsState := toolpkg.NewState(home)
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  home,
		Owner: &Runner{Deps: (&Deps{RunRT: runSvc}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: strings.Repeat("x\n", toolpkg.SpillThresholdBytes)}},
		Tools: toolsState,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	got, err := tool.Handle(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), `{"task":"inspect","subagent_type":"general-purpose"}`)
	if err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	payloadText, ok := got.(string)
	if !ok {
		t.Fatalf("expected string payload, got %T", got)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	output, _ := payload["output"].(string)
	// One cut, the report's own: the fixed sentence naming the path, and no
	// governor marker anywhere — the outer governor exempts subagent_run.
	// (The governor's suffix is "read_file:" with a colon; the report's own
	// sentence says "read_file," — the colon is what must never appear.)
	if !strings.Contains(output, "[report cut from ") {
		t.Fatalf("expected the report cut sentence, got %q", truncatePreviewText(output, 400))
	}
	if !strings.Contains(output, "the whole report is at ") {
		t.Fatalf("expected the full report's path, got %q", truncatePreviewText(output, 400))
	}
	if strings.Contains(output, "[tool output truncated for context:") || strings.Contains(output, "read_file:") {
		t.Fatalf("report was governed a second time: %q", truncatePreviewText(output, 400))
	}
}

func TestSubagentFanoutGovernedOutputUsesUnifiedContextTruncation(t *testing.T) {
	home := t.TempDir()
	toolsState := toolpkg.NewState(home)
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  home,
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: strings.Repeat("y\n", toolpkg.SpillThresholdBytes)}},
		Tools: toolsState,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	got, err := tool.Handle(context.Background(), `{"tasks":[{"prompt":"inspect","subagent_type":"general-purpose"}],"max_parallel":1}`)
	if err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	payloadText, ok := got.(string)
	if !ok {
		t.Fatalf("expected string payload, got %T", got)
	}
	report := payloadText
	// The three pieces of a cut report: its section header, the one cut
	// sentence, the one path — and none of the old governor's markers.
	if !strings.Contains(report, "## [1/1] inspect ok") {
		t.Fatalf("expected the task's section header, got %q", truncatePreviewText(report, 400))
	}
	if strings.Count(report, "[report cut from ") != 1 {
		t.Fatalf("expected exactly one report cut sentence, got %q", truncatePreviewText(report, 400))
	}
	if strings.Count(report, "the whole report is at ") != 1 {
		t.Fatalf("expected exactly one full report path, got %q", truncatePreviewText(report, 400))
	}
	if strings.Contains(report, "[tool output truncated for context:") || strings.Contains(report, "read_file:") {
		t.Fatalf("report was governed a second time: %q", truncatePreviewText(report, 400))
	}
}

func TestSubagentFanoutRejectsMissingOrNonPositiveMaxParallel(t *testing.T) {
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: noopSubagentExecutor{}}}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	for _, args := range []string{
		`{"tasks":[{"prompt":"inspect","subagent_type":"general-purpose"}]}`,
		`{"tasks":[{"prompt":"inspect","subagent_type":"general-purpose"}],"max_parallel":0}`,
		`{"tasks":[{"prompt":"inspect","subagent_type":"general-purpose"}],"max_parallel":-2}`,
	} {
		if _, err := tool.Handle(context.Background(), args); err == nil {
			t.Fatalf("tool.Handle(%s) succeeded, want max_parallel error", args)
		}
	}
}

func TestNewSubagentTaskIDIsUniqueUnderSimultaneousGeneration(t *testing.T) {
	// Regression: task_id was generated with time.Now().UnixNano() at each
	// dispatch site. The roster and on-disk history dedup on task_id, so two
	// subagents sharing an id collapse onto one row and the extras appear
	// stranded. Under simultaneous fanout dispatch the nanosecond clock can
	// return the same value to distinct goroutines (empirically ~every burst of
	// 8+), so the old scheme was not collision-free. This barrier releases all
	// goroutines at once — the worst case for a clock-based id — and asserts the
	// generator still hands out distinct ids.
	const n = 512
	ids := make([]string, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[i] = newSubagentTaskID()
		}(i)
	}
	close(start)
	wg.Wait()

	seen := make(map[string]struct{}, n)
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			t.Fatal("newSubagentTaskID returned empty id")
		}
		if !strings.HasPrefix(id, "subagent-") {
			t.Fatalf("task id %q missing subagent- prefix", id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate task id generated: %q", id)
		}
		seen[id] = struct{}{}
	}
}

func TestSubagentFanoutAssignsDistinctTaskIDPerTask(t *testing.T) {
	// End-to-end guard: a fanout of N tasks must persist N distinct task_ids in
	// history (which dedups on task_id). Complements the barrier test above,
	// which stresses the generator directly.
	home := t.TempDir()
	executor := &fixedSubagentExecutor{output: "ok"}
	fac := Factory{Home: home, Owner: &Runner{Deps: (&Deps{Home: home}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor}}
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}

	const n = 8
	tasks := make([]map[string]string, 0, n)
	for i := 0; i < n; i++ {
		tasks = append(tasks, map[string]string{
			"prompt":        "work",
			"subagent_type": "general-purpose",
		})
	}
	args, err := json.Marshal(map[string]any{"tasks": tasks, "max_parallel": n})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	if _, err := tool.Handle(context.Background(), string(args)); err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}

	entries, err := agent.ListHistory(fac.subagentScopeRoot(), agent.Query{Limit: 1000})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	ids := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if strings.TrimSpace(e.TaskID) == "" {
			t.Fatalf("history entry has empty task_id: %+v", e)
		}
		ids[e.TaskID] = struct{}{}
	}
	if len(ids) != n {
		t.Fatalf("distinct task_ids=%d want %d (collisions collapsed rows)", len(ids), n)
	}
}

func TestSubagentFanoutClampsLLMParallelismToGlobalMaxParallelSubagents(t *testing.T) {
	limit := 1
	executor := newConcurrencyRecordingSubagentExecutor()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	cfg := subagentsEnabledConfig()
	cfg.Agents.Defaults.Execution = appcfg.ExecutionConfig{MaxParallelSubagents: &limit}
	if err := RegisterSubagentTool(a, Factory{Owner: &Runner{Deps: (&Deps{}).WithConfig(cfg), SubagentExecutor: executor}}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	done := make(chan error, 1)
	go func() {
		_, err := tool.Handle(context.Background(), `{"tasks":[{"prompt":"one","subagent_type":"general-purpose"},{"prompt":"two","subagent_type":"general-purpose"}],"max_parallel":4}`)
		done <- err
	}()
	<-executor.block
	executor.mu.Lock()
	maxActiveWhileBlocked := executor.maxActive
	executor.mu.Unlock()
	if maxActiveWhileBlocked != 1 {
		t.Fatalf("max active while first task blocked=%d want 1", maxActiveWhileBlocked)
	}
	close(executor.release)
	if err := <-done; err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	if executor.maxActive != 1 {
		t.Fatalf("max active=%d want 1", executor.maxActive)
	}
}

func TestSubagentFanoutDoesNotApplyFixedSixteenConcurrencyCap(t *testing.T) {
	limit := 20
	executor := newConcurrencyRecordingSubagentExecutor()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	cfg := subagentsEnabledConfig()
	cfg.Agents.Defaults.Execution = appcfg.ExecutionConfig{MaxParallelSubagents: &limit}
	if err := RegisterSubagentTool(a, Factory{Owner: &Runner{Deps: (&Deps{}).WithConfig(cfg), SubagentExecutor: executor}}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	tasks := make([]map[string]string, 0, limit)
	for i := 0; i < limit; i++ {
		tasks = append(tasks, map[string]string{
			"prompt":        "work",
			"subagent_type": "general-purpose",
		})
	}
	args, err := json.Marshal(map[string]any{
		"tasks":        tasks,
		"max_parallel": limit,
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := tool.Handle(context.Background(), string(args))
		done <- err
	}()
	if got := waitForRecordedSubagentConcurrency(t, executor, limit); got != limit {
		t.Fatalf("max active=%d want %d", got, limit)
	}
	close(executor.release)
	if err := <-done; err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
}

func waitForRecordedSubagentConcurrency(t *testing.T, executor *concurrencyRecordingSubagentExecutor, want int) int {
	t.Helper()
	deadline := time.After(2 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		executor.mu.Lock()
		got := executor.maxActive
		executor.mu.Unlock()
		if got >= want {
			return got
		}
		select {
		case <-deadline:
			return got
		case <-ticker.C:
		}
	}
}

func aToolByName(a *agent.Agent, name string) (*llm.Tool, bool) {
	for _, candidate := range debuglogToolsView(a) {
		if candidate != nil && candidate.Name() == name {
			return candidate, true
		}
	}
	return nil, false
}

func TestExecGeneralForkSubagentUsesParentSnapshotAndStableForkMessages(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	forkLLM := &forkCaptureLLMForTest{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, forkLLM: forkLLM, mainCfg: AgentConfigYAML{Description: "main system"}, Control: NewController()}
	parentSnapshot := []llm.Message{
		llm.SystemMessage("rendered system"),
		llm.UserMessage(llm.Text("original user request")),
		llm.AssistantMessage(
			[]llm.ContentPart{llm.Text("assistant planning")},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":"a.go"}`}},
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "web_search", Arguments: `{"query":"auth"}`}},
		),
	}

	res, err := execGeneralSubagent(
		withForkRuntimeSnapshot(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), parentSnapshot),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-fork",
		"short title",
		"inspect auth flow",
		"",
		"",
	)
	if err != nil {
		t.Fatalf("execGeneralSubagent fork: %v", err)
	}
	if res.Output != "fork done" {
		t.Fatalf("output=%q", res.Output)
	}
	if len(forkLLM.messages) < 4 {
		t.Fatalf("fork llm messages len=%d", len(forkLLM.messages))
	}
	foundUser := false
	for _, msg := range forkLLM.messages {
		if msg.Role == llm.RoleUser && msg.TextContent() == "original user request" {
			foundUser = true
			break
		}
	}
	if !foundUser {
		t.Fatalf("original user request missing from fork snapshot: %#v", forkLLM.messages)
	}
	assistantIdx := -1
	for i, msg := range forkLLM.messages {
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) == 2 {
			assistantIdx = i
			break
		}
	}
	if assistantIdx < 0 {
		t.Fatalf("assistant tool call snapshot missing: %#v", forkLLM.messages)
	}
	// Tool-result messages (one per tool call) follow the assistant with placeholder text.
	foundCall1 := false
	foundCall2 := false
	for _, msg := range forkLLM.messages {
		if msg.Role == llm.RoleTool {
			switch msg.ToolCallID {
			case "call-1":
				if msg.TextContent() == "Fork started - processing in background" {
					foundCall1 = true
				}
			case "call-2":
				if msg.TextContent() == "Fork started - processing in background" {
					foundCall2 = true
				}
			}
		}
	}
	if !foundCall1 || !foundCall2 {
		t.Fatalf("fork child tool results missing: call-1=%v call-2=%v in %#v", foundCall1, foundCall2, forkLLM.messages)
	}
	// Last message is the user directive (boilerplate + task, no tool placeholders).
	last := forkLLM.messages[len(forkLLM.messages)-1].TextContent()
	if !strings.Contains(last, "Assigned directive:\ninspect auth flow") {
		t.Fatalf("fork child directive missing %q in %q", "Assigned directive:\ninspect auth flow", last)
	}
}

// What a subagent run is — fork or typed — is decided at dispatch and given to
// the execution together with its model, by the one constructor every path
// uses. The front fork goes through the executor rather than the detached
// spawn, and it must arrive carrying the same identity: the fork marker keeps
// plan mode's reminder addressed to a child and tags its tool cards, and the
// subagent-run marker — carried by fork and typed runs alike — is what refuses
// a nested dispatch from inside it. A typed run carries the opposite fork
// answer and the same subagent-run answer, so neither marker can be satisfied
// by tagging everything.
func TestFrontForkChildCarriesItsOwnIdentity(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	forkLLM := &forkCaptureLLMForTest{}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, forkLLM: forkLLM, mainCfg: AgentConfigYAML{Description: "main system"}, Control: NewController()}
	parentSnapshot := []llm.Message{
		llm.SystemMessage("rendered system"),
		llm.UserMessage(llm.Text("original user request")),
		llm.AssistantMessage(
			[]llm.ContentPart{llm.Text("assistant planning")},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":"a.go"}`}},
		),
	}

	if _, err := execGeneralSubagent(
		withForkRuntimeSnapshot(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), parentSnapshot),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-front-fork",
		"short title",
		"inspect auth flow",
		"",
		"",
	); err != nil {
		t.Fatalf("execGeneralSubagent fork: %v", err)
	}
	forkCtx := forkLLM.ctx
	if forkCtx == nil {
		t.Fatal("the fork's own request went out on no context")
	}
	if !toolpkg.IsForkChildFromContext(forkCtx) {
		t.Fatal("the front fork's execution was not marked as a fork child")
	}
	if !toolpkg.IsSubagentRunFromContext(forkCtx) {
		t.Fatal("the front fork's execution was not marked as a subagent run")
	}
	if err := guardSubagentTool(forkCtx, Factory{}, "subagent_run"); err == nil ||
		!strings.Contains(err.Error(), "subagent tools are only available to the primary agent") {
		t.Fatalf("a nested dispatch from the front fork child = %v, want the primary-agent-only refusal", err)
	}
	meta := toolpkg.EnrichToolMeta(forkCtx, toolpkg.ToolMeta{ToolName: "read_file"})
	if meta.AgentKind != "fork" || meta.AgentType != "fork" {
		t.Fatalf("the front fork child's tool cards are attributed %q/%q, want fork/fork", meta.AgentKind, meta.AgentType)
	}

	// The same constructor on a typed dispatch answers the other way and still
	// tags the subtype, so the fork marker is a fact about the run, not a
	// blanket tag.
	cfg := subagentCustomConfig()
	typedOwner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	typedFac := Factory{AgentName: "main", Home: typedOwner.Deps.Home, AppCfg: cfg, Owner: typedOwner}
	var typedCtx context.Context
	if _, _, err := dispatchSubagent(dispatchTestCtx(), typedFac, subagentDispatch{
		taskID:  "task-typed-identity",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			typedCtx = subagentExecContext(prep)
			return "done", nil
		},
	}); err != nil {
		t.Fatalf("dispatchSubagent typed: %v", err)
	}
	if toolpkg.IsForkChildFromContext(typedCtx) {
		t.Fatal("a typed dispatch's execution was marked as a fork child")
	}
	if !toolpkg.IsSubagentRunFromContext(typedCtx) {
		t.Fatal("a typed dispatch's execution was not marked as a subagent run")
	}
	if got := toolpkg.SubagentTypeFromContext(typedCtx); got != "repo-scout" {
		t.Fatalf("typed exec context subtype = %q, want repo-scout", got)
	}
}

// speakingLLMForTest is a model that says something — a thought and an
// answer — the way a provider does, through the stream sink the request went
// out on. A subagent's fork and a hook's agent are both driven through it.
type speakingLLMForTest struct {
	mu       sync.Mutex
	reasoned int
}

func (f *speakingLLMForTest) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	sink := llm.StreamSinkFrom(ctx)
	if sink != nil {
		if sink.OnReasoningDelta != nil {
			sink.OnReasoningDelta("the fork is thinking")
		}
		if sink.OnDelta != nil {
			sink.OnDelta("the fork's answer")
		}
	}
	f.mu.Lock()
	f.reasoned++
	f.mu.Unlock()
	return &llm.Result{
		Message: &llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text("the fork's answer")}},
		Usage:   &llm.Usage{InputTokens: 3, OutputTokens: 2},
	}, nil
}

// dispatchingTurnSinkProbe records what the dispatching turn's own stream sink
// received: the conversation's own answer and thinking, and nothing else.
type dispatchingTurnSinkProbe struct {
	mu        sync.Mutex
	reasoning []string
	deltas    []string
}

func (p *dispatchingTurnSinkProbe) sink() *llm.StreamSink {
	return &llm.StreamSink{
		OnReasoningDelta: func(text string) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.reasoning = append(p.reasoning, text)
		},
		OnDelta: func(text string) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.deltas = append(p.deltas, text)
		},
	}
}

func (p *dispatchingTurnSinkProbe) seen() (reasoning, deltas []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.reasoning...), append([]string(nil), p.deltas...)
}

// forkEventProbe records the run events a runner published.
type forkEventProbe struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (p *forkEventProbe) Publish(_ context.Context, evt event.RunEvent) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, evt)
	return nil
}

func (p *forkEventProbe) payloadsOfType(typ string) []event.RunEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []event.RunEvent
	for _, evt := range p.events {
		if evt.Type == typ {
			out = append(out, evt)
		}
	}
	return out
}

// A fork that continues speaks in its own voice. The continuation runs on the
// dispatching turn's context, so without the fork's own stream sink it
// inherits that turn's sink — one that carries no AgentID and whose deltas the
// conversation paints as its own: the child's thinking and its closing answer
// land in the main view instead of the fork's, and the child's tokens roll up
// into the dispatching run's accumulator. The fork's stream must be published
// as roster-key-tagged run events instead, the only form the surfaces route
// per agent.
func TestForkContinuationStreamsIntoItsOwnViewNotTheDispatchingTurn(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	home := t.TempDir()
	store := state.NewSessionStore(db, "main")

	// The fork's own conversation: a worker session that already holds its
	// history, so the continuation runs on that conversation rather than on
	// the stitched prompt of a record born before persistence.
	const workerSessionID = "ws-fork-cont"
	if err := store.EnsureAt(ctx, workerSessionID, "fork worker", state.SessionBirth{
		Source: state.SessionSourceSubagent, ParentSessionID: "session-1",
	}); err != nil {
		t.Fatalf("EnsureAt worker session: %v", err)
	}
	if err := store.AppendMessageSequenceForRun(ctx, workerSessionID, "", []llm.Message{
		llm.UserMessage(llm.Text("inspect auth flow")),
	}, "model", ""); err != nil {
		t.Fatalf("append worker transcript: %v", err)
	}
	// The system the fork was born with, frozen at its birth.
	if _, _, err := store.FreezeSessionPromptState(ctx, workerSessionID, forkSystemPromptKey, "frozen system"); err != nil {
		t.Fatalf("freeze fork system: %v", err)
	}

	forkLLM := &speakingLLMForTest{}
	events := &forkEventProbe{}
	owner := &Runner{
		Deps:             &Deps{Home: home, WorkspaceRoot: home, AgentName: "main", SessionStore: store, RunRT: runSvc},
		forkLLM:          forkLLM,
		mainCfg:          AgentConfigYAML{Description: "main system"},
		Control:          NewController(),
		SubagentExecutor: &fixedSubagentExecutor{},
		Events:           events,
	}
	fac := Factory{AgentName: "main", Home: home, Owner: owner}

	record := agent.HistoryEntry{
		TaskID: "task-fork-cont", AgentID: "agent-fork-cont",
		AgentKind: "fork", AgentType: "fork", RuntimeKind: "fork_subagent",
		RunID: "child-fork-cont", ParentRunID: parent.ID,
		SessionID: "session-1", WorkerSessionID: workerSessionID,
		Task: "inspect auth flow", Status: agent.StatusOK, Output: "earlier report",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
		DefSource: "parent",
	}
	if err := agent.AppendHistory(fac.subagentScopeRoot(), record); err != nil {
		t.Fatalf("append history: %v", err)
	}

	// The dispatching turn's own sink, the one the conversation paints from.
	turn := &dispatchingTurnSinkProbe{}
	turnCtx := llm.WithStreamSink(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID),
		turn.sink(),
	)

	if _, err := continueSubagentExecution(turnCtx, fac, &SubagentContinueInput{
		TaskID:  "task-fork-cont",
		Message: "continue the auth investigation",
	}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}

	if forkLLM.reasoned == 0 {
		t.Fatal("the fork's model was never called: the continuation did not run")
	}
	reasoning, deltas := turn.seen()
	if len(reasoning) != 0 || len(deltas) != 0 {
		t.Fatalf("the fork's stream reached the dispatching turn's sink: reasoning=%v deltas=%v, want none", reasoning, deltas)
	}

	rosterKey := subagentRosterKey(record)
	for _, evt := range events.payloadsOfType(event.RunEventReasoningDelta) {
		var payload event.ReasoningDeltaPayload
		if err := json.Unmarshal(evt.Payload, &payload); err != nil {
			t.Fatalf("unmarshal reasoning delta: %v", err)
		}
		if payload.AgentID != rosterKey {
			t.Fatalf("reasoning delta agent id = %q, want the roster key %q", payload.AgentID, rosterKey)
		}
	}
	for _, evt := range events.payloadsOfType(event.RunEventAssistantDelta) {
		var payload event.AssistantDeltaPayload
		if err := json.Unmarshal(evt.Payload, &payload); err != nil {
			t.Fatalf("unmarshal assistant delta: %v", err)
		}
		if payload.AgentID != rosterKey {
			t.Fatalf("assistant delta agent id = %q, want the roster key %q", payload.AgentID, rosterKey)
		}
	}
	if len(events.payloadsOfType(event.RunEventReasoningDelta)) == 0 {
		t.Fatal("the fork's thinking was published nowhere")
	}
	if len(events.payloadsOfType(event.RunEventAssistantDelta)) == 0 {
		t.Fatal("the fork's answer was published nowhere")
	}
}

func TestPrepareSubagentExecutionTypedSubtype(t *testing.T) {
	owner := &Runner{Deps: &Deps{}, SubagentExecutor: noopSubagentExecutor{}}
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")

	prep, err := prepareSubagentExecution(ctx, Factory{AgentName: "main", Owner: owner}, "task-typed", "verify project", "general-purpose")
	if err != nil {
		t.Fatalf("prepareSubagentExecution typed: %v", err)
	}
	defer prep.cancel()
	if prep.entry.AgentType != "general-purpose" {
		t.Fatalf("agent type=%q", prep.entry.AgentType)
	}
	if prep.entry.RuntimeKind != "typed_subagent" {
		t.Fatalf("runtime kind=%q", prep.entry.RuntimeKind)
	}
	if prep.entry.DefSource != "built-in" {
		t.Fatalf("definition source=%q", prep.entry.DefSource)
	}
	if prep.entry.QuerySource != "agent:builtin:general-purpose" {
		t.Fatalf("query source=%q", prep.entry.QuerySource)
	}
	if prep.entry.WorkerSessionID == "" || !strings.Contains(prep.entry.WorkerSessionID, prep.entry.AgentID) {
		t.Fatalf("worker session id=%q (expected to contain agent id %q)", prep.entry.WorkerSessionID, prep.entry.AgentID)
	}
	parts := strings.Split(prep.entry.WorkerSessionID, ":")
	if len(parts) != 4 {
		t.Fatalf("worker session id=%q expected 4 colon-separated segments (<agent name>:<session id>:<subagent id>:<uuid>)", prep.entry.WorkerSessionID)
	}
}

func TestPrepareSubagentExecutionCoordinatorDoesNotDefaultToGeneralPurposeTyped(t *testing.T) {
	owner := &Runner{Deps: &Deps{}, SubagentExecutor: noopSubagentExecutor{}}
	ctx := toolpkg.WithMode(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1"), "coordinator")

	prep, err := prepareSubagentExecution(ctx, Factory{AgentName: "main", Owner: owner}, "task-coord", "delegate work", "")
	if err != nil {
		t.Fatalf("prepareSubagentExecution: %v", err)
	}
	defer prep.cancel()
	if prep.entry.AgentKind != "fork" {
		t.Fatalf("agent kind=%q", prep.entry.AgentKind)
	}
	if prep.entry.AgentType != "fork" {
		t.Fatalf("agent type=%q", prep.entry.AgentType)
	}
	if prep.entry.RuntimeKind != "fork_subagent" {
		t.Fatalf("runtime kind=%q", prep.entry.RuntimeKind)
	}
}

// Every subagent type can be continued: the type a dispatch ran as is a label
// on the record, never a reason to refuse the next round. A real dispatch of
// each public built-in, of the two types the system dispatches, of a custom
// subagent and of a fork is followed by subagent_continue on the same task id,
// and the follow-up reaches the executor.
func TestContinueSubagentExecutionAcceptsEverySubagentType(t *testing.T) {
	newFactory := func(t *testing.T, withCustom bool) (Factory, *fixedSubagentExecutor) {
		t.Helper()
		home := t.TempDir()
		cfg := subagentsEnabledConfig()
		if withCustom {
			cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
				"main": {Primary: true, Subagents: []appcfg.SubagentConfig{{
					Name:         "repo-scout",
					Description:  "Finds the files a task touches",
					SystemPrompt: "You are repo-scout.",
					Tools:        appcfg.SubagentToolsReadOnly,
				}}},
			}
		}
		exec := &fixedSubagentExecutor{output: "round one"}
		owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), SubagentExecutor: exec}
		return Factory{AgentName: "main", Home: home, Owner: owner}, exec
	}
	dispatchCtx := func() context.Context {
		return toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")
	}
	executorTask := func(exec *fixedSubagentExecutor) string {
		exec.mu.Lock()
		defer exec.mu.Unlock()
		return exec.task
	}
	dispatch := func(t *testing.T, fac Factory, taskID, subagentType string) {
		t.Helper()
		// The public built-ins and the agent's own custom subagents resolve
		// through the model's catalog, the way subagent_run dispatches them.
		// A system type is reserved: it resolves against every built-in, the
		// way the plan reviewer dispatches its own type. A fork is the
		// dispatch with no subtype at all.
		if subagentType == "" || isSystemSubagentName(subagentType) {
			resolve := agent.ResolveSubtype
			if _, _, err := dispatchSubagent(dispatchCtx(), fac, subagentDispatch{
				taskID:  taskID,
				title:   "Probe",
				task:    "probe the type",
				subtype: subagentType,
				resolve: resolve,
				run: func(context.Context, Factory, preparedSubagent) (string, error) {
					return "round one", nil
				},
			}); err != nil {
				t.Fatalf("dispatch %q: %v", subagentType, err)
			}
			return
		}
		if _, err := execGeneralSubagent(dispatchCtx(), fac, taskID, "Probe", "probe the type", subagentType, ""); err != nil {
			t.Fatalf("dispatch %q: %v", subagentType, err)
		}
	}
	cases := []struct {
		name         string
		subagentType string
		custom       bool
	}{
		{"general-purpose", "general-purpose", false},
		{"explore", "explore", false},
		{"plan", "plan", false},
		{"verification", "verification", false},
		{"plan-reviewer", "plan-reviewer", false},
		{"goal-evaluator", "goal-evaluator", false},
		{"fork", "", false},
		{"custom", "repo-scout", true},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fac, exec := newFactory(t, tc.custom)
			taskID := fmt.Sprintf("task-continue-%d", i)
			dispatch(t, fac, taskID, tc.subagentType)
			exec.mu.Lock()
			exec.task = ""
			exec.mu.Unlock()

			final, err := continueSubagentExecution(dispatchCtx(), fac, &SubagentContinueInput{
				TaskID:  taskID,
				Message: "follow up on the report",
			})
			if err != nil {
				t.Fatalf("continueSubagentExecution on a %s record: %v", tc.name, err)
			}
			if final.Status != agent.StatusOK {
				t.Fatalf("continued record status = %q, want %q", final.Status, agent.StatusOK)
			}
			if got := executorTask(exec); !strings.Contains(got, "follow up on the report") {
				t.Fatalf("the executor did not receive the follow-up: %q", got)
			}
		})
	}

	// A record a dispatch wrote before the lifecycle key was retired still
	// carries the two keys in the ledger. Decoding ignores them, and the
	// continuation it used to refuse is accepted.
	t.Run("legacy ledger record with retired keys", func(t *testing.T) {
		fac, exec := newFactory(t, false)
		ledger := filepath.Join(fac.subagentScopeRoot(), "state", "subagent-history.jsonl")
		if err := os.MkdirAll(filepath.Dir(ledger), 0o755); err != nil {
			t.Fatalf("mkdir ledger dir: %v", err)
		}
		line := `{"task_id":"task-legacy-plan","run_id":"child-legacy-plan","parent_run_id":"parent-1","session_id":"session-1","task":"plan work","status":"ok","output":"done","started_at":10,"updated_at":20,"finished_at":20,"agent_type":"plan","agent_kind":"typed","runtime_kind":"typed_subagent","one_shot":true,"continuable":false,"definition_source":"built-in"}` + "\n"
		if err := os.WriteFile(ledger, []byte(line), 0o644); err != nil {
			t.Fatalf("write ledger: %v", err)
		}
		final, err := continueSubagentExecution(dispatchCtx(), fac, &SubagentContinueInput{
			TaskID:  "task-legacy-plan",
			Message: "address the review",
		})
		if err != nil {
			t.Fatalf("continueSubagentExecution on a pre-retirement ledger record: %v", err)
		}
		if final.Status != agent.StatusOK {
			t.Fatalf("continued record status = %q, want %q", final.Status, agent.StatusOK)
		}
		if got := executorTask(exec); !strings.Contains(got, "address the review") {
			t.Fatalf("the executor did not receive the follow-up: %q", got)
		}
	})
}

// The one-level rule, call gate: every subagent management tool refuses to
// run inside any subagent execution — a fork child, the default typed
// subagent (which has no per-type table entry at all), or a custom type —
// with the one fixed sentence. The primary agent's own context answers nil.
func TestSubagentToolsRefuseInsideSubagentRuns(t *testing.T) {
	names := subagentManagementToolNamesForTest()
	if len(names) != 8 {
		t.Fatalf("management tool name list = %v (len %d), want the eight known tools", names, len(names))
	}
	// The wraps mirror what subagentExecContext actually builds: every kind
	// carries the subagent-run marker, plus its own kind detail. The bare
	// marker row proves the structural fact alone is enough.
	kinds := map[string]func(ctx context.Context) context.Context{
		"fork child": func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithForkChild(ctx, true), true)
		},
		"general-purpose": func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithSubagentType(ctx, "general-purpose"), true)
		},
		"custom type": func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithSubagentType(ctx, "repo-scout"), true)
		},
		"structural marker": func(ctx context.Context) context.Context { return toolpkg.WithSubagentRun(ctx, true) },
	}
	for kind, wrap := range kinds {
		for _, name := range names {
			err := guardSubagentTool(wrap(context.Background()), Factory{}, name)
			if err == nil || !strings.Contains(err.Error(), "subagent tools are only available to the primary agent") {
				t.Fatalf("%s calling %s = %v, want the primary-agent-only refusal", kind, name, err)
			}
		}
	}
	// The dispatching conversation — the primary agent — is the one context
	// these tools answer to.
	if err := guardSubagentTool(context.Background(), Factory{}, "subagent_run"); err != nil {
		t.Fatalf("primary agent calling subagent_run = %v, want nil (capacity defaults above 0)", err)
	}
}

// subagentManagementToolNamesForTest pins the management tool list in test
// space: if a ninth subagent_* tool is added to subagentToolName without
// updating this list, the cross-check below fails; if it is added here without
// a guard, the refusal test above fails. Either way a new tool cannot slip
// past the one-level rule unnoticed.
func subagentManagementToolNamesForTest() []string {
	return []string{
		"subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list",
	}
}

func TestSubagentManagementNameListMatchesTheGuardList(t *testing.T) {
	for _, name := range subagentManagementToolNamesForTest() {
		if !subagentToolName(name) {
			t.Fatalf("%q is guarded in tests but missing from subagentToolName — the guards would not cover it", name)
		}
	}
}

// The one-level rule, list gate: a subagent execution never even sees the
// management tools, whatever kind it is, while every other tool survives.
func TestSubagentToolListHidesManagementTools(t *testing.T) {
	mkTools := func() []*llm.Tool {
		out := make([]*llm.Tool, 0, 9)
		for _, name := range subagentManagementToolNamesForTest() {
			out = append(out, mustSubagentStubTool(t, name))
		}
		out = append(out, mustSubagentStubTool(t, "read_file"))
		return out
	}
	for _, wrap := range []func(context.Context) context.Context{
		func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithForkChild(ctx, true), true)
		},
		func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithSubagentType(ctx, "general-purpose"), true)
		},
		func(ctx context.Context) context.Context { return toolpkg.WithSubagentRun(ctx, true) },
	} {
		got := dropSubagentManagementTools(wrap(context.Background()), mkTools())
		if len(got) != 1 || strings.TrimSpace(got[0].Name()) != "read_file" {
			names := make([]string, 0, len(got))
			for _, tl := range got {
				names = append(names, tl.Name())
			}
			t.Fatalf("subagent run tool list = %v, want only read_file", names)
		}
	}
	// The primary agent keeps the whole list.
	if got := dropSubagentManagementTools(context.Background(), mkTools()); len(got) != 9 {
		t.Fatalf("primary agent tool list lost tools: %d, want 9", len(got))
	}
}

// The one-level rule, continuation gate: a child rebuilt from its record is
// the same child, not the primary agent, so the request filter has to keep
// recognising it and leave the whole subagent_* family out of its tool list.
// Every kind is rebuilt by the same record-context function, so a built-in
// typed child, a custom typed child and a fork child are each pinned here
// against the real continuation path rather than against a hand-built context.
func TestContinuedSubagentDoesNotSeeSubagentTools(t *testing.T) {
	mkTools := func() []*llm.Tool {
		names := subagentManagementToolNamesForTest()
		out := make([]*llm.Tool, 0, len(names)+1)
		out = append(out, mustSubagentStubTool(t, "read_file"))
		for _, name := range names {
			out = append(out, mustSubagentStubTool(t, name))
		}
		return out
	}
	cases := []struct {
		name   string
		record agent.HistoryEntry
	}{
		{
			name: "built-in typed",
			record: agent.HistoryEntry{
				AgentKind:   "typed",
				AgentType:   "general-purpose",
				RuntimeKind: "typed_subagent",
				DefSource:   "built-in",
			},
		},
		{
			name: "custom typed",
			record: agent.HistoryEntry{
				AgentKind:   "typed",
				AgentType:   "repo-scout",
				RuntimeKind: "typed_subagent",
				DefSource:   "custom",
			},
		},
		{
			name: "fork",
			record: agent.HistoryEntry{
				AgentKind:   "fork",
				AgentType:   "fork",
				RuntimeKind: "fork_subagent",
				DefSource:   "parent",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			executor := &ctxCaptureSubagentExecutor{}
			fac := Factory{
				Home: home,
				Owner: &Runner{
					Deps:             (&Deps{Home: home}).WithConfig(subagentsEnabledConfig()),
					SubagentExecutor: executor,
				},
			}
			record := tc.record
			record.TaskID = "task-continued"
			record.RunID = "child-continued"
			record.ParentRunID = "parent-1"
			record.SessionID = "session-1"
			record.Task = "probe the tree"
			record.Output = "probed"
			record.Status = agent.StatusOK
			record.StartedAt = 10
			record.UpdatedAt = 20
			record.FinishedAt = 20

			ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")
			if _, _, err := continueSubagentRecord(ctx, fac, record, "carry on", nil, nil); err != nil {
				t.Fatalf("continueSubagentRecord: %v", err)
			}
			captured := executor.await(t)
			got := dropSubagentManagementTools(captured, mkTools())
			names := make([]string, 0, len(got))
			for _, tl := range got {
				names = append(names, tl.Name())
			}
			if len(got) != 1 || strings.TrimSpace(got[0].Name()) != "read_file" {
				t.Fatalf("continued child tool list = %s, want only read_file", strings.Join(names, ","))
			}
		})
	}
}

func mustSubagentStubTool(t *testing.T, name string) *llm.Tool {
	t.Helper()
	tl, err := llm.NewTool(name, "stub", func(ctx context.Context, in map[string]any) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatalf("stub tool %s: %v", name, err)
	}
	return tl
}

// The one-level rule, prepare gate: even if a caller sidestepped the call and
// list gates, a dispatch whose caller context is a subagent execution is
// refused before any worker session or run row is persisted.
func TestPrepareSubagentRefusedFromSubagentRun(t *testing.T) {
	owner := &Runner{Deps: &Deps{}, SubagentExecutor: noopSubagentExecutor{}}
	for _, wrap := range []func(context.Context) context.Context{
		func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithForkChild(ctx, true), true)
		},
		func(ctx context.Context) context.Context {
			return toolpkg.WithSubagentRun(toolpkg.WithSubagentType(ctx, "general-purpose"), true)
		},
		func(ctx context.Context) context.Context { return toolpkg.WithSubagentRun(ctx, true) },
	} {
		ctx := wrap(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1"))
		_, err := prepareSubagentExecution(ctx, Factory{AgentName: "main", Owner: owner}, "task-nested", "spawn a grandchild", "general-purpose")
		if err == nil || !strings.Contains(err.Error(), "subagent tools are only available to the primary agent") {
			t.Fatalf("prepare from a subagent run = %v, want the primary-agent-only refusal", err)
		}
	}
}

func TestSubagentQuerySourceClassification(t *testing.T) {
	if got := subagentQuerySource("fork", "fork", "parent"); got != "agent:builtin:fork" {
		t.Fatalf("fork query source=%q", got)
	}
	if got := subagentQuerySource("typed", "verification", "built-in"); got != "agent:builtin:verification" {
		t.Fatalf("typed built-in query source=%q", got)
	}
	if got := subagentQuerySource("typed", "custom-x", "user"); got != "agent:custom" {
		t.Fatalf("typed custom query source=%q", got)
	}
	if got := subagentQuerySource("", "", ""); got != "agent:default" {
		t.Fatalf("default query source=%q", got)
	}
}

func toolMiddlewareCount(t *llm.Tool) int {
	if t == nil {
		return -1
	}
	v := reflect.ValueOf(t).Elem().FieldByName("middlewares")
	if !v.IsValid() || v.Kind() != reflect.Slice || !v.CanAddr() {
		return -1
	}
	mws, _ := reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Interface().([]llm.ToolMiddleware)
	return len(mws)
}

// TestForkSubagentDoesNotMutateParentTools is a regression test for the
// subagent_fanout data race: runForkSubagent's RegisterTools callback re-used
// the parent agent's shared *llm.Tool pointers, and ToolRegistry.Add
// / toolpkg.Register append middlewares to the receiver. Concurrent fork
// subagents (subagent_fanout) therefore raced on the shared tools' middleware
// slices and corrupt tool registration, leaving subagents with no usable
// tools. The fix clones each tool before registering it with the fork agent.
func TestForkSubagentDoesNotMutateParentTools(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// Build a couple of real tools and register them through toolreg so they
	// carry the default telemetry middlewares, just like the parent's
	// loadedTools do in production.
	parentAgent, err := agent.New(&forkCaptureLLMForTest{}, "parent", "parent agent for tool registration")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *struct {
		Path string `json:"path"`
	}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool read_file: %v", err)
	}
	searchTool, err := llm.NewTool("web_search", "search", func(_ context.Context, in *struct {
		Query string `json:"query"`
	}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool web_search: %v", err)
	}
	if err := toolpkg.NewState(t.TempDir()).Register(parentAgent, readTool); err != nil {
		t.Fatalf("register read_file: %v", err)
	}
	if err := toolpkg.NewState(t.TempDir()).Register(parentAgent, searchTool); err != nil {
		t.Fatalf("register web_search: %v", err)
	}
	tools := []*llm.Tool{readTool, searchTool}
	before := map[string]int{}
	for _, tl := range tools {
		before[tl.Name()] = toolMiddlewareCount(tl)
	}

	owner := &Runner{Deps: &Deps{RunRT: runSvc}, forkLLM: &forkCaptureLLMForTest{}, mainCfg: AgentConfigYAML{Description: "main system"}, main: parentAgent, Control: NewController()}
	parentSnapshot := []llm.Message{
		llm.UserMessage(llm.Text("investigate")),
		llm.AssistantMessage(
			[]llm.ContentPart{llm.Text("planning")},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "subagent_fanout", Arguments: `{}`}},
		),
	}

	if _, err := execGeneralSubagent(
		withForkRuntimeSnapshot(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), parentSnapshot),
		Factory{AgentName: "main", Owner: owner, Home: t.TempDir()},
		"task-fork",
		"short title",
		"investigate auth flow",
		"",
		"",
	); err != nil {
		t.Fatalf("execGeneralSubagent fork: %v", err)
	}

	for _, tl := range tools {
		after := toolMiddlewareCount(tl)
		if after != before[tl.Name()] {
			t.Fatalf("%s middlware count changed: before=%d after=%d (parent tool mutated by fork subagent)", tl.Name(), before[tl.Name()], after)
		}
	}
}

// The subagent semaphore is what bounds parallel subagents, and nothing
// covered it. Its two invariants are that the size is decided once — a
// per-call resize would stop limiting anything — and that a non-positive
// capacity clamps to 1 rather than producing a zero-buffer channel, which
// would deadlock on the first send since nothing receives until a subagent
// finishes.
func TestSubagentSemaphoreSizesOnceAndClampsToOne(t *testing.T) {
	var s subagentSemaphore
	calls := 0
	ch := s.get(func() int { calls++; return 3 })
	if cap(ch) != 3 {
		t.Fatalf("capacity = %d, want 3", cap(ch))
	}
	// A later call must return the same channel without re-sizing: a fresh
	// channel per call would let unlimited subagents run.
	again := s.get(func() int { calls++; return 99 })
	if again != ch {
		t.Fatal("a second get returned a different channel; the limit would not hold across calls")
	}
	if calls != 1 {
		t.Fatalf("capacity was computed %d times, want once", calls)
	}

	for _, capacity := range []int{0, -1} {
		var z subagentSemaphore
		got := z.get(func() int { return capacity })
		if cap(got) != 1 {
			t.Fatalf("capacity %d produced a channel of size %d, want it clamped to 1 (a zero-buffer channel deadlocks)", capacity, cap(got))
		}
	}
}

// The semaphore has to actually block past its capacity, which is the whole
// point of holding it on the Runner rather than making one per call.
func TestSubagentSemaphoreBlocksBeyondCapacity(t *testing.T) {
	var s subagentSemaphore
	ch := s.get(func() int { return 2 })
	ch <- struct{}{}
	ch <- struct{}{}
	select {
	case ch <- struct{}{}:
		t.Fatal("a third slot was granted against a capacity of 2")
	default:
	}
	<-ch
	select {
	case ch <- struct{}{}:
	default:
		t.Fatal("releasing a slot did not let the next waiter through")
	}
}

// gatedSubagentExecutor suspends its first dispatch of each task the way a real
// subagent does when one of its tools hits an approval gate, and completes once
// the resume context carries the approved action id.
type gatedSubagentExecutor struct {
	mu    sync.Mutex
	calls map[string]int
}

func (h *gatedSubagentExecutor) actionIDFor(task string) string { return "action-" + task }

func (h *gatedSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	task := req.Task
	h.mu.Lock()
	if h.calls == nil {
		h.calls = map[string]int{}
	}
	h.calls[task]++
	h.mu.Unlock()
	actionID := h.actionIDFor(task)
	if toolpkg.ApprovedActionIDFromContext(ctx) == actionID {
		return "done:" + task, nil
	}
	return "", &toolpkg.RequiresActionError{
		RunID: "child-run-" + task, ActionID: actionID, ActionKind: "shell", ToolName: "shell",
	}
}

func (h *gatedSubagentExecutor) callCount(task string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[task]
}

func fanoutToolForGatedExecutor(t *testing.T, executor *gatedSubagentExecutor, st *toolpkg.State) *llm.Tool {
	t.Helper()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor},
		Tools: st,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tl, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	return tl
}

// The reported bug: three fanout children each hit a sandbox escalation, and
// every one of them was reported back as a failed task carrying the gate's
// internal error string ("tool shell: requires action: <uuid>"). Nobody was
// ever asked, and eight minutes of work was thrown away. An approval gate is a
// suspension, so with a surface able to answer it the children are resumed in
// place and the fanout completes.
func TestSubagentFanoutResolvesChildApprovalsInPlace(t *testing.T) {
	executor := &gatedSubagentExecutor{}
	st := toolpkg.NewState(t.TempDir())
	var mu sync.Mutex
	asked := []string{}
	st.SetSubagentApprovalHook(func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		mu.Lock()
		asked = append(asked, rae.ActionID)
		mu.Unlock()
		return toolpkg.WithApprovedActionID(ctx, rae.ActionID), nil
	})
	tl := fanoutToolForGatedExecutor(t, executor, st)

	got, err := tl.Handle(dispatchTestCtx(),
		`{"tasks":[{"prompt":"one","subagent_type":"general-purpose"},{"prompt":"two","subagent_type":"general-purpose"}],"max_parallel":2}`)
	if err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	report, ok := got.(string)
	if !ok {
		t.Fatalf("expected string payload, got %T", got)
	}
	for _, want := range []string{
		"## [1/2] one ok",
		"## [2/2] two ok",
		"done:one",
		"done:two",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("fanout report missing %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "error: ") {
		t.Fatalf("both tasks resumed, no task should be failed:\n%s", report)
	}
	mu.Lock()
	askedCount := len(asked)
	mu.Unlock()
	if askedCount != 2 {
		t.Fatalf("approvals asked = %d, want one per gated child", askedCount)
	}
	if executor.callCount("one") != 2 || executor.callCount("two") != 2 {
		t.Fatalf("each child must run once more after its approval, got one=%d two=%d",
			executor.callCount("one"), executor.callCount("two"))
	}
}

// With no surface able to answer in place, the gate must still travel as the
// control-flow error it is, so the dispatching agent's own tool loop suspends
// the turn. Reporting it as a task result would tell the model its subtask
// failed while an approval nobody will ever see sits on the queue.
func TestSubagentFanoutPropagatesUnansweredChildApproval(t *testing.T) {
	executor := &gatedSubagentExecutor{}
	tl := fanoutToolForGatedExecutor(t, executor, toolpkg.NewState(t.TempDir()))

	got, err := tl.Handle(dispatchTestCtx(),
		`{"tasks":[{"prompt":"one","subagent_type":"general-purpose"}],"max_parallel":1}`)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the child's requires-action error", err)
	}
	if rae.ActionID != executor.actionIDFor("one") {
		t.Fatalf("action id = %q, want the child's", rae.ActionID)
	}
	if text, ok := got.(string); ok && strings.Contains(text, "requires action") {
		t.Fatalf("the gate must not be reported as a task result: %q", text)
	}
}

// subagent_run dispatches through the same path, so a single child's gate is
// answered in place too rather than unwinding the dispatching turn.
func TestSubagentRunResolvesChildApprovalInPlace(t *testing.T) {
	executor := &gatedSubagentExecutor{}
	st := toolpkg.NewState(t.TempDir())
	st.SetSubagentApprovalHook(func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		return toolpkg.WithApprovedActionID(ctx, rae.ActionID), nil
	})
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor},
		Tools: st,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tl, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	got, err := tl.Handle(dispatchTestCtx(), `{"task":"one","subagent_type":"general-purpose"}`)
	if err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	var resp struct {
		Status string `json:"status"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(got.(string)), &resp); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if resp.Output != "done:one" {
		t.Fatalf("output = %q, want the resumed run's output", resp.Output)
	}
}

// The retry carries the fence instead of crossing it: the child restarts with
// prompt assembly, pre-hooks and possibly a compaction ahead of the replay, and
// a process that dies in that preamble has executed nothing. Crossing it here
// labelled all of that as a tool call that may already have run.
func TestRunAcrossApprovalsLeavesTheFenceToTheReplay(t *testing.T) {
	attempts := 0
	fenced := false
	approve := func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		return toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{
			BeginContinuation: func(context.Context) error {
				fenced = true
				return nil
			},
		}), nil
	}
	out, err := runAcrossApprovals(context.Background(), approve, "child-1", "subagent", func(retryCtx context.Context, _ string) (string, error) {
		attempts++
		if attempts == 1 {
			return "", &toolpkg.RequiresActionError{RunID: "child-1", ActionID: "action-1", ToolName: "shell"}
		}
		if fenced {
			t.Fatal("the durable execution fence was crossed before the replay")
		}
		if toolpkg.ToolApprovalResumeFromContext(retryCtx) == nil {
			t.Fatal("the resumed attempt lost the continuation the replay must fence")
		}
		return "done", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != "done" || attempts != 2 {
		t.Fatalf("out=%q attempts=%d", out, attempts)
	}
}

// prepareSubagentExecution was a production wrapper that only these tests
// called: it fills in an empty dispatch for the live
// prepareSubagentExecutionResolved. It lives here so the production file
// carries no unused code while the tests keep exercising the live path.

func prepareSubagentExecution(baseCtx context.Context, fac Factory, taskID, task, subagentType string) (preparedSubagent, error) {
	// Model-driven spawns may only name a public subtype; the enum on the tool
	// schema is the first gate and this is the second.
	return prepareSubagentExecutionResolved(baseCtx, fac, subagentDispatch{
		taskID:  taskID,
		task:    task,
		subtype: subagentType,
		resolve: agent.ResolvePublicSubtype,
	})
}

// usageObservingSubagentExecutor stands in for a child run's model calls: it
// opens the accumulator scope agent.Run would and records one response in it.
type usageObservingSubagentExecutor struct{}

func (usageObservingSubagentExecutor) RunSubagentExec(ctx context.Context, _ SubagentExecRequest) (string, error) {
	child := llm.NewUsageAccumulator()
	_ = llm.WithUsageAccumulator(ctx, child)
	child.ObserveUsage(llm.Usage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 900})
	return "done", nil
}

// TestSubagentUsageStaysOutOfTheDispatchingRunsAccumulator pins the run
// boundary for usage: a subagent is a run with its own persisted row, so its
// model calls must not also roll up into the accumulator of the run that
// dispatched it. Otherwise the parent's persisted total includes the child and
// every sum over the run tree — /status's session usage and cache hit rate —
// counts the child twice.
func TestSubagentUsageStaysOutOfTheDispatchingRunsAccumulator(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatal(err)
	}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: usageObservingSubagentExecutor{}, Control: NewController()}
	parentAcc := llm.NewUsageAccumulator()
	parentCtx := llm.WithUsageAccumulator(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), parentAcc)
	parentAcc.ObserveUsage(llm.Usage{InputTokens: 7, OutputTokens: 3})

	if _, err := execGeneralSubagent(parentCtx, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-1", "title", "do work", "general-purpose", ""); err != nil {
		t.Fatal(err)
	}
	if got := parentAcc.Snapshot(); got != (llm.Usage{InputTokens: 7, OutputTokens: 3}) {
		t.Fatalf("parent accumulator = %+v, want only the parent's own call", got)
	}
}

// controllerQueueCount counts the queues the controller holds, so a test can
// say that a session's queue is gone without naming the session.
func controllerQueueCount(c *Controller) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.inputs)
}

// A dispatch that fails after the child run was registered must leave the
// controller as it found it. The registration puts the child run in the
// controller and creates the worker session's queue; a path that returns
// without releasing them leaves a run the controller lists forever and a
// queue nothing ever releases.
func TestSubagentDispatchFailureReleasesTheChildRunAndItsQueue(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	workerSession := "main:conv-1:agent-1:exec-1"
	ensureRunSessions(t, db, "conv-1", workerSession)
	parent, err := runSvc.CreateRun(ctx, workerSession, "parent")
	if err != nil {
		t.Fatal(err)
	}
	// The worker session's row cannot be written: the dispatch fails at its
	// last step, after the child run was registered.
	sessionsDB, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "sessions.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	sessions := state.NewSessionStore(sessionsDB, "main")
	if err := sessionsDB.Close(); err != nil {
		t.Fatal(err)
	}
	owner := &Runner{Deps: &Deps{RunRT: runSvc, SessionStore: sessions}, SubagentExecutor: usageObservingSubagentExecutor{}, Control: NewController()}
	base := toolpkg.WithConversationSessionID(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, workerSession), parent.ID),
		"conv-1",
	)
	prep, err := prepareSubagentExecution(base, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-1", "do work", "general-purpose")
	if err == nil {
		t.Fatalf("the dispatch must fail; it returned %#v", prep)
	}
	if !strings.Contains(err.Error(), "persist subagent session") {
		t.Fatalf("error = %v, want the worker session's persistence to be the failure", err)
	}
	if live := owner.Control.LiveRuns(); len(live) != 0 {
		t.Fatalf("the failed dispatch left %d runs registered: %+v", len(live), live)
	}
	if queues := controllerQueueCount(owner.Control); queues != 0 {
		t.Fatalf("the failed dispatch left %d queues behind", queues)
	}
}

// The other side of the release: a dispatch that succeeds hands the child run
// to the caller, so it stays in the controller — and in the enumeration a
// surface reads — until the caller finishes it.
func TestSubagentDispatchKeepsTheChildRunRegistered(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	workerSession := "main:conv-1:agent-1:exec-1"
	ensureRunSessions(t, db, "conv-1", workerSession)
	parent, err := runSvc.CreateRun(ctx, workerSession, "parent")
	if err != nil {
		t.Fatal(err)
	}
	owner := &Runner{Deps: &Deps{RunRT: runSvc, SessionStore: state.NewSessionStore(db, "main")}, SubagentExecutor: usageObservingSubagentExecutor{}, Control: NewController()}
	base := toolpkg.WithConversationSessionID(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, workerSession), parent.ID),
		"conv-1",
	)
	prep, err := prepareSubagentExecution(base, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-1", "do work", "general-purpose")
	if err != nil {
		t.Fatal(err)
	}
	childRunID := strings.TrimSpace(prep.entry.RunID)
	if childRunID == "" {
		t.Fatal("the dispatch created no child run")
	}
	live := owner.Control.LiveRuns()
	if len(live) != 1 || live[0].RunID != childRunID || live[0].Kind != RunKindSubagent {
		t.Fatalf("live runs = %+v, want the child run %q", live, childRunID)
	}
	if !owner.Control.Finish(childRunID) {
		t.Fatal("finish")
	}
	if got := owner.Control.LiveRuns(); len(got) != 0 {
		t.Fatalf("a finished child run is still listed: %+v", got)
	}
}

// The persistence port is a no-op on every stand-in executor that only needs
// the dispatch itself; the persistence tests below use recording executors.
func (noopSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (panickingSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (h *concurrencyRecordingSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (h *fixedSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (h *ctxCaptureSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (h *gatedSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (usageObservingSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

// The auto-continue reporting is a no-op on every stand-in that is not the
// subject of the reporting test itself.
func (noopSubagentExecutor) SubagentExecutionStarting(context.Context, string)                    {}
func (noopSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)         {}
func (panickingSubagentExecutor) SubagentExecutionStarting(context.Context, string)               {}
func (panickingSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)    {}
func (h *concurrencyRecordingSubagentExecutor) SubagentExecutionStarting(context.Context, string) {}
func (h *concurrencyRecordingSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {
}
func (h *fixedSubagentExecutor) SubagentExecutionStarting(context.Context, string)                  {}
func (h *fixedSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)       {}
func (h *ctxCaptureSubagentExecutor) SubagentExecutionStarting(context.Context, string)             {}
func (h *ctxCaptureSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)  {}
func (h *gatedSubagentExecutor) SubagentExecutionStarting(context.Context, string)                  {}
func (h *gatedSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)       {}
func (usageObservingSubagentExecutor) SubagentExecutionStarting(context.Context, string)            {}
func (usageObservingSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {}
func (e *persistingSubagentExecutor) SubagentExecutionStarting(context.Context, string)             {}
func (e *persistingSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)  {}
func (e *snapshotReportingSubagentExecutor) SubagentExecutionStarting(context.Context, string)      {}
func (e *snapshotReportingSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {
}
func (e *channelTestExecutor) SubagentExecutionStarting(context.Context, string)                  {}
func (e *channelTestExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd)       {}
func (e *steerableSubagentExecutor) SubagentExecutionStarting(context.Context, string)            {}
func (e *steerableSubagentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {}

// scriptedRequestsLLM records every request it is sent and answers with the
// next scripted text. It stands in for the model in the persistence and
// continuation tests, which compare whole requests, not answers.
type scriptedRequestsLLM struct {
	mu       sync.Mutex
	requests [][]llm.Message
	tools    [][]*llm.Tool
	// contexts records the context each request was made under: a run's
	// identity lives there, so a test can assert which run a request spoke for.
	contexts  []context.Context
	responses []string
}

func (m *scriptedRequestsLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	cp := deepCloneMessages(msgs)
	m.mu.Lock()
	m.requests = append(m.requests, cp)
	m.tools = append(m.tools, tools)
	m.contexts = append(m.contexts, ctx)
	text := ""
	if len(m.responses) > 0 {
		idx := len(m.requests) - 1
		if idx >= len(m.responses) {
			idx = len(m.responses) - 1
		}
		text = m.responses[idx]
	}
	m.mu.Unlock()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	return &llm.Result{Message: &msg}, nil
}

func (m *scriptedRequestsLLM) gotRequests() [][]llm.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]llm.Message(nil), m.requests...)
}

func (m *scriptedRequestsLLM) gotTools() [][]*llm.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]*llm.Tool(nil), m.tools...)
}

func (m *scriptedRequestsLLM) gotContexts() []context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]context.Context(nil), m.contexts...)
}

// persistingSubagentExecutor mirrors what the composition root's executor
// does with a finished turn: it writes the result's session rows into the
// worker session and keeps the turn it was handed, so a test can assert on
// it. Its RunSubagentExec drives a real Runner over the worker session — the
// store-backed session builder and all — which is the piece pkg/process adds
// around this same call.
type persistingSubagentExecutor struct {
	runner *Runner
	llm    *scriptedRequestsLLM

	mu    sync.Mutex
	turns []SubagentTurn
}

func (e *persistingSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	task := req.Task
	workerSessionID := req.WorkerSessionID
	// Mirror the dispatch's user-message write: the same plain row a surface
	// persists before its run, which the session builder then replaces with
	// the enriched version. Rows bind no run here; the binding is covered by
	// the pkg/process tests, which drive real run rows.
	_ = e.runner.Deps.SessionStore.AppendMessageSequenceForRun(context.Background(), workerSessionID, "", []llm.Message{llm.UserMessage(llm.Text(task))}, "", "")
	res, err := e.runner.RunContent(llm.WithAgentSessionID(ctx, workerSessionID), []llm.ContentPart{llm.Text(task)})
	if err != nil {
		return "", err
	}
	return res.TextContent(), nil
}

func (e *persistingSubagentExecutor) PersistSubagentTurn(_ context.Context, turn SubagentTurn) {
	e.mu.Lock()
	e.turns = append(e.turns, turn)
	e.mu.Unlock()
	if turn.Err != nil || turn.Result == nil {
		return
	}
	_ = e.runner.Deps.SessionStore.AppendMessageSequenceForRun(context.Background(), turn.WorkerSessionID, "", turn.Result.Session, turn.Model, "")
}

func (e *persistingSubagentExecutor) recordedTurns() []SubagentTurn {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]SubagentTurn(nil), e.turns...)
}

// newPersistenceFixture builds a factory whose owner carries a session store,
// a real worker runner (session builder over the store), and a recording
// executor. Everything the persistence path needs, nothing it does not.
type persistenceFixture struct {
	fac      Factory
	store    *state.SessionStore
	home     string
	executor *persistingSubagentExecutor
	llm      *scriptedRequestsLLM
}

func newPersistenceFixture(t *testing.T, systemPrompt string, responses ...string) *persistenceFixture {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	scripted := &scriptedRequestsLLM{responses: responses}
	// The worker agent's description is what a fork of this runner inherits
	// as its system when its turn captured nothing, so it carries the same
	// system the session builder is built with.
	worker, err := agent.New(scripted, "worker", systemPrompt)
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	builder := transcriptSession{store: store, systemPrompt: systemPrompt, resolver: nil, projectInstructions: nil}
	worker.SetSessionBuilder(builder.build)
	worker.SetTracer(agent.Noop)
	executor := &persistingSubagentExecutor{llm: scripted}
	owner := &Runner{
		Deps:             &Deps{Home: home, SessionStore: store},
		main:             worker,
		SubagentExecutor: executor,
		forkLLM:          scripted,
	}
	runner := &Runner{Deps: &Deps{Home: home, SessionStore: store}, main: worker}
	executor.runner = runner
	fac := Factory{AgentName: "main", Home: home, Owner: owner}
	return &persistenceFixture{fac: fac, store: store, home: home, executor: executor, llm: scripted}
}

func (f *persistenceFixture) seedWorker(t *testing.T, conversationID, workerID string, msgs []llm.Message) {
	t.Helper()
	ctx := context.Background()
	if err := f.store.Ensure(ctx, conversationID, conversationID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.EnsureAt(ctx, workerID, workerID, state.SessionBirth{
		Source:          state.SessionSourceSubagent,
		ParentSessionID: conversationID,
	}); err != nil {
		t.Fatal(err)
	}
	if len(msgs) > 0 {
		// The seed rows stand for a finished prior execution; the run they
		// were bound to must exist, the way every persisted row's run does.
		if _, err := f.store.DB().Exec(dbx.Rebind(dbx.DialectOf(f.store.DB()),
			`INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, owner, created_at, updated_at)
			VALUES('seed-run', ?, NULL, 'prior execution', 'done', '', 1, 1)`), conversationID); err != nil {
			t.Fatal(err)
		}
		if err := f.store.AppendMessageSequenceForRun(ctx, workerID, "seed-run", msgs, "", ""); err != nil {
			t.Fatal(err)
		}
	}
}

// ensureConversation opens the dispatching conversation. Production always
// has one — it is what dispatched the subagent — so the tests that drive a
// dispatch open it before the dispatch, exactly as a surface would.
func (f *persistenceFixture) ensureConversation(t *testing.T, conversationID string) {
	t.Helper()
	if err := f.store.Ensure(context.Background(), conversationID, conversationID); err != nil {
		t.Fatal(err)
	}
}

func (f *persistenceFixture) workerRows(t *testing.T, workerID string) []llm.Message {
	t.Helper()
	rows, err := f.store.ListTranscriptMessages(context.Background(), workerID, 200)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// armForCompaction gives the fixture's owner the three things CompactionService
// reads that a dispatch never exercises on it: the summary chain, the
// transcript a summary request is rebuilt from, and the config the threshold
// and the compact prompt come from. contextTokens is the configured context
// window (unused-model is not in the catalog, so it is the whole denominator);
// zero keeps the built-in window, far above anything these fixtures store.
func (f *persistenceFixture) armForCompaction(systemPrompt string, contextTokens int, prompt string) {
	owner := f.fac.Owner
	owner.summaryLLM = f.llm
	owner.transcript = transcriptSession{store: f.store, systemPrompt: systemPrompt}
	owner.SetConfig(&appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "unused-model", APIKey: "k", BaseURL: "https://example.invalid"}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				// A constructable client for the compaction's fallback path; the
				// conversation summarizer answers before it is ever dialed.
				"main": {DefaultModel: "llm-1"},
			},
			Defaults: appcfg.AgentDefaults{ContextInject: appcfg.ContextInjectConfig{ModelContextTokens: contextTokens}},
		},
		Compact: appcfg.CompactSection{Prompt: prompt},
	})
}

// compactEventCollector keeps the run events the owner published so a test can
// assert on a compaction's routing.
type compactEventCollector struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (c *compactEventCollector) Publish(_ context.Context, evt event.RunEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, evt)
	return nil
}

func (c *compactEventCollector) compacted() []event.ContextCompactedPayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]event.ContextCompactedPayload, 0, len(c.events))
	for _, evt := range c.events {
		if evt.Type != event.RunEventContextCompacted {
			continue
		}
		var payload event.ContextCompactedPayload
		if json.Unmarshal(evt.Payload, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

func messageTexts(rows []llm.Message) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Role+"|"+row.TextContent())
	}
	return out
}

// TestForkSubagentWritesItsInheritedPrefixAndItsWork pins the fork half of
// the persistence: the inherited prefix and the instruction land in the
// worker session the moment the fork has them, the fork's answer lands when
// it finishes, and the system the fork ran on is the one frozen at birth —
// the exact bytes a continuation replays.
func TestForkSubagentWritesItsInheritedPrefixAndItsWork(t *testing.T) {
	fix := newPersistenceFixture(t, "parent system", "fork answer")
	parentMsgs := []llm.Message{
		llm.UserMessage(llm.Text("parent question")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "search", Arguments: "{}"}}),
	}
	fix.ensureConversation(t, "conv-fork")
	ctx := withForkRuntimeSnapshot(llm.WithAgentSessionID(context.Background(), "conv-fork"), parentMsgs)
	ctx = toolpkg.WithRunID(ctx, "parent-run-1")
	res, err := execGeneralSubagent(ctx, fix.fac, "task-fork", "dig", "look into it", "", "")
	if err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}
	if res.Output != "fork answer" {
		t.Fatalf("output = %q, want the scripted answer", res.Output)
	}
	var workerID string
	for _, turn := range fix.executor.recordedTurns() {
		workerID = turn.WorkerSessionID
	}
	if workerID == "" {
		t.Fatal("the fork persisted no turn")
	}
	// The worker session holds the inherited prefix (the parent request minus
	// its system), the instruction, and the fork's own answer.
	rows := fix.workerRows(t, workerID)
	// The inherited prefix is the parent snapshot minus its system: the user
	// turn and the assistant tool_calls, then the cloned call with its
	// placeholder result, the instruction, and finally the fork's answer.
	wantRoles := []string{
		llm.RoleUser,
		llm.RoleAssistant,
		llm.RoleAssistant,
		llm.RoleTool,
		llm.RoleUser,
		llm.RoleAssistant,
	}
	if len(rows) != len(wantRoles) {
		t.Fatalf("worker session rows = %v, want %d rows", messageTexts(rows), len(wantRoles))
	}
	for i, role := range wantRoles {
		if rows[i].Role != role {
			t.Fatalf("worker session row %d = %q, want role %q", i, messageTexts(rows)[i], role)
		}
	}
	if !strings.Contains(rows[4].TextContent(), "look into it") {
		t.Fatalf("directive row = %q, want the fork's instruction", rows[4].TextContent())
	}
	if rows[5].TextContent() != "fork answer" {
		t.Fatalf("answer row = %q, want the scripted answer", rows[5].TextContent())
	}
	// The system the fork's first request carried is frozen for the life of
	// the fork, and it is the request's own system text.
	frozen, ok, err := fix.store.SessionPromptState(context.Background(), workerID, forkSystemPromptKey)
	if err != nil || !ok {
		t.Fatalf("frozen system = %q ok=%v err=%v", frozen, ok, err)
	}
	if frozen != "parent system" {
		t.Fatalf("frozen system = %q, want the owning system the fork inherited", frozen)
	}
}

// TestForkSubagentFirstRequestIsUnchangedByPersistence is the fork golden
// test: persistence is an observer of RunFork, so the first request must be
// byte for byte the request the same inputs produce without any of it. The
// baseline calls RunFork directly — the same params the dispatch builds,
// minus OnInitialMessages and the post-run persist.
func TestForkSubagentFirstRequestIsUnchangedByPersistence(t *testing.T) {
	parentMsgs := []llm.Message{
		llm.UserMessage(llm.Text("parent question")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "search", Arguments: "{}"}}),
	}
	task := "look into it"

	// Baseline: RunFork alone, over the same captured request and directive.
	baselineLLM := &scriptedRequestsLLM{responses: []string{"fork answer"}}
	if _, err := RunFork(context.Background(), RunParams{
		LLM: baselineLLM,
		CacheSafe: &CacheSafeParams{
			SystemPrompt:         "parent system",
			RenderedSystemPrompt: "parent system",
			ParentMessages:       deepCloneMessages(parentMsgs),
		},
		PromptMessages: mustBuildForkedMessages(t, task, parentMsgs[len(parentMsgs)-1]),
		CanUseTool:     func(string) bool { return true },
		AgentBaseName:  "subagent",
		AgentType:      "fork",
		AgentID:        "agent-golden",
		WorkspaceRoot:  t.TempDir(),
		SessionID:      "conv-golden",
		ForkLabel:      "subagent",
		RegisterTools:  func(*ToolRegistry) error { return nil },
	}); err != nil {
		t.Fatalf("baseline RunFork: %v", err)
	}

	// After: the full fork dispatch, birth, freeze, OnInitialMessages and
	// persist included.
	fix := newPersistenceFixture(t, "parent system", "fork answer")
	fix.ensureConversation(t, "conv-golden")
	ctx := withForkRuntimeSnapshot(llm.WithAgentSessionID(context.Background(), "conv-golden"), parentMsgs)
	ctx = toolpkg.WithRunID(ctx, "parent-run-1")
	if _, err := execGeneralSubagent(ctx, fix.fac, "task-golden", "dig", task, "", ""); err != nil {
		t.Fatalf("dispatched fork: %v", err)
	}

	base := baselineLLM.gotRequests()
	after := fix.llm.gotRequests()
	if len(base) == 0 || len(after) == 0 {
		t.Fatalf("requests captured: baseline %d, dispatched %d", len(base), len(after))
	}
	before, err := json.Marshal(base[0])
	if err != nil {
		t.Fatal(err)
	}
	afterBytes, err := json.Marshal(after[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(afterBytes) {
		t.Fatalf("first fork request changed byte for byte:\nbefore: %s\nafter:  %s", before, afterBytes)
	}
}

func mustBuildForkedMessages(t *testing.T, directive string, parentAssistant llm.Message) []llm.Message {
	t.Helper()
	msgs, err := BuildForkedMessages(directive, parentAssistant)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// TestTypedContinuationReplaysTheWorkerConversation pins the continuation on
// the conversation the subagent already had: the follow-up goes in verbatim
// and the request the continuation sends is the previous execution's
// conversation plus one user message — never the stitched prompt.
func TestTypedContinuationReplaysTheWorkerConversation(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "picking it up again")
	workerID := "main:conv-replay:worker:cccccccc-1111-2222-3333-444444444444"
	fix.seedWorker(t, "conv-replay", workerID, []llm.Message{
		llm.UserMessage(llm.Text("investigate the bug")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("it was the lock")}),
	})
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-replay",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-replay",
		WorkerSessionID: workerID,
		Task:            "investigate the bug",
		Status:          agent.StatusOK,
		Output:          "it was the lock",
		AgentType:       "explore",
		AgentKind:       "typed",
		RuntimeKind:     "typed_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-replay"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-replay", Message: "continue"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	want := []string{
		llm.RoleSystem + "|worker system",
		llm.RoleUser + "|investigate the bug",
		llm.RoleAssistant + "|it was the lock",
		llm.RoleUser + "|continue",
	}
	if got := messageTexts(requests[0]); len(got) != len(want) {
		t.Fatalf("continuation request = %v, want the previous conversation plus the message", got)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("continuation request row %d = %q, want %q", i, got[i], want[i])
			}
		}
	}
	for _, row := range requests[0] {
		if strings.Contains(row.TextContent(), "Continue the existing worker task") {
			t.Fatalf("continuation request carries the stitched legacy prompt: %q", row.TextContent())
		}
	}
}

// TestContinuationFindsADispatchFromAnEarlierTurn pins the cross-turn
// continuation: a subagent dispatched in one turn is addressed by its task id
// when a later turn continues it. The lookup stays scoped to the conversation,
// never to the turn that is asking — the asking turn's run id is not the
// subagent's parent run, and filtering on it made every cross-turn
// subagent_continue answer "subagent not found" (plan 002's real-device run
// hit exactly that).
func TestContinuationFindsADispatchFromAnEarlierTurn(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "on it")
	workerID := "main:conv-cross:worker:ffff0000-1111-2222-3333-444444444444"
	fix.seedWorker(t, "conv-cross", workerID, []llm.Message{
		llm.UserMessage(llm.Text("investigate")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("the lock")}),
	})
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-cross",
		RunID:           "seed-run",
		ParentRunID:     "turn-1-run",
		SessionID:       "conv-cross",
		WorkerSessionID: workerID,
		Task:            "investigate",
		Status:          agent.StatusOK,
		Output:          "the lock",
		AgentType:       "explore",
		AgentKind:       "typed",
		RuntimeKind:     "typed_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	// The asking turn is a later one: its run id is not the subagent's parent.
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-cross"), "turn-2-run"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-cross", Message: "go on"}); err != nil {
		t.Fatalf("cross-turn continuation: %v", err)
	}
}

// TestContinuationOfALegacySubagentSeedsItsWorkerSession pins the treatment
// of existing data: a record born before persistence has an empty worker
// session, so its first continuation runs on the stitched prompt — which
// becomes the session's first user message — and its next continuation
// speaks to the conversation like any new subagent.
func TestContinuationOfALegacySubagentSeedsItsWorkerSession(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "on it", "done again")
	workerID := "main:conv-legacy:worker:dddddddd-1111-2222-3333-444444444444"
	// A record born before persistence: no worker session row at all.
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-legacy",
		RunID:           "legacy-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-legacy",
		WorkerSessionID: workerID,
		Task:            "look into it",
		Status:          agent.StatusOK,
		Output:          "partial finding",
		AgentType:       "explore",
		AgentKind:       "typed",
		RuntimeKind:     "typed_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	fix.ensureConversation(t, "conv-legacy")
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-legacy"), "parent-1"), "call-1")
	first, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-legacy", Message: "keep going"})
	if err != nil {
		t.Fatalf("first continuation: %v", err)
	}
	// The first continuation's input is the stitched prompt, and the seeding
	// executor mirrors the composition root: that prompt is now the worker
	// session's first user row.
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the first continuation sent no request")
	}
	stitched := requests[0][len(requests[0])-1].TextContent()
	if !strings.Contains(stitched, "Continue the existing worker task") ||
		!strings.Contains(stitched, "look into it") ||
		!strings.Contains(stitched, "partial finding") ||
		!strings.Contains(stitched, "keep going") {
		t.Fatalf("first continuation input = %q, want the stitched prompt", stitched)
	}
	rows := fix.workerRows(t, workerID)
	if len(rows) == 0 || rows[0].Role != llm.RoleUser || rows[0].TextContent() != stitched {
		t.Fatalf("worker session rows = %v, want the stitched prompt as the first row", messageTexts(rows))
	}
	// The second continuation speaks to the conversation: verbatim message.
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-legacy", Message: "and then"}); err != nil {
		t.Fatalf("second continuation: %v", err)
	}
	requests = fix.llm.gotRequests()
	if len(requests) < 2 {
		t.Fatal("the second continuation sent no request")
	}
	second := requests[len(requests)-1]
	if last := second[len(second)-1]; last.Role != llm.RoleUser || last.TextContent() != "and then" {
		t.Fatalf("second continuation input = %q, want the message verbatim", last.TextContent())
	}
	if first.Output == "" {
		t.Fatal("the continuation produced no output")
	}
}

// TestForkContinuationReplaysItsOwnPrefixByteForByte pins the fork's
// continuation (decision D6): the system it was born with and the transcript
// it holds are replayed as the inherited prefix, so the continuation's
// request is the previous request plus the message — and the sidechain log
// keeps one copy per message, not a second full history.
func TestForkContinuationReplaysItsOwnPrefixByteForByte(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "continuing")
	workerID := "main:conv-forkcont:worker:eeeeeeee-1111-2222-3333-444444444444"
	fix.seedWorker(t, "conv-forkcont", workerID, []llm.Message{
		llm.UserMessage(llm.Text("forked directive")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("fork finding")}),
	})
	if _, _, err := fix.store.FreezeSessionPromptState(context.Background(), workerID, forkSystemPromptKey, "frozen fork system"); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-forkcont",
		AgentID:         "fork-cont-agent",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-forkcont",
		WorkerSessionID: workerID,
		Task:            "forked directive",
		Status:          agent.StatusOK,
		Output:          "fork finding",
		AgentType:       "fork",
		AgentKind:       "fork",
		RuntimeKind:     "fork_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-forkcont"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-forkcont", Message: "go on"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	request := requests[len(requests)-1]
	// A fork's request is its transcript plus the message: the fork agent's
	// session builder replays the worker session alone (the frozen system is
	// the prefix the fork's client holds). What the byte-for-byte rule needs
	// is that the continuation's request is the previous request plus the
	// message, which this shape pins.
	want := []string{
		llm.RoleUser + "|forked directive",
		llm.RoleAssistant + "|fork finding",
		llm.RoleUser + "|go on",
	}
	if got := messageTexts(request); len(got) != len(want) {
		t.Fatalf("fork continuation request = %v, want the transcript and the message", got)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("fork continuation request row %d = %q, want %q", i, got[i], want[i])
			}
		}
	}
	if frozen, ok, err := fix.store.SessionPromptState(context.Background(), workerID, forkSystemPromptKey); err != nil || !ok || frozen != "frozen fork system" {
		t.Fatalf("frozen system = %q ok=%v err=%v, want the birth value still frozen", frozen, ok, err)
	}
	// The sidechain log carries the continuation's new message only: the
	// inherited history must not be written into it a second time.
	sidechain := SidechainFilePath(fix.fac.workspaceRoot(), "conv-forkcont", "subagent", "fork-cont-agent")
	raw, err := os.ReadFile(sidechain)
	if err != nil {
		t.Fatalf("sidechain log: %v", err)
	}
	// One copy per message: the continuation appends its new user message and
	// its answer, and never the inherited history a second time.
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "go on") || !strings.Contains(lines[1], "continuing") {
		t.Fatalf("sidechain log has %d lines, want the new message and the answer only: %q", len(lines), raw)
	}
}

// A continuation whose message selected a skill loads it: the fork goes through
// RunFork rather than the runner's RunContent, so the activation has to be put
// in front of the message here. It stays out of the stored transcript — it is
// rebuilt from its selection, never replayed from the database.
//
// The selection belongs to the user's follow-up message, and
// subagentResumeAttempt is the owner that hands it over — not the dispatching
// turn's context, which a continuation built from the record must never read
// (TestSubagentContinueDoesNotInheritTheDispatchTurnsSkill).
func TestForkContinuationLoadsTheSkillItsMessageSelected(t *testing.T) {
	skillPath := writeProbeSkill(t)
	fix := newPersistenceFixture(t, "worker system", "continuing")
	workerID := "main:conv-forkskill:worker:dddddddd-5555-6666-7777-888888888888"
	fix.seedWorker(t, "conv-forkskill", workerID, []llm.Message{
		llm.UserMessage(llm.Text("forked directive")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("fork finding")}),
	})
	if _, _, err := fix.store.FreezeSessionPromptState(context.Background(), workerID, forkSystemPromptKey, "frozen fork system"); err != nil {
		t.Fatal(err)
	}
	record := agent.HistoryEntry{
		TaskID:          "task-forkskill",
		AgentID:         "fork-skill-agent",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-forkskill",
		WorkerSessionID: workerID,
		Task:            "forked directive",
		Status:          agent.StatusOK,
		Output:          "fork finding",
		AgentType:       "fork",
		AgentKind:       "fork",
		RuntimeKind:     "fork_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), record); err != nil {
		t.Fatal(err)
	}
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-forkskill"), "parent-1"), "call-1")
	resume := subagentResumeAttempt(fix.fac, record, Input{Text: "go on"}, []SkillSelection{{Name: "probe-skill", Path: skillPath}})
	if _, err := resume(ctx); err != nil {
		t.Fatalf("subagentResumeAttempt: %v", err)
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	request := requests[len(requests)-1]
	if len(request) < 2 {
		t.Fatalf("fork continuation request = %v, want the activation and the message", messageTexts(request))
	}
	activation, message := request[len(request)-2], request[len(request)-1]
	if !activation.IsMeta || !strings.Contains(activation.TextContent(), probeSkillBody) {
		t.Fatalf("message before the continuation = %q, want the skill activation", activation.TextContent())
	}
	if message.Role != llm.RoleUser || message.TextContent() != "go on" {
		t.Fatalf("last request row = %q, want the continuation's message", message.TextContent())
	}
	stored, err := fix.store.ListTranscriptMessages(context.Background(), workerID, 200)
	if err != nil {
		t.Fatalf("stored transcript: %v", err)
	}
	for _, msg := range stored {
		if strings.Contains(msg.TextContent(), probeSkillBody) {
			t.Fatalf("the activation was persisted: %q", msg.TextContent())
		}
	}
}

// TestForkSubagentContinuationCompactsFirstWhenItNoLongerFits is the fork half
// of the pre-turn compaction: a fork whose worker session has crossed the
// auto-compact threshold compacts before its new user message is written, so
// the boundary predates the new turn, the new turn rides on it, and the
// compaction reports itself under the fork's roster key. The fork's own LLM
// chain carries no mid-turn checkpoint, so the one boundary in the session is
// the pre-turn one.
func TestForkSubagentContinuationCompactsFirstWhenItNoLongerFits(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "fork compaction summary", "continuation answer")
	fix.armForCompaction("worker system", 1000, "")
	workerID := "main:conv-forkpt:worker:aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeffff"
	detail := strings.Repeat("detail ", 1200)
	fix.seedWorker(t, "conv-forkpt", workerID, []llm.Message{
		llm.UserMessage(llm.Text(detail)),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("fork finding")}),
	})
	if _, _, err := fix.store.FreezeSessionPromptState(context.Background(), workerID, forkSystemPromptKey, "frozen fork system"); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-forkpt",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-forkpt",
		WorkerSessionID: workerID,
		Task:            "forked directive",
		Status:          agent.StatusOK,
		Output:          "fork finding",
		AgentType:       "fork",
		AgentKind:       "fork",
		RuntimeKind:     "fork_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	events := &compactEventCollector{}
	fix.fac.Owner.Events = events
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-forkpt"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-forkpt", Message: "go on"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}

	// Exactly one compaction — the pre-turn one — filed under the roster key.
	compacted := events.compacted()
	if len(compacted) != 1 {
		t.Fatalf("compaction events = %d, want the single pre-turn compaction", len(compacted))
	}
	if compacted[0].AgentID != "task-forkpt" {
		t.Fatalf("compaction AgentID = %q, want the roster key %q", compacted[0].AgentID, "task-forkpt")
	}
	boundaryID, _, err := fix.store.LatestCompactBoundary(context.Background(), workerID)
	if err != nil {
		t.Fatal(err)
	}
	if boundaryID <= 0 {
		t.Fatal("the worker session has no compaction boundary")
	}
	// The boundary predates the new user turn: the rows are the compacted
	// history, then the new turn, then the answer.
	rows := fix.workerRows(t, workerID)
	want := []string{llm.RoleUser, llm.RoleUser, llm.RoleUser, llm.RoleAssistant}
	if len(rows) != len(want) {
		t.Fatalf("worker session rows = %v, want %v", messageTexts(rows), want)
	}
	for i, role := range want {
		if rows[i].Role != role {
			t.Fatalf("worker session rows = %v, want roles %v", messageTexts(rows), want)
		}
	}
	if !strings.Contains(rows[1].TextContent(), "fork compaction summary") {
		t.Fatalf("summary row = %q, want the scripted summary", rows[1].TextContent())
	}
	if rows[2].TextContent() != "go on" {
		t.Fatalf("new turn row = %q, want the continuation message after the boundary", rows[2].TextContent())
	}
	// The continuation's request rides on the boundary: the compacted
	// history, then the new turn. (The fork's system is the agent's own, not
	// a message row — the summary request is where the frozen bytes show.)
	requests := fix.llm.gotRequests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the summary request and the continuation request", len(requests))
	}
	got := messageTexts(requests[1])
	wantRequest := []string{
		llm.RoleUser + "|" + detail,
		llm.RoleUser + "|Another language model",
		llm.RoleUser + "|go on",
	}
	if len(got) != len(wantRequest) {
		t.Fatalf("continuation request = %v, want the compacted context plus the message", got)
	}
	for i := range wantRequest {
		if i == 1 {
			if !strings.HasPrefix(got[i], llm.RoleUser+"|Another language model") {
				t.Fatalf("continuation request row %d = %q, want the summary checkpoint", i, got[i])
			}
			continue
		}
		if got[i] != wantRequest[i] {
			t.Fatalf("continuation request row %d = %q, want %q", i, got[i], wantRequest[i])
		}
	}
}

// compactSummaryInstruction is the closing instruction assembly appends to
// every summary request; pinned here so the byte-for-byte comparison below
// states the whole request.
const compactSummaryInstruction = "Reply with the summary itself as plain text. Do not call any tools."

// TestSubagentManualCompactionReusesTheSubagentsPrefix pins the cache contract
// of a manual /compact run from a subagent's view: the summary request is the
// subagent's own next request — the same system, the same conversation, the
// same tools — plus the summary instruction, so it hits the prefix the
// subagent's requests already cached.
func TestSubagentManualCompactionReusesTheSubagentsPrefix(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "typed continuation answer", "typed compaction summary")
	fix.armForCompaction("worker system", 0, "summarize the typed conversation")
	workerID := "main:conv-tmanual:worker:aaaaaaaa-bbbb-cccc-dddd-eeeeeeee1111"
	fix.seedWorker(t, "conv-tmanual", workerID, []llm.Message{
		llm.UserMessage(llm.Text("investigate the bug")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("it was the lock")}),
	})
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-tmanual",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-tmanual",
		WorkerSessionID: workerID,
		Task:            "investigate the bug",
		Status:          agent.StatusOK,
		Output:          "it was the lock",
		AgentType:       "explore",
		AgentKind:       "typed",
		RuntimeKind:     "typed_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-tmanual"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-tmanual", Message: "continue"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	lastRun := requests[len(requests)-1]

	record, ok, err := agent.GetMerged(fix.fac.subagentScopeRoot(), agent.Query{SessionID: "conv-tmanual", TaskID: "task-tmanual"})
	if err != nil || !ok {
		t.Fatalf("seed record: ok=%v err=%v", ok, err)
	}
	subCtx := subagentRecordContext(context.Background(), fix.fac, record, SubagentModelOverride{})
	if worker := record.WorkerSessionID; worker != workerID {
		t.Fatalf("worker session = %q, want %q", worker, workerID)
	}
	if _, err := CompactionService(fix.fac.Owner, fix.store).ManualCompactSession(subCtx, workerID, "manual"); err != nil {
		t.Fatalf("ManualCompactSession: %v", err)
	}

	all := fix.llm.gotRequests()
	summary := all[len(all)-1]
	if len(summary) == 0 || summary[len(summary)-1].Role != llm.RoleUser ||
		!strings.HasPrefix(summary[len(summary)-1].TextContent(), "summarize the typed conversation") {
		t.Fatalf("summary request ends with %v, want the summary instruction", summary[len(summary)-1])
	}
	// The request before the instruction is the subagent's own request, byte
	// for byte: the same system, the same conversation, the same order. (The
	// fixture's typed executor returns the run's text without persisting the
	// answer row the real executor writes, so the last request and the
	// summary share their tail exactly as the plan words it.)
	want := append(append([]llm.Message(nil), lastRun...),
		llm.UserMessage(llm.Text("summarize the typed conversation\n\n"+compactSummaryInstruction)),
	)
	assertMessagesJSONEqual(t, "typed summary request", summary, want)
	// The tools the summary request carries are the ones the run's requests
	// carried — the same table, so the same cached prefix.
	runTools := fix.llm.gotTools()[len(requests)-1]
	summaryTools := fix.llm.gotTools()[len(all)-1]
	if strings.Join(toolNames(runTools), ",") != strings.Join(toolNames(summaryTools), ",") {
		t.Fatalf("summary tools %v differ from the run's %v", toolNames(summaryTools), toolNames(runTools))
	}
}

// TestForkSubagentManualCompactionReusesItsFrozenPrefix is the fork twin: the
// summary request opens with the system frozen at the fork's birth — not the
// conversation's — and carries the fork's own conversation, so it reuses the
// prefix the fork's requests cached.
func TestForkSubagentManualCompactionReusesItsFrozenPrefix(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "fork continuation answer", "fork compaction summary")
	fix.armForCompaction("worker system", 0, "summarize the fork conversation")
	workerID := "main:conv-fmanual:worker:aaaaaaaa-bbbb-cccc-dddd-eeeeeeee2222"
	fix.seedWorker(t, "conv-fmanual", workerID, []llm.Message{
		llm.UserMessage(llm.Text("forked directive")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("fork finding")}),
	})
	if _, _, err := fix.store.FreezeSessionPromptState(context.Background(), workerID, forkSystemPromptKey, "frozen fork system"); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-fmanual",
		RunID:           "seed-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-fmanual",
		WorkerSessionID: workerID,
		Task:            "forked directive",
		Status:          agent.StatusOK,
		Output:          "fork finding",
		AgentType:       "fork",
		AgentKind:       "fork",
		RuntimeKind:     "fork_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-fmanual"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-fmanual", Message: "go on"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the continuation sent no request")
	}
	lastRun := requests[len(requests)-1]
	// The fork's own requests carry no system row — the agent holds it — so
	// the frozen system is pinned on the summary request below, where the
	// summarizer's head carries it explicitly.

	record, ok, err := agent.GetMerged(fix.fac.subagentScopeRoot(), agent.Query{SessionID: "conv-fmanual", TaskID: "task-fmanual"})
	if err != nil || !ok {
		t.Fatalf("seed record: ok=%v err=%v", ok, err)
	}
	subCtx := subagentRecordContext(context.Background(), fix.fac, record, SubagentModelOverride{})
	worker := workerID
	// The fork executor persists its answer, so the summary request is the
	// fork's last request plus that answer and the instruction. The answer
	// row is taken from the store before the compaction replaces it — the
	// re-read form the summarizer itself starts from — so the comparison is
	// byte for byte, round-trip included.
	persisted := fix.workerRows(t, workerID)
	if len(persisted) == 0 || persisted[len(persisted)-1].Role != llm.RoleAssistant ||
		persisted[len(persisted)-1].TextContent() != "fork continuation answer" {
		t.Fatalf("worker rows = %v, want the persisted continuation answer last", messageTexts(persisted))
	}
	if _, err := CompactionService(fix.fac.Owner, fix.store).ManualCompactSession(subCtx, worker, "manual"); err != nil {
		t.Fatalf("ManualCompactSession: %v", err)
	}

	all := fix.llm.gotRequests()
	summary := all[len(all)-1]
	if summary[0].Role != llm.RoleSystem || summary[0].TextContent() != "frozen fork system" {
		t.Fatalf("summary request opens with %v, want the frozen fork system", summary[0])
	}
	want := append([]llm.Message{llm.SystemMessage("frozen fork system")}, lastRun...)
	want = append(want,
		persisted[len(persisted)-1],
		llm.UserMessage(llm.Text("summarize the fork conversation\n\n"+compactSummaryInstruction)),
	)
	assertMessagesJSONEqual(t, "fork summary request", summary, want)
}

// assertMessagesJSONEqual compares two message sequences as the provider
// would see them: their JSON encoding, byte for byte.
func assertMessagesJSONEqual(t *testing.T, what string, got, want []llm.Message) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("%s differs from the expected request:\ngot:  %s\nwant: %s", what, gotJSON, wantJSON)
	}
}

// budgetEventProbe keeps the token_budget_updated events an owner published,
// whole, so a test can assert on the routing fields beside the payload.
type budgetEventProbe struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (p *budgetEventProbe) Publish(_ context.Context, evt event.RunEvent) error {
	if evt.Type != event.CompactEventBudgetUpdated {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, evt)
	return nil
}

func (p *budgetEventProbe) budgetEvents() []event.RunEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]event.RunEvent(nil), p.events...)
}

func (p *budgetEventProbe) budgets() []event.TokenBudgetUpdatedPayload {
	out := make([]event.TokenBudgetUpdatedPayload, 0, len(p.budgetEvents()))
	for _, evt := range p.budgetEvents() {
		var payload event.TokenBudgetUpdatedPayload
		if json.Unmarshal(evt.Payload, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

// snapshotReportingSubagentExecutor stands in for a child run's model: it
// reports absolute usage snapshots the way a provider does mid-response —
// one per entry in snapshots, or a single input/output pair when snapshots
// is empty — then fires the request's end callbacks (OnResponseCompleted,
// OnEnd) the way a real provider's Execute does, so a gauge archived at the
// boundary is still filed.
type snapshotReportingSubagentExecutor struct {
	input, output int
	snapshots     [][2]int
}

func (e *snapshotReportingSubagentExecutor) RunSubagentExec(ctx context.Context, _ SubagentExecRequest) (string, error) {
	sink := llm.StreamSinkFrom(ctx)
	if sink == nil {
		return "done", nil
	}
	fired := e.snapshots
	if len(fired) == 0 {
		fired = [][2]int{{e.input, e.output}}
	}
	for _, snap := range fired {
		if sink.OnUsageSnapshot != nil {
			sink.OnUsageSnapshot(snap[0], snap[1])
		}
	}
	if sink.OnResponseCompleted != nil {
		sink.OnResponseCompleted()
	}
	if sink.OnEnd != nil {
		sink.OnEnd()
	}
	return "done", nil
}

func (e *snapshotReportingSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

// TestSubagentUsageSnapshotIsPublishedForItsOwnView pins the live half of a
// subagent's context gauge: the child's usage snapshot must become a
// token_budget_updated run event tagged with its roster key and sized by its
// own model's window — and must never reach the sink of the run that
// dispatched it, whose footer measures the parent session.
func TestSubagentUsageSnapshotIsPublishedForItsOwnView(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v3.2", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-2"}}, Definitions: map[string]appcfg.AgentDefinition{
		"main":    {Primary: true, DefaultModel: "llm-1"},
		"explore": {},
	}}}
	probe := &budgetEventProbe{}
	owner := &Runner{
		Deps:             (&Deps{RunRT: runSvc}).WithConfig(cfg),
		SubagentExecutor: &snapshotReportingSubagentExecutor{input: 28000, output: 800},
		Control:          NewController(),
		Events:           probe,
	}

	// The dispatching run's own sink: its footer tracks the parent session.
	parentSnapshots := 0
	parentStreamed := false
	parentSink := &llm.StreamSink{
		Streamed: &parentStreamed,
		OnUsageSnapshot: func(int, int) {
			parentSnapshots++
		},
	}
	parentCtx := llm.WithStreamSink(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), parentSink)

	if _, err := execGeneralSubagent(parentCtx, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-budget", "title", "do work", "explore", ""); err != nil {
		t.Fatal(err)
	}
	events := probe.budgetEvents()
	if len(events) != 1 {
		t.Fatalf("token_budget_updated events = %#v, want the child's one snapshot", events)
	}
	if runID := strings.TrimSpace(events[0].RunID); runID == "" || runID == parent.ID {
		t.Fatalf("budget event run = %q, want the child's own run", runID)
	}
	if sid := strings.TrimSpace(events[0].SessionID); sid != "session-1" {
		t.Fatalf("budget event session = %q, want the conversation session-1", sid)
	}
	got := probe.budgets()[0]
	if got.AgentID != "task-budget" {
		t.Fatalf("budget AgentID = %q, want the roster key task-budget", got.AgentID)
	}
	if got.Model != "deepseek-v3.2" || got.ContextWindow != 128000 || got.EffectiveWindow != 128000 {
		t.Fatalf("budget model/window = %s %d/%d, want the explore subagent's deepseek-v3.2 over 128000", got.Model, got.ContextWindow, got.EffectiveWindow)
	}
	if got.TokenUsage != 28800 || got.PercentLeft != 75 || got.AutoCompactThreshold != 115200 {
		t.Fatalf("budget numbers = %+v, want usage 28800 of 115200 at 75%%", got)
	}
	if parentSnapshots != 0 {
		t.Fatalf("the dispatching run's sink saw %d usage snapshots; the child's gauge must not move the parent's footer", parentSnapshots)
	}

	// The plan reviewer's view reads like any other subagent's: its gauge is
	// sized by the model the user picked for the review, never by the
	// conversation's, and the view-open entry answers the same window.
	reviewProbe := &budgetEventProbe{}
	reviewHome := t.TempDir()
	reviewer := &Runner{
		Deps:             (&Deps{Home: reviewHome}).WithConfig(cfg),
		Events:           reviewProbe,
		SubagentExecutor: &snapshotReportingSubagentExecutor{input: 29000, output: 491},
	}
	if _, err := reviewer.RunPlanReviewSubagent(toolpkg.WithConversationSessionID(dispatchTestCtx(), "session-1"), "review the plan", SubagentModelOverride{
		Provider: "zhipuai", Model: "glm-4.5",
	}, nil); err != nil {
		t.Fatalf("plan review: %v", err)
	}
	reviewEvents := reviewProbe.budgetEvents()
	if len(reviewEvents) != 1 {
		t.Fatalf("plan reviewer token_budget_updated events = %#v, want one", reviewEvents)
	}
	review := reviewProbe.budgets()[0]
	if review.ContextWindow != 131072 || review.Model != "glm-4.5" {
		t.Fatalf("plan reviewer budget = %+v, want the chosen glm-4.5 window 131072", review)
	}
	if review.AgentID == "" || strings.TrimSpace(reviewEvents[0].SessionID) == "" {
		t.Fatalf("plan reviewer budget must name its agent and its conversation: %#v", reviewEvents[0])
	}
	opened, ok := SubagentContextBudget(ctx, reviewer, strings.TrimSpace(reviewEvents[0].SessionID), review.AgentID)
	if !ok {
		t.Fatalf("SubagentContextBudget found nothing for the reviewer %q", review.AgentID)
	}
	if opened.ContextWindow != 131072 || opened.Model != "glm-4.5" || opened.PercentLeft != 100 || opened.TokenUsage != 0 {
		t.Fatalf("reviewer view-open budget = %+v, want the same 131072 window, fresh context", opened)
	}
}

// TestSubagentBudgetEventFiledOncePerResponse pins the archive half of the
// gauge's unified contract: a provider may carry its cumulative usage on
// every chunk, but the child files exactly one token_budget_updated per
// response — the last snapshot's occupancy — flushed at the request's end
// boundary, not one row per callback.
func TestSubagentBudgetEventFiledOncePerResponse(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "session-1")
	parent, err := runSvc.CreateRun(ctx, "session-1", "parent")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v3.2", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-2"}}, Definitions: map[string]appcfg.AgentDefinition{
		"main":    {Primary: true, DefaultModel: "llm-1"},
		"explore": {},
	}}}
	probe := &budgetEventProbe{}
	owner := &Runner{
		Deps: (&Deps{RunRT: runSvc}).WithConfig(cfg),
		SubagentExecutor: &snapshotReportingSubagentExecutor{snapshots: [][2]int{
			{28000, 800}, {28000, 1600}, {28000, 2400},
		}},
		Control: NewController(),
		Events:  probe,
	}
	parentCtx := llm.WithStreamSink(toolpkg.WithRunID(llm.WithAgentSessionID(ctx, "session-1"), parent.ID), &llm.StreamSink{})
	if _, err := execGeneralSubagent(parentCtx, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-budget-once", "title", "do work", "explore", ""); err != nil {
		t.Fatal(err)
	}
	events := probe.budgetEvents()
	if len(events) != 1 {
		t.Fatalf("token_budget_updated events = %d, want exactly one for the whole response: %#v", len(events), events)
	}
	got := probe.budgets()[0]
	if got.AgentID != "task-budget-once" {
		t.Fatalf("budget AgentID = %q, want the roster key task-budget-once", got.AgentID)
	}
	// 30400 = the LAST snapshot's 28000+2400 occupancy of the 115200
	// autocompact threshold: (115200-30400)/115200 rounds to 74% left.
	if got.TokenUsage != 30400 || got.PercentLeft != 74 {
		t.Fatalf("budget numbers = %+v, want the last snapshot's occupancy 30400 at 74%%", got)
	}
}

// TestSubagentContextBudgetReadsItsWorkerSession pins the stored half of the
// gauge: what a subagent's view opens with is measured from its worker
// session, on its own model's window — and a worker session that has recorded
// no usage yet reads as a fresh context, not as nothing.
func TestSubagentContextBudgetReadsItsWorkerSession(t *testing.T) {
	fixture := newPersistenceFixture(t, "system")
	ctx := context.Background()
	store := fixture.store
	if err := store.Ensure(ctx, "conv-1", "conv-1"); err != nil {
		t.Fatal(err)
	}
	birth := state.SessionBirth{Source: state.SessionSourceSubagent, ParentSessionID: "conv-1"}
	if err := store.EnsureAt(ctx, "worker-1", "worker-1", birth); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "worker-2", "worker-2", birth); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, owner, created_at, updated_at)
		VALUES('seed-run', 'conv-1', NULL, 'prior execution', 'done', '', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageSequenceForRun(ctx, "worker-1", "seed-run", []llm.Message{
		llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")}),
	}, "deepseek-v3.2", `{"input_tokens":12000,"output_tokens":800}`); err != nil {
		t.Fatal(err)
	}
	fixture.fac.Owner.SetConfig(&appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v3.2", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-2"}}, Definitions: map[string]appcfg.AgentDefinition{
		"main":    {Primary: true, DefaultModel: "llm-1"},
		"explore": {},
	}}})
	root := fixture.fac.subagentScopeRoot()
	if err := agent.AppendHistory(root, agent.HistoryEntry{
		TaskID: "task-9", SessionID: "conv-1", WorkerSessionID: "worker-1",
		AgentKind: "typed", AgentType: "explore", Status: agent.StatusOK,
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(root, agent.HistoryEntry{
		TaskID: "task-10", SessionID: "conv-1", WorkerSessionID: "worker-2",
		AgentKind: "typed", AgentType: "explore", Status: agent.StatusRunning,
	}); err != nil {
		t.Fatal(err)
	}

	got, ok := SubagentContextBudget(ctx, fixture.fac.Owner, "conv-1", "task-9")
	if !ok {
		t.Fatal("SubagentContextBudget found nothing for task-9")
	}
	if got.AgentID != "task-9" || got.TokenUsage != 12800 || got.ContextWindow != 128000 || got.PercentLeft != 89 {
		t.Fatalf("budget = %+v, want task-9 at 12800 of the explore window 128000, 89%% left", got)
	}
	fresh, ok := SubagentContextBudget(ctx, fixture.fac.Owner, "conv-1", "task-10")
	if !ok || fresh.TokenUsage != 0 || fresh.PercentLeft != 100 || fresh.ContextWindow != 128000 {
		t.Fatalf("fresh worker budget = %+v, want the whole 128000 window at 100%%", fresh)
	}
	if _, ok := SubagentContextBudget(ctx, fixture.fac.Owner, "conv-1", "task-missing"); ok {
		t.Fatal("an unknown agent key must not resolve to a budget")
	}
}

// --- Plan 005: the subagent input channel ---

// channelEventProbe collects the run events a subagent's channel published.
type channelEventProbe struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (p *channelEventProbe) Publish(_ context.Context, evt event.RunEvent) error {
	p.mu.Lock()
	p.events = append(p.events, evt)
	p.mu.Unlock()
	return nil
}

func (p *channelEventProbe) count(typ string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, evt := range p.events {
		if evt.Type == typ {
			n++
		}
	}
	return n
}

func (p *channelEventProbe) inputDelivered() []event.SubagentInputDeliveredPayload {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []event.SubagentInputDeliveredPayload
	for _, evt := range p.events {
		if evt.Type != event.RunEventSubagentInputDelivered {
			continue
		}
		var payload event.SubagentInputDeliveredPayload
		if json.Unmarshal(evt.Payload, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

func (p *channelEventProbe) ofType(typ string) []event.RunEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []event.RunEvent
	for _, evt := range p.events {
		if evt.Type == typ {
			out = append(out, evt)
		}
	}
	return out
}

// channelTestExecutor is a SubagentExecutor double close enough to the
// composition root's executor for the channel tests: it writes the execution's
// user message as a real worker-session row, can hold until released — so a test
// can talk to a running execution — and records how many executions overlapped.
type channelTestExecutor struct {
	store   *state.SessionStore
	answer  string
	runErr  error
	hold    bool
	release chan struct{}
	started chan struct{}

	mu      sync.Mutex
	active  int
	max     int
	tasks   []string
	execCtx context.Context
}

func (e *channelTestExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	e.mu.Lock()
	e.active++
	if e.active > e.max {
		e.max = e.active
	}
	e.tasks = append(e.tasks, req.Task)
	e.execCtx = ctx
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.active--
		e.mu.Unlock()
	}()
	if e.started != nil {
		select {
		case e.started <- struct{}{}:
		default:
		}
	}
	if e.store != nil {
		if _, err := e.store.AppendStructuredMessageForRun(ctx, req.WorkerSessionID, req.SuperviseRunID, "user",
			req.Task, "", state.MessagePartsJSON(llm.UserMessage(llm.Text(req.Task)), req.Task), "", "", "", "", state.MessageExecTiming{}); err != nil {
			return "", err
		}
	}
	if e.hold {
		select {
		case <-e.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if e.runErr != nil {
		return "", e.runErr
	}
	return e.answer, nil
}

func (e *channelTestExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (e *channelTestExecutor) maxConcurrent() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.max
}

func (e *channelTestExecutor) contextSeen() context.Context {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.execCtx
}

// taskCount and taskAt report the tasks this executor was asked to run, in
// order — one entry per attempt of the execution that drove it.
func (e *channelTestExecutor) taskCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.tasks)
}

func (e *channelTestExecutor) taskAt(i int) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i < 0 || i >= len(e.tasks) {
		return ""
	}
	return e.tasks[i]
}

// steerableSubagentExecutor drives the real tool-orchestration wrapper over the
// context it is handed, so a test can prove a steer queued on the subagent's
// channel reaches the model at a tool boundary.
type steerableSubagentExecutor struct {
	ctrl      *Controller
	st        *toolpkg.State
	readTool  *llm.Tool
	steerText string
	// steerWithSkill, when set, queues the steer the way a view does for a line
	// typed as a skill command: the skill rides on the input and the parts carry
	// only the request the command expanded into.
	steerWithSkill string

	mu       sync.Mutex
	requests [][]llm.Message
}

func (e *steerableSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	if q := e.ctrl.SessionQueue(req.WorkerSessionID); q != nil {
		in := Input{Text: e.steerText}
		if e.steerWithSkill != "" {
			in = Input{
				Text:      "/probe-skill " + e.steerText,
				Display:   "/probe-skill " + e.steerText,
				Parts:     []llm.ContentPart{llm.Text(e.steerText)},
				SkillName: "probe-skill",
				SkillPath: e.steerWithSkill,
			}
		}
		q.Steer(in)
	}
	inner := &steeringScriptLLM{}
	if _, err := wrapToolOrchestrationLLM(inner, e.st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text(req.Task))}, []*llm.Tool{e.readTool}); err != nil {
		return "", err
	}
	e.mu.Lock()
	e.requests = append([][]llm.Message(nil), inner.messages...)
	e.mu.Unlock()
	return "done after steer", nil
}

func (e *steerableSubagentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func waitSubagentBusy(t *testing.T, r *Runner, conversationSessionID, agentKey string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if SubagentRunning(r, conversationSessionID, agentKey) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("subagent %s never started running", agentKey)
}

func waitSubagentIdle(t *testing.T, r *Runner, conversationSessionID, agentKey string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !SubagentRunning(r, conversationSessionID, agentKey) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("subagent %s never went idle", agentKey)
}

func seedChannelRecord(t *testing.T, fac Factory, entry agent.HistoryEntry) {
	t.Helper()
	if err := agent.AppendHistory(fac.subagentScopeRoot(), entry); err != nil {
		t.Fatal(err)
	}
}

func countConversationMessages(t *testing.T, store *state.SessionStore, sessionID string) int {
	t.Helper()
	var n int
	if err := store.DB().QueryRow(dbx.Rebind(dbx.DialectOf(store.DB()),
		`SELECT COUNT(*) FROM fb_messages WHERE session_id=?`), sessionID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func waitProbeEvent(t *testing.T, p *channelEventProbe, typ string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.count(typ) >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("event %s published %d times, want at least %d", typ, p.count(typ), want)
}

// waitSubagentRecordSettled waits until the subagent's record leaves running:
// the final status is written after the execution's channel has gone idle, so a
// test that only waits for idle can still observe the running record.
func waitSubagentRecordSettled(t *testing.T, fac Factory, conversationSessionID, agentKey string) agent.HistoryEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		record, ok, err := agent.GetMerged(fac.subagentScopeRoot(), agent.Query{SessionID: conversationSessionID, TaskID: agentKey})
		if err == nil && ok && record.Status != agent.StatusRunning {
			return record
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("subagent %s never settled", agentKey)
	return agent.HistoryEntry{}
}

// TestModelContinuationWaitsForTheRunningExecutionOfTheSameSubagent pins the
// channel's serialization: a model's subagent_continue never starts a second
// execution of a subagent while an auto-continuation is driving one — it waits,
// so the two never write the worker session at once or interleave their rows.
func TestModelContinuationWaitsForTheRunningExecutionOfTheSameSubagent(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "model answer")
	owner := fix.fac.Owner
	owner.Control = NewController()
	conv := "conv-serial"
	worker := "main:conv-serial:worker:00000000-0000-0000-0000-0000000000aa"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-serial", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "serialize", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed",
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "user answer"}
	owner.SubagentExecutor = ex

	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-serial", Input{Text: "resume"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-serial")

	done := make(chan error, 1)
	go func() {
		_, cerr := continueSubagentExecution(context.Background(), fix.fac, &SubagentContinueInput{TaskID: "task-serial", Message: "model"})
		done <- cerr
	}()
	time.Sleep(200 * time.Millisecond)
	if got := ex.maxConcurrent(); got != 1 {
		t.Fatalf("model continuation overlapped the user's execution: concurrent=%d", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	waitSubagentIdle(t, owner, conv, "task-serial")
	if got := ex.maxConcurrent(); got != 1 {
		t.Fatalf("executions overlapped: concurrent=%d", got)
	}
}

// seedStoppableSubagent seeds a finished subagent of conv for the
// roster-stop tests and returns its roster key.
func seedStoppableSubagent(t *testing.T, fix *persistenceFixture, conv, worker string) string {
	t.Helper()
	const key = "task-stop"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: key, RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "first pass", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed",
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	return key
}

// lastSubagentEndedStatus is the status the last subagent_ended event carried.
func lastSubagentEndedStatus(t *testing.T, p *channelEventProbe) string {
	t.Helper()
	// The subagent's record settles before its ended event is published (the
	// event announces the recorded outcome — finishSubagentExecution then
	// notifySubagentEndedDirect in runSubagentDirect), so a caller that waited
	// for the record still races the publication. Poll for the event with a
	// deadline — the same bound the record wait uses — instead of assuming the
	// record's settle already delivered it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		ended := p.ofType(event.RunEventSubagentEnded)
		if len(ended) > 0 {
			var payload event.SubagentEndedPayload
			if err := json.Unmarshal(ended[len(ended)-1].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			return payload.Status
		}
		if time.Now().After(deadline) {
			t.Fatal("no subagent_ended event was published")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestSubagentContinueCanBeStoppedFromTheRoster pins the roster's stop for a
// subagent its dispatcher continued with subagent_continue: the continuation
// is filed in the live registry like every other execution, so the cancel the
// roster's "x" issues by the row's key reaches it — it used to answer "no
// cancellable run" — and the subagent ends cancelled, not failed.
func TestSubagentContinueCanBeStoppedFromTheRoster(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	conv := "conv-stop-continue"
	key := seedStoppableSubagent(t, fix, conv, "main:conv-stop-continue:worker:00000000-0000-0000-0000-0000000000b1")
	ex := &channelTestExecutor{store: fix.store, hold: true, release: make(chan struct{})}
	owner.SubagentExecutor = ex

	done := make(chan error, 1)
	go func() {
		_, err := continueSubagentExecution(context.Background(), fix.fac, &SubagentContinueInput{TaskID: key, Message: "keep going"})
		done <- err
	}()
	waitSubagentBusy(t, owner, conv, key)

	// What ChatSession.CancelSubagent resolves the roster row's key to.
	reg := agent.RegistryFor(fix.fac.subagentScopeRoot())
	if !reg.Cancel(agent.Query{TaskID: key}) {
		t.Fatal("the continued subagent has no live handle: the roster cannot stop it")
	}
	select {
	case err := <-done:
		var stopped *subagentStopped
		if !errors.Is(err, context.Canceled) || !errors.As(err, &stopped) {
			t.Fatalf("continueSubagentExecution = %v, want the subagent's stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation kept running after the roster stopped it")
	}
	if record := waitSubagentRecordSettled(t, fix.fac, conv, key); record.Status != agent.StatusCancelled {
		t.Fatalf("record status = %q, want cancelled", record.Status)
	}
	if got := lastSubagentEndedStatus(t, probe); got != string(agent.StatusCancelled) {
		t.Fatalf("ended status = %q, want cancelled", got)
	}
	if _, ok := reg.Get(agent.Query{TaskID: key}); ok {
		t.Fatal("the stopped continuation is still in the live registry")
	}
}

// TestAutoContinueStoppedBeforeItTakesTheChannelNeverRuns pins the stop of an
// auto-continuation still waiting for the subagent's channel: it has no attempt
// to cancel yet, so a stop that only reached the attempt running now answered
// "cancelled" and the continuation ran anyway once the channel freed up.
func TestAutoContinueStoppedBeforeItTakesTheChannelNeverRuns(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	conv := "conv-stop-waiting"
	key := seedStoppableSubagent(t, fix, conv, "main:conv-stop-waiting:worker:00000000-0000-0000-0000-0000000000b2")
	ex := &channelTestExecutor{store: fix.store, answer: "ran anyway"}
	owner.SubagentExecutor = ex

	ch, _, err := subagentChannelForConversation(owner, conv, key)
	if err != nil {
		t.Fatal(err)
	}
	// Another execution holds the channel.
	ch.exec <- struct{}{}
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, key, Input{Text: "resume"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	reg := agent.RegistryFor(fix.fac.subagentScopeRoot())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := reg.Get(agent.Query{TaskID: key}); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the auto-continuation never filed a live handle")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !reg.Cancel(agent.Query{TaskID: key}) {
		t.Fatal("the roster could not stop the waiting auto-continuation")
	}
	<-ch.exec

	if record := waitSubagentRecordSettled(t, fix.fac, conv, key); record.Status != agent.StatusCancelled {
		t.Fatalf("record status = %q, want cancelled", record.Status)
	}
	if got := ex.taskCount(); got != 0 {
		t.Fatalf("the stopped auto-continuation still ran %d attempt(s)", got)
	}
	if got := lastSubagentEndedStatus(t, probe); got != string(agent.StatusCancelled) {
		t.Fatalf("ended status = %q, want cancelled", got)
	}
}

// TestRosterStopReachesEveryExecutionOfTheSubagent pins the stop of a subagent
// with two executions in flight — an auto-continuation running and the
// dispatcher's subagent_continue waiting behind it. Both are filed under the
// subagent's key, so the row's "x" stops the subagent: neither the running one
// nor the one that would run next is left going.
func TestRosterStopReachesEveryExecutionOfTheSubagent(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	conv := "conv-stop-both"
	key := seedStoppableSubagent(t, fix, conv, "main:conv-stop-both:worker:00000000-0000-0000-0000-0000000000b3")
	ex := &channelTestExecutor{store: fix.store, hold: true, release: make(chan struct{})}
	owner.SubagentExecutor = ex

	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, key, Input{Text: "resume"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, key)
	done := make(chan error, 1)
	go func() {
		_, err := continueSubagentExecution(context.Background(), fix.fac, &SubagentContinueInput{TaskID: key, Message: "then this"})
		done <- err
	}()
	reg := agent.RegistryFor(fix.fac.subagentScopeRoot())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if h, ok := reg.Get(agent.Query{TaskID: key}); ok && h.Snapshot().Task == "then this" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the waiting continuation never filed a live handle")
		}
		time.Sleep(2 * time.Millisecond)
	}

	if !reg.Cancel(agent.Query{TaskID: key}) {
		t.Fatal("the roster could not stop the subagent")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("continueSubagentExecution = %v, want the cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting continuation ran on after the subagent was stopped")
	}
	waitSubagentIdle(t, owner, conv, key)
	if got := ex.taskCount(); got != 1 {
		t.Fatalf("executor attempts = %d, want only the auto-continuation's", got)
	}
	if ctx := ex.contextSeen(); ctx == nil || ctx.Err() == nil {
		t.Fatal("the running auto-continuation was not stopped")
	}
	if record := waitSubagentRecordSettled(t, fix.fac, conv, key); record.Status != agent.StatusCancelled {
		t.Fatalf("record status = %q, want cancelled", record.Status)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		if _, ok := reg.Get(agent.Query{TaskID: key}); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a stopped execution is still in the live registry")
		}
	}
}

// TestSubagentReceivesASteerAtItsNextToolBoundary pins the channel's steer
// path: a message queued for a running subagent reaches the model at that
// execution's next tool boundary, is published as subagent_input_delivered for
// its own view, and never touches the primary conversation's runtime.
func TestSubagentReceivesASteerAtItsNextToolBoundary(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	fix.ensureConversation(t, "conv-steer")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *readInput) (string, error) {
		return in.FilePath, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}
	ex := &steerableSubagentExecutor{ctrl: owner.Control, st: st, readTool: readTool, steerText: "adjust approach"}
	owner.SubagentExecutor = ex

	primaryRt := NewTurnInputRuntime()
	primaryRt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("primary steer")})
	ctx := WithTurnInputRuntime(
		toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-steer"), "parent-1"),
		primaryRt,
	)
	if _, err := execGeneralSubagent(ctx, fix.fac, "task-steer", "short title", "go", "explore", ""); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}
	if len(ex.requests) < 2 {
		t.Fatalf("model calls=%d want at least 2 (tool call then steered answer)", len(ex.requests))
	}
	second := ex.requests[1]
	last := second[len(second)-1]
	if last.Role != llm.RoleUser || last.TextContent() != "adjust approach" {
		t.Fatalf("second request tail = %q/%q, want the steer", last.Role, last.TextContent())
	}
	delivered := probe.inputDelivered()
	if len(delivered) != 1 || delivered[0].Text != "adjust approach" {
		t.Fatalf("subagent_input_delivered = %+v, want the steer once", delivered)
	}
	if delivered[0].AgentID != "task-steer" {
		t.Fatalf("delivered AgentID = %q, want the roster key", delivered[0].AgentID)
	}
	if !primaryRt.HasSteers() {
		t.Fatal("the primary agent's steer must stay queued; the subagent drained it")
	}
}

// orderedStepLog collects, under one lock, the step events a turn publishes and
// the events its surfaces receive, so a test can assert their order.
type orderedStepLog struct {
	mu    sync.Mutex
	order []string
}

func (l *orderedStepLog) add(entry string) {
	l.mu.Lock()
	l.order = append(l.order, entry)
	l.mu.Unlock()
}

func (l *orderedStepLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.order...)
}

// orderedChannelProbe is a channelEventProbe that also records every published
// event into the shared order log.
type orderedChannelProbe struct {
	*channelEventProbe
	log *orderedStepLog
}

func (p *orderedChannelProbe) Publish(ctx context.Context, evt event.RunEvent) error {
	p.log.add("event:" + evt.Type)
	return p.channelEventProbe.Publish(ctx, evt)
}

// A skill-carrying steer in a subagent's view draws the person's message before
// the Skill card it caused, and the message reads as they typed it.
func TestSubagentSkillSteerReadsAsTypedBeforeItsSkillCard(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &orderedChannelProbe{channelEventProbe: &channelEventProbe{}, log: &orderedStepLog{}}
	owner.Events = probe
	fix.ensureConversation(t, "conv-skill-steer")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *readInput) (string, error) {
		return in.FilePath, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}
	ex := &steerableSubagentExecutor{ctrl: owner.Control, st: st, readTool: readTool,
		steerText: "adjust approach", steerWithSkill: writeProbeSkill(t)}
	owner.SubagentExecutor = ex

	primaryRt := NewTurnInputRuntime()
	ctx := toolpkg.WithStepHook(
		WithTurnInputRuntime(
			toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-skill-steer"), "parent-1"),
			primaryRt,
		),
		func(_ context.Context, evt toolpkg.StepEvent) {
			probe.log.add("step:" + evt.ToolName + ":" + string(evt.Kind))
		})
	if _, err := execGeneralSubagent(ctx, fix.fac, "task-skill-steer", "short title", "go", "explore", ""); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}

	delivered := probe.inputDelivered()
	if len(delivered) != 1 || delivered[0].Text != "/probe-skill adjust approach" {
		t.Fatalf("subagent_input_delivered = %+v, want the line as typed", delivered)
	}
	deliveredAt, cardAt := -1, -1
	for i, entry := range probe.log.snapshot() {
		switch entry {
		case "event:" + event.RunEventSubagentInputDelivered:
			if deliveredAt < 0 {
				deliveredAt = i
			}
		case "step:skill:" + event.RunEventToolStarted:
			if cardAt < 0 {
				cardAt = i
			}
		}
	}
	if deliveredAt < 0 || cardAt < 0 {
		t.Fatalf("order = %v, want both the delivered message and the Skill card", probe.log.snapshot())
	}
	if deliveredAt > cardAt {
		t.Fatalf("order = %v, want the person's message before the Skill card", probe.log.snapshot())
	}
}

// recordingSchedulerExecutor wraps the fixture's executor and records the
// start/end reports runSubagentExecution makes to whatever schedules a
// subagent's continuations.
type recordingSchedulerExecutor struct {
	*persistingSubagentExecutor
	mu     sync.Mutex
	starts []string
	ends   []SubagentExecutionEnd
}

func (e *recordingSchedulerExecutor) SubagentExecutionStarting(_ context.Context, workerSessionID string) {
	e.mu.Lock()
	e.starts = append(e.starts, workerSessionID)
	e.mu.Unlock()
}

func (e *recordingSchedulerExecutor) SubagentExecutionEnded(_ context.Context, end SubagentExecutionEnd) {
	e.mu.Lock()
	e.ends = append(e.ends, end)
	e.mu.Unlock()
}

func (e *recordingSchedulerExecutor) reports() ([]string, []SubagentExecutionEnd) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.starts...), append([]SubagentExecutionEnd(nil), e.ends...)
}

// TestEverySubagentExecutionIsReportedToItsScheduler pins that a subagent's
// continuation scheduler hears about all three ways one of its executions can
// begin and end — the model's dispatch, the model's continuation, and the
// scheduler's own auto-continuation — because that is what lets a usage limit
// stop one of them and be continued the same way the primary conversation's is.
func TestEverySubagentExecutionIsReportedToItsScheduler(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "first answer", "second answer", "third answer")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	rec := &recordingSchedulerExecutor{persistingSubagentExecutor: fix.executor}
	owner.SubagentExecutor = rec
	conv := "conv-report"
	fix.ensureConversation(t, conv)

	ctx := llm.WithAgentSessionID(context.Background(), conv)
	ctx = toolpkg.WithRunID(ctx, "parent-run-1")
	if _, err := execGeneralSubagent(ctx, fix.fac, "task-report", "title", "do work", "general-purpose", ""); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	if _, err := continueSubagentExecution(context.Background(), fix.fac, &SubagentContinueInput{TaskID: "task-report", Message: "keep going"}); err != nil {
		t.Fatalf("model continuation: %v", err)
	}
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-report", Input{Text: "and then"}); err != nil {
		t.Fatalf("auto-continuation: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var starts []string
	var ends []SubagentExecutionEnd
	for time.Now().Before(deadline) {
		starts, ends = rec.reports()
		if len(starts) >= 3 && len(ends) >= 3 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if len(starts) != 3 || len(ends) != 3 {
		t.Fatalf("reports = %d starts, %d ends; want 3 each", len(starts), len(ends))
	}
	for i, end := range ends {
		if end.ConversationSessionID != conv {
			t.Fatalf("end %d conversation = %q, want %q", i, end.ConversationSessionID, conv)
		}
		if end.AgentKey != "task-report" {
			t.Fatalf("end %d agent key = %q, want task-report", i, end.AgentKey)
		}
		if end.WorkerSessionID == "" || end.WorkerSessionID != starts[i] {
			t.Fatalf("end %d worker = %q, want the worker the same execution started as %q", i, end.WorkerSessionID, starts[i])
		}
	}
	// The model's dispatch and its continuation were awaited by the call that
	// made them; the scheduler's auto-continuation was not.
	if !ends[0].AwaitedByDispatcher || !ends[1].AwaitedByDispatcher || ends[2].AwaitedByDispatcher {
		t.Fatalf("awaited = %v %v %v, want true true false",
			ends[0].AwaitedByDispatcher, ends[1].AwaitedByDispatcher, ends[2].AwaitedByDispatcher)
	}
}

// reportSubagentExecutionEnd drives one subagent execution whose answer is
// report and returns the end the composition root received. The factory carries
// a tool state so an over-budget report has the spill directory every spill
// writes into.
// A live subagent_wait owns the report: while a dispatcher is blocked on it,
// the execution-end event says so, and the source then emits no peer message —
// the wait itself returns the whole record (plan 338).
func TestSubagentExecutionEndSkipsReportWhenAWaitIsLive(t *testing.T) {
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-report-live-wait", "conv-report-live-wait", agent.StatusRunning)
	rec := &recordingSchedulerExecutor{persistingSubagentExecutor: &persistingSubagentExecutor{}}
	f.fac.Owner.SubagentExecutor = rec
	handle := agent.RegistryFor(f.fac.subagentScopeRoot()).Start(entry, func() {})

	reg, ok := aToolByName(f.agent, "subagent_wait")
	if !ok {
		t.Fatal("subagent_wait is not registered")
	}
	payload := `{"task_id":"task-report-live-wait","timeout_ms":8000}`
	type waitOutcome struct {
		text string
		err  error
	}
	waiting := make(chan waitOutcome, 1)
	go func() {
		result, err := reg.Handle(primaryContext("conv-report-live-wait"), payload)
		text, _ := result.(string)
		waiting <- waitOutcome{text: text, err: err}
	}()

	ch := subagentChannelFor(f.fac, entry)
	deadline := time.Now().Add(5 * time.Second)
	for !ch.hasLiveWait() {
		if time.Now().After(deadline) {
			t.Fatal("the blocking wait never registered on the channel")
		}
		time.Sleep(5 * time.Millisecond)
	}

	out, err := runSubagentExecution(context.Background(), f.fac, entry, "",
		func(context.Context) (string, error) { return "the report", nil })
	if err != nil || out != "the report" {
		t.Fatalf("runSubagentExecution = (%q, %v)", out, err)
	}
	_, ends := rec.reports()
	if len(ends) != 1 {
		t.Fatalf("ends = %d, want 1", len(ends))
	}
	end := ends[0]
	if !end.DispatcherWaiting {
		t.Fatalf("end = %+v, want DispatcherWaiting while a wait was blocked", end)
	}
	if end.AwaitedByDispatcher {
		t.Fatalf("end = %+v, a wait must not transfer continuation ownership", end)
	}
	if end.Output != "the report" {
		t.Fatalf("end output = %q, want the report", end.Output)
	}

	// Release the wait with a terminal record; the answer carries the whole
	// report and no "already delivered" note, because nothing was delivered.
	handle.Finish(agent.HistoryEntry{
		TaskID: entry.TaskID, AgentType: entry.AgentType,
		SessionID: entry.SessionID, WorkerSessionID: entry.WorkerSessionID,
		Status: agent.StatusOK, Output: "the report",
	})
	select {
	case got := <-waiting:
		if got.err != nil {
			t.Fatalf("subagent_wait: %v", got.err)
		}
		answer := decodePeerAnswer(t, got.text)
		record, _ := answer["record"].(map[string]any)
		if record["output"] != "the report" {
			t.Fatalf("wait record = %#v, want the full report", record)
		}
		if _, flagged := answer["report_already_delivered_as_message"]; flagged {
			t.Fatalf("answer = %#v, a live wait is the single channel and must not be flagged", answer)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the wait did not return when the handle finished")
	}
}

func reportSubagentExecutionEnd(t *testing.T, conv, report string) SubagentExecutionEnd {
	t.Helper()
	fix := newPersistenceFixture(t, "worker system", report)
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	fix.fac.Tools = toolpkg.NewState(t.TempDir())
	rec := &recordingSchedulerExecutor{persistingSubagentExecutor: fix.executor}
	owner.SubagentExecutor = rec
	fix.ensureConversation(t, conv)

	ctx := llm.WithAgentSessionID(context.Background(), conv)
	ctx = toolpkg.WithRunID(ctx, "parent-run-report")
	if _, err := execGeneralSubagent(ctx, fix.fac, "task-report", "title", "do work", "general-purpose", ""); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	_, ends := rec.reports()
	if len(ends) != 1 {
		t.Fatalf("ends = %d, want 1", len(ends))
	}
	if ends[0].ConversationSessionID != conv || ends[0].Err != nil {
		t.Fatalf("end = %+v, want a successful end of %q", ends[0], conv)
	}
	return ends[0]
}

// The end report a subagent's execution hands its scheduler carries the
// execution's own final answer, cut once by the report budget: within budget it
// is the answer untouched, over budget it is the head on a line boundary plus
// the one sentence naming the spilled whole, and the file behind that path is
// the report byte for byte. The composition root forwards this text to an idle
// dispatcher, so this is the only cut the report gets (plan 306).
func TestSubagentExecutionEndCarriesTheBudgetedReport(t *testing.T) {
	t.Run("short report is untouched", func(t *testing.T) {
		short := "the router change is safe"
		end := reportSubagentExecutionEnd(t, "conv-report-short", short)
		if end.Output != short {
			t.Fatalf("end report = %q, want the answer untouched", truncatePreviewText(end.Output, 200))
		}
		if strings.Contains(end.Output, "[report cut from ") {
			t.Fatal("a short report must not carry a cut sentence")
		}
	})

	t.Run("over-budget report is cut once with the path to the whole", func(t *testing.T) {
		original := sizedReport("end-report", 600)
		end := reportSubagentExecutionEnd(t, "conv-report-long", original)
		if got := strings.Count(end.Output, "[report cut from "); got != 1 {
			t.Fatalf("report cut sentences = %d, want exactly 1", got)
		}
		if got := strings.Count(end.Output, "the whole report is at "); got != 1 {
			t.Fatalf("report paths = %d, want exactly 1", got)
		}
		body := end.Output
		if idx := strings.Index(body, "\n[report cut from "); idx >= 0 {
			body = body[:idx]
		}
		if n := utf8.RuneCountInString(body); n > subagentReportInlineChars {
			t.Fatalf("report body is %d characters, over the single report budget", n)
		}
		if !strings.HasPrefix(body, "BEGIN end-report") {
			t.Fatalf("the report head was lost: %q", truncatePreviewText(body, 120))
		}
		spilled, err := os.ReadFile(extractReportPath(t, end.Output))
		if err != nil {
			t.Fatalf("reading the spilled report: %v", err)
		}
		if string(spilled) != original {
			t.Fatalf("spilled file differs from the original report (%d vs %d bytes)", len(spilled), len(original))
		}
	})
}

// TestUserCannotStartAnIdleSubagent pins the owner's rule (2026-10-26): an
// idle subagent takes no messages. A subagent is the dispatching agent's; the
// user's words only steer it while it works, and once it has handed its result
// back the dispatching agent decides what happens next. So the engine refuses
// the message for every kind of subagent — typed, reserved internal, or
// fork — and starts nothing.
func TestUserCannotStartAnIdleSubagent(t *testing.T) {
	cases := []struct {
		name      string
		agentType string
		agentKind string
	}{
		{"explore", "explore", "typed"},
		{"plan reviewer", "plan-reviewer", "typed"},
		{"general purpose", "general-purpose", "typed"},
		{"fork", "fork", "fork"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fix := newPersistenceFixture(t, "worker system", "answered")
			owner := fix.fac.Owner
			owner.Control = NewController()
			owner.Events = &channelEventProbe{}
			ex := &channelTestExecutor{store: fix.store, answer: "answered", started: make(chan struct{}, 1)}
			owner.SubagentExecutor = ex
			conv := fmt.Sprintf("conv-idle-%02d", i)
			worker := fmt.Sprintf("main:%s:worker:00000000-0000-0000-0000-0000000001%02d", conv, i)
			fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
			seedChannelRecord(t, fix.fac, agent.HistoryEntry{
				TaskID: "task-idle", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
				Task: "work", Status: agent.StatusOK, Output: "old", AgentType: tc.agentType, AgentKind: tc.agentKind,
				RuntimeKind: "typed_subagent",
				StartedAt:   10, UpdatedAt: 20, FinishedAt: 20,
			})
			delivery, err := SendToSubagent(context.Background(), owner, SubagentSurface{}, conv, "task-idle", Input{Text: "keep going"})
			if delivery != "" {
				t.Fatalf("SendToSubagent delivered %q to an idle subagent, want a refusal", delivery)
			}
			if !errors.Is(err, ErrSubagentNotRunning) {
				t.Fatalf("SendToSubagent err = %v, want ErrSubagentNotRunning", err)
			}
			select {
			case <-ex.started:
				t.Fatal("an idle subagent took the message and started an execution")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

// TestSubagentContinuationNeverTouchesThePrimaryConversation pins decision D3:
// an execution of the subagent writes only its own worker session; the primary
// conversation gains no row, and the dispatching agent reads the result back
// through the registry.
func TestSubagentContinuationNeverTouchesThePrimaryConversation(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, answer: "done"}
	conv := "conv-d3"
	worker := "main:conv-d3:worker:00000000-0000-0000-0000-0000000003aa"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-d3", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	before := countConversationMessages(t, fix.store, conv)
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-d3", Input{Text: "resume"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-d3")
	if after := countConversationMessages(t, fix.store, conv); after != before {
		t.Fatalf("primary conversation rows changed: before=%d after=%d", before, after)
	}
}

// TestInterruptToSendContinuesInTheSameExecution pins Esc's meaning in a
// subagent's view (owner, 2026-10-26): "interrupt and send" stops the step that
// is running, and the messages queued behind it continue inside the same
// execution. Whoever awaits that execution — the dispatching tool call above
// all — still gets its answer, and the conversation keeps the one card it
// opened, because no second execution is started for the steers.
func TestInterruptToSendContinuesInTheSameExecution(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	release := make(chan struct{})
	var mu sync.Mutex
	var returnedKey string
	var returned []Input
	surface := SubagentSurface{OnReturned: func(key string, got []Input) {
		mu.Lock()
		returnedKey, returned = key, got
		mu.Unlock()
	}}
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-interrupt"
	worker := "main:conv-interrupt:worker:00000000-0000-0000-0000-0000000004aa"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-int", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-int", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-int")
	for _, text := range []string{"one", "two"} {
		if got, err := SendToSubagent(context.Background(), owner, surface, conv, "task-int", Input{Text: text}); err != nil || got != SubagentDeliverySteered {
			t.Fatalf("steer %q = %q, %v; want steered", text, got, err)
		}
	}
	if !InterruptSubagentToSend(owner, conv, "task-int") {
		t.Fatal("InterruptSubagentToSend = false, want true with steers pending")
	}
	close(release)
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-int")

	if n := probe.count(event.RunEventSubagentSpawned); n != 1 {
		t.Fatalf("subagent_spawned published %d times, want 1: the steers continued the same execution", n)
	}
	if n := probe.count(event.RunEventSubagentEnded); n != 1 {
		t.Fatalf("subagent_ended published %d times, want 1", n)
	}
	var spawned event.SubagentSpawnedPayload
	if err := json.Unmarshal(probe.ofType(event.RunEventSubagentSpawned)[0].Payload, &spawned); err != nil {
		t.Fatal(err)
	}
	var ended event.SubagentEndedPayload
	if err := json.Unmarshal(probe.ofType(event.RunEventSubagentEnded)[0].Payload, &ended); err != nil {
		t.Fatal(err)
	}
	if spawned.ExecutionID == "" || spawned.ExecutionID != ended.ExecutionID {
		t.Fatalf("spawned execution %q, ended execution %q: want one execution", spawned.ExecutionID, ended.ExecutionID)
	}
	if ex.taskCount() != 2 {
		t.Fatalf("executor ran %d times, want 2 attempts inside the one execution", ex.taskCount())
	}
	if got := ex.taskAt(1); got != "one\n\ntwo" {
		t.Fatalf("second attempt's task = %q, want the steers as the user wrote them", got)
	}
	mu.Lock()
	key, rest := returnedKey, append([]Input(nil), returned...)
	mu.Unlock()
	if key != "" || len(rest) != 0 {
		t.Fatalf("OnReturned = %q %+v, want nothing: the steers were taken", key, rest)
	}
	if SubagentRunning(owner, conv, "task-int") {
		t.Fatal("SubagentRunning = true after the execution ended")
	}
}

// TestPauseWaitsForTheUserAndContinuesTheSameExecution pins Ctrl+C in a
// subagent's view (owner, 2026-11-05): the pause stops the step that is running
// and the execution waits — still running, so its view keeps its composer —
// until the user's next message continues it inside the same execution. Whoever
// awaits that execution gets the answer the subagent gives after the user has
// spoken.
func TestPauseWaitsForTheUserAndContinuesTheSameExecution(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-pause"
	worker := "main:conv-pause:worker:00000000-0000-0000-0000-0000000004ee"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-pause", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if PauseSubagent(owner, conv, "task-pause") {
		t.Fatal("PauseSubagent = true with nothing running")
	}
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-pause", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-pause")
	if !PauseSubagent(owner, conv, "task-pause") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	if PauseSubagent(owner, conv, "task-pause") {
		t.Fatal("PauseSubagent = true on a paused subagent: a second press must be free to mean stop")
	}
	if !SubagentPaused(owner, conv, "task-pause") {
		t.Fatal("SubagentPaused = false after the pause landed")
	}
	if !SubagentRunning(owner, conv, "task-pause") {
		t.Fatal("SubagentRunning = false while paused: the view must keep its composer")
	}
	if n := probe.count(event.RunEventSubagentEnded); n != 0 {
		t.Fatalf("subagent_ended published %d times while paused, want 0", n)
	}
	// The resumed attempt answers at once.
	close(release)
	if got, err := SendToSubagent(context.Background(), owner, SubagentSurface{}, conv, "task-pause", Input{Text: "go on"}); err != nil || got != SubagentDeliveryQueued {
		t.Fatalf("message to the paused subagent = %q, %v; want queued for the waiting execution", got, err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-pause")

	if n := probe.count(event.RunEventSubagentSpawned); n != 1 {
		t.Fatalf("subagent_spawned published %d times, want 1: the message continued the same execution", n)
	}
	if ex.taskCount() != 2 || ex.taskAt(1) != "go on" {
		t.Fatalf("executor tasks = %d, second %q; want the user's message as the second attempt", ex.taskCount(), ex.taskAt(1))
	}
	if n := probe.count(event.RunEventSubagentInputDelivered); n != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1", n)
	}
	var ended event.SubagentEndedPayload
	if err := json.Unmarshal(probe.ofType(event.RunEventSubagentEnded)[0].Payload, &ended); err != nil {
		t.Fatal(err)
	}
	if ended.Status == string(agent.StatusCancelled) || ended.Status == string(agent.StatusFailed) || strings.TrimSpace(ended.Error) != "" {
		t.Fatalf("ended = %+v, want the resumed answer, not the pause", ended)
	}
	if SubagentPaused(owner, conv, "task-pause") {
		t.Fatal("SubagentPaused = true after the execution ended")
	}
}

// TestStopWhilePausedEndsTheExecutionAsStopped pins Ctrl+C's second press in a
// subagent's view: a paused subagent stopped the way the roster's x stops one
// ends its execution as cancelled, without running again.
func TestStopWhilePausedEndsTheExecutionAsStopped(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	ex := &channelTestExecutor{store: fix.store, hold: true, release: make(chan struct{}), answer: "never"}
	owner.SubagentExecutor = ex
	conv := "conv-pause-stop"
	worker := "main:conv-pause-stop:worker:00000000-0000-0000-0000-0000000004ef"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-pause-stop", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-pause-stop", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-pause-stop")
	if !PauseSubagent(owner, conv, "task-pause-stop") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	if !agent.RegistryFor(fix.fac.subagentScopeRoot()).Cancel(agent.Query{TaskID: "task-pause-stop"}) {
		t.Fatal("registry Cancel = false on a paused subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-pause-stop")
	var ended event.SubagentEndedPayload
	if err := json.Unmarshal(probe.ofType(event.RunEventSubagentEnded)[0].Payload, &ended); err != nil {
		t.Fatal(err)
	}
	if ended.Status != string(agent.StatusCancelled) {
		t.Fatalf("ended status = %q, want cancelled", ended.Status)
	}
	if ex.taskCount() != 1 {
		t.Fatalf("executor ran %d times, want 1: a stopped subagent does not run again", ex.taskCount())
	}
}

// TestExecutionEndHandsUnsentMessagesBack pins what happens to a message the
// user sent that the subagent never took: the execution's end hands it back to
// the surface, in the order it was written, and no new execution is started for
// it — the subagent is idle then, and an idle subagent takes no messages.
func TestExecutionEndHandsUnsentMessagesBack(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	release := make(chan struct{})
	returnedCh := make(chan struct{}, 1)
	var mu sync.Mutex
	var returnedKey string
	var returned []Input
	surface := SubagentSurface{OnReturned: func(key string, got []Input) {
		mu.Lock()
		returnedKey, returned = key, append([]Input(nil), got...)
		mu.Unlock()
		select {
		case returnedCh <- struct{}{}:
		default:
		}
	}}
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "x"}
	conv := "conv-unsent"
	worker := "main:conv-unsent:worker:00000000-0000-0000-0000-0000000004dd"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-unsent", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-unsent", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-unsent")
	if got, err := SendToSubagent(context.Background(), owner, surface, conv, "task-unsent", Input{Text: "never taken"}); err != nil || got != SubagentDeliverySteered {
		t.Fatalf("send = %q, %v; want steered", got, err)
	}
	// The executor returns without ever reaching a tool boundary, so the steer
	// is still queued when the execution ends.
	close(release)
	select {
	case <-returnedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("the execution's end never handed the unsent message back")
	}
	waitSubagentIdle(t, owner, conv, "task-unsent")
	mu.Lock()
	key, rest := returnedKey, returned
	mu.Unlock()
	if key != "task-unsent" {
		t.Fatalf("OnReturned key = %q, want the roster key", key)
	}
	if len(rest) != 1 || rest[0].Text != "never taken" {
		t.Fatalf("OnReturned = %+v, want the one unsent message", rest)
	}
	if n := probe.count(event.RunEventSubagentSpawned); n != 1 {
		t.Fatalf("subagent_spawned published %d times, want 1: nothing runs the unsent message", n)
	}
}

// TestSubagentViewOnlySteers pins that a running subagent's view has one way to
// deliver a message: as a steer, at the execution's next tool boundary. There
// is no "queue it for after" lane any more, because an execution ends with
// nothing queued behind it.
func TestSubagentViewOnlySteers(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	release := make(chan struct{})
	surface := SubagentSurface{OnReturned: func(string, []Input) {}}
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "x"}
	conv := "conv-only-steer"
	worker := "main:conv-only-steer:worker:00000000-0000-0000-0000-0000000004ee"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-only", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-only", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-only")
	delivery, err := SendToSubagent(context.Background(), owner, surface, conv, "task-only", Input{Text: "adjust"})
	if err != nil || delivery != SubagentDeliverySteered {
		t.Fatalf("SendToSubagent = %q, %v; want steered", delivery, err)
	}
	if p := SubagentInputPreview(owner, conv, "task-only"); len(p.Steers) != 1 || p.Steers[0] != "adjust" {
		t.Fatalf("preview = %+v, want the steer shown as queued", p)
	}
	close(release)
	waitSubagentIdle(t, owner, conv, "task-only")
}

// TestSubagentViewQueueQuestionsAnswerFromTheLiveChannel pins where a
// subagent view's per-repaint and per-keystroke questions are answered: from
// the channel this process holds, never from the subagent ledger. The view
// repaints its composer — and asks for the queue preview — after every input
// event, so a lookup that re-reads the whole ledger each time puts that cost on
// every wheel notch. The ledger is made unreadable mid-run here, so an answer
// that still goes through it comes back empty.
func TestSubagentViewQueueQuestionsAnswerFromTheLiveChannel(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	release := make(chan struct{})
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "x"}
	surface := SubagentSurface{OnReturned: func(string, []Input) {}}
	conv := "conv-live-channel"
	worker := "main:conv-live-channel:worker:00000000-0000-0000-0000-0000000004bb"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-live", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-live", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-live")
	for _, text := range []string{"one", "two"} {
		if got, err := SendToSubagent(context.Background(), owner, surface, conv, "task-live", Input{Text: text}); err != nil || got != SubagentDeliverySteered {
			t.Fatalf("steer %q = %q, %v; want steered", text, got, err)
		}
	}

	// From here on every ledger read fails: the file becomes a directory.
	root := fix.fac.subagentScopeRoot()
	ledger := filepath.Join(root, "state", "subagent-history.jsonl")
	saved, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ledger, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agent.GetMerged(root, agent.Query{SessionID: conv, TaskID: "task-live"}); err == nil {
		t.Fatal("the ledger is still readable, so this test would prove nothing")
	}

	if p := SubagentInputPreview(owner, conv, "task-live"); len(p.Steers) != 2 || p.Steers[0] != "one" || p.Steers[1] != "two" {
		t.Fatalf("SubagentInputPreview = %+v, want steers [one two] from the live channel", p)
	}
	if !SubagentRunning(owner, conv, "task-live") {
		t.Fatal("SubagentRunning = false, want true from the live channel")
	}
	if p := SubagentInputPreview(owner, "conv-other", "task-live"); p.Visible() {
		t.Fatalf("another conversation's preview = %+v, want nothing", p)
	}
	if p := SubagentInputPreview(owner, conv, "task-missing"); p.Visible() {
		t.Fatalf("unknown task's preview = %+v, want nothing", p)
	}
	if in, ok := RecallSubagentInput(owner, conv, "task-live"); !ok || in.Text != "two" {
		t.Fatalf("RecallSubagentInput = %+v, %v; want the newest steer", in, ok)
	}
	if n := DiscardSubagentInput(owner, conv, "task-live"); n != 1 {
		t.Fatalf("DiscardSubagentInput = %d, want 1", n)
	}

	// The execution's end appends to the ledger: give the file back first.
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, saved, 0o644); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitSubagentIdle(t, owner, conv, "task-live")
}

// A surface that does not read a subagent's queue on every paint — the web —
// must hear of every change to it, or its view keeps showing a message the
// model already has, or one the queue settled, as still queued and recallable.
func TestSubagentQueueChangesReachTheSurface(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	release := make(chan struct{})
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "x"}
	var mu sync.Mutex
	var previews []QueuePreview
	boundary := make(chan struct{}, 1)
	surface := SubagentSurface{
		OnReturned: func(string, []Input) { boundary <- struct{}{} },
		OnQueueChanged: func(agentKey string, preview QueuePreview) {
			if agentKey != "task-hook" {
				t.Errorf("OnQueueChanged key = %q, want the roster key", agentKey)
			}
			mu.Lock()
			previews = append(previews, preview)
			mu.Unlock()
		},
	}
	last := func() QueuePreview {
		mu.Lock()
		defer mu.Unlock()
		if len(previews) == 0 {
			return QueuePreview{}
		}
		return previews[len(previews)-1]
	}
	conv := "conv-queue-hook"
	worker := "main:conv-queue-hook:worker:00000000-0000-0000-0000-0000000005bb"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-hook", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	send := func(text string, want SubagentDelivery) {
		t.Helper()
		if got, err := SendToSubagent(context.Background(), owner, surface, conv, "task-hook", Input{Text: text}); err != nil || got != want {
			t.Fatalf("send %q = %q, %v; want %q", text, got, err, want)
		}
	}
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-hook", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-hook")
	send("one", SubagentDeliverySteered)
	send("two", SubagentDeliverySteered)
	if got := strings.Join(last().Steers, ","); got != "one,two" {
		t.Fatalf("surface preview steers = %q, want one,two", got)
	}

	// The model takes both steers and begins answering: the view must drop them.
	delivery := owner.Control.SessionQueue(worker).Runtime().BeginSteerDelivery(context.Background())
	if delivery == nil || !delivery.Commit() {
		t.Fatal("expected the running execution to take the steers")
	}
	if p := last(); len(p.Steers) != 0 {
		t.Fatalf("after delivery the surface still shows %v as queued", p.Steers)
	}

	// Recall takes back the message the model has not taken yet: it leaves the
	// queue, and the view stops showing it.
	send("later", SubagentDeliverySteered)
	if got := strings.Join(last().Steers, ","); got != "later" {
		t.Fatalf("surface preview steers = %q, want later", got)
	}
	if in, ok := RecallSubagentInput(owner, conv, "task-hook"); !ok || in.Text != "later" {
		t.Fatalf("RecallSubagentInput = %+v, %v; want later", in, ok)
	}
	if p := last(); p.Visible() {
		t.Fatalf("after recall the surface still shows %+v", p)
	}

	// A message the execution's end settles leaves the view as well.
	send("after", SubagentDeliverySteered)
	close(release)
	select {
	case <-boundary:
	case <-time.After(5 * time.Second):
		t.Fatal("the execution never reached its boundary")
	}
	if p := last(); p.Visible() {
		t.Fatalf("after the execution ended the surface still shows %+v", p)
	}
	waitSubagentIdle(t, owner, conv, "task-hook")
}

// A subagent's delivered steer is drawn from its runtime's delivery event, so
// nothing reads its queue's delivered list. The channel must drop that list
// itself, whatever surface is attached, or every steer the user ever sent the
// subagent — attachments and all — stays in memory for the life of the process.
func TestSubagentQueueKeepsNoDeliveredSteers(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.Events = &channelEventProbe{}
	release := make(chan struct{})
	owner.SubagentExecutor = &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "x"}
	surface := SubagentSurface{}
	conv := "conv-delivered"
	worker := "main:conv-delivered:worker:00000000-0000-0000-0000-0000000005cc"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-delivered", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	send := func(text string, want SubagentDelivery) {
		t.Helper()
		if got, err := SendToSubagent(context.Background(), owner, surface, conv, "task-delivered", Input{Text: text}); err != nil || got != want {
			t.Fatalf("send %q = %q, %v; want %q", text, got, err, want)
		}
	}
	if err := StartSubagentAutoContinue(context.Background(), owner, surface, conv, "task-delivered", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-delivered")
	send("steer", SubagentDeliverySteered)

	q := owner.Control.SessionQueue(worker)
	delivery := q.Runtime().BeginSteerDelivery(context.Background())
	if delivery == nil || !delivery.Commit() {
		t.Fatal("expected the running execution to take the steer")
	}
	if left := q.TakeDelivered(); len(left) != 0 {
		t.Fatalf("the subagent's queue still holds %d delivered steer(s)", len(left))
	}

	// The model took the steer, so the execution's end has nothing to hand
	// back; it only has to end.
	close(release)
	waitSubagentIdle(t, owner, conv, "task-delivered")
}

// TestSubagentContinuationReusesTheSubagentsPrefix pins the cache contract: a
// continuation appends to the worker session's own history, so the new
// execution's first request is the previous request plus the previous answer
// plus that message.
func TestSubagentContinuationReusesTheSubagentsPrefix(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "follow up answer")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	conv := "conv-prefix"
	worker := "main:conv-prefix:worker:00000000-0000-0000-0000-0000000006aa"
	fix.seedWorker(t, conv, worker, []llm.Message{
		llm.UserMessage(llm.Text("q1")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a1")}),
	})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-prefix", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "q1", Status: agent.StatusOK, Output: "a1", AgentType: "explore", AgentKind: "typed",
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-prefix", Input{Text: "follow up"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-prefix")
	requests := fix.llm.gotRequests()
	if len(requests) == 0 {
		t.Fatal("the user's execution sent no request")
	}
	want := []string{
		llm.RoleSystem + "|worker system",
		llm.RoleUser + "|q1",
		llm.RoleAssistant + "|a1",
		llm.RoleUser + "|follow up",
	}
	if got := messageTexts(requests[0]); len(got) != len(want) {
		t.Fatalf("user execution request = %v, want the previous request plus the message", got)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("user execution request row %d = %q, want %q", i, got[i], want[i])
			}
		}
	}
}

// TestSubagentOfAnotherConversationIsNotFound pins the channel's tenancy: an
// agent key is resolved inside one conversation, so another conversation's
// subagent is not found.
func TestSubagentOfAnotherConversationIsNotFound(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	conv := "conv-tenant"
	worker := "main:conv-tenant:worker:00000000-0000-0000-0000-0000000007aa"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-tenant", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if _, err := SendToSubagent(context.Background(), owner, SubagentSurface{}, "conv-other", "task-tenant", Input{Text: "hi"}); !errors.Is(err, ErrSubagentNotFound) {
		t.Fatalf("SendToSubagent err = %v, want ErrSubagentNotFound", err)
	}
}

// A continuation carries a trusted explicit skill selection, so the execution
// it starts activates that skill — the subagent's counterpart of a skill turn in
// the conversation (plan 007 §1).
func TestSubagentContinuationActivatesTheSkillItSelected(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "done")
	owner := fix.fac.Owner
	owner.Control = NewController()
	conv := "conv-skill"
	worker := "main:conv-skill:worker:00000000-0000-0000-0000-0000000000bb"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-skill", RunID: "seed-run", SessionID: conv, WorkerSessionID: worker,
		Task: "activate", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed",
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	ex := &channelTestExecutor{store: fix.store, answer: "done", started: make(chan struct{}, 1)}
	owner.SubagentExecutor = ex

	in := Input{Text: "/my-skill", SkillName: "my-skill", SkillPath: "/skills/my-skill/SKILL.md"}
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-skill", in); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	select {
	case <-ex.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the subagent execution never started")
	}
	waitSubagentIdle(t, owner, conv, "task-skill")

	selection, ok := explicitSkillSelectionFromContext(ex.contextSeen())
	if !ok {
		t.Fatal("the execution context carried no explicit skill selection")
	}
	if selection.SkillName != "my-skill" || selection.SkillPath != "/skills/my-skill/SKILL.md" {
		t.Fatalf("skill selection = %#v, want my-skill at /skills/my-skill/SKILL.md", selection)
	}
}

// A user-driven execution's ended event must name the same dispatch its spawn
// did. A user-driven execution has no dispatching tool call, so both carry an
// empty ParentToolCallID and TaskIndex 0; reusing the original record's would
// bind the end to the subagent_run/send call that first dispatched this
// subagent, settling that (already finished) card instead and leaving this
// execution's own card stuck "Running" in the conversation (plan 007 §3,
// found on the real device).
func TestUserDrivenExecutionEndsWithTheSpawnIdentity(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "done")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	conv := "conv-identity"
	worker := "main:conv-identity:worker:00000000-0000-0000-0000-0000000000cc"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-id", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "original", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed",
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
		ParentToolCallID: "call_original", TaskIndex: 0,
	})
	ex := &channelTestExecutor{store: fix.store, answer: "done"}
	owner.SubagentExecutor = ex

	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-id", Input{Text: "go"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentIdle(t, owner, conv, "task-id")
	waitProbeEvent(t, probe, event.RunEventSubagentSpawned, 1)
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)

	spawns := probe.ofType(event.RunEventSubagentSpawned)
	ends := probe.ofType(event.RunEventSubagentEnded)
	if len(spawns) != 1 || len(ends) != 1 {
		t.Fatalf("spawned=%d ended=%d, want one each", len(spawns), len(ends))
	}
	var spawned event.SubagentSpawnedPayload
	var ended event.SubagentEndedPayload
	if err := json.Unmarshal(spawns[0].Payload, &spawned); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(ends[0].Payload, &ended); err != nil {
		t.Fatal(err)
	}
	if spawned.ParentToolCallID != "" {
		t.Fatalf("the spawn named a dispatching call %q, want none for a user-driven execution", spawned.ParentToolCallID)
	}
	if ended.ParentToolCallID != spawned.ParentToolCallID || ended.TaskIndex != spawned.TaskIndex {
		t.Fatalf("ended identity = (%q,%d), want the spawn's (%q,%d)", ended.ParentToolCallID, ended.TaskIndex, spawned.ParentToolCallID, spawned.TaskIndex)
	}
}

// A fork's continuation drives its own run the way its first execution did: the
// request it sends speaks for the fork's run, not for the run that dispatched
// the continuation. The dispatcher's run id must not travel into the child's
// requests, or the child's compaction guard and its approvals are filed under
// the parent's run.
func TestForkContinuationSpeaksUnderItsOwnRun(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system", "continuing")
	workerID := "main:conv-ownrun:worker:11111111-2222-3333-4444-555555555555"
	fix.seedWorker(t, "conv-ownrun", workerID, []llm.Message{
		llm.UserMessage(llm.Text("forked directive")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("fork finding")}),
	})
	if _, _, err := fix.store.FreezeSessionPromptState(context.Background(), workerID, forkSystemPromptKey, "frozen fork system"); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-ownrun",
		AgentID:         "fork-ownrun-agent",
		RunID:           "child-own-run",
		ParentRunID:     "parent-1",
		SessionID:       "conv-ownrun",
		WorkerSessionID: workerID,
		Task:            "forked directive",
		Status:          agent.StatusOK,
		Output:          "fork finding",
		AgentType:       "fork",
		AgentKind:       "fork",
		RuntimeKind:     "fork_subagent",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
	}); err != nil {
		t.Fatal(err)
	}
	// The continuation is dispatched during the parent's turn: the ctx carries
	// the parent's run id, exactly as production's dispatching turn does.
	ctx := toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "conv-ownrun"), "parent-1"), "call-1")
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-ownrun", Message: "go on"}); err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	contexts := fix.llm.gotContexts()
	if len(contexts) == 0 {
		t.Fatal("the continuation sent no request")
	}
	for i, reqCtx := range contexts {
		if got := toolpkg.RunIDFromContext(reqCtx); got != "child-own-run" {
			t.Fatalf("request %d spoke for run %q, want the fork's own run %q", i, got, "child-own-run")
		}
		if got := llm.AgentSessionIDFromContext(reqCtx); got != workerID {
			t.Fatalf("request %d carried agent session %q, want the worker session %q", i, got, workerID)
		}
	}
}

// subagentSwitchTestConfig is one primary agent with an explicit subagent
// switch of its own, under a global switch it may or may not share.
func subagentSwitchTestConfig(global, own *bool) *appcfg.Root {
	return &appcfg.Root{Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{EnableSubagent: global},
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, EnableSubagent: own},
		},
	}}
}

// Subagent capability has two switches — agents.defaults.enable_subagent and
// the primary agent's own enable_subagent — and the agent's own wins in both
// directions. The tool surface is the first thing either governs.
func TestRegisterSubagentToolHonoursThePrimaryAgentSwitch(t *testing.T) {
	register := func(t *testing.T, cfg *appcfg.Root) bool {
		t.Helper()
		a, err := agent.New(noopLLM{}, "main", "main")
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		fac := Factory{
			AgentName: "main",
			Home:      t.TempDir(),
			Tools:     toolpkg.NewState(t.TempDir()),
			AppCfg:    cfg,
			Owner:     &Runner{Deps: (&Deps{}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
		}
		if err := RegisterSubagentTool(a, fac); err != nil {
			t.Fatalf("RegisterSubagentTool: %v", err)
		}
		_, ok := aToolByName(a, "subagent_run")
		return ok
	}

	if register(t, subagentSwitchTestConfig(boolPtr(true), boolPtr(false))) {
		t.Fatal("an agent that switched subagents off was still handed subagent_run")
	}
	if !register(t, subagentSwitchTestConfig(boolPtr(false), boolPtr(true))) {
		t.Fatal("an agent that switched subagents on was not handed subagent_run")
	}
	if !register(t, subagentSwitchTestConfig(boolPtr(true), nil)) {
		t.Fatal("an agent that never touched the switch did not follow the global one")
	}
}

// subagentCustomConfig is one primary agent with a custom read-only subagent
// and a second one it disabled, which is what the enum it is prompted with has
// to reflect.
func subagentCustomConfig() *appcfg.Root {
	return &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "deepseek", Model: "deepseek-v4-flash",
		APIKey: "key", BaseURL: "http://flash.test/v1",
	}), Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{EnableSubagent: boolPtr(true)},
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {
				Primary: true,
				// The model a subagent's `model:` reference names has to be a
				// row this agent actually holds: a reference that resolves to
				// nothing pins nothing (plan 261).
				DefaultModel: "llm-1",
				Subagents: []appcfg.SubagentConfig{
					{Name: "verification", Enabled: boolPtr(false)},
					{
						Name:            "repo-scout",
						Description:     "Finds the files a task touches",
						SystemPrompt:    "You are repo-scout.",
						Model:           "deepseek/deepseek-v4-flash",
						ReasoningEffort: "low",
						Tools:           appcfg.SubagentToolsReadOnly,
					},
				},
			},
		},
	}}
}

// The subagent_type field the model reads is this agent's catalog: its own
// custom subagents are offered with the description that tells the model when
// to pick them, and a built-in it disabled is not offered at all.
func TestSubagentTypeEnumListsCustomAndHidesDisabled(t *testing.T) {
	cfg := subagentCustomConfig()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	fac := Factory{
		AgentName: "main",
		Home:      t.TempDir(),
		Tools:     toolpkg.NewState(t.TempDir()),
		AppCfg:    cfg,
		Owner:     &Runner{Deps: (&Deps{}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
	}
	if err := RegisterSubagentTool(a, fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	registered, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run was not registered while the family is enabled")
	}
	props, _ := registered.InputSchema()["properties"].(map[string]any)
	field, _ := props["subagent_type"].(map[string]any)
	if field == nil {
		t.Fatalf("subagent_type schema missing: %#v", registered.InputSchema())
	}
	var names []string
	if list, ok := field["enum"].([]any); ok {
		for _, name := range list {
			names = append(names, fmt.Sprint(name))
		}
	}
	enum := strings.Join(names, ",")
	if !strings.Contains(enum, "repo-scout") {
		t.Fatalf("enum %q does not offer the agent's own subagent", enum)
	}
	// A built-in is always on (P5): the enum offers it whatever its entry
	// pins, and a disabled custom subagent is what stays hidden.
	if !strings.Contains(enum, "verification") {
		t.Fatalf("enum %q must offer the always-on built-in", enum)
	}
	description := fmt.Sprint(field["description"])
	if !strings.Contains(description, "Finds the files a task touches") {
		t.Fatalf("description %q does not describe the custom subagent", description)
	}
}

// The model and reasoning effort the primary agent configures for a subagent
// are what the execution runs on: recorded with the entry, pinned on the run's
// context the routing wrapper reads, and announced when it starts.
func TestCustomSubagentModelAndEffortReachTheEntry(t *testing.T) {
	cfg := subagentCustomConfig()
	probe := &dispatchProbe{}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{AgentName: "main", Home: home, AppCfg: cfg, Owner: owner}

	var pinned SubagentModelOverride
	var pinnedSet bool
	prep, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-custom-model",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(runCtx context.Context, _ Factory, prep preparedSubagent) (string, error) {
			pinned, pinnedSet = SubagentModelOverrideFromContext(prep.ctx)
			return runSubagentExecution(runCtx, fac, prep.entry, "", func(context.Context) (string, error) {
				return "done", nil
			})
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if prep.entry.ModelProvider != "deepseek" || prep.entry.Model != "deepseek-v4-flash" {
		t.Fatalf("entry model = %q/%q, want the configured one", prep.entry.ModelProvider, prep.entry.Model)
	}
	if prep.entry.ReasoningEffort != "low" {
		t.Fatalf("entry effort = %q, want the configured one", prep.entry.ReasoningEffort)
	}
	if !pinnedSet || pinned.Model != "deepseek-v4-flash" || pinned.Effort != "low" {
		t.Fatalf("the run's context pinned %#v (set=%v), want the configured model and effort", pinned, pinnedSet)
	}
	// The pin carries the row, not just the pair: a client built for this run
	// must reach the configured row, and the same pair may be configured twice.
	if want := "llm-1"; pinned.ModelID != want {
		t.Fatalf("the run's pinned model id = %q, want the configured row %q", pinned.ModelID, want)
	}
	if len(probe.spawned) != 1 {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
	if got := probe.spawned[0]; got.Model != "deepseek-v4-flash" || got.Effort != "low" {
		t.Fatalf("spawn announced %q/%q effort %q, want the configured model and effort", got.Provider, got.Model, got.Effort)
	}
}

// TestSubagentModelPinReachesItsRowsEndpoint pins plan 261's sixth item: a
// subagent type configured with `model: <row id>` pins that row, and the client
// built for its runs requests that row's endpoint — two rows of one
// provider/model reach two servers, and only the id tells them apart.
func TestSubagentModelPinReachesItsRowsEndpoint(t *testing.T) {
	var firstHits, secondHits int64
	respond := func(hits *int64) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			atomic.AddInt64(hits, 1)
			rw.Header().Set("Content-Type", "text/event-stream")
			frames := []string{
				`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`,
				`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			}
			for _, frame := range frames {
				_, _ = fmt.Fprintf(rw, "data: %s\n\n", frame)
			}
			_, _ = fmt.Fprint(rw, "data: [DONE]\n\n")
		}
	}
	first := httptest.NewServer(respond(&firstHits))
	defer first.Close()
	second := httptest.NewServer(respond(&secondHits))
	defer second.Close()
	t.Setenv("FOREBRAIN_TWIN_PIN_TEST_KEY", "test-key")
	key := "${FOREBRAIN_TWIN_PIN_TEST_KEY}"
	secondID := "llm-2"
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-5", APIKey: key, BaseURL: first.URL + "/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-5", APIKey: key, BaseURL: second.URL + "/v1"}), Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{EnableSubagent: boolPtr(true)},
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {
				Primary:      true,
				DefaultModel: "llm-1",
				Subagents: []appcfg.SubagentConfig{{
					Name: "repo-scout", Description: "Finds the files a task touches", Model: secondID,
				}},
			},
		},
	}}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{AgentName: "main", Home: home, AppCfg: cfg, Owner: owner}

	var pinned SubagentModelOverride
	var pinnedSet bool
	if _, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-twin-pin",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			pinned, pinnedSet = SubagentModelOverrideFromContext(prep.ctx)
			return "done", nil
		},
	}); err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if !pinnedSet {
		t.Fatal("the run's context pinned no model")
	}
	if pinned.ModelID != secondID || pinned.Provider != "openai" || pinned.Model != "gpt-5" {
		t.Fatalf("pinned %#v, want the row %q", pinned, secondID)
	}

	// The client a run of this type builds requests the pinned row.
	client, err := ConfiguredModelClientWithEffort(cfg, "repo-scout", pinned.ModelID, pinned.Provider, pinned.Model, pinned.Effort)
	if err != nil {
		t.Fatalf("ConfiguredModelClientWithEffort: %v", err)
	}
	if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := atomic.LoadInt64(&secondHits); got != 1 {
		t.Fatalf("the pinned row's endpoint got %d requests, want 1", got)
	}
	if got := atomic.LoadInt64(&firstHits); got != 0 {
		t.Fatalf("the first twin got %d requests, want 0", got)
	}

	// Without the row the same pair resolves to the first twin: the id is what
	// routes this run, not the pair the two rows share.
	client, err = ConfiguredModelClientWithEffort(cfg, "repo-scout", "", pinned.Provider, pinned.Model, pinned.Effort)
	if err != nil {
		t.Fatalf("ConfiguredModelClientWithEffort without the id: %v", err)
	}
	if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := atomic.LoadInt64(&firstHits); got != 1 {
		t.Fatalf("the pair alone reached the first twin %d times, want 1", got)
	}
}

// A model chosen at dispatch time is the user's decision and outranks what the
// primary agent configured for the type.
func TestDispatchOverrideOutranksAgentSubagentModel(t *testing.T) {
	cfg := subagentCustomConfig()
	probe := &dispatchProbe{}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{AgentName: "main", Home: home, AppCfg: cfg, Owner: owner}

	ctx := WithSubagentModelOverride(dispatchTestCtx(), SubagentModelOverride{
		Provider: "openai", Model: "gpt-4o", Effort: "high",
	})
	prep, _, err := dispatchSubagent(ctx, fac, subagentDispatch{
		taskID:  "task-override",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(runCtx context.Context, _ Factory, prep preparedSubagent) (string, error) {
			return runSubagentExecution(runCtx, fac, prep.entry, "", func(context.Context) (string, error) {
				return "done", nil
			})
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if prep.entry.ModelProvider != "openai" || prep.entry.Model != "gpt-4o" || prep.entry.ReasoningEffort != "high" {
		t.Fatalf("entry = %q/%q effort %q, want the dispatch-time choice", prep.entry.ModelProvider, prep.entry.Model, prep.entry.ReasoningEffort)
	}
	if len(probe.spawned) != 1 || probe.spawned[0].Model != "gpt-4o" {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
}

// The model a dispatch decides on is one fact, recorded and pinned: what the
// spawned event announces is what the record carries and what the execution's
// context routes its requests to. Three surfaces reading one value is the
// contract; a surface that resolved its own is free to disagree with the other
// two, which is how a run gets announced on one model and served by another.
func TestDispatchPinsTheSameModelItRecords(t *testing.T) {
	cfg := subagentCustomConfig()
	probe := &dispatchProbe{}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), Events: probe, SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{AgentName: "main", Home: home, AppCfg: cfg, Owner: owner}

	var pinned SubagentModelOverride
	var execCtx context.Context
	prep, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-same-model",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(runCtx context.Context, _ Factory, prep preparedSubagent) (string, error) {
			pinned, _ = SubagentModelOverrideFromContext(prep.ctx)
			execCtx = subagentExecContext(prep)
			return runSubagentExecution(runCtx, fac, prep.entry, "", func(context.Context) (string, error) {
				return "done", nil
			})
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	want := SubagentModelOverride{
		ModelID:  "llm-1",
		Provider: prep.entry.ModelProvider,
		Model:    prep.entry.Model,
		Effort:   prep.entry.ReasoningEffort,
	}
	if !want.valid() {
		t.Fatalf("the dispatch recorded no model: %#v", prep.entry)
	}
	if pinned != want {
		t.Fatalf("the prepared context pinned %#v, want the record's model %#v", pinned, want)
	}
	if got, ok := SubagentModelOverrideFromContext(execCtx); !ok || got != want {
		t.Fatalf("the exec context pinned %#v (set=%v), want the record's model %#v", got, ok, want)
	}
	if len(probe.spawned) != 1 {
		t.Fatalf("spawn notifications = %#v", probe.spawned)
	}
	if got := probe.spawned[0]; got.Provider != want.Provider || got.Model != want.Model || got.Effort != want.Effort {
		t.Fatalf("the spawn announced %q/%q effort %q, want the record's model %#v", got.Provider, got.Model, got.Effort, want)
	}
}

// The context a dispatch's execution runs under keeps the model it was
// announced with on every path: what a request is routed to on that context is
// the record's model, the typed tagging still applies, and a fork's execution
// is built from the same prepared context — so the dispatching runtime's
// snapshot, the reason that path once started from the dispatching context
// instead, is still there next to the pin.
func TestSubagentExecContextKeepsThePinnedModel(t *testing.T) {
	cfg := subagentCustomConfig()
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{AgentName: "main", Home: home, AppCfg: cfg, Owner: owner}

	var execCtx context.Context
	prep, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:  "task-exec-ctx",
		task:    "scout the repo",
		subtype: "repo-scout",
		resolve: SubagentCatalogFor(cfg, "main").ResolvePublic,
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			execCtx = subagentExecContext(prep)
			return "done", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if _, model := owner.agentModelFor(execCtx); model != prep.entry.Model {
		t.Fatalf("routed model = %q, want the recorded %q", model, prep.entry.Model)
	}
	if got := toolpkg.SubagentTypeFromContext(execCtx); got != "repo-scout" {
		t.Fatalf("subtype on the exec context = %q, want the typed tagging kept", got)
	}
	if want := subagentRosterKey(prep.entry); toolpkg.HookAgentIDFromContext(execCtx) != want {
		t.Fatalf("roster key = %q, want %q", toolpkg.HookAgentIDFromContext(execCtx), want)
	}

	// A fork takes the conversation's model and runs on the parent's snapshot.
	runner, store := newSessionRoutingRunner(t, nil)
	runner.SubagentExecutor = &fixedSubagentExecutor{output: "done"}
	if err := store.Ensure(context.Background(), "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(context.Background(), "session-1", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-b",
	}); err != nil {
		t.Fatal(err)
	}
	forkFac := Factory{AgentName: "main", Home: runner.Deps.Home, AppCfg: runner.Deps.Config(), Owner: runner}
	forkCtx := withForkRuntimeSnapshot(dispatchTestCtx(), []llm.Message{llm.UserMessage(llm.Text("earlier work"))})
	prepFork, _, err := dispatchSubagent(forkCtx, forkFac, subagentDispatch{
		taskID:  "task-fork-exec-ctx",
		task:    "fork it",
		resolve: agent.ResolvePublicSubtype,
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			execCtx = subagentExecContext(prep)
			return "done", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent (fork): %v", err)
	}
	if prepFork.entry.Model != "gpt-b" {
		t.Fatalf("the fork's record model = %q, want the conversation's", prepFork.entry.Model)
	}
	if _, ok := forkRuntimeSnapshotFromContext(execCtx); !ok {
		t.Fatal("the fork's exec context lost the dispatching runtime's snapshot")
	}
	if pin, ok := SubagentModelOverrideFromContext(execCtx); !ok || pin.Model != "gpt-b" {
		t.Fatalf("the fork's exec context pinned %#v (set=%v), want the record's model", pin, ok)
	}
	if _, model := runner.agentModelFor(execCtx); model != "gpt-b" {
		t.Fatalf("the fork's routed model = %q, want the record's", model)
	}
}

// A subagent type with no model of its own follows the conversation, and which
// model that is gets decided once, at dispatch: the run is announced with the
// conversation's model of that moment and keeps it for its whole life, so a
// conversation that switches models mid-run cannot leave this execution
// announced as one model and served by another.
func TestSubagentFollowsTheConversationModelAtDispatchOnly(t *testing.T) {
	runner, store := newSessionRoutingRunner(t, nil)
	runner.SubagentExecutor = &fixedSubagentExecutor{output: "done"}
	ctx := context.Background()
	if err := store.Ensure(ctx, "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "session-1", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-b", Effort: "high",
	}); err != nil {
		t.Fatal(err)
	}
	fac := Factory{AgentName: "main", Home: runner.Deps.Home, AppCfg: runner.Deps.Config(), Owner: runner}

	dispatch := func(taskID string) (preparedSubagent, context.Context) {
		t.Helper()
		var execCtx context.Context
		prep, _, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
			taskID:  taskID,
			task:    "look around",
			subtype: "general-purpose",
			resolve: agent.ResolvePublicSubtype,
			run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
				execCtx = subagentExecContext(prep)
				return "done", nil
			},
		})
		if err != nil {
			t.Fatalf("dispatchSubagent(%s): %v", taskID, err)
		}
		return prep, execCtx
	}

	prep, execCtx := dispatch("task-follow")
	if prep.entry.Model != "gpt-b" || prep.entry.ModelProvider != "openai" {
		t.Fatalf("record = %q/%q, want the conversation's model at dispatch", prep.entry.ModelProvider, prep.entry.Model)
	}
	if _, model := runner.agentModelFor(execCtx); model != "gpt-b" {
		t.Fatalf("routed model = %q, want the conversation's model at dispatch", model)
	}

	// The conversation moves on while this execution is running: it keeps the
	// model it was announced with, and the next dispatch takes the new one.
	if _, err := store.SaveSessionModelSelection(ctx, "session-1", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-a",
	}); err != nil {
		t.Fatal(err)
	}
	if _, model := runner.agentModelFor(execCtx); model != "gpt-b" {
		t.Fatalf("running execution routed to %q after the conversation switched; it was announced as gpt-b", model)
	}
	if pin, ok := SubagentModelOverrideFromContext(execCtx); !ok || pin.Model != "gpt-b" {
		t.Fatalf("running execution pinned %#v (set=%v), want the model it was announced with", pin, ok)
	}
	if next, _ := dispatch("task-follow-next"); next.entry.Model != "gpt-a" {
		t.Fatalf("the next dispatch recorded %q, want the conversation's new model", next.entry.Model)
	}
}

// The model a dispatch decided reaches the worker in the request that writes the
// execution's transcript, and the context the executor runs under is pinned to
// it: the worker records what the run was announced with instead of resolving a
// model of its own, which is how rows came to be written under a model the run
// never called.
func TestExecSubagentHandsTheRecordedModelToTheWorker(t *testing.T) {
	runner, store := newSessionRoutingRunner(t, nil)
	exec := &fixedSubagentExecutor{output: "done"}
	runner.SubagentExecutor = exec
	ctx := context.Background()
	if err := store.Ensure(ctx, "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "session-1", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-b",
	}); err != nil {
		t.Fatal(err)
	}
	fac := Factory{AgentName: "main", Home: runner.Deps.Home, AppCfg: runner.Deps.Config(), Owner: runner}

	if _, err := execGeneralSubagent(dispatchTestCtx(), fac, "task-worker-model", "short title", "do work", "general-purpose", ""); err != nil {
		t.Fatalf("execGeneralSubagent: %v", err)
	}
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if exec.model != "gpt-b" {
		t.Fatalf("the worker's request carried model %q, want the dispatch's", exec.model)
	}
	if exec.pinnedModel != "gpt-b" {
		t.Fatalf("the worker ran pinned to %q, want the dispatch's", exec.pinnedModel)
	}
}

// A custom subagent is configuration, so its record can outlive its type: the
// agent deleted it since. Continuing that record says so rather than running the
// follow-up under some other definition.
func TestContinueAfterCustomSubagentDeletedSaysSo(t *testing.T) {
	cfg := &appcfg.Root{Agents: appcfg.AgentsSection{Defaults: appcfg.AgentDefaults{EnableSubagent: boolPtr(true)}}}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{
		AgentName:     "main",
		Home:          home,
		WorkspaceRoot: filepath.Join(home, "workspaces", "acme"),
		AppCfg:        cfg,
		Owner:         owner,
	}
	root := fac.subagentScopeRoot()
	if root == "" {
		t.Fatal("the test factory has no ledger root")
	}
	if err := agent.AppendHistory(root, agent.HistoryEntry{
		TaskID:    "custom-gone",
		SessionID: "session-1",
		AgentKind: "typed",
		AgentType: "repo-scout",
		DefSource: SubagentSourceCustom,
		Task:      "scout the repo",
		Status:    agent.StatusOK,
		Output:    "scouted",
		UpdatedAt: 1,
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}

	_, err := continueSubagentExecution(dispatchTestCtx(), fac, &SubagentContinueInput{
		TaskID: "custom-gone", Message: "keep going",
	})
	if err == nil {
		t.Fatal("a continuation of a deleted custom subagent ran")
	}
	if !strings.Contains(err.Error(), `subagent type "repo-scout" no longer exists for this agent`) {
		t.Fatalf("refusal = %v", err)
	}
}

// Disabling a custom subagent is not deleting it: the type is still in this
// agent's configuration, so a continuation of its record has to say it is
// disabled rather than tell the model the type no longer exists.
func TestContinueAfterCustomSubagentDisabledSaysDisabled(t *testing.T) {
	cfg := &appcfg.Root{Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{EnableSubagent: boolPtr(true)},
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {
				Primary: true,
				Subagents: []appcfg.SubagentConfig{
					{Name: "repo-scout", Description: "Finds the files a task touches", Enabled: boolPtr(false)},
				},
			},
		},
	}}
	home := t.TempDir()
	owner := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg), SubagentExecutor: &fixedSubagentExecutor{output: "done"}}
	fac := Factory{
		AgentName:     "main",
		Home:          home,
		WorkspaceRoot: filepath.Join(home, "workspaces", "acme"),
		AppCfg:        cfg,
		Owner:         owner,
	}
	root := fac.subagentScopeRoot()
	if root == "" {
		t.Fatal("the test factory has no ledger root")
	}
	if err := agent.AppendHistory(root, agent.HistoryEntry{
		TaskID:    "custom-off",
		SessionID: "session-1",
		AgentKind: "typed",
		AgentType: "repo-scout",
		DefSource: SubagentSourceCustom,
		Task:      "scout the repo",
		Status:    agent.StatusOK,
		Output:    "scouted",
		UpdatedAt: 1,
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}

	_, err := continueSubagentExecution(dispatchTestCtx(), fac, &SubagentContinueInput{
		TaskID: "custom-off", Message: "keep going",
	})
	if err == nil {
		t.Fatal("a continuation of a disabled custom subagent ran")
	}
	if !strings.Contains(err.Error(), `subagent_type "repo-scout" is disabled for this agent`) {
		t.Fatalf("refusal = %v", err)
	}
	if strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("refusal = %v claims the disabled type was deleted", err)
	}
}

// customSubagentSend is a finished custom-subagent record ("repo-scout", typed,
// DefSource custom) in a conversation, owned by a runner whose primary agent
// "main" is configured with subagents. A nil subagents slice leaves the agent
// with no definition at all, which is the "deleted since" state.
type customSubagentSend struct {
	owner *Runner
	ex    *channelTestExecutor
	fac   Factory
	conv  string
}

func newCustomSubagentSend(t *testing.T, subagents []appcfg.SubagentConfig) customSubagentSend {
	t.Helper()
	fix := newPersistenceFixture(t, "worker system", "model answer")
	owner := fix.fac.Owner
	owner.Control = NewController()
	owner.AgentName = "main"
	cfg := &appcfg.Root{Agents: appcfg.AgentsSection{Defaults: appcfg.AgentDefaults{EnableSubagent: boolPtr(true)}}}
	if subagents != nil {
		cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {Primary: true, Subagents: subagents}}
	}
	owner.SetConfig(cfg)
	conv := "conv-custom-send"
	worker := "main:conv-custom-send:worker:00000000-0000-0000-0000-0000000000aa"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-x", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "scout", Status: agent.StatusOK, AgentType: "repo-scout", AgentKind: "typed", DefSource: SubagentSourceCustom,
		RuntimeKind: "typed_subagent", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	ex := &channelTestExecutor{store: fix.store, answer: "ok", started: make(chan struct{}, 1)}
	owner.SubagentExecutor = ex
	return customSubagentSend{owner: owner, ex: ex, fac: fix.fac, conv: conv}
}

// startedContext sends one user message and returns the context the execution
// ran under.
func (s customSubagentSend) startedContext(t *testing.T) context.Context {
	t.Helper()
	if err := StartSubagentAutoContinue(context.Background(), s.owner, SubagentSurface{}, s.conv, "task-x", Input{Text: "hello"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	select {
	case <-s.ex.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the execution never started")
	}
	waitSubagentIdle(t, s.owner, s.conv, "task-x")
	return s.ex.contextSeen()
}

// A message addressed to a custom subagent its agent no longer defines is
// refused before anything runs: the type's tool policy was configuration, and
// there is no longer any to hold the run to.
func TestUserMessageToDeletedCustomSubagentIsRefused(t *testing.T) {
	s := newCustomSubagentSend(t, nil)
	err := StartSubagentAutoContinue(context.Background(), s.owner, SubagentSurface{}, s.conv, "task-x", Input{Text: "hello"})
	if err == nil {
		t.Fatalf("StartSubagentAutoContinue = nil; want a refusal")
	}
	if !strings.Contains(err.Error(), `subagent type "repo-scout" no longer exists for this agent`) {
		t.Fatalf("refusal = %v", err)
	}
	select {
	case <-s.ex.started:
		t.Fatal("a refused continuation started an execution")
	default:
	}
	record, ok, gerr := agent.GetMerged(s.fac.subagentScopeRoot(), agent.Query{SessionID: s.conv, TaskID: "task-x"})
	if gerr != nil || !ok || record.Status != agent.StatusOK {
		t.Fatalf("the record changed: %+v ok=%v err=%v", record, ok, gerr)
	}
}

// A configured custom subagent keeps running under its own policy when the user
// writes to it — the regression this pins is the policy riding the user-driven
// path's context.
func TestUserMessageToConfiguredCustomSubagentRunsUnderItsPolicy(t *testing.T) {
	s := newCustomSubagentSend(t, []appcfg.SubagentConfig{
		{Name: "repo-scout", Description: "d", SystemPrompt: "p", Tools: appcfg.SubagentToolsReadOnly},
	})
	ctx := s.startedContext(t)
	if _, ok := toolpkg.SubagentToolPolicyFromContext(ctx); !ok {
		t.Fatal("the user-driven execution carries no tool policy")
	}
	st := toolpkg.NewState(t.TempDir())
	for _, name := range []string{"write_file", "edit_file", "subagent_run"} {
		if err := st.GuardTool(ctx, name); err == nil {
			t.Errorf("a read-only custom subagent may call %s", name)
		}
	}
	if err := st.GuardTool(ctx, "read_file"); err != nil {
		t.Fatalf("read_file refused: %v", err)
	}
}

// Disabling is not deleting: the user may still talk to a subagent they
// switched off (only the model is kept from dispatching it), and it still runs
// under its policy.
func TestUserMessageToDisabledCustomSubagentStillRuns(t *testing.T) {
	s := newCustomSubagentSend(t, []appcfg.SubagentConfig{
		{Name: "repo-scout", Description: "d", SystemPrompt: "p", Tools: appcfg.SubagentToolsReadOnly, Enabled: boolPtr(false)},
	})
	ctx := s.startedContext(t)
	if _, ok := toolpkg.SubagentToolPolicyFromContext(ctx); !ok {
		t.Fatal("a disabled custom subagent lost its policy")
	}
}

// TestSubagentTransportRetryIsPublishedAndRetried pins the subagent half of
// the network retry: a subagent's LLM call that dies on the network retries
// through the same chain the primary agent uses, and the failure/retry reach
// the surfaces as one transport_retry event tagged with the roster key — so
// the subagent's own view draws the same error/retry cards the conversation
// does, never the conversation's transcript.
func TestSubagentTransportRetryIsPublishedAndRetried(t *testing.T) {
	probe := &streamProbe{}
	childCtx := subagentRunContext(context.Background(), nil, probe, "child-run-1", "session-1", agent.HistoryEntry{TaskID: "task-search-1"})

	inner := &netRetryTestLLM{
		deltas:  []string{"dead ", "words"},
		failure: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")},
	}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)
	res, err := wrapped.Execute(childCtx, nil, nil)
	if err != nil {
		t.Fatalf("subagent Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the retried attempt's answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (the dropped stream retried)", inner.calls)
	}
	if len(probe.transportRetry) != 2 {
		t.Fatalf("transport_retry events = %#v, want the retry and its cleared notice", probe.transportRetry)
	}
	tr := probe.transportRetry[0]
	if tr.AgentID != "task-search-1" {
		t.Fatalf("transport_retry agent = %q, want the roster key so the card lands in the subagent's view", tr.AgentID)
	}
	if tr.Retry != 1 || tr.Total != 3 || tr.Cleared || tr.Error == "" || tr.WaitMs <= 0 {
		t.Fatalf("transport_retry payload = %+v, want retry 1/3 in flight with the failure and a wait", tr)
	}
	if !probe.transportRetry[1].Cleared {
		t.Fatalf("transport_retry events = %#v, want the cleared notice second", probe.transportRetry)
	}
}

// TestSubagentServerMidResponseSpendsNetworkRetryBudget pins the subagent half
// of the mid-response server-error rule: the error that used to fail a child
// with "Server error mid-response. The response above may be incomplete."
// spends network_retry_max on the shared chain, publishes its retry cards
// under the child's roster key, and recovers or gives up as a network retry.
func TestSubagentServerMidResponseSpendsNetworkRetryBudget(t *testing.T) {
	t.Run("recovers on the first budget retry", func(t *testing.T) {
		probe := &streamProbe{}
		const convID = "conv-sub-server-retry"
		store, runID := newProgressStore(t, convID)
		st := toolpkg.NewState(t.TempDir())
		childCtx := subagentRunContext(context.Background(), nil, probe, runID, convID, agent.HistoryEntry{TaskID: "task-search-1"})
		childCtx = llm.WithAgentSessionID(toolpkg.WithRunID(childCtx, runID), convID)

		inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
			func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
				sink.OnReasoningDelta("child thought")
				sink.OnReasoningDone()
				sink.OnDelta("child partial")
				return nil, &llm.APIError{Type: "api_error", Message: "child upstream error"}
			},
			func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
				sink.OnDelta("child full answer")
				msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("child full answer")})
				return &llm.Result{Message: &msg}, nil
			},
		}}
		w := wrapToolOrchestrationLLMWithProgress(wrapNetworkRetryLLM(inner, 2, 0), st, "", store, func(context.Context) string { return "child-model" })
		res, err := w.Execute(childCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
		if err != nil {
			t.Fatalf("subagent Execute: %v, want recovery on network budget", err)
		}
		if res == nil || res.Message == nil || res.Message.TextContent() != "child full answer" {
			t.Fatalf("subagent result = %+v, want recovered answer", res)
		}
		if inner.calls != 2 {
			t.Fatalf("provider calls = %d, want 2", inner.calls)
		}
		var live []event.TransportRetryPayload
		var cleared int
		for _, tr := range probe.transportRetry {
			if tr.AgentID != "task-search-1" {
				t.Fatalf("transport_retry agent = %q, want the child's roster key", tr.AgentID)
			}
			if tr.Cleared {
				cleared++
			} else {
				live = append(live, tr)
			}
		}
		if len(live) != 1 || live[0].Retry != 1 || live[0].Total != 2 || cleared == 0 {
			t.Fatalf("subagent transport_retry events = %+v, want retry 1/2 and Cleared", probe.transportRetry)
		}
		if !live[0].DropAttemptOutput || !live[0].DropFinishedThinking {
			t.Fatalf("subagent retry payload = %+v, want whole-attempt withdrawal flags on the wire", live[0])
		}
	})

	t.Run("exhausts budget as a network give-up", func(t *testing.T) {
		probe := &streamProbe{}
		const convID = "conv-sub-server-cap"
		store, runID := newProgressStore(t, convID)
		st := toolpkg.NewState(t.TempDir())
		childCtx := subagentRunContext(context.Background(), nil, probe, runID, convID, agent.HistoryEntry{TaskID: "task-search-2"})
		childCtx = llm.WithAgentSessionID(toolpkg.WithRunID(childCtx, runID), convID)

		inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
			func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return nil, &llm.APIError{StatusCode: 503, Message: "unavailable"}
			},
			func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return nil, &llm.APIError{StatusCode: 503, Message: "unavailable"}
			},
			func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return nil, &llm.APIError{StatusCode: 503, Message: "unavailable"}
			},
		}}
		w := wrapToolOrchestrationLLMWithProgress(wrapNetworkRetryLLM(inner, 2, 0), st, "", store, func(context.Context) string { return "child-model" })
		_, err := w.Execute(childCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
		if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
			t.Fatalf("subagent error = %v, want network give-up after 2 retries", err)
		}
		if inner.calls != 3 {
			t.Fatalf("provider calls = %d, want 3 (1 + 2 budget retries)", inner.calls)
		}
		var live []event.TransportRetryPayload
		for _, tr := range probe.transportRetry {
			if !tr.Cleared {
				live = append(live, tr)
			}
			if tr.AgentID != "task-search-2" {
				t.Fatalf("transport_retry agent = %q, want the child's roster key", tr.AgentID)
			}
		}
		if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[0].Total != 2 {
			t.Fatalf("announced subagent retries = %+v, want 1/2 and 2/2", live)
		}
	})
}

// TestLiveSubagentsListsTheRunningOnes pins the peer listing's subagent half
// (plan 195 §3.3): the conversations's channels with an execution in flight,
// each with the roster key and the title its task carries, in a stable key
// order — and neither an idle channel of the same conversation nor another
// conversation's running subagent.
func TestLiveSubagentsListsTheRunningOnes(t *testing.T) {
	record := func(task, title, session string) agent.HistoryEntry {
		return agent.HistoryEntry{
			TaskID: task, AgentType: "general-purpose", Title: title,
			WorkerSessionID: "ws-" + task, SessionID: session,
		}
	}
	fac := Factory{AgentName: "main", Home: t.TempDir(), Owner: &Runner{Deps: &Deps{}}}
	owner := fac.Owner
	one := subagentChannelFor(fac, record("task-live-1", "审查登录", "conv-live"))
	two := subagentChannelFor(fac, record("task-live-2", "修复构建", "conv-live"))
	idle := subagentChannelFor(fac, record("task-live-3", "还没开始", "conv-live"))
	other := subagentChannelFor(fac, record("task-live-4", "别的会话", "conv-other"))

	start := time.Now()
	one.setRunning(&subagentExecution{executionID: "exec-live-1", started: start})
	two.setRunning(&subagentExecution{executionID: "exec-live-2", started: start})
	other.setRunning(&subagentExecution{executionID: "exec-live-4", started: start})

	got := LiveSubagents(owner, "conv-live")
	if len(got) != 2 {
		t.Fatalf("LiveSubagents = %#v, want the two running ones", got)
	}
	if got[0].Key != subagentRosterKey(record("task-live-1", "", "conv-live")) || got[0].Title != "审查登录" {
		t.Fatalf("first live subagent = %#v, want the roster key and the title", got[0])
	}
	if got[1].Title != "修复构建" || !got[1].StartedAt.Equal(start) {
		t.Fatalf("second live subagent = %#v, want the title and the execution start", got[1])
	}

	two.mu.Lock()
	two.running = nil
	two.mu.Unlock()
	if again := LiveSubagents(owner, "conv-live"); len(again) != 1 || again[0].Key != got[0].Key {
		t.Fatalf("after one ended LiveSubagents = %#v, want the other one only", again)
	}
	if got := LiveSubagents(owner, "conv-other"); len(got) != 1 {
		t.Fatalf("another conversation's subagents = %#v, want its own running one", got)
	}
	if got := LiveSubagents(nil, "conv-live"); got != nil {
		t.Fatalf("nil runner returned %#v, want nil", got)
	}
	_ = idle
}

// steerRunningSubagent is what a peer message to a live subagent goes through
// (plan 196 §3.2, step 7): it steers the execution running now, refuses an idle
// subagent, and — unlike the person's own entry point — never replaces the
// surface that subagent's view is bound to. A message arriving from another
// session must not re-point the view the person is looking at.
func TestSteerRunningSubagentLeavesTheSurfaceAlone(t *testing.T) {
	if _, err := steerRunningSubagent(nil, Input{Text: "hi"}); !errors.Is(err, ErrSubagentNotRunning) {
		t.Fatalf("nil channel err = %v, want ErrSubagentNotRunning", err)
	}
	ch := &subagentChannel{
		workerSessionID: "worker-steer-peer",
		agentKey:        "task-steer-peer",
		exec:            make(chan struct{}, 1),
		queue:           NewInputQueue(),
	}
	ch.queue.SetChangeHook(ch.queueChanged)
	// The view's own surface: its queue hook is how this test tells whether
	// anything re-pointed the channel.
	viewCalls := 0
	ch.setSurface(SubagentSurface{OnQueueChanged: func(string, QueuePreview) { viewCalls++ }})

	if _, err := steerRunningSubagent(ch, Input{Text: "idle"}); !errors.Is(err, ErrSubagentNotRunning) {
		t.Fatalf("idle subagent err = %v, want ErrSubagentNotRunning", err)
	}
	if got := ch.queue.Preview(); got.Visible() {
		t.Fatalf("an idle subagent kept the message: %#v", got)
	}

	ch.mu.Lock()
	ch.running = &subagentExecution{executionID: "ex-1", started: time.Now()}
	ch.mu.Unlock()
	ch.queue.Attach(NewTurnInputRuntime())
	delivery, err := steerRunningSubagent(ch, Input{Text: "while it works", Origin: state.MessageOriginPeer})
	if err != nil || delivery != SubagentDeliverySteered {
		t.Fatalf("delivery/err = %q/%v, want steered", delivery, err)
	}
	ch.mu.Lock()
	surface := ch.surface
	ch.mu.Unlock()
	ch.queueHookMu.Lock()
	hook := ch.onQueueChanged
	ch.queueHookMu.Unlock()
	if surface.OnQueueChanged == nil || hook == nil {
		t.Fatal("steering cleared the subagent's surface")
	}
	if got := ch.queue.Preview(); len(got.Steers) != 1 {
		t.Fatalf("the steered message is not in the subagent's queue: %#v", got)
	}
	ch.queue.Discard()
}

// subagentRecordRowFactory configures one provider/model twice — two rows that
// differ by endpoint and key alone. The rows live in the install's model table
// (cfg.LLMModels), which is where every model a run can pin comes from.
func subagentRecordRowFactory() Factory {
	cfg := &appcfg.Root{LLMModels: []appcfg.LLMModelConfig{
		{ID: "row-1", Provider: "openai", Model: "gpt-4o", BaseURL: "http://one.test/v1", APIKey: "key-one"},
		{ID: "row-2", Provider: "openai", Model: "gpt-4o", BaseURL: "http://two.test/v1", APIKey: "key-two"},
	}}
	return Factory{AgentName: "main", Owner: &Runner{Deps: (&Deps{}).WithConfig(cfg)}}
}

// A continuation runs on the row its dispatch chose, not on the first row of
// the pair: the record names the row, so rebuilding the override from it keeps
// the second of two identical-looking rows.
func TestSubagentRecordContextKeepsTheRowTheRecordNames(t *testing.T) {
	t.Parallel()

	record := agent.HistoryEntry{
		SessionID: "conv-row", ModelProvider: "openai", Model: "gpt-4o", ModelID: "row-2",
	}
	fac := subagentRecordRowFactory()
	recordPin, err := subagentRecordPin(context.Background(), fac, record)
	if err != nil {
		t.Fatalf("resolve the record's pin: %v", err)
	}
	pin, ok := SubagentModelOverrideFromContext(subagentRecordContext(context.Background(), fac, record, recordPin))
	if !ok {
		t.Fatal("the record's model did not reach the continuation")
	}
	if pin.ModelID != "row-2" {
		t.Fatalf("continuation runs on row %q, want row-2 — the row the dispatch chose", pin.ModelID)
	}
	if pin.Provider != "openai" || pin.Model != "gpt-4o" {
		t.Fatalf("pin = %+v, want the recorded pair", pin)
	}
}

// A record written before ids existed names the pair alone; the row it means is
// resolved the way it always was — the first row of that pair.
func TestSubagentRecordContextResolvesThePairOnlyWithoutARow(t *testing.T) {
	t.Parallel()

	record := agent.HistoryEntry{SessionID: "conv-row", ModelProvider: "openai", Model: "gpt-4o"}
	fac := subagentRecordRowFactory()
	recordPin, err := subagentRecordPin(context.Background(), fac, record)
	if err != nil {
		t.Fatalf("resolve the record's pin: %v", err)
	}
	pin, ok := SubagentModelOverrideFromContext(subagentRecordContext(context.Background(), fac, record, recordPin))
	if !ok {
		t.Fatal("the record's model did not reach the continuation")
	}
	if pin.ModelID != "row-1" {
		t.Fatalf("continuation runs on row %q, want row-1 — the pair's first row", pin.ModelID)
	}
}

// newDispatchRowFixture is one agent whose model table holds one provider/model
// twice, so a dispatch's record has a row to name.
func newDispatchRowFixture(t *testing.T) (*Runner, *state.SessionStore) {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	cfg := &appcfg.Root{
		LLMModels: []appcfg.LLMModelConfig{
			{ID: "row-1", Provider: "openai", Model: "gpt-4o", BaseURL: "http://one.test/v1", APIKey: "row-key"},
			{ID: "row-2", Provider: "openai", Model: "gpt-4o", BaseURL: "http://two.test/v1", APIKey: "row-key"},
		},
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true},
		}},
	}
	runner := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: store}).WithConfig(cfg)}
	runner.SubagentExecutor = &fixedSubagentExecutor{output: "done"}
	if err := runner.Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}
	return runner, store
}

// The row a dispatch runs on is written into the record, not only its
// provider/model pair: a continuation rebuilt from the record has to keep
// running on the row the conversation chose.
func TestSubagentRecordKeepsTheRowTheConversationChose(t *testing.T) {
	runner, store := newDispatchRowFixture(t)
	ctx := context.Background()
	if err := store.Ensure(ctx, "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	sel := state.SessionModelSelection{ModelID: "row-2", Provider: "openai", Model: "gpt-4o"}
	if _, err := store.SaveSessionModelSelection(ctx, "session-1", sel); err != nil {
		t.Fatal(err)
	}
	fac := Factory{AgentName: "main", Home: runner.Deps.Home, AppCfg: runner.Deps.Config(), Owner: runner}
	baseCtx := WithSessionModelSelection(dispatchTestCtx(), PrimaryModelState{ModelID: sel.ModelID, Provider: sel.Provider, Model: sel.Model})
	prep, _, err := dispatchSubagent(baseCtx, fac, subagentDispatch{
		taskID:  "task-row",
		task:    "look around",
		subtype: "general-purpose",
		resolve: agent.ResolvePublicSubtype,
		run: func(context.Context, Factory, preparedSubagent) (string, error) {
			return "done", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if prep.entry.ModelID != "row-2" {
		t.Fatalf("the dispatch recorded row %q, want row-2 — the row the conversation chose", prep.entry.ModelID)
	}
	record, ok, err := agent.GetMerged(fac.subagentScopeRoot(), agent.Query{SessionID: "session-1", TaskID: "task-row"})
	if err != nil || !ok {
		t.Fatalf("GetMerged: ok=%v err=%v", ok, err)
	}
	if record.ModelID != "row-2" {
		t.Fatalf("the stored record carries row %q, want row-2", record.ModelID)
	}
}

// A pin that names no configured row records no row: the pair is all there is,
// and a reader of the record resolves it the way it always has.
func TestSubagentRecordCarriesNoRowWhenThePinNamesNone(t *testing.T) {
	runner, store := newDispatchRowFixture(t)
	ctx := context.Background()
	if err := store.Ensure(ctx, "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	fac := Factory{AgentName: "main", Home: runner.Deps.Home, AppCfg: runner.Deps.Config(), Owner: runner}
	baseCtx := WithSubagentModelOverride(dispatchTestCtx(), SubagentModelOverride{
		Provider: "openai", Model: "gpt-unlisted",
	})
	prep, _, err := dispatchSubagent(baseCtx, fac, subagentDispatch{
		taskID:  "task-no-row",
		task:    "look around",
		subtype: "general-purpose",
		resolve: agent.ResolvePublicSubtype,
		run: func(context.Context, Factory, preparedSubagent) (string, error) {
			return "done", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	if prep.entry.Model != "gpt-unlisted" || prep.entry.ModelProvider != "openai" {
		t.Fatalf("the dispatch recorded %q/%q, want the pinned pair", prep.entry.ModelProvider, prep.entry.Model)
	}
	if prep.entry.ModelID != "" {
		t.Fatalf("the dispatch recorded row %q, want none — the pin names no configured row", prep.entry.ModelID)
	}
}

// subagentWorktreeRepo makes dir a repository with one commit, so a dispatch
// can check a worktree out from HEAD. The user's own git configuration — a
// global ignore file that already lists .worktrees among it — is kept out of
// the answer.
func subagentWorktreeRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// TestDispatchSubagentCreatesAndRunsInItsWorktree pins a worktree dispatch
// (owner 2026-11-10): the engine checks the tree out under the one directory
// worktrees live in, the child's tools resolve inside it, and the record keeps
// the path a reviewer and a continuation read.
func TestDispatchSubagentCreatesAndRunsInItsWorktree(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	subagentWorktreeRepo(t, project)
	fac, _ := newDispatchFactory(t)
	fac.ProjectRoot = project
	prep, out, err := dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:   "task-worktree",
		task:     "work in a worktree",
		subtype:  "explore",
		worktree: "demo-exec",
		resolve:  agent.ResolvePublicSubtype,
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			return "done", nil
		},
	})
	if err != nil {
		t.Fatalf("dispatchSubagent: %v", err)
	}
	want := filepath.Join(project, toolpkg.WorktreesDirName, "demo-exec")
	if out != "done" || prep.entry.Worktree != want {
		t.Fatalf("out=%q worktree=%q, want %q", out, prep.entry.Worktree, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("the worktree directory does not exist: %v", err)
	}
	execDir, err := toolpkg.WorkingDir(subagentExecContext(prep))
	if err != nil {
		t.Fatal(err)
	}
	if execDir != want {
		t.Fatalf("the child's working directory = %q, want its worktree %q", execDir, want)
	}
	// The ledger is what a continuation and the peer listing read the tree
	// from, so the path has to survive there.
	list, err := agent.ListHistory(fac.subagentScopeRoot(), agent.Query{Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	found := false
	for _, record := range list {
		if record.TaskID == "task-worktree" {
			found = true
			if record.Worktree != want {
				t.Fatalf("recorded worktree = %q, want %q", record.Worktree, want)
			}
		}
	}
	if !found {
		t.Fatalf("the dispatch left no record: %#v", list)
	}
}

// TestSubagentDispatchFailureRemovesWorktree pins cleanup of a worktree the
// dispatch created before failing: an unknown subtype is resolved after the
// tree is on disk, and the dispatch must take both the tree and its branch
// away again so the name is not left orphaned.
func TestSubagentDispatchFailureRemovesWorktree(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	subagentWorktreeRepo(t, project)
	fac, _ := newDispatchFactory(t)
	fac.ProjectRoot = project
	ran := false
	_, _, err = dispatchSubagent(dispatchTestCtx(), fac, subagentDispatch{
		taskID:   "task-worktree-unknown-type",
		task:     "work in a worktree",
		subtype:  "no-such-subagent-type",
		worktree: "orphan-demo",
		resolve:  agent.ResolvePublicSubtype,
		run: func(_ context.Context, _ Factory, _ preparedSubagent) (string, error) {
			ran = true
			return "done", nil
		},
	})
	if err == nil {
		t.Fatal("dispatchSubagent with an unknown subtype must fail")
	}
	if ran {
		t.Fatal("a dispatch that failed preparation must not run")
	}
	dir := filepath.Join(project, toolpkg.WorktreesDirName, "orphan-demo")
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("the failed dispatch left an orphan worktree directory at %s (stat err: %v)", dir, statErr)
	}
	if out, refErr := exec.Command("git", "-C", project, "show-ref", "--verify", "refs/heads/orphan-demo").CombinedOutput(); refErr == nil {
		t.Fatalf("the failed dispatch left branch orphan-demo behind: %s", strings.TrimSpace(string(out)))
	}
}

// TestDispatchSubagentRefusesAWorktreeInABatchContext pins the combination a
// dispatch may not ask for: a batch task's unattended approval rule and an
// isolation boundary cannot both hold, and the refusal names the reason.
func TestDispatchSubagentRefusesAWorktreeInABatchContext(t *testing.T) {
	fac, _ := newDispatchFactory(t)
	ran := false
	_, _, err := dispatchSubagent(toolpkg.WithTaskWorkspace(dispatchTestCtx(), t.TempDir()), fac, subagentDispatch{
		taskID:   "task-batch-worktree",
		task:     "work in a worktree",
		worktree: "demo-exec",
		resolve:  agent.ResolvePublicSubtype,
		run: func(_ context.Context, _ Factory, _ preparedSubagent) (string, error) {
			ran = true
			return "", nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "a worktree dispatch needs an interactive session") {
		t.Fatalf("err = %v, want the interactive-session refusal", err)
	}
	if ran {
		t.Fatal("a refused dispatch must not run")
	}
}

// TestSubagentContinuationRunsInItsRecordedWorktree pins what a continuation
// rebuilds from the record: the subagent's own working directory is its
// worktree again, and a worktree that no longer exists is refused by name
// instead of silently running in the conversation's directory.
func TestSubagentContinuationRunsInItsRecordedWorktree(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	subagentWorktreeRepo(t, project)
	dir, err := toolpkg.CreateWorktree(context.Background(), project, "demo-exec")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	fac, _ := newDispatchFactory(t)
	fac.ProjectRoot = project
	record := agent.HistoryEntry{
		TaskID: "task-continue", AgentType: "general-purpose", AgentKind: "typed",
		WorkerSessionID: "ws-task-continue", SessionID: "session-1", Worktree: dir,
	}
	hostCtx := subagentRecordContext(context.Background(), fac, record, SubagentModelOverride{})
	if got, err := toolpkg.WorkingDir(hostCtx); err != nil || got != dir {
		t.Fatalf("continuation working directory = %q, %v; want %q", got, err, dir)
	}
	if err := subagentWorktreeMissing(record); err != nil {
		t.Fatalf("an existing worktree must not be refused: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := subagentWorktreeMissing(record); err == nil ||
		!strings.Contains(err.Error(), "which no longer exists") {
		t.Fatalf("err = %v, want the missing-worktree refusal", err)
	}
	// A record that never had a worktree keeps running where its conversation
	// does.
	plain := record
	plain.Worktree = ""
	if err := subagentWorktreeMissing(plain); err != nil {
		t.Fatalf("a subagent without a worktree must not be refused: %v", err)
	}
	if got, _ := toolpkg.WorkingDir(subagentRecordContext(context.Background(), fac, plain, SubagentModelOverride{})); got != project {
		t.Fatalf("plain continuation working directory = %q, want the project root %q", got, project)
	}
}

// TestLiveSubagentsReportsItsWorktree pins the fact a peer listing reads: each
// live subagent carries the worktree its execution runs in, and one without a
// worktree carries none.
func TestLiveSubagentsReportsItsWorktree(t *testing.T) {
	fac := Factory{AgentName: "main", Home: t.TempDir(), Owner: &Runner{Deps: &Deps{}}}
	owner := fac.Owner
	record := func(task, worktree string) agent.HistoryEntry {
		return agent.HistoryEntry{
			TaskID: task, AgentType: "general-purpose", Title: task,
			WorkerSessionID: "ws-" + task, SessionID: "conv-worktree", Worktree: worktree,
		}
	}
	isolated := subagentChannelFor(fac, record("task-live-wt", "/tmp/demo-exec"))
	plain := subagentChannelFor(fac, record("task-live-plain", ""))
	start := time.Now()
	isolated.setRunning(&subagentExecution{executionID: "exec-live-wt", started: start})
	plain.setRunning(&subagentExecution{executionID: "exec-live-plain", started: start})

	got := LiveSubagents(owner, "conv-worktree")
	if len(got) != 2 {
		t.Fatalf("LiveSubagents = %#v, want both running ones", got)
	}
	byKey := map[string]string{}
	for _, live := range got {
		byKey[live.Key] = live.Worktree
	}
	if tree := byKey[subagentRosterKey(record("task-live-wt", ""))]; tree != "/tmp/demo-exec" {
		t.Fatalf("isolated subagent worktree = %q, want its own tree", tree)
	}
	if tree := byKey[subagentRosterKey(record("task-live-plain", ""))]; tree != "" {
		t.Fatalf("plain subagent worktree = %q, want none", tree)
	}
}

// TestWorktreeSubagentKeepsItsWorktreeAcrossApprovalReplay pins the retry path:
// a gate the surface answers resumes the child on the context the isolation
// was set on, so the retry edits its worktree and not the conversation's tree.
func TestWorktreeSubagentKeepsItsWorktreeAcrossApprovalReplay(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	subagentWorktreeRepo(t, project)
	executor := &gatedSubagentExecutor{}
	st := toolpkg.NewState(t.TempDir())
	var mu sync.Mutex
	var askedIn, resumedIn []string
	st.SetSubagentApprovalHook(func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		resume := toolpkg.WithApprovedActionID(ctx, rae.ActionID)
		mu.Lock()
		askedIn = append(askedIn, toolpkg.IsolatedWorktreeFromContext(ctx))
		resumedIn = append(resumedIn, toolpkg.IsolatedWorktreeFromContext(resume))
		mu.Unlock()
		return resume, nil
	})
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, Factory{
		Home:        t.TempDir(),
		ProjectRoot: project,
		Owner:       &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: executor},
		Tools:       st,
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tl, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	got, err := tl.Handle(dispatchTestCtx(), `{"task":"one","subagent_type":"general-purpose","worktree":"demo-exec"}`)
	if err != nil {
		t.Fatalf("tool.Handle: %v", err)
	}
	var resp struct {
		Status   string `json:"status"`
		Output   string `json:"output"`
		Worktree string `json:"worktree"`
	}
	if err := json.Unmarshal([]byte(got.(string)), &resp); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	want := filepath.Join(project, toolpkg.WorktreesDirName, "demo-exec")
	if resp.Output != "done:one" || resp.Worktree != want {
		t.Fatalf("output=%q worktree=%q, want the resumed run's report and %q", resp.Output, resp.Worktree, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(askedIn) != 1 || len(resumedIn) != 1 {
		t.Fatalf("approval hook ran %d/%d times, want once", len(askedIn), len(resumedIn))
	}
	if askedIn[0] != want || resumedIn[0] != want {
		t.Fatalf("approval context worktree = %q (resume %q), want %q", askedIn[0], resumedIn[0], want)
	}
}

// sessionWritingExecutor is a stand-in worker: it records what the dispatch
// handed it and writes the round's user message and reply into the worker
// session the way the real worker does, so a continuation's session effects
// are observable without a live model.
type sessionWritingExecutor struct {
	mu              sync.Mutex
	output          string
	task            string
	workerSessionID string
	store           *state.SessionStore
}

func (e *sessionWritingExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (e *sessionWritingExecutor) SubagentExecutionStarting(context.Context, string) {}

func (e *sessionWritingExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {}

func (e *sessionWritingExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	e.mu.Lock()
	e.task, e.workerSessionID = req.Task, req.WorkerSessionID
	e.mu.Unlock()
	if e.store != nil {
		_ = e.store.AppendNewMessages(ctx, req.WorkerSessionID, "", []llm.Message{
			llm.UserMessage(llm.Text(req.Task)),
			llm.AssistantMessage([]llm.ContentPart{llm.Text(e.output)}),
		}, "", "")
	}
	return e.output, nil
}

// TestContinuePlanReviewSubagentContinuesTheSameConversation pins 语义 6's
// engine entry: a completed plan-reviewer record runs one more round in its
// own conversation — same agent and worker session, the follow-up as the
// message verbatim beside the previous round's rows, and the round's spawned
// event pointing at the new review id on the context.
func TestContinuePlanReviewSubagentContinuesTheSameConversation(t *testing.T) {
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	if err := store.Ensure(context.Background(), "worker-r1", "worker-r1"); err != nil {
		t.Fatalf("ensure worker session: %v", err)
	}
	// The previous round: the task it was asked and the review it gave. The
	// next request the worker builds reads this session, so its history
	// carries the first review.
	if err := store.AppendNewMessages(context.Background(), "worker-r1", "", []llm.Message{
		llm.UserMessage(llm.Text("Review the plan below...")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("R1-MARK: looks thin on rollback")}),
	}, "", ""); err != nil {
		t.Fatalf("seed first round: %v", err)
	}
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home, SessionStore: store}}}
	if err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID:          "task-r1",
		AgentID:         "agent-r1",
		RunID:           "child-r1",
		ParentRunID:     "parent-1",
		SessionID:       "session-1",
		WorkerSessionID: "worker-r1",
		Task:            "Review the plan below...",
		Status:          agent.StatusOK,
		Output:          "R1-MARK: looks thin on rollback",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentKind:       "typed",
		AgentType:       PlanReviewSubagentType,
		RuntimeKind:     "typed_subagent",
		DefSource:       "built-in",
	}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	probe := &collectingUINotify{}
	executor := &sessionWritingExecutor{output: "R2: rollback now covered", store: store}
	fac.Owner.Events = probe
	fac.Owner.SubagentExecutor = executor
	runner := fac.Owner

	task := "The planner revised the plan after your last review, and the user asked you to review it again before deciding."
	out, err := runner.ContinuePlanReviewSubagent(
		toolpkg.WithToolUseID(toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1"), "plan-review:r2"),
		"task-r1", task, nil)
	if err != nil {
		t.Fatalf("ContinuePlanReviewSubagent: %v", err)
	}
	if out != "R2: rollback now covered" {
		t.Fatalf("round output = %q", out)
	}
	if executor.workerSessionID != "worker-r1" {
		t.Fatalf("worker session = %q, want the record's own", executor.workerSessionID)
	}
	// The follow-up is the message verbatim — no stitched prompt, the session
	// holds the history — plus the coding project's fresh workspace brief, the
	// same tail a fresh review's task carries.
	if !strings.HasPrefix(executor.task, task) ||
		!strings.Contains(executor.task, "Your reproduction workspace") {
		t.Fatalf("follow-up = %q, want the re-review message plus the workspace brief", executor.task)
	}
	spawns := probe.spawnMsgs()
	if len(spawns) != 1 {
		t.Fatalf("spawn notifications = %#v", spawns)
	}
	// The roster key is the task id (agent.RosterKey), so the round's spawned
	// event carries the very identity the first round's did.
	if spawns[0].AgentID != "task-r1" {
		t.Fatalf("spawned agent = %q, want the previous review's own roster key", spawns[0].AgentID)
	}
	if spawns[0].ParentToolCallID != "plan-review:r2" {
		t.Fatalf("spawned parent tool call = %q, want the new review id", spawns[0].ParentToolCallID)
	}
	rows, err := store.ListTranscriptMessages(context.Background(), "worker-r1", 0)
	if err != nil {
		t.Fatalf("read worker session: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("worker session rows = %d, want the first round plus one user message and one reply:\n%#v", len(rows), rows)
	}
	if !strings.Contains(fmt.Sprint(rows[2]), task) || !strings.Contains(fmt.Sprint(rows[3]), "R2: rollback now covered") {
		t.Fatalf("the round's rows did not land after the first round's:\n%#v", rows)
	}
}

// TestContinuePlanReviewSubagentGuardsItsRecords pins the entry point's
// boundaries: only a plan-reviewer record may be continued through it, and
// only when it exists and is not running.
func TestContinuePlanReviewSubagentGuardsItsRecords(t *testing.T) {
	home := t.TempDir()
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}}}
	seed := func(taskID, agentType string, status agent.Status) {
		t.Helper()
		if err := agent.AppendHistory(fac.subagentScopeRoot(), agent.HistoryEntry{
			TaskID: taskID, AgentID: "agent-" + taskID, RunID: "child", ParentRunID: "parent-1",
			SessionID: "session-1", WorkerSessionID: "worker-1", Task: "t", Status: status,
			AgentKind: "typed", AgentType: agentType, RuntimeKind: "typed_subagent",
			DefSource: "built-in",
		}); err != nil {
			t.Fatalf("append history: %v", err)
		}
	}
	seed("task-general", "general-purpose", agent.StatusOK)
	seed("task-running", PlanReviewSubagentType, agent.StatusRunning)
	fac.Owner.SubagentExecutor = &fixedSubagentExecutor{output: "x"}
	runner := fac.Owner
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")

	if _, err := runner.ContinuePlanReviewSubagent(ctx, "task-missing", "again", nil); err == nil ||
		!strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("missing record error = %v", err)
	}
	if _, err := runner.ContinuePlanReviewSubagent(ctx, "task-general", "again", nil); err == nil ||
		!strings.Contains(err.Error(), "not a plan review") {
		t.Fatalf("non-reviewer record error = %v", err)
	}
	if _, err := runner.ContinuePlanReviewSubagent(ctx, "task-running", "again", nil); err == nil ||
		!strings.Contains(err.Error(), "still running") {
		t.Fatalf("running record error = %v", err)
	}

	// The model's own continuation tool accepts a reviewer record too: it
	// reuses the record's own worktree and scratch brief without opening a
	// new review round.
	seed("task-reviewer-done", PlanReviewSubagentType, agent.StatusOK)
	final, err := continueSubagentExecution(ctx, fac, &SubagentContinueInput{TaskID: "task-reviewer-done", Message: "again"})
	if err != nil {
		t.Fatalf("subagent_continue on a plan-reviewer = %v, want it accepted", err)
	}
	if final.Status != agent.StatusOK {
		t.Fatalf("continued reviewer status = %q, want %q", final.Status, agent.StatusOK)
	}
}

// modelArgumentFixture is a factory whose owner reads the model table live:
// a real state store with the rows the test seeds, a fixed executor, and the
// subagent tools registered the way a session registers them.
type modelArgumentFixture struct {
	fac     Factory
	db      *sql.DB
	store   *state.LLMModelStore
	probe   *collectingUINotify
	capture *capturingModelArgumentExecutor
}

// capturingModelArgumentExecutor records the entry each dispatched run was
// pinned to and answers with a fixed output.
type capturingModelArgumentExecutor struct {
	mu    sync.Mutex
	pins  []SubagentModelOverride
	model string
}

func (e *capturingModelArgumentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	e.mu.Lock()
	if pin, ok := SubagentModelOverrideFromContext(ctx); ok {
		e.pins = append(e.pins, pin)
	}
	e.model = req.Model
	e.mu.Unlock()
	return "done", nil
}

func (e *capturingModelArgumentExecutor) PersistSubagentTurn(context.Context, SubagentTurn) {}

func (e *capturingModelArgumentExecutor) SubagentExecutionStarting(context.Context, string) {}

func (e *capturingModelArgumentExecutor) SubagentExecutionEnded(context.Context, SubagentExecutionEnd) {
}

func newModelArgumentFixture(t *testing.T, cfg *appcfg.Root) *modelArgumentFixture {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	home := t.TempDir()
	probe := &collectingUINotify{}
	capture := &capturingModelArgumentExecutor{}
	fac := Factory{
		Home: home, AgentName: "main",
		Owner: &Runner{
			Deps:    (&Deps{Home: home, SessionStore: store}).WithConfig(cfg),
			Events:  probe,
			Control: NewController(),
		},
	}
	fac.Owner.SubagentExecutor = capture
	return &modelArgumentFixture{fac: fac, db: db, store: &state.LLMModelStore{DB: db}, probe: probe, capture: capture}
}

// seedModelRow inserts one configured row and returns its id.
func (f *modelArgumentFixture) seedModelRow(t *testing.T, provider, model, baseURL, key string, allowed bool) string {
	t.Helper()
	row, err := f.store.Create(context.Background(), state.LLMModel{
		Provider: provider, Model: model, BaseURL: baseURL, APIPath: "/chat/completions",
		APIKey: key, SubagentAllowed: allowed,
	})
	if err != nil {
		t.Fatalf("create model row: %v", err)
	}
	return row.ID
}

// insertModelRow stores one row exactly as given — id included — and answers
// the stored copy with its timestamps.
func (f *modelArgumentFixture) insertModelRow(t *testing.T, row state.LLMModel) state.LLMModel {
	t.Helper()
	stored, err := f.store.Create(context.Background(), row)
	if err != nil {
		t.Fatalf("create model row: %v", err)
	}
	return stored
}

// updateModelRow rewrites the row through edit and answers the stored copy. The
// store's version is a millisecond clock, so the write waits for it to pass the
// version it replaces: an edit inside the same millisecond would keep the
// version, and a client cache keyed on it would not see the change.
func (f *modelArgumentFixture) updateModelRow(t *testing.T, row state.LLMModel, edit func(*state.LLMModel)) state.LLMModel {
	t.Helper()
	was := row.UpdatedAt
	waitForRowVersion(t, was)
	edit(&row)
	stored, err := f.store.Update(context.Background(), row)
	if err != nil {
		t.Fatalf("update model row: %v", err)
	}
	if stored.UpdatedAt <= was {
		t.Fatalf("row version = %d after an edit of version %d, want a later one", stored.UpdatedAt, was)
	}
	return stored
}

// waitForRowVersion waits for the model table's millisecond clock to pass v.
func waitForRowVersion(t *testing.T, v int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().UnixMilli() <= v {
		if time.Now().After(deadline) {
			t.Fatalf("the model table's clock did not advance past %d", v)
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *modelArgumentFixture) subagentRunTool(t *testing.T) *llm.Tool {
	t.Helper()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, f.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_run")
	if !ok {
		t.Fatal("subagent_run not registered")
	}
	return tool
}

// The model argument names a configured row by id: the dispatched run is
// pinned to that row — its entry read live from the table — while a pair
// text, an unauthorized row and a row without credentials are each refused
// with their own sentence, and no argument at all leaves the dispatch as it
// always was.
func TestSubagentModelArgumentPinsTheNamedRow(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	allowed := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)
	denied := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://two.test/v1", "key-two", false)
	keyless := fix.seedModelRow(t, "deepseek", "deepseek-v4-flash", "https://three.test/v1", "", true)
	tool := fix.subagentRunTool(t)
	ctx := dispatchTestCtx()

	// The named row pins the run, with the live entry attached.
	out, err := tool.Handle(ctx, fmt.Sprintf(`{"task":"inspect","subagent_type":"general-purpose","model":%q}`, allowed))
	if err != nil {
		t.Fatalf("subagent_run with a live row id: %v", err)
	}
	outText, _ := out.(string)
	if !strings.Contains(outText, `"status":"ok"`) {
		t.Fatalf("run output = %s", out)
	}
	pins := fix.capture.pinsOf()
	if len(pins) != 1 {
		t.Fatalf("dispatched runs = %d, want 1", len(pins))
	}
	pin := pins[0]
	if pin.ModelID != allowed || pin.Model != "glm-5.3" || pin.Provider != "zhipuai" {
		t.Fatalf("pin = %+v, want the named row", pin)
	}
	if pin.Entry == nil || pin.Entry.BaseURL != "https://one.test/v1" {
		t.Fatalf("pin entry = %+v, want the row's own endpoint", pin.Entry)
	}

	// A pair text is not an id: two rows of one pair make the pair ambiguous.
	_, err = tool.Handle(ctx, `{"task":"inspect","subagent_type":"general-purpose","model":"zhipuai/glm-5.3"}`)
	if err == nil || !strings.Contains(err.Error(), `no configured model has id "zhipuai/glm-5.3"; call list_usable_models`) {
		t.Fatalf("pair text error = %v", err)
	}

	// A row the switch does not allow, with the reason said in its own words.
	_, err = tool.Handle(ctx, fmt.Sprintf(`{"task":"inspect","subagent_type":"general-purpose","model":%q}`, denied))
	if err == nil || !strings.Contains(err.Error(), "is not one you may pick for subagents") {
		t.Fatalf("unauthorized row error = %v", err)
	}

	// A row without credentials is dispatchable in name only.
	_, err = tool.Handle(ctx, fmt.Sprintf(`{"task":"inspect","subagent_type":"general-purpose","model":%q}`, keyless))
	if err == nil || !strings.Contains(err.Error(), "has no credentials") {
		t.Fatalf("keyless row error = %v", err)
	}

	// No argument: the ordinary chain, no pin from here.
	if _, err := tool.Handle(ctx, `{"task":"inspect","subagent_type":"general-purpose"}`); err != nil {
		t.Fatalf("subagent_run without model: %v", err)
	}
	if got := len(fix.capture.pinsOf()); got > 1 && fix.capture.pinsOf()[1].Entry != nil {
		t.Fatalf("a dispatch without the argument was pinned to a live row: %+v", fix.capture.pinsOf()[1])
	}
}

func (e *capturingModelArgumentExecutor) pinsOf() []SubagentModelOverride {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]SubagentModelOverride(nil), e.pins...)
}

func (e *capturingModelArgumentExecutor) modelOf() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.model
}

// A subagent_send dispatch is decided on the dispatching context and then runs
// on one rebuilt from a background: a model argument made at dispatch has to
// cross that boundary, or the child runs the conversation's model while its
// record names the same — announced as one model, served by another, which is
// the failure the argument exists to prevent.
func TestSubagentSendModelArgumentPinsTheAsyncRun(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	rowID := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fix.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	send, ok := aToolByName(a, "subagent_send")
	if !ok {
		t.Fatal("subagent_send not registered")
	}
	if _, err := send.Handle(dispatchTestCtx(), fmt.Sprintf(`{"task":"inspect","subagent_type":"general-purpose","model":%q}`, rowID)); err != nil {
		t.Fatalf("subagent_send with a live row id: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var pins []SubagentModelOverride
	for time.Now().Before(deadline) {
		if pins = fix.capture.pinsOf(); len(pins) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(pins) != 1 {
		t.Fatalf("captured pins = %d, want 1 (the async run dropped the dispatch pin)", len(pins))
	}
	pin := pins[0]
	if pin.ModelID != rowID || pin.Provider != "zhipuai" || pin.Model != "glm-5.3" {
		t.Fatalf("pin = %+v, want the named row", pin)
	}
	if pin.Entry == nil || pin.Entry.BaseURL != "https://one.test/v1" {
		t.Fatalf("pin entry = %+v, want the row's own endpoint", pin.Entry)
	}
	if got := fix.capture.modelOf(); got != "glm-5.3" {
		t.Fatalf("execution model = %q, want the pinned row's model", got)
	}
}

// asyncSubagentContext is the one place a fire-and-forget dispatch decides
// what crosses into the execution's background context. Every fact
// prepareSubagentExecutionResolved reads from its base context — the mode, a
// batch's workspace and task facts, the dispatch-time model pin, the session's
// model selection — has to be carried there; dropped, the child does not fail,
// it silently runs as something the dispatcher never asked for.
func TestAsyncSubagentContextCarriesTheDispatchFacts(t *testing.T) {
	ctx := context.Background()
	ctx = toolpkg.WithMode(ctx, "plan")
	ctx = toolpkg.WithTaskWorkspace(ctx, "/tmp/fb-task-ws")
	ctx = toolpkg.WithTaskContext(ctx, "work item 7")
	ctx = toolpkg.WithBatchBoundary(ctx, toolpkg.BatchBoundary{Workspace: "/tmp/fb-task-ws"})
	ctx = WithSubagentModelOverride(ctx, SubagentModelOverride{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3"})
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{ModelID: "llm_row1", Provider: "qodercn", Model: "qmodel_latest", Effort: "high"})

	carried := asyncSubagentContext(ctx)

	if got := toolpkg.ModeFromContext(carried); got != "plan" {
		t.Errorf("mode = %q, want plan", got)
	}
	if got := toolpkg.TaskWorkspaceFromContext(carried); got != "/tmp/fb-task-ws" {
		t.Errorf("task workspace = %q, want /tmp/fb-task-ws", got)
	}
	if got := toolpkg.TaskContextFromContext(carried); got != "work item 7" {
		t.Errorf("task context = %q, want work item 7", got)
	}
	if boundary, ok := toolpkg.BatchBoundaryFromContext(carried); !ok || boundary.Workspace != "/tmp/fb-task-ws" {
		t.Errorf("batch boundary = %+v, ok=%v, want the dispatch's workspace", boundary, ok)
	}
	if pin, ok := SubagentModelOverrideFromContext(carried); !ok || pin.ModelID != "llm_row2" || pin.Model != "glm-5.3" {
		t.Errorf("model pin = %+v, ok=%v, want the dispatch-time row", pin, ok)
	}
	if sel, ok := SessionModelSelectionFromContext(carried); !ok || sel.Effort != "high" {
		t.Errorf("session model selection = %+v, ok=%v, want the dispatch's effort", sel, ok)
	}
}

// The refusal a model argument gets names list_usable_models only while that
// tool rides requests: with an empty roster it is not offered, so pointing at
// it would teach the model to call a tool it cannot see — the guidance then
// is omission alone. A pickable roster turns the pointer back on, byte for
// byte as it always read.
func TestModelArgumentRefusalNamesOnlyAnOfferedTool(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	ctx := dispatchTestCtx()

	// Empty roster: a denied row is all the table holds.
	denied := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", false)
	_, err := usableModelByID(ctx, fix.fac, denied)
	if err == nil || !strings.Contains(err.Error(), "omit model to use the conversation's model.") || strings.Contains(err.Error(), "list_usable_models") {
		t.Fatalf("denied row with an empty roster = %v", err)
	}
	_, err = usableModelByID(ctx, fix.fac, "no-such-row")
	if err == nil || !strings.Contains(err.Error(), "omit model to use the conversation's model.") || strings.Contains(err.Error(), "list_usable_models") {
		t.Fatalf("unknown id with an empty roster = %v", err)
	}

	// A pickable row turns the pointer back on, byte for byte as before.
	fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://two.test/v1", "key-two", true)
	_, err = usableModelByID(ctx, fix.fac, denied)
	if err == nil || !strings.Contains(err.Error(), "call list_usable_models, or omit model to use the conversation's model.") {
		t.Fatalf("denied row with a pickable roster = %v", err)
	}
	_, err = usableModelByID(ctx, fix.fac, "no-such-row")
	if err == nil || !strings.Contains(err.Error(), "call list_usable_models, or omit model to use the conversation's model.") {
		t.Fatalf("unknown id with a pickable roster = %v", err)
	}
}

// A fanout resolves every task's model before anything starts: one bad id
// fails the whole call with no task dispatched, and each task runs on its own
// named row.
func TestSubagentFanoutModelArgumentResolvesAllOrNothing(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	rowA := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)
	rowB := fix.seedModelRow(t, "deepseek", "deepseek-v4-flash", "https://two.test/v1", "key-two", true)
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fix.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	ctx := dispatchTestCtx()

	// One unresolvable id in the batch fails the whole call before any start.
	_, err = tool.Handle(ctx, fmt.Sprintf(
		`{"max_parallel":2,"tasks":[{"prompt":"a","subagent_type":"general-purpose","model":%q},{"prompt":"b","subagent_type":"general-purpose","model":"llm_missing"}]}`, rowA))
	if err == nil || !strings.Contains(err.Error(), `no configured model has id "llm_missing"`) {
		t.Fatalf("mixed batch error = %v", err)
	}
	if got := len(fix.capture.pinsOf()); got != 0 {
		t.Fatalf("tasks dispatched = %d, want none on a failed batch", got)
	}

	out, err := tool.Handle(ctx, fmt.Sprintf(
		`{"max_parallel":2,"tasks":[{"prompt":"a","subagent_type":"general-purpose","model":%q},{"prompt":"b","subagent_type":"general-purpose","model":%q}]}`, rowA, rowB))
	if err != nil {
		t.Fatalf("fanout with two rows: %v", err)
	}
	outText, _ := out.(string)
	if !strings.Contains(outText, "2 ok") {
		t.Fatalf("fanout output = %s", out)
	}
	pins := fix.capture.pinsOf()
	if len(pins) != 2 {
		t.Fatalf("dispatched pins = %d, want 2", len(pins))
	}
	ids := map[string]bool{}
	for _, pin := range pins {
		ids[pin.ModelID] = true
	}
	if !ids[rowA] || !ids[rowB] {
		t.Fatalf("pins = %+v, want each task on its own row", pins)
	}
}

// TestSendableEffortLevelsMatchThePickerSetup pins run's local effort mirror
// against the picker's own setup (pkg/turn): the roster must report exactly
// the levels turn.SetupReasoningEfforts would offer for the same row, because
// a level the picker cannot send is a fake option. The matrix is turn's own
// TestSetupReasoningEfforts, minus its plugin-factory case (that one needs a
// registered global factory). pkg/run cannot import pkg/turn in production
// code, so this parity lives here in the test.
func TestSendableEffortLevelsMatchThePickerSetup(t *testing.T) {
	levels := []string{"High", " low ", "none", "low", "", "ultra"}
	input := append([]string(nil), levels...)
	if got := sendableEffortLevels("openai", "gpt-5", "", levels); !reflect.DeepEqual(got, []string{"none", "low", "high", "ultra"}) {
		t.Fatalf("sendableEffortLevels = %v, want [none low high ultra]", got)
	}
	if !reflect.DeepEqual(input, levels) {
		t.Fatal("the caller's slice is never modified")
	}

	cases := []struct {
		provider string
		model    string
		apiPath  string
		levels   []string
		want     []string
	}{
		{"anthropic", "claude-sonnet-5", "", []string{"none", "minimal", "low", "medium", "high", "max"}, []string{"none", "low", "medium", "high", "max"}},
		{"minimax", "MiniMax-M2.7", "", []string{"none", "low", "xhigh", "medium", "max"}, []string{"none", "low", "medium", "xhigh", "max"}},
		{"custom", "vendor-model", "/v1/messages", []string{"none", "minimal", "low", "medium"}, []string{"none", "low", "medium"}},
		{"custom", "vendor-model", "/messages/", []string{"none", "minimal", "low", "medium"}, []string{"none", "low", "medium"}},
		{"custom", "vendor-model", "/chat/completions", []string{"low", "none", "minimal"}, []string{"none", "minimal", "low"}},
		{"custom", "vendor-model", "/responses", []string{"low", "none", "minimal"}, []string{"none", "minimal", "low"}},
		{"opencode-go", "gemini-4-argon-contributor", "/chat/completions", []string{"none", "low", "high"}, nil},
		{"opencode", "claude-sonnet-4-5", "/chat/completions", []string{"none", "low", "high"}, []string{"none", "low", "high"}},
		{"openai", "gpt-5", "", nil, nil},
		{"openai", "gpt-5", "", []string{}, nil},
	}
	for _, tc := range cases {
		got := sendableEffortLevels(tc.provider, tc.model, tc.apiPath, tc.levels)
		picker := turn.SetupReasoningEfforts(tc.provider, tc.model, tc.apiPath, tc.levels)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("sendableEffortLevels(%q, %q, %q, %v) = %v, want %v", tc.provider, tc.model, tc.apiPath, tc.levels, got, tc.want)
		}
		if !reflect.DeepEqual(got, picker) {
			t.Fatalf("sendableEffortLevels(%q, %q, %q, %v) = %v, but the picker offers %v", tc.provider, tc.model, tc.apiPath, tc.levels, got, picker)
		}
	}
}

// The usable list and the dispatch check are one query pair: what lists is
// what dispatch accepts. The hand-off row joins without the switch — the user
// picked it — flagged so the model can say why it is there.
func TestUsableModelsListAndDispatchAgree(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	allowed := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)
	denied := fix.seedModelRow(t, "zhipuai", "glm-5.3-flash", "https://two.test/v1", "key-two", false)
	keyless := fix.seedModelRow(t, "deepseek", "deepseek-v4-flash", "https://three.test/v1", "", true)
	login := fix.seedModelRow(t, "opencode", "cl-4.5", "", "", true)
	handed := fix.seedModelRow(t, "anthropic", "claude-x", "https://four.test/v1", "key-four", false)

	ctx := dispatchTestCtx()
	listed, err := usableModels(ctx, fix.fac)
	if err != nil {
		t.Fatalf("usableModels: %v", err)
	}
	got := map[string]bool{}
	handedOff := map[string]bool{}
	for _, m := range listed {
		got[m.Row.ID] = true
		handedOff[m.Row.ID] = m.HandedOff
	}
	if !got[allowed] || got[denied] || got[keyless] {
		t.Fatalf("listed = %v, want the allowed+credentialed row only among the switched ones", got)
	}
	if !got[login] {
		t.Fatal("a login-backed provider is credentialed by its login and must list")
	}
	if got[handed] {
		t.Fatal("the hand-off row must not list while the conversation handed nothing off")
	}

	// A hand-off recorded in the mode state admits exactly that row.
	home := fix.fac.Owner.StateRoot()
	if _, err := state.HandOffPlan(home, "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: handed, Provider: "anthropic", Model: "claude-x",
	}); err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	listed, err = usableModels(ctx, fix.fac)
	if err != nil {
		t.Fatalf("usableModels after hand-off: %v", err)
	}
	found := false
	for _, m := range listed {
		if m.Row.ID == handed {
			found = m.HandedOff
		}
	}
	if !found {
		t.Fatalf("handed-off row missing or unflagged in %#v", listed)
	}
	if usable, err := usableModelByID(ctx, fix.fac, handed); err != nil || !usable.HandedOff {
		t.Fatalf("dispatch check for the handed-off row = %+v, %v", usable, err)
	}

	// The conversation's selection admits the row it names the same way: the
	// pair must list and resolve it even though its switch is off.
	selCtx := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: denied, Provider: "zhipuai", Model: "glm-5.3-flash"})
	listed, err = usableModels(selCtx, fix.fac)
	if err != nil {
		t.Fatalf("usableModels with a selection: %v", err)
	}
	got = map[string]bool{}
	for _, m := range listed {
		got[m.Row.ID] = true
	}
	if !got[denied] {
		t.Fatalf("the selected row must list: %v", got)
	}
	if usable, err := usableModelByID(selCtx, fix.fac, denied); err != nil {
		t.Fatalf("dispatch check for the selected row: %v", err)
	} else if usable.HandedOff {
		t.Fatal("the selected row is not the hand-off row and must not carry its flag")
	}
}

// The conversation's own model lists and dispatches without the switch: the
// selection is the user's own choice for this conversation, the same family as
// the hand-off exception — but the credential rule stays, because a row nobody
// can call is not a model to run on.
func TestUsableModelsIncludesTheCurrentRowWithoutTheSwitch(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	id := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://cur.test/v1", "key-cur", false)

	// Without a selection the row is exactly what its switch says: off.
	ctx := dispatchTestCtx()
	listed, err := usableModels(ctx, fix.fac)
	if err != nil {
		t.Fatalf("usableModels: %v", err)
	}
	for _, m := range listed {
		if m.Row.ID == id {
			t.Fatal("a switched-off row must not list while no selection names it")
		}
	}
	if _, err := usableModelByID(ctx, fix.fac, id); err == nil || !strings.Contains(err.Error(), "not one you may pick for subagents") {
		t.Fatalf("dispatch check without a selection = %v, want the switch refusal", err)
	}

	// The selection names it: it lists unflagged and dispatch resolves.
	sel := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: id, Provider: "zhipuai", Model: "glm-5.3"})
	listed, err = usableModels(sel, fix.fac)
	if err != nil {
		t.Fatalf("usableModels with a selection: %v", err)
	}
	found := false
	for _, m := range listed {
		if m.Row.ID == id {
			found = !m.HandedOff
		}
	}
	if !found {
		t.Fatalf("selected row missing or flagged in %#v", listed)
	}
	if usable, err := usableModelByID(sel, fix.fac, id); err != nil {
		t.Fatalf("dispatch check for the selected row: %v", err)
	} else if usable.HandedOff {
		t.Fatal("the selected row is not the hand-off row and must not carry its flag")
	}

	// A selection naming a row without credentials changes nothing: the
	// exception waives the switch, never the credential rule.
	keyless := fix.seedModelRow(t, "deepseek", "deepseek-v4-flash", "https://keyless.test/v1", "", false)
	selKeyless := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: keyless, Provider: "deepseek", Model: "deepseek-v4-flash"})
	listed, err = usableModels(selKeyless, fix.fac)
	if err != nil {
		t.Fatalf("usableModels with a keyless selection: %v", err)
	}
	for _, m := range listed {
		if m.Row.ID == keyless {
			t.Fatal("a row without credentials must not list, selection or not")
		}
	}
	if _, err := usableModelByID(selKeyless, fix.fac, keyless); err == nil || !strings.Contains(err.Error(), "has no credentials") {
		t.Fatalf("dispatch check for a keyless selected row = %v, want the credential refusal", err)
	}
}

// The client cache keys a live row by its version: a row edited mid-run (new
// key, new endpoint) gets a new client instead of the stale one.
func TestSubagentOverrideClientCacheKeysLiveRowsByVersion(t *testing.T) {
	entry := appcfg.AgentLLMProviderConfig{ID: "llm_row", Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://one.test/v1"}
	builds := 0
	inner := &noopLLM{}
	w := wrapSubagentModelOverrideLLM(inner, func(SubagentModelOverride) (llm.LLM, error) {
		builds++
		return inner, nil
	}).(*subagentModelOverrideLLM)
	pin := SubagentModelOverride{ModelID: "llm_row", Provider: "zhipuai", Model: "glm-5.3", Entry: &entry}
	if _, err := w.clientFor(pin); err != nil {
		t.Fatalf("first client: %v", err)
	}
	if _, err := w.clientFor(pin); err != nil {
		t.Fatalf("same row again: %v", err)
	}
	if builds != 1 {
		t.Fatalf("builds = %d, want one client for an unchanged row", builds)
	}
	edited := pin
	edited.Version = 42
	if _, err := w.clientFor(edited); err != nil {
		t.Fatalf("edited row: %v", err)
	}
	if builds != 2 {
		t.Fatalf("builds = %d, want a new client after the row changed", builds)
	}
}

// pinnedClientLLM is one distinct client per build: the cache tests compare
// clients, and a zero-size value can share an address between allocations.
type pinnedClientLLM struct{ version int64 }

func (c *pinnedClientLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// The configured row is read again on every dispatch, so a settings change
// reaches the next round of the same runner: the row's default effort moves,
// the pin's version moves with it, and the client cache builds the next client
// instead of reusing the one the old settings made (plan 304).
func TestSubagentClientFollowsARowEditWithoutAReload(t *testing.T) {
	fix := newModelArgumentFixture(t, &appcfg.Root{})
	row := fix.insertModelRow(t, state.LLMModel{
		ID: "llm-follow", Provider: "openai", Model: "gpt-5",
		BaseURL: "https://one.test/v1", APIPath: "/chat/completions", APIKey: "sk-one",
		CapDefaultEffort: "high",
	})
	ctx := context.Background()
	before, version, ok := configuredRowByID(ctx, fix.fac, "llm-follow")
	if !ok || version != row.UpdatedAt {
		t.Fatalf("configuredRowByID = %+v, %d, %v; want the row at version %d", before, version, ok, row.UpdatedAt)
	}
	if got := appcfg.ReasoningEffort(before.Params); got != "high" {
		t.Fatalf("row effort = %q, want %q", got, "high")
	}

	builds := 0
	w := wrapSubagentModelOverrideLLM(&noopLLM{}, func(SubagentModelOverride) (llm.LLM, error) {
		builds++
		return &pinnedClientLLM{version: int64(builds)}, nil
	}).(*subagentModelOverrideLLM)
	client := func(entry appcfg.AgentLLMProviderConfig, version int64) llm.LLM {
		t.Helper()
		c, err := w.clientFor(SubagentModelOverride{
			ModelID: "llm-follow", Provider: "openai", Model: "gpt-5", Entry: &entry, Version: version,
		})
		if err != nil {
			t.Fatalf("clientFor: %v", err)
		}
		return c
	}
	first := client(before, version)

	// The model page moves the row's default effort; nothing is reloaded.
	row = fix.updateModelRow(t, row, func(m *state.LLMModel) { m.CapDefaultEffort = "low" })
	after, edited, ok := configuredRowByID(ctx, fix.fac, "llm-follow")
	if !ok || edited != row.UpdatedAt {
		t.Fatalf("configuredRowByID after the edit = %+v, %d, %v; want the row at version %d", after, edited, ok, row.UpdatedAt)
	}
	if edited == version {
		t.Fatalf("the row's version did not move: %d", edited)
	}
	if got := appcfg.ReasoningEffort(after.Params); got != "low" {
		t.Fatalf("row effort after the edit = %q, want %q", got, "low")
	}
	if second := client(after, edited); second == first {
		t.Fatal("the edited row was served by the client built for its old settings")
	}
	if builds != 2 {
		t.Fatalf("builds = %d, want a second client for the edited row", builds)
	}
	if got := len(w.clients); got != 1 {
		t.Fatalf("cached clients = %d, want one for the model", got)
	}
}

// The cache keeps one client per model however often the row is edited: a
// runner lives as long as its conversation, and every version bump replaces
// its model's client rather than adding one to the map (plan 304).
func TestSubagentClientCacheKeepsOneClientPerModel(t *testing.T) {
	entry := appcfg.AgentLLMProviderConfig{ID: "llm_row", Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://one.test/v1"}
	builds := 0
	w := wrapSubagentModelOverrideLLM(&noopLLM{}, func(SubagentModelOverride) (llm.LLM, error) {
		builds++
		return &pinnedClientLLM{version: int64(builds)}, nil
	}).(*subagentModelOverrideLLM)
	var newest llm.LLM
	for version := int64(1); version <= 3; version++ {
		pin := SubagentModelOverride{ModelID: "llm_row", Provider: "zhipuai", Model: "glm-5.3", Entry: &entry, Version: version}
		client, err := w.clientFor(pin)
		if err != nil {
			t.Fatalf("clientFor v%d: %v", version, err)
		}
		if client == newest {
			t.Fatalf("v%d was served by the previous version's client", version)
		}
		newest = client
		if got := len(w.clients); got != 1 {
			t.Fatalf("cached clients after v%d = %d, want one for the model", version, got)
		}
	}
	// The newest version is the one kept: a later insert does not drop it, and
	// asking for it again does not build.
	if client, err := w.clientFor(SubagentModelOverride{
		ModelID: "llm_row", Provider: "zhipuai", Model: "glm-5.3", Entry: &entry, Version: 3,
	}); err != nil || client != newest {
		t.Fatalf("clientFor v3 again = %v, %v; want the cached client", client, err)
	}
	if builds != 3 {
		t.Fatalf("builds = %d, want one per version and no more", builds)
	}
	// Another model keeps its own client: the eviction is per model.
	other := appcfg.AgentLLMProviderConfig{ID: "llm_other", Provider: "zhipuai", Model: "glm-5.3-flash", BaseURL: "https://two.test/v1"}
	if _, err := w.clientFor(SubagentModelOverride{
		ModelID: "llm_other", Provider: "zhipuai", Model: "glm-5.3-flash", Entry: &other,
	}); err != nil {
		t.Fatalf("clientFor the other model: %v", err)
	}
	if got := len(w.clients); got != 2 {
		t.Fatalf("cached clients = %d, want one per model (2)", got)
	}
}

// A run pinned to a live row rereads that row when it continues: the round
// carries the row's current entry, and a row that is gone fails the
// continuation with the same refusal a dispatch gets.
func TestModelLiveContinuationRereadsTheRow(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	rowID := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), agent.HistoryEntry{
		TaskID: "task-live", AgentID: "task-live", RunID: "child", ParentRunID: "parent-1",
		SessionID: "session-1", WorkerSessionID: "worker-live",
		Task: "first", Status: agent.StatusOK, Output: "first round",
		ModelID: rowID, ModelProvider: "zhipuai", Model: "glm-5.3",
		AgentKind: "typed", AgentType: "general-purpose", RuntimeKind: "typed_subagent",
		DefSource: "built-in", ModelLive: true,
	}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	ctx := dispatchTestCtx()
	record, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-live", Message: "again"})
	if err != nil {
		t.Fatalf("continuation: %v", err)
	}
	_ = record
	pins := fix.capture.pinsOf()
	if len(pins) != 1 || pins[0].Entry == nil || pins[0].ModelID != rowID {
		t.Fatalf("continuation pins = %+v, want the reread live row", pins)
	}

	// The row withdrawn (deleted): the continuation refuses rather than
	// quietly running on another model.
	if err := fix.store.Delete(context.Background(), rowID); err != nil {
		t.Fatalf("delete row: %v", err)
	}
	if _, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{TaskID: "task-live", Message: "once more"}); err == nil ||
		!strings.Contains(err.Error(), `no configured model has id`) {
		t.Fatalf("continuation after the row is gone = %v, want the same refusal a dispatch gets", err)
	}
}

// The three input schemas carry the model argument's description as fixed
// text: it names no model and no tool, so adding a row, flipping a switch or
// list_usable_models appearing and disappearing (it rides a request only
// while the roster is non-empty) cannot move the tool definition — and every
// cached prompt prefix with it. The tag is jsonschema_description because the
// text contains a comma, which the jsonschema keyword list would truncate at
// (pkg/llm's guard walks the module for exactly that).
func TestSubagentModelArgumentDescriptionIsFixedText(t *testing.T) {
	const want = "Optional id of a configured model you may run a subagent on. Omit to use the model this subagent type is configured with, else the conversation's model."
	for _, typ := range []reflect.Type{reflect.TypeOf(SubagentInput{}), reflect.TypeOf(SubagentSendInput{}), reflect.TypeOf(SubagentTask{})} {
		field, ok := typ.FieldByName("Model")
		if !ok {
			t.Fatalf("%s has no Model field", typ.Name())
		}
		if tag, _ := field.Tag.Lookup("jsonschema_description"); tag != want {
			t.Fatalf("%s.Model description =\n%q\nwant the fixed text", typ.Name(), tag)
		}
	}
}

func TestSubagentReasoningEffortArgumentDescriptionIsFixedText(t *testing.T) {
	const want = "Optional thinking level for this subagent: one of the chosen model's levels, or a level for the conversation's own model when model is omitted. Omit to run at the model's default thinking level."
	for _, typ := range []reflect.Type{reflect.TypeOf(SubagentInput{}), reflect.TypeOf(SubagentSendInput{}), reflect.TypeOf(SubagentTask{})} {
		field, ok := typ.FieldByName("ReasoningEffort")
		if !ok {
			t.Fatalf("%s has no ReasoningEffort field", typ.Name())
		}
		if tag, _ := field.Tag.Lookup("jsonschema_description"); tag != want {
			t.Fatalf("%s.ReasoningEffort description =\n%q\nwant the fixed text", typ.Name(), tag)
		}
	}
}

// list_usable_models reads the table live on every call: a row added after
// the tools were registered (after this turn's configuration was adopted)
// lists immediately, the conversation's own row is marked current, the
// hand-off row carries its flag, no credential ever appears, and the guard
// keeps subagents from calling it.
func TestListUsableModelsToolReadsTheTableLive(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fix.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tool, ok := aToolByName(a, "list_usable_models")
	if !ok {
		t.Fatal("list_usable_models not registered")
	}
	// The row joins after registration — nothing adopted it into any snapshot.
	rowID := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://one.test/v1", "key-one", true)

	ctx := dispatchTestCtx()
	out, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("list_usable_models: %v", err)
	}
	text, _ := out.(string)
	if !strings.Contains(text, rowID) {
		t.Fatalf("live row missing from %s", text)
	}
	if strings.Contains(text, `"endpoint"`) {
		t.Fatalf("the endpoint is gone from the answer: %s", text)
	}
	if strings.Contains(text, "key-one") || strings.Contains(text, "api_key") {
		t.Fatalf("a credential leaked into the answer: %s", text)
	}
	if strings.Contains(text, `"current":true`) {
		t.Fatalf("a session with no selection must mark no row current: %s", text)
	}

	// The conversation's own selection marks its row; the hand-off row keeps
	// its flag beside it.
	other := fix.seedModelRow(t, "anthropic", "claude-x", "https://two.test/v1", "key-two", false)
	if _, err := state.HandOffPlan(fix.fac.Owner.StateRoot(), "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: other, Provider: "anthropic", Model: "claude-x",
	}); err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	sel := PrimaryModelState{ModelID: rowID, Provider: "zhipuai", Model: "glm-5.3"}
	ctx = WithSessionModelSelection(ctx, sel)
	out, err = tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("list_usable_models with a selection: %v", err)
	}
	text, _ = out.(string)
	if !strings.Contains(text, `"current":true`) || !strings.Contains(text, `"handed_off":true`) {
		t.Fatalf("current/handed-off flags missing from %s", text)
	}

	// The guard keeps a call from inside a subagent from reading anything.
	_, err = tool.Handle(toolpkg.WithSubagentRun(ctx, true), `{}`)
	if err == nil || !strings.Contains(err.Error(), "only available to the primary agent") {
		t.Fatalf("guard inside a subagent = %v", err)
	}
}

// list_usable_models rows carry what the model needs to pick: the name a
// person reads (the label, the wire id when no listing carries one), the
// thinking levels the row can run at in picker order, and the default level —
// only when it is one of those levels, because a default outside the list
// would teach a fake option. The endpoint is gone: twin rows differ by id.
func TestListUsableModelsRowsCarryLabelsAndEfforts(t *testing.T) {
	llm.SetBuiltinModels("labelprov", []llm.Model{{ID: "wire-id", Name: "Readable Label"}})
	t.Cleanup(func() { llm.SetBuiltinModels("labelprov", nil) })

	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	labeled := fix.insertModelRow(t, state.LLMModel{
		Provider: "labelprov", Model: "wire-id", BaseURL: "https://label.test/v1", APIPath: "/chat/completions",
		APIKey: "key-label", SubagentAllowed: true,
		CapEfforts: []string{"high", "low", "medium"}, CapDefaultEffort: "medium",
	})
	plain := fix.insertModelRow(t, state.LLMModel{
		Provider: "labelprov", Model: "plain-wire", BaseURL: "https://label.test/v1", APIPath: "/chat/completions",
		APIKey: "key-plain", SubagentAllowed: true,
	})
	offList := fix.insertModelRow(t, state.LLMModel{
		Provider: "labelprov", Model: "off-default", BaseURL: "https://label.test/v1", APIPath: "/chat/completions",
		APIKey: "key-off", SubagentAllowed: true,
		CapEfforts: []string{"low", "medium", "high"}, CapDefaultEffort: "max",
	})
	noLevels := fix.insertModelRow(t, state.LLMModel{
		Provider: "labelprov", Model: "levelless", BaseURL: "https://label.test/v1", APIPath: "/chat/completions",
		APIKey: "key-none", SubagentAllowed: true,
		CapEfforts: []string{},
	})

	text, err := listUsableModels(dispatchTestCtx(), fix.fac)
	if err != nil {
		t.Fatalf("listUsableModels: %v", err)
	}
	if strings.Contains(text, `"endpoint"`) {
		t.Fatalf("the endpoint is gone from the answer: %s", text)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	rows := map[string]map[string]any{}
	for _, row := range payload.Models {
		rows[row["id"].(string)] = row
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %v, want the four seeded rows", rows)
	}

	labeledRow := rows[labeled.ID]
	if labeledRow["model"] != "Readable Label" {
		t.Fatalf("model = %v, want the builtin label", labeledRow["model"])
	}
	if !reflect.DeepEqual(labeledRow["efforts"], []any{"low", "medium", "high"}) {
		t.Fatalf("efforts = %v, want picker-ordered levels", labeledRow["efforts"])
	}
	if labeledRow["default_effort"] != "medium" {
		t.Fatalf("default_effort = %v, want medium", labeledRow["default_effort"])
	}

	if rows[plain.ID]["model"] != "plain-wire" {
		t.Fatalf("model = %v, want the wire id when no listing carries a label", rows[plain.ID]["model"])
	}

	if _, ok := rows[offList.ID]["default_effort"]; ok {
		t.Fatalf("a default outside the sendable levels must not be reported: %v", rows[offList.ID])
	}

	if _, ok := rows[noLevels.ID]["efforts"]; ok {
		t.Fatalf("a row with explicitly no levels must carry no efforts key: %v", rows[noLevels.ID])
	}
}

// TestUsableModelsCatalogLevelsWinOverStaleRowEfforts pins the roster against the
// picker's merge rule (llm.applyModelOverride, owner 2026-11-16): when the
// catalog documents a model's discrete thinking levels and the provider is not
// login-backed, those vendor levels are the single source — a row's own stale
// CapEfforts must not shadow them. The real bug: a custom qwen4-max-preview row
// whose catalog offers none/low/high/xhigh but whose CapEfforts was stored as
// ["high"] listed only "high", so the model could neither see nor dispatch on the
// xhigh it actually runs at. The roster and the dispatch check share
// usableModelRawLevels, so both must agree with the catalog.
func TestUsableModelsCatalogLevelsWinOverStaleRowEfforts(t *testing.T) {
	llm.SetBuiltinModels("custom", []llm.Model{{
		ID: "catalog-documented-preview", Name: "Catalog Documented Preview",
		ReasoningKnown:   true,
		ReasoningOptions: []llm.ReasoningOption{{Type: "effort", Values: []string{"none", "low", "high", "xhigh"}}},
	}})
	t.Cleanup(func() { llm.SetBuiltinModels("custom", nil) })

	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "custom", Model: "catalog-documented-preview",
		BaseURL: "https://qwen.test/v1", APIPath: "/chat/completions", APIKey: "key-qwen",
		SubagentAllowed: true,
		CapEfforts:      []string{"high"},
	})

	want := []string{"none", "low", "high", "xhigh"}
	usable, err := usableModelByID(dispatchTestCtx(), fix.fac, row.ID)
	if err != nil {
		t.Fatalf("usableModelByID: %v", err)
	}
	if got := usableModelEfforts(usable); !reflect.DeepEqual(got, want) {
		t.Fatalf("roster efforts = %v, want the catalog's %v (a stale row override must not shadow it)", got, want)
	}
	if err := dispatchEffortRefused(usable.Entry, usable, "xhigh"); err != nil {
		t.Fatalf("dispatch at xhigh refused, but the catalog offers it: %v", err)
	}

	// The serialized tool answer — the card a person reads — carries the same
	// levels, not the row's stale ["high"].
	text, err := listUsableModels(dispatchTestCtx(), fix.fac)
	if err != nil {
		t.Fatalf("listUsableModels: %v", err)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	for _, m := range payload.Models {
		if m["id"] == row.ID {
			if !reflect.DeepEqual(m["efforts"], []any{"none", "low", "high", "xhigh"}) {
				t.Fatalf("listed efforts = %v, want the catalog's levels", m["efforts"])
			}
			return
		}
	}
	t.Fatalf("the seeded row is missing from the roster: %s", text)
}

// A model row's capabilities must survive both places the pin is rebuilt: the
// dispatch-to-execution context and a continuation rereading that same row.
// Dropping Caps there sends the child's requests back to the catalog (or a
// stale installed row) instead of the window this row was configured with.
func TestSubagentPinKeepsTheRowsCapsThroughExecAndContinuation(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	window := int64(32000)
	row, err := fix.store.Create(context.Background(), state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3",
		BaseURL: "https://caps.test/v1", APIPath: "/chat/completions",
		APIKey: "key-caps", SubagentAllowed: true,
		CapContextWindow: &window,
	})
	if err != nil {
		t.Fatalf("create model row: %v", err)
	}

	ctx := dispatchTestCtx()
	pin, err := subagentModelOverrideForRef(ctx, fix.fac, row.ID, "")
	if err != nil {
		t.Fatalf("subagentModelOverrideForRef: %v", err)
	}
	if pin.Caps == nil || pin.Caps.ContextWindow == nil || *pin.Caps.ContextWindow != window {
		t.Fatalf("producer pin Caps = %+v, want ContextWindow %d", pin.Caps, window)
	}

	// Exec path: the dispatch's live pin (with Caps) must reach the context
	// the child's own requests run under, and its capability lookup must read
	// that row's window rather than the catalog's.
	_, _, dispatchErr := dispatchSubagent(WithSubagentModelOverride(ctx, pin), fix.fac, subagentDispatch{
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			execCtx := subagentExecContext(prep)
			got, ok := SubagentModelOverrideFromContext(execCtx)
			if !ok {
				t.Errorf("exec context carried no subagent model override")
			} else if got.Caps == nil {
				t.Errorf("exec context pin dropped the row's Caps")
			} else if got.Caps.ContextWindow == nil || *got.Caps.ContextWindow != window {
				t.Errorf("exec context pin Caps.ContextWindow = %v, want %d", got.Caps.ContextWindow, window)
			}
			if hit, ok := fix.fac.Owner.modelHitFor(execCtx); !ok || hit.ContextWindow != window {
				t.Errorf("modelHitFor(execCtx) = %+v ok=%v, want ContextWindow %d", hit, ok, window)
			}
			return "done", nil
		},
	})
	if dispatchErr != nil {
		t.Fatalf("dispatchSubagent: %v", dispatchErr)
	}

	// Continuation path: rereading the very same row must project its Caps
	// again, not rebuild a pin that has only the identity fields.
	record := agent.HistoryEntry{
		ModelProvider: "zhipuai", Model: "glm-5.3",
		ModelID: row.ID, ModelLive: true,
	}
	recordPin, err := subagentRecordPin(ctx, fix.fac, record)
	if err != nil {
		t.Fatalf("subagentRecordPin: %v", err)
	}
	if recordPin.Caps == nil {
		t.Errorf("continuation pin dropped the row's Caps")
	} else if recordPin.Caps.ContextWindow == nil || *recordPin.Caps.ContextWindow != window {
		t.Errorf("continuation pin Caps.ContextWindow = %v, want %d", recordPin.Caps.ContextWindow, window)
	}
}

// A continuation keeps the level the dispatch ran at; only a record without
// one falls back to the row's current default.
func TestSubagentRecordPinKeepsTheDispatchedEffort(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-cont", BaseURL: "https://cont.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cont", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
	})
	ctx := dispatchTestCtx()
	record := agent.HistoryEntry{
		ModelProvider: "openai", Model: "gpt-effort-cont",
		ModelID: row.ID, ModelLive: true, ReasoningEffort: "xhigh",
	}
	pin, err := subagentRecordPin(ctx, fix.fac, record)
	if err != nil {
		t.Fatalf("subagentRecordPin: %v", err)
	}
	if pin.Effort != "xhigh" {
		t.Fatalf("continuation effort = %q, want the dispatched level", pin.Effort)
	}
	record.ReasoningEffort = ""
	pin, err = subagentRecordPin(ctx, fix.fac, record)
	if err != nil {
		t.Fatalf("subagentRecordPin without a level: %v", err)
	}
	if pin.Effort != "low" {
		t.Fatalf("continuation effort = %q, want the row's default", pin.Effort)
	}
}

// A continuation may re-pin the model and level it runs on (plan 336): a
// level alone is judged against the record's own row, and the choice persists
// for the record's life. Empty model and level keep what it already runs on.
func TestSubagentContinueRePinsEffort(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-cont", BaseURL: "https://cont.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cont", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	ctx := dispatchTestCtx()
	record := agent.HistoryEntry{
		ModelProvider: "openai", Model: "gpt-cont",
		ModelID: row.ID, ModelLive: true, ReasoningEffort: "low",
	}

	// A level alone re-pins the record; the continuation pin reads the new one.
	got, err := applySubagentContinueModel(ctx, fix.fac, record, &SubagentContinueInput{ReasoningEffort: "High"})
	if err != nil {
		t.Fatalf("continue effort: %v", err)
	}
	if got.ReasoningEffort != "high" {
		t.Fatalf("continue effort = %q, want the normalized high", got.ReasoningEffort)
	}
	if pin, err := subagentRecordPin(ctx, fix.fac, got); err != nil || pin.Effort != "high" {
		t.Fatalf("continuation pin = (%q, %v), want high", pin.Effort, err)
	}

	// Empty keeps the record's level (owner Q3).
	if got, err := applySubagentContinueModel(ctx, fix.fac, record, &SubagentContinueInput{}); err != nil || got.ReasoningEffort != "low" {
		t.Fatalf("empty continue = (%q, %v), want the kept low", got.ReasoningEffort, err)
	}

	// A non-member level is refused with the offered list.
	if _, err := applySubagentContinueModel(ctx, fix.fac, record, &SubagentContinueInput{ReasoningEffort: "xhigh"}); err == nil ||
		!strings.Contains(err.Error(), "does not offer") || !strings.Contains(err.Error(), "low, medium, high") {
		t.Fatalf("non-member continue level must be refused: %v", err)
	}
}

// Plan 336's remaining legs (owner 2026-11-20): a level alone judges only when
// the record's row resolves (unknown rows are not judged, a dispatch rule); a
// named model re-pins through the dispatch resolver, whose authorization,
// protocol and credential rules are its own; the current-row authorization
// persists into the level-only read (plan 334).
func TestSubagentContinueRePinsModelAndEdgeCases(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-cont-edge", BaseURL: "https://cont.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cont", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	claude := fix.insertModelRow(t, state.LLMModel{
		Provider: "anthropic", Model: "claude-cont", BaseURL: "https://claude.test",
		APIPath: "/v1/messages", APIKey: "key-claude", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	unknown := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-cont-unknown", BaseURL: "https://unk.test/v1",
		APIPath: "/chat/completions", APIKey: "key-unk", SubagentAllowed: true,
	})
	other := fix.insertModelRow(t, state.LLMModel{
		Provider: "deepseek", Model: "deepseek-cont", BaseURL: "https://ds.test/v1",
		APIPath: "/chat/completions", APIKey: "key-ds", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"medium"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	off := fix.insertModelRow(t, state.LLMModel{
		Provider: "zhipuai", Model: "glm-off", BaseURL: "https://off.test/v1",
		APIPath: "/chat/completions", APIKey: "key-off", SubagentAllowed: false,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	current := fix.insertModelRow(t, state.LLMModel{
		Provider: "zhipuai", Model: "glm-current", BaseURL: "https://cur.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cur", SubagentAllowed: false,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	ctx := dispatchTestCtx()

	// Protocol check always runs: the anthropic protocol cannot send "minimal".
	rec := agent.HistoryEntry{ModelProvider: claude.Provider, Model: claude.Model,
		ModelID: claude.ID, ModelLive: true, ReasoningEffort: "low"}
	if _, err := applySubagentContinueModel(ctx, fix.fac, rec, &SubagentContinueInput{ReasoningEffort: "minimal"}); err == nil ||
		!strings.Contains(err.Error(), "cannot send thinking level") {
		t.Fatalf("protocol must refuse minimal on anthropic: %v", err)
	}

	// An unknown-level row is not judged: the level is applied as given.
	recUnknown := agent.HistoryEntry{ModelProvider: unknown.Provider, Model: unknown.Model,
		ModelID: unknown.ID, ModelLive: true, ReasoningEffort: "low"}
	got, err := applySubagentContinueModel(ctx, fix.fac, recUnknown, &SubagentContinueInput{ReasoningEffort: "xhigh"})
	if err != nil || got.ReasoningEffort != "xhigh" {
		t.Fatalf("unknown-level row continue = (%q, %v), want xhigh applied", got.ReasoningEffort, err)
	}

	// A record with no model at all takes the conversation's own model at
	// the given level — the same default a dispatch gives an effort without
	// a model (owner 2026-11-20), pinned onto the record so the level rides
	// a client.
	selCtx := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: current.ID, Provider: current.Provider, Model: current.Model})
	noModel, err := applySubagentContinueModel(selCtx, fix.fac, agent.HistoryEntry{}, &SubagentContinueInput{ReasoningEffort: "high"})
	if err != nil || noModel.ModelID != current.ID || noModel.Model != current.Model || noModel.ReasoningEffort != "high" {
		t.Fatalf("model-less record continue = (%+v, %v), want the current row at high", noModel, err)
	}

	// A named model re-pins the record through the dispatch resolver; an empty
	// level adopts the new row's default, a named one overrides it.
	rePinned := agent.HistoryEntry{ModelProvider: row.Provider, Model: row.Model,
		ModelID: row.ID, ModelLive: true, ReasoningEffort: "low"}
	got, err = applySubagentContinueModel(ctx, fix.fac, rePinned, &SubagentContinueInput{Model: other.ID})
	if err != nil {
		t.Fatalf("re-pin model: %v", err)
	}
	if got.ModelID != other.ID || got.Model != other.Model || !got.ModelLive || got.ReasoningEffort != "medium" {
		t.Fatalf("re-pin = (%s/%s live=%v effort=%q), want other row with its default medium",
			got.ModelID, got.Model, got.ModelLive, got.ReasoningEffort)
	}
	got, err = applySubagentContinueModel(ctx, fix.fac, rePinned, &SubagentContinueInput{Model: other.ID, ReasoningEffort: "High"})
	if err != nil || got.ReasoningEffort != "high" {
		t.Fatalf("re-pin model+effort = (%q, %v), want high", got.ReasoningEffort, err)
	}

	// The resolver's authorization is the dispatch's own: a switch-off row that
	// is nobody's current choice is refused.
	if _, err := applySubagentContinueModel(ctx, fix.fac, rePinned, &SubagentContinueInput{Model: off.ID}); err == nil ||
		!strings.Contains(err.Error(), "not one you may pick") {
		t.Fatalf("switch-off row must be refused on model re-pin: %v", err)
	}

	// The current-row authorization persists into the level-only read (plan
	// 334): a switch-off row admitted as the conversation's own keeps its level
	// change readable even though this ctx carries no selection.
	curRec := agent.HistoryEntry{ModelProvider: current.Provider, Model: current.Model,
		ModelID: current.ID, ModelLive: true, ReasoningEffort: "low", ModelAuthorizedAsCurrent: true}
	got, err = applySubagentContinueModel(ctx, fix.fac, curRec, &SubagentContinueInput{ReasoningEffort: "high"})
	if err != nil || got.ReasoningEffort != "high" {
		t.Fatalf("current-row level change = (%q, %v), want high", got.ReasoningEffort, err)
	}
	if pin, err := subagentRecordPin(ctx, fix.fac, got); err != nil || pin.Effort != "high" {
		t.Fatalf("continuation pin = (%q, %v), want high", pin.Effort, err)
	}

	// Credential revocation is the real row's business, surfaced by the pin
	// re-read rather than a harness gate: the helper applies the level, and the
	// continuation refuses on the dead key.
	fix.updateModelRow(t, row, func(r *state.LLMModel) { r.APIKey = "" })
	deadRec := agent.HistoryEntry{ModelProvider: row.Provider, Model: row.Model,
		ModelID: row.ID, ModelLive: true, ReasoningEffort: "low"}
	got, err = applySubagentContinueModel(ctx, fix.fac, deadRec, &SubagentContinueInput{ReasoningEffort: "high"})
	if err != nil || got.ReasoningEffort != "high" {
		t.Fatalf("credential-dead continue = (%q, %v), want the level applied", got.ReasoningEffort, err)
	}
	if _, err := subagentRecordPin(ctx, fix.fac, got); err == nil || !strings.Contains(err.Error(), "has no credentials") {
		t.Fatalf("pin re-read must refuse the dead key: %v", err)
	}
}

// The re-pin is not just returned: it is the record the continuation runs on
// and persists (finishSubagentExecution appends the final record), so a later
// continuation inherits the new level.
func TestSubagentContinuePersistsThePinnedLevel(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-cont-persist", BaseURL: "https://cont.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cont", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	fix.fac.Owner.SubagentExecutor = &fixedSubagentExecutor{output: "continued"}
	record := agent.HistoryEntry{
		TaskID:          "task-cont-persist",
		RunID:           "child-cont-persist",
		ParentRunID:     "parent-1",
		SessionID:       "session-1",
		WorkerSessionID: "session-1",
		Task:            "research auth",
		Status:          agent.StatusOK,
		Output:          "found auth.go:12",
		StartedAt:       10,
		UpdatedAt:       20,
		FinishedAt:      20,
		AgentType:       "fork",
		RuntimeKind:     "fork_subagent",
		DefSource:       "parent",
		ModelProvider:   row.Provider,
		Model:           row.Model,
		ModelID:         row.ID,
		ModelLive:       true,
		ReasoningEffort: "low",
	}
	if err := agent.AppendHistory(fix.fac.subagentScopeRoot(), record); err != nil {
		t.Fatalf("append history: %v", err)
	}
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")
	got, err := continueSubagentExecution(ctx, fix.fac, &SubagentContinueInput{
		TaskID: record.TaskID, Message: "carry on", ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	if got.ReasoningEffort != "high" {
		t.Fatalf("returned record effort = %q, want high", got.ReasoningEffort)
	}
	merged, ok, err := agent.GetMerged(fix.fac.subagentScopeRoot(), agent.Query{
		TaskID: record.TaskID, SessionID: "session-1", ParentRunID: "parent-1", Limit: 1,
	})
	if err != nil || !ok {
		t.Fatalf("GetMerged: ok=%v err=%v", ok, err)
	}
	if merged.ReasoningEffort != "high" {
		t.Fatalf("persisted effort = %q, want high", merged.ReasoningEffort)
	}
}

func TestSubagentContinueModelArgumentDescriptionsAreFixedText(t *testing.T) {
	typ := reflect.TypeOf(SubagentContinueInput{})
	for field, want := range map[string]string{
		"Model":           "Optional id of a configured model to run this continuation on. Omit to keep the model the subagent already runs on.",
		"ReasoningEffort": "Optional thinking level for this continuation, one of the levels the subagent's model supports. Omit to keep the level the subagent already runs at.",
	} {
		f, ok := typ.FieldByName(field)
		if !ok {
			t.Fatalf("SubagentContinueInput has no %s field", field)
		}
		if tag, _ := f.Tag.Lookup("jsonschema_description"); tag != want {
			t.Fatalf("SubagentContinueInput.%s description =\n%q\nwant the fixed text", field, tag)
		}
	}
}

// A dispatch admitted as the conversation's current row (switch off) keeps
// that authorization for its whole life: the continuation rereads the row
// for live data, not to re-judge a choice the user already made (plan 334).
func TestCurrentRowDispatchKeepsAuthorizationThroughContinuation(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://cur.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cur", SubagentAllowed: false,
	})
	ctx := dispatchTestCtx()
	sel := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: row.ID, Provider: "zhipuai", Model: "glm-5.3"})

	pin, err := subagentModelOverrideForRef(sel, fix.fac, row.ID, "")
	if err != nil {
		t.Fatalf("dispatch on the current row: %v", err)
	}
	if !pin.AuthorizedAsCurrent {
		t.Fatal("a switch-off row admitted as the conversation's current must carry the authorization flag")
	}

	// The dispatch writes the flag into the record.
	_, _, dispatchErr := dispatchSubagent(WithSubagentModelOverride(sel, pin), fix.fac, subagentDispatch{
		run: func(_ context.Context, _ Factory, prep preparedSubagent) (string, error) {
			if !prep.entry.ModelAuthorizedAsCurrent {
				t.Error("prepareSubagent dropped the current-row authorization from the record")
			}
			return "done", nil
		},
	})
	if dispatchErr != nil {
		t.Fatalf("dispatchSubagent: %v", dispatchErr)
	}

	record := agent.HistoryEntry{
		SessionID:                "session-1",
		ModelProvider:            pin.Provider,
		Model:                    pin.Model,
		ModelID:                  pin.ModelID,
		ModelLive:                true,
		ReasoningEffort:          pin.Effort,
		ModelAuthorizedAsCurrent: true,
	}
	// Path 1: startSubagentContinuation's base — Background + session id only.
	base := llm.WithAgentSessionID(context.Background(), "session-1")
	if _, err := subagentRecordPin(base, fix.fac, record); err != nil {
		t.Fatalf("surface continuation of a current-row dispatch: %v", err)
	}
	// Path 2: the conversation moved to another model; the authorization
	// persists for the subagent's life, not the selection's.
	other := fix.insertModelRow(t, state.LLMModel{
		Provider: "deepseek", Model: "deepseek-v4-flash", BaseURL: "https://other.test/v1",
		APIPath: "/chat/completions", APIKey: "key-other", SubagentAllowed: true,
	})
	switched := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: other.ID, Provider: "deepseek", Model: "deepseek-v4-flash"})
	if _, err := subagentRecordPin(switched, fix.fac, record); err != nil {
		t.Fatalf("tool continuation after a model switch: %v", err)
	}

	// A record without the flag keeps today's re-authorization: a switch-off
	// row that is nobody's current choice still refuses.
	plain := record
	plain.ModelAuthorizedAsCurrent = false
	if _, err := subagentRecordPin(base, fix.fac, plain); err == nil || !strings.Contains(err.Error(), "not one you may pick") {
		t.Fatalf("unflagged record must keep the switch refusal: %v", err)
	}

	// The waiver never outlives the credentials: a keyless row still fails.
	fix.updateModelRow(t, row, func(r *state.LLMModel) { r.APIKey = "" })
	if _, err := subagentRecordPin(base, fix.fac, record); err == nil || !strings.Contains(err.Error(), "has no credentials") {
		t.Fatalf("credential revocation must still refuse: %v", err)
	}
}

// A pre-table configuration entry can still be named by this conversation's
// hand-off even though list_usable_models only walks DB rows. The legacy
// fallback must honor the same credential rule as the DB-row dispatch path:
// an entry nobody can call is not one the agent may dispatch on (semantics 9).
func TestUsableModelsLegacyHandOffNeedsCredentials(t *testing.T) {
	legacyCfg := func(key string) *appcfg.Root {
		on := true
		return &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "legacy-m", BaseURL: "https://legacy.test/v1", APIKey: key}), Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{EnableSubagent: &on},
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {DefaultModel: "llm-1"},
			},
		}}
	}

	ref := "openai/legacy-m"
	// Premise: the legacy label resolves to an entry that really has no
	// credentials, and openai is not a login-backed provider. If this shape
	// ever changes, stop rather than widening ResolveModelRef's compatibility.
	entry, ok := appcfg.ResolveModelRef(legacyCfg(""), "main", ref)
	if !ok {
		t.Fatalf("premise: ResolveModelRef(%q) did not resolve the legacy entry", ref)
	}
	if strings.TrimSpace(entry.APIKey) != "" {
		t.Fatalf("premise: legacy entry has APIKey %q, want none", entry.APIKey)
	}
	if appcfg.CredentialsBackedProvider(entry.Provider) {
		t.Fatalf("premise: provider %q is unexpectedly login-backed", entry.Provider)
	}

	fix := newModelArgumentFixture(t, legacyCfg(""))
	ctx := dispatchTestCtx()
	if _, err := state.HandOffPlan(fix.fac.Owner.StateRoot(), "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: ref, Provider: "openai", Model: "legacy-m",
	}); err != nil {
		t.Fatalf("hand off: %v", err)
	}
	if got := handOffModelID(ctx, fix.fac); got != ref {
		t.Fatalf("handOffModelID = %q, want %q", got, ref)
	}

	listed, err := usableModels(ctx, fix.fac)
	if err != nil {
		t.Fatalf("usableModels: %v", err)
	}
	if len(listed) != 0 {
		t.Fatalf("usableModels listed %d rows, want none (the list only walks DB rows)", len(listed))
	}

	// Regression: the credential-less legacy fallback must be refused with the
	// same fixed wording as the DB-row path, not dispatched with a nil error.
	if _, err = usableModelByID(ctx, fix.fac, ref); err == nil || !strings.Contains(err.Error(), "has no credentials") {
		t.Fatalf("usableModelByID(%q) = %v, want a 'has no credentials' error", ref, err)
	}

	// Happy path: the same legacy entry, now with a key, still passes the
	// hand-off exception. Each fixture has its own StateRoot, so write its own
	// hand-off record too.
	fix2 := newModelArgumentFixture(t, legacyCfg("key-x"))
	if _, err := state.HandOffPlan(fix2.fac.Owner.StateRoot(), "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: ref, Provider: "openai", Model: "legacy-m",
	}); err != nil {
		t.Fatalf("hand off (fix2): %v", err)
	}
	usable, err := usableModelByID(ctx, fix2.fac, ref)
	if err != nil || !usable.HandedOff || strings.TrimSpace(usable.Entry.Model) != "legacy-m" {
		t.Fatalf("usableModelByID(%q) = %+v, %v; want HandedOff with Model legacy-m", ref, usable, err)
	}

	// Boundary: without a hand-off record the fallback must not admit an
	// arbitrary id. fix2 already has a hand-off, so use a third fresh fixture.
	fix3 := newModelArgumentFixture(t, legacyCfg("key-x"))
	if _, err := usableModelByID(ctx, fix3.fac, ref); err == nil || !strings.Contains(err.Error(), "no configured model has id") {
		t.Fatalf("usableModelByID(%q) with no hand-off = %v, want 'no configured model has id'", ref, err)
	}
}

// A continuation whose pinned model row was withdrawn between dispatch and
// resume must fail its own execution loudly: the refusal text lands on the
// ended event and no execution reaches the executor, rather than the row's
// error being swallowed and the subagent quietly running on the conversation's
// default model. This drives the async auto-continue path, which has no
// synchronous guard to catch the missing row.
func TestSubagentContinuationFailsLoudlyOnAMissingRow(t *testing.T) {
	rowRecord := func(rowID, taskID, worker string) agent.HistoryEntry {
		return agent.HistoryEntry{
			SessionID: "session-1", WorkerSessionID: worker,
			TaskID: taskID, RunID: "run-cont", ParentRunID: "parent-cont",
			Task: "first", Status: agent.StatusOK,
			ModelID: rowID, ModelLive: true,
			ModelProvider: "zhipuai", Model: "glm-5.3",
			AgentKind: "typed", AgentType: "explore",
		}
	}

	// Happy path: with the row still configured, the async continuation runs
	// on that row's pin and succeeds. This proves the fix does not close the
	// ordinary path along with the swallowed error.
	t.Run("row present", func(t *testing.T) {
		fix := newModelArgumentFixture(t, subagentsEnabledConfig())
		rowID := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://cont.test/v1", "key-cont", true)
		record := rowRecord(rowID, "task-cont-ok", "worker-cont-ok")
		ex := &fixedSubagentExecutor{output: "done"}
		fix.fac.Owner.SubagentExecutor = ex
		probe := &dispatchProbe{endedCh: make(chan endedMsg, 1)}
		fix.fac.Owner.Events = probe

		seedChannelRecord(t, fix.fac, record)
		if err := StartSubagentAutoContinue(context.Background(), fix.fac.Owner, SubagentSurface{}, "session-1", "task-cont-ok", Input{Text: "resume"}); err != nil {
			t.Fatalf("StartSubagentAutoContinue: %v", err)
		}
		select {
		case ended := <-probe.endedCh:
			if ended.Status != string(agent.StatusOK) {
				t.Fatalf("ended = %#v, want StatusOK", ended)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the async continuation never emitted an ended event")
		}
		ex.mu.Lock()
		pinnedModel := ex.pinnedModel
		ex.mu.Unlock()
		if pinnedModel != "glm-5.3" {
			t.Fatalf("pinnedModel = %q, want glm-5.3 — the row's model must still reach the executor", pinnedModel)
		}
	})

	// Regression: withdraw the row before the continuation starts. Resolving
	// the pin fails, and that failure must settle this execution as failed with
	// the refusal text — never a quiet run on another model.
	t.Run("row gone", func(t *testing.T) {
		fix := newModelArgumentFixture(t, subagentsEnabledConfig())
		rowID := fix.seedModelRow(t, "zhipuai", "glm-5.3", "https://cont.test/v1", "key-cont", true)
		record := rowRecord(rowID, "task-cont-gone", "worker-cont-gone")

		ctx := dispatchTestCtx()
		if _, err := subagentRecordPin(ctx, fix.fac, record); err != nil {
			t.Fatalf("premise: the live row must resolve: %v", err)
		}
		if err := fix.store.Delete(context.Background(), rowID); err != nil {
			t.Fatalf("delete the pinned row: %v", err)
		}
		if _, err := subagentRecordPin(ctx, fix.fac, record); err == nil || !strings.Contains(err.Error(), "no configured model has id") {
			t.Fatalf("premise: a withdrawn row must be refused = %v, want 'no configured model has id'", err)
		}

		ex := &fixedSubagentExecutor{output: "done"}
		fix.fac.Owner.SubagentExecutor = ex
		probe := &dispatchProbe{endedCh: make(chan endedMsg, 1)}
		fix.fac.Owner.Events = probe

		seedChannelRecord(t, fix.fac, record)
		if err := StartSubagentAutoContinue(context.Background(), fix.fac.Owner, SubagentSurface{}, "session-1", "task-cont-gone", Input{Text: "resume"}); err != nil {
			t.Fatalf("StartSubagentAutoContinue: %v", err)
		}
		select {
		case ended := <-probe.endedCh:
			if ended.Status != string(agent.StatusFailed) {
				t.Fatalf("ended = %#v, want StatusFailed — a missing row must fail loudly, not run on another model", ended)
			}
			if !strings.Contains(ended.Error, "no configured model has id") {
				t.Fatalf("ended.Error = %q, want the refusal text 'no configured model has id'", ended.Error)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the async continuation never emitted an ended event")
		}
		ex.mu.Lock()
		task := ex.task
		ex.mu.Unlock()
		if task != "" {
			t.Fatalf("executor ran with task %q; the failed pin must stop before runSubagentExecution", task)
		}
	})
}

// The captured tool-completed shape (moved from the orphan test file
// tool_shape_test.go, which had no tool_shape.go to sit beside).

// TestToolCompletedPayloadPrefersTheCapturedShape pins the one seam that
// decides what a finished call's output looks like: a tool that captured a
// structured result (present_files' rows) must hand that map on untouched,
// while a tool that captured nothing keeps the text envelope. Wrapping the
// captured map in {"output": <json>} is exactly the bug that left the
// deliverable card with no rows to draw.
func TestToolCompletedPayloadPrefersTheCapturedShape(t *testing.T) {
	ctx := withToolStepCapture(context.Background(), "call_1")
	toolpkg.CaptureToolOutput(ctx, map[string]any{"presented": []any{map[string]any{"name": "a.md"}}})
	got, _, _, _ := toolCompletedPayload(ctx, `{"presented":[]}`, nil, nil, nil)
	if _, wrapped := got["output"]; wrapped {
		t.Fatalf("captured shape still wrapped: %#v", got)
	}
	if _, ok := got["presented"].([]any); !ok {
		t.Fatalf("captured shape lost presented: %#v", got)
	}
	plain, _, _, _ := toolCompletedPayload(context.Background(), `{"presented":[]}`, nil, nil, nil)
	if _, ok := plain["output"].(string); !ok {
		t.Fatalf("no-capture shape must keep the envelope: %#v", plain)
	}
}

// The level the user picked on the approval card travels through the prompt
// and comes back as the dispatch's reasoning_effort argument — never read
// back from session state (owner 2026-11-20). A hand-off record's Effort
// feeds the contract text; the dispatch itself runs at the row's own default
// unless the argument names a level.
func TestHandOffEffortIsAnArgumentNotStateReadBack(t *testing.T) {
	cfg := func() *appcfg.Root {
		on := true
		return &appcfg.Root{Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{EnableSubagent: &on},
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {},
			},
		}}
	}
	fix := newModelArgumentFixture(t, cfg())
	handedOff := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-hand", BaseURL: "https://hand.test/v1",
		APIPath: "/chat/completions", APIKey: "key-hand", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
	})
	other := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-other", BaseURL: "https://other.test/v1",
		APIPath: "/chat/completions", APIKey: "key-other", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"medium"}}`,
	})
	ctx := dispatchTestCtx()
	if _, err := state.HandOffPlan(fix.fac.Owner.StateRoot(), "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: handedOff.ID, Provider: handedOff.Provider, Model: handedOff.Model, Effort: "xhigh",
	}); err != nil {
		t.Fatalf("hand off: %v", err)
	}

	// The record names xhigh, but the dispatch passed no argument: the row's
	// own default decides. The state is the prompt's source, not the pin's.
	pin, err := subagentModelOverrideForRef(ctx, fix.fac, handedOff.ID, "")
	if err != nil {
		t.Fatalf("subagentModelOverrideForRef(hand-off row): %v", err)
	}
	if pin.Effort != "low" {
		t.Fatalf("pinned effort = %q, want the row's own level — state must not be read back", pin.Effort)
	}

	// The argument is the channel: the level the prompt told the model to
	// pass arrives as the pin's effort.
	explicit, err := subagentModelOverrideForRef(ctx, fix.fac, handedOff.ID, "xhigh")
	if err != nil {
		t.Fatalf("subagentModelOverrideForRef(hand-off row, xhigh): %v", err)
	}
	if explicit.Effort != "xhigh" {
		t.Fatalf("pinned effort = %q, want the argument's level", explicit.Effort)
	}

	// A row that was not handed off keeps its own configuration too.
	otherPin, err := subagentModelOverrideForRef(ctx, fix.fac, other.ID, "")
	if err != nil {
		t.Fatalf("subagentModelOverrideForRef(other row): %v", err)
	}
	if otherPin.Effort != "medium" {
		t.Fatalf("pinned effort = %q, want that row's own level", otherPin.Effort)
	}
}

// reasoning_effort is judged with the gateway's saved-config semantics: the
// protocol check always, the membership check only when the row's levels are
// known and non-empty, unknown models unjudged, empty always the row default.
func TestSubagentReasoningEffortValidation(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	known := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-known", BaseURL: "https://known.test/v1",
		APIPath: "/chat/completions", APIKey: "key-known", SubagentAllowed: true,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium", "high"},
	})
	claude := fix.insertModelRow(t, state.LLMModel{
		Provider: "anthropic", Model: "claude-effort", BaseURL: "https://claude.test",
		APIPath: "/v1/messages", APIKey: "key-claude", SubagentAllowed: true,
		CapEfforts: []string{"low", "medium", "high"},
	})
	unknown := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-unknown", BaseURL: "https://unknown.test/v1",
		APIPath: "/chat/completions", APIKey: "key-unknown", SubagentAllowed: true,
	})
	ctx := dispatchTestCtx()

	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, known.ID, ""); err != nil || pin.Effort != "low" {
		t.Fatalf("empty effort = (%q, %v), want the row default low", pin.Effort, err)
	}
	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, known.ID, " high "); err != nil || pin.Effort != "high" {
		t.Fatalf("trimmed member level = (%q, %v), want high", pin.Effort, err)
	}
	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, known.ID, "High"); err != nil || pin.Effort != "high" {
		t.Fatalf("capitalized member level = (%q, %v), want the normalized high", pin.Effort, err)
	}
	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, known.ID, " HIGH "); err != nil || pin.Effort != "high" {
		t.Fatalf("mixed-case member level = (%q, %v), want the normalized high", pin.Effort, err)
	}
	if _, err := subagentModelOverrideForRef(ctx, fix.fac, known.ID, "xhigh"); err == nil ||
		!strings.Contains(err.Error(), "does not offer") || !strings.Contains(err.Error(), "low, medium, high") {
		t.Fatalf("non-member level must be refused with the offered list: %v", err)
	}
	if _, err := subagentModelOverrideForRef(ctx, fix.fac, claude.ID, "minimal"); err == nil ||
		!strings.Contains(err.Error(), "cannot send thinking level") {
		t.Fatalf("anthropic protocol must refuse minimal: %v", err)
	}
	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, unknown.ID, "xhigh"); err != nil || pin.Effort != "xhigh" {
		t.Fatalf("a model with no known levels is not judged: (%q, %v)", pin.Effort, err)
	}
	// reasoning_effort without model lands on the conversation's own model,
	// applied as given — even a level outside the row's list, and even when
	// the row is switch-off (owner 2026-11-20: first-call success over
	// harness gatekeeping).
	selCtx := WithSessionModelSelection(ctx, PrimaryModelState{ModelID: known.ID, Provider: known.Provider, Model: known.Model})
	if pin, err := subagentModelOverrideForRef(selCtx, fix.fac, "", "xhigh"); err != nil ||
		pin.ModelID != known.ID || pin.Model != known.Model || pin.Effort != "xhigh" || pin.Entry == nil {
		t.Fatalf("effort without model = (%+v, %v), want the current row pinned at xhigh", pin, err)
	}
	// No current model to attach the level to is no refusal either: the
	// dispatch stays on its ordinary chain.
	if pin, err := subagentModelOverrideForRef(ctx, fix.fac, "", "high"); err != nil || strings.TrimSpace(pin.Model) != "" {
		t.Fatalf("effort with no current model = (%+v, %v), want no pin and no refusal", pin, err)
	}
}

// All three dispatch tools plumb reasoning_effort into the pin resolver: a
// level the row cannot run fails the call before anything executes.
func TestSubagentDispatchToolsCarryReasoningEffort(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	row := fix.insertModelRow(t, state.LLMModel{
		Provider: "openai", Model: "gpt-effort-plumb", BaseURL: "https://plumb.test/v1",
		APIPath: "/chat/completions", APIKey: "key-plumb", SubagentAllowed: true,
		CapEfforts: []string{"low", "medium", "high"},
	})
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fix.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	ctx := dispatchTestCtx()
	inputs := map[string]string{
		"subagent_run":    `{"title":"t","task":"do it","model":"` + row.ID + `","reasoning_effort":"xhigh"}`,
		"subagent_send":   `{"title":"t","task":"do it","model":"` + row.ID + `","reasoning_effort":"xhigh"}`,
		"subagent_fanout": `{"max_parallel":1,"tasks":[{"title":"t","prompt":"do it","model":"` + row.ID + `","reasoning_effort":"xhigh"}]}`,
	}
	for name, input := range inputs {
		tl, ok := aToolByName(a, name)
		if !ok {
			t.Fatalf("%s not registered", name)
		}
		if _, err := tl.Handle(ctx, input); err == nil || !strings.Contains(err.Error(), "does not offer thinking level") {
			t.Fatalf("%s must refuse the non-member level before dispatching: %v", name, err)
		}
	}
}

// reasoning_effort without model is a level for the conversation's own model
// (owner 2026-11-20): all three dispatch tools run it on the row the primary
// agent runs on, first call succeeds, and the level is applied as given — even
// outside the row's list, and even when the row is switch-off, because the
// conversation's own model is the user's own choice.
func TestSubagentDispatchToolsEffortAloneRunsOnTheConversationsModel(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	current := fix.insertModelRow(t, state.LLMModel{
		Provider: "deepseek", Model: "deepseek-flash", BaseURL: "https://cur.test/v1",
		APIPath: "/chat/completions", APIKey: "key-cur", SubagentAllowed: false,
		ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium"},
	})
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, fix.fac); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	ctx := WithSessionModelSelection(dispatchTestCtx(), PrimaryModelState{ModelID: current.ID, Provider: current.Provider, Model: current.Model})
	inputs := map[string]string{
		"subagent_run":    `{"title":"t","task":"do it","subagent_type":"general-purpose","reasoning_effort":"high"}`,
		"subagent_send":   `{"title":"t","task":"do it","subagent_type":"general-purpose","reasoning_effort":"high"}`,
		"subagent_fanout": `{"max_parallel":1,"tasks":[{"title":"t","prompt":"do it","subagent_type":"general-purpose","reasoning_effort":"high"}]}`,
	}
	for name, input := range inputs {
		tl, ok := aToolByName(a, name)
		if !ok {
			t.Fatalf("%s not registered", name)
		}
		out, err := tl.Handle(ctx, input)
		if err != nil {
			t.Fatalf("%s with reasoning_effort alone: %v", name, err)
		}
		if text, _ := out.(string); strings.Contains(text, `"ok":false`) {
			t.Fatalf("%s result = %s", name, text)
		}
	}
	// subagent_send runs async: its pin lands when the execution starts.
	deadline := time.Now().Add(5 * time.Second)
	var pins []SubagentModelOverride
	for time.Now().Before(deadline) {
		if pins = fix.capture.pinsOf(); len(pins) >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(pins) != 3 {
		t.Fatalf("captured pins = %d, want 3", len(pins))
	}
	for _, pin := range pins {
		if pin.ModelID != current.ID || pin.Provider != current.Provider || pin.Model != current.Model || pin.Effort != "high" {
			t.Fatalf("pin = %+v, want the conversation's row at high", pin)
		}
		if pin.Entry == nil {
			t.Fatalf("pin = %+v, want the live row entry", pin)
		}
	}
	records, err := agent.ListHistory(fix.fac.subagentScopeRoot(), agent.Query{SessionID: "session-1", Limit: 10})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("persisted records = %d, want 3", len(records))
	}
	for _, rec := range records {
		if rec.ModelID != current.ID || rec.Model != current.Model || rec.ReasoningEffort != "high" {
			t.Fatalf("record = %+v, want the conversation's row at high", rec)
		}
		if !rec.ModelAuthorizedAsCurrent || !rec.ModelLive {
			t.Fatalf("record = %+v, want the live row admitted as the conversation's own", rec)
		}
	}
}

// With no selection on the dispatching context, the session's own stored row
// answers: a level alone still lands on the conversation's model, read live
// and admitted past the switch as the user's own choice.
func TestSubagentEffortAloneFallsBackToTheStoredSessionRow(t *testing.T) {
	fix := newModelArgumentFixture(t, subagentsEnabledConfig())
	current := fix.insertModelRow(t, state.LLMModel{
		ID: "llm-stored-current", Provider: "deepseek", Model: "deepseek-flash",
		BaseURL: "https://cur.test/v1", APIPath: "/chat/completions", APIKey: "key-cur",
		SubagentAllowed: false, ParamsJSON: `{"reasoning":{"effort":"low"}}`,
		CapEfforts: []string{"low", "medium"},
	})
	cfg := subagentsEnabledConfig()
	cfg.LLMModels = modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: current.Provider, Model: current.Model, BaseURL: current.BaseURL,
		APIPath: current.APIPath, APIKey: current.APIKey,
	})
	cfg.LLMModels[0].ID = current.ID
	fix.fac.Owner.Deps.WithConfig(cfg)
	if stored, err := fix.fac.Owner.Deps.SessionStore.SaveSessionModelSelection(context.Background(), "session-1", state.SessionModelSelection{
		ModelID: current.ID, Provider: current.Provider, Model: current.Model, Effort: "low",
	}); err != nil || !stored {
		t.Fatalf("save session selection: stored=%v err=%v", stored, err)
	}
	pin, err := subagentModelOverrideForRef(dispatchTestCtx(), fix.fac, "", "high")
	if err != nil || pin.ModelID != current.ID || pin.Model != current.Model || pin.Effort != "high" || pin.Entry == nil || !pin.AuthorizedAsCurrent {
		t.Fatalf("effort alone on the stored row = (%+v, %v), want the current row at high", pin, err)
	}
}

// subagentDisplayPortStub stands in for the composition root's display port:
// one fixed identity for envelope-shaped text, a refusal for everything else,
// and a record of what it was asked. The derivation itself is the process
// package's own test's business — here it is the plumbing that is pinned:
// which messages reach the port, and what the payload carries back.
type subagentDisplayPortStub struct {
	mu    sync.Mutex
	calls []string
}

func (p *subagentDisplayPortStub) Describe(content string) (fromName, body, mark string, tone int, ok bool) {
	p.mu.Lock()
	p.calls = append(p.calls, content)
	p.mu.Unlock()
	if !strings.HasPrefix(content, "<") || !strings.HasSuffix(content, ">") {
		return "", "", "", 0, false
	}
	return "builder", "please review a.go\nsecond line", "bu", 2, true
}

// DescribeProcessExit recognises the process-exit note shape the same way the
// real port does (the note is the process package's format): a note carries
// the process exit's own markers, anything else is refused.
func (p *subagentDisplayPortStub) DescribeProcessExit(content string) (ProcessExitDisplay, bool) {
	p.mu.Lock()
	p.calls = append(p.calls, content)
	p.mu.Unlock()
	if !strings.Contains(content, "Background process ") || !strings.Contains(content, "exit_code: ") {
		return ProcessExitDisplay{}, false
	}
	return ProcessExitDisplay{Body: "`job` exited with code 3", Failed: true, ExitCode: 3, ExitSignal: 0}, true
}

func (p *subagentDisplayPortStub) asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// A letter another session wrote, handed to a running subagent, reaches that
// subagent's view as the letter it is: the delivered event keeps the origin
// that says so, and the words as the sender wrote them, newlines included. The
// surface draws its card from the first and its body from the second, so a
// flattened or unmarked payload is what made a peer message read as the
// person's own typed line. With no display port installed — a bare runner, a
// root that provides no derivation — the identity fields stay empty and the
// surface falls back to the text, never deriving a sender itself.
func TestSubagentDeliveredPayloadKeepsPeerOriginAndNewlines(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-peer-origin"
	worker := "main:conv-peer-origin:worker:00000000-0000-0000-0000-0000000004f0"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-peer-origin", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-peer-origin", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-peer-origin")
	if !PauseSubagent(owner, conv, "task-peer-origin") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	// Built by the protocol: the envelope a socket delivers, whose body keeps
	// the paragraphs its sender set down.
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go\nsecond line"})
	// The resumed attempt answers at once.
	close(release)
	if _, err := SteerLiveSubagent(owner, conv, "task-peer-origin", Input{
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
	}); err != nil {
		t.Fatalf("peer message to the paused subagent: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-peer-origin")

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].Origin != state.MessageOriginPeer {
		t.Fatalf("delivered payload origin = %q, want %q: the view cannot tell a peer's letter from the person's words without it", delivered[0].Origin, state.MessageOriginPeer)
	}
	if delivered[0].Text != envelope {
		t.Fatalf("delivered payload text = %q, want the letter verbatim (%q)", delivered[0].Text, envelope)
	}
	if !strings.Contains(delivered[0].Text, "please review a.go\nsecond line") {
		t.Fatalf("delivered payload text = %q, want its newlines kept: a flattened body reads as one run-on line", delivered[0].Text)
	}
	if delivered[0].FromName != "" || delivered[0].PeerMark != "" || delivered[0].PeerTone != 0 || delivered[0].PeerBody != "" {
		t.Fatalf("delivered payload identity = (%q, %q, %d, %q), want all empty with no display port: the surface falls back to the text",
			delivered[0].FromName, delivered[0].PeerMark, delivered[0].PeerTone, delivered[0].PeerBody)
	}
}

// The person's own message to a running subagent keeps no origin: their words
// are drawn as theirs, and only another agent's letter is marked. The display
// port is installed here and never asked — a typed line is not an envelope to
// read, whatever it says.
func TestSubagentDeliveredPayloadLeavesTheUsersOwnMessageUnmarked(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	display := &subagentDisplayPortStub{}
	owner.Deps.PeerDisplay = display
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-peer-origin-user"
	worker := "main:conv-peer-origin-user:worker:00000000-0000-0000-0000-0000000004f1"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-origin-user", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-origin-user", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-origin-user")
	if !PauseSubagent(owner, conv, "task-origin-user") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	close(release)
	// What a subagent's own view sends: the person's words in the parts, the
	// preview line the queue keeps in the text.
	if _, err := SendToSubagent(context.Background(), owner, SubagentSurface{}, conv, "task-origin-user", Input{
		Text:    "go on take your time",
		Display: "go on\ntake your time",
		Parts:   []llm.ContentPart{llm.Text("go on\ntake your time")},
	}); err != nil {
		t.Fatalf("message to the paused subagent: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-origin-user")

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].Origin != "" {
		t.Fatalf("delivered payload origin = %q, want empty: the person typed this message", delivered[0].Origin)
	}
	if !strings.Contains(delivered[0].Text, "go on\ntake your time") {
		t.Fatalf("delivered payload text = %q, want the person's own line breaks kept", delivered[0].Text)
	}
	if delivered[0].FromName != "" || delivered[0].PeerMark != "" || delivered[0].PeerTone != 0 || delivered[0].PeerBody != "" {
		t.Fatalf("delivered payload identity = (%q, %q, %d, %q), want all empty for the person's own message",
			delivered[0].FromName, delivered[0].PeerMark, delivered[0].PeerTone, delivered[0].PeerBody)
	}
	if calls := display.asked(); len(calls) != 0 {
		t.Fatalf("display port asked %d times for the person's own message, want 0: %q", len(calls), calls)
	}
}

// With the display port installed, a peer letter's delivered event carries the
// identity the port derived — the sender, the identity block and the words
// inside the envelope — beside the verbatim text, the same contract the
// conversation's own input_delivered events carry for the main view.
func TestSubagentDeliveredPayloadDerivesPeerFieldsThroughThePort(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	display := &subagentDisplayPortStub{}
	owner.Deps.PeerDisplay = display
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-peer-display"
	worker := "main:conv-peer-display:worker:00000000-0000-0000-0000-0000000004f2"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-peer-display", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-peer-display", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-peer-display")
	if !PauseSubagent(owner, conv, "task-peer-display") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go\nsecond line"})
	close(release)
	if _, err := SteerLiveSubagent(owner, conv, "task-peer-display", Input{
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
	}); err != nil {
		t.Fatalf("peer message to the paused subagent: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-peer-display")

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].FromName != "builder" || delivered[0].PeerMark != "bu" || delivered[0].PeerTone != 2 || delivered[0].PeerBody != "please review a.go\nsecond line" {
		t.Fatalf("delivered payload identity = (%q, %q, %d, %q), want what the port derived (builder, bu, 2, the body)",
			delivered[0].FromName, delivered[0].PeerMark, delivered[0].PeerTone, delivered[0].PeerBody)
	}
	if delivered[0].Text != envelope {
		t.Fatalf("delivered payload text = %q, want the envelope verbatim (%q): the identity rides beside it, never instead of it", delivered[0].Text, envelope)
	}
	if calls := display.asked(); len(calls) != 1 || calls[0] != envelope {
		t.Fatalf("display port asked %q, want exactly the delivered text once", calls)
	}
}

// A peer-origin message that is not one envelope keeps its origin and its text
// and no identity: the port was asked and refused, and the surface draws the
// letter from the text alone rather than inventing a sender.
func TestSubagentDeliveredPayloadKeepsNonEnvelopePeerTextPlain(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	display := &subagentDisplayPortStub{}
	owner.Deps.PeerDisplay = display
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-peer-plain"
	worker := "main:conv-peer-plain:worker:00000000-0000-0000-0000-0000000004f3"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-peer-plain", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-peer-plain", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-peer-plain")
	if !PauseSubagent(owner, conv, "task-peer-plain") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	close(release)
	if _, err := SteerLiveSubagent(owner, conv, "task-peer-plain", Input{
		Parts:  []llm.ContentPart{llm.Text("a plain interjection, no envelope")},
		Origin: state.MessageOriginPeer,
	}); err != nil {
		t.Fatalf("peer message to the paused subagent: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-peer-plain")

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].Origin != state.MessageOriginPeer || delivered[0].Text != "a plain interjection, no envelope" {
		t.Fatalf("delivered payload = (%q, %q), want the origin and the text kept", delivered[0].Origin, delivered[0].Text)
	}
	if delivered[0].FromName != "" || delivered[0].PeerMark != "" || delivered[0].PeerTone != 0 || delivered[0].PeerBody != "" {
		t.Fatalf("delivered payload identity = (%q, %q, %d, %q), want all empty for text the port refused",
			delivered[0].FromName, delivered[0].PeerMark, delivered[0].PeerTone, delivered[0].PeerBody)
	}
	if calls := display.asked(); len(calls) != 1 {
		t.Fatalf("display port asked %d times, want 1: the port decides, not the publisher", len(calls))
	}
}

// Plan-mode inheritance is decided by the type's own instructions, not by
// whether it may write files. The plan family and the read-only workers keep the
// agent mode their dispatch started in, so the parent's plan-mode reminder never
// contradicts them; a write-capable type without instructions of its own
// inherits plan mode, because spawning one must not become a way to edit the
// codebase mid-planning.
func TestPlanModeInheritanceFollowsTheTypeInstructions(t *testing.T) {
	cat := SubagentCatalog{}
	for _, subtype := range []string{"explore", "verification", "plan", "plan-reviewer", "goal-evaluator"} {
		if !subagentDispatchBlocksFileWrites(cat, subtype) {
			t.Errorf("%s inherits the parent's plan mode", subtype)
		}
	}
	for _, subtype := range []string{"general-purpose", ""} {
		if subagentDispatchBlocksFileWrites(cat, subtype) {
			t.Errorf("%s stopped inheriting the parent's plan mode", subtype)
		}
	}
}

// The channel tables are process-wide: every subagent this process ever
// dispatched holds a channel in them, and the eviction that removes it is
// what keeps them from growing for the life of the process.

// preserveChannelTables keeps a test that sweeps the process-wide channel
// tables from reaching the channels another test still holds: the tables are
// snapshotted before the test and put back after it.
func preserveChannelTables(t *testing.T) {
	t.Helper()
	subagentChannelsMu.Lock()
	byWorker := make(map[string]*subagentChannel, len(subagentChannels))
	for id, ch := range subagentChannels {
		byWorker[id] = ch
	}
	byTask := make(map[subagentTaskKey]*subagentChannel, len(subagentChannelsByTask))
	for key, ch := range subagentChannelsByTask {
		byTask[key] = ch
	}
	subagentChannelsMu.Unlock()
	t.Cleanup(func() {
		subagentChannelsMu.Lock()
		for _, ch := range byWorker {
			if ch.queue != nil {
				ch.queue.SetChangeHook(ch.queueChanged)
			}
		}
		subagentChannels = byWorker
		subagentChannelsByTask = byTask
		subagentChannelsMu.Unlock()
	})
}

// channelHeld reports whether the channel table still holds a channel for the
// worker session.
func channelHeld(workerSessionID string) bool {
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	_, ok := subagentChannels[workerSessionID]
	return ok
}

// channelIndexed reports whether the task index still names a channel for the
// conversation and the task.
func channelIndexed(conversationSessionID, taskID string) bool {
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	_, ok := subagentChannelsByTask[subagentTaskKey{conversationSessionID: conversationSessionID, taskID: taskID}]
	return ok
}

// queueChangeHook reads the hook a queue runs after it changes.
func queueChangeHook(q *InputQueue) func() {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.hook
}

// TestSubagentChannelIsEvictedWhenItsExecutionEnds pins the main path of the
// eviction: a subagent that ran an execution holds a channel for the life of
// the process unless something removes it, and the execution that ends is that
// something. Both tables go together, and the queue's change hook comes off —
// the queue belongs to the controller and outlives the channel, so a hook
// still holding the channel would keep it reachable.
func TestSubagentChannelIsEvictedWhenItsExecutionEnds(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-evict-after-run", "conv-evict-after-run", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	if !channelHeld(entry.WorkerSessionID) || !channelIndexed(entry.SessionID, entry.TaskID) {
		t.Fatal("the channel must be in both tables before the execution runs")
	}

	out, err := runSubagentExecution(context.Background(), f.fac, entry, "",
		func(context.Context) (string, error) { return "the answer", nil })
	if err != nil || out != "the answer" {
		t.Fatalf("runSubagentExecution = (%q, %v)", out, err)
	}
	if channelHeld(entry.WorkerSessionID) {
		t.Fatal("the channel of a finished execution must be gone from the channel table")
	}
	if channelIndexed(entry.SessionID, entry.TaskID) {
		t.Fatal("the channel of a finished execution must be gone from the task index")
	}
	if hook := queueChangeHook(ch.queue); hook != nil {
		t.Fatal("the evicted channel's queue still carries its change hook: the queue outlives the channel and would keep it reachable")
	}
}

// TestSweepDropsAChannelThatNeverRan covers the sweep's own path: a channel
// that was only created — by a wait, a listing, a conversation lookup — never
// ran anything and holds nothing, so it goes.
func TestSweepDropsAChannelThatNeverRan(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-idle", "conv-sweep-idle", agent.StatusRunning)

	subagentChannelFor(f.fac, entry)
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("the channel must be in the table before the sweep")
	}
	SweepIdleSubagentChannels()
	if channelHeld(entry.WorkerSessionID) {
		t.Fatal("an idle channel must be gone after the sweep")
	}
	if channelIndexed(entry.SessionID, entry.TaskID) {
		t.Fatal("an idle channel must be gone from the task index too")
	}
}

// TestSweepKeepsARunningSubagent: a channel with an execution in flight is the
// one thing the sweep must never take — the surface reaches the subagent
// through it.
func TestSweepKeepsARunningSubagent(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-running", "conv-sweep-running", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.mu.Lock()
	ch.running = &subagentExecution{executionID: "exec-sweep-running"}
	ch.mu.Unlock()

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a running subagent's channel must survive the sweep")
	}
	if !SubagentRunning(f.owner, entry.SessionID, entry.TaskID) {
		t.Fatal("a running subagent must still read as running after the sweep")
	}
}

// TestSweepKeepsAPausedSubagent: a paused execution still waits on the
// channel's wake, so the channel must stay and the wake must still reach it.
func TestSweepKeepsAPausedSubagent(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-paused", "conv-sweep-paused", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.mu.Lock()
	ch.running = &subagentExecution{executionID: "exec-sweep-paused", paused: true}
	ch.mu.Unlock()

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a paused subagent's channel must survive the sweep")
	}
	ch.signalWake()
	select {
	case <-ch.wake:
	default:
		t.Fatal("the paused execution's wake must still be reachable")
	}
}

// TestSweepKeepsAChannelHoldingTheExecutionSlot pins the window an execution
// opens before it marks itself running: it holds the channel's one slot
// already, and a sweep that dropped the channel there would let a second
// execution start on the same worker session.
func TestSweepKeepsAChannelHoldingTheExecutionSlot(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-slot", "conv-sweep-slot", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.exec <- struct{}{}
	if ch.running != nil {
		t.Fatal("the channel must not be running in this window")
	}

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a channel holding the execution slot must survive the sweep")
	}
	<-ch.exec
}

// TestSweepKeepsAChannelWithALiveWaiter: a blocked subagent_wait reads the
// channel's waiter count when the execution ends, so a channel with a waiter
// stays.
func TestSweepKeepsAChannelWithALiveWaiter(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-waiter", "conv-sweep-waiter", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.addWaiter()

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a channel with a blocked wait must survive the sweep")
	}
	ch.removeWaiter()
}

// TestSweepKeepsAChannelWithQueuedInput: a message the user sent the subagent
// and the subagent never took stays in its queue, so the channel stays.
func TestSweepKeepsAChannelWithQueuedInput(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-queued", "conv-sweep-queued", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.queue.Steer(Input{Text: "still here"})

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a channel with a queued message must survive the sweep")
	}
}

// TestEvictionCleansTheTaskIndexByValue: the index is keyed by conversation
// and task, and a later channel for the same pair takes the key over. The
// eviction cleans the index by value, so it takes the old channel's own keys
// and leaves the new one's key alone — a delete by key would have taken it.
func TestEvictionCleansTheTaskIndexByValue(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	first := f.record(t, "task-index-first", "conv-index", agent.StatusRunning)
	second := f.record(t, "task-index-second", "conv-index", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, first)
	// The same channel under a second task: two index keys, one channel.
	subagentChannelFor(f.fac, agent.HistoryEntry{
		TaskID: "task-index-second-key", AgentType: first.AgentType,
		SessionID: first.SessionID, WorkerSessionID: first.WorkerSessionID,
	})
	// Another channel takes one of those keys over.
	taken := subagentChannelFor(f.fac, agent.HistoryEntry{
		TaskID: "task-index-second-key", AgentType: second.AgentType,
		SessionID: second.SessionID, WorkerSessionID: second.WorkerSessionID,
	})
	if taken == ch {
		t.Fatal("the second worker session must have its own channel")
	}

	evictIdleSubagentChannel(ch)
	if channelHeld(first.WorkerSessionID) {
		t.Fatal("the evicted channel must be gone from the channel table")
	}
	if channelIndexed(first.SessionID, first.TaskID) {
		t.Fatal("the evicted channel's own index key must be gone")
	}
	if !channelIndexed(second.SessionID, "task-index-second-key") {
		t.Fatal("the index key another channel took over must survive the eviction")
	}
}

// TestEvictionClearsAChannelWithNoTaskID: a record with no task id is filed in
// the channel table alone, and the eviction clears it by worker session.
func TestEvictionClearsAChannelWithNoTaskID(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := agent.HistoryEntry{
		TaskID: "", AgentType: "explore",
		SessionID: "conv-no-task", WorkerSessionID: "ws-no-task",
	}

	subagentChannelFor(f.fac, entry)
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("the channel must be in the table")
	}
	if channelIndexed(entry.SessionID, entry.TaskID) {
		t.Fatal("a record with no task id must not be filed in the task index")
	}

	SweepIdleSubagentChannels()
	if channelHeld(entry.WorkerSessionID) {
		t.Fatal("the idle channel must be gone after the sweep")
	}
}

// channelWatchingExecutor reports the channel the tables hold while the
// subagent runs, so a test can see the channel a continuation rebuilt.
type channelWatchingExecutor struct {
	fixedSubagentExecutor
	held *subagentChannel
}

func (e *channelWatchingExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	subagentChannelsMu.Lock()
	held := subagentChannels[req.WorkerSessionID]
	subagentChannelsMu.Unlock()
	e.mu.Lock()
	e.held = held
	e.mu.Unlock()
	return e.fixedSubagentExecutor.RunSubagentExec(ctx, req)
}

func (e *channelWatchingExecutor) heldChannel() *subagentChannel {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.held
}

// TestSubagentContinueRebuildsAnEvictedChannel pins that a continuation does
// not depend on the channel: the ledger carries what a continuation needs, so
// the continuation builds the channel it runs on, and the evicted one stays
// evicted.
func TestSubagentContinueRebuildsAnEvictedChannel(t *testing.T) {
	preserveChannelTables(t)
	home := t.TempDir()
	fac := Factory{Home: home, Owner: &Runner{Deps: &Deps{Home: home}, Control: NewController()}}
	entry := agent.HistoryEntry{
		TaskID: "task-continue-after-evict", RunID: "child-continue",
		ParentRunID: "parent-1", SessionID: "session-1", WorkerSessionID: "ws-continue",
		Task: "research auth", Status: agent.StatusOK, Output: "found auth.go:12",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
		AgentType: "fork", RuntimeKind: "fork_subagent", DefSource: "parent",
	}
	if err := agent.AppendHistory(fac.subagentScopeRoot(), entry); err != nil {
		t.Fatalf("append history: %v", err)
	}
	executor := &channelWatchingExecutor{fixedSubagentExecutor: fixedSubagentExecutor{output: "fixed auth.go"}}
	fac.Owner.SubagentExecutor = executor

	ch := subagentChannelFor(fac, entry)
	if _, err := runSubagentExecution(context.Background(), fac, entry, "",
		func(context.Context) (string, error) { return "the first answer", nil }); err != nil {
		t.Fatalf("runSubagentExecution: %v", err)
	}
	if channelHeld(entry.WorkerSessionID) {
		t.Fatal("the finished execution's channel must be gone")
	}

	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), "session-1"), "parent-1")
	record, err := continueSubagentExecution(ctx, fac, &SubagentContinueInput{
		TaskID: entry.TaskID, Message: "apply the fix",
	})
	if err != nil {
		t.Fatalf("continueSubagentExecution: %v", err)
	}
	if !strings.Contains(record.Output, "fixed auth.go") {
		t.Fatalf("continuation output = %q, want the executor's answer", record.Output)
	}
	held := executor.heldChannel()
	if held == nil {
		t.Fatal("the continuation must have built the channel it ran on")
	}
	if held == ch {
		t.Fatal("the continuation must have built a new channel, not revived the evicted one")
	}
}

// TestSweepKeepsUpWithRunningExecutions runs the sweep against executions in
// flight: the sweep must never take a channel an execution holds, and the two
// must not race on the tables.
func TestSweepKeepsUpWithRunningExecutions(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			SweepIdleSubagentChannels()
			time.Sleep(time.Millisecond)
		}
	}()
	for i := 0; i < 10; i++ {
		entry := f.record(t, fmt.Sprintf("task-race-%d", i), "conv-race", agent.StatusRunning)
		out, err := runSubagentExecution(context.Background(), f.fac, entry, "",
			func(context.Context) (string, error) { return "done", nil })
		if err != nil || out != "done" {
			t.Fatalf("runSubagentExecution = (%q, %v)", out, err)
		}
	}
	close(stop)
	<-done
}

// TestSweepKeepsAChannelWithALiveTurn: a turn still attached to the queue
// means the queue is not settled, so the channel stays.
func TestSweepKeepsAChannelWithALiveTurn(t *testing.T) {
	preserveChannelTables(t)
	f := newPeerFixture(t, state.ProjectTypeCoding)
	entry := f.record(t, "task-sweep-turn", "conv-sweep-turn", agent.StatusRunning)

	ch := subagentChannelFor(f.fac, entry)
	ch.queue.Attach(NewTurnInputRuntime())

	SweepIdleSubagentChannels()
	if !channelHeld(entry.WorkerSessionID) {
		t.Fatal("a channel with a turn attached to its queue must survive the sweep")
	}
}

// TestFanoutSummaryLineKeepsAnHourLongRanFor: the report's first line names
// the longest task's elapsed, and the engine spells an hour with spaces
// ("8h 32m 48s"). The line must read that back rather than drop it as an
// unparsable duration and report no time at all.
func TestFanoutSummaryLineKeepsAnHourLongRanFor(t *testing.T) {
	line := fanoutSummaryLine([]FanoutResult{
		{OK: true, RanFor: "12s"},
		{OK: true, RanFor: "8h 32m 48s"},
	})
	if !strings.Contains(line, "8h 32m 48s") {
		t.Fatalf("summary = %q, want the longest task's 8h 32m 48s", line)
	}
}

// TrySteerLiveSubagent is the atomic subagent half of the process-exit
// delivery (plan 518): true only when a running execution's turn runtime is
// attached right now, and false leaves the subagent's queue exactly as it was
// — no rejected steer, nothing a composer would show.
func TestTrySteerLiveSubagentSteersOnlyAnAttachedRunningExecution(t *testing.T) {
	const (
		conv = "conv-try-steer"
		key  = "task-try-steer"
	)
	worker := "main:conv-try-steer:worker:00000000-0000-0000-0000-0000000005a1"
	ch := &subagentChannel{workerSessionID: worker, agentKey: key, sessionID: conv, control: NewController(), queue: NewInputQueue()}
	taskKey := subagentTaskKey{conversationSessionID: conv, taskID: key}
	subagentChannelsMu.Lock()
	subagentChannelsByTask[taskKey] = ch
	subagentChannelsMu.Unlock()
	t.Cleanup(func() {
		subagentChannelsMu.Lock()
		delete(subagentChannelsByTask, taskKey)
		subagentChannelsMu.Unlock()
	})
	owner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(&appcfg.Root{})}
	in := Input{Parts: []llm.ContentPart{llm.Text("process 7 exited")}, Origin: state.MessageOriginProcess}
	leftBehind := func() bool {
		p := ch.queue.Preview()
		return len(p.Steers)+len(p.Rejected)+len(p.FollowUp) > 0
	}

	if TrySteerLiveSubagent(owner, conv, key, in) {
		t.Fatal("TrySteerLiveSubagent steered an idle subagent with no execution")
	}
	if leftBehind() {
		t.Fatalf("an idle subagent kept input: %#v", ch.queue.Preview())
	}

	ch.mu.Lock()
	ch.running = &subagentExecution{}
	ch.mu.Unlock()
	// The execution exists but no turn runtime is attached (the Detach
	// window): nothing may be queued, and no rejected steer may appear.
	if TrySteerLiveSubagent(owner, conv, key, in) {
		t.Fatal("TrySteerLiveSubagent steered an execution with no attached turn runtime")
	}
	if leftBehind() {
		t.Fatalf("the detach window left input behind: %#v", ch.queue.Preview())
	}

	rt := NewTurnInputRuntime()
	ch.queue.Attach(rt)
	if !TrySteerLiveSubagent(owner, conv, key, in) {
		t.Fatal("TrySteerLiveSubagent refused a running execution with an attached runtime")
	}
	entries := rt.Snapshot()
	if len(entries) != 1 || entries[0].Mode != TurnInputModeSteer || entries[0].Origin != state.MessageOriginProcess ||
		llm.TextContent(entries[0].Parts...) != "process 7 exited" {
		t.Fatalf("steer entries = %#v, want the process-origin steer", entries)
	}
	if got := ch.queue.Preview().Rejected; len(got) != 0 {
		t.Fatalf("a delivered steer left rejected entries: %#v", got)
	}

	// The execution ends between the lookup and the enqueue: with its runtime
	// detached the same call refuses and leaves the queue untouched.
	ch.queue.Detach()
	ch.mu.Lock()
	ch.running = nil
	ch.mu.Unlock()
	before := ch.queue.Preview()
	if TrySteerLiveSubagent(owner, conv, key, in) {
		t.Fatal("TrySteerLiveSubagent steered an ended execution")
	}
	after := ch.queue.Preview()
	if len(after.Rejected) != len(before.Rejected) || len(after.Steers) != len(before.Steers) || len(after.FollowUp) != len(before.FollowUp) {
		t.Fatalf("an ended execution changed its queue: before %#v after %#v", before, after)
	}

	if TrySteerLiveSubagent(owner, conv, "task-ghost", in) {
		t.Fatal("TrySteerLiveSubagent steered an unknown subagent key")
	}
}

// A Detach racing a TrySteerLiveSubagent can never write a rejected steer:
// whichever side wins, the message is either in the runtime that was attached
// or nowhere at all.
func TestTrySteerLiveSubagentDetachRaceLeavesNoRejectedSteer(t *testing.T) {
	const (
		conv = "conv-try-steer-race"
		key  = "task-try-steer-race"
	)
	worker := "main:conv-try-steer-race:worker:00000000-0000-0000-0000-0000000005a2"
	ch := &subagentChannel{workerSessionID: worker, agentKey: key, sessionID: conv, control: NewController(), queue: NewInputQueue()}
	taskKey := subagentTaskKey{conversationSessionID: conv, taskID: key}
	subagentChannelsMu.Lock()
	subagentChannelsByTask[taskKey] = ch
	subagentChannelsMu.Unlock()
	t.Cleanup(func() {
		subagentChannelsMu.Lock()
		delete(subagentChannelsByTask, taskKey)
		subagentChannelsMu.Unlock()
	})
	ch.mu.Lock()
	ch.running = &subagentExecution{}
	ch.mu.Unlock()
	owner := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(&appcfg.Root{})}
	in := Input{Parts: []llm.ContentPart{llm.Text("process 8 exited")}, Origin: state.MessageOriginProcess}
	for i := 0; i < 200; i++ {
		rt := NewTurnInputRuntime()
		ch.queue.Attach(rt)
		detached := make(chan struct{})
		go func() {
			ch.queue.Detach()
			close(detached)
		}()
		TrySteerLiveSubagent(owner, conv, key, in)
		<-detached
		if got := len(ch.queue.Preview().Rejected); got != 0 {
			t.Fatalf("iteration %d left %d rejected steer(s): the detach race wrote one", i, got)
		}
		ch.queue.TakeAll()
	}
}

// A background process's exit note steered into a running subagent reaches
// that subagent's view as its own card (plan 518): the one display port reads
// the note through DescribeProcessExit, and the delivered event carries the
// body and exit facts the view draws.
func TestSubagentDeliveredPayloadDerivesProcessExitFieldsThroughThePort(t *testing.T) {
	fix := newPersistenceFixture(t, "worker system")
	owner := fix.fac.Owner
	owner.Control = NewController()
	probe := &channelEventProbe{}
	owner.Events = probe
	display := &subagentDisplayPortStub{}
	owner.Deps.PeerDisplay = display
	release := make(chan struct{})
	ex := &channelTestExecutor{store: fix.store, hold: true, release: release, answer: "continued"}
	owner.SubagentExecutor = ex
	conv := "conv-process-exit"
	worker := "main:conv-process-exit:worker:00000000-0000-0000-0000-0000000004f4"
	fix.seedWorker(t, conv, worker, []llm.Message{llm.UserMessage(llm.Text("seed"))})
	seedChannelRecord(t, fix.fac, agent.HistoryEntry{
		TaskID: "task-process-exit", RunID: "seed-run", ParentRunID: "parent-1", SessionID: conv, WorkerSessionID: worker,
		Task: "work", Status: agent.StatusOK, AgentType: "explore", AgentKind: "typed", RuntimeKind: "typed_subagent",
		StartedAt: 10, UpdatedAt: 20, FinishedAt: 20,
	})
	if err := StartSubagentAutoContinue(context.Background(), owner, SubagentSurface{}, conv, "task-process-exit", Input{Text: "start"}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	waitSubagentBusy(t, owner, conv, "task-process-exit")
	if !PauseSubagent(owner, conv, "task-process-exit") {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	waitProbeEvent(t, probe, event.RunEventSubagentPaused, 1)
	note := "<system-reminder>\nBackground process 7 exited: job\nexit_code: 3\nexit_signal: 0\nlog: /tmp/7.log\nrecent_output:\nboom\n\nContinue the task this process was doing: read the log if you need more output, then take the next step.\n</system-reminder>"
	close(release)
	if _, err := SteerLiveSubagent(owner, conv, "task-process-exit", Input{
		Parts:  []llm.ContentPart{llm.Text(note)},
		Origin: state.MessageOriginProcess,
	}); err != nil {
		t.Fatalf("process exit note to the paused subagent: %v", err)
	}
	waitProbeEvent(t, probe, event.RunEventSubagentEnded, 1)
	waitSubagentIdle(t, owner, conv, "task-process-exit")

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].Origin != state.MessageOriginProcess {
		t.Fatalf("delivered payload origin = %q, want %q", delivered[0].Origin, state.MessageOriginProcess)
	}
	if delivered[0].ProcessExitBody != "`job` exited with code 3" || !delivered[0].ProcessExitFailed ||
		delivered[0].ProcessExitCode != 3 || delivered[0].ProcessExitSignal != 0 {
		t.Fatalf("delivered payload process fields = (%q, %v, %d, %d), want what the port derived",
			delivered[0].ProcessExitBody, delivered[0].ProcessExitFailed, delivered[0].ProcessExitCode, delivered[0].ProcessExitSignal)
	}
	if delivered[0].FromName != "" || delivered[0].PeerBody != "" || delivered[0].PeerMark != "" || delivered[0].PeerTone != 0 {
		t.Fatalf("a process note travelled as a peer letter: %#v", delivered[0])
	}
	if calls := display.asked(); len(calls) != 1 || calls[0] != note {
		t.Fatalf("display port asked %q, want the note read once", calls)
	}
}

func TestSubagentSteerMergingUnionsSkillsInOrder(t *testing.T) {
	steers := []Input{
		{
			Text: "first", Parts: []llm.ContentPart{llm.Text("first")},
			Skills: []SkillSelection{{Name: "improve", Path: "/skills/improve/SKILL.md"}, {Name: "audit", Path: "/skills/audit/SKILL.md"}},
		},
		{
			Text: "second", Parts: []llm.ContentPart{llm.Text("second")},
			SkillName: "IMPROVE", SkillPath: "/skills/improve/SKILL.md",
			Skills: []SkillSelection{{Name: "audit", Path: "/other/audit/SKILL.md"}, {Name: "frontend-design", Path: "/skills/frontend-design/SKILL.md"}},
		},
	}
	merged, skills := mergeSteers(steers)
	wantNames := []string{"improve", "audit", "frontend-design"}
	if len(skills) != len(wantNames) {
		t.Fatalf("merged skills = %#v, want %v", skills, wantNames)
	}
	for i, name := range wantNames {
		if skills[i].Name != name {
			t.Fatalf("merged skills[%d] = %q, want %q", i, skills[i].Name, name)
		}
	}
	if merged.SkillName != "" || merged.SkillPath != "" || merged.Skills != nil {
		t.Fatalf("merged input kept legacy skill fields: %#v", merged)
	}
	entries := steerEntries(steers)
	if len(entries) != 2 || len(entries[0].Skills) != 2 || len(entries[1].Skills) != 2 {
		t.Fatalf("steerEntries skills = %#v", entries)
	}
	if entries[1].Skills[0].Name != "audit" || entries[1].Skills[1].Name != "frontend-design" {
		t.Fatalf("steerEntries[1].Skills = %#v, want list order", entries[1].Skills)
	}
	// Single-pair fallback still populates steerEntries.Skills and mergeSteers.
	single := []Input{{Text: "solo", Parts: []llm.ContentPart{llm.Text("solo")}, SkillName: "audit", SkillPath: "/skills/audit/SKILL.md"}}
	if got := steerEntries(single); len(got) != 1 || len(got[0].Skills) != 1 || got[0].Skills[0].Name != "audit" {
		t.Fatalf("single-pair steerEntries = %#v", got)
	}
	if _, got := mergeSteers(single); len(got) != 1 || got[0].Name != "audit" {
		t.Fatalf("single-pair mergeSteers skills = %#v", got)
	}
}

func TestSyncGeneralSubagentRunStateLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-clear-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sub-clear-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_sub_clear BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected subagent clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected subagent clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	fac := Factory{Owner: &Runner{Deps: &Deps{RunRT: runs}}}
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: rr.ID, SessionID: "sid-sub-clear-fail", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusDone)
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w == nil {
		t.Fatalf("failed ClearWait should leave wait row present: w=%v err=%v", w, err)
	}
	out := logs.String()
	if !strings.Contains(out, "clear subagent run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected subagent clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one clear subagent run wait line):\n%s", out)
	}
}

func TestSyncGeneralSubagentRunStateLogsSetStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-set-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sub-set-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_sub_done BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected subagent done status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected subagent done status failure") {
		t.Fatalf("positive control: trigger did not reject done SetStatus, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	fac := Factory{Owner: &Runner{Deps: &Deps{RunRT: runs}}}
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: rr.ID, SessionID: "sid-sub-set-fail", Status: agent.StatusOK})
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w != nil {
		t.Fatalf("expected ClearWait before SetStatus to have removed wait row, got w=%v err=%v", w, err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected subagent done status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set subagent run status done line):\n%s", out)
	}
}

func TestStartSubagentContinuationLogsRunningStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-start-cont")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_start_run BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'running' BEGIN SELECT RAISE(FAIL, 'injected start continuation running failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusRunning); err == nil || !strings.Contains(err.Error(), "injected start continuation running failure") {
		t.Fatalf("positive control: trigger did not reject running SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	record := agent.HistoryEntry{
		RunID: rr.ID, SessionID: "sid-sub-start-cont", TaskID: "task-start-cont",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
		ModelProvider: "test-prov", ReasoningEffort: "medium",
		Worktree: filepath.Join(t.TempDir(), "missing-worktree"),
	}
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}, SubagentExecutor: noopSubagentExecutor{}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}
	logs := captureRunWriteLogs(t)
	logs.Reset()
	startSubagentContinuation(ctx, fac, &subagentChannel{}, record, Input{Text: "continue"})
	// Tail syncGeneralSubagentRunState settles the failed execution to failed after
	// the running write failed, proving control flow continued past SetStatus.
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=running") || !strings.Contains(out, "injected start continuation running failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one start continuation set subagent run status running line):\n%s", out)
	}
}

func TestOpenSubagentContinuationRunLogsRunningStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-open-cont")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_open_run BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'running' BEGIN SELECT RAISE(FAIL, 'injected open continuation running failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusRunning); err == nil || !strings.Contains(err.Error(), "injected open continuation running failure") {
		t.Fatalf("positive control: trigger did not reject running SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	record := agent.HistoryEntry{
		RunID: rr.ID, SessionID: "sid-sub-open-cont", TaskID: "task-open-cont",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
	}
	prep := subagentContinuation{record: record, lifecycle: record}
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}
	logs := captureRunWriteLogs(t)
	logs.Reset()
	cr := openSubagentContinuationRun(ctx, fac, prep, nil)
	defer func() {
		cr.cancelRun(context.Canceled)
		cr.handle.Finish(record)
	}()
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=running") || !strings.Contains(out, "injected open continuation running failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one open continuation set subagent run status running line):\n%s", out)
	}
}

func TestSubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	logs := captureRunWriteLogs(t)
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}, SubagentExecutor: noopSubagentExecutor{}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}

	r1 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-sync")
	parkRunForWriteTest(t, runs, r1.ID, "sid-sub-ok-sync")
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: r1.ID, SessionID: "sid-sub-ok-sync", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, r1.ID, state.RunStatusDone)
	if w, err := runs.GetWaitForRun(ctx, r1.ID); err != nil || w != nil {
		t.Fatalf("expected wait cleared, got w=%v err=%v", w, err)
	}
	if out := logs.String(); out != "" {
		t.Fatalf("successful syncGeneralSubagentRunState logged an error:\n%s", out)
	}

	r2 := createPrimaryRunForWriteTest(t, runs, "sid-sub-terminal")
	if err := runs.SetStatus(ctx, r2.ID, state.RunStatusDone); err != nil {
		t.Fatalf("seed done: %v", err)
	}
	logs.Reset()
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: r2.ID, SessionID: "sid-sub-terminal", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, r2.ID, state.RunStatusDone)
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal subagent SetStatus 0-row write logged an error:\n%s", out)
	}

	r3 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-open")
	if err := runs.SetStatus(ctx, r3.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action for open: %v", err)
	}
	rec3 := agent.HistoryEntry{RunID: r3.ID, SessionID: "sid-sub-ok-open", TaskID: "task-ok-open", Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id"}
	logs.Reset()
	cr := openSubagentContinuationRun(ctx, fac, subagentContinuation{record: rec3, lifecycle: rec3}, nil)
	cr.cancelRun(context.Canceled)
	cr.handle.Finish(rec3)
	assertRunStatusForWriteTest(t, runs, r3.ID, state.RunStatusRunning)
	if out := logs.String(); out != "" {
		t.Fatalf("successful openSubagentContinuationRun SetStatus logged an error:\n%s", out)
	}

	r4 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-start")
	if err := runs.SetStatus(ctx, r4.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action for start: %v", err)
	}
	rec4 := agent.HistoryEntry{
		RunID: r4.ID, SessionID: "sid-sub-ok-start", TaskID: "task-ok-start",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
		ModelProvider: "test-prov", ReasoningEffort: "medium",
		Worktree: filepath.Join(t.TempDir(), "missing-worktree"),
	}
	logs.Reset()
	startSubagentContinuation(ctx, fac, &subagentChannel{}, rec4, Input{Text: "continue"})
	assertRunStatusForWriteTest(t, runs, r4.ID, state.RunStatusFailed)
	if out := logs.String(); out != "" {
		t.Fatalf("successful startSubagentContinuation writes logged an error:\n%s", out)
	}
}

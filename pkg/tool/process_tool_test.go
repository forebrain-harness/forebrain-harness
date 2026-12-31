package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

// newProcessToolForTest builds the tool over a throwaway state root. The config
// is danger-full-access so these tests pin the tool, not the sandbox — the
// sandboxed start is pinned in pkg/safety's handle tests.
func newProcessToolForTest(t *testing.T) (*State, *llm.Tool, *AgentToolRuntime, string) {
	t.Helper()
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(root, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rt := &AgentToolRuntime{Home: root, WorkspaceRoot: workspace, Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}}
	st := NewState(projectDir)
	t.Cleanup(st.KillProcesses)
	tl, err := NewProcessTool(st, rt)
	if err != nil {
		t.Fatal(err)
	}
	return st, tl, rt, projectDir
}

func processTestContext(projectDir string) context.Context {
	return WithProjectRoot(WithConversationSessionID(context.Background(), "sess-1"), projectDir)
}

func callProcess(t *testing.T, tl *llm.Tool, ctx context.Context, in ProcessInput) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tl.Handle(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	text, _ := result.(string)
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("result %q is not JSON: %v", text, err)
	}
	return payload, nil
}

func processTestID(t *testing.T, payload map[string]any) int {
	t.Helper()
	value, ok := payload["id"].(float64)
	if !ok || value <= 0 {
		t.Fatalf("result has no id: %+v", payload)
	}
	return int(value)
}

func processRecordForTest(t *testing.T, st *State, id int) *processRecord {
	t.Helper()
	rec, ok := st.processRegistryFor().get(id)
	if !ok {
		t.Fatalf("no process %d in the registry", id)
	}
	return rec
}

// waitForProcessSettled blocks until the process's exit watcher has run: its log
// is closed and its ledger entry gone. Waiting for handle.Done() is not enough,
// because the watcher writes the ledger after it, and that write landing during
// t.TempDir's RemoveAll is what made this file flaky under load.
//
// The tests whose process is still running when they end kill it with the
// tool's own `kill` instead: that wait is bounded and belongs to the product
// (processKill), so the assertion here stays about a process that already
// exited.
func waitForProcessSettled(t *testing.T, rec *processRecord) {
	t.Helper()
	select {
	case <-rec.settled:
	case <-time.After(10 * time.Second):
		t.Fatalf("process %d never settled: its exit watcher has not written the ledger", rec.id)
	}
}

// TestProcessToolDescriptionIsTheStableText pins the model-facing description
// (plan 545): it teaches that background processes report their exit to the
// model proactively, which is what lets the main loop stay free for peer
// messages. The full text is pinned so the cached prompt prefix is stable.
func TestProcessToolDescriptionIsTheStableText(t *testing.T) {
	want := "Run a command that outlives this call, so a server or watcher can be started and driven: `start` returns immediately with an id and pid, `wait` polls until a port, an HTTP status or a log line says it is ready (returns early with steer_pending=true on an incoming peer or user message, process still running), `log` reads what it printed, `kill` ends it and takes a one-line `reason` saying why (the card shows it), `list` shows what is still running. A process lives until it is killed, the runner that started it is closed, or the harness exits - NOT until the session ends, and several conversations share one runner, so a process you started is visible to (and killable from) another one. Its output goes to <state root>/state/process/<id>.log. Prefer this over `shell` for anything that does not finish: `shell` kills a command at its timeout (default 120s), which is a build or a test but never a dev server. Readiness takes the probe mode in `wait` (tcp/http/log) and the target in `address`: {\"action\":\"wait\",\"id\":1,\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"}; `wait log` takes a `pattern` instead. A failed `wait` returns the log tail - read it first, it is the only evidence of why the server did not come up; a taken port shows up there as `address already in use`. Background processes report their exit to you proactively on completion and start returns immediately, so using process instead of a blocking shell call for long commands keeps you responsive to peer messages. Subagents too: a background exit note is steered to the subagent that started the process."
	if processToolDescription != want {
		t.Fatalf("processToolDescription =\n%q\nwant\n%q", processToolDescription, want)
	}
	if !strings.Contains(processToolDescription, "Background processes report their exit to you proactively") {
		t.Fatalf("processToolDescription must say the exit is reported to the model proactively: %q", processToolDescription)
	}
}

type fakeProcessSteerWaiter struct {
	mu      sync.Mutex
	pending bool
	ch      chan struct{}
}

func newFakeProcessSteerWaiter() *fakeProcessSteerWaiter {
	return &fakeProcessSteerWaiter{ch: make(chan struct{}, 1)}
}

func (w *fakeProcessSteerWaiter) HasSteers() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pending
}

func (w *fakeProcessSteerWaiter) SteerArrived() <-chan struct{} { return w.ch }

func (w *fakeProcessSteerWaiter) fire() {
	w.mu.Lock()
	w.pending = true
	w.mu.Unlock()
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

// A process wait with a long timeout_ms must yield to a peer message without
// killing the process it was waiting on.
func TestProcessWaitYieldsToSteerWithoutKillingProcess(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)

	waiter := newFakeProcessSteerWaiter()
	wctx := WithProcessSteerWaiter(ctx, waiter)
	rawArgs, _ := json.Marshal(ProcessInput{
		Action: "wait", ID: id, Wait: "log", Pattern: "NEVER_MATCHES_PEER_STEER_TEST", TimeoutMs: 30000,
	})
	type outcome struct {
		raw any
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		raw, err := tl.Handle(wctx, string(rawArgs))
		done <- outcome{raw, err}
	}()

	select {
	case <-done:
		t.Fatal("process wait finished before the process exited or a steer arrived")
	case <-time.After(80 * time.Millisecond):
	}
	startAt := time.Now()
	waiter.fire()
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("process wait: %v", out.err)
		}
		text, _ := out.raw.(string)
		var payload map[string]any
		if err := json.Unmarshal([]byte(text), &payload); err != nil {
			t.Fatalf("decode wait result: %v", err)
		}
		if payload["steer_pending"] != true || payload["exited"] != false || payload["ready"] != false {
			t.Fatalf("wait payload = %#v, want steer_pending=true and still running", payload)
		}
		if time.Since(startAt) > 2*time.Second {
			t.Fatal("process wait took too long to yield to a steer")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("process wait slept past an incoming steer until its 30s timeout")
	}

	alive, err := callProcess(t, tl, ctx, ProcessInput{Action: "log", ID: id})
	if err != nil {
		t.Fatalf("log after steer yield: %v", err)
	}
	if alive["running"] != true {
		t.Fatalf("process after steer yield running = %v, want true (process must survive the yield)", alive)
	}
}

// process start with a readiness wait also yields when a steer is already
// waiting, returning the handle instead of losing the process or blocking.
func TestProcessStartReadinessYieldsToAlreadyPendingSteer(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	waiter := newFakeProcessSteerWaiter()
	waiter.fire()
	res, err := callProcess(t, tl, WithProcessSteerWaiter(ctx, waiter), ProcessInput{
		Action: "start", Command: "sleep 30", WorkDir: projectDir,
		Wait: "log", Pattern: "NEVER_READY_PEER_STEER_TEST", TimeoutMs: 30000,
	})
	if err != nil {
		t.Fatalf("start with readiness: %v", err)
	}
	if res["steer_pending"] != true || res["running"] != true {
		t.Fatalf("start readiness result = %#v, want steer_pending=true and running=true", res)
	}
	id := processTestID(t, res)
	alive, err := callProcess(t, tl, ctx, ProcessInput{Action: "log", ID: id})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if alive["running"] != true {
		t.Fatalf("process from readiness start must still be running, got %#v", alive)
	}
}

// 1. A trivial command runs to completion and its output is the log.
func TestProcessStartWaitsForExitAndLogs(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "echo hi", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	select {
	case <-rec.handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the command never exited")
	}
	waitForProcessSettled(t, rec)
	logged, err := callProcess(t, tl, ctx, ProcessInput{Action: "log", ID: id})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if tail, _ := logged["tail"].(string); !strings.Contains(tail, "hi") {
		t.Fatalf("log tail = %q, want the command's output", tail)
	}
	if running, _ := logged["running"].(bool); running {
		t.Fatalf("a finished command still reports running: %+v", logged)
	}
}

// 2. The readiness poll dials the address itself, so the assertion needs no
// loopback from inside the command and does not depend on the sandbox's network
// setting.
func TestProcessWaitTCPReportsReadyWhileRunning(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: rec.id, Reason: "test cleanup"})
	}()
	waited, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "wait", ID: id, Wait: "tcp", Address: listener.Addr().String(), TimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if ready, _ := waited["ready"].(bool); !ready {
		t.Fatalf("wait did not see the listening port: %+v", waited)
	}
	// The card names the command it waited on, so the head can say what is being
	// waited for instead of only which id (owner 2026-11-24).
	if got, _ := waited["command"].(string); got != "sleep 30" {
		t.Fatalf("a ready wait does not name the command: %+v", waited)
	}
	if rec.handle.Exited() {
		t.Fatal("the process exited while the wait was ready")
	}
}

// 3. A wait that never becomes ready fails with the log tail: that tail is the
// only evidence of why the server did not come up.
func TestProcessWaitTCPTimesOutWithTheLogTail(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	// A port nothing listens on: bind and release so the number is free.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	_ = probe.Close()

	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "echo no-server-here; sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	// A login shell has to start before the command prints anything; on
	// Windows (Git Bash loads the user's profile) that can take a second, and
	// the tail this test is about is empty until it does.
	waitMs := 400
	if runtime.GOOS == "windows" {
		waitMs = 3000
	}
	waited, err := callProcess(t, tl, ctx, ProcessInput{Action: "wait", ID: id, Wait: "tcp", Address: address, TimeoutMs: waitMs})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if ready, _ := waited["ready"].(bool); ready {
		t.Fatalf("wait reported ready on a closed port: %+v", waited)
	}
	if got, _ := waited["command"].(string); got != "echo no-server-here; sleep 30" {
		t.Fatalf("a timed-out wait does not name the command: %+v", waited)
	}
	tail, _ := waited["tail"].(string)
	if !strings.Contains(tail, "no-server-here") {
		t.Fatalf("a failed wait must carry the log tail, got %+v", waited)
	}
}

// 4. A process that already exited is reported as exited instead of being
// polled to the timeout.
func TestProcessWaitOnAnExitedProcessReturnsImmediately(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "echo done", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	select {
	case <-rec.handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the command never exited")
	}
	waitForProcessSettled(t, rec)
	begin := time.Now()
	waited, err := callProcess(t, tl, ctx, ProcessInput{Action: "wait", ID: id, Wait: "tcp", Address: "127.0.0.1:1", TimeoutMs: 5000})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("a wait on a dead process took %s", elapsed)
	}
	if exited, _ := waited["exited"].(bool); !exited {
		t.Fatalf("wait did not report the process as exited: %+v", waited)
	}
	if ready, _ := waited["ready"].(bool); ready {
		t.Fatalf("a dead process was reported ready: %+v", waited)
	}
	if got, _ := waited["command"].(string); got != "echo done" {
		t.Fatalf("a wait on an exited process does not name the command: %+v", waited)
	}
}

// A wait, kill or log card names the command before any result exists: the
// engine resolves the id against this state's registry when it dispatches the
// call.
func TestProcessStartedCommandResolvesTheID(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	for _, action := range []string{"wait", "kill", "log"} {
		if got := st.ProcessStartedCommand("process", map[string]any{"action": action, "id": float64(id)}); got != "sleep 30" {
			t.Fatalf("%s resolved to %q, want the command", action, got)
		}
	}
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	// The record outlives the process (list can still say what ran), so a wait on
	// an exited one still names it.
	if got := st.ProcessStartedCommand("process", map[string]any{"action": "wait", "id": float64(id)}); got != "sleep 30" {
		t.Fatalf("an exited process resolved to %q, want its command", got)
	}
	if got := st.ProcessStartedCommand("process", map[string]any{"action": "start", "command": "x"}); got != "" {
		t.Fatalf("start resolved to %q, want nothing (its command is its own argument)", got)
	}
	if got := st.ProcessStartedCommand("shell", map[string]any{"action": "wait", "id": float64(id)}); got != "" {
		t.Fatalf("another tool resolved to %q", got)
	}
	if got := st.ProcessStartedCommand("process", map[string]any{"action": "wait", "id": float64(999)}); got != "" {
		t.Fatalf("an unknown id resolved to %q", got)
	}
}

// A wait that streams output redraws its card from each delta's own facts: a
// delta carrying only the id left the head saying "Calling process #1".
func TestProcessWaitDeltasCarryTheActionAndCommand(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	// The live tail reads the log every 250ms and seeds its offset on the first
	// tick, so the wait needs several ticks and the loop must emit continuously:
	// a 600ms wait over a 0.2s echo missed every delta under full-suite load.
	command := "while true; do echo tick; sleep 0.05; done"
	plainCtx := processTestContext(projectDir)
	started, err := callProcess(t, tl, plainCtx, ProcessInput{Action: "start", Command: command, WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	defer func() {
		_, _ = callProcess(t, tl, plainCtx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}()
	var mu sync.Mutex
	var deltas []StepEvent
	waitCtx := WithStepHook(plainCtx, func(_ context.Context, evt StepEvent) {
		if evt.Kind != StepKindToolOutputDelta || evt.ToolName != "process" {
			return
		}
		mu.Lock()
		deltas = append(deltas, evt)
		mu.Unlock()
	})
	if _, err := callProcess(t, tl, waitCtx, ProcessInput{Action: "wait", ID: id, Wait: "log", Pattern: "never-matches", TimeoutMs: 2000}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := append([]StepEvent(nil), deltas...)
		mu.Unlock()
		if len(got) > 0 {
			for _, evt := range got {
				if action, _ := evt.Input["action"].(string); action != "wait" {
					t.Fatalf("a wait delta carries action %q, want wait: %+v", action, evt.Input)
				}
				if cmd, _ := evt.Input["command"].(string); cmd != command {
					t.Fatalf("a wait delta carries command %q, want %q", cmd, command)
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the wait streamed no output delta to inspect")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A start that streams during its readiness wait keeps its verb: its emitter
// carried the command but never the action, so the head fell to "Calling".
func TestProcessStartDeltasCarryTheAction(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	// Same tight-window race as the wait test: the shell has to produce output
	// inside the readiness wait, so it emits continuously and the wait is long
	// enough to absorb a slow shell start under load.
	command := "while true; do echo tick; sleep 0.05; done"
	var mu sync.Mutex
	var deltas []StepEvent
	ctx := WithStepHook(processTestContext(projectDir), func(_ context.Context, evt StepEvent) {
		if evt.Kind != StepKindToolOutputDelta || evt.ToolName != "process" {
			return
		}
		mu.Lock()
		deltas = append(deltas, evt)
		mu.Unlock()
	})
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: command, WorkDir: projectDir,
		Wait: "log", Pattern: "never-matches", TimeoutMs: 2000,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}()
	mu.Lock()
	got := append([]StepEvent(nil), deltas...)
	mu.Unlock()
	if len(got) == 0 {
		t.Fatal("the start streamed no output delta to inspect")
	}
	for _, evt := range got {
		if action, _ := evt.Input["action"].(string); action != "start" {
			t.Fatalf("a start delta carries action %q, want start: %+v", action, evt.Input)
		}
		if cmd, _ := evt.Input["command"].(string); cmd != command {
			t.Fatalf("a start delta carries command %q, want %q", cmd, command)
		}
		// This start waits for readiness, so the call blocks: every delta has to
		// say so, or the card goes back to claiming a background start while the
		// turn is stuck in the wait (owner 2026-11-24).
		if waitMode, _ := evt.Input["wait"].(string); waitMode != "log" {
			t.Fatalf("a waiting start delta carries wait %q, want log: %+v", waitMode, evt.Input)
		}
	}
}

// A plain start returns at once, so its deltas must not claim a wait the call
// does not have.
func TestProcessPlainStartDeltasCarryNoWait(t *testing.T) {
	if runtime.GOOS == "windows" {
		// A bare start returns before Git Bash's login profile has finished, so
		// the call's emitter is already closed when the first chunk exists. The
		// log still receives it (TestProcessStartWritesTheLog covers that); what
		// this test proves — the shape of a delta the call did see — has no
		// observable instance here.
		t.Skip("a Windows login shell starts after a bare start has returned")
	}
	_, tl, _, projectDir := newProcessToolForTest(t)
	command := "while true; do echo tick; sleep 0.2; done"
	// A bare start returns in milliseconds and the emitter closes with the call,
	// so the first chunk is raced against the shell's startup: retry until one
	// lands instead of asserting on that timing.
	for attempt := 0; attempt < 6; attempt++ {
		var mu sync.Mutex
		var deltas []StepEvent
		ctx := WithStepHook(processTestContext(projectDir), func(_ context.Context, evt StepEvent) {
			if evt.Kind != StepKindToolOutputDelta || evt.ToolName != "process" {
				return
			}
			mu.Lock()
			deltas = append(deltas, evt)
			mu.Unlock()
		})
		started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: command, WorkDir: projectDir})
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		id := processTestID(t, started)
		deadline := time.Now().Add(400 * time.Millisecond)
		for {
			mu.Lock()
			got := append([]StepEvent(nil), deltas...)
			mu.Unlock()
			if len(got) > 0 {
				for _, evt := range got {
					if waitMode, ok := evt.Input["wait"]; ok {
						t.Fatalf("a plain start delta carries wait %v: %+v", waitMode, evt.Input)
					}
					if cmd, _ := evt.Input["command"].(string); cmd != command {
						t.Fatalf("a plain start delta carries command %q, want %q", cmd, command)
					}
				}
				_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
				return
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}
	t.Fatal("a plain start streamed no output delta to inspect in six attempts")
}

// 5. Killing is idempotent: the second kill is the state the caller asked for.
func TestProcessKillIsIdempotent(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	first, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	if err != nil {
		t.Fatalf("first kill: %v", err)
	}
	if killed, _ := first["killed"].(bool); !killed {
		t.Fatalf("the first kill did not report a kill: %+v", first)
	}
	if running, _ := first["running"].(bool); running {
		t.Fatalf("the process is still running after its kill: %+v", first)
	}
	if got, _ := first["command"].(string); got != "sleep 30" {
		t.Fatalf("a kill card does not name the command it ended: %+v", first)
	}
	if runtime.GOOS != "windows" {
		if got, _ := first["exit_signal"].(float64); int(got) != 9 {
			t.Fatalf("a kill does not record the signal that ended the process: %+v", first)
		}
	}
	second, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	if err != nil {
		t.Fatalf("killing an exited process must succeed, got %v", err)
	}
	if running, _ := second["running"].(bool); running {
		t.Fatalf("the process came back after its second kill: %+v", second)
	}
}

// A kill without a reason is refused: the card has to be able to say why.
func TestProcessKillRequiresAReason(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id}); err == nil || !strings.Contains(err.Error(), "reason is required for kill") {
		t.Fatalf("a kill without a reason reported %v, want the reason error", err)
	}
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("a kill with a reason failed: %v", err)
	}
}

// 6. list is the answer to "what did I leave running".
func TestProcessListReflectsStartAndKill(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	sleeping, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	sleepID := processTestID(t, sleeping)
	finished, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "true", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	finishedID := processTestID(t, finished)
	rec := processRecordForTest(t, st, finishedID)
	select {
	case <-rec.handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the second command never exited")
	}
	waitForProcessSettled(t, rec)

	listed, err := callProcess(t, tl, ctx, ProcessInput{Action: "list"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	entries, _ := listed["processes"].([]any)
	if len(entries) != 2 {
		t.Fatalf("list = %+v, want both processes", listed)
	}
	state := map[int]map[string]any{}
	for _, entry := range entries {
		object, _ := entry.(map[string]any)
		state[processTestID(t, object)] = object
	}
	if running, _ := state[sleepID]["running"].(bool); !running {
		t.Fatalf("the sleeping process is not listed as running: %+v", state[sleepID])
	}
	if running, _ := state[finishedID]["running"].(bool); running {
		t.Fatalf("the finished process is listed as running: %+v", state[finishedID])
	}
	if session, _ := state[sleepID]["session"].(string); session != "sess-1" {
		t.Fatalf("list lost the owning session: %+v", state[sleepID])
	}

	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: sleepID, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	after, err := callProcess(t, tl, ctx, ProcessInput{Action: "list"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	entries, _ = after["processes"].([]any)
	for _, entry := range entries {
		object, _ := entry.(map[string]any)
		if processTestID(t, object) == sleepID {
			if running, _ := object["running"].(bool); running {
				t.Fatalf("a killed process is still listed as running: %+v", object)
			}
		}
	}
}

// 7. Teardown kills what is left: the runner that started a process owns it,
// because nothing else in the product does.
func TestKillProcessesEndsEveryRunningProcess(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	first, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	second, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	firstRec := processRecordForTest(t, st, processTestID(t, first))
	secondRec := processRecordForTest(t, st, processTestID(t, second))

	st.KillProcesses()

	for name, rec := range map[string]*processRecord{"first": firstRec, "second": secondRec} {
		select {
		case <-rec.handle.Done():
		case <-time.After(10 * time.Second):
			t.Fatalf("%s process survived teardown", name)
		}
	}
}

// 8. A wait polling while a kill lands must not race: `go test -race -run
// TestProcess` is the assertion, and the poll ends instead of spinning.
func TestProcessWaitAndKillDoNotRace(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "wait", ID: id, Wait: "tcp", Address: "127.0.0.1:1", TimeoutMs: 10000})
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the wait did not end when its process was killed")
	}
	if !rec.handle.Exited() {
		t.Fatal("the process survived its kill")
	}
}

// 9. The log lives under the state root's process directory, beside the ledger,
// and it grows while the process runs.
func TestProcessLogSpoolGrowsUnderTheStateRoot(t *testing.T) {
	st, tl, rt, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action:  "start",
		Command: "echo first; sleep 0.4; echo second; sleep 30",
		WorkDir: projectDir,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: rec.id, Reason: "test cleanup"})
	}()
	want := filepath.Join(rt.StateRoot(), "state", "process")
	if filepath.Dir(rec.logPath) != want {
		t.Fatalf("log path = %q, want a file under %q", rec.logPath, want)
	}
	deadline := time.Now().Add(10 * time.Second)
	var firstSize int64
	for time.Now().Before(deadline) {
		info, err := os.Stat(rec.logPath)
		if err == nil && info.Size() > 0 {
			firstSize = info.Size()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if firstSize == 0 {
		t.Fatal("the log stayed empty")
	}
	for time.Now().Before(deadline) {
		info, err := os.Stat(rec.logPath)
		if err == nil && info.Size() > firstSize {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the log never grew after the first line")
}

// orphanLedgerRecord writes the record a crashed harness would have left for
// pid, with the OS start time it really has. ok is false on a platform that
// cannot report one (Windows), where the reap is deliberately absent.
//
// The record names no harness pid, the same way the torn-record test above
// writes one: a crashed harness cannot be named, and any made-up live PID would
// be a harness the reap must leave alone. `os.Getpid()+1` used to stand in for
// it, and whenever some process happened to hold that PID the reap skipped the
// record and the test failed on a busy machine — a fact about the neighbour,
// not about the reap.
func orphanLedgerRecord(t *testing.T, st *State, rt *AgentToolRuntime, id int, pid int, command string, token string) bool {
	t.Helper()
	if token == "" {
		return false
	}
	if err := writeProcessLedgerRecord(processStateDir(rt.StateRoot()), processLedgerRecord{
		ID: id, PID: pid, StartToken: token, Command: command, SessionID: "sess-gone", HarnessPID: 0,
	}); err != nil {
		t.Fatalf("write the orphan record: %v", err)
	}
	return true
}

// 10. The reap ends a process whose ledger record names a different harness,
// and drops the record.
func TestReapOrphanProcessesKillsAMatchingOrphan(t *testing.T) {
	st, tl, rt, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	rec := processRecordForTest(t, st, processTestID(t, started))
	pid := rec.handle.PID()
	token, ok := safety.ProcessStartToken(pid)
	if !ok {
		_ = rec.handle.Kill()
		t.Skip("this platform reports no process start time, so there is no reap to test")
	}
	if !orphanLedgerRecord(t, st, rt, 99, pid, "sleep 30", token) {
		t.Fatal("the orphan record was not written")
	}

	killed := ReapOrphanProcesses(rt.StateRoot())
	if len(killed) != 1 || killed[0] != pid {
		t.Fatalf("reap killed %v, want [%d]", killed, pid)
	}
	select {
	case <-rec.handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("process %d survived the reap", pid)
	}
	waitForProcessSettled(t, rec)
	for _, record := range readProcessLedger(processStateDir(rt.StateRoot())) {
		if record.ID == 99 {
			t.Fatalf("the reaped record is still in the ledger: %+v", record)
		}
	}
}

// 11. The PID-reuse guard: a record whose start time does not match the live
// process is never killed, because that PID belongs to somebody else now.
func TestReapOrphanProcessesSparesARecycledPID(t *testing.T) {
	st, tl, rt, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	rec := processRecordForTest(t, st, processTestID(t, started))
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: rec.id, Reason: "test cleanup"})
	}()
	pid := rec.handle.PID()
	token, ok := safety.ProcessStartToken(pid)
	if !ok {
		t.Skip("this platform reports no process start time, so there is no reap to test")
	}
	if !orphanLedgerRecord(t, st, rt, 98, pid, "sleep 30", token+"-stale") {
		t.Fatal("the stale record was not written")
	}

	if killed := ReapOrphanProcesses(rt.StateRoot()); len(killed) != 0 {
		t.Fatalf("reap killed a recycled PID: %v", killed)
	}
	if rec.handle.Exited() {
		t.Fatal("the process was ended by a reap that should have spared it")
	}
}

// 12. A ledger that cannot be read must never stop a launch. One bad record now
// costs only its own record: the files are separate, so a torn one is skipped
// and its neighbours are still judged.
func TestReapOrphanProcessesSurvivesAMalformedLedger(t *testing.T) {
	stateRoot := t.TempDir()
	dir := processStateDir(stateRoot)
	ledgerDir := processLedgerDir(dir)
	if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A torn record names no process anyone can kill; a file that is not
	// "<digits>.json" is not a record at all.
	if err := os.WriteFile(filepath.Join(ledgerDir, "7.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ledgerDir, "notes.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The record beside them is still judged: this PID is alive but its start
	// time does not match, so it is dropped without a kill.
	if err := writeProcessLedgerRecord(dir, processLedgerRecord{
		ID: 8, PID: os.Getpid(), StartToken: "not-this-process", Command: "sleep 30", HarnessPID: 0,
	}); err != nil {
		t.Fatalf("write the stale record: %v", err)
	}
	if killed := ReapOrphanProcesses(stateRoot); len(killed) != 0 {
		t.Fatalf("a malformed ledger produced kills: %v", killed)
	}
	if _, err := os.Stat(filepath.Join(ledgerDir, "8.json")); !os.IsNotExist(err) {
		t.Fatalf("the stale record survived a reap that dropped it: %v", err)
	}
	// A missing ledger is the ordinary case on a first launch.
	if killed := ReapOrphanProcesses(t.TempDir()); len(killed) != 0 {
		t.Fatalf("a missing ledger produced kills: %v", killed)
	}
	// The pre-<version> document is dropped whole: it names nothing readable.
	legacyRoot := t.TempDir()
	legacyDir := processStateDir(legacyRoot)
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyProcessLedgerPath(legacyDir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if killed := ReapOrphanProcesses(legacyRoot); len(killed) != 0 {
		t.Fatalf("a malformed legacy document produced kills: %v", killed)
	}
	if _, err := os.Stat(legacyProcessLedgerPath(legacyDir)); !os.IsNotExist(err) {
		t.Fatalf("the unreadable legacy document was kept: %v", err)
	}
}

// A blocking start+wait must stream the command's output into the live card:
// the owner stared at an empty output area for the whole wait.
func TestProcessStartWithWaitStreamsOutputDeltas(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	var deltas []StepEvent
	st.SetStepHook(func(_ context.Context, evt StepEvent) {
		if evt.Kind == StepKindToolOutputDelta {
			deltas = append(deltas, evt)
		}
	})
	ctx := WithToolStepID(processTestContext(projectDir), "process-step-1")
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: "echo live-process-output", WorkDir: projectDir,
		Wait: "log", Pattern: "NEVER-READY-MARK", TimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if len(deltas) == 0 {
		t.Fatal("a blocking start+wait emitted no output deltas")
	}
	var combined strings.Builder
	for _, evt := range deltas {
		if evt.StepID != "process-step-1" {
			t.Fatalf("delta StepID = %q, want process-step-1", evt.StepID)
		}
		if evt.ToolName != "process" {
			t.Fatalf("delta ToolName = %q, want process", evt.ToolName)
		}
		chunk, _ := evt.Output["chunk"].(string)
		combined.WriteString(chunk)
	}
	if !strings.Contains(combined.String(), "live-process-output") {
		t.Fatalf("deltas never carried the command's output: %q", combined.String())
	}
	// Await the exit watcher's ledger write so it cannot land during t.TempDir's
	// RemoveAll (the flake waitForProcessSettled's comment documents); the echo
	// already exited via the readiness wait's exit branch.
	waitForProcessSettled(t, processRecordForTest(t, st, processTestID(t, started)))
}

// A blocking wait on a process an earlier call started must stream what the
// process appends to its log while the wait polls.
func TestProcessWaitStreamsLogDeltasWhilePolling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ticking command is a POSIX shell loop")
	}
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", WorkDir: projectDir,
		Command: `sh -c 'i=0; while [ $i -lt 20 ]; do echo tick-$i; i=$((i+1)); sleep 0.2; done'`,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	var deltas []StepEvent
	st.SetStepHook(func(_ context.Context, evt StepEvent) {
		if evt.Kind == StepKindToolOutputDelta {
			deltas = append(deltas, evt)
		}
	})
	waitCtx := WithToolStepID(ctx, "process-step-2")
	if _, err := callProcess(t, tl, waitCtx, ProcessInput{
		Action: "wait", ID: id, Wait: "tcp", Address: "127.0.0.1:1", TimeoutMs: 3000,
	}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	var combined strings.Builder
	for _, evt := range deltas {
		if evt.StepID != "process-step-2" {
			t.Fatalf("delta StepID = %q, want process-step-2", evt.StepID)
		}
		chunk, _ := evt.Output["chunk"].(string)
		combined.WriteString(chunk)
	}
	if !strings.Contains(combined.String(), "tick-") {
		t.Fatalf("the wait streamed none of the log it tailed: %q", combined.String())
	}
}

// A start whose readiness wait ends on the process's own exit must not carry
// the pre-wait running snapshot: exited and running are mutually exclusive.
func TestProcessStartWithWaitEndingOnExitReportsNotRunning(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: "echo hi", WorkDir: projectDir,
		Wait: "log", Pattern: "NEVER-READY-MARK", TimeoutMs: 15000,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if exited, _ := started["exited"].(bool); !exited {
		t.Fatalf("the readiness wait did not end on the process's exit: %+v", started)
	}
	if ready, _ := started["ready"].(bool); ready {
		t.Fatalf("a process that exited was reported ready: %+v", started)
	}
	if running, _ := started["running"].(bool); running {
		t.Fatalf("an exited process still reports running: %+v", started)
	}
	if code, _ := started["exit_code"].(float64); code != 0 {
		t.Fatalf("exit_code = %v, want 0: %+v", started["exit_code"], started)
	}
	// The exit watcher writes the ledger after handle.Done(); await it so that
	// write cannot land during t.TempDir's RemoveAll (the flake waitForProcessSettled's
	// comment documents). KillProcesses only reaps still-running processes, so an
	// already-exited one must be awaited here, exactly like the :101-126 precedent.
	waitForProcessSettled(t, processRecordForTest(t, st, processTestID(t, started)))
}

// TestProcessIDsAndLogsAreUniqueAcrossRunners pins the ledger's primary key:
// several runners of one state root — the real product, where conversations
// share one runner environment — never hand out the same id, never share a log,
// and never overwrite each other's ledger record (owner 2026-11-24).
func TestProcessIDsAndLogsAreUniqueAcrossRunners(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	projectDir := filepath.Join(root, "project")
	for _, dir := range []string{workspace, projectDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	newRunner := func() *llm.Tool {
		rt := &AgentToolRuntime{Home: root, WorkspaceRoot: workspace, Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}}
		st := NewState(projectDir)
		t.Cleanup(st.KillProcesses)
		tl, err := NewProcessTool(st, rt)
		if err != nil {
			t.Fatal(err)
		}
		return tl
	}
	start := func(tl *llm.Tool, command string) (int, string) {
		t.Helper()
		payload, err := callProcess(t, tl, processTestContext(projectDir), ProcessInput{Action: "start", Command: command, WorkDir: projectDir})
		if err != nil {
			t.Fatalf("start %q: %v", command, err)
		}
		logPath, _ := payload["log"].(string)
		return processTestID(t, payload), logPath
	}

	firstID, firstLog := start(newRunner(), "sleep 30")
	secondID, secondLog := start(newRunner(), "sleep 30")
	if firstID == secondID {
		t.Fatalf("two runners handed out the same process id %d", firstID)
	}
	if firstLog == secondLog {
		t.Fatalf("two runners share the log file %s", firstLog)
	}
	records := readProcessLedger(filepath.Dir(firstLog))
	if len(records) != 2 {
		t.Fatalf("the ledger holds %d records for two live processes: %+v", len(records), records)
	}

	// A log left by an earlier run is never written into again, and its id is
	// never handed out again.
	stale := filepath.Join(filepath.Dir(firstLog), "7.log")
	if err := os.WriteFile(stale, []byte("an earlier run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleID, staleLog := start(newRunner(), "sleep 30")
	if staleLog == stale {
		t.Fatalf("a new process reused the existing log %s", stale)
	}
	if staleID <= secondID {
		t.Fatalf("id %d was handed out without moving past the ids already in use (%d)", staleID, secondID)
	}
	if data, err := os.ReadFile(staleLog); err != nil || strings.Contains(string(data), "an earlier run") {
		t.Fatalf("the new log %s carries another run's output: %q (%v)", staleLog, data, err)
	}
}

// TestProcessIDsAreUniqueUnderConcurrentStarts pins the mechanism the allocator
// rests on: eight runners starting at the same instant on one state root still
// get eight distinct ids and eight distinct logs, because the candidate id is
// arbitrated by O_EXCL rather than by a counter (owner 2026-11-24).
func TestProcessIDsAreUniqueUnderConcurrentStarts(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	projectDir := filepath.Join(root, "project")
	for _, dir := range []string{workspace, projectDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const runners = 8
	tools := make([]*llm.Tool, runners)
	for i := range tools {
		rt := &AgentToolRuntime{Home: root, WorkspaceRoot: workspace, Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}}
		st := NewState(projectDir)
		t.Cleanup(st.KillProcesses)
		tl, err := NewProcessTool(st, rt)
		if err != nil {
			t.Fatal(err)
		}
		tools[i] = tl
	}
	type outcome struct {
		id  int
		log string
		err error
	}
	results := make([]outcome, runners)
	var wg sync.WaitGroup
	for i := range tools {
		wg.Add(1)
		// No t.Fatalf inside the goroutine: it is not goroutine-safe.
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
			out, err := tools[i].Handle(processTestContext(projectDir), string(raw))
			if err != nil {
				results[i] = outcome{err: err}
				return
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(out.(string)), &payload); err != nil {
				results[i] = outcome{err: err}
				return
			}
			id, _ := payload["id"].(float64)
			logPath, _ := payload["log"].(string)
			results[i] = outcome{id: int(id), log: logPath}
		}(i)
	}
	wg.Wait()
	ids := make(map[int]bool, runners)
	logs := make(map[string]bool, runners)
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("runner %d: %v", i, res.err)
		}
		if ids[res.id] {
			t.Fatalf("id %d was handed out twice", res.id)
		}
		if logs[res.log] {
			t.Fatalf("log %s was handed out twice", res.log)
		}
		ids[res.id], logs[res.log] = true, true
	}
	if records := readProcessLedger(filepath.Dir(results[0].log)); len(records) != runners {
		t.Fatalf("the ledger holds %d records for %d live processes", len(records), runners)
	}
}

// TestProcessLedgerRecordFileLivesWithTheProcess pins the new on-disk shape
// through the tool's own actions: a started process has its own record file, and
// killing it removes that file. (Before this change the ledger was one shared
// document, so the directory did not exist at all.)
func TestProcessLedgerRecordFileLivesWithTheProcess(t *testing.T) {
	st, tl, rt, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	// The path is spelled out, not taken from the new processLedgerDir helper:
	// this test must compile and run on the OLD tree too, so its failure is an
	// assertion (no ledger/ directory) rather than a build error.
	recordPath := filepath.Join(processStateDir(rt.StateRoot()), "ledger", fmt.Sprintf("%d.json", id))
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("the started process has no record file: %v", err)
	}
	rec := processRecordForTest(t, st, id)
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitForProcessSettled(t, rec)
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Fatalf("the killed process left its record file behind: %v", err)
	}
}

// processLedgerChildEnv points the child test below at the state directory it
// writes into; without it, that test body does nothing.
const processLedgerChildEnv = "FOREBRAIN_TEST_PROCESS_LEDGER_DIR"

// TestProcessLedgerChildRecords is the second harness process of the
// cross-harness test: its own OS process, writing its own share of the records
// through the product's writer.
func TestProcessLedgerChildRecords(t *testing.T) {
	dir := os.Getenv(processLedgerChildEnv)
	if dir == "" {
		t.Skip("driven by TestProcessLedgerKeepsEveryRecordAcrossHarnesses")
	}
	offset, err := strconv.Atoi(os.Getenv("FOREBRAIN_TEST_PROCESS_LEDGER_OFFSET"))
	if err != nil {
		t.Fatalf("offset: %v", err)
	}
	count, err := strconv.Atoi(os.Getenv("FOREBRAIN_TEST_PROCESS_LEDGER_COUNT"))
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	for i := 0; i < count; i++ {
		rec := processLedgerRecord{
			ID: offset + i, PID: 1, Command: "sleep 1", SessionID: "sess-1", HarnessPID: os.Getpid(),
		}
		if err := writeProcessLedgerRecord(dir, rec); err != nil {
			t.Fatalf("record %d: %v", rec.ID, err)
		}
	}
}

// TestProcessLedgerKeepsEveryRecordAcrossHarnesses is the lost update this
// change removes: harnesses sharing one state root write the ledger at the same
// moment, and every record must survive. With the pre-thread single document the
// last writer replaced the whole file (measured: 84 and 163 of 300 kept).
func TestProcessLedgerKeepsEveryRecordAcrossHarnesses(t *testing.T) {
	dir := processStateDir(t.TempDir())
	const harnesses = 6
	const perHarness = 50
	var wg sync.WaitGroup
	failures := make([]error, harnesses)
	for i := 0; i < harnesses; i++ {
		wg.Add(1)
		// No t.Fatalf inside the goroutine: it is not goroutine-safe.
		go func(i int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestProcessLedgerChildRecords$", "-test.timeout=2m")
			cmd.Env = append(os.Environ(),
				processLedgerChildEnv+"="+dir,
				// Ids start at 1: id 0 names no process, so the writer drops it.
				fmt.Sprintf("FOREBRAIN_TEST_PROCESS_LEDGER_OFFSET=%d", 1+i*perHarness),
				fmt.Sprintf("FOREBRAIN_TEST_PROCESS_LEDGER_COUNT=%d", perHarness),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				failures[i] = fmt.Errorf("harness %d: %v: %s", i, err, out)
			}
		}(i)
	}
	wg.Wait()
	for _, err := range failures {
		if err != nil {
			t.Fatalf("%v", err)
		}
	}
	want := harnesses * perHarness
	if records := readProcessLedger(dir); len(records) != want {
		t.Fatalf("the ledger holds %d records, want %d: lost %d", len(records), want, want-len(records))
	}
}

// legacyProcessLedgerDocument writes the ledger.json an older version left, and
// returns its path.
func legacyProcessLedgerDocument(t *testing.T, dir string, records ...processLedgerRecord) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(processLedgerFile{Processes: records})
	if err != nil {
		t.Fatal(err)
	}
	path := legacyProcessLedgerPath(dir)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestMigrateLegacyProcessLedgerKeepsEveryRecord covers the upgrade window: the
// one-document ledger becomes one file per process, and the document goes only
// after every record made it.
func TestMigrateLegacyProcessLedgerKeepsEveryRecord(t *testing.T) {
	dir := processStateDir(t.TempDir())
	path := legacyProcessLedgerDocument(t, dir,
		processLedgerRecord{ID: 1, PID: 111, StartToken: "t1", Command: "sleep 1", HarnessPID: 9001},
		processLedgerRecord{ID: 2, PID: 112, StartToken: "t2", Command: "sleep 2", HarnessPID: 9002},
	)
	migrateLegacyProcessLedger(dir)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the legacy document survived a complete migration: %v", err)
	}
	records := readProcessLedger(dir)
	if len(records) != 2 {
		t.Fatalf("the migration left %d records, want 2: %+v", len(records), records)
	}
	byID := map[int]processLedgerRecord{}
	for _, rec := range records {
		byID[rec.ID] = rec
	}
	if got := byID[2]; got.PID != 112 || got.StartToken != "t2" || got.HarnessPID != 9002 {
		t.Fatalf("migrated record 2 = %+v, want it whole", got)
	}
	// Migrating again is a no-op: the document is gone.
	migrateLegacyProcessLedger(dir)
	if records := readProcessLedger(dir); len(records) != 2 {
		t.Fatalf("a second migration changed the ledger: %+v", records)
	}
}

// TestReapOrphanProcessesMigratesTheLegacyDocument pins that the launch path
// itself migrates: the next launch reads per-record files, not the document.
func TestReapOrphanProcessesMigratesTheLegacyDocument(t *testing.T) {
	stateRoot := t.TempDir()
	dir := processStateDir(stateRoot)
	// The record names this process as its harness, so the reap leaves it be:
	// what is under test is the migration, not the kill.
	path := legacyProcessLedgerDocument(t, dir,
		processLedgerRecord{ID: 3, PID: 1, StartToken: "t3", Command: "sleep 3", HarnessPID: os.Getpid()},
	)
	if killed := ReapOrphanProcesses(stateRoot); len(killed) != 0 {
		t.Fatalf("the launch-path migration produced kills: %v", killed)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the launch path kept the legacy document: %v", err)
	}
	records := readProcessLedger(dir)
	if len(records) != 1 || records[0].ID != 3 {
		t.Fatalf("the launch path left %+v, want record 3", records)
	}
}

// TestReapOrphanProcessesSparesALiveHarness is the second half of the fix: a
// harness that is still running owns its background processes, so a new launch
// must not kill them. A record from an older version carries no harness start
// time; a live harness PID is all the evidence it can give, and it is enough.
func TestReapOrphanProcessesSparesALiveHarness(t *testing.T) {
	for _, tc := range []struct {
		name        string
		harnessTime bool
	}{
		{name: "record names the live harness", harnessTime: true},
		{name: "legacy record has no harness start time", harnessTime: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, tl, rt, projectDir := newProcessToolForTest(t)
			ctx := processTestContext(projectDir)
			started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			rec := processRecordForTest(t, st, processTestID(t, started))
			pid := rec.handle.PID()
			token, ok := safety.ProcessStartToken(pid)
			if !ok {
				t.Skip("this platform reports no process start time, so there is no reap to test")
			}
			// A live process standing in for the other harness.
			other := exec.Command("sleep", "30")
			if err := other.Start(); err != nil {
				t.Fatalf("start the stand-in harness: %v", err)
			}
			t.Cleanup(func() {
				_ = other.Process.Kill()
				_, _ = other.Process.Wait()
			})
			harnessToken, ok := safety.ProcessStartToken(other.Process.Pid)
			if !ok {
				t.Skip("this platform reports no process start time, so there is no reap to test")
			}
			written := processLedgerRecord{ID: rec.id, PID: pid, StartToken: token, Command: "sleep 30", SessionID: "sess-1", HarnessPID: other.Process.Pid}
			if tc.harnessTime {
				written.HarnessStartToken = harnessToken
			}
			if err := writeProcessLedgerRecord(processStateDir(rt.StateRoot()), written); err != nil {
				t.Fatalf("write the record: %v", err)
			}

			if killed := ReapOrphanProcesses(rt.StateRoot()); len(killed) != 0 {
				t.Fatalf("a live harness's process was killed: %v", killed)
			}
			if rec.handle.Exited() {
				t.Fatal("the live harness's process was ended by the reap")
			}
			recordPath := filepath.Join(processLedgerDir(processStateDir(rt.StateRoot())), fmt.Sprintf("%d.json", rec.id))
			if _, err := os.Stat(recordPath); err != nil {
				t.Fatalf("the live harness's record was dropped: %v", err)
			}
		})
	}
}

// waitForFileWithin polls for a path to appear: a background start returns
// before its command has run, so "the file exists" has to be waited for.
func waitForFileWithin(t *testing.T, path string, deadline time.Duration) {
	t.Helper()
	limit := time.Now().Add(deadline)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(limit) {
			t.Fatalf("file %s never appeared", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// `process start` is a second way to run a command, so it follows the same rule
// the shell tool does: plan mode is guidance, not a boundary, and the start runs
// under the session's own profile and approval policy (owner ruling
// 2026-11-30). Agent mode is unaffected, by the same code path.
func TestProcessStartInPlanModeRunsUngated(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	probe := filepath.Join(projectDir, "probe.txt")
	ctx := WithMode(processTestContext(projectDir), "plan")
	asked := 0
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		asked++
		return "act-ungated", true, nil
	})

	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "echo probe > " + testkit.ShellQuote(probe)}); err != nil {
		t.Fatalf("plan-mode process start was gated: %v", err)
	}
	if asked != 0 {
		t.Fatalf("plan-mode process start asked the operator %d times, want 0", asked)
	}
	waitForFileWithin(t, probe, 10*time.Second)
}

// A start whose wait is not a probe mode is rejected before any process exists:
// the old order started the command first and then dropped the id on the
// validation error, leaving an orphan and a port the retry would collide with.
func TestProcessStartRejectsInvalidWaitBeforeStarting(t *testing.T) {
	_, tl, rt, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	_, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: "sleep 30", WorkDir: projectDir, Wait: "bogus",
	})
	if err == nil {
		t.Fatal("a start with a bogus wait was accepted")
	}
	if !strings.Contains(err.Error(), "address") {
		t.Fatalf("the error does not point at address: %v", err)
	}
	listed, err := callProcess(t, tl, ctx, ProcessInput{Action: "list"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if count, _ := listed["count"].(float64); count != 0 {
		t.Fatalf("a rejected start left %v processes: %+v", count, listed)
	}
	entries, err := os.ReadDir(filepath.Join(rt.StateRoot(), "state", "process"))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("read the process state dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".log") {
			t.Fatalf("a rejected start reserved the log %s", entry.Name())
		}
	}
}

// startProcessWithWaitForTest starts `sleep 30` with the given wait and asserts
// it came back ready, killing the process when the test ends.
func startProcessWithWaitForTest(t *testing.T, tl *llm.Tool, ctx context.Context, projectDir, wait string) map[string]any {
	t.Helper()
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: "sleep 30", WorkDir: projectDir, Wait: wait, TimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	t.Cleanup(func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	})
	if ready, _ := started["ready"].(bool); !ready {
		t.Fatalf("wait %q was not split into mode and address: %+v", wait, started)
	}
	return started
}

// A wait written as tcp://host:port is split into the mode and the address
// instead of being lost to a validation error.
func TestProcessStartSplitsTCPURLWait(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	startProcessWithWaitForTest(t, tl, ctx, projectDir, "tcp://"+listener.Addr().String())
}

// The tcp:host:port shape is split the same way.
func TestProcessStartSplitsTCPColonWait(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	startProcessWithWaitForTest(t, tl, ctx, projectDir, "tcp:"+listener.Addr().String())
}

// A bare host:port in wait is a tcp probe of that address.
func TestProcessStartSplitsBareHostPortWait(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	startProcessWithWaitForTest(t, tl, ctx, projectDir, listener.Addr().String())
}

// A full URL in wait is an http probe of that URL.
func TestProcessStartSplitsHTTPURLWait(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer server.Close()
	startProcessWithWaitForTest(t, tl, ctx, projectDir, server.URL)
}

// The wait action accepts the same compound shapes as a start with wait.
func TestProcessWaitActionSplitsCompoundWait(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}()
	waited, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "wait", ID: id, Wait: "tcp://" + listener.Addr().String(), TimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if ready, _ := waited["ready"].(bool); !ready {
		t.Fatalf("a tcp:// target in wait was not split: %+v", waited)
	}
}

// A compound wait alongside an explicit address is a conflict, not a silent
// overwrite of the address the caller gave.
func TestProcessWaitRejectsTargetAndAddressTogether(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}()
	_, err = callProcess(t, tl, ctx, ProcessInput{
		Action: "wait", ID: id, Wait: "tcp://127.0.0.1:1", Address: "127.0.0.1:1", TimeoutMs: 5000,
	})
	if err == nil {
		t.Fatal("a compound wait with an explicit address was accepted")
	}
	if !strings.Contains(err.Error(), "address is already set") {
		t.Fatalf("the conflict error does not explain the address: %v", err)
	}
}

// The log probe still requires its pattern: normalising the wait shapes must
// not break the log branch.
func TestProcessWaitLogStillRequiresPattern(t *testing.T) {
	_, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	defer func() {
		_, _ = callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"})
	}()
	_, err = callProcess(t, tl, ctx, ProcessInput{Action: "wait", ID: id, Wait: "log", TimeoutMs: 5000})
	if err == nil {
		t.Fatal("a log wait with no pattern was accepted")
	}
	if !strings.Contains(err.Error(), "pattern is required") {
		t.Fatalf("the error does not ask for a pattern: %v", err)
	}
}

// --- plan 518: process exit notification -------------------------------------

// exitNoteRecorder is the exit port a test runtime installs: it records the
// facts the dispatcher would keep and, when asked, whether the process was
// already settled when the note was handed over.
type exitNoteRecorder struct {
	mu            sync.Mutex
	notes         []ProcessExitInfo
	settledAtHand []bool
	ledgerAtHand  []bool
	onNote        func(ProcessExitInfo)
}

func (r *exitNoteRecorder) record(info ProcessExitInfo) {
	if r.onNote != nil {
		r.onNote(info)
	}
	r.mu.Lock()
	r.notes = append(r.notes, info)
	r.mu.Unlock()
}

func (r *exitNoteRecorder) mark(settled, ledgerGone bool) {
	r.mu.Lock()
	r.settledAtHand = append(r.settledAtHand, settled)
	r.ledgerAtHand = append(r.ledgerAtHand, ledgerGone)
	r.mu.Unlock()
}

func (r *exitNoteRecorder) all() []ProcessExitInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProcessExitInfo(nil), r.notes...)
}

func newProcessExitHarness(t *testing.T) (*State, *llm.Tool, *AgentToolRuntime, *exitNoteRecorder, string) {
	t.Helper()
	st, tl, rt, projectDir := newProcessToolForTest(t)
	notes := &exitNoteRecorder{}
	rt.ProcessExitNote = notes.record
	return st, tl, rt, notes, projectDir
}

func waitForExitNotes(t *testing.T, notes *exitNoteRecorder, n int) []ProcessExitInfo {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := notes.all(); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d process exit note(s), got %d", n, len(notes.all()))
	return nil
}

// A natural exit hands the runtime's port one note with the facts the
// dispatcher needs: the process identity, the conversation and agent that
// started it, its log path and how it ended.
func TestProcessExitDeliversOneNoteWithTheFacts(t *testing.T) {
	st, tl, rt, notes, projectDir := newProcessExitHarness(t)
	ctx := WithConversationSessionID(WithProjectRoot(context.Background(), projectDir), "sess-exit")
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sh -c 'sleep 0.05; echo done'", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	rec := processRecordForTest(t, st, id)
	waitForProcessSettled(t, rec)
	got := waitForExitNotes(t, notes, 1)
	if len(got) != 1 {
		t.Fatalf("got %d notes for one exit, want 1", len(got))
	}
	note := got[0]
	if note.ID != id || note.PID <= 0 {
		t.Fatalf("note identity = id %d pid %d, want the started process", note.ID, note.PID)
	}
	if note.SessionID != "sess-exit" {
		t.Fatalf("note session = %q, want the starting conversation", note.SessionID)
	}
	if note.AgentKey != "" {
		t.Fatalf("note agent key = %q, want empty for the conversation's own agent", note.AgentKey)
	}
	if !strings.Contains(note.Command, "echo done") || note.LogPath == "" {
		t.Fatalf("note command/log = %q / %q", note.Command, note.LogPath)
	}
	if note.ExitCode != 0 || note.ExitSignal != 0 {
		t.Fatalf("note exit = code %d signal %d, want a clean exit", note.ExitCode, note.ExitSignal)
	}
	if note.StartedAtMS <= 0 || note.ExitedAtMS < note.StartedAtMS {
		t.Fatalf("note times = started %d exited %d", note.StartedAtMS, note.ExitedAtMS)
	}
	_ = rt
}

// The exit note is handed over only after the process is completely over: the
// watcher closes settled and drops the ledger record before the port runs, so
// a caller waiting on settled never waits on any wake work.
func TestProcessExitNoteComesAfterSettledAndLedgerCleanup(t *testing.T) {
	st, tl, rt, notes, projectDir := newProcessExitHarness(t)
	ledgerPath := func(id int) string {
		return filepath.Join(processStateDir(rt.StateRoot()), "ledger", fmt.Sprintf("%d.json", id))
	}
	notes.onNote = func(info ProcessExitInfo) {
		closed := false
		if rec, ok := st.processRegistryFor().get(info.ID); ok {
			select {
			case <-rec.settled:
				closed = true
			default:
			}
		}
		_, statErr := os.Stat(ledgerPath(info.ID))
		notes.mark(closed, os.IsNotExist(statErr))
	}
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sh -c 'sleep 0.05; echo done'", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	waitForExitNotes(t, notes, 1)
	notes.mu.Lock()
	settledClosed, ledgerGone := notes.settledAtHand[0], notes.ledgerAtHand[0]
	notes.mu.Unlock()
	if !settledClosed {
		t.Fatal("the exit note was handed over before settled was closed")
	}
	if !ledgerGone {
		t.Fatal("the exit note was handed over before the ledger record was removed")
	}
}

// The ready→release race, both orders, driven deterministically through the
// registry's own state machine: an exit that lands while a wait is claimed is
// kept for the wait's release, and an exit that lands after the wait released
// its claim with nothing observed is still queued. Neither order may lose the
// note or queue it twice.
func TestProcessExitStateMachineKeepsTheExitAcrossWaitOrders(t *testing.T) {
	res := safety.CommandResult{ExitCode: 3}
	newRec := func(st *State, id int) *processRecord {
		rec := &processRecord{id: id, startedAt: time.Now(), settled: make(chan struct{})}
		st.processRegistryFor().add(rec)
		return rec
	}

	t.Run("wait ends before the exit", func(t *testing.T) {
		st := NewState(t.TempDir())
		reg := st.processRegistryFor()
		rec := newRec(st, 1)
		reg.beginWait(rec)
		if _, ok := reg.finishWait(rec, false); ok {
			t.Fatal("a wait that ended with nothing observed produced a note")
		}
		info, ok := reg.observeExit(rec, res, time.Now())
		if !ok {
			t.Fatal("the exit after the wait ended was dropped")
		}
		if info.ID != 1 || info.ExitCode != 3 {
			t.Fatalf("note = %+v, want the exit facts", info)
		}
		if _, again := reg.observeExit(rec, res, time.Now()); again {
			t.Fatal("the same exit produced a second note")
		}
	})

	t.Run("exit lands while the wait is claimed", func(t *testing.T) {
		st := NewState(t.TempDir())
		reg := st.processRegistryFor()
		rec := newRec(st, 2)
		reg.beginWait(rec)
		if _, ok := reg.observeExit(rec, res, time.Now()); ok {
			t.Fatal("the watcher handed out a note while a wait owned the exit")
		}
		info, ok := reg.finishWait(rec, false)
		if !ok {
			t.Fatal("the exit observed during the wait was lost when the wait ended without reporting it")
		}
		if info.ID != 2 || info.ExitCode != 3 {
			t.Fatalf("note = %+v, want the exit facts", info)
		}
	})

	t.Run("wait reports the exit itself", func(t *testing.T) {
		st := NewState(t.TempDir())
		reg := st.processRegistryFor()
		rec := newRec(st, 3)
		reg.beginWait(rec)
		reg.observeExit(rec, res, time.Now())
		if _, ok := reg.finishWait(rec, true); ok {
			t.Fatal("a wait that reported exited:true also produced a wake note")
		}
		if st.ClaimProcessExitDelivery(3) {
			t.Fatal("a suppressed exit could still be claimed for delivery")
		}
	})

	t.Run("kill while claimed suppresses the exit", func(t *testing.T) {
		st := NewState(t.TempDir())
		reg := st.processRegistryFor()
		rec := newRec(st, 4)
		reg.beginWait(rec)
		reg.suppressExit(rec)
		reg.observeExit(rec, res, time.Now())
		if _, ok := reg.finishWait(rec, false); ok {
			t.Fatal("a killed process produced a wake note")
		}
	})
}

// The dispatcher's claim is the point kill and wait-exited compete on: a
// claimed exit stops being claimable, a failed delivery releases the claim for
// a retry, and a suppression or kill landing after the claim cannot produce a
// second notification.
func TestProcessExitDeliveryClaimLinearizesSuppression(t *testing.T) {
	st := NewState(t.TempDir())
	reg := st.processRegistryFor()
	rec := &processRecord{id: 7, startedAt: time.Now(), settled: make(chan struct{})}
	reg.add(rec)
	if _, ok := reg.observeExit(rec, safety.CommandResult{ExitCode: 0}, time.Now()); !ok {
		t.Fatal("no note for a plain exit")
	}
	if !st.ClaimProcessExitDelivery(7) {
		t.Fatal("the first claim of an owed exit was refused")
	}
	if st.ClaimProcessExitDelivery(7) {
		t.Fatal("a second claim was granted while the first was in flight")
	}
	// A failed attempt releases the claim so the retry can take it again.
	st.FinishProcessExitDelivery(7, false)
	if !st.ClaimProcessExitDelivery(7) {
		t.Fatal("the retry claim after a failed delivery was refused")
	}
	// A kill landing after the claim is too late: the delivery in flight is
	// the only notification, and no second one can be claimed afterwards.
	reg.suppressExit(rec)
	st.FinishProcessExitDelivery(7, true)
	if st.ClaimProcessExitDelivery(7) {
		t.Fatal("a delivered exit could be claimed again")
	}
	if _, ok := reg.observeExit(rec, safety.CommandResult{ExitCode: 0}, time.Now()); ok {
		t.Fatal("the same exit was queued a second time")
	}
}

// A wait that sees the process exit reports it in its own answer: the exit is
// suppressed and no wake note is queued.
func TestProcessExitReportedByWaitSuppressesWake(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	ctx := processTestContext(projectDir)
	// sleep is started directly, the way the sibling tests start theirs: an
	// MSYS `sh -c` wrapper spawns two processes, and under a machine running
	// the whole suite that extra spawn once ate most of the wait budget — the
	// exit was real, the process just had not gotten there yet. The budget is
	// generous for the same reason; a wait that sees the exit returns long
	// before it.
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 0.15", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	waited, err := callProcess(t, tl, ctx, ProcessInput{Action: "wait", ID: id, Wait: "tcp", Address: "127.0.0.1:1", TimeoutMs: 15000})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if exited, _ := waited["exited"].(bool); !exited {
		t.Fatalf("wait did not report the exit: %+v", waited)
	}
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	if got := len(notes.all()); got != 0 {
		t.Fatalf("a wait that reported exited:true also produced %d wake note(s)", got)
	}
	if st.ClaimProcessExitDelivery(id) {
		t.Fatal("a wait-reported exit could still be claimed for delivery")
	}
}

// An explicit kill is the model's own decision: the kill card reports it, so
// no wake note is queued for the exit it caused.
func TestProcessKillSuppressesExitNote(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	if got := len(notes.all()); got != 0 {
		t.Fatalf("a killed process produced %d wake note(s)", got)
	}
	if st.ClaimProcessExitDelivery(id) {
		t.Fatal("a killed process could still be claimed for delivery")
	}
}

// A runner's teardown ends its background processes itself: those exits wake
// nobody.
func TestKillProcessesSuppressesExitNote(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	st.KillProcesses()
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	if got := len(notes.all()); got != 0 {
		t.Fatalf("a teardown-killed process produced %d wake note(s)", got)
	}
	if st.ClaimProcessExitDelivery(id) {
		t.Fatal("a teardown-killed process could still be claimed for delivery")
	}
}

// A cancelled start-with-wait answers with the live process's handle instead
// of an error — id, pid, log, running, cancelled — releases its wait claim,
// and the natural exit afterwards still wakes the conversation.
func TestProcessStartWithWaitCancelKeepsHandleAndStillWakes(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	marker := filepath.Join(projectDir, "release")
	command := fmt.Sprintf("sh -c 'while [ ! -f %q ]; do sleep 0.02; done; echo finished'", marker)
	ctx, cancel := context.WithCancel(processTestContext(projectDir))
	cancel()
	started, err := callProcess(t, tl, ctx, ProcessInput{
		Action: "start", Command: command, WorkDir: projectDir, Wait: "log", Pattern: "never-matches",
	})
	if err != nil {
		t.Fatalf("cancelled start-with-wait returned an error instead of the handle: %v", err)
	}
	id := processTestID(t, started)
	if cancelled, _ := started["cancelled"].(bool); !cancelled {
		t.Fatalf("cancelled start-with-wait carries no cancelled flag: %+v", started)
	}
	if running, _ := started["running"].(bool); !running {
		t.Fatalf("cancelled start-with-wait swallowed the running process: %+v", started)
	}
	if started["log"] == "" || started["command"] == "" {
		t.Fatalf("cancelled start-with-wait lost the handle fields: %+v", started)
	}
	if pid, _ := started["pid"].(float64); pid <= 0 {
		t.Fatalf("cancelled start-with-wait lost the pid: %+v", started)
	}
	if err := os.WriteFile(marker, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	got := waitForExitNotes(t, notes, 1)
	if got[0].ID != id || got[0].ExitCode != 0 {
		t.Fatalf("note = %+v, want the released process's clean exit", got[0])
	}
}

// ReadProcessLogTail keeps both bounds at once: at most maxBytes read by seek
// and at most maxLines returned, even on a log far larger than either.
func TestReadProcessLogTailBoundsBytesAndLines(t *testing.T) {
	dir := t.TempDir()
	if got := ReadProcessLogTail(filepath.Join(dir, "missing.log"), 64*1024, 40); got != "" {
		t.Fatalf("missing log tail = %q, want empty", got)
	}
	empty := filepath.Join(dir, "empty.log")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadProcessLogTail(empty, 64*1024, 40); got != "" {
		t.Fatalf("empty log tail = %q, want empty", got)
	}

	var big strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&big, "line-%04d %s\n", i, strings.Repeat("x", 80))
	}
	logPath := filepath.Join(dir, "big.log")
	if err := os.WriteFile(logPath, []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	tail := ReadProcessLogTail(logPath, 64*1024, 40)
	if len(tail) > 64*1024 {
		t.Fatalf("tail is %d bytes, want at most 64 KiB", len(tail))
	}
	if lines := strings.Count(tail, "\n") + 1; lines > 40 {
		t.Fatalf("tail carries %d lines, want at most 40", lines)
	}
	if !strings.HasSuffix(tail, "line-1999 "+strings.Repeat("x", 80)) {
		t.Fatalf("tail does not end at the last line: %q", tail[len(tail)-60:])
	}

	single := filepath.Join(dir, "single.log")
	if err := os.WriteFile(single, []byte(strings.Repeat("y", 100*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	longTail := ReadProcessLogTail(single, 64*1024, 40)
	if len(longTail) > 64*1024 {
		t.Fatalf("single-line tail is %d bytes, want at most 64 KiB", len(longTail))
	}
	if len(longTail) == 0 {
		t.Fatal("a single line longer than the window was dropped entirely")
	}
}

// RunningProcessSessions answers only conversations with a live process: an
// exited one leaves the set.
func TestRunningProcessSessionsTracksLiveProcessesOnly(t *testing.T) {
	st, tl, _, _, projectDir := newProcessExitHarness(t)
	ctx := WithConversationSessionID(WithProjectRoot(context.Background(), projectDir), "sess-live")
	if got := st.RunningProcessSessions(); len(got) != 0 {
		t.Fatalf("empty state reports running sessions: %v", got)
	}
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	if got := st.RunningProcessSessions(); !got["sess-live"] {
		t.Fatalf("running sessions = %v, want sess-live", got)
	}
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: id, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if got := st.RunningProcessSessions(); got["sess-live"] {
		t.Fatalf("an exited process still counts as running: %v", got)
	}
}

// A start that carries a readiness wait claims the exit decision in the same
// locked step that installs the record — before the watcher goroutine exists
// (plan 518 revision). A fast-exiting command's watcher therefore never sees
// waitClaimed false and never queues a note the start's own wait is about to
// suppress by reporting exited:true. A plain start keeps the old path.
func TestProcessStartWithWaitClaimsTheExitAtomicallyWithTheRecord(t *testing.T) {
	st := NewState(t.TempDir())
	reg := st.processRegistryFor()
	res := safety.CommandResult{ExitCode: 0}

	waitRec := &processRecord{id: 1, startedAt: time.Now(), settled: make(chan struct{})}
	reg.addStarted(waitRec, true)
	reg.mu.Lock()
	claimed := waitRec.waitClaimed
	reg.mu.Unlock()
	if !claimed {
		t.Fatal("addStarted with a wait did not claim the exit in the step that installed the record")
	}
	// A watcher observing the exit while the wait is still running keeps it
	// for the wait, never handing it to the port.
	if _, ok := reg.observeExit(waitRec, res, time.Now()); ok {
		t.Fatal("the watcher handed out a note for a start-with-wait record before its wait returned")
	}
	// When that wait reports exited:true the wake is suppressed and the
	// dispatcher's claim is refused.
	if _, ok := reg.finishWait(waitRec, true); ok {
		t.Fatal("a start-with-wait that reported exited:true also produced a wake note")
	}
	if st.ClaimProcessExitDelivery(1) {
		t.Fatal("a wait-reported exit was still claimable for delivery")
	}

	plainRec := &processRecord{id: 2, startedAt: time.Now(), settled: make(chan struct{})}
	reg.addStarted(plainRec, false)
	reg.mu.Lock()
	plainClaimed := plainRec.waitClaimed
	reg.mu.Unlock()
	if plainClaimed {
		t.Fatal("a plain start claimed the exit decision")
	}
	if _, ok := reg.observeExit(plainRec, res, time.Now()); !ok {
		t.Fatal("a plain start's exit was not queued")
	}
}

// A start with a readiness wait on a process that has already exited reports
// exited:true in its own result and wakes nobody — repeated, because the
// process may already be reaped before the watcher goroutine is even scheduled.
func TestProcessStartWithWaitReportingExitNeverWakes(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	ctx := processTestContext(projectDir)
	for i := 0; i < 20; i++ {
		started, err := callProcess(t, tl, ctx, ProcessInput{
			Action: "start", Command: "sh -c 'exit 0'", WorkDir: projectDir,
			Wait: "log", Pattern: "never-matches",
		})
		if err != nil {
			t.Fatalf("iteration %d: start-with-wait: %v", i, err)
		}
		if exited, _ := started["exited"].(bool); !exited {
			t.Fatalf("iteration %d: wait result = %+v, want exited:true", i, started)
		}
		id := processTestID(t, started)
		waitForProcessSettled(t, processRecordForTest(t, st, id))
		if got := len(notes.all()); got != 0 {
			t.Fatalf("iteration %d: a wait that reported exited:true woke the conversation (%d note(s))", i, got)
		}
		if st.ClaimProcessExitDelivery(id) {
			t.Fatalf("iteration %d: a wait-reported exit remained claimable for delivery", i)
		}
	}
}

// The UI change hook (plan 654) fires once per start and once per observed
// exit — including a suppressed exit (kill/teardown), which still flips
// Running. It runs outside the registry mutex: the hook here takes the
// running-only snapshot, which locks the registry again, so a hook invoked
// under the lock would deadlock this test.
func TestProcessChangeHookFiresOnStartAndExit(t *testing.T) {
	st := NewState(t.TempDir())
	calls := 0
	st.SetProcessChangeHook(func() {
		calls++
		_ = st.BackgroundProcesses()
	})
	reg := st.processRegistryFor()
	res := safety.CommandResult{ExitCode: 0}

	rec := &processRecord{id: 1, handle: &safety.ProcessHandle{}, startedAt: time.Now(), settled: make(chan struct{})}
	reg.addStarted(rec, false)
	if calls != 1 {
		t.Fatalf("hook calls after start = %d, want 1", calls)
	}
	if _, ok := reg.observeExit(rec, res, time.Now()); !ok {
		t.Fatal("a plain start's exit was not queued")
	}
	if calls != 2 {
		t.Fatalf("hook calls after exit = %d, want 2", calls)
	}

	// The kill path: suppress the wake first, then the watcher observes the
	// exit. No note is handed over, but the UI still hears about it.
	killed := &processRecord{id: 2, handle: &safety.ProcessHandle{}, startedAt: time.Now(), settled: make(chan struct{})}
	reg.add(killed)
	reg.suppressExit(killed)
	if _, ok := reg.observeExit(killed, res, time.Now()); ok {
		t.Fatal("a suppressed exit produced a wake note")
	}
	if calls != 3 {
		t.Fatalf("hook calls after suppressed exit = %d, want 3", calls)
	}
}

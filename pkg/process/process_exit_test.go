// The process-exit wake (plan 518): a background process that exits on its
// own reaches the conversation that started it as a reliable work signal —
// steered into a moving turn, or woken as a turn of its own when the
// conversation is idle. These are the real-Environment reproductions: a real
// Open, a real runner, a scripted fake provider and a fake surface whose Wake
// counts the turns the dispatcher asked for.
package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// exitWakeService is the turn service the exit tests submit through: the real
// process executor over the opened Environment, the same path a surface's
// turn takes.
func exitWakeService(env *Environment) *turn.Service {
	return turn.New(
		turn.WithSessionStore(env.deps().SessionStore),
		turn.WithForegroundLocker(env.Foreground),
		turn.WithRunExecutor(env.NewRunExecutor("webchat", RunExecutorOptions{})),
	)
}

// TestProcessExitStartsANewTurnAfterOriginTurnEnds is the plan-518
// reproduction: a short background process is started by a turn, the turn
// finishes, the process exits on its own, and the conversation must be woken
// with a new turn carrying the exit note (bounded tail included). Before the
// port and dispatcher exist the exit watcher only releases the log, so no wake
// ever arrives and this test fails.
func TestProcessExitStartsANewTurnAfterOriginTurnEnds(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	env, _ := envWithScriptedLLM(t, []scriptedReply{
		{toolName: "process", toolArgs: `{"action":"start","command":"sh -c 'sleep 0.3; echo process-exit-repro'"}`},
		{text: "started the background job"},
		{text: "continued after the process exited"},
	})
	ctx := context.Background()
	view := &peerTestView{}
	stop := env.StartPeers(ctx, view.surface("gateway", nil))
	t.Cleanup(stop)

	ensureExecutorSession(t, env, "sess-exit-main")
	out, err := exitWakeService(env).Submit(ctx, turn.TurnRequest{
		SessionID: "sess-exit-main",
		UserText:  "start the background job",
	}, &collectingSink{})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if out.Status != turn.TurnCompleted {
		t.Fatalf("origin turn status = %q (err %v), want completed", out.Status, out.Error)
	}

	waitFor(t, "the process exit wake", func() bool { return view.wakeCount() == 1 })
	view.mu.Lock()
	prompt := view.wakes[0]
	view.mu.Unlock()
	if prompt.SessionID != "sess-exit-main" {
		t.Fatalf("woke %q, want the conversation that started the process", prompt.SessionID)
	}
	if prompt.Origin != state.MessageOriginProcess {
		t.Fatalf("wake origin = %q, want %q", prompt.Origin, state.MessageOriginProcess)
	}
	if !strings.Contains(prompt.Text, "process-exit-repro") {
		t.Fatalf("wake text carries no bounded tail of the process output: %q", prompt.Text)
	}
	if !strings.HasPrefix(prompt.MsgID, "process-exit:") {
		t.Fatalf("wake message id = %q, want the process-exit delivery id", prompt.MsgID)
	}
}

// An exit note is work the conversation is owed — it started the process and is
// waiting for the result — so the prompt carries BackgroundWork (plan 522 B1):
// a terminal showing another conversation runs it off screen instead of
// dropping the note.
func TestProcessExitPromptCarriesBackgroundWork(t *testing.T) {
	prompt := processExitPrompt(tool.ProcessExitInfo{
		ID: 7, Command: "sleep 1", SessionID: "sess-bg", ExitCode: 0,
	}, "sess-bg")
	if !prompt.BackgroundWork {
		t.Fatalf("the exit note prompt carries BackgroundWork=false: %+v", prompt)
	}
	if prompt.Origin != state.MessageOriginProcess || prompt.SessionID != "sess-bg" {
		t.Fatalf("exit note prompt = %+v, want the process origin on its own conversation", prompt)
	}
	// A plain peer note is not background work: only the prompt's producer says
	// so, which is why the field is carried rather than inferred from an origin.
	if (PeerPrompt{}).BackgroundWork {
		t.Fatal("an unset prompt must not claim background work")
	}
}

// TestProcessExitFromPooledRunnerWakesTheConversation is the same repro on a
// project runner: a conversation bound to a registered project runs on the
// pool's runner, whose construction builds its own run.Deps. Only that runner's
// tool state can claim and deliver the exit, so with the port copied only onto
// the base runner no wake arrives and this test fails.
func TestProcessExitFromPooledRunnerWakesTheConversation(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	env, _ := envWithScriptedLLM(t, []scriptedReply{
		{toolName: "process", toolArgs: `{"action":"start","command":"sh -c 'sleep 0.3; echo pooled-exit-repro'"}`},
		{text: "started the background job on the project runner"},
		{text: "continued after the pooled process exited"},
	})
	ctx := context.Background()
	projects := state.NewProjectStore(env.SQL, env.deps().AgentName)
	projectRoot := t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "pooled-exit", Root: projectRoot})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	ensureExecutorSession(t, env, "sess-exit-pooled")
	if err := projects.BindSession(ctx, "sess-exit-pooled", proj.ID); err != nil {
		t.Fatalf("bind session: %v", err)
	}
	view := &peerTestView{}
	stop := env.StartPeers(ctx, view.surface("gateway", nil))
	t.Cleanup(stop)

	out, err := exitWakeService(env).Submit(ctx, turn.TurnRequest{
		SessionID: "sess-exit-pooled",
		UserText:  "start the background job on the project runner",
	}, &collectingSink{})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if out.Status != turn.TurnCompleted {
		t.Fatalf("origin turn status = %q (err %v), want completed", out.Status, out.Error)
	}
	bound, ok := env.BoundRunnerForSession(ctx, "sess-exit-pooled")
	if !ok || bound == nil || bound == env.Runner {
		t.Fatalf("session did not run on a pooled project runner (ok=%v runner=%p base=%p)", ok, bound, env.Runner)
	}
	if bound.Tools() == nil || bound.Tools() == env.Runner.Tools() {
		t.Fatal("the pooled runner shares the base runner's tool state; the exit port was not copied into its own state")
	}
	// The display port is a property of this process too: a pooled runner that
	// drops it leaves its subagents' peer letters and process-exit notes
	// without the structured fields their views draw (plans 518/519).
	if bound.Deps == nil || bound.Deps.PeerDisplay == nil {
		t.Fatal("the pooled runner carries no display port: its subagents' peer and process-exit deliveries drop their structured fields")
	}
	logPath := filepath.Join(t.TempDir(), "pooled-exit.log")
	if err := os.WriteFile(logPath, []byte("pooled-exit-repro\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	note := ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 7, PID: 1, Command: "job", SessionID: "sess-exit-pooled",
		LogPath: logPath, ExitCode: 3,
	})
	display, ok := bound.Deps.PeerDisplay.DescribeProcessExit(note)
	if !ok {
		t.Fatal("the pooled runner's display port refused its own process exit note")
	}
	if !display.Failed || display.ExitCode != 3 || display.ExitSignal != 0 ||
		!strings.Contains(display.Body, "`job`\n3") || !strings.Contains(display.Body, "pooled-exit-repro") {
		t.Fatalf("pooled display process exit = %+v, want the note's exit facts and output", display)
	}
	if _, ok := bound.Deps.PeerDisplay.DescribeProcessExit("hello"); ok {
		t.Fatal("the pooled display port read plain text as a process exit note")
	}
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go"})
	fromName, body, mark, tone, ok := bound.Deps.PeerDisplay.Describe(envelope)
	wantMark, wantTone := PeerMark(fromName, "")
	if !ok || fromName != "builder" || body != "please review a.go" || mark != wantMark || tone != wantTone {
		t.Fatalf("pooled display peer letter = (%q, %q, %q, %d, %v), want the sender identity read through the port",
			fromName, body, mark, tone, ok)
	}

	waitFor(t, "the pooled process exit wake", func() bool { return view.wakeCount() == 1 })
	view.mu.Lock()
	prompt := view.wakes[0]
	view.mu.Unlock()
	if prompt.Origin != state.MessageOriginProcess {
		t.Fatalf("wake origin = %q, want %q", prompt.Origin, state.MessageOriginProcess)
	}
	if !strings.Contains(prompt.Text, "pooled-exit-repro") {
		t.Fatalf("wake text carries no bounded tail: %q", prompt.Text)
	}
	var _ *run.Runner = bound
}

// pooledDeliveryProbe captures the run events a pooled runner publishes, so a
// test can read the subagent_input_delivered payload its view draws from.
type pooledDeliveryProbe struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (p *pooledDeliveryProbe) Publish(_ context.Context, evt event.RunEvent) error {
	p.mu.Lock()
	p.events = append(p.events, evt)
	p.mu.Unlock()
	return nil
}

func (p *pooledDeliveryProbe) deliveredCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, evt := range p.events {
		if evt.Type == event.RunEventSubagentInputDelivered {
			n++
		}
	}
	return n
}

func (p *pooledDeliveryProbe) inputDelivered() []event.SubagentInputDeliveredPayload {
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

// A process exit note steered into a subagent of a pooled project runner
// reaches that subagent's view with the exit facts the view draws (plans
// 518/519): the pooled runner's subagent factory reads the note through the
// display port copied from the base Deps. Without the copy the payload carried
// the origin and text alone, with none of ProcessExitBody/Failed/Code/Signal.
func TestSubagentProcessExitDeliveryThroughThePooledRunnerCarriesTheDisplayFields(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	env, _ := envWithScriptedLLM(t, []scriptedReply{{text: "ok"}})
	ctx := context.Background()
	projects := state.NewProjectStore(env.SQL, env.deps().AgentName)
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "pooled-display", Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	const (
		conv   = "sess-pooled-display"
		taskID = "task-pooled-display"
	)
	worker := "main:" + conv + ":worker:00000000-0000-0000-0000-0000000006b1"
	ensureExecutorSession(t, env, conv)
	if err := projects.BindSession(ctx, conv, proj.ID); err != nil {
		t.Fatalf("bind session: %v", err)
	}
	pooled := env.RunnerForSession(ctx, conv)
	if pooled == nil || pooled == env.Runner {
		t.Fatalf("session did not resolve to a pooled project runner (runner=%p base=%p)", pooled, env.Runner)
	}
	if pooled.Deps == nil || pooled.Deps.PeerDisplay == nil {
		t.Fatal("the pooled runner carries no display port: a subagent's process-exit delivery drops its structured fields")
	}
	exec := &blockingSubagentExecutor{entered: make(chan struct{}), release: make(chan struct{})}
	pooled.SubagentExecutor = exec
	probe := &pooledDeliveryProbe{}
	pooled.Events = probe

	if err := env.deps().SessionStore.EnsureAt(ctx, worker, worker, state.SessionBirth{
		Source: state.SessionSourceSubagent, ParentSessionID: conv,
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.AppendHistory(env.deps().WorkspaceRoot, agent.HistoryEntry{
		TaskID: taskID, RunID: "seed-pooled-display-run", ParentRunID: "parent-1", SessionID: conv,
		WorkerSessionID: worker, Task: "work", Status: agent.StatusOK, AgentType: "general-purpose",
		AgentKind: "typed", RuntimeKind: "typed_subagent", Continuable: true, StartedAt: 10, UpdatedAt: 20,
	}); err != nil {
		t.Fatalf("seed channel record: %v", err)
	}
	if err := run.StartSubagentAutoContinue(ctx, pooled, run.SubagentSurface{}, conv, taskID, run.Input{
		Text: "continue the task", Parts: []llm.ContentPart{llm.Text("continue the task")},
	}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	select {
	case <-exec.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the subagent execution never entered its executor")
	}
	t.Cleanup(func() {
		select {
		case <-exec.release:
		default:
			close(exec.release)
		}
	})
	if !run.PauseSubagent(pooled, conv, taskID) {
		t.Fatal("PauseSubagent = false on a running subagent")
	}
	// The first attempt is already paused, so the resumed one answers at once.
	close(exec.release)

	logPath := filepath.Join(t.TempDir(), "pooled-display.log")
	if err := os.WriteFile(logPath, []byte("boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	note := ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 7, PID: 1, Command: "job", SessionID: conv,
		LogPath: logPath, ExitCode: 3,
	})
	if _, err := run.SteerLiveSubagent(pooled, conv, taskID, run.Input{
		Parts:  []llm.ContentPart{llm.Text(note)},
		Origin: state.MessageOriginProcess,
	}); err != nil {
		t.Fatalf("steer the exit note into the subagent: %v", err)
	}
	waitFor(t, "the subagent's delivered payload", func() bool { return probe.deliveredCount() == 1 })
	waitFor(t, "the subagent execution to end", func() bool { return !run.SubagentRunning(pooled, conv, taskID) })

	delivered := probe.inputDelivered()
	if len(delivered) != 1 {
		t.Fatalf("subagent_input_delivered published %d times, want 1: %#v", len(delivered), delivered)
	}
	if delivered[0].Origin != state.MessageOriginProcess {
		t.Fatalf("delivered payload origin = %q, want %q", delivered[0].Origin, state.MessageOriginProcess)
	}
	if !delivered[0].ProcessExitFailed || delivered[0].ProcessExitCode != 3 || delivered[0].ProcessExitSignal != 0 ||
		!strings.Contains(delivered[0].ProcessExitBody, "`job`\n3") ||
		!strings.Contains(delivered[0].ProcessExitBody, "boom") {
		t.Fatalf("delivered payload process fields = (%q, %v, %d, %d), want what the pooled runner's display port derived",
			delivered[0].ProcessExitBody, delivered[0].ProcessExitFailed, delivered[0].ProcessExitCode, delivered[0].ProcessExitSignal)
	}
	if delivered[0].FromName != "" || delivered[0].PeerBody != "" || delivered[0].PeerMark != "" || delivered[0].PeerTone != 0 {
		t.Fatalf("a process note travelled as a peer letter: %#v", delivered[0])
	}
}

// --- the dispatcher's own contract (plan 518 step 5) -------------------------

// exitHarness drives the exit dispatcher against a real opened Environment:
// the base runner owns a real tool state, and the test starts real processes
// in it so the dispatcher's claim runs against real registry records.
type exitHarness struct {
	t       *testing.T
	env     *Environment
	st      *tool.State
	tl      *llm.Tool
	project string
}

func newExitHarness(t *testing.T) *exitHarness {
	t.Helper()
	env, _ := envWithScriptedLLM(t, []scriptedReply{{text: "ok"}})
	st := env.Runner.Tools()
	if st == nil {
		t.Fatal("the opened runner has no tool state")
	}
	workspace := strings.TrimSpace(env.deps().WorkspaceRoot)
	if workspace == "" {
		workspace = filepath.Join(env.Root, "workspace")
	}
	rt := &tool.AgentToolRuntime{
		Home: env.Root, WorkspaceRoot: workspace,
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	}
	tl, err := tool.NewProcessTool(st, rt)
	if err != nil {
		t.Fatalf("process tool: %v", err)
	}
	return &exitHarness{t: t, env: env, st: st, tl: tl, project: t.TempDir()}
}

func (h *exitHarness) ctx(sessionID, agentKey string) context.Context {
	ctx := tool.WithConversationSessionID(tool.WithProjectRoot(context.Background(), h.project), sessionID)
	if strings.TrimSpace(agentKey) != "" {
		ctx = tool.WithHookAgentID(ctx, agentKey)
	}
	return ctx
}

// start runs a real background process through the process tool over the
// opened runner's state and returns its id.
func (h *exitHarness) start(command, sessionID, agentKey string) int {
	h.t.Helper()
	raw, err := json.Marshal(map[string]any{"action": "start", "command": command, "work_dir": h.project})
	if err != nil {
		h.t.Fatal(err)
	}
	res, err := h.tl.Handle(h.ctx(sessionID, agentKey), string(raw))
	if err != nil {
		h.t.Fatalf("process start: %v", err)
	}
	text, _ := res.(string)
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		h.t.Fatalf("start payload %q: %v", text, err)
	}
	id, _ := payload["id"].(float64)
	if id <= 0 {
		h.t.Fatalf("start returned no process id: %s", text)
	}
	return int(id)
}

func (h *exitHarness) kill(id int) {
	h.t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": "kill", "id": id, "reason": "test cleanup"})
	if _, err := h.tl.Handle(h.ctx("kill", ""), string(raw)); err != nil {
		h.t.Fatalf("process kill: %v", err)
	}
}

func (h *exitHarness) exitInfo(id int, sessionID, agentKey string) tool.ProcessExitInfo {
	return tool.ProcessExitInfo{
		ID: id, PID: 1, Command: "sleep 30", SessionID: sessionID, AgentKey: agentKey,
		LogPath:  filepath.Join(h.project, fmt.Sprintf("%d.log", id)),
		ExitCode: 0, StartedAtMS: 1, ExitedAtMS: 2,
	}
}

// scriptedExitSurface is a PeerSurface whose Wake the test scripts: it can
// fail its first attempts, and it can hold the first wake on gates so a test
// can observe what happens while a delivery is in flight.
type scriptedExitSurface struct {
	mu         sync.Mutex
	wakes      []PeerPrompt
	attempts   int
	failFirst  int
	blockFirst bool
	blocked    bool

	entered chan struct{}
	release chan struct{}
}

func (s *scriptedExitSurface) Wake(ctx context.Context, p PeerPrompt) error {
	s.mu.Lock()
	s.attempts++
	attempt := s.attempts
	fail := attempt <= s.failFirst
	block := s.blockFirst && !s.blocked
	if block {
		s.blocked = true
	}
	s.mu.Unlock()
	if fail {
		return errors.New("scripted wake failure")
	}
	if block {
		select {
		case s.entered <- struct{}{}:
		default:
		}
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	s.wakes = append(s.wakes, p)
	s.mu.Unlock()
	return nil
}

func (s *scriptedExitSurface) surface() PeerSurface {
	return PeerSurface{
		Kind:    "gateway",
		Publish: func(context.Context, string, string, string, any) error { return nil },
		Wake:    s.Wake,
	}
}

func (s *scriptedExitSurface) wakeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.wakes)
}

func (s *scriptedExitSurface) wakeTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.wakes))
	for _, wake := range s.wakes {
		out = append(out, wake.Text)
	}
	return out
}

func (s *scriptedExitSurface) attemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

func exitDrained(t *testing.T, d *processExitDispatcher, sessionID string) func() bool {
	t.Helper()
	return func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.queues[sessionID]) == 0 && !d.workers[sessionID]
	}
}

// Same-session exits are delivered in FIFO order by one worker, while another
// session's exit is delivered by its own worker in parallel: a blocked wake in
// one conversation holds only that conversation's queue.
func TestProcessExitDispatcherKeepsFIFOAndSeparatesSessions(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{blockFirst: true, entered: make(chan struct{}, 1), release: make(chan struct{})}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()

	id1 := h.start("sleep 30", "sess-fifo", "")
	id2 := h.start("sleep 30", "sess-fifo", "")
	id3 := h.start("sleep 30", "sess-other", "")

	d.Enqueue(h.exitInfo(id1, "sess-fifo", ""))
	select {
	case <-view.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first wake never started")
	}
	d.Enqueue(h.exitInfo(id2, "sess-fifo", ""))
	d.Enqueue(h.exitInfo(id3, "sess-other", ""))
	waitFor(t, "the other session's wake while the first is blocked", func() bool { return view.wakeCount() == 1 })
	if got := view.wakeTexts()[0]; !strings.Contains(got, fmt.Sprintf("Background process %d exited", id3)) {
		t.Fatalf("the parallel wake is not the other session's exit: %q", got)
	}
	close(view.release)
	waitFor(t, "the queued FIFO wakes", func() bool { return view.wakeCount() == 3 })
	texts := view.wakeTexts()
	first := strings.Index(texts[1], fmt.Sprintf("Background process %d exited", id1))
	second := strings.Index(texts[2], fmt.Sprintf("Background process %d exited", id2))
	if first < 0 || second < 0 {
		t.Fatalf("the FIFO wakes are not the two queued exits in order: %q", texts)
	}
	waitFor(t, "the FIFO session's worker to drain", exitDrained(t, d, "sess-fifo"))
}

// A run of this process that is winding down is temporarily busy: the note
// stays queued, no wake races the finishing run, and the note is delivered
// once the run is over.
func TestProcessExitDispatcherRetriesAFinishingRunUntilItEnds(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-finishing-exit"
	id := h.start("sleep 30", sessionID, "")

	queue := h.env.Control.SessionQueue(sessionID)
	queue.Attach(run.NewTurnInputRuntime())
	if !h.env.Control.TrackRuntime("run-finishing", sessionID, func() {}, queue.Runtime()) {
		t.Fatal("the test run was not tracked")
	}
	if !h.env.Control.Cancel("run-finishing", context.Canceled) {
		t.Fatal("the test run was not cancelled into Finishing")
	}
	busy := make(chan struct{}, 8)
	d.onAttempt = func(_ string, _ tool.ProcessExitInfo, delivered, retry bool) {
		if !delivered && retry {
			select {
			case busy <- struct{}{}:
			default:
			}
		}
	}
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	select {
	case <-busy:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery attempt while the run was finishing")
	}
	if got := view.attemptCount(); got != 0 {
		t.Fatalf("a finishing run was woken as well (%d wake attempt(s))", got)
	}
	h.env.Control.Finish("run-finishing")
	waitFor(t, "the wake after the run finished", func() bool { return view.wakeCount() == 1 })
	if got := view.attemptCount(); got != 1 {
		t.Fatalf("wake attempts = %d, want one wake after the finish", got)
	}
}

// A session busy in another surface is kept and retried: the note is not lost
// and is delivered as a turn of its own once the busy run ends.
func TestProcessExitDispatcherRetriesAnExternallyBusySession(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-busy-elsewhere"
	ctx := context.Background()
	if err := h.env.deps().SessionStore.Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	busyRun, err := h.env.deps().RunRT.CreateRun(ctx, sessionID, "another surface's turn")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// Parked on an approval: a live run regardless of the owner's lease.
	if err := h.env.deps().RunRT.SetStatus(ctx, busyRun.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatal(err)
	}
	id := h.start("sleep 30", sessionID, "")
	kept := make(chan struct{}, 8)
	d.onAttempt = func(_ string, _ tool.ProcessExitInfo, delivered, retry bool) {
		if !delivered && retry {
			select {
			case kept <- struct{}{}:
			default:
			}
		}
	}
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	select {
	case <-kept:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery attempt while the session was busy elsewhere")
	}
	if got := view.attemptCount(); got != 0 {
		t.Fatalf("a busy session was woken as well (%d wake attempt(s))", got)
	}
	if err := h.env.deps().RunRT.SetStatus(ctx, busyRun.ID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the wake once the busy run is done", func() bool { return view.wakeCount() == 1 })
}

// A wake that fails is retried, and the failed attempt released its in-flight
// claim so the retry could take it: the exit is delivered exactly once.
func TestProcessExitDispatcherRetriesAWakeFailureAndReleasesInFlight(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{failFirst: 1}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-wake-failure"
	id := h.start("sleep 30", sessionID, "")
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	waitFor(t, "the retried wake", func() bool { return view.wakeCount() == 1 })
	if got := view.attemptCount(); got != 2 {
		t.Fatalf("wake attempts = %d, want 2 (one failed, one retried)", got)
	}
	if h.st.ClaimProcessExitDelivery(id) {
		t.Fatal("the delivered exit could still be claimed for delivery")
	}
	waitFor(t, "the worker to drain", exitDrained(t, d, sessionID))
}

// One process exits once: enqueueing the same delivery id again — or a
// duplicate note under another session — never produces a second wake.
func TestProcessExitDispatcherDeduplicatesTheDeliveryID(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-dedup-exit"
	id := h.start("sleep 30", sessionID, "")
	info := h.exitInfo(id, sessionID, "")
	d.Enqueue(info)
	d.Enqueue(info)
	d.Enqueue(h.exitInfo(id, "sess-dedup-other", ""))
	waitFor(t, "the one wake", func() bool { return view.wakeCount() == 1 })
	waitFor(t, "the worker to drain", exitDrained(t, d, sessionID))
	if got := view.wakeCount(); got != 1 {
		t.Fatalf("wakes = %d, want 1 for one exit", got)
	}
	if got := view.attemptCount(); got != 1 {
		t.Fatalf("wake attempts = %d, want 1 for one exit", got)
	}
	d.mu.Lock()
	other := len(d.queues["sess-dedup-other"])
	d.mu.Unlock()
	if other != 0 {
		t.Fatalf("a duplicate delivery id was queued under another session (%d entries)", other)
	}
}

// A kill that lands before the claim cancels the delivery: the exit is dropped
// from the queue and nobody is woken.
func TestProcessExitDispatcherDropsAnExitKilledBeforeTheClaim(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-killed-before-claim"
	id := h.start("sleep 30", sessionID, "")
	h.kill(id)
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	waitFor(t, "the suppressed note to be dropped", exitDrained(t, d, sessionID))
	if got := view.attemptCount(); got != 0 {
		t.Fatalf("a killed process was woken (%d wake attempt(s))", got)
	}
}

// A wait that already told the model exited:true wins over the delivery: an
// exit note queued for the same process is dropped at the claim.
func TestProcessExitDispatcherDropsAnExitAWaitReported(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-wait-reported"
	id := h.start("sh -c 'sleep 0.05'", sessionID, "")
	raw, _ := json.Marshal(map[string]any{"action": "wait", "id": id, "wait": "tcp", "address": "127.0.0.1:1", "timeout_ms": 5000})
	res, err := h.tl.Handle(h.ctx(sessionID, ""), string(raw))
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	text, _ := res.(string)
	var waited map[string]any
	if err := json.Unmarshal([]byte(text), &waited); err != nil {
		t.Fatalf("wait payload %q: %v", text, err)
	}
	if exited, _ := waited["exited"].(bool); !exited {
		t.Fatalf("wait did not report the exit: %s", text)
	}
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	waitFor(t, "the wait-reported exit to be dropped", exitDrained(t, d, sessionID))
	if got := view.attemptCount(); got != 0 {
		t.Fatalf("an exit a wait already reported was woken (%d wake attempt(s))", got)
	}
}

// A claim that wins before a kill is the linearization point: the delivery in
// flight is the only notification and the later kill produces no second one.
func TestProcessExitDispatcherClaimBeforeKillDeliversOnce(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{blockFirst: true, entered: make(chan struct{}, 1), release: make(chan struct{})}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-claim-wins"
	id := h.start("sleep 30", sessionID, "")
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	select {
	case <-view.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the wake never started")
	}
	// The claim was taken before the wake began: killing the process now is
	// the losing half of the race.
	h.kill(id)
	close(view.release)
	waitFor(t, "the claimed delivery to finish", func() bool { return view.wakeCount() == 1 })
	waitFor(t, "the worker to drain", exitDrained(t, d, sessionID))
	if got := view.attemptCount(); got != 1 {
		t.Fatalf("wake attempts = %d, want 1 (the claimed delivery only)", got)
	}
	if h.st.ClaimProcessExitDelivery(id) {
		t.Fatal("the delivered exit could be claimed again")
	}
}

// A note queued before StartPeers wired the delivery table is kept and, once
// the table exists, kicked into delivery immediately.
func TestProcessExitDispatcherStartPeersDeliversANoteQueuedEarlier(t *testing.T) {
	h := newExitHarness(t)
	d := h.env.processExits()
	const sessionID = "sess-queued-before-peers"
	id := h.start("sleep 30", sessionID, "")
	attempted := make(chan struct{}, 8)
	d.onAttempt = func(_ string, _ tool.ProcessExitInfo, delivered, retry bool) {
		if !delivered && retry {
			select {
			case attempted <- struct{}{}:
			default:
			}
		}
	}
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	select {
	case <-attempted:
	case <-time.After(5 * time.Second):
		t.Fatal("no attempt before StartPeers")
	}
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	waitFor(t, "the kicked wake", func() bool { return view.wakeCount() == 1 })
}

// Close cancels the worker's wait: a note still retrying for a busy session
// does not hold Close, and nothing is accepted after it.
func TestProcessExitDispatcherCloseCancelsItsWait(t *testing.T) {
	h := newExitHarness(t)
	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(context.Background(), view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()
	const sessionID = "sess-close-exit"
	ctx := context.Background()
	if err := h.env.deps().SessionStore.Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	busyRun, err := h.env.deps().RunRT.CreateRun(ctx, sessionID, "parked run")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := h.env.deps().RunRT.SetStatus(ctx, busyRun.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatal(err)
	}
	id := h.start("sleep 30", sessionID, "")
	attempted := make(chan struct{}, 8)
	d.onAttempt = func(_ string, _ tool.ProcessExitInfo, delivered, retry bool) {
		if !delivered && retry {
			select {
			case attempted <- struct{}{}:
			default:
			}
		}
	}
	d.Enqueue(h.exitInfo(id, sessionID, ""))
	select {
	case <-attempted:
	case <-time.After(5 * time.Second):
		t.Fatal("no attempt before Close")
	}
	started := time.Now()
	d.Close()
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Close waited %v for a retrying worker, want a prompt cancel", elapsed)
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if !closed {
		t.Fatal("dispatcher was not marked closed")
	}
	d.Enqueue(tool.ProcessExitInfo{ID: 999999, SessionID: sessionID})
	d.mu.Lock()
	accepted := d.known[999999]
	d.mu.Unlock()
	if accepted {
		t.Fatal("Enqueue after Close was accepted")
	}
	if got := view.attemptCount(); got != 0 {
		t.Fatalf("a busy session was woken (%d wake attempt(s))", got)
	}
}

// A runtime with no exit port is quiet, and a nil dispatcher is safe: a
// process that exits with nobody listening only cleans up.
func TestProcessExitNilPortAndNilDispatcherAreQuiet(t *testing.T) {
	var nilDispatcher *processExitDispatcher
	nilDispatcher.Enqueue(tool.ProcessExitInfo{ID: 1, SessionID: "s"})
	nilDispatcher.Kick()
	nilDispatcher.Close()

	h := newExitHarness(t)
	const sessionID = "sess-no-exit-port"
	h.start("sh -c 'exit 0'", sessionID, "")
	waitFor(t, "the portless process to exit", func() bool { return !h.st.RunningProcessSessions()[sessionID] })
	h.env.exitsMu.Lock()
	built := h.env.exits
	h.env.exitsMu.Unlock()
	if built != nil {
		t.Fatal("a process with no exit port built a dispatcher")
	}
}

// StartPeers installing the delivery table and Close tearing the dispatcher
// down race with exits being enqueued: none of it may race or lose a worker.
func TestProcessExitDispatcherStartPeersAndCloseRaceWithExits(t *testing.T) {
	h := newExitHarness(t)
	d := h.env.processExits()
	view := &scriptedExitSurface{}
	ids := []int{h.start("sleep 30", "sess-race-exit-1", ""), h.start("sleep 30", "sess-race-exit-2", "")}
	var wg sync.WaitGroup
	for i, id := range ids {
		sessionID := fmt.Sprintf("sess-race-exit-%d", i+1)
		wg.Add(1)
		go func(id int, sessionID string) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				d.Enqueue(h.exitInfo(id, sessionID, ""))
				d.Kick()
				runtime.Gosched()
			}
		}(id, sessionID)
	}
	var stopPeers func()
	wg.Add(1)
	go func() {
		defer wg.Done()
		stopPeers = h.env.StartPeers(context.Background(), view.surface())
		runtime.Gosched()
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		runtime.Gosched()
		h.env.closeProcessExits()
	}()
	wg.Wait()
	if stopPeers != nil {
		stopPeers()
	}
	h.env.closeProcessExits()
}

// blockingSubagentExecutor holds a subagent execution open on gates, so the
// test can steer into its attached turn deterministically and then end it.
type blockingSubagentExecutor struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (e *blockingSubagentExecutor) RunSubagentExec(ctx context.Context, _ run.SubagentExecRequest) (string, error) {
	e.once.Do(func() { close(e.entered) })
	select {
	case <-e.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return "subagent answer", nil
}

func (e *blockingSubagentExecutor) PersistSubagentTurn(context.Context, run.SubagentTurn) {}

func (e *blockingSubagentExecutor) SubagentExecutionStarting(context.Context, string) {}

func (e *blockingSubagentExecutor) SubagentExecutionEnded(context.Context, run.SubagentExecutionEnd) {
}

// A process a live subagent started is steered into that subagent — atomically,
// at its attached turn — and the conversation's own agent is not woken. Once
// that subagent has ended (or the key names no live subagent) the same exit
// falls back to the conversation's own agent, leaving nothing in any composer.
func TestProcessExitDispatcherSteersALiveSubagentAndFallsBackToTheConversation(t *testing.T) {
	h := newExitHarness(t)
	exec := &blockingSubagentExecutor{entered: make(chan struct{}), release: make(chan struct{})}
	h.env.Runner.SubagentExecutor = exec
	ctx := context.Background()
	const (
		conv   = "sess-subagent-exit"
		taskID = "task-subagent-exit"
	)
	worker := "main:sess-subagent-exit:worker:00000000-0000-0000-0000-0000000006a1"
	if err := h.env.deps().SessionStore.Ensure(ctx, conv, conv); err != nil {
		t.Fatal(err)
	}
	if err := h.env.deps().SessionStore.EnsureAt(ctx, worker, worker, state.SessionBirth{
		Source: state.SessionSourceSubagent, ParentSessionID: conv,
	}); err != nil {
		t.Fatal(err)
	}
	workspace := h.env.deps().WorkspaceRoot
	if err := agent.AppendHistory(workspace, agent.HistoryEntry{
		TaskID: taskID, RunID: "seed-subagent-run", ParentRunID: "parent-1", SessionID: conv,
		WorkerSessionID: worker, Task: "work", Status: agent.StatusOK, AgentType: "general-purpose",
		AgentKind: "typed", RuntimeKind: "typed_subagent", Continuable: true, StartedAt: 10, UpdatedAt: 20,
	}); err != nil {
		t.Fatalf("seed channel record: %v", err)
	}
	if err := run.StartSubagentAutoContinue(ctx, h.env.Runner, run.SubagentSurface{}, conv, taskID, run.Input{
		Text: "continue the task", Parts: []llm.ContentPart{llm.Text("continue the task")},
	}); err != nil {
		t.Fatalf("StartSubagentAutoContinue: %v", err)
	}
	select {
	case <-exec.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the subagent execution never entered its executor")
	}
	t.Cleanup(func() {
		select {
		case <-exec.release:
		default:
			close(exec.release)
		}
	})

	view := &scriptedExitSurface{}
	stop := h.env.StartPeers(ctx, view.surface())
	t.Cleanup(stop)
	d := h.env.processExits()

	id1 := h.start("sleep 30", conv, taskID)
	d.Enqueue(h.exitInfo(id1, conv, taskID))
	waitFor(t, "the steer into the live subagent", func() bool {
		preview := run.SubagentInputPreview(h.env.Runner, conv, taskID)
		return len(preview.Steers) == 1
	})
	if got := view.wakeCount(); got != 0 {
		t.Fatalf("a live subagent's process exit also woke the conversation (%d wake(s))", got)
	}
	if preview := run.SubagentInputPreview(h.env.Runner, conv, taskID); len(preview.Rejected) != 0 {
		t.Fatalf("the subagent steer left rejected entries: %#v", preview.Rejected)
	}

	// End the execution: the same subagent key now answers false and the
	// exit falls back to the conversation's own agent.
	close(exec.release)
	waitFor(t, "the subagent execution to end", func() bool { return !run.SubagentRunning(h.env.Runner, conv, taskID) })

	id2 := h.start("sleep 30", conv, taskID)
	d.Enqueue(h.exitInfo(id2, conv, taskID))
	waitFor(t, "the fallback wake after the subagent ended", func() bool { return view.wakeCount() == 1 })
	view.mu.Lock()
	fallbackOrigin := view.wakes[0].Origin
	view.mu.Unlock()
	if fallbackOrigin != state.MessageOriginProcess {
		t.Fatalf("fallback wake origin = %q, want %q", fallbackOrigin, state.MessageOriginProcess)
	}

	// A key that names no subagent at all falls back the same way.
	id3 := h.start("sleep 30", conv, "task-ghost")
	d.Enqueue(h.exitInfo(id3, conv, "task-ghost"))
	waitFor(t, "the fallback wake for an unknown subagent key", func() bool { return view.wakeCount() == 2 })

	if got := h.env.Control.SessionQueue(conv).Preview(); len(got.Rejected) != 0 || len(got.Steers) != 0 || len(got.FollowUp) != 0 {
		t.Fatalf("the process exit notes left input in the conversation's queue: %#v", got)
	}
}

// A process exit note is the conversation's own work signal, not a peer
// message: delivering it must not count toward the peer queue depth other
// processes read (plan 518).
func TestProcessExitNoteDoesNotCountTowardThePeerQueue(t *testing.T) {
	view := &peerTestView{}
	svc := startPeerTestService(t, "tui", "cli-process-note", view, nil)
	note := ProcessExitNoteText(tool.ProcessExitInfo{ID: 3, PID: 1, Command: "job", SessionID: "cli-process-note"})
	inbox := svc.env.peerDelivery
	prompt := PeerPrompt{SessionID: "cli-process-note", Text: note, Origin: state.MessageOriginProcess, MsgID: processExitDeliveryID(3)}
	if refusal := inbox.deliverPrimary(context.Background(), prompt.SessionID, prompt); refusal != "" {
		t.Fatalf("a process exit note was refused: %s", refusal)
	}
	waitFor(t, "the process exit wake", func() bool { return view.wakeCount() == 1 })
	inbox.mu.Lock()
	handedAfterProcess := inbox.handed[prompt.SessionID]
	inbox.mu.Unlock()
	if handedAfterProcess != 0 {
		t.Fatalf("a process exit note counted %d toward the peer queue", handedAfterProcess)
	}
	peerPrompt := PeerPrompt{SessionID: "cli-process-note", Text: peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", Body: "hello"}), Origin: state.MessageOriginPeer, MsgID: "m-1"}
	if refusal := inbox.deliverPrimary(context.Background(), peerPrompt.SessionID, peerPrompt); refusal != "" {
		t.Fatalf("the peer message was refused: %s", refusal)
	}
	inbox.mu.Lock()
	handedAfterPeer := inbox.handed[prompt.SessionID]
	inbox.mu.Unlock()
	if handedAfterPeer != 1 {
		t.Fatalf("a peer message counted %d toward the peer queue, want 1", handedAfterPeer)
	}
}

// ProcessExitNoteDisplay is the one human reading of a process exit note
// (plan 518): its own note round-trips to the body, failure flag and exit
// facts, arbitrary text is refused, a multi-line command stays on the note's
// one header line, the tail is bounded, and a missing log reads cleanly.
func TestProcessExitNoteDisplayReadsTheNoteAndRefusesOtherText(t *testing.T) {
	dir := t.TempDir()
	var big strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&big, "line-%03d %s\n", i, strings.Repeat("x", 100))
	}
	logPath := filepath.Join(dir, "9.log")
	if err := os.WriteFile(logPath, []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	note := ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 9, PID: 5, Command: "sh -c 'exit 9'", LogPath: logPath, ExitCode: 9,
	})
	if strings.Contains(note, "line-000") {
		t.Fatal("the note carries the whole log instead of a bounded tail")
	}
	if !strings.Contains(note, "line-199") {
		t.Fatal("the note lost the end of the log")
	}
	got, ok := ProcessExitNoteDisplay(note)
	if !ok {
		t.Fatal("ProcessExitNoteDisplay refused its own note")
	}
	if !got.Failed || got.ExitCode != 9 || got.ExitSignal != 0 {
		t.Fatalf("note facts = failed %v code %d signal %d, want failed 9", got.Failed, got.ExitCode, got.ExitSignal)
	}
	if !strings.Contains(got.Body, "`sh -c 'exit 9'`") || !strings.Contains(got.Body, "line-199") {
		t.Fatalf("card body = %q, want the command and the tail", got.Body)
	}
	if strings.Contains(got.Body, "system-reminder") || strings.Contains(got.Body, "Continue the task") {
		t.Fatalf("card body kept the model-facing note: %q", got.Body)
	}
	if _, ok := ProcessExitNoteDisplay("hello"); ok {
		t.Fatal("plain text was read as a process exit note")
	}
	if _, ok := ProcessExitNoteDisplay("<system-reminder>\nBackground process 1 exited: job\n</system-reminder>"); ok {
		t.Fatal("a partial note was accepted as a process exit note")
	}

	clean := ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 2, PID: 3, Command: "echo one\necho two", LogPath: filepath.Join(dir, "missing.log"), ExitCode: 0,
	})
	if strings.Contains(clean, "echo one\necho two") {
		t.Fatal("a multi-line command broke the note's one header line")
	}
	parsed, ok := ProcessExitNoteDisplay(clean)
	if !ok || parsed.Failed || parsed.ExitCode != 0 || parsed.ExitSignal != 0 {
		t.Fatalf("clean note = %+v ok=%v, want a clean exit", parsed, ok)
	}
	if !strings.Contains(parsed.Body, "0 — exited cleanly") || !strings.Contains(parsed.Body, "`echo one echo two`") {
		t.Fatalf("clean card body = %q, want the flattened command and the clean sentence", parsed.Body)
	}
}

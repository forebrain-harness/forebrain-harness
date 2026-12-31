// The Environment's process aggregation (plan 520): the base runner and every
// pooled project runner in one snapshot, ids routed to the state that holds
// them, and a stop that ends the process without waking its conversation.
package process

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// processPanelHarness starts real background processes on an opened
// Environment's own tool states — the base runner's and a pooled project
// runner's — through the process tool, the same surface the model drives.
type processPanelHarness struct {
	t       *testing.T
	env     *Environment
	project string
}

func newProcessPanelHarness(t *testing.T) *processPanelHarness {
	t.Helper()
	t.Setenv(safety.EnvYOLO, "1")
	env, _ := envWithScriptedLLM(t, []scriptedReply{{text: "ok"}})
	return &processPanelHarness{t: t, env: env, project: t.TempDir()}
}

// runtime is the tool runtime the process tool is registered with: danger full
// access pins the test to the aggregation, not the sandbox, and the deps' exit
// port is the environment's own, so a natural exit would really wake.
func (h *processPanelHarness) runtime() *tool.AgentToolRuntime {
	workspace := strings.TrimSpace(h.env.deps().WorkspaceRoot)
	if workspace == "" {
		workspace = filepath.Join(h.env.Root, "workspace")
	}
	return &tool.AgentToolRuntime{
		Home: h.env.Root, WorkspaceRoot: workspace,
		Cfg:             &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
		ProcessExitNote: h.env.deps().ProcessExitNote,
	}
}

func (h *processPanelHarness) processTool(st *tool.State) *llm.Tool {
	h.t.Helper()
	tl, err := tool.NewProcessTool(st, h.runtime())
	if err != nil {
		h.t.Fatalf("process tool: %v", err)
	}
	return tl
}

func (h *processPanelHarness) start(st *tool.State, sessionID, command string) int {
	h.t.Helper()
	tl := h.processTool(st)
	raw, err := json.Marshal(map[string]any{"action": "start", "command": command, "work_dir": h.project})
	if err != nil {
		h.t.Fatal(err)
	}
	ctx := tool.WithConversationSessionID(tool.WithProjectRoot(context.Background(), h.project), sessionID)
	res, err := tl.Handle(ctx, string(raw))
	if err != nil {
		h.t.Fatalf("process start %q: %v", command, err)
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

// pooledRunner builds a project runner through the pool for a session bound to
// a new project and returns it with its tool state.
func (h *processPanelHarness) pooledRunner(sessionID string) (*run.Runner, *tool.State) {
	h.t.Helper()
	ctx := context.Background()
	ensureExecutorSession(h.t, h.env, sessionID)
	projects := state.NewProjectStore(h.env.SQL, h.env.deps().AgentName)
	root := h.t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "panel-pool", Root: root})
	if err != nil {
		h.t.Fatalf("create project: %v", err)
	}
	if err := projects.BindSession(ctx, sessionID, proj.ID); err != nil {
		h.t.Fatalf("bind session: %v", err)
	}
	runner := h.env.RunnerForSession(ctx, sessionID)
	if runner == nil || runner == h.env.Runner {
		h.t.Fatal("the bound session did not resolve to a pooled project runner")
	}
	if runner.Tools() == nil || runner.Tools() == h.env.Runner.Tools() {
		h.t.Fatal("the pooled runner shares the base runner's tool state")
	}
	return runner, runner.Tools()
}

// The snapshot covers every runner in this harness process: the base runner
// and the pooled project runners, ordered by start time and id. Stop and log
// route by id to the state that holds the record. A nil Environment answers
// empty, never panics.
func TestListBackgroundProcessesAggregatesMainAndPooledRunners(t *testing.T) {
	h := newProcessPanelHarness(t)

	// Before any pool exists: nil pool, no processes, nil-safe.
	if got := h.env.ListBackgroundProcesses(); len(got) != 0 {
		t.Fatalf("fresh environment lists processes: %+v", got)
	}
	if _, err := h.env.KillBackgroundProcess(1, "x"); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("stop on a fresh environment = %v, want ErrProcessNotFound", err)
	}
	if _, err := h.env.BackgroundProcessLog(1, 10); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("log on a fresh environment = %v, want ErrProcessNotFound", err)
	}

	mainID := h.start(h.env.Runner.Tools(), "sess-panel-main", "sleep 30")
	_, pooledState := h.pooledRunner("sess-panel-pooled")
	pooledID := h.start(pooledState, "sess-panel-pooled", "sleep 31")

	got := h.env.ListBackgroundProcesses()
	if len(got) != 2 {
		t.Fatalf("aggregated snapshot = %+v, want the main and pooled processes", got)
	}
	byID := map[int]tool.ProcessInfo{}
	for i, info := range got {
		byID[info.ID] = info
		if i > 0 && got[i-1].StartedAtMS > info.StartedAtMS {
			t.Fatalf("aggregated snapshot is not ordered by start time: %+v", got)
		}
	}
	mainInfo, ok := byID[mainID]
	if !ok || mainInfo.SessionID != "sess-panel-main" || mainInfo.Command != "sleep 30" || !mainInfo.Running {
		t.Fatalf("main runner process row = %+v (ok=%v)", mainInfo, ok)
	}
	pooledInfo, ok := byID[pooledID]
	if !ok || pooledInfo.SessionID != "sess-panel-pooled" || pooledInfo.Command != "sleep 31" || !pooledInfo.Running {
		t.Fatalf("pooled runner process row = %+v (ok=%v)", pooledInfo, ok)
	}

	// The log routes to the state that holds the pooled record.
	view, err := h.env.BackgroundProcessLog(pooledID, 50)
	if err != nil {
		t.Fatalf("pooled log view: %v", err)
	}
	if view.ID != pooledID || view.Command != "sleep 31" || view.LogPath != pooledInfo.LogPath {
		t.Fatalf("pooled log view = %+v, want the pooled process", view)
	}

	// Stop routes by id and only that process leaves the snapshot.
	stopped, err := h.env.KillBackgroundProcess(pooledID, "stopped from the processes panel")
	if err != nil {
		t.Fatalf("stop pooled process: %v", err)
	}
	if stopped.Running || stopped.ID != pooledID || stopped.KillReason != "stopped from the processes panel" {
		t.Fatalf("pooled stop snapshot = %+v", stopped)
	}
	left := h.env.ListBackgroundProcesses()
	if len(left) != 1 || left[0].ID != mainID {
		t.Fatalf("snapshot after stopping the pooled process = %+v, want the main process only", left)
	}
	if info, err := h.env.KillBackgroundProcess(mainID, "stop the main one"); err != nil || info.Running {
		t.Fatalf("stop main process = %+v, %v", info, err)
	}
	if got := h.env.ListBackgroundProcesses(); len(got) != 0 {
		t.Fatalf("snapshot after both stops = %+v, want empty", got)
	}
	if _, err := h.env.KillBackgroundProcess(987654, "x"); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("stop of an unknown id = %v, want ErrProcessNotFound", err)
	}
	if _, err := h.env.BackgroundProcessLog(987654, 10); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("log of an unknown id = %v, want ErrProcessNotFound", err)
	}

	var nilEnv *Environment
	if got := nilEnv.ListBackgroundProcesses(); len(got) != 0 {
		t.Fatalf("nil Environment lists processes: %+v", got)
	}
	if _, err := nilEnv.KillBackgroundProcess(1, "x"); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("nil Environment stop = %v, want ErrProcessNotFound", err)
	}
	if _, err := nilEnv.BackgroundProcessLog(1, 10); !errors.Is(err, tool.ErrProcessNotFound) {
		t.Fatalf("nil Environment log = %v, want ErrProcessNotFound", err)
	}
}

// A stop from the panel is a stop that wakes nobody: the exit is suppressed at
// the claim (plan 518) and the dispatcher never starts a turn for it, while a
// process that exits on its own still would.
func TestKillBackgroundProcessFromThePanelNeverWakesTheConversation(t *testing.T) {
	h := newProcessPanelHarness(t)
	ctx := context.Background()
	view := &peerTestView{}
	stop := h.env.StartPeers(ctx, view.surface("gateway", nil))
	t.Cleanup(stop)
	ensureExecutorSession(t, h.env, "sess-panel-quiet")

	id := h.start(h.env.Runner.Tools(), "sess-panel-quiet", "sleep 30")
	info, err := h.env.KillBackgroundProcess(id, "stopped by the user from the processes panel")
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if info.Running {
		t.Fatalf("stopped process still reported running: %+v", info)
	}
	// Longer than the dispatcher's first backoff: a wake that was going to
	// happen would have happened by now.
	time.Sleep(400 * time.Millisecond)
	if got := view.wakeCount(); got != 0 {
		t.Fatalf("a processes-panel stop woke the conversation %d time(s)", got)
	}
	if got := h.env.ListBackgroundProcesses(); len(got) != 0 {
		t.Fatalf("stopped process still listed: %+v", got)
	}
}

// The change subscription (plan 654) hears every start and exit, and a
// cancelled listener hears nothing more — while a live one still does.
func TestSubscribeProcessChangesNotifiesAndCancels(t *testing.T) {
	h := newProcessPanelHarness(t)
	var calls, live atomic.Int32
	cancel := h.env.SubscribeProcessChanges(func() { calls.Add(1) })
	cancelLive := h.env.SubscribeProcessChanges(func() { live.Add(1) })
	defer cancelLive()

	id := h.start(h.env.Runner.Tools(), "sess-subscribe", "sleep 30")
	if calls.Load() < 1 || live.Load() < 1 {
		t.Fatalf("start did not notify subscribers: calls=%d live=%d", calls.Load(), live.Load())
	}
	cancel()
	cancel() // cancelling twice is a no-op
	beforeCalls, beforeLive := calls.Load(), live.Load()
	if _, err := h.env.KillBackgroundProcess(id, "test cleanup"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	// The watcher observes the exit on its own goroutine: wait for the live
	// listener to hear it, then pin that the cancelled one stayed silent.
	deadline := time.Now().Add(3 * time.Second)
	for live.Load() == beforeLive && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if live.Load() == beforeLive {
		t.Fatal("the exit never reached the live subscriber")
	}
	if calls.Load() != beforeCalls {
		t.Fatalf("cancelled listener was notified: calls=%d, want %d", calls.Load(), beforeCalls)
	}

	var nilEnv *Environment
	nilCancel := nilEnv.SubscribeProcessChanges(func() {})
	nilCancel()
}

// The chat surface's snapshot is session-scoped: a subagent's processes carry
// the parent conversation's session id (pkg/run/subagent.go), so they belong
// to the parent's view; another conversation's processes never leak in, and
// an empty session id answers nothing.
func TestSessionBackgroundProcessesFiltersBySession(t *testing.T) {
	h := newProcessPanelHarness(t)
	st := h.env.Runner.Tools()
	mainID := h.start(st, "sess-filter-a", "sleep 30")
	// A subagent rides its conversation's runner and starts under the parent
	// conversation's session id — the same state, the same session.
	subID := h.start(st, "sess-filter-a", "sleep 31")
	otherID := h.start(st, "sess-filter-b", "sleep 32")
	defer func() {
		for _, id := range []int{mainID, subID, otherID} {
			if _, err := h.env.KillBackgroundProcess(id, "test cleanup"); err != nil {
				t.Errorf("kill %d: %v", id, err)
			}
		}
	}()

	got := h.env.SessionBackgroundProcesses("sess-filter-a")
	if len(got) != 2 {
		t.Fatalf("session snapshot = %+v, want the parent's and the subagent's processes", got)
	}
	ids := map[int]bool{}
	for _, info := range got {
		ids[info.ID] = true
		if info.SessionID != "sess-filter-a" || !info.Running {
			t.Fatalf("session snapshot row = %+v", info)
		}
	}
	if !ids[mainID] || !ids[subID] {
		t.Fatalf("session snapshot ids = %v, want %d and %d", ids, mainID, subID)
	}
	if trimmed := h.env.SessionBackgroundProcesses("  sess-filter-a  "); len(trimmed) != 2 {
		t.Fatalf("trimmed session id snapshot = %+v, want the same two rows", trimmed)
	}
	other := h.env.SessionBackgroundProcesses("sess-filter-b")
	if len(other) != 1 || other[0].ID != otherID {
		t.Fatalf("other session snapshot = %+v, want only %d", other, otherID)
	}
	if got := h.env.SessionBackgroundProcesses(""); got != nil {
		t.Fatalf("empty session id snapshot = %+v, want nil", got)
	}
	if got := h.env.SessionBackgroundProcesses("sess-unknown"); len(got) != 0 {
		t.Fatalf("unknown session snapshot = %+v, want empty", got)
	}
	var nilEnv *Environment
	if got := nilEnv.SessionBackgroundProcesses("sess-filter-a"); got != nil {
		t.Fatalf("nil Environment session snapshot = %+v, want nil", got)
	}
}

// F1 regression (plan 654): a first Load with no model configured returns
// before the tool state exists, and Open tolerates that. The hook must be
// wired at the tools creation point inside loadLocked, so the recovery Load
// after a model is added carries it — a hook installed only at composition
// time would silently never fire on this path.
func TestProcessChangeHookSurvivesLateLoad(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	t.Setenv("FOREBRAIN_SCRIPTED_LLM_KEY", "test-key")
	srv := newScriptedLLMServer(t, []scriptedReply{{text: "ok"}})
	home := t.TempDir()
	cfg := "features:\n  memories: false\n" +
		"agents:\n  definitions:\n    main:\n      primary: true\n"
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// No model rows: Open serves with ModelSetupIncomplete, tools nil.
	env, err := Open(context.Background(), OpenOptions{
		Home:          home,
		ConfigPath:    cfgPath,
		LaunchDir:     t.TempDir(),
		SessionSource: "webchat",
	})
	if err != nil {
		t.Fatalf("Open with no model: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(env.Close)
	if env.Runner.Tools() != nil {
		t.Fatal("the first Load with no model created a tool state")
	}

	var calls atomic.Int32
	cancel := env.SubscribeProcessChanges(func() { calls.Add(1) })
	defer cancel()

	// Configure the model the way the web Settings page does, then take the
	// recovery Load every turn takes.
	seedModelTableForTest(t, Context{Home: home, ConfigPath: cfgPath}, state.LLMModel{
		ID: "llm-late", Provider: "openai", Model: "gpt-test", APIKey: "${FOREBRAIN_SCRIPTED_LLM_KEY}",
		BaseURL: srv.srv.URL + "/v1", APIPath: "/chat/completions", ParamsJSON: `{"stream":false}`,
	})
	if err := env.SyncConfigFromDB(context.Background()); err != nil {
		t.Fatalf("SyncConfigFromDB: %v", err)
	}
	if err := env.Runner.Load(); err != nil {
		t.Fatalf("recovery Load: %v", err)
	}
	if env.Runner.Tools() == nil {
		t.Fatal("the recovery Load did not create the tool state")
	}

	h := &processPanelHarness{t: t, env: env, project: t.TempDir()}
	id := h.start(env.Runner.Tools(), "sess-late", "sleep 30")
	if calls.Load() < 1 {
		t.Fatal("the change hook never fired after the recovery Load")
	}
	if _, err := env.KillBackgroundProcess(id, "test cleanup"); err != nil {
		t.Fatalf("kill: %v", err)
	}
}

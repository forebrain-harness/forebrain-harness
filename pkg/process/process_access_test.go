// The Environment's process aggregation (plan 520): the base runner and every
// pooled project runner in one snapshot, ids routed to the state that holds
// them, and a stop that ends the process without waking its conversation.
package process

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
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

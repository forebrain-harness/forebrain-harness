package process

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// blockUntilUserStopsExec runs a background subagent until its execution
// context is cancelled — a subagent that is genuinely still running when the
// user presses x on its roster row. All other SubagentExecutor methods (above
// all SubagentExecutionEnded, which delivers the report to the dispatcher)
// stay on the real Environment.
type blockUntilUserStopsExec struct {
	run.SubagentExecutor
	started chan struct{}
	once    sync.Once
}

func (b *blockUntilUserStopsExec) RunSubagentExec(ctx context.Context, _ run.SubagentExecRequest) (string, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return "", ctx.Err()
}

func (b *blockUntilUserStopsExec) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-b.started:
	case <-time.After(5 * time.Second):
		t.Fatal("background subagent never started running")
	}
}

func toolByName(t *testing.T, a *agent.Agent, name string) *llm.Tool {
	t.Helper()
	for _, candidate := range a.Tools() {
		if candidate != nil && candidate.Name() == name {
			return candidate
		}
	}
	t.Fatalf("tool %s is not registered on the primary agent", name)
	return nil
}

func wireTestPeerDelivery(env *Environment, surface PeerSurface) {
	env.reloadMu.Lock()
	defer env.reloadMu.Unlock()
	svc := &peerService{env: env, surface: surface}
	env.peerDelivery = newPeerInbox(svc, surface)
}

func TestUserStoppedBackgroundSubagentTellsDispatcher(t *testing.T) {
	env, _ := envWithScriptedLLM(t, nil)
	sessionID := "sess-user-stop-bg"
	ensureExecutorSession(t, env, sessionID)
	parent, err := env.deps().RunRT.CreateRun(context.Background(), sessionID, "main turn")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// The dispatcher is still in a live turn, so the stop news must reach it as
	// a steer at its next tool boundary (never by waking a second turn).
	queue := env.Control.SessionQueue(sessionID)
	queue.Attach(run.NewTurnInputRuntime())
	if !env.Control.TrackRuntime("run-main-live", sessionID, func() {}, queue.Runtime()) {
		t.Fatal("failed to track the live dispatcher run")
	}

	surf := &scriptedExitSurface{}
	surface := surf.surface()
	surface.Kind = "tui"
	wireTestPeerDelivery(env, surface)

	exec := &blockUntilUserStopsExec{SubagentExecutor: env.Runner.SubagentExecutor, started: make(chan struct{})}
	env.Runner.SubagentExecutor = exec

	a := env.Runner.Agent()
	sendTool := toolByName(t, a, "subagent_send")
	closeTool := toolByName(t, a, "subagent_close")

	callCtx := llm.WithAgentSessionID(context.Background(), sessionID)
	callCtx = tool.WithConversationSessionID(callCtx, sessionID)
	callCtx = tool.WithRunID(callCtx, parent.ID)

	raw, err := sendTool.Handle(callCtx, `{"title":"bg probe","task":"wait until stopped","subagent_type":"general-purpose"}`)
	if err != nil {
		t.Fatalf("subagent_send: %v", err)
	}
	var started map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &started); err != nil {
		t.Fatalf("subagent_send result %q: %v", raw, err)
	}
	taskID, _ := started["task_id"].(string)
	if taskID == "" {
		t.Fatalf("subagent_send returned no task_id: %v", started)
	}
	exec.waitStarted(t)

	// What the roster's x key runs: a user-initiated stop of this subagent.
	if !run.StopSubagent(env.Runner.WorkspaceRoot, run.SubagentStopTarget{TaskID: taskID}, true) {
		t.Fatal("user stop did not cancel the running background subagent")
	}

	var notice string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, entry := range queue.Runtime().Snapshot() {
			text := llm.TextContent(entry.Parts...)
			if strings.Contains(text, taskID) {
				notice = text
				if entry.Origin != state.MessageOriginPeer {
					t.Fatalf("notice origin = %q, want %q", entry.Origin, state.MessageOriginPeer)
				}
				break
			}
		}
		if notice != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if notice == "" {
		t.Fatalf("dispatcher was never told the user stopped subagent %s (steers=%d, wakes=%d)", taskID, len(queue.Preview().Steers), surf.wakeCount())
	}
	if !strings.Contains(notice, "user") || !strings.Contains(notice, "subagent_close") {
		t.Fatalf("notice must say the user stopped it and warn against subagent_close, got: %q", notice)
	}
	if surf.wakeCount() != 0 {
		t.Fatalf("running dispatcher was woken (%d) in addition to being steered", surf.wakeCount())
	}

	// Once the cancelled execution settles, an in-flight/late subagent_close
	// aimed at that same subagent must not fail with "running subagent not found".
	root := env.Runner.WorkspaceRoot
	waitFor(t, "cancelled subagent record in the ledger", func() bool {
		rec, ok, err := agent.GetMerged(root, agent.Query{TaskID: taskID})
		return err == nil && ok && rec.Status == agent.StatusCancelled
	})

	closeRaw, err := closeTool.Handle(callCtx, `{"task_id":"`+taskID+`"}`)
	if err != nil {
		t.Fatalf("subagent_close after user stop returned an error: %v", err)
	}
	var closeResp map[string]any
	if err := json.Unmarshal([]byte(closeRaw.(string)), &closeResp); err != nil {
		t.Fatalf("subagent_close result %q: %v", closeRaw, err)
	}
	recMap, _ := closeResp["record"].(map[string]any)
	if recMap["status"] != string(agent.StatusCancelled) {
		t.Fatalf("subagent_close record status = %v, want cancelled: %v", recMap["status"], closeResp)
	}
}

func TestUserStoppedIdleSubagentWakesDispatcherWithUserAttribution(t *testing.T) {
	env, _ := envWithScriptedLLM(t, nil)
	sessionID := "sess-user-stop-idle"
	ensureExecutorSession(t, env, sessionID)

	surf := &scriptedExitSurface{}
	surface := surf.surface()
	surface.Kind = "tui"
	wireTestPeerDelivery(env, surface)

	exec := &blockUntilUserStopsExec{SubagentExecutor: env.Runner.SubagentExecutor, started: make(chan struct{})}
	env.Runner.SubagentExecutor = exec

	sendTool := toolByName(t, env.Runner.Agent(), "subagent_send")
	callCtx := llm.WithAgentSessionID(context.Background(), sessionID)
	callCtx = tool.WithConversationSessionID(callCtx, sessionID)

	raw, err := sendTool.Handle(callCtx, `{"title":"idle bg","task":"run in background","subagent_type":"general-purpose"}`)
	if err != nil {
		t.Fatalf("subagent_send: %v", err)
	}
	var started map[string]any
	_ = json.Unmarshal([]byte(raw.(string)), &started)
	taskID, _ := started["task_id"].(string)
	exec.waitStarted(t)

	if !run.StopSubagent(env.Runner.WorkspaceRoot, run.SubagentStopTarget{TaskID: taskID}, true) {
		t.Fatal("user stop failed")
	}
	waitFor(t, "idle dispatcher woken with the user stop notice", func() bool { return surf.wakeCount() >= 1 })
	texts := surf.wakeTexts()
	found := false
	for _, text := range texts {
		if strings.Contains(text, taskID) && strings.Contains(text, "user") {
			found = true
		}
	}
	if !found {
		t.Fatalf("idle dispatcher wakes = %q, want one naming user-stopped %s", texts, taskID)
	}
	surf.mu.Lock()
	prompt := surf.wakes[0]
	surf.mu.Unlock()
	if !prompt.BackgroundWork || prompt.Origin != state.MessageOriginPeer {
		t.Fatalf("idle stop notice prompt = %+v, want peer BackgroundWork", prompt)
	}
	if !strings.HasPrefix(prompt.Text, `<agent-message from="`+taskID+`">`) {
		t.Fatalf("idle stop notice is not drawn as the subagent's card: %q", prompt.Text)
	}
}

func TestSubagentCloseStopIsNotReportedAsUserStop(t *testing.T) {
	env, _ := envWithScriptedLLM(t, nil)
	sessionID := "sess-tool-close-bg"
	ensureExecutorSession(t, env, sessionID)
	parent, err := env.deps().RunRT.CreateRun(context.Background(), sessionID, "main turn")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	queue := env.Control.SessionQueue(sessionID)
	queue.Attach(run.NewTurnInputRuntime())
	if !env.Control.TrackRuntime("run-main-tool-close", sessionID, func() {}, queue.Runtime()) {
		t.Fatal("failed to track the live dispatcher run")
	}

	surf := &scriptedExitSurface{}
	surface := surf.surface()
	surface.Kind = "tui"
	wireTestPeerDelivery(env, surface)

	exec := &blockUntilUserStopsExec{SubagentExecutor: env.Runner.SubagentExecutor, started: make(chan struct{})}
	env.Runner.SubagentExecutor = exec

	sendTool := toolByName(t, env.Runner.Agent(), "subagent_send")
	closeTool := toolByName(t, env.Runner.Agent(), "subagent_close")
	callCtx := llm.WithAgentSessionID(context.Background(), sessionID)
	callCtx = tool.WithConversationSessionID(callCtx, sessionID)
	callCtx = tool.WithRunID(callCtx, parent.ID)

	raw, err := sendTool.Handle(callCtx, `{"title":"close probe","task":"work until closed","subagent_type":"general-purpose"}`)
	if err != nil {
		t.Fatalf("subagent_send: %v", err)
	}
	var started map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &started); err != nil {
		t.Fatal(err)
	}
	taskID, _ := started["task_id"].(string)
	exec.waitStarted(t)

	closeRaw, err := closeTool.Handle(callCtx, `{"task_id":"`+taskID+`"}`)
	if err != nil {
		t.Fatalf("subagent_close on a running subagent: %v", err)
	}
	if !strings.Contains(closeRaw.(string), "cancel_requested") {
		t.Fatalf("subagent_close result = %s, want cancel_requested", closeRaw)
	}

	// finishSubagent writes the cancelled ledger row only after
	// reportSubagentExecutionEnded has already run deliverSubagentReport.
	root := env.Runner.WorkspaceRoot
	waitFor(t, "closed subagent record in the ledger", func() bool {
		rec, ok, err := agent.GetMerged(root, agent.Query{TaskID: taskID})
		return err == nil && ok && rec.Status == agent.StatusCancelled
	})

	if steers := queue.Preview().Steers; len(steers) != 0 {
		t.Fatalf("subagent_close's own cancellation steered the dispatcher as a user stop: %q", steers)
	}
	if surf.wakeCount() != 0 {
		t.Fatalf("subagent_close's own cancellation woke the dispatcher %d times", surf.wakeCount())
	}
}

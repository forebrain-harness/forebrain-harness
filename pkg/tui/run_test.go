package tui

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	mcppkg "github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	runpkg "github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// The main agent's plan update has no transcript row of its own: the hook
// draws its card live and lays down the canonical event a resume replays, in
// the same call, so the two can never disagree about what the plan says.
func TestMainAgentPlanUpdateIsBothDrawnAndPersisted(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "coordinate work")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	// Env is what production always has, and tool state is now read through
	// it rather than through the Runner (R4).
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	gotCh := make(chan PlanUpdatedMsg, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(PlanUpdatedMsg); ok {
			gotCh <- m
		}
	})

	restore := s.installRunAuditStepHook("sid")
	defer restore()
	tools := runner.Tools()
	require.NotNil(t, tools)
	hook := tools.StepHook()
	require.NotNil(t, hook)

	plan := event.PlanUpdatedPayload{
		Title: "Updated Plan",
		Items: []event.PlanUpdateItem{
			{ID: "1", Content: "Inspect code", Status: "in_progress"},
		},
		Total: 1,
	}
	// A plan update is the user-facing form of a session_todo call, so it
	// carries that tool's name the way the runtime emits it.
	hook(tool.WithRunID(llm.WithAgentSessionID(ctx, "sid"), run.ID), tool.StepEvent{
		Kind:       event.RunEventPlanUpdated,
		ToolName:   "session_todo",
		PlanUpdate: &plan,
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-gotCh:
			return got.Payload.Title == "Updated Plan"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	events, err := runSvc.ListRunEvents(ctx, run.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, event.RunEventPlanUpdated, events[0].Type)
}

func TestPreparedTUIRunKeepsItsAuditHookAfterForegroundCleanup(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "session-a", "session-a"))
	runRecord, err := runSvc.CreateRun(ctx, "session-a", "background task")
	require.NoError(t, err)
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()

	runCtx, _, cleanupStream := s.prepareTUIAgentBase("session-a", context.Background())
	require.NotNil(t, tool.StepHookFromContext(runCtx, nil))

	cleanupStream()
	require.Nil(t, runner.Tools().StepHook(), "foreground cleanup should restore the shared fallback")
	frozen := tool.StepHookFromContext(runCtx, nil)
	require.NotNil(t, frozen, "detached work must retain its per-run hook")
	plan := event.PlanUpdatedPayload{Title: "Frozen Plan", Total: 1, Items: []event.PlanUpdateItem{{ID: "1", Content: "stay up to date"}}}
	frozen(tool.WithRunID(runCtx, runRecord.ID), tool.StepEvent{Kind: event.RunEventPlanUpdated, ToolName: "session_todo", PlanUpdate: &plan})
	events, err := runSvc.ListRunEvents(ctx, runRecord.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1, "the frozen hook must remain functional after foreground cleanup")
}

// TestRunAuditStepHookPopulatesSubagentToolContent guards that a completed
// subagent tool step (HookAgentID set in context) emits a MsgKindTool with
// non-empty Content. Without it the subagent's per-agent view renders
// "(no output)" for every tool, since that view is fed only by these
// AgentID-tagged frames — the main-agent Content path (notifyToolStepHooks)
// never fires for subagent steps.
func TestRunAuditStepHookPopulatesSubagentToolContent(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "subagent work")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	// Env is what production always has, and tool state is now read through
	// it rather than through the Runner (R4).
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	toolCh := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCh <- m.Msg
		}
	})

	restore := s.installRunAuditStepHook("sid")
	defer restore()
	tools := runner.Tools()
	require.NotNil(t, tools)
	hook := tools.StepHook()
	require.NotNil(t, hook)

	stepCtx := tool.WithHookAgentID(
		tool.WithRunID(llm.WithAgentSessionID(ctx, "sid"), run.ID),
		"task-42",
	)
	hook(stepCtx, tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "call-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main\n\nfunc main() {}\n"},
		Duration: 325 * time.Millisecond,
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-toolCh:
			return got.AgentID == "task-42" &&
				strings.TrimSpace(got.Content) != "" &&
				strings.Contains(got.Content, "package main") &&
				got.Duration == 325*time.Millisecond &&
				!got.Timestamp.IsZero()
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

// The review runs outside any turn — the gated run has already returned — so
// nothing freezes a step hook onto its context unless the reviewer's own run
// context carries one. Without it every tool the reviewer calls executes but
// no card reaches its view, which is exactly what the owner saw.
func TestPlanReviewRunContextPublishesTheReviewersToolSteps(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "review the plan")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	toolCh := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCh <- m.Msg
		}
	})

	// No installRunAuditStepHook here: the reviewer's own wiring must bring
	// the hook with it, the way a turn freezes one onto the context its
	// subagents inherit.
	s.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "sid"})
	reviewer, rerr := s.planReviewerFor(turn.Model{Provider: "openai", Model: "test-model"})
	require.NoError(t, rerr)
	shared, ok := reviewer.(*process.PlanReviewer)
	require.True(t, ok, "the surface's reviewer is the shared one")
	require.NotNil(t, shared.StepHook, "the review's reviewer must carry the surface's tool step hook")

	stepCtx := tool.WithHookAgentID(tool.WithRunID(ctx, run.ID), "plan-review-1")
	shared.StepHook(stepCtx, tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "call-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main\n"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-toolCh:
			return got.AgentID == "plan-review-1" && strings.TrimSpace(got.Content) != ""
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

// TestRunAuditStepHookEmitsPrimaryToolMessagesDirectly guards the main-agent
// path against dependence on the asynchronous RunSvc event mirror. The TUI must
// receive both state transitions before the hook returns, even if the run ends
// before a mirror subscriber can consume its persisted steps.
func TestRunAuditStepHookEmitsPrimaryToolMessagesDirectly(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "inspect source")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	// Env is what production always has, and tool state is now read through
	// it rather than through the Runner (R4).
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	toolCh := make(chan Message, 2)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCh <- m.Msg
		}
	})

	restore := s.installRunAuditStepHook("sid")
	defer restore()
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	stepCtx := tool.WithRunID(llm.WithAgentSessionID(ctx, "sid"), run.ID)
	step := tool.StepEvent{
		StepID:   "call-primary-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main\n"},
	}

	step.Kind = event.RunEventToolStarted
	hook(stepCtx, step)
	step.Kind = event.RunEventToolCompleted
	hook(stepCtx, step)

	// No Eventually: direct publication must occur in the StepHook call rather
	// than relying on a later mirror goroutine.
	started := <-toolCh
	completed := <-toolCh
	for _, got := range []Message{started, completed} {
		require.Empty(t, got.AgentID)
		require.Equal(t, "call-primary-1", got.StepID)
		require.Equal(t, "read_file", got.ToolName)
	}
	require.Equal(t, "running", started.ToolMeta.Status)
	require.Equal(t, "completed", completed.ToolMeta.Status)

	events, err := runSvc.ListRunEvents(ctx, run.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 2)
}

// TestRunAuditStepHookRecordsARefusalWithoutDrawingIt pins the main-agent
// branch's "record it, do not draw it" handling of a refused call (plan 012):
// the terminal already drew the refusal card itself when the user answered
// the approval prompt (notifyToolApprovalDenied), so the runtime's own denied
// step must reach the session event log for the other surfaces and for
// resume, without producing a second UI message.
func TestRunAuditStepHookRecordsARefusalWithoutDrawingIt(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "plan something")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "test-model",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	var mu sync.Mutex
	var uiMessages []Message
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			mu.Lock()
			uiMessages = append(uiMessages, m.Msg)
			mu.Unlock()
		}
	})

	restore := s.installRunAuditStepHook("sid")
	defer restore()
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	stepCtx := tool.WithRunID(llm.WithAgentSessionID(ctx, "sid"), run.ID)

	// 1. The "awaiting approval" completion frame for the exit_plan_mode call.
	hook(stepCtx, tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "call-exit-1", ToolName: "exit_plan_mode",
		ActionID: "act-1", ActionKind: "exit_plan_mode",
		Output: map[string]any{"requires_action": true},
	})
	// 2. The runtime's own account of the refusal.
	hook(stepCtx, tool.DeniedToolStep("call-exit-1", "exit_plan_mode", map[string]any{}, "split milestones"))
	// 3. A sentinel: an ordinary completed call, published after the refusal.
	// UI dispatch is FIFO, so if the refusal had produced a UI message it
	// would already be in uiMessages by the time this sentinel's message
	// arrives.
	hook(stepCtx, tool.StepEvent{
		Kind: event.RunEventToolStarted, StepID: "call-sentinel", ToolName: "read_file",
		Input: map[string]any{"file_path": "/tmp/a.go"},
	})
	hook(stepCtx, tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "call-sentinel", ToolName: "read_file",
		Input: map[string]any{"file_path": "/tmp/a.go"}, Output: map[string]any{"preview_text": "package main\n"},
	})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range uiMessages {
			if m.StepID == "call-sentinel" {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "sentinel's UI message never arrived")

	mu.Lock()
	for _, m := range uiMessages {
		require.NotEqual(t, "denied", m.ToolMeta.Status, "a denied-status message was drawn: %#v", m)
		require.NotContains(t, m.Content, "split milestones", "the refusal's feedback was drawn as a UI message: %#v", m)
	}
	mu.Unlock()

	page, err := runSvc.ListSessionEvents(ctx, "sid", 0, 0, 20)
	require.NoError(t, err)
	var completedForCallExit1 []statepkg.SessionEvent
	for _, evt := range page.Events {
		if evt.Type == event.RunEventToolCompleted {
			var payload event.ToolCallCompletedPayload
			require.NoError(t, json.Unmarshal(evt.Payload, &payload))
			if payload.StepID == "call-exit-1" {
				completedForCallExit1 = append(completedForCallExit1, evt)
			}
		}
	}
	require.Len(t, completedForCallExit1, 2, "expected one awaiting-approval and one denied completion event for call-exit-1")

	var awaiting, denied *statepkg.SessionEvent
	for i := range completedForCallExit1 {
		evt := completedForCallExit1[i]
		if strings.HasSuffix(evt.ID, ":denied") {
			denied = &completedForCallExit1[i]
		} else {
			awaiting = &completedForCallExit1[i]
		}
	}
	require.NotNil(t, awaiting, "missing the awaiting-approval completion event")
	require.True(t, strings.HasSuffix(awaiting.ID, ":tool_call_completed"), "awaiting-approval event id = %q", awaiting.ID)
	require.NotNil(t, denied, "missing the denied completion event")
	require.True(t, strings.HasSuffix(denied.ID, ":tool_call_completed:denied"), "denied event id = %q", denied.ID)

	var deniedPayload event.ToolCallCompletedPayload
	require.NoError(t, json.Unmarshal(denied.Payload, &deniedPayload))
	require.Equal(t, "denied", deniedPayload.ToolMeta.Status)
	deniedFacts, ok := tool.ParseCardFacts(deniedPayload.DisplayFacts)
	require.True(t, ok, "the denied event carries its facts")
	require.Equal(t, "denied", deniedFacts.Status)
	require.Equal(t, "split milestones", deniedFacts.DenyFeedback)
}

// TestPublishRunEventDrawsTheCompactionLifecycle pins the terminal's reading
// of a compaction's events: each becomes the message that moves its card, and
// the canonical payload reaches the reducer whole.
func TestPublishRunEventDrawsTheCompactionLifecycle(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	defer s.Close()
	got := make(chan any, 8)
	s.PrependUINotify(func(msg any) { got <- msg })
	publish := func(typ string, payload any) {
		t.Helper()
		if err := s.publishRunEvent(context.Background(), event.NewRunEvent("", "run-1", "session-1", typ, payload, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	publish(event.RunEventContextCompacting, event.ContextCompactingPayload{CompactionID: "c1", Trigger: "auto", TokensBefore: 182_000, AgentID: "explorer"})
	publish(event.RunEventContextCompactProgress, event.ContextCompactProgressPayload{CompactionID: "c1", Percent: 40, Phase: event.CompactPhaseSummarizing, AgentID: "explorer"})
	publish(event.RunEventContextCompacted, event.ContextCompactedPayload{
		CompactionID: "c1", AgentID: "explorer", Strategy: "remote_v2", SummarySource: "remote_compaction",
		BoundaryID: "window-3", WindowNumber: 3, Reactive: true, TokensBefore: 182_000, TokensAfter: 64_000,
	})
	publish(event.RunEventContextCompactError, event.ContextCompactFailedPayload{CompactionID: "c2", Cancelled: true})
	next := func() any {
		t.Helper()
		select {
		case msg := <-got:
			return msg
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for a compaction message")
			return nil
		}
	}
	if m, ok := next().(ContextCompactingMsg); !ok || m.CompactionID != "c1" || m.AgentID != "explorer" || m.TokensBefore != 182_000 {
		t.Fatalf("started = %#v", m)
	}
	if m, ok := next().(ContextCompactProgressMsg); !ok || m.Percent != 40 || m.Phase != event.CompactPhaseSummarizing {
		t.Fatalf("progress = %#v", m)
	}
	done, ok := next().(ContextCompactedMsg)
	if !ok || done.Payload.Strategy != "remote_v2" || done.Payload.BoundaryID != "window-3" || done.Payload.WindowNumber != 3 || !done.Payload.Reactive {
		t.Fatalf("compacted = %#v", done)
	}
	// A subagent's compaction leaves the conversation's footer as it was, so
	// the next message is the cancellation, not a budget update.
	if m, ok := next().(ContextCompactFailedMsg); !ok || !m.Cancelled || m.CompactionID != "c2" {
		t.Fatalf("cancelled = %#v", m)
	}
}

func TestRunEventProjectorMapsSubagentSpawn(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	defer s.Close()
	got := make(chan any, 1)
	s.PrependUINotify(func(msg any) { got <- msg })
	evt := event.NewRunEvent("", "run-1", "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
		AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Task: "inspect",
	}, time.Now())
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-got:
		msg, ok := raw.(SubagentSpawnedMsg)
		if !ok || msg.AgentID != "task-1" || msg.Task != "inspect" {
			t.Fatalf("message = %#v", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("projected event was not delivered")
	}
}

// A subagent's provider-executed web search arrives as a run event rather than
// through the StepHook (it has no client-side tool call). It must reach the
// surface as a tool message carrying the roster key, which is what the renderer
// routes on: without the tag the search card would be drawn in the primary
// conversation, and without the message it would not be shown at all.
func TestRunEventProjectorMapsSubagentProviderWebSearch(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	defer s.Close()
	got := make(chan any, 2)
	s.PrependUINotify(func(msg any) { got <- msg })

	evt := event.NewRunEvent("", "child-run-1", "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
		Kind:        event.RunEventToolCompleted,
		StepID:      tool.ProviderWebSearchStepID("ws-1"),
		Description: tool.ProviderWebSearchSummary("forebrain routing", true),
		ToolName:    tool.ProviderWebSearchToolName,
		ToolMeta: event.ToolCallMeta{
			ToolName: tool.ProviderWebSearchToolName,
			Status:   "completed",
			AgentID:  "task-search-1",
		},
	}, time.Now())
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}

	select {
	case raw := <-got:
		msg, ok := raw.(NewMessageMsg)
		if !ok {
			t.Fatalf("message = %#v", raw)
		}
		if msg.Msg.Kind != MsgKindTool || msg.Msg.AgentID != "task-search-1" {
			t.Fatalf("message = %#v, want a tool message tagged with the roster key", msg.Msg)
		}
		if msg.Msg.ToolName != tool.ProviderWebSearchToolName || msg.Msg.Summary != "Searched the web for forebrain routing" {
			t.Fatalf("message = %#v, want the shared web-search step shape", msg.Msg)
		}
		// The renderer keys the per-agent view off this frame's AgentID.
		r := &Reducer{}
		frames := r.Reduce(msg).Frames
		if len(frames) == 0 || frames[len(frames)-1].AgentID != "task-search-1" {
			t.Fatalf("frames = %#v, want the tool frame tagged for the subagent's view", frames)
		}
	case <-time.After(time.Second):
		t.Fatal("projected event was not delivered")
	}
}

type stubRawInputController struct{}

func (stubRawInputController) EnterRaw() error { return nil }
func (stubRawInputController) Restore() error  { return nil }

type shutdownCallRecorder struct {
	calls  []string
	writes string
}

func (r *shutdownCallRecorder) Write(p []byte) (int, error) {
	r.calls = append(r.calls, "disable")
	r.writes += string(p)
	return len(p), nil
}

func (r *shutdownCallRecorder) FlushInput() error {
	r.calls = append(r.calls, "flush")
	return nil
}

func (r *shutdownCallRecorder) Restore() error {
	r.calls = append(r.calls, "restore")
	return nil
}

type fakeSession struct {
	mu                       sync.Mutex
	notify                   func(any)
	viewingSession           string
	dispatched               []string
	shellCommands            []string
	dispatchedDisplay        []string
	dispatchedAttachments    []InputAttachment
	dispatchedLeadingImage   []bool
	sessionIDs               []string
	approvalRecoverySessions []string
	approvalSet              bool
	transcript               string
	transcriptTurns          []statepkg.Message
	sessionEvents            []event.RunEvent
	sessionEventsErr         error
	activeContextTurns       []statepkg.Message
	activeContextErr         error
	occupancyReads           int
	transcriptTurnsErr       error
	recent                   []SessionSummary
	titles                   map[string]string
	permissions              string
	model                    string
	modelRowID               string
	rowWindows               map[string]int64
	skills                   string
	skillToggleOpts          []skill.Entry
	memorySkillOpts          []MemorySkillOption
	promotedMemorySkills     []string
	promoteMemoryErr         error
	chooseFn                 func(turn.SlashChoice) SlashOutcome
	choices                  []turn.SlashChoice
	currentReasoningEffort   string
	syncedConfig             int
	sandboxReply             string
	sandboxArgs              [][]string
	syncConfigErr            error
	appliedSkill             string
	appliedEnabledPaths      []string
	installedSkill           string
	skillActivationName      string
	appliedLoadMode          string
	skillActivationErr       error
	skillVersionStates       map[string]skill.SkillVersionState
	skillVersionOK           map[string]bool
	draftOnlySkills          []skill.Entry
	skillDiffs               []SkillFileDiff
	skillDiffErr             error
	publishedSkill           string
	publishNote              string
	publishVersion           int
	publishErr               error
	discardedSkill           string
	discardErr               error
	restoredSkill            string
	restoredVersion          int
	restoredReplace          bool
	restoreErr               error
	pulledSkill              string
	pulledReplace            bool
	pullErr                  error
	statusReply              string
	mcpReply                 string
	lspReply                 string
	streamSlashReply         map[string]SlashOutcome
	streamSlashFn            func(context.Context, string, string) (SlashOutcome, bool)
	permissionCalls          [][]string
	activePreset             string
	appliedPresets           []string
	applyPresetErr           error
	cancelActive             bool
	cancelCalls              int
	// background is the list of conversations this process is still working
	// on after the user left them (plan 469).
	background []BackgroundConversation
	// busySessions answers tuiRunBusyFor: the conversations a task is
	// running in.
	busySessions map[string]bool
	// cancelSessionCalls records the conversations CancelSessionRun stopped.
	cancelSessionCalls []string
	// mcpSkipResult is what SkipOptionalMCPStartup reports: true means the
	// optional servers were skipped, false means nothing was left to skip. The
	// count records how often Escape consulted it.
	mcpSkipResult        bool
	mcpSkipCalls         int
	cancelAllAgentsCalls int
	cancelSubagentQuery  SubagentControlQuery
	steerAccepted        bool
	steerRetracted       bool
	pendingSteerCountOK  bool
	inputQueues          map[string]*runpkg.InputQueue
	cancelled            chan struct{}
	dispatchStarted      chan struct{}
	dispatchWait         <-chan struct{}
	dispatchCancelWait   <-chan struct{}
	dispatchStartOnce    sync.Once
	dispatchErr          error
	preferredSessionID   string
	// memRoots, when set, backs the MemoryLibrary methods on a real temporary
	// library through the shared memory.FileService; memProjectKey is the
	// project scope's key and memResets records every ResetMemories scope.
	memRoots      *memory.Roots
	memProjectKey string
	memResets     []string
	// memoryRecall is the recall view MemoryRecall answers with, and
	// memoryRecallCalls counts the reads (plan 585).
	memoryRecall       *memory.MemoryRecall
	memoryRecallCalls  int
	browseState        RendererBrowseState
	browseFound        bool
	savedBrowseSession string
	savedBrowseState   RendererBrowseState
	// Subagent conversation seams (plan 007).
	subagentSent        []subagentSendCall
	subagentSendErr     error
	subagentDelivery    runpkg.SubagentDelivery
	subagentPreview     ComposerPendingInputPreview
	recalledSubagent    ComposerSubmission
	recallSubagentOK    bool
	recallSubagentCalls int
	interruptToSend     bool
	interruptSentCalls  int
	// pauseSubagent answers PauseSubagent; subagentPaused answers
	// SubagentPaused per agent key, and a pause that lands sets it.
	pauseSubagent        bool
	pauseSubagentCalls   []string
	subagentPaused       map[string]bool
	cancelSubagentCalls  int
	discardSubagentCalls int
	discardSubagentCount int
	// subagentRunning answers SubagentRunning per agent key; an absent key
	// reads as running, the state a view takes input in.
	subagentRunning    map[string]bool
	contextReportReply string
	contextReportOK    bool
	subagentTokenStats ComposerTokenStats
	// interruptSendMain is the conversation's own Esc seam, kept apart from the
	// subagent pair above: the same field cannot answer both.
	interruptSendMain      bool
	interruptSendMainCalls int
}

type subagentSendCall struct {
	SessionID  string
	AgentKey   string
	Submission ComposerSubmission
}

type recordingSelector struct {
	selects     []selectorCall
	selectSteps []selectorStep
	selectIdx   int
}

type selectorCall struct {
	label         string
	options       []string
	defaultOption string
}

func (s *recordingSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	s.selects = append(s.selects, selectorCall{
		label:         label,
		options:       append([]string(nil), options...),
		defaultOption: defaultOption,
	})
	if s.selectIdx >= len(s.selectSteps) {
		return "", false, nil
	}
	step := s.selectSteps[s.selectIdx]
	s.selectIdx++
	return step.value, step.ok, step.err
}

func (s *recordingSelector) MultiSelect(string, []string, []string) ([]string, bool, error) {
	return nil, false, nil
}

func (s *recordingSelector) Input(string, string) (string, bool, error) { return "", false, nil }
func (s *recordingSelector) Confirm(string, bool) (bool, bool, error)   { return false, false, nil }

// SelectRich records a rich picker as the plain call it amounts to — its
// labels, with the row it opens on as the default — and answers by label.
func (s *recordingSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	labels := make([]string, len(items))
	opensOn := ""
	for i, item := range items {
		labels[i] = item.Label
		if i == defaultIdx {
			opensOn = item.Label
		}
	}
	chosen, ok, err := s.Select(label, labels, opensOn)
	if err != nil || !ok {
		return -1, ok, err
	}
	for i, l := range labels {
		if l == chosen {
			return i, true, nil
		}
	}
	return -1, false, nil
}

func (s *recordingSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *recordingSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

func (f *fakeSession) DispatchSurfaceTurn(_ context.Context, submission turn.TurnSubmission) error {
	f.mu.Lock()
	sessionID := submission.SessionID
	text := submission.UserText
	f.dispatched = append(f.dispatched, text)
	f.dispatchedDisplay = append(f.dispatchedDisplay, submission.DisplayText)
	f.dispatchedAttachments = append([]InputAttachment(nil), submission.Attachments...)
	f.dispatchedLeadingImage = append(f.dispatchedLeadingImage, submission.LeadingImageChip)
	f.sessionIDs = append(f.sessionIDs, sessionID)
	notify := f.notify
	wait := f.dispatchWait
	dispatchErr := f.dispatchErr
	f.dispatchWait = nil
	f.mu.Unlock()
	if f.dispatchStarted != nil {
		f.dispatchStartOnce.Do(func() {
			close(f.dispatchStarted)
		})
	}
	if wait != nil {
		select {
		case <-wait:
		case <-f.cancelled:
			if f.dispatchCancelWait != nil {
				<-f.dispatchCancelWait
			}
			return context.Canceled
		}
	}
	if notify != nil {
		notify(RunStartedMsg{RunID: "r1"})
		if text == "/new" {
			notify(SessionSwitchedMsg{SessionID: "s2", Title: "session two"})
		}
		if text == "/permissions" {
			notify(PermissionManagementRequestedMsg{})
		}
		if text == "/skills" {
			notify(SkillSelectionRequestedMsg{})
		}
		if text == "/plan" {
			notify(SlashPickerRequestedMsg{Picker: &turn.Picker{Command: "model"}})
		}
		if dispatchErr != nil && !submission.CallerRendersReturnedError {
			notify(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: dispatchErr.Error()}})
		} else if dispatchErr == nil {
			notify(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "ok"}})
		}
		runEnded := RunEndedMsg{RunID: "r1"}
		if dispatchErr != nil {
			runEnded.WorkedDuration = time.Second
		}
		notify(runEnded)
	}
	return dispatchErr
}

func (f *fakeSession) RunSurfaceShellCommand(_ context.Context, sessionID string, channel string, rawInput string) error {
	f.mu.Lock()
	f.shellCommands = append(f.shellCommands, rawInput)
	f.sessionIDs = append(f.sessionIDs, sessionID)
	notify := f.notify
	f.mu.Unlock()
	_ = channel
	if notify != nil {
		notify(NewMessageMsg{Msg: Message{Kind: MsgKindTool, ToolName: "shell", Content: "ok", Summary: "ran " + strings.TrimSpace(strings.TrimPrefix(rawInput, "!"))}})
	}
	return nil
}

func (f *fakeSession) SurfaceTranscript(context.Context, string, int) (string, error) {
	return strings.TrimSpace(f.transcript), nil
}

func (f *fakeSession) SurfaceTranscriptMessages(context.Context, string) ([]statepkg.Message, error) {
	if f.transcriptTurnsErr != nil {
		return nil, f.transcriptTurnsErr
	}
	if len(f.transcriptTurns) > 0 {
		return append([]statepkg.Message(nil), f.transcriptTurns...), nil
	}
	text := strings.TrimSpace(f.transcript)
	if text == "" {
		return nil, nil
	}
	return []statepkg.Message{{Role: "system", Content: text}}, nil
}

// SurfaceComposerTokenStats computes the footer budget for the fake's model
// label the way ChatSession computes it for its runner's model. The fake has
// no session rows, so the session id it is handed names nothing it reads.
// rowWindows, when set, plays the twin-row table: a configured row whose
// window differs from what the pair resolves to.
func (f *fakeSession) SurfaceComposerTokenStats(_ string, usage int) ComposerTokenStats {
	provider, model := llm.ParseProviderModelLabel(f.model)
	if strings.TrimSpace(model) == "" {
		return ComposerTokenStats{}
	}
	limits, _ := llm.Lookup(provider, model)
	f.mu.Lock()
	if w, ok := f.rowWindows[strings.TrimSpace(f.modelRowID)]; ok && w > 0 {
		limits.ContextWindow = w
	}
	f.mu.Unlock()
	budget := statepkg.CalculateTokenBudgetWithOptions(usage, model, limits, statepkg.TokenBudgetOptions{})
	if budget.ContextWindow <= 0 {
		return ComposerTokenStats{}
	}
	return composerTokenStatsFromBudget(TokenBudgetUpdatedMsg{TokenUsage: budget.TokenUsage, PercentLeft: budget.PercentLeft, ContextWindow: budget.ContextWindow})
}

func (f *fakeSession) SurfaceActiveContextMessages(ctx context.Context, sessionID string) ([]statepkg.Message, error) {
	if f.activeContextErr != nil {
		return nil, f.activeContextErr
	}
	if f.activeContextTurns != nil {
		return append([]statepkg.Message(nil), f.activeContextTurns...), nil
	}
	return f.SurfaceTranscriptMessages(ctx, sessionID)
}

// SurfaceContextOccupancy mirrors production: the active-context projection's
// last server-reported usage. Reads are counted so a test can prove the
// steady-state turn path performs none.
func (f *fakeSession) SurfaceContextOccupancy(sessionID string) (int, bool) {
	f.mu.Lock()
	f.occupancyReads++
	f.mu.Unlock()
	turns, err := f.SurfaceActiveContextMessages(context.Background(), sessionID)
	if err != nil {
		return 0, false
	}
	return statepkg.TokenCountFromLastAPIResponse(turns), true
}

func (f *fakeSession) SurfaceSessionEvents(context.Context, string) ([]event.RunEvent, error) {
	if f.sessionEventsErr != nil {
		return nil, f.sessionEventsErr
	}
	return append([]event.RunEvent(nil), f.sessionEvents...), nil
}

func (f *fakeSession) SaveSurfaceBrowseState(_ context.Context, sessionID string, browse RendererBrowseState) error {
	f.savedBrowseSession = sessionID
	f.savedBrowseState = browse
	return nil
}

func (f *fakeSession) LoadSurfaceBrowseState(context.Context, string) (RendererBrowseState, bool, error) {
	return f.browseState, f.browseFound, nil
}

func (f *fakeSession) ResumeSession(_ context.Context, sessionID string) (string, string, string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", "", "", nil
	}
	return strings.TrimSpace(sessionID), "resumed " + strings.TrimSpace(sessionID), "", nil
}

func (f *fakeSession) ActivateSessionModel(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (f *fakeSession) SelectModel(_ context.Context, _ string, _ turn.ModelChoice, _ *string) error {
	return nil
}

func (f *fakeSession) ListSessionsRecent(_ context.Context, limit int) ([]SessionSummary, error) {
	if f.recent == nil {
		return nil, nil
	}
	// Mirror the real store contract: the requested limit bounds the page.
	if limit > 0 && len(f.recent) > limit {
		return append([]SessionSummary(nil), f.recent[:limit]...), nil
	}
	return append([]SessionSummary(nil), f.recent...), nil
}

func (f *fakeSession) SessionTitle(_ context.Context, id string) (string, error) {
	return f.titles[id], nil
}

func (f *fakeSession) ModelSummaryString() string {
	return f.model
}

func (f *fakeSession) SkillListString() string {
	return f.skills
}

func (f *fakeSession) AvailableSkillToggleOptions() []skill.Entry {
	return append([]skill.Entry(nil), f.skillToggleOpts...)
}

func (f *fakeSession) MemorySkillOptions() []MemorySkillOption {
	return append([]MemorySkillOption(nil), f.memorySkillOpts...)
}

func (f *fakeSession) PromoteMemorySkills(names []string) (string, error) {
	f.promotedMemorySkills = append([]string(nil), names...)
	if f.promoteMemoryErr != nil {
		return "", f.promoteMemoryErr
	}
	return "skills: promoted " + strings.Join(names, ", "), nil
}

func (f *fakeSession) HandleSandboxSlash(sessionID, channel string, args []string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sandboxArgs = append(f.sandboxArgs, args)
	if strings.TrimSpace(f.sandboxReply) == "" {
		return "", false
	}
	return f.sandboxReply, true
}

func (f *fakeSession) SyncConfig(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncedConfig++
	return f.syncConfigErr
}

func (f *fakeSession) CurrentModelOption() string {
	return strings.TrimSpace(f.model)
}

func (f *fakeSession) CurrentModelReasoningEffort() string {
	return strings.TrimSpace(f.currentReasoningEffort)
}

func (f *fakeSession) CurrentModelRowID() string {
	return strings.TrimSpace(f.modelRowID)
}

func (f *fakeSession) ApplySkillSelection(label string) (string, error) {
	f.appliedSkill = label
	return "skill: " + label, nil
}

func (f *fakeSession) ApplySkillLoadMode(skillPath string, mode string) (string, error) {
	f.appliedLoadMode = strings.TrimSpace(skillPath) + ":" + strings.TrimSpace(mode)
	return "skills: load mode " + f.appliedLoadMode, nil
}

func (f *fakeSession) ApplySkillEnabledSelection(enabledPaths []string) (string, error) {
	f.appliedEnabledPaths = append([]string(nil), enabledPaths...)
	return "skills toggled: " + strings.Join(enabledPaths, ","), nil
}

func (f *fakeSession) InstallSkillPackageAsync(_ context.Context, sourceRef string, destScope string) {
	f.installedSkill = strings.TrimSpace(sourceRef) + ":" + strings.TrimSpace(destScope)
}

func (f *fakeSession) SkillSelectionByName(name string) (string, string, error) {
	f.skillActivationName = strings.TrimSpace(name)
	if f.skillActivationErr != nil {
		return "", "", f.skillActivationErr
	}
	return strings.TrimSpace(name), "/skills/" + strings.TrimSpace(name) + "/SKILL.md", nil
}

func (f *fakeSession) SkillVersionState(entry skill.Entry) (skill.SkillVersionState, bool) {
	key := strings.TrimSpace(entry.Path)
	state, ok := f.skillVersionStates[key]
	if !ok {
		return skill.SkillVersionState{}, false
	}
	if f.skillVersionOK != nil {
		return state, f.skillVersionOK[key]
	}
	return state, state.StateLabel() != ""
}

func (f *fakeSession) PublishSkill(entry skill.Entry, note string) (int, error) {
	f.publishedSkill = strings.TrimSpace(entry.Name)
	f.publishNote = note
	return f.publishVersion, f.publishErr
}

func (f *fakeSession) DiscardSkillDraft(entry skill.Entry) error {
	f.discardedSkill = strings.TrimSpace(entry.Name)
	return f.discardErr
}

func (f *fakeSession) RestoreSkillVersion(entry skill.Entry, version int, replaceDraft bool) error {
	f.restoredSkill = strings.TrimSpace(entry.Name)
	f.restoredVersion = version
	f.restoredReplace = replaceDraft
	return f.restoreErr
}

func (f *fakeSession) PullSkillUpdate(entry skill.Entry, replaceDraft bool) error {
	f.pulledSkill = strings.TrimSpace(entry.Name)
	f.pulledReplace = replaceDraft
	return f.pullErr
}

func (f *fakeSession) SkillDiff(skill.Entry, string, string) ([]SkillFileDiff, error) {
	return append([]SkillFileDiff(nil), f.skillDiffs...), f.skillDiffErr
}

func (f *fakeSession) DraftOnlySkills() []skill.Entry {
	return append([]skill.Entry(nil), f.draftOnlySkills...)
}

func (f *fakeSession) HandleStatusSlash(sessionID, channel string, side bool) (string, bool) {
	_, _, _ = sessionID, channel, side
	if strings.TrimSpace(f.statusReply) == "" {
		return "", false
	}
	return f.statusReply, true
}

func (f *fakeSession) PermissionPresets(sessionID string) ([]safety.ApprovalPreset, string) {
	_ = sessionID
	return safety.BuiltinApprovalPresets(), f.activePreset
}

func (f *fakeSession) ApplyPermissionPreset(sessionID, presetID string) (string, error) {
	_ = sessionID
	if f.applyPresetErr != nil {
		return "", f.applyPresetErr
	}
	f.appliedPresets = append(f.appliedPresets, presetID)
	f.activePreset = presetID
	return "permissions: applied " + presetID, nil
}

func (f *fakeSession) HandlePermissionsSlash(sessionID, channel string, args []string) (string, bool) {
	_, _, _ = sessionID, channel, args
	cp := append([]string(nil), args...)
	f.permissionCalls = append(f.permissionCalls, cp)
	if len(args) == 0 {
		if strings.TrimSpace(f.permissions) != "" {
			return f.permissions, true
		}
		return "Permissions\n\n- Mode: on-request", true
	}
	return "permissions handled: " + strings.Join(args, " "), true
}

func (f *fakeSession) HandleMCPSlash(sessionID, channel string) (string, bool) {
	_, _ = sessionID, channel
	if strings.TrimSpace(f.mcpReply) == "" {
		return "", false
	}
	return f.mcpReply, true
}

func (f *fakeSession) HandleLSPSlash(sessionID, channel string) (string, bool) {
	_, _ = sessionID, channel
	if strings.TrimSpace(f.lspReply) == "" {
		return "", false
	}
	return f.lspReply, true
}

func (f *fakeSession) ChooseSurfaceSlash(_ context.Context, _ string, choice turn.SlashChoice) SlashOutcome {
	f.choices = append(f.choices, choice)
	if f.chooseFn != nil {
		return f.chooseFn(choice)
	}
	return SlashOutcome{Handled: true}
}

func (f *fakeSession) ExecuteSurfaceSlash(ctx context.Context, sessionID string, line string) (SlashOutcome, bool) {
	if f.streamSlashFn != nil {
		return f.streamSlashFn(ctx, sessionID, line)
	}
	_, _ = sessionID, line
	if f.streamSlashReply == nil {
		return SlashOutcome{}, false
	}
	out, ok := f.streamSlashReply[strings.TrimSpace(line)]
	return out, ok
}

func (f *fakeSession) PreferredSurfaceTranscriptSessionID(context.Context) string {
	if strings.TrimSpace(f.preferredSessionID) != "" {
		return strings.TrimSpace(f.preferredSessionID)
	}
	return "s1"
}
func (f *fakeSession) NewSessionID(string) string { return "s1" }

// Approval display records are the real session's job against its store; the
// fake only has to show the sink it can take one.
func (f *fakeSession) RecordApprovalGate(turn.ToolApprovalRequest) {}

func (f *fakeSession) RecordApprovalDecision(turn.ToolApprovalRequest, turn.ToolApprovalDecision, string) {
}

func (f *fakeSession) PrependUINotify(fn func(any)) {
	f.mu.Lock()
	f.notify = fn
	f.mu.Unlock()
}

func (f *fakeSession) SetViewingSession(sessionID string) {
	f.mu.Lock()
	f.viewingSession = strings.TrimSpace(sessionID)
	f.mu.Unlock()
}

func (f *fakeSession) StartApprovalRecovery(sessionID string) {
	f.mu.Lock()
	f.approvalRecoverySessions = append(f.approvalRecoverySessions, strings.TrimSpace(sessionID))
	f.mu.Unlock()
}

func (f *fakeSession) SetToolApprovalSink(turn.ToolApprovalDecisionSink) {
	f.mu.Lock()
	f.approvalSet = true
	f.mu.Unlock()
}

// SkipOptionalMCPStartup is the interactive half of the MCP ready barrier: it
// reports whether it skipped anything the run can do without.
func (f *fakeSession) SkipOptionalMCPStartup() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mcpSkipCalls++
	return f.mcpSkipResult
}

func (f *fakeSession) CancelActiveRun() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	if f.cancelled != nil {
		select {
		case <-f.cancelled:
		default:
			close(f.cancelled)
		}
	}
	return f.cancelActive
}

func (f *fakeSession) AgentRosterSnapshot(sessionID string) AgentRosterSnapshot {
	_ = sessionID
	return AgentRosterSnapshot{Rows: []AgentRosterRow{}}
}

// BackgroundConversations is the background-conversation seam the /peers
// panel reads (plan 469): the conversations still running in this process,
// other than the one on screen.
func (f *fakeSession) BackgroundConversations(sessionID string) []BackgroundConversation {
	f.mu.Lock()
	defer f.mu.Unlock()
	current := strings.TrimSpace(sessionID)
	out := make([]BackgroundConversation, 0, len(f.background))
	for _, bg := range f.background {
		if current != "" && strings.TrimSpace(bg.SessionID) == current {
			continue
		}
		out = append(out, bg)
	}
	return out
}

// CancelSessionRun stops one conversation's work, and records which
// conversation it was asked to stop.
func (f *fakeSession) CancelSessionRun(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelSessionCalls = append(f.cancelSessionCalls, strings.TrimSpace(sessionID))
	return true
}

// tuiRunBusyFor answers whether one conversation is busy: the same question
// the engine's during-run gate asks (plan 469).
func (f *fakeSession) tuiRunBusyFor(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busySessions[strings.TrimSpace(sessionID)]
}

func (f *fakeSession) CancelSubagent(query SubagentControlQuery) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelSubagentQuery = query
	f.cancelSubagentCalls++
	return true
}

func (f *fakeSession) PauseSubagent(_ string, agentKey string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseSubagentCalls = append(f.pauseSubagentCalls, agentKey)
	if !f.pauseSubagent {
		return false
	}
	if f.subagentPaused == nil {
		f.subagentPaused = make(map[string]bool)
	}
	f.subagentPaused[agentKey] = true
	return true
}

func (f *fakeSession) SubagentPaused(_ string, agentKey string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subagentPaused[agentKey]
}

func (f *fakeSession) CancelAllAgents() AgentCancelSummary {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelAllAgentsCalls++
	return AgentCancelSummary{Main: 1, Subagents: 1}
}

// SurfaceInputQueue hands the fake's conversation queue to the surface. The
// queue carries a live runtime, so a steer the surface enqueues is admitted
// exactly the way a running turn admits it; tests that need the refused lane
// detach the runtime first.
func (f *fakeSession) SurfaceInputQueue(sessionID string) *runpkg.InputQueue {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inputQueues == nil {
		f.inputQueues = map[string]*runpkg.InputQueue{}
	}
	q := f.inputQueues[sessionID]
	if q == nil {
		q = runpkg.NewInputQueue()
		q.Attach(runpkg.NewTurnInputRuntime())
		f.inputQueues[sessionID] = q
	}
	return q
}

// enqueueSteer, enqueueRejected and enqueueFollowUp are the test-side ways to
// load the conversation's queue the way the surface's keypress paths do.
func (f *fakeSession) enqueueSteer(sessionID string, submission ComposerSubmission) {
	f.SurfaceInputQueue(sessionID).Steer(queueInput(submission))
}

func (f *fakeSession) enqueueRejected(sessionID string, submission ComposerSubmission) {
	f.SurfaceInputQueue(sessionID).FollowUp(rejectedQueueInput(submission))
}

func (f *fakeSession) enqueueFollowUp(sessionID string, submission ComposerSubmission) {
	f.SurfaceInputQueue(sessionID).FollowUp(queueInput(submission))
}

// The subagent-conversation seams (plan 007). Each records the call and answers
// with the canned value the test set.

func (f *fakeSession) SendToSubagent(sessionID, agentKey string, submission ComposerSubmission) (runpkg.SubagentDelivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subagentSent = append(f.subagentSent, subagentSendCall{SessionID: sessionID, AgentKey: agentKey, Submission: submission})
	if f.subagentSendErr != nil {
		return "", f.subagentSendErr
	}
	if f.subagentDelivery == "" {
		return runpkg.SubagentDeliverySteered, nil
	}
	return f.subagentDelivery, nil
}

func (f *fakeSession) SubagentRunning(_ string, agentKey string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	running, ok := f.subagentRunning[agentKey]
	if !ok {
		// A fixture that never says otherwise has a subagent at work: that is
		// the state in which a view takes input, which is what the older tests
		// assume.
		return true
	}
	return running
}

func (f *fakeSession) SubagentInputPreview(_ string, _ string) ComposerPendingInputPreview {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subagentPreview
}

func (f *fakeSession) RecallSubagentInput(_ string, _ string) (ComposerSubmission, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recallSubagentCalls++
	return f.recalledSubagent, f.recallSubagentOK
}

func (f *fakeSession) InterruptSubagentToSend(_ string, _ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interruptSentCalls++
	return f.interruptToSend
}

func (f *fakeSession) InterruptToSend(_ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interruptSendMainCalls++
	return f.interruptSendMain
}

func (f *fakeSession) DiscardSubagentInput(_ string, _ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discardSubagentCalls++
	return f.discardSubagentCount
}

func (f *fakeSession) SubagentContextReport(_ string, _ string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contextReportReply, f.contextReportOK
}

func (f *fakeSession) SubagentComposerTokenStats(_ string, _ string) ComposerTokenStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subagentTokenStats
}

// fakeMemoryLibrary wires the fake session's MemoryLibrary onto a real
// temporary library through the shared FileService, so the panel's tests read
// and write files the way the panel will.
func (f *fakeSession) memoryLibraryScope(scope string) (memory.FileScope, error) {
	if f.memRoots == nil {
		return memory.FileScope{}, fmt.Errorf("memory library unavailable")
	}
	switch scope {
	case memoryScopeProject:
		projectScope, ok := memory.ProjectScope(f.memProjectKey)
		if !ok {
			return memory.FileScope{}, fmt.Errorf("this session has no project memory scope")
		}
		return memory.FileScope{Root: f.memRoots.Scope(projectScope), Name: memoryScopeProject}, nil
	case memoryScopeGlobal:
		return memory.FileScope{Root: f.memRoots.Scope(memory.GlobalScope()), Name: memoryScopeGlobal}, nil
	}
	return memory.FileScope{}, fmt.Errorf("unknown memory scope")
}

func (f *fakeSession) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return memory.FileService{}.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})
}

func (f *fakeSession) ReadMemoryFile(scope, rel string) (memory.FileContent, error) {
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		return memory.FileContent{}, err
	}
	return memory.FileService{}.Read(fileScope, rel)
}

func (f *fakeSession) WriteMemoryFile(scope, rel string, content []byte) error {
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		return err
	}
	return memory.FileService{}.Write(fileScope, rel, content)
}

func (f *fakeSession) DeleteMemoryFile(scope, rel string) error {
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		return err
	}
	return memory.FileService{}.Delete(fileScope, rel)
}

func (f *fakeSession) NewMemoryNoteRelPath(scope, title string) (string, error) {
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		return "", err
	}
	return memory.FileService{}.NewNoteRelPath(fileScope, title, time.Now())
}

// MemoryRecall answers the footer's and the overlay's recall read with the
// fixture the test set, recording that it was asked.
func (f *fakeSession) MemoryRecall(_ context.Context, _ string) (*memory.MemoryRecall, error) {
	f.memoryRecallCalls++
	return f.memoryRecall, nil
}

func (f *fakeSession) ResetMemories(_ context.Context, scope string) error {
	f.memResets = append(f.memResets, scope)
	fileScope, err := f.memoryLibraryScope(scope)
	if err != nil {
		if scope == "all" {
			// A scoped reset without roots clears nothing but records the ask.
			return nil
		}
		return err
	}
	return memory.Clear(fileScope.Root)
}

// newFakeMemorySession builds a fake session whose memory library is a real
// temporary library with the two scope roots laid out.
func newFakeMemorySession(t *testing.T) (*fakeSession, memory.Root, memory.Root) {
	t.Helper()
	roots, err := memory.ResolveRootsForAgent(filepath.Join(t.TempDir(), "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	global := roots.Scope(memory.GlobalScope())
	project := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: "-Test-memfiles"})
	for _, root := range []memory.Root{global, project} {
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	session := &fakeSession{memRoots: &roots, memProjectKey: "-Test-memfiles"}
	return session, global, project
}

func TestHandleIdleHotkeyPasteImageSeedsPlaceholderDraft(t *testing.T) {
	drainInteractiveInputSeedQueue()
	t.Cleanup(drainInteractiveInputSeedQueue)

	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	handled := handleIdleHotkey(context.Background(), session, renderer, state, ClipboardImageFunc(func(context.Context) (InputAttachment, error) {
		return InputAttachment{Path: "/tmp/forebrain-clipboard-test.png", MIMEType: "image/png"}, nil
	}), nil, hotkeyPasteImage)
	if !handled {
		t.Fatal("expected paste-image hotkey handled")
	}
	if state.composer.DraftText != "[Image #1]" {
		t.Fatalf("expected placeholder in draft, got %q", state.composer.DraftText)
	}
	if state.composer.Cursor != len([]rune("[Image #1]")) {
		t.Fatalf("expected cursor after placeholder, got %d", state.composer.Cursor)
	}
	if strings.Contains(out.String(), "image attached") {
		t.Fatalf(" image paste should not render a transient status frame, got %q", out.String())
	}
	select {
	case seed := <-interactiveInputSeedCh:
		if seed.text != "[Image #1]" {
			t.Fatalf("expected raw input seed after placeholder, got %q", seed.text)
		}
	default:
		t.Fatal("expected raw input seed for image placeholder")
	}
}

func TestHandleIdleHotkeyPasteImageIgnoresTextClipboardSilently(t *testing.T) {
	drainInteractiveInputSeedQueue()
	t.Cleanup(drainInteractiveInputSeedQueue)

	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	handled := handleIdleHotkey(context.Background(), session, renderer, state, ClipboardImageFunc(func(context.Context) (InputAttachment, error) {
		return InputAttachment{}, errClipboardNoImage
	}), nil, hotkeyPasteImage)
	if !handled {
		t.Fatal("expected paste-image hotkey handled")
	}
	if out.String() != "" {
		t.Fatalf("expected no output for a text clipboard, got %q", out.String())
	}
	if state.composer.DraftText != "" || len(state.composer.Attachments) != 0 {
		t.Fatalf("expected composer untouched, got draft=%q attachments=%d", state.composer.DraftText, len(state.composer.Attachments))
	}
}

func TestClipboardImageToolExitStatusMeansNoImage(t *testing.T) {
	// A command that exits non-zero without producing an image. "false" is
	// the Unix spelling; Windows has no such binary, so cmd exits instead.
	exitOne := exec.Command("false")
	if runtime.GOOS == "windows" {
		exitOne = exec.Command("cmd", "/c", "exit 1")
	}
	err := runClipboardImageTool(exitOne)
	if !errors.Is(err, errClipboardNoImage) {
		t.Fatalf("expected a non-zero exit to mean no image, got %v", err)
	}
	err = runClipboardImageTool(exec.Command("forebrain-clipboard-tool-that-does-not-exist"))
	if err == nil || errors.Is(err, errClipboardNoImage) {
		t.Fatalf("expected a missing helper to stay a real error, got %v", err)
	}
}

func TestBuildComposerTextKeepsAttachmentsInline(t *testing.T) {
	got := buildComposerText("hello", []PendingPaste{{Placeholder: "[Pasted Content 12 chars]"}}, []InputAttachment{{Path: "/tmp/a.png"}})
	if got != "hello [Pasted Content 12 chars] [Image #1]" {
		t.Fatalf("expected inline composer text, got %q", got)
	}
}

func TestBuildComposerTextDoesNotDuplicateInlineImagePlaceholder(t *testing.T) {
	got := buildComposerText("[Image #1]ssss", nil, []InputAttachment{{Path: "/tmp/a.png"}})
	if got != "[Image #1]ssss" {
		t.Fatalf("expected existing image placeholder kept once, got %q", got)
	}
}

func TestBuildComposerDisplayTextColorsImagePlaceholder(t *testing.T) {
	got := buildComposerDisplayText("hello", nil, []InputAttachment{{Path: "/tmp/a.png"}})
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI styling in composer display text, got %q", got)
	}
	if strings.Contains(got, "[1m") || strings.Contains(got, ";1m") {
		t.Fatalf("did not expect bold image placeholder styling, got %q", got)
	}
	if !strings.Contains(stripANSI(got), "hello [Image #1]") {
		t.Fatalf("expected readable composer display text, got %q", got)
	}
}

// TestComposerCardKeepsItsBackgroundAfterAnImageChip: the chip ends in a full
// reset, so it is the card row that must put the card's background back under
// the text typed after it.
func TestComposerCardKeepsItsBackgroundAfterAnImageChip(t *testing.T) {
	got := buildComposerDisplayText("[Image #1]这张图片", nil, []InputAttachment{{Path: "/tmp/a.png"}})
	if !strings.Contains(stripANSI(got), "[Image #1]这张图片") {
		t.Fatalf("expected readable display text, got %q", got)
	}
	row := strings.TrimSuffix(renderSharedBlockPromptLine(got, 40), "\r\n")
	cells := rowCellBackgrounds(row)
	card := cells[len(cells)-1] // the pad, which is the card by construction
	chip := displayLineWidth("› [Image #1]")
	for c := chip; c < len(cells); c++ {
		if cells[c] != card {
			t.Fatalf("cell %d after the chip must be on the card background %q, got %q: %q", c, card, cells[c], row)
		}
	}
}

func TestStreamStateAppendPasteFoldsLargeContentAndExpansionRestoresBody(t *testing.T) {
	var state streamState
	pasted := strings.Repeat("a", largePasteCharThreshold+5)
	state.appendPaste(pasted)
	if len(state.composer.PendingPastes) != 1 {
		t.Fatalf("expected one folded paste, got %#v", state.composer.PendingPastes)
	}
	display := state.composerDisplay()
	if !strings.Contains(display, "[Pasted Content ") {
		t.Fatalf("expected pasted placeholder, got %q", display)
	}
	actual := expandComposerText(buildComposerText("", state.composer.PendingPastes, nil), state.composer.PendingPastes)
	if actual != pasted {
		t.Fatalf("expected placeholder expansion to restore pasted body, got %q", actual)
	}
}

func TestHistoryRecallSubmissionRestoresImageAndLargePaste(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "clip.png")
	writeTinyPNG(t, imagePath)
	placeholder := "[Pasted Content 1200 chars]"
	pasted := strings.Repeat("payload", 200)
	line := "inspect [Image #1] " + placeholder
	attachment := InputAttachment{Path: imagePath, MIMEType: "image/png", Label: "clip.png"}
	paste := PendingPaste{ID: "paste-1", Content: pasted, Placeholder: placeholder}
	state := &streamState{}
	ev := inputEvent{
		kind:              inputEventDraft,
		draft:             line,
		cursor:            len([]rune(line)),
		historyNavigation: true,
		historyIndex:      0,
		historyEntry: rawInputHistoryEntry{
			Text: line, Attachments: []InputAttachment{attachment}, PendingPastes: []PendingPaste{paste},
		},
	}
	state.prepareHistoryDraft(ev, line)
	state.syncPendingPastesWithDraft(line)
	state.syncAttachmentsWithDraft(line)
	state.composer.DraftText = line
	state.composer.Cursor = ev.cursor
	state.composer.Text = line

	submission, ok := state.composerSubmission()
	if !ok {
		t.Fatal("expected recalled composer submission")
	}
	if strings.Contains(submission.Text, placeholder) || !strings.Contains(submission.Text, pasted) {
		t.Fatalf("submission did not restore pasted content: %q", submission.Text)
	}
	if strings.Contains(submission.Text, "[Image #1]") {
		t.Fatalf("image placeholder leaked into model text: %q", submission.Text)
	}
	if len(submission.Parts) != 3 || submission.Parts[1].Type != llm.ContentTypeImageBase64 || submission.Parts[1].MIMEType != "image/png" ||
		!strings.HasPrefix(submission.Parts[2].Text, "[Image: source: ") {
		t.Fatalf("recalled image was not restored as an image part and its source line: %#v", submission.Parts)
	}
}

// TestComposerSubmissionPartsReadAsTheTypedWords pins what the composer puts
// in each of its three texts: the parts the model is read from carry the words
// the person typed (the paste expanded, the chip stripped), the source note
// rides once after the image, and the display text keeps the chip the row and
// the live frame show. A draft holding nothing but a picture has no words at
// all — the sentence that stands in for them is the surface's, not the
// composer's.
func TestComposerSubmissionPartsReadAsTheTypedWords(t *testing.T) {
	img := newTestPNG(t)
	attachments := []InputAttachment{{Path: img, Label: "probe.png", MIMEType: "image/png"}}

	draft := "[Image #1] 如截图所示"
	state := &streamState{composer: ComposerState{
		Text: draft, DraftText: draft, Cursor: len([]rune(draft)), Attachments: attachments,
	}}
	sub, ok := state.composerSubmission()
	require.True(t, ok)
	require.Equal(t, "如截图所示", strings.TrimSpace(llm.TextWithoutImageSourceNotes(sub.Parts)))
	require.NotContains(t, llm.TextWithoutImageSourceNotes(sub.Parts), "[Image #")
	require.NotContains(t, llm.TextWithoutImageSourceNotes(sub.Parts), "[Image: source:")
	require.Len(t, sub.Parts, 3, "text part, image part, source note")
	require.Equal(t, llm.ImageSourceNote(img), sub.Parts[2].Text, "the note rides once, after the image")
	require.Contains(t, sub.DisplayText, "[Image #1]")

	imageOnly := "[Image #1]"
	state = &streamState{composer: ComposerState{
		Text: imageOnly, DraftText: imageOnly, Cursor: len([]rune(imageOnly)), Attachments: attachments,
	}}
	sub, ok = state.composerSubmission()
	require.True(t, ok)
	require.Equal(t, "", llm.TextWithoutImageSourceNotes(sub.Parts))
	require.Equal(t, imageOnly, sub.DisplayText)
}

func TestHistoryBrowseDownRestoresOriginalDraftMetadata(t *testing.T) {
	originalAttachment := InputAttachment{Path: "/tmp/original.png", MIMEType: "image/png"}
	originalPaste := PendingPaste{Content: "original", Placeholder: "[Pasted Content 8 chars]"}
	state := &streamState{composer: ComposerState{
		DraftText:     "draft [Image #1] [Pasted Content 8 chars]",
		Attachments:   []InputAttachment{originalAttachment},
		PendingPastes: []PendingPaste{originalPaste},
	}}
	historyLine := "old [Image #1]"
	state.prepareHistoryDraft(inputEvent{
		historyNavigation: true,
		historyIndex:      0,
		historyEntry: rawInputHistoryEntry{
			Text: historyLine, Attachments: []InputAttachment{{Path: "/tmp/old.png", MIMEType: "image/png"}},
		},
	}, historyLine)
	state.composer.DraftText = historyLine
	state.prepareHistoryDraft(inputEvent{historyNavigation: true, historyIndex: -1}, "draft [Image #1] [Pasted Content 8 chars]")
	if len(state.composer.Attachments) != 1 || state.composer.Attachments[0] != originalAttachment ||
		len(state.composer.PendingPastes) != 1 || state.composer.PendingPastes[0] != originalPaste {
		t.Fatalf("original draft metadata was not restored: %+v", state.composer)
	}
}

// applyDraftEvent feeds one draft event through the same steps the event loop
// takes: history bookkeeping first, then the draft update that decides whether a
// picker opens.
func applyDraftEvent(state *streamState, ev inputEvent) {
	state.prepareHistoryDraft(ev, ev.draft)
	state.composer.Cursor = composerCursorClamp(ev.draft, ev.cursor)
	state.composer.HandleDraftUpdate(ev.draft, nil)
}

func historyRecallEvent(index int, text string) inputEvent {
	return inputEvent{
		kind:              inputEventDraft,
		draft:             text,
		cursor:            len([]rune(text)),
		historyNavigation: true,
		historyIndex:      index,
		historyEntry:      rawInputHistoryEntry{Text: text},
	}
}

// A recalled "/command" or "@file" must not open its picker: an open picker
// takes Up and Down for its own rows (the raw reader routes arrows by
// slashOverlayActive / mentionOverlayActive), so the user could not walk on to
// the next history entry.
func TestHistoryRecallDoesNotOpenPickers(t *testing.T) {
	for _, recalled := range []string{"/model", "/mo", "/", "/resume abc", "look at @pkg/tu"} {
		t.Run(recalled, func(t *testing.T) {
			state := &streamState{}
			applyDraftEvent(state, historyRecallEvent(0, recalled))
			if state.composer.SlashOverlay != nil || state.composer.MentionOverlay != nil {
				t.Fatalf("recalling %q opened a picker: slash=%+v mention=%+v", recalled, state.composer.SlashOverlay, state.composer.MentionOverlay)
			}
			// Walking on to an older entry keeps the pickers closed.
			applyDraftEvent(state, historyRecallEvent(1, "/status"))
			if state.composer.SlashOverlay != nil {
				t.Fatalf("second recall opened the slash picker: %+v", state.composer.SlashOverlay)
			}
			// A caret move is not an edit and does not leave history browsing.
			moved := historyRecallEvent(1, "/status")
			moved.historyNavigation = false
			moved.cursor = 2
			applyDraftEvent(state, moved)
			if state.composer.SlashOverlay != nil || !state.composer.HistoryBrowsing {
				t.Fatalf("caret move reopened the picker or left history browsing: %+v", state.composer)
			}
		})
	}
}

// Editing a recalled draft is typing again, so the picker opens as usual; and
// Down back to the user's own draft re-reads that draft.
func TestHistoryRecallEditAndReturnReopenPickers(t *testing.T) {
	state := &streamState{}
	applyDraftEvent(state, historyRecallEvent(0, "/model"))
	if state.composer.SlashOverlay != nil {
		t.Fatal("recall opened the slash picker")
	}
	applyDraftEvent(state, inputEvent{kind: inputEventDraft, draft: "/mode", cursor: 5})
	if state.composer.HistoryBrowsing {
		t.Fatal("editing the recalled draft must leave history browsing")
	}
	if state.composer.SlashOverlay == nil || !state.composer.SlashOverlay.Active {
		t.Fatalf("editing a recalled command must reopen the picker, got %+v", state.composer.SlashOverlay)
	}

	state = &streamState{}
	applyDraftEvent(state, historyRecallEvent(0, "/model"))
	applyDraftEvent(state, inputEvent{kind: inputEventDraft, draft: "/st", cursor: 3, historyNavigation: true, historyIndex: -1})
	if state.composer.HistoryBrowsing {
		t.Fatal("Down to the original draft must leave history browsing")
	}
	if state.composer.SlashOverlay == nil || state.composer.SlashOverlay.FilterText != "st" {
		t.Fatalf("returning to a typed '/st' must reopen the picker on it, got %+v", state.composer.SlashOverlay)
	}
}

// Switching to another view while a recall is on screen ends the browse: the
// raw reader's history position is reset by the reseed, and the incoming view's
// draft is its own, so its pickers must work from the first keystroke.
func TestApplyComposerDraftEndsHistoryBrowse(t *testing.T) {
	state := &streamState{composer: ComposerState{
		DraftText:   "old [Image #1]",
		Attachments: []InputAttachment{{Path: "/tmp/original.png", MIMEType: "image/png"}},
	}}
	applyDraftEvent(state, historyRecallEvent(0, "/model"))
	if !state.composer.HistoryBrowsing {
		t.Fatal("setup: recall must start a history browse")
	}

	state.applyComposerDraft(composerDraft{DraftText: "/st", Cursor: 3})
	if state.composer.HistoryBrowsing || state.historyDraftAttachments != nil || state.historyDraftPastes != nil {
		t.Fatalf("view switch left the history browse running: %+v", state.composer)
	}
	state.composer.HandleDraftUpdate("/st", nil)
	if state.composer.SlashOverlay == nil || state.composer.SlashOverlay.FilterText != "st" {
		t.Fatalf("the incoming view's '/st' must open the picker, got %+v", state.composer.SlashOverlay)
	}
}

// A paste or an image attached over a recall reseeds the raw reader, which then
// forgets its history position, so the browse ends with it. The draft event the
// reseed sends back carries the same text the composer already holds, which is
// why the browse cannot be left to end on "the draft changed".
func TestReseedingTheReaderEndsHistoryBrowse(t *testing.T) {
	actions := map[string]func(*streamState){
		"inline paste": func(s *streamState) { s.appendPaste("x") },
		"folded paste": func(s *streamState) { s.appendPaste(strings.Repeat("y", largePasteCharThreshold+1)) },
		"image": func(s *streamState) {
			s.appendImageAttachment(InputAttachment{Path: "/tmp/a.png", MIMEType: "image/png"})
		},
	}
	for name, act := range actions {
		t.Run(name, func(t *testing.T) {
			state := &streamState{composer: ComposerState{
				DraftText:   "my draft [Image #1]",
				Attachments: []InputAttachment{{Path: "/tmp/original.png", MIMEType: "image/png"}},
			}}
			applyDraftEvent(state, historyRecallEvent(0, "/model"))
			if !state.composer.HistoryBrowsing {
				t.Fatal("setup: recall must start a history browse")
			}

			act(state)
			if state.composer.HistoryBrowsing || state.historyDraftAttachments != nil || state.historyDraftPastes != nil {
				t.Fatalf("reseeding the reader left the history browse running: %+v", state.composer)
			}
			// The reseed's own draft event: same text as the composer holds.
			state.composer.HandleDraftUpdate(state.composer.DraftText, nil)
			if state.composer.SlashOverlay == nil {
				t.Fatalf("a '/' draft after the reseed must open the picker, draft %q", state.composer.DraftText)
			}
		})
	}
}

func TestStreamStateAppendPasteMatchesLargePasteThreshold(t *testing.T) {
	var state streamState
	exact := strings.Repeat("x", largePasteCharThreshold)
	state.appendPaste(exact)
	if len(state.composer.PendingPastes) != 0 {
		t.Fatalf("expected exact-threshold paste to stay inline, got %#v", state.composer.PendingPastes)
	}
	if state.composer.Text != exact {
		t.Fatalf("expected exact-threshold paste in composer text, got %q", state.composer.Text)
	}

	var largeState streamState
	large := strings.Repeat("y", largePasteCharThreshold+1)
	largeState.appendPaste(large)
	if len(largeState.composer.PendingPastes) != 1 {
		t.Fatalf("expected over-threshold paste to fold, got %#v", largeState.composer.PendingPastes)
	}
	if largeState.composer.PendingPastes[0].Placeholder != "[Pasted Content 1001 chars]" {
		t.Fatalf("unexpected folded placeholder: %q", largeState.composer.PendingPastes[0].Placeholder)
	}
}

func TestStreamStateAppendPasteNumbersDuplicatePlaceholders(t *testing.T) {
	var state streamState
	first := strings.Repeat("a", largePasteCharThreshold+4)
	second := strings.Repeat("b", largePasteCharThreshold+4)
	third := strings.Repeat("c", largePasteCharThreshold+4)

	state.appendPaste(first)
	state.appendPaste(second)
	state.appendPaste(third)

	if len(state.composer.PendingPastes) != 3 {
		t.Fatalf("expected three folded pastes, got %#v", state.composer.PendingPastes)
	}
	want := []string{
		"[Pasted Content 1004 chars]",
		"[Pasted Content 1004 chars] #2",
		"[Pasted Content 1004 chars] #3",
	}
	for i, placeholder := range want {
		if state.composer.PendingPastes[i].Placeholder != placeholder {
			t.Fatalf("placeholder[%d]=%q want=%q", i, state.composer.PendingPastes[i].Placeholder, placeholder)
		}
	}
}

func TestStreamStateAppendPasteAppendsToExistingDraft(t *testing.T) {
	var state streamState
	state.composer.DraftText = "Merge .worktrees/"
	state.composer.Cursor = len([]rune(state.composer.DraftText))

	state.appendPaste("Merge .worktrees/wt-20260523-1 into main\n")

	want := "Merge .worktrees/Merge .worktrees/wt-20260523-1 into main\n"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	if state.composer.Text != want {
		t.Fatalf("text=%q want=%q", state.composer.Text, want)
	}
}

func TestStreamStateAppendPastePreservesMultilineContentAtCursor(t *testing.T) {
	var state streamState
	state.composer.DraftText = "before after"
	state.composer.Cursor = len([]rune("before "))

	state.appendPaste("line1\r\nline2\rline3\n\n")

	want := "before line1\nline2\nline3\n\nafter"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	if state.composer.Text != want {
		t.Fatalf("text=%q want=%q", state.composer.Text, want)
	}
	wantCursor := len([]rune("before line1\nline2\nline3\n\n"))
	if state.composer.Cursor != wantCursor {
		t.Fatalf("cursor=%d want=%d", state.composer.Cursor, wantCursor)
	}
}

func TestStreamStateComposerSubmissionPreservesMultilinePaste(t *testing.T) {
	var state streamState
	state.composer.DraftText = "prefix "
	state.composer.Cursor = len([]rune(state.composer.DraftText))
	state.appendPaste("line1\nline2\n")

	submission, ok := state.composerSubmission()
	if !ok {
		t.Fatal("expected composer submission")
	}
	want := "prefix line1\nline2\n"
	if submission.Text != want {
		t.Fatalf("submission text=%q want=%q", submission.Text, want)
	}
	if submission.DisplayText != want {
		t.Fatalf("submission display text=%q want=%q", submission.DisplayText, want)
	}
	if got := llm.TextContent(submission.Parts...); got != want {
		t.Fatalf("submission parts text=%q want=%q", got, want)
	}
}

func TestStreamStateAppendPasteRepeatsIdenticalSmallPaste(t *testing.T) {
	var state streamState
	state.appendPaste("again")
	state.appendPaste("again")

	want := "againagain"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	if state.composer.Text != want {
		t.Fatalf("text=%q want=%q", state.composer.Text, want)
	}
}

func TestStreamStateAppendPasteAppendsWhenNextPasteExtendsPreviousPaste(t *testing.T) {
	var state streamState
	state.appendPaste("abc")
	state.appendPaste("abcdef")

	want := "abcabcdef"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	if state.composer.Text != want {
		t.Fatalf("text=%q want=%q", state.composer.Text, want)
	}
}

func TestStreamStateAppendPastePreservesUserTypedSpace(t *testing.T) {
	var state streamState
	state.appendPaste("abc")
	state.composer.Cursor = len([]rune(state.composer.DraftText))
	state.composer.DraftText = state.composer.DraftText + " "
	state.composer.Cursor = len([]rune(state.composer.DraftText))
	state.appendPaste("def")

	want := "abc def"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	if state.composer.Text != want {
		t.Fatalf("text=%q want=%q", state.composer.Text, want)
	}
}

func TestStreamStateSyncPendingPastesWithDraftRemovesDeletedPlaceholderAfterSlashCommand(t *testing.T) {
	var state streamState
	state.composer.DraftText = "/review note"
	state.composer.Cursor = len([]rune(state.composer.DraftText))
	state.appendPaste(strings.Repeat("x", largePasteCharThreshold+5))
	if len(state.composer.PendingPastes) != 1 {
		t.Fatalf("expected one folded paste, got %#v", state.composer.PendingPastes)
	}
	withPlaceholder := state.composerDisplay()
	if !strings.Contains(withPlaceholder, "[Pasted Content ") {
		t.Fatalf("expected placeholder in composer display, got %q", withPlaceholder)
	}

	// User deletes the placeholder from the draft (e.g. via the slash flow):
	// the next draft event carries text without the placeholder.
	state.composer.DraftText = "/review note"
	state.syncPendingPastesWithDraft("/review note")
	if len(state.composer.PendingPastes) != 0 {
		t.Fatalf("expected deleted placeholder to be removed, got %#v", state.composer.PendingPastes)
	}
	if got := state.composerDisplay(); got != "/review note" {
		t.Fatalf("expected plain slash command text after deleting paste, got %q", got)
	}
}

func TestStreamStateAppendPasteFoldInsertsPlaceholderIntoDraftAtCursor(t *testing.T) {
	var state streamState
	state.composer.DraftText = "before after"
	state.composer.Cursor = len([]rune("before "))

	pasted := strings.Repeat("z", largePasteCharThreshold+7)
	state.appendPaste(pasted)

	if len(state.composer.PendingPastes) != 1 {
		t.Fatalf("expected one folded paste, got %#v", state.composer.PendingPastes)
	}
	placeholder := state.composer.PendingPastes[0].Placeholder
	want := "before " + placeholder + "after"
	if state.composer.DraftText != want {
		t.Fatalf("draft=%q want=%q", state.composer.DraftText, want)
	}
	wantCursor := len([]rune("before " + placeholder))
	if state.composer.Cursor != wantCursor {
		t.Fatalf("cursor=%d want=%d", state.composer.Cursor, wantCursor)
	}

	// Draft survives a sync round-trip because the placeholder is in the draft.
	state.syncPendingPastesWithDraft(state.composer.DraftText)
	if len(state.composer.PendingPastes) != 1 {
		t.Fatalf("expected pending paste to survive draft sync, got %#v", state.composer.PendingPastes)
	}

	// Submission expands the inline placeholder back to the pasted body.
	state.composer.Text = state.composer.DraftText
	expanded := expandComposerText(buildComposerText(state.composer.Text, state.composer.PendingPastes, nil), state.composer.PendingPastes)
	wantExpanded := "before " + pasted + "after"
	if expanded != wantExpanded {
		t.Fatalf("expanded=%q want=%q", expanded, wantExpanded)
	}
}

func TestBuildComposerTextDoesNotDuplicateInlinePastePlaceholder(t *testing.T) {
	pastes := []PendingPaste{{Content: strings.Repeat("a", 1200), Placeholder: "[Pasted Content 1200 chars]"}}
	got := buildComposerText("ask about [Pasted Content 1200 chars] please", pastes, nil)
	if got != "ask about [Pasted Content 1200 chars] please" {
		t.Fatalf("expected inline paste placeholder kept once, got %q", got)
	}
}

func TestBuildComposerDisplayTextColorsPastePlaceholder(t *testing.T) {
	pastes := []PendingPaste{{Content: strings.Repeat("a", 1200), Placeholder: "[Pasted Content 1200 chars]"}}
	got := buildComposerDisplayText("ask [Pasted Content 1200 chars] now", pastes, nil)
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI styling for paste placeholder, got %q", got)
	}
	if !strings.Contains(stripANSI(got), "ask [Pasted Content 1200 chars] now") {
		t.Fatalf("expected readable display text, got %q", got)
	}
}

func TestExpandComposerTextExpandsSuffixedPlaceholderBeforeBase(t *testing.T) {
	pastes := []PendingPaste{
		{Content: "FIRST", Placeholder: "[Pasted Content 1004 chars]"},
		{Content: "SECOND", Placeholder: "[Pasted Content 1004 chars] #2"},
	}
	text := "[Pasted Content 1004 chars] and [Pasted Content 1004 chars] #2"
	got := expandComposerText(text, pastes)
	if got != "FIRST and SECOND" {
		t.Fatalf("expanded=%q want=%q", got, "FIRST and SECOND")
	}
}

func TestActiveRunInputCtrlCProgressionClearThenCancelThenExit(t *testing.T) {
	session := &fakeSession{cancelActive: true, steerAccepted: true, cancelled: make(chan struct{})}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, ClipboardImageFunc(func(context.Context) (InputAttachment, error) {
		return InputAttachment{Path: "/tmp/clip.png", MIMEType: "image/png"}, nil
	}), inputEvent{kind: inputEventHotkey, hotkey: hotkeyPasteImage}, nil)
	state.composer.Text = "next turn"
	state.composer.DraftText = "next turn"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "next turn"}, nil)
	state.composer.Text = "queue later"
	state.composer.DraftText = "queue later"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)
	state.composer.Text = "draft after queue"
	state.composer.DraftText = "draft after queue"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyClearInput}, nil)
	if state.composer.Text != "" || state.composer.DraftText != "" {
		t.Fatalf("expected first ctrl+c to clear composer, got text=%q draft=%q", state.composer.Text, state.composer.DraftText)
	}
	if !state.isActiveRunCtrlCArmed() {
		t.Fatal("expected first ctrl+c to arm active-run cancel")
	}
	session.mu.Lock()
	cancelCalls := session.cancelCalls
	session.mu.Unlock()
	if cancelCalls != 0 {
		t.Fatalf("expected no cancel call on first ctrl+c, got %d", cancelCalls)
	}

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, nil)
	if !state.isActiveRunCtrlCExitArmed() {
		t.Fatal("expected second ctrl+c to arm active-run exit")
	}
	session.mu.Lock()
	cancelCalls = session.cancelCalls
	session.mu.Unlock()
	if cancelCalls != 1 {
		t.Fatalf("expected one cancel call on second ctrl+c, got %d", cancelCalls)
	}

	// The run's cancel is asked for, so nothing is left to interrupt: the
	// third press only asks for a second, which exits within the window.
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, nil)
	if state.quitRequested {
		t.Fatal("the third ctrl+c should ask for a second press before quitting")
	}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, nil)
	if !state.quitRequested {
		t.Fatal("a fourth ctrl+c within the window should quit")
	}

	q := session.SurfaceInputQueue("s1")
	var steered []string
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == runpkg.TurnInputModeSteer {
			steered = append(steered, llm.TextContent(entry.Parts...))
		}
	}
	if len(steered) != 1 || steered[0] != "next turn" {
		t.Fatalf("expected steer request recorded, got %#v", steered)
	}
	// The follow-up is the newer message, so it is the one a recall hands back.
	recalled, ok := q.Recall()
	if !ok {
		t.Fatal("expected the newest queued message to be recallable")
	}
	recalledSubmission := recalled.Payload.(ComposerSubmission)
	if recalledSubmission.Text != "queue later" {
		t.Fatalf("expected the queued follow-up recalled, got %#v", recalledSubmission)
	}
	// The steer comes back next, whole: text and the clipboard image it carried.
	recalled, ok = q.Recall()
	if !ok {
		t.Fatal("expected the pending steer to be recallable after the follow-up")
	}
	recalledSubmission = recalled.Payload.(ComposerSubmission)
	if recalledSubmission.Text != "next turn" {
		t.Fatalf("expected pending steer, got %#v", recalledSubmission)
	}
	if len(recalledSubmission.Attachments) != 1 || recalledSubmission.Attachments[0].Path != "/tmp/clip.png" {
		t.Fatalf("expected steer attachment preserved, got %#v", recalledSubmission.Attachments)
	}
}

// Withdrawal recovers everything the user still owns as one editable draft, in
// the order they wrote it: the withdrawn message, then work queued behind it,
// then whatever is still uncommitted in the composer.
func TestRestoreWithdrawnWorkMergesInWrittenOrder(t *testing.T) {
	session := &fakeSession{}
	foreground := &foregroundTurn{submission: mustComposerSubmission("the withdrawn message")}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	foreground.withdraw()
	session.enqueueFollowUp("s1", mustComposerSubmission("queued behind it"))
	state.composer.DraftText = "still typing"
	state.composer.Cursor = len("still typing")

	state.restoreWithdrawnWork(session)

	want := "the withdrawn message\nqueued behind it\nstill typing"
	if state.composer.DraftText != want {
		t.Fatalf("recovered draft = %q, want %q", state.composer.DraftText, want)
	}
	if state.composer.Text != "" {
		t.Fatalf("recovered draft is committed and can auto-submit: %q", state.composer.Text)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("recovered work was left in the queues as well: %#v", preview)
	}
	if state.submitPendingSteersAfterInterrupt {
		t.Fatal("withdrawal armed interrupt-and-send")
	}
}

// Esc restores the composer immediately, but the run is still draining and the
// user can type into it. The second pass at the cleanup barrier must fold that
// in without dropping or reordering what the first pass already recovered.
func TestRestoreWithdrawnWorkFoldsInputQueuedWhileCancelling(t *testing.T) {
	session := &fakeSession{}
	foreground := &foregroundTurn{submission: mustComposerSubmission("the withdrawn message")}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	foreground.withdraw()

	state.restoreWithdrawnWork(session)
	if state.composer.DraftText != "the withdrawn message" {
		t.Fatalf("first pass = %q", state.composer.DraftText)
	}
	// A second pass with nothing new must not duplicate the recovered draft.
	state.restoreWithdrawnWork(session)
	if state.composer.DraftText != "the withdrawn message" {
		t.Fatalf("second pass duplicated the draft: %q", state.composer.DraftText)
	}

	session.enqueueFollowUp("s1", mustComposerSubmission("typed while cancelling"))
	state.restoreWithdrawnWork(session)

	want := "the withdrawn message\ntyped while cancelling"
	if state.composer.DraftText != want {
		t.Fatalf("barrier pass = %q, want %q", state.composer.DraftText, want)
	}
}

// The merge is the settled recovery shape, so it has to hold for every queue a
// withdrawn turn can have work sitting in — a pending steer, a steer the run
// refused, and an ordinary queued follow-up — and it has to bring the real
// payloads back, not the placeholder text standing in for them. Image and
// folded-paste placeholders are per-submission names, so merging has to renumber
// both or the first one wins and the rest resolve to the wrong content.
func TestRestoreWithdrawnWorkMergesEveryQueueAndKeepsPayloads(t *testing.T) {
	session := &fakeSession{steerRetracted: true}
	withdrawn := pastedComposerSubmission("the withdrawn message", "paste body alpha")
	foreground := &foregroundTurn{submission: withdrawn}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	foreground.withdraw()

	session.enqueueSteer("s1", pastedComposerSubmission("steered follow-up", "paste body bravo"))
	session.enqueueRejected("s1", pastedComposerSubmission("refused steer", "paste body delta"))
	session.enqueueFollowUp("s1", pastedComposerSubmission("queued follow-up", "paste body gamma"))

	state.restoreWithdrawnWork(session)

	for _, want := range []string{"the withdrawn message", "steered follow-up", "refused steer", "queued follow-up"} {
		if !strings.Contains(state.composer.DraftText, want) {
			t.Fatalf("draft %q lost %q", state.composer.DraftText, want)
		}
	}
	if i, j := strings.Index(state.composer.DraftText, "the withdrawn message"), strings.Index(state.composer.DraftText, "queued follow-up"); i > j {
		t.Fatalf("written order not preserved: %q", state.composer.DraftText)
	}
	for _, entry := range session.SurfaceInputQueue("s1").Runtime().Snapshot() {
		if entry.Mode == runpkg.TurnInputModeSteer {
			t.Fatalf("pending steer was left in the run's runtime: %#v", entry)
		}
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("work was recovered into the draft and left in the queues as well: %#v", preview)
	}

	// All four bodies are the same length, so they all fold behind the same base
	// placeholder and the merge must rename them apart. Every paste must survive
	// under its own name, and every name in the draft must resolve to exactly one.
	if len(state.composer.PendingPastes) != 4 {
		t.Fatalf("recovered pastes = %d, want 4: %+v", len(state.composer.PendingPastes), state.composer.PendingPastes)
	}
	seen := map[string]string{}
	for _, paste := range state.composer.PendingPastes {
		if prev, dup := seen[paste.Placeholder]; dup {
			t.Fatalf("placeholder %q names both %q and %q", paste.Placeholder, prev, paste.Content)
		}
		seen[paste.Placeholder] = paste.Content
		if !strings.Contains(state.composer.DraftText, paste.Placeholder) {
			t.Fatalf("draft %q does not reference recovered paste %q", state.composer.DraftText, paste.Placeholder)
		}
	}
	for _, body := range []string{"paste body alpha", "paste body bravo", "paste body delta", "paste body gamma"} {
		found := false
		for _, paste := range state.composer.PendingPastes {
			found = found || paste.Content == body
		}
		if !found {
			t.Fatalf("paste content %q was lost, only placeholders survived: %+v", body, state.composer.PendingPastes)
		}
	}
}

// Images are the other per-submission placeholder. Recovering a withdrawn
// message that carried one, merged with queued work that carried another, has to
// renumber them against the merged attachment list — otherwise both draft
// placeholders resolve to the first image.
func TestRestoreWithdrawnWorkRenumbersImagesAcrossTheMerge(t *testing.T) {
	dir := t.TempDir()
	imageA := filepath.Join(dir, "a.png")
	imageB := filepath.Join(dir, "b.png")
	for _, path := range []string{imageA, imageB} {
		writeTinyPNG(t, path)
	}
	withImage := func(text, path string) ComposerSubmission {
		submission, ok := buildComposerSubmission(text, text+" "+imageAttachmentPlaceholder(0),
			[]InputAttachment{{Path: path, MIMEType: "image/png"}})
		if !ok {
			t.Fatalf("empty submission for %q", text)
		}
		return submission
	}

	session := &fakeSession{}
	foreground := &foregroundTurn{submission: withImage("look at this", imageA)}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	foreground.withdraw()
	session.enqueueFollowUp("s1", withImage("and this one", imageB))

	state.restoreWithdrawnWork(session)

	if len(state.composer.Attachments) != 2 {
		t.Fatalf("recovered attachments = %d, want 2: %+v", len(state.composer.Attachments), state.composer.Attachments)
	}
	if state.composer.Attachments[0].Path != imageA || state.composer.Attachments[1].Path != imageB {
		t.Fatalf("attachments merged out of order: %+v", state.composer.Attachments)
	}
	draft := state.composer.DraftText
	for i := range state.composer.Attachments {
		if !strings.Contains(draft, imageAttachmentPlaceholder(i)) {
			t.Fatalf("draft %q is missing placeholder %s; both images collapsed onto one", draft, imageAttachmentPlaceholder(i))
		}
	}
}

// A queued follow-up that the previous turn replayed automatically is a turn in
// its own right and is withdrawable on the same terms — and a withdrawn turn
// must never hand the queue back to the automatic replay path, which would
// resend the very message the user just took back.
func TestWithdrawnTurnStopsAutomaticReplay(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", mustComposerSubmission("queued follow-up"))

	if _, ok := nextAutomaticSubmission(state, runTurnWithdrawn); ok {
		t.Fatal("a withdrawn turn fed its queue back into automatic replay")
	}
	// The queue is not discarded either: an ordinary completion still replays it.
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || next.Text != "queued follow-up" {
		t.Fatalf("ordinary completion lost the queue: ok=%v next=%q", ok, next.Text)
	}
}

// pastedComposerSubmission builds a submission whose display text folds a large
// paste behind a placeholder, the shape the merge has to renumber.
func pastedComposerSubmission(text string, pasteBody string) ComposerSubmission {
	placeholder := nextLargePastePlaceholderForCount(len([]rune(pasteBody)), nil)
	display := text + " " + placeholder
	submission, ok := buildComposerSubmission(text+" "+pasteBody, display, nil)
	if !ok {
		panic("empty submission: " + text)
	}
	submission.PendingPastes = []PendingPaste{{ID: text, Content: pasteBody, Placeholder: placeholder}}
	return submission
}

func mustComposerSubmission(text string) ComposerSubmission {
	submission, ok := buildComposerSubmission(text, text, nil)
	if !ok {
		panic("empty submission: " + text)
	}
	return submission
}

func TestActiveRunInputQueuesWhenSteerUnavailable(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	// The run cannot take a steer: no turn runtime is attached to the queue.
	session.SurfaceInputQueue("s1").Detach()

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventDraft, draft: "queue this"}, nil)
	if state.composer.DraftText != "queue this" {
		t.Fatalf("expected live draft visible, got %q", state.composer.DraftText)
	}

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "queue this"}, nil)
	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.Steers) != 0 {
		t.Fatalf("expected no pending steer when session rejects steer, got %#v", preview.Steers)
	}
	if len(preview.Rejected) != 1 || preview.Rejected[0] != "queue this" {
		t.Fatalf("expected rejected steer queue, got %#v", preview.Rejected)
	}
	if state.composer.Text != "" || state.composer.DraftText != "" {
		t.Fatalf("expected composer cleared after queueing, got text=%q draft=%q", state.composer.Text, state.composer.DraftText)
	}
}

func TestActiveRunEditLastQueuedMessageRestoresLastQueuedFollowUp(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueRejected("s1", ComposerSubmission{
		Text:        "retry at end",
		Parts:       []llm.ContentPart{llm.Text("retry at end")},
		DisplayText: "retry at end",
	})
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text:        "first follow-up",
		Parts:       []llm.ContentPart{llm.Text("first follow-up")},
		DisplayText: "first follow-up",
	})
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text:        "second follow-up",
		Parts:       []llm.ContentPart{llm.Text("second follow-up")},
		DisplayText: "second follow-up",
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued}, nil)

	if state.composer.DraftText != "second follow-up" {
		t.Fatalf("expected last queued follow-up restored to composer, got %q", state.composer.DraftText)
	}
	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.Rejected) != 1 || len(preview.FollowUp) != 1 {
		t.Fatalf("expected only last queued follow-up removed, got %#v", preview)
	}
	if preview.Rejected[0] != "retry at end" || preview.FollowUp[0] != "first follow-up" {
		t.Fatalf("expected rejected steer and earlier follow-up preserved, got %#v", preview)
	}
}

func TestActiveRunEditLastQueuedMessageQueuesEditedDraft(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text:        "original follow-up",
		Parts:       []llm.ContentPart{llm.Text("original follow-up")},
		DisplayText: "original follow-up",
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued}, nil)
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventDraft, draft: "edited follow-up", cursor: len("edited follow-up")}, nil)
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)

	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.FollowUp) != 1 {
		t.Fatalf("expected edited follow-up requeued once, got %#v", preview.FollowUp)
	}
	if got := preview.FollowUp[0]; got != "edited follow-up" {
		t.Fatalf("expected edited draft to replace original queued text, got %q", got)
	}
}

func TestActiveRunEditLastQueuedMessageLeavesPendingSteerUntouched(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text:        "auto fix all bugs and issues",
		Parts:       []llm.ContentPart{llm.Text("auto fix all bugs and issues")},
		DisplayText: "auto fix all bugs and issues",
	})
	session.enqueueSteer("s1", ComposerSubmission{
		Text:        "auto fix all bugs and issue",
		Parts:       []llm.ContentPart{llm.Text("auto fix all bugs and issue")},
		DisplayText: "auto fix all bugs and issue",
	})
	// The run already took both steers at tool boundaries, so neither can be
	// pulled back for editing.
	if drained := session.SurfaceInputQueue("s1").Runtime().DrainSteers(); len(drained) != 2 {
		t.Fatalf("expected both steers drained into the run, got %#v", drained)
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued}, nil)

	if state.composer.DraftText != "" {
		t.Fatalf("pending steer must not be recalled, got %q", state.composer.DraftText)
	}
	if got := deliveredSteerTranscript(t, renderer); len(got) != 2 || got[0] != "auto fix all bugs and issues" || got[1] != "auto fix all bugs and issue" {
		t.Fatalf("pending steers changed: %#v", got)
	}
}

func TestActiveRunEditLastQueuedMessageKeepsSteerWhenAlreadyDelivered(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text:        "already delivered",
		Parts:       []llm.ContentPart{llm.Text("already delivered")},
		DisplayText: "already delivered",
	})
	session.enqueueFollowUp("s1", ComposerSubmission{Text: "follow up", Parts: []llm.ContentPart{llm.Text("follow up")}, DisplayText: "follow up"})
	// The run already drained the steer at a tool boundary: retraction fails,
	// which is what recall checks before handing a steer back for editing.
	session.SurfaceInputQueue("s1").Runtime().DrainSteers()
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued}, nil)

	// Retract failed (the agent already drained the steer), so the steer stays
	// with the run — rendered into the transcript, not handed back for editing.
	if state.composer.DraftText != "follow up" {
		t.Fatalf("expected fallback to follow-up when steer not retractable, got %q", state.composer.DraftText)
	}
	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.Steers) != 0 {
		t.Fatalf("expected the delivered steer out of the pending lane, got %#v", preview.Steers)
	}
	if len(preview.FollowUp) != 0 {
		t.Fatalf("expected follow-up consumed, got %#v", preview.FollowUp)
	}
	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || got[0] != "already delivered" {
		t.Fatalf("expected the delivered steer preserved for the transcript, got %#v", got)
	}
}

func TestActiveRunSlashContinueInputSteersCurrentTurn(t *testing.T) {
	session := &fakeSession{
		steerAccepted: true,
		streamSlashReply: map[string]SlashOutcome{
			"/review": {
				Handled:           true,
				ShouldContinueRun: true,
				ContinueInput:     "review generated prompt",
			},
		},
	}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "/review"}, cmds)

	q := session.SurfaceInputQueue("s1")
	var steered []string
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == runpkg.TurnInputModeSteer {
			steered = append(steered, llm.TextContent(entry.Parts...))
		}
	}
	if len(steered) != 1 || steered[0] != "review generated prompt" {
		t.Fatalf("expected active-run slash continue input to steer current turn, got %#v", steered)
	}
	recalled, ok := q.Recall()
	if !ok {
		t.Fatal("expected the pending steer to be recallable")
	}
	submission := recalled.Payload.(ComposerSubmission)
	if submission.Text != "review generated prompt" {
		t.Fatalf("expected pending steer recorded, got %#v", submission)
	}
	if submission.DisplayText != "/review" {
		t.Fatalf("expected pending steer display text to preserve raw slash command, got %#v", submission)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("expected no queued turns for steerable slash continue input, got %#v", preview)
	}
}

// TestDispatchStreamSlashInitSubmitsBuiltPrompt locks the /init gate fix: an
// inject-prompt command reports Handled:false with ShouldContinueRun:true, and
// the dispatcher must feed the built prompt to the model (submitting it) rather
// than dropping it as unhandled and sending the raw "/init" text to the LLM.
func TestDispatchStreamSlashInitSubmitsBuiltPrompt(t *testing.T) {
	session := &fakeSession{
		streamSlashReply: map[string]SlashOutcome{
			"/init": {
				Handled:           false,
				ShouldContinueRun: true,
				ContinueInput:     "Analyze this codebase and create a FOREBRAIN.md guidance file",
			},
		},
	}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	tracker := NewTracker()
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	handled, continueRun, sub, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, tracker, state, "/init", ComposerSubmission{})

	if !handled {
		t.Fatalf("expected /init to be handled, got handled=false")
	}
	if !continueRun {
		t.Fatalf("expected /init to continue the run with the built prompt")
	}
	if sub.Text != "Analyze this codebase and create a FOREBRAIN.md guidance file" {
		t.Fatalf("expected built init prompt submitted to model, got %q", sub.Text)
	}
	if sub.DisplayText != "/init" {
		t.Fatalf("expected raw /init preserved as display text, got %q", sub.DisplayText)
	}
}

// foldedPasteText is a paste long enough to fold behind a placeholder, with
// line breaks a request must keep.
func foldedPasteText() string {
	return strings.Repeat("第一行 pasted body\n", largePasteCharThreshold/10) + "最后一行"
}

// typeAndFoldPaste types prefix into the composer and pastes pasted after it,
// the way the raw reader delivers them, and returns the line Enter submits.
func typeAndFoldPaste(t *testing.T, state *streamState, prefix, pasted string) string {
	t.Helper()
	state.composer.DraftText = prefix
	state.composer.Cursor = len([]rune(prefix))
	state.appendPaste(pasted)
	if len(state.composer.PendingPastes) != 1 {
		t.Fatalf("the paste did not fold: %+v", state.composer.PendingPastes)
	}
	return state.composer.DraftText
}

// registerRequestSkill registers name as an installed skill's command is
// registered (turn.skillCommand): it takes a request after its name.
func registerRequestSkill(t *testing.T, name string) {
	t.Helper()
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	if err := turn.ReplaceDynamicSource("tui-test", []turn.DynamicCommand{{
		Command: turn.Command{
			Name: name, Description: name, Category: turn.SkillCategory,
			AllowedSurfaces:    []turn.Surface{turn.SurfaceTUI, turn.SurfaceWebChat},
			SupportsInlineArgs: true, ArgumentHint: "[request]", Visibility: turn.VisibilityPublic,
		},
		SkillPath: "/skills/" + name + "/SKILL.md",
		Handler: func(turn.Context, string, []string) turn.Result {
			return turn.Result{}
		},
	}}); err != nil {
		t.Fatalf("ReplaceDynamicSource: %v", err)
	}
}

// skillSlashFn answers a skill command the way the engine's skill handler does
// (turn.skillCommand): the request is everything after the command token. It
// records the line the command ran on.
func skillSlashFn(name string, ran *string) func(context.Context, string, string) (SlashOutcome, bool) {
	var mu sync.Mutex
	return func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		mu.Lock()
		*ran = line
		mu.Unlock()
		toks := strings.Fields(line)
		request := strings.TrimSpace(strings.TrimPrefix(line, toks[0]))
		return SlashOutcome{
			Handled: true, ShouldContinueRun: true,
			ContinueInput: turn.SkillCommandInput(name, request),
			SkillName:     name, SkillPath: "/skills/" + name + "/SKILL.md",
		}, true
	}
}

// requirePasteExpanded fails unless sub hands the model the pasted text, not
// the placeholder that stood for it in the composer.
func requirePasteExpanded(t *testing.T, sub ComposerSubmission, placeholder, pasted string) {
	t.Helper()
	model := llm.TextContent(sub.Parts...)
	if !strings.Contains(model, pasted) || strings.Contains(model, placeholder) {
		t.Fatalf("model text = %q, want the pasted text in place of %q", model, placeholder)
	}
	if !strings.Contains(sub.Text, pasted) {
		t.Fatalf("submission text = %q, want the pasted text", sub.Text)
	}
}

// A skill command typed in front of a folded paste runs on the pasted text. The
// placeholder is only the composer's chip: a request built from it handed the
// model "[Pasted Content N chars]" instead of what was pasted. The row on screen
// keeps the chip; the stored row keeps the text, as a plain message's does.
func TestSkillCommandRunsOnTheTextOfAFoldedPaste(t *testing.T) {
	registerRequestSkill(t, "probe-skill")
	var ran string
	session := &fakeSession{streamSlashFn: skillSlashFn("probe-skill", &ran)}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "/probe-skill 按这个改 ", pasted)
	placeholder := state.composer.PendingPastes[0].Placeholder
	// The idle loop's own order: take the draft, then clear the composer.
	state.composer.Text = line
	draft, _ := state.submissionFromCurrentDraft()
	state.resetComposerForActiveRunDraft()

	handled, continueRun, sub, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, line, draft)

	if !handled || !continueRun {
		t.Fatalf("handled=%v continueRun=%v, want the skill turn", handled, continueRun)
	}
	if want := "/probe-skill 按这个改 " + pasted; ran != want {
		t.Fatalf("the command ran on %q, want %q", ran, want)
	}
	requirePasteExpanded(t, sub, placeholder, pasted)
	if sub.SkillName != "probe-skill" {
		t.Fatalf("skill = %q, want probe-skill", sub.SkillName)
	}
	if sub.DisplayText != line {
		t.Fatalf("display text = %q, want the line with its chip %q", sub.DisplayText, line)
	}
	if !strings.Contains(sub.RawInput, pasted) || strings.Contains(sub.RawInput, placeholder) {
		t.Fatalf("stored row = %q, want the command with the pasted text", sub.RawInput)
	}
	if len(sub.PendingPastes) != 1 || sub.PendingPastes[0].Content != pasted {
		t.Fatalf("pastes = %+v, want the folded paste carried for a recall", sub.PendingPastes)
	}
}

// Mid-run, the composer is cleared before the command runs, which took the
// folded paste with it: the skill turn queued behind the run carried the bare
// placeholder.
func TestActiveRunSkillCommandRunsOnTheTextOfAFoldedPaste(t *testing.T) {
	registerRequestSkill(t, "probe-skill")
	var ran string
	session := &fakeSession{streamSlashFn: skillSlashFn("probe-skill", &ran)}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, cmds)
	}

	prefix := "/probe-skill "
	dispatch(inputEvent{kind: inputEventDraft, draft: prefix, cursor: len([]rune(prefix))})
	pasted := foldedPasteText()
	dispatch(inputEvent{kind: inputEventPaste, paste: pasted})
	placeholder := state.composer.PendingPastes[0].Placeholder
	line := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: line, cursor: len([]rune(line))})
	dispatch(inputEvent{kind: inputEventLine, line: line})

	if !strings.Contains(ran, pasted) {
		t.Fatalf("the command ran on %q, want the pasted text", ran)
	}
	in, ok := session.SurfaceInputQueue("s1").Recall()
	if !ok {
		t.Fatal("the skill turn was not queued behind the run")
	}
	sub := in.Payload.(ComposerSubmission)
	requirePasteExpanded(t, sub, placeholder, pasted)
	if len(sub.PendingPastes) != 1 || sub.PendingPastes[0].Content != pasted {
		t.Fatalf("pastes = %+v, want the folded paste carried for a recall", sub.PendingPastes)
	}
}

// A line that starts with "/" but is no command is the message itself, and the
// message keeps what its chips stand for.
func TestActiveRunSlashLineThatIsNoCommandKeepsItsFoldedPaste(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "/tmp/notes.md ", pasted)
	placeholder := state.composer.PendingPastes[0].Placeholder
	state.composer.Text = line
	draft, _ := state.submissionFromCurrentDraft()
	state.resetComposerForActiveRunDraft()

	handleActiveRunSlash(context.Background(), session, nil, nil, state, nil, line, draft)

	in, ok := session.SurfaceInputQueue("s1").Recall()
	if !ok {
		t.Fatal("the message was not queued")
	}
	requirePasteExpanded(t, in.Payload.(ComposerSubmission), placeholder, pasted)
}

// A skill command typed in a subagent's view goes to that subagent with the
// pasted text, not its placeholder.
func TestSubagentViewSkillCommandRunsOnTheTextOfAFoldedPaste(t *testing.T) {
	registerRequestSkill(t, "probe-skill")
	var ran string
	session := &fakeSession{streamSlashFn: skillSlashFn("probe-skill", &ran)}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "/probe-skill ", pasted)
	placeholder := state.composer.PendingPastes[0].Placeholder

	subagentViewLine(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", line)

	if len(session.subagentSent) != 1 {
		t.Fatalf("sent to the subagent %d times, want once", len(session.subagentSent))
	}
	sub := session.subagentSent[0].Submission
	requirePasteExpanded(t, sub, placeholder, pasted)
	if sub.SkillName != "probe-skill" || sub.DisplayText != line {
		t.Fatalf("sent %+v, want the skill selected and the line shown with its chip", sub)
	}
}

// A "!" line in a subagent's view is sent back to the composer; its folded paste
// goes back with it, or the chip would return with nothing behind it.
func TestSubagentViewShellLineKeepsItsFoldedPaste(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "!cat ", pasted)

	subagentViewLine(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", line)

	if state.composer.DraftText != line {
		t.Fatalf("draft = %q, want the line back", state.composer.DraftText)
	}
	if len(state.composer.PendingPastes) != 1 || state.composer.PendingPastes[0].Content != pasted {
		t.Fatalf("pastes = %+v, want the folded paste back behind its chip", state.composer.PendingPastes)
	}
}

// /compact runs on its own dispatcher; its instructions are read from the
// pasted text as well.
func TestCompactInstructionsRunOnTheTextOfAFoldedPaste(t *testing.T) {
	var ran string
	session := &fakeSession{streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		ran = line
		return SlashOutcome{Handled: true}, true
	}}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "/compact ", pasted)
	state.composer.Text = line
	draft, _ := state.submissionFromCurrentDraft()
	state.resetComposerForActiveRunDraft()

	dispatchCancelableStreamSlashCommand(context.Background(), nil, nil, nil, nil, cmds, renderer, NewTracker(), state, line, draft)

	if want := "/compact " + pasted; ran != want {
		t.Fatalf("/compact ran on %q, want %q", ran, want)
	}
}

// A "!" line typed mid-run runs on the pasted text, as an idle one does.
func TestActiveRunShellLineRunsOnTheTextOfAFoldedPaste(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	pasted := foldedPasteText()
	line := typeAndFoldPaste(t, state, "!cat <<'EOF'\n", pasted)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: line}, nil)

	want := "!cat <<'EOF'\n" + pasted
	deadline := time.Now().Add(time.Second)
	for {
		session.mu.Lock()
		got := append([]string(nil), session.shellCommands...)
		session.mu.Unlock()
		if len(got) == 1 && got[0] == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell ran %q, want %q", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestResetStreamTranscriptPrintsNothingWithoutAViewport keeps piped runs clean:
// there is no retained transcript to clear, and re-printing the banner into
// redirected output would be noise.
func TestResetStreamTranscriptPrintsNothingWithoutAViewport(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	resetStreamTranscript(renderer, &streamState{sessionID: "s1"})
	if out.Len() != 0 {
		t.Fatalf("a non-viewport reset wrote %q", out.String())
	}
}

func TestActiveRunBangShellExecutesImmediately(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "!echo hi"}, nil)

	deadline := time.Now().Add(time.Second)
	for {
		session.mu.Lock()
		got := append([]string(nil), session.shellCommands...)
		session.mu.Unlock()
		if len(got) == 1 && got[0] == "!echo hi" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected immediate shell execution, got %#v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected no queued shell turn for enter bang command, got %#v", preview)
	}
}

func TestActiveRunTabQueuesBangShellAsShellAction(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	state.composer.Text = "!echo hi"
	state.composer.DraftText = "!echo hi"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)

	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.FollowUp) != 1 {
		t.Fatalf("expected one queued item, got %#v", preview.FollowUp)
	}
	if preview.FollowUp[0] != "!echo hi" {
		t.Fatalf("expected queued shell text preserved, got %#v", preview.FollowUp)
	}
	// The queued shell runs as its own turn when it comes up, the dispatcher's
	// leading-"!" routing decides that; the queue carries only the message.
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || next.Text != "!echo hi" {
		t.Fatalf("expected queued shell to come back whole, ok=%v next=%q", ok, next.Text)
	}
}

// The queue key hands the composer's text to the queue, so the composer must be
// empty afterwards on both of its owners: the surface state and the raw reader's
// line buffer. Only the surface used to be cleared, so the reader kept the
// queued text and republished it as a draft on the next caret request or edit.
func TestActiveRunTabQueueEmptiesTheReaderBuffer(t *testing.T) {
	drainInteractiveInputSeedQueue()
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state.composer.Text = "queued once"
	state.composer.DraftText = "queued once"
	state.composer.Cursor = len("queued once")

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)

	select {
	case seed := <-interactiveInputSeedCh:
		if seed.text != "" || seed.cursor != 0 {
			t.Fatalf("reader reseeded with %q/%d, want the empty draft", seed.text, seed.cursor)
		}
	default:
		t.Fatal("Tab queued the message but left the reader's line buffer holding it")
	}
	if state.composer.DraftText != "" {
		t.Fatalf("composer = %q, want empty after queueing", state.composer.DraftText)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.FollowUp) != 1 {
		t.Fatalf("expected the message queued once, got %#v", preview.FollowUp)
	}
}

// The reported action end to end: tab a message into the queue, then click the
// composer. The click is a caret request, and against a stale reader buffer it
// republished the queued text as a draft while the message was still queued.
func TestTabQueueLeavesNoDraftForAClick(t *testing.T) {
	drainInteractiveInputSeedQueue()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})

	// One word with no spaces, so the reader's paste-burst heuristic reads it as
	// typing and publishes it as a draft; the buffer contents are what matters
	// here, not how the text was entered.
	const queued = "queuedonce"

	// The reader's buffer and the surface's draft both hold the message.
	if _, err := w.Write([]byte(queued)); err != nil {
		t.Fatalf("write draft: %v", err)
	}
	waitForDraft(t, events, queued, len(queued))

	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	state.composer.Text = queued
	state.composer.DraftText = queued
	state.composer.Cursor = len(queued)
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	// Tab: the queue key that keeps its buffer in the reader.
	if _, err := w.Write([]byte("\t")); err != nil {
		t.Fatalf("write tab: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyQueueFollowUp {
		t.Fatalf("expected the queue hotkey, got %#v", ev)
	}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)

	// The surface reseeds the reader asynchronously; wait for the empty draft it
	// publishes before the click, or the caret request races the reseed. This
	// wait timing out is the bug itself: the queue path never emptied the
	// reader, so the queued text stayed live behind an empty composer.
	waitForDraft(t, events, "", 0)

	// The click: a caret request at 0, which is what an empty composer resolves to.
	requestComposerCaret(0)
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && strings.TrimSpace(ev.draft) != "" {
				t.Fatalf("a click republished the queued text as a draft: %q", ev.draft)
			}
		case <-deadline:
			if got := session.SurfaceInputQueue("s1").Preview(); len(got.FollowUp) != 1 {
				t.Fatalf("expected the message still queued once, got %#v", got.FollowUp)
			}
			if state.composer.DraftText != "" {
				t.Fatalf("composer = %q, want empty", state.composer.DraftText)
			}
			return
		}
	}
}

func TestNextAutomaticSubmissionDrainsQueuedShellBeforeQueuedTurn(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{Text: "!echo hi", Parts: []llm.ContentPart{llm.Text("!echo hi")}, DisplayText: "!echo hi"})
	session.enqueueFollowUp("s1", ComposerSubmission{Text: "after shell", Parts: []llm.ContentPart{llm.Text("after shell")}, DisplayText: "after shell"})
	first, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok {
		t.Fatal("expected first queued submission")
	}
	if first.Text != "!echo hi" {
		t.Fatalf("expected queued shell first, got %#v", first)
	}
	second, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok {
		t.Fatal("expected second queued submission")
	}
	if second.Text != "after shell" {
		t.Fatalf("expected queued turn after shell, got %#v", second)
	}
}

func TestActiveRunSlashNativePickerDoesNotQueueTurn(t *testing.T) {
	session := &fakeSession{streamSlashReply: map[string]SlashOutcome{
		"/model": {Handled: true, Picker: &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{{Value: "openai/gpt-4.1", Label: "openai/gpt-4.1", Current: true}}}},
	}}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &sequenceSelector{
		steps: []selectorStep{{value: "openai/gpt-4.1", ok: true}},
	}, nil, "")

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "/model"}, cmds)

	if len(session.choices) != 1 || session.choices[0].Command != "model" {
		t.Fatalf("expected /model during active run to use native picker, choices=%+v", session.choices)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected nothing queued for native /model picker, got %#v", preview)
	}
}

// TestCopySelectionHotkeyIsNoCtrlC: Ctrl+C over selected text is a copy and
// nothing else, so neither a run nor a blocking command takes it as Ctrl+C —
// the draft stays, nothing is cancelled and the exit sequence does not move.
func TestCopySelectionHotkeyIsNoCtrlC(t *testing.T) {
	session := &fakeSession{cancelActive: true, steerAccepted: true, cancelled: make(chan struct{})}
	state := &streamState{sessionID: "s1", session: session}
	state.composer.Text = "draft"
	state.composer.DraftText = "draft"
	renderer := NewRenderer(io.Discard, io.Discard)
	copyKey := inputEvent{kind: inputEventHotkey, hotkey: hotkeyCopySelection}

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, copyKey, nil)
	if handleBlockingSlashInput(session, renderer, state, copyKey) {
		t.Fatal("the copy must not cancel a blocking command")
	}
	if state.composer.DraftText != "draft" {
		t.Fatalf("the copy must leave the draft alone, got %q", state.composer.DraftText)
	}
	if state.isActiveRunCtrlCArmed() || state.isActiveRunCtrlCExitArmed() || state.quitRequested {
		t.Fatal("the copy must not move the Ctrl+C sequence")
	}
	session.mu.Lock()
	cancelCalls := session.cancelCalls
	session.mu.Unlock()
	if cancelCalls != 0 {
		t.Fatalf("the copy must not cancel the run, got %d cancel calls", cancelCalls)
	}
}

func TestReadRawInputEventsRecognizesCtrlCAsClearWhenComposerHasContent(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(context.Background(), r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write content: %v", err)
	}
	if _, err := w.Write([]byte{0x03}); err != nil {
		t.Fatalf("write ctrl+c: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyClearInput {
		t.Fatalf("expected ctrl+c with pending input to clear composer, got %#v", ev)
	}
	_ = w.Close()
}

func TestStreamStateResumeInputReadIfNeededInvokesOnce(t *testing.T) {
	calls := 0
	state := &streamState{
		resumeRawRead: func() { calls++ },
	}
	state.resumeInputReadIfNeeded()
	state.resumeInputReadIfNeeded()
	if calls != 1 {
		t.Fatalf("expected resume callback once, got %d", calls)
	}
}

func TestStreamStateClearComposerClearsInputAndAttachments(t *testing.T) {
	state := &streamState{
		composer: ComposerState{
			Text: "hello",
			Attachments: []InputAttachment{
				{Path: "/tmp/a.png", MIMEType: "image/png"},
			},
		},
	}
	if !state.clearComposer() {
		t.Fatal("expected clearComposer to report cleared state")
	}
	if state.composer.Text != "" {
		t.Fatalf("expected pending input cleared, got %q", state.composer.Text)
	}
	if len(state.composer.Attachments) != 0 {
		t.Fatalf("expected attachments cleared, got %#v", state.composer.Attachments)
	}
}

func TestStreamStateBeginResumableInputPauseResumesPreviousReader(t *testing.T) {
	oldCalls := 0
	newCalls := 0
	state := &streamState{
		resumeRawRead: func() { oldCalls++ },
	}
	state.beginResumableInputPause(func() { newCalls++ })
	if oldCalls != 1 {
		t.Fatalf("expected previous reader resumed once, got %d", oldCalls)
	}
	if newCalls != 0 {
		t.Fatalf("expected new reader deferred, got %d", newCalls)
	}
	state.resumeInputReadIfNeeded()
	if newCalls != 1 {
		t.Fatalf("expected deferred reader resumed once, got %d", newCalls)
	}
}

func TestHandleIdleHotkeyInterruptClearsComposerBeforeExit(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID: "s1",
		composer: ComposerState{
			Text: "draft",
			Attachments: []InputAttachment{
				{Path: "/tmp/a.png", MIMEType: "image/png"},
			},
		},
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	handled := handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyInterrupt)
	if !handled {
		t.Fatal("expected ctrl+c handled")
	}
	if state.quitRequested {
		t.Fatal("expected composer clear before exit")
	}
	if state.composer.Text != "" || len(state.composer.Attachments) != 0 {
		t.Fatalf("expected composer cleared, got input=%q attachments=%#v", state.composer.Text, state.composer.Attachments)
	}
}

func TestHandleIdleHotkeyInterruptQuitsWithAlreadyFinishingController(t *testing.T) {
	session := sessionEnv{}.session()
	ctl := session.tuiController()
	ctl.Track("run-1", "s1", func() {})
	if !ctl.Cancel("run-1", context.Canceled) {
		t.Fatal("expected initial controller cancellation")
	}

	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	for press := 1; press <= 2; press++ {
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyInterrupt) {
			t.Fatalf("expected ctrl+c %d handled", press)
		}
	}
	if !state.quitRequested {
		t.Fatal("empty idle composer should quit on a second ctrl+c when no new cancellation work starts")
	}
	if strings.Contains(out.String(), userStoppedRunLine) || strings.Contains(out.String(), interruptStoppedRunLine) {
		t.Fatalf("stale controller must not render another stop status: %q", out.String())
	}
}

func TestWorkingStatusFormatterIncludesSpinnerElapsedAndEscapeInterruptHint(t *testing.T) {
	t.Setenv("TMUX", "")
	formatter := workingStatusFormatter(nil)
	got := formatter(time.Second, 0, "")
	if got != "| Working (1s • esc to interrupt)" {
		t.Fatalf("unexpected working status title under 2s: %q", got)
	}
	got = formatter(4*time.Minute+30*time.Second, 0, "")
	if got != "| Working (4m 30s • esc to interrupt)" {
		t.Fatalf("unexpected working status title at 4m30s: %q", got)
	}
	got = formatter(time.Minute+time.Second, 3, "")
	if got != "\\ Working (1m 01s • esc to interrupt)" {
		t.Fatalf("expected spinner and zero-padded seconds, got %q", got)
	}
}

func TestWorkingStatusFormatterDoesNotAdvertiseBackgroundInTmux(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1000/default,12345,0")
	formatter := workingStatusFormatter(nil)
	got := formatter(3*time.Second, 0, "")
	if got != "| Working (3s • esc to interrupt)" {
		t.Fatalf("unexpected background hint inside tmux: %q", got)
	}
}

// The counters the line paints are the plan checklist alone; token and tool
// figures are tracked but never shown, and the line re-reads the checklist on
// every tick.
func TestWorkingStatusFormatterAppendsLatestCounters(t *testing.T) {
	counters := Counters{Tools: 1, InputTokens: 1500, OutputTokens: 300, Agents: 1, PlanDone: 1, PlanTotal: 3}
	formatter := workingStatusFormatter(func() Counters {
		return counters
	})
	got := formatter(20*time.Second, 2, "")
	if got != "- Working (20s • esc to interrupt) ☑1/3" {
		t.Fatalf("unexpected working status counters: %q", got)
	}
	counters = Counters{Tools: 3, InputTokens: 2000, OutputTokens: 1000, PlanDone: 2, PlanTotal: 3}
	got = formatter(21*time.Second, 3, "")
	if got != "\\ Working (21s • esc to interrupt) ☑2/3" {
		t.Fatalf("expected formatter to read latest counters each tick, got %q", got)
	}
}

// The live "Working" line says nothing about the first-token wait, even once
// the engine has measured it: the terminal no longer shows the figure.
func TestWorkingStatusFormatterOmitsFirstToken(t *testing.T) {
	t.Setenv("TMUX", "")
	formatter := workingStatusFormatter(func() Counters {
		return Counters{PlanDone: 1, PlanTotal: 3, FirstToken: 1200 * time.Millisecond}
	})
	got := formatter(20*time.Second, 0, "")
	if got != "| Working (20s • esc to interrupt) ☑1/3" {
		t.Fatalf("working status with first token measured = %q", got)
	}
}

// Inside a subagent's view the working line describes that subagent. The two
// runs agree about nothing — the conversation's turn started earlier and has
// spent more — so borrowing its figures, as the line used to, told the reader
// about a transcript they were not looking at. Escape returns to the
// conversation from that view rather than interrupting, so the hint goes too.
func TestWorkingStatusFormatterReportsTheSubagentWhoseViewIsOpen(t *testing.T) {
	const agentID = "subagent-7"
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveToolStep("", "call-0", "read_file", "")
	tracker.ObserveUsageDelta("run-1", 150000, 1000)
	tracker.ObserveAgent(agentID, "", time.Now().Add(-57*time.Second))
	tracker.ObserveToolStep(agentID, "call-1", "shell", "")
	tracker.ObserveSubagentUsage("run-1", agentID, 5000, 300)

	// Two formatters, two sources: the conversation's line answers only for the
	// conversation, and the subagents' line only for a subagent's view.
	conversation := workingStatusFormatter(tracker.SnapshotActiveRun)
	agent := agentWorkingStatusFormatter(tracker.SnapshotAgentRun)

	if got := conversation(75*time.Second, 0, ""); got != "| Working (1m 15s • esc to interrupt)" {
		t.Fatalf("conversation working line = %q", got)
	}
	if got := agent(75*time.Second, 0, agentID); got != "| Working (57s)" {
		t.Fatalf("subagent working line = %q, want this subagent's own clock and spend", got)
	}

	// A finished subagent's view is closed by its own "Worked for" line; a
	// working line that kept counting beside it would contradict it.
	tracker.ObserveAgentEnded(agentID, time.Now())
	if got := agent(75*time.Second, 0, agentID); got != "" {
		t.Fatalf("finished subagent still shows a working line: %q", got)
	}
	// An agent the tracker never saw start has nothing to report, and must not
	// fall back to the conversation's figures.
	if got := agent(75*time.Second, 0, "subagent-unknown"); got != "" {
		t.Fatalf("unknown view = %q, want no line", got)
	}
}

// A subagent's clock is frozen at the moment its run ended, so its view reports
// how long it worked rather than how long ago it was read.
func TestTrackerFreezesASubagentsClockWhenItEnds(t *testing.T) {
	const agentID = "subagent-7"
	started := time.Now().Add(-10 * time.Minute)
	tracker := NewTracker()
	tracker.ObserveAgent(agentID, "", started)
	tracker.ObserveAgentEnded(agentID, started.Add(4*time.Minute+12*time.Second))

	snap, ok := tracker.SnapshotAgentRun(agentID)
	if !ok || !snap.Ended || snap.Elapsed != 4*time.Minute+12*time.Second {
		t.Fatalf("snapshot = %+v ok=%t, want a finished 4m12s run", snap, ok)
	}
	if _, ok := tracker.SnapshotAgentRun("subagent-never-spawned"); ok {
		t.Fatal("an agent that never started must report nothing")
	}
}

func TestPostTurnCompletionNotificationUsesBELOnlyWhenWaitingUnfocused(t *testing.T) {
	assistantSubmission := ComposerSubmission{Parts: []llm.ContentPart{llm.Text("hello")}}
	shellSubmission := ComposerSubmission{Parts: []llm.ContentPart{llm.Text("!pwd")}}
	tests := []struct {
		name        string
		disposition runTurnDisposition
		focused     bool
		submission  ComposerSubmission
		wantPosted  bool
	}{
		{name: "completed and unfocused", disposition: runTurnCompleted, submission: assistantSubmission, wantPosted: true},
		{name: "focused", disposition: runTurnCompleted, focused: true, submission: assistantSubmission},
		{name: "interrupted", disposition: runTurnInterrupted, submission: assistantSubmission},
		{name: "cancelled", disposition: runTurnCancelled, submission: assistantSubmission},
		{name: "local shell", disposition: runTurnCompleted, submission: shellSubmission},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			posted := postTurnCompletionNotification(&out, tc.disposition, tc.focused, tc.submission)
			if posted != tc.wantPosted {
				t.Fatalf("posted = %v, want %v", posted, tc.wantPosted)
			}
			want := ""
			if tc.wantPosted {
				want = "\x07"
			}
			if got := out.String(); got != want {
				t.Fatalf("notification output = %q, want %q", got, want)
			}
		})
	}
}

func TestStreamStateTracksTerminalFocusReports(t *testing.T) {
	state := streamState{terminalFocused: true}
	if !state.updateTerminalFocus(inputEvent{kind: inputEventFocusLost}, nil) || state.terminalFocused {
		t.Fatal("focus-lost report was not applied")
	}
	if !state.updateTerminalFocus(inputEvent{kind: inputEventFocusGained}, nil) || !state.terminalFocused {
		t.Fatal("focus-gained report was not applied")
	}
	if state.updateTerminalFocus(inputEvent{kind: inputEventDraft}, nil) {
		t.Fatal("non-focus input was consumed as a focus report")
	}
}

// A window that is re-exposed is a screen whose pixels the terminal may have
// refilled from its own damaged backing store: macOS Terminal.app, on a tab or
// window switch, paints the rects it repaints with its window background, which
// then shows through every cell carrying no background of its own (the empty
// spacer row between the status line and the composer) and through the strip
// outside the grid. The shadow still calls those pixels current, so without a
// repaint the band stays until that row's bytes happen to change - the reported
// white bar under the agent roster, which no later tab switch removed. The
// focus report is the terminal's own signal for the switch, so it must erase
// the display and write every row again; a focus loss must write nothing.
func TestTerminalFocusGainRepaintsEveryRow(t *testing.T) {
	forceColorProfile(t)
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "an answer already on screen", Final: true})
	state := streamState{terminalFocused: false}

	out.Reset()
	if !state.updateTerminalFocus(inputEvent{kind: inputEventFocusGained}, r) {
		t.Fatal("focus-gained report was not applied")
	}
	paint := out.String()
	if !strings.Contains(paint, "\x1b[2J") {
		t.Fatalf("focus gain did not erase the display before repainting: %q", paint)
	}
	// The last screen row (the composer footer) is only written when the whole
	// frame is, so its address proves no row was skipped as unchanged.
	lastRow := fmt.Sprintf("\x1b[%d;1H", 24)
	if !strings.Contains(paint, lastRow) {
		t.Fatalf("focus gain did not rewrite the last row (%q): %q", lastRow, paint)
	}

	out.Reset()
	if !state.updateTerminalFocus(inputEvent{kind: inputEventFocusLost}, r) {
		t.Fatal("focus-lost report was not applied")
	}
	if got := out.String(); got != "" {
		t.Fatalf("focus loss repainted the screen: %q", got)
	}
}

// A turn that ends in an error is still closed by its worked line: the error
// says what went wrong, the worked line says where the turn stopped.
func TestRunTurnRendersReturnedErrorWithWorkedStatus(t *testing.T) {
	runErr := errors.New("provider rejected max_tokens")
	session := &fakeSession{dispatchErr: runErr}
	notifyCh := make(chan any, 3)
	session.notify = func(m any) { notifyCh <- m }

	tracker := NewTracker()
	var reducer Reducer
	reducer.WithTracker(tracker)
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	processNotify := func(m any) {
		ev := reducer.Reduce(m)
		for _, frame := range ev.Frames {
			renderer.RenderFrame(frame)
		}
		if ev.WorkedStatus != "" {
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: ev.WorkedStatus, Final: true})
		}
	}

	disposition, err := runTurn(
		context.Background(),
		make(chan os.Signal),
		make(chan inputEvent),
		notifyCh,
		processNotify,
		session,
		renderer,
		tracker,
		&streamState{sessionID: "s1"},
		"hello",
		"hello",
		"",
		nil,
		"",
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("runTurn returned error: %v", err)
	}
	if disposition != runTurnCompleted {
		t.Fatalf("runTurn disposition = %q, want %q", disposition, runTurnCompleted)
	}
	var errorFrames, workedFrames int
	for _, block := range renderer.vm.blocks {
		frame := block.frame
		if frame.Content == runErr.Error() {
			errorFrames++
		}
		if strings.HasPrefix(frame.Title, "Worked for 1s") {
			workedFrames++
		}
	}
	if errorFrames != 1 {
		t.Fatalf("error rendered %d times, want once: %#v", errorFrames, renderer.vm.blocks)
	}
	if workedFrames != 1 {
		t.Fatalf("failed turn rendered %d worked statuses, want one: %#v", workedFrames, renderer.vm.blocks)
	}
}

func TestRunTurnRendersReturnedErrorWithoutNotification(t *testing.T) {
	runErr := errors.New("user prompt hook failed")
	session := &fakeSession{dispatchErr: runErr}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	disposition, err := runTurn(
		context.Background(),
		make(chan os.Signal),
		make(chan inputEvent),
		nil,
		nil,
		session,
		renderer,
		nil,
		&streamState{sessionID: "s1"},
		"hello",
		"hello",
		"",
		nil,
		"",
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("runTurn returned error: %v", err)
	}
	if disposition != runTurnCompleted {
		t.Fatalf("runTurn disposition = %q, want %q", disposition, runTurnCompleted)
	}
	var errorFrames int
	for _, block := range renderer.vm.blocks {
		frame := block.frame
		if frame.Title == "error" && frame.Content == runErr.Error() {
			errorFrames++
		}
	}
	if errorFrames != 1 {
		t.Fatalf("unnotified error rendered %d times, want once: %#v", errorFrames, renderer.vm.blocks)
	}
}

// Esc while steers are pending means "interrupt and send immediately" (the hint
// rendered above the pending-steer preview). At the interrupted boundary,
// pending steers are merged and submitted as one fresh turn rather than being
// restored into the composer.
func TestRunTurnEscapeSubmitsPendingSteersImmediatelyWhenCancelSwallowed(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	// No `cancelled` channel: DispatchSurfaceTurn returns nil after the wait,
	// reproducing production where the cancellation error is swallowed.
	session := &fakeSession{
		cancelActive:    true,
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{
		sessionID: "s1",
		session:   session,
	}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "auto fix all bugs", Parts: []llm.ContentPart{llm.Text("auto fix all bugs")}, DisplayText: "auto fix all bugs",
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	go func() {
		disposition, _ := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}
	// Let the dispatch return its swallowed (nil) result only after esc has been
	// handled, so the interrupt-resubmit flag is set first.
	waitForCancelCalls(t, session, 1)
	close(dispatchWait)

	if got := <-done; got != runTurnInterrupted {
		t.Fatalf("expected runTurnInterrupted so queued steers resubmit, got %q", got)
	}
	next, ok := nextAutomaticSubmission(state, runTurnInterrupted)
	if !ok {
		t.Fatalf("expected pending steer submitted immediately after esc, got ok=false state=%#v", state)
	}
	if got := strings.TrimSpace(next.Text); got != "auto fix all bugs" {
		t.Fatalf("expected pending steer submitted as the next turn, got %q", got)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected queue drained after immediate submit, got %#v", preview)
	}
	if got := strings.TrimSpace(state.composer.DraftText); got != "" {
		t.Fatalf("expected composer left empty when steers are submitted, got %q", got)
	}
}

func TestRunTurnCtrlCCancelDoesNotReplayPendingSteers(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		cancelActive:    true,
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{
		sessionID:               "s1",
		session:                 session,
		activeRunCtrlCExitArmed: true,
	}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "auto fix all bugs", Parts: []llm.ContentPart{llm.Text("auto fix all bugs")}, DisplayText: "auto fix all bugs",
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	go func() {
		disposition, _ := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}
	waitForCancelCalls(t, session, 1)
	close(dispatchWait)

	if got := <-done; got != runTurnCancelled {
		t.Fatalf("expected runTurnCancelled after ctrl+c cancel, got %q", got)
	}
	next, ok := nextAutomaticSubmission(state, runTurnCancelled)
	if ok {
		t.Fatalf("expected no automatic replay after ctrl+c cancel, got %#v", next)
	}
	if got := strings.TrimSpace(state.composer.DraftText); got != "auto fix all bugs" {
		t.Fatalf("expected pending steer restored to composer after ctrl+c cancel, got %q", got)
	}
}

// TestExecuteComposerSubmissionPreservesCtrlCEscalationAcrossAutoContinuation
// guards the fix for a TUI hang: mashing Ctrl+C during an active run printed
// the stop line over and over and the process never exited, because every
// automatically chained continuation (a queued/pending submission
// nextAutomaticSubmission replays right after a turn ends) reset the
// cancel/quit escalation sequence back to its start. A user whose Ctrl+C had
// already armed "exit" on one chained turn would have that progress silently
// discarded the instant the next chained turn began, so the escalation could
// never reach "quit" as long as chained turns kept arriving faster than a
// second keypress. This test starts a turn the way an automatic continuation
// does (preserveComposer true) with the exit-arm already set from a prior
// turn, and asserts the escalation carries on instead of restarting: the press
// cancels the chained turn, which nothing had cancelled yet, and asks for the
// exit confirmation, and a second press within the window quits.
func TestExecuteComposerSubmissionPreservesCtrlCEscalationAcrossAutoContinuation(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		cancelActive:    true,
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{
		sessionID:               "s1",
		activeRunCtrlCExitArmed: true,
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 2)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	submission := ComposerSubmission{
		Text:        "queued follow-up",
		Parts:       []llm.ContentPart{llm.Text("queued follow-up")},
		DisplayText: "queued follow-up",
	}

	go func() {
		disposition, _ := executeComposerSubmission(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, submission, nil, nil, true, nil)
		done <- disposition
	}()
	<-dispatchStarted
	// The event is queued before the dispatch goroutine is released, so the
	// run loop's per-iteration input drain (which always runs before it can
	// observe errCh) is guaranteed to process it first.
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}
	close(dispatchWait)

	// <-done is the only safe synchronization point for reading state/session
	// from this goroutine: the run loop that mutates them only stops once it
	// returns, right before sending here.
	if got := <-done; got != runTurnCancelled {
		t.Fatalf("expected runTurnCancelled once ctrl+c finishes the already-armed escalation, got %q", got)
	}
	if !state.quitRequested {
		t.Fatal("expected the second ctrl+c after the carried-over exit-arm to quit")
	}
	session.mu.Lock()
	cancelCalls := session.cancelCalls
	session.mu.Unlock()
	if cancelCalls == 0 {
		t.Fatal("expected the chained turn, which nothing had cancelled, to be cancelled")
	}
}

// An image pasted at the start of the composer makes the line a plain message:
// the chip is the first token, so the composer sends it as text even when the
// words after it begin "/" or "!". runTurnWithDispatch must mark the submission
// LeadingImageChip so the surface does not re-read the chip-stripped text as a
// command, and the shell door must not claim it and drop the image. A command
// actually typed in front of an image, a plain message, and a folded paste chip
// (text, not an attachment) are not image-first and keep the flag false.
func TestImageFirstDraftDispatchesAsPlainTextNotCommand(t *testing.T) {
	imgPath := newTestPNG(t)
	img := []InputAttachment{{Path: imgPath, Label: "probe.png", MIMEType: "image/png"}}
	cases := []struct {
		name             string
		actualText       string
		displayText      string
		attachments      []InputAttachment
		wantShell        bool
		wantDispatched   string
		wantLeadingImage bool
	}{
		{"image-first slash text", "/permissions", "[Image #1] /permissions", img, false, "/permissions", true},
		{"image-first shell text", "!ls", "[Image #1] !ls", img, false, "!ls", true},
		{"image-first before a paste that expands to a command", "/probe-skill x", "[Image #1] [Pasted Content 20 chars]", img, false, "/probe-skill x", true},
		{"slash command before image", "/permissions", "/permissions [Image #1]", img, false, "/permissions", false},
		{"plain text no attachment", "hello there", "hello there", nil, false, "hello there", false},
		{"folded paste chip first", "/probe-skill x", "[Pasted Content 20 chars]", nil, false, "/probe-skill x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := &fakeSession{}
			state := &streamState{sessionID: "s1"}
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			events := make(chan inputEvent, 1)
			sigCh := make(chan os.Signal, 1)
			submission, ok := buildComposerSubmission(tc.actualText, tc.displayText, tc.attachments)
			require.True(t, ok)

			_, err := executeComposerSubmission(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, submission, nil, nil, false, nil)
			require.NoError(t, err)

			session.mu.Lock()
			defer session.mu.Unlock()
			if tc.wantShell {
				require.Equal(t, []string{tc.actualText}, session.shellCommands)
				require.Empty(t, session.dispatched)
				return
			}
			require.Empty(t, session.shellCommands, "an image-first message must not run as a shell command")
			require.Equal(t, []string{tc.wantDispatched}, session.dispatched)
			require.Equal(t, []bool{tc.wantLeadingImage}, session.dispatchedLeadingImage)
			require.Len(t, session.dispatchedAttachments, len(tc.attachments), "the screenshot must ride along with the turn")
		})
	}
}

// A session the database refuses because another live process owns its turn
// never started one here, so the TUI takes the message back the way Esc does
// — the user card leaves, the text returns to the composer — and says the
// refusal as a system line, never as a failed-run block: there is no run to
// report the end of.
func TestSessionBusyRefusalIsTakenBackAsAWithdrawal(t *testing.T) {
	session := &fakeSession{dispatchErr: statepkg.ErrSessionRunning}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)
	submission := ComposerSubmission{
		Text:        "hello again",
		Parts:       []llm.ContentPart{llm.Text("hello again")},
		DisplayText: "hello again",
	}

	go func() {
		disposition, _ := executeComposerSubmission(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, submission, nil, nil, false, nil)
		done <- disposition
	}()
	if got := <-done; got != runTurnWithdrawn {
		t.Fatalf("disposition = %q, want the refusal treated as a withdrawal", got)
	}
	if got := strings.TrimSpace(state.composer.DraftText); got != "hello again" {
		t.Fatalf("composer draft = %q, want the message back for editing", got)
	}
	var userBlocks, errorBlocks, refusals int
	for _, block := range renderer.vm.blocks {
		switch block.frame.Kind {
		case FrameUser:
			userBlocks++
		case FrameError:
			errorBlocks++
		case FrameSystem:
			if block.frame.Content == statepkg.ErrSessionRunning.Error() {
				refusals++
			}
		}
	}
	if userBlocks != 0 {
		t.Fatalf("the user card survived the refusal: %d user block(s) remain", userBlocks)
	}
	if errorBlocks != 0 {
		t.Fatalf("the refusal was drawn as an error block: %d error block(s)", errorBlocks)
	}
	if refusals != 1 {
		t.Fatalf("refusal system lines = %d, want exactly the store's own sentence", refusals)
	}
}

func TestRunTurnCancelWaitsForCancelledTurnPersistence(t *testing.T) {
	tests := []struct {
		name            string
		hotkeys         []inputHotkey
		wantDisposition runTurnDisposition
		wantQuit        bool
	}{
		{
			name:            "escape",
			hotkeys:         []inputHotkey{hotkeyEscapeInterrupt},
			wantDisposition: runTurnInterrupted,
		},
		{
			name:            "ctrl-c then quit",
			hotkeys:         []inputHotkey{hotkeyInterrupt, hotkeyInterrupt, hotkeyInterrupt},
			wantDisposition: runTurnCancelled,
			wantQuit:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dispatchStarted := make(chan struct{})
			dispatchWait := make(chan struct{})
			persisted := make(chan struct{})
			session := &fakeSession{
				cancelActive:       true,
				cancelled:          make(chan struct{}),
				dispatchStarted:    dispatchStarted,
				dispatchWait:       dispatchWait,
				dispatchCancelWait: persisted,
			}
			state := &streamState{sessionID: "s1"}
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			events := make(chan inputEvent, len(tt.hotkeys))
			done := make(chan runTurnDisposition, 1)

			go func() {
				disposition, _ := runTurn(context.Background(), nil, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
				done <- disposition
			}()
			<-dispatchStarted

			for _, hotkey := range tt.hotkeys {
				events <- inputEvent{kind: inputEventHotkey, hotkey: hotkey}
			}
			waitForCancelCalls(t, session, 1)
			select {
			case got := <-done:
				t.Fatalf("runTurn returned %q before cancelled history was persisted", got)
			case <-time.After(25 * time.Millisecond):
			}

			close(persisted)
			if got := <-done; got != tt.wantDisposition {
				t.Fatalf("runTurn disposition = %q, want %q", got, tt.wantDisposition)
			}
			if state.quitRequested != tt.wantQuit {
				t.Fatalf("quitRequested = %v, want %v", state.quitRequested, tt.wantQuit)
			}
		})
	}
}

func waitForCancelCalls(t *testing.T, session *fakeSession, want int) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		session.mu.Lock()
		got := session.cancelCalls
		session.mu.Unlock()
		if got >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d cancel call(s)", want)
}

func TestSwitchStreamSessionResetsTransientSessionState(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveUsageDelta("run-1", 1500, 300)
	tracker.ObservePlanProgress(1, 3)

	state := &streamState{
		sessionID: "s1",
		composer: ComposerState{
			Text:          "draft",
			DraftText:     "draft",
			Cursor:        5,
			Attachments:   []InputAttachment{{Path: "/tmp/a.png", MIMEType: "image/png"}},
			PendingPastes: []PendingPaste{{ID: "paste-1", Placeholder: "[Pasted Content 5 chars]", Content: "hello"}},
		},
		holdComposer:    true,
		userInterrupted: true,
		quitRequested:   true,
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.SetComposerTokenStats("", ComposerTokenStats{Active: true, InputTokens: 1500, OutputTokens: 300, PercentLeft: 93})

	state.session = &fakeSession{model: "deepseek/deepseek-v4-flash"}
	state.session.(*fakeSession).enqueueSteer("s1", ComposerSubmission{Text: "pending steer", Parts: []llm.ContentPart{llm.Text("pending steer")}, DisplayText: "pending steer"})
	state.session.(*fakeSession).enqueueFollowUp("s1", ComposerSubmission{Text: "queued", Parts: []llm.ContentPart{llm.Text("queued")}, DisplayText: "queued"})
	if _, _, err := switchStreamSession(context.Background(), state, renderer, tracker, "s2"); err != nil {
		t.Fatalf("switchStreamSession: %v", err)
	}

	if state.sessionID != "s2" {
		t.Fatalf("expected session switched to s2, got %q", state.sessionID)
	}
	if state.composer.Text != "" || state.composer.DraftText != "" || state.composer.Cursor != 0 {
		t.Fatalf("expected composer cleared, got %+v", state.composer)
	}
	if len(state.composer.Attachments) != 0 || len(state.composer.PendingPastes) != 0 {
		t.Fatalf("expected composer attachments/pastes cleared, got %+v", state.composer)
	}
	if preview := state.session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected pending submissions cleared, got %#v", preview)
	}
	if state.holdComposer || state.userInterrupted || state.quitRequested {
		t.Fatalf("expected transient flags cleared, got hold=%v interrupt=%v quit=%v", state.holdComposer, state.userInterrupted, state.quitRequested)
	}
	if snap := tracker.SnapshotSession(); snap != (Counters{}) {
		t.Fatalf("expected tracker reset, got %+v", snap)
	}
	stats := renderer.ComposerTokenStats("")
	if !stats.Active || stats.PercentLeft != 100 || stats.ContextWindow <= 0 {
		t.Fatalf("expected fresh-session token budget, got %+v", stats)
	}
	if stats.InputTokens != 0 || stats.OutputTokens != 0 {
		t.Fatalf("expected prior session token usage cleared, got %+v", stats)
	}
	footer := formatComposerTokenStats(stats)
	if !strings.Contains(footer, "100%") || !(strings.Contains(footer, "k") || strings.Contains(footer, "M")) {
		t.Fatalf("expected auto-compact percentage and context window in footer, got %q", footer)
	}
}

func TestAbbreviateHomePathUsesTilde(t *testing.T) {
	got := abbreviateHomePath("/home/ubuntu/workspace/forebrain", "/home/ubuntu")
	if got != "~/workspace/forebrain" {
		t.Fatalf("abbreviateHomePath()=%q want %q", got, "~/workspace/forebrain")
	}
}

func TestSummarizeComposerModelFormatsProviderAndModelWithoutSpaces(t *testing.T) {
	session := &fakeSession{model: "custom/qwen3.5-122b"}
	if got := summarizeComposerModel(session); got != "custom/qwen3.5-122b" {
		t.Fatalf("summarizeComposerModel()=%q", got)
	}
}

func TestSummarizeComposerReasoningEffortTrimsValue(t *testing.T) {
	session := &fakeSession{currentReasoningEffort: " high "}
	if got := summarizeComposerReasoningEffort(session); got != "high" {
		t.Fatalf("summarizeComposerReasoningEffort()=%q", got)
	}
}

func TestMeasuredComposerTokenStatsSeedsFullBudgetForAFreshConversation(t *testing.T) {
	// The fake conversation holds no rows, so its measured occupancy is 0 and
	// the reset branch is the truth: the footer shows "100%" from the first
	// frame, not the "compact pending" placeholder that PercentLeft==0 renders.
	session := &fakeSession{model: "deepseek/deepseek-v4-flash"}
	stats := measuredComposerTokenStats(session, "s1")
	if !stats.Active {
		t.Fatalf("measuredComposerTokenStats() Active=false, want true")
	}
	if stats.PercentLeft != 100 {
		t.Fatalf("measuredComposerTokenStats() PercentLeft=%d, want 100", stats.PercentLeft)
	}
	if stats.ContextWindow <= 0 {
		t.Fatalf("measuredComposerTokenStats() ContextWindow=%d, want >0", stats.ContextWindow)
	}
	if got := formatComposerTokenStats(stats); !strings.Contains(got, "100%") {
		t.Fatalf("formatComposerTokenStats()=%q, want it to contain %q", got, "100%")
	}
}

func TestMeasuredComposerTokenStatsUnknownModelStaysInactive(t *testing.T) {
	session := &fakeSession{model: ""}
	if stats := measuredComposerTokenStats(session, "s1"); stats.Active {
		t.Fatalf("measuredComposerTokenStats() Active=true for empty model, want false")
	}
}

func TestChatSessionSurfaceContextOccupancyReadsTheStoredUsage(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	store := statepkg.NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "sid-occ", "sid-occ"))
	runSvc := &statepkg.RunStore{DB: db}
	run, err := runSvc.CreateRun(ctx, "sid-occ", "probe")
	require.NoError(t, err)
	_, err = store.AppendStructuredMessageForRun(ctx, "sid-occ", run.ID, "assistant",
		"answer", "", "", "deepseek-chat",
		`{"input_tokens":1200,"cache_read_input_tokens":300,"output_tokens":50}`,
		"", "", statepkg.MessageExecTiming{})
	require.NoError(t, err)

	runner := &runpkg.Runner{Deps: &runpkg.Deps{Home: t.TempDir()}}
	s := sessionEnv{SessStore: store, Runner: runner}.session()

	usage, ok := s.SurfaceContextOccupancy("sid-occ")
	require.True(t, ok, "a session holding a usage row must answer")
	require.Equal(t, 1550, usage, "input 1200 + cache read 300 + output 50")
}

func TestMeasuredComposerTokenStatsReadsTheConversationsOccupancy(t *testing.T) {
	session := &fakeSession{
		model: "deepseek/deepseek-v4-flash",
		activeContextTurns: []statepkg.Message{{
			Role:      "assistant",
			RunID:     "run-1",
			UsageJSON: `{"input_tokens":152500,"output_tokens":500}`,
		}},
	}
	want := session.SurfaceComposerTokenStats("s1", 153000)
	got := measuredComposerTokenStats(session, "s1")
	if got != want {
		t.Fatalf("measuredComposerTokenStats()=%+v, want the measured budget %+v", got, want)
	}
	if got.PercentLeft == 100 {
		t.Fatalf("measuredComposerTokenStats() read 100%% for a conversation holding 153000 tokens")
	}
}

// TestRefreshSessionFooterFollowsTheRowBetweenTwinRows pins the footer's gauge
// on a same-name switch (plan 283 E3's unclosed item): two configured rows of
// one provider/model pair share the footer's model label and still swap the
// window the budget is sized by, so the refresh must follow the row, not the
// name — and still perform no occupancy read when neither moved.
func TestRefreshSessionFooterFollowsTheRowBetweenTwinRows(t *testing.T) {
	session := &fakeSession{
		model:      "deepseek/deepseek-v4-flash",
		modelRowID: "row-a-64k",
		rowWindows: map[string]int64{"row-a-64k": 64000, "row-b-32k": 32000},
		activeContextTurns: []statepkg.Message{{
			Role:      "assistant",
			RunID:     "run-1",
			UsageJSON: `{"input_tokens":16000,"output_tokens":500}`,
		}},
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	refreshSessionFooter(renderer, session, "s1") // settle on row-a
	if got := renderer.ComposerTokenStats("").ContextWindow; got != 64000 {
		t.Fatalf("settled window = %d, want row-a's 64000", got)
	}
	session.mu.Lock()
	readsAfterSettle := session.occupancyReads
	session.mu.Unlock()

	// The twin row: same label, its own window.
	session.mu.Lock()
	session.modelRowID = "row-b-32k"
	session.mu.Unlock()
	refreshSessionFooter(renderer, session, "s1")
	stats := renderer.ComposerTokenStats("")
	if stats.ContextWindow != 32000 {
		t.Fatalf("window after the same-name switch = %d, want row-b's 32000", stats.ContextWindow)
	}
	if stats.Active && stats.PercentLeft == 100 {
		t.Fatalf("the switch recomputed to a fresh 100%% instead of the measured budget: %+v", stats)
	}

	// Neither the name nor the row moved: the refresh must leave the store
	// alone, exactly as before — the guard the row comparison had to keep.
	session.mu.Lock()
	readsAfterSwitch := session.occupancyReads
	session.mu.Unlock()
	refreshSessionFooter(renderer, session, "s1")
	session.mu.Lock()
	readsAfterSteady := session.occupancyReads
	session.mu.Unlock()
	if readsAfterSteady != readsAfterSwitch || readsAfterSwitch != readsAfterSettle+1 {
		t.Fatalf("occupancy reads settle=%d switch=%d steady=%d, want the switch's one read and no others", readsAfterSettle, readsAfterSwitch, readsAfterSteady)
	}
}

func TestRefreshSessionFooterKeepsTheBudgetWhenTheStoreCannotAnswer(t *testing.T) {
	session := &fakeSession{model: "deepseek/deepseek-v4-flash"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	refreshSessionFooter(renderer, session, "s1") // settle: model empty→set, seeds full window
	before := renderer.ComposerTokenStats("")
	require.True(t, before.Active)

	session.mu.Lock()
	session.model = "deepseek/deepseek-chat"                   // the label moves, so the refresh reads…
	session.activeContextErr = errors.New("store unavailable") // …and the read fails
	session.mu.Unlock()
	refreshSessionFooter(renderer, session, "s1")

	if got := renderer.ComposerTokenStats(""); got != before {
		t.Fatalf("a failed read rewrote the budget: %+v, want the kept %+v", got, before)
	}
	if got := formatComposerTokenStats(renderer.ComposerTokenStats("")); !strings.Contains(got, "100%") {
		t.Fatalf("the kept budget should still be the fresh window, got %q", got)
	}
}

func TestStartingATurnKeepsTheMeasuredContextBudget(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		model: "deepseek/deepseek-v4-flash",
		activeContextTurns: []statepkg.Message{{
			Role:      "assistant",
			RunID:     "run-1",
			UsageJSON: `{"input_tokens":152500,"output_tokens":500}`,
		}},
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	// Settle the footer's model first: the turn-start repaint must then leave
	// the budget store alone instead of recomputing or resetting it.
	refreshSessionFooter(renderer, session, "s1")
	before := renderer.ComposerTokenStats("")
	require.True(t, before.Active)
	require.NotEqual(t, 100, before.PercentLeft)

	events := make(chan inputEvent, 1)
	done := make(chan runTurnDisposition, 1)
	go func() {
		disposition, _ := runTurn(context.Background(), nil, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted // the request is out; the model has not answered

	if got := renderer.ComposerTokenStats(""); got != before {
		t.Fatalf("turn start repainted the budget as %+v, want the previous reading %+v", got, before)
	}
	session.mu.Lock()
	reads := session.occupancyReads
	session.mu.Unlock()
	if reads != 1 { // only the settle call above
		t.Fatalf("turn start performed %d occupancy reads, want the 1 from the settle", reads)
	}

	close(dispatchWait)
	<-done
}

func TestStartingATurnOnAMovedModelRecomputesTheMeasuredBudget(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		model: "deepseek/deepseek-v4-flash",
		activeContextTurns: []statepkg.Message{{
			Role:      "assistant",
			RunID:     "run-1",
			UsageJSON: `{"input_tokens":152500,"output_tokens":500}`,
		}},
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	refreshSessionFooter(renderer, session, "s1") // settle on v4-flash

	// Another surface's /model moved the conversation's model between turns.
	session.mu.Lock()
	session.model = "deepseek/deepseek-chat"
	session.mu.Unlock()

	state := &streamState{sessionID: "s1", session: session}
	events := make(chan inputEvent, 1)
	done := make(chan runTurnDisposition, 1)
	go func() {
		disposition, _ := runTurn(context.Background(), nil, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted

	want := session.SurfaceComposerTokenStats("s1", 153000) // measured for the new model's window
	if got := renderer.ComposerTokenStats(""); got != want {
		t.Fatalf("turn start on a moved model = %+v, want the measured %+v", got, want)
	}
	if got := renderer.ComposerTokenStats(""); got.PercentLeft == 100 || !got.Active {
		t.Fatalf("turn start on a moved model reset the budget: %+v", got)
	}

	close(dispatchWait)
	<-done
}

func TestSwitchStreamSessionBlanksTheBudgetWhenTheStoreCannotAnswer(t *testing.T) {
	session := &fakeSession{model: "deepseek/deepseek-v4-flash", activeContextErr: errors.New("store unavailable")}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 7, ContextWindow: 1000000})

	if _, _, err := switchStreamSession(context.Background(), state, renderer, NewTracker(), "s2"); err != nil {
		t.Fatalf("switchStreamSession: %v", err)
	}
	if got := renderer.ComposerTokenStats(""); got.Active {
		t.Fatalf("a failed switch read carried the outgoing conversation's budget across: %+v", got)
	}
	if text := formatComposerTokenStats(renderer.ComposerTokenStats("")); text != "" {
		t.Fatalf("a failed switch read must leave the gauge empty, got %q", text)
	}
}

// TestSurfaceComposerTokenStatsCountsTheConfiguredCompactLimit pins that the
// TestSurfaceComposerTokenStatsCountsTheConfiguredAutoCompactPercent pins that
// the footer seeded at startup and on resume is the live footer: the same
// budget, the configured auto-compaction percent included, so a resumed session
// about to compact does not read "100%".
func TestSurfaceComposerTokenStatsCountsTheConfiguredAutoCompactPercent(t *testing.T) {
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "deepseek", Model: "deepseek-chat", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {
		Primary:      true,
		DefaultModel: "llm-1",
	}}
	// Half the model's window, instead of the default 90% of it.
	cfg.Compact.AutoCompactPercent = 50
	home := t.TempDir()
	s := sessionEnv{Home: home, Config: cfg, Runner: &runpkg.Runner{Deps: (&runpkg.Deps{Home: home}).WithConfig(&cfg)}}.session()
	full := s.SurfaceComposerTokenStats("s-budget", 0)
	if !full.Active || full.PercentLeft != 100 {
		t.Fatalf("empty context = %+v, want the full budget", full)
	}
	// The threshold is half of whichever window the session's model has, so the
	// assertion holds whatever the catalog says about it.
	live, ok := s.tokenBudgetMessageFromUsage("s-budget", 1)
	if !ok || live.AutoCompactThreshold != live.ContextWindow/2 {
		t.Fatalf("budget %+v: want a threshold at half of the %d window", live, live.ContextWindow)
	}
	over := s.SurfaceComposerTokenStats("s-budget", live.AutoCompactThreshold)
	atThreshold, ok := s.tokenBudgetMessageFromUsage("s-budget", live.AutoCompactThreshold)
	if !ok || over != composerTokenStatsFromBudget(atThreshold) {
		t.Fatalf("footer %+v differs from the live budget %+v", over, atThreshold)
	}
	if over.PercentLeft != 0 {
		t.Fatalf("a context at the configured threshold reads %d%% left", over.PercentLeft)
	}
}

func TestReadRawInputEventsRoutesCtrlBToBackground(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(context.Background(), r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x02}); err != nil {
		t.Fatalf("write ctrl+b: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyBackground {
		t.Fatalf("expected raw ctrl+b to emit background hotkey, got %#v", ev)
	}
	_ = w.Close()
}

func TestRunTurnCtrlBDoesNotDetachAssistantTurn(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan struct {
		disposition runTurnDisposition
		err         error
	}, 1)

	go func() {
		disposition, err := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- struct {
			disposition runTurnDisposition
			err         error
		}{disposition: disposition, err: err}
	}()
	<-dispatchStarted
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyBackground}

	select {
	case result := <-done:
		t.Fatalf("runTurn detached the assistant turn after ctrl+b: disposition=%s err=%v", result.disposition, result.err)
	case <-time.After(50 * time.Millisecond):
	}
	close(dispatchWait)
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("runTurn error after dispatch completed: %v", result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runTurn did not return after dispatch completed")
	}
	got := out.String()
	if strings.Contains(got, "backgrounded") || strings.Contains(got, "turn detached") {
		t.Fatalf("ctrl+b must not advertise assistant-turn backgrounding, got %q", got)
	}
}

// At idle, ctrl+b is a no-op (handled=true), preventing the
// input loop from exiting on the default branch.
func TestHandleIdleHotkeyBackgroundIsNoop(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	handled := handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyBackground)
	if !handled {
		t.Fatal("expected handleIdleHotkey to swallow idle ctrl+b")
	}
	if state.quitRequested {
		t.Fatal("idle ctrl+b must not request quit")
	}
	if out.Len() != 0 {
		t.Fatalf("idle ctrl+b must not emit output, got %q", out.String())
	}
}

func TestCtrlXCtrlKRequestsCancelAllAgents(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	renderer := NewRenderer(io.Discard, io.Discard)

	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyAgentControlPrefix) {
		t.Fatal("expected ctrl+x prefix to be handled")
	}
	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyAgentStopAll) {
		t.Fatal("expected ctrl+k after ctrl+x to be handled")
	}
	if session.cancelAllAgentsCalls != 1 {
		t.Fatalf("CancelAllAgents calls=%d want 1", session.cancelAllAgentsCalls)
	}
}

// ctrl+x ctrl+k answers with what the press stopped, not with a state name and
// two bare counts ("agents cancelled primary 1 subagents 1").
func TestStopAllAgentsSaysWhatItStopped(t *testing.T) {
	for _, tc := range []struct {
		name    string
		summary AgentCancelSummary
		want    string
	}{
		{name: "the conversation and its subagents", summary: AgentCancelSummary{Main: 1, Subagents: 2}, want: "You stopped this conversation and 2 subagents"},
		{name: "one subagent reads as one", summary: AgentCancelSummary{Main: 1, Subagents: 1}, want: "You stopped this conversation and 1 subagent"},
		{name: "the conversation alone", summary: AgentCancelSummary{Main: 1}, want: userStoppedRunLine},
		{name: "subagents alone", summary: AgentCancelSummary{Subagents: 3}, want: "You stopped 3 subagents"},
		{name: "nothing was running", summary: AgentCancelSummary{}, want: "Nothing to stop. No agent is running."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stoppedAllAgentsLine(tc.summary); got != tc.want {
				t.Fatalf("stop-all line = %q, want %q", got, tc.want)
			}
		})
	}

	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	renderer := NewRenderer(io.Discard, io.Discard)
	handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyAgentControlPrefix)
	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyAgentStopAll) {
		t.Fatal("expected ctrl+k after ctrl+x to be handled")
	}
	got := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 40, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(got, "You stopped this conversation and 1 subagent") {
		t.Fatalf("the transcript must say what the press stopped, got:\n%s", got)
	}
	if strings.Contains(got, "agents cancelled") || strings.Contains(got, "primary 1 subagents 1") {
		t.Fatalf("the stop-all tally is still printed as counts:\n%s", got)
	}
}

func TestAgentRosterEnterSwitchesSelectedView(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID:          "parent",
		agentRosterFocused: true,
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "main", Kind: "primary", SessionID: "parent"},
			{ID: "child-agent", Kind: "subagent", SessionID: "child-session"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	tracker := NewTracker()
	renderer.MoveRosterCursor(state.agentRoster, +1)

	if !state.handleAgentRosterLineInput(session, renderer, tracker, "") {
		t.Fatal("expected Enter on selected roster row to be handled")
	}
	// Enter on subagent row switches the viewport view, NOT the chat state.
	if state.sessionID != "parent" {
		t.Fatalf("sessionID=%q want parent (view switch, not session switch)", state.sessionID)
	}

	// Enter on primary row switches back to the primary view.
	renderer.MoveRosterCursor(state.agentRoster, -1)
	if !state.handleAgentRosterLineInput(session, renderer, tracker, "") {
		t.Fatal("expected Enter on primary roster row to be handled")
	}
	if state.sessionID != "parent" {
		t.Fatalf("sessionID=%q want parent", state.sessionID)
	}
}

func TestAgentRosterXUsesSelectedRowCancel(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID:          "parent",
		agentRosterFocused: true,
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "child-agent", Kind: "subagent", Label: "review", SessionID: "child-session", RunID: "run-1"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)

	if !state.handleAgentRosterLineInput(session, renderer, nil, "x") {
		t.Fatal("expected x on selected roster row to be handled")
	}
	if session.cancelSubagentQuery.AgentID != "child-agent" || session.cancelSubagentQuery.RunID != "run-1" {
		t.Fatalf("cancel query=%#v want child-agent/run-1", session.cancelSubagentQuery)
	}
}

// The roster answers a stop in the conversation's own voice: the press is the
// user's, so the line names them and the agent they stopped, and a row with
// nothing left to stop says why instead of naming a state. It printed
// "subagent cancelled general-purpose" and "subagent no cancellable run".
func TestAgentRosterStopSaysWhoStoppedWhat(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  AgentRosterRow
		want string
	}{
		{
			name: "a stopped subagent is named by its type",
			row:  AgentRosterRow{ID: "child-agent", Kind: "subagent", Label: "general-purpose", RunID: "run-1"},
			want: "You stopped the general-purpose subagent",
		},
		{
			name: "a row without a type still says what stopped",
			row:  AgentRosterRow{ID: "child-agent", Kind: "subagent", RunID: "run-1"},
			want: "You stopped this subagent",
		},
		{
			name: "a row with no run left says why nothing stopped",
			row:  AgentRosterRow{ID: "main", Kind: "primary", Label: "main"},
			want: rosterNothingToStopLine,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &streamState{
				sessionID:          "parent",
				agentRosterFocused: true,
				agentRoster:        AgentRosterSnapshot{Rows: []AgentRosterRow{tc.row}},
			}
			renderer := NewRenderer(io.Discard, io.Discard)
			if !state.handleAgentRosterLineInput(&fakeSession{}, renderer, nil, "x") {
				t.Fatal("expected x on selected roster row to be handled")
			}
			got := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 40, 0, DiffThemeDark).lines, "\n"))
			if !strings.Contains(got, tc.want) {
				t.Fatalf("the stop line must read %q, got:\n%s", tc.want, got)
			}
			for _, machine := range []string{"subagent cancelled", "no cancellable run"} {
				if strings.Contains(got, machine) {
					t.Fatalf("the roster still prints %q:\n%s", machine, got)
				}
			}
		})
	}
}

// The roster cursor is keyed by agent, not by row position: when another
// agent's row leaves the roster, the cursor must stay on the agent the user
// selected, so x cancels that agent and not whichever row now occupies the old
// index.
func TestRosterCursorStaysOnItsAgentWhenAnotherRowLeaves(t *testing.T) {
	session := &fakeSession{}
	rosterWithA := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "agent-a", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-a", RunID: "run-a"},
		{ID: "agent-b", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-b", RunID: "run-b"},
		{ID: "agent-c", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-c", RunID: "run-c"},
	}}
	state := &streamState{sessionID: "parent", agentRoster: rosterWithA}
	renderer := NewRenderer(io.Discard, io.Discard)

	// Focus lands on the primary row, then two Downs move the cursor onto B.
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	if !state.agentRosterFocused {
		t.Fatal("Down must move keyboard focus onto the roster")
	}

	// A finishes and its row leaves the roster; the cursor must still be on
	// B, so cancelling stops B and not C.
	state.agentRoster = AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "agent-b", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-b", RunID: "run-b"},
		{ID: "agent-c", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-c", RunID: "run-c"},
	}}
	if !state.handleAgentRosterLineInput(session, renderer, nil, "x") {
		t.Fatal("expected x on selected roster row to be handled")
	}
	if session.cancelSubagentQuery.AgentID != "agent-b" || session.cancelSubagentQuery.RunID != "run-b" {
		t.Fatalf("cancel query=%#v want agent-b/run-b: the cursor must stay on its agent when another row leaves", session.cancelSubagentQuery)
	}
}

// With the view on a finished subagent the roster is not painted, so Down must
// not take the keyboard onto it: a focus on an invisible roster eats the first
// Esc and moves a cursor nobody can see (owner report, 2026-10-30).
func TestFinishedSubagentViewDoesNotFocusTheRoster(t *testing.T) {
	session := &fakeSession{subagentRunning: map[string]bool{"task-b": false}}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "general-purpose", Status: "running", Title: "network probe"},
	}}}

	if state.handleOverlayNav(hotkeyOverlayDown, renderer) {
		t.Fatal("Down must not take the keyboard onto a roster a finished view does not paint")
	}
	if state.agentRosterFocused {
		t.Fatal("the roster must not take focus in a finished subagent's view")
	}

	// The subagent runs again: the view takes input, so the roster is back and
	// Down focuses it as before.
	session.mu.Lock()
	session.subagentRunning["task-b"] = true
	session.mu.Unlock()
	if !state.handleOverlayNav(hotkeyOverlayDown, renderer) {
		t.Fatal("Down must focus the roster once the subagent runs again")
	}
	if !state.agentRosterFocused {
		t.Fatal("Down must move keyboard focus onto the roster once the subagent runs again")
	}
}

// Enter on the roster opens the row the cursor is on and leaves the roster
// focused with the cursor on the agent that just opened — the view and the
// cursor move together through the single view-assignment entry.
func TestRosterEnterKeepsFocusAndCursorOnTheOpenedAgent(t *testing.T) {
	state := &streamState{sessionID: "parent", agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "agent-a", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-a", RunID: "run-a"},
		{ID: "agent-b", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-b", RunID: "run-b"},
	}}}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	renderer.ensurePerAgentVM("agent-a").append(Frame{Kind: FrameAssistant, Content: "a", AgentID: "agent-a", Final: true})
	renderer.ensurePerAgentVM("agent-b").append(Frame{Kind: FrameAssistant, Content: "b", AgentID: "agent-b", Final: true})

	// Focus lands on the primary row, then two Downs put the cursor on B.
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	if !state.handleAgentRosterLineInput(&fakeSession{}, renderer, nil, "") {
		t.Fatal("expected Enter on selected roster row to be handled")
	}
	if got := renderer.ActiveView(); got != "agent-b" {
		t.Fatalf("active view = %q, want agent-b", got)
	}
	if !state.agentRosterFocused {
		t.Fatal("Enter must keep the roster focused")
	}
	if row, ok := renderer.RosterCursorRow(state.agentRoster); !ok || row.ID != "agent-b" {
		t.Fatalf("cursor row = %#v (ok=%v), want agent-b", row, ok)
	}
}

// Esc returns to the conversation by setting the view back to the primary —
// the cursor has to follow it off the subagent's row.
func TestEscapeBackToTheConversationMovesTheCursorToThePrimaryRow(t *testing.T) {
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "agent-b", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-b", RunID: "run-b"},
	}}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	renderer.ensurePerAgentVM("agent-b").append(Frame{Kind: FrameAssistant, Content: "b", AgentID: "agent-b", Final: true})
	renderer.SetActiveView("agent-b")
	state := &streamState{sessionID: "parent", agentRoster: roster}
	// Down focuses the roster; the cursor lands on the view's own row.
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	if row, ok := renderer.RosterCursorRow(roster); !ok || row.ID != "agent-b" {
		t.Fatalf("cursor row = %#v (ok=%v), want agent-b before escaping", row, ok)
	}

	renderer.SetActiveView("")
	if row, ok := renderer.RosterCursorRow(roster); !ok || !strings.EqualFold(strings.TrimSpace(row.Kind), "primary") {
		t.Fatalf("cursor row = %#v (ok=%v), want the primary row after escaping back", row, ok)
	}
}

// A restored browse state reopens the view it saved; the cursor rides along
// onto the restored agent's row.
func TestRestoredBrowseStateCarriesTheCursorToTheRestoredView(t *testing.T) {
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", SessionID: "session-b", RunID: "run-b"},
	}}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	renderer.ensurePerAgentVM("task-b").append(Frame{Kind: FrameAssistant, Content: "b", AgentID: "task-b", Final: true})

	renderer.RestoreBrowseState(RendererBrowseState{
		ActiveView: "task-b",
		Views:      map[string]RendererViewBrowseState{"task-b": {Follow: true}},
	})
	if got := renderer.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want task-b", got)
	}
	if row, ok := renderer.RosterCursorRow(roster); !ok || row.ID != "task-b" {
		t.Fatalf("cursor row = %#v (ok=%v), want task-b after the restore", row, ok)
	}
}

func TestAgentRosterHotkeyStopCancelsSubagent(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID:          "parent",
		agentRosterFocused: true,
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "child-agent", Kind: "subagent", Label: "review", SessionID: "child-session", RunID: "run-1"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyRosterStop}, nil)

	if session.cancelSubagentQuery.AgentID != "child-agent" || session.cancelSubagentQuery.RunID != "run-1" {
		t.Fatalf("cancel query=%#v want child-agent/run-1", session.cancelSubagentQuery)
	}
}

func TestAgentRosterHotkeyStopNoOpWhenNotFocused(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID:          "parent",
		agentRosterFocused: false,
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "child-agent", Kind: "subagent", Label: "review", SessionID: "child-session", RunID: "run-1"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyRosterStop}, nil)

	if session.cancelSubagentQuery.AgentID != "" {
		t.Fatalf("expected no cancel when roster not focused, got %#v", session.cancelSubagentQuery)
	}
}

// The conversation's turn ending does not end the subagents a dispatch left
// running, and the roster is the one place that stops them. The idle loop
// routes every hotkey the raw reader emits through handleIdleHotkey, so the
// bare 'x' must be answered there too — not only on the running-turn path
// (owner report: x on a subagent row did nothing once the turn had ended).
func TestAgentRosterHotkeyStopCancelsSubagentWhileIdle(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID: "parent",
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
			{ID: "child-agent", Kind: "subagent", Label: "plan", Status: "running", SessionID: "child-session", RunID: "run-1"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	// Down takes the keyboard onto the roster (cursor on the primary row), the
	// second Down moves it onto the subagent's.
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	state.handleOverlayNav(hotkeyOverlayDown, renderer)
	if !state.agentRosterFocused {
		t.Fatal("Down must focus the roster")
	}

	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyRosterStop) {
		t.Fatal("x on a focused subagent row must be handled while idle")
	}
	if session.cancelSubagentQuery.AgentID != "child-agent" || session.cancelSubagentQuery.RunID != "run-1" {
		t.Fatalf("cancel query=%#v want child-agent/run-1", session.cancelSubagentQuery)
	}
}

// Enter/x on the roster are inert until the user has actually navigated onto
// it: the same gate holds while idle.
func TestAgentRosterHotkeyStopNoOpWhileIdleWhenNotFocused(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{
		sessionID: "parent",
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "child-agent", Kind: "subagent", Label: "plan", SessionID: "child-session", RunID: "run-1"},
		}},
	}
	renderer := NewRenderer(io.Discard, io.Discard)

	handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyRosterStop)

	if session.cancelSubagentQuery.AgentID != "" {
		t.Fatalf("expected no cancel when roster not focused, got %#v", session.cancelSubagentQuery)
	}
}

// Arming the roster-stop shortcut publishes the draft the composer shows at
// that moment. The raw reader stops on x only while its line still equals that
// draft, so a draft typed before focusing the roster must not keep x as input
// (owner report, 2026-12-04) while typing after focusing still does.
func TestRosterStopIsArmedWithTheDraftShownWhenTheRosterTookFocus(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	roster := rosterFocusFixture()
	renderer.MoveRosterCursor(roster, 1)
	state := &streamState{
		sessionID:          "parent",
		session:            &fakeSession{},
		agentRosterFocused: true,
		agentRoster:        roster,
	}
	state.composer.DraftText, state.composer.Cursor = "fix the bug", len("fix the bug")
	t.Cleanup(func() { agentRosterStopArmed.Store(nil) })

	renderComposerWithState(renderer, state)

	if got := agentRosterStopArmed.Load(); got == nil || *got != "fix the bug" {
		t.Fatalf("armed draft = %v, want the composer's draft: the shortcut is armed with it", got)
	}
}

// The same render disarms the shortcut when the roster loses focus, so a
// stale draft cannot keep intercepting x from the composer.
func TestRosterStopIsDisarmedWhenTheRosterLosesFocus(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	roster := rosterFocusFixture()
	renderer.MoveRosterCursor(roster, 1)
	state := &streamState{
		sessionID:   "parent",
		session:     &fakeSession{},
		agentRoster: roster,
	}
	t.Cleanup(func() { agentRosterStopArmed.Store(nil) })

	renderComposerWithState(renderer, state)

	if got := agentRosterStopArmed.Load(); got != nil {
		t.Fatalf("armed draft = %q with the keyboard in the composer, want the shortcut off", *got)
	}
}

// Shift+tab cycles the modes instead of toggling one — in this repository's
// own words: default → plan mode → full access →
// default. Full access is the stop that changes the conversation's preset, and
// it changes it the way /permissions does: the session's own row (plan 215
// §3.6).
func TestHotkeyCyclesModeThroughPlanAndFullAccess(t *testing.T) {
	home := t.TempDir()
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	step := func(want statepkg.Mode) {
		t.Helper()
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
			t.Fatal("expected the cycle hotkey to be handled")
		}
		st, err := statepkg.Get(home, "s1")
		if err != nil {
			t.Fatalf("state.Get: %v", err)
		}
		if st.Mode != want {
			t.Fatalf("mode = %q, want %q", st.Mode, want)
		}
	}

	// Default → plan mode, and no preset is written to get there.
	step(statepkg.ModePlan)
	if len(session.appliedPresets) != 0 {
		t.Fatalf("entering plan mode applied %v", session.appliedPresets)
	}
	// Plan mode → full access: plan mode ends and the preset is the session's.
	step(statepkg.ModeAgent)
	if len(session.appliedPresets) != 1 || session.appliedPresets[0] != safety.PresetFullAccess {
		t.Fatalf("applied presets = %v, want the full-access one", session.appliedPresets)
	}
	// Full access → default: the preset goes back to the default one.
	step(statepkg.ModeAgent)
	if len(session.appliedPresets) != 2 || session.appliedPresets[1] != safety.PresetWorkspaceWrite {
		t.Fatalf("applied presets = %v, want the default preset last", session.appliedPresets)
	}
	// And the cycle starts over.
	step(statepkg.ModePlan)
}

// With no sandbox the preset is fixed at full access, so the cycle is the two
// modes and nothing else: full access ↔ plan mode, and no preset is ever
// written (plan 215 §3.6).
func TestHotkeyCyclesOnlyFullAccessAndPlanWithoutASandbox(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	home := t.TempDir()
	session := &fakeSession{activePreset: safety.PresetFullAccess}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	step := func(want statepkg.Mode) {
		t.Helper()
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
			t.Fatal("expected the cycle hotkey to be handled")
		}
		st, err := statepkg.Get(home, "s1")
		if err != nil {
			t.Fatalf("state.Get: %v", err)
		}
		if st.Mode != want {
			t.Fatalf("mode = %q, want %q", st.Mode, want)
		}
	}

	step(statepkg.ModePlan)
	step(statepkg.ModeAgent)
	step(statepkg.ModePlan)
	if len(session.appliedPresets) != 0 {
		t.Fatalf("a fixed preset was written: %v", session.appliedPresets)
	}
}

// --yolo pins the approval preset to full access for the whole process; the
// plan/agent mode it does not pin. Shift+tab therefore still switches between
// the two modes under --yolo, writes no preset, and the footer keeps offering
// the key (owner report 2026-12-20).
func TestHotkeyCycleUnderYOLOSwitchesBetweenPlanAndAgentWithoutTouchingThePreset(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	home := t.TempDir()
	session := &fakeSession{activePreset: safety.PresetFullAccess}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "openai/gpt-5"})
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return renderer.composerFooterText(120)
	}
	step := func(want statepkg.Mode) {
		t.Helper()
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
			t.Fatal("expected the cycle hotkey to be handled")
		}
		st, err := statepkg.Get(home, "s1")
		if err != nil {
			t.Fatalf("state.Get: %v", err)
		}
		if st.Mode != want {
			t.Fatalf("mode = %q, want %q", st.Mode, want)
		}
		if len(session.appliedPresets) != 0 {
			t.Fatalf("presets applied under --yolo: %v", session.appliedPresets)
		}
	}

	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, fullAccessFooterLabel+" ") {
		t.Fatalf("full access footer under --yolo = %q, want %q with the key hint", got, fullAccessFooterLabel)
	}

	// Default → plan → default, and the footer follows the mode each time.
	step(statepkg.ModePlan)
	if st, _ := statepkg.Get(home, "s1"); st.PrePlanMode != statepkg.ModeAgent {
		t.Fatalf("pre_plan_mode = %q, want %q — entering plan mode by hotkey must keep the bookkeeping", st.PrePlanMode, statepkg.ModeAgent)
	}
	if got := footer(); !strings.HasPrefix(got, planModeFooterLabel+" ") {
		t.Fatalf("plan mode footer under --yolo = %q, want %q with the key hint", got, planModeFooterLabel)
	}
	step(statepkg.ModeAgent)
	if got := footer(); !strings.HasPrefix(got, fullAccessFooterLabel+" ") {
		t.Fatalf("full access footer after leaving plan mode = %q, want %q", got, fullAccessFooterLabel)
	}
	step(statepkg.ModePlan)
	step(statepkg.ModeAgent)

	// Plan mode reached another way (/plan) is left by the same key.
	if _, err := statepkg.Switch(home, "s1", statepkg.ModePlan); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, planModeFooterLabel+" ") {
		t.Fatalf("plan mode footer reached by /plan = %q, want %q", got, planModeFooterLabel)
	}
	step(statepkg.ModeAgent)
}

// The footer names full access wherever it is in force, and plan mode outranks
// it when both hold (plan 215 §3.6).
func TestFooterNamesFullAccessAndPlanModeOutranksIt(t *testing.T) {
	root := t.TempDir()
	session := &fakeSession{activePreset: safety.PresetFullAccess}
	state := &streamState{sessionID: "s1", session: session, home: root, workspaceRoot: root}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "openai/gpt-5"})
	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return renderer.composerFooterText(120)
	}

	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.Contains(got, fullAccessFooterLabel) {
		t.Fatalf("full access footer = %q", got)
	}
	if _, err := statepkg.Switch(root, "s1", statepkg.ModePlan); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.Contains(got, planModeFooterLabel) || strings.Contains(got, fullAccessFooterLabel) {
		t.Fatalf("plan mode must be the one segment shown: %q", got)
	}
}

func TestFormatWorkingCountersIncludesPlanProgress(t *testing.T) {
	got := formatWorkingCounters(Counters{
		PlanDone:     1,
		PlanTotal:    3,
		Agents:       2,
		Tools:        4,
		InputTokens:  1500,
		OutputTokens: 300,
	})
	if got != "☑1/3" {
		t.Fatalf("working counters = %q, want plan progress only (agents, tools and tokens are no longer reported)", got)
	}
	if got := formatWorkingCounters(Counters{InputTokens: 1500, OutputTokens: 300, Tools: 2}); got != "" {
		t.Fatalf("counters without a checklist must render nothing, got %q", got)
	}
}

// With a checklist active, the checklist is the only counter reported — the
// ☑N/M progress — and the headline keeps saying "Working".
func TestWorkingStatusFormatterKeepsWorkingHeadlineAndShowsChecklistCounters(t *testing.T) {
	counters := Counters{PlanDone: 1, PlanTotal: 3, InputTokens: 1500, OutputTokens: 300}
	formatter := workingStatusFormatter(func() Counters { return counters })
	got := formatter(20*time.Second, 2, "")
	if got != "- Working (20s • esc to interrupt) ☑1/3" {
		t.Fatalf("working line = %q, want literal headline with checklist progress only", got)
	}
}

func TestCancelableCompactKeepsNotificationsResponsiveAndCancelsHandler(t *testing.T) {
	notifyCh := make(chan any, 2)
	events := make(chan inputEvent, 1)
	processed := make(chan struct{})
	cancelObserved := make(chan struct{})
	session := &fakeSession{}
	session.streamSlashFn = func(ctx context.Context, sessionID, line string) (SlashOutcome, bool) {
		if sessionID != "s1" || line != "/compact" {
			t.Errorf("unexpected slash call session=%q line=%q", sessionID, line)
		}
		notifyCh <- ContextCompactingMsg{CompactionID: "compact-test"}
		<-ctx.Done()
		close(cancelObserved)
		return SlashOutcome{Handled: true}, true
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session}
	cmds := &commandController{session: session, renderer: renderer}

	type result struct {
		handled bool
	}
	done := make(chan result, 1)
	go func() {
		handled, _, _, _ := dispatchCancelableStreamSlashCommand(
			context.Background(), nil, events, notifyCh,
			func(msg any) {
				if _, ok := msg.(ContextCompactingMsg); ok {
					select {
					case <-processed:
					default:
						close(processed)
					}
				}
			},
			cmds, renderer, nil, state, "/compact", ComposerSubmission{},
		)
		done <- result{handled: handled}
	}()

	select {
	case <-processed:
		// The running notification was handled while ExecuteSurfaceSlash was
		// still blocked, proving the UI loop did not freeze behind /assembly.
	case <-time.After(time.Second):
		t.Fatal("compact notification was not processed while handler was running")
	}
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}

	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C did not cancel the compact handler context")
	}
	select {
	case got := <-done:
		if !got.handled {
			t.Fatal("cancelled compact slash should remain handled")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled compact slash did not return")
	}
}

func TestShutdownTerminalInputCancelsDisablesFlushesThenRestores(t *testing.T) {
	inputCtx, cancelInput := context.WithCancel(context.Background())
	recorder := &shutdownCallRecorder{}

	shutdownTerminalInput(recorder, recorder, cancelInput)

	if inputCtx.Err() != context.Canceled {
		t.Fatalf("input context error=%v want %v", inputCtx.Err(), context.Canceled)
	}
	want := []string{"disable", "flush", "restore"}
	if len(recorder.calls) != len(want) {
		t.Fatalf("shutdown calls=%v want %v", recorder.calls, want)
	}
	for i := range want {
		if recorder.calls[i] != want[i] {
			t.Fatalf("shutdown calls=%v want %v", recorder.calls, want)
		}
	}
	for _, seq := range []string{disableMouseSeq, disableFocusReportingSeq, disableBracketedPasteSeq, resetComposerCursorColorSeq} {
		if !strings.Contains(recorder.writes, seq) {
			t.Fatalf("terminal shutdown output missing %q: %q", seq, recorder.writes)
		}
	}
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

func runTurn(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, line string, displayText string, rawInput string, attachments []InputAttachment, goalObjective string, clipboard ClipboardImageReader, cmds *commandController, turnWorkedStatus *string) (runTurnDisposition, error) {
	return runTurnWithSkill(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, line, displayText, rawInput, attachments, goalObjective, "", "", nil, clipboard, cmds, turnWorkedStatus, true)
}

func (s *streamState) beginResumableInputPause(resume func()) {
	if s == nil {
		if resume != nil {
			resume()
		}
		return
	}
	s.resumeInputReadIfNeeded()
	s.resumeRawRead = resume
}

// The /resume picker must page through the session store instead of loading
// the whole history: this file pins the page size, the LIMIT/OFFSET ladder the
// picker walks as the cursor reaches the bottom, and the mapping from the
// selected row back to its session ID across page boundaries.

type sessionPageQuery struct {
	query  string
	limit  int
	offset int
}

// pagedSessionFake extends fakeSession with the query-backed lister the resume
// picker looks for, recording every (query, limit, offset) it receives.
type pagedSessionFake struct {
	*fakeSession
	all         []SessionSummary
	queries     []sessionPageQuery
	listErr     error
	failOnQuery string
}

func (f *pagedSessionFake) ListResumeSessionsPage(_ context.Context, query, excludeID string, limit, offset int) ([]SessionSummary, error) {
	f.queries = append(f.queries, sessionPageQuery{query: query, limit: limit, offset: offset})
	if f.failOnQuery != "" && query == f.failOnQuery {
		return nil, errors.New("session db unavailable")
	}
	if f.listErr != nil {
		return nil, f.listErr
	}
	var matches []SessionSummary
	for _, item := range f.all {
		if item.ID == excludeID {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(item.Title), strings.ToLower(query)) {
			continue
		}
		matches = append(matches, item)
	}
	if offset >= len(matches) {
		return nil, nil
	}
	end := min(offset+limit, len(matches))
	return append([]SessionSummary(nil), matches[offset:end]...), nil
}

// TestPromptRecentSessionPagesThroughHistory drives the real interactive
// picker with down-arrow keystrokes: holding the down arrow walks to the very
// last session of a
// 45-session history, loading pages of 20 on demand, and Enter returns that
// session's ID. The full history must never be requested at once.
func TestPromptRecentSessionPagesThroughHistory(t *testing.T) {
	const total = 45
	fake := &pagedSessionFake{fakeSession: &fakeSession{}}
	for i := 0; i < total; i++ {
		// Newest first: index 0 is the most recent session.
		fake.all = append(fake.all, SessionSummary{
			ID:        fmt.Sprintf("s-%d", i),
			Title:     fmt.Sprintf("session %02d", i),
			UpdatedAt: int64(1_000_000 - i),
		})
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	sel := newRawSelector(r, nil)

	// 45 down-arrow presses walk the cursor onto the last row (each page boundary
	// costs one extra press to fetch the next page), then Enter confirms.
	keys := make([]byte, 0, total*3+1)
	for i := 0; i < total; i++ {
		keys = append(keys, '\x1b', '[', 'B')
	}
	keys = append(keys, '\r')
	go func() {
		if _, err := w.Write(keys); err != nil {
			t.Errorf("feed keys: %v", err)
		}
	}()

	got, _, err := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "s-44" {
		t.Fatalf("selected %q, want the last session s-44", got)
	}

	wantQueries := []sessionPageQuery{
		{limit: resumeSessionPageSize + 1, offset: 0},
		{limit: resumeSessionPageSize + 1, offset: 20},
		{limit: resumeSessionPageSize + 1, offset: 40}, // short page marks the end without a further fetch
	}
	if len(fake.queries) != len(wantQueries) {
		t.Fatalf("store saw %d queries %+v, want %d", len(fake.queries), fake.queries, len(wantQueries))
	}
	for i, want := range wantQueries {
		if fake.queries[i] != want {
			t.Fatalf("query %d = %+v, want %+v", i, fake.queries[i], want)
		}
	}
}

// TestPromptRecentSessionFallbackSinglePage pins the non-paginated fallback:
// a session surface without the paginated lister still gets the first page of
// 20 through the plain selector contract.
func TestPromptRecentSessionFallbackSinglePage(t *testing.T) {
	fake := &fakeSession{}
	for i := 0; i < 30; i++ {
		fake.recent = append(fake.recent, SessionSummary{
			ID:        fmt.Sprintf("s-%d", i),
			Title:     fmt.Sprintf("session %02d", i),
			UpdatedAt: int64(1_000_000 - i),
		})
	}
	sel := &stubSelector{selectRichIdx: 19, selectRichOK: true}

	got, _, err := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "s-19" {
		t.Fatalf("selected %q, want s-19", got)
	}
	if len(sel.selectRichItems) != resumeSessionPageSize {
		t.Fatalf("fallback picker got %d items, want one page of %d", len(sel.selectRichItems), resumeSessionPageSize)
	}
}

// A filter term that only matches a session past the first 20-row page must
// still find that session: the filter searches the store, not just the pages
// already loaded into the picker.
func TestPromptRecentSessionFilterFindsUnloadedSession(t *testing.T) {
	fake := &pagedSessionFake{fakeSession: &fakeSession{}}
	for i := 0; i < 45; i++ {
		title := fmt.Sprintf("ordinary topic %02d", i)
		if i == 40 {
			title = "zebra-needle architecture review"
		}
		fake.all = append(fake.all, SessionSummary{
			ID:        fmt.Sprintf("s-%d", i),
			Title:     title,
			UpdatedAt: int64(1_000_000 - i),
		})
	}
	sel := pickerKeys(t, "zebra-needle"+keyEnter)
	got, listed, err := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "")
	if err != nil || !listed || got != "s-40" {
		t.Fatalf("filtered resume picked %q (listed=%v, err=%v), want s-40 from an unloaded page", got, listed, err)
	}
	// Every store query after typing carried a filter term; the full history was
	// never pulled down to be filtered in the panel.
	sawFilter := false
	for _, q := range fake.queries {
		if q.query == "zebra-needle" {
			sawFilter = true
		}
		if q.limit > resumeSessionPageSize+1 {
			t.Fatalf("picker requested an unbounded page: %+v", q)
		}
	}
	if !sawFilter {
		t.Fatalf("store never received the filter text as a backend query: %+v", fake.queries)
	}
}

// Filtering to more matches than one page pages within that query only, keeps
// the cursor on the right row across the fetch, and excludes current on SQL.
func TestPromptRecentSessionFilterPagesMatchingResults(t *testing.T) {
	fake := &pagedSessionFake{fakeSession: &fakeSession{}}
	for i := 0; i < 30; i++ {
		title := "other topic"
		if i >= 3 {
			title = "needle subject"
		}
		fake.all = append(fake.all, SessionSummary{
			ID:        fmt.Sprintf("s-%d", i),
			Title:     title,
			UpdatedAt: int64(1_000_000 - i),
		})
	}
	// 27 sessions match "needle subject" (s-3..s-29). Typing the query loads
	// s-3..s-22 (20 rows). ↓ exits the filter to row 0, 19 more ↓ reach row 19,
	// the next ↓ fetches offset 20 of the same query and lands on s-23, then
	// Enter picks s-23's ID rather than an index into the unfiltered history.
	keys := "needle subject" + keyDown + strings.Repeat(keyDown, 20) + keyEnter
	sel := pickerKeys(t, keys)
	got, listed, err := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "s-3")
	if err != nil || !listed || got != "s-24" {
		t.Fatalf("paged filtered resume picked %q (listed=%v, err=%v), want s-24 (s-3 excluded on SQL)", got, listed, err)
	}
	var last sessionPageQuery
	for _, q := range fake.queries {
		if q.query == "needle subject" {
			last = q
		}
	}
	if last.query != "needle subject" || last.offset != resumeSessionPageSize {
		t.Fatalf("last filtered query = %+v, want query 'needle subject' at offset %d", last, resumeSessionPageSize)
	}
}

// A store failure on open or while typing reports the error through the
// command's renderer instead of claiming there is no other conversation.
func TestResumeStoreErrorsAreReportedNotSwallowed(t *testing.T) {
	for _, tc := range []struct {
		name string
		fake *pagedSessionFake
		keys string
	}{
		{"on open", &pagedSessionFake{listErr: errors.New("session db unavailable")}, keyEnter},
		{"while filtering", &pagedSessionFake{
			listErr:     errors.New("session db unavailable"),
			failOnQuery: "q",
		}, "q" + keyEnter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := tc.fake
			fake.fakeSession = &fakeSession{}
			if fake.failOnQuery != "" {
				fake.listErr = nil
				fake.all = []SessionSummary{{ID: "other", Title: "ordinary", UpdatedAt: 5}}
			}
			// Keep the initial open working when only filtering fails.
			sel := pickerKeys(t, tc.keys)
			var buf strings.Builder
			renderer := NewRenderer(&buf, &buf)
			ctrl := newCommandController(fake, renderer, sel, func(context.Context) (string, error) { return "", nil }, "")
			sid, ok := ctrl.handleResume(context.Background(), "current")
			if ok || sid != "" {
				t.Fatalf("handleResume on store error = (%q, %v), want empty", sid, ok)
			}
			var frameText []string
			for _, block := range renderer.vm.blocks {
				frameText = append(frameText, block.frame.Title, block.frame.Content)
			}
			joined := strings.Join(frameText, "\n")
			if !strings.Contains(joined, "session db unavailable") {
				t.Fatalf("store error not surfaced to the user; frames = %q, queries = %+v", joined, fake.queries)
			}
			if strings.Contains(joined, "There is no other conversation") {
				t.Fatalf("store error was misreported as an empty conversation list: %q", joined)
			}
		})
	}
}

func TestForegroundWithdrawalArbitration(t *testing.T) {
	for _, responseFirst := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		turn := &foregroundTurn{cancel: cancel}
		if responseFirst {
			turn.acknowledgeResponse()
		}
		if got := turn.withdraw(); got == responseFirst {
			t.Fatalf("responseFirst=%v, withdrawal=%v", responseFirst, got)
		}
		if responseFirst {
			if ctx.Err() != nil {
				t.Fatal("response winner was cancelled by withdrawal")
			}
		} else {
			if ctx.Err() != context.Canceled || turn.acknowledgeResponse() || !turn.withdraw() {
				t.Fatal("withdrawal must cancel, reject output, and be idempotent")
			}
		}
		cancel()
	}
	finished := &foregroundTurn{}
	finished.finish()
	if finished.withdraw() {
		t.Fatal("withdrew a completed dispatch")
	}
}

func TestForegroundWithdrawalRace(t *testing.T) {
	for range 200 {
		turn := &foregroundTurn{}
		start := make(chan struct{})
		var response, withdrawal bool
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; response = turn.acknowledgeResponse() }()
		go func() { defer wg.Done(); <-start; withdrawal = turn.withdraw() }()
		close(start)
		wg.Wait()
		if response == withdrawal {
			t.Fatalf("exactly one must win: response=%v withdrawal=%v", response, withdrawal)
		}
	}
}

// composerProbeSelector records what the composer looked like at the instant a
// modal handler opened. That instant is the whole point: a submitted slash
// command must already be out of the composer by then, and its popup gone,
// because the handler can own the screen for as long as it likes.
type composerProbeSelector struct {
	renderer    *Renderer
	opened      bool
	composer    string
	overlayRows int
}

func (s *composerProbeSelector) capture() {
	s.opened = true
	s.renderer.mu.Lock()
	s.composer = s.renderer.composerState.Text
	s.overlayRows = len(s.renderer.composerState.OverlayRows)
	s.renderer.mu.Unlock()
}

func (s *composerProbeSelector) Select(string, []string, string) (string, bool, error) {
	s.capture()
	return "", false, nil
}

func (s *composerProbeSelector) MultiSelect(string, []string, []string) ([]string, bool, error) {
	s.capture()
	return nil, false, nil
}

func (s *composerProbeSelector) Input(string, string) (string, bool, error) {
	s.capture()
	return "", false, nil
}

func (s *composerProbeSelector) Confirm(string, bool) (bool, bool, error) {
	s.capture()
	return false, false, nil
}

func (s *composerProbeSelector) SelectRich(string, []SelectItem, int) (int, bool, error) {
	s.capture()
	return -1, false, nil
}

func (s *composerProbeSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *composerProbeSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

func composerProbeState() *streamState {
	state := &streamState{sessionID: "s1"}
	state.composer.DraftText = "/perm"
	state.composer.Text = "/perm"
	state.composer.Cursor = len("/perm")
	state.composer.SlashOverlay = &SlashOverlay{
		Active:      true,
		FilterText:  "perm",
		SelectedIdx: 0,
		Visible:     []turn.Command{{Name: "permissions", Description: "permission presets"}},
	}
	return state
}

// The submitted command has left the composer the moment the loop takes it, so
// a handler that opens a picker — or starts a job — must never be presented
// behind a composer still showing the text that launched it.
func TestActiveRunSlashClearsComposerBeforeHandlerOpens(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	probe := &composerProbeSelector{renderer: renderer}
	cmds := newCommandController(session, renderer, probe, nil, "")
	state := composerProbeState()

	handleActiveRunInput(context.Background(), session, renderer, NewTracker(), state, nil,
		inputEvent{kind: inputEventLine, line: "/permissions"}, cmds)

	require.True(t, probe.opened, "the permissions picker never opened")
	require.Empty(t, probe.composer, "the submitted command was still on screen when the picker opened")
	require.Zero(t, probe.overlayRows, "the slash popup outlived the submission that closed it")
	require.Empty(t, state.composer.DraftText)
}

// Installing is a background job: the picker flow returns as soon as the
// answers are in, and the fetch reports itself through notifications instead
// of holding the event loop.
func TestSkillsInstallReturnsWithoutWaitingForTheFetch(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{
			{label: "Add a skill", ok: true},
			{idx: 2, ok: true}, // From a GitHub repo or URL
			{idx: 0, ok: true}, // global
		},
		inputs: []selectorInput{{value: "openai/skills", ok: true}},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")

	done := make(chan struct{})
	go func() {
		defer close(done)
		ctrl.handleSkills(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the skills flow blocked on the install instead of backgrounding it")
	}
	require.Equal(t, "openai/skills:global", session.installedSkill)
}

// Escape during an MCP startup skips the optional servers and keeps the
// submission, instead of withdrawing it.
//
// This is the precedence the barrier needs and the reason it takes the branch
// before withdraw(): the ready barrier is waited on in exactly the window a
// submission has been committed and the model has produced nothing yet, which
// is the window withdraw() claims. Without this branch, "press Escape to stop
// waiting on the server you can do without" would instead take the user's
// message back out of the run.
func TestEscapeDuringMCPStartupSkipsOptionalServersAndKeepsTheSubmission(t *testing.T) {
	session := &fakeSession{mcpSkipResult: true}
	renderer := NewRenderer(nil, nil)
	foreground := &foregroundTurn{submission: mustComposerSubmission("deploy the release")}
	state := &streamState{sessionID: "s1", activeForeground: foreground}

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)

	if session.mcpSkipCalls != 1 {
		t.Fatalf("Escape consulted the MCP skipper %d times, want once", session.mcpSkipCalls)
	}
	if foreground.isWithdrawn() {
		t.Fatal("Escape withdrew the submission instead of skipping the servers")
	}
	if state.composer.DraftText != "" {
		t.Fatalf("the submission was pulled back into the composer: %q", state.composer.DraftText)
	}
	if session.cancelCalls != 0 {
		t.Fatalf("Escape cancelled the run %d times; skipping servers is not cancelling", session.cancelCalls)
	}
	if state.activeRunCtrlCArmed || state.activeRunCtrlCExitArmed {
		t.Fatal("Escape must still reset the Ctrl+C escalation sequence")
	}
}

// Escape with only required servers left falls back to the existing withdraw
// behaviour: a required server cannot be skipped, and the user must be able to
// take their message back rather than be told something was skipped that was
// not.
func TestEscapeWithOnlyRequiredServersLeftWithdrawsTheSubmission(t *testing.T) {
	session := &fakeSession{mcpSkipResult: false}
	renderer := NewRenderer(nil, nil)
	foreground := &foregroundTurn{submission: mustComposerSubmission("deploy the release")}
	state := &streamState{sessionID: "s1", activeForeground: foreground}

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)

	if session.mcpSkipCalls != 1 {
		t.Fatalf("Escape consulted the MCP skipper %d times, want once", session.mcpSkipCalls)
	}
	if !foreground.isWithdrawn() {
		t.Fatal("Escape must fall back to withdrawing the submission")
	}
	if state.composer.DraftText != "deploy the release" {
		t.Fatalf("withdrawn submission was not restored: %q", state.composer.DraftText)
	}
	// The fake reports an active run only when told to, so the withdraw path
	// must ask for the cancellation rather than assume it landed.
	if session.cancelCalls != 1 {
		t.Fatalf("the withdrawn turn's run was cancelled %d times, want once", session.cancelCalls)
	}
}

// Escape keeps its existing precedences: the roster and a subagent view are
// still backed out of first, and neither of them consults the MCP skipper.
func TestEscapePrecedencesStayAheadOfTheMCPStartupSkip(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.NoteSubagentSpawned("sub-1", "explore", ComposerFooter{})

	// A focused roster swallows Escape.
	session := &fakeSession{mcpSkipResult: true}
	state := &streamState{sessionID: "s1", agentRosterFocused: true, activeForeground: &foregroundTurn{submission: mustComposerSubmission("keep me")}}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if state.agentRosterFocused {
		t.Fatal("Escape must unfocus the roster first")
	}
	if session.mcpSkipCalls != 0 {
		t.Fatalf("a focused roster must not reach the MCP skip (%d calls)", session.mcpSkipCalls)
	}

	// An open subagent view is closed next. The view only exists in viewport
	// mode, which is where a subagent's own alt-screen transcript lives.
	renderer.viewportMode = true
	renderer.SetActiveView("sub-1")
	if renderer.ActiveView() != "sub-1" {
		t.Fatal("the subagent view was not opened")
	}
	session = &fakeSession{mcpSkipResult: true}
	state = &streamState{sessionID: "s1", activeForeground: &foregroundTurn{submission: mustComposerSubmission("keep me")}}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if renderer.ActiveView() != "" {
		t.Fatal("Escape must leave the subagent view first")
	}
	if session.mcpSkipCalls != 0 {
		t.Fatalf("an open subagent view must not reach the MCP skip (%d calls)", session.mcpSkipCalls)
	}
}

// TestEscapeAtIdleSkipsTheOptionalServersToo pins the other half of the skip.
//
// The startup line is on screen from the moment the servers begin connecting —
// before anything has been submitted — and it offers "esc to skip" there. An
// Escape that only reached the skipper once a turn was in flight would make
// that offer false for exactly the window it is most likely to be read in: the
// one where the user is still deciding what to type.
func TestEscapeAtIdleSkipsTheOptionalServersToo(t *testing.T) {
	session := &fakeSession{mcpSkipResult: true}
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1"}

	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyEscapeInterrupt) {
		t.Fatal("idle Escape must be handled")
	}
	if session.mcpSkipCalls != 1 {
		t.Fatalf("idle Escape consulted the MCP skipper %d times, want once", session.mcpSkipCalls)
	}

	// A subagent view is still backed out of first: Escape means "leave what I
	// am looking at" before it means anything about the servers.
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("sub-1", "explore", ComposerFooter{})
	renderer.SetActiveView("sub-1")
	session = &fakeSession{mcpSkipResult: true}
	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyEscapeInterrupt) {
		t.Fatal("idle Escape must be handled")
	}
	if renderer.ActiveView() != "" {
		t.Fatal("idle Escape must leave the subagent view first")
	}
	if session.mcpSkipCalls != 0 {
		t.Fatalf("an open subagent view must not reach the MCP skip (%d calls)", session.mcpSkipCalls)
	}
}

// TestMCPStatusLineKeepsItsOwnClock pins that the startup line reports the time
// the generation has actually been running.
//
// The snapshot only changes when a server does, so a line rendered once per
// status message freezes its elapsed time at whatever it read when the last
// server moved — a startup that takes thirty seconds spends them all saying
// "0s". The line is installed as a timed source instead, and the formatter is
// what the renderer evaluates on every paint.
func TestMCPStatusLineKeepsItsOwnClock(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	line := &mcpStatusLine{}
	started := time.Now().Add(-90 * time.Second)
	line.apply(renderer, MCPStatusMsg{
		Snapshot: runpkg.MCPSnapshot{Servers: []mcppkg.ServerRecord{{Name: "docs", ConnStatus: mcppkg.ConnStatusConnecting}}},
		Progress: runpkg.MCPStartupProgress{Total: 1, InFlight: 1, OptionalInFlight: 1, StartedAt: started},
	})
	// The line is installed by the timed source's own goroutine, which is what
	// gives it a clock at all.
	require.Eventually(t, func() bool {
		return renderer.TransientStatusSourceLive(transientSourceMCP)
	}, 2*time.Second, 5*time.Millisecond, "a startup in flight must own the MCP status line")
	text := line.render(0, 0, "")
	if !strings.Contains(text, "mcp 0/1") || !strings.Contains(text, "docs") {
		t.Fatalf("status line = %q, want the generation's servers", text)
	}
	if !strings.Contains(text, "1m 30s") {
		t.Fatalf("status line = %q, want the generation's own elapsed time", text)
	}
	if !strings.Contains(text, "esc to skip") {
		t.Fatalf("status line = %q, want the skip offer while an optional server is in flight", text)
	}

	// The settled generation ends the line rather than leaving it on screen.
	line.apply(renderer, MCPStatusMsg{
		Snapshot: runpkg.MCPSnapshot{Servers: []mcppkg.ServerRecord{{Name: "docs", ConnStatus: mcppkg.ConnStatusConnected}}},
		Progress: runpkg.MCPStartupProgress{Total: 1, Connected: 1, StartedAt: started},
	})
	if renderer.TransientStatusSourceLive(transientSourceMCP) {
		t.Fatal("the MCP status line outlived the startup it describes")
	}
}

// --- interactive panel tests (/status, /mcp) ---

func testCtx() context.Context { return context.Background() }

// goldenStatusPanel builds the same /status report the real session assembles
// (via the shared turn builder) and renders the panel at a width.
func goldenStatusPanel(t *testing.T, width, tab int) []string {
	t.Helper()
	rep := turn.BuildStatusReport(testCtx(), turn.StatusSource{
		Version:     "v0.0.1",
		SessionName: "panel golden",
		SessionID:   "d8f83e8d-c9ff-466d-9d60-3412e0d2d282",
		Directory:   "/Users/doudou/workspace/unionj-cloud/forebrain-harness/a/very/long/path/that/has/no/spaces/to/break/at/all/anywhere/deep/deeper",
		AgentID:     "main",
		StateRoot:   t.TempDir(),
		Provider:    "deepseek",
		Model:       "deepseek-chat",
		Endpoint:    "https://api.deepseek.com",
		Permissions: turn.StatusPermissions{Preset: "Workspace", Matched: true, Rules: 3},
		Sandbox:     "workspace-write seatbelt",
		MCP: turn.MCPInventorySource{
			Servers: []appcfg.MCPServerConfig{{Name: "a"}, {Name: "b"}},
			Runtime: &turn.MCPRuntimeView{Servers: []mcppkg.ServerRecord{
				{Name: "a", ConnStatus: mcppkg.ConnStatusConnected},
				{Name: "b", ConnStatus: mcppkg.ConnStatusError, Error: "boom"},
			}},
		},
		Instructions: []assembly.RuleSource{
			{Name: "AGENTS.md", Loaded: true},
			{Name: "FOREBRAIN.md", Loaded: true},
		},
		ContextUsage: func() (int, statepkg.TokenBudgetOptions) { return 48_000, statepkg.TokenBudgetOptions{} },
	})
	panel := &uiPanel{kind: "status", tab: tab, status: &rep}
	lines, focus := panelTestLines(panel, width, "⠋")
	if focus != -1 {
		t.Fatalf("status panel focus = %d, want none", focus)
	}
	return lines
}

// TestMCPInventorySourceKeepsTerminalConfigAndLogsDir pins the two facts the
// terminal's /mcp and /status inventory owns rather than shares: the config
// the session is running on names the global MCP source, and the logs
// directory is the terminal home's logs folder.
func TestMCPInventorySourceKeepsTerminalConfigAndLogsDir(t *testing.T) {
	home := t.TempDir()
	servers := []appcfg.MCPServerConfig{{
		Name:      "docs",
		Transport: "stdio",
		Command:   "uvx",
		Args:      []string{"mcp-docs"},
	}}
	cfg := appcfg.Root{
		SourceFiles: []string{filepath.Join(home, "forebrain.yaml")},
		Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{
				MCPServers: []appcfg.MCPServerConfig{{
					Name:      "github",
					Transport: "streamable_http",
					URL:       "https://example.com/mcp",
				}},
			},
		},
	}
	s := sessionEnv{
		Home:   home,
		Config: cfg,
		Runner: &runpkg.Runner{Deps: (&runpkg.Deps{Home: home, MCPServers: servers}).WithConfig(&cfg)},
	}.session()

	src := s.mcpInventorySource()
	require.Equal(t, cfg.SourceFiles[0], src.GlobalSource)
	require.Equal(t, servers, src.Servers)
	require.Equal(t, filepath.Join(s.home(), homepkg.LogsDir), src.LogsDir)

	// A session whose runner carries no config of its own still falls back to
	// the environment's live configuration.
	fallbackCfg := appcfg.Root{SourceFiles: []string{filepath.Join(home, "fallback.yaml")}}
	fallback := &ChatSession{Env: &process.Environment{
		Root:   home,
		Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, MCPServers: servers}},
		Deps:   (&runpkg.Deps{Home: home}).WithConfig(&fallbackCfg),
	}}
	fallbackSrc := fallback.mcpInventorySource()
	require.Equal(t, fallbackCfg.SourceFiles[0], fallbackSrc.GlobalSource)
	require.Equal(t, filepath.Join(fallback.home(), homepkg.LogsDir), fallbackSrc.LogsDir)
}

// panelTestLines lays the panel out whole at width and returns its rows and
// the row the > marks (-1 when the page has no selection).
func panelTestLines(panel *uiPanel, width int, spinner string) ([]string, int) {
	lines := buildUIPanel(panel, spinner, width+viewportRightPadding).layout(width, 0, 0, false).lines
	focus := -1
	for i, line := range lines {
		if strings.HasPrefix(stripANSI(line), selectorCursorGlyph+" ") {
			focus = i
			break
		}
	}
	return lines, focus
}

// assertRowsFit pins the one-physical-row invariant: every panel row fits the
// width it was built for, however long the value or unbroken the token.
func assertRowsFit(t *testing.T, lines []string, width int) {
	t.Helper()
	for i, line := range lines {
		if w := displayLineWidth(line); w > width {
			t.Fatalf("row %d is %d cells wide at width %d: %q", i, w, width, stripANSI(line))
		}
	}
}

// TestStatusPanelGoldenWidths pins the panel's layout at three widths: the
// tabs, fact labels and values never disappear, a long value wraps in its own
// column — never truncated, never past the edge — and the MCP row carries the
// same counts /mcp would.
func TestStatusPanelGoldenWidths(t *testing.T) {
	for _, width := range []int{120, 80, 50} {
		lines := goldenStatusPanel(t, width, 0)
		assertRowsFit(t, lines, width)
		joined := stripANSI(strings.Join(lines, "\n"))
		// A value longer than its column folds inside it: read the rows back
		// with the folds and the alignment padding removed.
		unfolded := strings.Join(strings.Fields(joined), "")
		for _, want := range []string{"Status", "Usage", "Version:", "SessionID:", "d8f83e8d-c9ff-466d-9d60-3412e0d2d282", "Model:", "Permissions:", "1connected,1failed/mcp", "deep/deeper"} {
			if !strings.Contains(unfolded, want) {
				t.Fatalf("width %d: panel missing %q:\n%s", width, want, joined)
			}
		}
		if strings.Contains(joined, "…") {
			t.Fatalf("width %d: a value was truncated:\n%s", width, joined)
		}
	}
}

// TestStatusPanelUsageTab pins the Usage tab: the footer's number format, the
// session input as everything sent, the hit rate, omit-empty.
func TestStatusPanelUsageTab(t *testing.T) {
	rep := &turn.StatusReport{
		SessionID: "s1",
		Context:   turn.StatusContext{PercentLeft: 62, UsedTokens: 48_000, WindowTokens: 128_000, AutoCompactAt: 102_400},
		Session:   turn.StatusUsageTotals{InputTokens: 1_901_000, OutputTokens: 42_000, CacheRead: 1_790_000, CacheWritten: 60_000, Uncached: 51_000, Requests: 38, CacheHitPercent: 94},
		LastTurn:  turn.StatusLastTurn{InputTokens: 48_000, OutputTokens: 1_200, CacheHitPercent: 91},
		Work:      turn.StatusWork{PlanSet: true, Done: 3, Total: 7},
	}
	panel := &uiPanel{kind: "status", tab: 1, status: rep}
	lines, _ := panelTestLines(panel, 120, "⠋")
	joined := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{
		"62% left 48k of 128k",
		"Auto-compact at: 102k",
		"Session: 1.9M input 42k output 38 requests",
		"Cache hit rate: 94% 1.79M read 60k written 51k uncached",
		"Last turn: 48k input 1.2k output 91% cached",
		"Work: plan set 3 of 7 todos done",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("usage tab missing %q:\n%s", want, joined)
		}
	}

	empty := &uiPanel{kind: "status", tab: 1, status: &turn.StatusReport{SessionID: "s1"}}
	lines, _ = panelTestLines(empty, 80, "⠋")
	if joined := stripANSI(strings.Join(lines, "\n")); !strings.Contains(joined, "No usage recorded yet") {
		t.Fatalf("empty usage tab:\n%s", joined)
	}
}

func panelInventory(t *testing.T) *turn.MCPInventory {
	t.Helper()
	inv := turn.BuildMCPInventory(turn.MCPInventorySource{
		Servers: []appcfg.MCPServerConfig{
			{Name: "codegraph", Transport: "stdio", Command: "codegraph", Args: []string{"serve", "--mcp"}, Env: map[string]string{"CODEGRAPH_DB": "secret"}},
			{Name: "broken", Transport: "stdio", Command: "broken"},
			{Name: "must", Transport: "stdio", Command: "must", Required: true},
		},
		Disabled: []appcfg.MCPServerConfig{{Name: "paused", Transport: "stdio", Command: "paused"}},
		DisabledNext: func(srv appcfg.MCPServerConfig) bool {
			return srv.Name == "paused"
		},
		Runtime: &turn.MCPRuntimeView{Servers: []mcppkg.ServerRecord{
			{Name: "codegraph", ConnStatus: mcppkg.ConnStatusConnected},
			{Name: "broken", ConnStatus: mcppkg.ConnStatusError, Error: "exec: \"broken\": executable file not found in $PATH"},
			{Name: "must", ConnStatus: mcppkg.ConnStatusConnecting},
		}},
		Tools:        mcpToolsForPanel("codegraph"),
		GlobalSource: "/home/tester/.forebrain/forebrain.yaml",
		LogsDir:      "/home/tester/.forebrain/logs",
	})
	return &inv
}

// TestMCPPanelGoldenWidths pins the /mcp list at three widths: the scope
// group with its file, every state worded once, a server kept out of the
// session shown as disabled, the notes, and the selected row as the focus.
func TestMCPPanelGoldenWidths(t *testing.T) {
	panel := &uiPanel{kind: "mcp", page: "list", inv: panelInventory(t), cursor: 1}
	for _, width := range []int{120, 80, 50} {
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := stripANSI(strings.Join(lines, "\n"))
		for _, want := range []string{"Manage MCP servers", "4 servers", "Global MCPs (/home/tester/.forebrain/forebrain.yaml)", "codegraph ✓ connected 1 tool", "broken ✗ failed", "⠋ connecting…", "paused ○ disabled", "Logs: /home/tester/.forebrain/logs"} {
			if !strings.Contains(strings.Join(strings.Fields(joined), " "), want) {
				t.Fatalf("width %d: mcp panel missing %q:\n%s", width, want, joined)
			}
		}
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "> broken") {
			t.Fatalf("width %d: focus row %d is not the selected server:\n%s", width, focus, joined)
		}
	}
}

// TestMCPPanelDetailToolAndActions pins the drill-down: the detail facts
// (env values hidden, a failure's own text), actions per state — a required
// server offers no Disable, a kept-out server offers Enable — the tool's
// parameter table without schema JSON, and Esc returning to the row it opened.
func TestMCPPanelDetailToolAndActions(t *testing.T) {
	session := &fakePanelSession{}
	panel := &uiPanel{kind: "mcp", page: "list", inv: panelInventory(t), session: session,
		notice: map[string]string{}, auth: map[string]*panelAuthFlow{}, resources: map[string]*panelResources{}}

	panelAccept(panel) // codegraph
	if panel.page != "detail" || panel.server != "codegraph" {
		t.Fatalf("accept on list = %q/%q", panel.page, panel.server)
	}
	lines, _ := panelTestLines(panel, 80, "⠋")
	detail := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"codegraph MCP server", "codegraph serve --mcp", "CODEGRAPH_DB (values hidden)", "View tools", "Disable (takes effect in a new session)"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "secret") {
		t.Fatalf("an env value leaked:\n%s", detail)
	}

	panelAccept(panel) // View tools
	panelAccept(panel) // search
	if panel.page != "tool" || panel.tool != "search" {
		t.Fatalf("drill to tool = %q/%q", panel.page, panel.tool)
	}
	lines, _ = panelTestLines(panel, 60, "⠋")
	assertRowsFit(t, lines, 60)
	tool := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"Parameters", "query", "string", "required", "what to look for", "depth", "one of 1 | 2"} {
		if !strings.Contains(tool, want) {
			t.Fatalf("tool page missing %q:\n%s", want, tool)
		}
	}
	if strings.Contains(tool, "{") {
		t.Fatalf("tool page must never show schema JSON:\n%s", tool)
	}
	if !panel.back() || panel.page != "tools" {
		t.Fatalf("back from tool = %q", panel.page)
	}
	if !panel.back() || panel.page != "detail" {
		t.Fatalf("back from tools = %q", panel.page)
	}
	if !panel.back() || panel.page != "list" || panel.cursor != 0 {
		t.Fatalf("back from detail = %q cursor %d", panel.page, panel.cursor)
	}
	if panel.back() {
		t.Fatal("back at the list must close the panel")
	}

	panel.page, panel.server, panel.cursor = "detail", "must", 0
	lines, _ = panelTestLines(panel, 80, "⠋")
	if detail := stripANSI(strings.Join(lines, "\n")); strings.Contains(detail, "Disable") || !strings.Contains(detail, "required by config") {
		t.Fatalf("required server detail:\n%s", detail)
	}

	panel.server = "paused"
	rows := panelSelectableRows(panel)
	if len(rows) != 1 || rows[0].action != panelEnable {
		t.Fatalf("kept-out server rows = %+v, want Enable", rows)
	}
	panelAccept(panel)
	if len(session.toggles) != 1 || session.toggles[0] != "enable paused" {
		t.Fatalf("toggles = %v", session.toggles)
	}
	if panel.notice["paused"] != "paused: enabled from next session" {
		t.Fatalf("notice = %q", panel.notice["paused"])
	}
}

// TestPanelKeysNeverReachTheComposer pins the panel as the key target: arrows
// move among selectable rows only, text events do nothing, Ctrl+C closes, and
// a page with no selection scrolls instead.
func TestPanelKeysNeverReachTheComposer(t *testing.T) {
	state := &streamState{panel: &uiPanel{kind: "mcp", page: "list", inv: panelInventory(t), session: &fakePanelSession{}}}
	hot := func(k inputHotkey) bool {
		return handleUIPanelKey(nil, state, inputEvent{kind: inputEventHotkey, hotkey: k})
	}
	if !hot(hotkeyOverlayDown) || !hot(hotkeyPanelPageDown) || state.panel.cursor != 3 {
		t.Fatalf("cursor = %d, want clamped to the last server", state.panel.cursor)
	}
	if !handleUIPanelKey(nil, state, inputEvent{kind: inputEventDraft, draft: "abc"}) || state.composer.Text != "" {
		t.Fatal("a text event must be swallowed")
	}
	if hot(hotkeyInterrupt) {
		t.Fatal("ctrl+c must close the panel")
	}
}

// TestPanelYieldsToApprovalBeforeItPaints pins the handoff order: the approval
// sink asks the loop to close the panel and waits until it is down, because
// closing the panel clears the overlay area the approval is about to use.
func TestPanelYieldsToApprovalBeforeItPaints(t *testing.T) {
	var loopSeen []any
	sink := &ApprovalSink{rawSel: &rawSelector{}}
	sink.notify = func(msg any) {
		loopSeen = append(loopSeen, msg)
		if closeMsg, ok := msg.(PanelCloseMsg); ok {
			setUIPanelActive(false)
			close(closeMsg.Done)
		}
	}
	setUIPanelActive(true)
	t.Cleanup(func() { setUIPanelActive(false) })
	// The request itself is malformed (no form payload); the handoff happens
	// before the overlay is built, and the handoff is what is observed.
	_, _ = sink.PromptToolApproval(context.Background(), turn.ToolApprovalRequest{ActionKind: "user_interaction"})
	if len(loopSeen) != 1 {
		t.Fatalf("loop saw %v, want one PanelCloseMsg", loopSeen)
	}
	state := &streamState{panel: &uiPanel{kind: "status", status: &turn.StatusReport{}}}
	setUIPanelActive(true)
	closeUIPanel(nil, state)
	if state.panel != nil || uiPanelActive.Load() {
		t.Fatal("panel must be closed and deactivated")
	}
}

// fakePanelSession records panel actions.
type fakePanelSession struct {
	toggles []string
}

func (f *fakePanelSession) PanelStatusReport(string) (turn.StatusReport, error) {
	return turn.StatusReport{}, nil
}
func (f *fakePanelSession) PanelMCPInventory() (*turn.MCPInventory, error) {
	return nil, errPanelUnavailable
}
func (f *fakePanelSession) PanelAuthenticateMCP(string)            {}
func (f *fakePanelSession) PanelListMCPResources(string)           {}
func (f *fakePanelSession) SubscribeMCPStatusTick() (func(), bool) { return nil, false }
func (f *fakePanelSession) PanelSetMCPDisabled(name string, disable bool) (string, error) {
	verb := "enable"
	if disable {
		verb = "disable"
	}
	f.toggles = append(f.toggles, verb+" "+name)
	return name + ": " + verb + "d from next session", nil
}

// fakeLSPPanelSession records the /lsp panel's actions and can serve a
// different snapshot on every read, the way a live install does.
type fakeLSPPanelSession struct {
	mu         sync.Mutex
	snapshot   event.LSPSnapshot
	actions    []string
	replies    map[string]string
	subscribed int
}

func (f *fakeLSPPanelSession) PanelLSPSnapshot() (event.LSPSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := f.snapshot
	return snap, nil
}

func (f *fakeLSPPanelSession) PanelSetLSPEnabled(serverID string, enabled bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, fmt.Sprintf("enabled=%v %s", enabled, serverID))
	return f.replies["set"], nil
}

func (f *fakeLSPPanelSession) PanelRestartLSP(serverID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "restart "+serverID)
	return f.replies["restart"], nil
}

func (f *fakeLSPPanelSession) PanelInstallLSP(serverID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "install "+serverID)
	return f.replies["install"], nil
}

func (f *fakeLSPPanelSession) PanelResetLSPRecommendations() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "reset-recommendations")
	return f.replies["reset"], nil
}

func (f *fakeLSPPanelSession) SubscribeLSPStatus() (func(), bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subscribed++
	return func() {}, true
}

func lspSnapshotForPanel() event.LSPSnapshot {
	return event.LSPSnapshot{
		ProjectRoot:    "/Users/tester/proj",
		Trusted:        true,
		FeatureEnabled: true,
		Servers: []event.LSPServerStatus{
			{
				ID: "gopls", Enabled: true, State: event.LSPStateReady, Languages: []string{"Go"},
				Command: "gopls", BinaryPath: "/usr/local/bin/gopls", Version: "v0.20.0",
				Roots: []string{"/Users/tester/proj"}, PIDs: []int{4242}, OpenDocuments: 3,
				Errors: 2, LogPath: "/state/lsp/gopls-ab12cd34.log", ProjectWrites: []string{".gopls"},
			},
			{ID: "pyright", Enabled: false, State: event.LSPStateNotInstalled, Languages: []string{"Python"}, InstallCommand: "npm install -g pyright"},
		},
	}
}

// TestLSPPanelListLayout pins the /lsp list at three widths: the project
// subtitle, the Enabled and Available groups with each state's glyph, the
// sandbox note, and the selected row as the focus.
func TestLSPPanelListLayout(t *testing.T) {
	snap := lspSnapshotForPanel()
	snap.RecommendationsDisabled = true
	snap.RecommendationsDisabledReason = "dismissed 5 times"
	panel := &uiPanel{kind: "lsp", page: "list", lsp: &snap, cursor: 1, notice: map[string]string{}}
	for _, width := range []int{120, 80, 50} {
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := stripANSI(strings.Join(lines, "\n"))
		for _, want := range []string{
			"Language servers",
			"/Users/tester/proj 1 enabled",
			"Enabled",
			"gopls ✓ ready 2 errors",
			"Available",
			"pyright – not installed",
			"Servers run on this machine, only in trusted projects.",
			"Recommendations are off (dismissed 5 times).",
			"Turn recommendations back on",
		} {
			if !strings.Contains(strings.Join(strings.Fields(joined), " "), want) {
				t.Fatalf("width %d: lsp panel missing %q:\n%s", width, want, joined)
			}
		}
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "> pyright") {
			t.Fatalf("width %d: focus row %d is not the selected server:\n%s", width, focus, joined)
		}
	}

	off := lspSnapshotForPanel()
	off.FeatureEnabled = false
	panel = &uiPanel{kind: "lsp", page: "list", lsp: &off, notice: map[string]string{}}
	if _, focus := panelTestLines(panel, 80, "⠋"); focus < 0 || true {
		lines, _ := panelTestLines(panel, 80, "⠋")
		if !strings.Contains(stripANSI(strings.Join(lines, "\n")), "Turned off by features.lsp") {
			t.Fatalf("feature off subtitle:\n%s", stripANSI(strings.Join(lines, "\n")))
		}
	}
}

// TestLSPPanelDetailAndActions pins the drill-down: the detail facts, the
// action rows per state, the Disable action's reply as the notice, install
// output while an install runs, and Esc returning to the row it opened.
func TestLSPPanelDetailAndActions(t *testing.T) {
	session := &fakeLSPPanelSession{snapshot: lspSnapshotForPanel(), replies: map[string]string{
		"set":     "Disabled. Its instances in this project have stopped.",
		"restart": "Restarting…",
		"install": "Installing: npm install -g pyright",
		"reset":   "Recommendations are back on.",
	}}
	snap := session.snapshot
	panel := &uiPanel{kind: "lsp", page: "list", lsp: &snap, lspSession: session, notice: map[string]string{}}

	panelAccept(panel) // gopls
	if panel.page != "detail" || panel.server != "gopls" {
		t.Fatalf("accept on list = %q/%q", panel.page, panel.server)
	}
	lines, _ := panelTestLines(panel, 100, "⠋")
	detail := stripANSI(strings.Join(lines, "\n"))
	folded := strings.Join(strings.Fields(detail), " ")
	for _, want := range []string{
		"gopls language server",
		"State: ✓ ready 2 errors",
		"Languages: Go",
		"Binary: /usr/local/bin/gopls v0.20.0",
		"Processes: 4242",
		"Open files: 3",
		"Log: /state/lsp/gopls-ab12cd34.log",
		"Writes into project: .gopls",
		"Disable",
		"Restart",
	} {
		if !strings.Contains(folded, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "Install:") {
		t.Fatalf("a ready server offers no install:\n%s", detail)
	}

	rows := panelSelectableRows(panel)
	if len(rows) != 2 || rows[0].action != panelLSPDisable || rows[1].action != panelLSPRestart {
		t.Fatalf("ready server rows = %+v", rows)
	}
	panelAccept(panel) // Disable
	if len(session.actions) != 1 || session.actions[0] != "enabled=false gopls" {
		t.Fatalf("actions = %v", session.actions)
	}
	if panel.notice["gopls"] != "Disabled. Its instances in this project have stopped." {
		t.Fatalf("notice = %q", panel.notice["gopls"])
	}

	if !panel.back() || panel.page != "list" || panel.cursor != 0 {
		t.Fatalf("back from detail = %q cursor %d", panel.page, panel.cursor)
	}
	if panel.back() {
		t.Fatal("back at the list must close the panel")
	}

	// A not-installed server offers Enable and the install, with the command
	// in the install row.
	panel.cursor = 1
	panelAccept(panel) // pyright
	rows = panelSelectableRows(panel)
	if len(rows) != 2 || rows[0].action != panelLSPEnable || rows[1].action != panelLSPInstall || rows[1].label != "Install: npm install -g pyright" {
		t.Fatalf("not-installed rows = %+v", rows)
	}
	snap.Servers[1].Installing = true
	snap.Servers[1].InstallLog = []string{"npm warn deprecated"}
	snap.Servers[1].InstallError = "npm ERR! code E404\nnpm ERR! 404 Not Found"
	lines, _ = panelTestLines(panel, 100, "⠋")
	installing := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"⠋ installing…", "Install output", "npm ERR! code E404", "npm warn deprecated"} {
		if !strings.Contains(installing, want) {
			t.Fatalf("installing detail missing %q:\n%s", want, installing)
		}
	}
	rows = panelSelectableRows(panel) // installing: the install row is gone, Enable stays
	if len(rows) != 1 || rows[0].action != panelLSPEnable {
		t.Fatalf("an installing server offers no install: %+v", rows)
	}
}

// The reset-recommendations row on the list runs the reset and shows its
// reply at the list level.
func TestLSPPanelResetRecommendationsRow(t *testing.T) {
	session := &fakeLSPPanelSession{snapshot: lspSnapshotForPanel(), replies: map[string]string{"reset": "Recommendations are back on."}}
	snap := session.snapshot
	snap.RecommendationsDisabled = true
	panel := &uiPanel{kind: "lsp", page: "list", lsp: &snap, lspSession: session, notice: map[string]string{}, cursor: 2}
	rows := panelSelectableRows(panel)
	if len(rows) != 3 || rows[2].action != panelLSPResetRecs {
		t.Fatalf("rows = %+v", rows)
	}
	panelAccept(panel)
	if len(session.actions) != 1 || session.actions[0] != "reset-recommendations" {
		t.Fatalf("actions = %v", session.actions)
	}
	lines, _ := panelTestLines(panel, 100, "⠋")
	if !strings.Contains(stripANSI(strings.Join(lines, "\n")), "Recommendations are back on.") {
		t.Fatalf("list must show the reset reply:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

// A status tick re-reads the snapshot, so a server that changed state
// repaints without a key.
func TestLSPPanelRefreshOnTick(t *testing.T) {
	session := &fakeLSPPanelSession{snapshot: lspSnapshotForPanel()}
	snap := session.snapshot
	panel := &uiPanel{kind: "lsp", page: "list", lsp: &snap, lspSession: session, notice: map[string]string{}}
	session.mu.Lock()
	session.snapshot.Servers[0].State = event.LSPStateIndexing
	session.snapshot.Servers[0].IndexingPercent = 17
	session.mu.Unlock()
	panel.refreshLSP()
	if panel.lsp.Servers[0].State != event.LSPStateIndexing || panel.lsp.Servers[0].IndexingPercent != 17 {
		t.Fatalf("snapshot was not refreshed: %+v", panel.lsp.Servers[0])
	}
	lines, _ := panelTestLines(panel, 100, "⠋")
	if !strings.Contains(stripANSI(strings.Join(lines, "\n")), "indexing… 17%") {
		t.Fatalf("refreshed list:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

func mcpToolsForPanel(server string) []*llm.Tool {
	tool, err := llm.NewRawTool("mcp__"+server+"__search", "Search the code graph",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "what to look for",
				},
				"depth": map[string]any{
					"type": "integer",
					"enum": []any{1, 2},
				},
			},
			"required": []any{"query"},
		},
		func(ctx context.Context, args string) (any, error) { return "", nil },
	)
	if err != nil {
		panic(err)
	}
	return []*llm.Tool{tool}
}

// TestActiveRunKeysDriveAnOpenPanel pins the panel as the key target during a
// run too: typed text never reaches the composer, and Esc closes the panel
// instead of interrupting the run streaming above it.
func TestActiveRunKeysDriveAnOpenPanel(t *testing.T) {
	state := &streamState{panel: &uiPanel{kind: "status", status: &turn.StatusReport{}}}
	setUIPanelActive(true)
	t.Cleanup(func() { setUIPanelActive(false) })
	handleActiveRunInput(context.Background(), nil, nil, nil, state, nil, inputEvent{kind: inputEventDraft, draft: "abc", cursor: 3}, nil)
	if state.panel == nil || state.composer.DraftText != "" {
		t.Fatalf("typed text reached the composer (%q) or closed the panel", state.composer.DraftText)
	}
	handleActiveRunInput(context.Background(), nil, nil, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if state.panel != nil || uiPanelActive.Load() {
		t.Fatal("Esc must close the panel")
	}
	if state.activeRunCtrlCArmed || state.activeRunCtrlCExitArmed {
		t.Fatal("closing the panel must not arm interrupting the run")
	}
}

// The footer names Plan mode for as long as the conversation is in it, however
// it got there.
func TestFooterShowsPlanModeWhileItLasts(t *testing.T) {
	root := t.TempDir()
	state := &streamState{sessionID: "s1", workspaceRoot: root}
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "openai/gpt-5"})
	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return renderer.composerFooterText(120)
	}

	syncPlanModeIndicator(renderer, state)
	if strings.Contains(footer(), planModeFooterLabel) {
		t.Fatalf("agent mode footer = %q", footer())
	}
	if _, err := statepkg.Switch(root, "s1", statepkg.ModePlan); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.Contains(got, planModeFooterLabel) || !strings.Contains(got, "openai/gpt-5") {
		t.Fatalf("plan mode footer = %q", got)
	}
	if _, err := statepkg.Switch(root, "s1", statepkg.ModeAgent); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if strings.Contains(footer(), planModeFooterLabel) {
		t.Fatalf("footer still says plan mode: %q", footer())
	}
}

// /resume lists every conversation except the one on screen, which is not
// necessarily the one with the newest message (a /new chat has none yet).
func TestResumeLeavesOutTheConversationOnScreen(t *testing.T) {
	fake := &fakeSession{recent: []SessionSummary{
		{ID: "older-with-messages", Title: "first question", UpdatedAt: 2},
		{ID: "on-screen", Title: "", UpdatedAt: 3},
	}}
	sel := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	got, listed, err := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "on-screen")
	if err != nil {
		t.Fatal(err)
	}
	if !listed || got != "older-with-messages" {
		t.Fatalf("picked %q (listed %v)", got, listed)
	}
	for _, item := range sel.selectRichItems {
		if strings.Contains(item.Label, "on-screen") {
			t.Fatalf("the conversation on screen was offered: %+v", sel.selectRichItems)
		}
	}
	if _, listed, err := promptRecentSession(context.Background(), &fakeSession{recent: []SessionSummary{{ID: "on-screen"}}}, sel, func(context.Context) (string, error) { return "", nil }, "on-screen"); err != nil || listed {
		t.Fatal("a picker was offered with nothing else to resume")
	}
}

// lspReviewSelector answers one Review with a scripted outcome and records
// what the recommendation modal asked.
type lspReviewSelector struct {
	label      string
	facts      []turn.StatusFact
	actions    []string
	defaultIdx int
	answer     int
	confirmed  bool
	err        error
}

func (s *lspReviewSelector) Select(string, []string, string) (string, bool, error) {
	return "", false, fmt.Errorf("unexpected select")
}

func (s *lspReviewSelector) MultiSelect(string, []string, []string) ([]string, bool, error) {
	return nil, false, fmt.Errorf("unexpected multiselect")
}

func (s *lspReviewSelector) Input(string, string) (string, bool, error) {
	return "", false, fmt.Errorf("unexpected input")
}

func (s *lspReviewSelector) Secret(string, string) (string, bool, error) {
	return "", false, fmt.Errorf("unexpected secret")
}

func (s *lspReviewSelector) Confirm(string, bool) (bool, bool, error) {
	return false, false, fmt.Errorf("unexpected confirm")
}

func (s *lspReviewSelector) SelectRich(string, []SelectItem, int) (int, bool, error) {
	return -1, false, fmt.Errorf("unexpected selectrich")
}

func (s *lspReviewSelector) Review(label string, facts []turn.StatusFact, actions []string, defaultIdx int) (int, bool, error) {
	s.label, s.facts, s.actions, s.defaultIdx = label, facts, actions, defaultIdx
	return s.answer, s.confirmed, s.err
}

// lspDeciderStub records the answer the modal applied.
type lspDeciderStub struct {
	rec    event.LSPRecommendation
	choice event.LSPRecommendationChoice
	text   string
	err    error
}

func (d *lspDeciderStub) DecideLSPRecommendation(rec event.LSPRecommendation, choice event.LSPRecommendationChoice) (string, error) {
	d.rec, d.choice = rec, choice
	return d.text, d.err
}

// The recommendation modal maps its four actions — and Escape, and a
// selector failure — onto the five answers, opens on the safe choice in
// install mode, and shows the facts the spec spells out.
func TestLSPRecommendationModalChoices(t *testing.T) {
	enableRec := event.LSPRecommendation{
		ID: "lsprec-1", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"},
		TriggerExtension: ".go", Mode: "enable", BinaryPath: "/usr/local/bin/gopls", Version: "v0.23.0",
	}
	cases := []struct {
		name       string
		rec        event.LSPRecommendation
		answer     int
		confirmed  bool
		selectorEr error
		want       event.LSPRecommendationChoice
	}{
		{name: "action zero enables", rec: enableRec, answer: 0, confirmed: true, want: event.LSPChoiceEnable},
		{name: "action one is not now", rec: enableRec, answer: 1, confirmed: true, want: event.LSPChoiceNotNow},
		{name: "action two is never", rec: enableRec, answer: 2, confirmed: true, want: event.LSPChoiceNever},
		{name: "action three disables all", rec: enableRec, answer: 3, confirmed: true, want: event.LSPChoiceDisableAll},
		{name: "escape is not now", rec: enableRec, confirmed: false, want: event.LSPChoiceNotNow},
		{name: "a selector error still answers not now", rec: enableRec, confirmed: true, selectorEr: errors.New("no tty"), want: event.LSPChoiceNotNow},
		{name: "install mode action zero installs", rec: event.LSPRecommendation{
			ID: "lsprec-2", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"},
			TriggerExtension: ".go", Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest",
		}, answer: 0, confirmed: true, want: event.LSPChoiceInstall},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setForcedTermSize(80, 24)
			t.Cleanup(func() { setForcedTermSize(0, 0) })
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			renderer.EnableViewportMode()
			t.Cleanup(renderer.DisableViewportMode)
			sel := &lspReviewSelector{answer: tc.answer, confirmed: tc.confirmed, err: tc.selectorEr}
			decider := &lspDeciderStub{text: "the transcript line"}
			state := &streamState{}
			handleLSPRecommendation(renderer, sel, state, decider, tc.rec)

			if decider.rec.ID != tc.rec.ID || decider.choice != tc.want {
				t.Fatalf("decided %q for %q, want choice %q", decider.choice, decider.rec.ID, tc.want)
			}
			wantDefault := 0
			if tc.rec.Mode == "install" {
				wantDefault = 1 // the install command must not sit under Enter
			}
			if sel.defaultIdx != wantDefault {
				t.Fatalf("modal opened on %d, want %d", sel.defaultIdx, wantDefault)
			}
			if state.suppressQueueAutosend {
				t.Fatal("queue autosend is still suppressed after the answer was applied")
			}
			if !strings.Contains(out.String(), "the transcript line") {
				t.Fatalf("the result line never rendered:\n%s", out.String())
			}
		})
	}

	t.Run("the question is the spec's", func(t *testing.T) {
		var out bytes.Buffer
		sel := &lspReviewSelector{answer: 1, confirmed: true}
		handleLSPRecommendation(NewRenderer(&out, &out), sel, &streamState{}, &lspDeciderStub{}, enableRec)
		if sel.label != "LSP recommendation\nA language server gives the agent diagnostics after its edits and lets it find definitions and references by symbol. Enable this language server?" {
			t.Fatalf("label = %q", sel.label)
		}
		wantFacts := []turn.StatusFact{
			{Label: "Server", Value: "gopls (Go)"},
			{Label: "Found", Value: "/usr/local/bin/gopls (v0.23.0)"},
			{Label: "Triggered by", Value: ".go files"},
			{Label: "Runs", Value: "in this trusted project, on this machine"},
		}
		if !reflect.DeepEqual(sel.facts, wantFacts) {
			t.Fatalf("facts = %+v", sel.facts)
		}
		wantActions := []string{"Yes, enable", "No, not now", "Never for gopls", "Disable all LSP recommendations"}
		if !reflect.DeepEqual(sel.actions, wantActions) {
			t.Fatalf("actions = %v", sel.actions)
		}
	})
}

// An install-mode recommendation says what it would run instead of where
// the binary is.
func TestLSPRecommendationInstallFacts(t *testing.T) {
	var out bytes.Buffer
	sel := &lspReviewSelector{answer: 1, confirmed: true}
	rec := event.LSPRecommendation{
		ID: "lsprec-3", ServerID: "pyright", DisplayName: "pyright", Languages: []string{"Python"},
		TriggerExtension: ".py", Mode: "install", InstallCommand: "npm install -g pyright",
	}
	handleLSPRecommendation(NewRenderer(&out, &out), sel, &streamState{}, &lspDeciderStub{}, rec)
	for _, fact := range sel.facts {
		if fact.Label == "Found" && fact.Value == "Not installed. Install with: npm install -g pyright" {
			return
		}
	}
	t.Fatalf("Found fact = %+v, want the install command", sel.facts)
}

// A binary path under the user's home is shown the way a prompt shows it.
func TestTildePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	if got := tildePath(filepath.Join(home, "go", "bin", "gopls")); got != "~/go/bin/gopls" {
		t.Fatalf("tildePath = %q", got)
	}
	if got := tildePath("/usr/local/bin/gopls"); got != "/usr/local/bin/gopls" {
		t.Fatalf("tildePath outside home = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Queue semantics characterization (SUBAGENT_CONVERSATION plan 004, step 1).
//
// Q1–Q12 are the main view's queue semantics as the plan's spec table
// records them. Entries already covered by existing tests are listed here
// rather than duplicated:
//
//	Q1  steer accept/reject routing .......... TestActiveRunSlashContinueInputSteersCurrentTurn,
//	                                         TestActiveRunInputQueuesWhenSteerUnavailable
//	Q2  user-shell half ..................... TestPlainInputDuringUserShellRunIsQueuedNotSteered
//	Q3  delivered steers leave the mirror ... TestReconcilePendingSteersCountReturnsDeliveredPrefix,
//	                                         TestReconcilePendingSteersKeepsUndeliveredSuffix,
//	                                         TestRenderDeliveredSteerMessagesSkipsBlank
//	Q4  recall by shared clock .............. TestRecallPicksNewestAcrossQueues,
//	                                         TestRecallPicksNewestSteerQueuedAfterFollowUp,
//	                                         TestRecallWalksBackwardsThroughEnqueueOrder,
//	                                         TestRecallSkipsDeliveredSteerAndFallsBackToOlderQueue,
//	                                         TestRecallTerminatesWhenOnlyDeliveredSteersRemain
//	Q6  esc interrupt-and-send .............. TestRunTurnEscapeSubmitsPendingSteersImmediatelyWhenCancelSwallowed,
//	                                         TestEscInterruptResubmitsSteerTheCancelledRunNeverDelivered
//	Q7  other interrupts restore ............ TestRunTurnCtrlCCancelDoesNotReplayPendingSteers,
//	                                         TestEscInterruptWithOnlyQueuedTurnsRestoresInsteadOfSubmitting,
//	                                         TestBug2_InterruptedRunWithQueuedTurnsRestoresQueue
//	Q8  withdrawal merges everything ........ TestRestoreWithdrawnWorkMergesInWrittenOrder,
//	                                         TestRestoreWithdrawnWorkFoldsInputQueuedWhileCancelling,
//	                                         TestRestoreWithdrawnWorkMergesEveryQueueAndKeepsPayloads
//	Q9  modal selection suppresses .......... TestSuppressedQueueAutosendBlocksDrainUntilSelectionApplied
//	Q10 session switch discards ............. TestSessionSwitchRetractsQueuedSteersFromRuntime,
//	                                         TestSessionSwitchReportsDiscardedQueueToUser,
//	                                         TestSwitchFailureKeepsQueuedInputAndSession
//	Q12 whole-message restore ............... TestHistoryRecallSubmissionRestoresImageAndLargePaste,
//	                                         TestUnchangedRecalledSubmissionPreservesStructuredPayload
//
// The tests that follow pin the rest.

// Q1 (image half): a message that carries an image still steers the active
// run in the TUI — the parts (image included) are handed to the run and the
// whole submission waits in the pending-steer mirror, so recalling it later
// brings the attachment back too. This is the half the engine queue does not
// implement today (its Steer refuses attachments), and the reason plan 004
// adopts the TUI rule.
func TestQueueSemantics_Q1_ImageBearingSteerWaitsInPendingMirror(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "shot.png")
	writeTinyPNG(t, imagePath)
	session := &fakeSession{steerAccepted: true}
	state := &streamState{sessionID: "s1", session: session}
	state.composer.Attachments = []InputAttachment{{Path: imagePath, MIMEType: "image/png", Label: "shot.png"}}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "look at this [Image #1]"}, nil)

	q := session.SurfaceInputQueue("s1")
	var steeredTexts []string
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == runpkg.TurnInputModeSteer {
			steeredTexts = append(steeredTexts, llm.TextContent(entry.Parts...))
		}
	}
	if len(steeredTexts) != 1 {
		t.Fatalf("expected the image-bearing message to steer the run, got %#v", steeredTexts)
	}
	if preview := q.Preview(); len(preview.Steers) != 1 {
		t.Fatalf("expected image-bearing steer pending in the queue, got %#v", preview.Steers)
	}
	recalled, ok := q.Recall()
	if !ok {
		t.Fatal("expected the pending steer to be recallable")
	}
	submission := recalled.Payload.(ComposerSubmission)
	if len(submission.Parts) != 3 || submission.Parts[1].Type != llm.ContentTypeImageBase64 || submission.Parts[1].MIMEType != "image/png" ||
		submission.Parts[2].Text != llm.ImageSourceNote(imagePath) {
		t.Fatalf("expected text, image and its source line carried into the steer, got %#v", submission.Parts)
	}
	if len(submission.Attachments) != 1 || submission.Attachments[0].Path != imagePath {
		t.Fatalf("expected attachment preserved for a whole restore, got %#v", submission.Attachments)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("expected no other queue touched, got %#v", preview)
	}
}

// Q2 (withdrawn half): a line submitted while the foreground turn is
// withdrawn is queued as an ordinary follow-up — the run it would steer is
// already being taken back.
func TestQueueSemantics_Q2_LineDuringWithdrawnForegroundQueuesAsFollowUp(t *testing.T) {
	session := &fakeSession{steerAccepted: true}
	state := &streamState{sessionID: "s1", session: session}
	foreground := &foregroundTurn{submission: mustComposerSubmission("the turn being withdrawn")}
	state.activeForeground = foreground
	if !foreground.withdraw() {
		t.Fatal("expected foreground withdrawal")
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventLine, line: "typed while withdrawing"}, nil)

	q := session.SurfaceInputQueue("s1")
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == runpkg.TurnInputModeSteer {
			t.Fatalf("expected no steer attempted for a withdrawn foreground, got %#v", entry)
		}
	}
	if preview := q.Preview(); len(preview.FollowUp) != 1 || preview.FollowUp[0] != "typed while withdrawing" {
		t.Fatalf("expected an ordinary follow-up queued, got %#v", preview.FollowUp)
	}
}

// Q5: after a turn completes, the queue drains one merged batch per turn:
// rejected steers first, then undelivered steers, then ordinary follow-ups
// one at a time, until every queue is empty.
func TestQueueSemantics_Q5_CompletedDrainsRejectedThenPendingThenFollowUps(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueRejected("s1", mustComposerSubmission("rejected one"))
	session.enqueueRejected("s1", mustComposerSubmission("rejected two"))
	session.enqueueSteer("s1", mustComposerSubmission("pending steer"))
	session.enqueueFollowUp("s1", mustComposerSubmission("first follow-up"))
	session.enqueueFollowUp("s1", mustComposerSubmission("second follow-up"))

	var got []string
	for {
		next, ok := nextAutomaticSubmission(state, runTurnCompleted)
		if !ok {
			break
		}
		got = append(got, strings.TrimSpace(next.Text))
	}
	want := []string{
		"rejected one\n\nrejected two",
		"pending steer",
		"first follow-up",
		"second follow-up",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("completed-boundary drain order:\nwant %#v\ngot  %#v", want, got)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected every queue drained, got %#v", preview)
	}
}

// A peer message that lands in the queue while a run is parked is a turn of its
// own, not a message the person typed: at the boundary it must be handed to the
// loop's pending peer turns and run from there — never consumed and dropped —
// and the person's follow-up queued behind it must still run.
func TestPeerFollowUpRunsAfterCompletedTurnInsteadOfBeingDropped(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	q := session.SurfaceInputQueue("s1")
	envelope := `<cross-session-message from="uds:/tmp/x.sock" from-name="peer-a" from-mode="bypass"> please confirm </cross-session-message>`
	prompt := process.PeerPrompt{
		SessionID: "s1",
		Text:      envelope,
		Origin:    statepkg.MessageOriginPeer,
		MsgID:     "msg-1",
		FromName:  "peer-a",
	}
	if !q.FollowUp(runpkg.Input{
		Text:    envelope,
		Parts:   []llm.ContentPart{llm.Text(envelope)},
		Origin:  statepkg.MessageOriginPeer,
		Payload: prompt,
	}) {
		t.Fatal("peer follow-up was not queued")
	}
	session.enqueueFollowUp("s1", mustComposerSubmission("typed follow-up"))

	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if ok {
		t.Fatalf("a peer message was run as the person's next turn: %#v", next)
	}
	if len(state.peerDue) != 1 {
		t.Fatalf("peer message was not parked for its own turn: %#v", state.peerDue)
	}
	if parked := state.peerDue[0]; parked.Text != envelope || parked.FromName != "peer-a" {
		t.Fatalf("parked prompt lost what the sender wrote: %#v", parked)
	}
	if preview := q.Preview(); !reflect.DeepEqual(preview.FollowUp, []string{"typed follow-up"}) {
		t.Fatalf("queue after the peer release: %#v", preview)
	}
	next, ok = nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || strings.TrimSpace(next.Text) != "typed follow-up" {
		t.Fatalf("the follow-up behind the peer message did not run: ok=%v next=%#v", ok, next)
	}

	// A peer entry that carries only its origin still survives the boundary:
	// the queue hands it back, the surface parks it with the words it holds.
	if !q.FollowUp(runpkg.Input{Text: envelope, Parts: []llm.ContentPart{llm.Text(envelope)}, Origin: statepkg.MessageOriginPeer}) {
		t.Fatal("payload-less peer follow-up was not queued")
	}
	if next, ok := nextAutomaticSubmission(state, runTurnCompleted); ok {
		t.Fatalf("a payload-less peer message ran as the person's turn: %#v", next)
	}
	if len(state.peerDue) != 2 || state.peerDue[1].Text != envelope {
		t.Fatalf("payload-less peer message was not parked: %#v", state.peerDue)
	}
}

// Interrupting or cancelling a turn does not cancel the peer message it was
// still carrying: the message runs as its own turn once the conversation is
// idle, and nothing of it is restored into the composer as the person's draft.
func TestPeerFollowUpsRunAfterInterruptedTurn(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	envelope := `<cross-session-message from="uds:/tmp/x.sock" from-name="peer-a" from-mode="bypass"> please confirm </cross-session-message>`
	prompt := process.PeerPrompt{
		SessionID: "s1",
		Text:      envelope,
		Origin:    statepkg.MessageOriginPeer,
		MsgID:     "msg-1",
		FromName:  "peer-a",
	}
	if !session.SurfaceInputQueue("s1").FollowUp(runpkg.Input{
		Text:    envelope,
		Parts:   []llm.ContentPart{llm.Text(envelope)},
		Origin:  statepkg.MessageOriginPeer,
		Payload: prompt,
	}) {
		t.Fatal("peer follow-up was not queued")
	}

	next, ok := nextAutomaticSubmission(state, runTurnInterrupted)
	if ok {
		t.Fatalf("a peer message ran as the person's next turn: %#v", next)
	}
	if len(state.peerDue) != 1 || state.peerDue[0].Text != envelope {
		t.Fatalf("peer message was not parked for its own turn: %#v", state.peerDue)
	}
	if strings.TrimSpace(state.composer.DraftText) != "" {
		t.Fatalf("the peer message was restored into the composer: %q", state.composer.DraftText)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("peer message was left in the queue as well: %#v", preview)
	}
}

// Withdrawing a submitted message recovers the person's own work into the
// composer as one editable draft, and parks the peer message it had queued
// behind it as its own turn — a message another agent wrote is not the person's
// draft, and it is not dropped either.
func TestWithdrawnWorkParksPeerMessageInsteadOfDroppingIt(t *testing.T) {
	session := &fakeSession{}
	foreground := &foregroundTurn{submission: mustComposerSubmission("the withdrawn message")}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	foreground.withdraw()

	envelope := `<cross-session-message from="uds:/tmp/x.sock" from-name="peer-a" from-mode="bypass"> please confirm </cross-session-message>`
	prompt := process.PeerPrompt{
		SessionID: "s1",
		Text:      envelope,
		Origin:    statepkg.MessageOriginPeer,
		MsgID:     "msg-1",
		FromName:  "peer-a",
	}
	if !session.SurfaceInputQueue("s1").FollowUp(runpkg.Input{
		Text:    envelope,
		Parts:   []llm.ContentPart{llm.Text(envelope)},
		Origin:  statepkg.MessageOriginPeer,
		Payload: prompt,
	}) {
		t.Fatal("peer follow-up was not queued")
	}
	session.enqueueFollowUp("s1", mustComposerSubmission("typed follow-up"))

	state.restoreWithdrawnWork(session)

	draft := state.composer.DraftText
	for _, want := range []string{"the withdrawn message", "typed follow-up"} {
		if !strings.Contains(draft, want) {
			t.Fatalf("recovered draft %q lost the person's %q", draft, want)
		}
	}
	if strings.Contains(draft, "<cross-session-message") {
		t.Fatalf("a peer message was restored into the person's draft: %q", draft)
	}
	if len(state.peerDue) != 1 || state.peerDue[0].Text != envelope || state.peerDue[0].FromName != "peer-a" {
		t.Fatalf("peer message was not parked for its own turn: %#v", state.peerDue)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("work was left in the queues as well: %#v", preview)
	}
}

// The recall key hands back the newest message the person wrote. A peer message
// is not theirs to edit, so it stays queued for its own turn instead of being
// recalled — and the section that advertises the key must not appear for it.
func TestRecallSkipsPeerMessage(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	q := session.SurfaceInputQueue("s1")
	envelope := `<cross-session-message from="uds:/tmp/x.sock" from-name="peer-a" from-mode="bypass"> please confirm </cross-session-message>`
	prompt := process.PeerPrompt{
		SessionID: "s1",
		Text:      envelope,
		Origin:    statepkg.MessageOriginPeer,
		MsgID:     "msg-1",
		FromName:  "peer-a",
	}
	if !q.FollowUp(runpkg.Input{
		Text:    envelope,
		Parts:   []llm.ContentPart{llm.Text(envelope)},
		Origin:  statepkg.MessageOriginPeer,
		Payload: prompt,
	}) {
		t.Fatal("peer follow-up was not queued")
	}
	state.composer.DraftText = "the person's own draft"
	state.composer.Cursor = len([]rune(state.composer.DraftText))

	if state.restoreLatestQueuedEditableSubmission(session) {
		t.Fatal("a peer message was recalled into the composer")
	}
	if state.composer.DraftText != "the person's own draft" {
		t.Fatalf("recall rewrote the person's draft: %q", state.composer.DraftText)
	}
	if preview := q.Preview(); len(preview.FollowUp) != 1 || preview.FollowUp[0] != envelope {
		t.Fatalf("recall did not leave the peer message queued: %#v", preview)
	}

	// The newest message the person wrote is the one recalled, even when a
	// peer message was queued after it.
	session.enqueueFollowUp("s1", mustComposerSubmission("typed answer"))
	if !state.restoreLatestQueuedEditableSubmission(session) {
		t.Fatal("the person's queued message was not recalled")
	}
	if state.composer.DraftText != "typed answer" {
		t.Fatalf("recall restored %q, want the person's newest message", state.composer.DraftText)
	}
	if preview := q.Preview(); len(preview.FollowUp) != 1 || preview.FollowUp[0] != envelope {
		t.Fatalf("recall disturbed the peer message: %#v", preview)
	}
	if state.restoreLatestQueuedEditableSubmission(session) {
		t.Fatal("recall returned the same peer message again")
	}
}

// The recall hint documents a key that only works on the person's own
// messages: it is shown while one of theirs is queued, and gone when the
// section lists only a peer message — which stays queued for its own turn.
func TestRecallHintShowsOnlyForThePersonsQueuedMessages(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	q := session.SurfaceInputQueue("s1")
	envelope := `<cross-session-message from="uds:/tmp/x.sock" from-name="peer-a" from-mode="bypass"> please confirm </cross-session-message>`
	if !q.FollowUp(runpkg.Input{Text: envelope, Parts: []llm.ContentPart{llm.Text(envelope)}, Origin: statepkg.MessageOriginPeer}) {
		t.Fatal("peer follow-up was not queued")
	}

	rendered := func() string {
		var lines []string
		for _, line := range formatComposerPendingInputPreview(state.composerPendingInputPreview(), 120) {
			lines = append(lines, strings.ReplaceAll(stripANSI(line), "\x1b[K", ""))
		}
		return strings.Join(lines, "\n")
	}
	got := rendered()
	if !strings.Contains(got, "please confirm") {
		t.Fatalf("the queued peer message was not shown above the composer:\n%s", got)
	}
	if strings.Contains(got, envelope) || strings.Contains(got, "<cross-session-message") {
		t.Fatalf("the preview drew the envelope itself, not the sender's words:\n%s", got)
	}
	if strings.Contains(got, "⇧+←") {
		t.Fatalf("a peer-only queue advertises a recall it cannot honour:\n%s", got)
	}

	session.enqueueFollowUp("s1", mustComposerSubmission("typed follow-up"))
	if got := rendered(); !strings.Contains(got, "⇧+← recall last queued") {
		t.Fatalf("the person's queued message must advertise recall:\n%s", got)
	}
}

// Q11: the queue preview shows each queue's composer display text, keeping
// the "[Image #N]" and "[Pasted Content N chars]" placeholders the composer
// resolves on send.
func TestQueueSemantics_Q11_PreviewKeepsDisplayPlaceholders(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	pending := mustComposerSubmission("steer text")
	pending.DisplayText = "steer with [Image #1]"
	session.enqueueSteer("s1", pending)
	rejected := mustComposerSubmission("rejected text")
	rejected.DisplayText = "rejected with [Pasted Content 1200 chars]"
	session.enqueueRejected("s1", rejected)
	queued := mustComposerSubmission("queued text")
	queued.DisplayText = "queued with [Image #2]"
	session.enqueueFollowUp("s1", queued)

	preview := state.composerPendingInputPreview()
	if !reflect.DeepEqual(preview.PendingSteers, []string{"steer with [Image #1]"}) {
		t.Fatalf("pending steer preview: %#v", preview.PendingSteers)
	}
	if !reflect.DeepEqual(preview.RejectedSteers, []string{"rejected with [Pasted Content 1200 chars]"}) {
		t.Fatalf("rejected steer preview: %#v", preview.RejectedSteers)
	}
	if !reflect.DeepEqual(preview.QueuedMessages, []string{"queued with [Image #2]"}) {
		t.Fatalf("queued message preview: %#v", preview.QueuedMessages)
	}
}

// --- plan 007: the subagent as a directly-talked-to conversation -----------

// A message typed while a subagent's own view is on screen goes to that
// subagent and nowhere else: the conversation's queue and its turn are
// untouched, whether the conversation is running or idle (owner requirements
// 1 and 2).
func TestMessageTypedInASubagentViewGoesToThatSubagent(t *testing.T) {
	newState := func(session *fakeSession) (*Renderer, *streamState) {
		renderer := NewRenderer(nil, nil)
		renderer.viewportMode = true
		renderer.NoteSubagentSpawned("task-b", "general-purpose", ComposerFooter{})
		renderer.SetActiveView("task-b")
		return renderer, &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	}

	// A main turn is running.
	session := &fakeSession{}
	renderer, state := newState(session)
	subagentViewLine(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "continue")

	if len(session.subagentSent) != 1 {
		t.Fatalf("SendToSubagent calls = %d, want 1", len(session.subagentSent))
	}
	if got := session.subagentSent[0]; got.AgentKey != "task-b" || got.Submission.Text != "continue" {
		t.Fatalf("sent %#v, want task-b/continue", got)
	}
	if p := session.SurfaceInputQueue("conv").Preview(); len(p.Steers) != 0 || len(p.FollowUp) != 0 || len(p.Rejected) != 0 {
		t.Fatalf("the conversation's queue received the message: %#v", p)
	}
	if len(session.dispatched) != 0 {
		t.Fatalf("the message started a main turn: %#v", session.dispatched)
	}

	// Idle (no main run in flight): still no main turn.
	idle := &fakeSession{}
	renderer2, state2 := newState(idle)
	subagentViewLine(context.Background(), nil, nil, nil, nil, idle, renderer2, nil, state2, nil, "task-b", "continue")
	if len(idle.dispatched) != 0 {
		t.Fatalf("an idle subagent view started a main turn: %#v", idle.dispatched)
	}
	if len(idle.subagentSent) != 1 {
		t.Fatalf("idle SendToSubagent calls = %d, want 1", len(idle.subagentSent))
	}
}

// The composer is per-view: what is typed in the conversation stays there, what
// is typed in a subagent's view stays there, and switching back and forth
// restores each — attachments and folded pastes included (plan 007 §2).
func TestDraftsBelongToTheirViews(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	state := &streamState{sessionID: "conv", session: session}

	state.syncComposerToView(renderer)
	state.composer.DraftText = "abc"
	state.composer.Cursor = 3
	state.composer.Attachments = []InputAttachment{{Path: "/tmp/a.png"}}

	renderer.SetActiveView("task-b")
	state.syncComposerToView(renderer)
	if state.composer.DraftText != "" || len(state.composer.Attachments) != 0 {
		t.Fatalf("the subagent view started with the conversation's draft: %q %#v", state.composer.DraftText, state.composer.Attachments)
	}
	state.composer.DraftText = "xyz"
	state.composer.Cursor = 3

	renderer.SetActiveView("")
	state.syncComposerToView(renderer)
	if state.composer.DraftText != "abc" || state.composer.Cursor != 3 {
		t.Fatalf("conversation draft = %q @%d, want abc@3", state.composer.DraftText, state.composer.Cursor)
	}
	if len(state.composer.Attachments) != 1 || state.composer.Attachments[0].Path != "/tmp/a.png" {
		t.Fatalf("conversation attachments lost: %#v", state.composer.Attachments)
	}

	renderer.SetActiveView("task-b")
	state.syncComposerToView(renderer)
	if state.composer.DraftText != "xyz" {
		t.Fatalf("subagent draft = %q, want xyz", state.composer.DraftText)
	}
}

// Opening a subagent's view mid-execution must keep the live per-response
// budget the view already received: the seed reads persisted occupancy,
// which stays empty until the execution finishes, so seeding over a live
// gauge repaints the footer as a stale "100%" (SUBAGENT_FOOTER_BUDGET_STOMP).
func TestOpeningASubagentViewKeepsTheLiveBudgetItAlreadyReceived(t *testing.T) {
	session := &fakeSession{subagentTokenStats: ComposerTokenStats{Active: true, PercentLeft: 100, ContextWindow: 1_050_000}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetComposerTokenStats("task-b", ComposerTokenStats{Active: true, PercentLeft: 72, ContextWindow: 1_050_000})
	state := &streamState{sessionID: "conv", session: session}

	renderer.SetActiveView("task-b")
	state.syncComposerToView(renderer)
	if got := renderer.ComposerTokenStats("task-b"); got.PercentLeft != 72 {
		t.Fatalf("subagent gauge = %d%%, want the live 72%%", got.PercentLeft)
	}
}

// A view with no gauge yet (first open in this process, or a finished
// subagent's history) still seeds from the persisted occupancy.
func TestOpeningASubagentViewWithoutALiveBudgetSeedsPersistedStats(t *testing.T) {
	session := &fakeSession{subagentTokenStats: ComposerTokenStats{Active: true, PercentLeft: 40, ContextWindow: 128_000}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	state := &streamState{sessionID: "conv", session: session}

	renderer.SetActiveView("task-b")
	state.syncComposerToView(renderer)
	got := renderer.ComposerTokenStats("task-b")
	if got.PercentLeft != 40 || got.ContextWindow != 128_000 {
		t.Fatalf("subagent gauge = %d%%/%d, want the seeded 40%%/128000", got.PercentLeft, got.ContextWindow)
	}
}

// With pending steers, Esc stops the subagent precisely to send them now (D1
// step 2) — and that is the first thing Esc does in a subagent's view: a
// message that has already left the composer is the subagent's to take, there
// is no withdrawing it (plan 142).
func TestEscInASubagentViewWithPendingSteersInterruptsAndSends(t *testing.T) {
	session := &fakeSession{interruptToSend: true}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	handleSubagentViewEsc(session, renderer, state, "task-b")

	if !session.interruptToSend || session.interruptSentCalls != 1 {
		t.Fatalf("interrupt-to-send calls = %d, want 1", session.interruptSentCalls)
	}
	if renderer.ActiveView() != "task-b" {
		t.Fatal("interrupting to send must stay in the subagent's view")
	}
}

// With nothing in flight, Esc leaves the subagent's view for the conversation
// (D1 step 3).
func TestEscInASubagentViewWithNothingInFlightReturnsToTheMainView(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	handleSubagentViewEsc(session, renderer, state, "task-b")

	if renderer.ActiveView() != "" {
		t.Fatalf("active view = %q, want the conversation", renderer.ActiveView())
	}
	if state.composerView != "" {
		t.Fatalf("composerView = %q, want the conversation", state.composerView)
	}
}

// The conversation's own Esc acts on the queue before it cancels: withdraw a
// just-sent message, else let the engine interrupt the call in flight and take
// the pending steers into this same turn, else cancel the run.
//
// The middle step is the engine's answer that decides, not the surface's: the
// queue asks once, and only "nothing waiting" falls back to the old cancel —
// which is why a queue full of steers and an engine that refuses them must
// still cancel.
func TestEscInTheMainViewActsOnTheQueueBeforeCancellingTheRun(t *testing.T) {
	renderer := NewRenderer(nil, nil)

	// Withdraw a just-sent message.
	session := &fakeSession{}
	foreground := &foregroundTurn{submission: mustComposerSubmission("deploy")}
	state := &streamState{sessionID: "s1", session: session, activeForeground: foreground}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if !foreground.isWithdrawn() || state.composer.DraftText != "deploy" {
		t.Fatalf("main-view Esc must still withdraw (withdrawn=%v draft=%q)", foreground.isWithdrawn(), state.composer.DraftText)
	}

	// Interrupt to send pending steers: one run, no cancel, no stop line.
	steer := &fakeSession{cancelActive: true, interruptSendMain: true}
	steerState := &streamState{sessionID: "s1", session: steer}
	steer.enqueueSteer("s1", mustComposerSubmission("keep going"))
	steerRenderer := NewRenderer(nil, nil)
	handleActiveRunInput(context.Background(), steer, steerRenderer, nil, steerState, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if steer.interruptSendMainCalls != 1 {
		t.Fatalf("main-view Esc asked the engine %d times, want once", steer.interruptSendMainCalls)
	}
	if steer.cancelCalls != 0 {
		t.Fatalf("main-view Esc cancelled the run %d times while the engine had a steer", steer.cancelCalls)
	}
	if steerState.userInterrupted || steerState.submitPendingSteersAfterInterrupt {
		t.Fatalf("the interrupt path set an interrupt-boundary flag (interrupted=%v submit=%v): the turn would end on one",
			steerState.userInterrupted, steerState.submitPendingSteersAfterInterrupt)
	}
	if got := mainViewStatusLines(steerRenderer); strings.Contains(got, userStoppedRunLine) || strings.Contains(got, interruptStoppedRunLine) {
		t.Fatalf("the interrupt path rendered a stop line: %q", got)
	}

	// The engine refuses (nothing it can abandon): the old cancel stands.
	cancel := &fakeSession{cancelActive: true}
	cancelState := &streamState{sessionID: "s1", session: cancel}
	cancel.enqueueSteer("s1", mustComposerSubmission("keep going"))
	cancelRenderer := NewRenderer(nil, nil)
	handleActiveRunInput(context.Background(), cancel, cancelRenderer, nil, cancelState, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if cancel.cancelCalls != 1 || !cancelState.userInterrupted || !cancelState.submitPendingSteersAfterInterrupt {
		t.Fatalf("main-view Esc must fall back to cancel (cancels=%d interrupted=%v submit=%v)",
			cancel.cancelCalls, cancelState.userInterrupted, cancelState.submitPendingSteersAfterInterrupt)
	}
	if got := mainViewStatusLines(cancelRenderer); !strings.Contains(got, userStoppedRunLine) {
		t.Fatalf("the fallback must render the stop line, got %q", got)
	}
}

// mainViewStatusLines lists the status lines the conversation's own transcript
// retained, in order: the surface the cancel line and "Worked for" live on.
func mainViewStatusLines(r *Renderer) string {
	var titles []string
	for _, block := range r.vm.blocks {
		if block != nil && block.frame.Kind == FrameStatus {
			titles = append(titles, block.frame.Title)
		}
	}
	return strings.Join(titles, "\n")
}

// An empty queue is the owner's rule: Esc keeps the meaning it always had and
// cancels the run, whichever part of the turn is executing. Anyone who later
// makes "empty queue" stop cancelling has to break this test to do it.
func TestEscInTheMainViewWithoutSteersStillCancelsTheRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		// What the turn is doing. The engine refuses on its own here, so the
		// case fails loudly if the surface ever stops asking it.
		during string
	}{
		{name: "model call in flight", during: "the model is streaming an answer"},
		{name: "tool call executing", during: "a long tool is running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer := NewRenderer(nil, nil)
			session := &fakeSession{cancelActive: true, interruptSendMain: false}
			state := &streamState{sessionID: "s1", session: session}
			handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
				inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
			if session.interruptSendMainCalls != 1 {
				t.Fatalf("Esc must ask the engine once even with an empty queue, asked %d times", session.interruptSendMainCalls)
			}
			if session.cancelCalls != 1 || !state.userInterrupted {
				t.Fatalf("Esc with an empty queue (%s) must cancel the run (cancels=%d interrupted=%v)",
					tc.during, session.cancelCalls, state.userInterrupted)
			}
			if got := mainViewStatusLines(renderer); !strings.Contains(got, userStoppedRunLine) {
				t.Fatalf("Esc with an empty queue (%s) must render the stop line, got %q", tc.during, got)
			}
		})
	}
}

// The queue and recall keys act on the subagent whose view they are pressed in.
func TestSubagentViewQueueAndRecallHotkeys(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	state.composer.Text = "one more"
	state.composer.DraftText = "one more"
	state.composer.Cursor = len("one more")

	drainInteractiveInputSeedQueue()
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)
	if len(session.subagentSent) != 1 || session.subagentSent[0].Submission.Text != "one more" {
		t.Fatalf("queue key sent %#v, want the steer one more", session.subagentSent)
	}
	// The subagent's queue takes the text the same way the conversation's does,
	// so it must empty the raw reader's buffer too — otherwise the queued
	// message is republished into this subagent's composer on the next click.
	select {
	case seed := <-interactiveInputSeedCh:
		if seed.text != "" || seed.cursor != 0 {
			t.Fatalf("subagent queue left the reader holding %q", seed.text)
		}
	default:
		t.Fatal("subagent queue left the reader's line buffer holding the message")
	}

	session.recallSubagentOK = true
	session.recalledSubagent = mustComposerSubmission("recalled")
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued}, nil)
	if session.recallSubagentCalls != 1 {
		t.Fatalf("recall consulted %d times, want 1", session.recallSubagentCalls)
	}
	if state.composer.DraftText != "recalled" {
		t.Fatalf("recalled draft = %q, want recalled", state.composer.DraftText)
	}
}

// The queue and recall keys keep working once the conversation's own turn has
// ended while a subagent is still going: the idle path routes them to that
// subagent's queue with the same semantics the running-turn path applies
// (plan 007 §3).
func TestIdleRecallTargetsTheSubagentViewsQueue(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	// Nothing queued: the recall key is a no-op that still consumes the key.
	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyEditLastQueued) {
		t.Fatal("the recall key must be consumed by the idle path")
	}
	if session.recallSubagentCalls != 1 || state.composer.DraftText != "" {
		t.Fatalf("empty queue must leave the composer alone (calls=%d draft=%q)", session.recallSubagentCalls, state.composer.DraftText)
	}

	// The subagent's newest queued message comes back into its composer.
	session.recallSubagentOK = true
	session.recalledSubagent = mustComposerSubmission("queued for the subagent")
	handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyEditLastQueued)
	if state.composer.DraftText != "queued for the subagent" {
		t.Fatalf("recalled draft = %q, want the subagent's newest queued message", state.composer.DraftText)
	}

	// Tab still sends to that subagent — as the steer it now is.
	state.composer.DraftText = "next thing"
	state.composer.Cursor = len("next thing")
	handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyQueueFollowUp)
	if len(session.subagentSent) != 1 || session.subagentSent[0].Submission.Text != "next thing" {
		t.Fatalf("queue key sent %#v, want the steer next thing", session.subagentSent)
	}

	// The conversation's own view is unchanged: recall reads the
	// conversation's queue, never a subagent's.
	renderer.SetActiveView("")
	main := &fakeSession{recallSubagentOK: true, recalledSubagent: mustComposerSubmission("not this one")}
	mainState := &streamState{sessionID: "conv", session: main}
	main.enqueueFollowUp("conv", mustComposerSubmission("conversation follow-up"))
	handleIdleHotkey(context.Background(), main, renderer, mainState, nil, nil, hotkeyEditLastQueued)
	if main.recallSubagentCalls != 0 {
		t.Fatal("main-view recall must not consult a subagent queue")
	}
	if mainState.composer.DraftText != "conversation follow-up" {
		t.Fatalf("main-view draft = %q, want the conversation's queued message", mainState.composer.DraftText)
	}

	// An empty conversation queue is a no-op there too.
	empty := &fakeSession{}
	emptyState := &streamState{sessionID: "conv", session: empty}
	handleIdleHotkey(context.Background(), empty, renderer, emptyState, nil, nil, hotkeyEditLastQueued)
	if emptyState.composer.DraftText != "" {
		t.Fatalf("empty conversation queue must leave the draft alone, got %q", emptyState.composer.DraftText)
	}
}

// Slash commands in a subagent's view follow the D4 table: /context reports the
// subagent, and a hidden command answers with one sentence — /compact among
// them, since a subagent's own summary is not the user's to run (plan 142).
func TestSubagentViewSlashCommandClasses(t *testing.T) {
	session := &fakeSession{contextReportReply: "context of the subagent"}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	// A hidden command points back to the conversation and changes nothing.
	subagentViewSlash(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "/new", ComposerSubmission{})
	if renderer.ActiveView() != "task-b" {
		t.Fatal("a hidden command must not change the view")
	}

	// /context reports this subagent (no error, and the report is rendered in
	// this view).
	subagentViewSlash(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "/context", ComposerSubmission{})
	if vm := renderer.ensurePerAgentVM("task-b"); vm == nil || len(vm.blocks) == 0 {
		t.Fatal("/context must render its report in the subagent's view")
	}

	// /compact is hidden there now: it answers with the one sentence that points
	// back to the conversation instead of running.
	subagentViewSlash(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "/compact", ComposerSubmission{})
	if vm := renderer.ensurePerAgentVM("task-b"); vm == nil || !blockSays(vm.blocks, subagentViewMainOnlyReply) {
		t.Fatal("/compact must answer as a conversation command in a subagent's view")
	}

	// A shell line is refused, with the draft kept.
	state.composer.DraftText = ""
	subagentViewLine(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "!echo hi")
	if !strings.Contains(state.composer.DraftText, "!echo hi") {
		t.Fatalf("a refused shell line must keep the draft: %q", state.composer.DraftText)
	}
}

// A skill command typed in a subagent's view goes to that subagent with its
// skill selected. The command registry lists skills alongside the built-ins,
// so finding a name is not what tells the two apart: a real, registered skill
// once fell through to "Run this from the main view".
func TestSubagentViewSendsARegisteredSkillCommandToTheSubagent(t *testing.T) {
	registerTUISkill(t, "probe-skill")
	session := &fakeSession{streamSlashReply: map[string]SlashOutcome{
		"/probe-skill tighten it": {ShouldContinueRun: true, ContinueInput: "use probe-skill: tighten it", SkillName: "probe-skill", SkillPath: "/skills/probe-skill/SKILL.md"},
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	subagentViewSlash(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, nil, "task-b", "/probe-skill tighten it", ComposerSubmission{})

	if len(session.subagentSent) != 1 {
		t.Fatalf("sent to the subagent %d times, want once", len(session.subagentSent))
	}
	sent := session.subagentSent[0]
	if sent.AgentKey != "task-b" || sent.Submission.SkillName != "probe-skill" || sent.Submission.SkillPath != "/skills/probe-skill/SKILL.md" {
		t.Fatalf("sent %+v, want the skill selected for task-b", sent)
	}
	if vm := renderer.ensurePerAgentVM("task-b"); vm != nil && blockSays(vm.blocks, subagentViewMainOnlyReply) {
		t.Fatal("the skill command was answered as a main-view command")
	}
}

// blockSays reports whether any frame drawn in a view carries text.
func blockSays(blocks []*viewBlock, text string) bool {
	for _, b := range blocks {
		if b != nil && strings.Contains(b.frame.Content, text) {
			return true
		}
	}
	return false
}

// The subagent's own footer shows its own N%/window, from its own budget,
// independent of the conversation's (owner requirement 4).
func TestSubagentFooterShowsItsOwnContextBudget(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 75, ContextWindow: 1_000_000})
	r.SetComposerTokenStats("task-b", ComposerTokenStats{Active: true, PercentLeft: 40, ContextWindow: 128_000})

	if got := stripANSI(r.composerFooterText(160)); !strings.Contains(got, "75%/1M") {
		t.Fatalf("conversation footer = %q, want 75%%/1M", got)
	}
	r.SetActiveView("task-b")
	if got := stripANSI(r.composerFooterText(160)); !strings.Contains(got, "40%/128k") {
		t.Fatalf("subagent footer = %q, want 40%%/128k", got)
	}
}

// plan-reviewer is an ordinary subagent for its footer: it shows its own
// N%/window, sized by the model the user picked for the review, not the
// conversation's model (owner 2026-10-05).
func TestPlanReviewerFooterShowsItsOwnContextBudget(t *testing.T) {
	const agentID = "subagent-plan-reviewer-1"
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 90, ContextWindow: 1_000_000})
	r.SetComposerTokenStats(agentID, ComposerTokenStats{Active: true, PercentLeft: 65, ContextWindow: 200_000})
	r.NoteSubagentSpawned(agentID, "plan-reviewer", ComposerFooter{Model: "zhipuai/glm-5.3-flash", ReasoningEffort: "high"})

	r.SetActiveView(agentID)
	got := stripANSI(r.composerFooterText(160))
	if !strings.Contains(got, "65%/200k") {
		t.Fatalf("plan-reviewer footer = %q, want its own 65%%/200k", got)
	}
	if strings.Contains(got, "90%/1M") {
		t.Fatalf("the conversation's budget leaked into the reviewer's view: %q", got)
	}
}

// Ctrl+C in a subagent's view acts on that subagent and never on the
// conversation's run (owner, 2026-11-05): cancelling the run stopped the
// dispatching agent and, with it, the subagent the user was talking to. The
// first press pauses the subagent for the user's next message, the second stops
// it; neither cancels the run or asks to quit.
func TestCtrlCInASubagentViewPausesThenStopsTheSubagentNotTheRun(t *testing.T) {
	session := &fakeSession{cancelActive: true, pauseSubagent: true}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	press := func() {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, nil)
	}

	press()
	if len(session.pauseSubagentCalls) != 1 || session.pauseSubagentCalls[0] != "task-b" {
		t.Fatalf("pause calls = %v, want one for task-b", session.pauseSubagentCalls)
	}
	if session.cancelSubagentCalls != 0 {
		t.Fatalf("first press stopped the subagent (%d calls), want a pause", session.cancelSubagentCalls)
	}

	press()
	if session.cancelSubagentCalls != 1 || session.cancelSubagentQuery.TaskID != "task-b" {
		t.Fatalf("second press: stop calls = %d query %+v, want one stop of task-b", session.cancelSubagentCalls, session.cancelSubagentQuery)
	}
	if session.cancelCalls != 0 {
		t.Fatalf("CancelActiveRun called %d times from a subagent's view, want 0", session.cancelCalls)
	}
	if state.quitRequested {
		t.Fatal("Ctrl+C on a subagent asked to quit")
	}
	if renderer.ActiveView() != "task-b" {
		t.Fatal("Ctrl+C left the subagent's view")
	}
}

// The same key between two turns of the conversation: a background subagent's
// view pauses and stops that subagent instead of quitting.
func TestIdleCtrlCInASubagentViewPausesTheSubagentInsteadOfQuitting(t *testing.T) {
	session := &fakeSession{cancelActive: true, pauseSubagent: true}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	for i := 0; i < 2; i++ {
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyInterrupt) {
			t.Fatal("Ctrl+C not handled")
		}
	}
	if len(session.pauseSubagentCalls) != 1 || session.cancelSubagentCalls != 1 {
		t.Fatalf("pause calls = %v, stop calls = %d; want one of each", session.pauseSubagentCalls, session.cancelSubagentCalls)
	}
	if session.cancelCalls != 0 {
		t.Fatalf("CancelActiveRun called %d times from a subagent's view, want 0", session.cancelCalls)
	}
	if state.quitRequested {
		t.Fatal("Ctrl+C on a running subagent asked to quit")
	}
}

// With nothing of the subagent's in flight there is nothing in its view to act
// on: Ctrl+C still leaves the conversation's run alone, and only goes to the
// exit confirmation — a second press within the window quits, as it does
// after a cancel in the conversation's view.
func TestCtrlCInAnIdleSubagentViewNeverCancelsTheRun(t *testing.T) {
	session := &fakeSession{cancelActive: true, subagentRunning: map[string]bool{"task-b": false}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	leaveViewportOnCleanup(t, renderer)
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	press := func() {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, nil)
	}

	press()
	if session.cancelCalls != 0 || len(session.pauseSubagentCalls) != 0 || session.cancelSubagentCalls != 0 {
		t.Fatalf("cancel=%d pause=%v stop=%d, want nothing acted on", session.cancelCalls, session.pauseSubagentCalls, session.cancelSubagentCalls)
	}
	if state.quitRequested {
		t.Fatal("the first press quit")
	}
	press()
	if !state.quitRequested {
		t.Fatal("the second press did not quit")
	}
	if session.cancelCalls != 0 {
		t.Fatalf("CancelActiveRun called %d times from a subagent's view, want 0", session.cancelCalls)
	}
}

// leaveViewportOnCleanup takes a hand-built viewport renderer out of viewport
// mode when the test ends, so a footer timer still pending — the exit hint's —
// finds nothing to paint rather than reading the next test's terminal size.
func leaveViewportOnCleanup(t *testing.T, r *Renderer) {
	t.Cleanup(func() {
		r.mu.Lock()
		r.viewportMode = false
		r.mu.Unlock()
	})
}

// TestIdleCtrlCInAnIdleSubagentViewConfirmsTheExit: with nothing of the
// subagent's to act on, Ctrl+C in its view goes to the exit confirmation as it
// does in the conversation's view — the first press only asks, a second within
// the window quits — and never touches the conversation's run.
func TestIdleCtrlCInAnIdleSubagentViewConfirmsTheExit(t *testing.T) {
	session := &fakeSession{cancelActive: true, subagentRunning: map[string]bool{"task-b": false}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	leaveViewportOnCleanup(t, renderer)
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	press := func() {
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyInterrupt) {
			t.Fatal("Ctrl+C not handled")
		}
	}

	press()
	if state.quitRequested {
		t.Fatal("the first press quit")
	}
	press()
	if !state.quitRequested {
		t.Fatal("a second press within the window did not quit")
	}
	if session.cancelCalls != 0 || len(session.pauseSubagentCalls) != 0 || session.cancelSubagentCalls != 0 {
		t.Fatalf("cancel=%d pause=%v stop=%d, want nothing acted on", session.cancelCalls, session.pauseSubagentCalls, session.cancelSubagentCalls)
	}
}

// footerShows reports whether the composer's painted rows carry text.
func footerShows(r *Renderer, text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, line := range r.vpLastComposer.lines {
		if strings.Contains(stripANSI(line), text) {
			return true
		}
	}
	return false
}

// TestCtrlCExitWaitsForASecondPressWithinTheWindow pins exit confirmation:
// a Ctrl+C with nothing to interrupt or clear only says "Press
// Ctrl-C again to exit" in the footer, and quits on a second press within
// 800ms; a press after the window is a first press again.
func TestCtrlCExitWaitsForASecondPressWithinTheWindow(t *testing.T) {
	session := &fakeSession{}
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Cursor: &cursor})
	state := &streamState{sessionID: "s1", session: session}
	press := func() {
		if !handleIdleHotkey(context.Background(), session, r, state, nil, nil, hotkeyInterrupt) {
			t.Fatal("Ctrl+C not handled")
		}
	}

	press()
	if state.quitRequested {
		t.Fatal("the first press with nothing to interrupt or clear must not quit")
	}
	if !footerShows(r, ctrlCExitHintText) {
		t.Fatalf("the first press should say %q in the footer", ctrlCExitHintText)
	}

	state.ctrlCExitAt = time.Now().Add(-2 * ctrlCExitWindow) // the window ran out
	press()
	if state.quitRequested {
		t.Fatal("a press after the window is a first press again")
	}

	press()
	if !state.quitRequested {
		t.Fatal("a second press within the window should quit")
	}
}

// TestCtrlCExitHintLeavesWhenTheWindowIsUp: the hint stands only as long as a
// second press would exit.
func TestCtrlCExitHintLeavesWhenTheWindowIsUp(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Cursor: &cursor})

	r.ShowCtrlCExitHint(30 * time.Millisecond)
	if !footerShows(r, ctrlCExitHintText) {
		t.Fatalf("the footer should say %q", ctrlCExitHintText)
	}
	deadline := time.Now().Add(2 * time.Second)
	for footerShows(r, ctrlCExitHintText) {
		if time.Now().After(deadline) {
			t.Fatal("the hint outlived its window")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A pause closes what the subagent was saying, marks the pause in its own view,
// and takes its Working line away until a message resumes it.
func TestSubagentPauseIsDrawnInItsViewAndHidesItsWorkingLine(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("task-b", "exec-1", time.Now())
	reducer := &Reducer{tracker: tracker}
	format := agentWorkingStatusFormatter(tracker.SnapshotAgentRun)
	if line := format(time.Second, 0, "task-b"); !strings.Contains(line, "Working") {
		t.Fatalf("working line before the pause = %q, want Working", line)
	}

	result := reducer.Reduce(SubagentPausedMsg{AgentID: "task-b", RunID: "run-1"})
	var paused *Frame
	for i := range result.Frames {
		if result.Frames[i].Kind == FrameStatus {
			paused = &result.Frames[i]
		}
	}
	if paused == nil || paused.AgentID != "task-b" || paused.Title != subagentPausedLine {
		t.Fatalf("frames = %#v, want the pause line in task-b's view", result.Frames)
	}
	if line := format(time.Second, 0, "task-b"); line != "" {
		t.Fatalf("working line while paused = %q, want none", line)
	}

	reducer.Reduce(SubagentInputDeliveredMsg{AgentID: "task-b", RunID: "run-1", Text: "go on"})
	if line := format(time.Second, 0, "task-b"); !strings.Contains(line, "Working") {
		t.Fatalf("working line after the message = %q, want Working again", line)
	}
}

// A message the user sent a running subagent, delivered at a tool boundary, is
// a user message in that subagent's own view — never in the conversation.
func TestDeliveredSteerIsDrawnInTheSubagentsView(t *testing.T) {
	reducer := &Reducer{}
	result := reducer.Reduce(SubagentInputDeliveredMsg{AgentID: "task-b", RunID: "run-1", Text: "continue"})
	var userFrame *Frame
	for i := range result.Frames {
		if result.Frames[i].Kind == FrameUser {
			userFrame = &result.Frames[i]
		}
	}
	if userFrame == nil {
		t.Fatal("a delivered subagent message must draw a user frame")
	}
	if userFrame.AgentID != "task-b" || userFrame.Content != "continue" {
		t.Fatalf("user frame = %#v, want task-b/continue", *userFrame)
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.RenderFrame(*userFrame)
	if vm := renderer.perAgentVM["task-b"]; vm == nil || len(vm.blocks) == 0 {
		t.Fatal("the delivered message must land in the subagent's view")
	}
	if len(renderer.vm.blocks) != 0 {
		t.Fatal("the delivered message must not land in the conversation")
	}
}

// Input an execution of the subagent never took goes into the conversation's
// composer — the one place the user can still do something with it — and the
// subagent's view says where it went.
func TestReturnedSubagentInputGoesToTheMainComposer(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	handleSubagentInputReturnedMsg(renderer, state, SubagentInputReturnedMsg{
		AgentKey: "task-b",
		Returned: []ComposerSubmission{mustComposerSubmission("try again")},
	})
	// The subagent's view is on screen: the text waits in the conversation's
	// own draft, which is empty here, and the view says so.
	if got := state.viewDrafts[""].DraftText; got != "try again" {
		t.Fatalf("main composer draft = %q, want try again", got)
	}
	if vm := renderer.ensurePerAgentVM("task-b"); vm == nil || !blockSays(vm.blocks, subagentUnsentReply) {
		t.Fatal("the subagent's view must say where the unsent text went")
	}

	// The conversation's view is on screen: the text joins the draft there.
	main := &streamState{sessionID: "conv", session: session}
	renderer.SetActiveView("")
	main.syncComposerToView(renderer)
	main.composer.DraftText = "typed meanwhile"
	main.composer.Cursor = len("typed meanwhile")
	handleSubagentInputReturnedMsg(renderer, main, SubagentInputReturnedMsg{
		AgentKey: "task-b",
		Returned: []ComposerSubmission{mustComposerSubmission("later")},
	})
	if !strings.Contains(main.composer.DraftText, "later") || !strings.Contains(main.composer.DraftText, "typed meanwhile") {
		t.Fatalf("main draft = %q, want the returned text before what the user typed", main.composer.DraftText)
	}
	if len(session.subagentSent) != 0 {
		t.Fatalf("the returned text was sent somewhere: %#v", session.subagentSent)
	}
}

// A message the subagent finished before it could take is not lost and is not
// an error the user has to read: it moves to the conversation's composer.
func TestSendRefusedBecauseTheSubagentEndedMovesTheTextToTheMainComposer(t *testing.T) {
	session := &fakeSession{subagentSendErr: runpkg.ErrSubagentNotRunning}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}

	sendSubagentViewSubmission(context.Background(), session, renderer, state, "task-b", mustComposerSubmission("too late"))

	if state.composer.DraftText != "" {
		t.Fatalf("the subagent's composer kept %q", state.composer.DraftText)
	}
	if got := state.viewDrafts[""].DraftText; got != "too late" {
		t.Fatalf("main composer draft = %q, want too late", got)
	}
	if vm := renderer.ensurePerAgentVM("task-b"); vm != nil && blockSays(vm.blocks, "Could not send this to the subagent") {
		t.Fatal("a finished subagent must not answer with a send failure")
	}
}

// A subagent's view takes input only while that subagent has an execution
// running (owner, 2026-10-26): idle, it draws no input box, no caret, and the
// footer that says which subagent it is and how to leave it stays.
func TestIdleSubagentViewHasNoInputBox(t *testing.T) {
	session := &fakeSession{subagentRunning: map[string]bool{"task-b": false}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	t.Cleanup(func() { composerReadOnly.Store(false) })

	renderComposerWithState(renderer, state)
	if !composerReadOnly.Load() {
		t.Fatal("an idle subagent's view must take no edits")
	}
	block := renderer.buildComposerBlock(renderer.composerState, 100)
	if block.cursorRow != -1 {
		t.Fatalf("idle composer cursorRow = %d, want no caret", block.cursorRow)
	}
	lines := stripANSI(strings.Join(block.lines, "\n"))
	if !strings.Contains(lines, "viewing") {
		t.Fatalf("idle composer = %q, want the subagent's footer", lines)
	}
	if strings.Contains(lines, "─") || strings.Contains(lines, composerPromptMarker) {
		t.Fatalf("idle composer still draws an input box: %q", lines)
	}

	// The subagent starts working: the input box comes back, and so do edits.
	session.mu.Lock()
	session.subagentRunning["task-b"] = true
	session.mu.Unlock()
	renderComposerWithState(renderer, state)
	if composerReadOnly.Load() {
		t.Fatal("a running subagent's view must take edits")
	}
	block = renderer.buildComposerBlock(renderer.composerState, 100)
	if block.cursorRow < 0 {
		t.Fatal("a running subagent's view must have a caret again")
	}
	if joined := stripANSI(strings.Join(block.lines, "\n")); !strings.Contains(joined, "─") || !strings.Contains(joined, composerPromptMarker) {
		t.Fatalf("running composer = %q, want its input box back", joined)
	}
}

// A subagent's view whose execution has ended draws no agent roster: the view's
// composer takes no input, so the roster's own keys (Enter, x) never reach it.
// Painting it there advertises rows that cannot answer, and Down would move the
// keyboard onto a roster that is not on screen (owner report, 2026-10-30).
func TestFinishedSubagentViewDoesNotPaintTheAgentRoster(t *testing.T) {
	session := &fakeSession{subagentRunning: map[string]bool{"task-b": false}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	// The roster holds the keyboard the way it does when the user opens a card
	// from it: that is when a painted roster also advertises its keys.
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b",
		agentRosterFocused: true,
		agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "task-a", Kind: "subagent", Label: "general-purpose", Status: "running", Title: "network probe"},
		}}}
	t.Cleanup(func() { composerReadOnly.Store(false) })

	renderComposerWithState(renderer, state)
	if !composerReadOnly.Load() {
		t.Fatal("the fixture must be a read-only view")
	}
	block := renderer.buildComposerBlock(renderer.composerState, 100)
	lines := stripANSI(strings.Join(block.lines, "\n"))
	if strings.Contains(lines, "network probe") || strings.Contains(lines, agentRosterSubagentHint) {
		t.Fatalf("a finished subagent's view still paints the roster: %q", lines)
	}

	// The subagent starts working: the view takes input, so the roster is
	// operable there and comes back — with its keys, when it has the keyboard.
	session.mu.Lock()
	session.subagentRunning["task-b"] = true
	session.mu.Unlock()
	state.agentRosterFocused = true
	renderComposerWithState(renderer, state)
	if composerReadOnly.Load() {
		t.Fatal("a running subagent's view must take edits")
	}
	block = renderer.buildComposerBlock(renderer.composerState, 100)
	lines = stripANSI(strings.Join(block.lines, "\n"))
	if !strings.Contains(lines, "network probe") || !strings.Contains(lines, agentRosterSubagentHint) {
		t.Fatalf("a running subagent's view must paint the operable roster: %q", lines)
	}
}

// The follow-up key sends in a subagent's view: with no execution to queue
// behind, both send keys mean "steer the one that is running" (plan 142).
func TestFollowUpKeyInASubagentViewSendsASteer(t *testing.T) {
	session := &fakeSession{}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "explore", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	state.composer.Text = "switch approach"
	state.composer.DraftText = "switch approach"
	state.composer.Cursor = len("switch approach")
	drainInteractiveInputSeedQueue()

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp}, nil)

	if len(session.subagentSent) != 1 {
		t.Fatalf("SendToSubagent calls = %d, want 1", len(session.subagentSent))
	}
	if got := session.subagentSent[0]; got.AgentKey != "task-b" || got.Submission.Text != "switch approach" {
		t.Fatalf("sent %#v, want the steer switch approach", got)
	}
}

// A subagent's wait for a usage limit cannot be typed out of — its view has no
// input box while that execution is stopped — so its line offers only Esc.
func TestAutoContinueNoticeInASubagentViewSaysEscOnly(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	state := &streamState{sessionID: "s1", session: &fakeSession{}}
	at := time.Now().Add(time.Hour)
	state.setAutoContinue("", &autoContinueView{sessionID: "s1", continueAt: at, code: string(llm.ExplainRateLimitQuota)})
	state.setAutoContinue("task-b", &autoContinueView{sessionID: "s1", continueAt: at, code: string(llm.ExplainRateLimitQuota)})

	state.announceAutoContinue(renderer)

	if got := statusLinesFor(renderer, ""); !strings.HasSuffix(got, "esc or type to cancel") {
		t.Fatalf("conversation notice = %q, want typing to cancel it", got)
	}
	if got := statusLinesFor(renderer, "task-b"); !strings.HasSuffix(got, "esc to cancel") || strings.Contains(got, "type to cancel") {
		t.Fatalf("subagent notice = %q, want Esc alone", got)
	}
}

// A steer the subagent's model takes at a tool boundary leaves its queue on the
// engine's goroutine. The TUI's subagent surface must tell the event loop, or
// nothing repaints the subagent's composer and the preview keeps claiming the
// message waits for the next tool call.
func TestSubagentSurfaceReportsQueueChangesToTheEventLoop(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	got := make(chan any, 1)
	s.PrependUINotify(func(m any) {
		select {
		case got <- m:
		default:
		}
	})
	defer s.stopUINotificationDispatcher()
	surface := s.subagentSurface("conv")
	if surface.OnQueueChanged == nil {
		t.Fatal("the TUI's subagent surface must observe that subagent's queue")
	}
	surface.OnQueueChanged("task-b", runpkg.QueuePreview{})
	select {
	case m := <-got:
		changed, ok := m.(SubagentQueueChangedMsg)
		if !ok || changed.SessionID != "conv" || changed.AgentKey != "task-b" {
			t.Fatalf("notification = %#v, want SubagentQueueChangedMsg conv/task-b", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the queue change never reached the event loop")
	}
}

// When a subagent's queue changes, its view repaints the composer: a steer its
// model already took drops out of the preview at once, not on the next scroll.
func TestSubagentQueueChangeRepaintsItsViewsPreview(t *testing.T) {
	session := &fakeSession{subagentPreview: ComposerPendingInputPreview{PendingSteers: []string{"retry transparently"}}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.NoteSubagentSpawned("task-b", "plan-reviewer", ComposerFooter{})
	renderer.SetActiveView("task-b")
	state := &streamState{sessionID: "conv", session: session, composerView: "task-b"}
	renderComposerWithState(renderer, state)
	if got := renderer.composerState.PendingInput.PendingSteers; len(got) != 1 {
		t.Fatalf("preview steers = %v, want the queued steer", got)
	}

	// The model took the steer at a tool boundary.
	session.mu.Lock()
	session.subagentPreview = ComposerPendingInputPreview{}
	session.mu.Unlock()
	handleSubagentQueueChangedMsg(renderer, state, SubagentQueueChangedMsg{SessionID: "conv", AgentKey: "task-b"})
	if p := renderer.composerState.PendingInput; composerPreviewVisible(p) {
		t.Fatalf("preview after delivery = %#v, want it gone", p)
	}
}

// rewindTestSession is a fakeSession that also answers the rewind engine, so
// /rewind's flow can be driven with a real store and a real tool state.
type rewindTestSession struct {
	fakeSession
	eng *turn.RewindStore
}

func (r *rewindTestSession) RewindEngine() *turn.RewindStore { return r.eng }

// rewindSelector answers SelectRich by label and MultiSelect by returning every
// option it was offered (nothing excluded), driving /rewind's two pickers.
type rewindSelector struct {
	richSteps []selectorStep
	richIdx   int
}

func (s *rewindSelector) Select(string, []string, string) (string, bool, error) {
	return "", false, nil
}
func (s *rewindSelector) MultiSelect(_ string, options []string, _ []string) ([]string, bool, error) {
	return append([]string(nil), options...), true, nil
}
func (s *rewindSelector) Input(string, string) (string, bool, error)  { return "", false, nil }
func (s *rewindSelector) Secret(string, string) (string, bool, error) { return "", false, nil }
func (s *rewindSelector) Confirm(string, bool) (bool, bool, error)    { return false, false, nil }
func (s *rewindSelector) SelectRich(_ string, items []SelectItem, _ int) (int, bool, error) {
	if s.richIdx >= len(s.richSteps) {
		return -1, false, nil
	}
	step := s.richSteps[s.richIdx]
	s.richIdx++
	if !step.ok {
		return -1, false, step.err
	}
	for i, item := range items {
		if item.Label == step.value {
			return i, true, nil
		}
	}
	return -1, false, nil
}
func (s *rewindSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

// TestHandleRewindRestoresAndUndoes drives /rewind end to end through the
// terminal: pick the message, pick "Code and conversation", restore, then undo.
func TestHandleRewindRestoresAndUndoes(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := statepkg.NewSessionStore(db, "main")
	runs := &statepkg.RunStore{DB: db}
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))
	a := filepath.Join(t.TempDir(), "a.go")
	require.NoError(t, os.WriteFile(a, []byte("a0\n"), 0o644))
	rowID, err := store.Append(ctx, "s1", "user", "hello")
	require.NoError(t, err)
	tools := tool.NewState()
	tools.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	snap, err := tools.SnapshotBeforeWrite(ctx, a, []byte("a0\n"), true)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a, []byte("a1\n"), 0o644))
	require.NoError(t, store.RecordFileChange(ctx, statepkg.FileChange{
		SessionID: "s1", AnchorMessageID: rowID, Path: a, ExistedBefore: true,
		BeforeSnapshot: snap, AfterSHA256: statepkg.SHA256Hex([]byte("a1\n")),
	}))
	eng := &turn.RewindStore{Store: store, Runs: runs, Snap: tools, ProjectType: "coding", ProjectRoot: filepath.Dir(a)}
	session := &rewindTestSession{eng: eng}

	sel := &rewindSelector{richSteps: []selectorStep{
		{value: "hello", ok: true},
		{value: "Code and conversation", ok: true},
	}}
	ctrl := newCommandController(session, NewRenderer(io.Discard, io.Discard), sel, nil, "")
	anchor, applied := ctrl.handleRewind(ctx, "s1")
	require.True(t, applied)
	require.Equal(t, "hello", anchor)
	require.Equal(t, "a0\n", mustReadFile(t, a), "the file is restored")

	// The rewind is pending, so the picker offers undo; choosing it puts the
	// file back.
	undoSel := &rewindSelector{richSteps: []selectorStep{{value: "Undo the last rewind", ok: true}}}
	undoCtrl := newCommandController(session, NewRenderer(io.Discard, io.Discard), undoSel, nil, "")
	if _, ok := undoCtrl.handleRewind(ctx, "s1"); !ok {
		t.Fatal("undo rewind not applied")
	}
	require.Equal(t, "a1\n", mustReadFile(t, a), "undo restores the pre-rewind bytes")
}

// /rewind's filter box must reach messages beyond the newest 200 and text past
// the row's 72-column display truncation by searching stored content.
func TestHandleRewindFilterSearchesBeyondLoadedLabels(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		needle  string
		content func(i int) string
	}{
		{
			name:   "older than the newest 200 messages",
			needle: "ancient-needle-plan",
			content: func(i int) string {
				if i == 0 {
					return "ancient-needle-plan: migrate the billing table"
				}
				return fmt.Sprintf("ordinary prompt %03d", i)
			},
		},
		{
			name:   "past the 72-column label truncation",
			needle: "tailneedlesecret",
			content: func(i int) string {
				if i == 1 {
					return strings.Repeat("long preamble ", 8) + " tailneedlesecret suffix"
				}
				return fmt.Sprintf("ordinary prompt %03d", i)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			store := statepkg.NewSessionStore(db, "main")
			require.NoError(t, store.Ensure(ctx, "s1", "s1"))
			for i := 0; i < 205; i++ {
				_, err := store.Append(ctx, "s1", "user", tc.content(i))
				require.NoError(t, err)
			}
			eng := &turn.RewindStore{
				Store: store, Runs: &statepkg.RunStore{DB: db},
				ProjectType: "office", ProjectRoot: filepath.Join(t.TempDir(), "no-such-dir"),
			}
			session := &rewindTestSession{eng: eng}
			sel := pickerKeys(t, tc.needle+keyEnter+keyEnter)
			ctrl := newCommandController(session, NewRenderer(io.Discard, io.Discard), sel, nil, "")
			anchor, applied := ctrl.handleRewind(ctx, "s1")
			require.True(t, applied, "filtering for %q must select the matching message", tc.needle)
			require.Contains(t, anchor, tc.needle)
		})
	}
}

// With a pending rewind, "Undo the last rewind" shares the first 20-row page
// with 19 SQL rows; paging to the next page must not repeat or skip a message
// because of the synthetic row's offset, and filtering "undo" still finds it.
func TestPickRewindAnchorWithUndoRowPagesAndFilters(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := statepkg.NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))
	ids := make([]int64, 0, 30)
	for i := 0; i < 30; i++ {
		id, err := store.Append(ctx, "s1", "user", fmt.Sprintf("rewind prompt %02d", i))
		require.NoError(t, err)
		ids = append(ids, id)
	}
	// Newest first order is ids[29], ids[28], ..., ids[0]. Overall row 20 in the
	// picker is index 19 of that newest-first list (index 0 is Undo).
	// Newest-first SQL row N[k] is ids[29-k]. Picker row 20 (Undo is row 0) is
	// N[19] = ids[10]; 20 ↓ steps from row 0 reach it (the 20th also fetches
	// the next page and steps onto its first row).
	wantValue := strconv.FormatInt(ids[10], 10)
	sel := pickerKeys(t, strings.Repeat(keyDown, 20)+keyEnter)
	ctrl := newCommandController(&fakeSession{}, NewRenderer(io.Discard, io.Discard), sel, nil, "")
	got, ok := ctrl.pickRewindAnchor(ctx, store, "s1", true)
	require.True(t, ok)
	require.Equal(t, wantValue, got, "paging past Undo + 19 messages lands on the exact next SQL row")

	undoSel := pickerKeys(t, "undo"+keyEnter)
	undoCtrl := newCommandController(&fakeSession{}, NewRenderer(io.Discard, io.Discard), undoSel, nil, "")
	undoVal, undoOK := undoCtrl.pickRewindAnchor(ctx, store, "s1", true)
	require.True(t, undoOK)
	require.Equal(t, "", undoVal, "filtering for undo returns the undo sentinel value")
}

// A subagent's stream — its answer, its reasoning, a chunk of its tool's
// output — is drawn as it happens and stored nowhere: the words live in the
// worker's transcript and a tool's output on its completed step.
func TestSubagentStreamIsDrawnNotStored(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "inspect source")
	require.NoError(t, err)

	runner := &runpkg.Runner{Deps: &runpkg.Deps{Home: t.TempDir()}}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	said := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindAssistant {
			said <- m.Msg
		}
	})

	if err := s.publishRunEvent(ctx, event.NewRunEvent("", run.ID, "sid", event.RunEventAssistantDelta,
		event.AssistantDeltaPayload{Text: "working on it", AgentID: "task-1"}, time.Now())); err != nil {
		t.Fatal(err)
	}

	select {
	case m := <-said:
		require.Equal(t, "task-1", m.AgentID)
		require.Equal(t, "working on it", m.Content)
	case <-time.After(time.Second):
		t.Fatal("the subagent's stream was not drawn")
	}

	events, err := runSvc.ListRunEvents(ctx, run.ID, 10)
	require.NoError(t, err)
	require.Empty(t, events, "a stream fragment must never be stored")
}

// A shell output chunk is drawn as it happens — for the primary agent and for a
// subagent — and stored nowhere; the completed step after it persists.
func TestToolOutputDeltaIsDrawnNotStored(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runSvc := &statepkg.RunStore{DB: db}
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"))
	run, err := runSvc.CreateRun(ctx, "sid", "run a command")
	require.NoError(t, err)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "test-model", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}
	runner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	drawn := make(chan Message, 8)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			drawn <- m.Msg
		}
	})

	// The primary agent's output chunk. Its card is drawn by the step hook; the
	// canonical event beside it must not reach the log.
	restore := s.installRunAuditStepHook("sid")
	defer restore()
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	stepCtx := tool.WithRunID(llm.WithAgentSessionID(ctx, "sid"), run.ID)
	hook(stepCtx, tool.StepEvent{
		Kind:     tool.StepKindToolOutputDelta,
		StepID:   "call-shell-1",
		ToolName: "shell",
		Output:   map[string]any{"stream": "stdout", "chunk": "line one\n"},
	})
	select {
	case m := <-drawn:
		require.True(t, m.ToolOutputDelta, "the primary agent's output chunk was not drawn as a delta")
		require.Equal(t, "line one\n", m.Content)
	case <-time.After(time.Second):
		t.Fatal("the primary agent's output chunk was not drawn")
	}
	events, err := runSvc.ListRunEvents(ctx, run.ID, 10)
	require.NoError(t, err)
	require.Empty(t, events, "a tool output fragment must never be stored")

	// A subagent's output chunk reaches the surface through the same sink and
	// is equally never stored.
	if err := s.publishRunEvent(ctx, event.NewRunEvent("", run.ID, "sid", event.RunEventToolOutputDelta,
		event.ToolCallOutputDeltaPayload{StepID: "call-shell-2", ToolName: "shell", AgentID: "task-1",
			ToolMeta: event.ToolCallMeta{ToolName: "shell", Status: "running", AgentID: "task-1"}, Text: "child chunk\n"}, time.Now())); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-drawn:
		require.True(t, m.ToolOutputDelta)
		require.Equal(t, "task-1", m.AgentID)
		require.Equal(t, "child chunk\n", m.Content)
	case <-time.After(time.Second):
		t.Fatal("the subagent's output chunk was not drawn")
	}

	// The completed step after each chunk persists, as the durable record of
	// the call's output.
	hook(stepCtx, tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-shell-1",
		ToolName: "shell",
		Output:   map[string]any{"stdout": "line one\n"},
	})
	events, err = runSvc.ListRunEvents(ctx, run.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, event.RunEventToolCompleted, events[0].Type)
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// The keyboard returns from the roster to the composer when the composer is
// edited: the roster focus hides the composer's caret, so an edit that kept the
// focus would type where nothing shows. The empty draft the reader sends after
// a submitted line edits nothing and leaves the focus where Enter put it.
func TestRosterFocusReturnsToTheComposerWhenItIsEdited(t *testing.T) {
	st := &streamState{agentRosterFocused: true}
	st.releaseRosterFocusForEdit("", 0)
	if !st.agentRosterFocused {
		t.Fatal("the empty draft after Enter must not take the focus off the roster")
	}
	st.releaseRosterFocusForEdit("a", 1)
	if st.agentRosterFocused {
		t.Fatal("typing must hand the keyboard back to the composer")
	}

	st = &streamState{agentRosterFocused: true}
	st.composer.DraftText, st.composer.Cursor = "abc", 3
	st.releaseRosterFocusForEdit("abc", 3)
	if !st.agentRosterFocused {
		t.Fatal("a draft that changes nothing must leave the focus alone")
	}
	st.releaseRosterFocusForEdit("abc", 1)
	if st.agentRosterFocused {
		t.Fatal("moving the composer's caret must hand the keyboard back")
	}

	st = &streamState{agentRosterFocused: true}
	st.appendPaste("pasted")
	if st.agentRosterFocused {
		t.Fatal("a paste must hand the keyboard back to the composer")
	}
}

func rosterFocusFixture() AgentRosterSnapshot {
	return AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "explore", Status: "running", Title: "map the approval flow"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", Title: "check the sandbox profile"},
	}}
}

// Entering a subagent's view — whichever way — puts the keyboard on that
// agent's row of the roster: the > on it, its hint beside it, and no caret in
// the composer. Leaving for the conversation, or entering a view whose row has
// left the roster, forces nothing.
func TestEnteringASubagentViewPutsTheKeyboardOnItsRosterRow(t *testing.T) {
	r := NewRenderer(io.Discard, io.Discard)
	r.viewportMode = true
	r.ensurePerAgentVM("task-a").append(Frame{Kind: FrameAssistant, Content: "a", AgentID: "task-a", Final: true})
	r.ensurePerAgentVM("finished").append(Frame{Kind: FrameAssistant, Content: "f", AgentID: "finished", Final: true})
	roster := rosterFocusFixture()
	st := &streamState{session: &fakeSession{}, sessionID: "s1", agentRoster: roster}

	st.syncComposerToView(r)
	if st.agentRosterFocused {
		t.Fatal("the conversation's own view must leave the keyboard in the composer")
	}

	r.SetActiveView("task-a")
	st.syncComposerToView(r)
	if !st.agentRosterFocused {
		t.Fatal("entering a subagent's view must put the keyboard on the roster")
	}
	if row, ok := r.RosterCursorRow(roster); !ok || row.ID != "task-a" {
		t.Fatalf("the roster cursor is on %#v, want the subagent whose view is open", row)
	}
	block := r.buildComposerBlock(ComposerRenderState{Text: "", Cursor: ptrInt(0), AgentRoster: roster, RosterFocused: st.agentRosterFocused}, 100)
	painted := stripANSI(strings.Join(block.lines, "\n"))
	if !strings.Contains(painted, "> explore") || !strings.Contains(painted, agentRosterSubagentHint) {
		t.Fatalf("the focused row must carry the > and its hint:\n%s", painted)
	}
	if block.cursorRow >= 0 {
		t.Fatalf("the composer shows a caret (row %d) while the roster holds the keyboard", block.cursorRow)
	}

	// Back in the conversation the focus is not forced either way.
	st.agentRosterFocused = false
	r.SetActiveView("")
	st.syncComposerToView(r)
	if st.agentRosterFocused {
		t.Fatal("returning to the conversation must not take the keyboard to the roster")
	}

	// A finished subagent's view, opened from its card, has no row to hold it.
	r.SetActiveView("finished")
	st.syncComposerToView(r)
	if st.agentRosterFocused {
		t.Fatal("a view with no roster row must leave the keyboard in the composer")
	}
}

// The path the user takes: a click on a subagent's card in the conversation.
// The click only reaches the renderer, which carries the roster cursor onto the
// view; the keyboard follows it in the same step, with the composer repainted
// for the new view, instead of waiting for a ↓ or the next key.
func TestClickingASubagentCardPutsTheKeyboardOnItsRosterRow(t *testing.T) {
	r := NewRenderer(io.Discard, io.Discard)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	roster := rosterFocusFixture()
	st := &streamState{session: &fakeSession{}, sessionID: "s1", agentRoster: roster}
	st.syncComposerToView(r)

	st.handleMouse(r, inputEvent{kind: inputEventMouseClick, mouseRow: rowOfPrimaryText(t, r, "check the sandbox profile")})
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}
	if !st.agentRosterFocused {
		t.Fatal("the click opened the subagent's view but left the keyboard in the composer")
	}
	r.mu.Lock()
	repainted := r.composerState.RosterFocused
	r.mu.Unlock()
	if !repainted {
		t.Fatal("the composer was not repainted with the roster focused after the click")
	}

	// A click that does not change the view leaves the keyboard where it is.
	st.agentRosterFocused = false
	st.handleMouse(r, inputEvent{kind: inputEventMouseMove, mouseCol: 3, mouseRow: 3})
	if st.agentRosterFocused {
		t.Fatal("a mouse move must not move the keyboard")
	}
}

// With the keyboard on the roster only an empty Enter (open the row) and "x"
// (stop it) are the roster's; anything else submitted is a message for the view
// on screen. That matters on entering a subagent's view, where the draft the
// view kept is seeded into the reader and Enter sends it with the roster focused.
func TestRosterOwnsOnlyEmptyEnterAndX(t *testing.T) {
	st := &streamState{agentRosterFocused: true}
	for line, want := range map[string]bool{"": true, "  ": true, "x": true, " X ": true, "hello": false, "x-ray": false, "xx": false} {
		if got := st.rosterOwnsLine(line); got != want {
			t.Errorf("focused, line %q: roster owns it = %v, want %v", line, got, want)
		}
	}
	st.agentRosterFocused = false
	for _, line := range []string{"", "x", "hello"} {
		if st.rosterOwnsLine(line) {
			t.Errorf("unfocused, line %q: the roster must own nothing", line)
		}
	}
}

// run.go's TransportRetryMsg branch withdraws the dead stream's live blocks
// for BOTH notices, so the exhaustion timeline — whose only notice after the
// final dead attempt is the Cleared one — leaves the sealed history alone in
// the view, the same way a mid-turn retry does.
func TestClearedTransportRetryWithdrawsTheFinalDeadAttempt(t *testing.T) {
	tracker := NewTracker()
	var reducer Reducer
	reducer.WithTracker(tracker)
	renderer := &Renderer{}
	renderer.vm.append(Frame{Kind: FrameThinking, Content: "sealed thought", Final: true})
	// The final dead attempt's partial, streamed after the last retry was
	// announced; only the deferred Cleared notice follows it.
	renderer.vm.append(Frame{Kind: FrameAssistant, Content: "partial answer that never"})

	m := TransportRetryMsg{Retry: 2, Total: 2, Cleared: true}
	// The run.go loop, gate for gate: reduce first, then withdraw.
	reducer.Reduce(m)
	if !m.turn.isWithdrawn() && renderer != nil {
		renderer.WithdrawDeadStreamBlocks(m.AgentID, m.DropFinishedThinking || m.DropAttemptOutput)
	}

	if len(renderer.vm.blocks) != 1 || renderer.vm.blocks[0].frame.Content != "sealed thought" {
		t.Fatalf("view = %+v, want only the sealed block after the cleared notice", renderer.vm.blocks)
	}
	if tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("the cleared notice left the retry status pending")
	}
}

// DropAttemptOutput (with DropFinishedThinking) withdraws finished answer-text
// frames as well as finished thinking frames, stopping at an earlier tool card
// so earlier rounds of the turn stay on screen.
func TestTransportRetryDropAttemptOutputWithdrawsSealedAssistant(t *testing.T) {
	var reducer Reducer
	renderer := &Renderer{}
	renderer.vm.append(Frame{Kind: FrameTool, Title: "shell", Final: true})
	renderer.vm.append(Frame{Kind: FrameThinking, Content: "dead thought", Final: true})
	renderer.vm.append(Frame{Kind: FrameAssistant, Content: "sealed partial text", Final: true})
	renderer.vm.append(Frame{Kind: FrameAssistant, Content: "open partial text"})

	m := TransportRetryMsg{Retry: 1, Total: 3, DropFinishedThinking: true, DropAttemptOutput: true}
	reducer.Reduce(m)
	if !m.turn.isWithdrawn() && renderer != nil {
		renderer.WithdrawDeadStreamBlocks(m.AgentID, m.DropFinishedThinking || m.DropAttemptOutput)
	}
	if len(renderer.vm.blocks) != 1 || renderer.vm.blocks[0].frame.Kind != FrameTool {
		t.Fatalf("view after whole-attempt withdrawal = %+v, want only the earlier tool card", renderer.vm.blocks)
	}
}

// While a retry is pending the Working line is the retry status alone: the
// generic reason, the countdown, and the attempt counter — never the ordinary
// "Working" segments.
func TestWorkingLineShowsRetryStatus(t *testing.T) {
	formatterFor := func(s TransportRetryStatus) transientStatusFormatter {
		return workingStatusFormatter(func() Counters { return Counters{Retry: s} })
	}

	// Attempt 2 of 10 names the failure generically.
	got := formatterFor(TransportRetryStatus{Retry: 2, Total: 10, Deadline: time.Now().Add(8 * time.Second)})(20*time.Second, 0, "")
	if !strings.Contains(got, "Network error Retrying in 8s attempt 2/10") {
		t.Fatalf("retry line = %q, want the generic reason with the countdown and progress", got)
	}
	if strings.Contains(got, "Working") || strings.Contains(got, "esc to interrupt") {
		t.Fatalf("retry line = %q, must not carry the ordinary Working segments", got)
	}

	// Every later attempt — the last one included — keeps the generic reason.
	for _, s := range []TransportRetryStatus{
		{Retry: 3, Total: 10, Deadline: time.Now().Add(8 * time.Second)},
		{Retry: 10, Total: 10, Deadline: time.Now().Add(8 * time.Second)},
		{Retry: 2, Total: 2, Deadline: time.Now().Add(8 * time.Second)},
	} {
		got = formatterFor(s)(20*time.Second, 0, "")
		want := fmt.Sprintf("Network error Retrying in 8s attempt %d/%d", s.Retry, s.Total)
		if !strings.Contains(got, want) {
			t.Fatalf("retry line = %q, want %q", got, want)
		}
	}

	// A failure the provider answered with an HTTP status is named an API
	// error, not a network one — on every attempt.
	for _, retry := range []int{1, 3} {
		got = formatterFor(TransportRetryStatus{Retry: retry, Total: 10, Deadline: time.Now().Add(8 * time.Second), Status: 503})(20*time.Second, 0, "")
		if want := fmt.Sprintf("API error Retrying in 8s attempt %d/10", retry); !strings.Contains(got, want) {
			t.Fatalf("503 retry line = %q, want %q", got, want)
		}
		if strings.Contains(got, "Network error") {
			t.Fatalf("503 retry line = %q, must not read as a network error", got)
		}
	}

	// A deadline that has passed reads 0s until the request produces or fails.
	got = formatterFor(TransportRetryStatus{Retry: 3, Total: 10, Deadline: time.Now().Add(-time.Second)})(20*time.Second, 0, "")
	if !strings.Contains(got, "Retrying in 0s") {
		t.Fatalf("past-deadline retry line = %q, want Retrying in 0s", got)
	}
}

// The countdown's tiers: seconds under a minute (ceilinged), minutes and
// seconds under five, then the largest unit alone.
func TestFormatRetryCountdownTiers(t *testing.T) {
	cases := []struct {
		remaining time.Duration
		want      string
	}{
		{500 * time.Millisecond, "1s"},
		{8 * time.Second, "8s"},
		{59200 * time.Millisecond, "1m 00s"},
		{65 * time.Second, "1m 05s"},
		{6 * time.Minute, "6m"},
		{150 * time.Minute, "2h"},
		{26 * time.Hour, "1d"},
		{-time.Second, "0s"},
	}
	for _, tc := range cases {
		if got := formatRetryCountdown(tc.remaining); got != tc.want {
			t.Fatalf("formatRetryCountdown(%v) = %q, want %q", tc.remaining, got, tc.want)
		}
	}
}

// A subagent's view shows that subagent's own retry; the conversation's
// Working line shows the conversation's — one agent's dead stream is not the
// other's news.
func TestSubagentWorkingLineShowsItsOwnRetry(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("task-1", "exec-1", time.Now())
	tracker.ObserveTransportRetry("task-1", 1, 10, 8*time.Second, 0)

	conversation := workingStatusFormatter(tracker.SnapshotActiveRun)
	sub := agentWorkingStatusFormatter(tracker.SnapshotAgentRun)(time.Second, 0, "task-1")
	if !strings.Contains(sub, "Retrying in 8s attempt 1/10") {
		t.Fatalf("subagent working line = %q, want its own retry status", sub)
	}
	if strings.Contains(sub, "Working (") {
		t.Fatalf("subagent working line = %q, must be the retry status alone", sub)
	}
	conv := conversation(time.Second, 0, "")
	if !strings.Contains(conv, "Working (") || strings.Contains(conv, "Retrying in") {
		t.Fatalf("conversation working line = %q, want the ordinary line with no retry status", conv)
	}
}

// A subagent's Working line says nothing about its execution's first-token
// wait — measured or not, the terminal no longer shows the figure — while the
// tracker keeps the first wait it measured.
func TestSubagentWorkingLineOmitsFirstToken(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("task-ft", "exec-ft", time.Now())
	tracker.ObserveAgentFirstToken("task-ft", 1200*time.Millisecond)
	// A resumed attempt's later, shorter wait does not overwrite the first —
	// the same once rule the conversation's run keeps.
	tracker.ObserveAgentFirstToken("task-ft", 300*time.Millisecond)
	tracker.ObserveAgent("task-silent", "exec-silent", time.Now())

	formatter := agentWorkingStatusFormatter(tracker.SnapshotAgentRun)
	sub := formatter(time.Second, 0, "task-ft")
	if strings.Contains(sub, "first token") {
		t.Fatalf("subagent working line = %q, must show no first-token wait", sub)
	}
	silent := formatter(time.Second, 0, "task-silent")
	if strings.Contains(silent, "first token") {
		t.Fatalf("silent subagent working line = %q, must show no first-token wait", silent)
	}
	if snap, _ := tracker.SnapshotAgentRun("task-ft"); snap.Counters.FirstToken != 1200*time.Millisecond {
		t.Fatalf("agent first token = %v, want the first measured 1.2s kept", snap.Counters.FirstToken)
	}
}

// paintedComposer is the composer block as the terminal would show it, ANSI
// stripped: the status line it carries is the one resolved for the view on
// screen.
func paintedComposer(r *Renderer) string {
	cursor := 0
	return stripANSI(strings.Join(r.buildComposerBlock(ComposerRenderState{Cursor: &cursor}, 120).lines, "\n"))
}

// The owner's report (2026-11-17), at the mechanism: the conversation's turn
// ends while a subagent is still running, and that subagent's view keeps its own
// Working line. The two lines are two sources whose lifetimes are their own, so
// the turn's ending — which finishes the conversation's line and appends its
// "Worked for" frame — cannot take the subagent's away.
func TestSubagentWorkingLineSurvivesMainRunEnd(t *testing.T) {
	const agentID = "subagent-survives"
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	r := NewRenderer(nil, nil)
	var line agentWorkingLine

	// The turn starts: the conversation's own source, installed the way
	// runTurnWithDispatch installs it.
	red.Reduce(RunStartedMsg{RunID: "run-1"})
	stopTurn := r.StartTimedTransientStatus(transientSourceWorking, workingStatusFormatter(tracker.SnapshotActiveRun))
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			stopTurn("")
		}
	}
	defer func() {
		stop()
		r.FinishTransientStatus(transientSourceWorking)
	}()

	// A subagent is dispatched mid-turn: its own line starts, from its own
	// lifecycle, without the turn telling it to.
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "probe", Timestamp: time.Now()})
	line.sync(r, tracker)
	require.Eventually(t, func() bool {
		return r.TransientStatusSourceLive(transientSourceAgentWorking)
	}, 2*time.Second, 5*time.Millisecond, "a running subagent must own its view's status line")

	r.setActiveViewLocked(agentID)
	if got := paintedComposer(r); !strings.Contains(got, "Working (") {
		t.Fatalf("precondition: the subagent's view has no working line while the turn runs:\n%s", got)
	}

	// The turn ends: the handler finishes the conversation's source and appends
	// the persistent "Worked for" frame, then the turn's defers stop its clock
	// and finish it once more.
	ev := red.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true})
	if ev.WorkedStatus == "" {
		t.Fatal("the turn's end produced no WorkedStatus")
	}
	r.FinishTransientStatus(transientSourceWorking)
	r.RenderFrame(Frame{Kind: FrameStatus, Title: ev.WorkedStatus, Final: true})
	stop()
	r.FinishTransientStatus(transientSourceWorking)

	if snap, ok := tracker.SnapshotAgentRun(agentID); !ok || snap.Ended {
		t.Fatalf("the subagent should still be running: ok=%t snap=%+v", ok, snap)
	}
	if got := paintedComposer(r); !strings.Contains(got, "Working (") {
		t.Fatalf("the subagent's view lost its Working line when the turn ended:\n%s", got)
	}
	// The conversation's own view says nothing: its run is over.
	r.setActiveViewLocked("")
	if got := paintedComposer(r); strings.Contains(got, "Working (") {
		t.Fatalf("the conversation shows a working line after its turn ended:\n%s", got)
	}
}

// A subagent the user paused shows no line while it waits, and the line comes
// back when a delivered message resumes it — with the conversation idle, since
// nothing else would install one between turns.
func TestSubagentWorkingLineResumesAfterPauseWhileMainIdle(t *testing.T) {
	const agentID = "subagent-pause"
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	r := NewRenderer(nil, nil)
	var line agentWorkingLine
	defer func() { line.sync(r, NewTracker()) }()

	r.setActiveViewLocked(agentID)
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "probe", Timestamp: time.Now()})
	line.sync(r, tracker)
	require.Eventually(t, func() bool {
		return r.TransientStatusSourceLive(transientSourceAgentWorking)
	}, 2*time.Second, 5*time.Millisecond, "a running subagent must own its view's status line")
	if got := paintedComposer(r); !strings.Contains(got, "Working (") {
		t.Fatalf("the subagent's view has no working line while it runs:\n%s", got)
	}

	red.Reduce(SubagentPausedMsg{AgentID: agentID, RunID: "run-1"})
	line.sync(r, tracker)
	if r.TransientStatusSourceLive(transientSourceAgentWorking) {
		t.Fatal("a paused subagent keeps a live working line")
	}
	if got := paintedComposer(r); strings.Contains(got, "Working (") {
		t.Fatalf("a paused subagent's view still shows a working line:\n%s", got)
	}

	red.Reduce(SubagentInputDeliveredMsg{AgentID: agentID, RunID: "run-1", Text: "go on"})
	line.sync(r, tracker)
	require.Eventually(t, func() bool {
		return r.TransientStatusSourceLive(transientSourceAgentWorking)
	}, 2*time.Second, 5*time.Millisecond, "a resumed subagent must get its working line back")
	if got := paintedComposer(r); !strings.Contains(got, "Working (") {
		t.Fatalf("a resumed subagent's view shows no working line:\n%s", got)
	}
}

// The subagents' line lives exactly as long as some subagent is running: the
// first one ending leaves it alone, the last one ending stops its clock, so an
// idle conversation carries no ticking source.
func TestAgentWorkingSourceStopsWhenLastSubagentEnds(t *testing.T) {
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	r := NewRenderer(nil, nil)
	var line agentWorkingLine
	defer func() { line.sync(r, NewTracker()) }()

	started := time.Now()
	for _, id := range []string{"agent-a", "agent-b"} {
		red.Reduce(SubagentSpawnedMsg{AgentID: id, AgentType: "general-purpose", TaskID: id, Task: "probe", Timestamp: started})
	}
	line.sync(r, tracker)
	require.Eventually(t, func() bool {
		return r.TransientStatusSourceLive(transientSourceAgentWorking)
	}, 2*time.Second, 5*time.Millisecond, "running subagents must own their status line")

	red.Reduce(SubagentEndedMsg{AgentID: "agent-a", AgentType: "general-purpose", TaskID: "agent-a", Status: "ok", Timestamp: started.Add(time.Second)})
	line.sync(r, tracker)
	if !r.TransientStatusSourceLive(transientSourceAgentWorking) {
		t.Fatal("the line stopped while a second subagent was still running")
	}

	red.Reduce(SubagentEndedMsg{AgentID: "agent-b", AgentType: "general-purpose", TaskID: "agent-b", Status: "ok", Timestamp: started.Add(2 * time.Second)})
	line.sync(r, tracker)
	if r.TransientStatusSourceLive(transientSourceAgentWorking) {
		t.Fatal("the subagents' line outlived the last subagent")
	}
}

// The conversation says nothing about subagents running behind it: with the
// turn over, only their own views carry a working line.
func TestMainViewShowsNoWorkingLineWhileOnlySubagentsRun(t *testing.T) {
	const agentID = "subagent-background"
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	r := NewRenderer(nil, nil)
	var line agentWorkingLine
	defer func() { line.sync(r, NewTracker()) }()

	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "probe", Timestamp: time.Now()})
	line.sync(r, tracker)
	require.Eventually(t, func() bool {
		return r.TransientStatusSourceLive(transientSourceAgentWorking)
	}, 2*time.Second, 5*time.Millisecond, "a running subagent must own its view's status line")

	if got := paintedComposer(r); strings.Contains(got, "Working (") {
		t.Fatalf("the conversation shows a working line for a subagent's run:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	if got := paintedComposer(r); !strings.Contains(got, "Working (") {
		t.Fatalf("the subagent's view lost the line that belongs to it:\n%s", got)
	}
}

// batchTypeSession is a surface session that answers one conversation's frozen
// project type, the way the real surface reads it from the store.
type batchTypeSession struct {
	*fakeSession
	types map[string]string
}

func (s *batchTypeSession) SessionProjectType(sessionID string) string {
	if projectType := s.types[sessionID]; projectType != "" {
		return projectType
	}
	return statepkg.ProjectTypeCoding
}

// batchProjectSession is a launch project that is a batch project, with the
// execution the viewer opens with.
type batchProjectSession struct {
	*batchTypeSession
	latest string
}

func (s *batchProjectSession) BatchProject(context.Context) bool { return true }

func (s *batchProjectSession) LatestBatchExecution(context.Context) string { return s.latest }

// The mode hotkey does not move a batch execution: nobody is watching it to
// answer a plan approval, so the key says the mode is fixed and leaves the
// stored mode alone.
func TestBatchHotkeyDoesNotSwitchMode(t *testing.T) {
	home := t.TempDir()
	session := &batchTypeSession{
		fakeSession: &fakeSession{},
		types:       map[string]string{"s1": statepkg.ProjectTypeBatch},
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}

	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
		t.Fatal("expected the hotkey to be handled")
	}
	if got := rendererFrameContents(renderer); len(got) != 1 || got[0] != "The mode is fixed in batch projects." {
		t.Fatalf("frames = %q, want the fixed-mode notice", got)
	}
	st, err := statepkg.Get(home, "s1")
	if err != nil {
		t.Fatalf("state.Get: %v", err)
	}
	if st.Mode == statepkg.ModePlan {
		t.Fatalf("a batch execution's mode moved to %q", st.Mode)
	}
}

// A batch project's terminal opens on the newest execution — the latest
// execution of the most recently updated task — through the same switch
// /resume performs, and turns read-only with it.
func TestBatchLaunchOpensLatestExecution(t *testing.T) {
	home := t.TempDir()
	session := &batchProjectSession{
		batchTypeSession: &batchTypeSession{
			fakeSession: &fakeSession{},
			types:       map[string]string{"batch-exec-1": statepkg.ProjectTypeBatch},
		},
		latest: "batch-exec-1",
	}
	state := &streamState{sessionID: "fresh-1", session: session, home: home, workspaceRoot: home}
	renderer := NewRenderer(io.Discard, io.Discard)
	cmds := newCommandController(session, renderer, nil, nil, home)

	if !openLatestBatchExecution(context.Background(), session, cmds, renderer, state, NewTracker()) {
		t.Fatal("a batch project with a task must open its latest execution")
	}
	if state.sessionID != "batch-exec-1" {
		t.Fatalf("session on screen = %q, want the latest execution", state.sessionID)
	}
	renderer.mu.Lock()
	readOnly := renderer.batchReadOnly
	renderer.mu.Unlock()
	if !readOnly {
		t.Fatal("the viewer must switch the footer to read-only")
	}

	// A batch project with nothing in it keeps the launch conversation and says
	// why the screen stays empty.
	empty := &batchProjectSession{batchTypeSession: &batchTypeSession{fakeSession: &fakeSession{}}}
	emptyState := &streamState{sessionID: "fresh-2", session: empty, home: home, workspaceRoot: home}
	emptyRenderer := NewRenderer(io.Discard, io.Discard)
	emptyCmds := newCommandController(empty, emptyRenderer, nil, nil, home)
	if openLatestBatchExecution(context.Background(), empty, emptyCmds, emptyRenderer, emptyState, NewTracker()) {
		t.Fatal("there is nothing to open in an empty batch project")
	}
	if emptyState.sessionID != "fresh-2" {
		t.Fatalf("session on screen = %q, want the launch conversation", emptyState.sessionID)
	}
	// The empty state says where a task comes from: this screen only replays
	// executions, it never creates one (plans/216 §3.4).
	if got := rendererFrameContents(emptyRenderer); len(got) != 1 || !strings.HasPrefix(got[0], "No tasks yet in this batch project. Create one in the web project space") {
		t.Fatalf("frames = %q, want the empty-project notice", got)
	}
}

// rendererFrameContents is what the terminal has been told, block by block, in
// the order it will paint them.
func rendererFrameContents(r *Renderer) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.vm.blocks))
	for _, block := range r.vm.blocks {
		if block != nil {
			out = append(out, block.frame.Content)
		}
	}
	return out
}

// A slash line typed in a batch execution never reaches the terminal's own
// command handlers: only the whitelisted ones act, and /continue is left to the
// submission path, which is what admits and starts the turn.
func TestBatchSlashLineOnlyObeysTheWhitelist(t *testing.T) {
	home := t.TempDir()
	session := &batchTypeSession{
		fakeSession: &fakeSession{},
		types:       map[string]string{"s1": statepkg.ProjectTypeBatch},
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	cmds := newCommandController(session, renderer, nil, nil, home)

	for _, refused := range []string{"/plan write it", "/model", "/permissions", "/new", "/some-skill"} {
		handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, refused, ComposerSubmission{})
		if !handled {
			t.Fatalf("%s was not handled", refused)
		}
		contents := rendererFrameContents(renderer)
		if len(contents) == 0 || contents[len(contents)-1] != batchReadOnlyNotice {
			t.Fatalf("%s answered %q, want the read-only notice", refused, contents)
		}
	}

	// /compact has a dispatcher of its own — the one that keeps the event loop
	// alive while it runs — so it is asked the same question there.
	handled, _, _, _ := dispatchCancelableStreamSlashCommand(context.Background(), nil, nil, nil, nil, cmds, renderer, NewTracker(), state, "/compact", ComposerSubmission{})
	if !handled {
		t.Fatal("/compact was not handled")
	}
	if contents := rendererFrameContents(renderer); contents[len(contents)-1] != batchReadOnlyNotice {
		t.Fatalf("/compact answered %q, want the read-only notice", contents)
	}

	// /continue is a turn: the dispatcher declines it so the submission reaches
	// the surface, which admits it against the execution.
	if handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/continue", ComposerSubmission{}); handled {
		t.Fatal("/continue must fall through to the submission path")
	}
}

// /project is one of the few commands a batch execution may still run: the type
// is visible and changeable from the read-only viewer, which is how a terminal
// left in a batch project gets out of it (owner 2026-11-25, decision 2).
func TestBatchViewerAdmitsProject(t *testing.T) {
	home := t.TempDir()
	session := &batchTypeSession{
		fakeSession: &fakeSession{},
		types:       map[string]string{"s1": statepkg.ProjectTypeBatch},
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	cmds := newCommandController(session, renderer, nil, nil, home)

	handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/project", ComposerSubmission{})
	if !handled {
		t.Fatal("/project must be answered, not refused by the read-only rule")
	}
	for _, content := range rendererFrameContents(renderer) {
		if content == batchReadOnlyNotice {
			t.Fatal("/project hit the read-only notice")
		}
	}
	if !batchViewerCommands["project"] {
		t.Fatal("/project must be in the viewer's whitelist")
	}
}

// With no sandbox the terminal has no approval preset to offer, so /permissions
// is answered the way any other command this surface does not have is — it
// never reaches the preset picker (owner 2026-10-31, plan 215 §3.4).
func TestPermissionsLineAnswersAsAnUnknownCommandWithoutASandbox(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	home := t.TempDir()
	session := &fakeSession{}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	cmds := newCommandController(session, renderer, nil, nil, home)

	if handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/permissions", ComposerSubmission{}); !handled {
		t.Fatal("/permissions must be answered, not sent to the model")
	}
	if len(session.permissionCalls) != 0 {
		t.Fatalf("the preset picker ran: %v", session.permissionCalls)
	}
	contents := rendererFrameContents(renderer)
	if len(contents) == 0 || !strings.Contains(contents[len(contents)-1], "There is no /permissions") {
		t.Fatalf("/permissions answered %q, want the unknown-command sentence", contents)
	}
}

func TestComposerSubmissionCarriesInlineSkillReferences(t *testing.T) {
	registerTUISkills(t, "improve", "audit")
	draft := "看下 /improve 和 /audit"
	state := &streamState{sessionID: "s1"}
	state.composer.DraftText = draft
	state.composer.Cursor = len([]rune(draft))
	sub, ok := state.submissionFromCurrentDraft()
	if !ok {
		t.Fatal("submissionFromCurrentDraft returned false")
	}
	if sub.Text != draft {
		t.Fatalf("submission Text = %q, want original %q", sub.Text, draft)
	}
	var names []string
	for _, sel := range sub.Skills {
		names = append(names, sel.Name)
	}
	if !reflect.DeepEqual(names, []string{"improve", "audit"}) {
		t.Fatalf("Skills names = %v, want [improve audit]", names)
	}
}

func TestApplySlashOutcomeCarriesEveryOutcomeSkill(t *testing.T) {
	state := &streamState{sessionID: "s1"}
	outcome := SlashOutcome{
		Handled: true, ShouldContinueRun: true, ContinueInput: "combined prompt",
		SkillName: "a", SkillPath: "/a",
		Skills: []turn.SkillSelection{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}},
	}
	handled, continueRun, sub, _ := applySlashOutcome(context.Background(), nil, nil, nil, state, "a", "/a combined prompt", ComposerSubmission{}, outcome)
	if !handled || !continueRun {
		t.Fatalf("handled=%v continueRun=%v, want true/true", handled, continueRun)
	}
	if sub.SkillName != "a" || sub.SkillPath != "/a" {
		t.Fatalf("single pair = %q/%q, want a /a", sub.SkillName, sub.SkillPath)
	}
	if !reflect.DeepEqual(sub.Skills, []turn.SkillSelection{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}}) {
		t.Fatalf("Skills = %#v, want both a and b in order", sub.Skills)
	}
}

func TestQueueInputCarriesEverySkill(t *testing.T) {
	sub := ComposerSubmission{
		Text: "prompt", DisplayText: "/a prompt", Parts: []llm.ContentPart{llm.Text("prompt")},
		SkillName: "a", SkillPath: "/a",
		Skills: []turn.SkillSelection{{Name: "a", Path: "/a"}, {Name: "A", Path: "/dup"}, {Name: "b", Path: "/b"}, {Name: " ", Path: "/skip"}},
	}
	in := queueInput(sub)
	if !reflect.DeepEqual(in.Skills, []runpkg.SkillSelection{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}}) {
		t.Fatalf("queueInput Skills = %#v, want deduplicated [a b]", in.Skills)
	}
	if in.SkillName != "a" || in.SkillPath != "/a" {
		t.Fatalf("legacy pair = %q/%q, want a /a", in.SkillName, in.SkillPath)
	}
}

func TestMergeComposerSubmissionsUnionsSkillsInOrder(t *testing.T) {
	items := []ComposerSubmission{
		{
			Text: "one", DisplayText: "one", GoalObjective: "goal-one", SkillName: "first", SkillPath: "/first",
			Skills: []turn.SkillSelection{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}},
		},
		{
			Text: "two", DisplayText: "two", GoalObjective: "goal-two", SkillName: "second", SkillPath: "/second",
			Skills: []turn.SkillSelection{{Name: "B", Path: "/other-b"}, {Name: "c", Path: "/c"}},
		},
	}
	merged := mergeComposerSubmissions(items)
	want := []turn.SkillSelection{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}, {Name: "c", Path: "/c"}}
	if !reflect.DeepEqual(merged.Skills, want) {
		t.Fatalf("merged Skills = %#v, want %#v", merged.Skills, want)
	}
	if merged.GoalObjective != "goal-one" || merged.SkillName != "first" || merged.SkillPath != "/first" {
		t.Fatalf("merged legacy fields = goal:%q skill:%q/%q", merged.GoalObjective, merged.SkillName, merged.SkillPath)
	}
}

// TestApplySlashOutcomeCarriesDraftImageAttachments pins the field bug: an
// image attached to a slash-command draft must become part of the turn the
// command continues into, and the model text must not keep the composer chip.
func TestApplySlashOutcomeCarriesDraftImageAttachments(t *testing.T) {
	img := newTestPNG(t)
	state := &streamState{sessionID: "s1"}
	outcome := SlashOutcome{ShouldContinueRun: true, ContinueInput: "如截图所示[Image #1] 定位根因"}
	handled, continueRun, sub, _ := applySlashOutcome(
		context.Background(), nil, nil, nil, state, "improve",
		"/improve 如截图所示[Image #1] 定位根因",
		ComposerSubmission{Attachments: []InputAttachment{{Path: img, Label: "shot.png"}}},
		outcome,
	)
	if !handled || !continueRun {
		t.Fatalf("handled=%v continueRun=%v, want true/true", handled, continueRun)
	}
	if len(sub.Attachments) != 1 || sub.Attachments[0].Path != img {
		t.Fatalf("attachments = %+v, want the draft's one image", sub.Attachments)
	}
	if len(sub.Parts) < 2 {
		t.Fatalf("parts = %+v, want a text part and an image part", sub.Parts)
	}
	if text := llm.TextContent(sub.Parts...); strings.Contains(text, "[Image #1]") {
		t.Fatalf("model text = %q, the composer chip must be stripped", text)
	}
	// The transcript still shows the command the user typed, chip included.
	if sub.DisplayText != "/improve 如截图所示[Image #1] 定位根因" {
		t.Fatalf("display text = %q, want the raw command", sub.DisplayText)
	}
	if sub.RawInput != "/improve 如截图所示[Image #1] 定位根因" {
		t.Fatalf("raw input = %q, want the raw command", sub.RawInput)
	}
}

// A slash command submitted with nothing attached keeps exactly the turn it
// built before attachments were threaded through the doors.
func TestApplySlashOutcomeWithoutAttachmentsUnchanged(t *testing.T) {
	state := &streamState{sessionID: "s1"}
	outcome := SlashOutcome{Handled: true, ShouldContinueRun: true, ContinueInput: "review this diff"}
	handled, continueRun, sub, _ := applySlashOutcome(
		context.Background(), nil, nil, nil, state, "review",
		"/review review this diff", ComposerSubmission{}, outcome,
	)
	if !handled || !continueRun {
		t.Fatalf("handled=%v continueRun=%v, want true/true", handled, continueRun)
	}
	if sub.Text != "review this diff" || sub.DisplayText != "/review review this diff" {
		t.Fatalf("submission = %+v, want the expanded prompt and the raw line", sub)
	}
	if len(sub.Attachments) != 0 {
		t.Fatalf("attachments = %+v, want none", sub.Attachments)
	}
	if len(sub.Parts) != 1 || sub.Parts[0].Type != llm.ContentTypeText || sub.Parts[0].Text != "review this diff" {
		t.Fatalf("parts = %+v, want the one text part", sub.Parts)
	}
}

// TestFollowUpRendersAfterPreviousTurnWorkedForLine pins the transcript order
// at a completed boundary with a queued follow-up: the turn that just ended
// closes with its "Worked for" line, and only then does the follow-up the
// boundary released open the next turn as a "you" row.
//
// The dispatch path is the production one: the session's notifications go
// through event.Queue, whose pump goroutine forwards them to the consumer
// channel asynchronously, while DispatchSurfaceTurn returns on errCh the
// moment it has pushed RunEndedMsg. Without the barrier the run loop's last
// drain polls the channel once, finds it empty with the pump still holding
// the turn's notifications, and hands the turn over — the loop then draws the
// follow-up's row first and the previous turn's "Worked for" line after it
// (reproduced 5/5 before the barrier). The barrier is wired here the way
// Run() wires it: the queue's pending count is what the drain waits out.
func TestFollowUpRendersAfterPreviousTurnWorkedForLine(t *testing.T) {
	notifyQ := event.New[any]()
	notifyCh := notifyQ.Start(context.Background())
	session := &fakeSession{}
	// The fake has no dispatcher worker of its own: its notify pushes
	// straight onto the queue, so the flush half of the barrier is a no-op
	// and only the queue's idle signal is needed to wait the pump out.
	session.notify = func(m any) { notifyQ.Push(m) }
	state := &streamState{sessionID: "s1", session: session, idleNotifications: notifyQ.Idle}
	session.enqueueFollowUp("s1", mustComposerSubmission("the queued follow-up"))

	tracker := NewTracker()
	var reducer Reducer
	reducer.WithTracker(tracker)
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	processNotify := func(m any) {
		ev := reducer.Reduce(m)
		for _, frame := range ev.Frames {
			renderer.RenderFrame(frame)
		}
		if ev.WorkedStatus != "" {
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: ev.WorkedStatus, Final: true})
		}
	}
	sigCh := make(chan os.Signal)
	events := make(chan inputEvent)
	var worked string

	// The main loop's shape (run.go): the turn runs, then the boundary
	// releases the follow-up and the loop runs it as the next turn.
	disposition, err := executeComposerSubmission(context.Background(), sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, mustComposerSubmission("the first turn"), nil, nil, false, &worked)
	if err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if disposition != runTurnCompleted {
		t.Fatalf("first turn disposition = %q, want %q", disposition, runTurnCompleted)
	}
	// The barrier's contract, checked where it matters: by the time the loop
	// holds the turn's disposition, nothing of that turn is still in flight,
	// so the "Worked for" line is already on screen.
	if !queueIdle(notifyQ.Idle()) {
		t.Fatal("the finished turn's notifications were still in flight when the loop took its disposition")
	}
	if !hasWorkedForBlock(renderer) {
		t.Fatalf("the finished turn's \"Worked for\" line was not rendered before the next turn: %#v", renderer.vm.blocks)
	}
	next, ok := nextAutomaticSubmission(state, disposition)
	if !ok {
		t.Fatal("the queued follow-up was not released at the completed boundary")
	}
	if _, err := executeComposerSubmission(context.Background(), sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, next, nil, nil, true, &worked); err != nil {
		t.Fatalf("follow-up turn: %v", err)
	}
	drainNotifications(notifyCh, processNotify)

	workedIdx, followUpIdx := -1, -1
	for i, block := range renderer.vm.blocks {
		switch {
		case block.frame.Kind == FrameStatus && strings.HasPrefix(block.frame.Title, "Worked for "):
			if workedIdx < 0 {
				workedIdx = i
			}
		case block.frame.Kind == FrameUser && block.frame.Content == "the queued follow-up":
			if followUpIdx < 0 {
				followUpIdx = i
			}
		}
	}
	if workedIdx < 0 {
		t.Fatalf("no \"Worked for\" line was rendered: %#v", renderer.vm.blocks)
	}
	if followUpIdx < 0 {
		t.Fatalf("the follow-up was not rendered as a user row: %#v", renderer.vm.blocks)
	}
	if workedIdx > followUpIdx {
		t.Fatalf("the follow-up (block %d) was rendered above the previous turn's \"Worked for\" line (block %d): %#v", followUpIdx, workedIdx, renderer.vm.blocks)
	}
}

// hasWorkedForBlock reports whether the transcript already holds a "Worked
// for" status row.
func hasWorkedForBlock(renderer *Renderer) bool {
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameStatus && strings.HasPrefix(block.frame.Title, "Worked for ") {
			return true
		}
	}
	return false
}

// backgroundSelector is the picker /peers opens and the confirmation /exit
// asks (plan 469): it scripts the rich page's answers and the
// confirmation's.
type backgroundSelector struct {
	stubSelector
	// actionResults are the rich page's answers, one per open.
	actionResults []ActionResult
	actionIdx     int
	// richItems records what each rich page was shown.
	richItems [][]SelectItem
	// actionOpts records the footer actions each rich page was armed with.
	actionOpts []ActionOptions
	// confirmLabel, confirmValue and confirmOK are what the confirmation
	// answers.
	confirmLabel string
	confirmValue bool
	confirmOK    bool
}

func (s *backgroundSelector) SelectRichActions(_ string, items []SelectItem, _ int, opts ActionOptions) (ActionResult, error) {
	s.richItems = append(s.richItems, items)
	s.actionOpts = append(s.actionOpts, opts)
	if s.actionIdx >= len(s.actionResults) {
		return ActionResult{Row: -1}, nil
	}
	res := s.actionResults[s.actionIdx]
	s.actionIdx++
	return res, nil
}

func (s *backgroundSelector) Confirm(label string, _ bool) (bool, bool, error) {
	s.confirmLabel = label
	return s.confirmValue, s.confirmOK, nil
}

// InputActions completes the action-bearing selector: /peers and /exit ask
// no editor, so the editor answers nothing.
func (s *backgroundSelector) InputActions(string, string, ActionOptions) (InputResult, error) {
	return InputResult{}, nil
}

// The terminal drives /memories, /migrate and /rewind itself, before the
// engine is consulted. They act on the conversation's own history and
// configuration, so they are held to the engine's during-run gate: the same
// sentence, word for word, and the local handler never runs (plan 469).
func TestLocalSlashCommandsAreRefusedWhileTheConversationIsBusy(t *testing.T) {
	for _, cmd := range []string{"memories", "migrate", "rewind"} {
		t.Run(cmd, func(t *testing.T) {
			session := &fakeSession{busySessions: map[string]bool{"s1": true}}
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			renderer.EnableViewportMode()
			t.Cleanup(renderer.DisableViewportMode)
			cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
			state := &streamState{sessionID: "s1", session: session}

			handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/"+cmd, ComposerSubmission{})
			if !handled {
				t.Fatalf("/%s must be answered by the terminal", cmd)
			}
			if len(renderer.vm.blocks) != 1 {
				t.Fatalf("/%s drew %d frames, want only the refusal: %#v", cmd, len(renderer.vm.blocks), renderer.vm.blocks)
			}
			frame := renderer.vm.blocks[0].frame
			want := "/" + cmd + " is unavailable while a task is running."
			if frame.Content != want {
				t.Fatalf("/%s answered %q want %q", cmd, frame.Content, want)
			}
		})
	}
}

// A conversation with no task running keeps these commands: the gate is the
// engine's, and the terminal does not invent one.
func TestLocalSlashCommandsRunWhileTheConversationIsIdle(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	state := &streamState{sessionID: "s1", session: session}

	handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/migrate", ComposerSubmission{})
	if !handled {
		t.Fatal("/migrate must be answered by the terminal")
	}
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("/migrate drew %d frames, want its own answer: %#v", len(renderer.vm.blocks), renderer.vm.blocks)
	}
	if frame := renderer.vm.blocks[0].frame; strings.Contains(frame.Content, "is unavailable while a task is running") {
		t.Fatalf("/migrate was refused while idle: %q", frame.Content)
	}
}

// /peers lists the conversations this process is still working on after the
// user left them, and the picker's footer stops the one under the cursor:
// its own run and every subagent it dispatched (plan 469).
func TestPeersListsBackgroundConversationsAndStopsTheSelectedOne(t *testing.T) {
	session := &fakeSession{background: []BackgroundConversation{{
		SessionID: "bg-1",
		Title:     "Old chat",
		Phase:     "running",
		RunID:     "run-bg",
		Subagents: []BackgroundSubagent{{TaskID: "task-1", RunID: "sub-run-1"}},
	}}}
	selector := &backgroundSelector{actionResults: []ActionResult{
		{Row: 0, Action: FooterActionRemove, OK: true},
		{Row: -1},
	}}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")

	if !cmds.handlePeers(context.Background(), "s1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	if len(selector.richItems) == 0 {
		t.Fatal("/peers opened no picker")
	}
	items := selector.richItems[0]
	if len(items) != 1 {
		t.Fatalf("rows=%d want the one background conversation: %+v", len(items), items)
	}
	if items[0].Label != "Old chat" || !strings.Contains(items[0].Description, "running") {
		t.Fatalf("background row=%+v want its title and its phase", items[0])
	}
	if len(selector.actionOpts) == 0 || len(selector.actionOpts[0].FooterActions) != 1 {
		t.Fatalf("footer actions=%+v want the stop action", selector.actionOpts)
	}
	action := selector.actionOpts[0].FooterActions[0]
	if !strings.Contains(action.Label, "Stop") {
		t.Fatalf("footer action label=%q want it to say what it stops", action.Label)
	}
	if action.RowActive == nil || !action.RowActive(0) || action.RowActive(1) {
		t.Fatal("the footer action must serve the background row only")
	}
	session.mu.Lock()
	cancelled := append([]string(nil), session.cancelSessionCalls...)
	query := session.cancelSubagentQuery
	calls := session.cancelSubagentCalls
	session.mu.Unlock()
	if len(cancelled) != 1 || cancelled[0] != "bg-1" {
		t.Fatalf("cancelled conversations=%v want the background one", cancelled)
	}
	if calls != 1 || query.TaskID != "task-1" || query.RunID != "sub-run-1" {
		t.Fatalf("cancelled subagent=%+v calls=%d want the dispatched subagent", query, calls)
	}
}

// Exiting ends this process and every conversation it runs, the background
// ones included, so a background conversation still working is named before
// the app closes — and the exit only happens when the user says so (plan
// 469).
func TestExitAsksBeforeClosingWithABackgroundConversation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		confirm bool
		wantRun bool
	}{
		{name: "the user declines", confirm: false, wantRun: false},
		{name: "the user confirms", confirm: true, wantRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ran []string
			session := &fakeSession{
				background: []BackgroundConversation{{SessionID: "bg-1", Title: "Old chat", Phase: "running"}},
				streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
					ran = append(ran, line)
					return SlashOutcome{Handled: true, ExitRequested: true}, true
				},
			}
			selector := &backgroundSelector{confirmValue: tc.confirm, confirmOK: true}
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			renderer.EnableViewportMode()
			t.Cleanup(renderer.DisableViewportMode)
			cmds := newCommandController(session, renderer, selector, nil, "")
			state := &streamState{sessionID: "s1", session: session}

			handled, _, _, exitRequested := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/exit", ComposerSubmission{})
			if !handled {
				t.Fatal("/exit must be answered by the terminal")
			}
			if !strings.Contains(selector.confirmLabel, "Old chat") || !strings.Contains(selector.confirmLabel, "1 background conversation") {
				t.Fatalf("confirmation label=%q want the background conversation named", selector.confirmLabel)
			}
			if tc.wantRun {
				if len(ran) != 1 || ran[0] != "/exit" {
					t.Fatalf("the engine saw %v want /exit", ran)
				}
				if !exitRequested {
					t.Fatal("/exit did not ask to close")
				}
				return
			}
			if len(ran) != 0 {
				t.Fatalf("the engine saw %v want nothing: the user declined", ran)
			}
			if exitRequested {
				t.Fatal("/exit asked to close although the user declined")
			}
		})
	}
}

// With no background conversation working, /exit closes without a question:
// the confirmation names what would be lost, and nothing is lost here.
func TestExitAsksNothingWithoutABackgroundConversation(t *testing.T) {
	var ran []string
	session := &fakeSession{streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		ran = append(ran, line)
		return SlashOutcome{Handled: true, ExitRequested: true}, true
	}}
	selector := &backgroundSelector{confirmValue: true, confirmOK: true}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")
	state := &streamState{sessionID: "s1", session: session}

	if handled, _, _, exitRequested := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/exit", ComposerSubmission{}); !handled || !exitRequested {
		t.Fatalf("/exit handled=%v exitRequested=%v want both", handled, exitRequested)
	}
	if selector.confirmLabel != "" {
		t.Fatalf("/exit asked %q with nothing to lose", selector.confirmLabel)
	}
	if len(ran) != 1 || ran[0] != "/exit" {
		t.Fatalf("the engine saw %v want /exit", ran)
	}
}

// A conversation the user left keeps running in the background. When that
// turn ends, it must not touch the conversation now on screen: no steer is
// delivered into it, no automatic submission is triggered in it, and its
// composer is left alone (plan 469, Approach H).
func TestTheLeftTurnsEndLeavesTheConversationOnScreenAlone(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	// The user leaves the conversation while its turn is still running.
	if _, _, err := switchStreamSession(context.Background(), state, renderer, NewTracker(), "s2"); err != nil {
		t.Fatalf("switchStreamSession: %v", err)
	}
	// The old turn delivers a steer to the conversation it belongs to, after
	// the user is gone.
	session.enqueueSteer("s1", ComposerSubmission{Text: "old steer", Parts: []llm.ContentPart{llm.Text("old steer")}, DisplayText: "old steer"})

	delivered, _ := state.takeDeliveredSteersForDisplay()
	if len(delivered) != 0 {
		t.Fatalf("the old turn delivered %d steers into the conversation on screen", len(delivered))
	}
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if ok {
		t.Fatalf("the old turn triggered an automatic submission in the conversation on screen: %+v", next)
	}
	if state.composer.DraftText != "" || len(state.composer.Attachments) != 0 || len(state.composer.PendingPastes) != 0 {
		t.Fatalf("the old turn polluted the composer of the conversation on screen: %+v", state.composer)
	}
}

// The roster of the conversation on screen must not carry the subagents of
// the conversation the reader just left. The reducer only ever hears the
// events of the conversation it is looking at, so the row of a subagent that
// is still running in the old conversation would sit on the new roster with
// no end event ever coming to remove it (plan 472).
func TestSwitchStreamSessionDropsTheSubagentsOfTheConversationBeingLeft(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	reducer := &Reducer{}
	reducer.upsertSubagentRoster("agent-a", "explore", "", "", "running", "exec-1")
	state.reducer = reducer

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	if _, _, err := switchStreamSession(context.Background(), state, renderer, NewTracker(), "s2"); err != nil {
		t.Fatalf("switchStreamSession: %v", err)
	}
	// The next lifecycle event of the conversation on screen refreshes the
	// roster from the reducer.
	state.refreshAgentRoster(reducer)
	for _, row := range state.agentRoster.Rows {
		if row.ID == "agent-a" {
			t.Fatalf("the roster of the new conversation carries a subagent of the old one: %#v", state.agentRoster.Rows)
		}
	}
}

// A conversation's subagents that ended long ago are not in the reducer — the
// reducer only tracks what this process dispatched live — so the merge must
// keep the rows the session snapshot brought. Dropping them loses the
// subagents a resumed conversation can still be opened into (plan 472).
func TestMergeAgentRosterKeepsTheSubagentsTheReducerDoesNotHave(t *testing.T) {
	current := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
		{ID: "child-1", Kind: "subagent", Label: "explore", Status: "available", SessionID: "child-1"},
	}}
	got := mergeAgentRoster(current, AgentRosterSnapshot{Rows: []AgentRosterRow{}})
	for _, row := range got.Rows {
		if row.ID == "child-1" {
			return
		}
	}
	t.Fatalf("the merge dropped the finished subagent the session still lists: %#v", got.Rows)
}

// The reducer's row is the live truth about an agent, so the session's row
// for the same agent must not be listed beside it: the roster would show
// one subagent twice (plan 472).
func TestMergeAgentRosterListsALiveSubagentOnce(t *testing.T) {
	// The session's own snapshot: the live subagent as the registry knows it,
	// with the run it is running in.
	current := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
		{ID: "subagent-1", Kind: "subagent", Label: "explore", Status: "running", RunID: "run-1", SessionID: "child-session"},
	}}
	// The reducer's row for the same subagent: the agent, and the run it is
	// running in — the two rows name the same subagent.
	fromReducer := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "task-1", Kind: "subagent", Label: "explore", Status: "running", RunID: "run-1"},
	}}
	got := mergeAgentRoster(current, fromReducer)
	count := 0
	for _, row := range got.Rows {
		if row.Kind == "subagent" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the live subagent is listed %d times, want once: %#v", count, got.Rows)
	}
}

// The reducer's row is the live truth about an agent: when the session's row
// and the reducer's row are the same agent, the reducer's row is the one that
// survives, with the status the reducer knows (plan 472).
func TestMergeAgentRosterPrefersTheReducersRowForTheSameAgent(t *testing.T) {
	current := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
		{ID: "task-1", Kind: "subagent", Label: "explore", Status: "running"},
	}}
	fromReducer := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "task-1", Kind: "subagent", Label: "explore", Status: "paused"},
	}}
	got := mergeAgentRoster(current, fromReducer)
	var rows []AgentRosterRow
	for _, row := range got.Rows {
		if row.ID == "task-1" {
			rows = append(rows, row)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("expected one row for the subagent, got %#v", got.Rows)
	}
	if rows[0].Status != "paused" {
		t.Fatalf("the reducer's row must be the one that survives, got status %q", rows[0].Status)
	}
}

// The primary row is the conversation itself, and the roster's own view
// lookup counts on it being the first row (plan 472).
func TestMergeAgentRosterKeepsThePrimaryRowFirst(t *testing.T) {
	current := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
		{ID: "child-1", Kind: "subagent", Label: "explore", Status: "available", SessionID: "child-1"},
	}}
	fromReducer := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "task-1", Kind: "subagent", Label: "explore", Status: "running"},
	}}
	got := mergeAgentRoster(current, fromReducer)
	if len(got.Rows) != 3 {
		t.Fatalf("expected the primary, the history row and the live row, got %#v", got.Rows)
	}
	if got.Rows[0].Kind != "primary" {
		t.Fatalf("the primary row must come first, got %#v", got.Rows)
	}
	if idx := agentRosterIndexForView(got, ""); idx != 0 {
		t.Fatalf("the conversation's own row must resolve to index 0, got %d", idx)
	}
}

// A subagent that ended long ago is listed so the reader can open it, but it
// is not a live conversation: the roster panel must not appear because of it
// (plan 472).
func TestHistorySubagentRowsDoNotMakeTheRosterPanelAppear(t *testing.T) {
	current := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
		{ID: "child-1", Kind: "subagent", Label: "explore", Status: "available", SessionID: "child-1"},
	}}
	got := mergeAgentRoster(current, AgentRosterSnapshot{Rows: []AgentRosterRow{}})
	if len(got.Rows) != 2 {
		t.Fatalf("expected the primary and the history row, got %#v", got.Rows)
	}
	if agentRosterHasLiveSubagent(got) {
		t.Fatalf("a finished subagent must not make the roster panel appear: %#v", got.Rows)
	}
}

// A subagent that ends must leave the roster. The merge carries the previous
// snapshot's rows forward, and a row the reducer supplied stays in that
// snapshot; when the reducer stops listing it — the execution ended, finished
// or failed — nothing told the surface to drop it, so it read "running" forever
// and the roster panel never went away after the plan subagent failed.
func TestAgentRosterDropsTheSubagentTheReducerStoppedListing(t *testing.T) {
	state := &streamState{agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
	}}}
	reducer := &Reducer{}
	reducer.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-1", AgentType: "plan", TaskID: "subagent-1",
		Task: "review plan 041", ExecutionID: "exec-1", Timestamp: time.Now(),
	})
	state.refreshAgentRoster(reducer)
	if !agentRosterHasLiveSubagent(state.agentRoster) {
		t.Fatalf("a spawned subagent is not on the roster: %#v", state.agentRoster.Rows)
	}
	state.agentRosterFocused = true

	reducer.Reduce(SubagentEndedMsg{
		AgentID: "subagent-1", AgentType: "plan", TaskID: "subagent-1",
		Status: "failed", Error: "the provider rejected this request's credentials", Timestamp: time.Now(),
	})
	state.refreshAgentRoster(reducer)
	if agentRosterHasLiveSubagent(state.agentRoster) {
		t.Fatalf("the roster still shows a live subagent after it ended: %#v", state.agentRoster.Rows)
	}
	for _, row := range state.agentRoster.Rows {
		if row.ID == "subagent-1" {
			t.Fatalf("the ended subagent is still on the roster: %#v", state.agentRoster.Rows)
		}
	}
	if state.agentRosterFocused {
		t.Fatal("the keyboard stayed on a roster that is no longer on screen")
	}
}

// A reviewer continued across rounds is one subagent: every round is a new
// execution — a new run id — of the same agent, so the roster must list it
// once. The row of the execution that ended stayed in the carried-forward
// snapshot, and each round appended another beside it.
func TestAgentRosterListsAContinuedReviewerOnce(t *testing.T) {
	state := &streamState{agentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "idle"},
	}}}
	reducer := &Reducer{}
	const reviewer = "subagent-02c2"
	round := func(execution string) {
		reducer.Reduce(SubagentSpawnedMsg{
			AgentID: reviewer, AgentType: "plan-reviewer", TaskID: reviewer,
			Title: "Plan review", Task: "review plan 041", ExecutionID: execution, Timestamp: time.Now(),
		})
		state.refreshAgentRoster(reducer)
	}
	round("exec-1")
	reducer.Reduce(SubagentEndedMsg{
		AgentID: reviewer, AgentType: "plan-reviewer", TaskID: reviewer,
		Status: "ok", Timestamp: time.Now(),
	})
	state.refreshAgentRoster(reducer)
	round("exec-2")
	round("exec-3")

	subagents := 0
	for _, row := range state.agentRoster.Rows {
		if row.Kind == "subagent" {
			subagents++
		}
	}
	if subagents != 1 {
		t.Fatalf("the continued reviewer is listed %d times, want once: %#v", subagents, state.agentRoster.Rows)
	}
}

// A click on the panel's own clickable region opens and closes what it names:
// the peers panel's recent-write list (owner 2026-12-12).
func TestPanelActionTogglesTheAgentsFileList(t *testing.T) {
	state := &streamState{panel: &uiPanel{
		kind:  "peers",
		peers: []tool.WorkTreePeer{{Name: "terminal-a1b2", RecentFiles: []string{"pkg/tui/render.go"}}},
	}}
	state.applyPanelAction(nil, "terminal-a1b2")
	if !state.panel.expanded["terminal-a1b2"] {
		t.Fatalf("the click did not open the list: %+v", state.panel.expanded)
	}
	state.applyPanelAction(nil, "terminal-a1b2")
	if state.panel.expanded["terminal-a1b2"] {
		t.Fatalf("the second click did not close the list: %+v", state.panel.expanded)
	}
	// Another panel's action is not this panel's business.
	state.panel.kind = "mcp"
	state.applyPanelAction(nil, "terminal-a1b2")
	if state.panel.expanded["terminal-a1b2"] {
		t.Fatalf("a click acted on a panel that is not the peers panel: %+v", state.panel.expanded)
	}
}

// A click on the panel's own clickable region reaches the panel: the run loop
// acts on what the region names (owner 2026-12-12).
func TestHandleMouseAppliesThePanelAction(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	state := &streamState{panel: &uiPanel{
		kind: "peers",
		peers: []tool.WorkTreePeer{{
			Name:   "terminal-a1b2",
			Status: "busy",
			RecentFiles: []string{
				"pkg/tui/render.go", "pkg/tui/reducer.go", "pkg/tui/overlays.go",
			},
		}},
	}}
	panel := buildUIPanel(state.panel, "⠋", 120)
	r.SetOverlayPanel(panel, true, false)
	repaintPeerPanelScreen(r)
	layout := panel.layout(120, 0, 0, false)
	if len(layout.hits) != 1 {
		t.Fatalf("the panel declares %d clickable regions, want the one count: %+v", len(layout.hits), layout.hits)
	}
	hit := layout.hits[0]
	row := r.vpBodyHeight + 1 + hit.line
	r.ViewportSelectStart(hit.col+1, row)
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: hit.col + 1, mouseRow: row})
	if !state.panel.expanded["terminal-a1b2"] {
		t.Fatalf("the click did not open the list: %+v", state.panel.expanded)
	}
}

// --- the /processes panel (plan 520) ----------------------------------------

// The /processes panel (plan 520): the engine's running snapshot as rows, one
// process's detail and bounded log, and a confirmed stop whose row leaves only
// when the engine's next snapshot no longer reports it.

type processLogCall struct {
	id   int
	tail int
}

// fakeProcessPanelSession answers the processes panel's three engine calls
// from a mutable snapshot: a stop removes the row and answers running:false
// unless stubborn, which keeps it and answers running:true.
type fakeProcessPanelSession struct {
	*fakeSession
	mu          sync.Mutex
	processes   []tool.ProcessInfo
	readErr     error
	stopErr     error
	stubborn    bool
	stopCalls   []int
	stopReasons []string
	logViews    map[int]tool.ProcessLogView
	logErr      error
	logCalls    []processLogCall
	reads       int
	// changes is the process-change signal a watcher test drives.
	changes chan struct{}
}

func newFakeProcessPanelSession() *fakeProcessPanelSession {
	return &fakeProcessPanelSession{
		fakeSession: &fakeSession{},
		processes: []tool.ProcessInfo{
			{
				ID: 1, PID: 4242, Command: "npm run dev", WorkDir: "/work/app", SessionID: "sess-a",
				LogPath: "/state/process/1.log", Running: true, StartedAtMS: 1_700_000_000_000, LogBytes: 2048,
			},
			{
				ID: 2, PID: 4243, Command: "go run ./cmd/api", WorkDir: "/work/api", SessionID: "sess-b",
				LogPath: "/state/process/2.log", Running: true, StartedAtMS: 1_700_000_001_000, LogBytes: 4096,
			},
		},
		logViews: map[int]tool.ProcessLogView{
			1: {
				ID: 1, Command: "npm run dev", SessionID: "sess-a", LogPath: "/state/process/1.log",
				Running: true, Bytes: 9000, Tail: "line-1\nline-2\nready on http://localhost:3000", Lines: 3,
				Truncated: true, Note: "tail only",
			},
		},
	}
}

func (f *fakeProcessPanelSession) PanelProcesses() ([]tool.ProcessInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.readErr != nil {
		return nil, f.readErr
	}
	return append([]tool.ProcessInfo(nil), f.processes...), nil
}

func (f *fakeProcessPanelSession) PanelStopProcess(id int, reason string) (tool.ProcessInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls = append(f.stopCalls, id)
	f.stopReasons = append(f.stopReasons, reason)
	if f.stopErr != nil {
		return tool.ProcessInfo{}, f.stopErr
	}
	for i, info := range f.processes {
		if info.ID != id {
			continue
		}
		if f.stubborn {
			// Still running after the bounded stop: the snapshot keeps it.
			info.Running = true
			return info, tool.ErrProcessStillRunning
		}
		f.processes = append(f.processes[:i], f.processes[i+1:]...)
		info.Running = false
		return info, nil
	}
	return tool.ProcessInfo{ID: id, Running: false}, nil
}

func (f *fakeProcessPanelSession) PanelProcessLog(id, tail int) (tool.ProcessLogView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logCalls = append(f.logCalls, processLogCall{id: id, tail: tail})
	if f.logErr != nil {
		return tool.ProcessLogView{}, f.logErr
	}
	view, ok := f.logViews[id]
	if !ok {
		return tool.ProcessLogView{}, fmt.Errorf("no process with id %d", id)
	}
	return view, nil
}

func (f *fakeProcessPanelSession) snapshot() []tool.ProcessInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tool.ProcessInfo(nil), f.processes...)
}

func newProcessesPanelForTest(session *fakeProcessPanelSession) *uiPanel {
	return &uiPanel{
		kind: "processes", page: "list", processes: session.snapshot(),
		processSession: session, notice: map[string]string{},
	}
}

// The list draws the engine's running rows and the refresh row at three
// widths; an empty snapshot says so in the pinned head and offers only the
// refresh row with an honest key hint.
func TestProcessesPanelListLayout(t *testing.T) {
	session := newFakeProcessPanelSession()
	panel := newProcessesPanelForTest(session)
	panel.cursor = 1
	for _, width := range []int{120, 80, 50} {
		built := buildUIPanel(panel, "⠋", width+viewportRightPadding)
		if len(built.head) != 1 || built.head[0].text != "Background processes" {
			t.Fatalf("width %d: head = %+v, want the title alone", width, built.head)
		}
		if len(built.body) != 3 {
			t.Fatalf("width %d: body rows = %d, want two processes and the refresh row", width, len(built.body))
		}
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := stripANSI(strings.Join(lines, "\n"))
		folded := strings.Join(strings.Fields(joined), " ")
		for _, want := range []string{
			"Background processes",
			"#1 npm run dev pid 4242 sess-a",
			"#2 go run ./cmd/api pid 4243 sess-b",
			"Refresh the list",
		} {
			if !strings.Contains(folded, want) {
				t.Fatalf("width %d: processes list missing %q:\n%s", width, want, joined)
			}
		}
		if strings.Contains(folded, "·") {
			t.Fatalf("processes list draws a middle-dot connector:\n%s", joined)
		}
		if strings.Contains(folded, "Only processes of this harness process") {
			t.Fatalf("width %d: the scope note must be gone:\n%s", width, joined)
		}
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "> #2 go run ./cmd/api") {
			t.Fatalf("width %d: focus row %d is not the selected process:\n%s", width, focus, joined)
		}
	}

	empty := &uiPanel{kind: "processes", page: "list", processSession: session, notice: map[string]string{}}
	built := buildUIPanel(empty, "⠋", 80+viewportRightPadding)
	if len(built.head) != 2 || built.head[0].text != "Background processes" ||
		built.head[1].text != "No background processes running" {
		t.Fatalf("empty head = %+v, want the title and the empty-state line", built.head)
	}
	if len(built.body) != 1 || built.body[0].text != "Refresh the list" {
		t.Fatalf("empty body = %+v, want the refresh row only — nothing else may read as an option", built.body)
	}
	if built.hint != "enter to refresh esc to close" {
		t.Fatalf("empty hint = %q, want only the key that does something", built.hint)
	}
	lines, _ := panelTestLines(empty, 80, "⠋")
	joined := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{"Background processes", "No background processes running", "Refresh the list"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("empty processes panel missing %q:\n%s", want, joined)
		}
	}
	if rows := panelSelectableRows(empty); len(rows) != 1 || rows[0].action != panelProcessRefresh {
		t.Fatalf("an empty list offers only the refresh row: %+v", rows)
	}
}

// Enter on a row opens the detail with the process's facts and two actions;
// the log action reads the bounded tail from the engine; Esc walks back. The
// stop is never one key away from the list: it takes the confirm page.
func TestProcessesPanelDetailLogAndConfirmedStop(t *testing.T) {
	session := newFakeProcessPanelSession()
	panel := newProcessesPanelForTest(session)

	panelAccept(panel) // #1 npm run dev
	if panel.page != "detail" || panel.processID != 1 {
		t.Fatalf("accept on a list row = page %q id %d, want detail of #1", panel.page, panel.processID)
	}
	lines, _ := panelTestLines(panel, 100, "⠋")
	detail := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{
		"Process #1",
		"Command: npm run dev",
		"PID: 4242",
		"Session: sess-a",
		"Work dir: /work/app",
		"Started: " + time.UnixMilli(1_700_000_000_000).Format("2006-01-02 15:04:05"),
		"Log: /state/process/1.log",
		"Log size: 2.0 KB",
		"Read the log",
		"Stop the process",
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
	rows := panelSelectableRows(panel)
	if len(rows) != 2 || rows[0].action != panelProcessLog || rows[1].action != panelProcessStop {
		t.Fatalf("detail rows = %+v", rows)
	}

	panelAccept(panel) // Read the log
	if panel.page != "log" {
		t.Fatalf("log action landed on page %q, want log", panel.page)
	}
	if len(session.logCalls) != 1 || session.logCalls[0] != (processLogCall{id: 1, tail: processPanelLogLines}) {
		t.Fatalf("log calls = %+v, want one read of #1 with the default tail", session.logCalls)
	}
	lines, _ = panelTestLines(panel, 100, "⠋")
	logPage := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Log of process #1",
		"npm run dev running",
		"ready on http://localhost:3000",
		"the whole log is at /state/process/1.log",
		"Refresh the log",
	} {
		if !strings.Contains(strings.Join(strings.Fields(logPage), " "), want) {
			t.Fatalf("log page missing %q:\n%s", want, logPage)
		}
	}
	if strings.Contains(strings.Join(strings.Fields(logPage), " "), "·") {
		t.Fatalf("process log page draws a middle-dot connector:\n%s", logPage)
	}
	if !panel.back() || panel.page != "detail" {
		t.Fatalf("back from log = page %q, want detail", panel.page)
	}

	// Stop asks first: Enter on "Stop the process" only opens the confirm page.
	panel.cursor = 1
	panelAccept(panel)
	if panel.page != "confirm" || len(session.stopCalls) != 0 {
		t.Fatalf("stop without confirm: page %q calls %v", panel.page, session.stopCalls)
	}
	lines, _ = panelTestLines(panel, 100, "⠋")
	confirm := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{"Stop process #1", "Stop #1 (npm run dev) and its whole process group?", "Stop it", "Cancel"} {
		if !strings.Contains(confirm, want) {
			t.Fatalf("confirm page missing %q:\n%s", want, confirm)
		}
	}
	rows = panelSelectableRows(panel)
	if len(rows) != 2 || rows[0].action != panelProcessConfirm || rows[1].action != panelProcessCancel {
		t.Fatalf("confirm rows = %+v", rows)
	}

	// Cancel returns to the list without stopping.
	panel.cursor = 1
	panelAccept(panel)
	if panel.page != "list" || len(session.stopCalls) != 0 {
		t.Fatalf("cancel = page %q calls %v, want the list and no stop", panel.page, session.stopCalls)
	}

	// Confirming runs the one stop with the panel's reason; the row leaves
	// because the engine's next snapshot no longer has it.
	panel.cursor = 0
	panelAccept(panel) // detail #1
	panel.cursor = 1
	panelAccept(panel) // confirm
	panelAccept(panel) // Stop it
	if len(session.stopCalls) != 1 || session.stopCalls[0] != 1 {
		t.Fatalf("stop calls = %v, want one stop of #1", session.stopCalls)
	}
	if len(session.stopReasons) != 1 || session.stopReasons[0] != process.DefaultStopReason {
		t.Fatalf("stop reasons = %q, want the panel's default reason", session.stopReasons)
	}
	if panel.page != "list" {
		t.Fatalf("after the stop the panel is on page %q, want list", panel.page)
	}
	rows = panelSelectableRows(panel)
	if len(rows) != 2 || !strings.Contains(rows[0].label, "#2 go run ./cmd/api") || rows[1].action != panelProcessRefresh {
		t.Fatalf("rows after the stop = %+v, want #2 and the refresh row only", rows)
	}
	lines, _ = panelTestLines(panel, 100, "⠋")
	if !strings.Contains(stripANSI(strings.Join(lines, "\n")), "Stopped process #1.") {
		t.Fatalf("list must show the stop reply:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

// A stop the engine does not confirm — still running, or any other error —
// keeps the row listed and says so: the panel never removes a row on its own
// and never reports a failed stop as a success.
func TestProcessesPanelStopThatFailsKeepsTheRow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stubborn bool
		stopErr  error
		want     string
	}{
		{name: "still running after the bounded stop", stubborn: true, want: "still stopping"},
		{name: "engine answers ErrProcessStillRunning", stopErr: tool.ErrProcessStillRunning, want: "still stopping"},
		{name: "stop failed", stopErr: errors.New("kill refused"), want: "kill refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newFakeProcessPanelSession()
			session.stubborn = tc.stubborn
			session.stopErr = tc.stopErr
			panel := newProcessesPanelForTest(session)
			panelAccept(panel) // detail #1
			panel.cursor = 1
			panelAccept(panel) // confirm
			panelAccept(panel) // Stop it

			if len(session.stopCalls) != 1 || session.stopCalls[0] != 1 {
				t.Fatalf("stop calls = %v, want one attempt on #1", session.stopCalls)
			}
			if panel.page != "list" {
				t.Fatalf("after a failed stop the panel is on page %q, want list", panel.page)
			}
			rows := panelSelectableRows(panel)
			if len(rows) != 3 || !strings.Contains(rows[0].label, "#1 npm run dev") {
				t.Fatalf("rows after a failed stop = %+v, want #1 kept", rows)
			}
			lines, _ := panelTestLines(panel, 100, "⠋")
			if !strings.Contains(stripANSI(strings.Join(lines, "\n")), tc.want) {
				t.Fatalf("list notice missing %q:\n%s", tc.want, stripANSI(strings.Join(lines, "\n")))
			}
		})
	}
}

// The refresh row re-reads the engine's snapshot: a process started elsewhere
// appears, and a failed read keeps the rows already on screen.
func TestProcessesPanelRefreshReadsTheEngineSnapshot(t *testing.T) {
	session := newFakeProcessPanelSession()
	panel := newProcessesPanelForTest(session)
	session.mu.Lock()
	session.processes = append(session.processes, tool.ProcessInfo{
		ID: 3, PID: 4244, Command: "sleep 30", WorkDir: "/work/c", SessionID: "sess-c",
		LogPath: "/state/process/3.log", Running: true, StartedAtMS: 1_700_000_002_000,
	})
	session.mu.Unlock()

	rows := panelSelectableRows(panel)
	panel.cursor = len(rows) - 1 // Refresh the list
	panelAccept(panel)
	if session.reads != 1 {
		t.Fatalf("refresh read the engine %d times, want 1", session.reads)
	}
	rows = panelSelectableRows(panel)
	if len(rows) != 4 || !strings.Contains(rows[2].label, "#3 sleep 30") || rows[3].action != panelProcessRefresh {
		t.Fatalf("rows after the refresh = %+v, want the new process listed", rows)
	}

	session.mu.Lock()
	session.readErr = errors.New("registry unavailable")
	session.mu.Unlock()
	panel.cursor = len(panelSelectableRows(panel)) - 1
	panelAccept(panel)
	if len(panelSelectableRows(panel)) != 4 {
		t.Fatalf("a failed refresh dropped the rows: %+v", panelSelectableRows(panel))
	}
	lines, _ := panelTestLines(panel, 100, "⠋")
	if !strings.Contains(stripANSI(strings.Join(lines, "\n")), "registry unavailable") {
		t.Fatalf("a failed refresh must say why:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

// The panel's keys route through the loop's own handler: arrows move the
// cursor, Enter runs the highlighted row, Esc walks back a page and closes the
// panel only at the list.
func TestProcessesPanelKeyRouting(t *testing.T) {
	session := newFakeProcessPanelSession()
	panel := newProcessesPanelForTest(session)
	state := &streamState{panel: panel}
	send := func(key inputHotkey) bool {
		return handleUIPanelKey(nil, state, inputEvent{kind: inputEventHotkey, hotkey: key})
	}

	if !send(hotkeyOverlayDown) || panel.cursor != 1 {
		t.Fatalf("down = cursor %d, want 1", panel.cursor)
	}
	if !send(hotkeyOverlayUp) || panel.cursor != 0 {
		t.Fatalf("up = cursor %d, want 0", panel.cursor)
	}
	if !send(hotkeyPanelAccept) || panel.page != "detail" || panel.processID != 1 {
		t.Fatalf("enter = page %q id %d, want detail of #1", panel.page, panel.processID)
	}
	if !send(hotkeyEscapeInterrupt) || panel.page != "list" {
		t.Fatalf("esc from detail = page %q, want list", panel.page)
	}
	if send(hotkeyEscapeInterrupt) {
		t.Fatal("esc at the list must close the panel")
	}
}

// adoptableSession is a fakeSession whose surface still has a run executing for
// the conversation on screen after a switch (plan 522 B3): its own LiveRunFor /
// WaitForLiveRun are the surface half the idle loop attaches to.
type adoptableSession struct {
	*fakeSession
	liveMu    sync.Mutex
	liveRunID string
}

func (s *adoptableSession) LiveRunFor(sessionID string) (string, bool) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.liveRunID == "" {
		return "", false
	}
	return s.liveRunID, true
}

func (s *adoptableSession) WaitForLiveRun(ctx context.Context, sessionID, runID string) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if current, ok := s.LiveRunFor(sessionID); !ok || current != runID {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// endRun settles the adopted run: it has finished, so the attachment is over.
func (s *adoptableSession) endRun() {
	s.liveMu.Lock()
	s.liveRunID = ""
	s.liveMu.Unlock()
}

// Switching back to a conversation whose run is still going attaches the loop to
// it (plan 522 B3): the Working line comes back and Esc cancels that
// conversation's run. Nothing is started — the run already has its executor.
func TestPerSessionSwitchBackAdoptsTheRunningTurn(t *testing.T) {
	prevPoll := attachedRunPollInterval
	attachedRunPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { attachedRunPollInterval = prevPoll })

	session := &adoptableSession{fakeSession: &fakeSession{cancelActive: true}, liveRunID: "run-live"}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "conv-1", session: session}
	events := make(chan inputEvent, 4)
	notifyCh := make(chan any, 4)
	cmds := &commandController{session: session, renderer: renderer}
	var worked string

	done := make(chan error, 1)
	go func() {
		done <- adoptLiveConversationRun(context.Background(), nil, events, notifyCh, func(any) {}, session, renderer, NewTracker(), state, nil, cmds, &worked)
	}()

	// The Working line is up while the adopted run is still going.
	require.Eventually(t, func() bool {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return renderer.transientSources[transientSourceWorking] != nil
	}, 3*time.Second, 5*time.Millisecond, "an adopted run must show the Working line")

	// Esc reaches the conversation's run instead of withdrawing anything.
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}
	require.Eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return session.cancelCalls > 0
	}, 3*time.Second, 5*time.Millisecond, "Esc on an adopted turn must cancel the running run")

	// The run ends; the attachment returns and starts nothing further.
	session.endRun()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("adoption returned %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the attachment did not return after the run ended")
	}
	session.mu.Lock()
	dispatched := append([]string(nil), session.dispatched...)
	session.mu.Unlock()
	if len(dispatched) != 0 {
		t.Fatalf("adoption started %d dispatches (%v), want none: the run already has its executor", len(dispatched), dispatched)
	}
}

// TestBug2_InterruptedRunWithQueuedTurnsRestoresQueue verifies that an
// interrupted run restores queued follow-ups to the composer instead of
// automatically submitting them.
func TestBug2_InterruptedRunWithQueuedTurnsRestoresQueue(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "queued follow-up", Parts: []llm.ContentPart{llm.Text("queued follow-up")}, DisplayText: "queued follow-up",
	})
	next, ok := nextAutomaticSubmission(state, runTurnInterrupted)
	if ok || next.Text != "" {
		t.Fatalf("interrupted queue must not auto-submit: %#v, %v", next, ok)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() || state.composer.DraftText != "queued follow-up" {
		t.Fatalf("expected queue restored to composer, preview=%#v draft=%q", preview, state.composer.DraftText)
	}
}

func TestBug2_InterruptedRunWithPendingSteersAndQueueRestoresAllWork(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "steer msg", Parts: []llm.ContentPart{llm.Text("steer msg")}, DisplayText: "steer msg",
	})
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "queued follow-up", Parts: []llm.ContentPart{llm.Text("queued follow-up")},
		DisplayText: "queued follow-up",
	})

	next, ok := nextAutomaticSubmission(state, runTurnInterrupted)
	if next.Text != "" || ok {
		t.Fatalf("interrupted work must be restored, got %q ok=%v", next.Text, ok)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() || state.composer.DraftText != "steer msg\nqueued follow-up" {
		t.Fatalf("expected combined composer restore, preview=%#v draft=%q", preview, state.composer.DraftText)
	}
}

// TestBug2_CompletedRunWithUndeliveredSteersSubmitsThem verifies that when a
// run completes (e.g. after tool-approval overlay) while pending steers are
// still undelivered, the steers are submitted as the next turn instead of being
// silently discarded.
func TestBug2_CompletedRunWithUndeliveredSteersSubmitsThem(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "steer msg", Parts: []llm.ContentPart{llm.Text("steer msg")}, DisplayText: "steer msg",
	})

	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || strings.TrimSpace(next.Text) != "steer msg" {
		t.Fatalf("expected undelivered steer submitted, got ok=%v text=%q", ok, next.Text)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 0 {
		t.Fatalf("expected steers cleared after submission, got %#v", preview.Steers)
	}
}

// TestBug2_CompletedRunWithSteersAndQueueSubmitsSteersFirst verifies priority:
// undelivered steers are submitted before queued follow-up turns.
func TestBug2_CompletedRunWithSteersAndQueueSubmitsSteersFirst(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "steer", Parts: []llm.ContentPart{llm.Text("steer")}, DisplayText: "steer",
	})
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "follow-up", Parts: []llm.ContentPart{llm.Text("follow-up")}, DisplayText: "follow-up",
	})

	// First: steers submitted.
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || strings.TrimSpace(next.Text) != "steer" {
		t.Fatalf("expected steer first, got ok=%v text=%q", ok, next.Text)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.FollowUp) != 1 {
		t.Fatalf("expected queue preserved, got %#v", preview.FollowUp)
	}

	// Second: queued turn submitted.
	next, ok = nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || strings.TrimSpace(next.Text) != "follow-up" {
		t.Fatalf("expected follow-up second, got ok=%v text=%q", ok, next.Text)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected queue drained, got %#v", preview)
	}
}

// TestBug1_EscPreventsAutoSubmitButPreservesDraft verifies that Esc during an
// active run (no pending steers) prevents auto-submission by clearing the committed
// composer.Text, but PRESERVES the live DraftText so the user can keep editing.
func TestBug1_EscPreventsAutoSubmitButPreservesDraft(t *testing.T) {
	drainInteractiveInputSeedQueue()
	t.Cleanup(drainInteractiveInputSeedQueue)

	session := &fakeSession{cancelActive: true}
	state := &streamState{
		sessionID: "s1",
		composer: ComposerState{
			Text:      "leftover text",
			DraftText: "leftover text",
			Cursor:    13,
		},
		holdComposer: true,
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)

	// The committed Text (which the idle loop auto-submits) must be cleared.
	if state.composer.Text != "" {
		t.Fatalf("expected composer.Text cleared to prevent auto-submit, got %q", state.composer.Text)
	}
	if state.holdComposer {
		t.Fatal("expected holdComposer false")
	}
	// The live draft must be PRESERVED so the user can continue editing.
	if state.composer.DraftText != "leftover text" {
		t.Fatalf("expected DraftText preserved for continued editing, got %q", state.composer.DraftText)
	}
}

// TestBug_DraftDuringActiveRunDoesNotSetComposerText is a regression test for a
// bug where typing in the composer during an active run (after a paste or image
// attachment set holdComposer) caused the draft text to be written into
// composer.Text. When the run ended, the idle loop's top read composer.Text and
// auto-submitted it as a new turn - even though the user never pressed Enter.
//
// Root cause: handleActiveRunInput's inputEventDraft handler set
// composer.Text = ev.draft when holdComposer was true. The idle-path draft
// handler correctly set composer.Text = "" in the same situation, but the
// active-run handler did not.
func TestBug_DraftDuringActiveRunDoesNotSetComposerText(t *testing.T) {
	drainInteractiveInputSeedQueue()
	t.Cleanup(drainInteractiveInputSeedQueue)

	session := &fakeSession{}
	state := &streamState{
		sessionID: "s1",
		composer: ComposerState{
			Text:      "", // cleared by resetComposerForActiveRunDraft at run start
			DraftText: "[Pasted Content 100 chars]",
			Cursor:    28,
		},
		holdComposer: true, // set by a prior paste during the active run
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	// Simulate the user typing after the paste: a draft event arrives with
	// the full text (paste placeholder + typed prefix).
	draft := "[Pasted Content 100 chars] projectContextPreHook"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventDraft, draft: draft, cursor: len(draft)}, nil)

	// composer.Text must be "" so the idle loop does NOT auto-submit it when
	// the run ends. Before the fix it was set to the draft text.
	if state.composer.Text != "" {
		t.Fatalf("expected composer.Text empty to prevent auto-submit, got %q", state.composer.Text)
	}
	if state.holdComposer {
		t.Fatal("expected holdComposer false after draft event")
	}
	// The draft must be preserved so the user can keep editing and submit
	// with Enter when ready.
	if state.composer.DraftText != draft {
		t.Fatalf("expected DraftText preserved, got %q (want %q)", state.composer.DraftText, draft)
	}
}

// streamingLLM emits reasoning then assistant deltas through the context's
// llm.StreamSink before returning its final result, standing in for a
// provider's streamed response (P0-7's streaming assistant/reasoning
// scenario). final must equal the concatenation of deltas: that is what a
// real provider's own streamed text sums to, and the test checks the
// persisted message matches it.
type streamingLLM struct {
	reasoningDeltas []string
	deltas          []string
	final           string
}

func (m streamingLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	sink := llm.StreamSinkFrom(ctx)
	for _, d := range m.reasoningDeltas {
		if sink != nil && sink.OnReasoningDelta != nil {
			sink.OnReasoningDelta(d)
		}
	}
	if sink != nil && sink.OnReasoningDone != nil {
		sink.OnReasoningDone()
	}
	for _, d := range m.deltas {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta(d)
		}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.final)})
	return &llm.Result{Message: &msg}, nil
}

// A turn the database refuses because another live process owns the session
// never had a run of its own, so nothing may close one: the run-end
// notification is what draws the "Worked for" line, and the only number this
// turn could report is the time the refusal itself took to come back. The
// reader ends up told that a turn they never got cost them those seconds, on
// the line above the sentence explaining that it was refused.
func TestRefusedBusyTurnDrawsNoWorkedLine(t *testing.T) {
	ctx := context.Background()
	s := newCharacterizationSession(t, scriptedLLM{text: "never reached"})
	const sessionID = "busy-refused"
	require.NoError(t, s.Env.Deps.SessionStore.Ensure(ctx, sessionID, sessionID))

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	// Another process owns the conversation — it holds a live lease and the
	// run — which is what makes this turn's own CreateRun refuse.
	other := &statepkg.RunStore{DB: s.Env.SQL, Owner: "another-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	_, err = other.CreateRun(ctx, sessionID, "the other surface's turn")
	require.NoError(t, err)

	err = s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, Channel: "tui", UserText: "hello"})
	require.ErrorIs(t, err, statepkg.ErrSessionBusy)

	for _, msg := range rec.awaitStable(t) {
		if ended, ok := msg.(RunEndedMsg); ok {
			t.Fatalf("a refused turn was closed as if it had run: %#v", ended)
		}
	}
}

// captureCharacterization runs CaptureScenario against the session's real
// stores, the same collection P0-6 specifies (Messages/Runs/Steps/Actions/
// Waits/Events).
// blockedLLM stands in for a provider that has accepted the request but has not
// produced a single output event — the whole window in which Esc may withdraw
// the submission.
type blockedLLM struct {
	entered chan struct{}
	once    sync.Once
}

func (m *blockedLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.once.Do(func() { close(m.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestWithdrawSurfaceTurnLeavesNoTrace is the end-to-end contract: a submission
// withdrawn before the provider answers leaves nothing behind — not in the
// visible transcript, not in the model context the next request is built from,
// and not in the session name, which is otherwise generated from exactly this
// message and would keep displaying it in /resume for good.
func TestWithdrawSurfaceTurnLeavesNoTrace(t *testing.T) {
	client := &blockedLLM{entered: make(chan struct{})}
	s := newCharacterizationSession(t, client)
	sessionID := "withdraw-no-trace"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel}
	ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)

	done := make(chan error, 1)
	go func() {
		done <- s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, UserText: "the wrong question"})
	}()
	select {
	case <-client.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the provider never received the request")
	}
	if !foreground.withdraw() {
		t.Fatal("withdrawal refused while the provider had produced no output")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("withdrawn dispatch returned %v, want a silent return", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("withdrawn dispatch never returned")
	}

	got := captureCharacterization(t, s, sessionID)
	if len(got.Messages) != 0 {
		t.Fatalf("withdrawn turn left messages behind: %+v", got.Messages)
	}
	model, err := s.sessStore().ListTranscriptMessages(context.Background(), sessionID, 50)
	if err != nil {
		t.Fatalf("ListTranscriptMessages: %v", err)
	}
	if len(model) != 0 {
		t.Fatalf("next request would still carry the withdrawn input: %+v", model)
	}
	sessions, err := s.sessStore().ListSessionsRecent(context.Background(), 50)
	if err != nil {
		t.Fatalf("ListSessionsRecent: %v", err)
	}
	for _, row := range sessions {
		if row.ID == sessionID && row.Title != sessionID {
			t.Fatalf("withdrawn message still names the session: %q", row.Title)
		}
	}
	// The audit row survives: withdrawal hides a message, it does not erase the
	// record that the user sent one.
	var audited int
	if err := s.sessStore().DB().QueryRow(
		dbx.Rebind(dbx.DialectOf(s.sessStore().DB()),
			`SELECT COUNT(*) FROM fb_messages WHERE session_id=? AND visibility='withdrawn'`),
		sessionID).Scan(&audited); err != nil {
		t.Fatalf("audit read: %v", err)
	}
	if audited != 1 {
		t.Fatalf("withdrawn audit rows = %d, want 1", audited)
	}
}

// A withdrawal that cannot be made durable must say so — once, in one readable
// sentence that carries no driver text — instead of quietly claiming the message
// is gone when it is still in saved history.
func TestWithdrawReportsAStoreFailureWithoutLeakingDriverText(t *testing.T) {
	client := &blockedLLM{entered: make(chan struct{})}
	s := newCharacterizationSession(t, client)
	sessionID := "withdraw-store-failure"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel}
	ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)

	done := make(chan error, 1)
	go func() {
		done <- s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, UserText: "the wrong question"})
	}()
	select {
	case <-client.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the provider never received the request")
	}
	// Take the store away after the row is persisted but before the cleanup
	// barrier runs, so the withdrawal genuinely fails to become durable.
	if err := s.sessStore().DB().Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if !foreground.withdraw() {
		t.Fatal("withdrawal refused before any response")
	}

	var err error
	select {
	case err = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("withdrawn dispatch never returned")
	}
	if !errors.Is(err, errWithdrawNotDurable) {
		t.Fatalf("failed withdrawal reported %v, want the semantic withdrawal error", err)
	}
	text := err.Error()
	for _, leak := range []string{"sql:", "SQL", "database is closed", "UPDATE", "fb_messages"} {
		if strings.Contains(text, leak) {
			t.Fatalf("user-facing error leaks transport detail %q: %q", leak, text)
		}
	}
	if strings.Count(strings.TrimSuffix(text, "."), ".") > 0 || strings.Contains(text, "\n") {
		t.Fatalf("user-facing error must be one sentence on one line: %q", text)
	}
}

// Esc can land before the dispatch goroutine has done anything at all. The turn
// must then stop at its first checkpoint: nothing persisted, and no request on
// the wire to be billed for.
func TestWithdrawBeforeDispatchSendsNothing(t *testing.T) {
	client := &blockedLLM{entered: make(chan struct{})}
	s := newCharacterizationSession(t, client)
	sessionID := "withdraw-before-dispatch"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel}
	ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)
	if !foreground.withdraw() {
		t.Fatal("withdrawal refused before the turn started")
	}

	err := s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, UserText: "never sent"})
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil or a cancellation the caller suppresses", err)
	}
	select {
	case <-client.entered:
		t.Fatal("the request went out after the submission was withdrawn")
	default:
	}
	if got := captureCharacterization(t, s, sessionID); len(got.Messages) != 0 {
		t.Fatalf("nothing should have been persisted: %+v", got.Messages)
	}
}

// TestCharacterizationPlainTextTurn covers P0-7's first scenario: an ordinary
// text turn with no tool calls. The golden shape: exactly one user message
// (raw text) followed by one assistant message (the scripted reply), one
// completed run, and a turn_started/turn_completed event pair in that order.
func TestCharacterizationPlainTextTurn(t *testing.T) {
	s := newCharacterizationSession(t, scriptedLLM{text: "Hello! How can I help?"})
	sessionID := "char-plain-text"

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "hi there",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	got := captureCharacterization(t, s, sessionID)

	if len(got.Messages) != 2 {
		t.Fatalf("Messages = %d, want 2 (user, assistant): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" || got.Messages[0].Content != "hi there" {
		t.Fatalf("Messages[0] = %+v, want user %q", got.Messages[0], "hi there")
	}
	if got.Messages[1].Role != "assistant" || got.Messages[1].Content != "Hello! How can I help?" {
		t.Fatalf("Messages[1] = %+v, want assistant %q", got.Messages[1], "Hello! How can I help?")
	}

	if len(got.Runs) != 1 {
		t.Fatalf("Runs = %d, want 1: %+v", len(got.Runs), got.Runs)
	}
	if got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs[0].Status = %q, want %q", got.Runs[0].Status, statepkg.RunStatusDone)
	}

	// ChatSession.DispatchSurfaceTurn — the actual production entry point —
	// does not publish canonical event.RunEvent values at all; it notifies the
	// UI directly via ChatSession.notifyUI with TUI-specific message types
	// instead (NewMessageMsg, TokenUsageDeltaMsg, ...). CaptureScenario's
	// Events field is empty here because there is no event.Sink to wire in,
	// not because this run produced zero events — confirmed empirically: this
	// assertion failed with a populated Events slice until the Sink was
	// removed. This is itself a characterization result worth recording: the
	// canonical event pipeline turn.Service/pkg/event were built to serve
	// (see docs/plan/TUI_FIRST_RUNTIME_REFACTOR.md §4.4's typed event catalog) is not
	// yet reachable from the real TUI turn path, only from callers that go
	// through turn.Service.Submit directly (which ChatSession does not).
	if len(got.Events) != 0 {
		t.Fatalf("Events = %+v, want none: DispatchSurfaceTurn does not publish canonical events (see comment above)", got.Events)
	}

	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %d, want 0 (no approval requested in this scenario)", len(got.Waits))
	}
}

// TestCharacterizationToolCallTurn covers P0-7's tool start/complete
// scenario: the model calls a read-only builtin tool (read_file) before
// answering. Golden shape, confirmed empirically (this is exactly the kind of
// fact this suite exists to pin down): four persisted messages in order —
// user, assistant (the tool_calls part, no text), tool (the result), final
// assistant (the answer text) — under one completed run, with a
// tool_call_started/completed pair recorded as steps.
func TestCharacterizationToolCallTurn(t *testing.T) {
	s := newCharacterizationSession(t, nil) // LLM installed below, after ProjectRoot is known
	// The project deliberately sits outside FOREBRAIN_HOME: a file under the home
	// is forebrain's own state and reading it asks the user first, which is not
	// what this characterization is pinning down.
	project := t.TempDir()
	target := filepath.Join(project, "notes.txt")
	if err := os.WriteFile(target, []byte("remember to ship the refactor"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	s.runner().ProjectRoot = project
	toolArgs, err := json.Marshal(map[string]string{"file_path": target})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID:       "call-1",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "read_file", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Noted: ship the refactor.")})
			return &msg
		}()},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load (with ProjectRoot): %v", err)
	}

	sessionID := "char-tool-call"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "what's in notes.txt?",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	got := captureCharacterization(t, s, sessionID)

	if len(got.Messages) != 4 {
		t.Fatalf("Messages = %d, want 4 (user, assistant tool_calls, tool result, final assistant): %+v", len(got.Messages), got.Messages)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[3].Content != "Noted: ship the refactor." {
		t.Fatalf("Messages[3].Content = %q, want the final assistant text", got.Messages[3].Content)
	}

	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}

	toolSteps := 0
	for _, evt := range got.RunEvents {
		if evt.Type == "tool_call_started" || evt.Type == "tool_call_completed" {
			toolSteps++
		}
	}
	if toolSteps == 0 {
		t.Fatalf("RunEvents = %+v, want at least one tool_call_started/completed event for read_file", got.RunEvents)
	}
}

// TestCharacterizationToolCallTurnPopulatesPerRunTrackerCounters guards a
// regression where the Reducer's per-run Tracker bucket (what the "Worked
// for N tools X in / Y out" line reads via SnapshotRun) stayed at zero for
// every real turn, not just the first: production dispatch never sent the
// RunStartedMsg the Tracker keys that bucket on, because turnBeforeAgent (the
// one hook given the run's real ID before any tool/usage event for it can
// fire) only started the event mirror and never told the reducer a run had
// begun. Confirmed empirically: this test fails with Tools=0 without the
// notifyUI(RunStartedMsg{...}) call added to both turnBeforeAgent closures.
func TestCharacterizationToolCallTurnPopulatesPerRunTrackerCounters(t *testing.T) {
	s := newCharacterizationSession(t, nil) // LLM installed below, after ProjectRoot is known
	// The project deliberately sits outside FOREBRAIN_HOME: a file under the home
	// is forebrain's own state and reading it asks the user first, which is not
	// what this characterization is pinning down.
	project := t.TempDir()
	target := filepath.Join(project, "notes.txt")
	if err := os.WriteFile(target, []byte("remember to ship the refactor"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	s.runner().ProjectRoot = project
	toolArgs, err := json.Marshal(map[string]string{"file_path": target})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID:       "call-1",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "read_file", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Noted: ship the refactor.")})
			return &msg
		}()},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load (with ProjectRoot): %v", err)
	}

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	sessionID := "char-tool-call-tracker"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "what's in notes.txt?",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	notified := rec.awaitStable(t)

	// Replay the exact notification sequence the real tui run loop
	// feeds its Reducer, then read the per-run counters back the same way the
	// "Worked for" line does.
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	var startedRunID string
	for _, n := range notified {
		if started, ok := n.(RunStartedMsg); ok {
			startedRunID = strings.TrimSpace(started.RunID)
		}
		r.Reduce(n)
	}

	if startedRunID == "" {
		t.Fatalf("no RunStartedMsg with a non-empty RunID was notified: %+v", notified)
	}
	got := captureCharacterization(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].ID != startedRunID {
		t.Fatalf("RunStartedMsg.RunID = %q, want it to match the real run: %+v", startedRunID, got.Runs)
	}

	if snap := tracker.SnapshotRun(startedRunID); snap.Tools != 1 {
		t.Fatalf("tracker.SnapshotRun(%q).Tools = %d, want 1 (the read_file call)", startedRunID, snap.Tools)
	}
}

// TestCharacterizationHandledSlashCommand covers P0-7's slash-handled
// scenario. A handled slash command (/exit) never reaches the agent loop at
// all: it is answered directly by turn.Execute inside DispatchSurfaceTurn, so
// this scenario needs no Runner/LLM — confirming, structurally, that the
// short-circuit happens before any run is created. Golden shape: two
// messages (user's raw "/exit", the canned assistant reply), zero runs.
// TestCharacterizationHandledSlashCommand pins R-model: a slash command's
// reply is UI output only. Nothing — not the command, not its reply — is
// persisted into the transcript, so the next turn's assembled request can
// never contain it, and the UI learns the reply through a system report
// message rather than an assistant one.
func TestCharacterizationHandledSlashCommand(t *testing.T) {
	s := newCharacterizationSession(t, nil) // no LLM: a handled slash command must never need one
	sessionID := "char-slash-exit"

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "/exit",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	got := captureCharacterization(t, s, sessionID)

	if len(got.Messages) != 0 {
		t.Fatalf("Messages = %+v, want none: slash commands and their replies never enter the transcript", got.Messages)
	}
	if len(got.Runs) != 0 {
		t.Fatalf("Runs = %+v, want none: a handled slash command must never start an agent run", got.Runs)
	}

	notified := rec.awaitStable(t)
	var replies []Message
	for _, n := range notified {
		if m, ok := n.(NewMessageMsg); ok && m.Msg.Kind == MsgKindSystem {
			replies = append(replies, m.Msg)
		}
	}
	if len(replies) != 1 || replies[0].Content != "Closing Forebrain Harness." {
		t.Fatalf("system replies = %+v, want exactly the /exit report surfaced as UI output", replies)
	}
}

// TestCharacterizationStreamingAssistantAndReasoning covers P0-7's streaming
// scenario. Golden shape: the UI is notified of each reasoning delta, then
// ReasoningDoneMsg, then each assistant delta, strictly in that order — and
// the persisted transcript still ends up with the single, complete final
// message, not one row per delta.
func TestCharacterizationStreamingAssistantAndReasoning(t *testing.T) {
	s := newCharacterizationSession(t, streamingLLM{
		reasoningDeltas: []string{"Let me check ", "the notes first."},
		deltas:          []string{"Sure, ", "here's what I found."},
		final:           "Sure, here's what I found.",
	})
	sessionID := "char-streaming"

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "what did I write down?",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	notified := rec.awaitStable(t)
	var kinds []string
	for _, n := range notified {
		switch m := n.(type) {
		case NewMessageMsg:
			switch m.Msg.Kind {
			case MsgKindReasoning:
				kinds = append(kinds, "reasoning:"+m.Msg.Content)
			case MsgKindAssistant:
				kinds = append(kinds, "assistant:"+m.Msg.Content)
			}
		case ReasoningDoneMsg:
			kinds = append(kinds, "reasoning-done")
		}
	}
	// The two incremental deltas are followed by a third assistant
	// notification carrying the complete text — confirmed empirically, not
	// assumed: dispatch notifies the UI once more with the finished message
	// after persistence, on top of the streamed deltas it already sent.
	want := []string{
		"reasoning:Let me check ",
		"reasoning:the notes first.",
		"reasoning-done",
		"assistant:Sure, ",
		"assistant:here's what I found.",
		"assistant:Sure, here's what I found.",
	}
	if len(kinds) != len(want) {
		t.Fatalf("UI notifications = %v, want %v", kinds, want)
	}
	for i, w := range want {
		if kinds[i] != w {
			t.Fatalf("UI notification[%d] = %q, want %q (full sequence: %v)", i, kinds[i], w, kinds)
		}
	}

	// The reasoning block is written as one row when it ends, then the answer as
	// one row: one row per block, never one per delta. The reasoning row carries
	// the block's duration so a replay draws the same "Thought for Ns" the live
	// view showed.
	got := captureCharacterization(t, s, sessionID)
	wantRoles := []string{"user", "reasoning", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d (user, one complete reasoning row, one complete assistant message): %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, role := range wantRoles {
		if got.Messages[i].Role != role {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, role, got.Messages)
		}
	}
	if got.Messages[1].Content != "Let me check the notes first." {
		t.Fatalf("Messages[1].Content = %q, want the full concatenated reasoning as a single row", got.Messages[1].Content)
	}
	if _, ok := statepkg.ParseReasoningTiming(got.Messages[1].PartsJSON); !ok {
		t.Fatalf("reasoning row carries no timing part: %+v", got.Messages[1])
	}
	if got.Messages[2].Content != "Sure, here's what I found." {
		t.Fatalf("Messages[2].Content = %q, want the full concatenated text as a single row", got.Messages[2].Content)
	}
}

// newApprovalPendingSession drives a turn whose scripted LLM calls shell with
// sandbox_permissions=require_escalated — genuinely unsandboxed execution,
// which the real approval gate refuses to run without a decision (a plain
// sandboxed shell call, tried first while building this scenario, executes
// automatically and never reaches approval at all: only escalated execution
// does). Returns the session, the session ID, and the pending action ID
// captured from the real Wait/Action rows DispatchSurfaceTurn leaves behind,
// so the caller can complete the decision the same way a real approval UI
// would. secondResult is what the LLM returns if/when the run resumes.
func newApprovalPendingSession(t *testing.T, secondResult *llm.Result) (s *ChatSession, sessionID string, actionID string) {
	t.Helper()
	s = newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	results := []*llm.Result{{Message: func() *llm.Message {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
		})
		return &msg
	}()}}
	if secondResult != nil {
		results = append(results, secondResult)
	}
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: results})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID = "char-approval"
	err = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if err == nil {
		t.Fatalf("DispatchSurfaceTurn: want an awaiting-approval error, got nil")
	}

	got := captureCharacterization(t, s, sessionID)
	if len(got.Waits) != 1 {
		t.Fatalf("Waits = %+v, want exactly 1 pending approval", got.Waits)
	}
	if len(got.Actions) != 1 || got.Actions[0].Status != statepkg.ActionPending {
		t.Fatalf("Actions = %+v, want exactly 1 pending action", got.Actions)
	}
	return s, sessionID, got.Actions[0].ID
}

// TestCharacterizationApprovalApprove covers P0-8's approve scenario: once
// approved, the run resumes, the shell command actually executes (real
// sandboxed execution, not a stub), and the LLM is called again to produce
// the final answer.
func TestCharacterizationApprovalApprove(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it: hi")})
	s, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	decideApproval(t, s, sessionID, actionID, turn.ToolApprovalDecision{Approved: true})

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after approval resumes the run", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d (user, tool_calls, tool result, final): %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[3].Content != "Ran it: hi" {
		t.Fatalf("Messages[3].Content = %q, want the final assistant text", got.Messages[3].Content)
	}
	if got.Actions[0].Status != statepkg.ActionApproved {
		t.Fatalf("Actions[0].Status = %q, want approved", got.Actions[0].Status)
	}
}

// TestCharacterizationApprovalDeny covers P0-8's deny scenario: the run
// resumes with a denial result fed back as the tool's result instead of
// running the command, and the LLM is called again with that denial visible.
func TestCharacterizationApprovalDeny(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Understood, not running that.")})
	s, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	decideApproval(t, s, sessionID, actionID, turn.ToolApprovalDecision{Denied: true, DenyReason: "not needed"})

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after denial resumes the run", got.Waits)
	}
	if got.Actions[0].Status != statepkg.ActionDenied {
		t.Fatalf("Actions[0].Status = %q, want denied", got.Actions[0].Status)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run (denial does not fail the run)", got.Runs)
	}
	if len(got.Messages) != 4 {
		t.Fatalf("Messages = %d, want 4 (user, tool_calls, tool denial result, final): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[2].Role != "tool" {
		t.Fatalf("Messages[2].Role = %q, want tool (the denial result)", got.Messages[2].Role)
	}
	if got.Messages[3].Content != "Understood, not running that." {
		t.Fatalf("Messages[3].Content = %q, want the final assistant text", got.Messages[3].Content)
	}
}

// TestCharacterizationApprovalCancel covers P0-8's cancel scenario: unlike
// deny, cancel aborts the run outright rather than resuming it with a denial
// result — no further LLM call happens.
func TestCharacterizationApprovalCancel(t *testing.T) {
	s, sessionID, actionID := newApprovalPendingSession(t, nil) // no second result: cancel must not call the LLM again

	decideApproval(t, s, sessionID, actionID, turn.ToolApprovalDecision{Cancelled: true})

	got := captureCharacterization(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none: cancel clears the wait", got.Waits)
	}
	if got.Actions[0].Status != statepkg.ActionCancelled {
		t.Fatalf("Actions[0].Status = %q, want cancelled", got.Actions[0].Status)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want exactly 1 cancelled run: the refusal without words ends it (plan 129)", got.Runs)
	}
	// The refusal must not ask the model anything, so there is no further
	// assistant reply. The call itself is answered though — one continuation
	// records the refusal on the parked call (plan 129), so the row a resume
	// replays keeps the card the user is looking at.
	if len(got.Messages) != 3 {
		t.Fatalf("Messages = %d, want 3 (user, tool_calls, the refused result): %+v", len(got.Messages), got.Messages)
	}
	answer := got.Messages[2]
	if answer.Role != "tool" || answer.ToolStepID != "call-1" {
		t.Fatalf("Messages[2] = %+v, want the tool row answering call-1", answer)
	}
	if answer.Content != tool.RejectedStopText {
		t.Fatalf("the refused result says %q, want the stop sentence the model is told", answer.Content)
	}
	display, ok := statepkg.ParseToolDisplayPart(answer.PartsJSON)
	if !ok {
		t.Fatalf("the refused result carries no display half: %+v", answer)
	}
	if facts := displayFactsOf(&display); facts.Status != "denied" {
		t.Fatalf("the refused card's facts = %+v, want a denied call", facts)
	}
	if !strings.Contains(display.ToolMetaJSON, `"status":"denied"`) {
		t.Fatalf("the refused result does not carry the denied status: %q", display.ToolMetaJSON)
	}
}

// TestCharacterizationApprovalRememberInSession covers remembering a command
// for the session: approving with a PermissionUpdate that grants the exact
// shell command installs a session-scoped rule (never a local_settings.json
// file), and a second, independent turn that issues the same tool call in the
// same session runs it directly — no second approval wait.
func TestCharacterizationApprovalRememberInSession(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it: hi")})
	s, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	decision := turn.ToolApprovalDecision{
		Approved: true,
		Update: &safety.PermissionUpdate{
			Type:        safety.UpdateAddRules,
			Destination: safety.DestinationSession,
			Behavior:    safety.BehaviorAllow,
			Rules: []safety.PermissionRuleValue{{
				ToolName:      "Bash",
				Command:       "echo hi",
				BypassSandbox: true,
			}},
		},
	}
	decideApproval(t, s, sessionID, actionID, decision)
	first := awaitResumedRun(t, s, sessionID)
	if len(first.Runs) != 1 || first.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("first run = %+v, want completed", first.Runs)
	}

	if _, err := os.Stat(filepath.Join(s.home(), "workspace", "state", "permissions", "local_settings.json")); !os.IsNotExist(err) {
		t.Fatalf("session command memory must not write local_settings.json: err=%v", err)
	}
	if d := s.runner().EvaluatePermissionForSession(sessionID, "Bash", "echo hi"); d.Behavior != safety.BehaviorAllow || d.Matched == nil || !d.BypassSandbox {
		t.Fatalf("session does not trust the just-granted command with bypass: %+v", d)
	}

	// Second, independent turn: same shell call, new sequencedLLM (the first is
	// exhausted), same session. The session rule covers the call, so it must
	// run straight through — no second approval wait.
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe again",
		"sandbox_permissions": "use_default", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	secondFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it again: hi")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-2", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: &secondFinal},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load (second turn): %v", err)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi again",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (second turn, expected no approval needed): %v", err)
	}

	got := captureCharacterization(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none: the remembered grant must cover the second call", got.Waits)
	}
	if len(got.Runs) != 2 {
		t.Fatalf("Runs = %d, want 2 (one per turn): %+v", len(got.Runs), got.Runs)
	}
	if got.Messages[len(got.Messages)-1].Content != "Ran it again: hi" {
		t.Fatalf("final message = %q, want the second turn's reply persisted straight through", got.Messages[len(got.Messages)-1].Content)
	}
}

// Remembering a command from an escalation card must actually answer the next
// escalation for that command in this session — not write a local_settings rule
// whose bypass_sandbox bit MayWidenSandbox ignores.
func TestRememberShellCommandStopsEscalationReprompt(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it: hi")})
	s, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	req, err := s.buildSurfaceToolApprovalRequest(context.Background(), sessionID)
	if err != nil || req == nil {
		t.Fatalf("buildSurfaceToolApprovalRequest: req=%v err=%v", req, err)
	}
	choices := buildProposedOverlayChoices(*req)
	rememberIdx := -1
	for i, choice := range choices {
		if len(choice.commandPrefix) > 0 || len(choice.commandRules) > 0 {
			rememberIdx = i
			break
		}
	}
	if rememberIdx < 0 {
		t.Fatalf("approval request offered no remember choice: %+v", req.AvailableDecisions)
	}
	overlay := &approvalOverlay{req: *req, options: choices, cursor: rememberIdx, out: io.Discard}
	decision := overlay.commit()
	if !decision.Approved || decision.Cancelled || decision.Update == nil {
		t.Fatalf("remember choice did not produce an approval update: %+v", decision)
	}

	decideApproval(t, s, sessionID, actionID, decision)
	first := awaitResumedRun(t, s, sessionID)
	if len(first.Runs) != 1 || first.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("first run = %+v, want completed", first.Runs)
	}

	// The grant must live in memory on this session, never in an agent-writable file.
	if _, err := os.Stat(filepath.Join(s.home(), "workspace", "state", "permissions", "local_settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remembering an escalation must not write local_settings.json: err=%v", err)
	}
	if d := s.runner().EvaluatePermissionForSession(sessionID, "Bash", "echo hi"); d.Behavior != safety.BehaviorAllow || !d.BypassSandbox {
		t.Fatalf("remembered escalation rule must allow and bypass the sandbox in session: %+v", d)
	}
	if d := s.runner().EvaluatePermissionForSession("another-session", "Bash", "echo hi"); d.Behavior != safety.BehaviorAllow || !d.BypassSandbox {
		t.Fatalf("persisted operator rule must cover other conversations of this agent: %+v", d)
	}

	// Second, independent turn in the same session: the model asks for full
	// access again with the same command. No approval card may appear.
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe again",
		"sandbox_permissions": "require_escalated", "justification": "needs full access again",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	secondFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it again: hi")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-2", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: &secondFinal},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load (second turn): %v", err)
	}
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi again outside the sandbox",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (second turn, expected no approval needed): %v", err)
	}

	got := captureCharacterization(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none: remembered escalation still prompted", got.Waits)
	}
	if got.Messages[len(got.Messages)-1].Content != "Ran it again: hi" {
		t.Fatalf("final message = %q, want the second turn's reply persisted straight through", got.Messages[len(got.Messages)-1].Content)
	}

	// Simulate an app-server / VS Code restart after both turns: a brand-new
	// Runner with a fresh permission runtime loads from disk and still holds
	// the rule with real sandbox bypass, without touching local_settings.json.
	restarted := &runpkg.Runner{Deps: (&runpkg.Deps{
		Home: s.home(), AgentName: "main", WorkspaceRoot: s.runner().WorkspaceRoot, ProjectRoot: s.runner().ProjectRoot,
	}).WithConfig(s.runner().Config())}
	if err := restarted.Load(); err != nil {
		t.Fatalf("restarted Runner.Load: %v", err)
	}
	for _, sid := range []string{sessionID, "post-restart-new-session"} {
		if d := restarted.EvaluatePermissionForSession(sid, "Bash", "echo hi"); d.Behavior != safety.BehaviorAllow || !d.BypassSandbox {
			t.Fatalf("after restart rule lost for session %q: %+v", sid, d)
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.home(), "state", "permissions", "operator"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one operator rules file on disk: entries=%v err=%v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(s.home(), "workspace", "state", "permissions", "local_settings.json")); !os.IsNotExist(err) {
		t.Fatalf("operator command memory must still not touch local_settings.json: err=%v", err)
	}
}

// TestCharacterizationApprovalSurvivesProcessRestart covers P0-8's
// process-restart resume scenario: the ChatSession that dispatched the
// original turn is discarded entirely (simulating a process restart — the
// old session's in-memory pending-approval cache is gone), and a brand new
// ChatSession opened against the same on-disk SQLite store completes the
// approval instead. This is the case takePendingApprovalForAction's DB
// fallback (via RunStore.FindRunByAction) exists for; asserting it here
// exercises that fallback for real rather than trusting it never regresses.
func TestCharacterizationApprovalSurvivesProcessRestart(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it: hi")})
	original, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	// Reopen a fresh ChatSession against the same SQLite file and workspace,
	// the way a restarted process would: new Runner, new in-memory state, same
	// persisted store.
	restartedPipe := hook.NewAgentPipeline()
	restartedRunner := &runpkg.Runner{Deps: (&runpkg.Deps{Home: original.home(), AgentName: "main", Actions: original.actionSvc(), SessionStore: original.sessStore(), RunRT: original.runSvc(), ProjectRoot: original.home()}).WithConfig(original.runner().Config()), FileResolver: runpkg.PathResolver{}}
	// A restarted process rebuilds its Environment too, so the resumed run
	// executes through a new executor over the same persisted store. Without
	// one, Submit has nothing to run and the resumed run never leaves
	// "running".
	restartedEnv := (&process.Environment{
		Deps: &runpkg.Deps{
			Home: original.home(),

			RunRT:        original.runSvc(),
			SessionStore: original.sessStore(),
			Actions:      original.actionSvc(),
		},
		Root:       original.home(),
		SQL:        original.sqlDB(),
		ConfigPath: filepath.Join(original.home(), "forebrain.yaml"),
		Runner:     restartedRunner,
		Control:    runpkg.NewController(),
		Foreground: session.NewLocker(),
		Hooks:      restartedPipe,
	}).WithDepsConfig(original.runner().Config())
	restartedRunner.Deps = restartedEnv.Deps
	restarted := &ChatSession{cards: testStepCards, Env: restartedEnv, tuiControl: restartedEnv.Control}
	restarted.Core = turn.New(
		turn.WithSessionStore(original.sessStore()),
		turn.WithSessionSource("characterization"),
		turn.WithRunExecutor(restartedEnv.NewRunExecutor("characterization", process.RunExecutorOptions{
			PreviewMax: 4096,
			Finish:     restarted.tuiFinish,
			BeforeAgent: func(agentCtx context.Context, runID, sessionID, _ string) error {
				if hook := restarted.tuiTurnBeforeAgent(sessionID); hook != nil {
					return hook(agentCtx, runID)
				}
				return nil
			},
		})),
	)
	restoreLLM := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{{Message: &finalMsg}}})
	t.Cleanup(restoreLLM)
	if err := restarted.runner().Load(); err != nil {
		t.Fatalf("restarted Runner.Load: %v", err)
	}

	decideApproval(t, restarted, sessionID, actionID, turn.ToolApprovalDecision{Approved: true})

	got := awaitResumedRun(t, restarted, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none: the restarted session must resume and clear the wait", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}
	if got.Messages[len(got.Messages)-1].Content != "Ran it: hi" {
		t.Fatalf("final message = %q, want the resumed reply", got.Messages[len(got.Messages)-1].Content)
	}
}

// TestCharacterizationRequestPermissions covers P0-8's request_permissions
// scenario: the tool is registered for every interactive conversation (plan
// 203 fixed its switch on), always requires approval on first use regardless
// of sandbox settings (unlike shell, which only needs approval when
// escalated), and a grant scoped to the turn lets the resumed run's tool call
// succeed for real.
func TestCharacterizationRequestPermissions(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	s.runner().WorkspaceRoot = filepath.Join(s.home(), "workspace")
	toolArgs, err := json.Marshal(map[string]any{
		"reason":      "need to write output file",
		"permissions": map[string]any{"file_system": map[string]any{"write": []string{s.runner().WorkspaceRoot}}},
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Got the permissions.")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-1", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "request_permissions", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: &finalMsg},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "char-request-permissions"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "write something",
	}); err == nil {
		t.Fatalf("DispatchSurfaceTurn: want an awaiting-approval error, got nil")
	}
	pending := captureCharacterization(t, s, sessionID)
	if len(pending.Waits) != 1 || pending.Waits[0].ToolName != "request_permissions" {
		t.Fatalf("Waits = %+v, want exactly 1 pending request_permissions approval", pending.Waits)
	}
	actionID := pending.Actions[0].ID

	grant := turn.ToolApprovalDecision{
		Approved: true,
		RequestPermissionsResponse: &safety.RequestPermissionsResponse{
			Scope: safety.GrantScopeTurn,
			Permissions: safety.RequestPermissionProfile{
				FileSystem: &safety.FileSystemPermissionProfile{Write: []string{s.runner().WorkspaceRoot}},
			},
		},
	}
	decideApproval(t, s, sessionID, actionID, grant)

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after the grant resumes the run", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d: %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	if strings.Contains(got.Messages[2].Content, "error") || strings.Contains(got.Messages[2].Content, "not allowed") {
		t.Fatalf("Messages[2] (tool result) = %q, want the grant to have let the tool call succeed", got.Messages[2].Content)
	}
	if got.Messages[3].Content != "Got the permissions." {
		t.Fatalf("Messages[3].Content = %q, want the final assistant text", got.Messages[3].Content)
	}
	if got.Actions[0].Status != statepkg.ActionApproved {
		t.Fatalf("Actions[0].Status = %q, want approved", got.Actions[0].Status)
	}
}

// TestCharacterizationAskUserQuestion covers P0-8's ask-user-question
// scenario: user_interaction is registered by default (unlike
// request_permissions), always requires an answer via the action queue
// (there is no sandbox/escalation dimension to it at all), and the answer
// comes back to the tool call as the exact AskAnswerJSON payload the decision
// carried, not something service.Decide reinterprets.
func TestCharacterizationAskUserQuestion(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	toolArgs, err := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"header":      "Format",
			"question":    "Which output format do you want?",
			"multiSelect": false,
			"options": []map[string]any{
				{"label": "JSON", "description": "machine-readable"},
				{"label": "YAML", "description": "human-readable"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Using JSON as requested.")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-1", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "user_interaction", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
		{Message: &finalMsg},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "char-ask-user-question"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "pick a format for me",
	}); err == nil {
		t.Fatalf("DispatchSurfaceTurn: want an awaiting-answer error, got nil")
	}
	pending := captureCharacterization(t, s, sessionID)
	if len(pending.Waits) != 1 || pending.Waits[0].ToolName != "user_interaction" {
		t.Fatalf("Waits = %+v, want exactly 1 pending user_interaction wait", pending.Waits)
	}
	actionID := pending.Actions[0].ID

	answerJSON, err := json.Marshal(statepkg.AskAnswer{Answers: []statepkg.AskAnswerItem{
		{QuestionID: "Format", OptionIDs: []string{"JSON"}},
	}})
	if err != nil {
		t.Fatalf("marshal answer: %v", err)
	}
	decision := turn.ToolApprovalDecision{Approved: true, AskAnswerJSON: string(answerJSON)}
	decideApproval(t, s, sessionID, actionID, decision)

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after the answer resumes the run", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}
	if got.Actions[0].Status != statepkg.ActionAnswered {
		t.Fatalf("Actions[0].Status = %q, want answered", got.Actions[0].Status)
	}
	if got.Messages[len(got.Messages)-1].Content != "Using JSON as requested." {
		t.Fatalf("final message = %q, want the reply that used the answer", got.Messages[len(got.Messages)-1].Content)
	}
}

// TestCharacterizationEnterExitPlanMode covers P0-8's enter/exit plan mode
// scenario across two turns: entering needs approval only when an action
// hook is wired at all (confirmed via the code path, not assumed) and
// switches the session's persisted mode to plan; exiting always requires
// approval unconditionally and, approved with ClearContext, both restores
// the prior mode and clears the surface session.
func TestCharacterizationEnterExitPlanMode(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	enterArgs, err := json.Marshal(map[string]string{"reason": "non-trivial change, get sign-off first"})
	if err != nil {
		t.Fatalf("marshal enter args: %v", err)
	}
	enterFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Entered plan mode; drafting the plan now.")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-enter", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "enter_plan_mode", Arguments: string(enterArgs)},
			})
			return &msg
		}()},
		{Message: &enterFinal},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "char-plan-mode"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "let's redesign the auth flow",
	}); err == nil {
		t.Fatalf("DispatchSurfaceTurn (enter): want an awaiting-approval error, got nil")
	}
	pending := captureCharacterization(t, s, sessionID)
	if len(pending.Waits) != 1 || pending.Waits[0].ToolName != "enter_plan_mode" {
		t.Fatalf("Waits = %+v, want exactly 1 pending enter_plan_mode wait", pending.Waits)
	}
	enterActionID := pending.Actions[0].ID

	decideApproval(t, s, sessionID, enterActionID, turn.ToolApprovalDecision{Approved: true})
	afterEnter := awaitResumedRun(t, s, sessionID)
	if len(afterEnter.Runs) != 1 || afterEnter.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs after enter = %+v, want exactly 1 completed run", afterEnter.Runs)
	}
	if modeState, gerr := statepkg.Get(s.runner().StateRoot(), sessionID); gerr != nil || modeState.Mode != statepkg.ModePlan {
		t.Fatalf("session mode = %+v (err=%v), want plan", modeState, gerr)
	}

	// Second turn: exit_plan_mode, approved with ClearContext.
	exitFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Exited plan mode; implementing now.")})
	restore2 := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-exit", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: "{}"},
			})
			return &msg
		}()},
		{Message: &exitFinal},
	}})
	t.Cleanup(restore2)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load (second turn): %v", err)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "looks good, go ahead",
	}); err == nil {
		t.Fatalf("DispatchSurfaceTurn (exit): want an awaiting-approval error, got nil")
	}
	pendingExit := captureCharacterization(t, s, sessionID)
	var exitActionID string
	for _, a := range pendingExit.Actions {
		if a.Status == statepkg.ActionPending && a.Kind == "exit_plan_mode" {
			exitActionID = a.ID
		}
	}
	if exitActionID == "" {
		t.Fatalf("no pending exit_plan_mode action found: %+v", pendingExit.Actions)
	}

	decideApproval(t, s, sessionID, exitActionID, turn.ToolApprovalDecision{Approved: true, ClearContext: true})
	afterExit := awaitResumedRun(t, s, sessionID)
	if len(afterExit.Waits) != 0 {
		t.Fatalf("Waits after exit = %+v, want none", afterExit.Waits)
	}
	if modeState, gerr := statepkg.Get(s.runner().StateRoot(), sessionID); gerr != nil || modeState.Mode == statepkg.ModePlan {
		t.Fatalf("session mode after exit = %+v (err=%v), want restored out of plan", modeState, gerr)
	}
}

// blockingLLM signals started once Execute begins, then blocks until ctx is
// cancelled, standing in for a real provider call in flight — used to drive
// P0-9's cancel-during-LLM-call scenario, where the cancellation must land
// while the request is genuinely outstanding rather than before or after it.
type blockingLLM struct {
	started chan struct{}
}

func (m *blockingLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	close(m.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestCharacterizationCancelDuringLLMCall covers P0-9's cancel-at-the-LLM-call
// scenario: DispatchSurfaceTurn is started on its own goroutine, the test
// waits for the LLM call to genuinely be in flight, then cancels through the
// same ChatSession.CancelActiveRun a real Ctrl-C uses. Golden shape: the
// dispatch call returns a cancellation error, the run persists as cancelled,
// and the user's message is still in the transcript (a cancelled turn must
// not lose what the user asked, only the answer to it).
func TestCharacterizationCancelDuringLLMCall(t *testing.T) {
	llmDouble := &blockingLLM{started: make(chan struct{})}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-cancel-llm"

	var dispatchErr error
	done := make(chan struct{})
	go func() {
		dispatchErr = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  "do something slow",
		})
		close(done)
	}()

	select {
	case <-llmDouble.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the LLM call to start")
	}

	cancelDeadline := time.Now().Add(2 * time.Second)
	for !s.CancelActiveRun() {
		if time.Now().After(cancelDeadline) {
			t.Fatal("timed out waiting for the run to become cancellable")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DispatchSurfaceTurn to return after cancel")
	}
	// DispatchSurfaceTurn absorbs the cancellation and returns nil rather than
	// an error — confirmed empirically, not assumed: cancel is a normal
	// completion path from the caller's perspective, the same way
	// RequiresAction is, not a failure the caller must handle.
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (cancel is absorbed, not surfaced as an error)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 {
		t.Fatalf("Runs = %+v, want exactly 1", got.Runs)
	}
	if got.Runs[0].Status != statepkg.RunStatusCancelled {
		t.Fatalf("Runs[0].Status = %q, want cancelled", got.Runs[0].Status)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" || got.Messages[0].Content != "do something slow" {
		t.Fatalf("Messages = %+v, want only the user's message preserved (cancelled before any assistant output)", got.Messages)
	}
}

// TestCharacterizationCancelDuringToolCall covers P0-9's cancel-at-the-tool-
// call scenario: the scripted LLM calls shell with a command that sleeps
// long enough to cancel mid-execution. Golden shape, confirmed empirically
// rather than assumed: unlike a cancel during the LLM call itself (which
// drops the assistant turn entirely), a cancel during tool execution still
// gets a tool-result message — the shell tool's context is cancelled, it
// returns a "context canceled" error promptly, and that error is persisted
// as a normal failed tool-result the same way any other tool error would be.
// The run is still recorded as failed overall.
func TestCharacterizationCancelDuringToolCall(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	// The scripted command outlives every observation window in this test by a
	// wide margin: the dispatch-return deadline below must never race the
	// command's own natural completion (it did on loaded shared runners, where
	// a 5s sleep and a 5s deadline dead-heated). If cancellation ever breaks,
	// the deadline fires long before sleep finishes; if it works, dispatch
	// returns as soon as the killed process is reaped.
	toolArgs, err := json.Marshal(map[string]string{"command": "sleep 30", "description": "slow"})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-1", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
			})
			return &msg
		}()},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "char-cancel-tool"
	var dispatchErr error
	done := make(chan struct{})
	go func() {
		dispatchErr = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  "run a slow command",
		})
		close(done)
	}()

	// Wait for the tool call to actually be in flight (its step row recorded)
	// before cancelling, the same way TestCharacterizationCancelDuringLLMCall
	// waits for blockingLLM.started.
	toolStartedDeadline := time.Now().Add(3 * time.Second)
	for {
		got := captureCharacterization(t, s, sessionID)
		started := false
		for _, evt := range got.RunEvents {
			if evt.Type == "tool_call_started" {
				started = true
			}
		}
		if started {
			break
		}
		if time.Now().After(toolStartedDeadline) {
			t.Fatal("timed out waiting for the tool call to start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancelDeadline := time.Now().Add(2 * time.Second)
	for !s.CancelActiveRun() {
		if time.Now().After(cancelDeadline) {
			t.Fatal("timed out waiting for the run to become cancellable")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for DispatchSurfaceTurn to return after cancel")
	}
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (cancel is absorbed, not surfaced as an error)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want exactly 1 cancelled run", got.Runs)
	}
	if len(got.Messages) != 3 {
		t.Fatalf("Messages = %d, want 3 (user, assistant tool_calls, tool result recording the cancellation): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" || got.Messages[1].Role != "assistant" || got.Messages[2].Role != "tool" {
		t.Fatalf("Messages = %+v, want [user, assistant, tool]", got.Messages)
	}
	if !strings.Contains(got.Messages[2].Content, "context canceled") {
		t.Fatalf("Messages[2].Content = %q, want it to record the cancellation", got.Messages[2].Content)
	}
}

// blockingStreamingLLM emits one delta through the stream sink (so the test
// can observe streaming has genuinely begun before cancelling), then blocks
// on ctx.Done() the same way blockingLLM does for the plain non-streaming
// case — standing in for a provider stream that is cut off mid-flight.
type blockingStreamingLLM struct {
	started chan struct{}
}

func (m *blockingStreamingLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	sink := llm.StreamSinkFrom(ctx)
	if sink != nil && sink.OnDelta != nil {
		sink.OnDelta("partial answer, still typ")
	}
	close(m.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestCharacterizationCancelDuringStreaming covers P0-9's third cancel
// position: mid-stream, after some assistant text has already been
// delivered through the stream sink but before the provider call returns a
// final result. Golden shape, confirmed empirically and different from what
// the name might suggest: unlike cancelling before any token arrives
// (TestCharacterizationCancelDuringLLMCall, where nothing of the assistant
// side survives), a cancel mid-stream persists the deltas received so far as
// a partial assistant message — the accumulator that feeds the render sink
// also backs what gets written on a failed/cancelled run, so the user never
// loses text that was already streamed to their screen.
func TestCharacterizationCancelDuringStreaming(t *testing.T) {
	llmDouble := &blockingStreamingLLM{started: make(chan struct{})}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-cancel-stream"

	var dispatchErr error
	done := make(chan struct{})
	go func() {
		dispatchErr = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  "start streaming then stop",
		})
		close(done)
	}()

	select {
	case <-llmDouble.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the stream to start")
	}

	cancelDeadline := time.Now().Add(2 * time.Second)
	for !s.CancelActiveRun() {
		if time.Now().After(cancelDeadline) {
			t.Fatal("timed out waiting for the run to become cancellable")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DispatchSurfaceTurn to return after cancel")
	}
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (cancel is absorbed, not surfaced as an error)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want exactly 1 cancelled run", got.Runs)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("Messages = %d, want 2 (user, partial assistant text from the interrupted stream): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" || got.Messages[0].Content != "start streaming then stop" {
		t.Fatalf("Messages[0] = %+v, want the user's message", got.Messages[0])
	}
	if got.Messages[1].Role != "assistant" || got.Messages[1].Content != "partial answer, still typ" {
		t.Fatalf("Messages[1] = %+v, want the partial streamed text persisted verbatim", got.Messages[1])
	}
}

// TestCharacterizationTransientErrorPartialPersistence covers P0-9's
// "瞬时错误 partial 落库" requirement: a provider call that fails outright
// (not a user cancel) after already streaming some text. Golden shape,
// confirmed empirically: persistence matches a mid-stream cancel
// (TestCharacterizationCancelDuringStreaming) — the same accumulator backs
// both a cancelled and an errored run, so a transient failure loses no more
// of the user-visible answer than an explicit cancel would. But unlike a
// cancel, which DispatchSurfaceTurn absorbs as a normal completion, a
// genuine provider error IS surfaced to the caller — cancellation is an
// expected outcome the TUI itself triggered, while a transport failure is
// not, and the caller needs to know the turn didn't really succeed.
func TestCharacterizationTransientErrorPartialPersistence(t *testing.T) {
	llmDouble := erroringStreamingLLM{
		deltas: []string{"here is what I found before the "},
		err:    errors.New("connection reset by peer"),
	}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-transient-error"

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "look something up",
	})
	if dispatchErr == nil {
		t.Fatal("DispatchSurfaceTurn = nil, want the provider error surfaced to the caller")
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusFailed {
		t.Fatalf("Runs = %+v, want exactly 1 failed run", got.Runs)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("Messages = %d, want 2 (user, partial assistant text from the interrupted stream): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" || got.Messages[0].Content != "look something up" {
		t.Fatalf("Messages[0] = %+v, want the user's message", got.Messages[0])
	}
	if got.Messages[1].Role != "assistant" || got.Messages[1].Content != "here is what I found before the" {
		t.Fatalf("Messages[1] = %+v, want the partial streamed text persisted (trailing whitespace trimmed)", got.Messages[1])
	}
}

// A run that fails before saying anything closed live with its error and its
// "Worked for" line. Everything a resume needs to draw both again is kept: the
// user's message is bound to the run, the run has its clock, and the error is
// in the conversation's log under the run.
func TestCharacterizationSilentFailedRunKeepsWhatReplayCloses(t *testing.T) {
	s := newCharacterizationSession(t, erroringStreamingLLM{err: errors.New("connection reset by peer")})
	sessionID := "char-silent-failure"
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{SessionID: sessionID, UserText: "hello"}); err == nil {
		t.Fatal("DispatchSurfaceTurn = nil, want the provider error surfaced")
	}
	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusFailed {
		t.Fatalf("Runs = %+v, want one failed run", got.Runs)
	}
	runID := got.Runs[0].ID

	rows, err := s.sessStore().ListAllMessages(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Role != "user" || rows[0].RunID != runID || rows[0].RunWorkedMs <= 0 {
		t.Fatalf("rows = %+v, want the user's message bound to the timed run %s", rows, runID)
	}
	if lines := turn.RunWorkedLines(rows); lines[0].RunID != runID {
		t.Fatalf("worked lines = %+v, want the run closed after its only row", lines)
	}
	events, err := s.runSvc().ListSessionEventsOfType(context.Background(), sessionID, event.RunEventTurnError, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].RunID != runID || !strings.Contains(string(events[0].Payload), "connection reset") {
		t.Fatalf("turn errors = %+v, want the run's own error kept for replay", events)
	}
}

// TestCharacterizationSteerDeliveredMidRun covers P0-9's steer scenario:
// ChatSession.SteerSurfaceRun (the production entry point a TUI keypress
// calls while a run is active) enqueues a message mid-turn, and the agent
// loop must deliver it to the model without starting a second turn. Golden
// shape, confirmed empirically: the steer is drained right after the first
// model response (tool_orchestration_llm.go's no-tool-call steer-injection
// path) and appended into the SAME orchestration session as a user message,
// so one DispatchSurfaceTurn call ends up persisting all of it — the
// original user turn (via the normal pre-turn append), the model's first
// response, the steer as a user message, and the model's second, final
// response — as one run, not two.
func TestCharacterizationSteerDeliveredMidRun(t *testing.T) {
	first := llm.AssistantMessage([]llm.ContentPart{llm.Text("still working on it")})
	second := llm.AssistantMessage([]llm.ContentPart{llm.Text("done, addressed the steer too")})
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &first}, {Message: &second}}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-steer"

	var steerErr error
	llmDouble.onCall = func(idx int) {
		if idx != 0 {
			return
		}
		deadline := time.Now().Add(2 * time.Second)
		for !s.SurfaceInputQueue(sessionID).Steer(runpkg.Input{Parts: []llm.ContentPart{llm.Text("also check the logs")}}) {
			if time.Now().After(deadline) {
				steerErr = errors.New("timed out waiting to steer the active run")
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "start a task",
	})
	if steerErr != nil {
		t.Fatal(steerErr)
	}
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run", got.Runs)
	}
	if len(got.Messages) != 4 {
		t.Fatalf("Messages = %d, want 4 (user, first assistant reply, steer-as-user, final assistant reply): %+v", len(got.Messages), got.Messages)
	}
	wantRoles := []string{"user", "assistant", "user", "assistant"}
	wantContent := []string{"start a task", "still working on it", "also check the logs", "done, addressed the steer too"}
	for i, m := range got.Messages {
		if m.Role != wantRoles[i] || m.Content != wantContent[i] {
			t.Fatalf("Messages[%d] = %+v, want role=%q content=%q", i, m, wantRoles[i], wantContent[i])
		}
	}
}

// TestCharacterizationRetractSteerBeforeDelivery covers P0-9's retract
// scenario: a steer enqueued via SteerSurfaceRun and then pulled back via
// RetractSurfaceSteer before the run's next BeginSteerDelivery boundary
// must vanish completely — the model never sees it, and it never becomes a
// separate follow-up turn either. This is the "user changed their mind
// before it was actually sent" case, distinct from
// TestCharacterizationSteerDeliveredMidRun where the steer survives to
// delivery.
func TestCharacterizationRetractSteerBeforeDelivery(t *testing.T) {
	reply := llm.AssistantMessage([]llm.ContentPart{llm.Text("just the answer")})
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &reply}}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-retract"

	var stepErr error
	llmDouble.onCall = func(idx int) {
		if idx != 0 {
			return
		}
		deadline := time.Now().Add(2 * time.Second)
		for !s.SurfaceInputQueue(sessionID).Steer(runpkg.Input{Parts: []llm.ContentPart{llm.Text("never mind, ignore this")}}) {
			if time.Now().After(deadline) {
				stepErr = errors.New("timed out waiting to steer the active run")
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		if _, ok := s.SurfaceInputQueue(sessionID).Recall(); !ok {
			stepErr = errors.New("Recall = false, want true (steer was never delivered yet)")
		}
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "answer directly, no follow-up",
	})
	if stepErr != nil {
		t.Fatal(stepErr)
	}
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run", got.Runs)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("Messages = %d, want 2 (user, assistant — the retracted steer leaves no trace): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" || got.Messages[0].Content != "answer directly, no follow-up" {
		t.Fatalf("Messages[0] = %+v, want the user's message", got.Messages[0])
	}
	if got.Messages[1].Role != "assistant" || got.Messages[1].Content != "just the answer" {
		t.Fatalf("Messages[1] = %+v, want the assistant's answer, unaffected by the retracted steer", got.Messages[1])
	}
}

// TestCharacterizationSteerSurvivesApprovalGate covers P0-9's "跨审批门的
// 队列存续" requirement: a steer enqueued before a tool call trips the
// approval gate must not be lost while the run sits waiting — tuiWait
// (chat_session.go) deliberately keeps the session's turn input runtime alive
// across that suspension instead of discarding it the way a normal turn
// boundary does.
//
// Getting this scenario right took a wrong first attempt worth recording:
// driving approval the same way the other approval scenarios in this file
// do — call DispatchSurfaceTurn once, read the pending action off the
// capture, then decide it via a second, separate call — reliably lost the
// steer, because with no sink registered DispatchSurfaceTurn returns the
// instant RequiresAction fires, its deferred finishSurfaceExecution() runs
// immediately, and the later out-of-band decision resumes a run whose
// input queue is already gone. That is a faithful characterization of that
// calling pattern, just not of how the real TUI drives approval: run.go
// registers a real ToolApprovalDecisionSink up front (run.go:174), so in
// production DispatchSurfaceTurn's own approval loop below the initial
// dispatch is what makes the decision, keeping DispatchSurfaceTurn's call
// frame — and its queue — alive across the whole resume. Golden shape with
// a sink registered, confirmed empirically: the steer survives, but NOT at
// the tool boundary immediately after the approved tool's result the way
// TestCharacterizationSteerDeliveredMidRun's ungated case delivers it — that
// boundary check (tool_orchestration_llm.go's line-286 BeginSteerDelivery)
// isn't what catches it on a resume. Instead, the resumed run's first model
// call after the tool result is treated as this round's real response; only
// because that response has no further tool call does the OTHER
// steer-injection point (the no-tool-call "final" response branch, line
// ~204) catch it — the model answers once believing it's done, and only
// then is the queued steer appended and a further model call made to
// actually address it. A steer survives the approval gate, but costs one
// extra round trip an ungated steer doesn't pay.
func TestCharacterizationSteerSurvivesApprovalGate(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	// A registered sink is what makes this scenario representative of real
	// TUI usage rather than the other approval tests' out-of-band decision
	// call: with a sink set, DispatchSurfaceTurn's own approval loop
	// (chat_surface.go) drives the resume synchronously in the same call
	// frame (the dispatch context's foreground marker, checked in
	// resumeAfterApproval) instead of dispatching it on a goroutine, so the
	// deferred finishSurfaceExecution() at the top of DispatchSurfaceTurn only
	// fires after the resume —
	// including any steer delivery — has actually completed.
	sessionID := "char-steer-approval"
	var steerErr error
	// The steer is queued while the run sits waiting for the approval
	// decision. A message already waiting when the tool batch starts takes
	// the turn instead of it (plan 121), so the steer has to arrive here to
	// reach the gate at all.
	s.SetToolApprovalSink(&scriptedApprovalSink{
		decisions: []turn.ToolApprovalDecision{{Approved: true}},
		onPrompt: func() {
			deadline := time.Now().Add(2 * time.Second)
			for !s.SurfaceInputQueue(sessionID).Steer(runpkg.Input{Parts: []llm.ContentPart{llm.Text("also check disk space")}}) {
				if time.Now().After(deadline) {
					steerErr = errors.New("timed out waiting to steer the pre-approval run")
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
		},
	})
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	toolCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
	// The second call is the resumed run's first post-approval response: it
	// has no tool call, so it reads as "final" until the steer check on that
	// branch reopens the loop for a third call, which actually addresses it.
	postApprovalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it, that's the answer")})
	steerReplyMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("also checked disk space, that's fine too")})
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &toolCallMsg}, {Message: &postApprovalMsg}, {Message: &steerReplyMsg}}}

	restore := runpkg.SetLLMOverrideForTest(llmDouble)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if steerErr != nil {
		t.Fatal(steerErr)
	}
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (the registered sink resolves the approval synchronously, so the turn completes in one call)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after approval resumes the run", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run", got.Runs)
	}
	// With the gate answered in place (plan 127) the turn never stopped, so
	// the queued steer rides the tool-result boundary of that same run: the
	// user row lands right after the tool result and one reply covers both.
	wantRoles := []string{"user", "assistant", "tool", "user", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d (user, tool_calls, tool result, steer-as-user, reply): %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[3].Content != "also check disk space" {
		t.Fatalf("Messages[3].Content = %q, want the steer text delivered at the tool-result boundary", got.Messages[3].Content)
	}
	if got.Messages[4].Content != "Ran it, that's the answer" {
		t.Fatalf("Messages[4].Content = %q, want the reply the model gave with the tool result and the steer in view", got.Messages[4].Content)
	}
}

// TestCharacterizationAttachmentRawDisplayModelInput covers P0-7's last
// scenario: an image attachment has three representations — what the user
// typed, what the transcript displays, and what the model actually
// receives. They are three, not two, and the model's never holds the marker
// (owner, 2026-11-09): the "[Image #N]" display form belongs to the row, and
// the only line about the picture that reaches the model is the request-only
// one naming its file, after the image itself. So:
//   - model input (what capturingLLM actually receives): a text part equal
//     to the words the person typed, then a base64 image part — the only
//     place the raw image bytes travel — then the note naming its file.
//   - persisted transcript Content: the display form, marker appended.
//   - persisted PartsJSON (raw/replay form): the words plus a file_reference
//     part carrying the attachment's path/label/mime type, never inlining the
//     image bytes — replaying a session re-reads the file rather than
//     duplicating it into the database.
func TestCharacterizationAttachmentRawDisplayModelInput(t *testing.T) {
	llmDouble := &capturingLLM{text: "I see a small red square."}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-attachment"
	imgPath := newTestPNG(t)

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "what color is this?",
		Attachments: []turn.InputAttachment{
			{Path: imgPath, Label: "probe.png", MIMEType: "image/png"},
		},
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil", dispatchErr)
	}

	// Model input: the text part plus a base64 image part, nothing else.
	// received[0] is the system prompt (Runner.Load prepends it ahead of the
	// conversation), so find the user turn rather than assuming an index.
	received := llmDouble.lastReceived()
	var userMsg *llm.Message
	for i := range received {
		if received[i].Role == "user" {
			userMsg = &received[i]
			break
		}
	}
	if userMsg == nil {
		t.Fatalf("no user message in what the model received: %+v", received)
	}
	var sawText, sawImage bool
	sourceNotes := 0
	for i, part := range userMsg.Parts {
		// The line naming the image's file follows the image.
		if i > 0 && userMsg.Parts[i-1].Type == llm.ContentTypeImageBase64 {
			if part.Text != llm.ImageSourceNote(imgPath) {
				t.Fatalf("part after the image = %#v, want its source line", part)
			}
			sourceNotes++
			continue
		}
		switch part.Type {
		case llm.ContentTypeText:
			if part.Text != "what color is this?" {
				t.Fatalf("model text part = %q, want the words the person typed", part.Text)
			}
			if strings.Contains(part.Text, "[Image #") || strings.Contains(part.Text, "[Image: source:") {
				t.Fatalf("model text part = %q, want neither the display marker nor the source note folded into it", part.Text)
			}
			sawText = true
		case llm.ContentTypeImageBase64:
			if strings.TrimSpace(part.ImageBase64) == "" {
				t.Fatalf("model image part has no inline data: %+v", part)
			}
			sawImage = true
		}
	}
	if !sawText || !sawImage {
		t.Fatalf("model input parts = %+v, want one text part and one image part", userMsg.Parts)
	}
	if sourceNotes != 1 {
		t.Fatalf("source notes in the request = %d, want exactly 1 (the one after the image)", sourceNotes)
	}

	// Persisted transcript: display form in Content, raw file_reference form
	// in PartsJSON — neither should carry the base64 bytes.
	got := captureCharacterization(t, s, sessionID)
	if len(got.Messages) < 1 || got.Messages[0].Role != "user" {
		t.Fatalf("Messages = %+v, want the user's message first", got.Messages)
	}
	userRow := got.Messages[0]
	if userRow.Content != "what color is this?\n[Image #1]" {
		t.Fatalf("persisted Content = %q, want the display form with the image marker appended", userRow.Content)
	}
	if !strings.Contains(userRow.PartsJSON, "file_reference") {
		t.Fatalf("persisted PartsJSON = %q, want a file_reference part for the raw/replay form", userRow.PartsJSON)
	}
	if strings.Contains(userRow.PartsJSON, "base64") || strings.Contains(userRow.PartsJSON, "image/png\",\"data\"") {
		t.Fatalf("persisted PartsJSON = %q, want no inlined base64 image data (replay re-reads the file)", userRow.PartsJSON)
	}
	// The row's content and its parts' text differ now, and the dedup that
	// keeps a replayed prompt from carrying the message twice compares the
	// parts' text: the row must still be stored exactly once.
	var rows int
	if err := s.sessStore().DB().QueryRow(
		dbx.Rebind(dbx.DialectOf(s.sessStore().DB()),
			`SELECT count(*) FROM fb_messages WHERE session_id=? AND role='user'`),
		sessionID).Scan(&rows); err != nil {
		t.Fatalf("user row count: %v", err)
	}
	if rows != 1 {
		t.Fatalf("user rows = %d, want 1", rows)
	}
}

// TestCharacterizationApprovalReenterRequiresActionViaSink retries P0-8's
// "approval followed by a second RequiresAction" scenario (model calls two
// separate tools in the same turn, each requiring approval): a prior
// attempt at this scenario was removed from the suite after proving
// unreliable, but that attempt drove approval the out-of-band way (a
// separate decideApproval call after DispatchSurfaceTurn had already
// returned) — the same pattern TestCharacterizationSteerSurvivesApprovalGate
// later found loses queued input specifically because it dispatches the
// resume asynchronously (resumeAfterApproval sees no foreground marker on the
// context, true only inside DispatchSurfaceTurn, and spawns a lifecycle-bound
// goroutine). Driven instead through a
// registered ToolApprovalDecisionSink — the real production path — both
// approval gates resolve synchronously inside one DispatchSurfaceTurn call,
// so there is no second, concurrent resume dispatch to race against the
// first. Golden shape, confirmed empirically: resume re-enters the same
// approval gate machinery for the second tool call rather than treating the
// turn as already cleared, and the run ends up completed with both tool
// calls' results in the transcript.
func TestCharacterizationApprovalReenterRequiresActionViaSink(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	s.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{
		{Approved: true}, {Approved: true},
	}})
	toolArgs1, err := json.Marshal(map[string]string{
		"command": "echo one", "description": "probe one",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	toolArgs2, err := json.Marshal(map[string]string{
		"command": "echo two", "description": "probe two",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	firstCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs1)},
	})
	secondCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-2", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs2)},
	})
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran both")})
	restore := runpkg.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: &firstCallMsg}, {Message: &secondCallMsg}, {Message: &finalMsg},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "char-approval-reenter"
	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run two escalated commands",
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (both gates resolve synchronously inside one call)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none once both approvals have resolved", got.Waits)
	}
	if len(got.Actions) != 2 {
		t.Fatalf("Actions = %+v, want exactly 2 approved actions", got.Actions)
	}
	for i, a := range got.Actions {
		if a.Status != statepkg.ActionApproved {
			t.Fatalf("Actions[%d].Status = %q, want approved", i, a.Status)
		}
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant", "tool", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d (user, tool_calls, tool result, tool_calls, tool result, final): %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[5].Content != "Ran both" {
		t.Fatalf("Messages[5].Content = %q, want the final assistant text", got.Messages[5].Content)
	}
}

// TestCharacterizationModelSwitchAppliesWithinSession covers P0-5i's
// stability requirement, resolved against real behavior rather than the
// task's literal wording: /model-style changes are NOT deferred to a new
// session the way skill changes are — ApplyModelSelection applies
// immediately within the current session, confirmed here by switching
// models between two turns of the same session and checking which model
// each turn's persisted assistant message actually recorded. This is the
// product's real, intended behavior (an explicit slash command is expected
// to take effect right away), not a gap to fix.
func TestCharacterizationModelSwitchAppliesWithinSession(t *testing.T) {
	reply1 := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
	reply2 := llm.AssistantMessage([]llm.ContentPart{llm.Text("second answer")})
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &reply1}, {Message: &reply2}}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-model-switch"

	t.Setenv("FOREBRAIN_CHARACTERIZATION_TEST_KEY", "test-key")
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_CHARACTERIZATION_TEST_KEY}"
	next := s.cfg().LLMModels[0]
	next.ID = "llm-2"
	next.Model = "gpt-main-v2"
	s.cfg().LLMModels = append(s.cfg().LLMModels, next)
	cfgPath := filepath.Join(s.home(), "forebrain.yaml")
	if err := appcfg.Save(cfgPath, *s.cfg()); err != nil {
		t.Fatalf("appcfg.Save (initial): %v", err)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "first question",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (first): %v", err)
	}
	first := captureCharacterization(t, s, sessionID)
	if len(first.Messages) != 2 || first.Messages[1].Model != "gpt-main" {
		t.Fatalf("Messages = %+v, want the first reply recorded against gpt-main", first.Messages)
	}

	// The switch must land on the session under test: the shared chooseInSession
	// helper hardcodes "s1", so its row would be the one that changed.
	if reply := s.ChooseSurfaceSlash(context.Background(), sessionID, turn.SlashChoice{Command: "model", Value: "openai/gpt-main-v2"}).Reply; reply != "Switched to openai/gpt-main-v2." {
		t.Fatalf("/model choice replied %q", reply)
	}
	if got := cliResultModel(s, sessionID); got != "gpt-main-v2" {
		t.Fatalf("cliResultModel after switch = %q, want gpt-main-v2 (applied within the session, not deferred)", got)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "second question",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (second): %v", err)
	}
	got := captureCharacterization(t, s, sessionID)
	if len(got.Messages) != 4 {
		t.Fatalf("Messages = %d, want 4 (two user/assistant pairs): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[1].Model != "gpt-main" {
		t.Fatalf("Messages[1].Model = %q, want gpt-main (the first turn predates the switch)", got.Messages[1].Model)
	}
	if got.Messages[3].Model != "gpt-main-v2" {
		t.Fatalf("Messages[3].Model = %q, want gpt-main-v2 (the switch applied before the second turn, same session)", got.Messages[3].Model)
	}
}

// prefixCapturingLLM records a canonical, comparable snapshot of the system
// prompt and tool definitions on every call — the "stable prefix" P0-5a
// asks to be byte-identical across calls in the same session, as opposed to
// the growing conversation tail, which is expected to change.
type prefixCapturingLLM struct {
	mu       sync.Mutex
	replyIdx int
	replies  []string
	prefixes []string
}

func (m *prefixCapturingLLM) Execute(_ context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	system := ""
	for _, msg := range messages {
		if msg.Role == llm.RoleSystem {
			system += msg.TextContent()
		}
	}
	type toolSnapshot struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"input_schema"`
	}
	snaps := make([]toolSnapshot, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
		snaps = append(snaps, toolSnapshot{Name: t.Name(), Description: t.Description(), InputSchema: t.InputSchema()})
	}
	toolsJSON, err := json.Marshal(snaps)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.prefixes = append(m.prefixes, system+"\x00"+string(toolsJSON))
	idx := m.replyIdx
	m.replyIdx++
	m.mu.Unlock()

	text := "ok"
	if idx < len(m.replies) {
		text = m.replies[idx]
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	return &llm.Result{Message: &msg}, nil
}

func (m *prefixCapturingLLM) snapshots() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.prefixes...)
}

// TestCharacterizationStablePrefixAcrossTurns covers P0-5a: the serialized
// system prompt + tool definitions — the stable prefix a real provider's
// cache keys on — must be byte-identical across separate turns of the same
// session. This was previously unverified by any test in the repository;
// P0-5c/pkg/run/anthropic_prompt_cache_test.go verify the Anthropic
// breakpoint *placement* logic, which is a different claim from "the
// content those breakpoints cover never itself drifts between calls."
func TestCharacterizationStablePrefixAcrossTurns(t *testing.T) {
	llmDouble := &prefixCapturingLLM{replies: []string{"first reply", "second reply", "third reply"}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-stable-prefix"

	for i, text := range []string{"hello", "how are you", "one more question"} {
		if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  text,
		}); err != nil {
			t.Fatalf("DispatchSurfaceTurn (turn %d): %v", i+1, err)
		}
	}

	snaps := llmDouble.snapshots()
	if len(snaps) != 3 {
		t.Fatalf("captured %d prefix snapshots, want 3 (one per turn)", len(snaps))
	}
	if snaps[0] == "" {
		t.Fatal("first snapshot is empty — capture is not wired correctly")
	}
	for i := 1; i < len(snaps); i++ {
		if snaps[i] != snaps[0] {
			t.Fatalf("turn %d's system+tools prefix differs from turn 1's — the stable prefix must be byte-identical across turns in the same session.\nturn 1:  %s\nturn %d: %s", i+1, snaps[0], i+1, snaps[i])
		}
	}
}

// TestCharacterizationPrefixSurvivesConfigReload covers the prefix half of
// P3-6: applying a changed configuration must not disturb the cached prompt
// prefix of a session already under way. This is an I0 claim, and the risk is
// concrete rather than theoretical — applying a configuration calls
// Runner.Load, which
// rebuilds the agent (new system prompt, freshly registered tool table)
// underneath a live session. If any of that came back even one byte
// different, every cached turn of the session would be re-billed on the next
// call.
//
// Only the "current session's prefix is unchanged" half is asserted. P3-6
// also says a *new* session should be the one to pick a change up, but that
// half is not assertable through a forebrain.yaml reload: what the prefix
// contains is the system prompt plus the tool definitions, and
// AgentDefinition carries neither — it has only its switches, its MCP servers
// and its subagents,
// so switching the model (the realistic reload here) legitimately leaves the
// prefix identical for old and new sessions alike. Asserting a difference
// would mean contriving one rather than testing the shipped behaviour.
func TestCharacterizationPrefixSurvivesConfigApply(t *testing.T) {
	llmDouble := &prefixCapturingLLM{replies: []string{"before reload", "after reload"}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-prefix-across-reload"

	// A saved config rejects a plaintext api_key, so the fixture references an
	// env var the way a real config file would.
	t.Setenv("FOREBRAIN_PREFIX_RELOAD_TEST_KEY", "test-key")
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_PREFIX_RELOAD_TEST_KEY}"
	cfgPath := filepath.Join(s.home(), "forebrain.yaml")
	if err := appcfg.Save(cfgPath, *s.cfg()); err != nil {
		t.Fatalf("appcfg.Save (initial): %v", err)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "first turn, before the config changes",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (before reload): %v", err)
	}

	updated := *s.cfg()
	// The applied change is a file-carried setting: the model table is state,
	// so it cannot be the thing the file changes (plan 315).
	updated.ApprovalPreset = appcfg.ApprovalPresetFullAccess
	if err := appcfg.Save(cfgPath, updated); err != nil {
		t.Fatalf("appcfg.Save (updated): %v", err)
	}
	// No run is active, so this applies immediately rather than deferring.
	if err := seedConfigFromFile(s); err != nil {
		t.Fatalf("seedConfigFromFile: %v", err)
	}
	if got := s.cfg().ApprovalPreset; got != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("approval preset after reload = %q, want the applied one — the reload did not actually apply, so this test would prove nothing", got)
	}

	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "second turn, after the config changed",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn (after reload): %v", err)
	}

	snaps := llmDouble.snapshots()
	if len(snaps) != 2 {
		t.Fatalf("captured %d prefix snapshots, want 2 (one per turn)", len(snaps))
	}
	if snaps[0] == "" {
		t.Fatal("first snapshot is empty — capture is not wired correctly")
	}
	if snaps[1] != snaps[0] {
		t.Fatalf("the session's system+tools prefix changed across a config reload; every cached turn would be re-billed (I0).\nbefore: %s\nafter:  %s", snaps[0], snaps[1])
	}
}

// I0: the tool array renders ahead of the system prompt and the whole
// conversation, so any change to it re-bills the entire cached prefix. It is
// therefore fixed for the life of a session — skills are described in the
// prompt catalog and read from disk rather than occupying tool slots.
func TestCharacterizationToolArrayIsStableAcrossTurns(t *testing.T) {
	llmDouble := &prefixCapturingLLM{replies: []string{"first", "second", "third"}}
	s := newCharacterizationSession(t, llmDouble)
	sessionID := "char-stable-tool-array"

	for i, text := range []string{"hello", "use a skill please", "one more"} {
		if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  text,
		}); err != nil {
			t.Fatalf("DispatchSurfaceTurn (turn %d): %v", i+1, err)
		}
	}

	snaps := llmDouble.snapshots()
	if len(snaps) != 3 {
		t.Fatalf("captured %d prefix snapshots, want 3", len(snaps))
	}
	for i := 1; i < len(snaps); i++ {
		if snaps[i] != snaps[0] {
			t.Fatalf("the tool+system prefix changed on turn %d; every cached token would be re-billed.\nturn 1:  %s\nturn %d: %s",
				i+1, snaps[0], i+1, snaps[i])
		}
	}
}

// The second half of the reported bug: three fanout subagents were shown as
// failed on the fanout card, but opening any one of them showed its last
// assistant message and nothing else — the reason it stopped was in the one
// place the user was not looking. The closing frame is tagged with the roster
// key, so it belongs to that subagent's own view, and the fanout card in the
// primary transcript keeps its own account of the same event.
func TestSubagentFailureLandsInItsOwnView(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-plan-1"
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "primary answer"})
	r.RenderFrame(Frame{
		Kind:    FrameError,
		Title:   "subagent failed",
		Content: "the sandbox blocked git grep",
		AgentID: rosterKey,
		Final:   true,
	})

	primary := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if strings.Contains(primary, "the sandbox blocked git grep") {
		t.Fatalf("a subagent's own failure must not be retained on the primary transcript:\n%s", primary)
	}
	vm, ok := r.perAgentVM[rosterKey]
	if !ok || vm == nil {
		t.Fatalf("expected per-agent VM for roster key %q, got %v", rosterKey, r.perAgentVM)
	}
	painted := stripANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "the sandbox blocked git grep") {
		t.Fatalf("the subagent's view must end on why it stopped, got:\n%s", painted)
	}
}

// A terminal error that belongs to no subagent stays global: it is retained on
// the primary transcript and mirrored into whichever subagent view is open.
func TestUnownedErrorStaysGlobal(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.RenderFrame(Frame{Kind: FrameError, Title: "error", Content: "the provider refused the request", Final: true})
	primary := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(primary, "the provider refused the request") {
		t.Fatalf("an unowned error must stay on the primary transcript:\n%s", primary)
	}
}

// The reported bug: a subagent stopped by a usage limit fails the turn that
// dispatched it with the very same sentence. With that subagent's view open,
// the view read "subagent failed: <limit>", its "Worked for" line, and then
// "error: <limit>" again — the turn's error mirrored in as global news the
// view had just shown. The view says it once, from its own ending; the primary
// transcript keeps the turn's error; and an ownerless error saying something
// else does not enter the view either (owner 2026-11-17: the views are
// independent, so the conversation's failures stay in the conversation).
func TestTurnErrorRepeatingSubagentFailureIsNotMirroredTwice(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	red := &Reducer{tracker: NewTracker()}
	render := func(res EventResult) {
		for _, f := range res.Frames {
			r.RenderFrame(f)
		}
	}

	const rosterKey = "subagent-b5133178"
	const limit = "Usage limit reached for this account — available again in 138h 6m, at 2026-10-12 07:08 CST."
	render(red.Reduce(RunStartedMsg{RunID: "run-parent"}))
	render(red.Reduce(SubagentSpawnedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Timestamp: time.Now()}))
	r.SetActiveView(rosterKey)
	render(red.Reduce(SubagentEndedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Status: "failed", Error: limit, Timestamp: time.Now()}))
	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: limit, Timestamp: time.Now()}}))

	paint := func(vm *viewModel) string {
		return stripANSI(strings.Join(renderViewport(vm, 80, 40, 1<<30, DiffThemeDark).lines, "\n"))
	}
	view := paint(r.perAgentVM[rosterKey])
	if !strings.Contains(view, "subagent failed") || !strings.Contains(view, "Worked for") {
		t.Fatalf("the subagent's view must end on its own failure and worked line:\n%s", view)
	}
	if got := strings.Count(view, "Usage limit reached"); got != 1 {
		t.Fatalf("the subagent's view must say the limit once, said it %d times:\n%s", got, view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "Usage limit reached") {
		t.Fatalf("the turn's error must stay on the primary transcript:\n%s", primary)
	}

	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: "config reload failed: bad yaml", Timestamp: time.Now()}}))
	if view := paint(r.perAgentVM[rosterKey]); strings.Contains(view, "config reload failed: bad yaml") {
		t.Fatalf("an ownerless error entered the open subagent view:\n%s", view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "config reload failed: bad yaml") {
		t.Fatalf("an ownerless error must still land on the primary transcript:\n%s", primary)
	}
}

// plans/257: an approval-interrupted subagent's own view closes on the quiet
// stop line carrying its reason, and the turn error the interruption published
// — the same sentence, mirrored in as global news — is not said there twice.
func TestInterruptedSubagentViewSaysItsReasonOnce(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	red := &Reducer{tracker: NewTracker()}
	render := func(res EventResult) {
		for _, f := range res.Frames {
			r.RenderFrame(f)
		}
	}

	const rosterKey = "subagent-int257"
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	render(red.Reduce(RunStartedMsg{RunID: "run-parent"}))
	render(red.Reduce(SubagentSpawnedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Timestamp: time.Now()}))
	r.SetActiveView(rosterKey)
	render(red.Reduce(SubagentEndedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Status: "interrupted", Error: reason, Timestamp: time.Now()}))
	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: reason, Timestamp: time.Now()}}))

	paint := func(vm *viewModel) string {
		return stripANSI(strings.Join(renderViewport(vm, 80, 40, 1<<30, DiffThemeDark).lines, "\n"))
	}
	view := paint(r.perAgentVM[rosterKey])
	if !strings.Contains(view, subagentInterruptedLine) {
		t.Fatalf("the subagent's view must close on the interrupted stop line:\n%s", view)
	}
	if strings.Contains(view, "subagent failed") {
		t.Fatalf("a stop is not a failure; the view must not say it failed:\n%s", view)
	}
	if got := strings.Count(view, "approval continuation was interrupted"); got != 1 {
		t.Fatalf("the subagent's view must say the reason once, said it %d times:\n%s", got, view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "approval continuation was interrupted") {
		t.Fatalf("the turn's error must stay on the primary transcript:\n%s", primary)
	}
}

func (s *ChatSession) sqlDB() *sql.DB {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.SQL
}

func (s *ChatSession) tuiTrack(runID, sessionID string, cancel context.CancelFunc) {
	if s == nil {
		return
	}
	// The turn's runtime connects to the conversation's queue the way
	// ensureTUITurnInputRuntime does, so a steer the test enqueues reaches it.
	rt := s.ensureTUITurnInputRuntime(sessionID)
	ctl := s.tuiController()
	ctl.TrackRuntime(runID, sessionID, cancel, rt)
	s.notifyUI(RunStartedMsg{RunID: runID})
}

func exactCatalogMatch(token string) (llm.Model, bool) {
	needle := strings.ToLower(strings.TrimSpace(token))
	if needle == "" {
		return llm.Model{}, false
	}
	for _, m := range llm.AllModels() {
		if strings.EqualFold(m.ID, needle) || strings.EqualFold(m.APIModel, needle) {
			return m, true
		}
	}
	return llm.Model{}, false
}

func TestCatalogModelsHaveAPIModelWhenMatchedByID(t *testing.T) {
	for _, m := range llm.AllModels() {
		got, ok := exactCatalogMatch(m.ID)
		if !ok {
			t.Fatalf("expected id match for %q", m.ID)
		}
		if got.ID != m.ID {
			t.Fatalf("id=%q model=%+v", m.ID, got)
		}
		if strings.TrimSpace(got.APIModel) == "" {
			t.Fatalf("catalog model %q has blank APIModel", m.ID)
		}
	}
}

// Saving a memory note is something Forebrain Harness does alongside the user's request,
// never the request itself, so refusing it must leave the run alive. The
// overlay's negative row is therefore a denial, and the "n" key reaches it.
func TestMemoryApprovalOverlayRefusalDeniesWithoutCancellingTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		toolName  string
		inputJSON string
		wantLabel string
	}{
		{
			name:      "note",
			toolName:  "memories_add_ad_hoc_note",
			inputJSON: `{"filename":"2026-09-11T08-54-34-superchat-kb.md","note":"# Endpoint"}`,
			wantLabel: "No, don't save this note",
		},
		{
			name:      "read",
			toolName:  "memories_read",
			inputJSON: `{"path":"MEMORY.md"}`,
			wantLabel: "No, continue without reading memory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := withServiceDecisions(turn.ToolApprovalRequest{ToolName: tc.toolName, ToolInputJSON: tc.inputJSON})
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

			plain := stripANSI(strings.Join(func() []string { lines, _ := overlay.buildApprovalContent(80); return lines }(), "\n"))
			if !strings.Contains(plain, tc.wantLabel) {
				t.Fatalf("overlay missing %q:\n%s", tc.wantLabel, plain)
			}
			for _, option := range overlay.options {
				if option.cancel {
					t.Fatalf("memory approval offered a turn-cancelling row: %#v", overlay.options)
				}
			}

			decision, done := overlay.handleKey(parsedKey{kind: rawKeyRune, r: 'n'})
			if !done || !decision.Denied || decision.Cancelled || decision.Approved {
				t.Fatalf("refusal decision = %#v done=%v", decision, done)
			}
			if choice := approvalChoice(&statepkg.Action{Kind: tc.toolName}, decision); choice != "deny" {
				t.Fatalf("refusal choice = %q, want deny", choice)
			}
		})
	}
}

// A declined memory note keeps the run alive, so its card must say the note
// was denied. Reporting a cancel there told the user the whole turn had been
// torn down when Forebrain Harness was already carrying on without the note.
func TestResumeAfterDenialMarksMemoryNoteCardDenied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "memories_add_ad_hoc_note", map[string]any{"filename": "2026-09-11T08-54-34-note.md"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &statepkg.RunStore{DB: db}
	if err := statepkg.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "remember the endpoint")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "note-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
				Name: "memories_add_ad_hoc_note", Arguments: `{"filename":"2026-09-11T08-54-34-note.md","note":"# Endpoint"}`,
			}},
		),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "memories_add_ad_hoc_note",
		ToolStepID:      "note-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.ToolName != "memories_add_ad_hoc_note" || event.Msg.ToolMeta.Status != "denied" {
			t.Fatalf("notification = %#v", event.Msg)
		}
		action, _, _ := toolDisplayParts(Frame{
			Kind: FrameTool, Title: event.Msg.ToolName, ToolMeta: event.Msg.ToolMeta, Final: true,
		}, "", home)
		if action != "Memory note save denied" {
			t.Fatalf("card action = %q", action)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied memory-note notification")
	}
}

// A refused call never ran, so its card must not report it in the past tense.
// Tools that phrase their own refusal keep it; everything else falls back to
// the same flat verdict the canceled path already used.
func TestToolCardRefusalNeverClaimsTheCallRan(t *testing.T) {
	for _, tc := range []struct {
		title string
		meta  tool.ToolMeta
		want  string
	}{
		{title: "shell", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"command": "rm -rf /tmp/x"}}, want: "Denied"},
		{title: "write_file", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"file_path": "/repo/main.go"}}, want: "Denied"},
		{title: "exit_plan_mode", meta: tool.ToolMeta{Status: "denied"}, want: "Kept planning"},
		{title: "memories_add_ad_hoc_note", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"filename": "note.md"}}, want: "Memory note save denied"},
		{title: "memories_read", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"path": "MEMORY.md"}}, want: "Memory read denied"},
	} {
		action, _, suffix := toolDisplayParts(Frame{Kind: FrameTool, Title: tc.title, ToolMeta: tc.meta, Final: true}, "", "/repo")
		if action != tc.want {
			t.Fatalf("%s denied action = %q, want %q", tc.title, action, tc.want)
		}
		if tc.want == "Denied" && suffix != "" {
			t.Fatalf("%s denied card kept a suffix %q", tc.title, suffix)
		}
	}
}

// Esc dismisses the prompt, and which refusal that is belongs to the request:
// a memory note or a permission request is declined so the run survives, while
// a request that offers a cancel is still torn down. ctrl+c stays the terminal
// interrupt in every case.
func TestApprovalOverlayEscapeRefusesTheWayTheRequestDoes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		req      turn.ToolApprovalRequest
		wantDeny bool
		wantHint string
	}{
		{
			name:     "memory note",
			req:      turn.ToolApprovalRequest{ToolName: "memories_add_ad_hoc_note", ToolInputJSON: `{"filename":"2026-09-11T08-54-34-note.md","note":"# Note"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "memory read",
			req:      turn.ToolApprovalRequest{ToolName: "memories_read", ToolInputJSON: `{"path":"MEMORY.md"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "request_permissions",
			req:      turn.ToolApprovalRequest{ToolName: "request_permissions", ActionKind: "request_permissions", ToolInputJSON: `{"reason":"inspect"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "shell",
			req:      turn.ToolApprovalRequest{ToolName: "shell", ToolInputJSON: `{"command":"ls"}`},
			wantDeny: false,
			wantHint: "esc to cancel",
		},
		{
			name:     "exit_plan_mode",
			req:      turn.ToolApprovalRequest{ToolName: "exit_plan_mode", ActionKind: "exit_plan_mode", ToolInputJSON: `{"action":"exit"}`},
			wantDeny: false,
			wantHint: "esc to cancel",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(tc.req), nil)

			decision, done := overlay.handleKey(parsedKey{kind: rawKeyEscape})
			if !done || decision.Denied != tc.wantDeny || decision.Cancelled == tc.wantDeny {
				t.Fatalf("escape decision = %#v done=%v", decision, done)
			}
			interrupt, done := overlay.handleKey(parsedKey{kind: rawKeyCtrlC})
			if !done || !interrupt.Cancelled {
				t.Fatalf("ctrl+c decision = %#v done=%v", interrupt, done)
			}

			lines, _ := overlay.buildApprovalContent(80)
			if plain := stripANSI(strings.Join(lines, "\n")); !strings.Contains(plain, tc.wantHint) {
				t.Fatalf("overlay hint missing %q:\n%s", tc.wantHint, plain)
			}
		})
	}
}

// ---- approval display records: what a surface showed must be replayable ----

// sessionEventsForTest reads a session's display history in cursor order.
func sessionEventsForTest(t *testing.T, runs *statepkg.RunStore, sessionID string) []statepkg.SessionEvent {
	t.Helper()
	page, err := runs.ListSessionEvents(context.Background(), sessionID, 0, 0, 200)
	if err != nil {
		t.Fatalf("ListSessionEvents error: %v", err)
	}
	return page.Events
}

func approvalEventsOfType(t *testing.T, runs *statepkg.RunStore, sessionID, eventType string) []statepkg.SessionEvent {
	t.Helper()
	var out []statepkg.SessionEvent
	for _, e := range sessionEventsForTest(t, runs, sessionID) {
		if strings.TrimSpace(e.Type) == eventType {
			out = append(out, e)
		}
	}
	return out
}

// A canceled plan-mode gate says what was canceled. Without a branch of its own
// it fell through to the generic "the request to run <permission input>" wording,
// which for plan mode is the tool's whole argument JSON - the plan document
// itself - printed back at the user as the thing they had just refused.
func TestPlanModeCancellationNamesTheActionNotItsInputJSON(t *testing.T) {
	for _, tc := range []struct{ tool, want string }{
		{"exit_plan_mode", "You canceled forebrain's request to exit plan mode"},
		{"enter_plan_mode", "You canceled forebrain's request to enter plan mode"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			req := withServiceDecisions(turn.ToolApprovalRequest{
				ToolName: tc.tool, ActionKind: tc.tool, ToolInputJSON: `{"plan":"do the thing"}`,
			})
			decision := turn.ToolApprovalDecision{Cancelled: true}
			got, ok := approvalConfirmationText(req, decision)
			if got != tc.want || ok {
				t.Fatalf("cancel confirmation = %q (%v), want %q (false)", got, ok, tc.want)
			}
			if strings.Contains(got, "do the thing") || strings.ContainsAny(got, "{}") {
				t.Fatalf("the confirmation carried the tool's input JSON: %q", got)
			}
			if line, lineOK := approvalConfirmationLine(req, decision); line != "✗ "+tc.want || lineOK {
				t.Fatalf("confirmation line = %q (%v)", line, lineOK)
			}
		})
	}
}

// The gate is recorded before the overlay is drawn and the answer before the
// line is printed, so a user who answers a prompt and quits - or is interrupted
// while it is open - still finds both in the session's display history.
func TestApprovalSinkPersistsTheGateAndTheCancelThatAnswerIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &statepkg.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "plan the work")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{"plan": "do the thing"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, run.ID, statepkg.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "exit_plan_mode",
		ToolInputJSON: `{"plan":"do the thing"}`,
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("plan the work")),
			llm.AssistantMessage([]llm.ContentPart{llm.Text("thinking")}, llm.ToolCall{
				ID: "call-exit", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{"plan":"do the thing"}`},
			}),
		},
	}))

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, req)
	// The wait row's snapshot is the durable source for the parked call, and the
	// card identity has to survive to the surface for the record to anchor.
	if req.ToolStepID != "call-exit" {
		t.Fatalf("approval request ToolStepID = %q, want the parked call", req.ToolStepID)
	}

	f := newFakeRawSelector(t)
	f.write([]byte{0x1b})
	f.close()

	var out bytes.Buffer
	sink := NewInteractiveApprovalSinkWithTTY(&out, f.rs).WithRecorder(cs)
	decision, err := sink.PromptToolApproval(ctx, *req)
	require.NoError(t, err)
	require.True(t, decision.Cancelled, "esc must cancel a plan-mode gate: %#v", decision)

	gates := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalReq)
	require.Len(t, gates, 1, "the gate the user saw must be recorded exactly once")
	var requested event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(gates[0].Payload, &requested))
	if requested.ActionID != act.ID || requested.ActionKind != "exit_plan_mode" || requested.ToolStepID != "call-exit" {
		t.Fatalf("gate record = %+v", requested)
	}

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1)
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.Decision != string(statepkg.ActionCancelled) || p.ToolStepID != "call-exit" {
		t.Fatalf("resolved record = %+v", p)
	}
	want := "✗ You canceled forebrain's request to exit plan mode"
	if p.Confirmation != want {
		t.Fatalf("confirmation = %q, want %q", p.Confirmation, want)
	}
	if !strings.Contains(stripANSI(out.String()), want) {
		t.Fatalf("the persisted line is not what the terminal showed: %q", out.String())
	}
	// The event id is the one the post-decision publish builds from the action,
	// which is what keeps the two writes one record.
	if !strings.HasSuffix(strings.TrimSpace(resolved[0].ID), ":"+string(statepkg.ActionCancelled)) {
		t.Fatalf("resolved event id = %q", resolved[0].ID)
	}
}

// Asking a second model to review the plan decides nothing: the gate stays open
// and the user answers it again afterwards. The line is still shown, so it is
// still recorded - but under its own id and saying what it is, rather than as a
// resolution with no decision in it.
func TestPlanReviewRequestIsRecordedAsItselfNotAsAResolution(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ActionID: "act-1", ActionKind: "exit_plan_mode", ToolName: "exit_plan_mode", ToolStepID: "call-exit",
	}
	review := turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5"}

	id, reported, ok := approvalDisplayRecord(req.ActionID, req.ActionKind, turn.ToolApprovalDecision{RequestPlanReview: &review}, "")
	require.True(t, ok, "a printed line must have a record")
	if strings.HasPrefix(id, "approval-resolved:") {
		t.Fatalf("a review request claimed a resolution id: %q", id)
	}
	if reported != approvalDisplayDecisionReviewRequested {
		t.Fatalf("review request decision = %q, want %q", reported, approvalDisplayDecisionReviewRequested)
	}
	// The gate is answered afterwards, and that answer is the resolution: its id
	// is the one the post-decision publish builds, so the two writes stay one.
	resolvedID, resolved, ok := approvalDisplayRecord(req.ActionID, req.ActionKind, turn.ToolApprovalDecision{Approved: true}, "")
	require.True(t, ok)
	if resolvedID == id {
		t.Fatalf("the review note and the decision share one record id: %q", id)
	}
	if resolved != string(statepkg.ActionApproved) {
		t.Fatalf("resolution decision = %q", resolved)
	}
}

// Two rows of one provider/model are two reviewers, so asking each of them for
// a review leaves two records rather than one; a selection recorded before ids
// existed keeps the id it has always had.
func TestPlanReviewRequestRecordNamesTheRow(t *testing.T) {
	const actionID = "act-1"
	first := turn.PlanReviewModelOption{ID: "row-1", Provider: "openai", Model: "gpt-5"}
	second := turn.PlanReviewModelOption{ID: "row-2", Provider: "openai", Model: "gpt-5"}

	firstID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &first}, "")
	require.True(t, ok)
	secondID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &second}, "")
	require.True(t, ok)
	if firstID == secondID {
		t.Fatalf("the twin rows share one record id: %q", firstID)
	}
	require.Contains(t, firstID, "row-1")
	require.Contains(t, secondID, "row-2")

	// A selection with no row id — an approval replayed from before ids — keeps
	// the chain it has always had.
	anonymous := turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5"}
	anonymousID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &anonymous}, "")
	require.True(t, ok)
	require.Equal(t, "approval-review:"+actionID+":openai:gpt-5", anonymousID)
}

// The record is written by the same function that prints the line, so "shown
// implies recorded" cannot be split by a later confirmFn call site.
func TestApprovalSinkRecordsTheLineBeforeItPrintsIt(t *testing.T) {
	setForcedTermSize(120, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	recorder := &drawProbeApprovalRecorder{out: &out}
	req, decision := exactCommandApproval("go test ./...")

	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).WithRecorder(recorder).printApprovalConfirmation(req, decision)

	if recorder.confirmation == "" {
		t.Fatal("the sink recorded no confirmation")
	}
	if recorder.printedAtRecord {
		t.Fatal("the confirmation was already drawn when it was recorded")
	}
	if !strings.Contains(stripANSI(out.String()), recorder.confirmation) {
		t.Fatalf("recorded %q but printed %q", recorder.confirmation, out.String())
	}
}

// drawProbeApprovalRecorder remembers whether the renderer had already drawn the
// line by the time the sink asked it to persist it.
type drawProbeApprovalRecorder struct {
	out             *bytes.Buffer
	confirmation    string
	printedAtRecord bool
}

func (r *drawProbeApprovalRecorder) RecordApprovalGate(turn.ToolApprovalRequest) {}

func (r *drawProbeApprovalRecorder) RecordApprovalDecision(_ turn.ToolApprovalRequest, _ turn.ToolApprovalDecision, confirmation string) {
	r.confirmation = confirmation
	r.printedAtRecord = strings.Contains(stripANSI(r.out.String()), strings.TrimPrefix(confirmation, "✔ "))
}

// One action, one display record. The recorder writes the answer before the
// action service applies it, and the post-decision publish then writes the same
// id from the stored action: if the status the recorder derived ever drifted
// from the status the action takes, resume would show two records for one
// decision.
func TestApprovalDisplayRecordCollapsesWithThePostDecisionPublish(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       string
		payload    map[string]any
		decision   turn.ToolApprovalDecision
		wantStatus string
	}{
		{"cancel", "exit_plan_mode", map[string]any{"plan": "do the thing"}, turn.ToolApprovalDecision{Cancelled: true}, string(statepkg.ActionCancelled)},
		{"deny", "shell", map[string]any{"command": "ls"}, turn.ToolApprovalDecision{Denied: true}, string(statepkg.ActionDenied)},
		{"approve", "shell", map[string]any{"command": "ls"}, turn.ToolApprovalDecision{Approved: true}, string(statepkg.ActionApproved)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
			require.NoError(t, err)
			defer db.Close()

			actions := newTestActions(t, db)
			runs := &statepkg.RunStore{DB: db}
			run, err := runs.CreateRun(ctx, "s1", "gated work")
			require.NoError(t, err)
			act, err := actions.CreatePending(ctx, "s1", tc.kind, tc.payload)
			require.NoError(t, err)
			require.NoError(t, runs.SetWaitingAction(ctx, run.ID, statepkg.Wait{
				RunID: run.ID, ActionID: act.ID, ToolName: tc.kind, ToolInputJSON: `{"command":"ls"}`,
			}))

			cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
			req := turn.ToolApprovalRequest{
				SessionID: "s1", RunID: run.ID, ActionID: act.ID, ToolName: tc.kind,
				ActionKind: tc.kind, ToolInputJSON: `{"command":"ls"}`, ToolStepID: "call-1",
			}

			cs.RecordApprovalGate(req)
			cs.RecordApprovalDecision(req, tc.decision, "✗ one line")
			require.NoError(t, cs.completeSurfaceApproval(ctx, act.ID, tc.decision, nil))

			resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
			require.Len(t, resolved, 1, "one decision must leave one display record")
			var p event.ApprovalResolvedPayload
			require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
			if p.Decision != tc.wantStatus {
				t.Fatalf("record decision = %q, want %q", p.Decision, tc.wantStatus)
			}
			// The first writer wins the id, so the payload a resume replays is
			// the one carrying the line the user read.
			if p.Confirmation != "✗ one line" || p.ToolStepID != "call-1" {
				t.Fatalf("record = %+v", p)
			}
		})
	}
}

// A subagent's approval is recorded first, so it has to carry the agent that
// owns it: the store keeps the first event for an id, and a record without one
// routes the child's own decision into the conversation view.
func TestSubagentApprovalRecordKeepsItsAgentRouting(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &statepkg.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "child work")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "ls"})
	require.NoError(t, err)

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	req := turn.ToolApprovalRequest{
		SessionID: "s1", RunID: run.ID, ActionID: act.ID, ToolName: "shell", ActionKind: "shell",
		ToolInputJSON: `{"command":"ls"}`, AgentID: "subagent-42", SubagentType: "explore",
	}

	cs.RecordApprovalGate(req)
	cs.RecordApprovalDecision(req, turn.ToolApprovalDecision{Approved: true}, "✔ one line")

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1)
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.AgentID != "subagent-42" || p.SubagentType != "explore" {
		t.Fatalf("subagent record lost its routing: %+v", p)
	}
	if p.Confirmation != "✔ one line" {
		t.Fatalf("subagent record lost its confirmation: %+v", p)
	}
	gates := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalReq)
	require.Len(t, gates, 1)
	var requested event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(gates[0].Payload, &requested))
	if requested.AgentID != "subagent-42" {
		t.Fatalf("subagent gate lost its routing: %+v", requested)
	}
}

// An answered AskUserQuestion is display history too: the overlay prints no
// confirmation line and the sink has no decision hook for it, so without its own
// record a resume shows questions that were asked and never that they were
// answered.
func TestAskUserQuestionAnswerIsRecordedAsAnswered(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &statepkg.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "ask the user")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", statepkg.AskForm{
		SessionID: "s1",
		Questions: []statepkg.AskQuestion{{
			ID: "q1", Prompt: "which?", Options: []statepkg.AskOption{{ID: "one", Label: "one"}, {ID: "two", Label: "two"}},
		}},
	})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, run.ID, statepkg.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "user_interaction",
	}))

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	answer, err := json.Marshal(statepkg.AskAnswer{Answers: []statepkg.AskAnswerItem{{QuestionID: "q1", OptionIDs: []string{"one"}}}})
	require.NoError(t, err)

	require.NoError(t, cs.completeSurfaceApproval(ctx, act.ID, turn.ToolApprovalDecision{
		Approved: true, AskAnswerJSON: string(answer),
	}, nil))

	stored, err := actions.Get(ctx, act.ID)
	require.NoError(t, err)
	require.Equal(t, statepkg.ActionAnswered, stored.Status)

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1, "an answered question must be recorded")
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.Decision != string(statepkg.ActionAnswered) || p.ActionKind != "user_interaction" {
		t.Fatalf("answered record = %+v", p)
	}
	// The overlay drew no line, so a replay must not invent one.
	if p.Confirmation != "" {
		t.Fatalf("answered record invented a confirmation: %q", p.Confirmation)
	}
}

// The live surface already drew the conversation's gate as a tool card and its
// answer as the confirmation line. The notify branches that turn approval events
// into messages must therefore stay subagent-only, or the same decision lands
// twice on screen.
func TestConversationApprovalEventsDoNotNotifyTheSurfaceTwice(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runs := &statepkg.RunStore{DB: db}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	require.NoError(t, statepkg.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	notified := make(chan any, 8)
	cs.PrependUINotify(func(msg any) {
		select {
		case notified <- msg:
		default:
		}
	})

	for _, evt := range []event.RunEvent{
		event.NewRunEvent("approval-requested:act-1", "", "s1", event.RunEventApprovalReq,
			event.ApprovalRequestedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", ToolStepID: "call-1"}, time.Now()),
		event.NewRunEvent("approval-resolved:act-1:cancelled", "", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "cancelled", ToolStepID: "call-1", Confirmation: "✗ You canceled forebrain's request to exit plan mode"}, time.Now()),
	} {
		require.NoError(t, cs.publishRunEvent(ctx, evt))
	}

	select {
	case msg := <-notified:
		if m, ok := msg.(NewMessageMsg); ok {
			t.Fatalf("a conversation approval notified the surface again: %#v", m.Msg)
		}
	case <-time.After(50 * time.Millisecond):
	}
}

// TestForeignSessionEventsStayOffTheScreen pins the event funnel's session
// gate: every event is persisted to its own conversation's log, but only the
// conversation this surface is looking at may paint. Without the gate, a
// process-wide reaper and another conversation's async subagents drew ghost
// cards on whichever screen happened to be open.
func TestForeignSessionEventsStayOffTheScreen(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()

	runs := &statepkg.RunStore{DB: db}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	sessions := statepkg.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "sess-A", "sess-A"))
	require.NoError(t, sessions.Ensure(ctx, "sess-B", "sess-B"))

	var painted atomic.Int32
	cs.PrependUINotify(func(msg any) {
		painted.Add(1)
	})
	// publish sends one subagent_ended through the funnel and returns how
	// many UI messages it painted. No run id: the ending belongs to the
	// conversation, not to one turn (and a fabricated one would violate the
	// events table's run foreign key).
	publish := func(evtID, sessionID string) int32 {
		t.Helper()
		painted.Store(0)
		require.NoError(t, cs.publishRunEvent(ctx, event.NewRunEvent(evtID, "", sessionID,
			event.RunEventSubagentEnded, event.SubagentEndedPayload{
				AgentID: "agent-1", AgentType: "general-purpose", Status: "failed",
			}, time.Now())))
		waitForQueuedNotifications(t, cs)
		return painted.Load()
	}

	// The surface is looking at sess-A: sess-B's ending must stay off the
	// screen while still landing in sess-B's own log.
	cs.SetViewingSession("sess-A")
	if n := publish("ended-b1", "sess-B"); n != 0 {
		t.Fatalf("another conversation's subagent_ended painted %d message(s) on this screen", n)
	}
	bEnded, err := runs.ListSessionEventsOfType(ctx, "sess-B", event.RunEventSubagentEnded, 10)
	require.NoError(t, err)
	require.Len(t, bEnded, 1, "the foreign event must still be persisted to its own session's log")

	// The viewed conversation's own ending paints.
	if n := publish("ended-a1", "sess-A"); n != 1 {
		t.Fatalf("the viewed conversation's subagent_ended must paint once, got %d", n)
	}

	// An unattached surface keeps the old behavior: events paint.
	cs.SetViewingSession("")
	if n := publish("ended-b2", "sess-B"); n != 1 {
		t.Fatalf("an unattached surface must still paint, got %d", n)
	}

	// An event from before any conversation existed has no session to gate on.
	if n := publish("ended-void", ""); n != 1 {
		t.Fatalf("a sessionless event must still paint, got %d", n)
	}
}

// TestForeignToolStepPaintsAcrossSessions pins the session gate on the tool
// step funnel: the hook that observes a turn's tool executions draws their
// cards itself (the canonical event is only persisted alongside), so a turn
// the surface switched away from mid-run would otherwise keep painting its
// tool cards on whichever conversation is open now.
func TestForeignToolStepPaintsAcrossSessions(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	var painted atomic.Int32
	s.PrependUINotify(func(msg any) { painted.Add(1) })

	step := func(evtID string, kind string) tool.StepEvent {
		if kind == tool.StepKindToolParallelStarted {
			return tool.StepEvent{
				Kind: kind, StepID: evtID, ToolName: "read_file",
				Output: map[string]any{"summary": "Read 2 files"},
			}
		}
		return tool.StepEvent{
			Kind: kind, StepID: evtID, ToolName: "read_file",
			Input:  map[string]any{"file_path": "hello.go"},
			Output: map[string]any{"preview_text": "1|package hello", "preview_kind": "file"},
		}
	}
	// send pushes one step through the funnel and returns how many UI
	// messages it painted.
	send := func(sessionID, evtID, kind string) int32 {
		t.Helper()
		painted.Store(0)
		s.notifyToolStepHooks(tool.WithRunID(context.Background(), "run-1"), sessionID, "run-1", "tui", step(evtID, kind))
		waitForQueuedNotifications(t, s)
		return painted.Load()
	}

	// The surface is looking at sess-A: sess-B's tool card and parallel batch
	// summary must both stay off this screen.
	s.SetViewingSession("sess-A")
	if n := send("sess-B", "tool-b1", event.RunEventToolCompleted); n != 0 {
		t.Fatalf("another conversation's tool card painted %d message(s)", n)
	}
	if n := send("sess-B", "batch-b1", tool.StepKindToolParallelStarted); n != 0 {
		t.Fatalf("another conversation's parallel batch summary painted %d message(s)", n)
	}
	// The viewed conversation's own steps paint.
	if n := send("sess-A", "tool-a1", event.RunEventToolCompleted); n != 1 {
		t.Fatalf("the viewed conversation's tool card must paint once, got %d", n)
	}
	if n := send("sess-A", "batch-a1", tool.StepKindToolParallelStarted); n != 1 {
		t.Fatalf("the viewed conversation's parallel batch summary must paint once, got %d", n)
	}
}

// TestSkillCardHeaderIsNotTheReasoningColor pins the two cards apart. A Skill
// card and a "Thought for …" card sit next to each other in almost every turn
// that loads a skill, and both used foreground 147 for their glyph and header —
// so the tint that is supposed to say "this loaded a skill" said nothing.
func TestSkillCardHeaderIsNotTheReasoningColor(t *testing.T) {
	useANSI256ColorProfile(t)
	const reasoning = reasoningHeaderColor
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, "", 50*time.Millisecond))
	header := strings.SplitN(rendered, "\n", 2)[0]
	if !strings.Contains(header, "38;5;"+skillCardHeaderColor) {
		t.Fatalf("skill header is not painted %s:\n%q", skillCardHeaderColor, header)
	}
	if strings.Contains(header, "38;5;"+reasoning) {
		t.Fatalf("skill header reuses the reasoning card's color %s:\n%q", reasoning, header)
	}
	if skillCardHeaderColor == reasoning {
		t.Fatal("the skill tint must not be the reasoning tint")
	}
	// It must also stay distinct from the ordinary tool tint, or the signal is
	// gone in the other direction.
	if skillCardHeaderColor == ordinaryToolHeaderColor {
		t.Fatal("the skill tint must not be the ordinary tool tint")
	}
}

// TestSkillCardOutputMatchesOtherToolOutputBrightness pins the skill body to
// the one foreground every tool's output block uses. It carried an extra Faint
// on top of that block color, which made it the only output in the transcript
// rendered at two levels of dimming.
func TestSkillCardOutputMatchesOtherToolOutputBrightness(t *testing.T) {
	useANSI256ColorProfile(t)
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, "", 50*time.Millisecond))
	_, body, ok := strings.Cut(rendered, "\n")
	if !ok || strings.TrimSpace(stripANSI(body)) == "" {
		t.Fatalf("skill card rendered no output block:\n%q", rendered)
	}
	// \x1b[2m is the faint attribute. Ordinary tool output never carries it.
	if strings.Contains(body, "\x1b[2m") {
		t.Fatalf("skill output is faint; it must read like every other tool's output:\n%q", body)
	}
	var reference bytes.Buffer
	NewRenderer(&reference, &reference).renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "shell",
		Content:  "Loaded from /tmp/skills/review-agent/SKILL.md",
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed"},
	}, "tool", "214")
	_, refBody, refOK := strings.Cut(reference.String(), "\n")
	if !refOK {
		t.Fatalf("reference tool card rendered no output block:\n%q", reference.String())
	}
	if got, want := outputBlockColors(body), outputBlockColors(refBody); got != want {
		t.Fatalf("skill output foreground %q, want the ordinary tool output foreground %q", got, want)
	}
}

// outputBlockColors collects the SGR foreground codes an output block opens its
// lines with, which is what "the same color as the other tool cards" means.
func outputBlockColors(block string) string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(block, "\n"), "\n") {
		code := ""
		if rest, found := strings.CutPrefix(line, "\x1b[38;5;"); found {
			if digits, _, cut := strings.Cut(rest, "m"); cut {
				code = digits
			}
		}
		if !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return strings.Join(out, ",")
}

// A folded read_file card must count logical file lines, not rendered rows:
// the engine reports how many content lines the result holds
// (ToolMeta.ResultLines) and long lines wrap into extra terminal rows at
// narrow widths, which used to be counted as extra file lines.
func TestViewportCollapsedReadFileCountsLogicalLinesNotWrappedRows(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 200; i++ {
		if i%20 == 0 {
			// The engine prefixes every content line with its "N|" gutter;
			// these long lines wrap into several rendered rows.
			body.WriteString(fmt.Sprintf("%d|%s", i, strings.Repeat("x", 300)))
		} else {
			body.WriteString(fmt.Sprintf("%d|line %d", i, i))
		}
		body.WriteByte('\n')
	}
	content := "path: `/repo/big.py`\n\n```python\n" + strings.TrimRight(body.String(), "\n") + "\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "read_file",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName:     "read_file",
			Status:       "completed",
			ResultLines:  200,
			ResultOffset: 0,
			Input: map[string]any{
				"file_path": "/repo/big.py",
				"offset":    float64(0),
				"limit":     float64(220),
			},
		},
	})

	collapsed := renderViewport(&r.vm, 100, 40, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(collapsed.lines, "\n"))
	if !strings.Contains(plain, "197 more lines (click to expand)") {
		t.Fatalf("fold hint must report the engine's remaining logical lines (200-3=197), got:\n%s", plain)
	}
	// The preview shows exactly the first three logical file lines.
	if !strings.Contains(plain, "line 3") {
		t.Fatalf("collapsed preview should show the third logical line:\n%s", plain)
	}
	if strings.Contains(plain, "line 4") {
		t.Fatalf("collapsed preview must stop after three logical lines:\n%s", plain)
	}

	// Expanding shows every logical line and no hint.
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	expanded := renderViewport(&r.vm, 100, 400, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if strings.Contains(expandedPlain, "more lines (click to expand)") {
		t.Fatalf("expanded card must not keep the fold hint:\n%s", expandedPlain)
	}
	if !strings.Contains(expandedPlain, "199| line 199") || !strings.Contains(expandedPlain, "200|") {
		t.Fatalf("expanded card should show the last logical line:\n%s", expandedPlain)
	}
}

// The header range describes the page the engine returned, never the range
// the caller asked for: a limit beyond the 200-line ceiling used to print
// "lines 1-220" for a 200-line page.
func TestToolDisplayHeaderReadFileUsesResultLineFacts(t *testing.T) {
	tests := []struct {
		name        string
		resultLines int
		resultOff   int
		want        string
	}{
		{name: "top of file", resultLines: 200, resultOff: 0, want: "lines 1-200"},
		{name: "paged", resultLines: 200, resultOff: 200, want: "lines 201-400"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := ToolDisplayHeader(Frame{
				Kind:  FrameTool,
				Title: "read_file",
				Final: true,
				ToolMeta: tool.ToolMeta{
					ToolName:     "read_file",
					Status:       "completed",
					ResultLines:  tt.resultLines,
					ResultOffset: tt.resultOff,
					Input: map[string]any{
						"file_path": "/repo/big.py",
						"offset":    float64(tt.resultOff),
						"limit":     float64(220),
					},
				},
			}, "")
			if !strings.Contains(header, tt.want) {
				t.Fatalf("header = %q, want it to contain %q", header, tt.want)
			}
			if strings.Contains(header, "lines 1-220") {
				t.Fatalf("header must not show the requested range: %q", header)
			}
		})
	}
}

// TestPlanReviewRunIsAChildOfTheGatedRun pins that the reviewer's run row is a
// subagent run of the run parked at the exit_plan_mode gate, recorded in the
// conversation: a top-level run under the reviewer's worker session names a
// session that has no row, and the database refuses it.
func TestPlanReviewRunIsAChildOfTheGatedRun(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: ship it.", nil },
	}}
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := statepkg.NewSessionStore(db, "main").Ensure(context.Background(), "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	runs := &statepkg.RunStore{DB: db}
	gate, err := runs.CreateRun(context.Background(), "session-1", "plan the change")
	if err != nil {
		t.Fatal(err)
	}
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"},
	)
	cs := sessionEnv{
		Home:      home,
		ActionSvc: newTestActions(t, db),
		Runner:    &runpkg.Runner{Deps: (&runpkg.Deps{Home: home, ProjectRoot: home, RunRT: runs}).WithConfig(cfg), SubagentExecutor: executor},
	}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "session-1", RunID: gate.ID})
	// The shared flow reads the plan from the session's own plan file.
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")
	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}

	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, gate.ID, reviewer, nil); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(executor.calls) != 1 || executor.calls[0].superviseRunID == "" {
		t.Fatalf("review must supervise a child run of the gated run, calls = %+v", executor.calls)
	}
	child, err := runs.GetRun(context.Background(), executor.calls[0].superviseRunID)
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentRunID != gate.ID || child.SessionID != "session-1" {
		t.Fatalf("review run = parent %q session %q, want a child of %q in session-1", child.ParentRunID, child.SessionID, gate.ID)
	}
}

// newModelSelectionTestSession builds a characterization-style session whose
// runner is loaded and pinned, with two reasoning-capable providers under
// main, both rows ensured.
func newModelSelectionTestSession(t *testing.T) *ChatSession {
	t.Helper()
	t.Setenv("FOREBRAIN_MODEL_SELECTION_TEST_KEY", "test-key")
	s := newCharacterizationSession(t, nil)
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_MODEL_SELECTION_TEST_KEY}"
	second := s.cfg().LLMModels[0]
	second.ID = "llm-2"
	second.Model = "gpt-other"
	second.Params = appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`)
	s.cfg().LLMModels = append(s.cfg().LLMModels, second)
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	// The pinned runtime follows the file the fixture just wrote.
	require.NoError(t, seedConfigFromFile(s))
	ctx := context.Background()
	for _, sid := range []string{"sess-a", "sess-b"} {
		require.NoError(t, s.sessStore().Ensure(ctx, sid, sid))
	}
	return s
}

func (s *ChatSession) storedSelection(t *testing.T, sid string) statepkg.SessionModelSelection {
	t.Helper()
	sel, ok, err := s.sessStore().SessionModelSelection(context.Background(), sid)
	require.NoError(t, err)
	require.True(t, ok, "session %s has no stored selection", sid)
	return sel
}

func requireRunnerModel(t *testing.T, s *ChatSession, provider, model, effort string) {
	t.Helper()
	sel := runpkg.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, provider, sel.Provider)
	require.Equal(t, model, sel.Model)
	require.Equal(t, effort, sel.Effort)
}

// newSwitchState builds the stream state the main loop switches through.
func newSwitchState(s *ChatSession, sid string) *streamState {
	return &streamState{sessionID: sid, session: s}
}

func TestInteractiveResumeRestoresSessionModelSelection(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// Two pinned sessions and one empty one. sess-a's write comes last, so
	// it is the agent's most recently used model.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-main"}, nil))
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")

	// A → B: B's own stored row is restored exactly, no effort.
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// B → A: the stored selection is restored exactly, effort included.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// A → C: a session with no row of its own opens on the agent's most
	// recently used model (owner 2026-10-23) — not the file default.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-c")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// C → A → C again stays deterministic.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-c")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
}

// TestNewSessionOpensOnTheLeftConversationsModel pins owner's ruling
// (2026-12-18): /new opens on the model the conversation it was typed in
// runs on, pinned as the new session's own row at /new time. A newer row of
// another conversation — the agent's most recently used one, the reading
// /new used to follow — must not steal the default.
func TestNewSessionOpensOnTheLeftConversationsModel(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// Another conversation chooses a different model later: its row is now
	// the agent's most recently used one.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-main"}, nil))

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-b")
	// Back on sess-a: its own stored choice is restored.
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)

	// The new conversation's row is pinned at /new with sess-a's model and
	// effort — not left to the newest row of the agent.
	row := s.storedSelection(t, res.SessionID)
	require.Equal(t, "gpt-other", row.Model)
	require.Equal(t, "high", row.Effort)
	// The conversations it came from keep their own choices untouched.
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-b").Model)

	// Entering it opens on the inherited model, effort included.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, res.SessionID)
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
}

// TestNewConversationOpensOnTheLeftConversationsModelAndFooterNamesIt pins
// both halves of owner's ruling (2026-12-18): /new opens on the model the
// conversation it was typed in runs on — pinned as the new session's own row
// at /new time — and the composer footer names exactly that model.
//
// The reading is the left conversation's own model, so it keeps working after
// the user edits the configured default: the third conversation still opens
// on the model the second one runs on, not whatever the configured default
// says now.
func TestNewConversationOpensOnTheLeftConversationsModelAndFooterNamesIt(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// sess-a runs the entry that does not sit at the file's default position.
	for i := range s.cfg().LLMModels {
		if s.cfg().LLMModels[i].Model == "gpt-main" {
			s.cfg().LLMModels[i].Params = appcfg.LLMRequestParams(`{"reasoning":{"effort":"low"}}`)
		}
	}
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	require.NoError(t, seedConfigFromFile(s))
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// setConfiguredDefault is the user's own action on the file — the one
	// thing that may change the configured default.
	setConfiguredDefault := func(model string) {
		at := -1
		for i := range s.cfg().LLMModels {
			if s.cfg().LLMModels[i].Model == model {
				at = i
			}
		}
		require.NotEqual(t, -1, at, "model %s is not configured", model)
		s.cfg().LLMModels[0], s.cfg().LLMModels[at] = s.cfg().LLMModels[at], s.cfg().LLMModels[0]
		require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
		require.NoError(t, seedConfigFromFile(s))
	}
	setConfiguredDefault("gpt-other")
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")

	// The second conversation opens on the model sess-a runs on, and the
	// footer says so. The row is pinned at /new itself — the inheritance is
	// the new session's own choice from the start, not an adoption deferred
	// to its first message.
	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	second := res.SessionID
	require.Equal(t, "gpt-other", s.storedSelection(t, second).Model)
	require.Equal(t, "high", s.storedSelection(t, second).Effort)
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, second)
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "openai/gpt-other", renderer.footer.Model)
	require.Equal(t, "high", renderer.footer.ReasoningEffort)

	// The user then moves the configured default away from it.
	setConfiguredDefault("gpt-main")
	require.Equal(t, "gpt-main", s.cfg().LLMModels[0].Model)

	// A third conversation, opened from the second, still opens on the model
	// the second one runs on — and sess-a keeps its own stored choice.
	res, ok = s.ExecuteSurfaceSlash(ctx, second, "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	third := res.SessionID
	require.Equal(t, "gpt-other", s.storedSelection(t, third).Model)
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, third)
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "openai/gpt-other", renderer.footer.Model)
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)
}

// TestNewSessionOpensThroughTheSessionEntryPoint pins where the MCP list is
// resolved again: entering a conversation re-resolves it, a model change in
// the middle of a conversation does not.
func TestNewSessionOpensThroughTheSessionEntryPoint(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	var resolves int
	s.Env.Deps.MCPResolve = func(string, string, safety.ProjectContext) (runpkg.MCPServersResolution, error) {
		resolves++
		return runpkg.MCPServersResolution{}, nil
	}

	// /model is not a session opening: the MCP half is replayed from the
	// cache, so no server list is resolved again.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	require.Equal(t, 0, resolves, "a model switch must not re-resolve the MCP list")

	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	require.Equal(t, 0, resolves, "creating the conversation must not resolve the list by itself")

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, res.SessionID)
	require.NoError(t, err)
	require.True(t, switched)
	require.Greater(t, resolves, 0, "entering a conversation must re-resolve the MCP list")
}

// consentSession is a session that offers the project-servers consent half:
// the entries nobody decided about yet, the answers it was given, and the
// order in which the surface asked and activated.
type consentSession struct {
	*fakeSession
	pending    []projectServerItem
	decided    [][]projectServerItem
	answers    []projectServersAnswer
	reconciles int
	order      []string
}

func (s *consentSession) PendingProjectServers() []projectServerItem {
	return s.pending
}

func (s *consentSession) DecideProjectServers(items []projectServerItem, answer projectServersAnswer) error {
	s.decided = append(s.decided, append([]projectServerItem(nil), items...))
	s.answers = append(s.answers, answer)
	s.order = append(s.order, "decide")
	return nil
}

func (s *consentSession) ReconcileSessionMCP() error {
	s.reconciles++
	return nil
}

func (s *consentSession) ActivateSessionModel(ctx context.Context, sessionID string) (string, error) {
	s.order = append(s.order, "activate")
	return s.fakeSession.ActivateSessionModel(ctx, sessionID)
}

// TestNewSessionAsksForProjectServersBeforeSwitching pins the order of the
// two halves: the project's undecided servers are asked about on one panel
// before the surface enters the target conversation, so the answer is what
// that conversation's own reconcile reads and the allowed server is up in the
// session being entered rather than one session later.
func TestNewSessionAsksForProjectServersBeforeSwitching(t *testing.T) {
	session := &consentSession{
		fakeSession: &fakeSession{},
		pending: []projectServerItem{
			{Kind: projectServerMCP, Name: "stub2", Detail: "runs /tmp/mcpstub", Fingerprint: "fp"},
		},
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &projectServersRecordingSelector{
		answer: projectServersAnswer{Decided: true, Allowed: []bool{true}},
	}
	cmds := newCommandController(session, renderer, selector, nil, t.TempDir())
	state := &streamState{sessionID: "sess-a", session: session}

	handled, _, _, _ := applySlashOutcome(context.Background(), cmds, renderer, nil, state, "/new", "/new", ComposerSubmission{}, SlashOutcome{
		Handled:         true,
		Reply:           "Started a new conversation.",
		SessionChanged:  true,
		SessionSwitched: true,
		SessionID:       "sess-b",
	})
	require.True(t, handled)
	require.Equal(t, 1, selector.reviews, "the panel must be shown exactly once")
	require.Len(t, selector.listed[0], 1)
	require.Equal(t, "runs /tmp/mcpstub", selector.listed[0][0].Detail,
		"the panel must show what the entry would run")
	require.Len(t, session.decided, 1, "the answer must be recorded exactly once")
	require.True(t, session.answers[0].Allowed[0], "the checked entry must be recorded as allowed")
	require.Equal(t, []string{"decide", "activate"}, session.order,
		"the consent must be asked before the conversation is entered")
	require.Equal(t, 0, session.reconciles,
		"the answer is read by the switch's own re-resolution, so no extra reconcile is needed")
}

func TestForkCopiesSessionModelSelection(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// The source never ran /model: its runtime pin has no durable row. The
	// fork must still inherit the live selection.
	requireRunnerModel(t, s, "openai", "gpt-main", "")
	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/fork")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	target := res.SessionID

	// The fork materialized the source's live selection before copying.
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-a").Model)
	require.Equal(t, "gpt-main", s.storedSelection(t, target).Model)

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, target)
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// A source with an explicit non-default selection passes it on.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	res, ok = s.ExecuteSurfaceSlash(ctx, "sess-b", "/fork")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	require.Equal(t, "gpt-other", s.storedSelection(t, res.SessionID).Model)
	require.Equal(t, "high", s.storedSelection(t, res.SessionID).Effort)
}

// TestFooterNamesWhatAProjectConversationAdoptsBeforeAnyProjectRunner pins the
// second half of the footer fix. A conversation bound to a project runs its
// turns on the project runner, which the pool builds from the live
// configuration on the first turn. Before that happens there is no runner to
// read, and the terminal used to answer from its base runner — loaded at
// process start, so it could name a model no request of this conversation ever
// carried. The answer is what that first turn adopts instead: a conversation
// that never chose follows the agent's most recently used model (owner
// ruling, 2026-10-23), resolved against the live configuration.
//
// The three candidate answers are made to differ on purpose: the most
// recently used model is gpt-other, while this process's base-runner pin and
// the configured default are both gpt-main. Either old reading fails here.
func TestFooterNamesWhatAProjectConversationAdoptsBeforeAnyProjectRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// sess-a picks the non-default entry: it is now the agent's most recently
	// used model, effort included.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// The base runner is then put back on the configured default without
	// writing any session row, so "what this process pinned" and "what the
	// newest row says" are no longer the same answer.
	require.NoError(t, s.runner().SetPrimaryModel("openai", "gpt-main", nil))
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// The same agent scope the environment's pool resolves projects under.
	s.Env.Deps.AgentName = "main"
	projects := statepkg.NewProjectStore(s.Env.SQL, "main")
	project, err := projects.Create(ctx, statepkg.CreateProjectInput{Name: "footer-adopts", Root: s.home()})
	require.NoError(t, err)
	require.NoError(t, projects.BindSession(ctx, "sess-b", project.ID))

	bound := s.sessionModelState("sess-b")
	require.True(t, bound.Set)
	require.Equal(t, "gpt-other", bound.Model, "the footer must name the model the first turn will adopt")
	require.Equal(t, "high", bound.Effort, "the adopted effort travels with the adopted model")
	s.SetViewingSession("sess-b")
	require.Equal(t, "openai/gpt-other", summarizeComposerModel(s))
}

func TestResumeMissingStoredModelOpensWithWarning(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))

	// Remove the pinned pair from the config; the stored row is now stale.
	s.cfg().LLMModels = s.cfg().LLMModels[:1]
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	require.NoError(t, seedConfigFromFile(s))

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-b")
	switched, warning, err := switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	// The conversation still opens (on the config default, which always
	// resolves), warns that the next message will be refused, and keeps the
	// row exactly as the user wrote it.
	require.NotEmpty(t, warning, "the staleness must be visible to the user")
	require.Contains(t, warning, "no longer configured")
	require.Contains(t, warning, "/model")
	requireRunnerModel(t, s, "openai", "gpt-main", "")
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model, "the stored row must not be rewritten")
	_, err = s.ActivateSessionModel(ctx, "sess-a")
	require.NoError(t, err)
}

func TestModelPersistenceFailureRollsBackRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// The session row is ensured while the database is still open; the save
	// then fails because the database is closed underneath it. The runner
	// itself does not need the database to rebuild, so the rollback runs.
	db := s.sessStore().DB()
	require.NoError(t, db.Close())

	err := s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil)
	require.Error(t, err)
	// The rollback succeeded, so the outcome is a plain failure — not
	// uncertain, and the runner is back on the previous model.
	require.Equal(t, turn.ModelNotApplied, turn.SelectionApplyOutcome(err))
	requireRunnerModel(t, s, "openai", "gpt-main", "")
}

// TestSwitchFailureKeepsQueuedInputAndSession aborts the switch before any
// outgoing UI state moves: a failed activation must not drop queued input or
// change the active session id.
func TestSwitchFailureKeepsQueuedInputAndSession(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	// Pin the live runtime on the second provider first, so the target's
	// stored choice is not already what the runner runs.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	// sess-b's stored pair is the first provider's original model id.
	_, err := s.sessStore().SaveSessionModelSelection(ctx, "sess-b", statepkg.SessionModelSelection{
		Provider: "openai", Model: "gpt-main", Effort: "",
	})
	require.NoError(t, err)
	// Remove that pair from the live config: the stored choice is stale.
	s.cfg().LLMModels[0].Model = "gpt-renamed"
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))

	state := newSwitchState(s, "sess-a")
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	// Queue input as the live surface would, through the conversation's queue.
	if q := state.sessionQueue(); q != nil {
		q.FollowUp(queueInput(textSubmission("still mine")))
	}
	switched, warning, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	// The stored pair is gone: the conversation still opens — on the config
	// default (always resolvable), so /model stays reachable — warns that the
	// next message will be refused, and the switch still happens.
	require.NoError(t, err)
	require.True(t, switched)
	require.Contains(t, warning, "no longer configured")
	requireRunnerModel(t, s, "openai", "gpt-renamed", "")
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-b").Model, "the stored row must not be rewritten")
	if q := s.SurfaceInputQueue("sess-a"); q != nil {
		require.False(t, q.Preview().Visible(), "a successful switch still discards queued input")
	}
	require.Equal(t, "sess-b", state.sessionID)
}

// stub usage to keep the llm import referenced when fixtures change shape.
var _ = llm.FormatProviderModel

// crossProcessFixture is two independently loaded runtimes — two Runners, two
// Environments — over one shared home and config file, the way two processes
// see the same installation. Both load before any switch, so each holds its
// own published pin.
type crossProcessFixture struct {
	home    string
	cfgPath string
	cfg     *appcfg.Root
	a       *ChatSession
	b       *ChatSession
}

func writeCrossProcessConfig(t *testing.T, path string, cfg *appcfg.Root) {
	t.Helper()
	require.NoError(t, appcfg.Save(path, *cfg))
}

func newCrossProcessFixture(t *testing.T) *crossProcessFixture {
	t.Helper()
	t.Setenv("FOREBRAIN_CROSS_PROCESS_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: key, BaseURL: "http://m1.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	writeCrossProcessConfig(t, cfgPath, cfg)
	return &crossProcessFixture{home: home, cfgPath: cfgPath, cfg: cfg}
}

// loadRuntime builds one process's runtime: its own Deps over the shared
// home, its own loaded Runner, its own Environment and ChatSession. Loading
// reads the file as it stands, exactly as a process start does.
func (f *crossProcessFixture) loadRuntime(t *testing.T, sessionID string) *ChatSession {
	t.Helper()
	loaded, err := loadDocumentForTest(f.cfgPath)
	require.NoError(t, err)
	loaded.LLMModels = f.cfg.LLMModels
	db, err := statepkg.OpenStateForTest(context.Background(), filepath.Join(f.home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessStore := statepkg.NewSessionStore(db, "main")
	require.NoError(t, sessStore.Ensure(context.Background(), sessionID, sessionID))
	deps := &runpkg.Deps{
		Home:         f.home,
		AgentName:    "main",
		SessionStore: sessStore,
	}
	deps.SetConfig(&loaded)
	env := &process.Environment{Root: f.home, ConfigPath: f.cfgPath, Deps: deps}
	runner := &runpkg.Runner{Deps: env.Deps}
	env.Runner = runner
	require.NoError(t, runner.Load())
	return &ChatSession{cards: testStepCards, Env: env, tuiControl: runpkg.NewController()}
}

// applyFileIn is the user's edit of the shared document: the file is
// rewritten, and the model table the edit names is published to this process
// the way a write path stores it (plan 315: the table is state, never a file
// section).
func (f *crossProcessFixture) applyFileIn(t *testing.T, s *ChatSession, cfg *appcfg.Root) {
	t.Helper()
	writeCrossProcessConfig(t, f.cfgPath, cfg)
	s.cfg().LLMModels = cfg.LLMModels
	require.NoError(t, seedConfigFromFile(s))
	f.cfg = cfg
}

func requireModel(t *testing.T, s *ChatSession, provider, model, effort string) {
	t.Helper()
	sel := runpkg.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, provider, sel.Provider)
	require.Equal(t, model, sel.Model)
	require.Equal(t, effort, sel.Effort)
}

// TestModelChoiceDoesNotLeakToSecondProcess is the headline bug: process A
// switching models must not move process B, any other conversation, or the
// shared configuration file. The choice is a conversation fact — it lives on
// A's session row — so the file stays byte-identical, and B only follows a
// default the user edited into the file itself.
func TestModelChoiceDoesNotLeakToSecondProcess(t *testing.T) {
	f := newCrossProcessFixture(t)
	ctx := context.Background()
	f.a = f.loadRuntime(t, "sess-a")
	f.b = f.loadRuntime(t, "sess-b")
	requireModel(t, f.a, "openai", "gpt-m1", "")
	requireModel(t, f.b, "openai", "gpt-m1", "")

	// B's conversation picks its own model, effort included.
	high := "high"
	require.NoError(t, f.b.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-m1"}, &high))
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	before, err := os.ReadFile(f.cfgPath)
	require.NoError(t, err)

	// A switches m1 → m2 through the real /model flow.
	require.Equal(t, "Switched to openai/gpt-m2.",
		f.a.ChooseSurfaceSlash(ctx, "sess-a", turn.SlashChoice{Command: "model", Value: "openai/gpt-m2"}).Reply)
	requireModel(t, f.a, "openai", "gpt-m2", "")
	// A's switch is immediately durable for A's own session.
	sel, ok, err := f.a.sessStore().SessionModelSelection(ctx, "sess-a")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "gpt-m2", sel.Model)
	// The row names the configured row the pick chose, not just the pair it
	// carries: two rows of one provider/model are told apart only by the id
	// (plan 261), which is what a later read routes the conversation by.
	require.Equal(t, "llm-2", sel.ModelID)

	// The shared file is byte-identical: this is the channel that used to
	// carry A's pick into every other process, every fresh runner, and every
	// conversation that had not chosen yet.
	after, err := os.ReadFile(f.cfgPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after), "A's /model rewrote the shared config file:\nbefore:\n%s\nafter:\n%s", before, after)
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	// The user then edits the file itself — the one action that may change a
	// configured default. B's own conversation keeps its row; a conversation
	// in B that never chose opens on the agent's most recently used model
	// (owner 2026-10-23): A's switch left gpt-m2 as the newest session row,
	// which is what a fresh conversation follows — the edited file default
	// (gpt-m3) is only the fallback, not the decider.
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	edited := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m3", APIKey: key, BaseURL: "http://m3.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: key, BaseURL: "http://m1.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, edited)
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	fresh := f.loadRuntime(t, "sess-fresh")
	require.NoError(t, func() error { _, err := fresh.ActivateSessionModel(ctx, "sess-fresh"); return err }())
	requireModel(t, fresh, "openai", "gpt-m2", "")
	require.Equal(t, "gpt-m2", fresh.sessionModelState("sess-fresh").Model, "the footer of a conversation that never chose")
}

// TestCrossProcessProviderDetailsStillRefresh pins the other half of the
// contract: a pin is identity, not a frozen provider record. B's credentials
// and base URL refresh from the file on every reload.
func TestCrossProcessProviderDetailsStillRefresh(t *testing.T) {
	f := newCrossProcessFixture(t)
	f.a = f.loadRuntime(t, "sess-a")
	f.b = f.loadRuntime(t, "sess-b")
	requireModel(t, f.b, "openai", "gpt-m1", "")
	require.Equal(t, "http://m1.test/v1", runpkg.PrimaryEndpoint(f.b.runner()))

	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	rotated := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: "rotated-key", BaseURL: "http://rotated.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, rotated)
	requireModel(t, f.b, "openai", "gpt-m1", "")
	require.Equal(t, "http://rotated.test/v1", runpkg.PrimaryEndpoint(f.b.runner()))

	// Removing B's pair keeps B on the SAME model (the published snapshot's
	// entry) — reload never fails on a missing pin and never switches models
	// either; the conversation that pinned it is refused at its next turn.
	withoutPair := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, withoutPair)
	requireModel(t, f.b, "openai", "gpt-m1", "")
}

// TestCrossProcessAgentSwitchDropsOldPin pins the /agent rule at the
// Environment level: switching a loaded runtime to another primary agent
// adopts that agent's default; the previous agent's pin is not carried in.
func TestCrossProcessAgentSwitchDropsOldPin(t *testing.T) {
	f := newCrossProcessFixture(t)
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	f.cfg.LLMModels = append(f.cfg.LLMModels, appcfg.LLMModelConfig{
		ID: "llm-review", Provider: "openai", Model: "gpt-review", APIKey: key, BaseURL: "http://review.test/v1",
	})
	f.cfg.Agents.Definitions["reviewer"] = appcfg.AgentDefinition{DefaultModel: "llm-review"}
	writeCrossProcessConfig(t, f.cfgPath, f.cfg)
	f.a = f.loadRuntime(t, "sess-a")
	requireModel(t, f.a, "openai", "gpt-m1", "")

	// ApplyAgent mutates the shared runner's tenant fields and reloads; the
	// pin must follow the new agent's default, not survive as main's.
	require.NoError(t, process.ApplyAgent(f.a.agentSwitchDeps(), appcfg.Summary{ID: "reviewer", WorkspaceRoot: filepath.Join(f.home, "workspace")}))
	requireModel(t, f.a, "openai", "gpt-review", "")
}

var _ = os.Setenv

// The three model/config rollback invariants the process reload path pins in
// pkg/run, mirrored here for the TUI's own reload seam: a failed reload
// leaves the session on its previous config, a rollback failure is visible
// rather than discarded, and a live model selection concurrent with a config
// reload never corrupts the published selection.

func TestApplyConfigFromDiskKeepsServingWhenProvidersEmptied(t *testing.T) {
	t.Setenv("FOREBRAIN_TUI_RELOAD_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	good := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-a",
		APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(cfgPath, good))
	db, err := statepkg.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := sessionEnv{
		Home: home, SQL: db, SessStore: statepkg.NewSessionStore(db, "main"),
		Config: appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "gpt-a",
			APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
		})},
		Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}},
	}.session()
	require.NoError(t, seedConfigFromFile(s))
	live := s.cfg()
	require.Equal(t, "gpt-a", live.LLMModels[0].Model)

	// A config whose providers list is emptied parses and passes the startup
	// check, and a reload must not fail on the missing pin either: the runner
	// keeps serving the published snapshot's model (no switch, no torn
	// write). The error lands at the use point — a session that pinned the
	// gone pair is refused at its next turn, where the user can re-choose.
	require.NoError(t, os.WriteFile(cfgPath, []byte("agents:\n  definitions:\n    main: {}\n"), 0o600))
	require.NoError(t, seedConfigFromFile(s))
	require.NotSame(t, live, s.cfg(), "a successful reload adopts the new config pointer")
	sel := runpkg.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, "gpt-a", sel.Model, "the runner keeps serving the snapshot's model")
}

func TestSelectModelConcurrentWithConfigApply(t *testing.T) {
	t.Setenv("FOREBRAIN_TUI_CONCURRENT_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://a.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://b.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(cfgPath, cfg))
	db, err := statepkg.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := sessionEnv{
		Home: home, SQL: db, SessStore: statepkg.NewSessionStore(db, "main"),
		Config: appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "gpt-a",
			APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
		})},
		Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}},
	}.session()
	require.NoError(t, seedConfigFromFile(s))

	var wg sync.WaitGroup
	const rounds = 6
	// Each round writes its own config objects: appcfg.Save normalizes in
	// place, so two goroutines sharing one Root would race inside the save
	// itself — a test bug, not the seam under test.
	newReordered := func() appcfg.Root {
		return appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://b.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://a.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}}}
	}
	for range rounds {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = s.SelectModel(context.Background(), "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil)
		}()
		go func() {
			defer wg.Done()
			require.NoError(t, appcfg.Save(cfgPath, newReordered()))
			_ = seedConfigFromFile(s)
		}()
	}
	wg.Wait()
	// Whatever interleaving won, the published selection is a coherent
	// configured pair and the runner still serves.
	sel := runpkg.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, "openai", sel.Provider)
	require.Contains(t, []string{"gpt-a", "gpt-b"}, sel.Model)
	require.NotNil(t, s.runner().Agent())
}

// A recovered approval that cannot continue fails its run with one error
// block: publishing the turn error is what draws it, so nothing draws it a
// second time beside it.
func TestFailedRecoveredApprovalDrawsItsErrorOnce(t *testing.T) {
	ctx := context.Background()
	s := newCharacterizationSession(t, nil)
	sessionID := "char-recovered-failure"
	if err := s.sessStore().Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	rn, err := s.runSvc().CreateRun(ctx, sessionID, "continue")
	if err != nil {
		t.Fatal(err)
	}
	act, err := s.actionSvc().CreatePending(ctx, sessionID, "shell", map[string]any{"session_id": sessionID, "command": "ls"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runSvc().SetWaitingAction(ctx, rn.ID, statepkg.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "shell"}); err != nil {
		t.Fatal(err)
	}
	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	s.failRecoveredApproval(sessionID, act.ID, "approval action failed")

	errorsDrawn := 0
	for _, msg := range rec.awaitStable(t) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindError {
			errorsDrawn++
		}
	}
	if errorsDrawn != 1 {
		t.Fatalf("error blocks drawn = %d, want exactly one", errorsDrawn)
	}
}

// panelLSPControlStub is the control plane the /lsp panel tests drive: it
// records the actions and answers a fixed snapshot.
type panelLSPControlStub struct {
	snapshot  event.LSPSnapshot
	enabled   []string
	restarts  []string
	installs  []string
	recResets int
	err       error
}

func (c *panelLSPControlStub) Snapshot() event.LSPSnapshot { return c.snapshot }
func (c *panelLSPControlStub) Subscribe(func(event.LSPSnapshot)) func() {
	return func() {}
}
func (c *panelLSPControlStub) SetEnabled(serverID string, enabled bool) error {
	c.enabled = append(c.enabled, fmt.Sprintf("%v %s", enabled, serverID))
	return c.err
}
func (c *panelLSPControlStub) Restart(serverID string) error {
	c.restarts = append(c.restarts, serverID)
	return c.err
}
func (c *panelLSPControlStub) Install(context.Context, string, func(string)) error {
	c.installs = append(c.installs, "")
	return c.err
}
func (c *panelLSPControlStub) SetRecommendationListener(func(context.Context, event.LSPRecommendation)) {
}
func (c *panelLSPControlStub) DecideRecommendation(string, event.LSPRecommendationChoice) error {
	return nil
}
func (c *panelLSPControlStub) ResetRecommendations() error {
	c.recResets++
	return c.err
}

// Every /lsp panel action goes through the runner's control plane: without
// one the panel is unavailable, with one the reply is the sentence the panel
// shows, verbatim.
func TestPanelLSPSessionMethods(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}}}.session()
	if _, err := s.PanelLSPSnapshot(); err != errPanelUnavailable {
		t.Fatalf("snapshot without control = %v, want errPanelUnavailable", err)
	}
	if _, err := s.PanelSetLSPEnabled("gopls", true); err != errPanelUnavailable {
		t.Fatalf("enable without control = %v", err)
	}
	if _, err := s.PanelRestartLSP("gopls"); err != errPanelUnavailable {
		t.Fatalf("restart without control = %v", err)
	}
	if _, err := s.PanelInstallLSP("gopls"); err != errPanelUnavailable {
		t.Fatalf("install without control = %v", err)
	}
	if _, err := s.PanelResetLSPRecommendations(); err != errPanelUnavailable {
		t.Fatalf("reset without control = %v", err)
	}
	if _, ok := s.SubscribeLSPStatus(); ok {
		t.Fatal("subscribe without control must report false")
	}

	ctl := &panelLSPControlStub{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{{ID: "gopls", Enabled: true, State: event.LSPStateReady, InstallCommand: "go install gopls"}},
	}}
	s = sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()

	snap, err := s.PanelLSPSnapshot()
	require.NoError(t, err)
	require.Equal(t, "/proj", snap.ProjectRoot)

	reply, err := s.PanelSetLSPEnabled("gopls", true)
	require.NoError(t, err)
	require.Equal(t, "Enabled. Diagnostics start with the next edit; the lsp tool appears in new sessions.", reply)
	reply, err = s.PanelSetLSPEnabled("gopls", false)
	require.NoError(t, err)
	require.Equal(t, "Disabled. Its instances in this project have stopped.", reply)
	reply, err = s.PanelRestartLSP("gopls")
	require.NoError(t, err)
	require.Equal(t, "Restarting…", reply)
	reply, err = s.PanelInstallLSP("gopls")
	require.NoError(t, err)
	require.Equal(t, "Installing: go install gopls", reply)
	reply, err = s.PanelResetLSPRecommendations()
	require.NoError(t, err)
	require.Equal(t, "Recommendations are back on.", reply)
	require.Equal(t, []string{"true gopls", "false gopls"}, ctl.enabled)
	require.Equal(t, []string{"gopls"}, ctl.restarts)
	require.Equal(t, 1, ctl.recResets)

	cancel, ok := s.SubscribeLSPStatus()
	require.True(t, ok)
	cancel()
}

// The text fallback of /lsp renders the control plane's snapshot; without a
// control plane it says so.
func TestHandleLSPSlashRendersSnapshot(t *testing.T) {
	home := t.TempDir()
	empty := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}}}.session()
	reply, handled := empty.HandleLSPSlash("s1", "cli")
	require.True(t, handled)
	require.Equal(t, "lsp: unavailable", reply)

	ctl := &panelLSPControlStub{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{{ID: "gopls", Enabled: true, State: event.LSPStateReady, Languages: []string{"Go"}}},
	}}
	s := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	reply, handled = s.HandleLSPSlash("s1", "cli")
	require.True(t, handled)
	require.Contains(t, reply, "Language servers 1 configured, 1 enabled")
	require.Contains(t, reply, "gopls")
}

// lspInstallWatchStub is the control plane the install watch drives: it
// hands the subscriber to the test, which feeds it the snapshots an
// install's lifecycle produces.
type lspInstallWatchStub struct {
	panelLSPControlStub
	subscribed   func(event.LSPSnapshot)
	unsubscribed bool
}

func (c *lspInstallWatchStub) Subscribe(fn func(event.LSPSnapshot)) func() {
	c.subscribed = fn
	return func() { c.unsubscribed = true }
}

// Every answer returns the transcript line the spec spells out, and the
// not-now line says when five dismissals turned recommendations off.
func TestDecideLSPRecommendationTexts(t *testing.T) {
	home := t.TempDir()
	rec := event.LSPRecommendation{
		ID: "lsprec-1", ServerID: "gopls", DisplayName: "gopls",
		Languages: []string{"Go", "Go Workspaces"}, TriggerExtension: ".go",
		Mode: "enable", InstallCommand: "go install golang.org/x/tools/gopls@latest",
	}
	newSession := func(snap event.LSPSnapshot) *ChatSession {
		ctl := &lspInstallWatchStub{}
		ctl.snapshot = snap
		return sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	}

	text, err := newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceEnable)
	require.NoError(t, err)
	require.Equal(t, "gopls enabled for Go, Go Workspaces. Diagnostics start with the next edit.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.Equal(t, "Installing gopls: go install golang.org/x/tools/gopls@latest", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceNotNow)
	require.NoError(t, err)
	require.Equal(t, "Not now. No language server will be suggested again in this session.", text)

	disabled := event.LSPSnapshot{RecommendationsDisabled: true}
	text, err = newSession(disabled).DecideLSPRecommendation(rec, event.LSPChoiceNotNow)
	require.NoError(t, err)
	require.Equal(t, "Language server recommendations are now off (dismissed 5 times in a row). Turn them back on in /lsp.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceNever)
	require.NoError(t, err)
	require.Equal(t, "gopls will not be suggested again. /lsp can still enable it.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceDisableAll)
	require.NoError(t, err)
	require.Equal(t, "Language server recommendations are off. Turn them back on in /lsp.", text)

	// Without a control plane there is no line and no decision.
	bare := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}}}.session()
	_, err = bare.DecideLSPRecommendation(rec, event.LSPChoiceEnable)
	require.ErrorIs(t, err, errPanelUnavailable)
}

// The install answer decides first and subscribes after, so the watch never
// observes a pre-start snapshot, and every line the install prints and its
// outcome reach the UI: progress as the transient line, the result as one
// frame.
func TestDecideLSPRecommendationInstallReportsDone(t *testing.T) {
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	var got []any
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
	})

	rec := event.LSPRecommendation{
		ID: "lsprec-2", ServerID: "gopls", DisplayName: "gopls",
		Languages: []string{"Go"}, TriggerExtension: ".go", Mode: "install",
		InstallCommand: "go install golang.org/x/tools/gopls@latest",
	}
	text, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.Equal(t, "Installing gopls: go install golang.org/x/tools/gopls@latest", text)
	require.NotNil(t, ctl.subscribed, "the install watch never subscribed")

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"downloading"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"downloading", "linking"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, got, LSPInstallProgressMsg{ServerID: "gopls", Line: "downloading"})
	require.Contains(t, got, LSPInstallProgressMsg{ServerID: "gopls", Line: "linking"})
	require.Contains(t, got, LSPInstallDoneMsg{ServerID: "gopls", Text: "gopls installed and enabled for Go. Diagnostics start with the next edit."})
}

// A failed install reports the failure text the snapshot carries.
func TestDecideLSPRecommendationInstallReportsFailure(t *testing.T) {
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	var got []any
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
	})
	rec := event.LSPRecommendation{ID: "lsprec-3", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"fetching"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", InstallError: "exit status 1: no network"}}})
	waitForQueuedNotifications(t, s)
	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, got, LSPInstallDoneMsg{ServerID: "gopls", Err: "exit status 1: no network"})
}

// installWatchEnv wires a session to a stub control that records delivery
// and unsubscription, with the notify collector attached.
func installWatchEnv(t *testing.T) (*ChatSession, *lspInstallWatchStub, *[]any) {
	t.Helper()
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	got := &[]any{}
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		*got = append(*got, m)
	})
	return s, ctl, got
}

// An install that already carries its failure in the first frame the watcher
// sees — it finished between two snapshots, or never truly started — reports
// the failure and unsubscribes without having observed Installing.
func TestInstallWatchFailureWithoutRunningFrame(t *testing.T) {
	s, ctl, got := installWatchEnv(t)
	rec := event.LSPRecommendation{ID: "lsprec-4", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.NotNil(t, ctl.subscribed, "the install watch never subscribed")

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", InstallError: "exit status 1: no network"}}})
	waitForQueuedNotifications(t, s)
	require.Contains(t, *got, LSPInstallDoneMsg{ServerID: "gopls", Err: "exit status 1: no network"})
	require.True(t, ctl.unsubscribed, "the failure terminal must unsubscribe")

	// The watch is over: later frames change nothing.
	*got = nil
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true}}})
	waitForQueuedNotifications(t, s)
	require.Empty(t, *got)
}

// A first frame that is neither running nor failed keeps the watch waiting:
// the install may simply not have started yet.
func TestInstallWatchQuietFirstFrameKeepsWaiting(t *testing.T) {
	s, ctl, got := installWatchEnv(t)
	rec := event.LSPRecommendation{ID: "lsprec-5", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)
	require.Empty(t, *got, "a quiet first frame must not report anything")
	require.False(t, ctl.unsubscribed)

	// The lifecycle that follows still reports normally.
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"linking"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)
	require.Contains(t, *got, LSPInstallProgressMsg{ServerID: "gopls", Line: "linking"})
	require.Contains(t, *got, LSPInstallDoneMsg{ServerID: "gopls", Text: "gopls installed and enabled for Go. Diagnostics start with the next edit."})
}

// TestImageRejectedEventDrawsOneLineAndReplaysTheSame pins the two surfaces of a
// provider image refusal: live, the run event becomes one system line; a second
// observation of the same event (same id) draws nothing, because the store has
// already recorded it; and a resumed session replays exactly that line, since
// live and replay share one sentence builder.
func TestImageRejectedEventDrawsOneLineAndReplaysTheSame(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	const sid = "char-image-rejected"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sid, sid); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)
	// The event row names its run, so the run must exist: one turn's row, the
	// way the surface creates it before a run starts.
	runRecord, err := s.Env.Deps.RunRT.CreateRun(context.Background(), sid, "look at this")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	payload := event.ImageRejectedPayload{
		Code: "image_rejected_by_provider", Provider: "acme", Model: "vision-model", Reason: "unsupported image",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	evt := event.RunEvent{
		ID: "image-rejected:" + runRecord.ID, RunID: runRecord.ID, SessionID: sid,
		Type: event.RunEventImageRejected, Payload: raw, CreatedAt: time.Now().UTC(),
	}
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The same fact observed again — a reconnected surface, a repeated tool-loop
	// refusal — is not a second occurrence.
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatalf("publish again: %v", err)
	}

	var lines []Message
	for _, n := range rec.awaitStable(t) {
		if m, ok := n.(NewMessageMsg); ok && m.Msg.Kind == MsgKindSystem {
			lines = append(lines, m.Msg)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("%d system lines, want exactly one: %+v", len(lines), lines)
	}
	if !strings.Contains(lines[0].Content, "rejected") || !strings.Contains(lines[0].Content, "acme/vision-model") {
		t.Fatalf("line = %q, want it to name what refused", lines[0].Content)
	}
	if !strings.Contains(lines[0].Content, "unsupported image") || !strings.Contains(lines[0].Content, "/model") {
		t.Fatalf("line = %q, want the provider's reason and the way out", lines[0].Content)
	}
	if strings.Contains(lines[0].Content, "[image omitted") {
		t.Fatalf("line = %q: the note that replaced the image belongs to the request, not the UI", lines[0].Content)
	}
	if lines[0].RunID != runRecord.ID {
		t.Fatalf("line run = %q, want the run it belongs to", lines[0].RunID)
	}

	// Replay produces the same message, word for word: one sentence builder.
	replayed, ok := imageRejectedMessage(evt)
	if !ok {
		t.Fatal("the event did not rebuild into a replay message")
	}
	msg, isMsg := replayed.(NewMessageMsg)
	if !isMsg {
		t.Fatalf("replay produced %T, want the same NewMessageMsg the live path drew", replayed)
	}
	if msg.Msg.Kind != lines[0].Kind || msg.Msg.Content != lines[0].Content || msg.Msg.RunID != lines[0].RunID {
		t.Fatalf("replay = %+v\nlive   = %+v", msg.Msg, lines[0])
	}
	// An unrelated event does not become this line: the type is the gate.
	if _, ok := imageRejectedMessage(event.RunEvent{Type: event.RunEventToolCompleted, Payload: raw}); ok {
		t.Fatal("an unrelated event decoded into an image-rejected line")
	}
}

// newConversationRuntimeProject gives the session the one thing a
// conversation's runtime needs: a project of its own under the same agent
// scope the environment's pool resolves projects under.
func newConversationRuntimeProject(t *testing.T, s *ChatSession, name string) statepkg.Project {
	t.Helper()
	s.Env.Deps.AgentName = "main"
	projects := statepkg.NewProjectStore(s.Env.SQL, "main")
	project, err := projects.Create(context.Background(), statepkg.CreateProjectInput{Name: name, Root: s.home()})
	require.NoError(t, err)
	s.ProjectID = project.ID
	return project
}

// TestConversationRunnerFollowsTheBoundProjectRunner pins the read half of
// plans/111: once a conversation is bound to its project's runner — before
// anything is said in it — every session-level runtime read (conversationRunner
// and what the surface looks at, sessionRunner) answers that runner, never the
// environment's own.
func TestConversationRunnerFollowsTheBoundProjectRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	newConversationRuntimeProject(t, s, "convrunner")

	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	bound := s.conversationRunner("sess-x")
	require.NotNil(t, bound)
	require.NotSame(t, s.runner(), bound, "the conversation's runner is its project's, not the environment's own")

	s.SetViewingSession("sess-x")
	require.Same(t, bound, s.sessionRunner())
}

// TestWatchMCPStartupFollowsARunnerChange pins the second half of the watch
// fix: the same session id whose binding changed runners re-arms the MCP watch
// on the new runner. The session-id match alone must not short-circuit it.
func TestWatchMCPStartupFollowsARunnerChange(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	// The pool the first watch builds reads the agent scope at creation time,
	// so the fixture names the agent before anything touches the pool.
	s.Env.Deps.AgentName = "main"

	// Unbound: the watch falls back to the environment's own runner.
	s.WatchMCPStartup("sess-x")
	require.Same(t, s.runner(), s.mcpWatchRunner)

	newConversationRuntimeProject(t, s, "watchchange")
	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	bound := s.conversationRunner("sess-x")
	require.NotSame(t, s.runner(), bound)

	s.WatchMCPStartup("sess-x")
	require.Same(t, bound, s.mcpWatchRunner, "the watch must follow the conversation's runner change")
}

// bindOrderSession records when the switch path binds the conversation's
// runtime and when it arms the MCP watch. Embedding the real session satisfies
// the Session interface; the two overrides only record.
type bindOrderSession struct {
	*ChatSession
	calls []string
}

func (b *bindOrderSession) BindConversationRuntime(ctx context.Context, sessionID string) error {
	b.calls = append(b.calls, "bind:"+sessionID)
	return nil
}

func (b *bindOrderSession) WatchMCPStartup(sessionID string) {
	b.calls = append(b.calls, "watch:"+sessionID)
}

// TestSwitchStreamSessionBindsBeforeWatching pins the order the switch path
// brings a conversation's runtime up: bind first — the runner exists and its
// servers are starting — then point the MCP watch at it. Both exactly once.
func TestSwitchStreamSessionBindsBeforeWatching(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	rec := &bindOrderSession{ChatSession: s}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := &streamState{sessionID: "sess-a", session: rec}
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	require.NoError(t, err)
	require.True(t, switched)

	require.Equal(t, []string{"bind:sess-b", "watch:sess-b"}, rec.calls,
		"the conversation's runtime must be bound before the MCP watch is armed")
}

// TestPanelMCPInventoryReadsTheConversationRunner pins where the /mcp panel's
// inventory comes from: the conversation's runner. The environment's own runner
// hosts none (plans/111), so an inventory read from it would be empty however
// much the project's runner serves.
func TestPanelMCPInventoryReadsTheConversationRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	// A shared entry every project runner inherits; the fixture's base runner
	// was built without it.
	s.Env.Deps.Config().Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{{
		Name: "global-srv", Transport: "stdio", Command: "/usr/bin/true",
	}}

	newConversationRuntimeProject(t, s, "panelinv")
	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	s.SetViewingSession("sess-x")

	require.Empty(t, s.runner().MCPServers, "contrast: the environment's own runner hosts no MCP servers")
	inv, err := s.PanelMCPInventory()
	require.NoError(t, err)
	require.NotNil(t, inv.Entry("global-srv"), "the panel's inventory comes from the conversation's runner")
}

// escalatedShellCall builds the assistant message that asks for one
// escalated shell call — the approval gate every refusal test here lands on.
func escalatedShellCall(callID string) llm.Message {
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		panic(err)
	}
	return llm.AssistantMessage(nil, llm.ToolCall{
		ID: callID, Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
}

// A refusal without words (plan 129) records the refusal on the parked call
// and stops the turn: the transcript keeps the assistant tool_calls row with
// a RejectedStopText result beside it — nothing is stripped — the run ends
// cancelled, and the model is never asked anything else.
func TestCharacterizationRefusalWithoutWordsStopsTheTurn(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	sessionID := "char-reject-stop"
	s.SetToolApprovalSink(&scriptedApprovalSink{
		decisions: []turn.ToolApprovalDecision{{Cancelled: true}},
	})
	toolCallMsg := escalatedShellCall("call-1")
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &toolCallMsg}}}
	restore := runpkg.SetLLMOverrideForTest(llmDouble)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (the refusal ends the turn inside the dispatch)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want exactly 1 cancelled run (the refusal stopped the turn)", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d and no model reply behind them: %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[2].Content != tool.RejectedStopText {
		t.Fatalf("refused call result = %q, want RejectedStopText (RepairDanglingToolResults must keep the assistant row it answers)", got.Messages[2].Content)
	}
}

// A refusal with words refuses that one call and keeps the turn going (plan
// 129): the refusal result carries the user's words, the model answers after
// it, and the run completes.
func TestCharacterizationRefusalWithWordsContinuesTheTurn(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	sessionID := "char-reject-words"
	s.SetToolApprovalSink(&scriptedApprovalSink{
		decisions: []turn.ToolApprovalDecision{{Denied: true, DenyReason: "use echo instead"}},
	})
	final := llm.AssistantMessage([]llm.ContentPart{llm.Text("skipped it as asked")})
	toolCallMsg := escalatedShellCall("call-1")
	llmDouble := &steerInjectingLLM{results: []*llm.Result{
		{Message: &toolCallMsg},
		{Message: &final},
	}}
	restore := runpkg.SetLLMOverrideForTest(llmDouble)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != statepkg.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run (the refusal continues the turn)", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d: %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if want := tool.RejectionText(false, "use echo instead"); got.Messages[2].Content != want {
		t.Fatalf("refused call result = %q, want %q", got.Messages[2].Content, want)
	}
	if got.Messages[3].Content != "skipped it as asked" {
		t.Fatalf("Messages[3].Content = %q, want the model's post-refusal answer", got.Messages[3].Content)
	}
}

// The No row is an input field (plan 129): n opens its editor, and what Enter
// submits depends on whether anything was written — the primary agent's empty
// refusal stops the turn, a written one refuses that call alone, a subagent's
// empty refusal denies its own call and carries on. Esc is the refusal
// without words wherever the editor is open.
func TestApprovalOverlayNoRowRefusalSemantics(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}

	// Empty Enter on the primary agent's No row: refuse without words.
	decision, err := runOverlayWithKeys(t, req, []byte{'n', '\r'})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("empty refusal = %+v err=%v, want cancelled without words", decision, err)
	}
	// Written Enter: refuse that one call with the words attached.
	decision, err = runOverlayWithKeys(t, req, []byte{'n', 'u', 's', 'e', ' ', 'e', 'c', 'h', 'o', '\r'})
	if err != nil || !decision.Denied || decision.Cancelled || decision.DenyReason != "use echo" {
		t.Fatalf("written refusal = %+v err=%v, want denied with the words", decision, err)
	}
	// Esc in the editor: the refusal without words.
	decision, err = runOverlayWithKeys(t, req, []byte{'n', 0x1b})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("esc refusal = %+v err=%v, want cancelled without words", decision, err)
	}

	// A subagent's own gate: the empty refusal denies its call and the
	// subagent carries on; Esc aborts it.
	subReq := req
	subReq.AgentID = "agent-7"
	subReq.SubagentType = "explore"
	decision, err = runOverlayWithKeys(t, subReq, []byte{'n', '\r'})
	if err != nil || !decision.Denied || decision.Cancelled || decision.DenyReason != "" {
		t.Fatalf("subagent empty refusal = %+v err=%v, want a wordless denial", decision, err)
	}
	decision, err = runOverlayWithKeys(t, subReq, []byte{'n', 0x1b})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("subagent esc = %+v err=%v, want cancelled (the subagent stops)", decision, err)
	}
}

// keep planning requires words (plan 129): an empty Enter submits nothing and
// stays in the editor, a written Enter denies with them, and Esc in the editor
// is the refusal without words that stops the turn.
func TestApprovalOverlayKeepPlanningRequiresWords(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "exit_plan_mode", ToolInputJSON: `{}`}

	// Enter on "No, keep planning" opens the editor; an empty Enter keeps it
	// open — done=false, no decision.
	f := newFakeRawSelector(t)
	out := &strings.Builder{}
	overlay := newApprovalOverlay(context.Background(), out, f.rs, withServiceDecisions(req), nil)
	decision, done := overlay.handleKey(parsedKey{kind: rawKeyRune, r: '3'})
	if done || decision.Denied || decision.Cancelled {
		t.Fatalf("keep planning opened with decision=%+v done=%v", decision, done)
	}
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEnter})
	if done || decision.Denied || decision.Cancelled {
		t.Fatalf("empty enter must not submit: decision=%+v done=%v", decision, done)
	}
	if overlay.feedback != feedbackPlanDeny {
		t.Fatalf("feedback kind = %v, want the editor still open", overlay.feedback)
	}
	// Words, then Enter: the denial carries them.
	for _, r := range "write tests first" {
		overlay.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !decision.Denied || decision.DenyReason != "write tests first" {
		t.Fatalf("written enter = %+v done=%v, want denied with the words", decision, done)
	}

	// Esc in the editor stops the turn without words.
	overlay = newApprovalOverlay(context.Background(), out, f.rs, withServiceDecisions(req), nil)
	overlay.handleKey(parsedKey{kind: rawKeyRune, r: '3'})
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEscape})
	if !done || decision.Denied || !decision.Cancelled {
		t.Fatalf("editor esc = %+v done=%v, want cancelled without words", decision, done)
	}
}

// The No row renders as its label alone until selected; selected, it shows
// the invitation its editor opens with (plan 129), and the empty editor shows
// the same placeholder dimmed as its field.
func TestApprovalOverlayNoRowShowsThePlaceholder(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "\n  3. No\n") {
		t.Fatalf("the unselected No row must read as its label alone:\n%s", plain)
	}
	if strings.Contains(plain, approvalRefusalPlaceholder) {
		t.Fatalf("the placeholder belongs to the selected row only:\n%s", plain)
	}

	overlay.cursor = feedbackInputChoiceIndex(overlay.options)
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "No "+approvalRefusalPlaceholder) {
		t.Fatalf("the selected No row must show the invitation:\n%s", plain)
	}

	// The open editor states the same invitation as its empty field.
	overlay.enterFeedbackMode(feedbackRefusal)
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "> "+approvalRefusalPlaceholder) {
		t.Fatalf("the empty editor must show the placeholder:\n%s", plain)
	}
}

// The level the user picked on the picker's second screen travels with the
// decision: the surface names it on the review it dispatches, so the reviewer
// runs at that level rather than at whatever the row configures. The hand-off
// reply carries it the same way.
func TestExitPlanReviewPickerPassesTheEffortItChose(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: rework.", nil },
	}}
	cs, actions := newReviewRunSession(t, executor)
	ctx := context.Background()
	// The action has to name the conversation whose plan file the fixture
	// wrote, and that conversation needs a session row for the action's
	// foreign key.
	if err := statepkg.NewSessionStore(actions.DB, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	act, err := actions.CreatePending(ctx, "session-1", "exit_plan_mode", map[string]any{"session_id": "session-1"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	// No row id: the fixture configures its models as a pre-table list, whose
	// ids are generated, so the pair is what names the row here.
	selection := turn.PlanReviewModelOption{Provider: "anthropic", Model: "claude-sonnet-4"}
	if err := cs.completeSurfacePlanReviewRequest(ctx, act.ID, selection, "xhigh"); err != nil {
		t.Fatalf("completeSurfacePlanReviewRequest: %v", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("subagent calls=%d want 1", len(executor.calls))
	}
	override, ok := runpkg.SubagentModelOverrideFromContext(executor.calls[0].ctx)
	if !ok {
		t.Fatal("the review dispatched no model override")
	}
	if override.Effort != "xhigh" {
		t.Fatalf("override effort=%q, want the level the picker chose", override.Effort)
	}
	if override.Provider != "anthropic" || override.Model != "claude-sonnet-4" {
		t.Fatalf("override model=%s/%s, want the reviewer the picker chose", override.Provider, override.Model)
	}

	// The hand-off reply carries the same level: it is what the executor
	// subagent is dispatched under after the approval.
	handOff := handOffModelOf(&turn.PlanReviewModelOption{ID: "row-3", Provider: "openai", Model: "gpt-4o"}, "medium")
	if handOff == nil || handOff.Effort != "medium" || handOff.ID != "row-3" {
		t.Fatalf("hand-off model=%#v, want the row with the picked level", handOff)
	}
	if bare := handOffModelOf(&turn.PlanReviewModelOption{ID: "row-3", Provider: "openai", Model: "gpt-4o"}, ""); bare.Effort != "" {
		t.Fatalf("hand-off without a level = %q, want the empty one", bare.Effort)
	}
}

// A queued peer note waiting its turn rides the in-process agent-message
// element, and the queue preview shows the letter's own words — never the
// element the model will read. The body stays within the preview's line
// limit, so what is asserted on is the preview, not its ellipsis.
func TestQueuePreviewUnwrapsAgentMessageSteer(t *testing.T) {
	envelope := "<agent-message from=\"subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f\">\nplease review the probe report\n</agent-message>"
	lines := queuePreviewPlainLines(ComposerPendingInputPreview{PendingSteers: []string{envelope}}, 100)
	rendered := strings.Join(lines, "\n")
	if strings.Contains(rendered, "<agent-message") {
		t.Fatalf("queue preview kept the agent-message markup:\n%s", rendered)
	}
	if !strings.Contains(rendered, "please review the probe report") {
		t.Fatalf("queue preview dropped the letter's words:\n%s", rendered)
	}
}

// TestDeleteConfiguredModelRefusesTheDefaultAndRemovesTheRest drives /model's
// Remove capability against a real model table (plan 345): the row an agent
// defaults to and the row a setting pins are both refused with a sentence the
// surface says, the rows survive, the configuration keeps composing either
// way, an unreferenced row is removed, and a second to remove of the same id says
// it is gone.
func TestDeleteConfiguredModelRefusesTheDefaultAndRemovesTheRest(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte("gateway:\n  http_addr: 127.0.0.1:9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state", "forebrain.state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	models := &statepkg.LLMModelStore{DB: db}
	kept, err := models.Create(ctx, statepkg.LLMModel{Provider: "openai", Model: "gpt-main", BaseURL: "https://api.openai.com", APIPath: "/v1/chat/completions"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := models.Create(ctx, statepkg.LLMModel{Provider: "deepseek", Model: "r1", BaseURL: "https://api.deepseek.com", APIPath: "/v1/chat/completions"})
	if err != nil {
		t.Fatal(err)
	}
	process.InstallConfigSectionValidator(cfgPath, db)
	t.Cleanup(func() { statepkg.SetSectionValidator(nil) })
	env := &process.Environment{Root: home, SQL: db}
	env.ConfigPath = cfgPath
	session := &ChatSession{cards: testStepCards, Env: env}

	defaultSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}}}`)
	if err := session.UpdateConfigSection(ctx, "agents", defaultSeed); err != nil {
		t.Fatalf("the seed must be a definition the loader accepts: %v", err)
	}

	// The row main runs on is refused, and stays.
	reply, err := session.DeleteConfiguredModel(ctx, kept.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is the default model of main; choose another default first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, kept.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}

	// A row that is both an agent's default and a pinned setting says both
	// clauses in one sentence — the case the branch audit found Error()
	// dropping the pins from.
	bothSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}},"plan_reviewer":{"model":"` + kept.ID + `"}}`)
	if err := session.UpdateConfigSection(ctx, "agents", bothSeed); err != nil {
		t.Fatalf("the both-case seed must be a configuration the loader accepts: %v", err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, kept.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is the default model of main and is referenced by plan review; point those settings elsewhere first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, kept.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}

	// A row a built-in subagent type pins is refused too: the loader requires
	// that reference to resolve, so removing the row would leave the composed
	// configuration refused.
	pinnedSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}},"subagent_models":{"explore":{"model":"` + other.ID + `"}}}`)
	if err := session.UpdateConfigSection(ctx, "agents", pinnedSeed); err != nil {
		t.Fatalf("the pin must be a row the loader resolves: %v", err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, other.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is still referenced by subagent explore; point those settings elsewhere first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, other.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}
	if _, err := env.ComposedPersistedConfig(ctx); err != nil {
		t.Fatalf("the configuration must still compose: %v", err)
	}
	if err := session.UpdateConfigSection(ctx, "agents", defaultSeed); err != nil {
		t.Fatalf("clear the pin: %v", err)
	}

	// A row nothing references is removed, and the reply names it the way the
	// picker had.
	third, err := models.Create(ctx, statepkg.LLMModel{Provider: "anthropic", Model: "claude-x", BaseURL: "https://api.anthropic.com", APIPath: "/v1/messages"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, third.ID)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if want := "Removed " + llm.FormatProviderModelDisplay(third.Provider, third.Model) + "."; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, third.ID); !errors.Is(err, statepkg.ErrLLMModelNotFound) {
		t.Fatalf("the row after the delete = %v, want ErrLLMModelNotFound", err)
	}

	// The same Remove again reports the row as gone rather than failing.
	reply, err = session.DeleteConfiguredModel(ctx, third.ID)
	if err != nil {
		t.Fatalf("an already-gone row is a reply, not an error: %v", err)
	}
	if want := "This model is no longer configured."; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
}

// A gate the user cancelled is a cancel, not a refusal: the action's own status
// says so, and the reason the cancel wrote ("cancelled") is the engine's
// fallback word, never the user's. Recording it as a denial with that word as
// feedback is what made the card outlive the confirmation line that already
// said the same thing.
func TestCancelledApprovalCardIsACancelWithNoWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	if _, err := actions.Cancel(ctx, actionID, "cancelled"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, actionID)
	select {
	case got := <-toolCards:
		if got.ToolMeta.Status != "canceled" {
			t.Fatalf("cancelled gate card status = %q, want canceled", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("the cancel's fallback word leaked into the card as the user's words: %q", got.ToolMeta.DenyFeedback)
		}
		if got.Content != testStoppedCallBody {
			t.Fatalf("a cancelled card carries the shared stopped sentence, got %q", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the cancelled card")
	}
}

// A cancelled question is the one gate whose card is not wordless: the ask's
// refusal body is what it asked, and it is the card the runtime records for
// the call and the replay draws ("User declined to answer questions" over
// the questions). The question overlay prints no confirmation line, so a
// canceled card with no words — which the reducer drops — left the live
// transcript with nothing but "Worked for" after an Esc, while a resume of
// the same session drew the declined card.
func TestCancelledAskKeepsTheRefusalCardTheRuntimeRecords(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	actions := newTestActions(t, db)
	if err := statepkg.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	form := statepkg.AskForm{Kind: "user_interaction", SessionID: "session-1", Questions: []statepkg.AskQuestion{{
		ID: "q1", Prompt: "Which database?",
		Options: []statepkg.AskOption{{ID: "a", Label: "Postgres"}, {ID: "b", Label: "MySQL"}},
	}}}
	act, err := actions.CreateAsk(ctx, form)
	if err != nil {
		t.Fatalf("CreateAsk: %v", err)
	}
	if _, err := actions.Cancel(ctx, act.ID, "cancelled"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	args, err := json.Marshal(map[string]any{"questions": []map[string]any{{
		"id": "q1", "header": "DB", "prompt": "Which database?",
		"options": []map[string]any{{"id": "a", "label": "Postgres"}, {"id": "b", "label": "MySQL"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{}
	if err := json.Unmarshal(args, &input); err != nil {
		t.Fatal(err)
	}
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "user_interaction",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "user_interaction", Arguments: string(args)},
		})},
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, Runner: &runpkg.Runner{Deps: &runpkg.Deps{Home: home}}}.session()
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, act.ID)
	select {
	case got := <-toolCards:
		// The runtime's own card: DeniedToolStep with no words — the cancel's
		// "cancelled" is the engine's fallback word, never the user's.
		if got.ToolMeta.Status != "denied" {
			t.Fatalf("cancelled ask card status = %q, want the runtime's denied", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("the cancel's fallback word leaked into the card as the user's words: %q", got.ToolMeta.DenyFeedback)
		}
		if want, _ := cardBodyForTest(tool.DeniedToolStep("call-1", "user_interaction", input, "")); got.Content != want || !strings.Contains(got.Content, "Which database?") {
			t.Fatalf("cancelled ask card body = %q, want what it asked: %q", got.Content, want)
		}
		// The reducer draws it, and it says what happened.
		var r Reducer
		frames := r.Reduce(NewMessageMsg{Msg: got}).Frames
		cards := 0
		for _, f := range frames {
			if f.Kind != FrameTool {
				continue
			}
			cards++
			if header := tool.DisplayHeader(tool.DisplayFrame{Title: "user_interaction", Meta: f.ToolMeta, Final: true, Content: f.Content}, ""); header != "User declined to answer questions" {
				t.Fatalf("card header = %q, want the declined ask's", header)
			}
		}
		if cards != 1 {
			t.Fatalf("card count = %d, want the cancelled ask's one card: %#v", cards, frames)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the cancelled ask's card")
	}
}

// When the action cannot be read the verdict is unknown, and the card keeps the
// shape it has always had — a denial with no words — rather than guessing. It
// draws nothing (the gate rule drops a wordless refusal), which loses nothing:
// this card never carried anything but "(no output)", and the confirmation line
// is drawn from its own record, not from this read.
func TestUnreadableApprovalKeepsTheWordlessDenial(t *testing.T) {
	cs, _, _ := newPlanReviewSession(t, &stubReviewer{})
	p := &chatApprovalResume{
		ActionID: "no-such-action", RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, "no-such-action")
	select {
	case got := <-toolCards:
		if got.ToolMeta.Status != "denied" {
			t.Fatalf("unreadable action card status = %q, want denied", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("an unreadable action must not invent the user's words: %q", got.ToolMeta.DenyFeedback)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the card")
	}
}

// A subagent's ending settles what it left pending, and a settled card with
// nothing to say is removed rather than left on screen as "Canceled / (no
// output)". A card that names its call is settled in place: it is the record of
// what that agent was doing when it stopped.
func TestFinalizeAgentPendingToolsDropsTheCardThatSaysNothing(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "agent-empty"
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "user_interaction", StepID: "ask-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "user_interaction", Status: "running", AgentID: agentID},
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "shell-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "running", AgentID: agentID, Input: map[string]any{"command": "sleep 30"}},
	})

	r.FinalizeAgentPendingTools(agentID)

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 {
		t.Fatalf("the agent's view must keep only the card that names its call: %#v", vm)
	}
	if got := vm.blocks[0].frame.ToolMeta.Status; got != "canceled" {
		t.Fatalf("the named card status = %q, want canceled", got)
	}
	if !strings.Contains(ToolDisplayHeader(vm.blocks[0].frame, vm.blocks[0].frame.Summary), "sleep 30") {
		t.Fatalf("the card must still name its call: %#v", vm.blocks[0].frame)
	}
}

// Settling another agent's view removes a block there; it must not drop the
// hover row or the selection the reader has in the view they are looking at.
func TestSettlingAnotherAgentsViewKeepsTheActiveViewsPointerState(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "agent-behind"
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "user_interaction", StepID: "ask-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "user_interaction", Status: "running", AgentID: agentID},
	})
	r.activeView = ""
	r.vpHoverRow = 7
	r.selectStartRow, r.selectEndRow = 3, 5
	r.selectStartCol, r.selectEndCol = 1, 2

	r.FinalizeAgentPendingTools(agentID)

	if vm := r.perAgentVM[agentID]; vm == nil || len(vm.blocks) != 0 {
		t.Fatalf("the settled empty card must be gone: %#v", vm)
	}
	if r.vpHoverRow != 7 || r.selectStartRow != 3 || r.selectEndRow != 5 {
		t.Fatalf("a removal in another view cleared the reader's own pointer state: hover=%d sel=%d-%d",
			r.vpHoverRow, r.selectStartRow, r.selectEndRow)
	}
}

// newProjectTypeSession opens a session whose launch project is a fresh plain
// directory (office, by the launch default) and returns it with its project
// store, so a test can drive /project's two reads and its one write.
func newProjectTypeSession(t *testing.T) (*ChatSession, *statepkg.ProjectStore, context.Context) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), t.TempDir())
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	t.Cleanup(func() { s.Close() })
	return s, statepkg.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName), ctx
}

// TestProjectTypeStateTellsABornConversationFromOneThatHasNotStarted pins the
// two facts /project's sentences depend on: a conversation with no row has
// frozen nothing, and one with a row carries the type it was born with.
func TestProjectTypeStateTellsABornConversationFromOneThatHasNotStarted(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)

	st, err := s.ProjectTypeState(ctx, "not-started")
	require.NoError(t, err)
	require.Equal(t, s.ProjectID, st.ProjectID)
	require.Equal(t, statepkg.ProjectTypeOffice, st.ProjectType)
	require.False(t, st.Born, "a conversation with no row has not started")
	require.Empty(t, st.SessionType, "it has frozen nothing")

	// A row exists: born, with the project's type at that moment.
	require.NoError(t, s.sessStore().Ensure(ctx, "born-office", "born-office"))
	require.NoError(t, sessions.BindSession(ctx, "born-office", s.ProjectID))
	born, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.True(t, born.Born)
	require.Equal(t, statepkg.ProjectTypeOffice, born.SessionType)

	// The project's type moves; the born conversation keeps its own.
	coding := statepkg.ProjectTypeCoding
	_, err = sessions.Update(ctx, s.ProjectID, statepkg.UpdateProjectInput{ProjectType: &coding})
	require.NoError(t, err)
	moved, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.Equal(t, statepkg.ProjectTypeCoding, moved.ProjectType)
	require.Equal(t, statepkg.ProjectTypeOffice, moved.SessionType)

	// A session with no project at all reads as one.
	s.ProjectID = ""
	none, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.Empty(t, none.ProjectID)
}

// TestSetProjectTypeKeepsABornConversationOnItsBirthType pins the freeze: the
// project's row moves, the conversation's runtime does not, and the reply says
// which conversation does get the new type.
func TestSetProjectTypeKeepsABornConversationOnItsBirthType(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	require.NoError(t, s.sessStore().Ensure(ctx, "born-office", "born-office"))
	require.NoError(t, sessions.BindSession(ctx, "born-office", s.ProjectID))
	// The surface binds the conversation it opens, which is what the pool
	// answers from; a born conversation resolves by its own frozen type.
	require.NoError(t, s.BindConversationRuntime(ctx, "born-office"))
	bound, ok := s.Env.BoundRunnerForSession(ctx, "born-office")
	require.True(t, ok)
	require.NotNil(t, bound)
	require.Equal(t, statepkg.ProjectTypeOffice, bound.ProjectType())

	reply, err := s.SetProjectType(ctx, "born-office", statepkg.ProjectTypeCoding)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Coding. This conversation keeps Office work; /new starts a Coding conversation.", reply)

	project, err := sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, statepkg.ProjectTypeCoding, project.ProjectType)
	kept, ok := s.Env.BoundRunnerForSession(ctx, "born-office")
	require.True(t, ok)
	require.Same(t, bound, kept, "a born conversation keeps the runner it froze with")
	require.Equal(t, statepkg.ProjectTypeOffice, kept.ProjectType())
}

// TestSetProjectTypeRebindsAConversationThatHasNotStarted pins the other half:
// a conversation with no row follows the project, so its runner is re-bound to
// the new type — the row its first turn writes freezes that type.
func TestSetProjectTypeRebindsAConversationThatHasNotStarted(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	const sid = "not-started"
	require.NoError(t, s.BindConversationRuntime(ctx, sid))
	before, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.Equal(t, statepkg.ProjectTypeOffice, before.ProjectType())

	reply, err := s.SetProjectType(ctx, sid, statepkg.ProjectTypeCoding)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Coding. This conversation takes the new type when it starts.", reply)

	after, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.NotSame(t, before, after, "an unstarted conversation is re-bound")
	require.Equal(t, statepkg.ProjectTypeCoding, after.ProjectType())

	// The conversation is still unborn: nothing was frozen by the change.
	st, err := s.ProjectTypeState(ctx, sid)
	require.NoError(t, err)
	require.False(t, st.Born)
	require.Equal(t, statepkg.ProjectTypeCoding, st.ProjectType)
	_ = sessions
}

// TestSetProjectTypeToBatchSeedsTheSwitchAndWritesNoTrustRecord pins the batch
// half of the write: the sandbox switch is seeded from the install default, and
// no trust record is written — a batch project needs none (owner 2026-11-25).
func TestSetProjectTypeToBatchSeedsTheSwitchAndWritesNoTrustRecord(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	reply, err := s.SetProjectType(ctx, "not-started", statepkg.ProjectTypeBatch)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Batch runs. Batch projects take tasks created on the web; the terminal only views them.", reply)

	project, err := sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, statepkg.ProjectTypeBatch, project.ProjectType)
	require.True(t, project.BatchSandbox, "a project that becomes batch takes the install default")
	trusted, err := safety.IsTrusted(s.home(), safety.Project{Root: project.Root})
	require.NoError(t, err)
	require.False(t, trusted, "the change writes no trust record")

	// And back out: the switch and the row's task settings stay, the type moves.
	out, err := s.SetProjectType(ctx, "not-started", statepkg.ProjectTypeCoding)
	require.NoError(t, err)
	require.Contains(t, out, "This conversation takes the new type when it starts.")
	project, err = sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, statepkg.ProjectTypeCoding, project.ProjectType)
	require.True(t, project.BatchSandbox, "the switch stays with the project")
}

// TestSetProjectTypeFailureChangesNothing pins the failure path: the store error
// reaches the caller with no reply to render, and the row is untouched.
func TestSetProjectTypeFailureChangesNothing(t *testing.T) {
	s, _, ctx := newProjectTypeSession(t)
	s.ProjectID = "prj-missing"
	reply, err := s.SetProjectType(ctx, "not-started", statepkg.ProjectTypeCoding)
	require.Error(t, err)
	require.Contains(t, err.Error(), "project type was not changed")
	require.Empty(t, reply, "a failed write answers no reply frame")
}

// TestPlanSeamsResolveTheSameProjectRoot pins §3.6's one answer for the TUI: the
// directory the model is told to write plan files into and the directory
// approval, review and status read back come from the runner the CONVERSATION
// runs on, never from the surface's own runner. The two really can differ — a
// conversation bound to a project other than the one the surface opened with —
// and when they do, navigating by the surface's runner plans into one plans/
// directory while the approval card reads another, which is exactly how a card
// ends up saying "No plan found." while the plan sits on disk.
func TestPlanSeamsResolveTheSameProjectRoot(t *testing.T) {
	s, _, ctx := newProjectTypeSession(t)
	const sid = "plan-root"
	require.NoError(t, s.BindConversationRuntime(ctx, sid))
	bound, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.NotNil(t, bound)
	boundRoot := strings.TrimSpace(bound.ProjectRoot)
	require.NotEmpty(t, boundRoot, "the fixture must bind a project runner for this test to mean anything")

	// Make the surface's own runner a different project, so "the conversation's
	// project" and "the environment's project" cannot both be right.
	require.NotNil(t, s.Env.Runner)
	surfaceRoot := filepath.Join(t.TempDir(), "surface-project")
	require.NoError(t, os.MkdirAll(surfaceRoot, 0o755))
	s.Env.Runner.ProjectRoot = surfaceRoot
	require.NotEqual(t, runnerProjectRoot(s.Env.Runner), boundRoot, "the two sources must differ for this test to discriminate")

	// The seam the plan-directory wiring is handed: the conversation's project.
	require.Equal(t, boundRoot, s.planProjectRoot(sid))
	require.NotEqual(t, runnerProjectRoot(s.Env.Runner), s.planProjectRoot(sid))

	// The seam approval reads: the same value, through the shared gate.
	gate := s.approvalGate()
	require.NotNil(t, gate)
	require.Equal(t, boundRoot, gate.ProjectRoot(ctx, sid), "approval must resolve the project the write wiring plans into")

	// And the plan a turn writes there is the plan approval resolves.
	planDir := statepkg.PlanDir(boundRoot, s.stateRoot())
	planPath := filepath.Join(planDir, "001-plan.md")
	require.NoError(t, os.MkdirAll(planDir, 0o755))
	require.NoError(t, os.WriteFile(planPath, []byte("# 001 Plan\n"), 0o600))
	require.NoError(t, statepkg.RecordPlanOwnership(s.stateRoot(), sid, planPath))
	require.Equal(t, planDir, statepkg.PlanDir(gate.ProjectRoot(ctx, sid), s.stateRoot()))
	require.Equal(t, planPath, statepkg.PlanSetForSession(gate.ProjectRoot(ctx, sid), s.stateRoot(), sid).EntryPath())
	// The surface's own project holds no plan: that is the wrong directory, and
	// the one a caller navigating by s.runner() would have used.
	require.NotEqual(t, statepkg.PlanDir(surfaceRoot, s.stateRoot()), statepkg.PlanDir(gate.ProjectRoot(ctx, sid), s.stateRoot()))
}

// TestDeliveredPeerCardKeepsLetterNewlines pins the live letter card (plan
// 397): the queue keeps a peer letter's newlines, so the card draws the report
// as written instead of one flattened paragraph. The delivery drain needs no
// hand repair of the text — the queue hands it over whole.
func TestDeliveredPeerCardKeepsLetterNewlines(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "first line\n\nsecond line"})
	queue.SteerFromAgent(runpkg.Input{
		Text:   envelope,
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: statepkg.MessageOriginPeer,
	})
	if drained := queue.Runtime().DrainSteers(); len(drained) != 1 {
		t.Fatalf("expected the steer delivered, got %#v", drained)
	}
	_, letters := st.takeDeliveredSteersForDisplay()
	if len(letters) != 1 {
		t.Fatalf("expected the one letter back, got %#v", letters)
	}
	if !strings.Contains(letters[0].Text, "\n\nsecond line") {
		t.Fatalf("the queue flattened the letter: %q", letters[0].Text)
	}

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredInputCards(renderer, letters)
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("expected one card, got %d", len(renderer.vm.blocks))
	}
	content := renderer.vm.blocks[0].frame.Content
	if !strings.Contains(content, "\n") || !strings.Contains(content, "second line") {
		t.Fatalf("the letter card flattened its body: %q", content)
	}
}

// TestParkedQueuedPeerTurnKeepsNewlines pins the queued peer letter (plan 397):
// with no runtime to take it, the letter falls into the refused lane and the
// next boundary parks it as the turn to run. The parked prompt carries the
// report as written, so the model and the card both get whole Markdown again.
func TestParkedQueuedPeerTurnKeepsNewlines(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	// No runtime attached: the message is refused and waits for the boundary.
	queue.Detach()
	const letter = "<agent-message from=\"x\">line one\n\nline two\n</agent-message>"
	if queue.SteerFromAgent(runpkg.Input{
		Text:   letter,
		Parts:  []llm.ContentPart{llm.Text(letter)},
		Origin: statepkg.MessageOriginPeer,
	}) {
		t.Fatal("a queue with no runtime must not take the steer")
	}
	send, _ := queue.Next(runpkg.BoundaryCompleted)
	if len(send) != 1 {
		t.Fatalf("expected the refused letter released at the boundary, got %#v", send)
	}
	st.parkQueuedPeerTurns(send)
	prompt, ok := st.takePeerDue()
	if !ok {
		t.Fatal("the released letter was not parked as a peer turn")
	}
	if !strings.Contains(prompt.Text, "\n\nline two") {
		t.Fatalf("the parked peer turn lost the letter's newlines: %q", prompt.Text)
	}
}

// FlushUINotifications returns only once the session's dispatcher worker has
// handed the surface callback every notification enqueued so far — including
// one the worker is inside the callback for when the flush is called. A
// producer that reports completion after the flush therefore guarantees its
// reader that nothing it notified is still in flight.
func TestFlushUINotificationsWaitsForTheDispatcher(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	t.Cleanup(func() { _ = s.Close() })

	var mu sync.Mutex
	var delivered []string
	entered := make(chan struct{})
	release := make(chan struct{})
	s.PrependUINotify(func(m any) {
		if text, ok := m.(string); ok {
			mu.Lock()
			delivered = append(delivered, text)
			mu.Unlock()
		}
		if m == "slow" {
			close(entered)
			<-release
		}
	})

	s.notifyUI("slow")
	<-entered
	s.notifyUI("after")

	flushed := make(chan struct{})
	go func() {
		s.FlushUINotifications(context.Background())
		close(flushed)
	}()
	// The worker is parked inside the callback for "slow", so the flush must
	// not return yet — "after" is still queued behind it.
	select {
	case <-flushed:
		t.Fatal("FlushUINotifications returned while a notification was still being delivered")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-flushed:
	case <-time.After(5 * time.Second):
		t.Fatal("FlushUINotifications did not return after the worker went idle")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 2 || delivered[0] != "slow" || delivered[1] != "after" {
		t.Fatalf("delivered = %q, want [slow after]", delivered)
	}
}

// A flush whose context ends first returns rather than waiting on a worker
// that is stuck in a surface callback for good.
func TestFlushUINotificationsReturnsWhenContextEnds(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	t.Cleanup(func() { _ = s.Close() })

	entered := make(chan struct{})
	s.PrependUINotify(func(m any) {
		if m == "stuck" {
			close(entered)
			<-time.After(time.Hour)
		}
	})
	s.notifyUI("stuck")
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-time.After(20 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	s.FlushUINotifications(ctx)
	if time.Since(started) > 2*time.Second {
		t.Fatalf("flush ignored its context: took %s", time.Since(started))
	}
}

// TestTuiRunActiveForIsScopedToOneConversation pins the guard that decides
// whether a slash command runs mid-turn: it reads the conversation it was
// asked in, not whichever run the controller's map happened to yield.
func TestTuiRunActiveForIsScopedToOneConversation(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-s1", "s1", func() {}) || !ctl.Track("run-s2", "s2", func() {}) {
		t.Fatal("track")
	}
	if !cs.tuiRunActiveFor("s1") || !cs.tuiRunActiveFor("s2") {
		t.Fatal("both conversations are mid-turn")
	}
	if !ctl.Finish("run-s1") {
		t.Fatal("finish")
	}
	if cs.tuiRunActiveFor("s1") {
		t.Fatal("an idle conversation was reported busy by another one's run")
	}
	if !cs.tuiRunActiveFor("s2") {
		t.Fatal("the running conversation was reported idle")
	}
	// A run parked on its approval gate is Waiting, and a parked run is not a
	// busy conversation here: what it needs is the gate, not a guard.
	if !ctl.Track("run-s3", "s3", func() {}) || !ctl.WaitApproval("run-s3") {
		t.Fatal("track/wait")
	}
	if cs.tuiRunActiveFor("s3") {
		t.Fatal("a run parked on its approval gate counted as running")
	}
	// A user shell makes its own conversation busy and no other one.
	cs.beginUserShellExecution("s4", func() {}, false)
	if !cs.tuiRunActiveFor("s4") {
		t.Fatal("the conversation running a user shell reported idle")
	}
	if cs.tuiRunActiveFor("s5") {
		t.Fatal("another conversation's user shell made this one busy")
	}
	// A surface that never recorded a conversation runs one, so the wider
	// meaning still applies to it.
	if !cs.tuiRunActiveFor("") {
		t.Fatal("with a run live, an unnamed conversation reported nothing running")
	}
}

// TestCancelSessionRunStopsOnlyThatConversation pins the per-conversation
// stop: the named conversation's run is cancelled, and nothing else is.
func TestCancelSessionRunStopsOnlyThatConversation(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	here, other := 0, 0
	if !ctl.Track("run-here", "s1", func() { here++ }) || !ctl.Track("run-other", "s2", func() { other++ }) {
		t.Fatal("track")
	}
	if !cs.CancelSessionRun("s1") {
		t.Fatal("the named conversation reported nothing stopped")
	}
	if here != 1 || other != 0 {
		t.Fatalf("cancel calls = here %d, other %d; want the named conversation only", here, other)
	}
	if _, phase, ok := ctl.Find("s2"); !ok || phase != runpkg.Running {
		t.Fatalf("the other conversation = %q/%v, want it still running", phase, ok)
	}
	if cs.CancelSessionRun("s1") {
		t.Fatal("a run already winding down reported new work")
	}
	if cs.CancelSessionRun("   ") {
		t.Fatal("a cancel naming no conversation stopped something")
	}
	if _, phase, ok := ctl.Find("s2"); !ok || phase != runpkg.Running {
		t.Fatalf("an unnamed cancel reached the other conversation (%q/%v)", phase, ok)
	}
}

// TestCancelActiveRunLeavesOtherConversationsAlone pins the three faces a user
// interrupt reaches: it stops the conversation on screen — its run, its own
// user shell, and a plan review answering its approval gate — and nothing
// belonging to a conversation running in the background.
func TestCancelActiveRunLeavesOtherConversationsAlone(t *testing.T) {
	cs := sessionEnv{}.session()
	cs.SetViewingSession("s1")
	ctl := cs.tuiController()
	runHere, runOther, shellHere, shellOther, reviewOther := 0, 0, 0, 0, 0
	if !ctl.Track("run-here", "s1", func() { runHere++ }) || !ctl.Track("run-other", "other", func() { runOther++ }) {
		t.Fatal("track")
	}
	cs.beginUserShellExecution("s1", func() { shellHere++ }, false)
	cs.beginUserShellExecution("other", func() { shellOther++ }, false)
	// The in-flight review answers the background conversation's gate.
	cs.setPendingApproval(&chatApprovalResume{ActionID: "a-1", SessionID: "other"})
	reviewOtherCancel := cs.trackPlanReviewCancel("other", "a-1", func() { reviewOther++ })
	if !cs.CancelActiveRun() {
		t.Fatal("the conversation on screen had work to stop")
	}
	if runHere != 1 || shellHere != 1 {
		t.Fatalf("this conversation: run %d, shell %d; want 1 and 1", runHere, shellHere)
	}
	if runOther != 0 || shellOther != 0 || reviewOther != 0 {
		t.Fatalf("background conversation: run %d, shell %d, review %d; want none", runOther, shellOther, reviewOther)
	}
	if _, phase, ok := ctl.Find("other"); !ok || phase != runpkg.Running {
		t.Fatalf("the background run = %q/%v, want it still running", phase, ok)
	}

	// The same interrupt does reach a review of its own conversation.
	cs.forgetPlanReviewCancel("other", reviewOtherCancel)
	cs.setPendingApproval(&chatApprovalResume{ActionID: "a-2", SessionID: "s1"})
	reviewHere := 0
	reviewHereCancel := cs.trackPlanReviewCancel("s1", "a-2", func() { reviewHere++ })
	if !cs.CancelActiveRun() || reviewHere != 1 {
		t.Fatalf("a review of this conversation: cancel=%v calls=%d", reviewHere == 1, reviewHere)
	}
	cs.forgetPlanReviewCancel("s1", reviewHereCancel)
}

// A background conversation that was stopped leaves the list at once. The
// cancel asks the run's own executor to unwind, and the run stays in the
// controller's table until that executor finishes it, so a list built from
// the table alone would keep naming a conversation the user just stopped
// (owner 2026-12-12).
func TestBackgroundConversationsDropsAStoppedConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	stopped := make(chan struct{})
	if !ctl.Track("run-a", "conv-a", func() { close(stopped) }) {
		t.Fatal("track the background run")
	}
	if got := cs.BackgroundConversations("conv-cur"); len(got) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", got)
	}
	if !cs.CancelSessionRun("conv-a") {
		t.Fatal("the stop reported nothing stopped")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the run was not cancelled")
	}
	// The run is still in the controller's table — its own executor is what
	// releases it — but it is no longer work this process is doing.
	if _, ok := ctl.Get("run-a"); !ok {
		t.Fatal("the controller released the run itself")
	}
	if got := cs.BackgroundConversations("conv-cur"); len(got) != 0 {
		t.Fatalf("the background list = %+v, want the stopped conversation gone", got)
	}
}

// A background conversation parked on an approval gate is stopped for real:
// the durable wait is cleared, the run is cancelled and the controller entry
// is gone. The parked run has no executor of its own — the turn that raised
// the gate returned at it — so a cancel that only flipped the entry to
// Finishing would leave the conversation listed as busy forever, and its next
// turn would park on the wait row that was never cleared.
func TestCancelSessionRunFinalizesAParkedBackgroundConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	runs := &statepkg.RunStore{DB: db}
	parked, err := runs.CreateRun(ctx, "conv-a", "do it")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	// The wait row references the action row it waits on.
	act, err := (&statepkg.ActionService{DB: db}).CreatePending(ctx, "conv-a", "tool_approval", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parked.ID, statepkg.Wait{RunID: parked.ID, ActionID: act.ID}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	if !ctl.Track(parked.ID, "conv-a", func() {}) {
		t.Fatal("track the parked run")
	}
	if !ctl.WaitApproval(parked.ID) {
		t.Fatal("park the run on its approval gate")
	}

	if !cs.CancelSessionRun("conv-a") {
		t.Fatal("the stop reported nothing stopped")
	}
	if _, ok := ctl.Get(parked.ID); ok {
		t.Fatalf("the controller still holds the parked run %s", parked.ID)
	}
	wait, err := runs.GetWaitForRun(ctx, parked.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if wait != nil {
		t.Fatalf("the durable wait survived the stop: %+v", wait)
	}
	got, err := runs.GetRun(ctx, parked.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if got.Status != statepkg.RunStatusCancelled {
		t.Fatalf("run status = %q, want %q", got.Status, statepkg.RunStatusCancelled)
	}
}

// The conversation on screen still cancels its gate through the approval
// card's own path: the in-memory record is cleared and the run is retired.
// The parked path above is for the conversations the surface is not showing.
func TestCancelActiveRunAbortsTheGateOnScreen(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	if err := sessions.Ensure(ctx, "conv-a", "conv-a"); err != nil {
		t.Fatalf("Ensure error: %v", err)
	}
	runs := &statepkg.RunStore{DB: db}
	parked, err := runs.CreateRun(ctx, "conv-a", "do it")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-a")
	ctl := cs.tuiController()
	if !ctl.Track(parked.ID, "conv-a", func() {}) {
		t.Fatal("track the parked run")
	}
	if !ctl.WaitApproval(parked.ID) {
		t.Fatal("park the run on its approval gate")
	}
	cs.setPendingApproval(&chatApprovalResume{ActionID: "act-1", RunID: parked.ID, SessionID: "conv-a"})

	if !cs.CancelActiveRun() {
		t.Fatal("the stop reported nothing stopped")
	}
	if p := cs.pendingApprovalFor("conv-a"); p != nil {
		t.Fatalf("the gate's record survived the stop: %+v", p)
	}
	if _, ok := ctl.Get(parked.ID); ok {
		t.Fatalf("the controller still holds the stopped run %s", parked.ID)
	}
}

// A run parked on an approval gate is Waiting, not Running — and the
// conversation is still busy: the commands that write its own history must
// wait for the answer. The session-switching commands are not among them:
// the user may leave while the gate is open, and the run keeps going as a
// background conversation (plan 469).
func TestAWaitingRunKeepsTheHistoryCommandsRefused(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	if err := sessions.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatalf("Ensure error: %v", err)
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-1", "s1", func() {}) {
		t.Fatal("track the run")
	}
	if !ctl.WaitApproval("run-1") {
		t.Fatal("park the run on its approval gate")
	}

	slashCtx, err := cs.slashContext(ctx, "s1", "tui")
	if err != nil {
		t.Fatalf("slashContext: %v", err)
	}
	if !slashCtx.DuringRun {
		t.Fatal("a run waiting on an approval must count as busy")
	}
	if cs.tuiRunActiveFor("s1") {
		t.Fatal("a waiting run is not a running one: tuiRunActiveFor keeps its own meaning")
	}

	outcome, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/compact")
	if !ok {
		t.Fatal("/compact must be answered")
	}
	if outcome.Reply != "/compact is unavailable while a task is running." {
		t.Fatalf("/compact answered %q want the engine's refusal", outcome.Reply)
	}

	switched, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/new")
	if !ok {
		t.Fatal("/new must be answered")
	}
	if strings.Contains(switched.Reply, "is unavailable while a task is running") {
		t.Fatalf("/new answered %q want it to stay available while a task is running", switched.Reply)
	}
	if !switched.SessionChanged {
		t.Fatalf("/new did not start a conversation: %+v", switched)
	}
}

// The background list is what makes a conversation the user left behind
// visible and stoppable: every conversation this process is still working on
// except the one on screen, in conversation-id order, with the phase the run
// is in and the subagents it dispatched (plan 469).
func TestBackgroundConversationsListsTheConversationsLeftBehind(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	ctl.Track("run-b", "conv-b", func() {})
	ctl.Track("run-a", "conv-a", func() {})
	ctl.Track("run-cur", "conv-cur", func() {})
	// A subagent the background conversation dispatched.
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() {})
	// A run parked on an approval gate is still working.
	if !ctl.WaitApproval("run-a") {
		t.Fatal("park the run on its approval gate")
	}
	// A subagent of the background conversation, live in the registry.
	agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		SessionID: "conv-b",
		TaskID:    "task-1",
		RunID:     "sub-run-1",
		Title:     "Do the thing",
	}, func() {})

	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 2 {
		t.Fatalf("background conversations=%d want the two the user left: %+v", len(background), background)
	}
	if background[0].SessionID != "conv-a" || background[1].SessionID != "conv-b" {
		t.Fatalf("background order=%+v want conversation id ascending", background)
	}
	if background[0].Phase != "waiting" {
		t.Fatalf("a run parked on an approval gate reads %q want waiting", background[0].Phase)
	}
	if background[1].Phase != "running" {
		t.Fatalf("a running conversation reads %q want running", background[1].Phase)
	}
	if background[1].Title != "conv-b" {
		t.Fatalf("background title=%q want the conversation's own", background[1].Title)
	}
	if len(background[1].Subagents) != 1 {
		t.Fatalf("background subagents=%+v want the dispatched one", background[1].Subagents)
	}
	sub := background[1].Subagents[0]
	if sub.TaskID == "" || sub.RunID != "sub-run-1" {
		t.Fatalf("background subagent=%+v want the ids stopping it needs", sub)
	}
	// The conversation on screen is not a background conversation.
	for _, bg := range background {
		if bg.SessionID == "conv-cur" {
			t.Fatalf("the conversation on screen is listed as background: %+v", bg)
		}
	}
}

// A background conversation wears this process's own age: the age of the
// registration that speaks for it, which is the same number the peer roster
// shows for this process's agents (owner 2026-12-12).
func TestBackgroundConversationsWearThisProcessesOwnAge(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	stopped := make(chan struct{})
	if !ctl.Track("run-a", "conv-a", func() { close(stopped) }) {
		t.Fatal("track the background run")
	}
	t.Cleanup(func() { _ = cs.CancelSessionRun("conv-a") })

	// With no registration this process has no age to show, and says nothing.
	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", background)
	}
	if background[0].ActiveAgo != "" {
		t.Fatalf("an unregistered process wears an age: %q", background[0].ActiveAgo)
	}

	// Registered, the row carries this process's own age — the one the peer
	// roster shows for this process's agents.
	// The peer service registers only where its directories are set, so the
	// test gives it its own.
	base := t.TempDir()
	t.Setenv("FOREBRAIN_PEERS_DIR", filepath.Join(base, "peers"))
	t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", filepath.Join(base, "sockets"))
	stop := cs.Env.StartPeers(ctx, process.PeerSurface{Kind: "tui"})
	t.Cleanup(stop)
	want := cs.Env.SelfActiveAgo()
	if want == "" {
		t.Fatal("a registered process has no age of its own")
	}
	background = cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", background)
	}
	if background[0].ActiveAgo != want {
		t.Fatalf("the background row wears %q, want this process's own age %q",
			background[0].ActiveAgo, want)
	}
}

// A conversation whose own turn has ended while the subagents it dispatched
// still run is still work this process is doing: it stays in the background
// list, with the phase its children are in and no run of its own to cancel.
func TestBackgroundConversationsListsADetachedConversationsSubagents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	// conv-b has no run of its own left: only the subagent it dispatched runs.
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() {})
	// A subagent of that conversation, live in the registry.
	agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		SessionID: "conv-b",
		TaskID:    "task-1",
		RunID:     "sub-run-1",
		Title:     "Do the thing",
	}, func() {})

	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("background conversations=%d want the detached one: %+v", len(background), background)
	}
	bg := background[0]
	if bg.SessionID != "conv-b" {
		t.Fatalf("background session=%q want conv-b", bg.SessionID)
	}
	if bg.Phase != "running" {
		t.Fatalf("the detached conversation reads %q want running", bg.Phase)
	}
	if bg.RunID != "" {
		t.Fatalf("the detached conversation carries run %q want none: its own turn is over", bg.RunID)
	}
	if len(bg.Subagents) != 1 {
		t.Fatalf("background subagents=%+v want the dispatched one", bg.Subagents)
	}
	if bg.Subagents[0].TaskID != "task-1" || bg.Subagents[0].RunID != "sub-run-1" {
		t.Fatalf("background subagent=%+v want the ids stopping it needs", bg.Subagents[0])
	}
	// A second child parked on its gate does not change the phase: running wins.
	ctl.TrackChild("run-sub-2", "worker-2", "conv-b", func() {})
	if !ctl.WaitApproval("run-sub-2") {
		t.Fatal("park the second child on its approval gate")
	}
	background = cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("background conversations=%d want the detached one: %+v", len(background), background)
	}
	if background[0].Phase != "running" {
		t.Fatalf("the detached conversation reads %q want running", background[0].Phase)
	}
	// The conversation on screen is not a background conversation.
	for _, row := range cs.BackgroundConversations("conv-b") {
		if row.SessionID == "conv-b" {
			t.Fatalf("the conversation on screen is listed as background: %+v", row)
		}
	}
}

// Stopping a conversation whose own turn has ended stops the subagents it
// dispatched: they are the work left behind, and no own run is left to cancel.
func TestCancelSessionRunStopsADetachedConversationsSubagents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	cancelled := make(chan struct{})
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() { close(cancelled) })

	if !cs.CancelSessionRun("conv-b") {
		t.Fatal("the stop reported nothing stopped")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the subagent is still running")
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID != "run-sub" {
			continue
		}
		// The cancel only flips the phase: the subagent's own executor is
		// what finishes it.
		if live.Phase != runpkg.Finishing {
			t.Fatalf("the child run is %q want finishing", live.Phase)
		}
		return
	}
	t.Fatal("the child run is gone from the controller")
}

// A child run parked on its approval gate has no executor: cancelling the
// controller entry alone would leave it finishing forever. The parked path
// settles it for real, durably.
func TestCancelSessionRunFinalizesAParkedChildRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := statepkg.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	runs := &statepkg.RunStore{DB: db}
	parent, err := runs.CreateRun(ctx, "conv-b", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	child, err := runs.CreateSubagentRun(ctx, parent.ID, "conv-b", "child")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	ctl.TrackChild(child.ID, "worker-1", "conv-b", func() {})
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("park the child run on its approval gate")
	}

	if !cs.CancelSessionRun("conv-b") {
		t.Fatal("the stop reported nothing stopped")
	}
	if _, ok := ctl.Get(child.ID); ok {
		t.Fatalf("the controller still holds the parked child run %s", child.ID)
	}
	got, err := runs.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if got.Status != statepkg.RunStatusCancelled {
		t.Fatalf("run status = %q, want %q", got.Status, statepkg.RunStatusCancelled)
	}
}

// Per-session input runtimes: two conversations each own their runtime and
// their queue attachment; one conversation's runtime is never installed on
// another conversation's queue (plan 522 A3).
func TestPerSessionInputRuntimesDoNotCross(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	rtA := s.ensureTUITurnInputRuntime("sess-a")
	rtB := s.ensureTUITurnInputRuntime("sess-b")
	if rtA == nil || rtB == nil {
		t.Fatal("ensureTUITurnInputRuntime returned nil")
	}
	if rtA == rtB {
		t.Fatal("sessions A and B share one turn input runtime: a steer for one reaches the other")
	}
	qA := s.SurfaceInputQueue("sess-a")
	qB := s.SurfaceInputQueue("sess-b")
	if qA == nil || qB == nil {
		t.Fatal("SurfaceInputQueue returned nil")
	}
	if qA.Runtime() != rtA {
		t.Fatalf("session A's queue runtime = %p, want rtA %p", qA.Runtime(), rtA)
	}
	if qB.Runtime() != rtB {
		t.Fatalf("session B's queue runtime = %p, want rtB %p", qB.Runtime(), rtB)
	}
}

// An old turn's outer defer landing after a newer turn installed its runtime
// for the same conversation must not detach that newer runtime; and discarding
// one conversation never touches another's (plan 522 A3).
func TestPerSessionOldTurnDeferDoesNotDetachNewRuntime(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	oldRT := s.ensureTUITurnInputRuntime("sid")
	if oldRT == nil {
		t.Fatal("ensureTUITurnInputRuntime returned nil")
	}
	s.discardTUITurnInput("sid", oldRT)

	newRT := s.ensureTUITurnInputRuntime("sid")
	if newRT == oldRT {
		t.Fatal("a fresh turn must install a fresh runtime after the old one was retired")
	}
	otherRT := s.ensureTUITurnInputRuntime("other")

	// The old turn's outer defer lands late.
	s.discardTUITurnInput("sid", oldRT)
	if got := s.SurfaceInputQueue("sid").Runtime(); got != newRT {
		t.Fatalf("queue runtime = %p, want the newer turn's %p", got, newRT)
	}
	if got := s.tuiTurnInputRuntimeFor("sid"); got != newRT {
		t.Fatalf("session runtime = %p, want %p", got, newRT)
	}
	if got := s.SurfaceInputQueue("other").Runtime(); got != otherRT {
		t.Fatal("discarding one conversation detached another conversation's runtime")
	}

	// Retiring the new runtime leaves the other conversation alone as well.
	s.discardTUITurnInput("sid", newRT)
	if got := s.SurfaceInputQueue("other").Runtime(); got != otherRT {
		t.Fatal("discarding one conversation detached another conversation's runtime")
	}
	if got := s.SurfaceInputQueue("sid").Runtime(); got != nil {
		t.Fatal("the retired conversation kept its runtime attached")
	}
}

// The per-session run id: A and B do not overwrite each other, the final
// delivered-steer drain still reads the original run id, and the release is a
// compare-and-delete by (session, run) (plan 522 A3).
func TestPerSessionRunStateIsolation(t *testing.T) {
	ctx, s, runSvc, runID := turnLifecycleRig(t)
	// turnLifecycleRig created session "sid" and its run; sess-b is a second
	// conversation whose run id must stay separate.
	s.noteTUIRunID("sid", runID)
	s.noteTUIRunID("sess-b", "run-b")
	require.Equal(t, runID, s.currentTUIRunID("sid"))
	require.Equal(t, "run-b", s.currentTUIRunID("sess-b"))

	// The final drain files the delivered steer under the run that produced
	// it, after the dispatch body has already returned.
	s.recordDeliveredSteers("sid", []ComposerSubmission{{DisplayText: "also run lint"}})
	events := turnLifecycleEvents(t, runSvc, "sid")
	delivered := turnLifecycleEventsOfType(events, event.RunEventInputDelivered)
	require.Len(t, delivered, 1)
	require.Equal(t, runID, delivered[0].RunID)

	// After the drain the id is released; a stale release from an earlier run
	// cannot clear a newer turn's id, and one conversation's release does not
	// touch another's.
	s.releaseTUIRunID("sid", runID)
	require.Equal(t, "", s.currentTUIRunID("sid"))
	require.Equal(t, "run-b", s.currentTUIRunID("sess-b"))
	s.noteTUIRunID("sid", "run-next")
	s.releaseTUIRunID("sid", runID)
	require.Equal(t, "run-next", s.currentTUIRunID("sid"))
	_ = ctx
}

// blockingPlanReviewer parks a plan review until its context is cancelled or
// the test lets it finish.
type blockingPlanReviewer struct {
	started   chan struct{}
	proceed   chan struct{}
	cancelled chan struct{}
	once      sync.Once
}

func (r *blockingPlanReviewer) Review(ctx context.Context, _ turn.Request) (turn.PlanReviewResult, error) {
	r.once.Do(func() { close(r.started) })
	select {
	case <-ctx.Done():
		close(r.cancelled)
		return turn.PlanReviewResult{}, ctx.Err()
	case <-r.proceed:
		return turn.PlanReviewResult{Text: "Verdict: approve."}, nil
	}
}

// A plan review's cancel lives on the conversation it answers: a cancel of
// another conversation never reaches it, and the review's own conversation can
// still stop it (plan 522 A3).
func TestPerSessionPlanReviewStillCancellable(t *testing.T) {
	reviewer := &blockingPlanReviewer{started: make(chan struct{}), proceed: make(chan struct{}), cancelled: make(chan struct{})}
	cs, _ := newReviewRunSession(t, &fakeSubagentExecutor{})
	cs.SetViewingSession("session-1")
	cs.planReviewerFactory = func(turn.Model) (turn.Reviewer, error) { return reviewer, nil }

	done := make(chan struct{})
	go func() {
		defer close(done)
		cs.runPlanReview(context.Background(), "plan-action", turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-4o"}, nil, "")
	}()
	select {
	case <-reviewer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("plan review never started")
	}

	// Another conversation's cancel must not reach this conversation's review.
	if cs.cancelConversation("other-session", true) {
		t.Fatal("cancelling another conversation reported this review's conversation as cancelled")
	}
	select {
	case <-reviewer.cancelled:
		t.Fatal("cancelling another conversation cancelled this conversation's plan review")
	default:
	}

	// The reviewing conversation's own cancel still stops it.
	if !cs.cancelConversation("session-1", true) {
		t.Fatal("cancelling the reviewing conversation did not report the review cancelled")
	}
	select {
	case <-reviewer.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the plan review was not cancelled by its own conversation")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runPlanReview did not return after its cancel")
	}
}

// TestHandleRewindGatedScopeOffersOnlyChat drives /rewind on a session whose
// scope cannot rewind files: the mode picker offers one item, "Conversation
// only", and no other label is ever offered to the selector.
func TestHandleRewindGatedScopeOffersOnlyChat(t *testing.T) {
	ctx := context.Background()
	db, err := statepkg.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := statepkg.NewSessionStore(db, "main")
	runs := &statepkg.RunStore{DB: db}
	require.NoError(t, store.Ensure(ctx, "s-gate", "s-gate"))
	a := filepath.Join(t.TempDir(), "a.go")
	require.NoError(t, os.WriteFile(a, []byte("a0\n"), 0o644))
	rowID, err := store.Append(ctx, "s-gate", "user", "hello")
	require.NoError(t, err)
	tools := tool.NewState()
	tools.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	snap, err := tools.SnapshotBeforeWrite(ctx, a, []byte("a0\n"), true)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a, []byte("a1\n"), 0o644))
	require.NoError(t, store.RecordFileChange(ctx, statepkg.FileChange{
		SessionID: "s-gate", AnchorMessageID: rowID, Path: a, ExistedBefore: true,
		BeforeSnapshot: snap, AfterSHA256: statepkg.SHA256Hex([]byte("a1\n")),
	}))
	eng := &turn.RewindStore{Store: store, Runs: runs, Snap: tools}
	eng.ResolveScope = func(ctx context.Context, sessionID string) (string, string, error) {
		return "batch", t.TempDir(), nil
	}
	session := &rewindTestSession{eng: eng}

	var offered []string
	sel := &labelRecordingSelector{labels: &offered, richSteps: []selectorStep{
		{value: "hello", ok: true},
		{value: "Conversation only", ok: true},
	}}
	ctrl := newCommandController(session, NewRenderer(io.Discard, io.Discard), sel, nil, "")
	anchor, applied := ctrl.handleRewind(ctx, "s-gate")
	require.True(t, applied)
	require.Equal(t, "hello", anchor)
	require.Equal(t, "a1\n", mustReadFile(t, a), "a chat rewind leaves the file")
	for _, label := range offered {
		require.NotEqual(t, "Code and conversation", label, "a gated session is never offered the file rewind")
		require.NotEqual(t, "Code only", label, "a gated session is never offered the file rewind")
	}
}

// labelRecordingSelector records every label SelectRich was offered, so a
// test can assert what the person was shown.
type labelRecordingSelector struct {
	labels    *[]string
	richSteps []selectorStep
	richIdx   int
}

func (s *labelRecordingSelector) Select(string, []string, string) (string, bool, error) {
	return "", false, nil
}
func (s *labelRecordingSelector) MultiSelect(_ string, options []string, _ []string) ([]string, bool, error) {
	return append([]string(nil), options...), true, nil
}
func (s *labelRecordingSelector) Input(string, string) (string, bool, error)  { return "", false, nil }
func (s *labelRecordingSelector) Secret(string, string) (string, bool, error) { return "", false, nil }
func (s *labelRecordingSelector) Confirm(string, bool) (bool, bool, error)    { return false, false, nil }
func (s *labelRecordingSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}
func (s *labelRecordingSelector) SelectRich(_ string, items []SelectItem, _ int) (int, bool, error) {
	for _, item := range items {
		*s.labels = append(*s.labels, item.Label)
	}
	if s.richIdx >= len(s.richSteps) {
		return -1, false, nil
	}
	step := s.richSteps[s.richIdx]
	s.richIdx++
	if !step.ok {
		return -1, false, step.err
	}
	for i, item := range items {
		if item.Label == step.value {
			return i, true, nil
		}
	}
	return -1, false, nil
}

// SubscribeProcessChanges lets a watcher test drive the change signal the
// environment's registry hook would send (plan 654).
func (f *fakeProcessPanelSession) SubscribeProcessChanges(_ context.Context) (<-chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changes == nil {
		f.changes = make(chan struct{}, 1)
	}
	return f.changes, func() {}
}

func (f *fakeProcessPanelSession) signalProcessChange() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changes == nil {
		f.changes = make(chan struct{}, 1)
	}
	select {
	case f.changes <- struct{}{}:
	default:
	}
}

// The watcher reads the engine snapshot once, then on every change, and the
// footer counts only the conversation's share of it — another session's
// processes and exited ones never count (plan 654).
func TestWatchProcessCountUpdatesFooter(t *testing.T) {
	session := newFakeProcessPanelSession()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue := event.New[any]()
	ch := queue.Start(ctx)
	go watchProcessCount(ctx, session, queue)

	r := newPlanDrawerScreen(t, 120, 40)
	state := &streamState{sessionID: "sess-a", session: session}
	nextMsg := func() any {
		t.Helper()
		select {
		case m := <-ch:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no ProcessCountMsg arrived")
			return nil
		}
	}

	// The first read carries the whole environment; the footer counts sess-a.
	if !handleProcessCountNotification(r, state, nextMsg()) {
		t.Fatal("the notification handler refused a ProcessCountMsg")
	}
	if got := r.processCount; got != 1 {
		t.Fatalf("footer count = %d, want sess-a's one running process", got)
	}
	if len(state.processInfos) != 2 {
		t.Fatalf("state snapshot = %+v, want the engine's full list", state.processInfos)
	}

	// A change re-reads: another sess-a process raises the count.
	session.mu.Lock()
	session.processes = append(session.processes, tool.ProcessInfo{ID: 3, PID: 4244, Command: "sleep 30", SessionID: "sess-a", Running: true})
	session.mu.Unlock()
	session.signalProcessChange()
	if !handleProcessCountNotification(r, state, nextMsg()) {
		t.Fatal("the notification handler refused the change's ProcessCountMsg")
	}
	if got := r.processCount; got != 2 {
		t.Fatalf("footer count after the change = %d, want 2", got)
	}

	// An open /processes panel refreshes in place and never closes: it lists
	// the whole environment, not the footer's session-scoped count.
	state.panel = newProcessesPanelForTest(session)
	session.signalProcessChange()
	if !handleProcessCountNotification(r, state, nextMsg()) {
		t.Fatal("the notification handler refused the panel's ProcessCountMsg")
	}
	if state.panel == nil || state.panel.kind != "processes" {
		t.Fatalf("the change closed the panel: %+v", state.panel)
	}
	if len(state.panel.processes) != 3 {
		t.Fatalf("panel rows = %+v, want the refreshed full list", state.panel.processes)
	}
}

// The turn-ended notice says how many of the conversation's processes are
// still running; zero says nothing (plan 654).
func TestRunEndedProcessesNotice(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	state := &streamState{sessionID: "sess-a", processInfos: []tool.ProcessInfo{
		{ID: 1, SessionID: "sess-a", Running: true},
		{ID: 2, SessionID: "sess-b", Running: true},
		{ID: 3, SessionID: "sess-a", Running: false},
	}}
	renderTurnEndedProcessesNotice(r, state)
	if len(r.vm.blocks) == 0 {
		t.Fatal("the notice rendered no frame")
	}
	last := r.vm.blocks[len(r.vm.blocks)-1].frame
	if last.Kind != FrameStatus || !strings.Contains(last.Title, "Turn ended — 1 background processes still running") {
		t.Fatalf("notice frame = %+v, want the one-process status line", last)
	}

	// Nothing of this conversation's running: no line at all.
	r2 := NewRenderer(&out, &out)
	before := len(r2.vm.blocks)
	renderTurnEndedProcessesNotice(r2, &streamState{sessionID: "sess-a", processInfos: []tool.ProcessInfo{
		{ID: 2, SessionID: "sess-b", Running: true},
	}})
	if len(r2.vm.blocks) != before {
		t.Fatalf("a zero count rendered a frame: %+v", r2.vm.blocks[before:])
	}
}

// A click on the footer's ⚙ N opens the /processes panel the way the slash
// command does — built, then drawn — and a click beside it opens nothing
// (plan 654).
func TestProcessesFooterClickOpensPanel(t *testing.T) {
	session := newFakeProcessPanelSession()
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetProcessCount(1)
	repaintPeerPanelScreen(r)
	span := r.vpProcessesSpan
	if span.row < 0 {
		t.Fatalf("the fixture painted no ⚙ entry; rows: %#v", r.vpPainted)
	}

	// Beside the token: no panel.
	state := &streamState{sessionID: "sess-a", session: session}
	state.handleMouse(r, inputEvent{kind: inputEventMouseClick, mouseCol: 2, mouseRow: span.row})
	if state.panel != nil {
		t.Fatalf("a click beside the entry opened %+v", state.panel)
	}

	// On the token: the panel opens with the engine's full list, drawn.
	state.handleMouse(r, inputEvent{kind: inputEventMouseClick, mouseCol: span.startCol + 1, mouseRow: span.row})
	if state.panel == nil || state.panel.kind != "processes" {
		t.Fatalf("a click on the entry opened %+v, want the processes panel", state.panel)
	}
	if len(state.panel.processes) != 2 {
		t.Fatalf("panel rows = %+v, want the engine's full list", state.panel.processes)
	}
}

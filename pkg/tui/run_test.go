package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	mcppkg "github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	runpkg "github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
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
	memoryEnabled        bool
	memoryUpdates        []memorySettingsUpdate
	memoryResetCalls     int
	memoryResetAllCalls  []bool
	browseState          RendererBrowseState
	browseFound          bool
	savedBrowseSession   string
	savedBrowseState     RendererBrowseState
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

type memorySettingsUpdate struct {
	sessionID string
	feature   *bool
}

func (f *fakeSession) MemorySettings() bool {
	return f.memoryEnabled
}

func (f *fakeSession) UpdateMemorySettings(sessionID string, featureEnabled *bool) error {
	f.memoryUpdates = append(f.memoryUpdates, memorySettingsUpdate{sessionID: sessionID, feature: featureEnabled})
	if featureEnabled != nil {
		f.memoryEnabled = *featureEnabled
	}
	return nil
}

func (f *fakeSession) ResetMemories(_ context.Context, all bool) error {
	f.memoryResetCalls++
	f.memoryResetAllCalls = append(f.memoryResetAllCalls, all)
	return nil
}

// The reset submenu's default row is "Go back": walking away from it (or
// picking the wrong-labeled row) must never call ResetMemories, and picking
// either of the two real reset choices must call it with the right scope.
func TestHandleMemoriesSettingsAndResetAreSeparateActions(t *testing.T) {
	session := &fakeSession{memoryEnabled: true}
	selector := &recordingSelector{selectSteps: []selectorStep{
		{value: "Reset memories — Clear local memory files and summaries. Threads remain intact.", ok: true},
		{value: "Go back", ok: true},
		{value: "Save memory settings", ok: false},
	}}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if !ctrl.handleMemories("thread-1") {
		t.Fatal("expected memories command handled")
	}
	if session.memoryResetCalls != 0 {
		t.Fatalf("go back should not reset memories: %d", session.memoryResetCalls)
	}
	if len(session.memoryUpdates) != 0 {
		t.Fatalf("reset action should not update settings: %#v", session.memoryUpdates)
	}
	if len(selector.selects) != 3 ||
		selector.selects[1].options[0] != "Reset this project's memories" ||
		selector.selects[1].options[1] != "Reset everything (every project + global)" ||
		selector.selects[1].options[2] != "Go back" {
		t.Fatalf("unexpected selector flow: %#v", selector.selects)
	}

	session = &fakeSession{memoryEnabled: true}
	selector = &recordingSelector{selectSteps: []selectorStep{
		{value: "Reset memories — Clear local memory files and summaries. Threads remain intact.", ok: true},
		{value: "Reset this project's memories", ok: true},
	}}
	ctrl = newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	_ = ctrl.handleMemories("thread-1")
	if session.memoryResetCalls != 1 || len(session.memoryUpdates) != 0 {
		t.Fatalf("reset should only invoke reset operation: resets=%d updates=%#v", session.memoryResetCalls, session.memoryUpdates)
	}
	if len(session.memoryResetAllCalls) != 1 || session.memoryResetAllCalls[0] {
		t.Fatalf("project reset should pass all=false: %#v", session.memoryResetAllCalls)
	}

	session = &fakeSession{memoryEnabled: true}
	selector = &recordingSelector{selectSteps: []selectorStep{
		{value: "Reset memories — Clear local memory files and summaries. Threads remain intact.", ok: true},
		{value: "Reset everything (every project + global)", ok: true},
	}}
	ctrl = newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	_ = ctrl.handleMemories("thread-1")
	if session.memoryResetCalls != 1 || len(session.memoryUpdates) != 0 {
		t.Fatalf("reset should only invoke reset operation: resets=%d updates=%#v", session.memoryResetCalls, session.memoryUpdates)
	}
	if len(session.memoryResetAllCalls) != 1 || !session.memoryResetAllCalls[0] {
		t.Fatalf("reset-everything should pass all=true: %#v", session.memoryResetAllCalls)
	}
}

// One switch (plan 205 §3.1): toggling it and saving writes exactly that
// switch, for the conversation the command runs in.
func TestHandleMemoriesSettingActionUpdatesOnlySelectedSetting(t *testing.T) {
	session := &fakeSession{memoryEnabled: true}
	selector := &recordingSelector{selectSteps: []selectorStep{
		{value: memoryFeatureOption, ok: true},
		{value: memorySaveOption, ok: true},
	}}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	_ = ctrl.handleMemories("thread-1")
	if len(session.memoryUpdates) != 1 || session.memoryUpdates[0].feature == nil {
		t.Fatalf("selected switch action changed wrong settings: %#v", session.memoryUpdates)
	}
	if *session.memoryUpdates[0].feature {
		t.Fatal("expected the toggled-off switch to be saved")
	}
	if session.memoryUpdates[0].sessionID != "thread-1" {
		t.Fatalf("update went to %q, want the calling conversation", session.memoryUpdates[0].sessionID)
	}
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

// Shift+tab cycles the modes instead of toggling one, the way Claude Code's
// does — in this repository's own words: default → plan mode → full access →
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

// --yolo fixes full access for the whole process, so shift+tab does nothing at
// all — not the preset, and not plan mode either — and the footer stops
// offering it (owner 2026-11-04).
func TestHotkeyCycleDoesNothingUnderYOLOAndFooterDropsTheHint(t *testing.T) {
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

	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, fullAccessFixedFooterLabel+" ") || strings.Contains(got, "shift+tab") {
		t.Fatalf("full access footer under --yolo = %q, want the segment without the hint", got)
	}
	for i := 0; i < 3; i++ {
		if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
			t.Fatal("expected the cycle hotkey to be handled")
		}
		st, err := statepkg.Get(home, "s1")
		if err != nil {
			t.Fatalf("state.Get: %v", err)
		}
		if st.Mode == statepkg.ModePlan {
			t.Fatalf("press %d entered plan mode under --yolo", i+1)
		}
	}
	if len(session.appliedPresets) != 0 {
		t.Fatalf("presets applied under --yolo: %v", session.appliedPresets)
	}

	// Plan mode reached another way (/plan) is named without the hint too.
	if _, err := statepkg.Switch(home, "s1", statepkg.ModePlan); err != nil {
		t.Fatal(err)
	}
	syncPlanModeIndicator(renderer, state)
	if got := footer(); !strings.HasPrefix(got, planModeFixedFooterLabel+" ") || strings.Contains(got, "shift+tab") {
		t.Fatalf("plan mode footer under --yolo = %q, want the segment without the hint", got)
	}
	if !handleIdleHotkey(context.Background(), session, renderer, state, nil, nil, hotkeyCycleMode) {
		t.Fatal("expected the cycle hotkey to be handled")
	}
	if st, _ := statepkg.Get(home, "s1"); st.Mode != statepkg.ModePlan {
		t.Fatalf("shift+tab left plan mode under --yolo: mode = %q", st.Mode)
	}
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
	return runTurnWithSkill(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, line, displayText, rawInput, attachments, goalObjective, "", "", clipboard, cmds, turnWorkedStatus, true)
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
	limit  int
	offset int
}

// pagedSessionFake extends fakeSession with the optional paginated lister the
// resume picker looks for, recording every query it receives.
type pagedSessionFake struct {
	*fakeSession
	all     []SessionSummary
	queries []sessionPageQuery
}

func (f *pagedSessionFake) ListSessionsRecentPaged(_ context.Context, limit, offset int) ([]SessionSummary, error) {
	f.queries = append(f.queries, sessionPageQuery{limit: limit, offset: offset})
	out := []SessionSummary{}
	for i := offset; i < len(f.all) && len(out) < limit; i++ {
		out = append(out, f.all[i])
	}
	return out, nil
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

	got, _ := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "")
	if got != "s-44" {
		t.Fatalf("selected %q, want the last session s-44", got)
	}

	wantQueries := []sessionPageQuery{
		{limit: 20, offset: 0},
		{limit: 20, offset: 20},
		{limit: 20, offset: 40}, // short page (5 < 20) already marks exhaustion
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

	got, _ := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "")
	if got != "s-19" {
		t.Fatalf("selected %q, want s-19", got)
	}
	if len(sel.selectRichItems) != resumeSessionPageSize {
		t.Fatalf("fallback picker got %d items, want one page of %d", len(sel.selectRichItems), resumeSessionPageSize)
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
// the row the ❯ marks (-1 when the page has no selection).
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
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "❯ broken") {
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
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "❯ pyright") {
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
	got, listed := promptRecentSession(context.Background(), fake, sel, func(context.Context) (string, error) { return "", nil }, "on-screen")
	if !listed || got != "older-with-messages" {
		t.Fatalf("picked %q (listed %v)", got, listed)
	}
	for _, item := range sel.selectRichItems {
		if strings.Contains(item.Label, "on-screen") {
			t.Fatalf("the conversation on screen was offered: %+v", sel.selectRichItems)
		}
	}
	if _, listed := promptRecentSession(context.Background(), &fakeSession{recent: []SessionSummary{{ID: "on-screen"}}}, sel, func(context.Context) (string, error) { return "", nil }, "on-screen"); listed {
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

// TestCtrlCExitWaitsForASecondPressWithinTheWindow is Claude Code's exit
// confirmation: a Ctrl+C with nothing to interrupt or clear only says "Press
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
	eng := &turn.RewindStore{Store: store, Runs: runs, Snap: tools}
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
// agent's row of the roster: the ❯ on it, its hint beside it, and no caret in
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
	if !strings.Contains(painted, "❯ explore") || !strings.Contains(painted, agentRosterSubagentHint) {
		t.Fatalf("the focused row must carry the ❯ and its hint:\n%s", painted)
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
		renderer.WithdrawDeadStreamBlocks(m.AgentID, m.DropFinishedThinking)
	}

	if len(renderer.vm.blocks) != 1 || renderer.vm.blocks[0].frame.Content != "sealed thought" {
		t.Fatalf("view = %+v, want only the sealed block after the cleared notice", renderer.vm.blocks)
	}
	if tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("the cleared notice left the retry status pending")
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

// The list draws the engine's running rows, the refresh row and the scope
// note at three widths; an empty snapshot says so and still offers refresh.
func TestProcessesPanelListLayout(t *testing.T) {
	session := newFakeProcessPanelSession()
	panel := newProcessesPanelForTest(session)
	panel.cursor = 1
	for _, width := range []int{120, 80, 50} {
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := stripANSI(strings.Join(lines, "\n"))
		folded := strings.Join(strings.Fields(joined), " ")
		for _, want := range []string{
			"Background processes",
			"#1 npm run dev pid 4242 · sess-a",
			"#2 go run ./cmd/api pid 4243 · sess-b",
			"Refresh the list",
			processPanelScopeNote,
		} {
			if !strings.Contains(folded, want) {
				t.Fatalf("width %d: processes list missing %q:\n%s", width, want, joined)
			}
		}
		if focus < 0 || !strings.Contains(stripANSI(lines[focus]), "❯ #2 go run ./cmd/api") {
			t.Fatalf("width %d: focus row %d is not the selected process:\n%s", width, focus, joined)
		}
	}

	empty := &uiPanel{kind: "processes", page: "list", processSession: session, notice: map[string]string{}}
	lines, _ := panelTestLines(empty, 80, "⠋")
	joined := stripANSI(strings.Join(lines, "\n"))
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
		"npm run dev · running",
		"ready on http://localhost:3000",
		"the whole log is at /state/process/1.log",
		"Refresh the log",
	} {
		if !strings.Contains(strings.Join(strings.Fields(logPage), " "), want) {
			t.Fatalf("log page missing %q:\n%s", want, logPage)
		}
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

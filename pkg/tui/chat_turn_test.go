package tui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// sessionRateNoMethodSession implements Session by promotion only, so it does
// NOT carry SurfaceSessionOutputRate (optional-interface fallback case).
type sessionRateNoMethodSession struct{ Session }

type sessionRateStubSession struct {
	Session
	rate float64
	ok   bool
}

func (s sessionRateStubSession) SurfaceSessionOutputRate(string) (float64, bool) {
	return s.rate, s.ok
}

func TestSurfaceSessionOutputRateStoreSeeding(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	s := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()

	const sidA, sidB = "s-rate-a", "s-rate-b"
	require.NoError(t, sessions.Ensure(ctx, sidA, sidA))
	require.NoError(t, sessions.Ensure(ctx, sidB, sidB))

	runA, err := runs.CreateRun(ctx, sidA, "turn A")
	require.NoError(t, err)
	_, err = runs.CreateRun(ctx, sidB, "turn B without attempts")
	require.NoError(t, err)

	// 100 completion tokens over 5435 ms of model time rounds to 18.4 tok/s.
	require.Equal(t, 18.4, state.OutputTokensPerSecond(100, 5435))
	out1, out2 := int64(50), int64(50)
	require.NoError(t, runs.InsertLLMAttempt(ctx, state.LLMAttempt{
		RunID: runA.ID, Call: 1, Attempt: 1, ElapsedMs: 2717, OutputTokens: &out1, Outcome: state.LLMAttemptSuccess,
	}))
	require.NoError(t, runs.InsertLLMAttempt(ctx, state.LLMAttempt{
		RunID: runA.ID, Call: 2, Attempt: 1, ElapsedMs: 2718, OutputTokens: &out2, Outcome: state.LLMAttemptSuccess,
	}))

	got, ok := s.SurfaceSessionOutputRate(sidA)
	require.True(t, ok)
	require.Equal(t, 18.4, got)
	require.Equal(t, 18.4, measuredSessionOutputRate(s, sidA))

	for _, sid := range []string{sidB, "no-such-session", ""} {
		v, ok := s.SurfaceSessionOutputRate(sid)
		require.False(t, ok, "session %q", sid)
		require.Zero(t, v, "session %q", sid)
		require.Zero(t, measuredSessionOutputRate(s, sid), "session %q", sid)
	}

	require.Zero(t, measuredSessionOutputRate(nil, sidA))
	require.Zero(t, measuredSessionOutputRate(sessionRateNoMethodSession{Session: s}, sidA))
	require.Equal(t, 18.4, measuredSessionOutputRate(sessionRateStubSession{rate: 18.4, ok: true}, sidA))
	for _, stub := range []sessionRateStubSession{
		{rate: 0, ok: true},
		{rate: -2, ok: true},
		{rate: 18.4, ok: false},
		{rate: math.NaN(), ok: true},
	} {
		require.Zero(t, measuredSessionOutputRate(stub, sidA))
	}
}

// The withdrawal window closes at the model's first output-bearing event and at
// nothing else. Each callback the provider can reach first has to close it, and
// the events that carry no model output must leave it open — otherwise Esc
// either withdraws a submission the model has already answered, or refuses to
// withdraw one it has not.
func TestPrepareTUIAgentBaseClosesWithdrawalWindowOnFirstOutput(t *testing.T) {
	closers := map[string]func(sink *llm.StreamSink){
		"response started":                func(sink *llm.StreamSink) { sink.OnResponseStarted() },
		"assistant delta":                 func(sink *llm.StreamSink) { sink.OnDelta("hello") },
		"reasoning delta":                 func(sink *llm.StreamSink) { sink.OnReasoningDelta("thinking") },
		"provider web search":             func(sink *llm.StreamSink) { sink.OnWebSearch("ws-1", "query", false) },
		"non-streamed response completed": func(sink *llm.StreamSink) { sink.OnResponseCompleted() },
		// A response made of nothing but tool calls: the providers' streams
		// acknowledge only text and reasoning, and a call started in the
		// stream holds the response open until it ends — Esc during its
		// command must cancel (or, with a steer waiting, send it), not take
		// the message back.
		"tool call ready": func(sink *llm.StreamSink) {
			sink.OnToolCallReady(llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"sleep 30"}`}})
		},
	}
	for name, closeWindow := range closers {
		t.Run(name, func(t *testing.T) {
			s, cleanup := newSurfaceTestSession(t)
			defer cleanup()
			foreground := &foregroundTurn{}
			base := context.WithValue(context.Background(), foregroundTurnKey{}, foreground)
			ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", base)
			defer cleanupStream()
			sink := llm.StreamSinkFrom(ctx)
			require.NotNil(t, sink)

			closeWindow(sink)
			require.False(t, foreground.withdraw(), "Esc must fall back to ordinary cancellation once the model has produced output")
		})
	}

	// Events that carry no model output must not close it: they say the request
	// is alive, not that it has been answered.
	for name, nonOutput := range map[string]func(sink *llm.StreamSink){
		"usage delta":    func(sink *llm.StreamSink) { sink.OnUsage(120, 0) },
		"usage snapshot": func(sink *llm.StreamSink) { sink.OnUsageSnapshot(120, 0) },
		"empty delta":    func(sink *llm.StreamSink) { sink.OnDelta("") },
	} {
		t.Run(name, func(t *testing.T) {
			s, cleanup := newSurfaceTestSession(t)
			defer cleanup()
			foreground := &foregroundTurn{}
			base := context.WithValue(context.Background(), foregroundTurnKey{}, foreground)
			ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", base)
			defer cleanupStream()
			sink := llm.StreamSinkFrom(ctx)
			require.NotNil(t, sink)
			if sink.OnUsage == nil || sink.OnUsageSnapshot == nil {
				t.Skip("sink does not expose usage callbacks")
			}
			nonOutput(sink)
			require.True(t, foreground.withdraw(), "a lifecycle/usage event must leave the withdrawal window open")
		})
	}
}

// A conversation's turn runs on its project's runner, whose tool state is not
// the one the surface installs its hooks on. The approval hooks travel on the
// run's context, or a subagent's approval stops the whole turn — which also
// kept the subagents of one answer from starting together.
func TestPrepareTUIAgentBaseCarriesApprovalHooksOnTheRunContext(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	cleanupStream()
	require.Nil(t, tool.SubagentApprovalHookFromContext(ctx, nil), "with no surface attached there is nobody to ask")

	s.SetToolApprovalSink(&scriptedApprovalSink{})
	ctx, _, cleanupStream = s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	require.NotNil(t, tool.SubagentApprovalHookFromContext(ctx, nil))
}

// A nested/internal call (compaction, an evaluator) runs under a muted sink. It
// did not receive this submission and must not acknowledge it on its behalf.
func TestMutedForegroundStreamCannotCloseTheWithdrawalWindow(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	foreground := &foregroundTurn{}
	base := context.WithValue(context.Background(), foregroundTurnKey{}, foreground)
	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", base)
	defer cleanupStream()

	muted := llm.StreamSinkFrom(llm.WithMutedForegroundStream(ctx))
	require.NotNil(t, muted)
	require.Nil(t, muted.OnResponseStarted)
	require.Nil(t, muted.OnDelta)
	require.Nil(t, muted.OnToolCallReady)
	require.True(t, foreground.withdraw(), "a nested call must not commit the foreground submission")
}

// compactionHoldingLLM is the conversation's model. The compaction's summary
// request is sent to it as the conversation's next request, and it holds that
// request open until the request's context ends, reporting that it did.
type compactionHoldingLLM struct {
	entered   chan struct{}
	once      *sync.Once
	cancelled *atomic.Bool
}

func (m compactionHoldingLLM) Execute(ctx context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if n := len(msgs); n > 0 && strings.Contains(msgs[n-1].TextContent(), "CONTEXT CHECKPOINT COMPACTION") {
		m.once.Do(func() { close(m.entered) })
		<-ctx.Done()
		m.cancelled.Store(true)
		return nil, ctx.Err()
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// Esc landing inside a pre-turn auto-compaction stops it together with the
// turn it was making room for: the compaction's request is cancelled, its
// checkpoint — which commits atomically or not at all — is never written, the
// history is exactly what it was, and the submission leaves no trace.
func TestWithdrawDuringAutoCompactionCancelsItCleanly(t *testing.T) {
	entered := make(chan struct{})
	var cancelled atomic.Bool
	model := compactionHoldingLLM{entered: entered, once: &sync.Once{}, cancelled: &cancelled}

	s := newCharacterizationSession(t, model)
	sessionID := "withdraw-during-compaction"

	// Force the threshold low enough that a short seeded history crosses it:
	// gpt-main is not in the model catalog, so the configured context window is
	// the denominator and 45 tokens at the default 90% puts the threshold at 40.
	// CompactionService reads this config at call time.
	s.runner().Config().Agents.Defaults.ContextInject.ModelContextTokens = 45

	store := s.sessStore()
	seedCtx := context.Background()
	for i := 0; i < 8; i++ {
		if _, err := store.Append(seedCtx, sessionID, "user", fmt.Sprintf("earlier question number %d with enough words to count", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(seedCtx, sessionID, "assistant", fmt.Sprintf("earlier answer number %d with enough words to count", i)); err != nil {
			t.Fatal(err)
		}
	}
	seeded, err := store.ListRecentMessages(seedCtx, sessionID, 100)
	if err != nil {
		t.Fatal(err)
	}
	seededCount := len(seeded)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel}
	ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)

	done := make(chan error, 1)
	go func() {
		done <- s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, UserText: "the question that triggers compaction"})
	}()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("auto-compaction never started; the threshold did not trip")
	}

	// Esc, mid-rewrite.
	if !foreground.withdraw() {
		t.Fatal("withdrawal refused while the compaction was still running")
	}

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("dispatch returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("dispatch never returned")
	}
	require.True(t, cancelled.Load(), "the compaction's request outlived the withdrawal")

	// Nothing was rewritten: no checkpoint, the history as it was.
	boundaryID, _, err := store.LatestCompactBoundary(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("LatestCompactBoundary: %v", err)
	}
	if boundaryID != 0 {
		t.Fatalf("a cancelled compaction left a checkpoint behind: boundary=%d", boundaryID)
	}

	// The submission left nothing behind: it never got as far as its own row.
	rows, err := store.ListRecentMessages(context.Background(), sessionID, 200)
	if err != nil {
		t.Fatalf("ListRecentMessages: %v", err)
	}
	for _, row := range rows {
		if strings.Contains(row.Content, "the question that triggers compaction") {
			t.Fatalf("the withdrawn submission survived the compaction boundary: %+v", row)
		}
	}
	if len(rows) != seededCount {
		t.Fatalf("transcript went from %d to %d rows across a withdrawn turn", seededCount, len(rows))
	}
}

// TestPrimaryFooterBudgetIsUnchangedByTheEngineMove pins the main view's
// footer numbers across the move of the budget math into the engine. The
// turn-end notification and the startup/resume footer must keep producing
// exactly these values for a session whose last assistant response measured a
// known usage on a known model; if the move changes any of them, it changed
// the user-visible gauge, not just where the computation lives.
func TestPrimaryFooterBudgetIsUnchangedByTheEngineMove(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "zhipuai", Model: "glm-5.3", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {
		Primary:      true,
		DefaultModel: "llm-1",
	}}
	s := sessionEnv{
		Home:      home,
		SQL:       db,
		SessStore: store,
		Config:    cfg,
		Runner:    &run.Runner{Deps: (&run.Deps{Home: home, SessionStore: store}).WithConfig(&cfg)},
	}.session()
	require.NoError(t, store.Ensure(ctx, "s-budget", "s-budget"))
	seedRun, err := (&state.RunStore{DB: db}).CreateRun(ctx, "s-budget", "seed")
	require.NoError(t, err)
	require.NoError(t, store.AppendMessageSequenceForRun(ctx, "s-budget", seedRun.ID, []llm.Message{
		llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")}),
	}, "glm-5.3", `{"input_tokens":150000,"output_tokens":2500}`))

	// The turn-end notification: the session's occupancy, budgeted on the
	// conversation's model, no configured compact limit.
	usage, ok := run.ContextOccupancy(ctx, s.sessStore(), "s-budget", llm.EstimatorFor("zhipuai", "glm-5.3"))
	require.True(t, ok)
	got, ok := s.tokenBudgetMessageFromUsage("s-budget", usage)
	require.True(t, ok)
	require.Equal(t, TokenBudgetUpdatedMsg{
		Model:                "glm-5.3",
		TokenUsage:           152500,
		PercentLeft:          83,
		ContextWindow:        1000000,
		EffectiveWindow:      1000000,
		AutoCompactThreshold: 900000,
	}, got)

	// The startup/resume footer for the same measured context, and a fresh
	// context opening on the whole window.
	require.Equal(t, ComposerTokenStats{Active: true, PercentLeft: 83, ContextWindow: 1000000}, s.SurfaceComposerTokenStats("s-budget", 152500))
	require.Equal(t, ComposerTokenStats{Active: true, PercentLeft: 100, ContextWindow: 1000000}, s.SurfaceComposerTokenStats("s-budget", 0))
}

// The footer's model label and its context gauge are two readings of ONE
// answer: both must name the model the conversation's next turn runs on, so
// the window the gauge divides by is that model's. They disagreed whenever the
// two resolved independently — the label off the most recently used model or
// the live configured default, the gauge off the runner's pin left behind by a
// /resume somewhere else. A pin that is neither the file default nor the
// latest-used model is what tells the three apart.
func TestSurfaceComposerTokenStatsMatchesLabel(t *testing.T) {
	ctx := context.Background()
	// The loader refuses a plaintext api_key in a file on disk, so the fixture
	// names one through the environment the way a real installation does.
	t.Setenv("FOREBRAIN_FOOTER_ALIGN_TEST_KEY", "test-key")
	key := "${FOREBRAIN_FOOTER_ALIGN_TEST_KEY}"
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	// The install's model table: the file default (1M), a 262144 window, and
	// the 131072 one the conversation pins.
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(
			appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: key, BaseURL: "http://127.0.0.1:9/v1"},
			appcfg.AgentLLMProviderConfig{Provider: "moonshotai", Model: "kimi-k2.7-code", APIKey: key, BaseURL: "http://127.0.0.1:9/v1"},
			appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-4.5", APIKey: key, BaseURL: "http://127.0.0.1:9/v1"},
		),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}},
	}
	require.NoError(t, appcfg.Save(cfgPath, *cfg))
	loaded, err := loadDocumentForTest(cfgPath)
	require.NoError(t, err)
	loaded.LLMModels = cfg.LLMModels
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	env := (&process.Environment{Root: home, ConfigPath: cfgPath, Deps: &run.Deps{
		Home: home, AgentName: "main", SessionStore: store,
	}}).WithDepsConfig(&loaded)
	runner := &run.Runner{Deps: env.Deps}
	env.Runner = runner
	require.NoError(t, runner.Load())
	s := &ChatSession{cards: testStepCards, Env: env, tuiControl: run.NewController()}

	// The agent's most recently used model: one other conversation's row.
	require.NoError(t, store.Ensure(ctx, "used", "used"))
	_, err = store.SaveSessionModelSelection(ctx, "used", state.SessionModelSelection{Provider: "moonshotai", Model: "kimi-k2.7-code"})
	require.NoError(t, err)
	// The pin a /resume of another conversation leaves behind — never the
	// file default, never the latest-used model.
	require.NoError(t, runner.SetPrimaryModel("zhipuai", "glm-4.5", nil))

	// A conversation that never ran: both halves name the latest-used model.
	require.NoError(t, store.Ensure(ctx, "fresh", "fresh"))
	s.SetViewingSession("fresh")
	require.Equal(t, "moonshotai/kimi-k2.7-code", s.CurrentModelOption())
	require.Equal(t, ComposerTokenStats{Active: true, PercentLeft: 100, ContextWindow: 262144}, s.SurfaceComposerTokenStats("fresh", 0))

	// An older session (messages, no row): both halves name the live file
	// default, not the pin.
	require.NoError(t, store.Ensure(ctx, "legacy", "legacy"))
	_, err = store.Append(ctx, "legacy", "assistant", "old answer")
	require.NoError(t, err)
	s.SetViewingSession("legacy")
	require.Equal(t, "zhipuai/glm-5.3", s.CurrentModelOption())
	require.Equal(t, ComposerTokenStats{Active: true, PercentLeft: 100, ContextWindow: 1000000}, s.SurfaceComposerTokenStats("legacy", 0))
}

// newAuditHookEnv builds the session shape runAuditStepHook requires — a
// runner that loaded with a main agent, a run store, and the hook installed
// process-wide for one turn of sess-B — over two sessions the gate can tell
// apart. The runner carries no event sink, so the subagent branch's canonical
// publish is unavailable and its fallback notify path is the one under test.
func newAuditHookEnv(t *testing.T) (*ChatSession, *run.Runner, *state.RunStore, string, func()) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runSvc := &state.RunStore{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sess-A", "sess-A"))
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "sess-B", "sess-B"))

	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai",
			Model:    "test-model",
			APIKey:   "test-key",
			BaseURL:  "http://127.0.0.1:9/v1",
		}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {DefaultModel: "llm-1"},
			},
		},
	}
	runner := &run.Runner{Deps: (&run.Deps{Home: t.TempDir()}).WithConfig(cfg)}
	s := sessionEnv{Home: runner.Home, RunSvc: runSvc, Runner: runner}.session()
	created, err := runSvc.CreateRun(ctx, "sess-B", "coordinate work")
	require.NoError(t, err)
	restore := s.installRunAuditStepHook("sess-B")
	return s, runner, runSvc, created.ID, restore
}

// The main agent's plan card is drawn by the hook itself (:276's direct
// notify), not through the event funnel. While the surface looks at another
// conversation the card must stay off it — the canonical event is still laid
// down in the turn's own session log.
func TestMainAgentPlanUpdateCardGatesOnViewingSession(t *testing.T) {
	ctx := context.Background()
	s, runner, runSvc, runID, restore := newAuditHookEnv(t)
	defer restore()

	var painted atomic.Int32
	s.PrependUINotify(func(msg any) {
		if _, ok := msg.(PlanUpdatedMsg); ok {
			painted.Add(1)
		}
	})
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	plan := func(title string) *event.PlanUpdatedPayload {
		return &event.PlanUpdatedPayload{
			Title: title,
			Items: []event.PlanUpdateItem{{ID: "1", Content: "Inspect code", Status: "in_progress"}},
			Total: 1,
		}
	}

	// The turn runs in sess-B while the surface looks at sess-A: no card.
	s.SetViewingSession("sess-A")
	hook(tool.WithRunID(llm.WithAgentSessionID(ctx, "sess-B"), runID), tool.StepEvent{
		Kind:       event.RunEventPlanUpdated,
		ToolName:   "session_todo",
		PlanUpdate: plan("Foreign Plan"),
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 0 {
		t.Fatalf("another conversation's plan card painted %d message(s)", painted.Load())
	}
	// The canonical event still landed in the run's own session log.
	events, err := runSvc.ListRunEvents(ctx, runID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1, "the plan update must still be persisted to its own session")

	// Looking back at the turn's conversation, the card paints.
	s.SetViewingSession("sess-B")
	hook(tool.WithRunID(llm.WithAgentSessionID(ctx, "sess-B"), runID), tool.StepEvent{
		Kind:       event.RunEventPlanUpdated,
		StepID:     "todo-2",
		ToolName:   "session_todo",
		PlanUpdate: plan("Own Plan"),
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 1 {
		t.Fatalf("the viewed conversation's plan card must paint once, got %d", painted.Load())
	}
}

// A main-agent tool step that changed a file records both rows the gateway
// records for the same call: the tool event and its turn-diff companion, so a
// reload (either surface) draws the diff card the terminal drew live.
func TestMainAgentToolStepRecordsTheTurnDiffCompanion(t *testing.T) {
	ctx := context.Background()
	s, runner, runSvc, runID, restore := newAuditHookEnv(t)
	defer restore()

	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	hook(tool.WithRunID(llm.WithAgentSessionID(ctx, "sess-B"), runID), tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "call-1",
		ToolName: "write_file",
		Output: map[string]any{
			"status": "ok",
			"turn_diff": map[string]any{
				"path":         "plan.md",
				"added":        3,
				"deleted":      0,
				"unified_diff": "--- a/plan.md\n+++ b/plan.md\n@@ -1 +1,2 @@\n-old\n+new\n+more\n",
			},
		},
	})
	waitForQueuedNotifications(t, s)

	events, err := runSvc.ListRunEvents(ctx, runID, 10)
	require.NoError(t, err)
	require.Len(t, events, 2, "the tool event and its turn-diff companion")
	require.Equal(t, event.RunEventToolCompleted, events[0].Type)
	require.Equal(t, event.DiffEventTurnUpdated, events[1].Type)
	require.Equal(t, events[0].ID+"-diff", events[1].ID)
}

// A subagent's steps reach their view through the canonical event stream; the
// direct notify below it is the fallback for a runner with no event sink. It
// draws subagent plan cards and tool cards, so it is gated the same way as
// every other session-carrying funnel.
func TestSubagentStepFallbackGatesOnViewingSession(t *testing.T) {
	ctx := context.Background()
	s, runner, _, runID, restore := newAuditHookEnv(t)
	defer restore()
	require.Nil(t, runner.Events, "the fallback path needs a runner with no event sink")

	var painted atomic.Int32
	s.PrependUINotify(func(msg any) { painted.Add(1) })
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	subagentCtx := tool.WithHookAgentID(tool.WithRunID(llm.WithAgentSessionID(ctx, "sess-B"), runID), "task-42")

	s.SetViewingSession("sess-A")
	hook(subagentCtx, tool.StepEvent{
		Kind:       event.RunEventPlanUpdated,
		ToolName:   "session_todo",
		PlanUpdate: &event.PlanUpdatedPayload{Title: "Subagent Plan", Total: 1},
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 0 {
		t.Fatalf("another conversation's subagent plan card painted %d message(s)", painted.Load())
	}
	hook(subagentCtx, tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "call-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main\n"},
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 0 {
		t.Fatalf("another conversation's subagent tool card painted %d message(s)", painted.Load())
	}

	s.SetViewingSession("sess-B")
	hook(subagentCtx, tool.StepEvent{
		Kind:       event.RunEventPlanUpdated,
		StepID:     "todo-2",
		ToolName:   "session_todo",
		PlanUpdate: &event.PlanUpdatedPayload{Title: "Subagent Plan 2", Total: 1},
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 1 {
		t.Fatalf("the viewed conversation's subagent plan card must paint once, got %d", painted.Load())
	}
	hook(subagentCtx, tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "call-2",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/b.go"},
		Output:   map[string]any{"preview_text": "package b\n"},
	})
	waitForQueuedNotifications(t, s)
	if painted.Load() != 2 {
		t.Fatalf("the viewed conversation's subagent tool card must paint once more, got %d", painted.Load())
	}
}

// The main agent's live stream is drawn by the sink prepareTUIAgentBase
// installs — its deltas never travel the run-event funnel (RunEventAssistantDelta
// has no main-agent producer). A foreground turn the surface switched away from
// (/resume mid-run) keeps running with that sink, so every callback has to gate
// on the conversation being looked at. What the gate holds back was never
// persisted live anyway: PartialSessionCapture lands at turn end, so switching
// back replays exactly what it always replayed.
func TestForeignStreamSinkDeltasGateOnViewingSession(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	store := s.sessStore()
	require.NoError(t, store.Ensure(context.Background(), "sess-A", "sess-A"))
	require.NoError(t, store.Ensure(context.Background(), "sess-B", "sess-B"))
	var painted atomic.Int32
	s.PrependUINotify(func(msg any) { painted.Add(1) })

	sinkFor := func(sessionID string) *llm.StreamSink {
		t.Helper()
		ctx, _, cleanupStream := s.prepareTUIAgentBase(sessionID, context.Background())
		t.Cleanup(cleanupStream)
		sink := llm.StreamSinkFrom(ctx)
		require.NotNil(t, sink)
		return sink
	}

	// The turn runs in sess-B while the surface looks at sess-A: none of the
	// sink's callbacks may paint. OnUsageSnapshot is asserted one-way (the
	// budget message itself needs a runner these fixtures do not build).
	s.SetViewingSession("sess-A")
	foreign := sinkFor("sess-B")
	foreign.OnDelta("hello")
	foreign.OnReasoningDelta("thinking")
	foreign.OnReasoningDone()
	foreign.OnWebSearch("ws-1", "query", false)
	foreign.OnUsage(120, 30)
	foreign.OnUsageSnapshot(200, 40)
	waitForQueuedNotifications(t, s)
	if painted.Load() != 0 {
		t.Fatalf("another conversation's live stream painted %d message(s)", painted.Load())
	}

	// The viewed conversation's own stream paints.
	own := sinkFor("sess-A")
	own.OnDelta("hello")
	waitForQueuedNotifications(t, s)
	if painted.Load() != 1 {
		t.Fatalf("the viewed conversation's assistant delta must paint once, got %d", painted.Load())
	}
	own.OnReasoningDelta("thinking")
	own.OnReasoningDone()
	own.OnWebSearch("ws-2", "query", true)
	own.OnUsage(10, 5)
	waitForQueuedNotifications(t, s)
	if painted.Load() != 5 {
		t.Fatalf("the viewed conversation's stream callbacks must all paint, got %d", painted.Load())
	}
}

// A non-streaming provider's final assistant message (and its reasoning) is
// drawn by appendAssistantOutcome directly. It gates the same way: the outcome
// is persisted to the turn's own session regardless, so switching back to that
// conversation replays it exactly as before.
func TestAppendAssistantOutcomeGatesOnViewingSession(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "sess-A", "sess-A"))
	require.NoError(t, store.Ensure(ctx, "sess-B", "sess-B"))
	s := sessionEnv{Home: t.TempDir(), SQL: db, SessStore: store}.session()
	// The rows a turn outcome writes are bound to its run, and fb_messages
	// carries that foreign key — so the run has to exist for real.
	runSvc := &state.RunStore{DB: db}
	created, err := runSvc.CreateRun(ctx, "sess-B", "do the work")
	require.NoError(t, err)
	var painted atomic.Int32
	s.PrependUINotify(func(msg any) { painted.Add(1) })

	var persisted func() int
	{
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM fb_messages WHERE session_id='sess-B'`).Scan(&n))
		persisted = func() int {
			var count int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM fb_messages WHERE session_id='sess-B'`).Scan(&count))
			return count
		}
		before := persisted()
		require.Zero(t, before, "the fixture must start with no messages in sess-B")
	}

	outcome := func(sessionID string) {
		t.Helper()
		painted.Store(0)
		s.appendAssistantOutcome(sessionID, created.ID, "tui", "do the work", completeTurn(time.Now().Add(-2*time.Second)),
			&agent.Result{
				Parts:     []llm.ContentPart{llm.Text("final answer")},
				Reasoning: "thinking it through",
			}, false, nil)
		waitForQueuedNotifications(t, s)
	}

	// The turn finished in sess-B while the surface looks at sess-A: nothing
	// paints, but the outcome is still persisted to sess-B's transcript.
	s.SetViewingSession("sess-A")
	outcome("sess-B")
	if painted.Load() != 0 {
		t.Fatalf("another conversation's final assistant message painted %d message(s)", painted.Load())
	}
	require.NotZero(t, persisted(), "the outcome must still be persisted to its own session")

	// The viewed conversation's outcome paints: reasoning, its done marker and
	// the final assistant message.
	outcome("sess-A")
	if painted.Load() != 3 {
		t.Fatalf("the viewed conversation's outcome must paint three messages, got %d", painted.Load())
	}
}

// The approval slot is per conversation: a gate raised while another
// conversation is on screen stays on that conversation's own key, so it
// never displaces the conversation on screen's approval, and switching back
// finds it again (plan 469).
func TestPendingApprovalIsKeptPerConversation(t *testing.T) {
	s := &ChatSession{
		cards:      testStepCards,
		Env:        &process.Environment{Root: t.TempDir(), Deps: &run.Deps{}},
		tuiControl: run.NewController(),
	}
	s.SetViewingSession("s2")

	s.setPendingApproval(&chatApprovalResume{ActionID: "act-1", RunID: "run-1", SessionID: "s1"})
	s.setPendingApproval(&chatApprovalResume{ActionID: "act-2", RunID: "run-2", SessionID: "s2"})

	// The conversation on screen keeps its own approval.
	pending := s.peekPendingApproval()
	require.NotNil(t, pending, "the conversation on screen owes an approval answer")
	require.Equal(t, "act-2", pending.ActionID)
	require.True(t, s.hasPendingToolApproval())

	// The conversation the user left keeps its own, on its own key.
	other := s.pendingApprovalFor("s1")
	require.NotNil(t, other, "the background conversation owes an approval answer")
	require.Equal(t, "act-1", other.ActionID)

	// Switching back finds it again.
	s.SetViewingSession("s1")
	back := s.peekPendingApproval()
	require.NotNil(t, back)
	require.Equal(t, "act-1", back.ActionID)

	// Answering one conversation's gate leaves the other's alone.
	taken := s.takePendingApprovalForAction("act-1")
	require.NotNil(t, taken)
	require.Equal(t, "s1", taken.SessionID)
	require.Nil(t, s.pendingApprovalFor("s1"))
	require.NotNil(t, s.pendingApprovalFor("s2"))

	// Clearing one conversation's gate leaves the other's alone too.
	s.clearPendingApproval("s1")
	require.Nil(t, s.pendingApprovalFor("s1"))
	require.NotNil(t, s.pendingApprovalFor("s2"))
}

// A gate whose run already reached a terminal state cannot be resumed. The
// wait row and the run row disagree about the run's fate, which means the
// gate was closed elsewhere — a peer stop, a cancel — and the record left in
// memory is stale. Resuming it would rebuild a controller entry for a
// cancelled run and execute the parked call after the fact.
func TestAStaleGateCannotResumeATerminalRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err, "open state")
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"), "ensure the session")
	runs := &state.RunStore{DB: db}
	stopped, err := runs.CreateRun(ctx, "s1", "do it")
	require.NoError(t, err, "create the run")
	require.NoError(t, runs.SetStatus(ctx, stopped.ID, state.RunStatusCancelled), "cancel the run")

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "act-1", RunID: stopped.ID, SessionID: "s1"})

	require.Nil(t, cs.takePendingApprovalForAction("act-1"),
		"a stale gate must not resume a run that already ended")
	_, ok := cs.tuiController().Get(stopped.ID)
	require.False(t, ok, "the controller must not rebuild an entry for the cancelled run")
}

// A subagent's parallel memory-evidence batch draws no card in this product:
// the step hook hands the loop a private signal the recall refresh consumes,
// while a parallel shell batch and the batch-start phase emit nothing at all.
func TestSubagentParallelMemoryEvidenceSignalsWithoutCard(t *testing.T) {
	ctx := context.Background()
	s, runner, _, runID, restore := newAuditHookEnv(t)
	defer restore()

	var mu sync.Mutex
	var got []any
	s.PrependUINotify(func(msg any) {
		mu.Lock()
		got = append(got, msg)
		mu.Unlock()
	})
	hook := runner.Tools().StepHook()
	require.NotNil(t, hook)
	s.SetViewingSession("sess-B")
	subagentCtx := tool.WithHookAgentID(tool.WithRunID(llm.WithAgentSessionID(ctx, "sess-B"), runID), "task-42")

	hook(subagentCtx, tool.StepEvent{Kind: tool.StepKindToolParallelStarted, StepID: "b0", ToolName: "memories_search"})
	hook(subagentCtx, tool.StepEvent{Kind: tool.StepKindToolParallelCompleted, StepID: "b1", ToolName: "shell",
		Output: map[string]any{"summary": "Ran 2 shell", "count": 2, "items": []string{"a", "b"}, "failed": 0}})
	hook(subagentCtx, tool.StepEvent{Kind: tool.StepKindToolParallelCompleted, StepID: "b2", ToolName: "memories_search",
		Output: map[string]any{"summary": "Searched memories 2×", "count": 2, "items": []string{"a", "b"}, "failed": 0}})
	waitForQueuedNotifications(t, s)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, got, 1, "only the memory-evidence batch signals the loop; no cards are drawn")
	sig, ok := got[0].(subagentMemoryEvidenceMsg)
	require.True(t, ok, "the loop gets the private evidence signal, got %T", got[0])
	require.Equal(t, "memories_search", sig.ToolName)
}

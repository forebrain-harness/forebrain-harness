package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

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

// This file starts the P0-6/P0-7 characterization suite the refactor plan
// (docs/plan/TUI_FIRST_REFACTOR_TASKS.md) calls for: a golden record of TUI turn
// behavior — persisted transcript, run/step rows, and canonical events, in
// order — so later work that dissolves ChatSession (P4-P7) has a regression
// net. It captures ScenarioResult (pkg/testutil) after driving one real turn
// through ChatSession.DispatchSurfaceTurn, the actual production entry point
// (turn.Service.Submit exists but is not yet wired into it — see
// docs/plan/TUI_FIRST_REFACTOR_PROGRESS.md §4.1). The golden is expressed as direct
// assertions on the captured structure rather than a serialized fixture file,
// because run/session IDs and timestamps are non-deterministic per run and a
// byte-diff golden would need its own normalization layer to be worth having;
// asserting the transcript/event shape directly is the same "stable,
// comparable structure" P0-6 asks for without that extra machinery.

// scriptedLLM returns one fixed assistant message and never calls a tool,
// standing in for a real provider so these tests need no network access or
// credentials. Every wrapping layer Runner.Load applies around it (tool
// visibility, tool orchestration, usage accounting, ...) still runs for real.
type scriptedLLM struct {
	text string
}

func (m scriptedLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.text)})
	return &llm.Result{Message: &msg}, nil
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

// notifiedRecorder collects ChatSession.notifyUI callbacks safely across
// goroutines. notifyUI queues onto ChatSession's own background dispatcher
// goroutine (enqueueUINotification/runUINotificationDispatcher) rather than
// calling the sink inline — confirmed with -race, which caught this file's
// first version of TestCharacterizationStreamingAssistantAndReasoning
// reading a plain unsynchronized slice the dispatcher goroutine was still
// writing to after DispatchSurfaceTurn had already returned.
// awaitResumeClaimed waits until no run of sessionID is parked on an approval
// any more: an approval resume that runs outside the surface's synchronous
// execution context acquires the conversation's Foreground slot on a
// lifecycle-bound goroutine first (plan 522 A2), so its ClaimResume and
// SetStatusRunning land asynchronously.
func awaitResumeClaimed(t *testing.T, cs *ChatSession, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		waiting, err := cs.runSvc().FirstWaitingRunIDForSession(context.Background(), sessionID)
		if err == nil && strings.TrimSpace(waiting) == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run of %s never left waiting_action after the resume decision: %q", sessionID, waiting)
		}
		time.Sleep(5 * time.Millisecond)
	}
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
	other := &state.RunStore{DB: s.Env.SQL, Owner: "another-process"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	_, err = other.CreateRun(ctx, sessionID, "the other surface's turn")
	require.NoError(t, err)

	err = s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sessionID, Channel: "tui", UserText: "hello"})
	require.ErrorIs(t, err, state.ErrSessionBusy)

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
	if got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs[0].Status = %q, want %q", got.Runs[0].Status, state.RunStatusDone)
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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

	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
	if _, ok := state.ParseReasoningTiming(got.Messages[1].PartsJSON); !ok {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: results})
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
	if len(got.Actions) != 1 || got.Actions[0].Status != state.ActionPending {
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	if got.Actions[0].Status != state.ActionApproved {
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
	if got.Actions[0].Status != state.ActionDenied {
		t.Fatalf("Actions[0].Status = %q, want denied", got.Actions[0].Status)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	if got.Actions[0].Status != state.ActionCancelled {
		t.Fatalf("Actions[0].Status = %q, want cancelled", got.Actions[0].Status)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusCancelled {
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
	display, ok := state.ParseToolDisplayPart(answer.PartsJSON)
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

// TestCharacterizationApprovalRememberToLocalSettings covers P0-8's "remember
// to local settings" scenario: approving with a PermissionUpdate that grants
// the exact escalated shell command persists a local_settings.json rule, and
// a second, independent turn that issues the identical tool call in the same
// session runs it directly — no second approval wait — because the grant
// this run created now covers it.
func TestCharacterizationApprovalRememberToLocalSettings(t *testing.T) {
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it: hi")})
	s, sessionID, actionID := newApprovalPendingSession(t, &llm.Result{Message: &finalMsg})

	decision := turn.ToolApprovalDecision{
		Approved: true,
		Update: &safety.PermissionUpdate{
			Type:        safety.UpdateAddRules,
			Destination: safety.DestinationLocalSettings,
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
	if len(first.Runs) != 1 || first.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("first run = %+v, want completed", first.Runs)
	}

	if _, err := os.Stat(filepath.Join(s.home(), "workspace", "state", "permissions", "local_settings.json")); err != nil {
		t.Fatalf("expected persisted local settings file: %v", err)
	}
	if d := s.runner().EvaluatePermission("Bash", "echo hi"); d.Behavior != safety.BehaviorAllow || d.Matched == nil || d.BypassSandbox {
		t.Fatalf("runner does not trust the just-granted command: %+v", d)
	}

	// Second, independent turn: same shell call, new sequencedLLM (the first is
	// exhausted), same session. The persisted local rule covers the ordinary
	// call, so it must run straight through — no second approval wait. An
	// explicit escalation still has to ask, which the run tests cover.
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe again",
		"sandbox_permissions": "use_default", "justification": "characterization test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	secondFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Ran it again: hi")})
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
	restartedRunner := &run.Runner{Deps: (&run.Deps{Home: original.home(), AgentName: "main", Actions: original.actionSvc(), SessionStore: original.sessStore(), RunRT: original.runSvc(), ProjectRoot: original.home()}).WithConfig(original.runner().Config()), FileResolver: run.PathResolver{}}
	// A restarted process rebuilds its Environment too, so the resumed run
	// executes through a new executor over the same persisted store. Without
	// one, Submit has nothing to run and the resumed run never leaves
	// "running".
	restartedEnv := (&process.Environment{
		Deps: &run.Deps{
			Home: original.home(),

			RunRT:        original.runSvc(),
			SessionStore: original.sessStore(),
			Actions:      original.actionSvc(),
		},
		Root:       original.home(),
		SQL:        original.sqlDB(),
		ConfigPath: filepath.Join(original.home(), "forebrain.yaml"),
		Runner:     restartedRunner,
		Control:    run.NewController(),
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
	restoreLLM := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{{Message: &finalMsg}}})
	t.Cleanup(restoreLLM)
	if err := restarted.runner().Load(); err != nil {
		t.Fatalf("restarted Runner.Load: %v", err)
	}

	decideApproval(t, restarted, sessionID, actionID, turn.ToolApprovalDecision{Approved: true})

	got := awaitResumedRun(t, restarted, sessionID)
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none: the restarted session must resume and clear the wait", got.Waits)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	if got.Actions[0].Status != state.ActionApproved {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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

	answerJSON, err := json.Marshal(state.AskAnswer{Answers: []state.AskAnswerItem{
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 completed run", got.Runs)
	}
	if got.Actions[0].Status != state.ActionAnswered {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
	if len(afterEnter.Runs) != 1 || afterEnter.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs after enter = %+v, want exactly 1 completed run", afterEnter.Runs)
	}
	if modeState, gerr := state.Get(s.runner().StateRoot(), sessionID); gerr != nil || modeState.Mode != state.ModePlan {
		t.Fatalf("session mode = %+v (err=%v), want plan", modeState, gerr)
	}

	// Second turn: exit_plan_mode, approved with ClearContext.
	exitFinal := llm.AssistantMessage([]llm.ContentPart{llm.Text("Exited plan mode; implementing now.")})
	restore2 := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
		if a.Status == state.ActionPending && a.Kind == "exit_plan_mode" {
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
	if modeState, gerr := state.Get(s.runner().StateRoot(), sessionID); gerr != nil || modeState.Mode == state.ModePlan {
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
	if got.Runs[0].Status != state.RunStatusCancelled {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusCancelled {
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusCancelled {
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

// erroringStreamingLLM emits deltas through the stream sink like a real
// provider response in progress, then fails with a plain transport-style
// error instead of returning a result — standing in for a dropped
// connection or provider 5xx mid-stream, as opposed to a user-initiated
// cancel (ctx.Err()) which the earlier scenarios cover separately.
type erroringStreamingLLM struct {
	deltas []string
	err    error
}

func (m erroringStreamingLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	sink := llm.StreamSinkFrom(ctx)
	for _, d := range m.deltas {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta(d)
		}
	}
	return nil, m.err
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusFailed {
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusFailed {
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

// steerInjectingLLM replays scripted results like sequencedLLM, but calls
// onCall synchronously before returning each result — used to enqueue a
// steer (or follow-up) while the run is genuinely active and mid-turn, the
// same way a real user pressing enter on a follow-up message while the
// agent is still working would race against the in-flight model call.
type steerInjectingLLM struct {
	mu      sync.Mutex
	calls   int
	results []*llm.Result
	onCall  func(callIndex int)
}

func (m *steerInjectingLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	idx := m.calls
	m.calls++
	m.mu.Unlock()
	if m.onCall != nil {
		m.onCall(idx)
	}
	if idx >= len(m.results) {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg}, nil
	}
	return m.results[idx], nil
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
		for !s.SurfaceInputQueue(sessionID).Steer(run.Input{Parts: []llm.ContentPart{llm.Text("also check the logs")}}) {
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
		for !s.SurfaceInputQueue(sessionID).Steer(run.Input{Parts: []llm.ContentPart{llm.Text("never mind, ignore this")}}) {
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
			for !s.SurfaceInputQueue(sessionID).Steer(run.Input{Parts: []llm.ContentPart{llm.Text("also check disk space")}}) {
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

	restore := run.SetLLMOverrideForTest(llmDouble)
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
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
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
		if a.Status != state.ActionApproved {
			t.Fatalf("Actions[%d].Status = %q, want approved", i, a.Status)
		}
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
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

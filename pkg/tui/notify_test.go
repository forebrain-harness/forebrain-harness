package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestSessionOutputRatePublishRunEvent(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	defer s.Close()
	got := make(chan any, 4)
	s.PrependUINotify(func(msg any) { got <- msg })

	err := s.publishRunEvent(context.Background(), event.NewRunEvent("evt-rate-1", "run-1", "session-1", event.RunEventSessionRate, event.SessionRatePayload{
		CompletionTokens: 100, LLMMs: 5435, OutputTokensPerSecond: 18.4,
	}, time.Now()))
	require.NoError(t, err)

	select {
	case raw := <-got:
		m, ok := raw.(SessionRateUpdatedMsg)
		require.True(t, ok, "message = %#v", raw)
		require.Equal(t, "run-1", m.RunID)
		require.Equal(t, 18.4, m.Rate)
	case <-time.After(2 * time.Second):
		t.Fatal("session rate message was not delivered")
	}

	// A zero or negative reading is no reading and publishes nothing.
	err = s.publishRunEvent(context.Background(), event.NewRunEvent("evt-rate-0", "run-1", "session-1", event.RunEventSessionRate, event.SessionRatePayload{
		CompletionTokens: 10, LLMMs: 5000, OutputTokensPerSecond: 0,
	}, time.Now()))
	require.NoError(t, err)
	select {
	case msg := <-got:
		t.Fatalf("unexpected message for zero rate: %#v", msg)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSubagentOutputRatePublishRunEvent(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	defer s.Close()
	got := make(chan any, 4)
	s.PrependUINotify(func(msg any) { got <- msg })

	err := s.publishRunEvent(context.Background(), event.NewRunEvent("evt-sub-rate-1", "run-child", "session-1", event.RunEventSubagentRate, event.SubagentRatePayload{
		AgentID: "subagent-x", CompletionTokens: 100, LLMMs: 5435, OutputTokensPerSecond: 18.4,
	}, time.Now()))
	require.NoError(t, err)

	select {
	case raw := <-got:
		m, ok := raw.(SubagentRateUpdatedMsg)
		require.True(t, ok, "message = %#v", raw)
		require.Equal(t, "subagent-x", m.AgentID)
		require.Equal(t, "run-child", m.RunID)
		require.Equal(t, 18.4, m.Rate)
	case <-time.After(2 * time.Second):
		t.Fatal("subagent rate message was not delivered")
	}

	// A reading without an agent cannot be routed to any subagent view.
	err = s.publishRunEvent(context.Background(), event.NewRunEvent("evt-sub-rate-2", "run-child", "session-1", event.RunEventSubagentRate, event.SubagentRatePayload{
		CompletionTokens: 100, LLMMs: 5435, OutputTokensPerSecond: 18.4,
	}, time.Now()))
	require.NoError(t, err)
	select {
	case msg := <-got:
		t.Fatalf("unexpected message for agentless subagent rate: %#v", msg)
	case <-time.After(100 * time.Millisecond):
	}
}

// mcpFailureRecord is one server's failed startup as the registry reports it.
func mcpFailureRecord(name, text string) mcp.ServerRecord {
	return mcp.ServerRecord{
		Name:       name,
		Transport:  "stdio",
		ConnStatus: mcp.ConnStatusError,
		Error:      text,
	}
}

// TestMCPStartupErrorEventCarriesTheIdentityAndTheOriginalText pins the durable
// record of one server's startup failure: what it is about, what to show, and
// the identity that makes a repeat recognizable.
func TestMCPStartupErrorEventCarriesTheIdentityAndTheOriginalText(t *testing.T) {
	const generation = "abc123def456"
	evt := mcpStartupErrorEvent("s1", generation, mcpFailureRecord("docs", "spawn npx: executable file not found in $PATH"), time.Now())

	if evt.Type != event.RunEventTurnError {
		t.Fatalf("type = %q, want the canonical turn-error type", evt.Type)
	}
	if evt.SessionID != "s1" {
		t.Fatalf("session = %q", evt.SessionID)
	}
	if evt.RunID != "" {
		t.Fatalf("run id = %q, want none: no run failed, a server did", evt.RunID)
	}
	if want := mcpFailureEventID("docs", "spawn npx: executable file not found in $PATH"); evt.ID != want {
		t.Fatalf("event id = %q, want the derived, stable identity %q", evt.ID, want)
	}
	var payload event.TurnErrorPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Title != "mcp docs" {
		t.Fatalf("title = %q, want the server named", payload.Title)
	}
	if payload.Source != event.MCPStartupErrorSource {
		t.Fatalf("source = %q", payload.Source)
	}
	if payload.Server != "docs" || payload.Generation != generation {
		t.Fatalf("payload = %+v, want the server and generation", payload)
	}
	// The underlying text is kept verbatim: it is the only copy that came from
	// the server, and a paraphrase would lose the detail a reader needs.
	if payload.Error != "spawn npx: executable file not found in $PATH" {
		t.Fatalf("error text = %q, want the server's own words", payload.Error)
	}

	// One failure per server and text per conversation: the same words repeat
	// their identity across generations (a relaunch or resume starts MCP again
	// and fails the same way), different words are a new record.
	same := mcpStartupErrorEvent("s1", "999999", mcpFailureRecord("docs", "spawn npx: executable file not found in $PATH"), time.Now())
	if same.ID != evt.ID {
		t.Fatalf("the same failure in a new generation must keep its identity: %q vs %q", same.ID, evt.ID)
	}
	different := mcpStartupErrorEvent("s1", generation, mcpFailureRecord("docs", "boom"), time.Now())
	if different.ID == evt.ID {
		t.Fatal("a failure with other words must be a new record")
	}
}

// TestMCPStartupFailureIsStoredOnceAndShownOnce pins both halves of the failure
// path where they meet: the event reaches the session's log, the UI sees it with
// its heading and its original text, and a producer that reports the same failure
// again neither stores nor shows it twice.
//
// The second half is what a resubscribing surface does: it replays the current
// snapshot, so without a store-level identity the transcript would grow a second
// error block for one failure every time the user switched away and back.
func TestMCPStartupFailureIsStoredOnceAndShownOnce(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, RunSvc: runs}.session()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))

	var shown []NewMessageMsg
	session.PrependUINotify(func(m any) {
		if msg, ok := m.(NewMessageMsg); ok && msg.Msg.Kind == MsgKindError {
			shown = append(shown, msg)
		}
	})

	if err := session.publishRunEvent(ctx, mcpStartupErrorEvent("s1", "gen-1", mcpFailureRecord("docs", "connection refused"), time.Now())); err != nil {
		t.Fatalf("publish: %v", err)
	}
	waitForQueuedNotifications(t, session)

	first, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 50)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(first.Events) != 1 {
		t.Fatalf("stored events = %d, want 1", len(first.Events))
	}
	if got := len(shown); got != 1 {
		t.Fatalf("shown errors = %d, want 1", got)
	}
	// In the log before it is on screen: the ordering the transcript depends on
	// (a resumed session must show what the live one showed).
	if shown[0].Msg.Title != "mcp docs" {
		t.Fatalf("live heading = %q, want the server named", shown[0].Msg.Title)
	}
	if shown[0].Msg.Content != "connection refused" {
		t.Fatalf("live body = %q, want the original text", shown[0].Msg.Content)
	}

	// The same failure, reported again: nothing new is stored and nothing is
	// shown twice.
	if err := session.publishRunEvent(ctx, mcpStartupErrorEvent("s1", "gen-1", mcpFailureRecord("docs", "connection refused"), time.Now())); err != nil {
		t.Fatalf("re-publish: %v", err)
	}
	waitForQueuedNotifications(t, session)
	after, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 50)
	if err != nil {
		t.Fatalf("list events after repeat: %v", err)
	}
	if len(after.Events) != 1 {
		t.Fatalf("a repeated failure stored %d events, want 1", len(after.Events))
	}
	if got := len(shown); got != 1 {
		t.Fatalf("a repeated failure was shown %d times, want once", got)
	}

	// Two servers failing at once are two independent records, and a retry that
	// fails with other words adds its own.
	if err := session.publishRunEvent(ctx, mcpStartupErrorEvent("s1", "gen-1", mcpFailureRecord("slow", "startup timed out after 30s: context deadline exceeded"), time.Now())); err != nil {
		t.Fatalf("publish other server: %v", err)
	}
	if err := session.publishRunEvent(ctx, mcpStartupErrorEvent("s1", "gen-2", mcpFailureRecord("docs", "connection reset"), time.Now())); err != nil {
		t.Fatalf("publish next generation: %v", err)
	}
	waitForQueuedNotifications(t, session)
	final, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 50)
	if err != nil {
		t.Fatalf("list events final: %v", err)
	}
	if len(final.Events) != 3 {
		t.Fatalf("stored events = %d, want three independent records", len(final.Events))
	}
}

// TestStoredMCPFailureReplaysWithItsHeadingAndText pins the resume half: the
// block a resumed session draws is the one the live session showed, heading and
// original text included, and it comes from the event rather than being
// re-derived from anything that may no longer exist.
func TestStoredMCPFailureReplaysWithItsHeadingAndText(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, RunSvc: runs}.session()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))

	evt := mcpStartupErrorEvent("s1", "gen-1", mcpFailureRecord("docs", "spawn npx: executable file not found in $PATH"), time.Now())
	if err := session.publishRunEvent(ctx, evt); err != nil {
		t.Fatalf("publish: %v", err)
	}
	stored, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 50)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(stored.Events) != 1 {
		t.Fatalf("stored events = %d, want 1", len(stored.Events))
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	reducer := &Reducer{}
	if count := replayTimelineWithReducer(renderer, nil, toRunEvents(stored.Events), reducer, nil, testStepCards); count != 1 {
		t.Fatalf("replayed records = %d, want the failure alone", count)
	}
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("replayed blocks = %d, want the failure alone", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if frame.Kind != FrameError {
		t.Fatalf("replayed frame kind = %q, want an error block", frame.Kind)
	}
	if frame.Title != "mcp docs" {
		t.Fatalf("replayed heading = %q, want the server named", frame.Title)
	}
	if frame.Content != "spawn npx: executable file not found in $PATH" {
		t.Fatalf("replayed body = %q, want the original text", frame.Content)
	}
}

// TestMCPStartupFailureBeforeTheSessionExistsIsShownButNotStored pins D16: a
// startup failure observed before the conversation exists has no session to
// belong to, so it is drawn for the user and written nowhere; the same failure
// once the session exists is recorded.
func TestMCPStartupFailureBeforeTheSessionExistsIsShownButNotStored(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	sessions := state.NewSessionStore(db, "main")
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()

	shown := make(chan NewMessageMsg, 4)
	session.PrependUINotify(func(m any) {
		if msg, ok := m.(NewMessageMsg); ok && msg.Msg.Kind == MsgKindError {
			shown <- msg
		}
	})

	beforeSession := run.MCPSnapshot{Generation: "gen-1", Servers: []mcp.ServerRecord{mcpFailureRecord("docs", "connection refused")}}
	session.recordMCPStartupFailures("ghost", beforeSession)

	got := requireUIMessage(t, shown)
	require.Equal(t, "mcp docs", got.Msg.Title)
	require.Equal(t, "connection refused", got.Msg.Content)

	ghost, err := runs.ListSessionEvents(ctx, "ghost", 0, 0, 50)
	require.NoError(t, err)
	require.Empty(t, ghost.Events, "a failure from before the session existed belongs to no history")

	// The same failure once the conversation exists is recorded.
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	session.recordMCPStartupFailures("s1", run.MCPSnapshot{
		Generation: "gen-2",
		Servers:    []mcp.ServerRecord{mcpFailureRecord("docs", "connection refused")},
	})
	require.Eventually(t, func() bool {
		page, listErr := runs.ListSessionEvents(ctx, "s1", 0, 0, 50)
		return listErr == nil && len(page.Events) == 1
	}, time.Second, 10*time.Millisecond)
}

// TestMCPStartupFailureBeforeTheSessionExistsIsShownOnceAndItsRecordPaintsNoSecondCopy
// pins the pre-session window against redelivery: the MCP subscription replays
// its snapshot on every registry transition, when the generation settles, and
// again on every later Load, and with no session row the store cannot
// arbitrate — so the surface's own once-memory is what keeps one failure to
// one card. The record that lands when the conversation finally starts is
// stored but never repainted on top of the card already on screen, which keeps
// live and replay at one card each.
func TestMCPStartupFailureBeforeTheSessionExistsIsShownOnceAndItsRecordPaintsNoSecondCopy(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	sessions := state.NewSessionStore(db, "main")
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()

	shown := make(chan NewMessageMsg, 4)
	session.PrependUINotify(func(m any) {
		if msg, ok := m.(NewMessageMsg); ok && msg.Msg.Kind == MsgKindError {
			shown <- msg
		}
	})
	cardWaiting := func() bool {
		select {
		case <-shown:
			return true
		default:
			return false
		}
	}

	// The failure observed before the conversation exists: drawn once.
	failed := run.MCPSnapshot{
		Generation: "gen-1",
		Servers:    []mcp.ServerRecord{mcpFailureRecord("docs", "connection refused")},
	}
	session.recordMCPStartupFailures("ghost", failed)
	got := requireUIMessage(t, shown)
	require.Equal(t, "mcp docs", got.Msg.Title)
	require.Equal(t, "connection refused", got.Msg.Content)

	// The same snapshot delivered twice more — a registry transition, the
	// settle, a later Load's replay — paints no second copy, and the fact is
	// still stored nowhere (the conversation has not started).
	session.recordMCPStartupFailures("ghost", failed)
	session.recordMCPStartupFailures("ghost", failed)
	require.Never(t, cardWaiting, 300*time.Millisecond, 10*time.Millisecond)
	stored, err := runs.ListSessionEvents(ctx, "ghost", 0, 0, 50)
	require.NoError(t, err)
	require.Empty(t, stored.Events, "a pre-session failure belongs to no history")

	// The conversation starts (a first /model or first message Ensures the
	// row): the next redelivery records the fact exactly once and paints no
	// second card over the one already shown.
	require.NoError(t, sessions.Ensure(ctx, "ghost", "ghost"))
	session.recordMCPStartupFailures("ghost", failed)
	require.Eventually(t, func() bool {
		page, listErr := runs.ListSessionEvents(ctx, "ghost", 0, 0, 50)
		return listErr == nil && len(page.Events) == 1
	}, time.Second, 10*time.Millisecond)
	page, err := runs.ListSessionEvents(ctx, "ghost", 0, 0, 50)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	require.Equal(t, mcpFailureEventID("docs", "connection refused"), page.Events[0].ID)
	require.Never(t, cardWaiting, 300*time.Millisecond, 10*time.Millisecond)
}

// TestCancelledServerStartupIsNotAFailure pins that a server the operator
// skipped stays out of the transcript's error path: nothing failed, so there is
// nothing to report as one, and no frame is written for it.
func TestCancelledServerStartupIsNotAFailure(t *testing.T) {
	skipped := mcp.ServerRecord{Name: "optional", Transport: "stdio", ConnStatus: mcp.ConnStatusCancelled}
	if skipped.ConnStatus == mcp.ConnStatusError {
		t.Fatal("cancelled must not be an error state")
	}
	// A cancelled record carries no error text, which is what the watch keys on
	// in addition to the state: nothing failed, so nothing is recorded.
	if strings.TrimSpace(skipped.Error) != "" {
		t.Fatalf("a cancelled record carries error text: %q", skipped.Error)
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	reducer := &Reducer{}
	evt := event.RunEvent{Type: event.RunEventTurnError, Payload: json.RawMessage(`{"source":"mcp","server":"optional","generation":"g"}`)}
	if frames := replayTurnErrorEventFrames(evt); len(frames) != 0 {
		t.Fatalf("a payload with no text produced frames: %+v", frames)
	}
	if count := replayTimelineWithReducer(renderer, nil, []event.RunEvent{evt}, reducer, nil, testStepCards); count != 0 {
		t.Fatalf("a payload with no text replayed %d records", count)
	}
	if len(renderer.vm.blocks) != 0 {
		t.Fatalf("a payload with no text drew %d blocks", len(renderer.vm.blocks))
	}
}

// TestMCPFailureBelongsToTheConversationThatSawItsGenerationStart pins the
// attribution rule: a generation belongs to the Runner, so the conversation that
// saw it start owns its failures, and a conversation the user switches to
// afterwards records nothing — while still seeing the state on the status line.
// Without it a session switch replayed the standing failure into the new
// conversation's log and painted it there, which is how one failure became two
// cards under a resumed transcript.
func TestMCPFailureBelongsToTheConversationThatSawItsGenerationStart(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	sessions := state.NewSessionStore(db, "main")
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()
	require.NoError(t, sessions.Ensure(ctx, "a", "a"))
	require.NoError(t, sessions.Ensure(ctx, "b", "b"))

	var shown []NewMessageMsg
	session.PrependUINotify(func(m any) {
		if msg, ok := m.(NewMessageMsg); ok && msg.Msg.Kind == MsgKindError {
			shown = append(shown, msg)
		}
	})

	failed := run.MCPSnapshot{
		Generation: "gen-1",
		Servers:    []mcp.ServerRecord{mcpFailureRecord("docs", "connection refused")},
	}
	// The conversation that saw the generation start owns it.
	session.claimMCPGenerationOwner("a", "gen-1")
	session.recordMCPStartupFailures("a", failed)
	require.Eventually(t, func() bool {
		page, listErr := runs.ListSessionEvents(ctx, "a", 0, 0, 50)
		return listErr == nil && len(page.Events) == 1
	}, time.Second, 10*time.Millisecond)

	// Switching away and being told the same standing failure records nothing:
	// the fact belongs to "a", and "b"'s history may not claim it.
	session.recordMCPStartupFailures("b", failed)
	waitForQueuedNotifications(t, session)
	foreign, err := runs.ListSessionEvents(ctx, "b", 0, 0, 50)
	require.NoError(t, err)
	require.Empty(t, foreign.Events, "a standing failure belongs to the conversation that saw it start")
	require.Len(t, shown, 1, "the card is painted for its owner only")
	require.Equal(t, "mcp docs", shown[0].Msg.Title)
}

// TestNewMCPGenerationBelongsToWhoeverSeesItStart covers the other half: a new
// generation is a new fact about the Runner, so the conversation open when it
// starts owns it, and the earlier generation's owner keeps what it already has.
func TestNewMCPGenerationBelongsToWhoeverSeesItStart(t *testing.T) {
	session := sessionEnv{Home: t.TempDir()}.session()
	require.Equal(t, "a", session.claimMCPGenerationOwner("a", "gen-1"))
	require.Equal(t, "b", session.claimMCPGenerationOwner("b", "gen-2"))
	// A late delivery of the older generation does not take ownership back.
	require.Equal(t, "a", session.claimMCPGenerationOwner("b", "gen-1"))
}

// TestOneErrorCardPerScreenWhenLiveAndReplayBothDrawIt pins the drawing rule: one
// error event is one card per screen, whichever path asks for it first, and a
// reset screen may draw it again (a replay must be able to rebuild the history
// it owns).
func TestOneErrorCardPerScreenWhenLiveAndReplayBothDrawIt(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	evt := event.RunEvent{
		ID:       mcpFailureEventID("docs", "connection refused"),
		Sequence: 1,
		Type:     event.RunEventTurnError,
		Payload:  json.RawMessage(`{"error":"connection refused","title":"mcp docs","source":"mcp"}`),
	}

	// The live path paints first.
	renderer.RenderFrame(Frame{Kind: FrameError, Title: "mcp docs", Content: "connection refused", EventID: evt.ID, Final: true})
	require.Len(t, renderer.vm.blocks, 1)

	// The replay of the same event draws nothing more.
	require.Equal(t, 1, replayTimelineWithWorkers(renderer, nil, []event.RunEvent{evt}, &Reducer{}, nil, nil, testStepCards))
	require.Len(t, renderer.vm.blocks, 1, "the same card was painted twice on one screen")
	require.Equal(t, "connection refused", renderer.vm.blocks[0].frame.Content)

	// A fresh screen must be able to show it again, or a resumed conversation
	// would lose the failures in its history.
	renderer.ViewportResetSession()
	require.Equal(t, 1, replayTimelineWithWorkers(renderer, nil, []event.RunEvent{evt}, &Reducer{}, nil, nil, testStepCards))
	require.Len(t, renderer.vm.blocks, 1)
	require.Equal(t, evt.ID, renderer.vm.blocks[0].frame.EventID)
}

// TestReplayStampsItsCardsWithTheEventIdentity guards the seam itself: every
// card a replay rebuilds from an event carries that event's id, which is what
// makes the live copy and the replayed copy recognizable as one card.
func TestReplayStampsItsCardsWithTheEventIdentity(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	evt := event.RunEvent{
		ID:       mcpFailureEventID("docs", "spawn npx: executable file not found in $PATH"),
		Sequence: 1,
		Type:     event.RunEventTurnError,
		Payload:  json.RawMessage(`{"error":"spawn npx: executable file not found in $PATH","title":"mcp docs","source":"mcp"}`),
	}
	require.Equal(t, 1, replayTimelineWithWorkers(renderer, nil, []event.RunEvent{evt}, &Reducer{}, nil, nil, testStepCards))
	require.Len(t, renderer.vm.blocks, 1)
	require.Equal(t, evt.ID, renderer.vm.blocks[0].frame.EventID)
}

// TestReplayReplacesTheScreenInsteadOfAppendingToIt pins the replay contract:
// what a replay draws is the whole screen, not an addition to it. /resume only
// looked right because switchStreamSession cleared the screen first; /rewind has
// no such caller, so it pasted the whole transcript on top of the one already
// there.
func TestReplayReplacesTheScreenInsteadOfAppendingToIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	_, err = sessions.Append(ctx, "s1", "assistant", "an answer stored before the rewind")
	require.NoError(t, err)

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.viewportMode = true
	renderer.RenderFrame(Frame{Kind: FrameTool, Title: "read_file", Content: "stale screen content", Final: true})

	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	resets := 0
	cmds.resetScreen = func() {
		resets++
		renderer.ViewportResetSession()
	}
	cmds.replaySession("s1", nil)
	require.Equal(t, 1, resets, "a replay must take over the screen")

	for _, block := range renderer.vm.blocks {
		require.NotContains(t, block.frame.Content, "stale screen content",
			"the replay appended to the old screen instead of replacing it")
	}
	replayed := false
	for _, block := range renderer.vm.blocks {
		if strings.Contains(block.frame.Content, "an answer stored before the rewind") {
			replayed = true
		}
	}
	require.True(t, replayed, "the replay did not draw the stored conversation: %+v", renderer.vm.blocks)

	// A second replay of the same session (the /rewind shape) must not double it.
	before := len(renderer.vm.blocks)
	cmds.replaySession("s1", nil)
	require.Equal(t, before, len(renderer.vm.blocks), "a second replay appended a second copy")
}

// TestReplayToleratesAnUnwiredReset pins the non-terminal path: a controller
// assembled without a screen to reset (tests, embeds) must still replay.
func TestReplayToleratesAnUnwiredReset(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: &state.RunStore{DB: db}}.session()
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	_, err = sessions.Append(ctx, "s1", "assistant", "an answer")
	require.NoError(t, err)

	var out bytes.Buffer
	cmds := newCommandController(session, NewRenderer(&out, &out), &stubSelector{}, nil, "")
	cmds.replaySession("s1", nil)
}

// TestMCPStartupStatusLineNamesTheServersAndOnlyPromisesWhatEscapeCanDo pins the
// status line's content: how far along the startup is, which servers are still
// connecting, and the skip hint only when there is an optional server left to
// skip.
func TestMCPStartupStatusLineNamesTheServersAndOnlyPromisesWhatEscapeCanDo(t *testing.T) {
	started := time.Now().Add(-3 * time.Second)
	connecting := func(name string, required bool) mcp.ServerRecord {
		return mcp.ServerRecord{Name: name, ConnStatus: mcp.ConnStatusConnecting, Required: required}
	}

	// Two optional servers in flight: both are named, and the skip is offered.
	progress := run.MCPStartupProgress{Total: 3, InFlight: 2, OptionalInFlight: 2, Connected: 1, StartedAt: started}
	line := mcpStartupStatusText(progress, run.MCPSnapshot{Servers: []mcp.ServerRecord{
		{Name: "done", ConnStatus: mcp.ConnStatusConnected},
		connecting("docs", false),
		connecting("slow", false),
	}})
	for _, want := range []string{"mcp 1/3", "connecting docs, slow", "esc to skip"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q is missing %q", line, want)
		}
	}

	// Only a required server left: it is still named, and the skip hint is gone
	// because Escape cannot do it.
	requiredOnly := run.MCPStartupProgress{Total: 2, InFlight: 1, RequiredInFlight: 1, Connected: 1, StartedAt: started}
	line = mcpStartupStatusText(requiredOnly, run.MCPSnapshot{Servers: []mcp.ServerRecord{
		{Name: "done", ConnStatus: mcp.ConnStatusConnected},
		connecting("needed", true),
	}})
	if !strings.Contains(line, "connecting needed") {
		t.Fatalf("line %q must name the required server still connecting", line)
	}
	if strings.Contains(line, "esc to skip") {
		t.Fatalf("line %q promises a skip that cannot happen", line)
	}

	// Settled, or settled-with-a-failure: no line at all, so nothing is left on
	// screen claiming to wait.
	for _, settled := range []run.MCPStartupProgress{
		{Total: 2, Connected: 2, StartedAt: started},
		{Total: 2, Connected: 1, Errored: 1, StartedAt: started},
		{Total: 2, Connected: 1, Skipped: 1, StartedAt: started},
	} {
		if line := mcpStartupStatusText(settled, run.MCPSnapshot{}); line != "" {
			t.Fatalf("a settled generation renders %q", line)
		}
	}
}

// TestTransientStatusSourcesDoNotClearEachOther pins the reason the status slot
// became source-aware: an MCP startup and a conversation turn are true at the
// same time, and with one slot whichever finished first blanked the other.
func TestTransientStatusSourcesDoNotClearEachOther(t *testing.T) {
	r := NewRenderer(nil, nil)
	cursor := 0
	state := ComposerRenderState{Cursor: &cursor}
	painted := func() string {
		return stripANSI(strings.Join(r.buildComposerBlock(state, 120).lines, "\n"))
	}

	r.RenderTransientStatus(transientSourceWorking, "Working (5s • esc to interrupt)")
	r.RenderTransientStatus(transientSourceMCP, "mcp 0/2 connecting docs, slow esc to skip")
	got := painted()
	if !strings.Contains(got, "mcp 0/2") {
		t.Fatalf("the MCP line must win while it is live:\n%s", got)
	}
	if strings.Contains(got, "Working (5s") {
		t.Fatalf("both lines painted at once:\n%s", got)
	}

	// The MCP startup finishing leaves the turn's line on screen: the turn is
	// still running and the reader still needs to know it.
	r.FinishTransientStatus(transientSourceMCP)
	if got := painted(); !strings.Contains(got, "Working (5s") {
		t.Fatalf("finishing the MCP line cleared the working line too:\n%s", got)
	}

	// Symmetrically, the turn ending does not clear an MCP startup.
	r.RenderTransientStatus(transientSourceMCP, "mcp 1/2 connecting slow esc to skip")
	r.FinishTransientStatus(transientSourceWorking)
	if got := painted(); !strings.Contains(got, "mcp 1/2") {
		t.Fatalf("finishing the working line cleared the MCP line:\n%s", got)
	}

	// A language-server install outranks the working line but not the MCP
	// startup. The MCP source has to be finished first, or it is still the
	// line on screen.
	r.FinishTransientStatus(transientSourceMCP)
	r.RenderTransientStatus(transientSourceWorking, "Working (9s • esc to interrupt)")
	r.RenderTransientStatus(transientSourceLSP, "lsp: installing rust-analyzer fetching")
	got = painted()
	if !strings.Contains(got, "lsp: installing") || strings.Contains(got, "Working (9s") {
		t.Fatalf("the lsp line must outrank the working line while MCP is quiet:\n%s", got)
	}
	r.RenderTransientStatus(transientSourceMCP, "mcp 1/2 connecting slow")
	got = painted()
	if !strings.Contains(got, "mcp 1/2") || strings.Contains(got, "lsp: installing") {
		t.Fatalf("the MCP line must outrank the lsp install:\n%s", got)
	}

	// Finishing one source leaves the others, and the session-switch clear takes
	// them all.
	r.FinishTransientStatus(transientSourceLSP)
	if got := painted(); !strings.Contains(got, "mcp 1/2") {
		t.Fatalf("finishing the lsp install cleared the MCP line:\n%s", got)
	}
	r.FinishAllTransientStatus()
	got = painted()
	if strings.Contains(got, "mcp 1/2") || strings.Contains(got, "Working (") || strings.Contains(got, "lsp: installing") {
		t.Fatalf("FinishAllTransientStatus left lines behind:\n%s", got)
	}
}

// toRunEvents projects stored session events into the canonical event shape the
// replay path consumes, which is how a resumed session reads them.
func toRunEvents(events []state.SessionEvent) []event.RunEvent {
	out := make([]event.RunEvent, 0, len(events))
	for _, evt := range events {
		out = append(out, event.RunEvent{
			ID: evt.ID, Sequence: evt.Sequence, SchemaVersion: event.RunEventSchemaVersion,
			RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
			Payload: evt.Payload, CreatedAt: evt.CreatedAt,
		})
	}
	return out
}

// waitForQueuedNotifications waits for the session's serialized notification
// worker to drain what producers enqueued. It watches the queue rather than
// sleeping a fixed amount, so a slow machine is not a flake.
func waitForQueuedNotifications(t *testing.T, session *ChatSession) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		session.uiDispatchMu.Lock()
		pending := len(session.uiDispatchQueue)
		session.uiDispatchMu.Unlock()
		if pending == 0 {
			// The worker takes the item off the queue before delivering it, so an
			// empty queue is not yet proof the callback ran.
			time.Sleep(5 * time.Millisecond)
			session.uiDispatchMu.Lock()
			drained := len(session.uiDispatchQueue) == 0
			session.uiDispatchMu.Unlock()
			if drained {
				return
			}
			continue
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("notification queue never drained")
}

// cancellingSession is a fakeSession with an engine behind it that can stop a
// pending continuation.
type cancellingSession struct {
	*fakeSession
	pending           bool
	pendingSubagent   bool
	cancelled         []string
	cancelledSubagent []string
	continuedSubagent []string
}

func (s *cancellingSession) CancelAutoContinue(sessionID string) bool {
	s.cancelled = append(s.cancelled, sessionID)
	was := s.pending
	s.pending = false
	return was
}

func (s *cancellingSession) CancelSubagentAutoContinue(sessionID, agentKey string) bool {
	s.cancelledSubagent = append(s.cancelledSubagent, sessionID+"|"+agentKey)
	was := s.pendingSubagent
	s.pendingSubagent = false
	return was
}

func (s *cancellingSession) ContinueSubagentAuto(plan turn.AutoContinuePlan, prompt string) error {
	s.continuedSubagent = append(s.continuedSubagent, plan.AgentKey+"|"+prompt)
	return nil
}

func scheduledMsg(at time.Time) AutoContinueScheduledMsg {
	return AutoContinueScheduledMsg{SessionID: "s1", RunID: "run-1", ContinueAt: at, Code: string(llm.ExplainRateLimitQuota), Attempt: 1}
}

// statusLines is the transcript's status frames, in order.
func statusLines(r *Renderer) string {
	return statusLinesFor(r, "")
}

// statusLinesFor is the status frames of one view's transcript ("" is the
// conversation's own, a roster key that subagent's), in order. A subagent's
// frames are retained in its own transcript, not the conversation's.
func statusLinesFor(r *Renderer, view string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vm := &r.vm
	if key := strings.TrimSpace(view); key != "" {
		if vm = r.perAgentVM[key]; vm == nil {
			return ""
		}
	}
	lines := []string{}
	for _, block := range vm.blocks {
		if block.frame.Kind == FrameStatus {
			lines = append(lines, block.frame.Title)
		}
	}
	return strings.Join(lines, "\n")
}

func composerText(r *Renderer) string {
	cursor := 0
	return stripANSI(strings.Join(r.buildComposerBlock(ComposerRenderState{Cursor: &cursor}, 120).lines, "\n"))
}

func TestAutoContinueTranscriptLine(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1", session: &cancellingSession{fakeSession: &fakeSession{}}}
	at := time.Now().Add(3 * time.Hour)

	if !handleAutoContinueNotification(renderer, state, scheduledMsg(at)) {
		t.Fatal("scheduled message not handled")
	}
	if entry := state.autoContinueFor(""); entry == nil || !entry.announced {
		t.Fatalf("an idle loop announces at once: %+v", entry)
	}
	clock := autoContinueClock(at, time.Now())
	transcript := statusLines(renderer)
	if want := "Usage limit reached continuing automatically at " + clock + " esc or type to cancel"; !strings.Contains(transcript, want) {
		t.Fatalf("transcript = %q, want %q", transcript, want)
	}
	// The wait is announced in the transcript and nowhere else: the composer
	// footer carries no second copy of it.
	if strings.Contains(composerText(renderer), "continuing automatically") {
		t.Fatalf("composer repeats the notice: %q", composerText(renderer))
	}
}

func TestAutoContinueWaitsForTheTurnToEndBeforeAnnouncing(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1", activeForeground: &foregroundTurn{}}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	if strings.Contains(statusLines(renderer), "continuing automatically") {
		t.Fatal("announced above the error of the turn still ending")
	}
	state.activeForeground = nil
	state.announceAutoContinue(renderer)
	state.announceAutoContinue(renderer)
	if n := strings.Count(statusLines(renderer), "continuing automatically"); n != 1 {
		t.Fatalf("announced %d times, want once", n)
	}
}

func TestAutoContinueIgnoresAnotherSession(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "other"}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	if state.autoContinueFor("") != nil {
		t.Fatal("took on another session's continuation")
	}
}

func TestAutoContinueEscapeCancelsThroughTheEngine(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &cancellingSession{fakeSession: &fakeSession{}, pending: true}
	state := &streamState{sessionID: "s1", session: session}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))

	if !state.cancelAutoContinue(renderer) {
		t.Fatal("cancel reported nothing to cancel")
	}
	if len(session.cancelled) != 1 || session.cancelled[0] != "s1" {
		t.Fatalf("engine cancels = %v", session.cancelled)
	}
	// The engine's own cancellation event is what clears the wait.
	handleAutoContinueNotification(renderer, state, AutoContinueCancelledMsg{SessionID: "s1", Reason: turn.AutoContinueCancelledByUser})
	if state.autoContinueFor("") != nil {
		t.Fatal("still pending after the cancellation event")
	}
	if !strings.Contains(statusLines(renderer), "Auto-continue cancelled") {
		t.Fatalf("transcript does not say the continuation was cancelled: %q", statusLines(renderer))
	}
	if state.cancelAutoContinue(renderer) {
		t.Fatal("a second Escape found something to cancel")
	}
}

func TestAutoContinueSupersededQuietly(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1"}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	before := statusLines(renderer)
	handleAutoContinueNotification(renderer, state, AutoContinueCancelledMsg{SessionID: "s1", Reason: turn.AutoContinueSuperseded})
	if state.autoContinueFor("") != nil {
		t.Fatal("still pending after being superseded")
	}
	if statusLines(renderer) != before {
		t.Fatalf("a turn the reader sent is its own explanation: %q", statusLines(renderer))
	}
}

func TestAutoContinueDueBecomesTheNextSubmission(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1"}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	handleAutoContinueNotification(renderer, state, AutoContinueDueMsg{SessionID: "s1", Prompt: turn.AutoContinuePrompt})
	if !state.autoContinueWake() {
		t.Fatal("a due continuation must wake the idle loop")
	}
	sub, ok := state.takeAutoContinueDue()
	if !ok || llm.TextContent(sub.Parts...) != turn.AutoContinuePrompt || sub.DisplayText != turn.AutoContinuePrompt {
		t.Fatalf("submission = %+v, ok %v", sub, ok)
	}
	if _, again := state.takeAutoContinueDue(); again {
		t.Fatal("the continuation was handed out twice")
	}
	if state.autoContinueFor("") != nil {
		t.Fatal("the wait outlived the continuation")
	}
}

// A reader who pressed Escape as the timer fired has cleared the wait; the
// continuation that raced the key is dropped rather than run.
func TestAutoContinueDueAfterALocalCancelIsDropped(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &cancellingSession{fakeSession: &fakeSession{}, pending: false}
	state := &streamState{sessionID: "s1", session: session}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	if !state.cancelAutoContinue(renderer) {
		t.Fatal("Escape must be consumed while the notice is up")
	}
	handleAutoContinueNotification(renderer, state, AutoContinueDueMsg{SessionID: "s1", Prompt: turn.AutoContinuePrompt})
	if state.autoContinueWake() {
		t.Fatal("ran a continuation the reader cancelled")
	}
}

func TestAutoContinueLeftBehindOnSessionSwitch(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &cancellingSession{fakeSession: &fakeSession{}, pending: true}
	state := &streamState{sessionID: "s1", session: session}
	handleAutoContinueNotification(renderer, state, scheduledMsg(time.Now().Add(time.Hour)))
	state.leaveAutoContinue()
	if len(session.cancelled) != 1 || state.autoContinueFor("") != nil || state.autoContinueWake() {
		t.Fatalf("cancels %v, pending %+v", session.cancelled, state.autoContinueFor(""))
	}
}

// A subagent's continuation belongs to that subagent's view: its transcript
// line shows there and nowhere else, typing or Esc in that view cancels only
// it, and the conversation's own wait is never touched (README rule 9).
//
// The per-view composer notice this test used to read was removed by owner
// decision (a second copy of the wait, under the composer, with its own
// wording); the view a wait belongs to is now carried by the transcript frame's
// AgentID alone.
func TestAutoContinueLineBelongsToTheViewOfItsAgent(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	session := &cancellingSession{fakeSession: &fakeSession{}, pending: true, pendingSubagent: true}
	state := &streamState{sessionID: "s1", session: session}
	at := time.Now().Add(time.Hour)

	handleAutoContinueNotification(renderer, state, scheduledMsg(at))
	handleAutoContinueNotification(renderer, state, AutoContinueScheduledMsg{SessionID: "s1", AgentID: "task-a", ContinueAt: at, Code: string(llm.ExplainRateLimitQuota), Attempt: 1})

	if state.autoContinueFor("") == nil || state.autoContinueFor("task-a") == nil {
		t.Fatalf("both waits must be held: %+v", state.autoContinue)
	}
	if !strings.Contains(statusLinesFor(renderer, ""), "continuing automatically") {
		t.Fatalf("the conversation's transcript line is missing: %q", statusLinesFor(renderer, ""))
	}
	renderer.SetActiveView("task-a")
	if !strings.Contains(statusLinesFor(renderer, "task-a"), "continuing automatically") {
		t.Fatalf("the subagent's transcript line is missing: %q", statusLinesFor(renderer, "task-a"))
	}
	// Esc in the subagent's view cancels only its wait.
	if !state.cancelAutoContinue(renderer) {
		t.Fatal("Esc in the subagent's view found nothing to cancel")
	}
	if len(session.cancelledSubagent) != 1 || session.cancelledSubagent[0] != "s1|task-a" {
		t.Fatalf("subagent cancels = %v", session.cancelledSubagent)
	}
	if len(session.cancelled) != 0 {
		t.Fatalf("the conversation's wait was cancelled too: %v", session.cancelled)
	}
	// The engine's own cancellation ends that view's wait only.
	handleAutoContinueNotification(renderer, state, AutoContinueCancelledMsg{SessionID: "s1", AgentID: "task-a", Reason: turn.AutoContinueCancelledByUser})
	if state.autoContinueFor("task-a") != nil {
		t.Fatal("the subagent's wait survived its cancellation event")
	}
	if state.autoContinueFor("") == nil {
		t.Fatal("the conversation's wait was dropped by the subagent's cancel")
	}
	renderer.SetActiveView("")
	if !strings.Contains(statusLinesFor(renderer, ""), "continuing automatically") {
		t.Fatalf("the conversation's transcript line was lost: %q", statusLinesFor(renderer, ""))
	}
}

// A subagent's due continuation is delivered to that subagent, and only while
// its wait still stands: a reader who pressed Esc as the timer fired has
// cleared it, and the racing continuation is dropped.
func TestTUIContinuesASubagentOnlyWhileItsWaitStands(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	session := &cancellingSession{fakeSession: &fakeSession{}}
	state := &streamState{sessionID: "s1", session: session}
	renderer.SetActiveView("task-a")

	handleAutoContinueNotification(renderer, state, AutoContinueScheduledMsg{SessionID: "s1", AgentID: "task-a", ContinueAt: time.Now().Add(time.Hour), Code: string(llm.ExplainRateLimitQuota), Attempt: 1})
	if !state.cancelAutoContinue(renderer) {
		t.Fatal("Esc must be consumed while the wait is up")
	}
	handleAutoContinueNotification(renderer, state, AutoContinueDueMsg{SessionID: "s1", AgentKey: "task-a", Prompt: turn.AutoContinuePrompt})
	if len(session.continuedSubagent) != 0 {
		t.Fatalf("ran a continuation the reader cancelled: %v", session.continuedSubagent)
	}

	handleAutoContinueNotification(renderer, state, AutoContinueScheduledMsg{SessionID: "s1", AgentID: "task-a", ContinueAt: time.Now().Add(time.Hour), Code: string(llm.ExplainRateLimitQuota), Attempt: 1})
	handleAutoContinueNotification(renderer, state, AutoContinueDueMsg{SessionID: "s1", AgentKey: "task-a", Prompt: turn.AutoContinuePrompt})
	if len(session.continuedSubagent) != 1 || session.continuedSubagent[0] != "task-a|"+turn.AutoContinuePrompt {
		t.Fatalf("continued = %v", session.continuedSubagent)
	}
	if state.autoContinueFor("task-a") != nil {
		t.Fatal("the wait outlived the continuation")
	}
}

func TestAutoContinueUIMessageFromEvents(t *testing.T) {
	at := time.Date(2026, 9, 30, 2, 10, 5, 0, time.UTC)
	evt := event.NewRunEvent("e1", "run-1", "s1", event.RunEventAutoContinueScheduled,
		turn.AutoContinuePlan{ContinueAt: at, Code: "rate_limit_throttle", Attempt: 2}.Payload(), time.Now())
	msg, ok := autoContinueUIMessage(evt)
	scheduled, isScheduled := msg.(AutoContinueScheduledMsg)
	if !ok || !isScheduled || !scheduled.ContinueAt.Equal(at) || scheduled.Code != "rate_limit_throttle" || scheduled.SessionID != "s1" {
		t.Fatalf("message = %#v", msg)
	}
	evt = event.NewRunEvent("e2", "run-1", "s1", event.RunEventAutoContinueCancelled,
		event.AutoContinueCancelledPayload{Reason: turn.AutoContinueUnavailable, Error: "closed"}, time.Now())
	msg, _ = autoContinueUIMessage(evt)
	if cancelled, ok := msg.(AutoContinueCancelledMsg); !ok || cancelled.Reason != turn.AutoContinueUnavailable || cancelled.Error != "closed" {
		t.Fatalf("message = %#v", msg)
	}
	if _, ok := autoContinueUIMessage(event.NewRunEvent("e3", "run-1", "s1", event.RunEventAutoContinueStarted, nil, time.Now())); ok {
		t.Fatal("started is acted on through the due message, not on its own")
	}
}

func TestAutoContinueHeadlineNamesAThrottle(t *testing.T) {
	now := time.Date(2026, 9, 29, 23, 0, 0, 0, time.UTC)
	got := autoContinueTranscriptText(string(llm.ExplainRateLimitThrottle), now.Add(2*time.Minute), now, true)
	if got != "Rate limited continuing automatically at 11:02pm esc or type to cancel" {
		t.Fatalf("transcript line = %q", got)
	}
	// A view with no input box can only be left, not typed out of.
	got = autoContinueTranscriptText(string(llm.ExplainRateLimitThrottle), now.Add(2*time.Minute), now, false)
	if got != "Rate limited continuing automatically at 11:02pm esc to cancel" {
		t.Fatalf("transcript line without typing = %q", got)
	}
}

func TestAutoContinueClock(t *testing.T) {
	loc := time.FixedZone("test", 8*3600)
	now := time.Date(2026, 9, 29, 23, 0, 0, 0, loc)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 9, 29, 23, 40, 0, 0, loc), "11:40pm"},
		{time.Date(2026, 9, 30, 2, 10, 0, 0, loc), "Wed 2:10am"},
		{time.Date(2026, 10, 9, 9, 0, 0, 0, loc), "Oct 9, 9:00am"},
		{time.Date(2027, 1, 2, 9, 0, 0, 0, loc), "Jan 2 2027, 9:00am"},
		// A time given in another zone is read on the reader's clock.
		{time.Date(2026, 9, 29, 18, 10, 0, 0, time.UTC), "Wed 2:10am"},
	} {
		if got := autoContinueClock(tc.at, now); got != tc.want {
			t.Errorf("autoContinueClock(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}
}

func TestContinueAfterUsageLimitNeedsAnAttachedSurface(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	plan := turn.AutoContinuePlan{SessionID: "s1"}
	if err := s.continueAfterUsageLimit(context.Background(), plan, turn.AutoContinuePrompt); err != turn.ErrAutoContinueUnavailable {
		t.Fatalf("detached surface: err = %v, want ErrAutoContinueUnavailable", err)
	}
	got := make(chan any, 1)
	s.PrependUINotify(func(m any) {
		select {
		case got <- m:
		default:
		}
	})
	defer s.stopUINotificationDispatcher()
	if err := s.continueAfterUsageLimit(context.Background(), plan, turn.AutoContinuePrompt); err != nil {
		t.Fatalf("attached surface: %v", err)
	}
	select {
	case m := <-got:
		due, ok := m.(AutoContinueDueMsg)
		if !ok || due.SessionID != "s1" || due.Prompt != turn.AutoContinuePrompt {
			t.Fatalf("notification = %#v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the continuation never reached the event loop")
	}
}

// One language-server recommendation reaches the UI once: the session log's
// identity is what makes a resubscribing surface quiet, not the surface's
// own memory (spec §10.1).
func TestPublishRunEventLSPRecommendationNotifies(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, RunSvc: runs}.session()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))

	var shown []LSPRecommendationMsg
	session.PrependUINotify(func(m any) {
		if msg, ok := m.(LSPRecommendationMsg); ok {
			shown = append(shown, msg)
		}
	})

	rec := event.LSPRecommendation{
		ID: "lsprec-9f1c2a7b", ServerID: "gopls", DisplayName: "gopls",
		Languages: []string{"Go"}, TriggerExtension: ".go", Mode: "enable",
		BinaryPath: "/usr/local/bin/gopls", Version: "v0.23.0",
	}
	// No run id: the event belongs to the conversation, not to one turn.
	evt := event.NewRunEvent(rec.ID, "", "s1", event.RunEventLSPRecommendation, rec, time.Now())
	require.NoError(t, session.publishRunEvent(ctx, evt))
	waitForQueuedNotifications(t, session)
	if len(shown) != 1 || shown[0].Rec.ID != rec.ID {
		t.Fatalf("shown = %+v, want the one recommendation", shown)
	}

	// The same event id a second time — a surface that resubscribed — is
	// already in the log and must not open a second modal.
	require.NoError(t, session.publishRunEvent(ctx, evt))
	waitForQueuedNotifications(t, session)
	if len(shown) != 1 {
		t.Fatalf("a repeat of %s was shown again: %+v", rec.ID, shown)
	}
}

// captureFirstTokenStore stands in for the state store the engine writes to,
// recording what it was asked to keep.
type captureFirstTokenStore struct {
	runID string
	wait  time.Duration
	calls int
}

func (c *captureFirstTokenStore) StampRunFirstToken(_ context.Context, runID string, wait time.Duration) error {
	c.calls++
	c.runID = runID
	c.wait = wait
	return nil
}

// The TUI's first-token store writes the wait through to the state store and
// forwards the very same value to the UI, so the live "Working" line shows
// what the run persisted — no surface measures the wait a second time.
func TestTUIFirstTokenStoreForwardsToStoreAndUI(t *testing.T) {
	delegate := &captureFirstTokenStore{}
	var gotRunID string
	var gotWait time.Duration
	store := tuiFirstTokenStore{
		store:  delegate,
		notify: func(runID string, wait time.Duration) { gotRunID, gotWait = runID, wait },
	}
	if err := store.StampRunFirstToken(context.Background(), "run-7", 1200*time.Millisecond); err != nil {
		t.Fatalf("StampRunFirstToken error: %v", err)
	}
	if delegate.calls != 1 || delegate.runID != "run-7" || delegate.wait != 1200*time.Millisecond {
		t.Fatalf("delegate = %+v, want the wait passed through unchanged", delegate)
	}
	if gotRunID != "run-7" || gotWait != 1200*time.Millisecond {
		t.Fatalf("notify = (%q, %v), want the same value the store kept", gotRunID, gotWait)
	}
}

// TestSupersededAbandonedErrorIsNotReplayed pins the resume half of a run that
// was reaped as abandoned while its process was alive and then reported its
// own ending: the real error is drawn, the reap's guess is not; a run with only
// the reap's error keeps it.
func TestSupersededAbandonedErrorIsNotReplayed(t *testing.T) {
	mk := func(runID string, p event.TurnErrorPayload) event.RunEvent {
		body, _ := json.Marshal(p)
		return event.RunEvent{RunID: runID, Type: event.RunEventTurnError, Payload: body}
	}
	abandoned := event.TurnErrorPayload{Error: turn.AbandonedRunReason, Detail: &event.TurnErrorDetail{Code: "run_abandoned"}}
	events := []event.RunEvent{
		mk("r1", abandoned),
		mk("r1", event.TurnErrorPayload{Error: "dial tcp: no such host"}),
		mk("r2", abandoned),
	}
	got := supersededAbandonedErrors(events)
	if _, ok := got[0]; !ok || len(got) != 1 {
		t.Fatalf("superseded = %v, want only the abandoned error of the run that also has a real one", got)
	}
}

// A kept-plan exit (plan 148) reaches a subagent's own view through
// subagentToolStepMsg: the mirror must carry plan_only with the rest of the
// meta, or the card header on that view loses "Kept the plan".
func TestSubagentToolStepMsgKeepsPlanOnly(t *testing.T) {
	payload := `{"mode":"agent","plan_file":"/tmp/plans/p/q3.md","plan_only":true,"message":"kept"}`
	step := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "step-kept",
		ToolName: "exit_plan_mode",
		Output:   map[string]any{"output": payload},
	}
	canonical, ok := tool.RunEventFromStep(context.Background(), "sess-1", "run-1", "tui", step)
	if !ok {
		t.Fatal("the kept-plan exit must reach the surfaces as a canonical run event")
	}
	var completed event.ToolCallCompletedPayload
	if err := json.Unmarshal(canonical.Payload, &completed); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	msg := subagentToolStepMsg(canonical, completed.StepID, completed.ToolName, firstNonEmpty(factsSummaryFromJSON(completed.DisplayFacts), completed.Description), completed.ToolMeta, canonical.Type)
	if !msg.Msg.ToolMeta.PlanOnly {
		t.Fatalf("the mirror dropped plan_only: %+v", msg.Msg.ToolMeta)
	}
}

// A held peer message is recorded for the idle loop to ask about, and is not
// asked about from the notification path: a turn may be in flight, and its tool
// approval owns the keys first (plan 199 §3.3).
func TestPeerHeldNotificationOnlyRecordsTheQuestion(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	state := &streamState{sessionID: "conv-1"}
	held := event.PeerMessageHeldPayload{
		MsgID: "held-1", From: "uds:/tmp/a.sock", FromName: "builder",
		Preview: "please review line 12", Cause: event.PeerHoldCauseModeMismatch,
	}
	if !handlePeerHoldNotification(renderer, state, PeerHeldMsg{SessionID: "conv-1", Held: held}) {
		t.Fatal("a held peer message must be handled by the peer hold notification")
	}
	// The engine publishes the same hold again when a surface attaches; the
	// message is one message, asked about once.
	handlePeerHoldNotification(renderer, state, PeerHeldMsg{SessionID: "conv-1", Held: held})
	// Another conversation's message has nowhere to land in this terminal.
	handlePeerHoldNotification(renderer, state, PeerHeldMsg{SessionID: "conv-2", Held: event.PeerMessageHeldPayload{MsgID: "held-other"}})

	if len(state.heldPeers) != 1 {
		t.Fatalf("held messages=%d want 1: %+v", len(state.heldPeers), state.heldPeers)
	}
	if got := state.heldPeers[0]; got.MsgID != "held-1" || got.FromName != "builder" || got.Cause != event.PeerHoldCauseModeMismatch {
		t.Fatalf("held message=%+v want the event's own fields", got)
	}
	if len(renderer.vm.blocks) != 0 {
		t.Fatalf("recording a held message painted %d blocks: nothing is asked from here", len(renderer.vm.blocks))
	}
	if !state.idleWake() {
		t.Fatal("a held message must wake the idle loop, which is what asks about it")
	}
	// Esc leaves the message held and the question closed: the wait has
	// nothing to return for, and /peers answers it later.
	state.noteHeldPeerAsked("held-1")
	if state.idleWake() {
		t.Fatal("a message left for /peers must not wake the loop to ask again")
	}
	if len(state.heldPeers) != 1 {
		t.Fatal("leaving a question must not drop the message: it is still held")
	}
}

// A peer message that needs a turn of its own must wake the idle loop, which is
// the only place a turn may start: the wake was the missing link between the
// engine's peer wake and the loop that consumes it (plan 201 found the omission
// on a real machine — an idle terminal never opened the turn).
func TestPeerWakeWakesTheIdleLoopForTheConversationOnScreen(t *testing.T) {
	state := &streamState{sessionID: "conv-1"}
	if state.idleWake() {
		t.Fatal("an idle conversation must not wake the loop")
	}
	if !handlePeerWakeNotification(state, PeerWakeMsg{
		SessionID: "conv-1",
		Prompt:    process.PeerPrompt{SessionID: "conv-1", Text: "please review a.go"},
	}) {
		t.Fatal("a peer wake must be handled by the peer wake notification")
	}
	if !state.idleWake() {
		t.Fatal("a peer message waiting for a turn must wake the idle loop, which is what runs it")
	}
	prompt, due := state.takePeerDue()
	if !due || prompt.SessionID != "conv-1" || prompt.Text != "please review a.go" {
		t.Fatalf("takePeerDue = %+v, %v: want the message that was waiting", prompt, due)
	}
	if state.idleWake() {
		t.Fatal("a message already handed to the loop must not wake it again")
	}

	// Another conversation's message has nowhere to land here: it is dropped by
	// the same guard that keeps it off this screen's transcript.
	if !handlePeerWakeNotification(state, PeerWakeMsg{
		SessionID: "conv-2",
		Prompt:    process.PeerPrompt{SessionID: "conv-2", Text: "not for this terminal"},
	}) {
		t.Fatal("a peer wake for another conversation is still handled, just not kept")
	}
	if state.idleWake() {
		t.Fatal("another conversation's message must not wake this loop")
	}
	if _, due := state.takePeerDue(); due {
		t.Fatal("another conversation's message must not be handed to this loop")
	}
}

// Two peer messages that arrive before the first has run are two turns, in the
// order they arrived. The engine wakes the surface once per message and told one
// sender after another that its message was delivered; a second wake must not
// overwrite the first, or the sender of the lost message keeps believing in a
// turn nobody will ever run — the message that says "stop, do not push" is
// exactly the one a single slot loses.
func TestTwoPeerWakesBothRun(t *testing.T) {
	state := &streamState{sessionID: "conv-1"}
	arrived := []process.PeerPrompt{
		{SessionID: "conv-1", Text: "stop, do not push", MsgID: "msg-stop"},
		{SessionID: "conv-1", Text: "and rebase onto dev first", MsgID: "msg-rebase"},
	}
	for _, prompt := range arrived {
		if !handlePeerWakeNotification(state, PeerWakeMsg{SessionID: "conv-1", Prompt: prompt}) {
			t.Fatalf("peer wake %q must be handled by the peer wake notification", prompt.MsgID)
		}
		if !state.idleWake() {
			t.Fatalf("peer message %q waiting for a turn must wake the idle loop", prompt.MsgID)
		}
	}

	var got []process.PeerPrompt
	for {
		prompt, due := state.takePeerDue()
		if !due {
			break
		}
		got = append(got, prompt)
	}
	require.Len(t, got, len(arrived), "two accepted peer messages are two turns, not one")
	require.Equal(t, "msg-stop", got[0].MsgID, "the turns must run in arrival order")
	require.Equal(t, "msg-rebase", got[1].MsgID, "the turns must run in arrival order")
	require.False(t, state.idleWake(), "an emptied queue must not wake the loop")
}

// captureTUISlog records what the code under test logs through the default
// logger, restoring the previous one when the test ends. Tests that assert a drop
// is visible read the buffer: a message whose sender was answered cannot also
// vanish from the record.
func captureTUISlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A peer message for a conversation this terminal is not showing is dropped with
// a record naming it, and it neither evicts nor consumes what is parked for the
// conversation on screen. The engine has no refusal hook reachable from here
// (`peerInbox.refuse` is unexported), so the log line is the only account of the
// message: its sender was answered as delivered.
func TestPeerWakeForAnotherConversationIsRecordedAndNotQueued(t *testing.T) {
	logs := captureTUISlog(t)

	state := &streamState{sessionID: "conv-1"}
	if !handlePeerWakeNotification(state, PeerWakeMsg{
		SessionID: "conv-1",
		Prompt:    process.PeerPrompt{SessionID: "conv-1", Text: "keep me", MsgID: "msg-keep"},
	}) {
		t.Fatal("a peer wake must be handled by the peer wake notification")
	}
	if !handlePeerWakeNotification(state, PeerWakeMsg{
		SessionID: "conv-2",
		Prompt:    process.PeerPrompt{SessionID: "conv-2", Text: "elsewhere", MsgID: "msg-elsewhere"},
	}) {
		t.Fatal("a peer wake for another conversation is still handled, just not kept")
	}

	require.Len(t, state.peerDue, 1, "another conversation's message must not be parked here")
	prompt, due := state.takePeerDue()
	require.True(t, due, "the message for this conversation must still be waiting")
	require.Equal(t, "msg-keep", prompt.MsgID)
	require.Empty(t, state.peerDue)

	recorded := logs.String()
	require.Contains(t, recorded, "msg_id=msg-elsewhere", "the drop must name the message: %s", recorded)
	require.Contains(t, recorded, "session_id=conv-2", "the drop must name the conversation: %s", recorded)
	require.NotContains(t, recorded, "msg-keep", "the message kept for this conversation was reported as dropped")
}

// The queue is bounded at the engine's own limit, and a message that cannot be
// parked is dropped from the newest end — never one an earlier sender was already
// answered for — with a line naming it.
func TestPeerWakeQueueDropsTheNewestWhenFull(t *testing.T) {
	logs := captureTUISlog(t)

	state := &streamState{sessionID: "conv-1"}
	for i := 0; i < maxPeerWakeQueue; i++ {
		handlePeerWakeNotification(state, PeerWakeMsg{
			SessionID: "conv-1",
			Prompt: process.PeerPrompt{
				SessionID: "conv-1", Text: fmt.Sprintf("message %d", i), MsgID: fmt.Sprintf("msg-%d", i),
			},
		})
	}
	require.Len(t, state.peerDue, maxPeerWakeQueue)

	handlePeerWakeNotification(state, PeerWakeMsg{
		SessionID: "conv-1",
		Prompt:    process.PeerPrompt{SessionID: "conv-1", Text: "one too many", MsgID: "msg-overflow"},
	})

	require.Len(t, state.peerDue, maxPeerWakeQueue, "a full queue must not grow")
	require.Equal(t, "msg-0", state.peerDue[0].MsgID, "the drop must take the newest, not the message already waiting")
	require.Equal(t, fmt.Sprintf("msg-%d", maxPeerWakeQueue-1), state.peerDue[len(state.peerDue)-1].MsgID)
	require.Contains(t, logs.String(), "msg_id=msg-overflow", "a message that cannot run must be visible")
}

// A slash panel delays the peer queue instead of stranding it: no turn may start
// while the panel owns the screen, so what arrived meanwhile is still queued, in
// arrival order, and is what the first idle pass after the panel closes runs.
func TestPeerWakeWhileAPanelIsOpenWaitsForThePanelToClose(t *testing.T) {
	state := &streamState{sessionID: "conv-1", panel: &uiPanel{kind: "status"}}
	for _, prompt := range []process.PeerPrompt{
		{SessionID: "conv-1", Text: "first", MsgID: "msg-first"},
		{SessionID: "conv-1", Text: "second", MsgID: "msg-second"},
	} {
		handlePeerWakeNotification(state, PeerWakeMsg{SessionID: "conv-1", Prompt: prompt})
	}
	require.Len(t, state.peerDue, 2, "an open panel must not drop what arrived behind it")
	require.True(t, state.idleWake(), "a queued peer message keeps the loop's wake armed while the panel is open")

	// The idle loop takes a peer message only when no panel is open (the
	// `state.panel == nil` gate in run.go); closing it is what lets the next
	// pass run what the panel deferred.
	state.panel = nil
	first, due := state.takePeerDue()
	require.True(t, due, "the message parked behind the panel must still be there once it closes")
	require.Equal(t, "msg-first", first.MsgID)
	second, due := state.takePeerDue()
	require.True(t, due)
	require.Equal(t, "msg-second", second.MsgID)
	require.False(t, state.idleWake())
}

// Switching conversations drops the peer turn parked for the conversation being
// left, with a line naming it: running it would dispatch to the old session,
// which the person is no longer looking at, and carrying it to the new one would
// run a turn there that its sender never wrote to.
func TestSwitchingConversationDropsTheOldConversationsPeerTurn(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()
	require.NoError(t, sessions.Ensure(ctx, "s1", "s1"))
	require.NoError(t, sessions.Ensure(ctx, "s2", "s2"))

	logs := captureTUISlog(t)
	stream := &streamState{sessionID: "s1", session: session}
	handlePeerWakeNotification(stream, PeerWakeMsg{
		SessionID: "s1",
		Prompt:    process.PeerPrompt{SessionID: "s1", Text: "run this in s1", MsgID: "msg-parked"},
	})
	require.Len(t, stream.peerDue, 1)

	switched, _, err := switchStreamSession(ctx, stream, nil, nil, "s2")
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "s2", stream.sessionID)

	if _, due := stream.takePeerDue(); due {
		t.Fatal("a peer turn parked for s1 was left for the next idle pass after switching to s2")
	}
	require.Empty(t, stream.peerDue)
	require.Contains(t, logs.String(), "msg_id=msg-parked", "the dropped peer turn must be named in the record")
}

// backgroundWakeSession is a fakeSession whose surface runs a detached wake for
// a conversation it is not showing and knows which conversations it is still
// working on (plan 522 B1).
type backgroundWakeSession struct {
	*fakeSession
	mu         sync.Mutex
	started    []process.PeerPrompt
	background map[string]bool
	refuse     bool
}

func (s *backgroundWakeSession) StartBackgroundPeerTurn(prompt process.PeerPrompt) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refuse {
		return false
	}
	s.started = append(s.started, prompt)
	return true
}

func (s *backgroundWakeSession) IsBackgroundConversation(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.background[strings.TrimSpace(sessionID)]
}

func (s *backgroundWakeSession) startedPrompts() []process.PeerPrompt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]process.PeerPrompt(nil), s.started...)
}

// A finished child's report or an exited background process's note is work the
// conversation is owed, not a letter for a conversation nobody is looking at:
// an off-screen wake carrying BackgroundWork runs off screen instead of being
// dropped (plan 522 B1).
func TestBackgroundWakeOffscreenRunsTheWorkTheConversationIsOwed(t *testing.T) {
	surface := &backgroundWakeSession{fakeSession: &fakeSession{}}
	st := &streamState{sessionID: "conv-1", session: surface}
	prompt := process.PeerPrompt{SessionID: "conv-2", Text: "child finished", Origin: state.MessageOriginPeer, MsgID: "msg-report", BackgroundWork: true}
	if !handlePeerWakeNotification(st, PeerWakeMsg{SessionID: "conv-2", Prompt: prompt}) {
		t.Fatal("a background wake must be handled by the peer wake notification")
	}
	started := surface.startedPrompts()
	if len(started) != 1 || started[0].MsgID != "msg-report" || !started[0].BackgroundWork {
		t.Fatalf("started=%+v want the off-screen background wake handed to its own conversation", started)
	}
	if len(st.peerDue) != 0 {
		t.Fatalf("peerDue=%+v: another conversation's wake must not be parked on this screen", st.peerDue)
	}
}

// The second half of the predicate: a plain peer wake for a conversation this
// process is still working on (a live run, a live subagent, a running process)
// runs off screen as well — that conversation has work in flight.
func TestBackgroundWakeOffscreenRunsForAConversationStillBeingWorkedOn(t *testing.T) {
	surface := &backgroundWakeSession{fakeSession: &fakeSession{}, background: map[string]bool{"conv-2": true}}
	st := &streamState{sessionID: "conv-1", session: surface}
	prompt := process.PeerPrompt{SessionID: "conv-2", Text: "and rebase onto dev first", MsgID: "msg-follow-up"}
	handlePeerWakeNotification(st, PeerWakeMsg{SessionID: "conv-2", Prompt: prompt})
	started := surface.startedPrompts()
	if len(started) != 1 || started[0].MsgID != "msg-follow-up" {
		t.Fatalf("started=%+v want the wake of a background conversation run off screen", started)
	}
}

// A plain peer message for a conversation off screen is still dropped: the
// engine answered the sender as delivered, and this terminal is not the place
// it could run.
func TestPeerWakeOffscreenNonBackgroundStillDrops(t *testing.T) {
	surface := &backgroundWakeSession{fakeSession: &fakeSession{}}
	st := &streamState{sessionID: "conv-1", session: surface}
	prompt := process.PeerPrompt{SessionID: "conv-2", Text: "not for this terminal", MsgID: "msg-plain"}
	handlePeerWakeNotification(st, PeerWakeMsg{SessionID: "conv-2", Prompt: prompt})
	if started := surface.startedPrompts(); len(started) != 0 {
		t.Fatalf("started=%+v: a plain peer message for another conversation must not run here", started)
	}
	if len(st.peerDue) != 0 || st.idleWake() {
		t.Fatal("a plain peer message for another conversation must not wake this loop")
	}
}

// A surface that cannot run an off-screen turn answers false, and the wake is
// dropped and logged exactly as it was before.
func TestBackgroundWakeOffscreenWithoutARunnerStillDrops(t *testing.T) {
	surface := &backgroundWakeSession{fakeSession: &fakeSession{}, refuse: true}
	st := &streamState{sessionID: "conv-1", session: surface}
	prompt := process.PeerPrompt{SessionID: "conv-2", Text: "child finished", MsgID: "msg-refused", BackgroundWork: true}
	handlePeerWakeNotification(st, PeerWakeMsg{SessionID: "conv-2", Prompt: prompt})
	if len(st.peerDue) != 0 {
		t.Fatal("a refused background wake must not be parked on this screen")
	}
	// No surface at all (the pre-522 fixture shape): the same drop, no panic.
	bare := &streamState{sessionID: "conv-1"}
	handlePeerWakeNotification(bare, PeerWakeMsg{SessionID: "conv-2", Prompt: prompt})
}

// Switching away keeps the parked wakes that are work the conversation is owed
// and drops the plain ones: a report that arrived while the reader was about to
// leave must not be lost with the screen (plan 522 B1).
func TestPeerWakeSwitchAwayKeepsBackgroundWorkAndDropsTheRest(t *testing.T) {
	surface := &backgroundWakeSession{fakeSession: &fakeSession{}}
	st := &streamState{sessionID: "conv-1", session: surface}
	st.setPeerDue(process.PeerPrompt{SessionID: "conv-1", Text: "plain", MsgID: "msg-plain"})
	st.setPeerDue(process.PeerPrompt{SessionID: "conv-1", Text: "exit note", MsgID: "msg-process", Origin: state.MessageOriginProcess, BackgroundWork: true})
	dropped := st.discardPeerDue()
	if dropped != 1 {
		t.Fatalf("dropped=%d want only the plain wake dropped", dropped)
	}
	started := surface.startedPrompts()
	if len(started) != 1 || started[0].MsgID != "msg-process" {
		t.Fatalf("started=%+v want the owed work handed to its conversation's background queue", started)
	}
	if len(st.peerDue) != 0 {
		t.Fatalf("peerDue=%+v: the outgoing conversation's queue must be empty after the switch", st.peerDue)
	}
}

// The session stamp decides at consume time: a message produced for the
// conversation that was on screen when it was emitted must not be applied to
// the one the reader moved to in between (plan 522 B2).
func TestScopedUIMsgIsFilteredAtConsumeTime(t *testing.T) {
	produced := sessionScopedUIMsg{SessionID: "conv-a", Msg: RunStartedMsg{RunID: "run-a"}}
	if _, ok := consumeSessionScopedUIMsg(produced, "conv-b"); ok {
		t.Fatal("a message stamped for another conversation must be dropped at consume time")
	}
	msg, ok := consumeSessionScopedUIMsg(produced, "conv-a")
	if !ok {
		t.Fatal("a message for the conversation on screen must be consumed")
	}
	if started, isStart := msg.(RunStartedMsg); !isStart || started.RunID != "run-a" {
		t.Fatalf("consumed=%#v want the message the stamp carried", msg)
	}
	// An unstamped message keeps the behaviour it always had.
	if msg, ok := consumeSessionScopedUIMsg(NewMessageMsg{}, "conv-b"); !ok || msg == nil {
		t.Fatal("an unscoped message must be consumed as it always was")
	}
}

// A message the person answered, or left on screen, ends with a line saying how
// it ended; one they were never asked about ends silently.
func TestPeerSettledNotificationSaysHowAnAskedMessageEnded(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	state := &streamState{sessionID: "conv-1"}
	state.addHeldPeer(process.HeldPeerMessage{MsgID: "asked", FromName: "builder"})
	state.addHeldPeer(process.HeldPeerMessage{MsgID: "unasked", FromName: "reviewer"})
	state.noteHeldPeerAsked("asked")

	handlePeerHoldNotification(renderer, state, PeerSettledMsg{SessionID: "conv-1", MsgID: "asked", Outcome: event.PeerOutcomeReleased})
	handlePeerHoldNotification(renderer, state, PeerSettledMsg{SessionID: "conv-1", MsgID: "unasked", Outcome: event.PeerOutcomeExpired})

	if len(state.heldPeers) != 0 {
		t.Fatalf("settled messages must leave the list: %+v", state.heldPeers)
	}
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want one line for the message the person was asked about", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Title != "Held message from builder released" {
		t.Fatalf("settle line=%q want the sender and the outcome", card.Title)
	}
}

// paidTierSession is a session that answers the paid-tier offer, recording what
// the surface asked it to do.
type paidTierSession struct {
	*fakeSession
	used      []string
	dismissed []string
	useErr    error
}

func (s *paidTierSession) UsePaidTier(sessionID string) error {
	s.used = append(s.used, sessionID)
	return s.useErr
}

func (s *paidTierSession) DismissPaidTierOffer(sessionID string) bool {
	s.dismissed = append(s.dismissed, sessionID)
	return true
}

// paidTierMsg is the engine's offer as the widget receives it.
func paidTierMsg(resetAt time.Time) PaidTierOfferedMsg {
	return PaidTierOfferedMsg{
		SessionID: "s1", RunID: "run-1", Provider: "workbuddy",
		FreeModel: "hy4free", PaidModel: "hy4std", DisplayName: "Hy4", ResetAt: resetAt,
	}
}

func TestPaidTierNoticeLine(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1", session: &paidTierSession{fakeSession: &fakeSession{}}}
	reset := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)

	if !handlePaidTierNotification(renderer, state, paidTierMsg(reset)) {
		t.Fatal("offer message not handled")
	}
	if state.paidTierFor() == nil {
		t.Fatal("the offer is not on the table")
	}
	want := "Free tier spent until 2026-11-16 08:00:00 (UTC+8). Ctrl-P use paid (Hy4) Esc dismiss"
	transcript := statusLines(renderer)
	if !strings.Contains(transcript, want) {
		t.Fatalf("transcript = %q, want %q", transcript, want)
	}
	// The offer is drawn in the transcript and nowhere else: no second copy in
	// the composer footer.
	if strings.Contains(composerText(renderer), "Ctrl-P") {
		t.Fatalf("composer repeats the notice: %q", composerText(renderer))
	}
}

func TestPaidTierCtrlPTakesThePaidRate(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &paidTierSession{fakeSession: &fakeSession{}}
	state := &streamState{sessionID: "s1", session: session}

	// Without an offer the key is not consumed.
	if state.usePaidTierOffer(renderer) {
		t.Fatal("Ctrl-P was consumed with no offer on the table")
	}
	handlePaidTierNotification(renderer, state, paidTierMsg(time.Now().Add(time.Hour)))
	if !state.usePaidTierOffer(renderer) {
		t.Fatal("Ctrl-P did not answer the offer")
	}
	if len(session.used) != 1 || session.used[0] != "s1" {
		t.Fatalf("engine switch calls = %v", session.used)
	}
	if state.paidTierFor() != nil {
		t.Fatal("the offer stands after it was answered")
	}
	if state.usePaidTierOffer(renderer) {
		t.Fatal("a second Ctrl-P found an offer to answer")
	}
}

func TestPaidTierCtrlPReportsARefusedSwitch(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &paidTierSession{fakeSession: &fakeSession{}, useErr: turn.ErrPaidTierNoOffer}
	state := &streamState{sessionID: "s1", session: session}
	handlePaidTierNotification(renderer, state, paidTierMsg(time.Now().Add(time.Hour)))

	if !state.usePaidTierOffer(renderer) {
		t.Fatal("Ctrl-P found no offer to answer")
	}
	if got := statusLines(renderer); !strings.Contains(got, "Could not switch to the paid model") {
		t.Fatalf("transcript = %q, want the failure said", got)
	}
}

func TestPaidTierEscapeDismissesThroughTheEngine(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &paidTierSession{fakeSession: &fakeSession{}}
	state := &streamState{sessionID: "s1", session: session}
	handlePaidTierNotification(renderer, state, paidTierMsg(time.Now().Add(time.Hour)))

	if !state.dismissPaidTierOffer(renderer) {
		t.Fatal("Esc reported no offer to dismiss")
	}
	if len(session.dismissed) != 1 || session.dismissed[0] != "s1" {
		t.Fatalf("engine dismiss calls = %v", session.dismissed)
	}
	if state.paidTierFor() != nil {
		t.Fatal("the dismissed offer is still on the table")
	}
	if state.dismissPaidTierOffer(renderer) {
		t.Fatal("a second Esc found an offer to dismiss")
	}
}

// TestPaidTierTypingLeavesTheOffer is the difference from auto-continue: typing
// cancels a wait (the reader is taking the conversation somewhere themselves) and
// must not answer a price.
func TestPaidTierTypingLeavesTheOffer(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	session := &paidTierSession{fakeSession: &fakeSession{}}
	state := &streamState{sessionID: "s1", session: session}
	handlePaidTierNotification(renderer, state, paidTierMsg(time.Now().Add(time.Hour)))

	// What the loop does on every keystroke with a non-empty draft.
	state.cancelAutoContinue(renderer)
	if state.paidTierFor() == nil {
		t.Fatal("typing dismissed the offer: reading the conversation is not an answer")
	}
}

// TestPaidTierResendReachesTheComposer pins the resend path: the engine fires it
// through the continuation port, which carries no wait of its own.
func TestPaidTierResendReachesTheComposer(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	state := &streamState{sessionID: "s1", session: &paidTierSession{fakeSession: &fakeSession{}}}
	handlePaidTierNotification(renderer, state, paidTierMsg(time.Now().Add(time.Hour)))

	handleAutoContinueNotification(renderer, state, AutoContinueDueMsg{SessionID: "s1", Prompt: turn.AutoContinuePrompt})
	if !state.autoContinueWake() {
		t.Fatal("the resent turn must wake the idle loop")
	}
	sub, ok := state.takeAutoContinueDue()
	if !ok || sub.DisplayText != turn.AutoContinuePrompt {
		t.Fatalf("submission = %+v, ok %v", sub, ok)
	}
	if state.paidTierFor() != nil {
		t.Fatal("the offer stands after the turn was resent")
	}
}

// A publish reaches a subagent's own view through subagentToolStepMsg: the
// mirror must carry the published version with the rest of the meta, or that
// view's head loses the "v3" the conversation's card shows.
func TestSubagentToolStepMsgKeepsTheSkillVersion(t *testing.T) {
	step := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "step-published",
		ToolName: "skill_publish",
		Input:    map[string]any{"name": "deploy", "note": "first release"},
		Output: map[string]any{
			"preview_kind":  "skill_publish",
			"skill_name":    "deploy",
			"skill_version": 3,
			"skill_path":    "/w/.forebrain/skills/deploy",
		},
	}
	canonical, ok := tool.RunEventFromStep(context.Background(), "sess-1", "run-1", "tui", step)
	if !ok {
		t.Fatal("the publish must reach the surfaces as a canonical run event")
	}
	var completed event.ToolCallCompletedPayload
	if err := json.Unmarshal(canonical.Payload, &completed); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	msg := subagentToolStepMsg(canonical, completed.StepID, completed.ToolName, firstNonEmpty(factsSummaryFromJSON(completed.DisplayFacts), completed.Description), completed.ToolMeta, canonical.Type)
	if msg.Msg.ToolMeta.SkillVersion != 3 {
		t.Fatalf("the mirror dropped the published version: %+v", msg.Msg.ToolMeta)
	}
}

// Live-path cases: they drive the run-end notification notify.go decides on
// (RunEndedMsg.EndedNormally), so they sit beside notify_test.go's own tests.
// A turn's deliverables group is the result of work that finished: a turn the
// user stopped or a request that failed says nothing about the files it wrote
// (owner 2026-11-23). These tests drive the real dispatch path — a scripted
// provider, a real store, the real reducer — because the defect was that the
// closing run-end drew the group whatever had ended the run.

// presentThenLLM answers its first call with a present_files tool call and its
// second with whatever the scenario scripts: an error (a failed turn) or a
// wait on the context (a cancelled one). entered closes when the second call
// begins, so a cancellation test stops the turn after the file was presented.
type presentThenLLM struct {
	args    string
	err     error
	entered chan struct{}
	once    sync.Once
	calls   int
	mu      sync.Mutex
}

func (m *presentThenLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls++
	first := m.calls == 1
	m.mu.Unlock()
	if first {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-present",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "present_files", Arguments: m.args},
		})
		return &llm.Result{Message: &msg}, nil
	}
	m.once.Do(func() { close(m.entered) })
	if m.err != nil {
		return nil, m.err
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// uiCapture records the notifications the surface really emitted, in order.
type uiCapture struct {
	mu   sync.Mutex
	msgs []any
}

func (c *uiCapture) add(m any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, m)
}

func (c *uiCapture) snapshot() []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]any(nil), c.msgs...)
}

// awaitRunEnd waits for the closing run-end notification: the dispatcher is a
// goroutine, so the last message of a turn arrives after DispatchSurfaceTurn
// returned.
func (c *uiCapture) awaitRunEnd(t *testing.T) []any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		msgs := c.snapshot()
		for _, m := range msgs {
			if _, ok := m.(RunEndedMsg); ok {
				return msgs
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no RunEndedMsg arrived; captured %d notifications", len(msgs))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// deliverableFrames reduces the captured notifications the way the surface
// does and returns the deliverables groups they drew.
func deliverableFrames(msgs []any) []Frame {
	r := &Reducer{}
	var out []Frame
	for _, m := range msgs {
		for _, f := range r.Reduce(m).Frames {
			if f.Kind == FrameDeliverables {
				out = append(out, f)
			}
		}
	}
	return out
}

// presentFilesSession wires a characterization session whose project holds one
// file the scripted provider presents before the turn ends.
func presentFilesSession(t *testing.T, client llm.LLM) (*ChatSession, string) {
	t.Helper()
	s := newCharacterizationSession(t, nil)
	project := t.TempDir()
	target := filepath.Join(project, "report.md")
	if err := os.WriteFile(target, []byte("# report\n\nthe turn's work\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	s.runner().ProjectRoot = project
	args, err := json.Marshal(map[string]any{"files": []map[string]string{{"path": target, "title": "Report"}}})
	if err != nil {
		t.Fatalf("marshal present_files args: %v", err)
	}
	if p, ok := client.(*presentThenLLM); ok {
		p.args = string(args)
	}
	restore := run.SetLLMOverrideForTest(client)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}
	return s, project
}

// TestFailedTurnShowsNoDeliverables is the owner's screenshot: the provider
// refused the request (HTTP 429) after the turn had presented a file, and the
// transcript still closed with a deliverables group above the error. A failed
// turn delivers nothing.
func TestFailedTurnShowsNoDeliverables(t *testing.T) {
	client := &presentThenLLM{err: errors.New("Allocated quota exceeded (HTTP 429 Too Many Requests)"), entered: make(chan struct{})}
	s, _ := presentFilesSession(t, client)
	capture := &uiCapture{}
	s.PrependUINotify(capture.add)

	err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: "deliverables-failed",
		UserText:  "write the report",
	})
	if err == nil {
		t.Fatal("the scripted provider failed, so the dispatch must report the failure")
	}
	got := captureCharacterization(t, s, "deliverables-failed")
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusFailed {
		t.Fatalf("Runs = %+v, want one failed run", got.Runs)
	}
	if groups := deliverableFrames(capture.awaitRunEnd(t)); len(groups) != 0 {
		t.Fatalf("a failed turn drew deliverables: %#v", groups)
	}
}

// TestCancelledTurnShowsNoDeliverables is the other half of the rule: the user
// stops the turn after it presented a file. The files it wrote are still on
// disk, but the turn says nothing about them.
func TestCancelledTurnShowsNoDeliverables(t *testing.T) {
	client := &presentThenLLM{entered: make(chan struct{})}
	s, _ := presentFilesSession(t, client)
	capture := &uiCapture{}
	s.PrependUINotify(capture.add)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
			SessionID: "deliverables-cancelled",
			UserText:  "write the report",
		})
	}()
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider never reached its second call")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled dispatch never returned")
	}
	got := captureCharacterization(t, s, "deliverables-cancelled")
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want one cancelled run", got.Runs)
	}
	if groups := deliverableFrames(capture.awaitRunEnd(t)); len(groups) != 0 {
		t.Fatalf("a cancelled turn drew deliverables: %#v", groups)
	}
}

// TestCompletedTurnStillShowsDeliverables guards the other side of the rule: a
// turn that finished its work still closes with its group.
func TestCompletedTurnStillShowsDeliverables(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	project := t.TempDir()
	target := filepath.Join(project, "report.md")
	if err := os.WriteFile(target, []byte("# report\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	s.runner().ProjectRoot = project
	args, err := json.Marshal(map[string]any{"files": []map[string]string{{"path": target, "title": "Report"}}})
	if err != nil {
		t.Fatalf("marshal present_files args: %v", err)
	}
	final := llm.AssistantMessage([]llm.ContentPart{llm.Text("The report is ready.")})
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: func() *llm.Message {
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID:       "call-present",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "present_files", Arguments: string(args)},
			})
			return &msg
		}()},
		{Message: &final},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}
	capture := &uiCapture{}
	s.PrependUINotify(capture.add)
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: "deliverables-completed",
		UserText:  "write the report",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}
	got := captureCharacterization(t, s, "deliverables-completed")
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs = %+v, want one completed run", got.Runs)
	}
	groups := deliverableFrames(capture.awaitRunEnd(t))
	if len(groups) != 1 || len(groups[0].Deliverables) == 0 {
		t.Fatalf("a completed turn drew %#v, want its one deliverables group", groups)
	}
}

// --- plan 521C: the TUI's own notification path carries the step's facts,
// and a session whose process composes no card renderer keeps the legacy
// message word for word. ---

func TestNotifyToolStepHooksCarriesFacts(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	got := make(chan NewMessageMsg, 8)
	s.PrependUINotify(func(m any) {
		if nm, ok := m.(NewMessageMsg); ok {
			got <- nm
		}
	})
	defer s.stopUINotificationDispatcher()

	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-1", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/tmp/notify/a.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	s.notifyToolStepHooks(context.Background(), "s1", "r1", "tui", evt)
	select {
	case nm := <-got:
		require.Equal(t, MsgKindTool, nm.Msg.Kind)
		require.Equal(t, strings.TrimSpace(nm.Msg.Content), nm.Msg.Content)
		// The notification body renders from the facts through the injected
		// facts-first renderer.
		rendered, ok := renderedNotificationForTest("s1", "r1", "tui", evt)
		require.True(t, ok)
		require.Equal(t, strings.TrimSpace(rendered.DisplayBody), nm.Msg.Content)
		// The facts: present, and the same document the engine built.
		facts, ok := tool.ParseCardFacts(nm.Msg.Facts)
		require.True(t, ok, "the message carries its facts")
		require.Equal(t, "read_file", facts.Tool)
		require.Equal(t, "completed", facts.Status)
	case <-time.After(2 * time.Second):
		t.Fatal("the tool message never reached the surface")
	}

	delta := tool.StepEvent{
		Kind: event.RunEventToolOutputDelta, StepID: "step-2", ToolName: "shell",
		Output: map[string]any{"chunk": "half a line\n"},
	}
	s.notifyToolStepHooks(context.Background(), "s1", "r1", "tui", delta)
	select {
	case nm := <-got:
		require.True(t, nm.Msg.ToolOutputDelta)
		facts, ok := tool.ParseCardFacts(nm.Msg.Facts)
		require.True(t, ok, "a delta message carries the running call's facts")
		require.Equal(t, "running", facts.Status)
	case <-time.After(2 * time.Second):
		t.Fatal("the delta message never reached the surface")
	}

	// A started call carries its facts and no body.
	started := tool.StepEvent{
		Kind: event.RunEventToolStarted, StepID: "step-3", ToolName: "shell",
		Input: map[string]any{"command": "make"},
	}
	s.notifyToolStepHooks(context.Background(), "s1", "r1", "tui", started)
	select {
	case nm := <-got:
		facts, ok := tool.ParseCardFacts(nm.Msg.Facts)
		require.True(t, ok, "a started message carries the call's facts")
		require.Equal(t, "running", facts.Status)
		require.Empty(t, nm.Msg.Content, "a started card draws no body")
	case <-time.After(2 * time.Second):
		t.Fatal("the started message never reached the surface")
	}
}

// The event funnel — the path a subagent's steps and a replayed run take —
// carries the payload's facts onto the message.
func TestSubagentEventFunnelCarriesFacts(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	got := make(chan NewMessageMsg, 8)
	s.PrependUINotify(func(m any) {
		if nm, ok := m.(NewMessageMsg); ok {
			got <- nm
		}
	})
	defer s.stopUINotificationDispatcher()

	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-9", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/tmp/funnel/a.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	factsJSON := tool.CardFactsJSON(evt)
	payload, err := json.Marshal(event.ToolCallCompletedPayload{
		Kind: event.RunEventToolCompleted, StepID: "step-9", ToolName: "read_file",
		Output:       evt.Output,
		ToolMeta:     event.ToolCallMeta{ToolName: "read_file", Status: "completed", Input: evt.Input},
		DisplayFacts: factsJSON,
	})
	require.NoError(t, err)
	runEvent := event.NewRunEvent("evt-1", "run-1", "s1", event.RunEventToolCompleted, payload, time.Now().UTC())
	require.NoError(t, s.publishRunEvent(context.Background(), runEvent))
	select {
	case nm := <-got:
		// No stored body and facts present: the card is drawn from the facts
		// machinery, never from the raw model-facing output.
		wantBody, _ := cardBodyForTest(evt)
		require.Equal(t, wantBody, nm.Msg.Content)
		parsed, ok := tool.ParseCardFacts(nm.Msg.Facts)
		require.True(t, ok, "the funneled message carries its facts")
		require.Equal(t, "read_file", parsed.Tool)
	case <-time.After(2 * time.Second):
		t.Fatal("the funneled message never reached the surface")
	}
}

// readEvents decodes every record the TUI wrote for one home, oldest file
// first: the event log is the only place a TUI's logs live now (plan 285).
func readEvents(t *testing.T, home string) []map[string]any {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, "logs", "*", "tui-*.jsonl"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	var records []map[string]any
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("line is not JSON: %v\n%s", err, line)
			}
			records = append(records, rec)
		}
	}
	return records
}

// eventsWithMsg is every record of one home whose msg is exactly msg.
func eventsWithMsg(t *testing.T, home, msg string) []map[string]any {
	t.Helper()
	var matched []map[string]any
	for _, rec := range readEvents(t, home) {
		if rec["msg"] == msg {
			matched = append(matched, rec)
		}
	}
	return matched
}

// A WARN record keeps its level: the old sink routed everything from Warn up
// into error.log, so a warning read as an error there and its level was
// whatever the file name implied (plans/285 §3).
func TestRedirectProcessLoggingKeepsTheRecordLevel(t *testing.T) {
	home := t.TempDir()
	restore := RedirectProcessLoggingForTUI(home)
	slog.Debug("debug message")
	slog.Info("info message")
	slog.Warn("warn message")
	slog.Error("error message")
	restore()

	for level, msg := range map[string]string{
		"DEBUG": "debug message",
		"INFO":  "info message",
		"WARN":  "warn message",
		"ERROR": "error message",
	} {
		got := eventsWithMsg(t, home, msg)
		if len(got) != 1 {
			t.Fatalf("%s: records = %v, want exactly one", msg, got)
		}
		if got[0]["lvl"] != level {
			t.Fatalf("%s: lvl = %v, want %s", msg, got[0]["lvl"], level)
		}
		if got[0]["kind"] != "log" {
			t.Fatalf("%s: kind = %v, want log", msg, got[0]["kind"])
		}
	}
}

// A standard library line is one INFO record tagged via=stdlog — never a second
// copy, and never an ERROR because of a word it happens to contain.
func TestStdLogLinesBecomeOneInfoRecord(t *testing.T) {
	home := t.TempDir()
	restore := RedirectProcessLoggingForTUI(home)
	log.Printf("x failed")
	restore()

	got := eventsWithMsg(t, home, "x failed")
	if len(got) != 1 {
		t.Fatalf("records = %v, want exactly one", got)
	}
	rec := got[0]
	if rec["lvl"] != "INFO" || rec["kind"] != "log" {
		t.Fatalf("record = %v, want INFO/log", rec)
	}
	attrs, _ := rec["attrs"].(map[string]any)
	if attrs["via"] != "stdlog" {
		t.Fatalf("attrs = %v, want via=stdlog", rec["attrs"])
	}
	for _, other := range readEvents(t, home) {
		if other["lvl"] == "ERROR" {
			t.Fatalf("a standard library line must not also be an ERROR record: %v", other)
		}
	}
}

// The descriptor-level stderr keeps going to a file of this process's own: a
// crash's output cannot be made into a record, so it stays raw text in the day
// directory beside the records (plans/285 non-functional: robustness).
func TestRedirectProcessLoggingKeepsRawStderr(t *testing.T) {
	home := t.TempDir()
	origAttach := attachStderr
	t.Cleanup(func() { attachStderr = origAttach })
	var attached string
	attachStderr = func(path string) func() {
		attached = path
		return func() {}
	}
	restore := RedirectProcessLoggingForTUI(home)
	restore()

	if attached == "" {
		t.Fatal("the process stderr must be attached to a file")
	}
	if dir := filepath.Dir(attached); dir != filepath.Join(home, "logs", time.Now().Format("2006-01-02")) {
		t.Fatalf("stderr file = %q, want it in the day directory the records use", attached)
	}
	base := filepath.Base(attached)
	if !strings.HasPrefix(base, "stderr-tui-") || !strings.HasSuffix(base, ".log") {
		t.Fatalf("stderr file = %q, want stderr-tui-<host>-<pid>-<proc>.log", base)
	}
}

// An unusable home turns logging off instead of failing the launch, and a
// directory that cannot be created is the same case.
func TestRedirectProcessLoggingFallsBackToDiscard(t *testing.T) {
	discardRestore := RedirectProcessLoggingForTUI("")
	log.Print("discarded")
	discardRestore()

	t.Run("mkdir failed", func(t *testing.T) {
		origMkdirAll := mkdirAll
		t.Cleanup(func() { mkdirAll = origMkdirAll })
		mkdirAll = func(string, os.FileMode) error { return errors.New("mkdir failed") }
		restore := RedirectProcessLoggingForTUI(" " + t.TempDir() + " ")
		restore()
	})
}

// installTUIEventLog points the process's event log at one test's home, the
// way the TUI's launch does, so a turn's records land somewhere readable.
func installTUIEventLog(t *testing.T, home string) {
	t.Helper()
	prev := telemetry.DefaultEventLog()
	eventLog := telemetry.OpenEventLog(home, "tui")
	telemetry.SetDefaultEventLog(eventLog)
	t.Cleanup(func() {
		telemetry.SetDefaultEventLog(prev)
		_ = eventLog.Close()
	})
}

// A turn that succeeds writes one "turn completed" record and no "turn
// failed": the pair this replaces wrote the same sentence twice, once at Info
// and once at Debug (plans/285 §2).
func TestSuccessfulTurnRecordsOneCompleted(t *testing.T) {
	s := newCharacterizationSession(t, scriptedLLM{text: "hello there"})
	installTUIEventLog(t, s.Env.Root)
	const sessionID = "one-completed"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sessionID, sessionID); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID, UserText: "hi",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	if got := eventsWithMsg(t, s.Env.Root, "turn started"); len(got) != 1 {
		t.Fatalf("turn started = %v, want exactly one", got)
	}
	completed := eventsWithMsg(t, s.Env.Root, "turn completed")
	if len(completed) != 1 {
		t.Fatalf("turn completed = %v, want exactly one", completed)
	}
	if completed[0]["kind"] != "turn" || completed[0]["lvl"] != "INFO" {
		t.Fatalf("record = %v, want an INFO turn record", completed[0])
	}
	if completed[0]["session"] != sessionID {
		t.Fatalf("session = %v, want %q", completed[0]["session"], sessionID)
	}
	if got := eventsWithMsg(t, s.Env.Root, "turn failed"); len(got) != 0 {
		t.Fatalf("a successful turn wrote a failure record: %v", got)
	}
}

// A turn the provider fails writes one "turn failed" record, at ERROR, with
// the error's own text — again one, where the pair this replaces wrote two.
func TestFailedTurnRecordsOneFailure(t *testing.T) {
	s := newCharacterizationSession(t, erroringStreamingLLM{err: errors.New("connection reset by peer")})
	installTUIEventLog(t, s.Env.Root)
	const sessionID = "one-failed"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sessionID, sessionID); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID, UserText: "look something up",
	}); err == nil {
		t.Fatal("a provider failure must reach the caller")
	}

	failed := eventsWithMsg(t, s.Env.Root, "turn failed")
	if len(failed) != 1 {
		t.Fatalf("turn failed = %v, want exactly one", failed)
	}
	if failed[0]["kind"] != "turn" || failed[0]["lvl"] != "ERROR" {
		t.Fatalf("record = %v, want an ERROR turn record", failed[0])
	}
	if got, _ := failed[0]["err"].(string); !strings.Contains(got, "connection reset by peer") {
		t.Fatalf("err = %q, want the provider's error", got)
	}
	if got := eventsWithMsg(t, s.Env.Root, "turn completed"); len(got) != 0 {
		t.Fatalf("a failed turn wrote a completion record: %v", got)
	}
}

func TestSlogLevelForTUILogFile(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want slog.Level
	}{
		{name: "error", env: "error", want: slog.LevelError},
		{name: "warn", env: "warn", want: slog.LevelWarn},
		{name: "warning", env: "warning", want: slog.LevelWarn},
		{name: "info", env: "info", want: slog.LevelInfo},
		{name: "debug", env: "debug", want: slog.LevelDebug},
		{name: "default", env: "trace", want: slog.LevelDebug},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tt.env)
			t.Setenv("FOREBRAIN_LOG_LEVEL", "")
			if got := slogLevelForTUILogFile(); got != tt.want {
				t.Fatalf("level=%v", got)
			}
		})
	}
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("FOREBRAIN_LOG_LEVEL", "info")
	if got := slogLevelForTUILogFile(); got != slog.LevelInfo {
		t.Fatalf("fallback level=%v", got)
	}
}

// TestMCPRealisticCodegraphOutput mirrors the real codegraph_explore payload
// (a JSON envelope whose text block is Markdown with bold section headers,
// bullet lists, and a fenced code block). It verifies:
//   - the raw JSON is unwrapped (no "content":[ or "type":"text" leaks),
//   - the bold section headers survive rendering (not stripped as metadata),
//   - the long body collapses to a click-to-expand preview by default,
//   - expanding reveals the full body.
func TestMCPRealisticCodegraphOutput(t *testing.T) {
	setForcedTermSize(160, 60)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := strings.Join([]string{
		"**Exploration: sample query**",
		"",
		"Found 23 symbols across 3 files.",
		"",
		"**Blast radius — what depends on these**",
		"",
		"- `Select` (internal/tui/raw_selector.go:564) — 2 callers",
		"- `Options` (internal/tui/types.go:195) — 1 caller",
		"",
		"**Relationships**",
		"",
		"**calls:**",
		"- Select → acquireComposerInput",
		"- Select → pickerMaxVisible",
	}, "\n")

	// Build the JSON envelope exactly like the MCP transport does.
	envelope := `{"content":[{"type":"text","text":` + jsonQuote(text) + `}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: envelope,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input:  map[string]any{"query": "sample query"},
		},
	})

	// --- Collapsed (default) view: preview + click-to-expand hint ---
	collapsed := renderViewport(&r.vm, 160, 40, 0, DiffThemeDark)
	collapsedPlain := stripANSI(strings.Join(collapsed.lines, "\n"))

	if strings.Contains(collapsedPlain, `"content":[`) || strings.Contains(collapsedPlain, `"type":"text"`) {
		t.Fatalf("collapsed view must not leak raw JSON:\n%s", collapsedPlain)
	}
	if !strings.Contains(collapsedPlain, "more lines (click to expand)") {
		t.Fatalf("long MCP output should collapse with a click-to-expand hint:\n%s", collapsedPlain)
	}
	// First rendered body line is the first section header.
	if !strings.Contains(collapsedPlain, "Exploration: sample query") {
		t.Fatalf("collapsed preview should show the first bold header:\n%s", collapsedPlain)
	}

	// --- Expanded view: full body, all headers preserved ---
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	expanded := renderViewport(&r.vm, 160, 80, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))

	for _, header := range []string{
		"Exploration: sample query",
		"Blast radius",
		"Relationships",
		"calls:",
	} {
		if !strings.Contains(expandedPlain, header) {
			t.Errorf("expanded view should preserve bold header %q, got:\n%s", header, expandedPlain)
		}
	}
	if !strings.Contains(expandedPlain, "Found 23 symbols across 3 files.") {
		t.Errorf("expanded view should render body text:\n%s", expandedPlain)
	}
	if strings.Contains(expandedPlain, `"content":[`) || strings.Contains(expandedPlain, `\"type\"`) {
		t.Errorf("expanded view must not leak raw JSON:\n%s", expandedPlain)
	}
}

// jsonQuote returns the JSON string literal (with surrounding quotes) for s.
func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func TestMCPToolExtractsAllContentArrayItems(t *testing.T) {
	// Simulate the actual codegraph MCP tool output structure
	mcpOutput := `{"content":[{"type":"text","text":"**First Section**\n\nFirst paragraph."},{"type":"text","text":"**Second Section**\n\nSecond paragraph."}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input:  map[string]any{"query": "test"},
		},
	})

	// Expand the block so all content items are visible (long output is
	// collapsed to a 3-row preview by default via click-to-expand).
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	// Should extract and render both text blocks as markdown.
	if !strings.Contains(plain, "First Section") {
		t.Errorf("Should extract first content item text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Second Section") {
		t.Errorf("Should extract second content item text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "First paragraph") {
		t.Errorf("Should render markdown from first item, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Second paragraph") {
		t.Errorf("Should render markdown from second item, got:\n%s", plain)
	}

	// Should NOT show raw JSON
	if strings.Contains(plain, `"content":[`) {
		t.Errorf("Should not show raw JSON structure, got:\n%s", plain)
	}
	if strings.Contains(plain, `"type":"text"`) {
		t.Errorf("Should not show JSON type field, got:\n%s", plain)
	}
}

func TestMCPToolRendersMarkdownNotRawJSON(t *testing.T) {
	// Test with markdown formatting
	mcpOutput := `{"content":[{"type":"text","text":"**Bold Text**\n\n- Item 1\n- Item 2"}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__test__example",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	result := out.String()
	plain := stripANSI(result)

	// Should render markdown (though we can't test actual bold rendering without checking ANSI codes)
	if !strings.Contains(plain, "Bold Text") {
		t.Errorf("Should extract and render bold text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Item 1") && !strings.Contains(plain, "• Item 1") {
		t.Errorf("Should render list items, got:\n%s", plain)
	}

	// Should NOT show raw JSON
	if strings.Contains(plain, `"content"`) {
		t.Errorf("Should not show raw JSON, got:\n%s", plain)
	}
}

func TestMCPToolLongOutputCollapsesTo3Lines(t *testing.T) {
	// Create output with many lines
	longText := "**Header**\n\nLine 1\n\nLine 2\n\nLine 3\n\nLine 4\n\nLine 5\n\nLine 6"
	mcpOutput := `{"content":[{"type":"text","text":"` + longText + `"}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__test__long_output",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	// Render the viewport to get the collapsed view
	vr := renderViewport(&r.vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	// Should show truncation hint for long output
	if !strings.Contains(plain, "more lines (click to expand)") && !strings.Contains(plain, "… +") {
		// The specific truncation message may vary, but there should be some indication
		// Let's check if not all lines are visible
		lineCount := strings.Count(plain, "Line ")
		if lineCount >= 6 {
			t.Errorf("Long output should be collapsed, showing all %d lines:\n%s", lineCount, plain)
		}
	}
}

func TestMCPOutputSectionTextExtractsMultipleContentItems(t *testing.T) {
	// Test the mcpOutputSectionText function directly
	content := `output:\n\n` + "```" + `json\n{\n  \"output\": \"{\\"content\\":[{\\"type\\":\\"text\\",\\"text\\":\\"**Exploration\\"}]}\"\n}\n` + "```" + ``
	result := mcpOutputSectionText(content)

	if !strings.Contains(result, "**Exploration") {
		t.Errorf("Should extract first text, got: %s", result)
	}
}

func TestMCPOutputSectionTextExtractsMultipleContentItems2(t *testing.T) {
	// Test the mcpOutputSectionText function directly
	content := "output:\n```json\n{\"content\":[{\"type\":\"text\",\"text\":\"First\"},{\"type\":\"text\",\"text\":\"Second\"}]}\n```"

	result := mcpOutputSectionText(content)

	if !strings.Contains(result, "First") {
		t.Errorf("Should extract first text, got: %s", result)
	}
	if !strings.Contains(result, "Second") {
		t.Errorf("Should extract second text, got: %s", result)
	}

	// Should join text blocks with a blank line so each stays a distinct
	// Markdown region (a single "\n" would fold a following bold header into
	// the previous paragraph as a soft break).
	if result != "First\n\nSecond" {
		t.Errorf("Should join texts with a blank line, got: %q", result)
	}
}

func TestMCPOutputSectionTextUnwrapsStructuredOutputContent(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":"{\"content\":[{\"type\":\"text\",\"text\":\"**First**\"},{\"type\":\"resource\",\"text\":\"Second\"},{\"type\":\"image\",\"mimeType\":\"image/png\"}],\"trace\":\"do not display\"}"}` +
		"\n```"

	result := mcpOutputSectionText(content)
	if result != "**First**\n\nSecond" {
		t.Fatalf("structured output text = %q, want ordered content text", result)
	}
}

func TestMCPToolStructuredOutputRendersOnlyContentText(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":{"content":[{"type":"text","text":"**First Section**\n\nFirst paragraph."},{"type":"resource","text":"**Second Section**\n\nSecond paragraph."},{"type":"image","mimeType":"image/png"}],"trace":"do not display"},"request_id":"hidden"}` +
		"\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	for _, want := range []string{"First Section", "First paragraph", "Second Section", "Second paragraph"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered MCP output missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{`"output"`, `"content"`, `"type"`, "trace", "request_id", "do not display", "image/png"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("rendered MCP output leaked %q:\n%s", unwanted, plain)
		}
	}
}

func TestMCPToolStructuredOutputWithoutTextSuppressesRawJSON(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":{"content":[{"type":"image","mimeType":"image/png"}],"trace":"do not display"}}` +
		"\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "(no output)") {
		t.Fatalf("empty MCP content envelope should render the empty-output state:\n%s", plain)
	}
	for _, unwanted := range []string{`"output"`, `"content"`, `"type"`, "trace", "do not display", "image/png"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("empty MCP content envelope leaked %q:\n%s", unwanted, plain)
		}
	}
}

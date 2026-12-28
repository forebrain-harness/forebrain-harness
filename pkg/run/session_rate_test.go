package run

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

type sessionRateEventProbe struct {
	mu     sync.Mutex
	events []event.RunEvent
}

func (p *sessionRateEventProbe) Publish(_ context.Context, evt event.RunEvent) error {
	if evt.Type != event.RunEventSessionRate && evt.Type != event.RunEventSubagentRate {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, evt)
	return nil
}

func (p *sessionRateEventProbe) sessionRateEvents() []event.RunEvent {
	return p.eventsOfType(event.RunEventSessionRate)
}

func (p *sessionRateEventProbe) subagentRateEvents() []event.RunEvent {
	return p.eventsOfType(event.RunEventSubagentRate)
}

func (p *sessionRateEventProbe) eventsOfType(eventType string) []event.RunEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []event.RunEvent
	for _, evt := range p.events {
		if evt.Type == eventType {
			out = append(out, evt)
		}
	}
	return out
}

func setupSessionRateTestRunner(t *testing.T) (*Runner, *state.RunStore, *sessionRateEventProbe) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureRunSessions(t, db, "s-rate-1", "s-rate-2", "s-rate-empty")
	runs := &state.RunStore{DB: db}
	sess := state.NewSessionStore(db, "main")
	probe := &sessionRateEventProbe{}
	r := &Runner{Deps: (&Deps{SessionStore: sess, RunRT: runs}).WithConfig(&appcfg.Root{}), Events: probe}
	return r, runs, probe
}

func sessionRateRunAttempt(runID string, call int, output int64, elapsedMs int64) state.LLMAttempt {
	return state.LLMAttempt{
		RunID:        runID,
		Call:         call,
		Attempt:      1,
		ElapsedMs:    elapsedMs,
		OutputTokens: &output,
		Outcome:      state.LLMAttemptSuccess,
	}
}

func decodeSessionRatePayload(t *testing.T, evt event.RunEvent) event.SessionRatePayload {
	t.Helper()
	var payload event.SessionRatePayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("unmarshal session rate payload: %v", err)
	}
	return payload
}

func decodeSubagentRatePayload(t *testing.T, evt event.RunEvent) event.SubagentRatePayload {
	t.Helper()
	var payload event.SubagentRatePayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("unmarshal subagent rate payload: %v", err)
	}
	return payload
}

func TestPublishSessionRatePublishesAndDedups(t *testing.T) {
	ctx := context.Background()
	r, runs, probe := setupSessionRateTestRunner(t)
	rr, err := runs.CreateRun(ctx, "s-rate-1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.InsertLLMAttempt(ctx, sessionRateRunAttempt(rr.ID, 1, 100, 2_000)); err != nil {
		t.Fatal(err)
	}
	// A subagent run dispatched by this session contributes to the subagent's
	// own rate, never to the main agent's.
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "s-rate-1", "child")
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.InsertLLMAttempt(ctx, sessionRateRunAttempt(child.ID, 1, 500, 1_000)); err != nil {
		t.Fatal(err)
	}

	if !PublishSessionRate(r, rr.ID, "s-rate-1") {
		t.Fatal("first PublishSessionRate = false, want true")
	}
	events := probe.sessionRateEvents()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].RunID != rr.ID || events[0].SessionID != "s-rate-1" || events[0].Type != event.RunEventSessionRate {
		t.Fatalf("event routing = %+v", events[0])
	}
	if got, want := decodeSessionRatePayload(t, events[0]), (event.SessionRatePayload{CompletionTokens: 100, LLMMs: 2_000, OutputTokensPerSecond: 50}); got != want {
		t.Fatalf("payload = %+v, want %+v", got, want)
	}

	if PublishSessionRate(r, rr.ID, "s-rate-1") {
		t.Fatal("unchanged PublishSessionRate = true, want false (dedup)")
	}
	if got := len(probe.sessionRateEvents()); got != 1 {
		t.Fatalf("events after duplicate = %d, want 1", got)
	}

	if err := runs.InsertLLMAttempt(ctx, sessionRateRunAttempt(rr.ID, 2, 90, 1_000)); err != nil {
		t.Fatal(err)
	}
	if !PublishSessionRate(r, rr.ID, "s-rate-1") {
		t.Fatal("changed PublishSessionRate = false, want true")
	}
	events = probe.sessionRateEvents()
	if len(events) != 2 {
		t.Fatalf("events after rate change = %d, want 2", len(events))
	}
	if got, want := decodeSessionRatePayload(t, events[1]), (event.SessionRatePayload{CompletionTokens: 190, LLMMs: 3_000, OutputTokensPerSecond: 63.3}); got != want {
		t.Fatalf("second payload = %+v, want %+v", got, want)
	}
}

func TestPublishSessionRateResolvesSessionAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	r, runs, probe := setupSessionRateTestRunner(t)
	rr, err := runs.CreateRun(ctx, "s-rate-2", "resolve sid")
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.InsertLLMAttempt(ctx, sessionRateRunAttempt(rr.ID, 1, 25, 1_000)); err != nil {
		t.Fatal(err)
	}
	if !PublishSessionRate(r, rr.ID, "") {
		t.Fatal("PublishSessionRate with empty sid = false, want true")
	}
	events := probe.sessionRateEvents()
	if len(events) != 1 || events[0].SessionID != "s-rate-2" || events[0].RunID != rr.ID {
		t.Fatalf("resolved session events = %+v", events)
	}

	emptyRun, err := runs.CreateRun(ctx, "s-rate-empty", "unmeasured")
	if err != nil {
		t.Fatal(err)
	}
	if PublishSessionRate(r, emptyRun.ID, "s-rate-empty") {
		t.Fatal("PublishSessionRate for unmeasured session = true, want false")
	}
	if PublishSessionRate(r, "no-such-run", "") {
		t.Fatal("PublishSessionRate for unknown run = true, want false")
	}
	if len(probe.sessionRateEvents()) != 1 {
		t.Fatalf("events after no-reading calls = %d, want 1", len(probe.sessionRateEvents()))
	}
	if PublishSessionRate(nil, rr.ID, "s-rate-2") {
		t.Fatal("PublishSessionRate(nil runner) = true, want false")
	}
	noSink := &Runner{Deps: &Deps{RunRT: runs}}
	if PublishSessionRate(noSink, rr.ID, "s-rate-2") {
		t.Fatal("PublishSessionRate(nil Events) = true, want false")
	}
	if PublishSessionRate(&Runner{Events: probe}, rr.ID, "s-rate-2") {
		t.Fatal("PublishSessionRate(nil RunRT) = true, want false")
	}
	if _, ok := mainAgentRate(nil, "s-rate-2"); ok {
		t.Fatal("mainAgentRate(nil runner) ok = true, want false")
	}
	if _, ok := subagentRate(nil, rr.ID); ok {
		t.Fatal("subagentRate(nil runner) ok = true, want false")
	}
}

func TestAttemptLedgerPublishesSessionRate(t *testing.T) {
	ctx := context.Background()
	r, runs, probe := setupSessionRateTestRunner(t)
	rr, err := runs.CreateRun(ctx, "s-rate-1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	ledger := newLLMAttemptLedger(runs)
	ledger.onRecord = r.publishSessionRateForRun
	wrapped := wrapNetworkRetryLLM(&ledgerRetryLLM{}, 3, 0, ledger)

	callCtx := tool.WithRunID(ctx, rr.ID)
	callCtx = llm.WithStreamSink(callCtx, &llm.StreamSink{})
	callCtx, _ = llm.WithStreamProgress(callCtx)
	res, err := wrapped.Execute(callCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want full answer", res)
	}

	events := probe.sessionRateEvents()
	if len(events) != 1 {
		t.Fatalf("ledger hook events = %d, want 1 (%+v)", len(events), events)
	}
	if events[0].RunID != rr.ID || events[0].SessionID != "s-rate-1" {
		t.Fatalf("ledger hook event routing = %+v", events[0])
	}
	payload := decodeSessionRatePayload(t, events[0])
	if payload.CompletionTokens != 30 || payload.LLMMs <= 0 || payload.OutputTokensPerSecond <= 0 {
		t.Fatalf("ledger hook payload = %+v, want 30 completion tokens and positive rate", payload)
	}
}

func TestAttemptLedgerPublishesSubagentRate(t *testing.T) {
	ctx := context.Background()
	r, runs, probe := setupSessionRateTestRunner(t)
	mainRun, err := runs.CreateRun(ctx, "s-rate-1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	child, err := runs.CreateSubagentRun(ctx, mainRun.ID, "s-rate-1", "child task")
	if err != nil {
		t.Fatal(err)
	}
	ledger := newLLMAttemptLedger(runs)
	ledger.onRecord = r.publishSessionRateForRun
	wrapped := wrapNetworkRetryLLM(&ledgerRetryLLM{}, 3, 0, ledger)

	const agentID = "subagent-abc123"
	callCtx := tool.WithHookAgentID(tool.WithRunID(ctx, child.ID), agentID)
	callCtx = llm.WithStreamSink(callCtx, &llm.StreamSink{})
	callCtx, _ = llm.WithStreamProgress(callCtx)
	if _, err := wrapped.Execute(callCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if got := probe.sessionRateEvents(); len(got) != 0 {
		t.Fatalf("main rate events = %+v, want none for a subagent attempt", got)
	}
	events := probe.subagentRateEvents()
	if len(events) != 1 {
		t.Fatalf("subagent rate events = %d, want 1 (%+v)", len(events), events)
	}
	if events[0].RunID != child.ID || events[0].SessionID != "s-rate-1" {
		t.Fatalf("subagent rate event routing = %+v", events[0])
	}
	payload := decodeSubagentRatePayload(t, events[0])
	if payload.AgentID != agentID {
		t.Fatalf("payload agent = %q, want %q", payload.AgentID, agentID)
	}
	if payload.CompletionTokens != 30 || payload.LLMMs <= 0 || payload.OutputTokensPerSecond <= 0 {
		t.Fatalf("subagent rate payload = %+v, want 30 completion tokens and positive rate", payload)
	}

	// An unchanged rounding is not re-broadcast.
	if r.publishSessionRateForRun(callCtx, child.ID); len(probe.subagentRateEvents()) != 1 {
		t.Fatalf("subagent rate events after duplicate = %d, want 1", len(probe.subagentRateEvents()))
	}
	// The main agent's own rate does not include the subagent's tokens.
	if PublishSessionRate(r, mainRun.ID, "s-rate-1") {
		t.Fatal("PublishSessionRate for main run with no attempts = true, want false")
	}
	if got := probe.sessionRateEvents(); len(got) != 0 {
		t.Fatalf("main rate events = %+v, want none", got)
	}
}

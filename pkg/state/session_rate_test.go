package state

import (
	"context"
	"path/filepath"
	"testing"
)

func sessionRateInt64Ptr(v int64) *int64 { return &v }

func insertSessionRateAttempt(t *testing.T, runs *RunStore, runID string, output int64, elapsedMs int64) {
	t.Helper()
	if err := runs.InsertLLMAttempt(context.Background(), LLMAttempt{
		RunID:        runID,
		Call:         1,
		Attempt:      1,
		ElapsedMs:    elapsedMs,
		OutputTokens: sessionRateInt64Ptr(output),
		Outcome:      LLMAttemptSuccess,
	}); err != nil {
		t.Fatalf("InsertLLMAttempt: %v", err)
	}
}

func TestMainAgentAndSubagentRatesProjection(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := &RunStore{DB: db}
	ensureSessionsForRuns(t, db, "s-rate", "s-worker")

	mainRun, err := rt.CreateRun(ctx, "s-rate", "main turn")
	if err != nil {
		t.Fatal(err)
	}
	untimedRun, err := rt.CreateRun(ctx, "s-rate", "untimed turn")
	if err != nil {
		t.Fatal(err)
	}
	// The production shape: a dispatched subagent's run carries the
	// conversation's session id and its parent's run id, so the main agent's
	// rate must leave it out by parent link rather than by session id.
	childRun, err := rt.CreateSubagentRun(ctx, mainRun.ID, "s-rate", "child turn")
	if err != nil {
		t.Fatal(err)
	}
	// A continued subagent's run is recorded under its worker session and
	// hangs off the subagent's own run: it belongs to the subagent's tree.
	continuedRun, err := rt.CreateSubagentRun(ctx, childRun.ID, "s-worker", "continued")
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.SetRunUsage(ctx, untimedRun.ID, LastRunUsage{CompletionTokens: 9_999, LLMCalls: 1, LLMMs: 0}); err != nil {
		t.Fatal(err)
	}
	insertSessionRateAttempt(t, rt, mainRun.ID, 200, 3_000)
	insertSessionRateAttempt(t, rt, childRun.ID, 100, 1_500)
	insertSessionRateAttempt(t, rt, continuedRun.ID, 50, 500)

	got, ok := rt.MainAgentRate(ctx, "s-rate")
	want := SessionRate{CompletionTokens: 200, LLMMs: 3_000, OutputTokensPerSecond: 66.7}
	if !ok || got != want {
		t.Fatalf("MainAgentRate = %+v, %v; want %+v, true", got, ok, want)
	}
	got, ok = rt.SubagentRate(ctx, childRun.ID)
	want = SessionRate{CompletionTokens: 150, LLMMs: 2_000, OutputTokensPerSecond: 75}
	if !ok || got != want {
		t.Fatalf("SubagentRate(child) = %+v, %v; want %+v, true", got, ok, want)
	}
	got, ok = rt.SubagentRate(ctx, continuedRun.ID)
	want = SessionRate{CompletionTokens: 150, LLMMs: 2_000, OutputTokensPerSecond: 75}
	if !ok || got != want {
		t.Fatalf("SubagentRate(continued) = %+v, %v; want the whole subagent tree %+v, true", got, ok, want)
	}
	if got, ok := rt.SubagentRate(ctx, mainRun.ID); ok {
		t.Fatalf("SubagentRate(main run) = %+v, true; want no reading for a top-level run", got)
	}
}

func TestMainAgentAndSubagentRatesNoReadingCases(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := &RunStore{DB: db}
	ensureSessionsForRuns(t, db, "s-empty", "s-zero", "s-tiny")

	if _, err := rt.CreateRun(ctx, "s-empty", "no attempts"); err != nil {
		t.Fatal(err)
	}
	zeroRun, err := rt.CreateRun(ctx, "s-zero", "zero ms")
	if err != nil {
		t.Fatal(err)
	}
	tinyRun, err := rt.CreateRun(ctx, "s-tiny", "tiny rate")
	if err != nil {
		t.Fatal(err)
	}
	untimedChild, err := rt.CreateSubagentRun(ctx, zeroRun.ID, "s-zero", "untimed child")
	if err != nil {
		t.Fatal(err)
	}
	insertSessionRateAttempt(t, rt, zeroRun.ID, 100, 0)
	insertSessionRateAttempt(t, rt, tinyRun.ID, 1, 100_000)

	for _, sid := range []string{"", "   ", "no-such-session", "s-empty", "s-zero", "s-tiny"} {
		if got, ok := rt.MainAgentRate(ctx, sid); ok {
			t.Fatalf("MainAgentRate(%q) = %+v, true; want no reading", sid, got)
		}
	}
	for _, rid := range []string{"", "   ", "no-such-run", zeroRun.ID, untimedChild.ID, tinyRun.ID} {
		if got, ok := rt.SubagentRate(ctx, rid); ok {
			t.Fatalf("SubagentRate(%q) = %+v, true; want no reading", rid, got)
		}
	}
	var nilStore *RunStore
	if _, ok := nilStore.MainAgentRate(ctx, "s-empty"); ok {
		t.Fatal("nil RunStore MainAgentRate returned ok=true")
	}
	if _, ok := nilStore.SubagentRate(ctx, zeroRun.ID); ok {
		t.Fatal("nil RunStore SubagentRate returned ok=true")
	}
	if _, ok := (&RunStore{}).MainAgentRate(ctx, "s-empty"); ok {
		t.Fatal("nil DB RunStore MainAgentRate returned ok=true")
	}
	if _, ok := (&RunStore{}).SubagentRate(ctx, zeroRun.ID); ok {
		t.Fatal("nil DB RunStore SubagentRate returned ok=true")
	}
}

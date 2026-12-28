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

func TestSessionRateProjectionAndTotals(t *testing.T) {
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
	childRun, err := rt.CreateSubagentRun(ctx, mainRun.ID, "s-worker", "child turn")
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.SetRunUsage(ctx, untimedRun.ID, LastRunUsage{CompletionTokens: 9_999, LLMCalls: 1, LLMMs: 0}); err != nil {
		t.Fatal(err)
	}
	insertSessionRateAttempt(t, rt, mainRun.ID, 200, 3_000)
	insertSessionRateAttempt(t, rt, childRun.ID, 100, 1_500)

	got, ok := rt.SessionRate(ctx, "s-rate")
	want := (SessionRate{CompletionTokens: 300, LLMMs: 4_500, OutputTokensPerSecond: 66.7})
	if !ok || got != want {
		t.Fatalf("SessionRate = %+v, %v; want %+v, true", got, ok, want)
	}
	tokens, ms, err := rt.SessionOutputRate(ctx, "s-rate")
	if err != nil || tokens != 300 || ms != 4_500 {
		t.Fatalf("SessionOutputRate = %d, %d, %v; want 300, 4500, nil", tokens, ms, err)
	}
}

func TestSessionRateNoReadingCases(t *testing.T) {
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
	insertSessionRateAttempt(t, rt, zeroRun.ID, 100, 0)
	insertSessionRateAttempt(t, rt, tinyRun.ID, 1, 100_000)

	for _, sid := range []string{"", "   ", "no-such-session", "s-empty", "s-zero", "s-tiny"} {
		if got, ok := rt.SessionRate(ctx, sid); ok {
			t.Fatalf("SessionRate(%q) = %+v, true; want no reading", sid, got)
		}
	}
	if tokens, ms, err := rt.SessionOutputRate(ctx, "s-tiny"); err != nil || tokens != 1 || ms != 100_000 {
		t.Fatalf("SessionOutputRate(s-tiny) = %d, %d, %v; want 1, 100000, nil", tokens, ms, err)
	}
	var nilStore *RunStore
	if _, ok := nilStore.SessionRate(ctx, "s-empty"); ok {
		t.Fatal("nil RunStore SessionRate returned ok=true")
	}
	if _, ok := (&RunStore{}).SessionRate(ctx, "s-empty"); ok {
		t.Fatal("nil DB RunStore SessionRate returned ok=true")
	}
}

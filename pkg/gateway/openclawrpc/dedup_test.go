package openclawrpc

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

func setupDedupStores(t *testing.T) (*state.SessionStore, *state.RunStore, *state.RunStore) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "dedup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ss := state.NewSessionStore(db, "main")
	for _, sid := range []string{"sess-a", "sess-b", "sess-c"} {
		if err := ss.Ensure(ctx, sid, sid); err != nil {
			t.Fatal(err)
		}
	}
	rsA := &state.RunStore{DB: db, Owner: "replica-a"}
	rsB := &state.RunStore{DB: db, Owner: "replica-b"}
	return ss, rsA, rsB
}

func TestDedupTwoServersReplayLiveAndRaceLoser(t *testing.T) {
	ss, rsA, rsB := setupDedupStores(t)
	ctx := context.Background()

	// A creates run for key K and finishes; B replays with identical terminal.
	const key = "gateway-ws-round-replay-1"
	a1, err := admitRunByID(ctx, rsA, key, "sess-a", "hello", time.Now())
	if err != nil || a1.kind != admitExecute {
		t.Fatalf("first admit = %+v err=%v, want admitExecute", a1, err)
	}
	// Live same key on B: no second execution.
	liveB, err := admitRunByID(ctx, rsB, key, "sess-a", "hello", time.Now())
	if err != nil || liveB.kind != admitLive {
		t.Fatalf("live same-key admit = %+v err=%v, want admitLive (no rerun)", liveB, err)
	}

	// Append answer row for LastAssistantTextForRun and finish run on A.
	if err := ss.AppendMessageSequenceForRun(ctx, "sess-a", key, []llm.Message{
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: llm.ContentTypeText, Text: "shared-answer"}}},
	}, "gpt-test", ""); err != nil {
		t.Fatal(err)
	}
	if err := rsA.SetStatus(ctx, key, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	text, err := ss.LastAssistantTextForRun(ctx, key)
	if err != nil || text != "shared-answer" {
		t.Fatalf("LastAssistantTextForRun = %q err=%v", text, err)
	}
	replayB, err := admitRunByID(ctx, rsB, key, "sess-a", "hello", time.Now())
	if err != nil || replayB.kind != admitReplayDone {
		t.Fatalf("terminal replay admit = %+v err=%v, want admitReplayDone", replayB, err)
	}
	lcA, resA, errA := terminalFrames(replayB.run.ID, replayB.run.Status, text, "")
	lcB, resB, errB := terminalFrames(replayB.run.ID, replayB.run.Status, text, "")
	if fmt.Sprint(lcA, resA, errA) != fmt.Sprint(lcB, resB, errB) {
		t.Fatal("replayed terminal frames differ between replicas")
	}
	if lcA["phase"] != "end" || resA.(map[string]any)["status"] != "ok" {
		t.Fatalf("done mapping wrong: %v %v", lcA, resA)
	}

	// PK unique conflict on different session: CreateRunWithID re-reads and returns created=false.
	conflict, created, cerr := rsB.CreateRunWithID(ctx, key, "sess-b", "other session same key")
	if cerr != nil || created || conflict == nil || conflict.SessionID != "sess-a" {
		t.Fatalf("PK conflict branch = row=%+v created=%v err=%v, want existing sess-a row created=false nil err", conflict, created, cerr)
	}

	// Concurrent same-key admission across two handles: never double-execute, never error.
	const raceKey = "gateway-ws-round-race"
	var wg sync.WaitGroup
	kinds := make([]admitKind, 16)
	errs := make([]error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rs := rsA
			if i%2 == 1 {
				rs = rsB
			}
			ad, err := admitRunByID(context.Background(), rs, raceKey, "sess-c", "race", time.Now())
			kinds[i] = ad.kind
			errs[i] = err
		}(i)
	}
	wg.Wait()
	executes := 0
	for i, k := range kinds {
		if errs[i] != nil {
			t.Fatalf("race loser returned error: %v", errs[i])
		}
		if k == admitExecute {
			executes++
		} else if k != admitLive && k != admitSessionBusy && k != admitReplayDone {
			t.Fatalf("unexpected race kind %v", k)
		}
	}
	if executes != 1 {
		t.Fatalf("executes = %d, want exactly 1", executes)
	}
}

func TestDedupFiveStatusMappingAndExpiryTable(t *testing.T) {
	ss, rsA, _ := setupDedupStores(t)
	_ = ss
	ctx := context.Background()
	now := time.Now()

	cases := []struct {
		status state.RunStatus
		want   admitKind
	}{
		{state.RunStatusDone, admitReplayDone},
		{state.RunStatusCancelled, admitReplayCancelled},
		{state.RunStatusFailed, admitReplayFailed},
		{state.RunStatusRunning, admitLive},
		{state.RunStatusWaitingAction, admitLive},
	}
	for i, tc := range cases {
		id := fmt.Sprintf("five-%d", i)
		_, _, err := rsA.CreateRunWithID(ctx, id, "sess-a", "in")
		if err != nil {
			t.Fatal(err)
		}
		if tc.status != state.RunStatusRunning {
			if err := rsA.SetStatus(ctx, id, tc.status); err != nil {
				t.Fatal(err)
			}
		}
		r, err := rsA.GetRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got := classifyExistingRun(ctx, rsA, r, now)
		if got.kind != tc.want {
			t.Fatalf("status %s classified %v, want %v", tc.status, got.kind, tc.want)
		}
		// Terminal frames: cancelled produces aborted end lifecycle, failed
		// produces error lifecycle and ok:false error in closed code set.
		if tc.status == state.RunStatusCancelled || tc.status == state.RunStatusFailed || tc.status == state.RunStatusDone {
			lc, res, rerr := terminalFrames(id, tc.status, "ans", "boom")
			switch tc.status {
			case state.RunStatusDone:
				if lc["aborted"] != false || lc["stopReason"] != "stop" || rerr != nil || res.(map[string]any)["status"] != "ok" {
					t.Fatalf("done terminal frames bad: %v %v %v", lc, res, rerr)
				}
				if _, hasStatus := lc["status"]; hasStatus {
					t.Fatal("normal end lifecycle must not carry status key")
				}
			case state.RunStatusCancelled:
				if lc["aborted"] != true || lc["status"] != "cancelled" || rerr != nil {
					t.Fatalf("cancelled terminal frames bad: %v %v %v", lc, res, rerr)
				}
			case state.RunStatusFailed:
				if lc["phase"] != "error" || rerr == nil || rerr.Code != CodeUnavailable {
					t.Fatalf("failed terminal frames bad: %v %v %v", lc, res, rerr)
				}
			}
		}
	}

	// Expired window: finished_at_ms 10 minutes ago -> INVALID_REQUEST.
	expID := "five-expired"
	if _, _, err := rsA.CreateRunWithID(ctx, expID, "sess-b", "in"); err != nil {
		t.Fatal(err)
	}
	if err := rsA.SetStatus(ctx, expID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	_, err := rsA.GetRun(ctx, expID)
	if err != nil {
		t.Fatal(err)
	}
	// Set finished_at_ms explicitly into the past via state handle DB.
	if _, err := rsA.DB.ExecContext(ctx, `UPDATE fb_runs SET finished_at_ms=?, started_at_ms=?, worked_ms=? WHERE id=?`, now.Add(-10*time.Minute).UnixMilli(), now.Add(-10*time.Minute).UnixMilli(), 1000, expID); err != nil {
		t.Fatal(err)
	}
	r, err := rsA.GetRun(ctx, expID)
	if err != nil {
		t.Fatal(err)
	}
	got := classifyExistingRun(ctx, rsA, r, now)
	if got.kind != admitReject || got.rpcErr == nil || got.rpcErr.Code != CodeInvalidRequest {
		t.Fatalf("expired key admission = %+v, want INVALID_REQUEST reject", got)
	}
	if got.rpcErr.Details["reason"] == "" {
		t.Fatal("expired rejection missing details.reason")
	}
}

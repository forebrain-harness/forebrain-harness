// The processes panel's engine accessors (plan 520): the running-only
// snapshot, the one stop helper every entry point shares, and the bounded log
// view. These are the red tests written before the accessors existed.
package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

// The panel lists only what is running right now: an exited process stays in
// the registry for `list` and shows a readable log, but never as a panel row.
// Rows are ordered by start time, then id.
func TestBackgroundProcessesListsOnlyRunningSorted(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	first, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start first: %v", err)
	}
	firstID := processTestID(t, first)
	second, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start second: %v", err)
	}
	secondID := processTestID(t, second)
	finished, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "true", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start finished: %v", err)
	}
	finishedID := processTestID(t, finished)
	waitForProcessSettled(t, processRecordForTest(t, st, finishedID))

	got := st.BackgroundProcesses()
	if len(got) != 2 {
		t.Fatalf("running snapshot = %+v, want the two sleeping processes only", got)
	}
	if got[0].ID != firstID || got[1].ID != secondID {
		t.Fatalf("snapshot order = ids %d, %d; want %d, %d (start order)", got[0].ID, got[1].ID, firstID, secondID)
	}
	for _, info := range got {
		if !info.Running {
			t.Fatalf("snapshot row is not running: %+v", info)
		}
		if info.PID <= 0 || info.Command != "sleep 30" || info.WorkDir != projectDir {
			t.Fatalf("snapshot row facts = %+v", info)
		}
		if info.SessionID != "sess-1" {
			t.Fatalf("snapshot row session = %q, want sess-1", info.SessionID)
		}
		if info.LogPath == "" || info.StartedAtMS <= 0 {
			t.Fatalf("snapshot row log/time = %+v", info)
		}
	}

	// The finished process is still readable through the log view and never
	// through the snapshot: history is `list`'s, not the panel's.
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: firstID, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill first: %v", err)
	}
	if _, err := callProcess(t, tl, ctx, ProcessInput{Action: "kill", ID: secondID, Reason: "test cleanup"}); err != nil {
		t.Fatalf("kill second: %v", err)
	}
	if rows := st.BackgroundProcesses(); len(rows) != 0 {
		t.Fatalf("snapshot after kills = %+v, want empty", rows)
	}
	view, err := st.BackgroundProcessLog(finishedID, 100)
	if err != nil {
		t.Fatalf("log of an exited process: %v", err)
	}
	if view.Running || view.ID != finishedID {
		t.Fatalf("exited process log view = %+v", view)
	}
}

// The panel's stop is a stop like any other: it suppresses the exit wake
// (plan 518), records the reason the snapshot and `list` show, and kills the
// process group through the shared helper. The process ends and the
// conversation is not woken.
func TestKillBackgroundProcessSuppressesExitWakeAndRecordsReason(t *testing.T) {
	st, tl, _, notes, projectDir := newProcessExitHarness(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	const reason = "stopped by the user from the processes panel"
	info, err := st.KillBackgroundProcess(id, reason)
	if err != nil {
		t.Fatalf("KillBackgroundProcess: %v", err)
	}
	if info.Running {
		t.Fatalf("stop answered running:true: %+v", info)
	}
	if info.ID != id || info.KillReason != reason || info.Command != "sleep 30" {
		t.Fatalf("stop snapshot = %+v, want the killed process with its reason", info)
	}
	waitForProcessSettled(t, processRecordForTest(t, st, id))
	// The exit is the stop's doing: the dispatcher must never receive a note
	// for it, and a claim on it must be refused.
	time.Sleep(150 * time.Millisecond)
	if got := len(notes.all()); got != 0 {
		t.Fatalf("a panel stop woke the conversation (%d note(s))", got)
	}
	if st.ClaimProcessExitDelivery(id) {
		t.Fatal("a panel-stopped process remained claimable for a wake")
	}
	if rows := st.BackgroundProcesses(); len(rows) != 0 {
		t.Fatalf("stopped process still listed: %+v", rows)
	}
	// `list` keeps the record and now says why it ended.
	listed, err := callProcess(t, tl, ctx, ProcessInput{Action: "list"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	entries, _ := listed["processes"].([]any)
	if len(entries) != 1 {
		t.Fatalf("list = %+v, want the one record", listed)
	}
	entry, _ := entries[0].(map[string]any)
	if got, _ := entry["kill_reason"].(string); got != reason {
		t.Fatalf("list kill_reason = %q, want %q (entry %+v)", got, reason, entry)
	}
	if running, _ := entry["running"].(bool); running {
		t.Fatalf("list still reports the stopped process running: %+v", entry)
	}
}

// Stopping a process that already exited is the state the caller asked for:
// success with running:false, repeatable. An id this state never held is the
// one not-found answer.
func TestKillBackgroundProcessIsIdempotentAndUnknownIDIsNotFound(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "true", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	waitForProcessSettled(t, processRecordForTest(t, st, id))

	for round := 1; round <= 2; round++ {
		info, err := st.KillBackgroundProcess(id, "stop an exited process")
		if err != nil {
			t.Fatalf("round %d: stopping an exited process failed: %v", round, err)
		}
		if info.Running {
			t.Fatalf("round %d: exited process reports running: %+v", round, info)
		}
		if info.KillReason != "stop an exited process" {
			t.Fatalf("round %d: kill reason = %q", round, info.KillReason)
		}
	}

	for _, unknown := range []int{999999, 0, -3} {
		if _, err := st.KillBackgroundProcess(unknown, "x"); !errors.Is(err, ErrProcessNotFound) {
			t.Fatalf("stop of unknown id %d = %v, want ErrProcessNotFound", unknown, err)
		}
		if _, err := st.BackgroundProcessLog(unknown, 10); !errors.Is(err, ErrProcessNotFound) {
			t.Fatalf("log of unknown id %d = %v, want ErrProcessNotFound", unknown, err)
		}
	}
}

// A process that does not exit within the bounded settle is reported as still
// running — never as a success the caller would remove the row for — and the
// stop returns in bounded time, not when the process feels like it.
func TestKillBackgroundProcessBoundedSettleReportsStillRunning(t *testing.T) {
	previous := processKillSettleTimeout
	processKillSettleTimeout = 40 * time.Millisecond
	t.Cleanup(func() { processKillSettleTimeout = previous })

	st := NewState(t.TempDir())
	// A zero ProcessHandle never reports exited and its Kill is a no-op: the
	// stubborn process the bounded settle is meant to bound.
	rec := &processRecord{
		id: 7, handle: &safety.ProcessHandle{}, command: "stubborn", workDir: t.TempDir(),
		sessionID: "sess-stubborn", logPath: filepath.Join(t.TempDir(), "7.log"),
		startedAt: time.Now(), settled: make(chan struct{}),
	}
	st.processRegistryFor().add(rec)

	begin := time.Now()
	info, err := st.KillBackgroundProcess(7, "try to stop it")
	elapsed := time.Since(begin)
	if !errors.Is(err, ErrProcessStillRunning) {
		t.Fatalf("stop of a stubborn process = %v, want ErrProcessStillRunning", err)
	}
	if !info.Running || info.ID != 7 || info.KillReason != "try to stop it" {
		t.Fatalf("stubborn stop snapshot = %+v", info)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("the bounded stop took %s, want a bounded wait", elapsed)
	}
	if rows := st.BackgroundProcesses(); len(rows) != 1 || rows[0].ID != 7 {
		t.Fatalf("a process still running after the stop left the snapshot: %+v", rows)
	}
}

// The reason a stop writes and the running state a snapshot reads are settled
// under the registry's one mutex: a list racing a stop sees the row with no
// reason, with the reason, or gone — never a torn pair and never a data race.
func TestBackgroundProcessSnapshotsRaceWithStop(t *testing.T) {
	st, tl, _, projectDir := newProcessToolForTest(t)
	ctx := processTestContext(projectDir)
	started, err := callProcess(t, tl, ctx, ProcessInput{Action: "start", Command: "sleep 30", WorkDir: projectDir})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := processTestID(t, started)
	const reason = "race reason"

	var wg sync.WaitGroup
	stop := make(chan struct{})
	readers := 8
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, info := range st.BackgroundProcesses() {
					if info.ID == id && info.KillReason != "" && info.KillReason != reason {
						t.Errorf("snapshot carries a torn kill reason: %+v", info)
					}
				}
				listed, err := processList(st)
				if err != nil {
					t.Errorf("processList: %v", err)
					return
				}
				var payload map[string]any
				if err := json.Unmarshal([]byte(listed), &payload); err != nil {
					t.Errorf("list payload %q: %v", listed, err)
					return
				}
				entries, _ := payload["processes"].([]any)
				for _, entry := range entries {
					object, _ := entry.(map[string]any)
					if got, _ := object["kill_reason"].(string); got != "" && got != reason {
						t.Errorf("list carries a torn kill reason: %+v", object)
					}
				}
			}
		}(i)
	}
	info, err := st.KillBackgroundProcess(id, reason)
	if err == nil && info.Running {
		t.Fatalf("stop of a sleeping process reported it still running: %+v", info)
	}
	if err != nil && !errors.Is(err, ErrProcessStillRunning) {
		t.Fatalf("KillBackgroundProcess: %v", err)
	}
	close(stop)
	wg.Wait()
	if rows := st.BackgroundProcesses(); len(rows) != 0 {
		t.Fatalf("final snapshot = %+v, want empty", rows)
	}
}

// The log view is bounded twice over: by lines (at most the requested count,
// clamped to ProcessLogMaxTailLines) and by bytes (at most ProcessLogTailBytes
// read from the end of the file). A single line longer than the window keeps
// what was read; a missing file is an empty tail, not an error.
func TestBackgroundProcessLogBoundsLinesAndBytes(t *testing.T) {
	dir := t.TempDir()
	st := NewState(dir)
	registry := st.processRegistryFor()
	add := func(id int, command, logPath string) {
		registry.add(&processRecord{
			id: id, handle: &safety.ProcessHandle{}, command: command, workDir: dir,
			sessionID: "sess-log", logPath: logPath, startedAt: time.Now(), settled: make(chan struct{}),
		})
	}

	var big strings.Builder
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&big, "line-%04d %s\n", i, strings.Repeat("x", 60))
	}
	bigPath := filepath.Join(dir, "big.log")
	if err := os.WriteFile(bigPath, []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	add(11, "serve --big", bigPath)

	view, err := st.BackgroundProcessLog(11, 50)
	if err != nil {
		t.Fatalf("log view: %v", err)
	}
	if view.Lines != 50 {
		t.Fatalf("log view lines = %d, want 50", view.Lines)
	}
	if len(view.Tail) > ProcessLogTailBytes {
		t.Fatalf("log view tail is %d bytes, want at most %d", len(view.Tail), ProcessLogTailBytes)
	}
	lastLine := fmt.Sprintf("line-%04d %s", 3999, strings.Repeat("x", 60))
	if !strings.HasSuffix(view.Tail, lastLine) {
		t.Fatalf("log view tail does not end at the last line: %q", view.Tail[len(view.Tail)-70:])
	}
	if !view.Truncated || view.Note == "" {
		t.Fatalf("log view of a huge log is not marked truncated: %+v", view)
	}
	if view.Bytes != int64(len(big.String())) || view.ID != 11 || view.Command != "serve --big" || view.LogPath != bigPath {
		t.Fatalf("log view facts = %+v", view)
	}
	if !view.Running {
		t.Fatalf("a running process's log view does not report running: %+v", view)
	}

	// Asking past the cap clamps to ProcessLogMaxTailLines, never more.
	capped, err := st.BackgroundProcessLog(11, 100000)
	if err != nil {
		t.Fatalf("capped log view: %v", err)
	}
	if capped.Lines > ProcessLogMaxTailLines {
		t.Fatalf("capped log view lines = %d, want at most %d", capped.Lines, ProcessLogMaxTailLines)
	}

	// One line longer than the byte window: the tail keeps the bounded window
	// instead of dropping the line entirely.
	singlePath := filepath.Join(dir, "single.log")
	if err := os.WriteFile(singlePath, []byte(strings.Repeat("y", 100*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	add(12, "serve --single", singlePath)
	single, err := st.BackgroundProcessLog(12, 200)
	if err != nil {
		t.Fatalf("single-line log view: %v", err)
	}
	if len(single.Tail) == 0 || len(single.Tail) > ProcessLogTailBytes || single.Lines != 1 {
		t.Fatalf("single-line log view = lines %d, %d bytes; want one line within %d bytes", single.Lines, len(single.Tail), ProcessLogTailBytes)
	}
	if !single.Truncated {
		t.Fatalf("single-line log view is not marked truncated: %+v", single)
	}

	// A log file that is gone is an empty tail, not an error.
	add(13, "serve --gone", filepath.Join(dir, "gone.log"))
	missing, err := st.BackgroundProcessLog(13, 200)
	if err != nil {
		t.Fatalf("missing log view: %v", err)
	}
	if missing.Tail != "" || missing.Bytes != 0 || missing.Lines != 0 || missing.ID != 13 {
		t.Fatalf("missing log view = %+v, want an empty tail", missing)
	}
}

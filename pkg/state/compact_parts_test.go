package state

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

func summaryMessage(body string) llm.Message {
	return llm.UserMessage(llm.Text(CompactSummaryPrefix + "\n" + body))
}

// TestAppendMessageSequenceRefusesStandaloneSummary guards the source of the
// stacked-handoff-summary bug: a compaction summary must never be written as a
// standalone transcript row (it only ever belongs inside a checkpoint's
// ReplacementHistory).
func TestAppendMessageSequenceRefusesStandaloneSummary(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(openSessionDB(t), "main")

	run := []llm.Message{
		llm.SystemMessage("instructions"),
		llm.UserMessage(llm.Text("commit all changes")),
		summaryMessage("prior work"),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")}),
	}
	if err := s.AppendMessageSequence(ctx, "s", run, "model", ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListTranscriptMessages(ctx, "s", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got {
		if IsCompactSummaryMessage(m) {
			t.Fatalf("handoff summary was persisted as a standalone transcript row: %q", m.TextContent())
		}
	}
	// The genuine user turn and assistant answer are still persisted.
	if len(got) != 2 {
		t.Fatalf("expected 2 rows (user + assistant), got %d: %+v", len(got), got)
	}
}

// TestProjectionSkipsStrayPostBoundarySummary proves an already-corrupted
// session (stray summary rows sitting after the boundary) self-heals on read:
// the projected model context carries exactly one summary — the authoritative
// one from ReplacementHistory.
func TestProjectionSkipsStrayPostBoundarySummary(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(openSessionDB(t), "main")

	// Persist a checkpoint boundary whose ReplacementHistory holds the summary.
	text := "checkpoint"
	replacement := []llm.Message{
		llm.UserMessage(llm.Text("commit all changes")),
		summaryMessage("authoritative"),
	}
	part := CompactBoundaryPart{Trigger: "auto", Strategy: "local", ReplacementHistory: replacement, WindowNumber: 1, FirstWindowID: "w", WindowID: "w"}
	if err := s.AppendCompactCheckpoint(ctx, "s", text, part, 0, 0); err != nil {
		t.Fatal(err)
	}

	// Simulate the pre-fix corruption: two stray summary rows persisted after
	// the boundary, plus a legitimate assistant row.
	stray := summaryMessage("stale-1")
	if _, err := s.AppendStructuredMessage(ctx, "s", "user", stray.TextContent(), "", MessagePartsJSON(stray, stray.TextContent()), "", "", "", "", MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	stray2 := summaryMessage("stale-2")
	if _, err := s.AppendStructuredMessage(ctx, "s", "user", stray2.TextContent(), "", MessagePartsJSON(stray2, stray2.TextContent()), "", "", "", "", MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, "s", "assistant", "post-compaction reply"); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListTranscriptMessages(ctx, "s", 100)
	if err != nil {
		t.Fatal(err)
	}
	summaries := 0
	for _, m := range got {
		if IsCompactSummaryMessage(m) {
			summaries++
		}
	}
	if summaries != 1 {
		t.Fatalf("expected exactly 1 summary in projected context, got %d: %+v", summaries, previewRoles(got))
	}
	// The post-compaction reply survives.
	found := false
	for _, m := range got {
		if strings.Contains(m.TextContent(), "post-compaction reply") {
			found = true
		}
	}
	if !found {
		t.Fatalf("post-compaction reply missing from projection: %+v", previewRoles(got))
	}
}

func previewRoles(msgs []llm.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		txt := strings.ReplaceAll(m.TextContent(), "\n", " ")
		if len(txt) > 20 {
			txt = txt[:20]
		}
		out = append(out, m.Role+":"+txt)
	}
	return out
}

// checkpointRows counts the checkpoint rows a session holds, which is what a
// second boundary for one window would double.
func checkpointRows(t *testing.T, s *SessionStore, sessionID string) int {
	t.Helper()
	all, err := s.ListAllMessages(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, row := range all {
		if _, ok := ParseCompactBoundaryPart(row.PartsJSON); ok {
			n++
		}
	}
	return n
}

// TestConcurrentCompactionsWriteOneCheckpoint pins the conditional write: two
// compactions of one session that both read "no boundary yet" cannot both
// commit. The loser is refused with ErrCompactBoundaryMoved and writes
// nothing — one checkpoint for the window, no orphan row, and a boundary whose
// replacement history still matches the transcript.
func TestConcurrentCompactionsWriteOneCheckpoint(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(openSessionDB(t), "main")
	if _, err := s.Append(ctx, "s", "user", "history"); err != nil {
		t.Fatal(err)
	}
	part := func(windowID string, windowNumber uint64) CompactBoundaryPart {
		return CompactBoundaryPart{
			Trigger: "auto", Strategy: "local", ReplacementHistory: []llm.Message{summaryMessage("handoff")},
			WindowNumber: windowNumber, FirstWindowID: "w0", PreviousWindowID: "w0", WindowID: windowID,
		}
	}
	// Both compactions read the boundary before either wrote one.
	const expectNoBoundary = 0
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = s.AppendCompactCheckpoint(ctx, "s", "Session compacted", part(fmt.Sprintf("w%d", i), 1), expectNoBoundary, 0)
		}(i)
	}
	close(start)
	wg.Wait()
	committed, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			committed++
		case errors.Is(err, ErrCompactBoundaryMoved):
			refused++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if committed != 1 || refused != 1 {
		t.Fatalf("committed = %d, refused = %d (errs = %v), want one checkpoint and one ErrCompactBoundaryMoved", committed, refused, errs)
	}
	if got := checkpointRows(t, s, "s"); got != 1 {
		t.Fatalf("checkpoint rows = %d, want the single one that won", got)
	}
	boundary, latest, err := s.LatestCompactBoundary(ctx, "s")
	if err != nil || boundary == 0 || latest.WindowNumber != 1 {
		t.Fatalf("boundary = %d %+v err=%v", boundary, latest, err)
	}

	// A later compaction writes against the boundary it read: passing that one
	// commits, passing a stale one is refused and leaves nothing behind.
	if err := s.AppendCompactCheckpoint(ctx, "s", "Session compacted", part("w2", 2), boundary, 0); err != nil {
		t.Fatalf("the next checkpoint, written against the boundary it read: %v", err)
	}
	if err := s.AppendCompactCheckpoint(ctx, "s", "Session compacted", part("w3", 3), expectNoBoundary, 0); !errors.Is(err, ErrCompactBoundaryMoved) {
		t.Fatalf("a stale expectation = %v, want ErrCompactBoundaryMoved", err)
	}
	if got := checkpointRows(t, s, "s"); got != 2 {
		t.Fatalf("checkpoint rows = %d, want two — the refused write must leave nothing behind", got)
	}
}

// TestAppendCompactCheckpointIsOneStateChange pins that a checkpoint row, its
// boundary part and the session's pointer to it land together: the projection
// reads the replacement at once, and a session another primary agent owns is
// refused before anything is written.
func TestAppendCompactCheckpointIsOneStateChange(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	s := NewSessionStore(db, "main")
	_, _ = s.Append(ctx, "s", "user", "old history")
	part := CompactBoundaryPart{Trigger: "manual", Strategy: "local", ReplacementHistory: []llm.Message{summaryMessage("handoff")}, WindowNumber: 1, FirstWindowID: "w", WindowID: "w"}
	if err := s.AppendCompactCheckpoint(ctx, "s", "handoff", part, 0, 0); err != nil {
		t.Fatal(err)
	}
	boundary, latest, err := s.LatestCompactBoundary(ctx, "s")
	if err != nil || boundary == 0 || latest.WindowID != "w" {
		t.Fatalf("boundary = %d %+v err=%v", boundary, latest, err)
	}
	got, err := s.ListTranscriptMessages(ctx, "s", 100)
	if err != nil || len(got) != 1 || !IsCompactSummaryMessage(got[0]) {
		t.Fatalf("projection = %+v err=%v", got, err)
	}

	other := NewSessionStore(db, "someone-else")
	if err := other.AppendCompactCheckpoint(ctx, "s", "stolen", part, boundary, 0); err == nil {
		t.Fatal("another primary agent's session must be refused")
	}
	all, err := s.ListAllMessages(ctx, "s", 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("rows after the refused write = %d err=%v, want the original two", len(all), err)
	}
}

// TestAppendCompactCheckpointRefusesAClearedContext pins the reset check
// inside the boundary transaction: once the context is cleared at or past the
// row a checkpoint summarizes, the checkpoint is refused — no row, no pointer.
// A caller that declares no coverage (coveredRowID 0) is not checked.
func TestAppendCompactCheckpointRefusesAClearedContext(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(openSessionDB(t), "main")
	for i := 0; i < 3; i++ {
		if _, err := s.Append(ctx, "s", "user", fmt.Sprintf("question %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	covered, err := s.LastTranscriptRowID(ctx, "s")
	if err != nil || covered <= 0 {
		t.Fatalf("covered row = %d err=%v, want the third transcript row", covered, err)
	}
	part := CompactBoundaryPart{Trigger: "auto", Strategy: "local", ReplacementHistory: []llm.Message{summaryMessage("handoff")}, WindowNumber: 1, FirstWindowID: "w", WindowID: "w"}
	if _, err := s.SetSessionContextResetToLatest(ctx, "s"); err != nil {
		t.Fatal(err)
	}
	err = s.AppendCompactCheckpoint(ctx, "s", "Session compacted", part, 0, covered)
	if !errors.Is(err, ErrContextResetDuringCompact) {
		t.Fatalf("append after the clear: err = %v, want ErrContextResetDuringCompact", err)
	}
	if boundary, latest, err := s.LatestCompactBoundary(ctx, "s"); err != nil || boundary != 0 {
		t.Fatalf("boundary = %d %+v err=%v, want none: a refused checkpoint leaves no pointer", boundary, latest, err)
	}
	all, err := s.ListAllMessages(ctx, "s", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range all {
		if row.Role == "system" {
			t.Fatalf("a checkpoint row survived the refusal: %+v", row)
		}
	}
	// No declared coverage, no check: the callers that pass 0 keep writing.
	if err := s.AppendCompactCheckpoint(ctx, "s", "Session compacted", part, 0, 0); err != nil {
		t.Fatalf("append with no declared coverage after a clear: %v", err)
	}
	if boundary, _, err := s.LatestCompactBoundary(ctx, "s"); err != nil || boundary == 0 {
		t.Fatalf("boundary = %d err=%v, want the undeclared checkpoint written", boundary, err)
	}
}

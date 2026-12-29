package memory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// partialCitationMessage is the row a writer predating the citation merge
// stored: the report_memory_citations call sits in the parts, its
// memory_citation part does not.
func partialCitationMessage(t *testing.T, note string) llm.Message {
	t.Helper()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("calling")})
	msg.ToolCalls = []llm.ToolCall{{
		ID:   "call-cite-" + note,
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      MemoryCitationToolName,
			Arguments: `{"entries":[{"path":"memory_summary.md","line_start":1,"line_end":2,"note":"` + note + `"}]}`,
		},
	}}
	return msg
}

func citationPartCount(t *testing.T, ctx context.Context, store *state.SessionStore, sessionID string) int {
	t.Helper()
	rows, err := store.ListAllMessages(ctx, sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, row := range rows {
		total += strings.Count(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`)
	}
	return total
}

func TestCitationBackfillRepairsSessionsOutsideTheFirstTree(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	cwd, _, _, err := store.SessionWorkingDir(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-other", "Other", state.SessionBirth{Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	freezeManifest(t, collector.store, "s-main", "cb0|"+projectKey, "i", manifestWithLines(1, 4))
	freezeManifest(t, collector.store, "s-other", "cb1|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-other", partialCitationMessage(t, "second"))

	first, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if first.Counts.Cited != 1 {
		t.Fatalf("first session not repaired: %+v", first.Counts)
	}

	// A second tree in the same store is its own session: it must be repaired
	// on the Collect that walks it, not left behind by the first tree's scan.
	second, err := collector.Collect(ctx, "s-other")
	if err != nil {
		t.Fatal(err)
	}
	if second.Counts.Cited != 1 || len(second.Cited) != 1 {
		t.Fatalf("second session never repaired: counts=%+v cited=%+v parts=%d", second.Counts, second.Cited, citationPartCount(t, ctx, store, "s-other"))
	}
	if got := citationPartCount(t, ctx, store, "s-other"); got != 1 {
		t.Fatalf("second session memory_citation parts = %d, want 1", got)
	}
	again, err := collector.Collect(ctx, "s-other")
	if err != nil {
		t.Fatal(err)
	}
	if again.Counts.Cited != 1 || citationPartCount(t, ctx, store, "s-other") != 1 {
		t.Fatalf("second session repair not idempotent: counts=%+v parts=%d", again.Counts, citationPartCount(t, ctx, store, "s-other"))
	}
}

func TestCitationBackfillKeepsAConcurrentPartsUpdate(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cc0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "second"))

	rows, err := store.ListAllMessages(ctx, "s-main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("fixture: %d rows, want 2", len(rows))
	}
	first, second := rows[0], rows[1]
	stripped, strippedCalls := state.StripUnansweredToolCalls(second.PartsJSON, map[string]struct{}{})
	if !strippedCalls {
		t.Fatal("fixture: the second row should carry a strippable tool call")
	}
	// A concurrent writer rewrites the second row between the repair pass's
	// scan and its write to that row, exactly as the transcript repair does
	// when it strips unanswered tool calls. The trigger fires on the repair's
	// own write to the first row, so the interleaving needs no sleep.
	trigger := fmt.Sprintf(`CREATE TRIGGER citation_backfill_concurrent_writer AFTER UPDATE ON fb_messages
WHEN NEW.id = %d
BEGIN
  UPDATE fb_messages SET parts = '%s' WHERE id = %d;
END`, first.RowID, strings.ReplaceAll(stripped, "'", "''"), second.RowID)
	if _, err := store.DB().ExecContext(ctx, trigger); err != nil {
		t.Fatal(err)
	}

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	after, err := store.ListAllMessages(ctx, "s-main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := after[1].PartsJSON; got != stripped {
		t.Fatalf("the repair overwrote the concurrent update to row %d:\n got %s\nwant %s", second.RowID, got, stripped)
	}
	if !strings.Contains(after[0].PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
		t.Fatalf("the repaired row carries no memory_citation part: %s", after[0].PartsJSON)
	}
	if recall.Counts.Cited != 1 {
		t.Fatalf("cited = %d, want the one row the repair kept: %+v", recall.Counts.Cited, recall.Cited)
	}
}

func TestCitationBackfillFailureLeavesRecallStanding(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cd0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))

	// Every write to the table is refused while reads still work, which is
	// what a read-only database, a lock or a revoked permission leaves.
	if _, err := store.DB().ExecContext(ctx, `CREATE TRIGGER citation_backfill_read_only BEFORE UPDATE ON fb_messages
BEGIN SELECT RAISE(ABORT, 'attempt to write a readonly database'); END`); err != nil {
		t.Fatal(err)
	}

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatalf("a repair that cannot write must not fail the read: %v", err)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || len(recall.Cited) != 0 {
		t.Fatalf("counts must stay honest without the repair: %+v cited=%+v", recall.Counts, recall.Cited)
	}
}

// TestCitationBackfillWritesThroughTheConditionalStatement pins the write the
// row repair goes through. The store's UpdateMessageParts carries no condition
// on the old bytes, so the row a concurrent writer commits between the
// repair's fresh read and its UPDATE would be overwritten; the repair must
// hand its write the bytes that read saw and take the store's conditional
// statement instead.
func TestCitationBackfillWritesThroughTheConditionalStatement(t *testing.T) {
	src, err := os.ReadFile("citation_backfill.go") // go test runs in pkg/memory
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if n := strings.Count(body, "store.UpdateMessagePartsIfUnchanged("); n != 1 {
		t.Fatalf("conditional writes = %d, want 1: an unconditional write overwrites a concurrent writer's commit", n)
	}
	if n := strings.Count(body, "store.UpdateMessageParts("); n != 0 {
		t.Fatalf("unconditional writes = %d, want 0: the repair must not overwrite a row another writer changed", n)
	}
}

// TestCitationBackfillRefusesAStaleRowWrite covers the window the fresh read
// cannot close on its own: a writer that commits after the repair read a row
// and before its UPDATE. The repair's write is conditional on the bytes it
// read, so that writer keeps its update and the row is left alone, while the
// same write against the bytes the row really holds lands.
func TestCitationBackfillRefusesAStaleRowWrite(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "cf0|"+projectKey, "i", manifestWithLines(1, 4))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "first"))
	appendStoredMessage(t, store, "s-main", partialCitationMessage(t, "second"))

	rowsOf := func() []state.Message {
		t.Helper()
		rows, err := store.ListAllMessages(ctx, "s-main", 0)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	plannedParts := func(row state.Message) string {
		t.Helper()
		parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			t.Fatalf("fixture: row %d does not parse: %s", row.RowID, row.PartsJSON)
		}
		citation := CitationFromToolCalls(parsed.ToolCalls)
		if citation == nil {
			t.Fatalf("fixture: row %d carries no citation call: %s", row.RowID, row.PartsJSON)
		}
		parts, err := appendMemoryCitationPart(row.PartsJSON, citation)
		if err != nil {
			t.Fatal(err)
		}
		return parts
	}
	rows := rowsOf()
	if len(rows) != 2 {
		t.Fatalf("fixture: %d rows, want 2", len(rows))
	}
	kept, moved := rows[0], rows[1]

	// The first row still holds the bytes the caller read, so its write lands.
	updated, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), kept.RowID, plannedParts(kept), kept.PartsJSON)
	if err != nil || !updated {
		t.Fatalf("conditional write on the bytes row %d holds: updated=%v err=%v, want true", kept.RowID, updated, err)
	}
	if got := rowsOf()[0].PartsJSON; got != plannedParts(kept) {
		t.Fatalf("row %d holds %s, want the repaired parts %s", kept.RowID, got, plannedParts(kept))
	}

	// A concurrent writer — the transcript repair stripping unanswered tool
	// calls — commits to the second row after its bytes were read.
	stale := plannedParts(moved)
	stripped, strippedCalls := state.StripUnansweredToolCalls(moved.PartsJSON, map[string]struct{}{})
	if !strippedCalls {
		t.Fatal("fixture: the second row carries no strippable tool call")
	}
	if err := store.UpdateMessageParts(ctx, store.DB(), moved.RowID, stripped); err != nil {
		t.Fatal(err)
	}

	updated, err = store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), moved.RowID, stale, moved.PartsJSON)
	if err != nil || updated {
		t.Fatalf("the stale write against row %d: updated=%v err=%v, want false with no error", moved.RowID, updated, err)
	}
	if got := rowsOf()[1].PartsJSON; got != stripped {
		t.Fatalf("the refused write changed row %d:\n got %s\nwant %s", moved.RowID, got, stripped)
	}

	// The repair that walks the session afterwards reads the bytes that
	// survived: the first row is already repaired, the second no longer cites,
	// so neither is written and the counts report the one cited row.
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if recall.Counts.Cited != 1 || len(recall.Cited) != 1 {
		t.Fatalf("cited = %d (%+v), want the one row the repair kept", recall.Counts.Cited, recall.Cited)
	}
	final := rowsOf()
	if got := final[1].PartsJSON; got != stripped {
		t.Fatalf("row %d changed during the pass:\n got %s\nwant %s", moved.RowID, got, stripped)
	}
	if strings.Contains(final[1].PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
		t.Fatalf("row %d carries a memory_citation part a refused write appended: %s", moved.RowID, final[1].PartsJSON)
	}
}

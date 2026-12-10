package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestListHistoryFiltersAndCollapsesLatestRecords(t *testing.T) {
	workspace := t.TempDir()

	err := AppendHistory(workspace, HistoryEntry{
		TaskID:      "task-1",
		RunID:       "child-1",
		ParentRunID: "parent-1",
		SessionID:   "session-1",
		Task:        "first",
		Status:      StatusRunning,
		StartedAt:   10,
		UpdatedAt:   10,
	})
	if err != nil {
		t.Fatalf("append running: %v", err)
	}
	err = AppendHistory(workspace, HistoryEntry{
		TaskID:      "task-1",
		RunID:       "child-1",
		ParentRunID: "parent-1",
		SessionID:   "session-1",
		Task:        "first",
		Status:      StatusOK,
		Output:      "done",
		StartedAt:   10,
		UpdatedAt:   20,
		FinishedAt:  20,
	})
	if err != nil {
		t.Fatalf("append final: %v", err)
	}
	err = AppendHistory(workspace, HistoryEntry{
		TaskID:      "task-2",
		RunID:       "child-2",
		ParentRunID: "parent-2",
		SessionID:   "session-2",
		Task:        "second",
		Status:      StatusFailed,
		Error:       "boom",
		StartedAt:   12,
		UpdatedAt:   22,
		FinishedAt:  22,
	})
	if err != nil {
		t.Fatalf("append other session: %v", err)
	}
	err = AppendHistory(workspace, HistoryEntry{
		TaskID:      "task-3",
		RunID:       "child-3",
		ParentRunID: "parent-1",
		SessionID:   "session-1",
		Task:        "third",
		Status:      StatusFailed,
		Error:       "bad",
		StartedAt:   15,
		UpdatedAt:   25,
		FinishedAt:  25,
	})
	if err != nil {
		t.Fatalf("append sibling: %v", err)
	}

	list, err := ListHistory(workspace, Query{SessionID: "session-1", Limit: 10})
	if err != nil {
		t.Fatalf("list by session: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 session records, got %d", len(list))
	}
	if list[0].TaskID != "task-3" || list[0].Status != StatusFailed {
		t.Fatalf("unexpected newest record: %#v", list[0])
	}
	if list[1].TaskID != "task-1" || list[1].Status != StatusOK || list[1].Output != "done" {
		t.Fatalf("expected collapsed final record for task-1, got %#v", list[1])
	}

	parentList, err := ListHistory(workspace, Query{ParentRunID: "parent-1", Limit: 10})
	if err != nil {
		t.Fatalf("list by parent: %v", err)
	}
	if len(parentList) != 2 {
		t.Fatalf("expected 2 parent records, got %d", len(parentList))
	}
	if parentList[0].TaskID != "task-3" || parentList[1].TaskID != "task-1" {
		t.Fatalf("unexpected parent ordering: %#v", parentList)
	}
}

func TestListMergedUnboundedMakesOldSubagentCardsReachable(t *testing.T) {
	workspace := t.TempDir()
	for i := 0; i < 300; i++ {
		err := AppendHistory(workspace, HistoryEntry{
			TaskID:    fmt.Sprintf("task-%03d", i),
			RunID:     fmt.Sprintf("run-%03d", i),
			SessionID: "session-long",
			Task:      fmt.Sprintf("task body %03d", i),
			Status:    StatusOK,
			UpdatedAt: int64(i + 1),
		})
		if err != nil {
			t.Fatalf("AppendHistory(%d): %v", i, err)
		}
	}

	got, err := ListMerged(workspace, Query{SessionID: "session-long", Limit: -1})
	if err != nil {
		t.Fatalf("ListMerged: %v", err)
	}
	if len(got) != 300 {
		t.Fatalf("records = %d, want all 300", len(got))
	}
	if got[0].TaskID != "task-299" || got[len(got)-1].TaskID != "task-000" {
		t.Fatalf("unexpected endpoints: first=%q last=%q", got[0].TaskID, got[len(got)-1].TaskID)
	}
}

// A dispatch-time model is remembered as the configured row it is, not only as
// the provider/model pair: two rows of one pair are two rows, and a
// continuation that re-resolved the pair would run on the first of them.
func TestHistoryKeepsTheConfiguredRowOfADispatchTimeModel(t *testing.T) {
	workspace := t.TempDir()
	if err := AppendHistory(workspace, HistoryEntry{
		TaskID:        "task-row",
		RunID:         "child-row",
		SessionID:     "session-row",
		Task:          "review the plan",
		Status:        StatusOK,
		ModelProvider: "openai",
		Model:         "gpt-4o",
		ModelID:       "row-2",
		UpdatedAt:     1,
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	got, err := ListHistory(workspace, Query{SessionID: "session-row", Limit: 0})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 1 || got[0].ModelID != "row-2" || got[0].Model != "gpt-4o" {
		t.Fatalf("record = %+v, want the row id row-2 with its pair", got)
	}
	merged, err := ListMerged(workspace, Query{SessionID: "session-row", Limit: 0})
	if err != nil {
		t.Fatalf("ListMerged: %v", err)
	}
	if len(merged) != 1 || merged[0].ModelID != "row-2" {
		t.Fatalf("merged = %+v, want the row id row-2", merged)
	}
}

// A record written before ids existed carries the pair alone and still reads:
// the row id is empty, which is what tells a reader to resolve the pair.
func TestHistoryReadsARecordWrittenBeforeIds(t *testing.T) {
	workspace := t.TempDir()
	path := historyPath(workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	line := `{"task_id":"task-old","run_id":"child-old","session_id":"session-old","task":"old","status":"ok","model_provider":"openai","model":"gpt-4o","updated_at":1}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("write old record: %v", err)
	}
	got, err := ListHistory(workspace, Query{SessionID: "session-old", Limit: 0})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 1 || got[0].Model != "gpt-4o" || got[0].ModelID != "" {
		t.Fatalf("record = %+v, want the pair with no row id", got)
	}
}

// listHistoryWholeFile is the reader as it was before it scanned from the tail:
// it read the whole ledger into memory and walked its lines backwards. The
// equivalence test below keeps it as the reference the tail scanner has to
// match row for row, so a change in what a reader returns shows up here rather
// than in whichever surface happened to list a subagent.
func listHistoryWholeFile(workspaceRoot string, q Query) ([]HistoryEntry, error) {
	if !filepath.IsAbs(strings.TrimSpace(workspaceRoot)) {
		return []HistoryEntry{}, nil
	}
	raw, err := os.ReadFile(historyPath(workspaceRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	limit := q.Limit
	unbounded := limit < 0
	if limit == 0 {
		limit = 20
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	capacity := limit
	if unbounded {
		capacity = 64
	}
	out := make([]HistoryEntry, 0, capacity)
	seen := make(map[string]struct{}, capacity)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var entry HistoryEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		entry = normalizeEntry(entry)
		if !matchesQuery(entry, q) {
			continue
		}
		key := entryKey(entry)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, entry)
		if !unbounded && len(out) >= limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt == out[j].UpdatedAt {
			if out[i].FinishedAt == out[j].FinishedAt {
				return out[i].StartedAt > out[j].StartedAt
			}
			return out[i].FinishedAt > out[j].FinishedAt
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// writeLedger puts raw lines where the ledger lives, so a test can hold a line
// no writer would produce.
func writeLedger(t *testing.T, workspace string, lines []string, trailingNewline bool) {
	t.Helper()
	path := historyPath(workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw := strings.Join(lines, "\n")
	if trailingNewline {
		raw += "\n"
	}
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write ledger: %v", err)
	}
}

// The tail scanner answers exactly what the whole-file reader answered: the
// same rows, in the same order, for every query shape a caller uses.
func TestListHistoryMatchesTheWholeFileReader(t *testing.T) {
	workspace := t.TempDir()
	writeLedger(t, workspace, []string{
		`{"task_id":"task-a","run_id":"run-a","parent_run_id":"parent-1","session_id":"session-1","task":"first","status":"running","started_at":10,"updated_at":10}`,
		`{"task_id":"task-a","run_id":"run-a","parent_run_id":"parent-1","session_id":"session-1","task":"first","status":"running","started_at":10,"updated_at":15}`,
		`{"task_id":"task-a","run_id":"run-a","parent_run_id":"parent-1","session_id":"session-1","task":"first","status":"ok","output":"done","started_at":10,"updated_at":20,"finished_at":20}`,
		`{"task_id":"task-b","run_id":"run-b","parent_run_id":"parent-2","session_id":"session-2","task":"second","status":"failed","error":"boom","started_at":12,"updated_at":22,"finished_at":22}`,
		`{"task_id":"task-c","run_id":"run-c","parent_run_id":"parent-1","session_id":"session-1","task":"third","status":"failed","error":"bad","started_at":15,"updated_at":25,"finished_at":25}`,
		`{"task_id":"task-broken",`,
		`{"task_id":"task-d","run_id":"run-d","parent_run_id":"parent-1","session_id":"session-1","task":"fourth","status":"running","started_at":30,"updated_at":30}`,
	}, false)

	queries := []Query{
		{SessionID: "session-1", Limit: 10},
		{SessionID: "session-1", Limit: 1},
		{SessionID: "session-1", Limit: 2},
		{SessionID: "session-1", Limit: 20},
		{SessionID: "session-1", Limit: 0},
		{SessionID: "session-1", Limit: -1},
		{SessionID: "session-2", Limit: 10},
		{ParentRunID: "parent-1", Limit: 10},
		{ParentRunID: "parent-1", Limit: -1},
		{ParentRunID: "parent-2", Limit: 1},
		{TaskID: "task-a", Limit: 10},
		{TaskID: "task-c", Limit: -1},
		{RunID: "run-b", Limit: 10},
		{SessionID: "session-nobody", Limit: 10},
		{Limit: -1},
	}
	for _, q := range queries {
		got, err := ListHistory(workspace, q)
		if err != nil {
			t.Fatalf("ListHistory(%+v): %v", q, err)
		}
		want, err := listHistoryWholeFile(workspace, q)
		if err != nil {
			t.Fatalf("listHistoryWholeFile(%+v): %v", q, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ListHistory(%+v) = %#v, want %#v", q, got, want)
		}
	}
}

// A chunk boundary in the middle of a line must not lose or mangle that line:
// with a chunk far narrower than one row, the scan has to stitch every half
// line back together and still reach the first row of the file.
func TestListHistoryScansBackwardsAcrossChunkBoundaries(t *testing.T) {
	workspace := t.TempDir()
	restore := historyScanChunkBytes
	historyScanChunkBytes = 64
	t.Cleanup(func() { historyScanChunkBytes = restore })

	for i := 0; i < 50; i++ {
		if err := AppendHistory(workspace, HistoryEntry{
			TaskID:    fmt.Sprintf("task-%02d", i),
			RunID:     fmt.Sprintf("run-%02d", i),
			SessionID: "session-chunks",
			Task:      fmt.Sprintf("a task body long enough that a single ledger line is wider than the chunk, row %02d", i),
			Status:    StatusOK,
			UpdatedAt: int64(i + 1),
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	got, err := ListHistory(workspace, Query{SessionID: "session-chunks", Limit: 5})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("records = %d, want the newest 5", len(got))
	}
	for i, want := range []string{"task-49", "task-48", "task-47", "task-46", "task-45"} {
		if got[i].TaskID != want {
			t.Fatalf("records[%d] = %q, want %q", i, got[i].TaskID, want)
		}
	}
	if got[0].Task != "a task body long enough that a single ledger line is wider than the chunk, row 49" {
		t.Fatalf("records[0].Task = %q, want the row whole, not the half a chunk held", got[0].Task)
	}

	all, err := ListHistory(workspace, Query{SessionID: "session-chunks", Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory unbounded: %v", err)
	}
	if len(all) != 50 {
		t.Fatalf("records = %d, want all 50", len(all))
	}
	if all[len(all)-1].TaskID != "task-00" {
		t.Fatalf("last record = %q, want the file's first row task-00", all[len(all)-1].TaskID)
	}
}

// countingReaderAt counts what the scanner actually pulls off the ledger.
type countingReaderAt struct {
	r     io.ReaderAt
	reads int
	bytes int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.reads++
	c.bytes += int64(n)
	return n, err
}

// A bounded query is answered from the tail of the ledger: it reads the last
// chunk or two, not the tens of megabytes an append-only ledger grows to.
func TestListHistoryReadsOnlyTheTailWhenTheLimitIsMet(t *testing.T) {
	workspace := t.TempDir()
	restore := historyScanChunkBytes
	historyScanChunkBytes = 4096
	t.Cleanup(func() { historyScanChunkBytes = restore })

	for i := 0; i < 40; i++ {
		if err := AppendHistory(workspace, HistoryEntry{
			TaskID:    fmt.Sprintf("task-%02d", i),
			RunID:     fmt.Sprintf("run-%02d", i),
			SessionID: "session-tail",
			Task:      fmt.Sprintf("row %02d", i),
			Output:    strings.Repeat("x", 1024),
			Status:    StatusOK,
			UpdatedAt: int64(i + 1),
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	f, err := os.Open(historyPath(workspace))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		t.Fatalf("seek: %v", err)
	}
	if size < 40<<10 {
		t.Fatalf("ledger = %d bytes, want at least 40 KiB so the tail read is a real bound", size)
	}

	counter := &countingReaderAt{r: f}
	got, err := scanHistory(counter, size, Query{SessionID: "session-tail", Limit: 2})
	if err != nil {
		t.Fatalf("scanHistory: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("records = %d, want 2", len(got))
	}
	if got[0].TaskID != "task-39" || got[1].TaskID != "task-38" {
		t.Fatalf("records = %q, %q; want the newest two", got[0].TaskID, got[1].TaskID)
	}
	if counter.bytes > 2*4096 {
		t.Fatalf("read %d bytes, want at most two chunks", counter.bytes)
	}
	if counter.reads > 2 {
		t.Fatalf("read %d times, want at most two chunks", counter.reads)
	}
}

// ledgerRows reads the ledger's rows as written, without parsing them. A
// ledger that was never written has no rows.
func ledgerRows(t *testing.T, workspace string) []string {
	t.Helper()
	raw, err := os.ReadFile(historyPath(workspace))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read ledger: %v", err)
	}
	trimmed := strings.TrimSuffix(string(raw), "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

// appendRows writes each entry the way the runtime does.
func appendRows(t *testing.T, workspace string, entries ...HistoryEntry) {
	t.Helper()
	for _, entry := range entries {
		if err := AppendHistory(workspace, entry); err != nil {
			t.Fatalf("append %q: %v", entry.TaskID, err)
		}
	}
}

// Compaction keeps the row a reader would return -- the last one appended under
// each key -- and the rows of every other key, in the order they were written.
func TestCompactHistoryKeepsTheLastRowOfEveryKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	appendRows(t, workspace,
		HistoryEntry{TaskID: "task-a", RunID: "run-a", SessionID: "session-compact", Task: "first", Status: StatusRunning, Output: "one", UpdatedAt: 10},
		HistoryEntry{TaskID: "task-a", RunID: "run-a", SessionID: "session-compact", Task: "first", Status: StatusRunning, Output: "two", UpdatedAt: 20},
		HistoryEntry{TaskID: "task-a", RunID: "run-a", SessionID: "session-compact", Task: "first", Status: StatusOK, Output: "three", UpdatedAt: 30},
		HistoryEntry{TaskID: "task-b", RunID: "run-b", SessionID: "session-compact", Task: "second", Status: StatusOK, Output: "b", UpdatedAt: 40},
		HistoryEntry{TaskID: "task-c", RunID: "run-c", SessionID: "session-compact", Task: "third", Status: StatusOK, Output: "c", UpdatedAt: 50},
	)
	path := historyPath(workspace)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}

	rows := ledgerRows(t, workspace)
	if len(rows) != 3 {
		t.Fatalf("rows = %d (%q), want the last row of task-a and both single-row keys", len(rows), rows)
	}
	var taskIDs []string
	for _, row := range rows {
		var entry HistoryEntry
		if err := json.Unmarshal([]byte(row), &entry); err != nil {
			t.Fatalf("row %q is not a record: %v", row, err)
		}
		taskIDs = append(taskIDs, entry.TaskID)
	}
	if !reflect.DeepEqual(taskIDs, []string{"task-a", "task-b", "task-c"}) {
		t.Fatalf("task ids = %v, want the surviving rows in the order they were written", taskIDs)
	}
	var kept HistoryEntry
	if err := json.Unmarshal([]byte(rows[0]), &kept); err != nil {
		t.Fatalf("row %q is not a record: %v", rows[0], err)
	}
	if kept.Status != StatusOK || kept.Output != "three" || kept.UpdatedAt != 30 {
		t.Fatalf("task-a row = %+v, want the last one appended", kept)
	}

	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("perm = %v, want the %v the ledger had", after.Mode().Perm(), before.Mode().Perm())
	}
}

// A reader gets the same rows from a compacted ledger as from the ledger it
// replaced, for every query shape -- including the ones that filter before they
// deduplicate.
func TestCompactHistoryIsLosslessForReaders(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	appendRows(t, workspace,
		HistoryEntry{TaskID: "task-a", RunID: "run-a", ParentRunID: "parent-1", SessionID: "session-lossless", Task: "first", Status: StatusRunning, StartedAt: 10, UpdatedAt: 10},
		HistoryEntry{TaskID: "task-a", RunID: "run-a", ParentRunID: "parent-1", SessionID: "session-lossless", Task: "first", Status: StatusOK, Output: "done", StartedAt: 10, UpdatedAt: 20, FinishedAt: 20},
		HistoryEntry{TaskID: "task-b", RunID: "run-b", ParentRunID: "parent-1", SessionID: "session-lossless", Task: "second", Status: StatusRunning, StartedAt: 12, UpdatedAt: 12},
		HistoryEntry{TaskID: "task-b", RunID: "run-b", ParentRunID: "parent-1", SessionID: "session-lossless", Task: "second", Status: StatusFailed, Error: "boom", StartedAt: 12, UpdatedAt: 22, FinishedAt: 22},
		HistoryEntry{TaskID: "task-c", RunID: "run-c", ParentRunID: "parent-2", SessionID: "session-other", Task: "third", Status: StatusOK, StartedAt: 15, UpdatedAt: 25, FinishedAt: 25},
		HistoryEntry{SessionID: "session-lossless", Task: "no ids", Status: StatusOK, StartedAt: 30, UpdatedAt: 30},
		HistoryEntry{SessionID: "session-lossless", Task: "no ids", Status: StatusOK, Output: "later", StartedAt: 30, UpdatedAt: 30},
	)

	queries := []Query{
		{SessionID: "session-lossless", Limit: -1},
		{SessionID: "session-lossless", Limit: 1},
		{SessionID: "session-lossless", Limit: 2},
		{SessionID: "session-other", Limit: 10},
		{ParentRunID: "parent-1", Limit: -1},
		{ParentRunID: "parent-2", Limit: 10},
		{TaskID: "task-a", Limit: 10},
		{RunID: "run-b", Limit: 10},
		{Limit: -1},
		{Limit: 2},
	}
	before := make([][]HistoryEntry, len(queries))
	for i, q := range queries {
		got, err := ListHistory(workspace, q)
		if err != nil {
			t.Fatalf("ListHistory(%+v) before: %v", q, err)
		}
		before[i] = got
	}
	rawBefore, err := os.ReadFile(historyPath(workspace))
	if err != nil {
		t.Fatalf("read before: %v", err)
	}

	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}
	rawAfter, err := os.ReadFile(historyPath(workspace))
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if len(rawAfter) >= len(rawBefore) {
		t.Fatalf("ledger = %d bytes, was %d: nothing was compacted, so this proves nothing", len(rawAfter), len(rawBefore))
	}

	for i, q := range queries {
		got, err := ListHistory(workspace, q)
		if err != nil {
			t.Fatalf("ListHistory(%+v) after: %v", q, err)
		}
		if !reflect.DeepEqual(got, before[i]) {
			t.Fatalf("ListHistory(%+v) = %#v, want %#v", q, got, before[i])
		}
	}
}

// Two rows of one key that disagree on scope are two rows a query can reach:
// the reader filters before it deduplicates, so the older one may be the only
// row a parent-run query matches.
func TestCompactHistoryKeepsRowsThatDisagreeOnScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	appendRows(t, workspace,
		HistoryEntry{TaskID: "task-x", RunID: "run-x", ParentRunID: "parent-1", SessionID: "session-scope", Task: "shared", Status: StatusRunning, Output: "a", UpdatedAt: 10},
		HistoryEntry{TaskID: "task-x", RunID: "run-x", ParentRunID: "parent-2", SessionID: "session-scope", Task: "shared", Status: StatusOK, Output: "b", UpdatedAt: 20},
		HistoryEntry{TaskID: "task-y", RunID: "run-y", ParentRunID: "parent-1", SessionID: "session-scope", Task: "other", Status: StatusRunning, Output: "c", UpdatedAt: 30},
		HistoryEntry{TaskID: "task-y", RunID: "run-y", ParentRunID: "parent-1", SessionID: "session-scope", Task: "other", Status: StatusRunning, Output: "d", UpdatedAt: 40},
		HistoryEntry{TaskID: "task-y", RunID: "run-y", ParentRunID: "parent-1", SessionID: "session-scope", Task: "other", Status: StatusOK, Output: "e", UpdatedAt: 50},
	)

	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}
	if rows := ledgerRows(t, workspace); len(rows) != 3 {
		t.Fatalf("rows = %d (%q), want both task-x rows and the last task-y row", len(rows), rows)
	}

	first, err := ListHistory(workspace, Query{ParentRunID: "parent-1", Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory parent-1: %v", err)
	}
	if len(first) != 2 || first[0].TaskID != "task-y" || first[1].TaskID != "task-x" || first[1].Output != "a" {
		t.Fatalf("parent-1 records = %#v, want task-y and the task-x row that names parent-1", first)
	}
	second, err := ListHistory(workspace, Query{ParentRunID: "parent-2", Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory parent-2: %v", err)
	}
	if len(second) != 1 || second[0].TaskID != "task-x" || second[0].Output != "b" {
		t.Fatalf("parent-2 records = %#v, want the task-x row that names parent-2", second)
	}
}

// A line no reader can parse survives compaction, and it stops swallowing what
// is appended after it: a crash leaves a half row at the tail, and without a
// newline the next append would be glued into it and lost.
func TestCompactHistoryPreservesUnparseableLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	writeLedger(t, workspace, []string{
		`{"task_id":"task-a","run_id":"run-a","session_id":"session-broken","task":"first","status":"running","updated_at":10}`,
		`{"task_id":"task-a","run_id":"run-a","session_id":"session-broken","task":"first","status":"ok","output":"done","updated_at":20}`,
		`{"task_id":"task-broken",`,
	}, false)

	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}
	rows := ledgerRows(t, workspace)
	if len(rows) != 2 {
		t.Fatalf("rows = %d (%q), want the surviving task-a row and the unparseable line", len(rows), rows)
	}
	if rows[1] != `{"task_id":"task-broken",` {
		t.Fatalf("rows[1] = %q, want the unparseable line kept as it was", rows[1])
	}

	appendRows(t, workspace, HistoryEntry{
		TaskID: "task-new", RunID: "run-new", SessionID: "session-broken", Task: "after the crash", Status: StatusOK, UpdatedAt: 30,
	})
	got, err := ListHistory(workspace, Query{SessionID: "session-broken", Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 2 || got[0].TaskID != "task-new" || got[1].TaskID != "task-a" {
		t.Fatalf("records = %#v, want the row appended after the crash and the surviving task-a row", got)
	}
}

// A ledger whose rows are all a reader can still return is left exactly as it
// is: compaction rewrites a file, and a rewrite that saves nothing is a risk
// for nothing.
func TestCompactHistorySkipsWhenNothingIsGained(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	appendRows(t, workspace,
		HistoryEntry{TaskID: "task-1", RunID: "run-1", SessionID: "session-nothing", Task: "one", Status: StatusOK, UpdatedAt: 10},
		HistoryEntry{TaskID: "task-2", RunID: "run-2", SessionID: "session-nothing", Task: "two", Status: StatusOK, UpdatedAt: 20},
		HistoryEntry{TaskID: "task-3", RunID: "run-3", SessionID: "session-nothing", Task: "three", Status: StatusOK, UpdatedAt: 30},
	)
	path := historyPath(workspace)
	rawBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	statBefore, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}

	rawAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if string(rawAfter) != string(rawBefore) {
		t.Fatalf("ledger = %q, want it untouched at %q", rawAfter, rawBefore)
	}
	statAfter, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if statAfter.Mode().Perm() != statBefore.Mode().Perm() {
		t.Fatalf("perm = %v, want the %v the ledger had", statAfter.Mode().Perm(), statBefore.Mode().Perm())
	}
}

// Nothing to compact is nothing to lock: a missing ledger, or a directory where
// it should be, leaves the state directory as it found it.
func TestCompactHistoryOnAMissingLedgerDoesNothing(t *testing.T) {
	workspace := t.TempDir()
	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory with no ledger: %v", err)
	}
	if _, err := os.Stat(historyPath(workspace)); !os.IsNotExist(err) {
		t.Fatalf("a ledger appeared: %v", err)
	}
	if _, err := os.Stat(historyPath(workspace) + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("a lock file appeared for a ledger that does not exist: %v", err)
	}

	if err := os.MkdirAll(historyPath(workspace), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := CompactHistory(workspace); err != nil {
		t.Fatalf("CompactHistory on a directory: %v", err)
	}
	if _, err := os.Stat(historyPath(workspace) + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("a lock file appeared beside a directory: %v", err)
	}
}

// A lock another process holds must not cost a record: the append waits out
// the bounded window and then writes anyway, exactly once.
func TestAppendHistoryAppendsWhileTheLockIsHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(historyPath(workspace)), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	release, err := acquireHistoryLock(workspace)
	if err != nil {
		t.Fatalf("acquireHistoryLock: %v", err)
	}
	defer release()

	restore := historyLockWait
	historyLockWait = 50 * time.Millisecond
	t.Cleanup(func() { historyLockWait = restore })

	started := time.Now()
	if err := AppendHistory(workspace, HistoryEntry{
		TaskID: "task-locked", RunID: "run-locked", SessionID: "session-locked", Task: "write me", Status: StatusRunning, UpdatedAt: 10,
	}); err != nil {
		t.Fatalf("AppendHistory while the lock is held: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("append took %v, want the bounded wait and then the write", elapsed)
	}

	got, err := ListHistory(workspace, Query{SessionID: "session-locked", Limit: -1})
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(got) != 1 || got[0].TaskID != "task-locked" {
		t.Fatalf("records = %#v, want the row written exactly once", got)
	}
}

// Compaction runs on growth, not on every append: once the ledger is past the
// threshold it collapses, the next append is held off by the size the last
// compaction saw, and it compacts again only after the ledger doubles.
func TestMaybeCompactHistoryTriggersOnGrowth(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Compaction replaces the ledger under a cross-process lock; the
		// Windows half of that lock is deliberately unimplemented (see
		// history_lock_windows.go), so there is no compaction to test.
		t.Skip("the subagent ledger lock is not implemented on Windows")
	}
	workspace := t.TempDir()
	restoreMin := historyCompactMinBytes
	historyCompactMinBytes = 512
	t.Cleanup(func() { historyCompactMinBytes = restoreMin })

	appendRow := func(i int) {
		t.Helper()
		if err := AppendHistory(workspace, HistoryEntry{
			TaskID:    "task-grow",
			RunID:     "run-grow",
			SessionID: "session-grow",
			Task:      fmt.Sprintf("row %d", i),
			Output:    strings.Repeat(fmt.Sprintf("%02d", i%100), 512),
			Status:    StatusOK,
			UpdatedAt: int64(i),
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	// collapsed reports whether the append it just made took rows out of the
	// ledger.
	collapsed := func(before int, i int) bool {
		appendRow(i)
		return len(ledgerRows(t, workspace)) < before+1
	}

	compacted := false
	for i := 1; i <= 8 && !compacted; i++ {
		before := len(ledgerRows(t, workspace))
		compacted = collapsed(before, i)
	}
	if !compacted {
		t.Fatalf("rows = %d, want a compaction once the ledger passed the threshold", len(ledgerRows(t, workspace)))
	}

	before := len(ledgerRows(t, workspace))
	appendRow(100)
	if got := len(ledgerRows(t, workspace)); got != before+1 {
		t.Fatalf("rows = %d, want %d: the size the last compaction saw should hold the next append off", got, before+1)
	}

	compactedAgain := false
	for i := 101; i <= 130 && !compactedAgain; i++ {
		before := len(ledgerRows(t, workspace))
		compactedAgain = collapsed(before, i)
	}
	if !compactedAgain {
		t.Fatalf("rows = %d, want a second compaction once the ledger doubled", len(ledgerRows(t, workspace)))
	}
}

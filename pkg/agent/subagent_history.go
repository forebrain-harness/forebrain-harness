package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Status string

const (
	StatusRunning   Status = "running"
	StatusOK        Status = "ok"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

type HistoryEntry struct {
	AgentID          string `json:"agent_id,omitempty"`
	AgentKind        string `json:"agent_kind,omitempty"`
	TaskID           string `json:"task_id,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	ParentRunID      string `json:"parent_run_id,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	WorkerSessionID  string `json:"worker_session_id,omitempty"`
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	TaskIndex        int    `json:"task_index"`
	ExecutionID      string `json:"execution_id,omitempty"`
	QuerySource      string `json:"query_source,omitempty"`
	// Title is the short name the dispatching agent gave this task. It is what
	// a roster row and a task card show; Task is the whole instruction, which
	// only the subagent's own view prints in full.
	Title       string `json:"title,omitempty"`
	Task        string `json:"task,omitempty"`
	Status      Status `json:"status,omitempty"`
	Output      string `json:"output,omitempty"`
	Error       string `json:"error,omitempty"`
	StartedAt   int64  `json:"started_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
	AgentType   string `json:"agent_type,omitempty"`
	RuntimeKind string `json:"runtime_kind,omitempty"`
	// ModelLive marks a run pinned to a row read live from the model table
	// (the model argument named it): a continuation rereads that row rather
	// than trusting the pin's recorded copy, so the round runs on the row's
	// current key and endpoint.
	ModelLive bool `json:"model_live,omitempty"`
	// ModelAuthorizedAsCurrent marks a live pin the dispatch admitted as the
	// conversation's own current row with the switch off (plan 331's
	// exception): the user's choice for this conversation, authorized once at
	// dispatch. A continuation honors it for the record's whole life instead
	// of re-judging the switch against today's selection (plan 334).
	ModelAuthorizedAsCurrent bool   `json:"model_authorized_as_current,omitempty"`
	DefSource                string `json:"definition_source,omitempty"`
	// ModelProvider and Model are the model a dispatch-time override put
	// this agent on; empty when it runs on its definition's or the
	// conversation's model.
	ModelProvider string `json:"model_provider,omitempty"`
	Model         string `json:"model,omitempty"`
	// ModelID is the configured row the dispatch-time model is; empty for a
	// record written before ids existed, which continuation resolves by the
	// pair, the way a row written before ids is read.
	ModelID string `json:"model_id,omitempty"`
	// ReasoningEffort is the effort that model runs at, when the configuration
	// pinned one; empty lets the model's own configuration decide.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Worktree is the git worktree this subagent was dispatched into; empty
	// for a subagent that works where its conversation does. Continuations run
	// there again, and the peer record reports it as the agent's own tree.
	Worktree string `json:"worktree,omitempty"`
}

type Query struct {
	SessionID   string
	ParentRunID string
	TaskID      string
	RunID       string
	// Limit < 0 requests every matching record. Limit == 0 keeps the small
	// interactive default; callers that rebuild a persisted UI must use the
	// unbounded form (or their own cursor) rather than silently truncating it.
	Limit int
}

// historyPath locates one agent's subagent ledger. workspaceRoot must be the
// owning primary agent's workspace directory, never the shared FOREBRAIN_HOME:
// every entry carries the delegated task text and the subagent's output
// verbatim, so a home-rooted ledger would let any agent read what every other
// agent delegated. Writer and readers must agree on this root or listing
// silently returns nothing.
func historyPath(workspaceRoot string) string {
	return filepath.Join(strings.TrimSpace(workspaceRoot), "state", "subagent-history.jsonl")
}

// The ledger is one file every process on this machine shares, and compaction
// replaces it, so an append and a compaction take turns through this lock. The
// wait is bounded on purpose: a subagent's whole life must never hang behind
// another process's compaction, and an append that loses the race is repaired
// rather than dropped.
var (
	historyLockWait = 2 * time.Second
	historyLockPoll = 20 * time.Millisecond
)

// errHistoryLockBusy says another process held the ledger lock for the whole
// bounded wait.
var errHistoryLockBusy = errors.New("subagent ledger lock is held by another process")

// errHistoryLockUnsupported says this platform has no ledger lock at all, so
// nothing here may replace the ledger under another process's append.
var errHistoryLockUnsupported = errors.New("subagent ledger lock is not supported on this platform")

func AppendHistory(workspaceRoot string, entry HistoryEntry) error {
	workspaceRoot = strings.TrimSpace(workspaceRoot)
	if workspaceRoot == "" {
		return fmt.Errorf("empty workspace root")
	}
	// A relative root is a caller that resolved against an unset home; writing
	// would scatter a ledger into whatever the process cwd happens to be.
	if !filepath.IsAbs(workspaceRoot) {
		return fmt.Errorf("workspace root must be absolute, got %q", workspaceRoot)
	}
	entry = normalizeEntry(entry)
	dir := filepath.Dir(historyPath(workspaceRoot))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line := append(b, '\n')
	// Losing the lock is not a reason to drop the record: the append goes ahead
	// and is checked for the race below.
	release, lockErr := acquireHistoryLock(workspaceRoot)
	if lockErr != nil {
		release = nil
	}
	f, err := os.OpenFile(historyPath(workspaceRoot), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		if release != nil {
			release()
		}
		return err
	}
	_, writeErr := f.Write(line)
	// The handle's own stat is the only way to tell which inode this line
	// landed in, so it has to be taken before the handle is closed.
	fi, statErr := f.Stat()
	closeErr := f.Close()
	if release != nil {
		release()
	}
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if lockErr != nil && statErr == nil {
		// This append ran without the lock, so a compaction may have replaced
		// the ledger while the handle was open: the line would then sit in an
		// inode no reader ever opens again. Write it once more against the path
		// as it is now.
		if now, err := os.Stat(historyPath(workspaceRoot)); err == nil && !os.SameFile(fi, now) {
			again, err := os.OpenFile(historyPath(workspaceRoot), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			_, err = again.Write(line)
			if closeErr := again.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		}
	}
	if statErr == nil {
		maybeCompactHistory(workspaceRoot, fi.Size())
	}
	return nil
}

// historyScanChunkBytes is how much of the ledger one backwards read pulls in.
// The ledger is append-only, so the rows a bounded query wants are at its tail:
// reading the last chunk or two answers it without holding the whole file in
// memory, which is what keeps a 56 MB ledger from costing 56 MB per listing.
var historyScanChunkBytes = 1 << 20

// A ledger worth compacting at all, and how far it must have grown past the
// size the last compaction saw before it is worth doing again. Compaction
// rewrites the whole file, so it runs on growth, not on every append.
var (
	historyCompactMinBytes int64 = 16 << 20
	historyCompactGrowth   int64 = 2
)

// historyCompactMemo remembers the size each ledger had when a compaction last
// read it, keyed by workspace root.
var historyCompactMemo sync.Map

// maybeCompactHistory is the writer's trigger: it runs a compaction when the
// ledger has grown past both thresholds, and stays out of the way otherwise.
// A busy lock or a failed compaction is left for the next append to retry.
func maybeCompactHistory(workspaceRoot string, size int64) {
	if size < historyCompactMinBytes {
		return
	}
	if last, ok := historyCompactMemo.Load(workspaceRoot); ok && size < last.(int64)*historyCompactGrowth {
		return
	}
	_ = CompactHistory(workspaceRoot)
}

// CompactHistory rewrites the ledger with only the rows a reader can still
// return: for each entry key, the last row appended under it, which is the one
// ListHistory hands out. Everything else -- a row whose key disagrees with its
// siblings on scope, a line no reader can parse -- is kept, because a reader
// that filters before it deduplicates can still be the only one to return it.
func CompactHistory(workspaceRoot string) error {
	workspaceRoot = strings.TrimSpace(workspaceRoot)
	path := historyPath(workspaceRoot)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		// A directory where the ledger should be is not something to rewrite,
		// and it is not a reason to leave a lock file behind either.
		return nil
	}
	release, err := acquireHistoryLock(workspaceRoot)
	if err != nil {
		return err
	}
	defer release()

	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	historyCompactMemo.Store(workspaceRoot, int64(len(raw)))

	lines := splitLedgerLines(raw)
	keys := make([]string, len(lines))
	parsed := make([]bool, len(lines))
	last := make(map[string]int, len(lines))
	scope := make(map[string]string, len(lines))
	const disagree = "\x00disagree"
	for i, line := range lines {
		var entry HistoryEntry
		if err := json.Unmarshal(bytes.TrimSpace(line), &entry); err != nil {
			continue
		}
		entry = normalizeEntry(entry)
		key := entryKey(entry)
		keys[i] = key
		parsed[i] = true
		last[key] = i
		// The reader filters on these before it deduplicates, so two rows of
		// one key that differ here are two rows a query can still reach.
		own := entry.SessionID + "\x00" + entry.ParentRunID + "\x00" + entry.TaskID + "\x00" + entry.RunID
		if prev, ok := scope[key]; ok && prev != own {
			scope[key] = disagree
			continue
		}
		if _, ok := scope[key]; !ok {
			scope[key] = own
		}
	}

	kept := make([][]byte, 0, len(lines))
	for i, line := range lines {
		if !parsed[i] || scope[keys[i]] == disagree || last[keys[i]] == i {
			kept = append(kept, line)
		}
	}
	if len(kept) == len(lines) {
		return nil
	}

	// Every kept row ends in a newline, including one a crash left half
	// written: without it the next append would be swallowed into that row and
	// be lost with it.
	var out bytes.Buffer
	out.Grow(len(raw))
	for _, line := range kept {
		out.Write(line)
		out.WriteByte('\n')
	}
	if int64(out.Len())*5 >= int64(len(raw))*4 {
		// Under a fifth saved is not worth a rewrite.
		return nil
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "subagent-history.jsonl.compact-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// The ledger keeps the permissions it had; a compaction is not a reason to
	// tighten or widen who can read what an agent delegated.
	if err := os.Chmod(tmpName, info.Mode().Perm()); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// splitLedgerLines cuts the ledger into its rows. A trailing newline ends the
// last row rather than starting an empty one, and a file with no rows at all
// has none.
func splitLedgerLines(raw []byte) [][]byte {
	trimmed := bytes.TrimSuffix(raw, []byte{'\n'})
	if len(trimmed) == 0 {
		return nil
	}
	return bytes.Split(trimmed, []byte{'\n'})
}

func ListHistory(workspaceRoot string, q Query) ([]HistoryEntry, error) {
	// Mirrors the writer: an unresolved root has no ledger, and reading the
	// relative path would pick up whatever sits under the process cwd.
	if !filepath.IsAbs(strings.TrimSpace(workspaceRoot)) {
		return []HistoryEntry{}, nil
	}
	f, err := os.Open(historyPath(workspaceRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// A ledger path that is a directory opens and, on some platforms, seeks
	// to a reported size of zero: no read then fails, and an empty answer
	// would say the ledger held no records instead of saying it could not be
	// read. Name the shape explicitly.
	if info.IsDir() {
		return nil, fmt.Errorf("subagent history %s is a directory, not a ledger", historyPath(workspaceRoot))
	}
	return scanHistory(f, info.Size(), q)
}

// scanHistory reads the ledger backwards from size, a chunk at a time, and
// returns the records this query wants newest-first: the same rows, in the same
// order, the whole-file reader returned. A read error is never mistaken for the
// end of the file -- a ledger path that is a directory opens and seeks fine and
// only fails on read, and a caller that treats that as "no records" would
// answer from an empty ledger instead of saying it could not read.
func scanHistory(r io.ReaderAt, size int64, q Query) ([]HistoryEntry, error) {
	limit := q.Limit
	unbounded := limit < 0
	if limit == 0 {
		limit = 20
	}
	capacity := limit
	if unbounded {
		capacity = 64
	}
	out := make([]HistoryEntry, 0, capacity)
	seen := make(map[string]struct{}, capacity)
	full := false
	// take folds one ledger line into out the way the whole-file reader did --
	// blank and unparseable lines skipped, the entry normalized before its key
	// is computed, a key seen already dropped -- and says when the caller has
	// all it asked for.
	take := func(line []byte) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			return
		}
		var entry HistoryEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return
		}
		entry = normalizeEntry(entry)
		if !matchesQuery(entry, q) {
			return
		}
		key := entryKey(entry)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, entry)
		if !unbounded && len(out) >= limit {
			full = true
		}
	}
	// carry is the half line that starts before the block just read: it only
	// becomes a whole line once the block before it is in hand.
	var carry []byte
	offset := size
scan:
	for offset > 0 {
		n := int64(historyScanChunkBytes)
		if n > offset {
			n = offset
		}
		offset -= n
		block := make([]byte, n)
		if _, err := r.ReadAt(block, offset); err != nil {
			return nil, err
		}
		data := append(append(make([]byte, 0, len(block)+len(carry)), block...), carry...)
		cut := bytes.IndexByte(data, '\n')
		if cut < 0 {
			// No line break in what is in hand: the whole of it is the head of
			// a line that starts further back.
			carry = data
			continue
		}
		carry = data[:cut]
		lines := bytes.Split(data[cut+1:], []byte{'\n'})
		for i := len(lines) - 1; i >= 0; i-- {
			take(lines[i])
			if full {
				break scan
			}
		}
	}
	if !full {
		// The head of the file is whatever the last carry left: its first
		// line, or the whole file when it holds no line break at all.
		take(carry)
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

func ListMerged(workspaceRoot string, q Query) ([]HistoryEntry, error) {
	live := RegistryFor(workspaceRoot).List(q)
	history, err := ListHistory(workspaceRoot, q)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	unbounded := limit < 0
	if limit == 0 {
		limit = 20
	}
	merged := make(map[string]HistoryEntry, len(live)+len(history))
	for _, entry := range history {
		merged[entryKey(entry)] = normalizeEntry(entry)
	}
	for _, entry := range live {
		key := entryKey(entry)
		cur, ok := merged[key]
		if !ok || entry.UpdatedAt >= cur.UpdatedAt {
			merged[key] = normalizeEntry(entry)
		}
	}
	out := make([]HistoryEntry, 0, len(merged))
	for _, entry := range merged {
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt == out[j].UpdatedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	if !unbounded && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func GetMerged(workspaceRoot string, q Query) (HistoryEntry, bool, error) {
	if strings.TrimSpace(q.TaskID) == "" && strings.TrimSpace(q.RunID) == "" {
		return HistoryEntry{}, false, nil
	}
	list, err := ListMerged(workspaceRoot, q)
	if err != nil {
		return HistoryEntry{}, false, err
	}
	if len(list) == 0 {
		return HistoryEntry{}, false, nil
	}
	return list[0], true, nil
}

func normalizeEntry(entry HistoryEntry) HistoryEntry {
	entry.AgentID = strings.TrimSpace(entry.AgentID)
	entry.AgentKind = strings.TrimSpace(entry.AgentKind)
	entry.TaskID = strings.TrimSpace(entry.TaskID)
	entry.RunID = strings.TrimSpace(entry.RunID)
	entry.ParentRunID = strings.TrimSpace(entry.ParentRunID)
	entry.SessionID = strings.TrimSpace(entry.SessionID)
	entry.WorkerSessionID = strings.TrimSpace(entry.WorkerSessionID)
	entry.ParentToolCallID = strings.TrimSpace(entry.ParentToolCallID)
	entry.ExecutionID = strings.TrimSpace(entry.ExecutionID)
	entry.QuerySource = strings.TrimSpace(entry.QuerySource)
	entry.Task = strings.TrimSpace(entry.Task)
	entry.Output = strings.TrimSpace(entry.Output)
	entry.Error = strings.TrimSpace(entry.Error)
	entry.DefSource = strings.TrimSpace(entry.DefSource)
	if entry.AgentKind == "" {
		switch strings.TrimSpace(entry.RuntimeKind) {
		case "typed_subagent":
			entry.AgentKind = "typed"
		case "fork_subagent":
			entry.AgentKind = "fork"
		default:
			if strings.TrimSpace(entry.AgentType) == "fork" {
				entry.AgentKind = "fork"
			}
		}
	}
	if entry.UpdatedAt <= 0 {
		switch {
		case entry.FinishedAt > 0:
			entry.UpdatedAt = entry.FinishedAt
		case entry.StartedAt > 0:
			entry.UpdatedAt = entry.StartedAt
		}
	}
	if entry.StartedAt <= 0 && entry.UpdatedAt > 0 {
		entry.StartedAt = entry.UpdatedAt
	}
	return entry
}

// RosterKey is the identifier every surface keys a subagent on: its roster row,
// the per-agent transcript its frames are routed into, and the HookAgentID its
// nested tool calls are tagged with. It is the task id, falling back to the
// agent type for a dispatch that never got one, and deliberately NOT the
// internal uuid AgentID — a surface that keys on the uuid and a runtime that
// tags with the task id would file the same subagent under two identities, and
// its view would open empty.
//
// It takes the two fields rather than a HistoryEntry because the identity has
// to be derived identically from a live entry, from a persisted step payload
// replayed after a reload, and from a spawn notification.
func RosterKey(taskID, agentType string) string {
	if key := strings.TrimSpace(taskID); key != "" {
		return key
	}
	return strings.TrimSpace(agentType)
}

func entryKey(entry HistoryEntry) string {
	switch {
	case entry.TaskID != "":
		return "task:" + entry.TaskID
	case entry.RunID != "":
		return "run:" + entry.RunID
	default:
		return fmt.Sprintf("session:%s/task:%s/updated:%d", entry.SessionID, entry.Task, entry.UpdatedAt)
	}
}

func matchesQuery(entry HistoryEntry, q Query) bool {
	if sid := strings.TrimSpace(q.SessionID); sid != "" && entry.SessionID != sid {
		return false
	}
	if parent := strings.TrimSpace(q.ParentRunID); parent != "" && entry.ParentRunID != parent {
		return false
	}
	if taskID := strings.TrimSpace(q.TaskID); taskID != "" && entry.TaskID != taskID {
		return false
	}
	if runID := strings.TrimSpace(q.RunID); runID != "" && entry.RunID != runID {
		return false
	}
	return true
}

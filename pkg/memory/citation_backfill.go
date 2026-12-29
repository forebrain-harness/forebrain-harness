package memory

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Rows a partial writer stored before mergeCitationToolCalls ran missed their
// memory_citation part because the row reconciler predated that merge. Recall
// and the footer's memories M/N both count cited from that part, so historical
// rows are repaired here, once per session per process: a session is scanned
// the first time a Collect walks a tree that contains it, and one a tree left
// out is still repaired by the Collect that does walk it. The repair is also
// idempotent in the database (a row that already carries the part, or no
// longer carries a citation call, is left alone), so another process sharing
// the same database writes nothing either.
var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate

// citationBackfillGate records the sessions this process already scanned in
// one store. The gate is per session, never per store: one bool for the whole
// store closed the repair for every session the first Collect's tree did not
// contain, and those sessions reported no citation for the life of the
// process.
type citationBackfillGate struct {
	mu      sync.Mutex
	scanned map[string]bool
}

// backfillMissingCitationParts repairs the rows of every session in tree this
// process has not scanned yet. It is best effort and reports nothing: a store
// that cannot be written (a read-only database, a lock, a permission) must not
// fail the read the caller asked for. A failure is logged and left behind, and
// the numbers the caller gets stay honest — a row nothing repaired still
// carries no citation part, so both surfaces keep counting it as uncited.
func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) {
	gate := citationBackfillGateFor(store)
	for _, node := range tree {
		if !gate.claim(node.id) {
			continue
		}
		if err := repairSessionCitationParts(ctx, store, node.id); err != nil {
			slog.Warn("memory citation backfill skipped", "session", node.id, "error", err)
		}
	}
}

// citationBackfillGateFor returns the store's gate, creating it on first use.
func citationBackfillGateFor(store *state.SessionStore) *citationBackfillGate {
	actual, _ := citationBackfillGates.LoadOrStore(store, &citationBackfillGate{})
	return actual.(*citationBackfillGate)
}

// claim marks sessionID scanned, reporting whether this call is the one that
// claimed it. A session is claimed once per process whether or not its repair
// succeeded: a store that refused the write refuses it again, and retrying
// every Collect would put a transcript read back on the read path.
func (g *citationBackfillGate) claim(sessionID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.scanned == nil {
		g.scanned = map[string]bool{}
	}
	if g.scanned[sessionID] {
		return false
	}
	g.scanned[sessionID] = true
	return true
}

// repairSessionCitationParts repairs one session's rows. The scan starts with
// the narrow projection the collector itself reads, so a session that carries
// no citation call at all — nearly every session — never pays a whole
// transcript read for the repair.
func repairSessionCitationParts(ctx context.Context, store *state.SessionStore, sessionID string) error {
	narrow, err := store.ListRecallMessages(ctx, sessionID)
	if err != nil {
		return err
	}
	candidate := false
	for _, row := range narrow {
		if needsCitationPart(row.Role, row.PartsJSON) {
			candidate = true
			break
		}
	}
	if !candidate {
		return nil
	}
	rows, err := store.ListAllMessages(ctx, sessionID, 0)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !needsCitationPart(row.Role, row.PartsJSON) {
			continue
		}
		if err := repairCitationRow(ctx, store, sessionID, row.RowID); err != nil {
			return err
		}
	}
	return nil
}

// needsCitationPart reports whether a stored row is one the repair may write:
// an assistant row that carries the report_memory_citations call and whose
// parts hold no memory_citation part yet.
func needsCitationPart(role, partsJSON string) bool {
	return strings.TrimSpace(role) == llm.RoleAssistant &&
		strings.Contains(partsJSON, MemoryCitationToolName) &&
		!strings.Contains(partsJSON, `"`+state.PartTypeMemoryCitation+`"`)
}

// repairCitationRow appends the memory_citation part to one row. It re-reads
// the row immediately before writing and derives the part from the bytes the
// database holds at that moment, never from the earlier scan: a writer that
// updated the row in between — the transcript repair stripping unanswered tool
// calls, the live citation merge, another process's backfill — keeps its
// update, and a row that is gone, hidden, already repaired or no longer citing
// is left alone. The write is conditional on those same bytes: the row is
// written only while it still holds what the fresh read saw, so a writer that
// commits in the gap the read cannot cover — between the read and the UPDATE —
// is not overwritten either. That row is left for its own writer, and the next
// process's scan repairs it from the bytes it then holds.
func repairCitationRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) error {
	current, found, err := currentMessageRow(ctx, store, sessionID, rowID)
	if err != nil {
		return err
	}
	if !found || !needsCitationPart(current.Role, current.PartsJSON) {
		return nil
	}
	parsed, ok := state.ParseMessage(current.Role, current.Content, current.PartsJSON)
	if !ok {
		return nil
	}
	citation := CitationFromToolCalls(parsed.ToolCalls)
	if citation == nil {
		return nil
	}
	partsJSON, err := appendMemoryCitationPart(current.PartsJSON, citation)
	if err != nil {
		return err
	}
	// The bytes the fresh read saw are the write's condition, so a concurrent
	// writer's commit in the window the read cannot close keeps its update.
	// Nothing to do when the condition fails: the row is not ours to force.
	if _, err := store.UpdateMessagePartsIfUnchanged(ctx, store.DB(), current.RowID, partsJSON, current.PartsJSON); err != nil {
		return err
	}
	return nil
}

// currentMessageRow reads one visible row by its id as the database holds it
// now: the newest visible row older than rowID+1 is the row itself, so the
// fresh read costs one row rather than a second transcript read. found is
// false once the row is gone or hidden.
func currentMessageRow(ctx context.Context, store *state.SessionStore, sessionID string, rowID int64) (state.Message, bool, error) {
	rows, _, err := store.ListMessagesBefore(ctx, sessionID, rowID+1, 1)
	if err != nil {
		return state.Message{}, false, err
	}
	for _, row := range rows {
		if row.RowID == rowID {
			return row, true, nil
		}
	}
	return state.Message{}, false, nil
}

// appendMemoryCitationPart appends one memory_citation part to the stored parts
// array without reserializing the other parts, leaving tool calls, carry parts
// and display metadata byte-identical.
func appendMemoryCitationPart(partsJSON string, citation *llm.MemoryCitation) (string, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(partsJSON), &raw); err != nil {
		return "", err
	}
	part, err := json.Marshal(map[string]any{
		"type":        state.PartTypeMemoryCitation,
		"entries":     citation.Entries,
		"rollout_ids": citation.RolloutIDs,
	})
	if err != nil {
		return "", err
	}
	raw = append(raw, part)
	out, err := json.Marshal(raw)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

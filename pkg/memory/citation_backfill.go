package memory

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Rows a partial writer stored before mergeCitationToolCalls ran missed their
// memory_citation part because the row reconciler predated that merge. Recall
// and the footer's memories M/N both count cited from that part, so historical
// rows are repaired once per store here. The repair is also idempotent in the
// database (a row that already carries the part is skipped), so another process
// sharing the same database writes nothing either.
var citationBackfillGates sync.Map // *state.SessionStore -> *citationBackfillGate

type citationBackfillGate struct {
	mu   sync.Mutex
	done bool
}

func backfillMissingCitationParts(ctx context.Context, store *state.SessionStore, tree []sessionNode) error {
	actual, _ := citationBackfillGates.LoadOrStore(store, &citationBackfillGate{})
	gate := actual.(*citationBackfillGate)
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.done {
		return nil
	}
	for _, node := range tree {
		rows, err := store.ListAllMessages(ctx, node.id, 0)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Role != llm.RoleAssistant || !strings.Contains(row.PartsJSON, MemoryCitationToolName) ||
				strings.Contains(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`) {
				continue
			}
			parsed, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
			if !ok || parsed.MemoryCitation != nil {
				continue
			}
			citation := CitationFromToolCalls(parsed.ToolCalls)
			if citation == nil {
				continue
			}
			partsJSON, err := appendMemoryCitationPart(row.PartsJSON, citation)
			if err != nil {
				return err
			}
			if err := store.UpdateMessageParts(ctx, store.DB(), row.RowID, partsJSON); err != nil {
				return err
			}
		}
	}
	gate.done = true
	return nil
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

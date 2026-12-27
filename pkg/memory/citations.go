package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/google/uuid"
)

// MemoryCitationToolName is the one structured citation channel of a new turn:
// the model calls this tool once per answer with the memory files it actually
// used. The name is shared by the tool definition (pkg/tool), the run loop's
// merge point (pkg/run) and this package through this constant, so the three
// never drift apart in spelling.
const MemoryCitationToolName = "report_memory_citations"

// MaxMemoryCitationNoteBytes caps one citation entry's note: a citation points
// at where a memory was used, it does not carry the answer.
const MaxMemoryCitationNoteBytes = 200

type CitationEntry struct {
	Path      string `json:"path"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
	Note      string `json:"note"`
}

type MemoryCitation struct {
	Entries    []CitationEntry `json:"entries"`
	RolloutIDs []string        `json:"rollout_ids"`
}

// ValidateCitationToolArgs is the one validator for report_memory_citations
// arguments; the tool handler and the run loop's merge both call it, so a
// citation can only enter the transcript through one set of rules. It parses
// strictly — an unknown field anywhere rejects its entry — and drops entries
// with a missing or blank path, a non-integer or sub-1 line number, an end
// before the start, or a note over MaxMemoryCitationNoteBytes. The rollout ids
// are canonicalized through ValidMemoryCitationThreadIDs: anything that cannot
// name a rollout row is dropped from accounting, not from the record. dropped
// counts the entries the rules refused.
func ValidateCitationToolArgs(args json.RawMessage) (valid []llm.MemoryCitationEntry, rolloutIDs []string, dropped int) {
	var raw struct {
		Entries    []json.RawMessage `json:"entries"`
		RolloutIDs []string          `json:"rollout_ids"`
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		// The arguments as a whole are not the schema: nothing in them can be
		// vouched for. Count the entries the model tried to send so the
		// refusal is honest about what it refused.
		var lenient struct {
			Entries []json.RawMessage `json:"entries"`
		}
		if json.Unmarshal(args, &lenient) == nil {
			dropped = len(lenient.Entries)
		}
		return nil, nil, dropped
	}
	for _, rawEntry := range raw.Entries {
		entry, ok := decodeCitationToolEntry(rawEntry)
		if !ok {
			dropped++
			continue
		}
		valid = append(valid, entry)
	}
	rolloutIDs = ValidMemoryCitationThreadIDs(&MemoryCitation{RolloutIDs: raw.RolloutIDs})
	return valid, rolloutIDs, dropped
}

// decodeCitationToolEntry reads one entry strictly and checks its fields.
func decodeCitationToolEntry(raw json.RawMessage) (llm.MemoryCitationEntry, bool) {
	var entry struct {
		Path      string `json:"path"`
		LineStart *int   `json:"line_start"`
		LineEnd   *int   `json:"line_end"`
		Note      string `json:"note"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return llm.MemoryCitationEntry{}, false
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		// Anything after the object — trailing JSON or a broken stream — is
		// the model improvising, not one entry.
		return llm.MemoryCitationEntry{}, false
	}
	path := strings.TrimSpace(entry.Path)
	if path == "" || entry.LineStart == nil || entry.LineEnd == nil {
		return llm.MemoryCitationEntry{}, false
	}
	lineStart, lineEnd := *entry.LineStart, *entry.LineEnd
	if lineStart < 1 || lineEnd < lineStart {
		return llm.MemoryCitationEntry{}, false
	}
	note := strings.TrimSpace(entry.Note)
	if len(note) > MaxMemoryCitationNoteBytes {
		return llm.MemoryCitationEntry{}, false
	}
	return llm.MemoryCitationEntry{Path: path, LineStart: lineStart, LineEnd: lineEnd, Note: note}, true
}

// CitationFromToolCalls folds report_memory_citations tool calls into the
// validated MemoryCitation provenance: valid entries only (path+range+note
// identity, first-seen order) and canonical rollout ids without duplicates.
// It is pure — usage accounting and persistence belong to the caller — so the
// live run merge and the stored-part backfill derive identical bytes.
func CitationFromToolCalls(calls []llm.ToolCall) *llm.MemoryCitation {
	var merged []llm.MemoryCitationEntry
	seen := make(map[string]struct{})
	var rolloutIDs []string
	for _, call := range calls {
		if !strings.EqualFold(strings.TrimSpace(call.Function.Name), MemoryCitationToolName) {
			continue
		}
		valid, ids, _ := ValidateCitationToolArgs(json.RawMessage(call.Function.Arguments))
		for _, entry := range valid {
			key := entry.Path + "|" + fmt.Sprint(entry.LineStart) + "-" + fmt.Sprint(entry.LineEnd) + "|" + entry.Note
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			merged = append(merged, entry)
		}
		rolloutIDs = append(rolloutIDs, ids...)
	}
	if len(merged) == 0 && len(rolloutIDs) == 0 {
		return nil
	}
	idSeen := make(map[string]struct{}, len(rolloutIDs))
	canonical := make([]string, 0, len(rolloutIDs))
	for _, id := range rolloutIDs {
		if _, exists := idSeen[id]; exists {
			continue
		}
		idSeen[id] = struct{}{}
		canonical = append(canonical, id)
	}
	return &llm.MemoryCitation{Entries: merged, RolloutIDs: canonical}
}

// MemoryCitationToolResultText is the fixed model-facing answer of a
// report_memory_citations call: N for the entries the validator accepted, or
// the one sentence that says nothing was recorded. The entries themselves are
// never echoed back — the transcript already holds the call.
func MemoryCitationToolResultText(valid int) string {
	if valid <= 0 {
		return "No valid memory citation recorded."
	}
	return fmt.Sprintf("Recorded %d memory citation(s).", valid)
}

// ValidMemoryCitationThreadIDs returns canonical UUID thread IDs suitable for
// database usage accounting. Citation metadata intentionally remains lossless;
// malformed or non-UUID IDs are ignored only at this accounting boundary.
func ValidMemoryCitationThreadIDs(citation *MemoryCitation) []string {
	if citation == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(citation.RolloutIDs))
	out := make([]string, 0, len(citation.RolloutIDs))
	for _, raw := range citation.RolloutIDs {
		parsed, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		canonical := parsed.String()
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out
}

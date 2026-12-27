// The structured memory citation tool: the one channel a new turn reports the
// memory files its answer actually used through. The model calls
// report_memory_citations once per answer; the call is a visible tool step
// whose card names what was used (never the tool's own name or schema), and
// the validated entries ride the assistant message through the run loop's
// merge (pkg/run mergeCitationToolCalls) onto the memory_citation part the
// gateway and plan 584's collector read. The tag block this replaces was a
// stringly-typed protocol the runtime could only parse after the fact; a tool
// schema lets it validate structure before the transcript uses it.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// MemoryCitationToolName is the citation tool's name, re-exported from pkg/memory
// so the surfaces address it without a second spelling of the same constant.
const MemoryCitationToolName = memory.MemoryCitationToolName

// MemoryCitationCardAction is the one fixed action word the citation card's
// head carries, on every surface. Counts never join it: actions are
// translation keys, and "Used 2 memories" cannot be worded.
const MemoryCitationCardAction = "Used memory"

// memoryCitationToolDescription tells the model when the tool is for and what
// the card shows. The card never names this tool, so nothing here is
// user-visible wording — it is the model's contract.
const memoryCitationToolDescription = "Report the memory files your answer actually used. Call it once, when you relied on a memory file (memory_summary.md, MEMORY.md, a rollout summary, a skill, an ad-hoc note) or on an injected summary or pending note; give each memory's model-visible path with the 1-indexed inclusive line range you used, and a short note on how it shaped the answer. Never restate these entries in your reply."

// memoryCitationToolSchema is the strict input schema: unknown fields rejected
// at both levels, so the model cannot smuggle structure the validator would
// have to guess about. The handler still validates the arguments it receives —
// the schema is the provider's contract, the validator the runtime's.
func memoryCitationToolSchema() map[string]any {
	entry := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Model-visible memory path: memory_summary.md, MEMORY.md, rollout_summaries/..., skills/<name>/SKILL.md, extensions/ad_hoc/notes/<file>.md; global files prefixed global/.",
			},
			"line_start": map[string]any{
				"type":        "integer",
				"description": "First line of the range you used, 1-indexed, an original file line number.",
			},
			"line_end": map[string]any{
				"type":        "integer",
				"description": "Last line of the range you used, inclusive, >= line_start.",
			},
			"note": map[string]any{
				"type":        "string",
				"description": "Short plain note (at most 200 bytes) on how this memory was used.",
			},
		},
		"required":             []string{"path", "line_start", "line_end", "note"},
		"additionalProperties": false,
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"entries": map[string]any{
				"type":        "array",
				"items":       entry,
				"minItems":    1,
				"description": "One entry per memory file the answer used.",
			},
			"rollout_ids": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional: the UUID of each rollout whose material you used.",
			},
		},
		"required":             []string{"entries"},
		"additionalProperties": false,
	}
}

// newMemoryCitationTool builds the citation tool. The raw handler keeps the
// arguments exactly as the model sent them, because dropping an invalid entry
// is the tool's own answer — a parse error would lose the valid entries around
// it. The model-facing result is the fixed sentence, never the entries; the
// valid entries ride the captured completion payload as the card facts'
// source, the same channel a write's diff and a shell's streams travel by.
func newMemoryCitationTool() (*llm.Tool, error) {
	return llm.NewRawTool(memory.MemoryCitationToolName, memoryCitationToolDescription, memoryCitationToolSchema(), func(ctx context.Context, arguments string) (any, error) {
		valid, _, _ := memory.ValidateCitationToolArgs(json.RawMessage(arguments))
		CaptureToolCompletion(ctx, ToolCompletionPayload{Output: memoryCitationToolOutput(valid)})
		return memory.MemoryCitationToolResultText(len(valid)), nil
	})
}

// memoryCitationToolOutput is the call's structured result: the recorded count
// and the valid entries. Invalid entries never appear anywhere — not in the
// model-facing text, not in the card facts.
func memoryCitationToolOutput(valid []llm.MemoryCitationEntry) map[string]any {
	out := map[string]any{"recorded": len(valid)}
	if len(valid) == 0 {
		return out
	}
	citations := make([]map[string]any, 0, len(valid))
	for _, entry := range valid {
		citations = append(citations, map[string]any{
			"path":       entry.Path,
			"line_start": entry.LineStart,
			"line_end":   entry.LineEnd,
			"note":       entry.Note,
		})
	}
	out["citations"] = citations
	return out
}

// IsMemoryCitationTool reports whether a card names the citation tool. The
// tool's body has a reading of its own on every surface (the citation rows),
// and its result text is the model's sentence — neither is ever re-read as
// data.
func IsMemoryCitationTool(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), MemoryCitationToolName)
}

// memoryCitationLineWord words one entry's line range the way a read card's
// suffix does ("lines 2-101").
func memoryCitationLineWord(entry llm.MemoryCitationEntry) string {
	if entry.LineStart == entry.LineEnd {
		return fmt.Sprintf("lines %d", entry.LineStart)
	}
	return fmt.Sprintf("lines %d-%d", entry.LineStart, entry.LineEnd)
}

// MemoryCitationRowText is one card row: the short path, its line range, and
// the note only when it reads naturally. No schema keys, no tool name.
func MemoryCitationRowText(entry llm.MemoryCitationEntry) string {
	row := strings.TrimSpace(entry.Path) + " " + memoryCitationLineWord(entry)
	if note := strings.TrimSpace(entry.Note); note != "" {
		row += " — " + note
	}
	return row
}

// MemoryCitationHeadTarget words the card head's subject from the valid
// entries: the single entry's short path, or the first entry's path followed
// by how many more there are ("memory_summary.md +1").
func MemoryCitationHeadTarget(entries []CardFactsCitationEntry) string {
	if len(entries) == 0 {
		return ""
	}
	first := entries[0]
	if len(entries) == 1 {
		return strings.TrimSpace(first.Path)
	}
	return strings.TrimSpace(first.Path) + fmt.Sprintf(" +%d", len(entries)-1)
}

// memoryCitationCardHeader derives the citation card's head facts from the
// call's structured output — the valid entries alone. The action is fixed;
// the target names what was used; a single entry adds its line range as the
// suffix, several entries leave the ranges to the rows.
func memoryCitationCardHeader(evt StepEvent) (target, suffix string) {
	facts := buildMemoryCitationFacts(evt)
	if facts == nil || len(facts.Citations) == 0 {
		return "", ""
	}
	target = MemoryCitationHeadTarget(facts.Citations)
	if len(facts.Citations) == 1 {
		suffix = memoryCitationLineWord(llm.MemoryCitationEntry{
			Path: facts.Citations[0].Path, LineStart: facts.Citations[0].LineStart, LineEnd: facts.Citations[0].LineEnd,
		})
	}
	return target, suffix
}

// memoryCitationFallbackHead words the citation head from the call's own
// arguments, for a row that reaches a surface without its facts document —
// facts are the real head's source, and this derivation only keeps a legacy
// row from falling to the generic "Called" wording. The subject is the first
// entry's path (plus how many more); a single entry adds its line range.
func memoryCitationFallbackHead(input map[string]any) (target, suffix string) {
	items := sliceFromAny(input["entries"])
	entries := make([]CardFactsCitationEntry, 0, len(items))
	for _, item := range items {
		entry := mapFromAny(item)
		if entry == nil {
			continue
		}
		entries = append(entries, CardFactsCitationEntry{
			Path:      strings.TrimSpace(stringFromAny(entry["path"])),
			LineStart: intFromAny(entry["line_start"]),
			LineEnd:   intFromAny(entry["line_end"]),
		})
	}
	if len(entries) == 0 {
		return "", ""
	}
	target = MemoryCitationHeadTarget(entries)
	if len(entries) == 1 {
		suffix = memoryCitationLineWord(llm.MemoryCitationEntry{
			Path: entries[0].Path, LineStart: entries[0].LineStart, LineEnd: entries[0].LineEnd,
		})
	}
	return target, suffix
}

// memoryCitationInvocationLabel is the call's semantic invocation: what was
// used, from the valid entries. The generic full-input-JSON fallback would
// echo the raw arguments into every transcript that reads an invocation, so
// the tool always names its own.
func memoryCitationInvocationLabel(evt StepEvent) (string, bool) {
	target, _ := memoryCitationCardHeader(evt)
	if target == "" {
		return "used memory", true
	}
	return "used memory " + target, true
}

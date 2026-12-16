// Legacy display to card facts (plan 521D): the one conversion that reads a
// row written before the card facts existed and says what its card was about.
// It lives beside the facts it builds, in the same package, and reads only
// what the row itself kept: the display part's body, summary and tool meta,
// the row's execution time, and — for a row that kept no display part at all —
// the assistant call it answers. Anything it cannot confirm from those is not
// guessed at: the row stays exactly as it is and the legacy fallback keeps
// rendering it.
package tool

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
)

// LegacyDisplay is one stored tool row's legacy display payload: the fields a
// tool_display part written before the card facts carried, beside the row's
// own execution time (fb_messages.exec_duration_ms). It is the whole input the
// one-shot state backfill hands the conversion.
type LegacyDisplay struct {
	// Body is the formatted Markdown body the row stored and every surface
	// showed before the facts existed.
	Body string
	// Summary is the one-line summary the row stored beside it.
	Summary string
	// ToolMetaJSON is the ToolMeta document the row stored — inside the
	// display part, or the row's own tool_meta_json column when the part
	// carried none.
	ToolMetaJSON string
	// DurationMs is how long the call ran, in milliseconds.
	DurationMs int64
}

// legacyBodyTruncatedMark is the note clampBody appends when a formatted body
// was cut to its byte budget. A body that carries it is missing output the
// facts could not vouch for, so the row stays legacy.
const legacyBodyTruncatedMark = "_(formatted body truncated for display)_"

// legacyCardStatuses is the closed set of status words a stored ToolMeta can
// carry. A status outside it names no card state this build knows, so the row
// is left for the legacy fallback.
var legacyCardStatuses = map[string]bool{
	"running":           true,
	"completed":         true,
	"failed":            true,
	"denied":            true,
	"canceled":          true,
	"awaiting approval": true,
	"not_run":           true,
}

// LegacyCardFactsFromBody derives a card's versioned facts from the legacy
// display row a state database kept before facts existed. ok is false when
// the row cannot be read with confidence — no usable tool meta, a status this
// build does not know, a truncated body, or a family body that is not the
// shape the legacy formatter wrote — and the caller must leave the row
// untouched: its legacy body is the fallback and nothing is invented over it.
//
// The facts it returns are the ones the row's own legacy readers already
// derive: the head is DisplayHeaderParts over the frame the legacy replay drew
// (the stored meta, summary, body and duration), a shell's card is the card
// read out of the body, a write or edit's turn diff is the diff read out of
// the body, and a failed call's ErrorReason is the classification of the
// reason read out of the failure envelope. A family whose body no shared
// reader reads keeps no branch: the surfaces' legacy fields still stand.
func LegacyCardFactsFromBody(display LegacyDisplay) (json.RawMessage, bool) {
	meta, ok := legacyToolMeta(display.ToolMetaJSON)
	if !ok {
		return nil, false
	}
	toolName := strings.TrimSpace(meta.ToolName)
	status := strings.ToLower(strings.TrimSpace(meta.Status))
	if toolName == "" || !legacyCardStatuses[status] {
		return nil, false
	}
	meta.ToolName = toolName
	meta.Status = status
	body := strings.TrimSpace(display.Body)

	// The four hidden drop-key bodies are rows no surface draws: they are the
	// never-ran facts their live writers already named, never a card worded
	// out of the sentence.
	if facts, ok := legacySentinelFacts(toolName, body); ok {
		return facts, true
	}
	if strings.HasSuffix(body, legacyBodyTruncatedMark) {
		return nil, false
	}

	final := cardFactsStatusIsFinal(status)
	facts := CardFactsFromMeta(meta, final)
	facts.DurationMs = display.DurationMs
	// The meta-only derivation leaves the head without the stored summary and
	// without the body it was built from. Re-derive it from the same frame the
	// legacy replay draws, so a card read from facts heads the same way the
	// legacy derivation headed it.
	facts.Action, facts.Target, facts.Suffix = cardHeaderParts(cardFactsFrame(
		meta, strings.TrimSpace(display.Summary), final,
		time.Duration(display.DurationMs)*time.Millisecond, body))

	// A failed call's body is the shared failure envelope; invert it the way
	// every replayed failed card already does and classify the reason.
	if status == "failed" {
		if reason, ok := FailedToolDisplayReason(body); ok {
			facts.ErrorReason = event.ClassifyToolError(strings.TrimSpace(reason))
		}
	}

	// The family branches read out of the body are the ones a surface's legacy
	// fields already carry for the same row: the gateway's shell_card and
	// file_diff come from these two readers. A completed body that is not the
	// shape its family's formatter writes is not read as something else.
	if status == "completed" && body != "" && facts.Result != nil {
		switch strings.ToLower(toolName) {
		case "shell":
			card, ok := ParseShellCard(body)
			if !ok {
				return nil, false
			}
			facts.Result.Shell = &card
		case "write_file", "edit_file":
			diff, ok := ParseFileDiff(body)
			if !ok {
				return nil, false
			}
			facts.Result.File = &CardFactsFile{
				Path: firstString(meta.Input, "file_path", "path"),
				Diff: &diff,
			}
		}
	}
	return marshalCardFacts(facts), true
}

// legacyToolMeta decodes a stored ToolMeta document. A row with no meta, or
// one that is not the meta document (a JSON value that is not an object, an
// array, a truncated string), has no readable identity and no facts.
func legacyToolMeta(raw string) (ToolMeta, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return ToolMeta{}, false
	}
	var meta ToolMeta
	if err := json.Unmarshal([]byte(trimmed), &meta); err != nil {
		return ToolMeta{}, false
	}
	return meta, true
}

// legacySentinelFacts maps a hidden drop-key body to the never-ran facts its
// live writer stored beside the same sentence. The status and reason pairs are
// the ones pkg/run's not-run writers name.
func legacySentinelFacts(toolName, body string) (json.RawMessage, bool) {
	switch body {
	case PlanReviewDeliveredDisplayKey:
		return NotRunCardFactsJSON(toolName, "denied", CardReasonPlanReviewDelivered), true
	case SteerPreemptedDisplayKey:
		return NotRunCardFactsJSON(toolName, "not_run", CardReasonSteerPreempted), true
	case CancelledBeforeStartDisplayKey:
		return NotRunCardFactsJSON(toolName, "not_run", CardReasonCancelledBeforeStart), true
	case RejectionStoppedDisplayKey:
		return NotRunCardFactsJSON(toolName, "not_run", CardReasonRejectionStopped), true
	}
	return nil, false
}

// LegacyCall is one stored tool row that kept no display part: the assistant
// call it answers (the tool name and its arguments JSON, read through the
// assistant row's tool_calls by tool_call_id) and the model-facing result the
// row stored as its content.
type LegacyCall struct {
	ToolName   string
	Arguments  string
	Content    string
	DurationMs int64
}

// LegacyCallFacts is what a row that stored no display part is rebuilt into:
// the facts, the tool meta and the summary the live writer would have stored
// beside them, all derived from the call and its result.
type LegacyCallFacts struct {
	FactsJSON    string
	Summary      string
	ToolMetaJSON string
}

// LegacyCardFactsFromCall rebuilds the facts of a tool row that kept no
// display part from the assistant call it answers and the result content the
// row stored. The step it rebuilds is the step the replay projections already
// rebuild from the same pair — a completed call with the call's own arguments
// and the content, when it is a JSON object, as its output. ok is false when
// the call cannot be confirmed: no tool name, or arguments that are not a JSON
// object — a row the backfill leaves exactly as it is.
func LegacyCardFactsFromCall(call LegacyCall) (LegacyCallFacts, bool) {
	name := strings.TrimSpace(call.ToolName)
	if name == "" {
		return LegacyCallFacts{}, false
	}
	var input map[string]any
	if raw := strings.TrimSpace(call.Arguments); raw != "" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return LegacyCallFacts{}, false
		}
	}
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: name,
		Input:    input,
		Output:   legacyContentOutput(call.Content),
		Duration: time.Duration(call.DurationMs) * time.Millisecond,
	}
	meta := BuildToolMeta(evt)
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return LegacyCallFacts{}, false
	}
	return LegacyCallFacts{
		FactsJSON:    string(marshalCardFacts(BuildCardFacts(evt))),
		Summary:      strings.TrimSpace(SummarizeToolStep(evt)),
		ToolMetaJSON: string(metaJSON),
	}, true
}

// legacyContentOutput reads a row's model-facing tool result as the output map
// a step carried. Only a JSON object is an output; a sentence — an error, a
// plain text answer — is not parsed into one, and the facts then carry the
// call alone.
func legacyContentOutput(content string) map[string]any {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	var output map[string]any
	if err := json.Unmarshal([]byte(trimmed), &output); err != nil || output == nil {
		return nil
	}
	return output
}

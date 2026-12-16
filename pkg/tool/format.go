package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

const DefaultMaxFormattedBody = 120_000

// PlanReviewDeliveredDisplayKey is the delivery drop key carried as the body
// of a plan-review gate's persisted denial display: a gate closed by review
// delivery — never by the user — writes exactly this sentence, and no surface
// renders it. The TUI's and the web's replay projections recognize the key
// and drop the whole row, which is the value's only surviving role: only the
// delivery's persistence path writes it.
const PlanReviewDeliveredDisplayKey = "Plan review delivered — the planner is revising the plan."

// SteerPreemptedDisplayKey is the display body persisted for a tool call the
// run never started because a queued user message took the turn first. No
// surface renders it: the TUI's and the web's replay projections drop the row
// whole, the same way they drop PlanReviewDeliveredDisplayKey.
const SteerPreemptedDisplayKey = "Not run — a queued user message took the turn first."

// RejectionStoppedDisplayKey is the display body persisted for a tool call the
// run never started because a refusal without words stopped the turn. No
// surface renders it, like SteerPreemptedDisplayKey: the call never ran, and
// the refusal's own card already says what happened.
const RejectionStoppedDisplayKey = "Not run — the user refused a call in this response and stopped the turn."

// CancelledBeforeStartDisplayKey is the display body persisted for a tool call
// the run never started because the turn was cancelled first — Esc while an
// earlier call of the same response was running. No surface renders it, like
// SteerPreemptedDisplayKey: the call never ran, and the user never saw it
// start, so a replay must not draw it as a call that ran.
const CancelledBeforeStartDisplayKey = "Not run — the turn was cancelled before this call started."

const (
	// RejectedStopText is what a primary agent's call refused without words
	// receives: the turn stops here and waits for the user (Claude Code's text).
	RejectedStopText           = "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). STOP what you are doing and wait for the user to tell you how to proceed."
	rejectedWithFeedbackPrefix = "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). To tell you how to proceed, the user said:\n"
	deniedText                 = "Permission for this tool use was denied. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). Try a different approach or report the limitation to complete your task."
	deniedWithFeedbackPrefix   = "Permission for this tool use was denied. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). The user said:\n"
)

// RejectionText is what a refused call's result tells the model. subagent is
// a refusal of a subagent's own call; feedback is the user's words.
//
//	primary + words → rejectedWithFeedbackPrefix + words
//	primary, none   → deniedText (only a decline option reaches this: a
//	                  refusal without words otherwise stops the turn and
//	                  uses RejectedStopText)
//	subagent + words → deniedWithFeedbackPrefix + words
//	subagent, none   → deniedText
func RejectionText(subagent bool, feedback string) string {
	feedback = strings.TrimSpace(feedback)
	if subagent {
		if feedback != "" {
			return deniedWithFeedbackPrefix + feedback
		}
		return deniedText
	}
	if feedback != "" {
		return rejectedWithFeedbackPrefix + feedback
	}
	return deniedText
}

// DeniedToolDisplayBody is the one sentence a refused tool call shows as its
// card body — live when the refusal lands, and on every replay of the tool
// result row that recorded it. input is the call as it was made, so a refused
// question can play back what it asked; feedback is the user's own words from
// the refusal. It is display only: the model still receives the instruction
// text the denial result's content carries.
func DeniedToolDisplayBody(toolName string, input map[string]any, feedback string) string {
	switch {
	case strings.EqualFold(strings.TrimSpace(toolName), "exit_plan_mode"):
		if feedback = strings.TrimSpace(feedback); feedback != "" {
			return feedback
		}
		return "(no output)"
	case strings.EqualFold(strings.TrimSpace(toolName), "request_permissions"):
		return "The user did not approve the requested permissions"
	case strings.EqualFold(strings.TrimSpace(toolName), "user_interaction"):
		return userInteractionDeclinedBody(input)
	default:
		return ""
	}
}

// DeniedToolStep is the completed step of a call the user refused (see
// StepEvent.Denied). The runtime emits it where it injects the denial result
// and derives that result's persisted display from it, so the card a live
// surface draws and the card every replay of the row draws are one card.
func DeniedToolStep(stepID, toolName string, input map[string]any, feedback string) StepEvent {
	toolName = strings.TrimSpace(toolName)
	if strings.EqualFold(toolName, userInteractionToolName) {
		// The ask's only refusal is "Chat about this": its stored reason is the
		// engine's clarify text for the model, not the person's words, so the
		// card carries none — its body is the questions themselves.
		feedback = ""
	}
	return StepEvent{
		Kind:         StepKindToolCompleted,
		StepID:       strings.TrimSpace(stepID),
		ToolName:     toolName,
		Input:        input,
		Denied:       true,
		DenyFeedback: strings.TrimSpace(feedback),
	}
}

func NormalizeToolStepForDisplay(evt StepEvent) StepEvent {
	return evt
}

func FormatToolStepResult(evt StepEvent, maxBytes int) (formatted string, truncated bool) {
	evt = NormalizeToolStepForDisplay(evt)
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFormattedBody
	}
	toolName := strings.TrimSpace(evt.ToolName)
	if toolName == "" {
		return "", false
	}
	kind := strings.TrimSpace(evt.Kind)
	if kind == StepKindToolStarted || kind == StepKindToolParallelStarted {
		return "", false
	}
	// A refused call never ran; its body is the refusal's own sentence.
	if evt.Denied {
		return DeniedToolDisplayBody(toolName, evt.Input, evt.DenyFeedback), false
	}
	// A stopped call ended early: it says that, not the executor's error,
	// which rides on the event for the audit alone. This branch sits ahead of
	// the skill and error bodies below for that reason — a cancelled skill
	// load and a cancelled shell call are the same stop to the reader.
	if evt.Canceled {
		return StoppedCallDisplayBody, false
	}
	if stepRequiresApproval(evt) {
		return "", false
	}
	// A skill step (an explicit invocation or a loaded skill's root SKILL.md
	// read) carries one semantic body naming its source; on failure the raw
	// error rides below it verbatim. Only failed and completed steps say so —
	// any other status falls through to the ordinary tool rendering. The
	// skill's activation body, JSON envelope or file preview never appears
	// here.
	if _, path, ok := skillStepMetadata(evt); ok {
		if strings.TrimSpace(evt.Error) != "" {
			return skillLoadDisplayBody(evt, path), false
		}
		switch strings.TrimSpace(evt.Kind) {
		case StepKindToolCompleted, StepKindToolParallelCompleted:
			return skillLoadDisplayBody(evt, path), false
		}
	}
	if strings.TrimSpace(evt.Error) != "" {
		sb := strings.Builder{}
		sb.WriteString("**error** (")
		sb.WriteString(toolName)
		sb.WriteString(")\n\n")
		sb.WriteString("```\n")
		sb.WriteString(evt.Error)
		sb.WriteString("\n```")
		return clampBody(sb.String(), maxBytes)
	}
	// A successful edit_file replacement can produce the same bytes as the
	// original file. Keep the completed tool card, but do not expose its empty
	// turn-diff envelope (or the remaining transport metadata) as UI output.
	if isNoOpEditFileStep(evt, toolName) {
		return "", false
	}
	var body string
	switch toolName {
	case "read_file":
		body, truncated = formatReadFileStep(evt, maxBytes)
	case "write_file", "edit_file":
		body, truncated = formatFileChangeStep(evt, maxBytes)
	case "shell":
		body, truncated = formatShellStep(evt, maxBytes)
	case "web_fetch":
		body, truncated = formatWebFetchStep(evt, maxBytes)
	case "web_search":
		body, truncated = formatWebSearchStep(evt, maxBytes)
	case "subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list":
		body, truncated = formatSubagentCallStep(evt, maxBytes)
	case "intermediate_tool":
		body, truncated = formatIntermediateToolStep(evt, maxBytes)
	case "present_files":
		body, truncated = formatPresentFilesStep(evt, maxBytes)
	case "exit_plan_mode":
		body, truncated = formatExitPlanModeStep(evt, maxBytes)
	case "user_interaction":
		body, truncated = formatUserInteractionStep(evt, maxBytes)
	case "request_permissions":
		body, truncated = formatRequestPermissionsStep(evt, maxBytes)
	case "retrieve_output":
		body, truncated = formatRetrieveOutputStep(evt, maxBytes)
	case "lsp":
		body, truncated = formatLSPStep(evt, maxBytes)
	case "memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note":
		body, truncated = formatMemoryToolStep(evt, toolName, maxBytes)
	case "skill_publish":
		body, truncated = formatSkillPublishStep(evt, maxBytes)
	default:
		body, truncated = formatGenericToolStep(evt, toolName, maxBytes)
	}
	return body, truncated
}

// failedToolEnvelopeHeading is what a failed tool's shared body opens with.
const failedToolEnvelopeHeading = "**error**"

// FailedToolDisplayReason reads the reason back out of a failed tool's shared
// body — the inverse of the envelope FormatToolStepResult writes — so a surface
// that kept only the body (a replayed row) shows the reader the same sentence
// the live card showed, tool name and all absent. ok is false when the content
// is not that envelope, which is every body that was not written by the failure
// path.
func FailedToolDisplayReason(body string) (string, bool) {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(strings.ToLower(trimmed), failedToolEnvelopeHeading) {
		return "", false
	}
	heading := trimmed
	remainder := ""
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		heading = strings.TrimSpace(trimmed[:idx])
		remainder = strings.TrimSpace(trimmed[idx+1:])
	}
	// The envelope's own shape: a heading, then the reason in a fence.
	if fenced := firstFencedBody(remainder); fenced != "" {
		return fenced, true
	}
	if remainder != "" {
		return remainder, true
	}
	// The one-line shape a migrated row can carry: `**error** (tool) reason`.
	inline := strings.TrimSpace(heading[len(failedToolEnvelopeHeading):])
	if strings.HasPrefix(inline, "(") {
		if idx := strings.IndexByte(inline, ')'); idx >= 0 {
			inline = strings.TrimSpace(inline[idx+1:])
		}
	}
	if inline != "" {
		return inline, true
	}
	return "", false
}

// skillLoadDisplayBody is the semantic text a completed or failed skill step
// carries as its user-visible body. It names where the skill was loaded from
// and, on failure, the raw error as-is: error text is what diagnosis needs, and
// any rewriting risks hiding exactly the detail that mattered. The absolute
// path is intentional — this layer has no cwd — and each surface shortens it
// for display.
func skillLoadDisplayBody(evt StepEvent, path string) string {
	if strings.TrimSpace(evt.Error) != "" {
		return "Failed to load from " + path + "\n" + evt.Error
	}
	return "Loaded from " + path
}

// formatSkillPublishStep is a completed publish's body: the one sentence a
// person needs — what version was written and when it takes effect — instead of
// the output map behind it. The version is the fact the head also names; a
// publish that reported none still says what happened.
func formatSkillPublishStep(evt StepEvent, maxBytes int) (string, bool) {
	version, _ := firstInt(evt.Output, "skill_version")
	if version <= 0 {
		return clampBody("Published. It takes effect in the next session.", maxBytes)
	}
	return clampBody(fmt.Sprintf("v%d published. It takes effect in the next session.", version), maxBytes)
}

// formatFileChangeStep renders write_file/edit_file's body: its turn diff and
// any diagnostics. The metadata fields status/abs_path/replaced stay out of
// the card — the head names the file and the diff shows the change — so the
// Web and VS Code cards draw the diff block alone, with no trailing output:
// JSON block. A payload with neither a diff nor diagnostics (for example a
// malformed turn_diff) still reads as field rows.
func formatFileChangeStep(evt StepEvent, maxBytes int) (string, bool) {
	var sb strings.Builder
	if section := turnDiffSection(evt.Output); section != "" {
		sb.WriteString(section)
		sb.WriteString("\n\n")
	}
	if section := lspDiagnosticsSection(evt.Output); section != "" {
		sb.WriteString(section)
		sb.WriteString("\n\n")
	}
	if sb.Len() == 0 {
		rest := compactExplainableOutput(outputWithout(evt.Output, "turn_diff", "lsp_diagnostics"))
		if len(rest) > 0 {
			if b, err := json.Marshal(rest); err == nil {
				if answer, ok := ReadToolAnswer(string(b)); ok {
					sb.WriteString(answer.String())
					sb.WriteString("\n\n")
				}
			}
		}
	}
	return clampBody(strings.TrimRight(sb.String(), "\n"), maxBytes)
}

func BuildToolMeta(evt StepEvent) ToolMeta {
	evt = NormalizeToolStepForDisplay(evt)
	meta := ToolMeta{
		ToolName:   strings.TrimSpace(evt.ToolName),
		Status:     strings.TrimSpace(stepStatusLabel(evt)),
		Purpose:    strings.TrimSpace(toolPurpose(evt)),
		Invocation: strings.TrimSpace(toolInvocationLabel(evt)),
	}
	if len(evt.Input) > 0 {
		meta.Input = evt.Input
	}
	// result_lines is the paging read's own report of how many content lines
	// it returned; offset is the 0-based line it started at (absent means the
	// read began at the top). Surfaces count file lines from these facts, so
	// a narrow terminal's wrapped rows can never masquerade as extra lines.
	if n, ok := firstInt(evt.Output, "result_lines"); ok && n > 0 {
		meta.ResultLines = n
		meta.ResultOffset = intFromAny(evt.Output["offset"])
	}
	// An image read (read_file or an MCP tool result) reports its artifact as
	// facts a surface derives from: the path to fetch, the pixel size, the byte
	// count. The map carries no base64 — a surface reads the pixels by path.
	if kind, _ := evt.Output["preview_kind"].(string); strings.EqualFold(strings.TrimSpace(kind), "image") {
		meta.PreviewKind = "image"
		meta.PreviewPath = strings.TrimSpace(stringFromAny(evt.Output["abs_path"]))
		meta.PreviewMIME = strings.TrimSpace(stringFromAny(evt.Output["image_mime"]))
		meta.PreviewWidth = intFromAny(evt.Output["image_width"])
		meta.PreviewHeight = intFromAny(evt.Output["image_height"])
		meta.PreviewBytes = intFromAny(evt.Output["image_bytes"])
		meta.PreviewScaled = boolFromAny(evt.Output["image_scaled"])
	}
	if meta.Status == "running" && !evt.StartedAt.IsZero() {
		meta.StartedAtMs = evt.StartedAt.UnixMilli()
	}
	if name, path, ok := skillStepMetadata(evt); ok {
		meta.Category = "skill"
		meta.SkillName = name
		meta.SkillPath = path
	}
	// A publish reports the version it wrote; the card's head names it. It is a
	// fact like result_lines and the preview fields: projected here so the live
	// card and a reloaded row derive the same head from the same numbers.
	if meta.ToolName == "skill_publish" {
		if v, ok := firstInt(evt.Output, "skill_version"); ok && v > 0 {
			meta.SkillVersion = v
		}
	}
	if call, ok := SubagentCallFromStep(evt); ok {
		meta.SubagentCall = call
	}
	// The refusal's own words ride the meta so the card that shows the refusal
	// can show them (plan 135); every other call keeps the field empty.
	if evt.Denied {
		meta.DenyFeedback = strings.TrimSpace(evt.DenyFeedback)
	}
	// A kept plan (plan 148): the exit was approved as "keep the plan only".
	// The card header and body derive from this fact, live and replay alike.
	if strings.EqualFold(strings.TrimSpace(evt.ToolName), "exit_plan_mode") && meta.Status == "completed" {
		if parsed, ok := exitPlanModeResult(evt); ok && parsed.PlanOnly {
			meta.PlanOnly = true
		}
	}
	if rows := DeliverablesFrom(evt.Output); len(rows) > 0 {
		meta.Deliverables = rows
	}
	return meta
}

// skillStepMetadata projects the structured skill identity of a step. The
// structured Category field is the only identity an explicit invocation needs;
// a read_file step may still carry its identity as output markers persisted by
// older events. Description prefixes, tool names and step-id spellings are
// never consulted.
func skillStepMetadata(evt StepEvent) (name, path string, ok bool) {
	name = strings.TrimSpace(evt.SkillName)
	path = strings.TrimSpace(evt.SkillPath)
	if strings.EqualFold(strings.TrimSpace(evt.Category), "skill") {
		if name == "" || path == "" {
			return "", "", false
		}
		return name, path, true
	}
	if !strings.EqualFold(strings.TrimSpace(evt.ToolName), "read_file") {
		return "", "", false
	}
	if name != "" && path != "" {
		return name, path, true
	}
	kind := ""
	if evt.Output != nil {
		kind, _ = evt.Output["preview_kind"].(string)
		name, _ = evt.Output["skill_name"].(string)
		path, _ = evt.Output["skill_path"].(string)
	}
	name = strings.TrimSpace(name)
	path = strings.TrimSpace(path)
	if !strings.EqualFold(strings.TrimSpace(kind), "skill") || name == "" || path == "" {
		return "", "", false
	}
	return name, path, true
}

func EnrichToolMeta(ctx context.Context, meta ToolMeta) ToolMeta {
	if ctx == nil {
		return meta
	}
	if agentID := strings.TrimSpace(HookAgentIDFromContext(ctx)); agentID != "" {
		meta.AgentID = agentID
	}
	if subtype := strings.TrimSpace(SubagentTypeFromContext(ctx)); subtype != "" {
		meta.AgentType = subtype
		if strings.TrimSpace(meta.AgentKind) == "" {
			meta.AgentKind = "typed"
		}
	}
	if IsForkChildFromContext(ctx) {
		if strings.TrimSpace(meta.AgentKind) == "" {
			meta.AgentKind = "fork"
		}
		if strings.TrimSpace(meta.AgentType) == "" {
			meta.AgentType = "fork"
		}
	}
	if strings.TrimSpace(meta.AgentID) == "" {
		meta.AgentType = ""
		meta.AgentKind = ""
	}
	return meta
}

func SummarizeToolStep(evt StepEvent) string {
	evt = NormalizeToolStepForDisplay(evt)
	toolName := strings.TrimSpace(evt.ToolName)
	if toolName == "" {
		return ""
	}
	if errText := strings.TrimSpace(evt.Error); errText != "" {
		return "failed: " + truncateSummary(errText)
	}
	// A refused call never ran, so "ran ..." would claim it did. It carries
	// no summary of its own - its status and body say what happened - and
	// surfaces label it by its invocation, exactly as they label the
	// persisted denial row.
	if evt.Denied {
		return ""
	}
	// A process step carries no summary line of its own: its head already names
	// the command it started, waited on or killed (owner 2026-11-24), and a line
	// saying "ran <command>" beside that head repeats it.
	if strings.EqualFold(toolName, "process") {
		return ""
	}
	invocation := toolInvocationLabel(evt)
	if invocation == "" {
		invocation = toolName
	}
	if summary, ok := subagentStepSummary(evt, toolName); ok {
		return summary
	}
	switch strings.TrimSpace(evt.Kind) {
	case StepKindToolStarted, StepKindToolParallelStarted, StepKindToolOutputDelta:
		if toolName == "user_interaction" {
			return userInteractionLabel("asking user", evt)
		}
		return "running " + invocation
	case StepKindToolCompleted, StepKindToolParallelCompleted:
		if toolName == "user_interaction" {
			// The question is the call: while it waits it is being asked, and
			// once answered it was asked — never "ran", never an approval.
			if stepRequiresApproval(evt) {
				return userInteractionLabel("asking user", evt)
			}
			return userInteractionLabel("asked user", evt)
		}
		if stepRequiresApproval(evt) {
			return "awaiting approval " + invocation
		}
		if toolName == "request_permissions" {
			return requestPermissionsCompletionSummary(evt, invocation)
		}
		if toolName == "lsp" {
			if summary := lspStepSummary(evt); summary != "" {
				return summary
			}
		}
		if toolName == "intermediate_tool" {
			action := strings.ToLower(strings.TrimSpace(firstString(evt.Input, "action")))
			if action == "" {
				action = strings.ToLower(strings.TrimSpace(stringFromAny(evt.Output["action"])))
			}
			switch action {
			case "", "append":
				return "saved intermediate notes"
			case "read":
				if strings.TrimSpace(stringFromAny(evt.Output["content"])) == "" {
					return "reviewed intermediate notes empty"
				}
				return "reviewed intermediate notes"
			case "clear":
				return "cleared intermediate notes"
			}
		}
		if summary, ok := memoryStepSummary(evt, toolName); ok {
			return summary
		}
		summary := strings.TrimSpace(stringFromAny(evt.Output["summary"]))
		if summary != "" {
			return truncateSummary(summary)
		}
		// An image read has no line range to name; it gets its own summary
		// naming the file and its encoded size. A PDF read draws the same card
		// (preview_kind=image, one page rendered) but names the document, its
		// page count and the pages shown. A PDF read that rendered no pages
		// (a start past the last page) carries no image keys at all, so the
		// gate admits it through its page facts instead.
		if toolName == "read_file" && (isImageReadStep(evt) || isPdfReadStep(evt)) {
			if isPdfReadStep(evt) {
				return readPdfStepSummary(evt)
			}
			return readImageStepSummary(evt)
		}
		// read_file / read: show line range (e.g. "lines 586-610") instead of
		// a raw line count ("42 lines"), since the caller passes offset+limit.
		if toolName == "read" || toolName == "read_file" {
			offset := intFromAny(evt.Input["offset"])
			limit := intFromAny(evt.Input["limit"])
			if limit > 0 {
				start := offset + 1 // 0-based offset → 1-based display
				end := offset + limit
				return "ran " + invocation + " lines " + strconv.Itoa(start) + "-" + strconv.Itoa(end)
			}
			// The LLM may omit offset/limit from its arguments, but the tool
			// implementation always stores the effective normalized values in
			// the output map. Fall back to those so the display always shows a
			// line range instead of a bare count.
			offset = intFromAny(evt.Output["offset"])
			if n := intFromAny(evt.Output["result_lines"]); n > 0 {
				start := offset + 1
				end := offset + n
				return "ran " + invocation + " lines " + strconv.Itoa(start) + "-" + strconv.Itoa(end)
			}
		}
		if preview := strings.TrimSpace(stringFromAny(evt.Output["stdout_preview"])); strings.EqualFold(preview, "no changes") {
			return "ran " + invocation + " no changes"
		}
		if n := intFromAny(evt.Output["stdout_bytes"]); n > 0 {
			return "ran " + invocation + " " + formatBytes(n)
		}
		if n, ok := firstInt(evt.Output, "result_lines", "stdout_lines"); ok {
			return "ran " + invocation + " " + formatCountLabel(n, "line", "lines")
		}
		if text := strings.TrimSpace(stringFromAny(evt.Output["preview_text"])); text != "" {
			return "ran " + invocation + " " + formatLineCount(text)
		}
		if n, ok := firstInt(evt.Output, "matches", "paths", "files", "roots", "items", "count", "tokens", "candidates"); ok {
			suffix := formatCountForTool(toolName, n)
			return "ran " + invocation + " " + suffix
		}
		if path := pathFromInputOrOutput(evt); path != "" {
			return "ran " + invocation + " " + pathBaseOrPath(path)
		}
		if len(evt.Output) > 0 {
			return "ran " + invocation
		}
		return "ran " + invocation
	default:
		if summary := strings.TrimSpace(stringFromAny(evt.Output["summary"])); summary != "" {
			return truncateSummary(summary)
		}
	}
	return invocation
}

// subagentTaskCountLabel is the "<N> [<type>] task(s)" every subagent card
// header is built from: the type appears when every task runs as the same
// known type. The summary and the terminal's card header say the same words.
func subagentTaskCountLabel(call *event.SubagentCall, withType bool) string {
	n := len(call.Tasks)
	noun := "tasks"
	if n == 1 {
		noun = "task"
	}
	if !withType || n == 0 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	first := ""
	same := true
	for i, task := range call.Tasks {
		t := strings.TrimSpace(task.AgentType)
		if t == "" {
			same = false
			break
		}
		if i == 0 {
			first = t
		} else if t != first {
			same = false
			break
		}
	}
	if !same {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %s %s", n, first, noun)
}

// subagentStepSummary is a subagent_* call's transcript summary: the
// lowercase form of the card header (plan 013's header table), so the summary
// line and the card can never disagree about what the call did.
func subagentStepSummary(evt StepEvent, toolName string) (string, bool) {
	if !subagentCallTool(toolName) {
		return "", false
	}
	call, _ := SubagentCallFromStep(evt)
	running := false
	switch strings.TrimSpace(evt.Kind) {
	case StepKindToolStarted, StepKindToolParallelStarted, StepKindToolOutputDelta:
		running = true
	}
	// The only case where the running wording differs within one verb: a
	// send that has not started its agent yet is starting one in the
	// background; once the facts show the agent running, so does the line.
	backgroundStarting := false
	if running && toolName == "subagent_send" && len(call.Tasks) == 1 && call.Tasks[0].Status != "running" {
		backgroundStarting = true
	}
	switch toolName {
	case "subagent_run", "subagent_fanout":
		if running {
			return "running " + subagentTaskCountLabel(call, true), true
		}
		return "ran " + subagentTaskCountLabel(call, true), true
	case "subagent_send":
		label := subagentTaskCountLabel(call, true)
		switch {
		case backgroundStarting:
			return "starting " + label + " in background", true
		case running:
			return "running " + label + " in background", true
		default:
			return "ran " + label + " in background", true
		}
	case "subagent_continue":
		if running {
			return "continuing " + subagentTaskCountLabel(call, true), true
		}
		return "continued " + subagentTaskCountLabel(call, true), true
	case "subagent_status":
		if running {
			return "checking " + subagentTaskCountLabel(call, false), true
		}
		return "checked " + subagentTaskCountLabel(call, true), true
	case "subagent_wait":
		if running {
			return "waiting for " + subagentTaskCountLabel(call, true), true
		}
		return "waited for " + subagentTaskCountLabel(call, true), true
	case "subagent_close":
		if running {
			return "stopping " + subagentTaskCountLabel(call, false), true
		}
		return "stopped " + subagentTaskCountLabel(call, true), true
	default: // subagent_list
		if running {
			return "listing tasks", true
		}
		return "listed " + subagentTaskCountLabel(call, false), true
	}
}

// requestPermissionsCompletionSummary builds the one-line transcript summary
// for a completed request_permissions step, naming the approval outcome and,
// for approval-exempt (auto-approved) calls, the policy condition that
// exempted it from an interactive prompt.
func requestPermissionsCompletionSummary(evt StepEvent, invocation string) string {
	status := strings.ToLower(strings.TrimSpace(stringFromAny(evt.Output["approval_status"])))
	reason := strings.TrimSpace(stringFromAny(evt.Output["approval_reason"]))
	switch status {
	case "auto_approved":
		if reason != "" {
			return "auto-approved " + invocation + " " + truncateSummary(reason)
		}
		return "auto-approved " + invocation + " (no approval prompt needed)"
	case "denied":
		if reason != "" {
			return "denied " + invocation + " " + truncateSummary(reason)
		}
		return "denied " + invocation
	case "approved":
		return "approved " + invocation
	default:
		return "ran " + invocation
	}
}

func formatReadFileStep(evt StepEvent, maxBytes int) (string, bool) {
	// An image read has no body to show: one line naming the file, its pixel
	// size and its encoded size. It must never fall through to the JSON dump
	// below, whose only content would be the same metadata in a worse shape.
	if isImageReadStep(evt) {
		return clampBody(readImageStepLine(evt), maxBytes)
	}
	pathHint := readFilePathHint(evt)
	lang := "text"
	if pathHint != "" {
		lang = chromaLangFromPath(pathHint)
	}
	var body string
	if evt.Output != nil {
		if rt, ok := evt.Output["preview_text"].(string); ok {
			body = rt
		}
	}
	if strings.TrimSpace(body) == "" {
		sb := strings.Builder{}
		sb.WriteString("_(no file body in step payload)_\n\n")
		if pathHint != "" {
			sb.WriteString("path: `")
			sb.WriteString(pathHint)
			sb.WriteString("`\n\n")
		}
		if evt.Output != nil {
			if b, err := json.MarshalIndent(evt.Output, "", "  "); err == nil {
				sb.WriteString("```json\n")
				sb.WriteString(string(b))
				sb.WriteString("\n```")
			}
		}
		return clampBody(sb.String(), maxBytes)
	}
	out := fmt.Sprintf("path: `%s`\n\n```%s\n%s\n```", pathHint, lang, body)
	return clampBody(out, maxBytes)
}

// readImageStepSummary names a read image the way a one-line tool summary
// does: the file it read and its encoded size.
func readImageStepSummary(evt StepEvent) string {
	label := strings.TrimSpace(pathBaseOrPath(readFilePathHint(evt)))
	if label == "" {
		label = "image"
	}
	return "Read " + label + " image " + formatBytes(intFromAny(evt.Output["image_bytes"]))
}

// isImageReadStep reports whether a read_file step handed back an image. Its
// surface output is marked preview_kind=image and carries no text body.
func isImageReadStep(evt StepEvent) bool {
	return evt.Output != nil && strings.TrimSpace(stringFromAny(evt.Output["preview_kind"])) == "image"
}

// readImageStepLine is the one-line body for an image read: the absolute path,
// the pixel dimensions, and the encoded size (with a note when it was
// downscaled to fit). It never carries base64.
func readImageStepLine(evt StepEvent) string {
	path := strings.TrimSpace(stringFromAny(evt.Output["abs_path"]))
	if path == "" {
		path = readFilePathHint(evt)
	}
	width := intFromAny(evt.Output["image_width"])
	height := intFromAny(evt.Output["image_height"])
	line := fmt.Sprintf("path: `%s` image %dx%d %s", path, width, height, formatBytes(intFromAny(evt.Output["image_bytes"])))
	if boolFromAny(evt.Output["image_scaled"]) {
		line += " scaled"
	}
	return line
}

// isPdfReadStep reports whether a read_file step is a PDF read: a step that
// carries the document's page facts. The page facts are what distinguish it
// from a plain image read while both share one card, and they are the only
// marker an empty PDF read (no image keys, nothing rendered) has.
func isPdfReadStep(evt StepEvent) bool {
	return evt.Output != nil && intFromAny(evt.Output["pdf_page_count"]) > 0
}

// readPdfStepSummary names a read PDF the way a one-line tool summary does: the
// document and its page count, and, when only some pages were rendered, the
// page range shown — the real page numbers from pdf_pages, not a window that
// assumes page 1. pdf_pages and pdf_page_count are written by the same
// pdfReadOutput call, so a step that passes the gate always has both.
func readPdfStepSummary(evt StepEvent) string {
	label := strings.TrimSpace(pathBaseOrPath(readFilePathHint(evt)))
	if label == "" {
		label = "pdf"
	}
	pageCount := intFromAny(evt.Output["pdf_page_count"])
	summary := "Read " + label + " PDF " + strconv.Itoa(pageCount) + " pages"
	if rendered := intFromAny(evt.Output["pdf_rendered"]); rendered > 0 && rendered < pageCount {
		pages := intsFromAny(evt.Output["pdf_pages"])
		summary += " rendered pages " + strconv.Itoa(pages[0]) + "-" + strconv.Itoa(pages[len(pages)-1])
	}
	return summary
}

func readFilePathHint(evt StepEvent) string {
	// A read whose path was repaired into the skill catalog read a different
	// file than the one in the arguments; show the file that was read.
	if repaired := RepairedReadPath(evt); repaired != "" {
		return repaired
	}
	if evt.Input != nil {
		if fp, ok := evt.Input["file_path"].(string); ok && strings.TrimSpace(fp) != "" {
			return strings.TrimSpace(fp)
		}
	}
	if evt.Output != nil {
		if fp, ok := evt.Output["file_path"].(string); ok && strings.TrimSpace(fp) != "" {
			return strings.TrimSpace(fp)
		}
		if abs, ok := evt.Output["abs_path"].(string); ok && strings.TrimSpace(abs) != "" {
			return strings.TrimSpace(abs)
		}
	}
	return ""
}

// RepairedReadPath returns the file a read_file step actually read when its
// requested path was repaired into a loaded skill's root, and "" otherwise.
func RepairedReadPath(evt StepEvent) string {
	if evt.Output == nil {
		return ""
	}
	if from, ok := evt.Output["repaired_from"].(string); !ok || strings.TrimSpace(from) == "" {
		return ""
	}
	abs, ok := evt.Output["abs_path"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(abs)
}

// trimBlankEdgeLines drops the blank lines that pad a multi-line tool payload
// at either edge, plus the trailing whitespace of its last content line, and
// leaves every content line otherwise byte-for-byte intact.
//
// strings.TrimSpace is the wrong tool for a payload that is drawn line by line,
// and was the bug: it treats the payload as one string, so it strips the leading
// whitespace of the FIRST content line only — every later line keeps its own,
// and the card's first row lands N columns left of the rest (the gateway's
// startup route table, "  %-8s%s" in pkg/gateway/serve_run.go, is the case that
// surfaced it). A blank line at either edge still has to go: a fenced block must
// not open on an empty row, and an all-blank payload is still empty.
func trimBlankEdgeLines(s string) string {
	lines := strings.Split(s, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return ""
	}
	out := lines[start:end]
	out[len(out)-1] = strings.TrimRight(out[len(out)-1], " \t")
	return strings.Join(out, "\n")
}

// fenceFor is the shortest backtick fence longer than any backtick run at the
// start of a line in text, never shorter than three — so a fence it opens
// cannot be closed early by the very text it wraps.
func fenceFor(text string) string {
	longest := 3
	for _, line := range strings.Split(text, "\n") {
		if n := diffFenceLen(strings.TrimLeft(line, " \t")); n >= longest {
			longest = n + 1
		}
	}
	return strings.Repeat("`", longest)
}

func formatShellStep(evt StepEvent, maxBytes int) (string, bool) {
	sb := strings.Builder{}
	sb.WriteString("**shell**\n\n")
	applyPatch := boolFromAny(evt.Output["apply_patch"])
	// An apply_patch card never shows the command: the patch itself is the
	// change, and it is shown below as diff blocks. The full command still
	// rides the card header.
	if len(evt.Input) > 0 && !applyPatch {
		if b, err := json.MarshalIndent(evt.Input, "", "  "); err == nil {
			sb.WriteString("input:\n\n```json\n")
			sb.WriteString(string(b))
			sb.WriteString("\n```\n\n")
		}
	}
	if len(evt.Output) > 0 {
		stdout := trimBlankEdgeLines(stringFromAny(evt.Output["stdout"]))
		stderr := trimBlankEdgeLines(stringFromAny(evt.Output["stderr"]))
		if stdout != "" {
			fence := fenceFor(stdout)
			sb.WriteString("stdout:\n\n")
			sb.WriteString(fence)
			sb.WriteString(shellOutputLang(evt, stdout))
			sb.WriteString("\n")
			sb.WriteString(stdout)
			sb.WriteString("\n")
			sb.WriteString(fence)
			sb.WriteString("\n\n")
		}
		if stderr != "" {
			fence := fenceFor(stderr)
			sb.WriteString("stderr:\n\n")
			sb.WriteString(fence)
			sb.WriteString("text\n")
			sb.WriteString(stderr)
			sb.WriteString("\n")
			sb.WriteString(fence)
			sb.WriteString("\n\n")
		}
		if note := omittedBytesNote(evt.Output); note != "" {
			sb.WriteString(note)
			sb.WriteString("\n\n")
		}
		if blocks, ok := shellDiffBlocks(evt.Output); ok {
			budget := maxBytes - sb.Len() - 4096 // leave room for the metadata block and the diagnostics
			if budget <= 0 {
				budget = 1 // headers only
			}
			if section := diffBlocksMarkdown(blocks, budget); section != "" {
				sb.WriteString(section)
				sb.WriteString("\n\n")
			}
		}
		renderOutput := shellOutputMetadataOnly(evt.Output)
		if len(renderOutput) > 0 {
			if b, err := json.MarshalIndent(renderOutput, "", "  "); err == nil {
				sb.WriteString("output:\n\n```json\n")
				sb.WriteString(string(b))
				sb.WriteString("\n```")
			}
		}
	}
	if diagSection := lspDiagnosticsSection(evt.Output); diagSection != "" {
		sb.WriteString("\n\n")
		sb.WriteString(diagSection)
	}
	return clampBody(sb.String(), maxBytes)
}

func shellOutputLang(evt StepEvent, stdout string) string {
	command := strings.ToLower(strings.TrimSpace(stringFromAny(evt.Input["command"])))
	text := strings.TrimSpace(stdout)
	if strings.HasPrefix(text, "diff --git ") ||
		strings.HasPrefix(text, "--- ") ||
		strings.HasPrefix(command, "git diff") {
		return "diff"
	}
	return "text"
}

func formatMemoryToolStep(evt StepEvent, tool string, maxBytes int) (string, bool) {
	if tool == "memories_add_ad_hoc_note" {
		if len(evt.Output) == 0 {
			return "Memory tool returned an unreadable note result.", false
		}
		result, ok := memoryResultPayload(evt.Output)
		if !ok || !validMemoryAddNoteResult(mapFromAny(result)) {
			return "Memory tool returned an unreadable note result.", false
		}
		note := stringFromAny(evt.Input["note"])
		if strings.TrimSpace(note) == "" {
			return "Memory tool returned a note result without displayable content.", false
		}
		return clampBody(note, maxBytes)
	}
	result, ok := memoryResultPayload(evt.Output)
	if !ok {
		return "Memory tool returned an unreadable result.", false
	}
	data := mapFromAny(result)
	switch tool {
	case "memories_list":
		if !validMemoryListResult(data) {
			return "Memory tool returned an unreadable list result.", false
		}
		return formatMemoryListResult(data, maxBytes)
	case "memories_read":
		if !validMemoryReadResult(data) {
			return "Memory tool returned an unreadable file result.", false
		}
		return formatMemoryReadResult(data, maxBytes)
	case "memories_search":
		if !validMemorySearchResult(data) {
			return "Memory tool returned an unreadable search result.", false
		}
		return formatMemorySearchResult(data, maxBytes)
	default:
		return "Memory tool returned an unreadable result.", false
	}
}

func memoryResultPayload(output map[string]any) (any, bool) {
	if len(output) == 0 {
		return nil, false
	}
	if raw, exists := output["output"]; exists {
		switch value := raw.(type) {
		case map[string]any:
			return value, true
		case string:
			if strings.TrimSpace(value) == "" {
				return nil, false
			}
			decoder := json.NewDecoder(strings.NewReader(value))
			var decoded any
			if err := decoder.Decode(&decoded); err != nil {
				return nil, false
			}
			var trailing any
			if err := decoder.Decode(&trailing); err != io.EOF {
				return nil, false
			}
			if decodedMap, ok := decoded.(map[string]any); ok {
				if nested, exists := decodedMap["output"]; exists {
					return nested, nested != nil
				}
			}
			return decoded, decoded != nil
		default:
			return nil, false
		}
	}
	return output, true
}

func validMemoryListResult(data map[string]any) bool {
	if path, exists := data["path"]; exists && path != nil {
		if _, ok := path.(string); !ok {
			return false
		}
	}
	if _, ok := data["truncated"].(bool); !ok {
		return false
	}
	if cursor, exists := data["next_cursor"]; exists && cursor != nil {
		if _, ok := cursor.(string); !ok {
			return false
		}
	}
	entries, exists := data["entries"]
	if !exists {
		return false
	}
	if entries == nil {
		return true
	}
	items := sliceFromAny(entries)
	if entries != nil && items == nil {
		return false
	}
	for _, entry := range items {
		item := mapFromAny(entry)
		if _, ok := item["path"].(string); !ok {
			return false
		}
		if _, ok := item["entry_type"].(string); !ok {
			return false
		}
	}
	return true
}

// validMemoryAddNoteResult accepts the note-write result shape: the stored
// path, and nothing else. Sessions recorded before the tool returned a path
// carry an empty object, so that stays valid too and old transcripts still
// replay as the note body rather than as an error.
func validMemoryAddNoteResult(data map[string]any) bool {
	if len(data) == 0 {
		return true
	}
	if len(data) != 1 {
		return false
	}
	path, ok := data["path"].(string)
	return ok && strings.TrimSpace(path) != ""
}

func validMemoryReadResult(data map[string]any) bool {
	path, pathOK := data["path"].(string)
	_, contentOK := data["content"].(string)
	_, startOK := integerValue(data["start_line_number"])
	_, truncatedOK := data["truncated"].(bool)
	return pathOK && strings.TrimSpace(path) != "" && contentOK && startOK && truncatedOK
}

func validMemorySearchResult(data map[string]any) bool {
	if path, exists := data["path"]; exists && path != nil {
		if _, ok := path.(string); !ok {
			return false
		}
	}
	queriesValue, queriesOK := data["queries"]
	matches, matchesOK := data["matches"]
	queries := stringSliceFromAny(queriesValue)
	if !queriesOK || !matchesOK || queriesValue == nil || len(queries) == 0 {
		return false
	}
	for _, query := range queries {
		if strings.TrimSpace(query) == "" {
			return false
		}
	}
	if matches == nil {
		return true
	}
	items := sliceFromAny(matches)
	if matches != nil && items == nil {
		return false
	}
	for _, match := range items {
		item := mapFromAny(match)
		path, pathOK := item["path"].(string)
		_, contentOK := item["content"].(string)
		_, lineOK := integerValue(item["match_line_number"])
		if !pathOK || strings.TrimSpace(path) == "" || !contentOK || !lineOK {
			return false
		}
	}
	return true
}

func integerValue(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case int32:
		return int(number), true
	case int64:
		return int(number), true
	case float64:
		return int(number), number == float64(int(number))
	case float32:
		return int(number), number == float32(int(number))
	default:
		return 0, false
	}
}

func formatMemoryListResult(result any, maxBytes int) (string, bool) {
	data := mapFromAny(result)
	path := memoryDisplayPath(stringFromAny(data["path"]))
	entries := sliceFromAny(data["entries"])
	var sb strings.Builder
	fmt.Fprintf(&sb, "**Memories in %s**", markdownCode(path))
	if len(entries) == 0 {
		sb.WriteString("\n\nNo files or folders found.")
	} else {
		for _, entry := range entries {
			item := mapFromAny(entry)
			entryPath := strings.TrimSpace(stringFromAny(item["path"]))
			label := "file"
			if strings.EqualFold(strings.TrimSpace(stringFromAny(item["entry_type"])), "directory") {
				label = "folder"
			}
			fmt.Fprintf(&sb, "\n\n- %s %s", markdownCode(entryPath), label)
		}
	}
	appendMemoryPagination(&sb, data)
	return clampBody(sb.String(), maxBytes)
}

func formatMemoryReadResult(result any, maxBytes int) (string, bool) {
	data := mapFromAny(result)
	path := memoryDisplayPath(stringFromAny(data["path"]))
	start := intFromAny(data["start_line_number"])
	content := strings.TrimRight(stringFromAny(data["content"]), "\n")
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s starting at line %d", markdownCode(path), start)
	if content == "" {
		sb.WriteString("\n\nThis file is empty.")
	} else {
		sb.WriteString("\n\n")
		sb.WriteString(content)
	}
	if boolFromAny(data["truncated"]) {
		sb.WriteString("\n\n_Only part of this file is shown. Read again with a narrower line range._")
	}
	return clampBody(sb.String(), maxBytes)
}

// formatMemorySearchResult renders what the search found, and nothing else.
//
// The queries and the file they were searched in are already on the header, so
// repeating them here would say the same thing twice. A search that matched
// nothing therefore has no body at all: an empty result hands every surface its
// own shared empty-output placeholder, which is what a reader recognizes as
// "this call produced nothing", instead of a sentence only this one tool uses.
//
// What the header cannot say is which query recalled which memory: a call
// carries several queries and each hit answers to only some of them. So the
// matched text emphasizes the queries where they occur in it, and the reader
// sees what recalled the memory in the memory itself. input carries the call's
// case and normalization settings, which decide what counts as an occurrence.
func formatMemorySearchResult(result any, maxBytes int) (string, bool) {
	data := mapFromAny(result)
	matches := sliceFromAny(data["matches"])
	if len(matches) == 0 {
		return "", false
	}
	allQueries := stringSliceFromAny(data["queries"])
	var sb strings.Builder
	for index, match := range matches {
		item := mapFromAny(match)
		path := memoryDisplayPath(stringFromAny(item["path"]))
		line := intFromAny(item["match_line_number"])
		// matched_terms are the terms this window shares with the queries, and
		// so the text that actually occurs in it. matched_queries is the
		// fallback for a payload that predates them, and the whole query list
		// for one that carries neither.
		hits := stringSliceFromAny(item["matched_terms"])
		if len(hits) == 0 {
			hits = stringSliceFromAny(item["matched_queries"])
		}
		if len(hits) == 0 {
			hits = allQueries
		}
		if index > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(markdownCode(path))
		if line > 0 {
			fmt.Fprintf(&sb, " line %d", line)
		}
		if content := strings.TrimRight(stringFromAny(item["content"]), "\n"); content != "" {
			sb.WriteString("\n\n")
			lines := strings.Split(content, "\n")
			for index, line := range lines {
				if index > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString("> ")
				sb.WriteString(emphasizeMatches(line, hits))
				// One line of the file is one line of the quote. Without an
				// explicit break the renderer folds the whole window into a
				// single paragraph, and a window of several lines comes back
				// run together with spaces where the file had newlines.
				if index < len(lines)-1 {
					sb.WriteString(markdownHardBreak)
				}
			}
		}
	}
	return clampBody(sb.String(), maxBytes)
}

// emphasizeMatches marks every occurrence of terms in line. Locating them is
// memory.MatchRanges' job, so a surface can never mark by a different rule than
// the search matched by.
//
// The line is quoted evidence, so every part of it — marked and unmarked alike
// — is escaped to render as the bytes the file holds, and the mark this adds is
// the only markup in it.
func emphasizeMatches(line string, terms []string) string {
	ranges := memory.MatchRanges(line, terms)
	var out strings.Builder
	out.Grow(len(line) + 8)
	cursor := 0
	for _, span := range ranges {
		if span[0] < cursor || span[1] > len(line) {
			continue
		}
		out.WriteString(markdownLiteral(line[cursor:span[0]], cursor == 0))
		out.WriteString(markdownMark(markdownLiteral(line[span[0]:span[1]], span[0] == 0)))
		cursor = span[1]
	}
	out.WriteString(markdownLiteral(line[cursor:], cursor == 0))
	return out.String()
}

// markdownHardBreak ends a line of quoted evidence. A trailing backslash is the
// one spelling of a Markdown hard break that survives trailing-whitespace
// trimming anywhere on the way to a renderer.
const markdownHardBreak = "\\"

// markdownInlineSyntax are the characters that begin an inline Markdown
// construct wherever they appear.
const markdownInlineSyntax = "\\`*_[]<&~|"

// markdownBlockSyntax are the characters that begin a block construct, and only
// at the start of a line.
const markdownBlockSyntax = "#>-+="

// markdownLiteral escapes text so that a renderer prints the text itself.
//
// A quoted memory line is an exact slice of a file, and files are full of
// characters Markdown reads as markup. A path with a snake_case segment is the
// case that gives the game away: "/…/chatibs_claw_client" holds two
// underscores, a renderer reads them as emphasis and removes them, and the
// reader is shown "/…/chatibsclawclient" — a path that does not exist, quoted
// as though the file said it. Evidence has to be the bytes it came from, so
// every character that could be read as markup is escaped and only the mark
// this package adds is left as markup.
//
// atLineStart adds the characters that begin a construct only there: the same
// hyphen that is inert mid-sentence starts a list at the head of a line, and a
// leading number followed by "." or ")" starts a numbered one.
func markdownLiteral(text string, atLineStart bool) string {
	if text == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(text) + 8)
	escapeAt := -1
	if atLineStart {
		escapeAt = markdownBlockMarker(text)
	}
	for index, char := range text {
		if index == escapeAt || strings.ContainsRune(markdownInlineSyntax, char) {
			out.WriteByte('\\')
		}
		out.WriteRune(char)
	}
	return out.String()
}

// markdownBlockMarker returns the byte offset of the character that would make
// the head of text a block marker, or -1 when it would not. A backslash only
// escapes ASCII punctuation, so for "12." it is the dot that has to carry the
// escape rather than the digit that starts it.
func markdownBlockMarker(text string) int {
	if text == "" {
		return -1
	}
	if strings.IndexByte(markdownBlockSyntax, text[0]) >= 0 {
		return 0
	}
	digits := 0
	for digits < len(text) && text[digits] >= '0' && text[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits < len(text) && (text[digits] == '.' || text[digits] == ')') {
		return digits
	}
	return -1
}

// markdownMark marks a span of quoted evidence with strong emphasis, which a
// surface draws in its own mark colour.
//
// Strong emphasis is the one inline construct that parses wherever a matched
// line puts it, including right against Chinese text. It must not trim the
// span: it is an exact slice of the line, and trimming would show the reader
// different text than the file holds. The value it wraps is already escaped,
// so the only markup in a quoted line is the pair of asterisks added here.
func markdownMark(value string) string {
	return "**" + value + "**"
}

func markdownCode(value string) string {
	value = strings.TrimSpace(value)
	fence := "`"
	for strings.Contains(value, fence) {
		fence += "`"
	}
	return fence + value + fence
}

func appendMemoryPagination(sb *strings.Builder, data map[string]any) {
	if sb == nil {
		return
	}
	if cursor := strings.TrimSpace(stringFromAny(data["next_cursor"])); cursor != "" {
		fmt.Fprintf(sb, "\n\n_More results are available. Continue with cursor %s._", markdownCode(cursor))
	} else if boolFromAny(data["truncated"]) {
		sb.WriteString("\n\n_More results are available. Continue with the next cursor._")
	}
}

// MemorySearchQueryLabel renders the queries of a memories_search call as a
// quoted list for tool headers, so a header never has to fall back to the raw
// argument JSON.
//
// Every query is listed in full. A header is where the reader checks what was
// actually asked for, so a surface that cannot fit the list wraps it onto more
// rows; dropping the tail behind an ellipsis would leave a search that matched
// nothing looking like it had asked something it never asked.
func MemorySearchQueryLabel(input map[string]any) string {
	queries := stringSliceFromAny(input["queries"])
	quoted := make([]string, 0, len(queries))
	for _, query := range queries {
		if q := strings.Join(strings.Fields(strings.TrimSpace(query)), " "); q != "" {
			quoted = append(quoted, strconv.Quote(q))
		}
	}
	return strings.Join(quoted, ", ")
}

// MemorySearchScopeLabel names the file or folder a memories_search call was
// restricted to, as the header suffix "in <path>", and "" for a search of the
// whole store.
//
// Without it a scoped search that matched nothing reads as "memory holds
// nothing about this" when it only means "this one file holds nothing about
// this" — which is exactly how a stale MEMORY.md was once mistaken for an
// empty memory store.
//
// It is the whole suffix of a memories_search header: the window around each
// hit is the search's own now, so there is no argument left for the header to
// report or contradict.
func MemorySearchScopeLabel(input map[string]any) string {
	path := strings.TrimSpace(firstString(input, "path"))
	if path == "" {
		return ""
	}
	return "in " + path
}

// joinHeaderParts builds a tool header from its segments without imposing a
// length cap: headers wrap, they do not truncate.
func joinHeaderParts(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.Join(strings.Fields(strings.TrimSpace(part)), " "); part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

// MemoryReadLineRange converts a memories_read call's 1-indexed line_offset and
// max_lines into the inclusive line range shown in completed tool headers. ok is
// false when the call did not bound the read.
func MemoryReadLineRange(input map[string]any) (lo, hi int, ok bool) {
	limit := intFromAny(input["max_lines"])
	if limit <= 0 {
		return 0, 0, false
	}
	offset := intFromAny(input["line_offset"])
	if offset < 1 {
		offset = 1
	}
	return offset, offset + limit - 1, true
}

// memoryStepSummary describes a completed memory tool call by its outcome
// (`searched memories "deploy" in MEMORY.md 3 matches`). The generic summary
// chain would otherwise repeat the path already in the invocation label, and
// result counts are only claimed when the payload was actually readable.
//
// None of these summaries is length-capped: the call's own arguments are what
// the reader is checking, and a surface that cannot fit them wraps.
func memoryStepSummary(evt StepEvent, tool string) (string, bool) {
	var data map[string]any
	if result, recognized := memoryResultPayload(evt.Output); recognized {
		data = mapFromAny(result)
	}
	countSuffix := func(key, singular, plural string) string {
		items, exists := data[key]
		if !exists {
			return ""
		}
		return formatCountLabel(len(sliceFromAny(items)), singular, plural)
	}
	withCount := func(label, count string) string {
		if count == "" {
			return label
		}
		return label + " " + count
	}
	path := firstString(evt.Input, "path")
	switch tool {
	case "memories_list":
		label := joinHeaderParts("listed memories", path)
		return withCount(label, countSuffix("entries", "entry", "entries")), true
	case "memories_read":
		label := joinHeaderParts("read memory", path)
		lineRange := ""
		if lo, hi, ok := MemoryReadLineRange(evt.Input); ok {
			lineRange = fmt.Sprintf("lines %d-%d", lo, hi)
		}
		return withCount(label, lineRange), true
	case "memories_search":
		label := joinHeaderParts("searched memories", MemorySearchQueryLabel(evt.Input), MemorySearchScopeLabel(evt.Input))
		return withCount(label, countSuffix("matches", "match", "matches")), true
	default:
		return "", false
	}
}

func memoryDisplayPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "your memory store"
	}
	return path
}

func mapFromAny(value any) map[string]any {
	switch data := value.(type) {
	case map[string]any:
		return data
	case nil:
		return map[string]any{}
	default:
		encoded, err := json.Marshal(data)
		if err != nil {
			return map[string]any{}
		}
		var out map[string]any
		if json.Unmarshal(encoded, &out) != nil {
			return map[string]any{}
		}
		return out
	}
}

func sliceFromAny(value any) []any {
	switch items := value.(type) {
	case []any:
		return items
	case nil:
		return nil
	default:
		encoded, err := json.Marshal(items)
		if err != nil {
			return nil
		}
		var out []any
		if json.Unmarshal(encoded, &out) != nil {
			return nil
		}
		return out
	}
}

func stringSliceFromAny(value any) []string {
	items := sliceFromAny(value)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text := strings.TrimSpace(stringFromAny(item)); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func formatGenericToolStep(evt StepEvent, tool string, maxBytes int) (string, bool) {
	sb := strings.Builder{}
	if len(evt.Output) > 0 {
		if diffSection := turnDiffSection(evt.Output); diffSection != "" {
			sb.WriteString(diffSection)
			sb.WriteString("\n\n")
		}
		if diagSection := lspDiagnosticsSection(evt.Output); diagSection != "" {
			sb.WriteString(diagSection)
			sb.WriteString("\n\n")
		}
		if preview := trimBlankEdgeLines(stringFromAny(evt.Output["stdout_preview"])); preview != "" {
			sb.WriteString("stdout preview:\n\n```text\n")
			sb.WriteString(preview)
			if !strings.HasSuffix(preview, "\n") {
				sb.WriteString("\n")
			}
			sb.WriteString("```\n\n")
		}
		if body := trimBlankEdgeLines(stringFromAny(evt.Output["preview_text"])); body != "" {
			sb.WriteString("result preview:\n\n```text\n")
			sb.WriteString(body)
			if !strings.HasSuffix(body, "\n") {
				sb.WriteString("\n")
			}
			sb.WriteString("```\n\n")
		}
		if note := omittedBytesNote(evt.Output); note != "" {
			sb.WriteString(note)
			sb.WriteString("\n\n")
		}
		renderOutput := compactExplainableOutput(outputWithout(evt.Output, "lsp_diagnostics"))
		if len(renderOutput) > 0 {
			if b, err := json.MarshalIndent(renderOutput, "", "  "); err == nil {
				sb.WriteString("output:\n\n```json\n")
				sb.WriteString(string(b))
				sb.WriteString("\n```")
			}
		}
	}
	return clampBody(sb.String(), maxBytes)
}

// formatRetrieveOutputStep unwraps the recovered result from the generic tool
// transport envelope. The recovered value can itself be Markdown (for example
// the heading and matched line groups returned by a query), so callers must
// receive it verbatim rather than an `output: {"output": ...}` JSON block.
func formatRetrieveOutputStep(evt StepEvent, maxBytes int) (string, bool) {
	body := trimBlankEdgeLines(stringFromAny(evt.Output["output"]))
	return clampBody(body, maxBytes)
}

// formatLSPStep wraps the text the lsp tool returned — the same text the
// model received — in a plain code block. The structured Display fields ride
// on the step for the title and the summary, not the body.
func formatLSPStep(evt StepEvent, maxBytes int) (string, bool) {
	body := trimBlankEdgeLines(stringFromAny(evt.Output["output"]))
	if body == "" {
		return "", false
	}
	return clampBody("```text\n"+body+"\n```", maxBytes)
}

// lspStepSummary is the completed lsp summary line: the operation that ran
// and how many results it found. The operation is read from the captured
// output (already normalized) and falls back to the call's argument, so a
// step replayed from input alone still names what was looked up.
func lspStepSummary(evt StepEvent) string {
	operation := strings.TrimSpace(stringFromAny(evt.Output["operation"]))
	if operation == "" {
		operation = strings.ToLower(strings.TrimSpace(stringFromAny(evt.Input["operation"])))
	}
	if operation == "" {
		return ""
	}
	if n, ok := firstInt(evt.Output, "result_count"); ok {
		return "looked up " + operation + " " + formatCountLabel(n, "result", "results")
	}
	return "looked up " + operation
}

type webSearchDisplayResult struct {
	Title     string
	URL       string
	Snippet   string
	Published string
}

type webSearchDisplay struct {
	Status    int
	Truncated bool
	Error     string
	Results   []webSearchDisplayResult
}

func formatWebFetchStep(evt StepEvent, maxBytes int) (string, bool) {
	raw, err := json.Marshal(evt.Output)
	if err != nil {
		return "Web fetch completed, but its content could not be displayed.", false
	}
	body, recognized := FormatWebFetchResult(string(raw))
	if !recognized {
		body = "Web fetch completed, but its content could not be displayed."
	}
	return clampBody(body, maxBytes)
}

// FormatWebFetchResult extracts the human-facing Markdown body from the nested
// web_fetch transport envelope. The tool returns a JSON string, which the step
// event wraps once more under `output`; transport metadata must not reach the
// completion card.
func FormatWebFetchResult(content string) (string, bool) {
	raw := strings.TrimSpace(content)
	if fenced := firstFencedBody(raw); fenced != "" {
		raw = fenced
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return "", false
	}
	return webFetchBodyFromValue(value, 0)
}

const maxWebFetchEnvelopeDepth = 5

func webFetchBodyFromValue(value any, depth int) (string, bool) {
	if depth >= maxWebFetchEnvelopeDepth {
		return "", false
	}
	switch typed := value.(type) {
	case string:
		var nested any
		if json.Unmarshal([]byte(strings.TrimSpace(typed)), &nested) != nil {
			return "", false
		}
		return webFetchBodyFromValue(nested, depth+1)
	case map[string]any:
		// Step events wrap a tool's textual return value in `output`.
		if output, ok := typed["output"]; ok {
			return webFetchBodyFromValue(output, depth+1)
		}
		// The web_fetch tool's body is already Markdown (or plain text for a
		// non-HTML response). Return it verbatim; the renderer owns Markdown.
		if body, ok := typed["body"]; ok {
			text, valid := body.(string)
			return text, valid
		}
	}
	return "", false
}

func formatWebSearchStep(evt StepEvent, maxBytes int) (string, bool) {
	raw, err := json.Marshal(evt.Output)
	if err != nil {
		return "Web search completed, but its results could not be displayed.", false
	}
	body, recognized := FormatWebSearchResult(string(raw))
	if !recognized || strings.TrimSpace(body) == "" {
		body = "Web search completed, but its results could not be displayed."
	}
	return clampBody(body, maxBytes)
}

// FormatWebSearchResult converts the nested web_search transport and provider
// payloads into a compact result list. It intentionally never returns the raw
// JSON payload: provider metadata is useful to the model, but not to a person
// reading the TUI transcript.
func FormatWebSearchResult(content string) (string, bool) {
	raw := strings.TrimSpace(content)
	// Read before the fence below: the model's notes between the lines may
	// hold a code block, and taking that block for the answer would lose
	// every link.
	if results := webSearchLinksLines(raw); len(results) > 0 {
		return renderWebSearchDisplay(webSearchDisplay{Results: results}), true
	}
	if fenced := firstFencedBody(raw); fenced != "" {
		raw = fenced
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return "", false
	}
	display, recognized := webSearchDisplayFromValue(value, 0)
	if !recognized {
		return "", false
	}
	return renderWebSearchDisplay(display), true
}

// webSearchLinksPrefix opens each line of results in a Claude Code WebSearch
// answer, the text a session migrated from Claude Code keeps: a
// "Web search results for query: …" line, then "Links: " lines each carrying
// a JSON array of {title, url}, with the model's own notes between them.
const webSearchLinksPrefix = "Links: "

// webSearchLinksLines reads the results of a Claude Code WebSearch answer
// from its "Links: " lines, so a migrated session's card lists them the way a
// native search does instead of printing the arrays. Each array is read one
// link at a time: a row cut short when it was stored still holds every link
// before the cut. A text with no such line holds none.
func webSearchLinksLines(text string) []webSearchDisplayResult {
	var items []any
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), webSearchLinksPrefix)
		if !ok {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(strings.TrimSpace(rest)))
		if open, err := decoder.Token(); err != nil || open != json.Delim('[') {
			continue
		}
		for decoder.More() {
			var link any
			if decoder.Decode(&link) != nil {
				break
			}
			items = append(items, link)
		}
	}
	return webSearchResultsFromItems(items)
}

const maxWebSearchEnvelopeDepth = 5

// webSearchItemKeys are the provider keys whose array holds the results, and
// webSearchNestedItemKeys are the keys that wrap another object one level in
// (Brave keeps its results under `web`). Both the display path and the payload
// governor read the result list through them, so the two never disagree about
// where the results are.
var webSearchItemKeys = []string{"results", "references", "search_results", "items", "value"}

var webSearchNestedItemKeys = []string{"web", "webPages", "data", "result", "search_result"}

func isWebSearchItemKey(key string) bool {
	for _, candidate := range webSearchItemKeys {
		if key == candidate {
			return true
		}
	}
	return false
}

func webSearchDisplayFromValue(value any, depth int) (webSearchDisplay, bool) {
	if depth >= maxWebSearchEnvelopeDepth {
		return webSearchDisplay{}, false
	}
	switch typed := value.(type) {
	case string:
		var nested any
		if json.Unmarshal([]byte(strings.TrimSpace(typed)), &nested) != nil {
			// A body that does not parse still holds every result object that
			// was complete before its cut. Sessions recorded by builds that
			// trimmed the provider response at a byte budget are replayed from
			// history, and the model did read those results, so show them
			// instead of reporting that the provider found nothing.
			results := webSearchResultsFromItems(truncatedWebSearchItems(typed))
			if len(results) == 0 {
				return webSearchDisplay{}, false
			}
			return webSearchDisplay{Results: results, Truncated: true}, true
		}
		return webSearchDisplayFromValue(nested, depth+1)
	case []any:
		return webSearchDisplay{Results: webSearchResultsFromItems(typed)}, true
	case map[string]any:
		// Step events wrap a tool's textual return value in `output`.
		if output, ok := typed["output"]; ok {
			display, nestedOK := webSearchDisplayFromValue(output, depth+1)
			if !nestedOK {
				return webSearchDisplay{}, false
			}
			return display, true
		}

		// The local web_search tool wraps the provider response in `body` and
		// keeps transport-only fields alongside it.
		if body, ok := typed["body"]; ok {
			display, parsed := webSearchDisplayFromValue(body, depth+1)
			display.Status = intFromAny(typed["status"])
			if truncated, _ := typed["truncated"].(bool); truncated {
				display.Truncated = true
			}
			if display.Error == "" {
				display.Error = webSearchErrorFromMap(typed)
			}
			if !parsed && display.Error == "" && display.Status < 400 {
				// A body we could not read and a provider that reported no
				// results are two different facts; only the latter may be called
				// "No search results found."
				return webSearchDisplay{}, false
			}
			return display, true
		}

		items, found := webSearchResultItems(typed, depth)
		if found {
			return webSearchDisplay{
				Error:   webSearchErrorFromMap(typed),
				Results: webSearchResultsFromItems(items),
			}, true
		}
		if message := webSearchErrorFromMap(typed); message != "" {
			return webSearchDisplay{Error: message}, true
		}
	}
	return webSearchDisplay{}, false
}

func webSearchResultItems(payload map[string]any, depth int) ([]any, bool) {
	for _, key := range webSearchItemKeys {
		value, ok := payload[key]
		if !ok {
			continue
		}
		items, ok := value.([]any)
		if ok {
			return items, true
		}
		return nil, true
	}
	if depth+1 >= maxWebSearchEnvelopeDepth {
		return nil, false
	}
	for _, key := range webSearchNestedItemKeys {
		nested, ok := payload[key].(map[string]any)
		if !ok {
			continue
		}
		if items, found := webSearchResultItems(nested, depth+1); found {
			return items, true
		}
	}
	return nil, false
}

// truncatedWebSearchItems rescues the result objects that survive inside a
// provider response that does not parse as one document: a body cut off
// mid-token, which is what sessions recorded by older builds hold. The cut
// damages only the last, unfinished token, so each complete element of the
// result array can still be decoded on its own — the scan walks the tokens to
// find that array, decodes its elements one at a time, and keeps whatever
// decoded before the cut. Elements are returned as decoded values for
// webSearchResultsFromItems.
func truncatedWebSearchItems(body string) []any {
	type frame struct {
		object    bool
		expectKey bool // an object's next token names the key of the value slot
		key       string
	}
	var (
		stack   []frame
		items   []any
		decoder = json.NewDecoder(strings.NewReader(body))
	)
	for {
		token, err := decoder.Token()
		if err != nil {
			return items
		}
		top := len(stack) - 1
		switch typed := token.(type) {
		case json.Delim:
			switch typed {
			case '{', '[':
				// A container occupies the value slot of the object that holds
				// it, so the parent's next token is a key again.
				if top >= 0 && stack[top].object {
					stack[top].expectKey = true
				}
				stack = append(stack, frame{object: typed == '{', expectKey: typed == '{'})
				if typed != '[' || top < 0 || !stack[top].object || !isWebSearchItemKey(stack[top].key) || len(stack) > maxWebSearchEnvelopeDepth {
					continue
				}
				for decoder.More() {
					var item any
					if err := decoder.Decode(&item); err != nil {
						return items
					}
					items = append(items, item)
				}
			case '}', ']':
				if top >= 0 {
					stack = stack[:top]
				}
			}
		case string:
			// A string is a key exactly when it fills an object's key slot;
			// every other token fills a value slot.
			if top < 0 || !stack[top].object {
				continue
			}
			if stack[top].expectKey {
				stack[top].key = typed
				stack[top].expectKey = false
				continue
			}
			stack[top].expectKey = true
		default:
			// Scalars other than strings can only fill a value slot.
			if top >= 0 && stack[top].object {
				stack[top].expectKey = true
			}
		}
	}
}

func webSearchResultsFromItems(items []any) []webSearchDisplayResult {
	results := make([]webSearchDisplayResult, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		result := webSearchDisplayResult{
			Title:     webSearchText(firstString(item, "title", "name"), 180),
			URL:       webSearchText(firstString(item, "url", "link"), 500),
			Snippet:   webSearchText(firstString(item, "content", "description", "snippet", "summary"), 360),
			Published: webSearchText(firstString(item, "published_date", "page_age", "date", "age"), 100),
		}
		if result.Title == "" && result.URL == "" && result.Snippet == "" {
			continue
		}
		key := result.URL
		if key == "" {
			key = result.Title + "\x00" + result.Snippet
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		results = append(results, result)
	}
	return results
}

func renderWebSearchDisplay(display webSearchDisplay) string {
	if display.Status >= 400 {
		message := fmt.Sprintf("Web search failed (HTTP %d).", display.Status)
		if display.Error != "" {
			message += " " + display.Error
		}
		return message
	}
	if len(display.Results) == 0 {
		if display.Error != "" {
			return "Web search could not be completed: " + display.Error
		}
		return "No search results found."
	}

	var sb strings.Builder
	sb.WriteString("**")
	sb.WriteString(formatCountLabel(len(display.Results), "search result", "search results"))
	sb.WriteString("**")
	for i, result := range display.Results {
		title := result.Title
		if title == "" {
			title = result.URL
		}
		if title == "" {
			title = fmt.Sprintf("Result %d", i+1)
		}
		sb.WriteString(fmt.Sprintf("\n\n%d. ", i+1))
		if result.URL != "" {
			sb.WriteString("[")
			sb.WriteString(webSearchMarkdownText(title))
			sb.WriteString("](")
			sb.WriteString(webSearchMarkdownURL(result.URL))
			sb.WriteString(")")
		} else {
			sb.WriteString("**")
			sb.WriteString(webSearchMarkdownText(title))
			sb.WriteString("**")
		}
		if result.Published != "" {
			sb.WriteString("\n   _Published: ")
			sb.WriteString(webSearchMarkdownText(result.Published))
			sb.WriteString("_")
		}
		if result.Snippet != "" {
			sb.WriteString("\n   ")
			sb.WriteString(webSearchMarkdownText(result.Snippet))
		}
	}
	if display.Truncated {
		sb.WriteString("\n\nSome provider response data was omitted because it was too large.")
	}
	return sb.String()
}

func webSearchMarkdownText(value string) string {
	replacer := strings.NewReplacer(
		"\\", "\\\\",
		"`", "\\`",
		"*", "\\*",
		"_", "\\_",
		"[", "\\[",
		"]", "\\]",
	)
	return replacer.Replace(value)
}

func webSearchMarkdownURL(value string) string {
	return strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)", " ", "%20").Replace(value)
}

func webSearchErrorFromMap(payload map[string]any) string {
	for _, key := range []string{"error", "message", "detail", "msg"} {
		value, ok := payload[key]
		if !ok {
			continue
		}
		if message, ok := value.(string); ok {
			if message = webSearchText(message, 300); message != "" {
				return message
			}
		}
		if nested, ok := value.(map[string]any); ok {
			if message := webSearchErrorFromMap(nested); message != "" {
				return message
			}
		}
	}
	return ""
}

func webSearchText(value string, maxRunes int) string {
	value = html.UnescapeString(stripWebSearchHTML(value))
	clean := make([]rune, 0, len(value))
	for _, r := range value {
		if unicode.IsControl(r) {
			clean = append(clean, ' ')
			continue
		}
		clean = append(clean, r)
	}
	value = strings.Join(strings.Fields(string(clean)), " ")
	runes := []rune(value)
	if maxRunes > 0 && len(runes) > maxRunes {
		value = string(runes[:maxRunes-1]) + "…"
	}
	return value
}

func stripWebSearchHTML(value string) string {
	var out strings.Builder
	inTag := false
	for _, r := range value {
		switch r {
		case '<':
			inTag = true
		case '>':
			if inTag {
				inTag = false
				continue
			}
			out.WriteRune(r)
		default:
			if !inTag {
				out.WriteRune(r)
			}
		}
	}
	return out.String()
}

func formatIntermediateToolStep(evt StepEvent, maxBytes int) (string, bool) {
	action := strings.ToLower(strings.TrimSpace(firstString(evt.Input, "action")))
	if action == "" {
		action = strings.ToLower(strings.TrimSpace(stringFromAny(evt.Output["action"])))
	}
	switch action {
	case "", "append":
		// The notes are Markdown authored by the model. Return them verbatim so
		// the TUI viewport renders them as Markdown instead of a labeled blob.
		// Prefer the input payload; fall back to the echoed output content.
		// intermediate_tool notes are the model's own saved findings, read back
		// before finishing - never byte-clamp them, show the full body.
		// firstString would TrimSpace the value itself, dropping the first
		// line's indent again; read the raw payload and let trimBlankEdgeLines
		// do the only boundary trim.
		if txt := trimBlankEdgeLines(stringFromAny(evt.Input["content"])); txt != "" {
			return txt, false
		}
		if txt := trimBlankEdgeLines(stringFromAny(evt.Output["content"])); txt != "" {
			return txt, false
		}
		return "", false
	case "read":
		content := trimBlankEdgeLines(stringFromAny(evt.Output["content"]))
		if content == "" {
			return "No saved notes available.", false
		}
		return clampBody(content, maxBytes)
	case "clear":
		return clampBody("Cleared intermediate notes.", maxBytes)
	default:
		return formatGenericToolStep(evt, "intermediate_tool", maxBytes)
	}
}

// exitPlanModeArtifact is the artifact ledger entry a plan-only exit reports
// back (a subset of the row the session store returned).
type exitPlanModeArtifact struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Preview string `json:"preview"`
	Size    int64  `json:"size"`
}

// exitPlanModeEnvelope is the parsed result envelope of a completed
// exit_plan_mode.
type exitPlanModeEnvelope struct {
	Message  string `json:"message"`
	Mode     string `json:"mode"`
	PlanFile string `json:"plan_file"`
	PlanOnly bool   `json:"plan_only"`
	// HandOffModel names the row the plan's implementation was handed to;
	// nil for every other exit.
	HandOffModel *struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
	} `json:"hand_off_model"`
	Artifact *exitPlanModeArtifact `json:"artifact"`
}

// exitPlanModeResult parses the tool's JSON envelope (wrapped under the
// "output" key as a string). ok is false when the output is absent or not
// the expected shape; a malformed payload can never report PlanOnly.
func exitPlanModeResult(evt StepEvent) (exitPlanModeEnvelope, bool) {
	var parsed exitPlanModeEnvelope
	raw := strings.TrimSpace(stringFromAny(evt.Output["output"]))
	if raw == "" {
		return parsed, false
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return parsed, false
	}
	return parsed, true
}

// formatExitPlanModeStep renders the human-facing result of exit_plan_mode.
// The tool returns a JSON envelope (wrapped under the "output" key as a string)
// carrying a human-readable "message" plus the restored "mode" and "plan_file".
// Extract just the message so the TUI shows a clean confirmation line instead
// of an escaped JSON blob with an "output:" label.
func formatExitPlanModeStep(evt StepEvent, maxBytes int) (string, bool) {
	parsed, ok := exitPlanModeResult(evt)
	if !ok {
		if strings.TrimSpace(stringFromAny(evt.Output["output"])) == "" {
			return "", false
		}
		// Unexpected payload shape - fall back to the generic renderer rather
		// than hiding the result entirely.
		return formatGenericToolStep(evt, "exit_plan_mode", maxBytes)
	}
	if parsed.PlanOnly {
		// The message asked the model not to act; the card states the fact
		// the user cares about instead.
		return clampBody("Kept the plan as the deliverable: "+parsed.PlanFile, maxBytes)
	}
	if parsed.HandOffModel != nil && strings.TrimSpace(parsed.HandOffModel.Model) != "" {
		// The card states where the plan went; how the tech lead runs the
		// executor is the model-facing contract's business, not the card's.
		return clampBody("Handed off to "+llm.FormatProviderModelDisplay(parsed.HandOffModel.Provider, parsed.HandOffModel.Model), maxBytes)
	}
	body := strings.TrimSpace(parsed.Message)
	if body == "" {
		return "", false
	}
	return clampBody(body, maxBytes)
}

func formatUserInteractionStep(evt StepEvent, maxBytes int) (string, bool) {
	payload, err := json.Marshal(evt.Output)
	if err == nil {
		if body, ok := FormatUserInteractionResult(string(payload), evt.Input); ok {
			return clampBody(body, maxBytes)
		}
	}
	// Preserve unexpected and historical payloads for diagnostics instead of
	// silently turning a completed interaction into an empty card.
	return formatGenericToolStep(evt, "user_interaction", maxBytes)
}

// FormatUserInteractionResult converts a user_interaction result into a compact
// question-and-answer list. Content may be the direct result JSON, a textual
// "output" envelope, or a generic notification body containing fenced JSON.
// The bool is false when the content is not a recognized interaction result.
func FormatUserInteractionResult(content string, input map[string]any) (string, bool) {
	answers, ok := parseUserInteractionAnswers(content, 0)
	if !ok {
		return "", false
	}

	ordered := userInteractionQuestions(input)
	normalizedAnswers := make(map[string]userInteractionAnswer, len(answers))
	answerHeaders := make(map[string]string, len(answers))
	for header, answer := range answers {
		header = strings.TrimSpace(header)
		if header == "" {
			continue
		}
		key := strings.ToLower(header)
		if _, exists := normalizedAnswers[key]; exists {
			continue
		}
		normalizedAnswers[key] = answer
		answerHeaders[key] = header
	}

	seen := make(map[string]struct{}, len(ordered))
	entries := make([]userInteractionDisplayEntry, 0, len(ordered)+len(normalizedAnswers))
	for _, q := range ordered {
		key := strings.ToLower(q.Header)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		entries = append(entries, userInteractionDisplayEntry{
			Header:   q.Header,
			Question: q.Question,
			Answer:   normalizedAnswers[key],
		})
	}

	extraKeys := make([]string, 0, len(normalizedAnswers))
	for key := range normalizedAnswers {
		if _, exists := seen[key]; !exists {
			extraKeys = append(extraKeys, key)
		}
	}
	sort.Slice(extraKeys, func(i, j int) bool {
		return strings.ToLower(answerHeaders[extraKeys[i]]) < strings.ToLower(answerHeaders[extraKeys[j]])
	})
	for _, key := range extraKeys {
		entries = append(entries, userInteractionDisplayEntry{
			Header: answerHeaders[key],
			Answer: normalizedAnswers[key],
		})
	}
	if len(entries) == 0 {
		return "", false
	}

	var sb strings.Builder
	for i, entry := range entries {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(entry.Label())
		answerCount := 0
		for _, selection := range entry.Answer.Selections {
			if text := strings.TrimSpace(selection); text != "" {
				appendUserInteractionAnswer(&sb, text)
				answerCount++
			}
		}
		if text := strings.TrimSpace(entry.Answer.Other); text != "" {
			appendUserInteractionAnswer(&sb, text)
			answerCount++
		}
		if answerCount == 0 {
			appendUserInteractionAnswer(&sb, "(no answer)")
		}
	}
	return sb.String(), true
}

type userInteractionAnswer struct {
	Selections []string `json:"selections"`
	Other      string   `json:"other"`
}

type userInteractionDisplayEntry struct {
	// Header keys the answer: the result map is keyed by the question's own
	// header, so the lookup can never go by anything else.
	Header string
	// Question is what the card prints. The header is a tab label of at most
	// twelve characters ("修法"), which says nothing to whoever reads the
	// transcript later; the question is the only line that does. A payload
	// that predates this (or an answer whose question is gone) falls back to
	// the header.
	Question string
	Answer   userInteractionAnswer
}

// Label is the line a surface prints for this question.
func (e userInteractionDisplayEntry) Label() string {
	if question := strings.TrimSpace(e.Question); question != "" {
		return question
	}
	return e.Header
}

func parseUserInteractionAnswers(content string, depth int) (map[string]userInteractionAnswer, bool) {
	if depth >= 5 {
		return nil, false
	}
	payload := strings.TrimSpace(content)
	if payload == "" {
		return nil, false
	}
	if fenced := firstFencedBody(payload); fenced != "" {
		payload = fenced
	}

	var value any
	if err := json.Unmarshal([]byte(payload), &value); err != nil {
		return nil, false
	}
	return userInteractionAnswersFromValue(value, depth)
}

func userInteractionAnswersFromValue(value any, depth int) (map[string]userInteractionAnswer, bool) {
	if depth >= 5 {
		return nil, false
	}
	switch typed := value.(type) {
	case string:
		return parseUserInteractionAnswers(typed, depth+1)
	case map[string]any:
		if rawAnswers, exists := typed["answers"]; exists {
			encoded, err := json.Marshal(rawAnswers)
			if err != nil {
				return nil, false
			}
			answers := map[string]userInteractionAnswer{}
			if string(encoded) != "null" {
				if err := json.Unmarshal(encoded, &answers); err != nil {
					return nil, false
				}
			}
			return answers, true
		}
		if output, exists := typed["output"]; exists {
			return userInteractionAnswersFromValue(output, depth+1)
		}
	}
	return nil, false
}

// userInteractionLabel is a user_interaction call's header: the verb for its
// state, alone. What it asked belongs to the body (FormatUserInteractionResult
// pairs each question with its answer); naming it here let a long question list
// stretch the header into a paragraph.
func userInteractionLabel(verb string, evt StepEvent) string {
	return verb
}

// userInteractionQuestions projects the questions a call asked, in order: the
// header that keys the answer, and the question itself, which is what a reader
// is shown. It reads both shapes a call arrives in — the model's arguments
// (header/question/options) and the form the runtime stores as the action's
// payload (id/prompt/options) — so one projection serves the live card and a
// replay of the same row.
func userInteractionQuestions(input map[string]any) []userInteractionQuestion {
	if len(input) == 0 {
		return nil
	}
	encoded, err := json.Marshal(input["questions"])
	if err != nil {
		return nil
	}
	var questions []userInteractionQuestion
	if err := json.Unmarshal(encoded, &questions); err != nil {
		return nil
	}
	out := make([]userInteractionQuestion, 0, len(questions))
	for _, q := range questions {
		q.ID = strings.TrimSpace(q.ID)
		q.Prompt = strings.TrimSpace(q.Prompt)
		q.Header = firstNonEmpty(q.Header, q.ID)
		q.Question = firstNonEmpty(q.Question, q.Prompt)
		for i := range q.Options {
			q.Options[i].Label = strings.TrimSpace(q.Options[i].Label)
		}
		if q.Header == "" {
			continue
		}
		out = append(out, q)
	}
	return out
}

type userInteractionQuestion struct {
	Header   string                  `json:"header"`
	Question string                  `json:"question"`
	ID       string                  `json:"id"`
	Prompt   string                  `json:"prompt"`
	Options  []userInteractionOption `json:"options"`
}

type userInteractionOption struct {
	Label string `json:"label"`
}

// Text is the question as a reader is shown it: the question itself, or its
// header when the call carried no question.
func (q userInteractionQuestion) Text() string {
	if q.Question != "" {
		return q.Question
	}
	return q.Header
}

// userInteractionDeclinedBody is the body of a question call the person
// declined to answer: one line per question — the question, then the options
// it offered — the way Claude Code's declined ask reads. Empty when the call
// carries no question this build can read (a migrated row), which leaves the
// card on the ordinary empty-body path rather than inventing text.
func userInteractionDeclinedBody(input map[string]any) string {
	questions := userInteractionQuestions(input)
	if len(questions) == 0 {
		return ""
	}
	lines := make([]string, 0, len(questions))
	for _, q := range questions {
		line := "" + q.Text()
		labels := make([]string, 0, len(q.Options))
		for _, opt := range q.Options {
			if opt.Label == "" {
				continue
			}
			labels = append(labels, opt.Label)
		}
		if len(labels) > 0 {
			line += " (" + strings.Join(labels, " / ") + ")"
		}
		lines = append(lines, line)
	}
	body, _ := clampBody(strings.Join(lines, "\n"), DefaultMaxFormattedBody)
	return body
}

func appendUserInteractionAnswer(sb *strings.Builder, answer string) {
	lines := strings.Split(strings.ReplaceAll(answer, "\r", ""), "\n")
	if len(lines) == 0 {
		return
	}
	sb.WriteString("\n  → ")
	sb.WriteString(lines[0])
	for _, line := range lines[1:] {
		sb.WriteString("\n    ")
		sb.WriteString(line)
	}
}

func firstFencedBody(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		body := make([]string, 0, len(lines)-i-1)
		for _, candidate := range lines[i+1:] {
			if strings.HasPrefix(strings.TrimSpace(candidate), "```") {
				return strings.TrimSpace(strings.Join(body, "\n"))
			}
			body = append(body, candidate)
		}
		return strings.TrimSpace(strings.Join(body, "\n"))
	}
	return ""
}

// formatRequestPermissionsStep renders a request_permissions lifecycle event as
// a readable card. The request is always shown (whether or not it needed an
// interactive approval prompt); when the call was auto-approved — exempt from
// prompting by a concrete policy condition — the exemption reason is rendered
// so transcripts explain why no approval surface appeared. Denied requests
// show the denial reason.
func formatRequestPermissionsStep(evt StepEvent, maxBytes int) (string, bool) {
	var sb strings.Builder
	sb.WriteString("**request_permissions**\n\n")

	status := strings.TrimSpace(stringFromAny(evt.Output["approval_status"]))
	reason := strings.TrimSpace(stringFromAny(evt.Output["approval_reason"]))

	if agentReason := strings.TrimSpace(stringFromAny(evt.Input["reason"])); agentReason != "" {
		sb.WriteString("reason: ")
		sb.WriteString(agentReason)
		sb.WriteString("\n\n")
	}

	if lines := requestPermissionEntryLines(evt.Output["permissions"]); lines != "" {
		sb.WriteString("requested:\n\n")
		sb.WriteString(lines)
		sb.WriteString("\n\n")
	}

	scope := strings.TrimSpace(stringFromAny(evt.Output["scope"]))

	switch strings.ToLower(status) {
	case "auto_approved":
		sb.WriteString("✔ auto-approved without an approval prompt")
		if reason != "" {
			sb.WriteString("\n\n")
			sb.WriteString("why: ")
			sb.WriteString(reason)
		}
	case "denied":
		sb.WriteString("✗ denied — no permissions were granted")
		if reason != "" {
			sb.WriteString("\n\n")
			sb.WriteString("why: ")
			sb.WriteString(reason)
		}
	case "approved":
		sb.WriteString("✔ approved")
		if reason != "" {
			sb.WriteString("\n\n")
			sb.WriteString("why: ")
			sb.WriteString(reason)
		}
	default:
		sb.WriteString("awaiting approval")
	}
	if scope != "" && strings.ToLower(status) != "denied" {
		sb.WriteString("\n\nscope: ")
		sb.WriteString(scope)
	}
	return clampBody(strings.TrimRight(sb.String(), "\n"), maxBytes)
}

// requestPermissionEntryLines renders a RequestPermissionProfile (carried in a
// step output map) as a bullet list of filesystem entries. Returns "" when the
// profile is missing or empty.
func requestPermissionEntryLines(raw any) string {
	profile, ok := requestPermissionProfileFromAny(raw)
	if !ok {
		return ""
	}
	var lines []string
	if profile.Network.AllowsNetwork() {
		lines = append(lines, "- network enabled")
	}
	if profile.FileSystem == nil {
		return strings.Join(lines, "\n")
	}
	for _, p := range profile.FileSystem.Read {
		if p = strings.TrimSpace(p); p != "" {
			lines = append(lines, "- read `"+p+"`")
		}
	}
	for _, p := range profile.FileSystem.Write {
		if p = strings.TrimSpace(p); p != "" {
			lines = append(lines, "- write `"+p+"`")
		}
	}
	for _, entry := range profile.FileSystem.Entries {
		path := requestPermissionPathLabel(entry.Path)
		if path == "" {
			continue
		}
		access := strings.TrimSpace(string(entry.Access))
		if access == "" {
			access = "read"
		}
		lines = append(lines, "- "+access+" `"+path+"`")
	}
	return strings.Join(lines, "\n")
}

func requestPermissionPathLabel(path safety.FileSystemPermissionPath) string {
	switch path.Type {
	case safety.FileSystemPermissionPathTypePath:
		return strings.TrimSpace(path.Path)
	case safety.FileSystemPermissionPathTypeGlobPattern:
		if pattern := strings.TrimSpace(path.Pattern); pattern != "" {
			return "glob " + pattern
		}
	case safety.FileSystemPermissionPathTypeSpecial:
		if path.Value == nil {
			return ""
		}
		base := ""
		switch path.Value.Kind {
		case safety.FileSystemSpecialPathRoot:
			base = ":root"
		case safety.FileSystemSpecialPathMinimal:
			base = ":minimal"
		case safety.FileSystemSpecialPathProjectRoots:
			base = ":workspace_roots"
		case safety.FileSystemSpecialPathTmpdir:
			base = ":tmpdir"
		case safety.FileSystemSpecialPathSlashTmp:
			base = "/tmp"
		case safety.FileSystemSpecialPathUnknown:
			base = strings.TrimSpace(path.Value.Path)
		}
		if subpath := strings.TrimSpace(path.Value.Subpath); subpath != "" {
			base = strings.TrimRight(base, "/\\") + "/" + subpath
		}
		return base
	}
	return strings.TrimSpace(path.Path)
}

func requestPermissionProfileFromAny(raw any) (safety.RequestPermissionProfile, bool) {
	if raw == nil {
		return safety.RequestPermissionProfile{}, false
	}
	if profile, ok := raw.(safety.RequestPermissionProfile); ok {
		return profile, true
	}
	if ptr, ok := raw.(*safety.RequestPermissionProfile); ok && ptr != nil {
		return *ptr, true
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return safety.RequestPermissionProfile{}, false
	}
	var profile safety.RequestPermissionProfile
	if err := json.Unmarshal(b, &profile); err != nil {
		return safety.RequestPermissionProfile{}, false
	}
	return profile, true
}

// formatSubagentCallStep renders a subagent_* call's body from its card facts
// only: one line per task — icon, name, type, status phrase, and the elapsed
// time of an ended execution — with a failed or skipped task's reason
// indented on its own line below. No prompt, no subagent answer and no JSON
// ever appears. A call about no tasks (an empty list) renders nothing; every
// surface shows its own "(No output)" placeholder for that.
func formatSubagentCallStep(evt StepEvent, maxBytes int) (string, bool) {
	call, ok := SubagentCallFromStep(evt)
	if !ok || len(call.Tasks) == 0 {
		return "", false
	}
	sb := strings.Builder{}
	for _, task := range call.Tasks {
		var line strings.Builder
		if icon := subagentTaskIcon(task.Status); icon != "" {
			line.WriteString(icon)
			line.WriteString(" ")
		}
		name := strings.TrimSpace(task.Title)
		if name == "" {
			// A query call names its task by the id it was given until the
			// record it reads back supplies the title.
			name = strings.TrimSpace(task.Key)
		}
		line.WriteString(name)
		if t := strings.TrimSpace(task.AgentType); t != "" {
			line.WriteString(" ")
			line.WriteString(t)
		}
		if phrase := subagentTaskStatusPhrase(task); phrase != "" {
			line.WriteString(" ")
			line.WriteString(phrase)
		}
		if elapsed := subagentElapsedLabel(task.StartedAt, task.FinishedAt); elapsed != "" {
			line.WriteString(" ")
			line.WriteString(elapsed)
		}
		sb.WriteString(strings.TrimSpace(line.String()))
		sb.WriteString("\n")
		if task.Error != "" && (task.Status == "failed" || task.Status == "skipped") {
			sb.WriteString("  ")
			sb.WriteString(task.Error)
			sb.WriteString("\n")
		}
	}
	return clampBody(sb.String(), maxBytes)
}

// subagentTaskIcon is the glyph a task's status shows on its line.
func subagentTaskIcon(status string) string {
	switch status {
	case "done":
		return "✓"
	case "failed":
		return "✗"
	case "cancelled":
		return "×"
	case "skipped":
		return "!"
	default:
		return ""
	}
}

// subagentTaskStatusPhrase is the one phrase a task's status becomes on its
// line. A status the call has not said yet has no phrase.
func subagentTaskStatusPhrase(task event.SubagentCallTask) string {
	if task.StopRequested {
		return "stop requested"
	}
	if task.TimedOut {
		return "still running when the wait ended"
	}
	switch task.Status {
	case "waiting":
		return "waiting"
	case "running":
		return "running"
	case "done":
		return "done"
	case "failed":
		return "failed"
	case "cancelled":
		return "cancelled"
	case "skipped":
		return "skipped"
	default:
		return ""
	}
}

// subagentElapsedLabel formats an ended execution's elapsed time the way the
// settled tool cards do (FormatCardDuration); anything without both clocks, or
// a non-positive span, has none.
func subagentElapsedLabel(startedAt, finishedAt int64) string {
	if startedAt <= 0 || finishedAt <= 0 {
		return ""
	}
	return FormatCardDuration(time.Duration(finishedAt-startedAt) * time.Second)
}

// ToolStepHoldsNoCard reports whether a tool step's transcript card is
// withheld. One call holds none: the exit-plan gate's wait, which lives
// entirely in its approval prompt, so no surface paints a card while the call
// runs, awaits the decision, or was abandoned to that wait — waiting,
// abandoned and canceled hold no card. Of the gate's settled answers only the
// ones with something to say draw: a denial in the user's own words
// (denyFeedback), a failure, the exit itself. A wordless denial is the answer
// a surface already stated in its own line, so it holds no card either.
//
// A present_files call is not withheld: its card is drawn on every surface as
// its head alone (ToolStepHeadOnly).
func ToolStepHoldsNoCard(toolName, status, denyFeedback string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "exit_plan_mode":
		switch strings.TrimSpace(status) {
		case "running", "awaiting approval", "canceled":
			return true
		case "denied":
			// A refusal is worth a card only when it carries the user's own
			// words. Every surface that refuses a gate in its own overlay has
			// already printed the line saying so ("✗ You did not approve …"),
			// and a refusal answered through the API or the web composable
			// carries no words at all: with the plan already in the transcript
			// and the refusal stated, a wordless card only repeats it.
			return strings.TrimSpace(denyFeedback) == ""
		default:
			return false
		}
	default:
		return false
	}
}

// StoppedCallDisplayBody is what a call the user stopped says as its card body.
// The executor's own error for an interrupted call is Go plumbing
// ("tool shell: context canceled"); the reader needs to know the call ended
// early because the run was stopped, which is what this says.
const StoppedCallDisplayBody = "You stopped this call before it finished."

func stepStatusLabel(evt StepEvent) string {
	// A stop outranks the executor's error: a cancelled call reports its error
	// too (the audit keeps it), but it did not fail.
	if evt.Canceled {
		return "canceled"
	}
	if strings.TrimSpace(evt.Error) != "" {
		return "failed"
	}
	switch strings.TrimSpace(evt.Kind) {
	// A chunk of output only exists while the call producing it is still
	// executing, so a delta reports the same status as the call's start. Naming
	// the kind instead left every surface that reads this status to decide for
	// itself what a streaming call is doing, and the ones that did not decide
	// painted a finished card over output that was still arriving.
	case StepKindToolStarted, StepKindToolParallelStarted, StepKindToolOutputDelta:
		return "running"
	case StepKindToolCompleted, StepKindToolParallelCompleted:
		if evt.Denied {
			return "denied"
		}
		if stepRequiresApproval(evt) {
			return "awaiting approval"
		}
		// request_permissions reports a policy denial as a normal (non-error)
		// completion carrying approval_status=denied, so the generic
		// error/kind inspection above cannot see it. Surface it as "denied"
		// so headers and colors match the rendered card body.
		if requestPermissionsApprovalStatus(evt) == "denied" {
			return "denied"
		}
		return "completed"
	default:
		if strings.TrimSpace(evt.Kind) != "" {
			return strings.TrimSpace(evt.Kind)
		}
		return "completed"
	}
}

// requestPermissionsApprovalStatus returns the lowercase approval_status
// recorded by the request_permissions tool, or "" for any other tool or when
// the step carries no approval decision.
func requestPermissionsApprovalStatus(evt StepEvent) string {
	if !strings.EqualFold(strings.TrimSpace(evt.ToolName), "request_permissions") {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(stringFromAny(evt.Output["approval_status"])))
}

func stepRequiresApproval(evt StepEvent) bool {
	if strings.TrimSpace(evt.ActionID) != "" || strings.TrimSpace(evt.ActionKind) != "" {
		return true
	}
	return boolFromAny(evt.Output["requires_action"])
}

func toolPurpose(evt StepEvent) string {
	if desc := strings.TrimSpace(evt.ToolDescription); desc != "" {
		return desc
	}
	tool := strings.TrimSpace(evt.ToolName)
	switch tool {
	case "read_file":
		return "Read file content before reasoning or editing."
	case "write_file":
		return "Write complete file content."
	case "edit_file":
		return "Apply an exact text replacement to a file."

	case "shell":
		return "Run a shell command requested by the agent."
	case "web_fetch", "web_search":
		return "Retrieve external information for the current task."
	case "retrieve_output":
		return "Recover previously compressed tool output."
	case "intermediate_tool":
		return "Record or review session-scoped intermediate notes during investigation and final synthesis."
	case "memories_add_ad_hoc_note":
		return "Save a user-requested durable memory note."
	case "memories_list", "memories_read", "memories_search":
		return "Inspect durable memory notes."
	case "session_todo", "enter_plan_mode", "exit_plan_mode":
		return "Inspect or update session planning context."
	case "user_interaction":
		return "Ask the human for a structured decision."

	}
	if strings.HasPrefix(tool, "mcp__") {
		return "Call an MCP server tool with the shown arguments."
	}
	return "Execute this tool with the shown input."
}

func toolInvocationLabel(evt StepEvent) string {
	if cmd := strings.TrimSpace(stringFromAny(evt.Output["command"])); cmd != "" {
		return cmd
	}
	tool := strings.TrimSpace(evt.ToolName)
	// MCP tools use a semantic input summary rather than raw JSON so transcripts
	// remain compact and readable across arbitrary server schemas.
	if display, ok := McpToolDisplayName(tool); ok {
		if args := MCPToolInputSummary(evt.Input); args != "" {
			return display + " " + args
		}
		return display
	}
	if label, ok := toolInvocationNamedLabel(evt); ok {
		return label
	}
	// Generic fallback: full input JSON.
	if len(evt.Input) > 0 {
		if b, err := json.Marshal(evt.Input); err == nil {
			return tool + " " + string(b)
		}
	}
	return tool
}

// toolInvocationNamedLabel returns the shared compact label for named
// tools. ok is false when the tool is not a named case, leaving
// MCP-display and generic fallback to the caller.
func toolInvocationNamedLabel(evt StepEvent) (string, bool) {
	tool := strings.TrimSpace(evt.ToolName)
	switch tool {
	case "shell":
		return strings.TrimSpace(stringFromAny(evt.Input["command"])), true
	case "read_file":
		return "read " + readFilePathHint(evt), true
	case "write_file":
		return "write " + firstString(evt.Input, "file_path", "path"), true
	case "edit_file":
		return "edit " + firstString(evt.Input, "file_path", "path"), true
	case "request_permissions":
		return "request permissions", true
	case "user_interaction":
		return userInteractionLabel("ask user", evt), true

	case "web_fetch":
		return "fetch " + firstString(evt.Input, "url", "uri"), true
	case "web_search":
		return "search " + quoteCompact(firstString(evt.Input, "query", "q")), true
	case "retrieve_output":
		return retrieveOutputInvocationLabel(evt.Input), true

	case "memories_add_ad_hoc_note":
		filename := firstString(evt.Input, "filename")
		if filename == "" {
			return "save memory note", true
		}
		return "save memory note " + filename, true
	case "memories_list":
		return joinHeaderParts("list memories", firstString(evt.Input, "path")), true
	case "memories_read":
		return joinHeaderParts("read memory", firstString(evt.Input, "path")), true
	case "memories_search":
		return joinHeaderParts("search memories", MemorySearchQueryLabel(evt.Input), MemorySearchScopeLabel(evt.Input)), true
	case "intermediate_tool":
		action := firstString(evt.Input, "action")
		if strings.TrimSpace(action) == "" {
			action = firstString(evt.Output, "action")
		}
		action = strings.ToLower(strings.TrimSpace(action))
		if action == "" {
			action = "append"
		}
		switch action {
		case "append":
			return "record intermediate note", true
		case "read":
			return "review intermediate notes", true
		case "clear":
			return "clear intermediate notes", true
		default:
			return "intermediate_tool " + action, true
		}
	case "subagent_run":
		return "run " + subagentCallName(evt), true
	case "subagent_fanout":
		return subagentFanoutLabel(evt), true
	case "subagent_send":
		return "send " + subagentCallName(evt), true
	case "subagent_continue":
		return "continue " + subagentCallName(evt), true
	case "subagent_status":
		return "check " + subagentCallName(evt), true
	case "subagent_wait":
		return "wait for " + subagentCallName(evt), true
	case "subagent_close":
		return "stop " + subagentCallName(evt), true
	case "subagent_list":
		return "list tasks", true
	case "skill_publish":
		// The stored summary names the skill, not the tool: "ran
		// skill_publish {...}" reads as an identifier dump in a list of what a
		// turn did.
		return joinHeaderParts("publish skill", firstString(evt.Input, "name")), true
	case "session_todo", "enter_plan_mode", "exit_plan_mode":
		return tool + " " + compactFields(evt.Input, "action", "id", "path", "reason"), true
	}
	return "", false
}

// retrieveOutputInvocationLabel summarizes the recovery target without ever
// serializing the tool's argument object into the transcript.
func retrieveOutputInvocationLabel(input map[string]any) string {
	id := intFromAny(input["id"])
	label := "retrieve saved output"
	if id > 0 {
		label += " #" + strconv.Itoa(id)
	}
	if query := firstString(input, "query"); query != "" {
		return label + " matching " + quoteCompact(query)
	}
	if lines := firstString(input, "lines"); lines != "" {
		return label + " lines " + truncateSummary(lines)
	}
	return label
}

// subagentCallName is what a call's single task goes by in its invocation
// label: the task's title, or the task id it was given before any record
// supplied one. It is never truncated — a title is bounded by
// SubagentTaskTitleMaxBytes already.
func subagentCallName(evt StepEvent) string {
	call, ok := SubagentCallFromStep(evt)
	if !ok || len(call.Tasks) == 0 {
		return ""
	}
	if name := strings.TrimSpace(call.Tasks[0].Title); name != "" {
		return name
	}
	return strings.TrimSpace(call.Tasks[0].Key)
}

// subagentFanoutLabel names a fanout by its size and, when every task runs
// as the same known type, that type.
func subagentFanoutLabel(evt StepEvent) string {
	call, ok := SubagentCallFromStep(evt)
	if !ok {
		return "run 0 tasks"
	}
	n := len(call.Tasks)
	noun := "tasks"
	if n == 1 {
		noun = "task"
	}
	label := fmt.Sprintf("run %d %s", n, noun)
	first := ""
	same := n > 0
	for i, task := range call.Tasks {
		t := strings.TrimSpace(task.AgentType)
		if t == "" {
			same = false
			break
		}
		if i == 0 {
			first = t
		} else if t != first {
			same = false
			break
		}
	}
	if same {
		label = fmt.Sprintf("run %d %s %s", n, first, noun)
	}
	return label
}

// tasksFromInput extracts SubagentTask items from the "tasks" key of a tool input map.
func tasksFromInput(input map[string]any) []SubagentTask {
	if input == nil {
		return nil
	}
	raw, ok := input["tasks"]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]SubagentTask, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		t := SubagentTask{
			Title:        strings.TrimSpace(stringFromAny(m["title"])),
			Prompt:       strings.TrimSpace(stringFromAny(m["prompt"])),
			SubagentType: strings.TrimSpace(stringFromAny(m["subagent_type"])),
		}
		out = append(out, t)
	}
	return out
}

// SubagentTask mirrors run.SubagentTask for display decoding.
type SubagentTask struct {
	Title        string `json:"title,omitempty"`
	Prompt       string `json:"prompt"`
	SubagentType string `json:"subagent_type,omitempty"`
}

// SubagentTaskTitleMaxBytes bounds a stored task title. A surface truncates
// again to whatever its own row is worth; this only keeps a model that answers
// the title field with a paragraph from putting one into the record.
const SubagentTaskTitleMaxBytes = 160

// SubagentTaskTitle is the one name a dispatched task goes by everywhere it is
// shown — its card, its roster row, its tab: the title the dispatching
// agent gave it, or the first line of its prompt when it gave none, kept
// to SubagentTaskTitleMaxBytes. Every surface derives the name here, so no two
// places can call one task by two names.
func SubagentTaskTitle(title, prompt string) string {
	name := strings.TrimSpace(title)
	if name == "" {
		name = strings.TrimSpace(prompt)
	}
	if idx := strings.IndexAny(name, "\r\n"); idx >= 0 {
		name = strings.TrimSpace(name[:idx])
	}
	return llm.TruncateBytes(name, SubagentTaskTitleMaxBytes, "…")
}

// subagentCallTools are the eight subagent_* tools a card's facts exist for.
// Any other tool has no SubagentCall.
func subagentCallTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list":
		return true
	default:
		return false
	}
}

// subagentAgentType is the type a task's facts name: the dispatching input's
// subagent_type, or "fork" when it named none.
func subagentAgentType(subagentType string) string {
	if t := strings.TrimSpace(subagentType); t != "" {
		return t
	}
	return "fork"
}

// subagentRosterKeyOf is agent.RosterKey restated here — the task id, falling
// back to the agent type — because pkg/tool must not import pkg/agent. Keep
// the two rules in step.
func subagentRosterKeyOf(taskID, agentType string) string {
	if key := strings.TrimSpace(taskID); key != "" {
		return key
	}
	return strings.TrimSpace(agentType)
}

// subagentTaskStatus maps a status the tools report onto the card's task
// status. The record values are pkg/agent's HistoryEntry statuses
// (pkg/agent/subagent_history.go: running/ok/failed/cancelled) and the
// dispatch tools' "skipped"; pkg/tool spells them as literals because it must
// not import pkg/agent.
func subagentTaskStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "running":
		return "running"
	case "ok":
		return "done"
	case "failed":
		return "failed"
	case "cancelled":
		return "cancelled"
	case "skipped":
		return "skipped"
	default:
		return ""
	}
}

// resultsListFromOutput normalizes a fanout's sidecar facts list: the live
// capture carries []map[string]any, a serialized and replayed event []any.
func resultsListFromOutput(v any) ([]any, bool) {
	switch list := v.(type) {
	case []any:
		return list, true
	case []map[string]any:
		out := make([]any, len(list))
		for i, m := range list {
			out[i] = m
		}
		return out, true
	}
	return nil, false
}

// SubagentCallFromStep derives the card facts of a subagent_* call from its
// input and, once it has settled, from the result the model received. ok is
// false for any other tool. The facts never carry a prompt or a subagent's
// answer: those belong in the subagent's own view.
func SubagentCallFromStep(evt StepEvent) (*event.SubagentCall, bool) {
	if !subagentCallTool(evt.ToolName) {
		return nil, false
	}
	call := subagentCallFromInput(evt)
	if strings.TrimSpace(evt.Error) != "" {
		// The call itself failed before any task could answer. Each task
		// failed without a reason of its own: the call's error is shown once
		// on the card header, not copied onto every row.
		for i := range call.Tasks {
			call.Tasks[i].Status = "failed"
			call.Tasks[i].Error = ""
		}
		return call, true
	}
	if rawResults, ok := resultsListFromOutput(evt.Output["results"]); ok {
		// A subagent_fanout call reports its card facts as a sidecar beside
		// the plain-text report the model reads: settle from it directly
		// instead of parsing display text. The legacy path below still
		// settles stored sessions whose output was the JSON summary.
		if subagentCallApplyResult(call, strings.TrimSpace(evt.ToolName), map[string]any{"results": rawResults}) {
			return call, true
		}
	}
	if resultText := strings.TrimSpace(stringFromAny(evt.Output["output"])); resultText != "" {
		var result map[string]any
		recognized := json.Unmarshal([]byte(resultText), &result) == nil && result != nil &&
			subagentCallApplyResult(call, strings.TrimSpace(evt.ToolName), result)
		if !recognized {
			// The result text is external input — what the model saw, in a
			// shape this derivation does not know. Keep the input-side tasks
			// and leave their status unsaid rather than guess. This is the
			// one fallback here.
			for i := range call.Tasks {
				call.Tasks[i].Status = ""
			}
		}
	}
	return call, true
}

// subagentCallFromInput states what a call is about while only its input is
// known: which tasks, named how, waiting on the dispatching tools; keyed by
// the input's task_id on the query tools.
func subagentCallFromInput(evt StepEvent) *event.SubagentCall {
	queryTask := event.SubagentCallTask{Index: 0, Key: firstString(evt.Input, "task_id")}
	switch strings.TrimSpace(evt.ToolName) {
	case "subagent_run":
		return &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{subagentDispatchTask(evt.Input)}}
	case "subagent_fanout":
		tasks := tasksFromInput(evt.Input)
		out := make([]event.SubagentCallTask, 0, len(tasks))
		for i, t := range tasks {
			out = append(out, event.SubagentCallTask{
				Index:     i,
				Title:     SubagentTaskTitle(t.Title, t.Prompt),
				AgentType: subagentAgentType(t.SubagentType),
				Status:    "waiting",
			})
		}
		return &event.SubagentCall{Verb: "run", Tasks: out}
	case "subagent_send":
		return &event.SubagentCall{Verb: "send", Tasks: []event.SubagentCallTask{subagentDispatchTask(evt.Input)}}
	case "subagent_continue":
		return &event.SubagentCall{Verb: "continue", Tasks: []event.SubagentCallTask{queryTask}}
	case "subagent_status":
		return &event.SubagentCall{Verb: "status", Tasks: []event.SubagentCallTask{queryTask}}
	case "subagent_wait":
		return &event.SubagentCall{Verb: "wait", Tasks: []event.SubagentCallTask{queryTask}}
	case "subagent_close":
		return &event.SubagentCall{Verb: "close", Tasks: []event.SubagentCallTask{queryTask}}
	default: // subagent_list
		return &event.SubagentCall{Verb: "list"}
	}
}

// subagentDispatchTask is the one task a subagent_run or subagent_send input
// describes, named the way every surface names a dispatched task.
func subagentDispatchTask(input map[string]any) event.SubagentCallTask {
	return event.SubagentCallTask{
		Index:     0,
		Title:     SubagentTaskTitle(firstString(input, "title"), firstString(input, "task")),
		AgentType: subagentAgentType(firstString(input, "subagent_type")),
		Status:    "waiting",
	}
}

// subagentCallApplyResult settles a call's tasks from the decoded result —
// the JSON string the tool returned to the model, which the engine hands to
// the surfaces as StepEvent.Output["output"]. It reports whether the result
// was the shape this tool returns; a task the result does not mention keeps
// what the input said.
func subagentCallApplyResult(call *event.SubagentCall, tool string, result map[string]any) bool {
	switch tool {
	case "subagent_run", "subagent_send":
		if len(call.Tasks) != 1 {
			return false
		}
		status := strings.TrimSpace(stringFromAny(result["status"]))
		if status == "" {
			return false
		}
		task := &call.Tasks[0]
		task.Status = subagentTaskStatus(status)
		task.Error = strings.TrimSpace(stringFromAny(result["error"]))
		if key := subagentRosterKeyOf(stringFromAny(result["task_id"]), stringFromAny(result["agent_type"])); key != "" {
			task.Key = key
		}
		if agentType := strings.TrimSpace(stringFromAny(result["agent_type"])); agentType != "" {
			task.AgentType = agentType
		}
		// run_id names the first execution of the dispatch. subagent_run's
		// result has no start time (its card clock comes from the lifecycle
		// events); subagent_send's has one and no finish.
		task.ExecutionID = strings.TrimSpace(stringFromAny(result["run_id"]))
		if tool == "subagent_send" {
			task.StartedAt = int64(intFromAny(result["started_at"]))
		} else {
			task.FinishedAt = int64(intFromAny(result["finished_at"]))
		}
		return true
	case "subagent_fanout":
		rawResults, ok := result["results"].([]any)
		if !ok {
			return false
		}
		// The results carry no task ids; each task's key stays empty and the
		// dispatch's lifecycle events bind it to its agent.
		byIndex := make(map[int]map[string]any, len(rawResults))
		for _, raw := range rawResults {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			byIndex[intFromAny(m["index"])] = m
		}
		for i := range call.Tasks {
			m, ok := byIndex[i]
			if !ok {
				continue
			}
			if boolFromAny(m["ok"]) {
				call.Tasks[i].Status = "done"
			} else if subagentTaskStatus(stringFromAny(m["status"])) == "cancelled" {
				call.Tasks[i].Status = "cancelled"
			} else if errText := strings.TrimSpace(stringFromAny(m["error"])); strings.HasPrefix(errText, "skipped") {
				call.Tasks[i].Status = "skipped"
			} else {
				call.Tasks[i].Status = "failed"
			}
			call.Tasks[i].Error = strings.TrimSpace(stringFromAny(m["error"]))
		}
		return true
	case "subagent_status":
		if len(call.Tasks) != 1 {
			return false
		}
		// A status answers with the record under "record", beside the live
		// progress; a row recorded before that carries the record itself, and
		// a replayed transcript still holds one.
		record, ok := result["record"].(map[string]any)
		if !ok {
			record = result
		}
		subagentApplyRecordTask(&call.Tasks[0], record)
		return true
	case "subagent_wait", "subagent_continue":
		if len(call.Tasks) != 1 {
			return false
		}
		record, ok := result["record"].(map[string]any)
		if !ok {
			return false
		}
		subagentApplyRecordTask(&call.Tasks[0], record)
		if tool == "subagent_wait" {
			call.Tasks[0].TimedOut = boolFromAny(result["timed_out"])
		}
		return true
	case "subagent_close":
		if len(call.Tasks) != 1 {
			return false
		}
		call.Tasks[0].StopRequested = true
		if record, ok := result["record"].(map[string]any); ok {
			subagentApplyRecordTask(&call.Tasks[0], record)
		}
		return true
	default: // subagent_list
		rawRecords, ok := result["records"].([]any)
		if !ok {
			return false
		}
		tasks := make([]event.SubagentCallTask, 0, len(rawRecords))
		for i, raw := range rawRecords {
			record, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			task := event.SubagentCallTask{Index: i}
			subagentApplyRecordTask(&task, record)
			tasks = append(tasks, task)
		}
		call.Tasks = tasks
		return true
	}
}

// subagentApplyRecordTask fills a task's facts from a HistoryEntry the result
// carried. The record's fields are read by name; the entry itself is
// pkg/agent's, spelled out here because pkg/tool must not import pkg/agent.
// A field the record leaves empty keeps what the input said.
func subagentApplyRecordTask(task *event.SubagentCallTask, record map[string]any) {
	taskID := strings.TrimSpace(stringFromAny(record["task_id"]))
	agentType := strings.TrimSpace(stringFromAny(record["agent_type"]))
	title := strings.TrimSpace(stringFromAny(record["title"]))
	taskText := strings.TrimSpace(stringFromAny(record["task"]))
	if key := subagentRosterKeyOf(taskID, agentType); key != "" {
		task.Key = key
	}
	// The engine stores the title already computed by SubagentTaskTitle;
	// applying the same rule names a record that predates the field.
	if name := SubagentTaskTitle(title, taskText); name != "" {
		task.Title = name
	}
	if agentType != "" {
		task.AgentType = agentType
	}
	if status := subagentTaskStatus(stringFromAny(record["status"])); status != "" {
		task.Status = status
	}
	task.Error = strings.TrimSpace(stringFromAny(record["error"]))
	task.ExecutionID = strings.TrimSpace(stringFromAny(record["execution_id"]))
	task.StartedAt = int64(intFromAny(record["started_at"]))
	task.FinishedAt = int64(intFromAny(record["finished_at"]))
}

func compactExplainableOutput(output map[string]any) map[string]any {
	if len(output) == 0 {
		return nil
	}
	skip := map[string]struct{}{
		"preview_text":         {},
		"preview_kind":         {},
		"stdout_preview":       {},
		"stderr_preview":       {},
		"turn_diff":            {},
		"full_text":            {},
		"content":              {},
		"old_string":           {},
		"new_string":           {},
		"summary":              {},
		"command":              {},
		"requires_action":      {},
		"stdout_bytes":         {},
		"stderr_bytes":         {},
		"stdout_omitted_bytes": {},
		"stderr_omitted_bytes": {},
		"omitted_bytes":        {},
		"full_path":            {},
	}
	out := make(map[string]any, len(output))
	for k, v := range output {
		if _, ok := skip[k]; ok {
			continue
		}
		out[k] = v
	}
	return out
}

func truncateSummary(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= 120 {
		return s
	}
	return llm.TruncateBytes(s, 117, "...")
}

func formatBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func formatLineCount(s string) string {
	lines := 0
	if strings.TrimSpace(s) != "" {
		lines = strings.Count(strings.TrimRight(s, "\n"), "\n") + 1
	}
	if lines == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", lines)
}

func formatCountForTool(tool string, n int) string {
	switch {
	case strings.Contains(tool, "search"):
		return fmt.Sprintf("%d matches", n)
	default:
		return fmt.Sprintf("%d items", n)
	}
}

func formatCountLabel(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func firstInt(m map[string]any, keys ...string) (int, bool) {
	if m == nil {
		return 0, false
	}
	for _, key := range keys {
		if _, ok := m[key]; !ok {
			continue
		}
		return intFromAny(m[key]), true
	}
	return 0, false
}

func pathFromInputOrOutput(evt StepEvent) string {
	if p := firstString(evt.Input, "file_path", "path", "abs_path"); p != "" {
		return p
	}
	return firstString(evt.Output, "file_path", "path", "abs_path")
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s := strings.TrimSpace(stringFromAny(m[key])); s != "" {
			return s
		}
	}
	return ""
}

func pathBaseOrPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return path
	}
	return base
}

func boolFromAny(v any) bool {
	b, _ := v.(bool)
	return b
}

func quoteCompact(s string) string {
	s = truncateSummary(s)
	if s == "" {
		return ""
	}
	return strconv.Quote(s)
}

func compactFields(m map[string]any, keys ...string) string {
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		v, ok := m[key]
		if !ok {
			continue
		}
		s := strings.TrimSpace(fmt.Sprint(v))
		if s == "" || s == "<nil>" {
			continue
		}
		parts = append(parts, key+"="+truncateSummary(s))
	}
	return strings.Join(parts, " ")
}

func McpToolDisplayName(tool string) (string, bool) {
	tool = strings.TrimSpace(tool)
	if !strings.HasPrefix(tool, "mcp__") {
		return "", false
	}
	rest := strings.TrimPrefix(tool, "mcp__")
	if rest == "" {
		return "mcp", true
	}
	server, toolName, _ := strings.Cut(rest, "__")
	server = strings.TrimSpace(server)
	toolName = strings.TrimSpace(toolName)
	switch {
	case server == "" && toolName == "":
		return "mcp", true
	case server != "" && toolName != "":
		return server + "." + toolName, true
	case server != "":
		return server, true
	default:
		return toolName, true
	}
}

// MCPToolInputSummary converts arbitrary MCP input into a stable, human-readable
// header summary. Unlike ordinary compact tool summaries, MCP arguments are
// intentionally lossless: the TUI soft-wraps long headers, so values must not be
// shortened or reduced to collection counts here.
func MCPToolInputSummary(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := mcpInputValueSummary(input[key])
		parts = append(parts, mcpInputFieldLabel(key)+": "+value)
	}
	return strings.Join(parts, " ")
}

func mcpInputFieldLabel(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "value"
	}
	var b strings.Builder
	lastWasSpace := false
	for i, r := range key {
		switch {
		case r == '_' || r == '-' || unicode.IsSpace(r):
			if b.Len() > 0 && !lastWasSpace {
				b.WriteByte(' ')
				lastWasSpace = true
			}
		case unicode.IsUpper(r) && i > 0 && !lastWasSpace:
			b.WriteByte(' ')
			b.WriteRune(unicode.ToLower(r))
			lastWasSpace = false
		default:
			b.WriteRune(unicode.ToLower(r))
			lastWasSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func mcpInputValueSummary(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == v && trimmed != "" && !strings.ContainsAny(v, "\r\n\t") {
			return v
		}
		return strconv.Quote(v)
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int8:
		return strconv.FormatInt(int64(v), 10)
	case int16:
		return strconv.FormatInt(int64(v), 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint:
		return strconv.FormatUint(uint64(v), 10)
	case uint8:
		return strconv.FormatUint(uint64(v), 10)
	case uint16:
		return strconv.FormatUint(uint64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		if encoded, err := json.Marshal(v); err == nil {
			return string(encoded)
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func omittedBytesNote(output map[string]any) string {
	if len(output) == 0 {
		return ""
	}
	var parts []string
	hasStreamOmitted := false
	if n := intFromAny(output["stdout_omitted_bytes"]); n > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stdout omitted %d bytes", n))
	}
	if n := intFromAny(output["stderr_omitted_bytes"]); n > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stderr omitted %d bytes", n))
	}
	if n := intFromAny(output["omitted_bytes"]); n > 0 && !hasStreamOmitted {
		parts = append(parts, fmt.Sprintf("output omitted %d bytes", n))
	}
	if len(parts) == 0 {
		return ""
	}
	note := "preview truncated: " + strings.Join(parts, "; ")
	if fullPath, ok := output["full_path"].(string); ok && strings.TrimSpace(fullPath) != "" {
		note += fmt.Sprintf(" (full output: `%s`)", strings.TrimSpace(fullPath))
	}
	return note
}

func isNoOpEditFileStep(evt StepEvent, toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "edit_file", "edit":
	default:
		return false
	}
	if strings.TrimSpace(evt.Kind) != StepKindToolCompleted {
		return false
	}
	return isEmptyTurnDiff(evt.Output["turn_diff"])
}

func isEmptyTurnDiff(v any) bool {
	switch x := v.(type) {
	case event.Summary:
		return strings.TrimSpace(x.Path) != "" &&
			x.Added == 0 && x.Deleted == 0 &&
			strings.TrimSpace(x.UnifiedDiff) == ""
	case map[string]any:
		path, ok := x["path"].(string)
		if !ok || strings.TrimSpace(path) == "" {
			return false
		}
		if !isZeroTurnDiffCount(x["added"]) || !isZeroTurnDiffCount(x["deleted"]) {
			return false
		}
		if rawDiff, exists := x["unified_diff"]; exists {
			diff, ok := rawDiff.(string)
			if !ok || strings.TrimSpace(diff) != "" {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func isZeroTurnDiffCount(v any) bool {
	switch x := v.(type) {
	case int:
		return x == 0
	case int32:
		return x == 0
	case int64:
		return x == 0
	case float32:
		return x == 0
	case float64:
		return x == 0
	case json.Number:
		n, err := x.Int64()
		return err == nil && n == 0
	default:
		return false
	}
}

func turnDiffSection(output map[string]any) string {
	summary, ok := extractTurnDiff(output["turn_diff"])
	if !ok {
		return ""
	}
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("turn diff: `%s` (+%d/-%d)", summary.Path, summary.Added, summary.Deleted))
	if strings.TrimSpace(summary.UnifiedDiff) != "" {
		fence := fenceFor(summary.UnifiedDiff)
		sb.WriteString("\n\n")
		sb.WriteString(fence)
		sb.WriteString("diff\n")
		sb.WriteString(summary.UnifiedDiff)
		if !strings.HasSuffix(summary.UnifiedDiff, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString(fence)
	}
	return sb.String()
}

// lspDiagnosticsSection renders the "lsp_diagnostics" summary an edit tool
// recorded (spec §8.3.5): a header line plus a ```text block whose problem
// lines follow appendix B.3's shape. The summary arrives as
// event.LSPDiagnosticsSummary from a live capture and as the equivalent map
// after a replay; both normalize here so live and replayed cards agree.
func lspDiagnosticsSection(output map[string]any) string {
	if len(output) == 0 {
		return ""
	}
	summary, ok := extractLSPDiagnosticsSummary(output["lsp_diagnostics"])
	if !ok || (summary.New == 0 && len(summary.PendingFiles) == 0) {
		return ""
	}
	sb := strings.Builder{}
	if summary.New == 0 {
		sb.WriteString("lsp diagnostics: pending")
	} else {
		fileWord := "files"
		if summary.Files == 1 {
			fileWord = "file"
		}
		fmt.Fprintf(&sb, "lsp diagnostics: %d new in %d %s", summary.New, summary.Files, fileWord)
	}
	sb.WriteString("\n\n```text\n")
	lastPath := ""
	for _, item := range summary.Items {
		if item.Path != lastPath {
			sb.WriteString(item.Path)
			sb.WriteString("\n")
			lastPath = item.Path
		}
		sb.WriteString(lspDiagnosticItemLine(item))
		sb.WriteString("\n")
	}
	for _, path := range summary.PendingFiles {
		fmt.Fprintf(&sb, "diagnostics for %s are still being computed and will follow\n", path)
	}
	sb.WriteString("```")
	return sb.String()
}

// lspDiagnosticItemLine renders one problem the way appendix B.3 prints it.
func lspDiagnosticItemLine(item event.LSPDiagnostic) string {
	message := strings.ReplaceAll(strings.ReplaceAll(item.Message, "\r\n", " / "), "\n", " / ")
	text := fmt.Sprintf("  %s %d:%d %s", strings.TrimSpace(item.Severity), item.Line, item.Column, message)
	switch {
	case item.Source != "" && item.Code != "":
		text += fmt.Sprintf(" [%s %s]", item.Source, item.Code)
	case item.Source != "":
		text += fmt.Sprintf(" [%s]", item.Source)
	case item.Code != "":
		text += fmt.Sprintf(" [%s]", item.Code)
	}
	return text
}

// extractLSPDiagnosticsSummary normalizes the "lsp_diagnostics" output value:
// a live capture carries event.LSPDiagnosticsSummary, a replayed step carries
// its JSON equivalent as a map.
func extractLSPDiagnosticsSummary(v any) (event.LSPDiagnosticsSummary, bool) {
	switch x := v.(type) {
	case nil:
		return event.LSPDiagnosticsSummary{}, false
	case event.LSPDiagnosticsSummary:
		return x, true
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return event.LSPDiagnosticsSummary{}, false
		}
		var summary event.LSPDiagnosticsSummary
		if err := json.Unmarshal(b, &summary); err != nil {
			return event.LSPDiagnosticsSummary{}, false
		}
		return summary, true
	}
}

// outputWithout returns a copy of output without the given keys — the original
// map when none of them are present, so an untouched output is never copied.
func outputWithout(output map[string]any, keys ...string) map[string]any {
	if len(output) == 0 {
		return output
	}
	present := false
	for _, k := range keys {
		if _, ok := output[k]; ok {
			present = true
			break
		}
	}
	if !present {
		return output
	}
	skip := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		skip[k] = struct{}{}
	}
	dup := make(map[string]any, len(output))
	for k, v := range output {
		if _, ok := skip[k]; ok {
			continue
		}
		dup[k] = v
	}
	return dup
}

func shellOutputMetadataOnly(output map[string]any) map[string]any {
	if len(output) == 0 {
		return output
	}
	dup := make(map[string]any, len(output))
	for k, v := range output {
		if k == "stdout" || k == "stderr" {
			continue
		}
		dup[k] = v
	}
	// apply_patch's files travel as diff blocks instead; every other shell
	// card keeps its metadata JSON but never replays the snapshot diff.
	drop := []string{"turn_diff", "lsp_diagnostics", "shell_edit_diff"}
	if boolFromAny(output["apply_patch"]) {
		drop = append(drop, "files")
	}
	return outputWithout(dup, drop...)
}

func extractTurnDiff(v any) (event.Summary, bool) {
	switch x := v.(type) {
	case event.Summary:
		return x, true
	case map[string]any:
		return event.Summary{
			Path:        stringFromAny(x["path"]),
			Added:       intFromAny(x["added"]),
			Deleted:     intFromAny(x["deleted"]),
			UnifiedDiff: stringFromAny(x["unified_diff"]),
		}, true
	default:
		return event.Summary{}, false
	}
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int32:
		return int(x)
	case int64:
		return int(x)
	case float32:
		return int(x)
	case float64:
		return int(x)
	case []any:
		return len(x)
	case []string:
		return len(x)
	default:
		return 0
	}
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// intsFromAny coerces a tool output value into the int slice it was written
// as, tolerating the wider numeric types a JSON round-trip can produce. It
// returns nil when the value is not an int slice; callers gate on the key's
// presence first, so no fallback is invented here.
func intsFromAny(v any) []int {
	switch x := v.(type) {
	case []int:
		return x
	case []any:
		out := make([]int, 0, len(x))
		for _, item := range x {
			out = append(out, intFromAny(item))
		}
		return out
	default:
		return nil
	}
}

func clampBody(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	head := maxBytes - 80
	if head < 0 {
		head = 0
	}
	return s[:head] + "\n\n_(formatted body truncated for display)_\n", true
}

func chromaLangFromPath(p string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
	switch ext {
	case "go":
		return "go"
	case "mod":
		return "go"
	case "rs":
		return "rust"
	case "py":
		return "python"
	case "js", "jsx", "mjs", "cjs":
		return "javascript"
	case "ts", "tsx":
		return "typescript"
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	case "md":
		return "markdown"
	case "html", "htm":
		return "html"
	case "css":
		return "css"
	case "sh", "bash":
		return "bash"
	case "sql":
		return "sql"
	case "xml":
		return "xml"
	default:
		return "text"
	}
}

// ToolStepRendersAsPlan reports whether this step is already represented to the
// user by the plan card its tool emits, so no tool card of its own belongs to
// it. It is the StepEvent-shaped view of event.ToolStepRendersAsPlan, which the
// projection of persisted steps answers from the payload instead.
func ToolStepRendersAsPlan(evt StepEvent) bool {
	return event.ToolStepRendersAsPlan(evt.ToolName, evt.Kind, evt.Error)
}

// Provider-executed web search has no client-side call/result pair,
// so it never becomes a tool step the way a registered tool does: it arrives
// only as stream-sink callbacks. Every surface still has to show it as one, and
// a subagent's search has to be attributable to that subagent, so the step id,
// the wording and the meta are built here once and reused by the terminal, the
// subagent event stream, and the gateway rather than being re-invented per
// surface.
const ProviderWebSearchToolName = "web_search"

// ProviderWebSearchStepID keys the running search so its completion replaces it
// instead of appending a second block.
func ProviderWebSearchStepID(id string) string {
	return "web-search-" + strings.TrimSpace(id)
}

// ProviderWebSearchSummary is the one line a surface shows for the search. detail
// is the provider's query, which is only known once the search completes.
func ProviderWebSearchSummary(detail string, completed bool) string {
	if !completed {
		return "Searching the web"
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		return "Searched the web for " + detail
	}
	return "Searched the web"
}

// ProviderWebSearchMeta describes the search to the tool-card renderers. agentID
// is the roster key of the agent that ran it, empty for the primary agent.
func ProviderWebSearchMeta(detail string, completed bool, agentID string) ToolMeta {
	meta := ToolMeta{
		ToolName:   ProviderWebSearchToolName,
		Status:     "running",
		Purpose:    "Search the web through the model provider's own search tool.",
		Invocation: ProviderWebSearchToolName,
		AgentID:    strings.TrimSpace(agentID),
	}
	if completed {
		meta.Status = "completed"
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		meta.Input = map[string]any{"query": detail}
		meta.Invocation = ProviderWebSearchToolName + " " + detail
	}
	return meta
}

// ReadableAnswer is a tool's answer written for a reader: the answer's fields
// as rows, and its text. A card whose body is the answer itself — a tool with
// no renderer of its own, or a row a migrated session recorded — shows this
// instead of the JSON the answer arrived in. Every surface reads the same
// rows: the terminal writes them as "Field: value" lines (String), the page
// lays them out as a field list.
type ReadableAnswer struct {
	// Rows are the answer's fields, in the order the answer gave them.
	Rows []ReadableRow `json:"rows,omitempty"`
	// Text is an answer that is text, or the prose an answer goes on with
	// after its leading object. It is Markdown as often as not.
	Text string `json:"text,omitempty"`
	// Peers is a peer_list answer's roster, in the order the answer gave it.
	Peers []ReadablePeer `json:"peers,omitempty"`
	// Note is the one line a roster with nobody in it carries.
	Note string `json:"note,omitempty"`
	// Send is a peer_send answer: the message that went out, and where it went.
	Send *ReadablePeerSend `json:"send,omitempty"`
	// Models is a list_usable_models answer's roster, in the answer's own
	// order, grouped by provider on the surface. The row id is the LLM's
	// dispatch argument, never a person's reading, so it is not here at all
	// (owner 2026-11-20, plan 337).
	Models []ReadableModel `json:"models,omitempty"`
}

// ReadablePeer is one agent of a peer_list answer, as a card shows it. The
// fields are the answer's own facts; Display, Short, Own, Mark and Tone are
// what a surface draws it with — derived once here, so no surface has to know
// the naming rule. Mark and Tone are the identity block's two characters and
// palette index; the engine leaves them empty and the gateway fills them from
// the process's own derivation (process.PeerMark), because a surface never
// derives an identity block.
type ReadablePeer struct {
	Name      string `json:"name"`
	Ref       string `json:"ref,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Status    string `json:"status,omitempty"`
	Task      string `json:"task,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	SameTree  bool   `json:"same_tree,omitempty"`
	ActiveAgo string `json:"active_ago,omitempty"`
	// Display is what a card calls the agent: a subagent of this conversation
	// by its type ("explore"), every other agent by the name peer_send takes,
	// with its ref when two share it.
	Display string `json:"display,omitempty"`
	// Short is the part of a roster key that tells this conversation's
	// subagents apart, for a card that has to name two of one type.
	Short string `json:"short,omitempty"`
	// Own marks one of this conversation's own agents — a subagent the
	// dispatcher can address — rather than an agent of another process.
	Own  bool   `json:"own,omitempty"`
	Mark string `json:"mark,omitempty"`
	Tone int    `json:"tone,omitempty"`
}

// ReadableModel is one row of a list_usable_models roster, as a card shows it:
// the label a person reads, its provider, the thinking levels it can run at and
// the one it runs at by default, and the two flags naming the conversation's
// current row and an approved hand-off's row. The wire id is deliberately
// absent — a surface never shows it (owner 2026-11-20).
type ReadableModel struct {
	Provider      string   `json:"provider"`
	Model         string   `json:"model"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	Current       bool     `json:"current,omitempty"`
	HandedOff     bool     `json:"handed_off,omitempty"`
}

// ReadablePeerSend is a peer_send answer's card: the message that went out,
// where it went, and what the recipient said of itself. Mark and Tone are the
// recipient's identity block, filled the same way a roster row's is.
type ReadablePeerSend struct {
	Message    string `json:"message,omitempty"`
	Status     string `json:"status,omitempty"`
	To         string `json:"to,omitempty"`
	PeerStatus string `json:"peer_status,omitempty"`
	Hint       string `json:"hint,omitempty"`
	Mark       string `json:"mark,omitempty"`
	Tone       int    `json:"tone,omitempty"`
}

// ReadableRow is one row of a ReadableAnswer. Depth is how far it sits in: a
// field of a nested object, an item of a list, a further line of a value. A
// row with a Label is a field; Value alone is a list item's value or a further
// line of a multi-line one; a Label without a Value heads the rows nested
// under it. Bullet marks the first row of a list item.
type ReadableRow struct {
	Depth  int    `json:"depth,omitempty"`
	Bullet bool   `json:"bullet,omitempty"`
	Label  string `json:"label,omitempty"`
	Value  string `json:"value,omitempty"`
}

// String writes the answer the way the terminal shows it: one "Field: value"
// line per row, two cells of indent per level, "- " before a list item's first
// row, and the text a blank line below the rows. A roster is one line per
// agent, and a send is its message and where it went.
func (a ReadableAnswer) String() string {
	if len(a.Peers) > 0 || (a.Note != "" && a.Send == nil) {
		lines := make([]string, 0, len(a.Peers)+1)
		for _, peer := range a.Peers {
			name := peer.Display
			if name == "" {
				name = peer.Name
			}
			line := strings.Join(nonEmptyText(name, peer.Status, peer.Task), " ")
			lines = append(lines, line)
		}
		if note := strings.TrimSpace(a.Note); note != "" {
			lines = append(lines, note)
		}
		return strings.Join(lines, "\n")
	}
	if send := a.Send; send != nil {
		lines := make([]string, 0, 2)
		if message := strings.TrimSpace(send.Message); message != "" {
			lines = append(lines, message)
		}
		switch {
		case send.To != "" && send.PeerStatus != "":
			lines = append(lines, "Sent to "+send.To+" ("+send.PeerStatus+").")
		case send.To != "":
			lines = append(lines, "Sent to "+send.To+".")
		case send.Status != "":
			lines = append(lines, strings.ToUpper(send.Status[:1])+send.Status[1:]+".")
		}
		return strings.Join(lines, "\n")
	}
	lines := make([]string, 0, len(a.Rows)+2)
	for _, row := range a.Rows {
		lines = append(lines, row.line())
	}
	if text := strings.TrimSpace(a.Text); text != "" {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n")
}

func (r ReadableRow) line() string {
	var b strings.Builder
	b.WriteString(strings.Repeat("  ", r.Depth))
	if r.Bullet {
		b.WriteString("- ")
	}
	switch {
	case r.Label != "" && r.Value != "":
		b.WriteString(r.Label + ": " + r.Value)
	case r.Label != "":
		b.WriteString(r.Label + ":")
	default:
		b.WriteString(r.Value)
	}
	return b.String()
}

// ReadToolAnswer reads a tool's answer out of a card's content when that
// content is the answer rather than text a renderer already shaped: a JSON
// value — bare, as a replayed row keeps it, or under the generic formatter's
// "output:" label, as a live card carries it — or a record of
// <tag>value</tag> fields. The generic formatter wraps a tool's text in
// {"output": "…"}: an answer that is text comes back as Text, and one that is
// JSON text as the Rows of the data it holds. An answer that opens with a JSON
// object and goes on in prose — a status object with a report after it —
// comes back as both. ok is false for any other content, which a surface shows
// as it is.
func ReadToolAnswer(content string) (ReadableAnswer, bool) {
	trimmed := strings.TrimSpace(content)
	if record, ok := tagRecordAnswer(trimmed); ok {
		return ReadableAnswer{Rows: readableRows(record, 0)}, true
	}
	answer, enveloped := genericOutputAnswer(trimmed)
	if !enveloped {
		answer = trimmed
	}
	text, isText := answer.(string)
	if !isText {
		if sentence, ok := humanSentence(answer); ok {
			return ReadableAnswer{Text: sentence}, true
		}
		return ReadableAnswer{Rows: readableRows(answer, 0)}, true
	}
	text = strings.TrimSpace(text)
	if isJSONDocument(text) {
		if value, ok := decodeOrderedJSON(text); ok {
			if sentence, ok := humanSentence(value); ok {
				return ReadableAnswer{Text: sentence}, true
			}
			return ReadableAnswer{Rows: readableRows(value, 0)}, true
		}
	}
	if lead, rest, ok := leadingJSONObject(text); ok {
		if sentence, ok := humanSentence(lead); ok {
			return ReadableAnswer{Text: sentence + "\n\n" + rest}, true
		}
		return ReadableAnswer{Rows: readableRows(lead, 0), Text: rest}, true
	}
	return ReadableAnswer{Text: text}, enveloped
}

// humanSentence is the one sentence an answer says to a person, when it says
// one: a field named message, text, summary or description, in that order. An
// answer with one is the card — the ids, refs, flags and nested records beside
// it are plumbing the tool needed, not something a reader can use (a migrated
// row's {"success":true,"message":"Resuming agent aacb0c9","pin":{…}} is the
// sentence). An answer that also carries an error or a reason keeps its
// fields: that is the failure a reader has to be able to see.
func humanSentence(value any) (string, bool) {
	object, ok := value.(payloadObject)
	if !ok {
		return "", false
	}
	for _, key := range []string{"error", "reason"} {
		if text, ok := payloadStringField(object, key); ok && strings.TrimSpace(text) != "" {
			return "", false
		}
	}
	for _, key := range []string{"message", "text", "summary", "description"} {
		if text, ok := payloadStringField(object, key); ok {
			if text = strings.TrimSpace(text); text != "" {
				return text, true
			}
		}
	}
	return "", false
}

// payloadStringField is one field's value when the field is a string.
func payloadStringField(object payloadObject, key string) (string, bool) {
	for _, field := range object {
		if field.key != key {
			continue
		}
		text, ok := field.value.(string)
		return text, ok
	}
	return "", false
}

// nonEmptyText keeps the parts that hold text, joined by sep.
func nonEmptyText(parts ...string) []string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := strings.TrimSpace(part); text != "" {
			kept = append(kept, text)
		}
	}
	return kept
}

// ReadableToolAnswer is ReadToolAnswer for a card named by its tool. A tool
// whose body has a reading of its own on every surface — a shell's streams, a
// file's content or diff, a fetched page, a recovered output, a memory or LSP
// result, a question's answers, a subagent's facts, an MCP result, a plan's
// exit — is never re-read as data, even when that body happens to be JSON: a
// read .json file is the file. A search's results read as the native search
// card lists them (FormatWebSearchResult), which a session migrated from
// another agent keeps as text with its links in JSON arrays. ok is false when
// there is nothing to read.
func ReadableToolAnswer(toolName, body string, input map[string]any) (ReadableAnswer, bool) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	switch {
	case name == "peer_list":
		return readPeerRoster(body)
	case name == "peer_send":
		return readPeerSend(input, body)
	case name == "list_usable_models":
		return readUsableModels(body)
	case name == "process":
		return readProcessAnswer(input, body)
	case name == "web_search" || name == "websearch":
		if formatted, ok := FormatWebSearchResult(body); ok && formatted != strings.TrimSpace(body) {
			return ReadableAnswer{Text: formatted}, true
		}
		return ReadableAnswer{}, false
	case toolBodyHasOwnReading(name):
		return ReadableAnswer{}, false
	}
	return ReadToolAnswer(body)
}

// readProcessAnswer is a process card's body. The head names the command and the
// process already — the command for every action that acts on one, start, wait,
// kill and log alike — so the body drops the command row, and a wait, kill or log
// drops the id as well: it is the model's handle on the process, not the reader's
// (owner 2026-11-24). A kill card also states its outcome once, in the exit
// code's own words, and leads with the reason the model gave for stopping the
// process.
func readProcessAnswer(input map[string]any, body string) (ReadableAnswer, bool) {
	answer, ok := ReadToolAnswer(body)
	if !ok {
		return ReadableAnswer{}, false
	}
	action := strings.ToLower(strings.TrimSpace(stringFromAny(input["action"])))
	repeated := ""
	switch action {
	case "start", "wait", "kill", "log":
		// The head names the command every one of these acts on: a start's from
		// its own arguments, the others' from the facts the engine put on the
		// call's events (header_parts.go).
		repeated = readableFieldLabel("command")
	}
	// exit_signal is never a row of its own: the exit code's sentence already
	// names the signal that produced it.
	dropped := map[string]bool{readableFieldLabel("exit_signal"): true}
	if repeated != "" {
		dropped[repeated] = true
	}
	if action == "wait" || action == "kill" || action == "log" {
		// The id is the model's handle on the process, not the reader's.
		dropped[readableFieldLabel("id")] = true
	}
	if action == "kill" {
		// A kill card states the outcome once, in the exit code's own words:
		// "Killed: true / Running: false" beside that sentence only repeats it.
		dropped[readableFieldLabel("killed")] = true
		dropped[readableFieldLabel("running")] = true
	}
	signal := processExitSignal(body)
	exitLabel := readableFieldLabel("exit_code")
	rows := make([]ReadableRow, 0, len(answer.Rows)+1)
	for _, row := range answer.Rows {
		// The label is derived from the payload's own key, so renaming the row
		// label cannot leave this filter behind; depth 0 keeps a nested field of
		// the same name.
		if row.Depth == 0 && dropped[row.Label] {
			continue
		}
		if row.Depth == 0 && row.Label == exitLabel {
			row.Value = explainProcessExitCode(row.Value, signal)
		}
		rows = append(rows, row)
	}
	// The reason the model gave leads a kill card: its head names the command, so
	// this is the first line about it. A failed call carries no rows (its body is
	// the error), which is why the row list gates it.
	if action == "kill" && len(rows) > 0 {
		if reason := strings.TrimSpace(stringFromAny(input["reason"])); reason != "" {
			rows = append([]ReadableRow{{Label: readableFieldLabel("reason"), Value: reason}}, rows...)
		}
	}
	answer.Rows = rows
	return answer, true
}

// processFacts are the two facts a process card needs from the tool's own answer:
// the command the call was about and the signal that ended the process.
type processFacts struct {
	Command    string `json:"command"`
	ExitSignal int    `json:"exit_signal"`
}

// processAnswerFacts reads a process payload. The tool answers with the payload
// as JSON *text*, and the runner wraps a text result once more as
// {"output": "<that text>"} — so both shapes are read, and nothing else is
// guessed at.
func processAnswerFacts(text string) (processFacts, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return processFacts{}, false
	}
	var envelope struct {
		Output string `json:"output"`
	}
	if json.Unmarshal([]byte(trimmed), &envelope) == nil && strings.HasPrefix(strings.TrimSpace(envelope.Output), "{") {
		trimmed = strings.TrimSpace(envelope.Output)
	}
	var facts processFacts
	if json.Unmarshal([]byte(trimmed), &facts) != nil {
		return processFacts{}, false
	}
	return facts, true
}

// processContentFacts reads the facts out of a card's body, which is the generic
// formatter's envelope on every path (toolAnswerCandidates also yields the raw
// answer, for a row that stored it unwrapped).
func processContentFacts(content string) (processFacts, bool) {
	for _, candidate := range toolAnswerCandidates(content) {
		if facts, ok := processAnswerFacts(candidate); ok {
			return facts, true
		}
	}
	return processFacts{}, false
}

// processExitSignal is the signal the answer recorded as having ended the
// command, 0 when it recorded none. It is never computed from the exit code: 137
// is 128+9 only on a platform that has signals, and a program may exit 137 by
// itself.
func processExitSignal(body string) int {
	facts, _ := processContentFacts(body)
	return facts.ExitSignal
}

// processSignalNames names a signal death for a reader. A number outside this
// table keeps the bare number: the same number is another signal (or no signal at
// all) on another platform, and a wrong name is worse than none. Every entry here
// carries the same number on Linux and macOS; the ones that do not (SIGBUS,
// SIGUSR1/2, SIGCHLD, …) are left out on purpose.
var processSignalNames = map[int]string{
	1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP",
	6: "SIGABRT", 8: "SIGFPE", 9: "SIGKILL", 11: "SIGSEGV", 13: "SIGPIPE",
	14: "SIGALRM", 15: "SIGTERM",
}

// explainProcessExitCode says what an exit code means to a person: a signal death
// names the signal that ended the process, a 0 says the command exited by itself,
// and anything else keeps the plain number the command chose.
func explainProcessExitCode(value string, signal int) string {
	code := strings.TrimSpace(value)
	if code == "" {
		return value
	}
	if signal > 0 {
		if name, ok := processSignalNames[signal]; ok {
			return fmt.Sprintf("%s — terminated by signal %d (%s)", code, signal, name)
		}
		return fmt.Sprintf("%s — terminated by signal %d", code, signal)
	}
	if code == "0" {
		return "0 — exited cleanly"
	}
	return value
}

// ExplainProcessExitCode is explainProcessExitCode for readers outside this
// package: the process-exit note's human display says the same sentence a
// process tool card gives an exit code (plan 518).
func ExplainProcessExitCode(code, signal int) string {
	return explainProcessExitCode(strconv.Itoa(code), signal)
}

// toolBodyHasOwnReading reports whether a tool's card body is read by a
// renderer of its own rather than as the tool's answer.
func toolBodyHasOwnReading(name string) bool {
	switch name {
	case "shell", "bash", "read_file", "read", "write_file", "write", "edit_file", "edit",
		"web_fetch", "webfetch", "retrieve_output", "lsp", "intermediate_tool",
		"user_interaction", "request_permissions", "exit_plan_mode", "present_files",
		"subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list",
		"skill_publish":
		return true
	}
	return strings.HasPrefix(name, "memories_") || strings.HasPrefix(name, "mcp__")
}

// toolAnswerCandidates is where a tool's answer can sit in a card's content:
// the content itself, which is what a replayed row keeps, and the text of the
// generic formatter's {"output": …} envelope, which is what the live card
// carries (GenericOutputText). The caller decides which one is its answer.
func toolAnswerCandidates(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	candidates := []string{trimmed}
	if text, ok := GenericOutputText(trimmed); ok {
		candidates = append(candidates, strings.TrimSpace(text))
	}
	return candidates
}

// usableModelsAnswer is list_usable_models' answer as pkg/run writes it: the
// rows the agent may pick for a subagent and the note an empty list carries.
type usableModelsAnswer struct {
	Models []usableModelRow `json:"models"`
	Note   string           `json:"note"`
}

// usableModelRow is one row of that answer. The model field is the name a
// person reads (the label, the wire id when no listing carries one); efforts
// are the thinking levels the row can run at and default_effort the one it
// runs at by default; the flags name the conversation's own row and the row
// an approved hand-off pinned.
type usableModelRow struct {
	ID            string   `json:"id"`
	Provider      string   `json:"provider"`
	Model         string   `json:"model"`
	Efforts       []string `json:"efforts"`
	DefaultEffort string   `json:"default_effort"`
	Current       bool     `json:"current"`
	HandedOff     bool     `json:"handed_off"`
}

// readUsableModels reads a list_usable_models card: one line per model,
// "model (provider) — thinking: levels (default d)", with " (current)" /
// " (handed off)" naming the rows those facts belong to. The raw JSON never
// reaches a card. A replayed old-session row (endpoint, no efforts) reads as
// its bare "model (provider)" — the new struct simply ignores the fields it
// no longer knows.
func readUsableModels(content string) (ReadableAnswer, bool) {
	for _, candidate := range toolAnswerCandidates(content) {
		var raw usableModelsAnswer
		if json.Unmarshal([]byte(candidate), &raw) != nil {
			continue
		}
		if raw.Models == nil && strings.TrimSpace(raw.Note) == "" {
			continue
		}
		var lines []string
		var models []ReadableModel
		for _, row := range raw.Models {
			line := fmt.Sprintf("%s (%s)", strings.TrimSpace(row.Model), strings.TrimSpace(row.Provider))
			if len(row.Efforts) > 0 {
				line += " — thinking: " + strings.Join(row.Efforts, ", ")
				if strings.TrimSpace(row.DefaultEffort) != "" {
					line += " (default " + strings.TrimSpace(row.DefaultEffort) + ")"
				}
			}
			if row.Current {
				line += " (current)"
			}
			if row.HandedOff {
				line += " (handed off)"
			}
			lines = append(lines, line)
			models = append(models, ReadableModel{
				Provider:      strings.TrimSpace(row.Provider),
				Model:         strings.TrimSpace(row.Model),
				Efforts:       row.Efforts,
				DefaultEffort: strings.TrimSpace(row.DefaultEffort),
				Current:       row.Current,
				HandedOff:     row.HandedOff,
			})
		}
		return ReadableAnswer{Text: strings.Join(lines, "\n"), Note: strings.TrimSpace(raw.Note), Models: models}, true
	}
	return ReadableAnswer{}, false
}

// FormatUsableModelsMarkdown is list_usable_models' answer as the TUI card's
// Markdown source: one bold heading per provider in first-seen order, one
// bullet per model under it — the label a person reads, its thinking levels
// and default, and the current/handed-off marks. The row id is the LLM's
// dispatch argument, never a person's reading, so it never appears here
// (owner 2026-11-20). ok is false for content that is not this answer.
func FormatUsableModelsMarkdown(body string) (string, bool) {
	for _, candidate := range toolAnswerCandidates(body) {
		var raw usableModelsAnswer
		if json.Unmarshal([]byte(candidate), &raw) != nil {
			continue
		}
		if raw.Models == nil && strings.TrimSpace(raw.Note) == "" {
			continue
		}
		if len(raw.Models) == 0 {
			note := strings.TrimSpace(raw.Note)
			if note == "" {
				return "", false
			}
			return note, true
		}
		var groups []string
		seen := map[string]int{}
		for _, row := range raw.Models {
			provider := strings.TrimSpace(row.Provider)
			idx, ok := seen[provider]
			if !ok {
				idx = len(groups)
				seen[provider] = idx
				groups = append(groups, "**"+provider+"**")
			}
			bullet := "- " + strings.TrimSpace(row.Model)
			if len(row.Efforts) > 0 {
				bullet += " — thinking: " + strings.Join(row.Efforts, ", ")
				if def := strings.TrimSpace(row.DefaultEffort); def != "" {
					bullet += " (default " + def + ")"
				}
			}
			if row.Current {
				bullet += " *(current)*"
			}
			if row.HandedOff {
				bullet += " *(handed off)*"
			}
			groups[idx] += "\n" + bullet
		}
		return strings.Join(groups, "\n\n"), true
	}
	return "", false
}

// peerRosterAnswer is peer_list's answer as pkg/run writes it: the caller's
// own name, the agents it can address, and the note an empty roster carries.
type peerRosterAnswer struct {
	Agents []peerRosterAgent `json:"agents"`
	Note   string            `json:"note"`
}

// peerRosterAgent is one row of that answer.
type peerRosterAgent struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Task      string `json:"task"`
	Ref       string `json:"ref"`
	Cwd       string `json:"cwd"`
	SameTree  bool   `json:"same_tree"`
	ActiveAgo string `json:"active_ago"`
}

// readPeerRoster reads a peer_list card's roster. An answer always carries its
// agents array, even an empty one, or else the note that says why nobody is in
// it; anything else is not a roster.
func readPeerRoster(content string) (ReadableAnswer, bool) {
	for _, candidate := range toolAnswerCandidates(content) {
		var raw peerRosterAnswer
		if json.Unmarshal([]byte(candidate), &raw) != nil {
			continue
		}
		if raw.Agents == nil && strings.TrimSpace(raw.Note) == "" {
			continue
		}
		answer := ReadableAnswer{Note: strings.TrimSpace(raw.Note)}
		for _, agent := range raw.Agents {
			peer := ReadablePeer{
				Name:      strings.TrimSpace(agent.Name),
				Ref:       strings.TrimSpace(agent.Ref),
				Kind:      strings.TrimSpace(agent.Kind),
				Status:    strings.TrimSpace(agent.Status),
				Task:      strings.TrimSpace(agent.Task),
				Cwd:       strings.TrimSpace(agent.Cwd),
				SameTree:  agent.SameTree,
				ActiveAgo: strings.TrimSpace(agent.ActiveAgo),
			}
			peer.Display, peer.Short, peer.Own = peerDisplayName(peer)
			answer.Peers = append(answer.Peers, peer)
		}
		return answer, true
	}
	return ReadableAnswer{}, false
}

// peerSendAnswer is peer_send's answer as pkg/run writes it: what became of the
// message, where it went, and the recipient's own status when it left this
// process.
type peerSendAnswer struct {
	Status     string `json:"status"`
	To         string `json:"to"`
	PeerStatus string `json:"peer_status"`
	Hint       string `json:"hint"`
}

// readPeerSend reads a peer_send card: the message the call carried, and the
// engine's answer about its delivery. The message alone is still the card when
// the answer cannot be read — a failed call draws its own error.
func readPeerSend(input map[string]any, body string) (ReadableAnswer, bool) {
	send := &ReadablePeerSend{Message: peerSendMessageText(input)}
	read := false
	for _, candidate := range toolAnswerCandidates(body) {
		var raw peerSendAnswer
		if json.Unmarshal([]byte(candidate), &raw) != nil {
			continue
		}
		if raw.Status == "" && raw.To == "" && raw.Hint == "" {
			continue
		}
		send.Status = strings.TrimSpace(raw.Status)
		send.To = strings.TrimSpace(raw.To)
		send.PeerStatus = strings.TrimSpace(raw.PeerStatus)
		send.Hint = strings.TrimSpace(raw.Hint)
		read = true
		break
	}
	if !read && send.Message == "" {
		return ReadableAnswer{}, false
	}
	return ReadableAnswer{Send: send}, true
}

// peerSendMessageText is the message a peer_send call carried, as the engine
// sent it: trimmed, with its own line breaks. The answer is what this call did;
// the message is the call's input.
func peerSendMessageText(input map[string]any) string {
	message, _ := input["message"].(string)
	return strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n"))
}

// peerDisplayName is what a card calls one agent of a roster: this
// conversation's own subagent by its type, with the short key that tells it
// from its siblings — the name it is addressed by is a uuid — and every other
// agent by the name peer_send takes, with its ref when two share it.
func peerDisplayName(peer ReadablePeer) (display, short string, own bool) {
	name := strings.TrimSpace(peer.Name)
	if IsAgentRosterKey(name) {
		short = ShortAgentID(name)
		display = strings.TrimSpace(peer.Kind)
		if display == "" {
			display = short
			short = ""
		}
		if display == "" {
			display = name
		}
		return display, short, true
	}
	if ref := strings.TrimSpace(peer.Ref); ref != "" {
		return name + " [" + ref + "]", "", false
	}
	return name, "", false
}

// IsAgentRosterKey reports whether a peer_list name is one of this
// conversation's own agents rather than an agent of another process: a
// subagent's roster key is its task id ("subagent-…"), a plan reviewer's its
// own prefix.
func IsAgentRosterKey(name string) bool {
	name = strings.TrimSpace(name)
	return strings.HasPrefix(name, "subagent-") || strings.HasPrefix(name, "plan-review-")
}

// ShortAgentID is the shortest piece of a roster key that still tells two
// agents apart: the first group of the uuid behind the "subagent-" prefix. The
// terminal's roster panel, the subagent view's footer and every card that names
// an agent use it, so an agent is called the same thing wherever it is named.
func ShortAgentID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "subagent-")
	id = strings.TrimPrefix(id, "plan-review-")
	if id == "" {
		return ""
	}
	if runes := []rune(id); len(runes) > 4 {
		return string(runes[:4])
	}
	return id
}

// GenericOutputText is the text inside a content that is nothing but the
// generic formatter's "output:" block carrying {"output": "<text>"}: what the
// tool answered, as the model read it.
func GenericOutputText(content string) (string, bool) {
	answer, ok := genericOutputAnswer(strings.TrimSpace(content))
	if !ok {
		return "", false
	}
	text, isText := answer.(string)
	return text, isText
}

// ReadableJSONLines writes a call's JSON arguments as the "Field: value"
// lines ReadableAnswer.String writes an answer with. The fields are in key
// order — the order the page's approval facts list them in — so one call
// reads the same on every surface however the model happened to order them.
// A value that does not parse has no readable line, and gives none.
func ReadableJSONLines(raw string) []string {
	value, ok := decodeOrderedJSON(strings.TrimSpace(raw))
	if !ok {
		return nil
	}
	rows := readableRows(sortedPayload(value), 0)
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.line())
	}
	return lines
}

// sortedPayload is a decoded value with every object's fields in key order.
func sortedPayload(value any) any {
	switch v := value.(type) {
	case payloadObject:
		sorted := make(payloadObject, len(v))
		for i, field := range v {
			sorted[i] = payloadField{key: field.key, value: sortedPayload(field.value)}
		}
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].key < sorted[j].key })
		return sorted
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = sortedPayload(item)
		}
		return items
	default:
		return value
	}
}

// payloadField is one field of a JSON object, in the order the answer wrote it.
type payloadField struct {
	key   string
	value any
}

// payloadObject is a JSON object that keeps its field order: an answer's
// fields read in the order its author put them, which a Go map would lose.
type payloadObject []payloadField

// payloadTagField matches one <tag>value</tag> field at the start of a record.
var payloadTagField = regexp.MustCompile(`(?s)^<([a-z][a-z0-9_]*)>(.*?)</([a-z][a-z0-9_]*)>`)

// isJSONDocument reports whether text looks like one JSON object or array.
func isJSONDocument(text string) bool {
	return (strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}")) ||
		(strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]"))
}

// genericOutputAnswer is the answer inside a content that is nothing but the
// generic formatter's "output:" block: the text its {"output": …} envelope
// carries, or the data the block holds when it is not that envelope.
func genericOutputAnswer(content string) (any, bool) {
	body, ok := genericOutputBlock(content)
	if !ok {
		return nil, false
	}
	value, ok := decodeOrderedJSON(body)
	if !ok {
		return nil, false
	}
	if object, isObject := value.(payloadObject); isObject && len(object) == 1 && object[0].key == "output" {
		return object[0].value, true
	}
	return value, true
}

// genericOutputBlock is the fenced body of a content that is nothing but the
// generic formatter's "output:" label and the block under it.
func genericOutputBlock(content string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	i := 0
	next := func() (string, bool) {
		for ; i < len(lines); i++ {
			if line := strings.TrimSpace(lines[i]); line != "" {
				i++
				return line, true
			}
		}
		return "", false
	}
	if label, ok := next(); !ok || !strings.EqualFold(label, "output:") {
		return "", false
	}
	if fence, ok := next(); !ok || !strings.HasPrefix(fence, "```") {
		return "", false
	}
	start := i
	for ; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
			body := strings.Join(lines[start:i], "\n")
			i++
			if _, more := next(); more {
				return "", false
			}
			return body, true
		}
	}
	return "", false
}

// leadingJSONObject splits a text that opens with a JSON object and goes on
// in prose into the object and the prose after it. ok is false for a text
// that is not exactly that.
func leadingJSONObject(text string) (payloadObject, string, bool) {
	if !strings.HasPrefix(text, "{") {
		return nil, "", false
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	value, err := decodeOrderedValue(dec)
	if err != nil {
		return nil, "", false
	}
	object, ok := value.(payloadObject)
	rest := strings.TrimSpace(text[dec.InputOffset():])
	if !ok || len(object) == 0 || rest == "" {
		return nil, "", false
	}
	return object, rest, true
}

// tagRecordAnswer reads a record made of <tag>value</tag> fields and nothing
// else — at least two of them, so a body that merely opens with a tag is not
// taken for one.
func tagRecordAnswer(content string) (payloadObject, bool) {
	var record payloadObject
	for rest := strings.TrimSpace(content); rest != ""; {
		m := payloadTagField.FindStringSubmatch(rest)
		if m == nil || m[1] != m[3] {
			return nil, false
		}
		record = append(record, payloadField{key: m[1], value: strings.Trim(m[2], "\r\n")})
		rest = strings.TrimSpace(rest[len(m[0]):])
	}
	return record, len(record) >= 2
}

// decodeOrderedJSON decodes exactly one JSON document into payloadObject,
// []any and scalars (string, json.Number, bool, nil).
func decodeOrderedJSON(text string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	value, err := decodeOrderedValue(dec)
	if err != nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

func decodeOrderedValue(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return token, nil
	}
	switch delim {
	case '{':
		object := payloadObject{}
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := keyToken.(string)
			value, err := decodeOrderedValue(dec)
			if err != nil {
				return nil, err
			}
			object = append(object, payloadField{key: key, value: value})
		}
		_, err := dec.Token()
		return object, err
	case '[':
		list := []any{}
		for dec.More() {
			value, err := decodeOrderedValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err := dec.Token()
		return list, err
	default:
		return nil, fmt.Errorf("unexpected %q", delim)
	}
}

// readableRows writes a decoded value as rows at depth: one field per row, a
// nested object under its field, a list of scalars as one comma row, a list of
// anything else as bulleted items whose further rows sit under the text after
// the bullet, a multi-line string with its own line breaks.
func readableRows(value any, depth int) []ReadableRow {
	switch v := value.(type) {
	case payloadObject:
		rows := make([]ReadableRow, 0, len(v))
		for _, field := range v {
			rows = append(rows, readableFieldRows(readableFieldLabel(field.key), field.value, depth)...)
		}
		return rows
	case []any:
		rows := make([]ReadableRow, 0, len(v))
		for _, item := range v {
			block := readableRows(item, depth)
			if len(block) == 0 {
				continue
			}
			block[0].Bullet = true
			for i := 1; i < len(block); i++ {
				block[i].Depth++
			}
			rows = append(rows, block...)
		}
		return rows
	case string:
		return readableStringRows(v, depth)
	default:
		return []ReadableRow{{Depth: depth, Value: readableScalarText(v)}}
	}
}

func readableFieldRows(label string, value any, depth int) []ReadableRow {
	switch v := value.(type) {
	case payloadObject:
		if len(v) == 0 {
			return []ReadableRow{{Depth: depth, Label: label, Value: "(none)"}}
		}
		return append([]ReadableRow{{Depth: depth, Label: label}}, readableRows(v, depth+1)...)
	case []any:
		// An empty list says the same thing an empty object does: there is
		// nothing in it. Without this the label printed with no value at all,
		// which reads as a value the surface failed to draw.
		if len(v) == 0 {
			return []ReadableRow{{Depth: depth, Label: label, Value: "(none)"}}
		}
		if scalars, ok := readableScalarList(v); ok {
			return []ReadableRow{{Depth: depth, Label: label, Value: strings.Join(scalars, ", ")}}
		}
		return append([]ReadableRow{{Depth: depth, Label: label}}, readableRows(v, depth+1)...)
	case string:
		rows := readableStringRows(v, depth)
		rows[0].Label = label
		return rows
	default:
		return []ReadableRow{{Depth: depth, Label: label, Value: readableScalarText(v)}}
	}
}

// readableStringRows keeps a value's own line breaks, so a multi-line prompt
// reads as prose instead of an escaped one-liner.
func readableStringRows(text string, depth int) []ReadableRow {
	if strings.TrimSpace(text) == "" {
		return []ReadableRow{{Depth: depth, Value: "(empty)"}}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	rows := make([]ReadableRow, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			rows = append(rows, ReadableRow{Depth: depth, Value: line})
			continue
		}
		rows = append(rows, ReadableRow{Depth: depth + 1, Value: line})
	}
	return rows
}

func readableScalarList(items []any) ([]string, bool) {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		switch item.(type) {
		case payloadObject, []any:
			return nil, false
		}
		parts = append(parts, readableScalarText(item))
	}
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
}

func readableScalarText(value any) string {
	if value == nil {
		return "(none)"
	}
	return fmt.Sprint(value) // json.Number (UseNumber) keeps 1048576 as "1048576", never 1.048576e+06
}

// readableFieldLabel writes a field's key as words with a capital: snake_case
// and camelCase alike, so "resumedAgentId" reads "Resumed agent id" and
// "task_id" reads "Task id".
func readableFieldLabel(key string) string {
	runes := []rune(strings.TrimSpace(key))
	var b strings.Builder
	for i, r := range runes {
		if r == '_' {
			b.WriteRune(' ')
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteRune(' ')
				r = unicode.ToLower(r)
			}
		}
		b.WriteRune(r)
	}
	label := strings.Join(strings.Fields(b.String()), " ")
	if label == "" {
		return "Value"
	}
	labelRunes := []rune(label)
	labelRunes[0] = unicode.ToUpper(labelRunes[0])
	return string(labelRunes)
}

// The facts-first card renderer the surfaces consume through their process
// environment (plan 521C): the tool.StepCardViews implementation the
// composition root wires onto pkg/process's Environment. Every card body in
// this package is laid out from the CardFacts document (plan 521E): the facts
// are the card's data, and this layer owns its wording and Markdown layout.
package cardview

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// stoppedCallDisplayBody is what a call the user stopped says as its card
// body. The executor's own error for an interrupted call is Go plumbing
// ("tool shell: context canceled"); the reader needs to know the call ended
// early because the run was stopped.
const stoppedCallDisplayBody = "You stopped this call before it finished."

// StepCards renders tool cards from facts. It holds no state: every call
// derives its pieces from the arguments, so one value serves every session,
// run and surface a process hosts, and the composition edge injects it as a
// plain literal.
type StepCards struct{}

// StepBody is the interface's name for StepBody. The method form is what a
// consumer holding the tool.StepCardViews port calls; the function form is
// what a surface with the package-local facts document calls directly.
func (StepCards) StepBody(factsJSON json.RawMessage, evt tool.StepEvent, maxBytes int) string {
	return StepBody(factsJSON, evt, maxBytes)
}

// ToolStepNotification renders one tool step's user notification. The
// visibility gates, the title, the type and the transcript role are the
// engine's own policy — tool.BuildToolStepNotification — so a notification
// with facts and one without are delivered or dropped by the same rules.
// The body renders from the step's facts (StepBody), and the facts ride beside
// the prose on both the input and the result.
func (StepCards) ToolStepNotification(sessionID, runID, channel string, evt tool.StepEvent) (tool.RenderedNotification, bool) {
	rendered, ok := tool.BuildToolStepNotification(sessionID, runID, channel, evt)
	if !ok {
		return tool.RenderedNotification{}, false
	}
	body := StepBody(rendered.Facts, evt, tool.DefaultMaxFormattedBody)
	if strings.TrimSpace(body) == "" {
		if strings.EqualFold(strings.TrimSpace(evt.ToolName), "skill") && strings.TrimSpace(evt.Error) == "" {
			return tool.RenderedNotification{}, false
		}
		body = strings.TrimSpace(evt.Error)
	}
	rendered.DisplayBody = body
	rendered.Input.Message = body
	return rendered, true
}

// StepBody renders a settled step's display body from its facts document.
// A missing, malformed or unknown-version document draws no body: history is
// not decoded (owner ruling 2026-12-16, plan 521E). The event supplies only
// the raw output map a generic-layout tool carries; every formatter family
// renders from the facts.
func StepBody(factsJSON json.RawMessage, evt tool.StepEvent, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = tool.DefaultMaxFormattedBody
	}
	facts, ok := tool.ParseCardFacts(factsJSON)
	if !ok {
		return ""
	}
	return strings.TrimSpace(stepBody(facts, evt, maxBytes))
}

func stepBody(f tool.CardFacts, evt tool.StepEvent, maxBytes int) string {
	name := strings.ToLower(strings.TrimSpace(f.Tool))
	if name == "" {
		return ""
	}
	status := strings.ToLower(strings.TrimSpace(f.Status))
	if status == "running" || status == "awaiting approval" || status == "not_run" {
		return ""
	}
	// A tool whose own answer names its refusal completes (a policy-denied
	// request_permissions) instead of being refused; its card is the policy
	// card below, never a refusal sentence.
	policyDenied := name == "request_permissions" && f.Result != nil && f.Result.Permissions != nil
	if status == "denied" && !policyDenied {
		return deniedBody(f)
	}
	if status == "canceled" {
		return stoppedCallDisplayBody
	}
	if f.Result == nil {
		return ""
	}
	// A skill load speaks through its source line; a failed one appends the
	// raw error.
	if meta := f.Result.Meta; meta != nil && strings.EqualFold(strings.TrimSpace(meta.Category), "skill") {
		if path := skillLoadPath(f); path != "" {
			if errText := strings.TrimSpace(f.ErrorText); errText != "" {
				return clampBody("Failed to load from "+path+"\n"+errText, maxBytes)
			}
			if status == "completed" || status == "failed" {
				return clampBody("Loaded from "+path, maxBytes)
			}
		}
	}
	if errText := strings.TrimSpace(f.ErrorText); errText != "" {
		body := "**error** (" + strings.TrimSpace(f.Tool) + ")\n\n```\n" + errText + "\n```"
		return clampBody(body, maxBytes)
	}
	switch strings.TrimSpace(name) {
	case "read_file":
		return formatReadFile(f, maxBytes)
	case "write_file", "edit_file":
		return formatFileChange(f, maxBytes)
	case "shell":
		return formatShell(f, maxBytes)
	case "web_fetch":
		return formatWebFetch(f, maxBytes)
	case "web_search":
		return formatWebSearch(f, maxBytes)
	case "subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list":
		return formatSubagentCall(f, maxBytes)
	case "intermediate_tool":
		if body, ok := formatNotes(f, maxBytes); ok {
			return body
		}
		return genericBody(f, evt, maxBytes)
	case "present_files":
		return formatPresentFiles(f, maxBytes)
	case "exit_plan_mode":
		return formatExitPlanMode(f, evt, maxBytes)
	case "user_interaction":
		if body, ok := formatUserInteraction(f, maxBytes); ok {
			return body
		}
		return genericBody(f, evt, maxBytes)
	case "request_permissions":
		return formatRequestPermissions(f, maxBytes)
	case "retrieve_output":
		return formatRetrieveOutput(f, maxBytes)
	case "lsp":
		return formatLSP(f, maxBytes)
	case "memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note":
		return formatMemory(f, maxBytes)
	case "skill_publish":
		return formatSkillPublish(f, maxBytes)
	case "browser", "browser_act", "browser_evaluate":
		return formatBrowser(f, maxBytes)
	}
	return genericBody(f, evt, maxBytes)
}

func skillLoadPath(f tool.CardFacts) string {
	if f.Result != nil && f.Result.Skill != nil && strings.TrimSpace(f.Result.Skill.Path) != "" {
		return strings.TrimSpace(f.Result.Skill.Path)
	}
	if f.Result != nil && f.Result.Meta != nil {
		return strings.TrimSpace(f.Result.Meta.SkillPath)
	}
	return ""
}

// deniedBody is the one sentence a refused tool call shows as its card body.
func deniedBody(f tool.CardFacts) string {
	switch strings.ToLower(strings.TrimSpace(f.Tool)) {
	case "exit_plan_mode":
		if feedback := strings.TrimSpace(f.DenyFeedback); feedback != "" {
			return feedback
		}
		return "(no output)"
	case "request_permissions":
		return "The user did not approve the requested permissions"
	case "user_interaction":
		return declinedAskBody(f)
	default:
		return ""
	}
}

// declinedAskBody is the body of a question call the person declined to
// answer: one line per question — the question, then the options it offered.
func declinedAskBody(f tool.CardFacts) string {
	if f.Result == nil || f.Result.Ask == nil || len(f.Result.Ask.Questions) == 0 {
		return ""
	}
	lines := make([]string, 0, len(f.Result.Ask.Questions))
	for _, q := range f.Result.Ask.Questions {
		text := strings.TrimSpace(q.Question)
		if text == "" {
			text = strings.TrimSpace(q.Header)
		}
		line := text
		labels := make([]string, 0, len(q.Options))
		for _, opt := range q.Options {
			if label := strings.TrimSpace(opt); label != "" {
				labels = append(labels, label)
			}
		}
		if len(labels) > 0 {
			line += " (" + strings.Join(labels, " / ") + ")"
		}
		lines = append(lines, line)
	}
	return clampBody(strings.Join(lines, "\n"), tool.DefaultMaxFormattedBody)
}

// ---- File family ----

func formatReadFile(f tool.CardFacts, maxBytes int) string {
	file := f.Result.File
	meta := f.Result.Meta
	pathHint := ""
	if file != nil {
		pathHint = strings.TrimSpace(file.Path)
	}
	if meta != nil && strings.EqualFold(strings.TrimSpace(meta.PreviewKind), "image") {
		path := strings.TrimSpace(meta.PreviewPath)
		if path == "" {
			path = pathHint
		}
		line := fmt.Sprintf("path: `%s` image %dx%d %s", path, meta.PreviewWidth, meta.PreviewHeight, formatBytes(meta.PreviewBytes))
		if meta.PreviewScaled {
			line += " scaled"
		}
		return clampBody(line, maxBytes)
	}
	lang := "text"
	if pathHint != "" {
		lang = chromaLangFromPath(pathHint)
	}
	body := ""
	if file != nil {
		body = file.Content
	}
	if strings.TrimSpace(body) == "" {
		sb := strings.Builder{}
		sb.WriteString("_(no file body in step payload)_\n\n")
		if pathHint != "" {
			sb.WriteString("path: `" + pathHint + "`\n\n")
		}
		return clampBody(sb.String(), maxBytes)
	}
	out := fmt.Sprintf("path: `%s`\n\n```%s\n%s\n```", pathHint, lang, body)
	return clampBody(out, maxBytes)
}

func formatFileChange(f tool.CardFacts, maxBytes int) string {
	file := f.Result.File
	if file != nil && file.NoOp {
		return ""
	}
	var sb strings.Builder
	if file != nil && file.Diff != nil {
		sb.WriteString(turnDiffSectionFromFacts(file.Diff))
		sb.WriteString("\n\n")
	}
	if section := lspDiagnosticsSection(f.Result.Diagnostics); section != "" {
		sb.WriteString(section)
		sb.WriteString("\n\n")
	}
	if sb.Len() == 0 && file != nil && file.Rest != nil {
		sb.WriteString(file.Rest.String())
		sb.WriteString("\n\n")
	}
	return clampBody(strings.TrimRight(sb.String(), "\n"), maxBytes)
}

func turnDiffSectionFromFacts(diff *tool.FileDiff) string {
	if diff == nil {
		return ""
	}
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("turn diff: `%s` (+%d/-%d)", diff.Path, diff.Added, diff.Deleted))
	if strings.TrimSpace(diff.UnifiedDiff) != "" {
		fence := fenceFor(diff.UnifiedDiff)
		sb.WriteString("\n\n")
		sb.WriteString(fence)
		sb.WriteString("diff\n")
		sb.WriteString(diff.UnifiedDiff)
		if !strings.HasSuffix(diff.UnifiedDiff, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString(fence)
	}
	return sb.String()
}

func turnDiffSectionFromGeneric(diff *tool.CardFactsTurnDiff) string {
	if diff == nil {
		return ""
	}
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("turn diff: `%s` (+%d/-%d)", diff.Path, diff.Added, diff.Deleted))
	if strings.TrimSpace(diff.UnifiedDiff) != "" {
		fence := fenceFor(diff.UnifiedDiff)
		sb.WriteString("\n\n")
		sb.WriteString(fence)
		sb.WriteString("diff\n")
		sb.WriteString(diff.UnifiedDiff)
		if !strings.HasSuffix(diff.UnifiedDiff, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString(fence)
	}
	return sb.String()
}

func lspDiagnosticsSection(d *tool.CardFactsDiagnostics) string {
	if d == nil || (d.New == 0 && len(d.PendingFiles) == 0) {
		return ""
	}
	sb := strings.Builder{}
	if d.New == 0 {
		sb.WriteString("lsp diagnostics: pending")
	} else {
		fileWord := "files"
		if d.Files == 1 {
			fileWord = "file"
		}
		fmt.Fprintf(&sb, "lsp diagnostics: %d new in %d %s", d.New, d.Files, fileWord)
	}
	sb.WriteString("\n\n```text\n")
	lastPath := ""
	for _, item := range d.Items {
		if item.Path != lastPath {
			sb.WriteString(item.Path)
			sb.WriteString("\n")
			lastPath = item.Path
		}
		sb.WriteString(lspDiagnosticItemLine(item))
		sb.WriteString("\n")
	}
	for _, path := range d.PendingFiles {
		fmt.Fprintf(&sb, "diagnostics for %s are still being computed and will follow\n", path)
	}
	sb.WriteString("```")
	return sb.String()
}

func lspDiagnosticItemLine(item tool.CardFactsDiagnostic) string {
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

// ---- Shell family ----

func formatShell(f tool.CardFacts, maxBytes int) string {
	sb := strings.Builder{}
	sb.WriteString("**shell**\n\n")
	card := f.Result.Shell
	applyPatch := card != nil && card.ApplyPatch
	if meta := f.Result.Meta; meta != nil && len(meta.Input) > 0 && !applyPatch {
		if b, err := json.MarshalIndent(meta.Input, "", "  "); err == nil {
			sb.WriteString("input:\n\n```json\n")
			sb.WriteString(string(b))
			sb.WriteString("\n```\n\n")
		}
	}
	if card != nil {
		stdout := trimBlankEdgeLines(card.Stdout)
		stderr := trimBlankEdgeLines(card.Stderr)
		if stdout != "" {
			fence := fenceFor(stdout)
			sb.WriteString("stdout:\n\n")
			sb.WriteString(fence)
			sb.WriteString(shellOutputLang(f, stdout))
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
		if note := shellOmittedBytesNote(card); note != "" {
			sb.WriteString(note)
			sb.WriteString("\n\n")
		}
		if len(card.Files) > 0 || len(card.Notes) > 0 {
			budget := maxBytes - sb.Len() - 4096
			if budget <= 0 {
				budget = 1
			}
			if section := shellFilesMarkdown(card, budget); section != "" {
				sb.WriteString(section)
				sb.WriteString("\n\n")
			}
		}
		if len(card.OutputMeta) > 0 {
			if b, err := json.MarshalIndent(card.OutputMeta, "", "  "); err == nil {
				sb.WriteString("output:\n\n```json\n")
				sb.WriteString(string(b))
				sb.WriteString("\n```")
			}
		}
	}
	if diag := lspDiagnosticsSection(f.Result.Diagnostics); diag != "" {
		sb.WriteString("\n\n")
		sb.WriteString(diag)
	}
	return clampBody(sb.String(), maxBytes)
}

func shellOutputLang(f tool.CardFacts, stdout string) string {
	command := ""
	if f.Result.Meta != nil {
		command = strings.ToLower(strings.TrimSpace(stringFromAny(f.Result.Meta.Input["command"])))
	}
	text := strings.TrimSpace(stdout)
	if strings.HasPrefix(text, "diff --git ") ||
		strings.HasPrefix(text, "--- ") ||
		strings.HasPrefix(command, "git diff") {
		return "diff"
	}
	return "text"
}

func shellOmittedBytesNote(card *tool.ShellCard) string {
	var parts []string
	hasStreamOmitted := false
	if card.StdoutOmittedBytes > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stdout omitted %d bytes", card.StdoutOmittedBytes))
	}
	if card.StderrOmittedBytes > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stderr omitted %d bytes", card.StderrOmittedBytes))
	}
	if card.OmittedBytes > 0 && !hasStreamOmitted {
		parts = append(parts, fmt.Sprintf("output omitted %d bytes", card.OmittedBytes))
	}
	if len(parts) == 0 {
		return ""
	}
	note := "preview truncated: " + strings.Join(parts, "; ")
	if fullPath := strings.TrimSpace(card.FullPath); fullPath != "" {
		note += fmt.Sprintf(" (full output: `%s`)", fullPath)
	}
	return note
}

const (
	diffBlockMaxHunkLines = 400
	diffBlockMaxHunkChars = 64000
)

func diffHunkUsage(diff string) (lines, chars int) {
	started := false
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "@@") {
			started = true
			continue
		}
		if !started {
			continue
		}
		lines++
		chars += len(line)
	}
	return lines, chars
}

func shellFilesMarkdown(card *tool.ShellCard, budget int) string {
	var sections []string
	total := 0
	for _, f := range card.Files {
		header := fmt.Sprintf("%s `%s` (+%d -%d)", f.Verb, f.Path, f.Added, f.Deleted)
		section := header
		if diff := strings.TrimRight(f.UnifiedDiff, "\n"); diff != "" {
			hunkLines, hunkChars := diffHunkUsage(diff)
			if hunkLines <= diffBlockMaxHunkLines && hunkChars <= diffBlockMaxHunkChars {
				fence := "```"
				for strings.Contains(diff, fence) {
					fence += "`"
				}
				candidate := header + "\n\n" + fence + "diff\n" + diff + "\n" + fence
				sep := 0
				if len(sections) > 0 {
					sep = 2
				}
				if budget <= 0 || total+sep+len(candidate) <= budget {
					section = candidate
				}
			}
		}
		if len(sections) > 0 {
			total += 2
		}
		sections = append(sections, section)
		total += len(section)
	}
	for _, note := range card.Notes {
		if len(sections) > 0 {
			total += 2
		}
		sections = append(sections, note)
		total += len(note)
	}
	if len(sections) == 0 {
		return ""
	}
	return strings.Join(sections, "\n\n")
}

// ---- Web family ----

func formatWebFetch(f tool.CardFacts, maxBytes int) string {
	w := f.Result.Web
	if w == nil || !w.Parsed {
		return clampBody("Web fetch completed, but its content could not be displayed.", maxBytes)
	}
	return clampBody(w.Text, maxBytes)
}

func formatWebSearch(f tool.CardFacts, maxBytes int) string {
	w := f.Result.Web
	if w == nil || !w.Parsed {
		return clampBody("Web search completed, but its results could not be displayed.", maxBytes)
	}
	display := webSearchDisplay{Status: w.Status, Truncated: w.Truncated, Error: w.Error}
	for _, r := range w.Results {
		display.Results = append(display.Results, webSearchDisplayResult(r))
	}
	body := renderWebSearchDisplay(display)
	if strings.TrimSpace(body) == "" {
		body = "Web search completed, but its results could not be displayed."
	}
	return clampBody(body, maxBytes)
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

// ---- Subagent family ----

func formatSubagentCall(f tool.CardFacts, maxBytes int) string {
	meta := f.Result.Meta
	if meta == nil || meta.SubagentCall == nil || len(meta.SubagentCall.Tasks) == 0 {
		return ""
	}
	sb := strings.Builder{}
	for _, task := range meta.SubagentCall.Tasks {
		var line strings.Builder
		if icon := subagentTaskIcon(task.Status); icon != "" {
			line.WriteString(icon)
			line.WriteString(" ")
		}
		name := strings.TrimSpace(task.Title)
		if name == "" {
			name = strings.TrimSpace(task.Key)
		}
		line.WriteString(name)
		if t := strings.TrimSpace(task.AgentType); t != "" {
			line.WriteString(" ")
			line.WriteString(t)
		}
		if phrase := subagentTaskStatusPhrase(task.Status, task.StopRequested, task.TimedOut); phrase != "" {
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

func subagentTaskStatusPhrase(status string, stopRequested, timedOut bool) string {
	if stopRequested {
		return "stop requested"
	}
	if timedOut {
		return "still running when the wait ended"
	}
	switch status {
	case "waiting", "running", "done", "failed", "cancelled", "skipped":
		return status
	default:
		return ""
	}
}

func subagentElapsedLabel(startedAt, finishedAt int64) string {
	if startedAt <= 0 || finishedAt <= 0 {
		return ""
	}
	return tool.FormatCardDuration(time.Duration(finishedAt-startedAt) * time.Second)
}

// ---- Notes, plan mode, ask, permissions ----

func formatNotes(f tool.CardFacts, maxBytes int) (string, bool) {
	notes := f.Result.Notes
	if notes == nil {
		return "", false
	}
	action := strings.ToLower(strings.TrimSpace(notes.Action))
	switch action {
	case "", "append":
		if txt := trimBlankEdgeLines(notes.Text); txt != "" {
			return txt, true
		}
		return "", true
	case "read":
		content := trimBlankEdgeLines(notes.Text)
		if content == "" {
			return "No saved notes available.", true
		}
		return clampBody(content, maxBytes), true
	case "clear":
		return clampBody("Cleared intermediate notes.", maxBytes), true
	default:
		return "", false
	}
}

func formatPresentFiles(f tool.CardFacts, maxBytes int) string {
	meta := f.Result.Meta
	var lines []string
	if meta != nil {
		for _, d := range meta.Deliverables {
			label := strings.TrimSpace(d.Title)
			if label == "" || label == strings.TrimSpace(d.Name) {
				label = strings.TrimSpace(d.Name)
			}
			rel := strings.TrimSpace(d.RelPath)
			if label == "" || rel == "" {
				continue
			}
			lines = append(lines, fmt.Sprintf("- **%s** %s %s `%s`", label, d.Kind, tool.HumanSize(d.Size), rel))
		}
	}
	if len(lines) == 0 {
		return "Presented files."
	}
	return strings.Join(lines, "\n")
}

func formatExitPlanMode(f tool.CardFacts, evt tool.StepEvent, maxBytes int) string {
	if f.Result.GenericCard != nil && f.Result.Plan == nil {
		return genericBody(f, evt, maxBytes)
	}
	plan := f.Result.Plan
	if plan == nil {
		return ""
	}
	if plan.PlanOnly {
		return clampBody("Kept the plan as the deliverable: "+plan.PlanFile, maxBytes)
	}
	if strings.TrimSpace(plan.HandOffModel) != "" {
		return clampBody("Handed off to "+tool.ProviderModelDisplay(plan.HandOffProvider, plan.HandOffModel), maxBytes)
	}
	body := strings.TrimSpace(plan.Message)
	if body == "" {
		return ""
	}
	return clampBody(body, maxBytes)
}

type askDisplayEntry struct {
	label  string
	answer tool.CardFactsAskAnswer
}

func formatUserInteraction(f tool.CardFacts, maxBytes int) (string, bool) {
	ask := f.Result.Ask
	if ask == nil || !ask.Received {
		return "", false
	}
	byHeader := make(map[string]tool.CardFactsAskAnswer, len(ask.Answers))
	for _, a := range ask.Answers {
		key := strings.ToLower(strings.TrimSpace(a.Header))
		if key == "" {
			continue
		}
		if _, exists := byHeader[key]; !exists {
			byHeader[key] = a
		}
	}
	seen := make(map[string]bool, len(ask.Questions)+len(ask.Answers))
	entries := make([]askDisplayEntry, 0, len(ask.Questions)+len(ask.Answers))
	for _, q := range ask.Questions {
		key := strings.ToLower(strings.TrimSpace(q.Header))
		if seen[key] {
			continue
		}
		seen[key] = true
		label := strings.TrimSpace(q.Question)
		if label == "" {
			label = strings.TrimSpace(q.Header)
		}
		entries = append(entries, askDisplayEntry{label: label, answer: byHeader[key]})
	}
	for _, a := range ask.Answers {
		key := strings.ToLower(strings.TrimSpace(a.Header))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		entries = append(entries, askDisplayEntry{label: strings.TrimSpace(a.Header), answer: a})
	}
	if len(entries) == 0 {
		return "", false
	}
	var sb strings.Builder
	for i, entry := range entries {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(entry.label)
		answerCount := 0
		for _, selection := range entry.answer.Selections {
			if text := strings.TrimSpace(selection); text != "" {
				appendUserInteractionAnswer(&sb, text)
				answerCount++
			}
		}
		if text := strings.TrimSpace(entry.answer.Other); text != "" {
			appendUserInteractionAnswer(&sb, text)
			answerCount++
		}
		if answerCount == 0 {
			appendUserInteractionAnswer(&sb, "(no answer)")
		}
	}
	return clampBody(sb.String(), maxBytes), true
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

func formatRequestPermissions(f tool.CardFacts, maxBytes int) string {
	var sb strings.Builder
	sb.WriteString("**request_permissions**\n\n")
	detail := f.Result.Permissions
	var status, reason, scope string
	var profile any
	if detail != nil {
		status = strings.TrimSpace(detail.Status)
		reason = strings.TrimSpace(detail.Reason)
		scope = strings.TrimSpace(detail.Scope)
		if detail.Permissions != nil {
			profile = detail.Permissions
		}
	}
	if meta := f.Result.Meta; meta != nil {
		if agentReason := strings.TrimSpace(stringFromAny(meta.Input["reason"])); agentReason != "" {
			sb.WriteString("reason: ")
			sb.WriteString(agentReason)
			sb.WriteString("\n\n")
		}
	}
	if lines := tool.PermissionEntryLines(profile); lines != "" {
		sb.WriteString("requested:\n\n")
		sb.WriteString(lines)
		sb.WriteString("\n\n")
	}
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

func formatRetrieveOutput(f tool.CardFacts, maxBytes int) string {
	detail := f.Result.Retrieve
	if detail == nil {
		return ""
	}
	return clampBody(trimBlankEdgeLines(detail.Text), maxBytes)
}

func formatLSP(f tool.CardFacts, maxBytes int) string {
	detail := f.Result.LSP
	if detail == nil {
		return ""
	}
	body := trimBlankEdgeLines(detail.Text)
	if body == "" {
		return ""
	}
	return clampBody("```text\n"+body+"\n```", maxBytes)
}

func formatSkillPublish(f tool.CardFacts, maxBytes int) string {
	version := 0
	if f.Result.Skill != nil {
		version = f.Result.Skill.Version
	}
	if version <= 0 {
		return clampBody("Published. It takes effect in the next session.", maxBytes)
	}
	return clampBody(fmt.Sprintf("v%d published. It takes effect in the next session.", version), maxBytes)
}

// ---- Browser family ----

// formatBrowser renders a browser, browser_act or browser_evaluate step: what
// the agent did in the user's own browser, on which tab, which target and
// which site (plans 547/550).
func formatBrowser(f tool.CardFacts, maxBytes int) string {
	var b *tool.CardFactsBrowser
	if f.Result != nil {
		b = f.Result.Browser
	}
	if b == nil {
		return genericBody(f, tool.StepEvent{}, maxBytes)
	}
	lines := make([]string, 0, 5)
	if action := strings.TrimSpace(b.Action); action != "" {
		lines = append(lines, "Action: "+action)
	}
	if b.TabID > 0 {
		lines = append(lines, fmt.Sprintf("Tab: %d", b.TabID))
	}
	if target := strings.TrimSpace(b.Target); target != "" {
		lines = append(lines, "Target: "+target)
	}
	if site := strings.TrimSpace(b.Site); site != "" {
		lines = append(lines, "Site: "+site)
	}
	if expression := strings.TrimSpace(b.Expression); expression != "" {
		lines = append(lines, "Expression: "+expression)
	}
	if len(lines) == 0 {
		return genericBody(f, tool.StepEvent{}, maxBytes)
	}
	return clampBody(strings.Join(lines, "\n"), maxBytes)
}

// ---- Memory family ----

func formatMemory(f tool.CardFacts, maxBytes int) string {
	name := strings.ToLower(strings.TrimSpace(f.Tool))
	detail := f.Result.MemoryDetail
	if detail == nil {
		return genericBody(f, tool.StepEvent{}, maxBytes)
	}
	if name == "memories_add_ad_hoc_note" {
		if detail.Unreadable {
			return "Memory tool returned an unreadable note result."
		}
		if detail.MissingNote {
			return "Memory tool returned a note result without displayable content."
		}
		note := ""
		if f.Result.Memory != nil {
			note = f.Result.Memory.Text
		}
		if note == "" && f.Result.Meta != nil {
			note = stringFromAny(f.Result.Meta.Input["note"])
		}
		return clampBody(note, maxBytes)
	}
	if detail.Unreadable {
		switch name {
		case "memories_list":
			return "Memory tool returned an unreadable list result."
		case "memories_read":
			return "Memory tool returned an unreadable file result."
		case "memories_search":
			return "Memory tool returned an unreadable search result."
		default:
			return "Memory tool returned an unreadable result."
		}
	}
	switch name {
	case "memories_list":
		path := memoryDisplayPath(detail.Path)
		var sb strings.Builder
		fmt.Fprintf(&sb, "**Memories in %s**", markdownCode(path))
		if len(detail.Entries) == 0 {
			sb.WriteString("\n\nNo files or folders found.")
		} else {
			for _, entry := range detail.Entries {
				entryPath := strings.TrimSpace(entry.Path)
				label := "file"
				if strings.EqualFold(strings.TrimSpace(entry.EntryType), "directory") {
					label = "folder"
				}
				fmt.Fprintf(&sb, "\n\n- %s %s", markdownCode(entryPath), label)
			}
		}
		appendMemoryPagination(&sb, detail)
		return clampBody(sb.String(), maxBytes)
	case "memories_read":
		path := memoryDisplayPath(detail.Path)
		content := strings.TrimRight(detail.Content, "\n")
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s starting at line %d", markdownCode(path), detail.StartLine)
		if content == "" {
			sb.WriteString("\n\nThis file is empty.")
		} else {
			sb.WriteString("\n\n")
			sb.WriteString(content)
		}
		if detail.Truncated {
			sb.WriteString("\n\n_Only part of this file is shown. Read again with a narrower line range._")
		}
		return clampBody(sb.String(), maxBytes)
	case "memories_search":
		if len(detail.Matches) == 0 {
			return ""
		}
		allQueries := detail.Queries
		var sb strings.Builder
		for index, match := range detail.Matches {
			path := memoryDisplayPath(match.Path)
			hits := match.MatchedTerms
			if len(hits) == 0 {
				hits = match.MatchedQueries
			}
			if len(hits) == 0 {
				hits = allQueries
			}
			if index > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(markdownCode(path))
			if match.Line > 0 {
				fmt.Fprintf(&sb, " line %d", match.Line)
			}
			if content := strings.TrimRight(match.Content, "\n"); content != "" {
				sb.WriteString("\n\n")
				lines := strings.Split(content, "\n")
				for i, line := range lines {
					if i > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString("> ")
					sb.WriteString(emphasizeMatches(line, hits))
					if i < len(lines)-1 {
						sb.WriteString(markdownHardBreak)
					}
				}
			}
		}
		return clampBody(sb.String(), maxBytes)
	}
	return ""
}

func memoryDisplayPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "your memory store"
	}
	return path
}

func appendMemoryPagination(sb *strings.Builder, detail *tool.CardFactsMemory) {
	if sb == nil || detail == nil {
		return
	}
	if cursor := strings.TrimSpace(detail.NextCursor); cursor != "" {
		fmt.Fprintf(sb, "\n\n_More results are available. Continue with cursor %s._", markdownCode(cursor))
	} else if detail.Truncated {
		sb.WriteString("\n\n_More results are available. Continue with the next cursor._")
	}
}

func emphasizeMatches(line string, terms []string) string {
	ranges := tool.MemoryMatchRanges(line, terms)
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

const markdownHardBreak = "\\"

const markdownInlineSyntax = "\\`*_[]<&~|"

const markdownBlockSyntax = "#>-+="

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

// ---- Generic layout ----

func genericBody(f tool.CardFacts, evt tool.StepEvent, maxBytes int) string {
	g := f.Result.GenericCard
	if g == nil {
		// A facts document with no generic layout input renders its readable
		// answer text when it has one, and nothing otherwise.
		if f.Result.Generic != nil {
			if text := strings.TrimSpace(f.Result.Generic.String()); text != "" {
				return clampBody(text, maxBytes)
			}
		}
		return ""
	}
	var sb strings.Builder
	if section := turnDiffSectionFromGeneric(g.TurnDiff); section != "" {
		sb.WriteString(section)
		sb.WriteString("\n\n")
	}
	if section := lspDiagnosticsSection(f.Result.Diagnostics); section != "" {
		sb.WriteString(section)
		sb.WriteString("\n\n")
	}
	if preview := trimBlankEdgeLines(g.StdoutPreview); preview != "" {
		sb.WriteString("stdout preview:\n\n```text\n")
		sb.WriteString(preview)
		if !strings.HasSuffix(preview, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString("```\n\n")
	}
	if body := trimBlankEdgeLines(g.PreviewText); body != "" {
		sb.WriteString("result preview:\n\n```text\n")
		sb.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString("```\n\n")
	}
	if note := genericOmittedBytesNote(g); note != "" {
		sb.WriteString(note)
		sb.WriteString("\n\n")
	}
	if len(g.Output) > 0 {
		if b, err := json.MarshalIndent(g.Output, "", "  "); err == nil {
			sb.WriteString("output:\n\n```json\n")
			sb.WriteString(string(b))
			sb.WriteString("\n```")
		}
	}
	return clampBody(sb.String(), maxBytes)
}

func genericOmittedBytesNote(g *tool.CardFactsGeneric) string {
	var parts []string
	hasStreamOmitted := false
	if g.StdoutOmittedBytes > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stdout omitted %d bytes", g.StdoutOmittedBytes))
	}
	if g.StderrOmittedBytes > 0 {
		hasStreamOmitted = true
		parts = append(parts, fmt.Sprintf("stderr omitted %d bytes", g.StderrOmittedBytes))
	}
	if g.OmittedBytes > 0 && !hasStreamOmitted {
		parts = append(parts, fmt.Sprintf("output omitted %d bytes", g.OmittedBytes))
	}
	if len(parts) == 0 {
		return ""
	}
	note := "preview truncated: " + strings.Join(parts, "; ")
	if fullPath := strings.TrimSpace(g.FullPath); fullPath != "" {
		note += fmt.Sprintf(" (full output: `%s`)", fullPath)
	}
	return note
}

// ---- shared layout helpers ----

func clampBody(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	head := maxBytes - 80
	if head < 0 {
		head = 0
	}
	return s[:head] + "\n\n_(formatted body truncated for display)_\n"
}

func fenceFor(text string) string {
	longest := 3
	for _, line := range strings.Split(text, "\n") {
		if n := diffFenceLen(strings.TrimLeft(line, " \t")); n >= longest {
			longest = n + 1
		}
	}
	return strings.Repeat("`", longest)
}

func diffFenceLen(trimmed string) int {
	n := 0
	for n < len(trimmed) && trimmed[n] == '`' {
		n++
	}
	if n < 3 {
		return 0
	}
	return n
}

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

func chromaLangFromPath(p string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
	switch ext {
	case "go", "mod":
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

func formatBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func formatCountLabel(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

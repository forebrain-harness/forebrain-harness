package tui

import (
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// The wording of a tool card's header — "Read types.go lines 2-101", "Ran ls",
// "Saved notes" — is the engine's (tool.DisplayHeader), shared with the web: the
// terminal's words are the standard and every surface draws the same ones. This
// file only adapts the terminal's Frame to the engine's DisplayFrame.

// displayFrameOf is the engine's view of a tool frame.
func displayFrameOf(f Frame, summary string) tool.DisplayFrame {
	meta := f.ToolMeta
	if f.Kind != FrameTool {
		// A status belongs to tool frames only.
		meta.Status = ""
	}
	return tool.DisplayFrame{
		Title:    f.Title,
		Summary:  summary,
		Meta:     meta,
		Final:    f.Final,
		FilePath: f.FilePath,
		Content:  f.Content,
		Duration: f.Duration,
	}
}

// ToolDisplayHeader returns the Style A header text for a Frame, e.g. "Read types.go lines 2-101".
// Used by the viewport to build collapsed block headers.
func ToolDisplayHeader(f Frame, cwd string) string {
	if facts := factsFrameOf(f); facts != nil {
		action, target, suffix := factsDisplayParts(f, facts, f.Duration)
		var parts []string
		if action != "" {
			parts = append(parts, action)
		}
		if target != "" {
			parts = append(parts, target)
		}
		if suffix != "" {
			parts = append(parts, suffix)
		}
		return strings.Join(parts, " ")
	}
	return tool.DisplayHeader(displayFrameOf(f, strings.TrimSpace(f.Summary)), cwd)
}

// toolDisplayParts maps a Frame's tool title and summary to three user-facing
// parts: action (past/progressive verb), target (the thing acted on), and
// suffix (extra metadata like duration or exit status). A frame carrying card
// facts renders its head from the facts first (plan 521C, R2) — the same
// words the engine derived when the facts were built, with the duration word
// joined back exactly the way DisplayParts joins it — and falls back to the
// legacy derivation only for a card written without usable facts.
func toolDisplayParts(f Frame, summary string, cwd string) (action, target, suffix string) {
	if facts := factsFrameOf(f); facts != nil {
		return factsDisplayParts(f, facts, f.Duration)
	}
	return tool.DisplayParts(displayFrameOf(f, summary), cwd)
}

// factsFrameOf reads a tool frame's parsed facts. Only a tool card renders a
// head from facts; every other frame keeps its own derivation.
func factsFrameOf(f Frame) *tool.CardFacts {
	if f.Kind != FrameTool {
		return nil
	}
	return f.Facts
}

// factsDisplayParts joins a facts card's head: the action, target and suffix
// are the facts' own words, and the duration word — which the facts carry as
// a number, never as wording — is derived and joined back exactly the way
// DisplayParts joins it, so a facts-first head is the head the legacy
// derivation drew for the same call.
func factsDisplayParts(f Frame, facts *tool.CardFacts, elapsed time.Duration) (string, string, string) {
	action := strings.TrimSpace(facts.Action)
	target := strings.TrimSpace(facts.Target)
	suffix := strings.TrimSpace(facts.Suffix)
	status := strings.ToLower(strings.TrimSpace(facts.Status))
	running := status == "running"
	awaiting := status == "awaiting approval"
	failed := status == "failed"
	completed := status == "completed" || (status == "" && f.Final && !failed && status != "denied" && status != "canceled")
	var duration string
	if !running && !awaiting && status != "denied" && status != "canceled" && (failed || completed) {
		duration = tool.FormatCardDuration(elapsed)
	}
	if running && elapsed >= time.Second {
		duration = tool.FormatWorkingElapsed(elapsed)
	}
	if duration != "" {
		if suffix == "" {
			suffix = duration
		} else {
			suffix = suffix + " " + duration
		}
	}
	return action, target, suffix
}

// skillCardStatus reports which Skill card a frame renders as: "loading",
// "completed" or "failed", and "" when the frame is not a Skill card at all.
func skillCardStatus(f Frame) string {
	if f.Kind != FrameTool {
		return ""
	}
	return tool.SkillCardStatus(displayFrameOf(f, ""))
}

func filePathFromToolMeta(tm tool.ToolMeta) string { return tool.FilePathFromToolMeta(tm) }

func inputString(tm tool.ToolMeta, key string) string { return tool.InputString(tm, key) }

func failedActionPhrase(toolName string) string { return tool.FailedActionPhrase(toolName) }

func formatDuration(d time.Duration) string { return tool.FormatCardDuration(d) }

func formatWorkingElapsed(elapsed time.Duration) string { return tool.FormatWorkingElapsed(elapsed) }

func displayPath(absPath, cwd string) string { return tool.DisplayPath(absPath, cwd) }

func isMemoryQueryTool(title string) bool { return tool.IsMemoryQueryTool(title) }

func singleDisplayLine(s string) string { return tool.SingleDisplayLine(s) }

func truncateForDisplay(s string, maxLen int) string { return tool.TruncateForDisplay(s, maxLen) }

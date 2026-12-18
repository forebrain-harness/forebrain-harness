package event

import "strings"

// The outcome one plan_reviewed payload carries. PlanReviewOutcomeDone is a
// completed review that concluded; the others are reports on their own cards,
// never a review a plan can be judged by.
const (
	PlanReviewOutcomeDone     = "done"
	PlanReviewOutcomeStopped  = "stopped"
	PlanReviewOutcomeTimedOut = "timed_out"
	PlanReviewOutcomeFailed   = "failed"
)

// PlanReviewVerdictLine is the review's conclusion as written: the first line
// that opens with a verdict marker — "Verdict:" or "结论:", ASCII or full-width
// colon, the English word case-insensitive — returned verbatim with its
// markdown intact. The reviewer prompt asks for that line first, but real
// reviewers sometimes write a preamble before it, so every line is checked,
// not just the first. When no line carries a marker, the first non-empty line
// answers instead, so a free-form review still shows its opening line.
func PlanReviewVerdictLine(text string) string {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if first == "" {
			first = trimmed
		}
		if planReviewLineOpensWithVerdict(trimmed) {
			return trimmed
		}
	}
	return first
}

// planReviewLineOpensWithVerdict reports whether a line opens with the verdict
// marker, looking past the markdown decoration a reviewer may wrap it in:
// bold/italic markers anywhere, heading hashes, blockquote arrows and list
// bullets at the front. The decoration is stripped for the test only — the
// caller returns the line as written.
func planReviewLineOpensWithVerdict(line string) bool {
	bare := strings.TrimLeft(line, "#>- \t")
	bare = strings.ReplaceAll(bare, "*", "")
	bare = strings.ReplaceAll(bare, "_", "")
	bare = strings.TrimSpace(bare)
	lower := strings.ToLower(bare)
	return strings.HasPrefix(lower, "verdict:") || strings.HasPrefix(lower, "verdict：") ||
		strings.HasPrefix(bare, "结论:") || strings.HasPrefix(bare, "结论：")
}

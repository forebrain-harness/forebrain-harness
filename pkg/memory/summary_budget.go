package memory

import (
	"fmt"
	"strings"
)

// Summary section budgets: what consolidation writes to and what the
// read path (plan 601) may inject. The validator below measures a
// summary against them; nothing here edits a file.
const (
	// SummaryProfileTokenBudget bounds `## User Profile` (template: <= 350
	// words). It is a backstop: a profile written to the template's rule
	// stays well under it.
	SummaryProfileTokenBudget = 700
	// SummaryCoreTokenBudget bounds `## User preferences` + `## General
	// Tips` together in a project summary.
	SummaryCoreTokenBudget = 1_200
	// SummaryGlobalCoreTokenBudget is the global scope's core budget (the
	// former ReadPathGlobalTokenBudget).
	SummaryGlobalCoreTokenBudget = 600
	// SummaryIndexTokenBudget and SummaryIndexMaxTopicLines bound
	// `## What's in Memory`: topic lines (`- ` at column 0) only.
	SummaryIndexTokenBudget   = 400
	SummaryIndexMaxTopicLines = 60
)

// SummaryViolation is one measured overrun of a summary section.
type SummaryViolation struct {
	Section string // heading text without "## ", or "preamble"
	Tokens  int    // measured tokens of the section (full text)
	Lines   int    // measured lines
	Budget  int    // the budget it exceeds (tokens; lines for the topic-line cap; 0 for a shape violation)
	Detail  string // what is wrong, in numbers only (never file text)
}

const (
	// summaryProfileSection is the heading of the section SummaryProfileTokenBudget
	// bounds, and the name its violation reports.
	summaryProfileSection = "User Profile"
	// summaryCoreSection names the core aggregate (preferences + tips) in a
	// violation, so one overrun of the pair reads as one item.
	summaryCoreSection = "User preferences + General Tips"
	// summaryIndexSection is the heading of the bounded index, project scope only.
	summaryIndexSection = "What's in Memory"
	// summaryWholeFileSection marks a summary with no `## ` heading to measure:
	// there is nothing to budget until the pass regenerates it.
	summaryWholeFileSection = "(whole file)"
)

// summaryBudgetViolations measures a summary's full text against the
// budgets. Lines come from numberedLines; sections from
// splitSummarySections (plan 599). It reports numbers only.
//
// A section's tokens are its full text measured the way plan 599's whole-file
// account measures them — approxTokens over the section's lines joined as
// written. `## User Profile` is measured on its own; everything else but the
// project index adds up to one core total, so a bloated `## General Tips` or
// a stray section cannot hide outside the named budget. The index carries
// three separate caps (tokens, topic lines, detail lines), each reported on
// its own. The global scope has no index budget: its index, if it grew one,
// counts toward the core total instead of sitting unbounded.
func summaryBudgetViolations(raw string, scope ScopeKind) []SummaryViolation {
	lines, _ := numberedLines(raw)
	if !hasSummarySectionHeading(lines) {
		return []SummaryViolation{{
			Section: summaryWholeFileSection,
			Detail:  "no '## ' section headings: regenerate the summary",
		}}
	}
	var (
		profile               summarySection
		index                 summarySection
		hasProfile, hasIndex  bool
		coreTokens, coreLines int
	)
	for _, section := range splitSummarySections(lines) {
		tokens := summarySectionTokens(section)
		switch {
		case !hasProfile && section.name == summaryProfileSection:
			profile, hasProfile = section, true
		case scope != ScopeGlobal && !hasIndex && section.name == summaryIndexSection:
			index, hasIndex = section, true
		default:
			coreTokens += tokens
			coreLines += len(section.lines)
		}
	}
	var violations []SummaryViolation
	if hasProfile {
		if tokens := summarySectionTokens(profile); tokens > SummaryProfileTokenBudget {
			violations = append(violations, SummaryViolation{
				Section: profile.name,
				Tokens:  tokens,
				Lines:   len(profile.lines),
				Budget:  SummaryProfileTokenBudget,
				Detail:  fmt.Sprintf("%d tokens", tokens),
			})
		}
	}
	coreBudget := SummaryCoreTokenBudget
	if scope == ScopeGlobal {
		coreBudget = SummaryGlobalCoreTokenBudget
	}
	if coreTokens > coreBudget {
		violations = append(violations, SummaryViolation{
			Section: summaryCoreSection,
			Tokens:  coreTokens,
			Lines:   coreLines,
			Budget:  coreBudget,
			Detail:  fmt.Sprintf("%d tokens", coreTokens),
		})
	}
	if hasIndex {
		violations = append(violations, summaryIndexViolations(index)...)
	}
	return violations
}

// summaryIndexViolations measures `## What's in Memory` against its three caps:
// total tokens, topic lines (`- ` at column 0), and the `desc:`/`learnings:`
// detail lines the index is no longer allowed to carry.
func summaryIndexViolations(index summarySection) []SummaryViolation {
	tokens := summarySectionTokens(index)
	var violations []SummaryViolation
	if tokens > SummaryIndexTokenBudget {
		violations = append(violations, SummaryViolation{
			Section: index.name,
			Tokens:  tokens,
			Lines:   len(index.lines),
			Budget:  SummaryIndexTokenBudget,
			Detail:  fmt.Sprintf("%d tokens", tokens),
		})
	}
	topics, details := 0, 0
	for _, line := range index.lines {
		if strings.HasPrefix(line, "- ") {
			topics++
		}
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "- desc:") || strings.HasPrefix(trimmed, "- learnings:") {
			details++
		}
	}
	if topics > SummaryIndexMaxTopicLines {
		violations = append(violations, SummaryViolation{
			Section: index.name,
			Tokens:  tokens,
			Lines:   topics,
			Budget:  SummaryIndexMaxTopicLines,
			Detail:  fmt.Sprintf("%d topic lines", topics),
		})
	}
	if details > 0 {
		violations = append(violations, SummaryViolation{
			Section: index.name,
			Tokens:  tokens,
			Lines:   details,
			Budget:  0,
			Detail:  fmt.Sprintf("%d desc:/learnings: lines", details),
		})
	}
	return violations
}

// summarySectionTokens is a section's token count, measured exactly as
// sectionTokenAccounts accounts the whole file.
func summarySectionTokens(section summarySection) int {
	return approxTokens(len(strings.Join(section.lines, "\n")))
}

// hasSummarySectionHeading reports whether any line opens a `## ` section, the
// only structure the measure can attribute tokens to.
func hasSummarySectionHeading(lines []string) bool {
	for _, line := range lines {
		if _, isHeading := summarySectionHeading(line); isHeading {
			return true
		}
	}
	return false
}

// formatSummaryViolations renders measured overruns for a consolidation pass's
// run context: one bullet per violation, section name and numbers only. Both
// the pre-pass list and the repair list go through here, so they read alike.
func formatSummaryViolations(violations []SummaryViolation) string {
	var rendered strings.Builder
	for _, violation := range violations {
		name := summaryWholeFileSection
		if violation.Section != summaryWholeFileSection {
			name = "## " + violation.Section
		}
		fmt.Fprintf(&rendered, "- %s: %s, budget %d\n", name, violation.Detail, violation.Budget)
	}
	return rendered.String()
}

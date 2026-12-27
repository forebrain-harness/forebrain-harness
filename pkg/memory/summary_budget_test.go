package memory

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// summaryText joins the given blocks into a summary document: a leading `v1`
// line, then each block separated by a blank line. Each block is a heading
// followed by its body lines.
func summaryText(blocks ...[]string) string {
	parts := []string{"v1", ""}
	for i, block := range blocks {
		parts = append(parts, block...)
		if i < len(blocks)-1 {
			parts = append(parts, "")
		}
	}
	return strings.Join(parts, "\n")
}

// sectionTokens is what summaryBudgetViolations measures for the section of
// one block: its lines plus the blank separator that closes it, unless it is
// the last block of the document.
func sectionTokens(block []string, last bool) (tokens, lines int) {
	if !last {
		block = append(append([]string{}, block...), "")
	}
	return approxTokens(len(strings.Join(block, "\n"))), len(block)
}

// summaryBulletLines returns count distinct bullet lines under prefix.
func summaryBulletLines(prefix string, count int) []string {
	lines := make([]string, 0, count)
	for i := 0; i < count; i++ {
		lines = append(lines, prefix+strings.Repeat("x", 20)+fmt.Sprintf(" %d", i))
	}
	return lines
}

// summaryIndexLines returns a `## What's in Memory` body of topic bullets plus
// the detail lines the index may no longer carry.
func summaryIndexLines(topics, details int) []string {
	lines := []string{"### Older Memory Topics", ""}
	for i := 0; i < topics; i++ {
		lines = append(lines, fmt.Sprintf("- topic-%02d: keyword-one, keyword-two, keyword-three", i))
	}
	for i := 0; i < details; i++ {
		lines = append(lines, fmt.Sprintf("  - desc: detail line %d", i))
		lines = append(lines, fmt.Sprintf("  - learnings: detail line %d", i))
	}
	return lines
}

func TestSummaryBudgetWithinBudgetsReportsNothing(t *testing.T) {
	raw := summaryText(
		[]string{"## User Profile", "", "- Ships Go services."},
		[]string{"## User preferences", "", "- Reply in Chinese."},
		[]string{"## General Tips", "", "- Run the focused tests first."},
		[]string{"## What's in Memory", "", "### Older Memory Topics", "",
			"- memory pipeline: consolidation, summary, budget",
			"- tui rendering: footer, viewport"},
	)
	for _, scope := range []ScopeKind{ScopeProject, ScopeGlobal} {
		if got := summaryBudgetViolations(raw, scope); len(got) != 0 {
			t.Fatalf("scope %s: a summary inside every budget reported %#v", scope, got)
		}
	}
}

func TestSummaryBudgetReportsEachOverrun(t *testing.T) {
	profileBody := append([]string{"## User Profile", ""}, summaryBulletLines("- profile line: ", 120)...)
	prefsBody := append([]string{"## User preferences", ""}, summaryBulletLines("- preference: ", 100)...)
	tipsBody := append([]string{"## General Tips", ""}, summaryBulletLines("- tip: ", 100)...)
	indexBody := append([]string{"## What's in Memory", ""}, summaryIndexLines(70, 3)...)
	raw := summaryText(profileBody, prefsBody, tipsBody, indexBody)

	profileTokens, profileLines := sectionTokens(profileBody, false)
	prefsTokens, prefsLines := sectionTokens(prefsBody, false)
	tipsTokens, tipsLines := sectionTokens(tipsBody, false)
	indexTokens, indexLines := sectionTokens(indexBody, true)
	// The `v1` line and the blank line after it sit before the first heading,
	// so they are a preamble section of their own — counted in the core total
	// like every other section that is not the profile or the index.
	preambleTokens, preambleLines := approxTokens(len(strings.Join([]string{"v1", ""}, "\n"))), 2
	coreTokens, coreLines := preambleTokens+prefsTokens+tipsTokens, preambleLines+prefsLines+tipsLines
	if profileTokens <= SummaryProfileTokenBudget {
		t.Fatalf("fixture profile is %d tokens, want over %d", profileTokens, SummaryProfileTokenBudget)
	}
	if coreTokens <= SummaryCoreTokenBudget {
		t.Fatalf("fixture core is %d tokens, want over %d", coreTokens, SummaryCoreTokenBudget)
	}
	if indexTokens <= SummaryIndexTokenBudget {
		t.Fatalf("fixture index is %d tokens, want over %d", indexTokens, SummaryIndexTokenBudget)
	}

	want := []SummaryViolation{
		{Section: "User Profile", Tokens: profileTokens, Lines: profileLines,
			Budget: SummaryProfileTokenBudget, Detail: fmt.Sprintf("%d tokens", profileTokens)},
		{Section: "User preferences + General Tips", Tokens: coreTokens, Lines: coreLines,
			Budget: SummaryCoreTokenBudget, Detail: fmt.Sprintf("%d tokens", coreTokens)},
		{Section: "What's in Memory", Tokens: indexTokens, Lines: indexLines,
			Budget: SummaryIndexTokenBudget, Detail: fmt.Sprintf("%d tokens", indexTokens)},
		{Section: "What's in Memory", Tokens: indexTokens, Lines: 70,
			Budget: SummaryIndexMaxTopicLines, Detail: "70 topic lines"},
		{Section: "What's in Memory", Tokens: indexTokens, Lines: 6,
			Budget: 0, Detail: "6 desc:/learnings: lines"},
	}
	got := summaryBudgetViolations(raw, ScopeProject)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("violations = %#v\nwant %#v", got, want)
	}
	for _, violation := range got {
		if strings.ContainsAny(violation.Detail, ">") ||
			strings.Contains(violation.Detail, "budget") ||
			strings.Contains(violation.Detail, violation.Section) {
			t.Fatalf("detail %q carries prose, want numbers and units only", violation.Detail)
		}
	}
}

func TestSummaryBudgetGlobalUsesTheGlobalCoreBudget(t *testing.T) {
	prefsBody := append([]string{"## User preferences", ""}, summaryBulletLines("- preference: ", 42)...)
	tipsBody := append([]string{"## General Tips", ""}, summaryBulletLines("- tip: ", 42)...)
	indexBody := append([]string{"## What's in Memory", ""}, summaryIndexLines(3, 0)...)
	raw := summaryText(prefsBody, tipsBody, indexBody)

	prefsTokens, prefsLines := sectionTokens(prefsBody, false)
	tipsTokens, tipsLines := sectionTokens(tipsBody, false)
	indexTokens, indexLines := sectionTokens(indexBody, true)
	// The `v1` line and the blank line after it are a preamble section, and a
	// global summary measures it in the core total alongside everything else.
	preambleTokens, preambleLines := approxTokens(len(strings.Join([]string{"v1", ""}, "\n"))), 2
	coreTokens := preambleTokens + prefsTokens + tipsTokens
	if coreTokens <= SummaryGlobalCoreTokenBudget || coreTokens > SummaryCoreTokenBudget {
		t.Fatalf("fixture core is %d tokens, want between the global (%d) and project (%d) budgets",
			coreTokens, SummaryGlobalCoreTokenBudget, SummaryCoreTokenBudget)
	}
	if indexTokens > SummaryIndexTokenBudget {
		t.Fatalf("fixture index is %d tokens, want within %d", indexTokens, SummaryIndexTokenBudget)
	}

	// Project scope: the core fits its larger budget and the small index fits
	// its own, so nothing is reported.
	if got := summaryBudgetViolations(raw, ScopeProject); len(got) != 0 {
		t.Fatalf("project scope reported %#v, want none", got)
	}
	// Global scope: the same index has no budget of its own and counts toward
	// the smaller global core budget instead.
	want := []SummaryViolation{{
		Section: "User preferences + General Tips",
		Tokens:  coreTokens + indexTokens,
		Lines:   preambleLines + prefsLines + tipsLines + indexLines,
		Budget:  SummaryGlobalCoreTokenBudget,
		Detail:  fmt.Sprintf("%d tokens", coreTokens+indexTokens),
	}}
	if got := summaryBudgetViolations(raw, ScopeGlobal); !reflect.DeepEqual(got, want) {
		t.Fatalf("global scope reported %#v\nwant %#v", got, want)
	}
}

func TestSummaryBudgetHeadinglessFileAsksForRegeneration(t *testing.T) {
	got := summaryBudgetViolations("v1\n\nNotes without a section heading.\n", ScopeProject)
	if len(got) != 1 {
		t.Fatalf("headingless summary reported %#v, want one violation", got)
	}
	if got[0].Section != "(whole file)" || got[0].Budget != 0 {
		t.Fatalf("violation = %#v, want the whole file with no budget", got[0])
	}
	if got[0].Detail != "no '## ' section headings: regenerate the summary" {
		t.Fatalf("detail = %q", got[0].Detail)
	}
}

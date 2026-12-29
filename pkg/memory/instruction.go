package memory

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

const (
	// ReadPathProjectTokenBudget and ReadPathGlobalTokenBudget are the
	// whole-file budget for a summary that has no `## ` sections (the
	// fallback); sectioned summaries render under summaryBudgets instead.
	// They split the former single read-path budget across the two scopes a
	// turn can recall from. The project share is the larger of the two
	// because it is where almost all retrieval-relevant content lives; the
	// global share only ever holds a small, slow-growing set of
	// cross-project preferences. Together they equal the old single-scope
	// budget, so splitting scopes does not grow what a turn pays for recall.
	ReadPathProjectTokenBudget = 1900
	ReadPathGlobalTokenBudget  = 600
	// PendingNotesTokenBudget caps the not-yet-consolidated notes injected each
	// turn, drawn from both scopes together. They are the only copy of a
	// freshly captured rule until Phase 2 folds it into the summary, so they
	// are worth a slice of the turn budget — but a store whose consolidation is
	// failing must not be able to grow that slice without bound. The budget is
	// split per note (newest first, on the unprefixed body content) rather than
	// cut once out of the joined text, so one oversized note can never erase
	// the smaller rules captured before it.
	PendingNotesTokenBudget = 800
	// maxPendingNotes bounds the notes one scope injects (and the bodies one
	// turn reads): at most this many pending notes per scope, newest first.
	maxPendingNotes = 12
)

func SummaryPath(root Root) string {
	return filepath.Join(root.MemoryRoot, "memory_summary.md")
}

// summaryBudgets is what one summary is rendered under: the profile's own
// cap, the cap the core sections share, and the index's. A zero index
// budget (the global scope) hides an index section entirely.
type summaryBudgets struct{ profile, core, index int }

func projectSummaryBudgets() summaryBudgets {
	return summaryBudgets{SummaryProfileTokenBudget, SummaryCoreTokenBudget, SummaryIndexTokenBudget}
}

func globalSummaryBudgets() summaryBudgets {
	return summaryBudgets{SummaryProfileTokenBudget, SummaryGlobalCoreTokenBudget, 0}
}

// InstructionOptions selects which halves of the per-turn memory instruction get
// rendered. The two halves are independent settings: a user who turned off
// recall still expects an explicit "remember this" to be captured, and a user
// who turned off generation still expects stored memory to be used.
type InstructionOptions struct {
	// Recall renders stored memory — the summary plus notes Phase 2 has not
	// consolidated yet — and the rules for using and citing it.
	Recall bool
	// Capture renders the rules for writing new memory during a turn.
	Capture bool
	// MemoryTools reports whether the memories_* tools are exposed, which
	// decides how the instruction tells the model to address memory files.
	MemoryTools bool
	// ProjectOnly limits recall to the session's own project scope: the
	// global cross-project preferences block is not rendered. A project whose
	// sessions must not read outside their own memory sets this.
	ProjectOnly bool
}

// Empty reports whether the options would render nothing, so callers can skip
// resolving the memory root at all.
func (o InstructionOptions) Empty() bool { return !o.Recall && !o.Capture }

// readPathToolGuidance reconciles the absolute paths this instruction uses to
// describe the layout with the dedicated tools, which address files relative to
// the project memory root, with the global scope reachable under a "global/"
// prefix (see NewScoped). Without it a model copies an absolute
// path out of the layout above and memories_read rejects it. Where a note it
// writes lands is the memories_add_ad_hoc_note description's to say, since
// that tool returns the path.
const readPathToolGuidance = `Reading memory with the memories_* tools: ` + "`memories_read`" + `, ` + "`memories_list`" + ` and ` + "`memories_search`" + ` take a path relative to the
  project memory base path above (` + "`MEMORY.md`" + `, ` + "`rollout_summaries/<file>.md`" + `); prefix ` + "`global/`" + ` for the global scope. An absolute path inside either base path also resolves. Paths never include the memories/ or projects/<key>/ components of the base path.
Memory citations: when your answer actually used a memory file, call ` + "`report_memory_citations`" + ` once with every memory file you used. Cite an injected summary or pending note by the line numbers shown beside its lines (if none are shown, do not guess — cite only what you read with ` + "`memories_read`" + `).
The summary's ` + "`## What's in Memory`" + ` index routes: ` + "`memories_search`" + ` a topic's keywords, then read the hit's lines with ` + "`line_offset`/`max_lines`" + `; one read returns at most 2,000 tokens, so read by line range, never a whole file.
`

// noteWriteGuidanceWithTools and noteWriteGuidanceWithFiles say how to write a
// note on each of the two paths a session can be on. Without the dedicated
// tools the model has to place the file itself, and the notes directory is the
// only location Phase 2 consolidates from.
const noteWriteGuidanceWithTools = "Write the note with `memories_add_ad_hoc_note`: `filename` is\n" +
	"`<slug>.md` — a lowercase-hyphen slug naming the lesson (for example\n" +
	"`prefer-concise-updates.md`) — and `note` is the Markdown body. The tool\n" +
	"adds the current UTC timestamp when it stores the note.\n"

const noteWriteGuidanceWithFiles = "Write the note as a new file under\n" +
	"`{{ notes_base_path }}/<YYYY-MM-DDTHH-MM-SS>-<slug>.md`\n" +
	"(or under `{{ global_notes_base_path }}/` instead, for a global-scope note),\n" +
	"a UTC timestamp followed by a lowercase-hyphen slug naming the lesson, with\n" +
	"the lesson as the Markdown body.\n"

// The GlobalOnly variants are for a session with no project scope. The
// project-scoped guidance above would name the same directory twice for such a
// session, and — worse, on the tools path — would point the model at a default
// scope the backend refuses, so every capture it attempted would fail.
const noteWriteGuidanceWithToolsGlobalOnly = "Write the note with `memories_add_ad_hoc_note`, passing `scope` \"global\"\n" +
	"(this session has no project scope, so the default project scope is refused):\n" +
	"`filename` is `<slug>.md` — a lowercase-hyphen slug naming the lesson — and\n" +
	"`note` is the Markdown body. The tool adds the current UTC timestamp when it\n" +
	"stores the note.\n"

const noteWriteGuidanceWithFilesGlobalOnly = "Write the note as a new file under\n" +
	"`{{ global_notes_base_path }}/<YYYY-MM-DDTHH-MM-SS>-<slug>.md`,\n" +
	"a UTC timestamp followed by a lowercase-hyphen slug naming the lesson, with\n" +
	"the lesson as the Markdown body.\n"

// RenderTurnInstruction renders the memory instruction injected before a turn:
// the recall half (stored memory and how to use it) and the capture half (which
// user instructions become new memory, and how to write one). projectKey is
// the session's project scope (ProjectKey); empty means the session
// has no project identity, so only the global scope is ever read or written.
func RenderTurnInstruction(roots Roots, projectKey string, opts InstructionOptions) (string, error) {
	instruction, _, err := RenderTurnInstructionWithManifest(roots, projectKey, opts)
	return instruction, err
}

// RenderTurnInstructionWithManifest is RenderTurnInstruction plus the
// structured manifest of what the rendered instruction actually injected: one
// entry per summary and per included pending note, each with the post-budget
// visible lines under their original absolute file numbers. The manifest is
// what plan 584's collector reads back; the instruction's own bytes stay the
// prompt-cache state they always were.
func RenderTurnInstructionWithManifest(roots Roots, projectKey string, opts InstructionOptions) (string, *InstructionManifest, error) {
	projectKey = strings.TrimSpace(projectKey)
	sections := make([]string, 0, 3)
	var entries []ManifestEntry
	if opts.Recall {
		recall, recallEntries, err := renderRecallSectionWithManifest(roots, projectKey, opts.MemoryTools, opts.ProjectOnly)
		if err != nil {
			return "", nil, err
		}
		if recall != "" {
			sections = append(sections, recall)
			entries = append(entries, recallEntries...)
		}
		pending, pendingEntries := renderPendingNotesSectionWithManifest(roots, projectKey, opts.ProjectOnly)
		if pending != "" {
			sections = append(sections, pending)
			entries = append(entries, pendingEntries...)
		}
	}
	if opts.Capture {
		sections = append(sections, renderCaptureSection(roots, projectKey, opts.MemoryTools))
	}
	return strings.Join(sections, "\n"), &InstructionManifest{Entries: entries}, nil
}

// scopeMemoryRoots resolves the concrete Root of the session's project scope
// (nil when it has none) and of the agent's single global scope.
func scopeMemoryRoots(roots Roots, projectKey string) (project *Root, global Root) {
	global = roots.Scope(GlobalScope())
	if projectKey == "" {
		return nil, global
	}
	scope, ok := ProjectScope(projectKey)
	if !ok {
		return nil, global
	}
	root := roots.Scope(scope)
	return &root, global
}

// renderRecallSection renders the stored-memory half from both scopes. It
// renders nothing until at least one scope has produced a summary: before that
// there is no memory to recall, and the layout and citation rules describe
// files that do not exist yet.
func renderRecallSectionWithManifest(roots Roots, projectKey string, dedicatedTools, projectOnly bool) (string, []ManifestEntry, error) {
	projectRoot, globalRoot := scopeMemoryRoots(roots, projectKey)
	blocks := make([]string, 0, 2)
	var entries []ManifestEntry
	if projectRoot != nil {
		content, entry, err := readSummaryWithManifest(*projectRoot, ScopeProject, projectSummaryBudgets())
		if err != nil {
			return "", nil, err
		}
		if content != "" {
			blocks = append(blocks, "### Project memory\n\n"+content)
			entries = append(entries, *entry)
		}
	}
	// A project-only session recalls nothing beyond its own scope: reading
	// the global preferences would be exactly the cross-project recall the
	// setting exists to prevent.
	globalContent := ""
	if !projectOnly || projectRoot == nil {
		content, entry, err := readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())
		if err != nil {
			return "", nil, err
		}
		globalContent = content
		if content != "" {
			entries = append(entries, *entry)
		}
	}
	if globalContent != "" {
		blocks = append(blocks, "### Global preferences (apply across every project)\n\n"+globalContent)
	}
	if len(blocks) == 0 {
		return "", nil, nil
	}
	guidance := ""
	if dedicatedTools {
		guidance = readPathToolGuidance
	}
	basePath := globalRoot.MemoryRoot
	if projectRoot != nil {
		basePath = projectRoot.MemoryRoot
	}
	scopelessNote := ""
	if projectRoot == nil {
		scopelessNote = "\nThis session has no project of its own (no launch directory), so only the " +
			"global scope below applies.\n"
	}
	return renderTemplate(readPathInstruction, map[string]string{
		"base_path":        basePath,
		"global_base_path": globalRoot.MemoryRoot,
		"scopeless_note":   scopelessNote,
		"memory_summary":   strings.Join(blocks, "\n\n"),
		"tool_guidance":    guidance,
	}), entries, nil
}

// numberedLines splits a file's raw content into the lines the instruction
// renders — the TrimSpace'd text, exactly what injection has always shown —
// and maps each line back to its absolute file line number, so a leading blank
// line or indentation blank shifts nothing.
func numberedLines(raw string) (lines []string, lineOffset int) {
	content := strings.TrimSpace(raw)
	if content == "" {
		return nil, 0
	}
	trimmedFrom := len(raw) - len(strings.TrimLeft(raw, " \t\n\r"))
	lineOffset = strings.Count(raw[:trimmedFrom], "\n")
	return strings.Split(content, "\n"), lineOffset
}

// middleLines selects the visible lines under a token budget. The byte budgets
// and the middle-cut shape are MiddleTokens', unchanged; what is new is that
// the cut snaps to line boundaries — the last line that starts within the
// left budget, and the first line at or past the tail target — instead of
// splitting a line in half. The returned marker is the `…N tokens
// truncated…` line that sits between the two visible runs; empty when
// everything fits.
func middleLines(lines []string, budget int) (headCount, tailStart int, marker string) {
	content := strings.Join(lines, "\n")
	maxBytes := max(0, budget) * approxBytesPerToken
	if len(content) <= maxBytes {
		return len(lines), len(lines), ""
	}
	if maxBytes == 0 {
		return 0, len(lines), tokenMarker(approxTokens(len(content)))
	}
	leftBudget := maxBytes / 2
	rightBudget := maxBytes - leftBudget
	tailTarget := len(content) - rightBudget

	startAt := make([]int, len(lines))
	offset := 0
	for i, line := range lines {
		startAt[i] = offset
		offset += len(line) + 1 // the newline the join put back
	}
	headCount = 0
	for headCount < len(lines) && startAt[headCount] < leftBudget {
		headCount++
	}
	tailStart = len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if startAt[i] >= tailTarget {
			tailStart = i
			continue
		}
		break
	}
	// A line that alone exceeds the budget leaves nothing to hide between the
	// two runs: the head already covers every line, or no line starts late
	// enough to open the tail. Cutting there would have to split a line in
	// half, which the numbered rows below cannot express, so the whole file
	// stays visible — the answer the overlapping cut gets below, too.
	if headCount >= len(lines) || tailStart >= len(lines) {
		return len(lines), len(lines), ""
	}
	hidden := startAt[tailStart] - startAt[headCount] - len(lines[headCount])
	if hidden <= 0 {
		return len(lines), len(lines), ""
	}
	return headCount, tailStart, tokenMarker(approxTokens(hidden))
}

// renderInjectedLines prefixes every file line with its absolute number
// (`12| content`) and joins the visible runs with the cut marker between
// them. The prefix bytes are the only prompt growth over the pre-manifest
// rendering; the selection itself is the budget's.
func renderInjectedLines(lines []string, lineOffset int, headCount, tailStart int, marker string) (string, []RecallSnapshotLine) {
	rendered := make([]string, 0, len(lines)+1)
	var snapshot []RecallSnapshotLine
	emit := func(i int) {
		number := lineOffset + i + 1
		rendered = append(rendered, strconv.Itoa(number)+"| "+lines[i])
		snapshot = append(snapshot, RecallSnapshotLine{Number: number, Text: lines[i]})
	}
	for i := 0; i < headCount; i++ {
		emit(i)
	}
	if marker != "" {
		rendered = append(rendered, marker)
	}
	for i := tailStart; i < len(lines); i++ {
		emit(i)
	}
	return strings.Join(rendered, "\n"), snapshot
}

// snapshotFromNumbered builds a bounded snapshot from lines that already
// carry absolute file numbers — the injected summaries' and notes' visible
// runs, whose middle cut leaves a jump between consecutive numbers that must
// survive into the snapshot.
func snapshotFromNumbered(lines []RecallSnapshotLine) *RecallSnapshot {
	if len(lines) == 0 {
		return nil
	}
	if len(lines) > RecallMaxSnapshotLines {
		lines = lines[:RecallMaxSnapshotLines]
	}
	out := make([]RecallSnapshotLine, 0, len(lines))
	for _, line := range lines {
		out = append(out, RecallSnapshotLine{Number: line.Number, Text: clipLine(line.Text)})
	}
	return &RecallSnapshot{StartLine: out[0].Number, Lines: out}
}

// summaryManifestEntry assembles a summary's manifest entry from its visible
// lines and the cut's hidden range (absolute file numbers).
func summaryManifestEntry(scope ScopeKind, path string, lines []string, lineOffset int, headCount, tailStart int, snapshot []RecallSnapshotLine) *ManifestEntry {
	visible := append(append([]string{}, lines[:headCount]...), lines[tailStart:]...)
	var gaps []ManifestGap
	if tailStart > headCount {
		gaps = []ManifestGap{{FromLine: lineOffset + headCount + 1, ToLine: lineOffset + tailStart}}
	}
	return summaryManifestEntryFromRuns(scope, path, visible, gaps, snapshot)
}

// summaryManifestEntryFromRuns assembles a summary's manifest entry from the
// visible lines and the hidden ranges a render left out — one gap per hidden
// run, in file order, absolute file line numbers.
func summaryManifestEntryFromRuns(scope ScopeKind, path string, visibleLines []string, gaps []ManifestGap, snapshot []RecallSnapshotLine) *ManifestEntry {
	entry := &ManifestEntry{
		Scope:   string(scope),
		Path:    path,
		Kind:    RecallKindSummary,
		Source:  RecallSourceInjected,
		Tokens:  approxTokens(len(strings.Join(visibleLines, "\n"))),
		Excerpt: excerptOf(visibleLines),
	}
	entry.Snapshot = snapshotFromNumbered(snapshot)
	entry.Gaps = gaps
	return entry
}

// snapshotLinesOf strips snapshot lines back to their texts.
func snapshotLinesOf(lines []RecallSnapshotLine) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, line.Text)
	}
	return out
}

// summarySection is one `## `-delimited section of a summary: the heading's
// text, the index of its first line in the input, and every line it owns,
// heading line included.
type summarySection struct {
	name  string
	start int
	lines []string
}

// summarySectionHeading reports whether a summary line opens a section and, if
// so, its name. Only a `## ` at column 0 is a section heading: the lines come
// from numberedLines, which trims the file as a whole and leaves indentation
// inside it alone, so an indented `## ` is body text and a `### ` subheading
// belongs to the section that is open. The name is the heading's text with its
// `## ` prefix dropped, case preserved.
func summarySectionHeading(line string) (string, bool) {
	rest, found := strings.CutPrefix(line, "## ")
	if !found {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// splitSummarySections groups summary lines by their column-0 `## ` headings,
// in file order. Every line before the first heading belongs to a section
// named "preamble"; each heading opens the section it names and owns its own
// heading line. No line is dropped or moved: the sections partition the input.
func splitSummarySections(lines []string) []summarySection {
	var sections []summarySection
	for i, line := range lines {
		if name, isHeading := summarySectionHeading(line); isHeading {
			sections = append(sections, summarySection{name: name, start: i})
		} else if len(sections) == 0 {
			sections = append(sections, summarySection{name: "preamble", start: i})
		}
		last := len(sections) - 1
		sections[last].lines = append(sections[last].lines, line)
	}
	return sections
}

// sectionTokenAccounts accounts, per section, the lines selected by
// middleLines' cut — the head lines before headCount plus the tail lines from
// tailStart — as one ManifestSection each, in file order: the estimated tokens
// of its selected lines joined as rendered (no line-number prefix), and how
// many of its lines are selected. A section with no selected line is left out,
// so the list reads as what the model saw rather than as the file's outline.
// Passing (len(lines), len(lines)) selects everything and accounts the whole
// file.
func sectionTokenAccounts(lines []string, headCount, tailStart int) []ManifestSection {
	return sectionTokenAccountsSelected(lines, func(i int) bool { return i < headCount || i >= tailStart })
}

// sectionTokenAccountsSelected accounts, per section, the lines selected by
// the caller's predicate (a full-file line index) as one ManifestSection each,
// in file order. A section with no selected line is left out.
func sectionTokenAccountsSelected(lines []string, selected func(int) bool) []ManifestSection {
	var accounts []ManifestSection
	for _, section := range splitSummarySections(lines) {
		var kept []string
		for offset, line := range section.lines {
			if selected(section.start + offset) {
				kept = append(kept, line)
			}
		}
		if len(kept) == 0 {
			continue
		}
		accounts = append(accounts, ManifestSection{
			Name:   section.name,
			Tokens: approxTokens(len(strings.Join(kept, "\n"))),
			Lines:  len(kept),
		})
	}
	return accounts
}

// readSummaryWithManifest renders one scope's summary the model is injected:
// visible lines under their absolute file numbers, plus the manifest entry
// that records exactly those lines.
//
// A summary with `## ` sections renders by section: the profile keeps its own
// head cut, the core sections share one budget split fairly between them, the
// index keeps its own head cut, and the preamble is always visible — so the
// rules a summary carries cannot disappear because they sit in the middle of a
// long file. A summary with no heading at all has nothing to attribute tokens
// to, so it falls back to the whole-file middle cut on the scope's
// ReadPath*TokenBudget, byte for byte what it always rendered.
func readSummaryWithManifest(root Root, scope ScopeKind, budgets summaryBudgets) (string, *ManifestEntry, error) {
	raw, err := os.ReadFile(SummaryPath(root))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, nil
		}
		return "", nil, err
	}
	lines, lineOffset := numberedLines(string(raw))
	if len(lines) == 0 {
		return "", nil, nil
	}
	scopePath := "memory_summary.md"
	if scope == ScopeGlobal {
		scopePath = "global/" + scopePath
	}
	sections := splitSummarySections(lines)
	if len(sections) == 1 && sections[0].name == "preamble" {
		budget := ReadPathProjectTokenBudget
		if scope == ScopeGlobal {
			budget = ReadPathGlobalTokenBudget
		}
		headCount, tailStart, marker := middleLines(lines, budget)
		content, snapshot := renderInjectedLines(lines, lineOffset, headCount, tailStart, marker)
		if len(snapshot) == 0 {
			return "", nil, nil
		}
		entry := summaryManifestEntry(scope, scopePath, lines, lineOffset, headCount, tailStart, snapshot)
		entry.Sections = sectionTokenAccounts(lines, headCount, tailStart)
		return content, entry, nil
	}
	visible := tieredSummarySelection(sections, len(lines), budgets)
	content, snapshot, gaps, visibleLines := renderTieredSummaryLines(lines, lineOffset, visible)
	if len(snapshot) == 0 {
		return "", nil, nil
	}
	entry := summaryManifestEntryFromRuns(scope, scopePath, visibleLines, gaps, snapshot)
	entry.Sections = sectionTokenAccountsSelected(lines, func(i int) bool { return visible[i] })
	return content, entry, nil
}

// tieredSummarySelection decides, per full-file line index, which of a
// sectioned summary's lines the render keeps: the preamble whole, the profile
// and the index by a strict head cut under their own budgets (a zero budget
// hides its section entire), and every other section — the named core
// sections and any section the template does not know — as a middle cut under
// one shared budget spent in file order: with allowance left for the sections
// still to come, the current one gets floor(allowance / remaining sections).
// A section given no allowance keeps no line at all.
func tieredSummarySelection(sections []summarySection, total int, budgets summaryBudgets) []bool {
	visible := make([]bool, total)
	coreSections := 0
	for _, section := range sections {
		switch section.name {
		case "preamble", summaryProfileSection, summaryIndexSection:
		default:
			coreSections++
		}
	}
	remaining := budgets.core
	coreSeen := 0
	for _, section := range sections {
		keep := func(from, to int) {
			for i := max(0, from); i < min(to, len(section.lines)); i++ {
				visible[section.start+i] = true
			}
		}
		switch section.name {
		case "preamble":
			keep(0, len(section.lines))
		case summaryProfileSection:
			keep(0, headLinesWithinTokens(section.lines, budgets.profile))
		case summaryIndexSection:
			keep(0, headLinesWithinTokens(section.lines, budgets.index))
		default:
			allowance := remaining / (coreSections - coreSeen)
			coreSeen++
			if allowance <= 0 {
				continue
			}
			head, tail, _ := middleLines(section.lines, allowance)
			keep(0, head)
			keep(tail, len(section.lines))
			kept := make([]string, 0, head+len(section.lines)-tail)
			kept = append(kept, section.lines[:head]...)
			kept = append(kept, section.lines[tail:]...)
			remaining -= approxTokens(len(strings.Join(kept, "\n")))
		}
	}
	return visible
}

// renderTieredSummaryLines renders the selected lines with their absolute
// numbers in file order, one token marker per hidden run — between two
// visible runs or after the last one — and reports the gaps that go with them.
// Nothing is reordered: the sections appear as the file has them.
func renderTieredSummaryLines(lines []string, lineOffset int, visible []bool) (string, []RecallSnapshotLine, []ManifestGap, []string) {
	rendered := make([]string, 0, len(lines)+4)
	var snapshot []RecallSnapshotLine
	var visibleLines []string
	var gaps []ManifestGap
	for i := 0; i < len(lines); {
		if visible[i] {
			number := lineOffset + i + 1
			rendered = append(rendered, strconv.Itoa(number)+"| "+lines[i])
			snapshot = append(snapshot, RecallSnapshotLine{Number: number, Text: lines[i]})
			visibleLines = append(visibleLines, lines[i])
			i++
			continue
		}
		start := i
		for i < len(lines) && !visible[i] {
			i++
		}
		rendered = append(rendered, tokenMarker(approxTokens(len(strings.Join(lines[start:i], "\n")))))
		gaps = append(gaps, ManifestGap{FromLine: lineOffset + start + 1, ToLine: lineOffset + i})
	}
	return strings.Join(rendered, "\n"), snapshot, gaps, visibleLines
}

// renderCaptureSection renders the write half. Unlike recall it does not depend
// on either store having any content: the first durable rule a user states has
// to be capturable in a workspace whose memory folders are still empty, which
// is exactly the session where nothing else would tell the model that memory
// exists.
func renderCaptureSection(roots Roots, projectKey string, dedicatedTools bool) string {
	projectRoot, globalRoot := scopeMemoryRoots(roots, projectKey)
	basePath := globalRoot.MemoryRoot
	scopelessNote := ""
	guidance := noteWriteGuidanceWithFiles
	if dedicatedTools {
		guidance = noteWriteGuidanceWithTools
	}
	if projectRoot != nil {
		basePath = projectRoot.MemoryRoot
	} else {
		scopelessNote = "\nThis session has no project of its own (no launch directory): every note " +
			"goes to global scope, so hold it to the global bar above.\n"
		guidance = noteWriteGuidanceWithFilesGlobalOnly
		if dedicatedTools {
			guidance = noteWriteGuidanceWithToolsGlobalOnly
		}
	}
	return renderTemplate(captureInstruction, map[string]string{
		"base_path":              basePath,
		"global_base_path":       globalRoot.MemoryRoot,
		"scopeless_capture_note": scopelessNote,
		"note_write_guidance": renderTemplate(guidance, map[string]string{
			"base_path":              basePath,
			"global_base_path":       globalRoot.MemoryRoot,
			"notes_base_path":        filepath.Join(basePath, filepath.FromSlash(AdHocNotesDir)),
			"global_notes_base_path": filepath.Join(globalRoot.MemoryRoot, filepath.FromSlash(AdHocNotesDir)),
		}),
	})
}

// renderPendingNotesSectionWithManifest surfaces notes written after each
// scope's last consolidation pass. Consolidation runs at session startup
// behind a cooldown, so without this a rule captured now would not reach the
// summary — the only memory injected into a turn — for hours, and the next
// session would ask the user to repeat what it had already written down.
//
// The budget is spent per note, newest first, on the unprefixed body content:
// with B tokens of budget left and r notes still to place, the current note
// gets floor(B/r). A note whose body fits that allowance renders whole; one
// that does not renders the lines from its top that fit at a line boundary,
// then the `…N tokens truncated…` marker, and the manifest records the hidden
// tail as the note's gap. So one oversized note can only spend its own share,
// and every smaller note written before it keeps its own — the failure mode of
// the single-concatenation cut this replaces, where a large note pushed other
// notes out of the middle. A note left with no visible body lines at all is
// absent, header and all, and has no manifest entry.
func renderPendingNotesSectionWithManifest(roots Roots, projectKey string, projectOnly bool) (string, []ManifestEntry) {
	projectRoot, globalRoot := scopeMemoryRoots(roots, projectKey)
	var notes []pendingNote
	// Same boundary as the recall half: a project-only session does not read
	// pending notes from the global scope. A session with no project scope of
	// its own still reads the global one — that is its only scope.
	if !projectOnly || projectRoot == nil {
		notes = append(notes, pendingAdHocNotes(globalRoot, "global")...)
	}
	if projectRoot != nil {
		notes = append(notes, pendingAdHocNotes(*projectRoot, "")...)
	}
	if len(notes) == 0 {
		return "", nil
	}
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].Modified.Equal(notes[j].Modified) {
			return notes[i].Path > notes[j].Path
		}
		return notes[i].Modified.After(notes[j].Modified)
	})
	if len(notes) > maxPendingNotes {
		notes = notes[:maxPendingNotes]
	}
	budget := PendingNotesTokenBudget
	var out []string
	var entries []ManifestEntry
	for i, note := range notes {
		remaining := len(notes) - i
		allowance := budget / remaining
		if allowance <= 0 {
			// The budget is spent, or too small to give this note a single
			// token: it is absent — not rendered, not in the manifest.
			continue
		}
		bodyLines, bodyOffset := numberedLines(note.Body)
		visible := headLinesWithinTokens(bodyLines, allowance)
		if visible == 0 {
			// Not even the first line fits the allowance at a line boundary,
			// so the note is left with no visible body lines: absent.
			continue
		}
		visibleText := strings.Join(bodyLines[:visible], "\n")
		budget -= approxTokens(len(visibleText))
		out = append(out, "### "+note.Path, "")
		snapshot := make([]RecallSnapshotLine, 0, visible)
		for line := 0; line < visible; line++ {
			number := bodyOffset + line + 1
			out = append(out, strconv.Itoa(number)+"| "+bodyLines[line])
			snapshot = append(snapshot, RecallSnapshotLine{Number: number, Text: bodyLines[line]})
		}
		entry := ManifestEntry{
			Scope:   noteScope(note.Path),
			Path:    note.Path,
			Kind:    RecallKindNote,
			Source:  RecallSourceInjected,
			Tokens:  approxTokens(len(visibleText)),
			Excerpt: excerptOf(bodyLines[:visible]),
		}
		entry.Snapshot = snapshotFromNumbered(snapshot)
		if visible < len(bodyLines) {
			hidden := strings.Join(bodyLines[visible:], "\n")
			out = append(out, tokenMarker(approxTokens(len(hidden))))
			entry.Gaps = []ManifestGap{{FromLine: bodyOffset + visible + 1, ToLine: bodyOffset + len(bodyLines)}}
		}
		out = append(out, "")
		entries = append(entries, entry)
	}
	joined := strings.Trim(strings.Join(out, "\n"), "\n")
	if joined == "" {
		return "", nil
	}
	return renderTemplate(pendingNotesInstruction, map[string]string{"pending_notes": joined}), entries
}

// headLinesWithinTokens reports how many leading lines of a note body fit a
// per-note token allowance, measured on the unprefixed content the budget
// governs — the same byte estimate and line join the middle cut uses. The cut
// is always at a line boundary; 0 means not even the first line fits.
func headLinesWithinTokens(lines []string, budget int) int {
	maxBytes := max(0, budget) * approxBytesPerToken
	if len(lines) == 0 || maxBytes == 0 {
		return 0
	}
	used := 0
	for i, line := range lines {
		next := used + len(line)
		if i > 0 {
			next++ // the newline the join puts between lines
		}
		if next > maxBytes {
			return i
		}
		used = next
	}
	return len(lines)
}

// canonicalNoteBody is the only normalization pending-note dedupe performs:
// strip a leading UTF-8 BOM, fold CRLF and CR to LF, and trim surrounding
// whitespace. No case folding, no whitespace collapsing inside the body, no
// fuzzy matching — two notes are duplicates iff their canonical bodies are
// byte-equal.
func canonicalNoteBody(body string) string {
	body = strings.TrimPrefix(body, "\ufeff")
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	return strings.TrimSpace(body)
}

// dedupePendingNotes keeps one note per canonical body within a single scope.
// The input is already newest-first (mtime desc, path desc), so the first note
// carrying a canonical body wins and the older copies are dropped. The dropped
// paths come back for assertions only: they never reach the instruction, the
// manifest or any surface, and the note files on disk are untouched.
func dedupePendingNotes(notes []pendingNote) (kept []pendingNote, dropped []string) {
	seen := make(map[string]struct{}, len(notes))
	for _, note := range notes {
		key := canonicalNoteBody(note.Body)
		if _, duplicate := seen[key]; duplicate {
			dropped = append(dropped, note.Path)
			continue
		}
		seen[key] = struct{}{}
		kept = append(kept, note)
	}
	return kept, dropped
}

// noteScope reads a pending note's scope off its prefixed path.
func noteScope(path string) string {
	if strings.HasPrefix(path, "global/") {
		return string(ScopeGlobal)
	}
	return string(ScopeProject)
}

type pendingNote struct {
	Path     string
	Body     string
	Modified time.Time
	filename string
}

// pendingAdHocNotes lists one scope's notes Phase 2 has not seen yet, newest
// first, with prefix ("" or "global") stitched onto each returned path so it
// reads back through the same dual-root addressing the memories_* tools use. A
// note counts as pending until a consolidation pass for THIS scope starts
// after it was written; passes record their start instant, not their finish,
// because the diff a pass consolidates from is snapshotted when it starts.
func pendingAdHocNotes(root Root, prefix string) []pendingNote {
	dir := filepath.Join(root.MemoryRoot, filepath.FromSlash(AdHocNotesDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	consolidated := lastConsolidationStart(root)
	notes := make([]pendingNote, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().After(consolidated) {
			continue
		}
		path := AdHocNotePath(entry.Name())
		if prefix != "" {
			path = prefix + "/" + path
		}
		notes = append(notes, pendingNote{Path: path, Modified: info.ModTime(), filename: entry.Name()})
	}
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].Modified.Equal(notes[j].Modified) {
			return notes[i].Path > notes[j].Path
		}
		return notes[i].Modified.After(notes[j].Modified)
	})
	if len(notes) > maxPendingNotes {
		notes = notes[:maxPendingNotes]
	}
	// Bodies are read only for the notes that survive the cap: this runs before
	// every model call, so a store with a backlog of notes must not turn each
	// turn into a full read of the notes directory.
	kept := notes[:0]
	for _, note := range notes {
		body, err := os.ReadFile(filepath.Join(dir, note.filename))
		if err != nil {
			continue
		}
		// The body stays raw: the renderer numbers its lines against the
		// file's own line numbers, so trimming here would shift them.
		note.Body = string(body)
		if strings.TrimSpace(note.Body) == "" {
			continue
		}
		kept = append(kept, note)
	}
	// Identical rules captured again are one rule: a duplicate dies here, in
	// the scope that captured it, and the newest copy wins (kept is already in
	// that order). Notes from two scopes are never folded together, and the
	// files on disk are left exactly as they are.
	kept, _ = dedupePendingNotes(kept)
	return kept
}

func InjectDeveloperInstruction(messages []llm.Message, instruction string) []llm.Message {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return append([]llm.Message(nil), messages...)
	}
	out := append([]llm.Message(nil), messages...)
	msg := llm.Message{Role: llm.RoleDeveloper, Parts: []llm.ContentPart{llm.Text(instruction)}, IsMeta: true}
	if len(out) > 0 && out[0].Role == llm.RoleSystem {
		out = append(out[:1], append([]llm.Message{msg}, out[1:]...)...)
		return out
	}
	return append([]llm.Message{msg}, out...)
}

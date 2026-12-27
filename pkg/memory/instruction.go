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
	// ReadPathProjectTokenBudget and ReadPathGlobalTokenBudget split the
	// former single read-path budget across the two scopes a turn can recall
	// from. The project share is the larger of the two because it is where
	// almost all retrieval-relevant content lives; the global share only ever
	// holds a small, slow-growing set of cross-project preferences. Together
	// they equal the old single-scope budget, so splitting scopes does not
	// grow what a turn pays for recall.
	ReadPathProjectTokenBudget = 1900
	ReadPathGlobalTokenBudget  = 600
	// PendingNotesTokenBudget caps the not-yet-consolidated notes injected each
	// turn, drawn from both scopes together. They are the only copy of a
	// freshly captured rule until Phase 2 folds it into the summary, so they
	// are worth a slice of the turn budget — but a store whose consolidation is
	// failing must not be able to grow that slice without bound.
	PendingNotesTokenBudget = 1200
	maxPendingNotes         = 20
)

func SummaryPath(root Root) string {
	return filepath.Join(root.MemoryRoot, "memory_summary.md")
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
  project memory base path above (` + "`MEMORY.md`" + `, ` + "`rollout_summaries/<file>.md`" + `, ` + "`skills/<skill-name>/SKILL.md`" + `); prefix ` + "`global/`" + ` for the global scope. An absolute path inside either base path also resolves. Paths never include the memories/ or projects/<key>/ components of the base path.
Memory citations: when your answer actually used a memory file, call ` + "`report_memory_citations`" + ` once with every memory file you used. Cite an injected summary or pending note by the line numbers shown beside its lines (if none are shown, do not guess — cite only what you read with ` + "`memories_read`" + `).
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
		content, entry, err := readSummaryWithManifest(*projectRoot, ScopeProject, ReadPathProjectTokenBudget)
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
		content, entry, err := readSummaryWithManifest(globalRoot, ScopeGlobal, ReadPathGlobalTokenBudget)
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

// injectedLine is one line of injection content: its absolute file number
// (0 for a line that is not a file line — a header, the cut marker) and its
// text without the number prefix.
type injectedLine struct {
	number int
	text   string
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
	entry := &ManifestEntry{
		Scope:   string(scope),
		Path:    path,
		Kind:    RecallKindSummary,
		Source:  RecallSourceInjected,
		Tokens:  approxTokens(len(strings.Join(visible, "\n"))),
		Excerpt: excerptOf(visible),
	}
	entry.Snapshot = snapshotFromNumbered(snapshot)
	if tailStart > headCount {
		entry.Gaps = []ManifestGap{{FromLine: lineOffset + headCount + 1, ToLine: lineOffset + tailStart}}
	}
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

// readSummaryWithManifest renders one scope's summary the model is injected:
// visible lines under their absolute file numbers, plus the manifest entry
// that records exactly those lines.
func readSummaryWithManifest(root Root, scope ScopeKind, budget int) (string, *ManifestEntry, error) {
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
	headCount, tailStart, marker := middleLines(lines, budget)
	content, snapshot := renderInjectedLines(lines, lineOffset, headCount, tailStart, marker)
	if len(snapshot) == 0 {
		return "", nil, nil
	}
	scopePath := "memory_summary.md"
	if scope == ScopeGlobal {
		scopePath = "global/" + scopePath
	}
	return content, summaryManifestEntry(scope, scopePath, lines, lineOffset, headCount, tailStart, snapshot), nil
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
// The budget is applied across the sequence of note blocks with the same
// line-snapped middle cut the summaries use, so the set of notes that survive
// is the set today's single-concatenation cut would have kept (newest first,
// as today). A cut inside a note hides a contiguous run of that note's lines,
// recorded as the note's gap; a note left with no visible body lines at all
// is simply absent, header and all.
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
	// One block per note: a numbered body between an unnumbered header and
	// the blank separator that joined the old concatenation. Header and
	// separator carry number 0 — they are display, not file lines.
	blocks := make([][]injectedLine, 0, len(notes))
	texts := make([]string, 0, len(notes)*4)
	for _, note := range notes {
		bodyLines, bodyOffset := numberedLines(note.Body)
		block := make([]injectedLine, 0, len(bodyLines)+3)
		block = append(block, injectedLine{number: 0, text: "### " + note.Path}, injectedLine{number: 0, text: ""})
		for i, line := range bodyLines {
			block = append(block, injectedLine{number: bodyOffset + i + 1, text: line})
		}
		block = append(block, injectedLine{number: 0, text: ""})
		blocks = append(blocks, block)
		for _, line := range block {
			texts = append(texts, line.text)
		}
	}
	headCount, tailStart, marker := middleLines(texts, PendingNotesTokenBudget)
	visible := make([]bool, len(texts))
	for i := 0; i < headCount; i++ {
		visible[i] = true
	}
	for i := tailStart; i < len(texts); i++ {
		visible[i] = true
	}
	var entries []ManifestEntry
	var out []string
	markerPlaced := marker == ""
	offset := 0
	for bi, block := range blocks {
		base := offset
		offset += len(block)
		if !blockKeptFor(base, visible, len(block)) {
			continue // the cut hid the whole body: the note is absent
		}
		var bodyTexts []string
		for li, line := range block {
			if !visible[base+li] {
				continue
			}
			if !markerPlaced && base+li >= tailStart {
				out = append(out, marker)
				markerPlaced = true
			}
			if line.number > 0 {
				out = append(out, strconv.Itoa(line.number)+"| "+line.text)
				bodyTexts = append(bodyTexts, line.text)
			} else {
				out = append(out, line.text)
			}
		}
		if len(bodyTexts) == 0 {
			continue
		}
		entry := ManifestEntry{
			Scope:   noteScope(notes[bi].Path),
			Path:    notes[bi].Path,
			Kind:    RecallKindNote,
			Source:  RecallSourceInjected,
			Tokens:  approxTokens(len(strings.Join(bodyTexts, "\n"))),
			Excerpt: excerptOf(bodyTexts),
		}
		entry.Snapshot = noteSnapshot(block, base, visible)
		if gap := noteGap(block, base, visible); gap != nil {
			entry.Gaps = []ManifestGap{*gap}
		}
		entries = append(entries, entry)
	}
	joined := strings.Trim(strings.Join(out, "\n"), "\n")
	if joined == "" {
		return "", nil
	}
	return renderTemplate(pendingNotesInstruction, map[string]string{"pending_notes": joined}), entries
}

// blockKeptFor reports whether a block starting at base kept any body line.
func blockKeptFor(base int, visible []bool, blockLen int) bool {
	for li := 2; li < blockLen-1; li++ {
		if visible[base+li] {
			return true
		}
	}
	return false
}

// noteSnapshot is a kept note block's snapshot: the visible body lines with
// their original absolute numbers, gaps included as number jumps.
func noteSnapshot(block []injectedLine, base int, visible []bool) *RecallSnapshot {
	var lines []RecallSnapshotLine
	for li := 2; li < len(block)-1; li++ {
		if visible[base+li] {
			lines = append(lines, RecallSnapshotLine{Number: block[li].number, Text: block[li].text})
		}
	}
	return snapshotFromNumbered(lines)
}

// firstFileNumber is the absolute number of a block's first visible body line.
func firstFileNumber(block []injectedLine, base int, visible []bool) int {
	for li := 2; li < len(block)-1; li++ {
		if visible[base+li] {
			return block[li].number
		}
	}
	return 0
}

// noteGap is the hidden absolute range of a kept block's body, when the cut
// hid some of its lines.
func noteGap(block []injectedLine, base int, visible []bool) *ManifestGap {
	from, to := 0, 0
	for li := 2; li < len(block)-1; li++ {
		if visible[base+li] {
			continue
		}
		if from == 0 {
			from = block[li].number
		}
		to = block[li].number
	}
	if from == 0 {
		return nil
	}
	return &ManifestGap{FromLine: from, ToLine: to}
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

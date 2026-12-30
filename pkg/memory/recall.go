// recall.go is the session memory-recall view: the shared types plans 585
// (TUI) and 586 (Web/VS Code) render, the one path normalizer every recall
// surface shares, and the collector that aggregates one session tree's
// injected memory, memory tool reads, generic memory-file reads and structured
// citations out of persisted rows alone.
//
// The collector never reads a live memory file at request time — every
// snapshot it returns was captured when the memory entered the model context
// (the frozen instruction manifest, or the tool result itself). A citation
// whose path never entered the recalled set is a fabrication: it is dropped
// internally and produces no field, no error and no UI branch.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// MemoryRecall is one session tree's recall view: what entered the model
// context (Recalled), what the model said it used (Cited — already filtered
// against the recalled set), the counts a surface summarizes, and the
// sessions the view was aggregated from. The JSON shape is fixed: plans 585
// and 586 are written against it.
type MemoryRecall struct {
	Recalled []RecalledEntry  `json:"recalled"`
	Cited    []CitationRecord `json:"cited"`
	Counts   RecallCounts     `json:"counts"`
	Sessions []SessionRef     `json:"sessions"`
}

// RecallCounts summarizes the two lists. CitedPercent is an integer 0-100
// (round(100·cited/recalled), half away from zero; 0 when nothing was
// recalled). There is deliberately no "cited but not in this recall" count:
// out-of-set citations are dropped before the response is built.
type RecallCounts struct {
	Recalled     int `json:"recalled"`
	Cited        int `json:"cited"`
	CitedPercent int `json:"cited_percent"`
}

// RecalledEntry is one memory artifact that entered a session tree's model
// context. Scope/Path identify it (the same normalization every recall source
// goes through); Kind and Source say what it is and how it arrived; FirstSeen
// is the earliest recorded arrival; Snapshot holds the source lines exactly as
// they were visible to the model (post-budget, absolute file line numbers,
// gaps removed). A truncated entry carries no marker — it counts as recalled
// like any other.
type RecalledEntry struct {
	ID        string          `json:"id"`
	Scope     string          `json:"scope"`
	Path      string          `json:"path"`
	Kind      string          `json:"kind"`
	Source    string          `json:"source"`
	FirstSeen RecallFirstSeen `json:"first_seen"`
	Tokens    int             `json:"tokens"`
	Excerpt   string          `json:"excerpt,omitempty"`
	Snapshot  *RecallSnapshot `json:"snapshot,omitempty"`
}

// RecallFirstSeen is when and where a memory first entered context. Agent is
// "main" for the requested session and "subagent" for any descendant.
type RecallFirstSeen struct {
	At        string `json:"at"`
	SessionID string `json:"session_id"`
	Agent     string `json:"agent"`
}

// RecallSnapshotLine is one source line with its absolute file number.
type RecallSnapshotLine struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

// RecallSnapshot holds post-budget visible source lines. Lines are absolute
// file numbers, so a middle budget cut shows up as a jump between consecutive
// numbers rather than as any exposed truncation marker.
type RecallSnapshot struct {
	StartLine int                  `json:"start_line"`
	Lines     []RecallSnapshotLine `json:"lines"`
}

// CitationWindow is the source window a citation names, intersected with the
// recalled snapshot: only lines the model actually saw, with their absolute
// file numbers.
type CitationWindow struct {
	StartLine int                  `json:"start_line"`
	EndLine   int                  `json:"end_line"`
	Lines     []RecallSnapshotLine `json:"lines"`
}

// CitationRecord is one distinct (path, range, note) citation per citing
// session. Available=false means the cited position cannot be vouched for from
// the recalled snapshot — the record stays, UnavailableReason says why, no
// window is fabricated, and the surface falls back honestly.
type CitationRecord struct {
	RecalledID        string          `json:"recalled_id"`
	Path              string          `json:"path"`
	LineStart         int             `json:"line_start"`
	LineEnd           int             `json:"line_end"`
	Note              string          `json:"note"`
	At                string          `json:"at"`
	SessionID         string          `json:"session_id"`
	Agent             string          `json:"agent"`
	Window            *CitationWindow `json:"window,omitempty"`
	Available         bool            `json:"available"`
	UnavailableReason string          `json:"unavailable_reason,omitempty"`
}

// SessionRef names one session the view was aggregated over.
type SessionRef struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Name string `json:"name,omitempty"`
}

// Recall scope/kind/source vocabulary. One spelling, shared with the manifest
// writer and the collector, so nothing drifts.
const (
	RecallScopeProject = "project"
	RecallScopeGlobal  = "global"

	RecallKindSummary = "summary"
	RecallKindNote    = "note"
	RecallKindFile    = "file"

	RecallSourceInjected = "injected"
	RecallSourceRead     = "read"
	RecallSourceSearch   = "search"

	RecallAgentMain     = "main"
	RecallAgentSubagent = "subagent"

	RecallRoleMain     = "main"
	RecallRoleSubagent = "subagent"
)

// MemoryInstructionStateKey is the fb_session_prompt_state key prefix of the
// frozen memory instruction. pkg/run freezes under it; the collector lists
// by it. The manifest rides on a sibling row whose key is this prefix plus the
// freeze's variant key plus MemoryInstructionManifestSuffix.
const MemoryInstructionStateKey = "memory_instruction"

// MemoryInstructionManifestSuffix ends the manifest row's key.
const MemoryInstructionManifestSuffix = "|manifest"

// Collector bounds. Everything the collector stores or returns is bounded by
// these constants; the model-facing artifacts they trim (a 20k-token read, a
// wide grep) were larger than any surface renders anyway.
const (
	// RecallMaxSnapshotLines caps one entry's stored snapshot.
	RecallMaxSnapshotLines = 500
	// RecallMaxLineRunes caps one snapshot line; the tail is replaced by an
	// ellipsis so a stored line is never a megabyte-scale string.
	RecallMaxLineRunes = 2000
	// RecallExcerptMaxLines caps how many lines an entry's excerpt holds — the
	// window every recall surface draws for an uncited entry.
	RecallExcerptMaxLines = 10
	// RecallExcerptMaxRunes caps one excerpt line.
	RecallExcerptMaxRunes = 240
	// RecallMaxSessions caps the session-tree BFS: a tree wider than this is
	// truncated, not unbounded.
	RecallMaxSessions = 200
)

// InstructionManifest is the structured record of one frozen memory
// instruction: what it actually injected, line by line, after budgets. It is
// persisted next to the instruction row (never inside it — the instruction's
// bytes are prompt-cache state) and read back by the collector.
type InstructionManifest struct {
	Entries []ManifestEntry `json:"entries"`
}

// ManifestEntry is one injected artifact: a project/global summary or a
// pending note that survived the budgets. Gaps record a budget cut (a middle
// cut for a summary, a head cut for a pending note) as the hidden absolute
// line range — internal accounting for citation validation, never an exposed
// truncation marker.
type ManifestEntry struct {
	Scope    string            `json:"scope"`
	Path     string            `json:"path"`
	Kind     string            `json:"kind"`
	Source   string            `json:"source"`
	Tokens   int               `json:"tokens"`
	Excerpt  string            `json:"excerpt,omitempty"`
	Snapshot *RecallSnapshot   `json:"snapshot,omitempty"`
	Gaps     []ManifestGap     `json:"gaps,omitempty"`
	Sections []ManifestSection `json:"sections,omitempty"`
}

// ManifestSection is one summary section's token account of what the budget
// kept: the heading's text without its leading "## ", the estimated tokens of
// the visible lines it owns as rendered (unprefixed), and how many of its lines
// are visible. The heading line itself belongs to its section. It is manifest
// accounting only — the collector maps ManifestEntry onto RecalledEntry field
// by field, so nothing here reaches the API.
type ManifestSection struct {
	Name   string `json:"name"`
	Tokens int    `json:"tokens"`
	Lines  int    `json:"lines"`
}

// ManifestGap is one hidden absolute line range [FromLine, ToLine].
type ManifestGap struct {
	FromLine int `json:"from_line"`
	ToLine   int `json:"to_line"`
}

// NormalizeMemoryPath resolves one raw path against an agent's memory roots
// into (scope, normalized path) — the one alias map behind manifests, tool
// results and citation matching. Accepted forms: project-relative
// (`MEMORY.md`, `extensions/ad_hoc/notes/<file>.md`), `global/`-prefixed,
// absolute paths under either scope's memory root, and the
// `projects/<key>/...` alias for the session's own project. `./`, `..`,
// backslash and duplicate-slash forms are cleaned the way the filesystem
// resolves them; case is preserved, and `global/`-prefixed input resolves to
// the bare path under the global scope (ScopeGlobal), never a path that keeps
// the prefix. A path resolving to something a memory root carries but is not a
// memory file — an authored skill, a context-save checkpoint, a pipeline
// working file (see isMemoryFile) — is refused with everything else the map
// does not recognize: the recall ledger counts memory files only. ok=false for
// anything else: the caller skips it, never guesses.
func NormalizeMemoryPath(roots Roots, projectKey, raw string) (scope ScopeKind, path string, ok bool) {
	scope, path, ok = resolveMemoryPath(roots, projectKey, raw)
	if !ok || !isMemoryFile(path) {
		return "", "", false
	}
	return scope, path, true
}

// resolveMemoryPath is the alias map itself: which scope a raw path names and
// the memory-root-relative path it resolves to, without judging whether the
// resolved path is a memory file.
func resolveMemoryPath(roots Roots, projectKey, raw string) (scope ScopeKind, path string, ok bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return "", "", false
	}
	projectRoot, globalRoot := scopeMemoryRoots(roots, projectKey)
	if absoluteMemoryPath(trimmed) {
		// Absolute: containment under one of the two roots decides the scope.
		// projects/<key> under the memories base is the same file as the
		// project root's copy — the alias form of the layout comment.
		base := slashRoot(roots.Base())
		switch {
		case projectRoot != nil && underDir(trimmed, slashRoot(projectRoot.MemoryRoot)):
			return ScopeProject, relSlash(slashRoot(projectRoot.MemoryRoot), trimmed), true
		case underDir(trimmed, slashRoot(globalRoot.MemoryRoot)):
			return ScopeGlobal, relSlash(slashRoot(globalRoot.MemoryRoot), trimmed), true
		case underDir(trimmed, base) && projectKey != "":
			rel := relSlash(base, trimmed)
			if rest, found := cutDirAlias(rel, "projects", projectKey); found {
				return ScopeProject, rest, true
			}
			return "", "", false
		default:
			return "", "", false
		}
	}
	cleaned := pathClean(trimmed)
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." || absoluteMemoryPath(cleaned) {
		return "", "", false
	}
	if rest, found := cutDirAlias(cleaned, "global", ""); found {
		if rest == "" {
			return "", "", false
		}
		return ScopeGlobal, rest, true
	}
	if projectKey != "" {
		if rest, found := cutDirAlias(cleaned, "projects", projectKey); found && rest != "" {
			return ScopeProject, rest, true
		}
	}
	// A projects/... path that did not match this session's key names another
	// scope's tree, not a file of this project — never guessed into a
	// project-relative file.
	if _, found := cutDirAlias(cleaned, "projects", ""); found {
		return "", "", false
	}
	// Everything else is project-relative by the memories_* tools' addressing.
	return ScopeProject, cleaned, true
}

// absoluteMemoryPath reports whether a slash path is an absolute filesystem
// path on any supported platform: a leading "/" on POSIX, or a Windows drive
// prefix ("C:/..."). An absolute path is never a memory-root-relative path.
func absoluteMemoryPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

// slashRoot is a memory root in the slash form the alias map compares paths in.
func slashRoot(root string) string { return filepath.ToSlash(root) }

// underDir reports whether path is root itself or lives under it.
func underDir(path, root string) bool {
	root = strings.TrimSuffix(root, "/")
	return path == root || strings.HasPrefix(path, root+"/")
}

// relSlash returns path relative to root as a slash path, cleaned.
func relSlash(root, path string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(path, strings.TrimSuffix(root, "/")), "/")
	return pathClean(rel)
}

// cutDirAlias strips a leading "<dir>/" (and, when key is non-empty, the
// following "<key>/") segment pair from a cleaned slash path.
func cutDirAlias(cleaned, dir, key string) (string, bool) {
	rest, found := strings.CutPrefix(cleaned, dir+"/")
	if !found {
		if cleaned != dir {
			return "", false
		}
		rest = ""
	}
	if key == "" {
		return rest, true
	}
	alias, found := strings.CutPrefix(rest, key+"/")
	if !found {
		return "", false
	}
	return alias, true
}

// pathClean normalizes a slash path the way the filesystem resolves it: `.`
// and `..` segments fold, duplicate slashes and a trailing slash collapse,
// case is preserved. A leading `..` (a path that escapes the root) survives
// for the caller's own bounds check to refuse.
func pathClean(p string) string {
	if p == "" {
		return ""
	}
	return path.Clean(p)
}

// RecallKindForPath classifies a normalized memory path: the injected summary,
// an ad-hoc note, or any other memory file.
func RecallKindForPath(path string) string {
	switch {
	case path == "memory_summary.md":
		return RecallKindSummary
	case strings.HasPrefix(path, AdHocNotesDir+"/"):
		return RecallKindNote
	default:
		return RecallKindFile
	}
}

// snapshotFromLines builds a bounded snapshot from consecutive source lines
// starting at startLine. Lines longer than RecallMaxLineRunes are cut with an
// ellipsis; past RecallMaxSnapshotLines lines the snapshot stops (a citation
// naming a line beyond the cap validates against nothing and reports
// unavailable — honest, never fabricated).
func snapshotFromLines(startLine int, lines []string) *RecallSnapshot {
	if len(lines) == 0 {
		return nil
	}
	capped := make([]RecallSnapshotLine, 0, len(lines))
	for i, text := range lines {
		if len(capped) >= RecallMaxSnapshotLines {
			break
		}
		capped = append(capped, RecallSnapshotLine{Number: startLine + i, Text: clipLine(text)})
	}
	return &RecallSnapshot{StartLine: capped[0].Number, Lines: capped}
}

// snapshotBounds returns the first and last absolute line numbers of a
// snapshot; false when it is nil or empty.
func snapshotBounds(snapshot *RecallSnapshot) (int, int, bool) {
	if snapshot == nil || len(snapshot.Lines) == 0 {
		return 0, 0, false
	}
	return snapshot.Lines[0].Number, snapshot.Lines[len(snapshot.Lines)-1].Number, true
}

// clipLine caps one line's runes.
func clipLine(text string) string {
	runes := []rune(text)
	if len(runes) <= RecallMaxLineRunes {
		return text
	}
	return string(runes[:RecallMaxLineRunes]) + "…"
}

// excerptOf is an entry's display excerpt: a passage of up to
// RecallExcerptMaxLines lines from the visible content. Leading and trailing
// blank lines are dropped, interior blank lines keep the passage's paragraph
// breaks, and each line is capped at RecallExcerptMaxRunes. All-blank content
// yields "".
func excerptOf(lines []string) string {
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
	if end-start > RecallExcerptMaxLines {
		end = start + RecallExcerptMaxLines
	}
	excerptLines := make([]string, 0, end-start)
	for _, line := range lines[start:end] {
		line = strings.TrimSuffix(line, "\r")
		runes := []rune(line)
		if len(runes) > RecallExcerptMaxRunes {
			line = string(runes[:RecallExcerptMaxRunes]) + "…"
		}
		excerptLines = append(excerptLines, line)
	}
	return strings.Join(excerptLines, "\n")
}

// rfc3339 formats stored unix seconds the gateway's convention: RFC3339 UTC.
func rfc3339(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

// RecallCollector aggregates one session tree's memory recall out of persisted
// rows: the frozen instruction manifests, the persisted tool calls and
// results, and the structured citations plan 583 stores on assistant messages.
// Both surfaces — the gateway handler and the TUI — run this one collector, so
// the numbers cannot drift between them.
type RecallCollector struct {
	store *state.SessionStore
	roots Roots
}

// NewRecallCollector builds the collector over one primary agent's session
// store and memory roots. roots must be the agent's own (ResolveRootsForAgent),
// never the shared home.
func NewRecallCollector(store *state.SessionStore, roots Roots) (*RecallCollector, error) {
	if store == nil || store.DB() == nil {
		return nil, fmt.Errorf("recall collector needs a session store")
	}
	if strings.TrimSpace(roots.workspaceRoot) == "" {
		return nil, fmt.Errorf("recall collector needs the agent's memory roots")
	}
	return &RecallCollector{store: store, roots: roots}, nil
}

// Collect returns the recall view of sessionID's tree: the session itself as
// "main" plus every descendant found by a breadth-first walk over
// fb_sessions.parent_session_id, same primary agent only.
func (c *RecallCollector) Collect(ctx context.Context, sessionID string) (*MemoryRecall, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return &MemoryRecall{Recalled: []RecalledEntry{}, Cited: []CitationRecord{}, Sessions: []SessionRef{}}, nil
	}
	owned, err := c.store.HasSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !owned {
		return nil, fmt.Errorf("%w: %s", state.ErrSessionNotOwned, sessionID)
	}
	cwd, _, _, err := c.store.SessionWorkingDir(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	projectKey := ProjectKey(cwd)

	tree, err := c.sessionTree(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	// Best effort: the stored rows are repaired when the store allows it, and a
	// store that refuses the write still owes the caller a read.
	backfillMissingCitationParts(ctx, c.store, tree)

	// One working-directory cache for the whole walk: every session resolves
	// its relative file paths against its own persisted directory, and the
	// root's is already in hand from the project key read above.
	cwds := map[string]*sessionDir{sessionID: {loaded: true, dir: strings.TrimSpace(cwd)}}

	merged := make(map[string]*recalledSeed)
	var citations []citationSeed
	for _, node := range tree {
		records, sessionCitations, err := c.collectSession(ctx, node, projectKey, cwds)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			mergeRecalled(merged, record)
		}
		citations = append(citations, sessionCitations...)
	}

	recall := &MemoryRecall{
		Recalled: []RecalledEntry{},
		Cited:    []CitationRecord{},
		Sessions: sessionRefs(tree),
	}
	entries := sortedRecalled(merged)
	for _, entry := range entries {
		recall.Recalled = append(recall.Recalled, entry)
	}
	byName := make(map[string]RecalledEntry, len(entries))
	for _, entry := range entries {
		byName[entry.Scope+"|"+entry.Path] = entry
	}
	c.matchCitations(citations, projectKey, byName)
	recall.Cited = filterCitations(citations, entries)
	recall.Counts = countsOf(len(recall.Recalled), recall.Cited)
	return recall, nil
}

// sessionNode is one session in the walk: its id, its role in the tree and its
// row title (a subagent's persisted name, when one exists).
type sessionNode struct {
	id    string
	role  string
	title string
}

// sessionTree enumerates the session's tree breadth-first, same agent only
// (ListChildSessions filters on the store's agent). Bounded by
// RecallMaxSessions; a cycle-safe visited set guards a malformed tree.
func (c *RecallCollector) sessionTree(ctx context.Context, rootID string) ([]sessionNode, error) {
	tree := []sessionNode{{id: rootID, role: RecallRoleMain}}
	visited := map[string]bool{rootID: true}
	for i := 0; i < len(tree) && len(tree) < RecallMaxSessions; i++ {
		children, err := c.store.ListChildSessions(ctx, tree[i].id)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if visited[child.ID] || len(tree) >= RecallMaxSessions {
				continue
			}
			visited[child.ID] = true
			tree = append(tree, sessionNode{id: child.ID, role: RecallRoleSubagent, title: strings.TrimSpace(child.Title)})
		}
	}
	return tree, nil
}

// sessionRefs carries the walked sessions into the response.
func sessionRefs(tree []sessionNode) []SessionRef {
	refs := make([]SessionRef, 0, len(tree))
	for _, node := range tree {
		ref := SessionRef{ID: node.id, Role: node.role}
		if node.role == RecallRoleSubagent && node.title != "" {
			ref.Name = node.title
		}
		refs = append(refs, ref)
	}
	return refs
}

// recalledSeed is the merge key's value: the entry being built plus the raw
// first-seen instant used to keep the earliest arrival.
type recalledSeed struct {
	entry RecalledEntry
	at    int64
}

// mergeRecalled keeps one entry per normalized (scope, path); the earliest
// arrival wins first-seen and its source. A duplicate read of the same file
// never grows the recalled total, but every window the model was shown stays
// in the snapshot so a citation can point at any of them.
func mergeRecalled(merged map[string]*recalledSeed, record recalledSeed) {
	name := record.entry.Scope + "|" + record.entry.Path
	existing, ok := merged[name]
	if !ok {
		merged[name] = &record
		return
	}
	existing.entry.Snapshot = unionSnapshots(existing.entry.Snapshot, record.entry.Snapshot)
	if record.at > 0 && (existing.at <= 0 || record.at < existing.at) {
		existing.entry.FirstSeen = record.entry.FirstSeen
		existing.entry.Source = record.entry.Source
		existing.entry.Kind = record.entry.Kind
		existing.entry.Tokens = record.entry.Tokens
		existing.entry.Excerpt = record.entry.Excerpt
		existing.at = record.at
	}
	// An arrival that carried no token estimate never zeroes one another
	// arrival of the same file already made: a nonzero count wins over none.
	if existing.entry.Tokens == 0 && record.entry.Tokens > 0 {
		existing.entry.Tokens = record.entry.Tokens
	}
}

// unionSnapshots merges two snapshots into one line-number-sorted snapshot
// capped at RecallMaxSnapshotLines. Line numbers stay absolute and gaps a
// source never showed stay gaps; a line both snapshots hold keeps a's text.
func unionSnapshots(a, b *RecallSnapshot) *RecallSnapshot {
	if a == nil || len(a.Lines) == 0 {
		return b
	}
	if b == nil || len(b.Lines) == 0 {
		return a
	}
	textByNumber := make(map[int]string, len(a.Lines)+len(b.Lines))
	for _, line := range a.Lines {
		textByNumber[line.Number] = line.Text
	}
	for _, line := range b.Lines {
		if _, seen := textByNumber[line.Number]; !seen {
			textByNumber[line.Number] = line.Text
		}
	}
	numbers := make([]int, 0, len(textByNumber))
	for number := range textByNumber {
		numbers = append(numbers, number)
	}
	sort.Ints(numbers)
	if len(numbers) > RecallMaxSnapshotLines {
		numbers = numbers[:RecallMaxSnapshotLines]
	}
	lines := make([]RecallSnapshotLine, 0, len(numbers))
	for _, number := range numbers {
		lines = append(lines, RecallSnapshotLine{Number: number, Text: textByNumber[number]})
	}
	return &RecallSnapshot{StartLine: lines[0].Number, Lines: lines}
}

// sortedRecalled finalizes entries: deterministic order (scope, path) and
// stable response ids off that order.
func sortedRecalled(merged map[string]*recalledSeed) []RecalledEntry {
	seeds := make([]*recalledSeed, 0, len(merged))
	for _, seed := range merged {
		seeds = append(seeds, seed)
	}
	sort.Slice(seeds, func(i, j int) bool {
		if seeds[i].entry.Scope != seeds[j].entry.Scope {
			return seeds[i].entry.Scope < seeds[j].entry.Scope
		}
		return seeds[i].entry.Path < seeds[j].entry.Path
	})
	entries := make([]RecalledEntry, 0, len(seeds))
	for i, seed := range seeds {
		seed.entry.ID = "r" + strconv.Itoa(i+1)
		// The excerpt quotes what the merged snapshot holds, so duplicate reads
		// or search windows can never leave it describing one window while the
		// snapshot holds another. Entries without a snapshot (shell grep hits)
		// keep their own shown hit text.
		if seed.entry.Snapshot != nil && len(seed.entry.Snapshot.Lines) > 0 {
			seed.entry.Excerpt = excerptOf(snapshotLinesOf(seed.entry.Snapshot.Lines))
		}
		entries = append(entries, seed.entry)
	}
	return entries
}

// collectSession gathers one session's contributions: its manifest rows and
// its persisted messages. cwds is the whole walk's working-directory cache, so
// a session's own directory is read from the store once per Collect.
func (c *RecallCollector) collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir) ([]recalledSeed, []citationSeed, error) {
	records, err := c.collectManifests(ctx, node, projectKey)
	if err != nil {
		return nil, nil, err
	}
	rows, err := c.store.ListRecallMessages(ctx, node.id)
	if err != nil {
		return nil, nil, err
	}
	agent := agentOfRole(node.role)
	// The collector reads a narrow slice of each row: an assistant row's tool
	// calls and memory citation, and the results of the calls that can carry
	// memory evidence. Decoding only that — never state.ParseMessage's full
	// projection, and never a tool result no memory-aware call asked for —
	// keeps a large transcript tree inside the read's deadline.
	assistants := make([]recalledAssistant, 0, len(rows)/2)
	wanted := make(map[string]bool)
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Role)) != llm.RoleAssistant {
			continue
		}
		calls, citation, ok := parseRecallAssistantParts(row.PartsJSON)
		if !ok {
			continue
		}
		assistants = append(assistants, recalledAssistant{
			message: llm.Message{Role: llm.RoleAssistant, ToolCalls: calls, MemoryCitation: citation},
			at:      row.CreatedAt,
		})
		for _, call := range calls {
			id := strings.TrimSpace(call.ID)
			if id == "" || wanted[id] {
				continue
			}
			if c.callReadsResult(ctx, node, projectKey, call, cwds) {
				wanted[id] = true
			}
		}
	}
	// A tool result is normally a later row than the call that asked for it,
	// so the results are gathered after the assistant pass has named the calls
	// whose results the collector reads.
	results := make(map[string]string, len(wanted))
	if len(wanted) > 0 {
		for _, row := range rows {
			if strings.ToLower(strings.TrimSpace(row.Role)) != llm.RoleTool {
				continue
			}
			id, ok := recallToolCallID(row.PartsJSON)
			if !ok || !wanted[id] {
				continue
			}
			if text := recallToolText(row.Content, row.PartsJSON); text != "" {
				results[id] = text
			}
		}
	}
	var citations []citationSeed
	for _, assistant := range assistants {
		citations = append(citations, citationsOfMessage(assistant.message, assistant.at, node, agent)...)
		for _, call := range assistant.message.ToolCalls {
			records = append(records, c.recordOfToolCall(ctx, node, projectKey, agent, call, results[call.ID], assistant.at, cwds)...)
		}
	}
	return records, citations, nil
}

// callReadsResult reports whether a persisted tool call's result is one
// recordOfToolCall will read: a memories_* call always is, a read_file only
// when its path resolves into a memory root, and a shell only when its command
// is a grep whose shown hits the collector parses.
func (c *RecallCollector) callReadsResult(ctx context.Context, node sessionNode, projectKey string, call llm.ToolCall, cwds map[string]*sessionDir) bool {
	switch strings.TrimSpace(call.Function.Name) {
	case "memories_read", "memories_search":
		return true
	case "read_file":
		_, _, ok := c.resolveFileToolPath(ctx, node, projectKey, readArgPath(call.Function.Arguments), cwds)
		return ok
	case "shell":
		return shellGrepCommand(call.Function.Arguments)
	default:
		return false
	}
}

// recalledAssistant is one assistant row kept between the collector's two
// passes: the parsed message (its tool calls and memory citation) and the
// instant the row was written.
type recalledAssistant struct {
	message llm.Message
	at      int64
}

// recallAssistantPart is the typed shape of the assistant parts the collector
// reads: tool_calls, memory_citation and a compaction marker. It leaves out
// text, reasoning carry and tool-display parts, whose decode is what made
// state.ParseMessage cost seconds across a large transcript tree.
type recallAssistantPart struct {
	Type             string `json:"type"`
	EncryptedContent string `json:"encrypted_content"`
	ToolCalls        []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
	Entries    []llm.MemoryCitationEntry `json:"entries"`
	RolloutIDs []string                  `json:"rollout_ids"`
}

// recallToolMetaPart is the typed shape of the tool parts needed to decide
// whether a tool row's result is one the collector reads. Text and display
// facts are left out, so an unread result is never decoded.
type recallToolMetaPart struct {
	Type             string `json:"type"`
	ToolCallID       string `json:"tool_call_id"`
	EncryptedContent string `json:"encrypted_content"`
}

type recallToolTextPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Label    string `json:"label"`
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type"`
	Source   struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		Data      string `json:"data"`
		MediaType string `json:"media_type"`
	} `json:"source"`
}

// parseRecallAssistantParts reads the evidence the collector uses from one
// assistant row: its tool calls and memory citation, matching what
// state.ParseMessage produces for the same row. ok is false for a compaction
// row (which ParseMessage reports with an empty role and the collector skips).
// A parts blob the typed shape cannot decode falls back to state.ParseMessage
// so an exotic row keeps the exact behavior.
func parseRecallAssistantParts(partsJSON string) (calls []llm.ToolCall, citation *llm.MemoryCitation, ok bool) {
	raw := strings.TrimSpace(partsJSON)
	if raw == "" || raw == "[]" {
		return nil, nil, true
	}
	var parts []recallAssistantPart
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		parsed, ok := parseRecallMessageFallback(llm.RoleAssistant, "", partsJSON)
		if !ok {
			return nil, nil, false
		}
		return parsed.ToolCalls, parsed.MemoryCitation, true
	}
	compactionChecked, citationSeen := false, false
	for _, part := range parts {
		typ := strings.TrimSpace(part.Type)
		// state.ParseMessage checks compaction before the role switch and
		// stops at the first compaction-type part, so the check follows the
		// same first-part rule.
		if !compactionChecked && (typ == state.PartTypeCompaction || typ == "compaction_summary") {
			compactionChecked = true
			if strings.TrimSpace(part.EncryptedContent) != "" {
				return nil, nil, false
			}
			continue
		}
		switch typ {
		case state.PartTypeToolCalls:
			for _, rawCall := range part.ToolCalls {
				name := strings.TrimSpace(rawCall.Function.Name)
				if name == "" {
					continue
				}
				callType := strings.TrimSpace(rawCall.Type)
				if callType == "" {
					callType = llm.ToolTypeFunction
				}
				calls = append(calls, llm.ToolCall{
					ID:   strings.TrimSpace(rawCall.ID),
					Type: callType,
					Function: llm.FunctionCall{
						Name:      name,
						Arguments: strings.TrimSpace(rawCall.Function.Arguments),
					},
				})
			}
		case state.PartTypeMemoryCitation:
			if !citationSeen {
				citationSeen = true
				if len(part.Entries) > 0 || len(part.RolloutIDs) > 0 {
					citation = &llm.MemoryCitation{Entries: part.Entries, RolloutIDs: part.RolloutIDs}
				}
			}
		}
	}
	return calls, citation, true
}

// parseRecallMessageFallback decodes one row through state.ParseMessage for an
// exotic parts blob the typed recall shapes cannot decode. Normal rows never
// take this path; it exists so such rows keep the exact behavior.
func parseRecallMessageFallback(role, content, partsJSON string) (llm.Message, bool) {
	parsed, ok := state.ParseMessage(role, content, partsJSON)
	if !ok || strings.TrimSpace(parsed.Role) == "" {
		return llm.Message{}, false
	}
	return parsed, true
}

// recallToolCallID returns the call id a tool row answers. ok is false for a
// row the collector skips: a compaction row (ParseMessage gives it an empty
// role) or parts carrying no tool_call_id. A tool row's text and display parts
// are not decoded.
func recallToolCallID(partsJSON string) (string, bool) {
	raw := strings.TrimSpace(partsJSON)
	if raw == "" || raw == "[]" {
		return "", false
	}
	var parts []recallToolMetaPart
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		parsed, ok := parseRecallMessageFallback(llm.RoleTool, "", partsJSON)
		if !ok {
			return "", false
		}
		return strings.TrimSpace(parsed.ToolCallID), true
	}
	compactionChecked, id := false, ""
	for _, part := range parts {
		typ := strings.TrimSpace(part.Type)
		if !compactionChecked && (typ == state.PartTypeCompaction || typ == "compaction_summary") {
			compactionChecked = true
			if strings.TrimSpace(part.EncryptedContent) != "" {
				return "", false
			}
			continue
		}
		if typ == state.PartTypeToolResultMeta {
			id = strings.TrimSpace(part.ToolCallID)
		}
	}
	if id == "" {
		return "", false
	}
	return id, true
}

// recallToolText extracts a tool row's visible text the way state.ParseMessage's
// ToolResultMessage does: its non-empty text parts joined by newlines, falling
// back to the row's stored content when the parts blob is empty, unreadable or
// carries no text.
func recallToolText(content, partsJSON string) string {
	fallback := func() string {
		if strings.TrimSpace(content) != "" {
			return content
		}
		return ""
	}
	raw := strings.TrimSpace(partsJSON)
	if raw == "" || raw == "[]" {
		return fallback()
	}
	var parts []recallToolTextPart
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		if parsed, ok := parseRecallMessageFallback(llm.RoleTool, content, partsJSON); ok {
			return parsed.TextContent()
		}
		return fallback()
	}
	// Mirror ParseMessageParts' content construction: text, image and file
	// reference parts all count as visible content (so any of them suppresses
	// the fallback to stored content), while TextContent only keeps the text.
	var texts []string
	hasContent := false
	for _, part := range parts {
		switch typ := strings.TrimSpace(part.Type); typ {
		case "text":
			if strings.TrimSpace(part.Text) != "" {
				hasContent = true
				texts = append(texts, part.Text)
			}
		case "image":
			switch strings.TrimSpace(part.Source.Type) {
			case "url":
				if strings.TrimSpace(part.Source.URL) != "" {
					hasContent = true
				}
			case "base64":
				if strings.TrimSpace(part.Source.Data) != "" || strings.TrimSpace(part.Source.MediaType) != "" {
					hasContent = true
				}
			}
		case state.PartTypeFileReference:
			label := strings.TrimSpace(part.Label)
			text := label
			if text == "" {
				text = strings.TrimSpace(part.FileID)
			}
			if mimeType := strings.TrimSpace(part.MimeType); mimeType != "" {
				text = strings.TrimSpace(text + " (" + mimeType + ")")
			}
			if text != "" {
				hasContent = true
				texts = append(texts, "[attachment] "+text)
			}
		}
	}
	if !hasContent {
		return fallback()
	}
	return strings.Join(texts, "\n")
}

// collectManifests reads the session's frozen instruction manifests and turns
// every entry into an injected-recall record. The manifest row's updated_at is
// the freeze instant — when the content entered context. Each entry's path is
// normalized through the same alias map citations and tool reads use, so a
// manifest row written under `global/` addressing and a citation written in
// any other alias are one key; a row whose path resolves to a different scope
// than the one it declares is skipped rather than booked to the wrong ledger.
func (c *RecallCollector) collectManifests(ctx context.Context, node sessionNode, projectKey string) ([]recalledSeed, error) {
	rows, err := c.store.ListSessionPromptStateByPrefix(ctx, node.id, MemoryInstructionStateKey+"|")
	if err != nil {
		return nil, err
	}
	var records []recalledSeed
	for _, row := range rows {
		if !strings.HasSuffix(row.Key, MemoryInstructionManifestSuffix) {
			continue // the instruction row itself: bytes, not entries
		}
		var manifest InstructionManifest
		if err := json.Unmarshal([]byte(row.Value), &manifest); err != nil {
			continue // a row the writer never wrote: skip, not guess
		}
		for _, entry := range manifest.Entries {
			normScope, normPath, ok := NormalizeMemoryPath(c.roots, projectKey, entry.Path)
			if !ok || string(normScope) != entry.Scope {
				continue
			}
			snapshot := boundedSnapshot(entry.Snapshot)
			excerpt := entry.Excerpt
			if snapshot != nil && len(snapshot.Lines) > 0 {
				excerpt = excerptOf(snapshotLinesOf(snapshot.Lines))
			}
			records = append(records, recalledSeed{
				entry: RecalledEntry{
					Scope:  string(normScope),
					Path:   normPath,
					Kind:   entry.Kind,
					Source: entry.Source,
					FirstSeen: RecallFirstSeen{
						At:        rfc3339(row.UpdatedAt),
						SessionID: node.id,
						Agent:     agentOfRole(node.role),
					},
					Tokens:   entry.Tokens,
					Excerpt:  excerpt,
					Snapshot: snapshot,
				},
				at: row.UpdatedAt,
			})
		}
	}
	return records, nil
}

// agentOfRole maps the tree role to the response's agent vocabulary.
func agentOfRole(role string) string {
	if role == RecallRoleMain {
		return RecallAgentMain
	}
	return RecallAgentSubagent
}

// boundedSnapshot caps a stored snapshot to the collector's limits (the
// manifest writer already bounds its own; this guards rows from other eras).
func boundedSnapshot(snapshot *RecallSnapshot) *RecallSnapshot {
	if snapshot == nil || len(snapshot.Lines) == 0 {
		return nil
	}
	if len(snapshot.Lines) <= RecallMaxSnapshotLines {
		return snapshot
	}
	lines := make([]string, 0, RecallMaxSnapshotLines)
	for _, line := range snapshot.Lines[:RecallMaxSnapshotLines] {
		lines = append(lines, line.Text)
	}
	return snapshotFromLines(snapshot.Lines[0].Number, lines)
}

// recordOfToolCall turns one persisted tool call into recall records. Only
// reads and searches of memory count: memories_list shows paths, not content,
// and is explicitly not a recalled entry.
func (c *RecallCollector) recordOfToolCall(ctx context.Context, node sessionNode, projectKey string, agent string, call llm.ToolCall, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
	name := strings.TrimSpace(call.Function.Name)
	switch name {
	case "memories_read":
		return c.recordMemoryRead(node, projectKey, agent, call.Function.Arguments, result, at)
	case "memories_search":
		return c.recordMemorySearch(node, projectKey, agent, result, at)
	case "read_file":
		return c.recordFileRead(ctx, node, projectKey, agent, call.Function.Arguments, result, at, cwds)
	case "shell":
		return c.recordShellGrep(ctx, node, projectKey, agent, call.Function.Arguments, result, at, cwds)
	default:
		return nil
	}
}

// seed is the shared constructor for one tool-sourced recall record.
func (c *RecallCollector) seed(node sessionNode, agent string, scope ScopeKind, path, source string, at int64, contentLines []string, contentStart int) recalledSeed {
	kind := RecallKindForPath(path)
	return recalledSeed{
		entry: RecalledEntry{
			Scope:  string(scope),
			Path:   path,
			Kind:   kind,
			Source: source,
			FirstSeen: RecallFirstSeen{
				At:        rfc3339(at),
				SessionID: node.id,
				Agent:     agent,
			},
			Tokens:   approxTokens(len(strings.Join(contentLines, "\n"))),
			Excerpt:  excerptOf(contentLines),
			Snapshot: snapshotFromLines(contentStart, contentLines),
		},
		at: at,
	}
}

// recordMemoryRead folds a memories_read result: the response's own path, start
// line and omitted range anchor the content the model saw.
func (c *RecallCollector) recordMemoryRead(node sessionNode, projectKey string, agent, args, result string, at int64) []recalledSeed {
	var response struct {
		Path            string `json:"path"`
		StartLineNumber int    `json:"start_line_number"`
		Content         string `json:"content"`
		OmittedFromLine int    `json:"omitted_from_line"`
		OmittedToLine   int    `json:"omitted_to_line"`
	}
	if err := json.Unmarshal([]byte(result), &response); err != nil || response.Content == "" {
		return nil
	}
	// The result's own path is what the model was shown; prefer it when it
	// normalizes (retryMemoryPath may have resolved a different alias than
	// the argument named).
	scope, path, ok := NormalizeMemoryPath(c.roots, projectKey, response.Path)
	if !ok {
		scope, path, ok = NormalizeMemoryPath(c.roots, projectKey, readArgPath(args))
	}
	if !ok {
		return nil
	}
	numbered := readSnapshotLines(response.Content, response.StartLineNumber, response.OmittedFromLine, response.OmittedToLine)
	if len(numbered) == 0 {
		return nil
	}
	seed := c.seed(node, agent, scope, path, RecallSourceRead, at, snapshotLinesOf(numbered), numbered[0].Number)
	// The response's own numbers are the only absolute line numbers the model
	// saw: a budget cut jumps over the lines it hid, so the snapshot follows
	// the response instead of a running counter that would renumber the tail.
	seed.entry.Snapshot = snapshotFromNumbered(numbered)
	return []recalledSeed{seed}
}

// readSnapshotLines maps a memories_read response back onto the absolute file
// line numbers the response reports: the visible head runs from the response's
// start line, the cut marker line stands for no file line at all, and the
// visible tail resumes one line after the range the cut hid. Where the marker
// sits is the head's length, which the reported numbers give even when the
// head is empty and the content opens on the marker. Lines are split with the
// file's own line semantics, so a trailing newline ends the last line instead
// of inventing an empty one.
func readSnapshotLines(content string, startLine, omittedFrom, omittedTo int) []RecallSnapshotLine {
	lines := textLines(content)
	if len(lines) == 0 {
		return nil
	}
	cut := omittedFrom > 0 && omittedTo >= omittedFrom
	marker := max(0, omittedFrom-startLine)
	number := startLine
	out := make([]RecallSnapshotLine, 0, len(lines))
	for index, text := range lines {
		if cut && index == marker {
			number = omittedTo + 1
			cut = false
			continue
		}
		out = append(out, RecallSnapshotLine{Number: number, Text: text})
		number++
	}
	return out
}

// recordMemorySearch folds a memories_search result: one seed per shown match
// window; mergeRecalled unions all windows of one file into one recalled entry.
func (c *RecallCollector) recordMemorySearch(node sessionNode, projectKey string, agent, result string, at int64) []recalledSeed {
	var response struct {
		Matches []struct {
			Path                   string `json:"path"`
			MatchLineNumber        int    `json:"match_line_number"`
			ContentStartLineNumber int    `json:"content_start_line_number"`
			Content                string `json:"content"`
		} `json:"matches"`
	}
	if err := json.Unmarshal([]byte(result), &response); err != nil {
		return nil
	}
	var records []recalledSeed
	for _, match := range response.Matches {
		scope, path, ok := NormalizeMemoryPath(c.roots, projectKey, match.Path)
		if !ok {
			continue
		}
		lines := strings.Split(match.Content, "\n")
		records = append(records, c.seed(node, agent, scope, path, RecallSourceSearch, at, lines, match.ContentStartLineNumber))
	}
	return records
}

// recordFileRead folds a generic read_file whose result carries `NN| text`
// absolute-numbered lines. read_file addresses the session's filesystem, so
// its file_path is resolved as a filesystem path; only one that lands inside a
// memory root is recalled.
func (c *RecallCollector) recordFileRead(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
	scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, readArgPath(args), cwds)
	if !ok {
		return nil
	}
	numbered, parsed := parseNumberedLines(result)
	if !parsed {
		return nil
	}
	seed := c.seed(node, agent, scope, path, RecallSourceRead, at, snapshotLinesOf(numbered), numbered[0].Number)
	// seed numbers its lines start+i; a read's own `NN|` prefixes are the only
	// absolute numbers the model saw, so a gap between them survives instead of
	// being filled by a running counter.
	seed.entry.Snapshot = snapshotFromNumbered(numbered)
	return []recalledSeed{seed}
}

// recordShellGrep folds a shell grep's shown hits. The command text decides
// whether the result is grep output at all (the persisted arguments are the
// only evidence); hit paths are filesystem paths and are resolved as such — a
// hit that cannot be resolved from persisted data is skipped, never guessed.
// Only the hits the result actually shows are recorded: the sampling caps mean
// everything else never entered context. The shell tool persists its result as
// a JSON envelope (`stdout`/`stderr`/`exit_code`), so the hits come out of its
// stdout; every shown hit of one file lands in that entry's snapshot under the
// line number it was shown at, so a citation into any grepped line resolves.
func (c *RecallCollector) recordShellGrep(ctx context.Context, node sessionNode, projectKey string, agent, args, result string, at int64, cwds map[string]*sessionDir) []recalledSeed {
	if !shellGrepCommand(args) {
		return nil
	}
	output, ok := shellGrepOutput(result)
	if !ok {
		return nil
	}
	hits := parseGrepHits(output)
	if len(hits) == 0 {
		return nil
	}
	type shownFile struct {
		scope  ScopeKind
		path   string
		byLine map[int]string
	}
	order := make([]string, 0, len(hits))
	byFile := make(map[string]*shownFile, len(hits))
	for _, hit := range hits {
		scope, path, ok := c.resolveFileToolPath(ctx, node, projectKey, hit.file, cwds)
		if !ok {
			continue
		}
		name := string(scope) + "|" + path
		file, seen := byFile[name]
		if !seen {
			file = &shownFile{scope: scope, path: path, byLine: map[int]string{}}
			byFile[name] = file
			order = append(order, name)
		}
		if _, dup := file.byLine[hit.line]; !dup {
			file.byLine[hit.line] = hit.text
		}
	}
	records := make([]recalledSeed, 0, len(order))
	for _, name := range order {
		file := byFile[name]
		numbers := make([]int, 0, len(file.byLine))
		for number := range file.byLine {
			numbers = append(numbers, number)
		}
		sort.Ints(numbers)
		if len(numbers) > RecallMaxSnapshotLines {
			numbers = numbers[:RecallMaxSnapshotLines]
		}
		lines := make([]RecallSnapshotLine, 0, len(numbers))
		for _, number := range numbers {
			lines = append(lines, RecallSnapshotLine{Number: number, Text: clipLine(file.byLine[number])})
		}
		texts := snapshotLinesOf(lines)
		records = append(records, recalledSeed{
			entry: RecalledEntry{
				Scope:  string(file.scope),
				Path:   file.path,
				Kind:   RecallKindForPath(file.path),
				Source: RecallSourceSearch,
				FirstSeen: RecallFirstSeen{
					At:        rfc3339(at),
					SessionID: node.id,
					Agent:     agent,
				},
				Tokens:   approxTokens(len(strings.Join(texts, "\n"))),
				Excerpt:  excerptOf(texts),
				Snapshot: &RecallSnapshot{StartLine: lines[0].Number, Lines: lines},
			},
			at: at,
		})
	}
	return records
}

// shellGrepCommand reports whether a persisted shell call is a grep whose
// shown hits the collector parses, false for every other command.
func shellGrepCommand(args string) bool {
	var input struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &input); err != nil {
		return false
	}
	return LooksLikeGrepCommand(input.Command)
}

// shellGrepOutput unwraps the shell tool's persisted JSON envelope and returns
// the stdout the hits were shown in. A result that is not an envelope (a bare
// text row, a fixture) is returned unchanged; a broken envelope yields false
// rather than being scanned as if it were hits.
func shellGrepOutput(result string) (string, bool) {
	trimmed := strings.TrimSpace(result)
	if !strings.HasPrefix(trimmed, "{") {
		return result, true
	}
	var envelope struct {
		Stdout string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil {
		return "", false
	}
	return envelope.Stdout, true
}

// sessionDir memoizes one session's persisted working directory for one
// Collect pass — the whole session tree shares the map — so a transcript with
// many file reads, and a tree with many sessions, asks the store once.
type sessionDir struct {
	loaded bool
	dir    string
}

// sessionWorkingDir is the calling session's own persisted project directory
// (the session row written at birth) — the base every relative filesystem path
// of a generic file tool is resolved against. It is never the workspace root.
func (c *RecallCollector) sessionWorkingDir(ctx context.Context, node sessionNode, cwds map[string]*sessionDir) string {
	entry, ok := cwds[node.id]
	if !ok {
		entry = &sessionDir{}
		cwds[node.id] = entry
	}
	if !entry.loaded {
		entry.loaded = true
		if cwd, _, _, err := c.store.SessionWorkingDir(ctx, node.id); err == nil {
			entry.dir = strings.TrimSpace(cwd)
		}
	}
	return entry.dir
}

// resolveFileToolPath resolves one path a generic file tool addressed —
// read_file's file_path, a shell grep hit — into a recalled entry. Such a path
// is a filesystem path: absolute, or relative to the session's own project
// directory, never a memories_* path relative to a memory root. No project
// workspace holds memory files — they exist only under FOREBRAIN_HOME — so a
// relative path only names a memory file when the session itself works inside
// one, and a relative path with no persisted directory is skipped, never
// guessed.
func (c *RecallCollector) resolveFileToolPath(ctx context.Context, node sessionNode, projectKey, raw string, cwds map[string]*sessionDir) (ScopeKind, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if absoluteMemoryPath(slashed) {
		return NormalizeMemoryPath(c.roots, projectKey, slashed)
	}
	cwd := c.sessionWorkingDir(ctx, node, cwds)
	if cwd == "" {
		return "", "", false
	}
	joined := strings.TrimSuffix(strings.ReplaceAll(cwd, "\\", "/"), "/") + "/" + slashed
	return NormalizeMemoryPath(c.roots, projectKey, joined)
}

// LooksLikeGrepCommand reports whether a shell command line is a grep whose
// output is `file:line:text` hits: grep, egrep, fgrep, ack, or ripgrep with a
// pattern. pkg/tool cannot be imported here (it imports this package), so the
// predicate lives here and the semantic filter that shapes the persisted
// output delegates to it — one predicate, no drift.
func LooksLikeGrepCommand(command string) bool {
	return grepLeadingUtilIs(command, "grep", "egrep", "fgrep", "ack") ||
		(grepLeadingUtilIs(command, "rg") && grepHasPattern(command))
}

// grepHasPattern reports whether an rg invocation carries a search pattern
// (as opposed to `rg --files`, which is a path lister).
func grepHasPattern(cmd string) bool {
	return strings.Contains(cmd, "--files-with-matches") ||
		strings.Contains(cmd, "-l ") ||
		(!strings.Contains(cmd, "--files") && grepLeadingUtilIs(cmd, "rg"))
}

// grepLeadingUtilIs reports whether the last pipeline segment's first word is
// one of names, ignoring env-var assignments and common wrappers.
func grepLeadingUtilIs(cmd string, names ...string) bool {
	seg := grepLastPipelineSegment(cmd)
	fields := strings.Fields(seg)
	for len(fields) > 0 {
		word := fields[0]
		// Skip `VAR=value` prefixes and simple wrappers.
		if strings.Contains(word, "=") && !strings.HasPrefix(word, "-") {
			fields = fields[1:]
			continue
		}
		if word == "sudo" || word == "command" || word == "time" {
			fields = fields[1:]
			continue
		}
		break
	}
	if len(fields) == 0 {
		return false
	}
	base := fields[0]
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	for _, n := range names {
		if base == n {
			return true
		}
	}
	return false
}

// grepLastPipelineSegment returns the final stage of a pipeline, which is what
// actually produced the text; a trailing pager still shows the upstream tool's
// format, so the stage before it is returned.
func grepLastPipelineSegment(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	// Split on | but not ||.
	parts := []string{}
	start := 0
	for i := 0; i < len(cmd); i++ {
		if cmd[i] != '|' {
			continue
		}
		if i+1 < len(cmd) && cmd[i+1] == '|' {
			i++
			continue
		}
		if i > 0 && cmd[i-1] == '|' {
			continue
		}
		parts = append(parts, cmd[start:i])
		start = i + 1
	}
	parts = append(parts, cmd[start:])
	last := strings.TrimSpace(parts[len(parts)-1])
	// A trailing pager/limiter still shows the upstream tool's format.
	for _, passthrough := range []string{"head", "tail", "cat", "more", "less", "tee", "sort", "uniq"} {
		if fields := strings.Fields(last); len(fields) > 0 && fields[0] == passthrough && len(parts) > 1 {
			return strings.TrimSpace(parts[len(parts)-2])
		}
	}
	return last
}

// grepHit is one shown `file:line:text` hit.
type grepHit struct {
	file string
	line int
	text string
}

// parseGrepHits reads both shapes FilterGrep leaves in a tool result: the raw
// `file:line:text` lines (single file or few hits) and the grouped
// `N matches in M files` / `file (k)` / `  line: text` form. Only shown hits
// come back — the `… +N more` tails are counts, not context.
func parseGrepHits(result string) []grepHit {
	if strings.Contains(result, "matches in ") && strings.Contains(result, " files") {
		return parseGroupedGrepHits(result)
	}
	return parseRawGrepHits(result)
}

// parseRawGrepHits reads raw `file:line:text` lines; anything else on the way
// (a header, a summary, an error) is skipped rather than guessed at.
func parseRawGrepHits(result string) []grepHit {
	var hits []grepHit
	for _, line := range strings.Split(result, "\n") {
		if hit, ok := parseGrepHitLine(line); ok {
			hits = append(hits, hit)
		}
	}
	return hits
}

// parseGroupedGrepHits reads the grouped form: a `file (count)` header names
// the file its indented `line: text` hits belong to.
func parseGroupedGrepHits(result string) []grepHit {
	var hits []grepHit
	file := ""
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "  ") {
			if file == "" {
				continue
			}
			numberText, text, ok := strings.Cut(strings.TrimSpace(line), ": ")
			if !ok {
				continue
			}
			number, err := strconv.Atoi(strings.TrimSpace(numberText))
			if err != nil || number < 1 {
				continue
			}
			hits = append(hits, grepHit{file: file, line: number, text: text})
			continue
		}
		if header, ok := strings.CutSuffix(line, ")"); ok {
			if idx := strings.LastIndex(header, " ("); idx >= 0 {
				file = strings.TrimSpace(header[:idx])
				continue
			}
		}
		if !strings.Contains(line, ": ") && !strings.HasPrefix(line, "…") && line != "" {
			// A raw hit outside the grouped form (small outputs mix shapes).
			if hit, ok := parseGrepHitLine(line); ok {
				hits = append(hits, hit)
			}
		}
	}
	return hits
}

// parseGrepHitLine reads one `file:line:text` line. A path may carry spaces
// and a Windows drive prefix whose colon belongs to the path; the shown text
// may carry colons of its own, so the split is the first colon after the path
// and never a re-split of the text.
func parseGrepHitLine(line string) (grepHit, bool) {
	line = strings.TrimSuffix(line, "\r")
	file, rest, ok := strings.Cut(line, ":")
	if !ok {
		return grepHit{}, false
	}
	// A Windows drive prefix (`C:/...`, `C:\...`) keeps its colon inside the
	// path: the path/line split is the next colon, not this one.
	if len(file) == 1 && ((file[0] >= 'A' && file[0] <= 'Z') || (file[0] >= 'a' && file[0] <= 'z')) {
		pathPart, tail, found := strings.Cut(rest, ":")
		if !found {
			return grepHit{}, false
		}
		file, rest = file+":"+pathPart, tail
	}
	if file == "" || strings.HasPrefix(file, "\"") {
		return grepHit{}, false
	}
	numberText, text, ok := strings.Cut(rest, ":")
	if !ok {
		return grepHit{}, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(numberText))
	if err != nil || number < 1 {
		return grepHit{}, false
	}
	return grepHit{file: file, line: number, text: text}, true
}

// readArgPath reads the path argument a persisted tool call carries:
// memories_* name it `path`, read_file `file_path`.
func readArgPath(args string) string {
	var decoded struct {
		Path     string `json:"path"`
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal([]byte(args), &decoded); err != nil {
		return ""
	}
	if strings.TrimSpace(decoded.FilePath) != "" {
		return decoded.FilePath
	}
	return decoded.Path
}

// citationSeed is one persisted citation part entry waiting to be matched
// against the recalled set.
type citationSeed struct {
	recalledName string // scope|path after normalization; "" until matched
	path         string
	lineStart    int
	lineEnd      int
	note         string
	at           int64
	sessionID    string
	agent        string
}

// citationsOfMessage reads one assistant message's structured memory_citation
// part (plan 583's persisted record — never tags, never tool arguments) and
// normalizes each entry against the requested session's roots.
func citationsOfMessage(msg llm.Message, at int64, node sessionNode, agent string) []citationSeed {
	if msg.MemoryCitation == nil || len(msg.MemoryCitation.Entries) == 0 {
		return nil
	}
	seeds := make([]citationSeed, 0, len(msg.MemoryCitation.Entries))
	for _, entry := range msg.MemoryCitation.Entries {
		seeds = append(seeds, citationSeed{
			path:      entry.Path,
			lineStart: entry.LineStart,
			lineEnd:   entry.LineEnd,
			note:      entry.Note,
			at:        at,
			sessionID: node.id,
			agent:     agent,
		})
	}
	return seeds
}

// matchCitations normalizes every citation against the recalled set. A
// citation whose normalized path names no recalled entry is a fabrication:
// dropped here, with no record, no error and no response field.
func (c *RecallCollector) matchCitations(seeds []citationSeed, projectKey string, entries map[string]RecalledEntry) {
	for i := range seeds {
		scope, path, ok := NormalizeMemoryPath(c.roots, projectKey, seeds[i].path)
		if !ok {
			continue
		}
		name := string(scope) + "|" + path
		if _, recalled := entries[name]; recalled {
			seeds[i].recalledName = name
		}
	}
}

// filterCitations turns matched citation seeds into the response's records:
// one per distinct (path, range, note) per citing session, the first `at`
// kept, each carrying its source window intersected with the recalled
// snapshot or an honest unavailable answer.
func filterCitations(seeds []citationSeed, entries []RecalledEntry) []CitationRecord {
	byName := make(map[string]RecalledEntry, len(entries))
	for _, entry := range entries {
		byName[entry.Scope+"|"+entry.Path] = entry
	}
	seen := make(map[string]bool)
	records := make([]CitationRecord, 0, len(seeds))
	for _, seed := range seeds {
		if seed.recalledName == "" {
			continue
		}
		key := seed.recalledName + "|" + seed.sessionID + "|" +
			strconv.Itoa(seed.lineStart) + "-" + strconv.Itoa(seed.lineEnd) + "|" + seed.note
		if seen[key] {
			continue // an identical re-citation adds nothing
		}
		seen[key] = true
		entry := byName[seed.recalledName]
		record := CitationRecord{
			RecalledID: entry.ID,
			Path:       entry.Path,
			LineStart:  seed.lineStart,
			LineEnd:    seed.lineEnd,
			Note:       seed.note,
			At:         rfc3339(seed.at),
			SessionID:  seed.sessionID,
			Agent:      seed.agent,
		}
		record.Window, record.Available, record.UnavailableReason = citationWindow(entry, seed.lineStart, seed.lineEnd)
		records = append(records, record)
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].RecalledID != records[j].RecalledID {
			return records[i].RecalledID < records[j].RecalledID
		}
		if records[i].LineStart != records[j].LineStart {
			return records[i].LineStart < records[j].LineStart
		}
		return records[i].SessionID < records[j].SessionID
	})
	return records
}

// citationWindow intersects a citation's range with the entry's snapshot.
// Only lines the snapshot holds come back; an empty intersection — a range
// the model never saw, or an entry with no snapshot at all — is position
// unavailable, never a fabricated highlight.
func citationWindow(entry RecalledEntry, lineStart, lineEnd int) (*CitationWindow, bool, string) {
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) == 0 {
		return nil, false, "no source snapshot was recorded for this entry"
	}
	if lineStart < 1 || lineEnd < lineStart {
		return nil, false, "cited line range is not a valid 1-indexed range"
	}
	first, last, _ := snapshotBounds(entry.Snapshot)
	from, to := max(lineStart, first), min(lineEnd, last)
	window := &CitationWindow{StartLine: from, EndLine: to}
	for _, line := range entry.Snapshot.Lines {
		if line.Number >= from && line.Number <= to {
			window.Lines = append(window.Lines, line)
		}
	}
	if len(window.Lines) == 0 {
		return nil, false, "cited range falls outside the lines this session was shown"
	}
	window.StartLine = window.Lines[0].Number
	window.EndLine = window.Lines[len(window.Lines)-1].Number
	return window, true, ""
}

// countsOf sums the response counts: cited counts entries, not records, and
// cited_percent is round(100·cited/recalled), half away from zero.
func countsOf(recalled int, cited []CitationRecord) RecallCounts {
	counts := RecallCounts{Recalled: recalled}
	citedEntries := make(map[string]bool)
	for _, record := range cited {
		citedEntries[record.RecalledID] = true
	}
	counts.Cited = len(citedEntries)
	if recalled > 0 {
		counts.CitedPercent = (100*counts.Cited*2 + recalled) / (recalled * 2)
	}
	return counts
}

// parseNumberedLines reads a read_file result's `NN|text` lines and returns
// them with the absolute file numbers their own prefixes carry. The tool may
// put a note line IN FRONT of the content (a budget cut, a skill path repair)
// and a note or refusal after it: leading lines that are not numbered content
// are skipped, and the first non-numbered line after content ends the block.
// Numbers come from the prefix, never from a running counter, so a gap in what
// was shown stays a gap.
func parseNumberedLines(result string) ([]RecallSnapshotLine, bool) {
	var lines []RecallSnapshotLine
	for _, line := range strings.Split(result, "\n") {
		numberText, text, ok := strings.Cut(line, "|")
		number, err := strconv.Atoi(strings.TrimSpace(numberText))
		if !ok || err != nil || number < 1 {
			if len(lines) == 0 {
				continue
			}
			break
		}
		lines = append(lines, RecallSnapshotLine{Number: number, Text: text})
	}
	if len(lines) == 0 {
		return nil, false
	}
	return lines, true
}

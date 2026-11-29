package state

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The project's plans/ directory is one place for every plan: the improve
// skill's numbered backlog and the plan files a plan-mode conversation writes
// share the directory, the NNN-<slug>.md naming and the README.md index. That
// sharing is why ownership, not recency, resolves a conversation's plan: see
// State.PlanFiles.

// planSetTruncationMarker is appended verbatim when a plan set's concatenated
// document passes maxPlanDocumentBytes. It names the files the reader can open
// instead, because the document is what the approval card and the plan review
// prompt carry.
const planSetTruncationMarker = "\n\n[truncated: the set continues in the plan files listed above]"

// maxPlanDocumentBytes caps the concatenated document of a plan set. Each
// member is already capped at maxListedPlanBytes; the set as a whole is carried
// in one approval prompt and one review prompt, so it gets its own ceiling.
const maxPlanDocumentBytes = 1 << 20

// PlanDir returns the project's shared plan directory: <projectRoot>/plans.
//
// An empty projectRoot falls back to <stateRoot>/plans — the one remaining
// state-area location, for gateway and channel runs with no launch project. A
// plans/ directory that resolves outside the resolved project root also falls
// back there.
//
// That second rule is a load-bearing guard, not tidiness. The write guard
// admits whatever this returns (it is the "allowed plan path"), and it admits
// it lexically first, then through the resolved parent directory: a symlinked
// spelling of the plan directory is still the plan directory. A repository can
// carry `plans -> ~/.forebrain`, so if this returned <projectRoot>/plans
// unexamined, a plan-mode write to `<projectRoot>/plans/x.md` would land in the
// user's home without an approval. The plan directory is inside the project or
// it is not the plan directory.
func PlanDir(projectRoot, stateRoot string) string {
	fallback := filepath.Join(strings.TrimSpace(stateRoot), "plans")
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return fallback
	}
	dir := filepath.Join(root, "plans")
	resolvedDir := resolvePlanPath(dir)
	resolvedRoot := resolvePlanPath(root)
	if resolvedDir == "" || resolvedRoot == "" || !planPathWithin(resolvedDir, resolvedRoot) {
		return fallback
	}
	return dir
}

// resolvePlanPath reports the directory a path really names, following
// symlinks through the deepest existing ancestor when the path itself does not
// exist yet. It is the resolution tool.normalizeRootPath performs; that package
// imports this one, so the helper cannot be shared and is mirrored here.
func resolvePlanPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if abs, err := filepath.Abs(raw); err == nil && abs != "" {
		raw = abs
	}
	raw = filepath.Clean(raw)
	if resolved, err := filepath.EvalSymlinks(raw); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	parent := raw
	for {
		if _, err := os.Stat(parent); err == nil {
			resolvedParent, resolveErr := filepath.EvalSymlinks(parent)
			if resolveErr != nil {
				return ""
			}
			rel, relErr := filepath.Rel(parent, raw)
			if relErr != nil {
				return ""
			}
			return filepath.Clean(filepath.Join(resolvedParent, rel))
		}
		next := filepath.Dir(parent)
		if next == parent {
			return ""
		}
		parent = next
	}
}

// planPathWithin reports whether the already-resolved path lands inside the
// already-resolved root. The root itself counts; a sibling or a parent does not.
func planPathWithin(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// PlanSet is the plan material a conversation's approval, review and execution
// cover, resolved by OWNERSHIP (State.PlanFiles) and never by "newest in the
// shared directory". README.md is never a phase.
//
// Entry is the file a surface navigates to and the path an approval names; for
// a set it is the README.md index when there is one. Phases is non-empty only
// for a set and holds the owned NNN files in execution order.
type PlanSet struct {
	Entry  PlanFile
	Phases []PlanFile
}

// IsSet reports whether the conversation's episode produced more than one plan
// file, which makes it a multi-phase plan set.
func (s PlanSet) IsSet() bool { return len(s.Phases) > 0 }

// EntryPath is the path navigation and approval surfaces name: the single plan
// file, or the set's index.
func (s PlanSet) EntryPath() string { return s.Entry.Path }

// PhasePaths lists a set's phase files in execution order; nil for a single
// plan.
func (s PlanSet) PhasePaths() []string {
	if !s.IsSet() {
		return nil
	}
	out := make([]string, 0, len(s.Phases))
	for _, p := range s.Phases {
		out = append(out, p.Path)
	}
	return out
}

// CurrentPath is the file the reminder calls the "current plan file": the most
// recently modified phase the conversation authored, or the entry for a single
// plan (and for a conversation that has not planned yet).
func (s PlanSet) CurrentPath() string {
	if !s.IsSet() {
		return s.Entry.Path
	}
	newest := s.Phases[0]
	for _, p := range s.Phases[1:] {
		if p.UpdatedAt.After(newest.UpdatedAt) {
			newest = p
		}
	}
	return newest.Path
}

// Document is the text approval, review and display surfaces render. A single
// plan is its own text; a set is its phase files concatenated under a labelled
// separator, never the README.md index — that index is the whole project's
// backlog and has no place in an approval card.
func (s PlanSet) Document() string {
	if !s.IsSet() {
		return strings.TrimSpace(s.Entry.Markdown)
	}
	var b strings.Builder
	for i, p := range s.Phases {
		chunk := fmt.Sprintf("\n\n---\n\n**Plan file %d/%d: %s**\n\n", i+1, len(s.Phases), p.Name) + strings.TrimSpace(p.Markdown)
		if b.Len()+len(chunk) > maxPlanDocumentBytes {
			room := maxPlanDocumentBytes - b.Len() - len(planSetTruncationMarker)
			if room > 0 {
				b.WriteString(truncateUTF8(chunk, room))
			}
			b.WriteString(planSetTruncationMarker)
			break
		}
		b.WriteString(chunk)
	}
	return strings.TrimSpace(b.String())
}

// truncateUTF8 returns at most n bytes of s without splitting a rune.
func truncateUTF8(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// utf8RuneStart reports whether b is the first byte of a rune.
func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// PlanSetForSession resolves the plan material one conversation's episode
// produced: the files State.PlanFiles records, filtered to those still present
// as regular .md files directly inside the project's plan directory and ordered
// by NNN. A conversation that has written nothing resolves to an empty single
// plan whose path does not exist yet.
//
// Nothing here reads the shared README.md's links to decide membership. That is
// what makes cross-conversation bleed impossible rather than unlikely: the
// improve skill and every other conversation write into the same directory, and
// none of them is ever this conversation's plan.
func PlanSetForSession(projectRoot, stateRoot, sessionID string) PlanSet {
	dir := PlanDir(projectRoot, stateRoot)
	st, err := Get(stateRoot, sessionID)
	if err != nil {
		st = State{Mode: ModeAgent}
	}
	owned := ownedPlanFiles(dir, st.PlanFiles)
	switch len(owned) {
	case 0:
		return PlanSet{Entry: PlanFile{Path: filepath.Join(dir, "plan.md")}}
	case 1:
		return PlanSet{Entry: owned[0]}
	}
	entry := owned[0]
	if readme, ok := readPlanFile(filepath.Join(dir, "README.md")); ok {
		entry = readme
	}
	return PlanSet{Entry: entry, Phases: owned}
}

// ownedPlanFiles turns recorded paths into plan files, in execution order.
//
// Each path must name a regular file directly inside dir: a subdirectory is not
// a plan, and a symlink is refused even when it resolves into dir, so an owned
// path that somebody later replaces with a link cannot carry the document's
// read outside the directory. README.md is the shared index, never a phase.
func ownedPlanFiles(dir string, paths []string) []PlanFile {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" || len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]PlanFile, 0, len(paths))
	for _, raw := range paths {
		p := filepath.Clean(strings.TrimSpace(raw))
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if !samePlanDir(filepath.Dir(p), dir) {
			continue
		}
		pf, ok := readPlanFile(p)
		if !ok || strings.EqualFold(pf.Name, "README.md") {
			continue
		}
		out = append(out, pf)
	}
	sortPlanFiles(out)
	return out
}

// samePlanDir reports whether two spellings name the same directory. The
// ownership record carries whatever spelling the write used, while the directory
// comes from the resolver, and on a platform whose temp root is a symlink
// (/var -> /private/var) the two differ for the very same directory. A region is
// a place, not a spelling: the same rule the write guard applies.
func samePlanDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ra, rb := resolvePlanPath(ca), resolvePlanPath(cb)
	return ra != "" && ra == rb
}

// readPlanFile reads one plan file, refusing anything that is not a regular,
// non-hidden .md file. Text larger than a plan is carried as the record without
// its body rather than blanking the surrounding list.
func readPlanFile(path string) (PlanFile, bool) {
	name := filepath.Base(path)
	if strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".md") {
		return PlanFile{}, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return PlanFile{}, false
	}
	pf := PlanFile{Path: path, Name: name, UpdatedAt: info.ModTime()}
	if info.Size() <= maxListedPlanBytes {
		if b, readErr := os.ReadFile(path); readErr == nil {
			pf.Markdown = strings.TrimSpace(string(b))
		}
	}
	return pf, true
}

// sortPlanFiles orders plans by their NNN prefix, the shared numbering plan
// mode and the improve skill both continue. Files without one (an import, a
// hand-written note) sort after the numbered ones by name.
func sortPlanFiles(plans []PlanFile) {
	sort.SliceStable(plans, func(i, j int) bool {
		ni, numberedI := planNumber(plans[i].Name)
		nj, numberedJ := planNumber(plans[j].Name)
		if numberedI && numberedJ && ni != nj {
			return ni < nj
		}
		if numberedI != numberedJ {
			return numberedI
		}
		return plans[i].Name < plans[j].Name
	})
}

// planNumber reads the NNN prefix of a plan file name ("007-fix.md" -> 7).
func planNumber(name string) (int, bool) {
	i := 0
	for i < len(name) && name[i] >= '0' && name[i] <= '9' {
		i++
	}
	if i == 0 || i == len(name) || name[i] != '-' {
		return 0, false
	}
	n, err := strconv.Atoi(name[:i])
	if err != nil {
		return 0, false
	}
	return n, true
}

// PlansForProject lists every plan file in the project's plan directory,
// newest first, for browsing the history. README.md is included: it is a plan
// document of the directory. "Current" stays ownership-resolved, so a browser
// may show another writer's file without that file ever becoming this
// conversation's plan.
func PlansForProject(projectRoot, stateRoot string) ([]PlanFile, error) {
	dir := PlanDir(projectRoot, stateRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var plans []PlanFile
	for _, e := range entries {
		if !isPlanMarkdown(e) {
			continue
		}
		if pf, ok := readPlanFile(filepath.Join(dir, e.Name())); ok {
			plans = append(plans, pf)
		}
	}
	sort.SliceStable(plans, func(i, j int) bool {
		if plans[i].UpdatedAt.Equal(plans[j].UpdatedAt) {
			return plans[i].Name < plans[j].Name
		}
		return plans[i].UpdatedAt.After(plans[j].UpdatedAt)
	})
	return plans, nil
}

// RecordPlanOwnership appends absPath to a session's PlanFiles, de-duplicated,
// through Get -> append -> Set. README.md is skipped: the shared index is not a
// phase, and recording it would make every episode a "set" and pour the whole
// project backlog into its approval card.
//
// Callers serialize: tool.State.RecordPlanWrite holds its mutex across this
// call, because Set overwrites the whole record and a lost update would drop a
// phase from the set.
func RecordPlanOwnership(stateRoot, sessionID, absPath string) error {
	raw := strings.TrimSpace(absPath)
	if raw == "" {
		return nil
	}
	p := filepath.Clean(raw)
	if strings.EqualFold(filepath.Base(p), "README.md") {
		return nil
	}
	st, err := Get(stateRoot, sessionID)
	if err != nil {
		st = State{Mode: ModeAgent}
	}
	for _, existing := range st.PlanFiles {
		if filepath.Clean(existing) == p {
			return nil
		}
	}
	st.PlanFiles = append(st.PlanFiles, p)
	return Set(stateRoot, sessionID, st)
}

// CopySessionPlanOwnership copies the source session's PlanFiles onto the
// target's mode record. /fork uses it: the plan files themselves are project
// artifacts already on disk, so only the ownership travels.
func CopySessionPlanOwnership(stateRoot, fromSessionID, toSessionID string) error {
	from := strings.TrimSpace(fromSessionID)
	to := strings.TrimSpace(toSessionID)
	if from == "" || to == "" || from == to {
		return nil
	}
	src, err := Get(stateRoot, from)
	if err != nil {
		return err
	}
	if len(src.PlanFiles) == 0 {
		return nil
	}
	dst, err := Get(stateRoot, to)
	if err != nil {
		dst = State{Mode: ModeAgent}
	}
	seen := make(map[string]struct{}, len(dst.PlanFiles))
	for _, p := range dst.PlanFiles {
		seen[filepath.Clean(p)] = struct{}{}
	}
	for _, p := range src.PlanFiles {
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		dst.PlanFiles = append(dst.PlanFiles, clean)
	}
	return Set(stateRoot, to, dst)
}

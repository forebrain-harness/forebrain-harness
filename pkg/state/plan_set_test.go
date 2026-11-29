package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ownPlans records a set of plan files as a session's own and persists it. It
// is the one seam these tests use to say "this conversation wrote that file",
// because ownership is what the resolver reads.
func ownPlans(t *testing.T, stateRoot, sid string, paths ...string) {
	t.Helper()
	if err := Set(stateRoot, sid, State{Mode: ModePlan, PlanFiles: paths}); err != nil {
		t.Fatalf("Set(%s): %v", sid, err)
	}
}

// projectPlansDir makes a temp project root and its plans/ directory.
func projectPlansDir(t *testing.T) (projectRoot, dir string) {
	t.Helper()
	projectRoot = t.TempDir()
	dir = filepath.Join(projectRoot, "plans")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	return projectRoot, dir
}

// T1: a conversation that authored nothing has no plan document.
func TestPlanSetNoOwnershipIsEmptyDocument(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	writePlanFile(t, dir, "999-someone-else.md", "# Not mine", time.Now())

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("empty ownership resolved a set: %+v", set.Phases)
	}
	if got := set.Document(); got != "" {
		t.Errorf("Document=%q want empty", got)
	}
	if want := filepath.Join(PlanDir(projectRoot, stateRoot), "plan.md"); set.EntryPath() != want {
		t.Errorf("EntryPath=%q want %q", set.EntryPath(), want)
	}
}

// T2: one owned file is a single plan, and the document is its text.
func TestPlanSetSingleOwnedFileDocument(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	want := "# 001 Foundation\n\nShip the storage layer."
	writePlanFile(t, dir, "001-foundation.md", want, time.Now())
	ownPlans(t, stateRoot, "cli-a", filepath.Join(dir, "001-foundation.md"))

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("one phase should not be a set: %+v", set.Phases)
	}
	if got := set.Document(); got != want {
		t.Errorf("Document=%q want %q", got, want)
	}
	if set.CurrentPath() != set.EntryPath() {
		t.Errorf("CurrentPath=%q want EntryPath=%q", set.CurrentPath(), set.EntryPath())
	}
}

// T3: several owned files are a set ordered by NNN, not by modification time.
func TestPlanSetPhasesOrderByNNNNotMtime(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	base := time.Now().Add(-time.Hour)
	// The third phase is the OLDEST file and the first is the newest: any
	// mtime-driven ordering would reverse the set.
	writePlanFile(t, dir, "001-foundation.md", "# 001", base.Add(20*time.Minute))
	writePlanFile(t, dir, "002-storage.md", "# 002", base.Add(10*time.Minute))
	writePlanFile(t, dir, "003-surfaces.md", "# 003", base)
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "003-surfaces.md"),
		filepath.Join(dir, "001-foundation.md"),
		filepath.Join(dir, "002-storage.md"),
	)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if !set.IsSet() {
		t.Fatalf("three phases should be a set")
	}
	got := []string{set.Phases[0].Name, set.Phases[1].Name, set.Phases[2].Name}
	want := []string{"001-foundation.md", "002-storage.md", "003-surfaces.md"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("phase order=%v want %v", got, want)
	}
	// CurrentPath is the newest authored phase by mtime, not the last in NNN
	// order: the reminder names it as "the current plan file".
	if want := filepath.Join(dir, "001-foundation.md"); set.CurrentPath() != want {
		t.Errorf("CurrentPath=%q want %q", set.CurrentPath(), want)
	}
}

// T4: an owned file that is gone is dropped from the set.
func TestPlanSetDropsMissingOwnedFile(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	gone := filepath.Join(dir, "001-gone.md")
	kept := filepath.Join(dir, "002-kept.md")
	writePlanFile(t, dir, "002-kept.md", "# 002\n\nKept.", time.Now())
	ownPlans(t, stateRoot, "cli-a", gone, kept)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("a deleted phase must not survive as a set: %+v", set.Phases)
	}
	if set.EntryPath() != kept {
		t.Errorf("EntryPath=%q want %q", set.EntryPath(), kept)
	}
}

// T5 is the cross-talk regression: files another conversation or the improve
// skill wrote into the same shared directory never become this conversation's
// plan, however recently they were written.
func TestPlanSetIgnoresOtherWritersInSharedDirectory(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	base := time.Now().Add(-time.Hour)

	writePlanFile(t, dir, "001-mine.md", "# Mine", base)
	ownPlans(t, stateRoot, "cli-a", filepath.Join(dir, "001-mine.md"))
	// The improve skill's backlog and a concurrent conversation, both newer.
	writePlanFile(t, dir, "394-their-plan.md", "# Theirs", base.Add(time.Minute))
	writePlanFile(t, dir, "999-other.md", "# Someone else's plan", base.Add(time.Minute))

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("another writer's file became a phase: %+v", set.Phases)
	}
	if got := set.Document(); got != "# Mine" {
		t.Errorf("Document=%q want %q", got, "# Mine")
	}
	if strings.Contains(set.Document(), "Someone else's plan") || strings.Contains(set.Document(), "Theirs") {
		t.Errorf("Document leaked another writer's text: %q", set.Document())
	}
}

// T6: an owned file without an NNN prefix sorts after the numbered ones.
func TestPlanSetUnnumberedSortsAfterNumbered(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	writePlanFile(t, dir, "001-foundation.md", "# 001", time.Now())
	writePlanFile(t, dir, "imported-notes.md", "# Imported", time.Now())
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "imported-notes.md"),
		filepath.Join(dir, "001-foundation.md"),
	)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if got, want := set.Phases[0].Name, "001-foundation.md"; got != want {
		t.Errorf("first phase=%q want %q", got, want)
	}
	if got, want := set.Phases[1].Name, "imported-notes.md"; got != want {
		t.Errorf("second phase=%q want %q", got, want)
	}
}

// T7: a member larger than the per-plan cap arrives as the record without its
// body rather than blanking the set.
func TestPlanSetOversizeMemberCarriesNoMarkdown(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	big := strings.Repeat("x", maxListedPlanBytes+1024)
	writePlanFile(t, dir, "001-big.md", big, time.Now())
	writePlanFile(t, dir, "002-small.md", "# 002", time.Now())
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "001-big.md"),
		filepath.Join(dir, "002-small.md"),
	)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if len(set.Phases) != 2 {
		t.Fatalf("got %d phases, want 2", len(set.Phases))
	}
	if set.Phases[0].Markdown != "" {
		t.Errorf("oversize member carried %d bytes of markdown", len(set.Phases[0].Markdown))
	}
	if set.Phases[1].Markdown != "# 002" {
		t.Errorf("second member markdown=%q", set.Phases[1].Markdown)
	}
}

// T8: the set's document rendering is a pinned contract — a labelled separator
// before each phase, phases in execution order, README content never included.
func TestPlanSetDocumentRendersVerbatim(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	writePlanFile(t, dir, "001-foundation.md", "# 001\n\nFirst.", time.Now())
	writePlanFile(t, dir, "002-storage.md", "# 002\n\nSecond.", time.Now())
	writePlanFile(t, dir, "README.md", "# Index\n\n- 001\n- 002", time.Now())
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "001-foundation.md"),
		filepath.Join(dir, "002-storage.md"),
	)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	want := "---\n\n**Plan file 1/2: 001-foundation.md**\n\n# 001\n\nFirst." +
		"\n\n---\n\n**Plan file 2/2: 002-storage.md**\n\n# 002\n\nSecond."
	if got := set.Document(); got != want {
		t.Errorf("Document=\n%q\nwant\n%q", got, want)
	}
	if got := set.EntryPath(); got != filepath.Join(dir, "README.md") {
		t.Errorf("set EntryPath=%q want the README index", got)
	}
	if got, want := set.PhasePaths(), []string{filepath.Join(dir, "001-foundation.md"), filepath.Join(dir, "002-storage.md")}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("PhasePaths=%v want %v", got, want)
	}
}

// T9: with no launch project, plans fall back to <stateRoot>/plans — the one
// remaining state-area location.
func TestPlanDirFallsBackToStateRootWithoutProject(t *testing.T) {
	stateRoot := t.TempDir()
	if got, want := PlanDir("", stateRoot), filepath.Join(stateRoot, "plans"); got != want {
		t.Errorf("PlanDir(\"\", stateRoot)=%q want %q", got, want)
	}
	if got, want := PlanDir("   ", stateRoot), filepath.Join(stateRoot, "plans"); got != want {
		t.Errorf("PlanDir(blank)=%q want %q", got, want)
	}
}

// T10: with several phases and a README index, the entry is the index and the
// phases stay the owned files.
func TestPlanSetEntryIsReadmeWhenPresent(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	writePlanFile(t, dir, "001-foundation.md", "# 001", time.Now())
	writePlanFile(t, dir, "002-storage.md", "# 002", time.Now())
	writePlanFile(t, dir, "README.md", "# Index", time.Now())
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "001-foundation.md"),
		filepath.Join(dir, "002-storage.md"),
	)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if got, want := set.EntryPath(), filepath.Join(dir, "README.md"); got != want {
		t.Errorf("EntryPath=%q want %q", got, want)
	}
	// The set's Entry carries the index text for navigation, but Document is
	// still the phases: the shared index is not approval material.
	if strings.Contains(set.Document(), "# Index") {
		t.Errorf("Document rendered the shared index: %q", set.Document())
	}
}

// T11: ownership is de-duplicated, so a re-recorded path does not make a
// single plan look like a set.
func TestPlanSetDeduplicatesOwnership(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	p := filepath.Join(dir, "001-foundation.md")
	writePlanFile(t, dir, "001-foundation.md", "# 001", time.Now())
	ownPlans(t, stateRoot, "cli-a", p, p, filepath.Clean(p))

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("duplicate ownership became a set: %+v", set.Phases)
	}
}

// T12: agent -> plan starts a fresh episode and clears ownership.
func TestPlanSwitchAgentToPlanClearsOwnership(t *testing.T) {
	stateRoot := t.TempDir()
	if err := Set(stateRoot, "cli-a", State{Mode: ModeAgent, PlanFiles: []string{"/proj/plans/001.md"}}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	st, err := Switch(stateRoot, "cli-a", ModePlan)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if len(st.PlanFiles) != 0 {
		t.Errorf("agent->plan kept ownership: %v", st.PlanFiles)
	}
	stored, _ := Get(stateRoot, "cli-a")
	if len(stored.PlanFiles) != 0 {
		t.Errorf("persisted ownership survives agent->plan: %v", stored.PlanFiles)
	}
}

// T41: README.md is the shared index, never a phase. Writing 001 plus the index
// stays a single plan, and the index text never reaches the document.
func TestPlanOwnershipExcludesReadme(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	writePlanFile(t, dir, "001-foundation.md", "# 001", time.Now())
	writePlanFile(t, dir, "README.md", "# Index\n\n- 001-foundation.md (TODO)", time.Now())

	if err := RecordPlanOwnership(stateRoot, "cli-a", filepath.Join(dir, "001-foundation.md")); err != nil {
		t.Fatalf("RecordPlanOwnership(001): %v", err)
	}
	if err := RecordPlanOwnership(stateRoot, "cli-a", filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("RecordPlanOwnership(README): %v", err)
	}

	st, _ := Get(stateRoot, "cli-a")
	if len(st.PlanFiles) != 1 {
		t.Fatalf("PlanFiles=%v want just the phase", st.PlanFiles)
	}
	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Errorf("writing 001 plus README must stay a single plan, got %d phases", len(set.Phases))
	}
	if strings.Contains(set.Document(), "# Index") {
		t.Errorf("Document carried the index: %q", set.Document())
	}
}

// T42 is the symlink guard. A repository can carry `plans -> ~/.forebrain`, so
// the plan directory must resolve inside the project or fall back — otherwise
// the write guard would admit project-outside writes. An owned file swapped for
// a symlink is likewise not read.
func TestPlanDirRefusesEscapingSymlink(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot := t.TempDir()
	escape := t.TempDir() // stands in for the user's home
	if err := os.Symlink(escape, filepath.Join(projectRoot, "plans")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	got := PlanDir(projectRoot, stateRoot)
	if want := filepath.Join(stateRoot, "plans"); got != want {
		t.Errorf("PlanDir with escaping plans symlink=%q want fallback %q", got, want)
	}

	// A plans/ directory that resolves inside the project is still the project's
	// plans directory (a symlinked checkout spelling must keep working).
	okProject := t.TempDir()
	if err := os.Symlink(filepath.Join(okProject, "real-plans"), filepath.Join(okProject, "plans")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(okProject, "real-plans"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if got, want := PlanDir(okProject, stateRoot), filepath.Join(okProject, "plans"); got != want {
		t.Errorf("PlanDir with in-project symlink=%q want %q", got, want)
	}
}

// T42 (second half): an owned path that has become a symlink is filtered out,
// so the document never reads outside the plan directory.
func TestPlanSetRefusesSymlinkedOwnedFile(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# Outside the project"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	link := filepath.Join(dir, "001-link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	ownPlans(t, stateRoot, "cli-a", link)

	set := PlanSetForSession(projectRoot, stateRoot, "cli-a")
	if set.IsSet() {
		t.Fatalf("symlinked owned file became a phase: %+v", set.Phases)
	}
	if strings.Contains(set.Document(), "Outside the project") {
		t.Errorf("Document followed the symlink: %q", set.Document())
	}
}

// T45: past the document cap the text is cut and the truncation marker is
// appended verbatim, because the document is carried in one approval prompt.
func TestPlanSetDocumentTruncatesPastCap(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	half := strings.Repeat("y", maxPlanDocumentBytes/2+1024)
	writePlanFile(t, dir, "001-foundation.md", half, time.Now())
	writePlanFile(t, dir, "002-storage.md", half, time.Now())
	ownPlans(t, stateRoot, "cli-a",
		filepath.Join(dir, "001-foundation.md"),
		filepath.Join(dir, "002-storage.md"),
	)

	doc := PlanSetForSession(projectRoot, stateRoot, "cli-a").Document()
	if !strings.HasSuffix(doc, planSetTruncationMarker) {
		t.Errorf("document does not end with the truncation marker")
	}
	if len(doc) > maxPlanDocumentBytes {
		t.Errorf("document is %d bytes, past the %d cap", len(doc), maxPlanDocumentBytes)
	}
	if !strings.Contains(doc, "**Plan file 1/2: 001-foundation.md**") {
		t.Errorf("document lost the first phase header")
	}
}

// PlansForProject is the browse list: everything in the shared directory,
// README included, newest first.
func TestPlansForProjectListsSharedDirectory(t *testing.T) {
	stateRoot := t.TempDir()
	projectRoot, dir := projectPlansDir(t)
	base := time.Now().Add(-time.Hour)
	writePlanFile(t, dir, "001-foundation.md", "# 001", base)
	writePlanFile(t, dir, "README.md", "# Index", base.Add(time.Minute))
	writePlanFile(t, dir, "notes.txt", "not a plan", base.Add(2*time.Minute))

	plans, err := PlansForProject(projectRoot, stateRoot)
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 2 {
		t.Fatalf("got %d plans, want 2: %+v", len(plans), plans)
	}
	if plans[0].Name != "README.md" || plans[1].Name != "001-foundation.md" {
		t.Errorf("order=%q,%q want newest first", plans[0].Name, plans[1].Name)
	}
}

// A directory that does not exist yet is an empty list, not an error: most
// projects never plan.
func TestPlansForProjectMissingDirIsEmpty(t *testing.T) {
	plans, err := PlansForProject(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 0 {
		t.Errorf("got %d plans, want none", len(plans))
	}
}

package memory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// newInstructionRoots returns an agent's Roots plus a project key with an
// already-created project memory folder, the fixture every test in this file
// exercises. The global scope is left empty throughout: these tests are about
// the project-scope mechanics (tool guidance, pending notes, budget caps),
// which apply identically to either scope, so exercising one is enough and
// keeps the fixtures small.
func newInstructionRoots(t *testing.T) (Roots, string) {
	t.Helper()
	base := t.TempDir()
	roots, err := ResolveRootsForAgent(base)
	if err != nil {
		t.Fatal(err)
	}
	const projectKey = "-Test-project"
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	return roots, projectKey
}

func writeSummary(t *testing.T, root Root, body string) {
	t.Helper()
	if err := os.WriteFile(SummaryPath(root), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeNote(t *testing.T, root Root, filename, body string, modified time.Time) string {
	t.Helper()
	backend := Backend{Root: root.MemoryRoot}
	path, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, body)
	if err != nil {
		t.Fatal(err)
	}
	absolute := filepath.Join(root.MemoryRoot, filepath.FromSlash(path))
	if err := os.Chtimes(absolute, modified, modified); err != nil {
		t.Fatal(err)
	}
	return path
}

// The instruction describes the memory layout with absolute paths while the
// dedicated tools address files relative to the memory root, so when those
// tools are exposed the instruction has to say how to address them — otherwise
// a model copies an absolute layout path into memories_read and is told the
// path was not found. Reading a written note back by its returned path is the
// memories_add_ad_hoc_note description's rule, pinned in pkg/tool.
func TestRecallInstructionExplainsToolPathsWhenToolsAreExposed(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")

	withTools, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"memories_read",
		"relative to the\n  project memory base path above",
		"prefix `global/` for the global scope",
		// The injected summary is not opened again: it is cited by the line
		// numbers the instruction printed beside it.
		"already provided below",
		"line numbers shown beside its lines",
	} {
		if !strings.Contains(withTools, want) {
			t.Fatalf("instruction missing %q:\n%s", want, withTools)
		}
	}
	if strings.Contains(withTools, "{{") {
		t.Fatalf("unrendered placeholder:\n%s", withTools)
	}

	withoutTools, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(withoutTools, "memories_read") {
		t.Fatalf("tool guidance leaked without the tools:\n%s", withoutTools)
	}
	if strings.Contains(withoutTools, "{{") {
		t.Fatalf("unrendered placeholder:\n%s", withoutTools)
	}
	if !strings.Contains(withoutTools, "prefers concise updates") {
		t.Fatalf("summary missing:\n%s", withoutTools)
	}
}

// The first durable rule a user states arrives in a workspace whose memory
// folder is still empty — Phase 2 has never run, so there is no summary. If the
// capture rules waited for one, that rule could never be written down, and the
// store would stay empty for exactly the sessions that most need it.
func TestCaptureInstructionRendersBeforeAnyMemoryExists(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})

	instruction, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Capture: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Capturing memory", "memories_add_ad_hoc_note", root.MemoryRoot, "never quote wording the user did not literally send"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("capture instruction missing %q:\n%s", want, instruction)
		}
	}
	if strings.Contains(instruction, "{{") {
		t.Fatalf("unrendered placeholder:\n%s", instruction)
	}
	if strings.Contains(instruction, "Using stored memory") {
		t.Fatalf("recall section rendered without a summary:\n%s", instruction)
	}

	withoutTools, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Capture: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(withoutTools, "memories_add_ad_hoc_note") {
		t.Fatalf("tool guidance leaked without the tools:\n%s", withoutTools)
	}
	if !strings.Contains(withoutTools, filepath.Join(root.MemoryRoot, AdHocNotesDir)) {
		t.Fatalf("file path guidance missing:\n%s", withoutTools)
	}
}

// Capture defaults to writing nothing: the exception is a rule the user states
// about how to work, while a decision about what to build belongs to the
// artifact that records it. The obligations the old wording carried ("Before
// every reply", "the note is due now", "Doing what the user asked does not
// discharge the note") made every design ruling look like a standing rule, and
// the notes became a second, stale copy of the work itself.
func TestCaptureInstructionDefaultsToNoCapture(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)

	withTools, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Capture: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"writing nothing is the normal, correct outcome",
		"Decisions about what to build or change are not memory",
		"corrections to the artifact",
		"Never implementation mechanics",
		"a path or command the rule itself names",
		"does not replace the note",
		"An explicit request to remember, forget or update something always qualifies",
	} {
		if !strings.Contains(withTools, want) {
			t.Fatalf("capture instruction missing %q:\n%s", want, withTools)
		}
	}

	// The same negative contract on both variants: without the dedicated tools
	// the capture rules are the only thing telling the model what to note.
	withoutTools, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Capture: true})
	if err != nil {
		t.Fatal(err)
	}
	oldObligations := []string{"Before every reply", "the note is due now", "Doing what the user asked", "past decisions"}
	for _, rendered := range []string{withTools, withoutTools} {
		for _, unwanted := range oldObligations {
			if strings.Contains(rendered, unwanted) {
				t.Fatalf("capture instruction still carries %q:\n%s", unwanted, rendered)
			}
		}
	}
}

// The memory scaffolding is a fixed prompt prefix every session pays for.
// Plan 590 cut the three templates from the 6,989 bytes measured at d084d910
// to 4,833 (30.8%), and the capture template — the whole instruction an empty
// store renders — from 3,743 to 2,426. The ceilings hold that 30% cut so a
// later edit cannot silently regrow it.
func TestMemoryPromptTemplatesStayWithinTheirByteCeilings(t *testing.T) {
	const (
		// 70% of the 6,989 bytes the three templates measured at d084d910.
		templateCeiling = 4892
		// 70% of the 3,743 bytes capture.md measured at d084d910: with an
		// empty store the capture section is the whole instruction.
		captureCeiling = 2620
	)
	total := len(readPathInstruction) + len(captureInstruction) + len(pendingNotesInstruction)
	if total > templateCeiling {
		t.Fatalf("memory templates total %d bytes, ceiling %d", total, templateCeiling)
	}
	if len(captureInstruction) > captureCeiling {
		t.Fatalf("capture template is %d bytes, ceiling %d: the empty-store instruction grew back", len(captureInstruction), captureCeiling)
	}
	// Plan 583 replaced the tag block with the structured citation tool: the
	// tag contract must not come back with the prose.
	if strings.Contains(readPathInstruction, "oai-mem-citation") {
		t.Fatal("read_path.md reintroduced the tag citation block")
	}
	// The injected summary is cited by the line numbers printed beside it.
	if !strings.Contains(readPathInstruction, "already provided below") || !strings.Contains(readPathInstruction, "line numbers shown beside its lines") {
		t.Fatal("read_path.md lost the rule that the injected summary is already provided and cited by its shown line numbers")
	}
}

// Slimming the static scaffolding must not shrink what a filled store injects:
// both scopes' summaries and the pending notes still render up to the
// existing token budgets, numbered by their original file lines.
func TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	projectRoot := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	var projectLines, globalLines []string
	for i := 1; i <= 120; i++ {
		projectLines = append(projectLines, fmt.Sprintf("PROJECT %03d %s", i, strings.Repeat("p", 100)))
	}
	for i := 1; i <= 60; i++ {
		globalLines = append(globalLines, fmt.Sprintf("GLOBAL %03d %s", i, strings.Repeat("g", 100)))
	}
	writeSummary(t, projectRoot, strings.Join(projectLines, "\n"))
	if err := os.WriteFile(SummaryPath(globalRoot), []byte(strings.Join(globalLines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	for i := range 4 {
		name := fmt.Sprintf("2026-08-20T09-00-%02d-pending-%d.md", i, i)
		body := fmt.Sprintf("# Pending %d\n\nPending rule %d %s", i, i, strings.Repeat("n", 300))
		writeNote(t, projectRoot, name, body, base.Add(time.Duration(i)*time.Minute))
	}

	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey,
		InstructionOptions{Recall: true, Capture: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### Project memory",
		"1| PROJECT 001",
		"120| PROJECT 120",
		"### Global preferences (apply across every project)",
		"1| GLOBAL 001",
		"### extensions/ad_hoc/notes/2026-08-20T09-00-03-pending-3.md",
		"1| # Pending 3",
		"Capturing memory",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("filled instruction missing %q:\n%s", want, instruction)
		}
	}
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("a filled store should hit the budget cut:\n%s", instruction)
	}

	// Each scope's summary and the pending notes are bounded by their existing
	// token budgets, and still fill them rather than being trimmed by the
	// slimmer scaffolding. A line-granular cut can overshoot a budget by at
	// most the one line that crossed it.
	const lineOvershoot = 64
	summaryBudgets := map[string]int{
		string(ScopeProject): ReadPathProjectTokenBudget,
		string(ScopeGlobal):  ReadPathGlobalTokenBudget,
	}
	summaries := manifestEntriesOfKind(t, manifest, RecallKindSummary)
	if len(summaries) != 2 {
		t.Fatalf("summary entries = %d, want the project and the global summary: %+v", len(summaries), manifest.Entries)
	}
	for _, entry := range summaries {
		budget, ok := summaryBudgets[entry.Scope]
		if !ok {
			t.Fatalf("unexpected summary scope %q", entry.Scope)
		}
		if entry.Tokens > budget+lineOvershoot {
			t.Fatalf("%s summary rendered %d tokens, budget %d", entry.Scope, entry.Tokens, budget)
		}
		if entry.Tokens < budget/2 {
			t.Fatalf("%s summary rendered only %d tokens of its %d budget", entry.Scope, entry.Tokens, budget)
		}
	}
	var noteTokens int
	for _, entry := range manifestEntriesOfKind(t, manifest, RecallKindNote) {
		noteTokens += entry.Tokens
	}
	if noteTokens > PendingNotesTokenBudget+lineOvershoot {
		t.Fatalf("pending notes rendered %d tokens, budget %d", noteTokens, PendingNotesTokenBudget)
	}
	if noteTokens == 0 {
		t.Fatal("filled store injected no pending notes")
	}
}

// Nothing in the instruction may describe a capability the settings withhold: a
// turn told to capture with the memory switch off would write notes the user
// disabled, and a turn told to recall would surface memory they asked not to
// see.
func TestTurnInstructionHalvesFollowTheirSettings(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")

	recallOnly, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recallOnly, "Capturing memory") {
		t.Fatalf("capture rules rendered with generation off:\n%s", recallOnly)
	}

	captureOnly, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Capture: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(captureOnly, "prefers concise updates") {
		t.Fatalf("summary rendered with recall off:\n%s", captureOnly)
	}

	if !(InstructionOptions{}).Empty() {
		t.Fatal("disabled options must render nothing")
	}
	off, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(off) != "" {
		t.Fatalf("instruction rendered with memory off:\n%s", off)
	}
}

// A note only reaches the summary through a consolidation pass, which runs at
// startup behind a cooldown. Until then the note is the only copy of the rule,
// so the turn instruction has to carry it — otherwise the session right after a
// capture would ask the user to repeat what was just written down.
func TestPendingNotesAreSurfacedUntilConsolidated(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")
	consolidated := writeNote(t, root, "2026-08-19T09-00-00-old-lesson.md",
		"# Old lesson\n\nalready folded into MEMORY.md", time.Now().Add(-2*time.Hour))
	pending := writeNote(t, root, "2026-08-20T09-00-00-root-cause-only.md",
		"# Root cause only\n\nThe user requires fixes to address the root cause.", time.Now())

	if err := markConsolidationStart(root, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	instruction, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, pending) || !strings.Contains(instruction, "address the root cause") {
		t.Fatalf("pending note missing:\n%s", instruction)
	}
	if strings.Contains(instruction, consolidated) {
		t.Fatalf("already consolidated note re-injected:\n%s", instruction)
	}

	if err := markConsolidationStart(root, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after, pending) {
		t.Fatalf("note still pending after consolidation:\n%s", after)
	}
}

// With no marker no pass has ever run, so every note is still pending. Dropping
// them there would lose exactly the notes written before the first consolidation
// — the ones a brand-new store depends on.
func TestPendingNotesSurfaceWhenNoConsolidationHasRun(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")
	note := writeNote(t, root, "2026-08-20T09-00-00-first-rule.md", "# First rule\n\nbody", time.Now())

	instruction, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, note) {
		t.Fatalf("note missing before the first consolidation:\n%s", instruction)
	}
}

// Notes are surfaced newest first and capped: a store whose consolidation is
// failing keeps accumulating notes, and that must not grow the turn without
// bound or push out the rules captured most recently.
func TestPendingNotesAreCappedNewestFirst(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")
	base := time.Now().Add(-time.Duration(maxPendingNotes+5) * time.Minute)
	var newest, oldest string
	for i := range maxPendingNotes + 5 {
		name := "2026-08-20T09-00-" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "-lesson-" + string(rune('a'+i)) + ".md"
		path := writeNote(t, root, name, "# Lesson\n\nbody", base.Add(time.Duration(i)*time.Minute))
		if i == 0 {
			oldest = path
		}
		newest = path
	}

	instruction, err := RenderTurnInstruction(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, newest) {
		t.Fatalf("newest note dropped:\n%s", instruction)
	}
	if strings.Contains(instruction, oldest) {
		t.Fatalf("cap not applied, oldest note still injected:\n%s", instruction)
	}
}

// TestMemorySwitchGatesEveryMemoryPath pins the owner's one-switch rule (plan
// 205 §3.1): reading stored memories, generating new ones, and the dedicated
// memories_* tools are all the same decision, so a configuration can never
// enable one half of the feature without the others.
func TestMemorySwitchGatesEveryMemoryPath(t *testing.T) {
	for _, test := range []struct {
		name    string
		feature *bool
		want    bool
	}{
		{name: "switch on", feature: appcfg.BoolPtr(true), want: true},
		{name: "switch off", feature: appcfg.BoolPtr(false), want: false},
		{name: "unset defaults to on", feature: nil, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := &appcfg.Root{}
			cfg.Features.Memories = test.feature
			if got := Enabled(cfg); got != test.want {
				t.Fatalf("Enabled=%v want %v", got, test.want)
			}
			if got := SettingsFromConfig(cfg).Enabled; got != test.want {
				t.Fatalf("SettingsFromConfig().Enabled=%v want %v", got, test.want)
			}
			opts := InstructionOptionsFromConfig(cfg)
			if opts.Recall != test.want || opts.Capture != test.want || opts.MemoryTools != test.want {
				t.Fatalf("instruction options = %#v want every switch %v", opts, test.want)
			}
			if got := SessionModeFor(cfg); got != expectedMemoryMode(test.want) {
				t.Fatalf("SessionModeFor=%q want %q", got, expectedMemoryMode(test.want))
			}
		})
	}
}

func expectedMemoryMode(enabled bool) string {
	if enabled {
		return ThreadMemoryEnabled
	}
	return ThreadMemoryDisabled
}

// TestSyncGlobalPhase2InputsGathersEveryProjectsCandidates covers the
// mechanism that lets a cross-project user preference reach every project
// without the user restating it: each project's own global_candidates.md is
// gathered, tagged by project, into the global scope's promotion_candidates.md.
func TestSyncGlobalPhase2InputsGathersEveryProjectsCandidates(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	beta := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-beta"})
	empty := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-empty"})
	for _, root := range []Root{alpha, beta, empty} {
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(alpha.MemoryRoot, globalCandidatesFileName),
		[]byte("v1\n\n## Candidates\n\n- always run tests before saying you're done [confidence: high]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beta.MemoryRoot, globalCandidatesFileName),
		[]byte("v1\n\n## Candidates\n\n- answer in Chinese unless asked otherwise [confidence: high]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// empty's global_candidates.md does not exist at all, and a fourth project
	// directory is absent entirely — both must be tolerated, not just an empty file.

	global := roots.Scope(GlobalScope())
	if err := os.MkdirAll(global.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	found, err := syncGlobalPhase2Inputs(roots, global.MemoryRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("candidates were written but the sync reported none")
	}
	body, err := os.ReadFile(filepath.Join(global.MemoryRoot, promotionCandidatesFileName))
	if err != nil {
		t.Fatal(err)
	}
	content := string(body)
	if !strings.Contains(content, "## Project `-work-alpha`") || !strings.Contains(content, "always run tests") {
		t.Fatalf("alpha's candidates missing:\n%s", content)
	}
	if !strings.Contains(content, "## Project `-work-beta`") || !strings.Contains(content, "answer in Chinese") {
		t.Fatalf("beta's candidates missing:\n%s", content)
	}
	if strings.Contains(content, "-work-empty") {
		t.Fatalf("project with no candidates should not appear:\n%s", content)
	}
}

// globalArtifactConsolidator is a ConsolidationRunner stub for the global
// scope: it asserts the promotion_candidates.md content it was handed, then
// writes minimal valid global artifacts.
type globalArtifactConsolidator struct {
	sawPromotionCandidates string
}

func (c *globalArtifactConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	instructions := prompt.Instruction
	if instructions == "" {
		return os.ErrInvalid
	}
	if !strings.Contains(instructions, "Global Consolidation") {
		return fmt.Errorf("expected the global consolidation template, got a different prompt")
	}
	body, err := os.ReadFile(filepath.Join(root.MemoryRoot, promotionCandidatesFileName))
	if err != nil {
		return err
	}
	c.sawPromotionCandidates = string(body)
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Global Memory\n\n## User preferences\n\n- always run tests before saying you're done\n"), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User preferences\n\n- always run tests before saying you're done\n"), 0o644)
}

// TestGlobalConsolidationConsolidatesCandidatesFromEveryProject runs the
// global scope's phase-2 pass end to end: two projects each declared a
// candidate, and the global pass — which never touches either project's own
// stage-1 rows or MEMORY.md — must see both through promotion_candidates.md
// and fold them into the global scope's own artifacts, which then surface
// through RenderTurnInstruction for a session in a THIRD project that never
// asserted either preference itself.
func TestGlobalConsolidationConsolidatesCandidatesFromEveryProject(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	if err := os.MkdirAll(alpha.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alpha.MemoryRoot, globalCandidatesFileName),
		[]byte("v1\n\n## Candidates\n\n- always run tests before saying you're done [confidence: high]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	consolidator := &globalArtifactConsolidator{}
	pipeline := &Pipeline{Store: newTestStore(t), Roots: roots, Consolidator: consolidator}
	settings := appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
	if err := pipeline.runStage2(context.Background(), GlobalScope(), settings); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(consolidator.sawPromotionCandidates, "-work-alpha") {
		t.Fatalf("global pass did not see alpha's candidate:\n%s", consolidator.sawPromotionCandidates)
	}

	// A different project's session, which never asserted this preference
	// itself, still recalls it — that is the point of promotion.
	instruction, err := RenderTurnInstruction(roots, "-work-gamma", InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "always run tests before saying you're done") {
		t.Fatalf("promoted preference did not reach an unrelated project's turn:\n%s", instruction)
	}
}

type artifactConsolidator struct{ called bool }

func (c *artifactConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	c.called = true
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\nDurable.\n"), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\nDurable summary.\n"), 0o644)
}

func phase2Pipeline(t *testing.T, consolidator ConsolidationRunner) (*Pipeline, *Store, Scope) {
	t.Helper()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(context.Background(), Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: "raw", RolloutSummary: "summary"}); err != nil {
		t.Fatal(err)
	}
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	if err := store.EnqueueGlobalPhase2(context.Background(), scope, now); err != nil {
		t.Fatal(err)
	}
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Pipeline{Store: store, Roots: roots, SessionProjectKey: testProjectKey, Consolidator: consolidator}, store, scope
}

func TestRunStage2RequiresConsolidator(t *testing.T) {
	pipeline, _, scope := phase2Pipeline(t, nil)
	if err := pipeline.runStage2(context.Background(), scope, appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}); err == nil {
		t.Fatal("missing consolidator accepted")
	}
}

func TestRunStage2ConsolidatesAndCommitsBaseline(t *testing.T) {
	consolidator := &artifactConsolidator{}
	pipeline, store, scope := phase2Pipeline(t, consolidator)
	root := pipeline.Roots.Scope(scope)
	settings := appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
	if err := pipeline.runStage2(context.Background(), scope, settings); err != nil {
		t.Fatal(err)
	}
	if !consolidator.called {
		t.Fatal("consolidator not called")
	}
	if err := validateConsolidationArtifacts(root.MemoryRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root.MemoryRoot, phase2WorkspaceDiffFile)); !os.IsNotExist(err) {
		t.Fatalf("workspace diff remains: %v", err)
	}
	_, changed, err := memoryWorkspaceDiff(context.Background(), root.MemoryRoot)
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	rows, err := store.SelectStage1ForPhase2(context.Background(), testProjectKey, 10, 30)
	if err != nil || len(rows) != 1 || !rows[0].SelectedForPhase2 {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
}

// capturingConsolidator stands in for the real pass while a turn captures a
// memory note in parallel: the note lands after the pass snapshotted its diff.
type capturingConsolidator struct {
	artifacts artifactConsolidator
	filename  string
	notePath  string
}

func (c *capturingConsolidator) RunMemoryConsolidation(ctx context.Context, root Root, prompt ConsolidationPrompt) error {
	if err := c.artifacts.RunMemoryConsolidation(ctx, root, prompt); err != nil {
		return err
	}
	path, err := (Backend{Root: root.MemoryRoot}).AddAdHocNote(AdHocNoteScopeProject, c.filename, "# Root cause only\n\nFix causes, not symptoms.\n")
	c.notePath = path
	return err
}

// A turn can capture a note while a consolidation pass is running. That pass
// consolidated a diff snapshotted before the note existed, so committing the
// note into the fresh baseline would hide it from every later pass and the rule
// it carries would never reach MEMORY.md.
func TestNotesCapturedDuringConsolidationStayPending(t *testing.T) {
	consolidator := &capturingConsolidator{filename: "2026-08-20T09-00-00-root-cause-only.md"}
	pipeline, _, scope := phase2Pipeline(t, consolidator)
	root := pipeline.Roots.Scope(scope)
	settings := appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
	if err := pipeline.runStage2(context.Background(), scope, settings); err != nil {
		t.Fatal(err)
	}

	diff, changed, err := memoryWorkspaceDiff(context.Background(), root.MemoryRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !strings.Contains(diff, consolidator.notePath) {
		t.Fatalf("note captured mid-pass was buried in the baseline: changed=%v diff=%s", changed, diff)
	}

	instruction, err := RenderTurnInstruction(pipeline.Roots, testProjectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, consolidator.notePath) || !strings.Contains(instruction, "Fix causes, not symptoms.") {
		t.Fatalf("note captured mid-pass is not surfaced to later turns:\n%s", instruction)
	}
}

var _ ConsolidationRunner = (*artifactConsolidator)(nil)
var _ ConsolidationRunner = (*capturingConsolidator)(nil)

func TestExternalContextPollutesSelectedThreadAndEnqueuesForgetting(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: "raw"}); err != nil {
		t.Fatal(err)
	}
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	if err := store.EnqueueGlobalPhase2(ctx, scope, now); err != nil {
		t.Fatal(err)
	}
	claim, err := store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("claim=%#v err=%v", claim, err)
	}
	if updated, err := store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, now, []Stage1Output{{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100}}); err != nil || !updated {
		t.Fatalf("selection updated=%v err=%v", updated, err)
	}
	cfg := &appcfg.Root{Features: appcfg.FeaturesSection{Memories: appcfg.BoolPtr(true)}}
	forget, err := MarkPollutedByExternalContext(ctx, cfg, store, "thread")
	if err != nil || !forget {
		t.Fatalf("forget=%v err=%v", forget, err)
	}
	var mode, status string
	if err := store.DB.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='thread'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT status FROM fb_memory_jobs WHERE kind=? AND job_key=?`), JobKindConsolidate, consolidateJobKey(store.AgentID(), scope)).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if mode != threadMemoryPolluted || status != jobStatusPending {
		t.Fatalf("mode=%q status=%q", mode, status)
	}
}

// insertProjectThread inserts one session belonging to a specific project, for
// the tests below that need two projects under ONE tenant. The shared helper
// insertMemoryThread puts every thread in the same project, which is what most
// tests want and exactly what these must not use.
func insertProjectThread(t *testing.T, store *Store, id, cwd string, updatedAt int64) {
	t.Helper()
	_, err := store.DB.ExecContext(context.Background(), dbx.Rebind(dbx.DialectOf(store.DB), `INSERT INTO fb_sessions(
		id,agent_id,title,updated_at,created_at,memory_mode,memory_source,cwd,git_branch
	) VALUES(?,?,?,?,?,?,?,?,?)`), id, store.AgentID(), id, updatedAt, updatedAt-1,
		ThreadMemoryEnabled, SessionSourceTUI, cwd, "main")
	if err != nil {
		t.Fatalf("insert thread %s: %v", id, err)
	}
}

// TestPhase2InputNeverCrossesProjects is the regression test for the reported
// bug: one tenant working in two projects had both projects' raw memories fed
// into a single consolidation, so a Java project's memory could be written out
// of a Go project's sessions. Consolidation input must be filtered by project,
// not just by tenant.
func TestPhase2InputNeverCrossesProjects(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	javaKey := ProjectKey("/work/java-service")
	goKey := ProjectKey("/work/go-service")

	insertProjectThread(t, store, "java-thread", "/work/java-service", now-100)
	insertProjectThread(t, store, "go-thread", "/work/go-service", now-100)
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "java-thread", ProjectKey: javaKey, SourceUpdatedAt: now - 100, RawMemory: "use maven wrapper"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "go-thread", ProjectKey: goKey, SourceUpdatedAt: now - 100, RawMemory: "use go test ./..."}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ key, wantThread, wantMemory, forbidden string }{
		{javaKey, "java-thread", "use maven wrapper", "go test"},
		{goKey, "go-thread", "use go test ./...", "maven"},
	} {
		rows, err := store.SelectStage1ForPhase2(ctx, tc.key, 10, 30)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ThreadID != tc.wantThread || rows[0].RawMemory != tc.wantMemory {
			t.Fatalf("%s consolidates %#v, want only %s", tc.key, rows, tc.wantThread)
		}
		for _, row := range rows {
			if strings.Contains(row.RawMemory, tc.forbidden) {
				t.Fatalf("%s saw the other project's memory: %q", tc.key, row.RawMemory)
			}
		}
	}
}

// TestPhase2SelectionIsClearedPerProject covers the write half of the same
// boundary: recording project A's phase-2 selection must not clear project B's,
// which is what a tenant-wide clear would do — B's in-flight consolidation
// would silently lose the inputs it was working from.
func TestPhase2SelectionIsClearedPerProject(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	alphaKey := ProjectKey("/work/alpha")
	betaKey := ProjectKey("/work/beta")
	insertProjectThread(t, store, "alpha-thread", "/work/alpha", now-100)
	insertProjectThread(t, store, "beta-thread", "/work/beta", now-100)
	for _, row := range []Stage1Output{
		{ThreadID: "alpha-thread", ProjectKey: alphaKey, SourceUpdatedAt: now - 100, RawMemory: "alpha"},
		{ThreadID: "beta-thread", ProjectKey: betaKey, SourceUpdatedAt: now - 100, RawMemory: "beta"},
	} {
		if err := store.UpsertStage1Output(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	alpha := Scope{Kind: ScopeProject, Key: alphaKey}
	beta := Scope{Kind: ScopeProject, Key: betaKey}

	// Beta records its selection first, then alpha records its own.
	for _, tc := range []struct {
		scope  Scope
		thread string
	}{{beta, "beta-thread"}, {alpha, "alpha-thread"}} {
		claim, err := store.TryClaimGlobalPhase2(ctx, tc.scope)
		if err != nil || claim.Outcome != Phase2Claimed {
			t.Fatalf("%s claim=%#v err=%v", tc.scope.ID(), claim, err)
		}
		selected := []Stage1Output{{ThreadID: tc.thread, ProjectKey: tc.scope.Key, SourceUpdatedAt: now - 100}}
		if updated, err := store.MarkGlobalPhase2Succeeded(ctx, tc.scope, claim.OwnershipToken, now, selected); err != nil || !updated {
			t.Fatalf("%s succeeded=%v err=%v", tc.scope.ID(), updated, err)
		}
	}

	for thread := range map[string]struct{}{"alpha-thread": {}, "beta-thread": {}} {
		var selected int
		if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT selected_for_phase2 FROM fb_memory_stage1_outputs WHERE thread_id=?`), thread).Scan(&selected); err != nil {
			t.Fatal(err)
		}
		if selected != 1 {
			t.Fatalf("%s selection was cleared by another project's consolidation", thread)
		}
	}
}

// TestPhase2JobsAreIndependentPerScope keeps one project's consolidation from
// gating another's: they must not share a lease, and one scope's cooldown must
// not look like a lock the other has to wait behind.
func TestPhase2JobsAreIndependentPerScope(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	alpha := Scope{Kind: ScopeProject, Key: ProjectKey("/work/alpha")}
	beta := Scope{Kind: ScopeProject, Key: ProjectKey("/work/beta")}

	alphaClaim, err := store.TryClaimGlobalPhase2(ctx, alpha)
	if err != nil || alphaClaim.Outcome != Phase2Claimed {
		t.Fatalf("alpha claim=%#v err=%v", alphaClaim, err)
	}
	// Alpha holds a running lease; beta and global must still be claimable.
	for _, scope := range []Scope{beta, GlobalScope()} {
		claim, err := store.TryClaimGlobalPhase2(ctx, scope)
		if err != nil || claim.Outcome != Phase2Claimed {
			t.Fatalf("%s claim=%#v err=%v, blocked by alpha's lease", scope.ID(), claim, err)
		}
	}
	// A second claim on alpha itself is still refused: the per-scope lock works.
	again, err := store.TryClaimGlobalPhase2(ctx, alpha)
	if err != nil || again.Outcome != Phase2Running {
		t.Fatalf("alpha second claim=%#v err=%v", again, err)
	}
}

// TestTurnInstructionRecallsOnlyTheSessionsProject is the read-path half of the
// reported bug: the summary injected ahead of every turn is what put another
// stack's memory in front of the model, so a session in one project must never
// see another project's summary text.
func TestTurnInstructionRecallsOnlyTheSessionsProject(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	javaKey := ProjectKey("/work/java-service")
	goKey := ProjectKey("/work/go-service")
	for key, summary := range map[string]string{
		javaKey: "v1\n\n- build with the maven wrapper",
		goKey:   "v1\n\n- build with go build ./...",
	} {
		root := roots.Scope(Scope{Kind: ScopeProject, Key: key})
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSummary(t, root, summary)
	}
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSummary(t, globalRoot, "v1\n\n- always run tests before saying you're done")

	instruction, err := RenderTurnInstruction(roots, javaKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "maven wrapper") {
		t.Fatalf("the session's own project memory is missing:\n%s", instruction)
	}
	if strings.Contains(instruction, "go build ./...") {
		t.Fatalf("another project's memory reached the turn:\n%s", instruction)
	}
	// The global scope is the one thing that is meant to cross projects.
	if !strings.Contains(instruction, "always run tests before saying you're done") {
		t.Fatalf("global preferences missing:\n%s", instruction)
	}
	// And the other project's memory root must not even be named, or the model
	// would be told where to go looking for it.
	otherRoot := roots.Scope(Scope{Kind: ScopeProject, Key: goKey}).MemoryRoot
	if strings.Contains(instruction, otherRoot) {
		t.Fatalf("another project's memory path was advertised:\n%s", instruction)
	}
}

// TestSessionWithoutAProjectGetsGlobalOnly pins the deliberate absence of a
// fallback bucket: a session with no launch directory has no project identity,
// so it recalls and captures global only rather than sharing an "unscoped"
// folder with every other such session — which would be the same cross-project
// mixing under a different name.
func TestSessionWithoutAProjectGetsGlobalOnly(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ProjectScopeForCwd(""); ok {
		t.Fatal("a blank cwd resolved to a project scope")
	}
	if _, ok := ProjectScope("   "); ok {
		t.Fatal("a blank project key resolved to a project scope")
	}
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSummary(t, globalRoot, "v1\n\n- answer in the user's own language")

	instruction, err := RenderTurnInstruction(roots, "", InstructionOptions{Recall: true, Capture: true, MemoryTools: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "answer in the user's own language") {
		t.Fatalf("global memory missing for a project-less session:\n%s", instruction)
	}
	if strings.Contains(instruction, "{{") {
		t.Fatalf("unrendered placeholder:\n%s", instruction)
	}
	if strings.Contains(instruction, filepath.Join(roots.Base(), "projects")) {
		t.Fatalf("a project path was named for a session that has no project:\n%s", instruction)
	}
	// The capture half must not tell this session to use the project scope: the
	// backend refuses it, so every capture it attempted would fail.
	if !strings.Contains(instruction, `passing `+"`scope`"+` "global"`) {
		t.Fatalf("project-less capture guidance does not name the global scope:\n%s", instruction)
	}
}

// TestClaimSkipsThreadsWithNoProjectIdentity keeps a session with no launch
// directory out of the extraction queue entirely. Claiming it would burn an
// extraction call on a thread whose memory has nowhere to be stored, and leave
// a claimed job that can never complete.
func TestClaimSkipsThreadsWithNoProjectIdentity(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertProjectThread(t, store, "with-project", "/work/alpha", now-7*3600)
	insertProjectThread(t, store, "no-project", "", now-7*3600)

	claims, err := store.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].Thread.ThreadID != "with-project" {
		t.Fatalf("claims=%#v, want only the thread that has a project", threadIDsOf(claims))
	}
	if claims[0].Thread.ProjectKey != ProjectKey("/work/alpha") {
		t.Fatalf("claim carries project key %q", claims[0].Thread.ProjectKey)
	}
	var jobs int
	if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT COUNT(*) FROM fb_memory_jobs WHERE kind=? AND job_key=?`), JobKindStage1, "no-project").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("a thread with no project was claimed anyway: %d job rows", jobs)
	}
}

// TestScopeDirectoriesStayWithinTheirOwnFolder guards the path arithmetic every
// other guarantee rests on: a project scope must resolve strictly inside
// memories/projects/<key>, and the global scope must be somewhere else entirely.
// An empty project key is the dangerous case — "projects/" + "" joins to the
// projects parent itself — which is why ProjectScope refuses to build one.
func TestScopeDirectoriesStayWithinTheirOwnFolder(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectsParent := filepath.Join(roots.Base(), "projects")
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: ProjectKey("/work/alpha")})
	beta := roots.Scope(Scope{Kind: ScopeProject, Key: ProjectKey("/work/beta")})
	global := roots.Scope(GlobalScope())

	for _, root := range []Root{alpha, beta} {
		if filepath.Dir(root.MemoryRoot) != projectsParent {
			t.Fatalf("project memory root %s is not a direct child of %s", root.MemoryRoot, projectsParent)
		}
		if root.MemoryRoot == projectsParent {
			t.Fatalf("project scope collapsed onto the projects parent: %s", root.MemoryRoot)
		}
	}
	if alpha.MemoryRoot == beta.MemoryRoot || alpha.stateScopeRoot() == beta.stateScopeRoot() {
		t.Fatalf("two projects share a directory: %s / %s", alpha.MemoryRoot, beta.MemoryRoot)
	}
	if global.MemoryRoot == projectsParent || strings.HasPrefix(global.MemoryRoot, projectsParent+string(filepath.Separator)) {
		t.Fatalf("global scope resolved inside the projects tree: %s", global.MemoryRoot)
	}
	if global.stateScopeRoot() == alpha.stateScopeRoot() {
		t.Fatalf("global and project state collide: %s", global.stateScopeRoot())
	}
}

// wantProjectKey is the project-directory name the identity rule derives from
// a canonical root: every path separator becomes a dash, and so does the volume
// colon, because the key names a directory and a colon is not a legal character
// in a Windows directory name.
func wantProjectKey(path string) string {
	return strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(filepath.Clean(path))
}

// TestProjectKeyEncodesTheWholeRoot pins the one project identity every
// per-project directory in the workspace is named after: the absolute project
// root with its separators turned into dashes.
//
// The whole root is encoded on purpose. A key built from the base name alone
// gives two checkouts that happen to share a name ("api" under two different
// parents) the same directory — which is the cross-project memory pollution
// this identity exists to prevent, in miniature.
func TestProjectKeyEncodesTheWholeRoot(t *testing.T) {
	home := realTempDir(t)
	first := filepath.Join(home, "work", "api")
	second := filepath.Join(home, "oss", "api")
	for _, dir := range []string{first, second} {
		mkGitRepo(t, dir)
	}

	firstKey, secondKey := ProjectKey(first), ProjectKey(second)
	if want := wantProjectKey(first); firstKey != want {
		t.Fatalf("ProjectKey(%q) = %q, want %q", first, firstKey, want)
	}
	if firstKey == secondKey {
		t.Fatalf("same-named projects share key %q", firstKey)
	}
}

// TestProjectKeyIsTheDirectoryItselfNotItsGitRoot covers the everyday case: a
// session started deep inside a repository belongs to that directory as its own
// project, never to an enclosing checkout found by walking up to .git (owner
// 2026-10-11: a subdirectory is its own project, trust and memory included).
// The old expectation (a nested directory resolving to the repository key) was
// the git-ancestor identity the project model replaced.
func TestProjectKeyIsTheDirectoryItselfNotItsGitRoot(t *testing.T) {
	root := filepath.Join(realTempDir(t), "repo")
	mkGitRepo(t, root)
	nested := filepath.Join(root, "internal", "memories")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got := ProjectKey(nested)
	if got == ProjectKey(root) {
		t.Fatalf("ProjectKey(%q) collapsed onto the enclosing checkout's key %q", nested, got)
	}
	if want := wantProjectKey(nested); got != want {
		t.Fatalf("ProjectKey(nested) = %q, want the nested directory's own key %q", got, want)
	}
}

// TestProjectKeyTreatsAWorktreeAsItsOwnProject covers linked worktrees: each
// worktree is its own project (owner 2026-10-11), so it keeps its own memory
// folder rather than sharing the main checkout's. The old expectation (a
// worktree resolving to the main checkout) was the same git-ancestor identity
// removed with the subdirectory rule.
func TestProjectKeyTreatsAWorktreeAsItsOwnProject(t *testing.T) {
	base := realTempDir(t)
	main := filepath.Join(base, "repo")
	mkGitRepo(t, main)
	worktree := filepath.Join(base, "repo-feature")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(main, ".git", "worktrees", "feature")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ProjectKey(worktree)
	if got == ProjectKey(main) {
		t.Fatalf("ProjectKey(worktree) collapsed onto the main checkout's key %q", got)
	}
	if want := wantProjectKey(worktree); got != want {
		t.Fatalf("ProjectKey(worktree) = %q, want the worktree's own key %q", got, want)
	}
}

// TestProjectKeyIsEmptyWithoutACwd states the contract callers depend on: a
// session with no working directory has no project identity. Callers must turn
// project-scoped behaviour off for it rather than invent a shared bucket, which
// would be the mixed folder this design removes.
func TestProjectKeyIsEmptyWithoutACwd(t *testing.T) {
	if got := ProjectKey("   "); got != "" {
		t.Fatalf("ProjectKey(blank) = %q, want empty", got)
	}
}

// realTempDir returns a symlink-free temp dir, because ProjectRoot evaluates
// symlinks and macOS hands out /var/folders paths that are symlinks to
// /private/var.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// twoTenantStores returns two stores over ONE state database, the way two
// primary agents actually share it. Isolation has to come from the queries, not
// from separate files.
func twoTenantStores(t *testing.T) (*Store, *Store) {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open test state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewStore(db, "acme"), NewStore(db, "globex")
}

// TestStage1ClaimNeverCrossesTenants is the regression test for the leak that
// the per-agent memory directories alone did not close: consolidation reads its
// input from the shared session table, so without a tenant filter one agent
// would extract memories from another agent's conversations and write them into
// its own memory files.
func TestStage1ClaimNeverCrossesTenants(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()

	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)
	insertMemoryThreadForAgent(t, globex, "globex", "globex-thread", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)

	for _, tc := range []struct {
		store *Store
		want  string
	}{
		{acme, "acme-thread"},
		{globex, "globex-thread"},
	} {
		claims, err := acmeClaims(ctx, tc.store)
		if err != nil {
			t.Fatalf("%s claim: %v", tc.store.AgentID(), err)
		}
		if len(claims) != 1 || claims[0].Thread.ThreadID != tc.want {
			t.Fatalf("%s claimed %#v, want only %s", tc.store.AgentID(), threadIDsOf(claims), tc.want)
		}
	}
}

func acmeClaims(ctx context.Context, store *Store) ([]Stage1JobClaim, error) {
	return store.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 10)
}

func threadIDsOf(claims []Stage1JobClaim) []string {
	out := make([]string, 0, len(claims))
	for _, claim := range claims {
		out = append(out, claim.Thread.ThreadID)
	}
	return out
}

// TestStage1OutputsAndConsolidationAreTenantScoped covers the rest of the
// pipeline's shared state: the extracted outputs, the phase-two selection each
// agent consolidates from, and the consolidation job row itself.
func TestStage1OutputsAndConsolidationAreTenantScoped(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()

	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	insertMemoryThreadForAgent(t, globex, "globex", "globex-thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := acme.UpsertStage1Output(ctx, Stage1Output{ThreadID: "acme-thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: "acme secret"}); err != nil {
		t.Fatal(err)
	}
	if err := globex.UpsertStage1Output(ctx, Stage1Output{ThreadID: "globex-thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: "globex secret"}); err != nil {
		t.Fatal(err)
	}

	rows, err := globex.SelectStage1ForPhase2(ctx, testProjectKey, 10, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ThreadID != "globex-thread" {
		t.Fatalf("globex consolidates %#v; another tenant's extraction reached it", rows)
	}

	// Each tenant holds its own consolidation lock: one agent consolidating
	// must not look like a lock the other has to wait behind.
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	acmeClaim, err := acme.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || acmeClaim.Outcome != Phase2Claimed {
		t.Fatalf("acme phase2 claim=%#v err=%v", acmeClaim, err)
	}
	globexClaim, err := globex.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || globexClaim.Outcome != Phase2Claimed {
		t.Fatalf("globex phase2 claim=%#v err=%v, blocked by acme's lock", globexClaim, err)
	}

	// Resetting one tenant clears its rows and leaves the other's intact.
	if err := acme.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	acmeStatus, err := acme.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if acmeStatus.Stage1Count != 0 || acmeStatus.JobCount != 0 {
		t.Fatalf("acme after reset = %#v, want empty", acmeStatus)
	}
	globexStatus, err := globex.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if globexStatus.Stage1Count != 1 || globexStatus.JobCount == 0 {
		t.Fatalf("globex after acme's reset = %#v, want its own rows kept", globexStatus)
	}
}

// TestThreadMemoryModeIsTenantScoped stops one agent from toggling memory on
// another agent's conversation, which would enlist it into that agent's
// pipeline.
func TestThreadMemoryModeIsTenantScoped(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryDisabled, SessionSourceTUI, now-100)

	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := acme.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(acme.DB), `SELECT memory_mode FROM fb_sessions WHERE id=?`), "acme-thread").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q; another tenant enabled memory on this session", mode)
	}
}

// TestUnboundStoreRefusesToTouchMemories keeps a store that never resolved its
// primary agent from falling back to seeing every tenant's rows.
func TestUnboundStoreRefusesToTouchMemories(t *testing.T) {
	acme, _ := twoTenantStores(t)
	unbound := NewStore(acme.DB, "  ")
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)

	if _, err := unbound.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 10); err == nil {
		t.Fatal("unbound store claimed jobs instead of refusing")
	}
	if err := unbound.Reset(ctx); err == nil {
		t.Fatal("unbound store reset memories instead of refusing")
	}
	if _, err := unbound.Status(ctx); err == nil {
		t.Fatal("unbound store reported status instead of refusing")
	}
}

// TestBindPrimaryAgentFollowsTheActiveTenant covers the switch: the surfaces
// share one store, so rebinding it is what makes rows written after a switch
// belong to the agent that is now active.
func TestBindPrimaryAgentFollowsTheActiveTenant(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, globex, "globex", "globex-thread", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)

	acme.BindPrimaryAgent("globex")
	if acme.AgentID() != "globex" {
		t.Fatalf("AgentID=%q after rebinding", acme.AgentID())
	}
	claims, err := acmeClaims(ctx, acme)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].Thread.ThreadID != "globex-thread" {
		t.Fatalf("rebound store claimed %#v", threadIDsOf(claims))
	}
}

// TestRenderTurnInstructionProjectOnlyRecall pins the recall boundary a
// project's memory_scope=project_only sets: its sessions recall their own
// project scope and never the cross-project global one.
func TestRenderTurnInstructionProjectOnlyRecall(t *testing.T) {
	ws := t.TempDir()
	global := filepath.Join(ws, "memories", "global")
	proj := filepath.Join(ws, "memories", "projects", "-p-one")
	for _, d := range []string{global, proj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(global, "memory_summary.md"), []byte("GLOBAL MARKER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "memory_summary.md"), []byte("PROJECT MARKER"), 0o644); err != nil {
		t.Fatal(err)
	}
	roots, err := ResolveRootsForAgent(ws)
	if err != nil {
		t.Fatal(err)
	}
	opts := InstructionOptions{Recall: true, MemoryTools: true}

	shared, err := RenderTurnInstruction(roots, "-p-one", opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shared, "PROJECT MARKER") || !strings.Contains(shared, "GLOBAL MARKER") {
		t.Fatalf("shared scope should recall both:\n%s", shared)
	}

	opts.ProjectOnly = true
	projectOnly, err := RenderTurnInstruction(roots, "-p-one", opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(projectOnly, "PROJECT MARKER") {
		t.Fatalf("project_only should still recall its own scope")
	}
	if strings.Contains(projectOnly, "GLOBAL MARKER") {
		t.Fatalf("project_only must not recall the global scope:\n%s", projectOnly)
	}
}

// TestInstructionManifestSummariesCarryAbsoluteLineNumbers pins the injected
// summary's rendering: every visible line is prefixed with its original
// absolute file number, and the manifest stores exactly those visible lines.
func TestInstructionManifestSummariesCarryAbsoluteLineNumbers(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, fmt.Sprintf("summary line %d", i))
	}
	writeSummary(t, roots.Scope(Scope{Kind: ScopeProject, Key: projectKey}), strings.Join(lines, "\n"))

	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "1| summary line 1") || !strings.Contains(instruction, "12| summary line 12") {
		t.Fatalf("summary lines must carry absolute numbers:\n%s", instruction)
	}
	if strings.Contains(instruction, "13|") {
		t.Fatalf("numbering must not run past the file:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindSummary)
	if len(entries) != 1 {
		t.Fatalf("manifest entries = %d, want the one summary: %+v", len(entries), manifest.Entries)
	}
	entry := entries[0]
	if entry.Scope != string(ScopeProject) || entry.Path != "memory_summary.md" || entry.Source != RecallSourceInjected {
		t.Fatalf("entry identity wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 12 {
		t.Fatalf("snapshot must hold every visible line: %+v", entry.Snapshot)
	}
	for i, line := range entry.Snapshot.Lines {
		if line.Number != i+1 || line.Text != lines[i] {
			t.Fatalf("snapshot line %d = (%d, %q), want (%d, %q)", i, line.Number, line.Text, i+1, lines[i])
		}
	}
	if len(entry.Gaps) != 0 {
		t.Fatalf("an uncut summary must record no gap: %+v", entry.Gaps)
	}
}

// TestInstructionManifestSummaryCutRecordsGap pins the line-snapped middle
// cut: head and tail keep whole lines under the same byte budgets, the
// `… tokens truncated …` marker stays in the prompt between them, and the
// manifest records the hidden range as a gap — never as an exposed marker.
func TestInstructionManifestSummaryCutRecordsGap(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	var lines []string
	for i := 1; i <= 150; i++ {
		lines = append(lines, fmt.Sprintf("%03d %s", i, strings.Repeat("x", 100)))
	}
	writeSummary(t, roots.Scope(Scope{Kind: ScopeProject, Key: projectKey}), strings.Join(lines, "\n"))

	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("a middle cut must keep the marker in the prompt:\n%s", instruction)
	}
	entry := manifestEntriesOfKind(t, manifest, RecallKindSummary)[0]
	if len(entry.Gaps) != 1 {
		t.Fatalf("a cut summary must record one gap: %+v", entry.Gaps)
	}
	gap := entry.Gaps[0]
	if gap.FromLine <= 1 || gap.ToLine >= 150 || gap.ToLine < gap.FromLine {
		t.Fatalf("gap bounds wrong: %+v", gap)
	}
	// The visible snapshot is head + tail around the gap, with no line inside
	// it, and every number is the file's absolute number.
	numbers := map[int]bool{}
	for _, line := range entry.Snapshot.Lines {
		numbers[line.Number] = true
	}
	for n := gap.FromLine; n <= gap.ToLine; n++ {
		if numbers[n] {
			t.Fatalf("gap line %d is visible in the snapshot", n)
		}
	}
	if !numbers[1] || !numbers[150] {
		t.Fatalf("head and tail must survive a middle cut: first=%v last=%v", numbers[1], numbers[150])
	}
	if entry.Snapshot.Lines[0].Number != 1 {
		t.Fatalf("snapshot start must be the file's first line: %+v", entry.Snapshot.Lines[0])
	}
	// The rendered prompt prefixes the visible lines with absolute numbers.
	if !strings.Contains(instruction, "1| 001 ") || !strings.Contains(instruction, fmt.Sprintf("%d| 150 ", 150)) {
		t.Fatalf("head and tail lines must be numbered in the prompt:\n%s", instruction)
	}
}

// TestInstructionManifestPendingNotesCarryOwnLineNumbers pins the pending-note
// rendering: each note renders under its own header with its body numbered
// from the note file's first line, headers carry no number.
func TestInstructionManifestPendingNotesCarryOwnLineNumbers(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeNote(t, root, "2026-08-20T09-00-00-alpha.md", "alpha rule line\nsecond alpha line", time.Now())
	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "### extensions/ad_hoc/notes/2026-08-20T09-00-00-alpha.md") {
		t.Fatalf("note header missing:\n%s", instruction)
	}
	if !strings.Contains(instruction, "1| alpha rule line") || !strings.Contains(instruction, "2| second alpha line") {
		t.Fatalf("note body must be numbered from the file's first line:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 1 {
		t.Fatalf("note manifest entries = %d: %+v", len(entries), manifest.Entries)
	}
	if entries[0].Path != "extensions/ad_hoc/notes/2026-08-20T09-00-00-alpha.md" || entries[0].Scope != string(ScopeProject) {
		t.Fatalf("note entry identity wrong: %+v", entries[0])
	}
	if entries[0].Snapshot == nil || len(entries[0].Snapshot.Lines) != 2 || entries[0].Snapshot.Lines[0].Number != 1 {
		t.Fatalf("note snapshot wrong: %+v", entries[0].Snapshot)
	}
}

// TestInstructionManifestNoteCutLeavesGapInThatNote pins the mid-note cut: a
// note the budget cuts keeps its earlier and later lines around a gap that
// belongs to it, notes fully hidden are absent, and the kept notes are the
// same set today's whole-concatenation cut would keep (head notes, cut note,
// tail notes).
func TestInstructionManifestNoteCutLeavesGapInThatNote(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	// Newest first. Head ~2.0k bytes, cut-note ~2.4k bytes straddling the
	// budget's midpoint, tail ~0.4k bytes; 1200-token budget = 4800 bytes.
	writeNote(t, root, "2026-08-20T09-00-00-head.md", strings.TrimSuffix(strings.Repeat(strings.Repeat("a", 49)+"\n", 40), "\n"), time.Now())
	writeNote(t, root, "2026-08-20T09-00-01-cut.md", strings.TrimSuffix(strings.Repeat(strings.Repeat("b", 59)+"\n", 40), "\n"), time.Now())
	writeNote(t, root, "2026-08-20T09-00-02-tail.md", strings.TrimSuffix(strings.Repeat(strings.Repeat("c", 19)+"\n", 20), "\n"), time.Now())

	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("the budget cut must keep the marker:\n%s", instruction)
	}
	if !strings.Contains(instruction, "head note marker") && !strings.Contains(instruction, "aaaaaaaa") {
		t.Fatalf("head note must survive:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 3 {
		t.Fatalf("kept notes = %d, want head, cut and tail notes: %+v", len(entries), manifest.Entries)
	}
	var cutEntry *ManifestEntry
	for i := range entries {
		if entries[i].Path == "extensions/ad_hoc/notes/2026-08-20T09-00-01-cut.md" {
			cutEntry = &entries[i]
		} else if len(entries[i].Gaps) != 0 {
			t.Fatalf("only the cut note may carry a gap: %+v", entries[i])
		}
	}
	if cutEntry == nil {
		t.Fatalf("the cut note must be present: %+v", manifest.Entries)
	}
	if len(cutEntry.Gaps) != 1 || cutEntry.Gaps[0].FromLine >= cutEntry.Gaps[0].ToLine {
		t.Fatalf("cut note gap wrong: %+v", cutEntry.Gaps)
	}
	numbers := map[int]bool{}
	for _, line := range cutEntry.Snapshot.Lines {
		numbers[line.Number] = true
	}
	for n := cutEntry.Gaps[0].FromLine; n <= cutEntry.Gaps[0].ToLine; n++ {
		if numbers[n] {
			t.Fatalf("gap line %d visible in the cut note's snapshot", n)
		}
	}
	if !numbers[1] || !numbers[40] {
		t.Fatalf("a mid-note cut keeps that note's head and tail lines: %+v", cutEntry.Snapshot)
	}
}

// TestInstructionManifestNoteBlockHelpers pins the block accounting the note
// renderer leans on: a block whose body the cut hid entirely is reported as
// not kept (the note is dropped, header and all), and a partially kept block
// reports its hidden range.
func TestInstructionManifestNoteBlockHelpers(t *testing.T) {
	// A synthetic block: header, blank, three body lines, blank separator.
	block := []injectedLine{
		{number: 0, text: "### extensions/ad_hoc/notes/n.md"},
		{number: 0, text: ""},
		{number: 1, text: "one"},
		{number: 2, text: "two"},
		{number: 3, text: "three"},
		{number: 0, text: ""},
	}
	nothingVisible := []bool{false, false, false, false, false, false}
	if blockKeptFor(0, nothingVisible, len(block)) {
		t.Fatalf("a fully hidden body must not be kept")
	}
	if firstFileNumber(block, 0, nothingVisible) != 0 {
		t.Fatalf("no kept body line means no snapshot anchor")
	}

	headOnly := []bool{true, true, true, false, false, false}
	if !blockKeptFor(0, headOnly, len(block)) {
		t.Fatalf("a head-kept body is kept")
	}
	if firstFileNumber(block, 0, headOnly) != 1 {
		t.Fatalf("first kept number wrong")
	}
	gap := noteGap(block, 0, headOnly)
	if gap == nil || gap.FromLine != 2 || gap.ToLine != 3 {
		t.Fatalf("hidden range wrong: %+v", gap)
	}

	allVisible := []bool{true, true, true, true, true, true}
	if gap := noteGap(block, 0, allVisible); gap != nil {
		t.Fatalf("an uncut note records no gap: %+v", gap)
	}
	if firstFileNumber(block, 0, allVisible) != 1 {
		t.Fatalf("first kept number wrong")
	}
}

func manifestEntriesOfKind(t *testing.T, manifest *InstructionManifest, kind string) []ManifestEntry {
	t.Helper()
	var out []ManifestEntry
	for _, entry := range manifest.Entries {
		if entry.Kind == kind {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no %s entries in manifest: %+v", kind, manifest.Entries)
	}
	return out
}

// tokenMarkerContents is the marker text the truncation marker renders with
// (its N varies with the hidden byte count, so tests match the frame).
func tokenMarkerContents() string {
	return " tokens truncated…"
}

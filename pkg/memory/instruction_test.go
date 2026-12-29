package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	// Plan 601 routes the quick pass through the injected index to line-ranged
	// reads: the template names the index, and the tools guidance says how to
	// read a hit by range under the per-call cap.
	for _, want := range []string{"`What's in Memory` index", "by line range"} {
		if !strings.Contains(readPathInstruction, want) {
			t.Fatalf("read_path.md lost the index routing wording %q", want)
		}
	}
	for _, want := range []string{"index routes", "`line_offset`/`max_lines`"} {
		if !strings.Contains(readPathToolGuidance, want) {
			t.Fatalf("readPathToolGuidance lost %q", want)
		}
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
// bound or push out the rules captured most recently. The bodies are distinct
// on purpose — identical bodies dedupe to one rule and would leave the count
// cap itself untested.
func TestPendingNotesAreCappedNewestFirst(t *testing.T) {
	const wantCap = 12 // plan 591 pins the pending-note cap at 12
	if maxPendingNotes != wantCap {
		t.Fatalf("maxPendingNotes = %d, want %d", maxPendingNotes, wantCap)
	}
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, "- prefers concise updates")
	base := time.Now().Add(-time.Duration(maxPendingNotes+5) * time.Minute)
	var newest, oldest string
	for i := range maxPendingNotes + 5 {
		name := "2026-08-20T09-00-" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "-lesson-" + string(rune('a'+i)) + ".md"
		path := writeNote(t, root, name, fmt.Sprintf("# Lesson %d\n\nbody %d", i, i), base.Add(time.Duration(i)*time.Minute))
		if i == 0 {
			oldest = path
		}
		newest = path
	}

	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, newest) {
		t.Fatalf("newest note dropped:\n%s", instruction)
	}
	if strings.Contains(instruction, oldest) {
		t.Fatalf("cap not applied, oldest note still injected:\n%s", instruction)
	}
	if entries := manifestEntriesOfKind(t, manifest, RecallKindNote); len(entries) != wantCap {
		t.Fatalf("note manifest entries = %d, want the cap %d: %+v", len(entries), wantCap, manifest.Entries)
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
	// The `## ` heading is not decoration: a summary with no section to measure
	// is a budget violation, and this stub would be called a second time to
	// repair it.
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User Profile\n\nDurable summary.\n"), 0o644)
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

// budgetSummaryConsolidator writes one summary per call, in order, and records
// the prompt it was handed each time. Every call writes a valid `MEMORY.md`
// too, so the artifacts validate and the repair round is decided by the
// summary's budget alone.
type budgetSummaryConsolidator struct {
	summaries []string
	prompts   []ConsolidationPrompt
}

func (c *budgetSummaryConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	c.prompts = append(c.prompts, prompt)
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\nDurable.\n"), 0o644); err != nil {
		return err
	}
	summary := c.summaries[min(len(c.prompts)-1, len(c.summaries)-1)]
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte(summary), 0o644)
}

var _ ConsolidationRunner = (*budgetSummaryConsolidator)(nil)

// overBudgetSummary is structurally valid (`v1`, one `## ` section) but its
// profile runs past SummaryProfileTokenBudget.
func overBudgetSummary() string {
	return "v1\n\n## User Profile\n\n" + strings.Join(summaryBulletLines("- profile line: ", 120), "\n") + "\n"
}

// compliantSummary stays inside every budget.
func compliantSummary() string {
	return "v1\n\n## User Profile\n\n- Ships Go services.\n"
}

// The consolidator can only read, write and edit the workspace; the measured
// overruns reach it through the run context, never through the instruction —
// that is the provider-cached prefix and has to stay byte-identical.
func TestConsolidationPromptKeepsViolationsOutOfTheInstruction(t *testing.T) {
	root := t.TempDir()
	scope := Scope{Kind: ScopeProject, Key: "a"}
	violations := []SummaryViolation{
		{Section: "User Profile", Tokens: 15381, Lines: 81, Budget: SummaryProfileTokenBudget, Detail: "15381 tokens"},
		{Section: "User preferences + General Tips", Tokens: 32068, Lines: 900, Budget: SummaryCoreTokenBudget, Detail: "32068 tokens"},
		{Section: "What's in Memory", Tokens: 48033, Lines: 662, Budget: SummaryIndexTokenBudget, Detail: "48033 tokens"},
		{Section: "What's in Memory", Tokens: 48033, Lines: 178, Budget: SummaryIndexMaxTopicLines, Detail: "178 topic lines"},
		{Section: "What's in Memory", Tokens: 48033, Lines: 342, Budget: 0, Detail: "342 desc:/learnings: lines"},
	}
	clean := buildConsolidationPrompt(root, scope, nil)
	if strings.Contains(clean.Context, "budget violations") {
		t.Fatalf("a summary inside every budget was handed a violation list: %q", clean.Context)
	}
	measured := buildConsolidationPrompt(root, scope, violations)
	if measured.Instruction != clean.Instruction {
		t.Fatal("violations changed the instruction, which has to stay byte-identical for the prefix cache")
	}
	header := "Existing memory_summary.md budget violations (measured before this pass; fixing every one of them is part of this pass):"
	if !strings.Contains(measured.Context, header) {
		t.Fatalf("run context carries no violation header:\n%s", measured.Context)
	}
	for _, line := range []string{
		"- ## User Profile: 15381 tokens, budget 700",
		"- ## User preferences + General Tips: 32068 tokens, budget 1200",
		"- ## What's in Memory: 48033 tokens, budget 400",
		"- ## What's in Memory: 178 topic lines, budget 60",
		"- ## What's in Memory: 342 desc:/learnings: lines, budget 0",
	} {
		if !strings.Contains(measured.Context, line) {
			t.Fatalf("run context is missing %q:\n%s", line, measured.Context)
		}
	}
}

// A pass that leaves the summary over budget gets exactly one repair round:
// the remaining overruns, measured again, are handed back to it.
func TestStage2RepairsAnOverBudgetSummaryOnce(t *testing.T) {
	consolidator := &budgetSummaryConsolidator{summaries: []string{overBudgetSummary(), compliantSummary()}}
	pipeline, _, scope := phase2Pipeline(t, consolidator)
	settings := appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
	if err := pipeline.runStage2(context.Background(), scope, settings); err != nil {
		t.Fatal(err)
	}
	if len(consolidator.prompts) != 2 {
		t.Fatalf("consolidator calls = %d, want the pass plus one repair", len(consolidator.prompts))
	}
	if strings.Contains(consolidator.prompts[0].Context, "budget violations") {
		t.Fatalf("the first pass was handed a violation list for a summary that did not exist:\n%s", consolidator.prompts[0].Context)
	}
	repair := consolidator.prompts[1]
	if repair.Instruction != consolidator.prompts[0].Instruction {
		t.Fatal("the repair pass changed the instruction, which has to stay byte-identical for the prefix cache")
	}
	if !strings.Contains(repair.Context, "still violates its budgets") || !strings.Contains(repair.Context, "- ## User Profile:") {
		t.Fatalf("the repair pass was not handed the measured overrun:\n%s", repair.Context)
	}
	raw, err := os.ReadFile(SummaryPath(pipeline.Roots.Scope(scope)))
	if err != nil {
		t.Fatal(err)
	}
	if got := summaryBudgetViolations(string(raw), scope.Kind); len(got) != 0 {
		t.Fatalf("the repaired summary still measures %d violations: %#v", len(got), got)
	}
}

// When the repair round does not clear the budget either, the pass stops there:
// the repair is attempted once. The artifacts are structurally valid, so the
// pass succeeds and what is left over is logged for the next pass.
func TestStage2RepairIsAttemptedOnce(t *testing.T) {
	consolidator := &budgetSummaryConsolidator{summaries: []string{overBudgetSummary(), overBudgetSummary()}}
	pipeline, _, scope := phase2Pipeline(t, consolidator)
	settings := appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
	if err := pipeline.runStage2(context.Background(), scope, settings); err != nil {
		t.Fatal(err)
	}
	if len(consolidator.prompts) != 2 {
		t.Fatalf("consolidator calls = %d, want the pass plus exactly one repair", len(consolidator.prompts))
	}
	raw, err := os.ReadFile(SummaryPath(pipeline.Roots.Scope(scope)))
	if err != nil {
		t.Fatal(err)
	}
	if got := summaryBudgetViolations(string(raw), scope.Kind); len(got) == 0 {
		t.Fatal("the second write is within budget, so this test proves nothing about a failed repair")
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
// pipeline. Every switch on it is refused as not-found — a conversation
// another agent owns answers the same as one that does not exist — and its
// mode stays as it was.
func TestThreadMemoryModeIsTenantScoped(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryDisabled, SessionSourceTUI, now-100)

	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("another tenant's conversation answered %v, want %v", err, ErrThreadNotFound)
	}
	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryDisabled); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("another tenant's conversation answered %v for the disabling switch, want %v", err, ErrThreadNotFound)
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

// TestInstructionManifestNoteCutLeavesGapInThatNote pins the per-note budget
// (plan 591): the budget is split newest first on the unprefixed body content,
// a note over its share renders the lines from its top that fit at a line
// boundary, followed by the unnumbered marker, and the manifest records the
// hidden tail as that note's gap. A later small note keeps its own share
// instead of being pushed out of the middle by a larger one.
func TestInstructionManifestNoteCutLeavesGapInThatNote(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	// Newest first, three notes sharing the 800-token budget: 800/3 = 266
	// tokens for the newest, then what is left over two notes for the next,
	// then the tail note with the rest. The newest two are far over their
	// shares; the tail note is tiny and fits whole.
	base := time.Now().Add(-time.Hour)
	newest := writeNote(t, root, "2026-08-20T09-00-02-newest.md", repeatedNoteBody("b", 59, 40), base.Add(2*time.Minute))
	second := writeNote(t, root, "2026-08-20T09-00-01-second.md", repeatedNoteBody("a", 49, 40), base.Add(time.Minute))
	tail := writeNote(t, root, "2026-08-20T09-00-00-tail.md", "tail rule line\nsecond tail line", base)

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("the budget cut must keep the marker:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 3 {
		t.Fatalf("kept notes = %d, want newest, second and tail: %+v", len(entries), manifest.Entries)
	}
	if entries[0].Path != newest || entries[1].Path != second || entries[2].Path != tail {
		t.Fatalf("notes must render newest first: %+v", manifest.Entries)
	}
	newestEntry := pendingNoteEntry(t, manifest, newest)
	if want := PendingNotesTokenBudget / 3; newestEntry.Tokens > want {
		t.Fatalf("oversized newest note rendered %d tokens, its share is %d", newestEntry.Tokens, want)
	}
	if len(newestEntry.Gaps) != 1 {
		t.Fatalf("the cut newest note must carry one gap: %+v", newestEntry.Gaps)
	}
	gap := newestEntry.Gaps[0]
	if gap.FromLine <= 1 || gap.ToLine != 40 || gap.ToLine <= gap.FromLine {
		t.Fatalf("cut newest note gap wrong: %+v", gap)
	}
	// The visible lines are the note's head, numbered absolutely, with no line
	// inside the gap.
	for i, line := range newestEntry.Snapshot.Lines {
		if line.Number != i+1 || line.Text != strings.Repeat("b", 59) {
			t.Fatalf("newest note snapshot line %d = (%d, %q)", i, line.Number, line.Text)
		}
	}
	if last := newestEntry.Snapshot.Lines[len(newestEntry.Snapshot.Lines)-1].Number; last+1 != gap.FromLine {
		t.Fatalf("gap must start right after the last visible line: last=%d gap=%+v", last, gap)
	}
	if !strings.Contains(instruction, "1| "+strings.Repeat("b", 59)) {
		t.Fatalf("the cut note's first line must stay numbered:\n%s", instruction)
	}
	if strings.Contains(instruction, fmt.Sprintf("%d| %s", gap.FromLine, strings.Repeat("b", 59))) {
		t.Fatalf("a hidden line was rendered as a visible line:\n%s", instruction)
	}
	if len(bodies[newest]) != len(newestEntry.Snapshot.Lines) {
		t.Fatalf("rendered lines (%d) must match the snapshot (%d)", len(bodies[newest]), len(newestEntry.Snapshot.Lines))
	}

	secondEntry := pendingNoteEntry(t, manifest, second)
	if want := (PendingNotesTokenBudget - newestEntry.Tokens) / 2; secondEntry.Tokens > want {
		t.Fatalf("second note rendered %d tokens, its share is %d", secondEntry.Tokens, want)
	}
	if len(secondEntry.Gaps) != 1 || secondEntry.Gaps[0].ToLine != 40 {
		t.Fatalf("second note gap wrong: %+v", secondEntry.Gaps)
	}

	tailEntry := pendingNoteEntry(t, manifest, tail)
	if len(tailEntry.Gaps) != 0 {
		t.Fatalf("the small tail note must render whole: %+v", tailEntry.Gaps)
	}
	if got := strings.Join(bodies[tail], "\n"); got != "tail rule line\nsecond tail line" {
		t.Fatalf("tail note body = %q", got)
	}
	if tokens := noteBodyTokens(bodies); tokens > PendingNotesTokenBudget {
		t.Fatalf("unprefixed pending content = %d tokens, budget %d", tokens, PendingNotesTokenBudget)
	}
}

// TestPendingNotesDedupeCanonicalBodiesInjectOnce pins the render-boundary
// dedupe: byte-equal canonical bodies (BOM, CRLF and surrounding whitespace
// normalized away) within one scope inject once, the newest copy wins, and the
// duplicate files stay untouched on disk.
func TestPendingNotesDedupeCanonicalBodiesInjectOnce(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	newest := writeNote(t, root, "2026-08-20T09-00-02-newest.md", "# Rule\n\nPrefer root causes.", base.Add(2*time.Minute))
	bomCRLF := writeNote(t, root, "2026-08-20T09-00-01-bom-crlf.md", "\ufeff# Rule\r\n\r\nPrefer root causes.\r\n", base.Add(time.Minute))
	padded := writeNote(t, root, "2026-08-20T09-00-00-padded.md", "  # Rule\n\nPrefer root causes.  \n", base)

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if len(bodies) != 1 {
		t.Fatalf("duplicate bodies must inject once: %+v\n%s", bodies, instruction)
	}
	if got := strings.Join(bodies[newest], "\n"); got != "# Rule\n\nPrefer root causes." {
		t.Fatalf("kept note body = %q, want the newest copy", got)
	}
	if strings.Contains(instruction, bomCRLF) || strings.Contains(instruction, padded) {
		t.Fatalf("dropped duplicate paths must not be injected:\n%s", instruction)
	}
	if strings.Contains(instruction, "\ufeff") {
		t.Fatalf("the BOM copy should have been the dropped one:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 1 || entries[0].Path != newest {
		t.Fatalf("manifest entries = %+v, want only the newest copy %q", entries, newest)
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, dropped := range []string{bomCRLF, padded} {
		if strings.Contains(string(manifestJSON), dropped) {
			t.Fatalf("a dropped duplicate reached the manifest: %s", manifestJSON)
		}
	}
	// The files on disk are append-only facts: dedupe never edits or removes.
	notesDir := filepath.Join(root.MemoryRoot, filepath.FromSlash(AdHocNotesDir))
	onDisk, err := os.ReadDir(notesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(onDisk) != 3 {
		t.Fatalf("note files on disk = %d, want all 3 untouched", len(onDisk))
	}
}

// TestPendingNotesDedupeKeepsOneByteDifference pins how conservative the
// dedupe is: a note differing by a single byte is a distinct rule and both are
// injected.
func TestPendingNotesDedupeKeepsOneByteDifference(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	first := writeNote(t, root, "2026-08-20T09-00-01-a.md", "# Rule\n\nPrefer root causes.", base.Add(time.Minute))
	second := writeNote(t, root, "2026-08-20T09-00-00-b.md", "# Rule\n\nPrefer root causez.", base)

	_, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if len(bodies) != 2 {
		t.Fatalf("distinct rules must both inject: %+v", bodies)
	}
	for _, path := range []string{first, second} {
		if len(bodies[path]) == 0 {
			t.Fatalf("note %q missing: %+v", path, bodies)
		}
	}
	if entries := manifestEntriesOfKind(t, manifest, RecallKindNote); len(entries) != 2 {
		t.Fatalf("manifest entries = %+v, want both notes", entries)
	}
}

// TestPendingNotesDedupeSeparatesScopes pins that dedupe never crosses scopes:
// the same rule captured in the project scope and in global scope are two
// notes with different scope semantics, and both are injected.
func TestPendingNotesDedupeSeparatesScopes(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	projectRoot := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# Rule\n\nPrefer root causes."
	projectNote := writeNote(t, projectRoot, "2026-08-20T09-00-01-project.md", body, time.Now())
	globalNote := "global/" + writeNote(t, globalRoot, "2026-08-20T09-00-00-global.md", body, time.Now().Add(-time.Hour))

	_, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if len(bodies) != 2 {
		t.Fatalf("the same body in two scopes must inject twice: %+v", bodies)
	}
	for _, path := range []string{projectNote, globalNote} {
		if len(bodies[path]) == 0 {
			t.Fatalf("note %q missing: %+v", path, bodies)
		}
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 2 {
		t.Fatalf("manifest entries = %+v, want one per scope", entries)
	}
	if got := pendingNoteEntry(t, manifest, globalNote); got.Scope != string(ScopeGlobal) {
		t.Fatalf("global note scope = %q", got.Scope)
	}
	if got := pendingNoteEntry(t, manifest, projectNote); got.Scope != string(ScopeProject) {
		t.Fatalf("project note scope = %q", got.Scope)
	}
}

// TestPendingNotesDedupeRespectsConsolidationMarker pins that dedupe runs on
// what is still pending: a consolidated duplicate is already filtered, and
// once the marker passes the pending copies the section empties.
func TestPendingNotesDedupeRespectsConsolidationMarker(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	consolidated := writeNote(t, root, "2026-08-19T09-00-00-done.md", "# Done\n\nfolded into the summary", base.Add(-time.Hour))
	older := writeNote(t, root, "2026-08-20T09-00-00-old.md", "# Rule\n\nsame body", base)
	newest := writeNote(t, root, "2026-08-20T09-00-01-new.md", "# Rule\n\nsame body", base.Add(time.Minute))
	if err := markConsolidationStart(root, base.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if len(bodies) != 1 || len(bodies[newest]) == 0 {
		t.Fatalf("the pending duplicate pair must inject once as the newest: %+v\n%s", bodies, instruction)
	}
	if strings.Contains(instruction, older) || strings.Contains(instruction, consolidated) {
		t.Fatalf("a dropped duplicate or a consolidated note was injected:\n%s", instruction)
	}
	if entries := manifestEntriesOfKind(t, manifest, RecallKindNote); len(entries) != 1 || entries[0].Path != newest {
		t.Fatalf("manifest entries = %+v, want only %q", entries, newest)
	}

	if err := markConsolidationStart(root, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, _, afterBodies := renderPendingNotes(t, roots, projectKey)
	if len(afterBodies) != 0 || strings.Contains(after, newest) || strings.Contains(after, older) {
		t.Fatalf("notes still injected after consolidation:\n%s", after)
	}
}

// TestPendingNotesDedupeNormalizationIsConservative pins the canonical form
// and that dedupe reports the dropped paths for assertions only.
func TestPendingNotesDedupeNormalizationIsConservative(t *testing.T) {
	if got := canonicalNoteBody("\ufeffA  B\r\nC\r\n\n"); got != "A  B\nC" {
		t.Fatalf("canonical body = %q", got)
	}
	if canonicalNoteBody("A  B") == canonicalNoteBody("A B") {
		t.Fatal("inner whitespace must not be collapsed")
	}
	if canonicalNoteBody("Rule") == canonicalNoteBody("rule") {
		t.Fatal("case must not be folded")
	}
	if canonicalNoteBody("Rule") != canonicalNoteBody("  Rule\r\n") {
		t.Fatal("surrounding whitespace and CRLF are the only normalization")
	}

	kept, dropped := dedupePendingNotes([]pendingNote{
		{Path: "extensions/ad_hoc/notes/newest.md", Body: "# Rule\n\nsame"},
		{Path: "extensions/ad_hoc/notes/dup.md", Body: "\ufeff# Rule\r\n\r\nsame\r\n"},
		{Path: "extensions/ad_hoc/notes/distinct.md", Body: "# Rule\n\nsame x"},
	})
	if len(kept) != 2 || kept[0].Path != "extensions/ad_hoc/notes/newest.md" || kept[1].Path != "extensions/ad_hoc/notes/distinct.md" {
		t.Fatalf("kept = %+v, want the newest copy and the distinct note", kept)
	}
	if len(dropped) != 1 || dropped[0] != "extensions/ad_hoc/notes/dup.md" {
		t.Fatalf("dropped = %+v, want the older duplicate", dropped)
	}
}

// TestPendingNotesBudgetHugeNoteKeepsSmallNotes pins the per-note split: a
// huge newest note spends only its own share of the budget (cut at a line
// boundary with the unnumbered marker), and the small notes captured before it
// still render whole instead of being pushed out of the middle.
func TestPendingNotesBudgetHugeNoteKeepsSmallNotes(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	huge := writeNote(t, root, "2026-08-20T09-00-03-huge.md", repeatedNoteBody("h", 90, 60), base.Add(3*time.Minute))
	smallOne := writeNote(t, root, "2026-08-20T09-00-02-small-one.md", "# Small one\n\nkeep this rule", base.Add(2*time.Minute))
	smallTwo := writeNote(t, root, "2026-08-20T09-00-01-small-two.md", "# Small two\n\nkeep this too", base.Add(time.Minute))
	smallThree := writeNote(t, root, "2026-08-20T09-00-00-small-three.md", "# Small three\n\nand this one", base)

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if len(bodies) != 4 {
		t.Fatalf("rendered notes = %d, want all 4: %+v", len(bodies), bodies)
	}
	for path, want := range map[string]string{
		smallOne:   "# Small one\n\nkeep this rule",
		smallTwo:   "# Small two\n\nkeep this too",
		smallThree: "# Small three\n\nand this one",
	} {
		if got := strings.Join(bodies[path], "\n"); got != want {
			t.Fatalf("small note %q rendered %q, want %q", path, got, want)
		}
		if entry := pendingNoteEntry(t, manifest, path); len(entry.Gaps) != 0 {
			t.Fatalf("small note %q must render whole: %+v", path, entry.Gaps)
		}
	}

	// 800 tokens over 4 notes: the huge newest note gets 200 tokens = 800
	// bytes, which is 8 whole 90-byte lines (8*90+7 = 727); line 9 would be
	// 818 bytes and is hidden with the rest.
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("the huge note must be cut with the marker:\n%s", instruction)
	}
	hugeEntry := pendingNoteEntry(t, manifest, huge)
	if want := PendingNotesTokenBudget / 4; hugeEntry.Tokens > want {
		t.Fatalf("huge newest note rendered %d tokens, its share is %d", hugeEntry.Tokens, want)
	}
	if len(hugeEntry.Snapshot.Lines) != 8 {
		t.Fatalf("huge note visible lines = %d, want the 8 whole lines that fit 800 bytes", len(hugeEntry.Snapshot.Lines))
	}
	for i, line := range hugeEntry.Snapshot.Lines {
		if line.Number != i+1 || line.Text != strings.Repeat("h", 90) {
			t.Fatalf("huge note snapshot line %d = (%d, %q)", i, line.Number, line.Text)
		}
	}
	if len(hugeEntry.Gaps) != 1 || hugeEntry.Gaps[0].FromLine != 9 || hugeEntry.Gaps[0].ToLine != 60 {
		t.Fatalf("huge note gap = %+v, want lines 9..60 hidden", hugeEntry.Gaps)
	}
	if !strings.Contains(instruction, "1| "+strings.Repeat("h", 90)) || !strings.Contains(instruction, "8| "+strings.Repeat("h", 90)) {
		t.Fatalf("huge note must render its numbered head lines:\n%s", instruction)
	}
	if strings.Contains(instruction, "9| ") {
		t.Fatalf("a hidden line was rendered as a visible line:\n%s", instruction)
	}
	for _, line := range strings.Split(instruction, "\n") {
		if strings.Contains(line, tokenMarkerContents()) && !strings.HasPrefix(line, "…") {
			t.Fatalf("the truncation marker must stay unnumbered: %q", line)
		}
	}
	if tokens := noteBodyTokens(bodies); tokens > PendingNotesTokenBudget {
		t.Fatalf("unprefixed pending content = %d tokens, budget %d", tokens, PendingNotesTokenBudget)
	}
}

// TestPendingNotesBudgetOversizedNewestGetsItsShare pins the arithmetic of the
// split: with r notes left and B tokens of budget, the next note gets B/r, and
// every older note still receives its own share after the cut.
func TestPendingNotesBudgetOversizedNewestGetsItsShare(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	newest := writeNote(t, root, "2026-08-20T09-00-02-newest.md", repeatedNoteBody("n", 60, 50), base.Add(2*time.Minute))
	second := writeNote(t, root, "2026-08-20T09-00-01-second.md", repeatedNoteBody("s", 49, 40), base.Add(time.Minute))
	tail := writeNote(t, root, "2026-08-20T09-00-00-tail.md", "# Tail\n\nkeep me", base)

	_, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 3 {
		t.Fatalf("note entries = %d, want 3: %+v", len(entries), entries)
	}
	if entries[0].Path != newest || entries[1].Path != second || entries[2].Path != tail {
		t.Fatalf("notes must render newest first: %+v", entries)
	}
	newestEntry := entries[0]
	if want := PendingNotesTokenBudget / 3; newestEntry.Tokens > want {
		t.Fatalf("newest rendered %d tokens, its share is %d", newestEntry.Tokens, want)
	}
	if len(newestEntry.Gaps) != 1 || newestEntry.Gaps[0].ToLine != 50 {
		t.Fatalf("newest gap = %+v, want its hidden tail", newestEntry.Gaps)
	}
	if len(newestEntry.Snapshot.Lines) == 0 || newestEntry.Snapshot.Lines[0].Number != 1 {
		t.Fatalf("newest snapshot = %+v", newestEntry.Snapshot)
	}

	secondEntry := entries[1]
	if want := (PendingNotesTokenBudget - newestEntry.Tokens) / 2; secondEntry.Tokens > want {
		t.Fatalf("second rendered %d tokens, its share is %d", secondEntry.Tokens, want)
	}
	if len(secondEntry.Gaps) != 1 || secondEntry.Gaps[0].ToLine != 40 {
		t.Fatalf("second gap = %+v, want its hidden tail", secondEntry.Gaps)
	}

	tailEntry := entries[2]
	if len(tailEntry.Gaps) != 0 {
		t.Fatalf("the small oldest note must render whole: %+v", tailEntry.Gaps)
	}
	if got := strings.Join(bodies[tail], "\n"); got != "# Tail\n\nkeep me" {
		t.Fatalf("tail body = %q", got)
	}
	if tokens := noteBodyTokens(bodies); tokens > PendingNotesTokenBudget {
		t.Fatalf("unprefixed pending content = %d tokens, budget %d", tokens, PendingNotesTokenBudget)
	}
}

// TestPendingNotesBudgetSingleNoteCutAtTheFullBudget pins the r = 1 case: a
// lone note larger than the budget renders its top lines up to the full 800
// tokens (at a line boundary) plus the marker. The budget governs the
// unprefixed body content, so the numbered block itself may exceed it by the
// prefixes and the marker.
func TestPendingNotesBudgetSingleNoteCutAtTheFullBudget(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	long := writeNote(t, root, "2026-08-20T09-00-00-long.md", repeatedNoteBody("l", 90, 100), time.Now())

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	entry := pendingNoteEntry(t, manifest, long)
	if entry.Tokens > PendingNotesTokenBudget {
		t.Fatalf("a lone note rendered %d tokens, budget %d", entry.Tokens, PendingNotesTokenBudget)
	}
	if entry.Tokens < PendingNotesTokenBudget-8 {
		t.Fatalf("a lone oversized note rendered only %d of its %d-token budget", entry.Tokens, PendingNotesTokenBudget)
	}
	if len(entry.Gaps) != 1 || entry.Gaps[0].ToLine != 100 {
		t.Fatalf("gap = %+v, want the hidden tail of a 100-line note", entry.Gaps)
	}
	if last := entry.Snapshot.Lines[len(entry.Snapshot.Lines)-1].Number; last+1 != entry.Gaps[0].FromLine {
		t.Fatalf("gap must start right after the last visible line: last=%d gap=%+v", last, entry.Gaps)
	}
	if tokens := noteBodyTokens(bodies); tokens > PendingNotesTokenBudget {
		t.Fatalf("unprefixed pending content = %d tokens, budget %d", tokens, PendingNotesTokenBudget)
	}
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("the cut must keep the marker:\n%s", instruction)
	}
	if prefixed := approxTokens(len(renderedNoteBlock(instruction, long))); prefixed <= PendingNotesTokenBudget {
		t.Fatalf("the prefixed block (%d tokens) should exceed the unprefixed budget (%d)", prefixed, PendingNotesTokenBudget)
	}
}

// TestPendingNotesBudgetAbsentNoteHasNoManifestEntry pins the absent case: a
// note with no line that fits its share at a line boundary is absent — no
// header, no marker, no manifest entry — and never spends the budget the
// older notes still need.
func TestPendingNotesBudgetAbsentNoteHasNoManifestEntry(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-time.Hour)
	huge := writeNote(t, root, "2026-08-20T09-00-01-single-line.md", strings.Repeat("x", 5000), base.Add(time.Minute))
	small := writeNote(t, root, "2026-08-20T09-00-00-small.md", "# Small\n\nstill here", base)

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	if strings.Contains(instruction, "### "+huge) || strings.Contains(instruction, strings.Repeat("x", 100)) {
		t.Fatalf("a note with no line under its allowance must be absent:\n%s", instruction)
	}
	if strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("an absent note leaves no marker:\n%s", instruction)
	}
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != 1 || entries[0].Path != small {
		t.Fatalf("manifest entries = %+v, want only %q", entries, small)
	}
	if len(bodies) != 1 || strings.Join(bodies[small], "\n") != "# Small\n\nstill here" {
		t.Fatalf("the small note must still render whole: %+v", bodies)
	}
}

// TestPendingNotesBudgetDeterministic pins that identical inputs render a
// byte-identical block and manifest, with the equal-mtime tie broken by path.
func TestPendingNotesBudgetDeterministic(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	same := time.Now().Add(-time.Hour)
	writeNote(t, root, "2026-08-20T09-00-00-alpha.md", repeatedNoteBody("p", 40, 30), same)
	writeNote(t, root, "2026-08-20T09-00-00-bravo.md", repeatedNoteBody("q", 40, 30), same)
	writeNote(t, root, "2026-08-20T09-00-01-newest.md", repeatedNoteBody("r", 40, 30), same.Add(time.Minute))

	first, firstManifest, _ := renderPendingNotes(t, roots, projectKey)
	second, secondManifest, _ := renderPendingNotes(t, roots, projectKey)
	if first != second {
		t.Fatalf("identical inputs rendered different instructions:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	firstJSON, err := json.Marshal(firstManifest)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := json.Marshal(secondManifest)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatalf("identical inputs rendered different manifests:\n%s\n%s", firstJSON, secondJSON)
	}
	entries := manifestEntriesOfKind(t, firstManifest, RecallKindNote)
	want := []string{
		"extensions/ad_hoc/notes/2026-08-20T09-00-01-newest.md",
		"extensions/ad_hoc/notes/2026-08-20T09-00-00-bravo.md",
		"extensions/ad_hoc/notes/2026-08-20T09-00-00-alpha.md",
	}
	if len(entries) != len(want) {
		t.Fatalf("note entries = %d, want %d: %+v", len(entries), len(want), entries)
	}
	for i, path := range want {
		if entries[i].Path != path {
			t.Fatalf("entry %d = %q, want %q (newest first, then path descending)", i, entries[i].Path, path)
		}
	}
}

// TestPendingNotesBudgetTwelveNoteCapAcrossScopes pins the count cap on the
// injected set: a turn never renders more than maxPendingNotes pending notes
// across both scopes, and each scope injects at most that many.
func TestPendingNotesBudgetTwelveNoteCapAcrossScopes(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	projectRoot := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-2 * time.Hour)
	for i := range maxPendingNotes - 3 {
		writeNote(t, projectRoot, fmt.Sprintf("2026-08-20T09-00-%02d-project-%d.md", i, i),
			fmt.Sprintf("# Rule %d\n\nrule body %d", i, i), base.Add(time.Duration(i*2)*time.Minute))
		writeNote(t, globalRoot, fmt.Sprintf("2026-08-20T09-00-%02d-global-%d.md", i, i),
			fmt.Sprintf("# Global %d\n\nglobal body %d", i, i), base.Add(time.Duration(i*2+1)*time.Minute))
	}

	_, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != maxPendingNotes || len(bodies) != maxPendingNotes {
		t.Fatalf("note entries = %d (rendered %d), want the cap %d", len(entries), len(bodies), maxPendingNotes)
	}
	perScope := map[string]int{}
	for _, entry := range entries {
		perScope[entry.Scope]++
		if len(entry.Gaps) != 0 {
			t.Fatalf("small note cut under the split budget: %+v", entry)
		}
	}
	for scope, count := range perScope {
		if count > maxPendingNotes {
			t.Fatalf("%s injected %d notes, cap %d", scope, count, maxPendingNotes)
		}
	}
	if tokens := noteBodyTokens(bodies); tokens > PendingNotesTokenBudget {
		t.Fatalf("unprefixed pending content = %d tokens, budget %d", tokens, PendingNotesTokenBudget)
	}
}

// TestPendingNotesConsolidatedNotesNeverConsumeCapSlots pins the filter order:
// consolidated notes are dropped before the count cap, so a backlog of already
// folded notes can never take a slot from the pending ones.
func TestPendingNotesConsolidatedNotesNeverConsumeCapSlots(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	base := time.Now().Add(-3 * time.Hour)
	for i := range maxPendingNotes + 5 {
		writeNote(t, root, fmt.Sprintf("2026-08-19T09-00-%02d-old-%d.md", i, i),
			fmt.Sprintf("# Old %d\n\nold body %d", i, i), base.Add(time.Duration(i)*time.Minute))
	}
	if err := markConsolidationStart(root, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	pendingBase := base.Add(2 * time.Hour)
	wantPaths := make([]string, 0, maxPendingNotes)
	for i := range maxPendingNotes {
		wantPaths = append(wantPaths, writeNote(t, root, fmt.Sprintf("2026-08-20T09-00-%02d-pending-%d.md", i, i),
			fmt.Sprintf("# Pending %d\n\npending body %d", i, i), pendingBase.Add(time.Duration(i)*time.Minute)))
	}

	instruction, manifest, bodies := renderPendingNotes(t, roots, projectKey)
	entries := manifestEntriesOfKind(t, manifest, RecallKindNote)
	if len(entries) != len(wantPaths) {
		t.Fatalf("note entries = %d, want all %d pending notes: %+v", len(entries), len(wantPaths), entries)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Path] = true
	}
	for _, path := range wantPaths {
		if !seen[path] {
			t.Fatalf("pending note %q missing from the manifest: %+v", path, entries)
		}
	}
	if strings.Contains(instruction, "old body") || len(bodies) != len(wantPaths) {
		t.Fatalf("consolidated notes must not be injected or take a slot:\n%s", instruction)
	}
}

// TestPendingNotesHeadLineBudgetHelper pins the per-note cut's arithmetic: the
// allowance is measured on the joined line content with the same
// four-bytes-per-token estimate the middle cut uses, and the cut never splits
// a line.
func TestPendingNotesHeadLineBudgetHelper(t *testing.T) {
	lines := []string{"aaaa", "bbbb"}
	if got := headLinesWithinTokens(lines, 0); got != 0 {
		t.Fatalf("zero budget keeps %d lines", got)
	}
	if got := headLinesWithinTokens(nil, 10); got != 0 {
		t.Fatalf("no lines keeps %d", got)
	}
	// 2 tokens = 8 bytes: "aaaa" (4) fits, "aaaa\nbbbb" (9) does not.
	if got := headLinesWithinTokens(lines, 2); got != 1 {
		t.Fatalf("2-token budget keeps %d lines, want 1", got)
	}
	if got := headLinesWithinTokens(lines, 3); got != 2 {
		t.Fatalf("3-token budget keeps %d lines, want 2", got)
	}
	// A single line over the allowance keeps nothing: the cut is line-based.
	if got := headLinesWithinTokens([]string{"123456789"}, 2); got != 0 {
		t.Fatalf("an over-long single line kept %d lines, want 0", got)
	}
	if got := headLinesWithinTokens([]string{"abcd"}, 1); got != 1 {
		t.Fatalf("an exact-fit line kept %d lines, want 1", got)
	}
}

// renderPendingNotes renders the recall half of the turn instruction and reads
// the rendered pending-note blocks back into their unprefixed body lines.
func renderPendingNotes(t *testing.T, roots Roots, projectKey string) (string, *InstructionManifest, map[string][]string) {
	t.Helper()
	instruction, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	return instruction, manifest, pendingNoteBodies(t, instruction)
}

// pendingNoteBodies reads the rendered pending-note blocks back: one entry per
// rendered note, holding the unprefixed body lines in render order. Headers,
// markers and blank separators are display, not body content; every body line
// must carry its absolute number prefix.
func pendingNoteBodies(t *testing.T, instruction string) map[string][]string {
	t.Helper()
	bodies := map[string][]string{}
	current := ""
	for _, line := range strings.Split(instruction, "\n") {
		if strings.HasPrefix(line, "### ") {
			current = ""
			path := strings.TrimPrefix(line, "### ")
			if strings.HasPrefix(path, AdHocNotesDir+"/") || strings.HasPrefix(path, "global/"+AdHocNotesDir+"/") {
				current = path
				bodies[path] = nil
			}
			continue
		}
		if current == "" || strings.TrimSpace(line) == "" || strings.Contains(line, tokenMarkerContents()) {
			continue
		}
		pipe := strings.Index(line, "| ")
		if pipe <= 0 {
			t.Fatalf("pending note line %q carries no absolute line number prefix", line)
		}
		if _, err := strconv.Atoi(line[:pipe]); err != nil {
			t.Fatalf("pending note line %q has a non-numeric number prefix", line)
		}
		bodies[current] = append(bodies[current], line[pipe+2:])
	}
	return bodies
}

// noteBodyTokens sums the code's own token estimate over the unprefixed body
// content the instruction shows, block by block.
func noteBodyTokens(bodies map[string][]string) int {
	total := 0
	for _, lines := range bodies {
		total += approxTokens(len(strings.Join(lines, "\n")))
	}
	return total
}

// pendingNoteEntry returns the manifest entry of one rendered pending note.
func pendingNoteEntry(t *testing.T, manifest *InstructionManifest, path string) ManifestEntry {
	t.Helper()
	for _, entry := range manifestEntriesOfKind(t, manifest, RecallKindNote) {
		if entry.Path == path {
			return entry
		}
	}
	t.Fatalf("no manifest entry for pending note %q: %+v", path, manifest.Entries)
	return ManifestEntry{}
}

// repeatedNoteBody builds a note body of count lines, each char*width long.
func repeatedNoteBody(char string, width, count int) string {
	return strings.TrimSuffix(strings.Repeat(strings.Repeat(char, width)+"\n", count), "\n")
}

// renderedNoteBlock returns the instruction text from a note's header to the
// end of the instruction, for size assertions that look at the prefixed block.
func renderedNoteBlock(instruction, path string) string {
	header := "### " + path
	start := strings.Index(instruction, header)
	if start < 0 {
		return ""
	}
	return strings.TrimRight(instruction[start:], "\n")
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

// TestSummarySectionAccountingSplitsHeadingsAndPreamble pins the split: only a
// column-0 `## ` opens a section, every line before the first one is the
// preamble, `### ` subheadings and indented text stay with the section that is
// open, names keep their case, and the heading line belongs to its section.
func TestSummarySectionAccountingSplitsHeadingsAndPreamble(t *testing.T) {
	lines := []string{
		"v1 summary",
		"written by consolidation",
		"## User Profile",
		"- tone: concise",
		"### Subheading is not a section",
		"  ## indented heading is body text",
		"## User preferences",
		"- no defensive code",
		"## General Tips",
		"",
		"## what's in memory",
		"### Older Memory Topics",
		"   - an indented topic line",
	}
	want := []struct {
		name string
		from int
		to   int
	}{
		{"preamble", 0, 2},
		{"User Profile", 2, 6},
		{"User preferences", 6, 8},
		{"General Tips", 8, 10},
		{"what's in memory", 10, 13},
	}
	sections := splitSummarySections(lines)
	if len(sections) != len(want) {
		t.Fatalf("sections = %d, want %d: %+v", len(sections), len(want), sections)
	}
	total := 0
	for i, w := range want {
		got := sections[i]
		if got.name != w.name {
			t.Fatalf("section %d name = %q, want %q", i, got.name, w.name)
		}
		if got.start != w.from || len(got.lines) != w.to-w.from {
			t.Fatalf("section %d (%s) covers [%d,%d), want [%d,%d)", i, w.name, got.start, got.start+len(got.lines), w.from, w.to)
		}
		for j, line := range got.lines {
			if line != lines[w.from+j] {
				t.Fatalf("section %d line %d = %q, want %q", i, j, line, lines[w.from+j])
			}
		}
		total += len(got.lines)
	}
	if total != len(lines) {
		t.Fatalf("sections hold %d lines, want every one of the %d input lines", total, len(lines))
	}

	// Accounting the whole file counts each section's own lines, heading line
	// included, with the same estimate the manifest's Tokens uses.
	accounts := sectionTokenAccounts(lines, len(lines), len(lines))
	if len(accounts) != len(want) {
		t.Fatalf("full account sections = %d, want %d: %+v", len(accounts), len(want), accounts)
	}
	for i, w := range want {
		account := accounts[i]
		if account.Name != w.name || account.Lines != w.to-w.from {
			t.Fatalf("account %d = %+v, want %q with %d lines", i, account, w.name, w.to-w.from)
		}
		if wantTokens := approxTokens(len(strings.Join(lines[w.from:w.to], "\n"))); account.Tokens != wantTokens {
			t.Fatalf("account %d (%s) tokens = %d, want %d", i, w.name, account.Tokens, wantTokens)
		}
	}
}

// TestSummarySectionAccountingCountsVisibleHeadAndTail pins the manifest
// account: each section reports only the lines the render kept, in file order,
// and the sections are accounted per their own tiered cut (plan 601) rather
// than one whole-file cut — the profile and the preamble stay whole, the core
// sections and the index are cut inside themselves.
func TestSummarySectionAccountingCountsVisibleHeadAndTail(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	var lines []string
	lines = append(lines, "v1 summary", "written by consolidation")
	addSection := func(heading, prefix string, count int) {
		lines = append(lines, heading)
		for i := 0; i < count; i++ {
			lines = append(lines, fmt.Sprintf("%s item %02d %s", prefix, i, strings.Repeat("x", 80)))
		}
	}
	addSection("## User Profile", "profile", 10)
	addSection("## User preferences", "pref", 10)
	addSection("## General Tips", "tip", 40)
	addSection("## What's in Memory", "index", 20)
	addSection("## Appendix", "app", 60)
	writeSummary(t, roots.Scope(Scope{Kind: ScopeProject, Key: projectKey}), strings.Join(lines, "\n"))

	_, manifest, err := RenderTurnInstructionWithManifest(roots, projectKey, InstructionOptions{Recall: true})
	if err != nil {
		t.Fatal(err)
	}
	entry := manifestEntriesOfKind(t, manifest, RecallKindSummary)[0]

	fullLines := map[string][]string{}
	order := []string{}
	for _, section := range splitSummarySections(lines) {
		fullLines[section.name] = section.lines
		order = append(order, section.name)
	}
	if len(order) != 6 {
		t.Fatalf("fixture sections = %v, want preamble plus five headings", order)
	}
	if len(entry.Gaps) != 3 {
		t.Fatalf("a tiered summary records one gap per cut section: %+v", entry.Gaps)
	}

	visible := map[string]ManifestSection{}
	for _, section := range entry.Sections {
		visible[section.Name] = section
	}
	// Every section is still represented, in the file's order. A section
	// hidden entirely would be left out — none is here.
	wantOrder := []string{"preamble", "User Profile", "User preferences", "General Tips", "What's in Memory", "Appendix"}
	if len(entry.Sections) != len(wantOrder) {
		t.Fatalf("visible sections = %+v, want %v", entry.Sections, wantOrder)
	}
	for i, name := range wantOrder {
		if entry.Sections[i].Name != name {
			t.Fatalf("visible section %d = %q, want %q: %+v", i, entry.Sections[i].Name, name, entry.Sections)
		}
	}
	// The preamble, the profile and the preferences (the first core section,
	// which the shared budget still covers whole) stay complete.
	for _, name := range []string{"preamble", "User Profile", "User preferences"} {
		if got, want := visible[name].Lines, len(fullLines[name]); got != want {
			t.Fatalf("%s visible lines = %d, want all %d", name, got, want)
		}
	}
	// The later core sections and the index are cut inside themselves, never
	// hidden.
	for _, name := range []string{"General Tips", "What's in Memory", "Appendix"} {
		got, want := visible[name].Lines, len(fullLines[name])
		if got <= 0 || got >= want {
			t.Fatalf("%s visible lines = %d, want a partial cut of %d", name, got, want)
		}
	}
	sum := 0
	for _, section := range entry.Sections {
		if section.Tokens <= 0 {
			t.Fatalf("visible section %s has %d tokens", section.Name, section.Tokens)
		}
		sum += section.Lines
	}
	if want := len(entry.Snapshot.Lines); sum != want {
		t.Fatalf("visible lines across sections = %d, want the %d snapshot lines", sum, want)
	}
	// A section kept whole reports the whole section's tokens.
	if got, want := visible["User Profile"].Tokens, approxTokens(len(strings.Join(fullLines["User Profile"], "\n"))); got != want {
		t.Fatalf("User Profile tokens = %d, want %d", got, want)
	}
}

// summaryFixtureLine is one summary body line padded to exactly width bytes.
func summaryFixtureLine(prefix string, i, width int) string {
	line := fmt.Sprintf("%s %02d ", prefix, i)
	if len(line) >= width {
		return line
	}
	return line + strings.Repeat("x", width-len(line))
}

// injectedSummaryLines splits a rendered summary back into the numbered lines
// it shows and the cut markers between them.
func injectedSummaryLines(t *testing.T, content string) (numbers []int, texts []string, markers int) {
	t.Helper()
	for _, row := range strings.Split(content, "\n") {
		prefix, text, ok := strings.Cut(row, "| ")
		if !ok {
			if !strings.Contains(row, tokenMarkerContents()) {
				t.Fatalf("rendered summary row %q is neither numbered nor a marker", row)
			}
			markers++
			continue
		}
		number, err := strconv.Atoi(prefix)
		if err != nil {
			t.Fatalf("rendered summary row %q has no absolute line number", row)
		}
		numbers = append(numbers, number)
		texts = append(texts, text)
	}
	return numbers, texts, markers
}

// TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex pins plan 601's
// section budgets on a summary with all four template sections: the preamble
// and the profile stay whole, the core sections keep their head and tail under
// one shared budget, the index keeps its head under its own budget, and each
// hidden run — inside a section or after the last one — is one gap and one
// marker in the rendered prompt.
func TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	var lines []string
	lines = append(lines, "v1 summary", "")
	addSection := func(heading, prefix string, count int) {
		lines = append(lines, heading)
		for i := 0; i < count; i++ {
			lines = append(lines, summaryFixtureLine(prefix, i, 100))
		}
	}
	addSection("## User Profile", "- profile", 3)
	addSection("## User preferences", "- pref", 40)
	addSection("## General Tips", "- tip", 40)
	addSection("## What's in Memory", "- topic", 30)
	writeSummary(t, root, strings.Join(lines, "\n"))

	content, entry, err := readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil {
		t.Fatal("a sectioned summary must produce a manifest entry")
	}

	numbers, texts, markers := injectedSummaryLines(t, content)
	for i := 1; i < len(numbers); i++ {
		if numbers[i] <= numbers[i-1] {
			t.Fatalf("visible line numbers must increase: %d then %d", numbers[i-1], numbers[i])
		}
	}
	for i, number := range numbers {
		if number < 1 || number > len(lines) || lines[number-1] != texts[i] {
			t.Fatalf("visible line %d = %q, want the file's line %d", number, texts[i], number)
		}
	}
	if markers != 3 {
		t.Fatalf("cut markers = %d, want one per gap: %s", markers, content)
	}

	ranges := map[string][2]int{}
	sectionsOf := map[string]summarySection{}
	for _, section := range splitSummarySections(lines) {
		ranges[section.name] = [2]int{section.start + 1, section.start + len(section.lines)}
		sectionsOf[section.name] = section
	}
	wantOrder := []string{"preamble", "User Profile", "User preferences", "General Tips", "What's in Memory"}
	if len(entry.Sections) != len(wantOrder) {
		t.Fatalf("visible sections = %+v, want %v", entry.Sections, wantOrder)
	}
	visible := map[string]ManifestSection{}
	total := 0
	for i, name := range wantOrder {
		if entry.Sections[i].Name != name {
			t.Fatalf("visible section %d = %q, want %q: %+v", i, entry.Sections[i].Name, name, entry.Sections)
		}
		visible[name] = entry.Sections[i]
		total += entry.Sections[i].Lines
	}
	if total != len(numbers) || total != len(entry.Snapshot.Lines) {
		t.Fatalf("section lines = %d, visible lines = %d, snapshot lines = %d", total, len(numbers), len(entry.Snapshot.Lines))
	}
	if want := approxTokens(len(strings.Join(texts, "\n"))); entry.Tokens != want {
		t.Fatalf("entry tokens = %d, want %d", entry.Tokens, want)
	}

	// The profile is small enough to stay whole: its heading and all three
	// lines are in the prompt.
	if visible["User Profile"].Lines != 4 {
		t.Fatalf("User Profile lines = %d, want the heading plus all three lines", visible["User Profile"].Lines)
	}
	shown := map[string]bool{}
	for _, text := range texts {
		shown[text] = true
	}
	for _, line := range sectionsOf["User Profile"].lines {
		if !shown[line] {
			t.Fatalf("User Profile line %q must stay visible:\n%s", line, content)
		}
	}
	// Both core sections keep a head and a tail under the shared budget.
	for _, name := range []string{"User preferences", "General Tips"} {
		if got, want := visible[name].Lines, len(sectionsOf[name].lines); got <= 0 || got >= want {
			t.Fatalf("%s visible lines = %d, want a partial cut of %d", name, got, want)
		}
	}
	// The index keeps its heading plus the lines that fit its own budget.
	if got, want := visible["What's in Memory"].Lines, 16; got != want {
		t.Fatalf("What's in Memory lines = %d, want %d", got, want)
	}

	// One gap per cut section, in file order, inside that section's lines.
	if len(entry.Gaps) != 3 {
		t.Fatalf("gaps = %d, want the two core cuts and the index tail: %+v", len(entry.Gaps), entry.Gaps)
	}
	visibleNumbers := map[int]bool{}
	for _, number := range numbers {
		visibleNumbers[number] = true
	}
	for i, name := range []string{"User preferences", "General Tips", "What's in Memory"} {
		gap := entry.Gaps[i]
		if gap.FromLine > gap.ToLine {
			t.Fatalf("gap %d is inverted: %+v", i, gap)
		}
		if gap.FromLine < ranges[name][0] || gap.ToLine > ranges[name][1] {
			t.Fatalf("gap %d = %+v must sit inside %s (%d..%d)", i, gap, name, ranges[name][0], ranges[name][1])
		}
		for n := gap.FromLine; n <= gap.ToLine; n++ {
			if visibleNumbers[n] {
				t.Fatalf("gap %d line %d is also visible", i, n)
			}
		}
	}
}

// TestTieredSummaryRenderCutsAnOversizedProfileByHead pins the profile's own
// cap: it is a strict head cut, so the line that would cross it is dropped
// whole and the hidden tail is one gap.
func TestTieredSummaryRenderCutsAnOversizedProfileByHead(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	var lines []string
	lines = append(lines, "v1 summary")
	lines = append(lines, "## User Profile")
	for i := 0; i < 20; i++ {
		lines = append(lines, summaryFixtureLine("- profile", i, 200))
	}
	lines = append(lines, "## User preferences", "- pref 00 kept")
	lines = append(lines, "## General Tips", "- tip 00 kept")
	lines = append(lines, "## What's in Memory", "- topic 00 kept")
	writeSummary(t, root, strings.Join(lines, "\n"))

	content, entry, err := readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil {
		t.Fatal("a sectioned summary must produce a manifest entry")
	}
	if !strings.Contains(content, "- profile 12 ") {
		t.Fatalf("the profile head must reach line 13:\n%s", content)
	}
	visible := map[string]ManifestSection{}
	for _, section := range entry.Sections {
		visible[section.Name] = section
	}
	if got, want := visible["User Profile"].Lines, 14; got != want {
		t.Fatalf("User Profile lines = %d, want the heading plus 13 lines", got)
	}
	for _, name := range []string{"User preferences", "General Tips", "What's in Memory"} {
		if got := visible[name].Lines; got != 2 {
			t.Fatalf("%s lines = %d, want its heading and its one line", name, got)
		}
	}
	if len(entry.Gaps) != 1 {
		t.Fatalf("gaps = %d, want the profile's hidden tail: %+v", len(entry.Gaps), entry.Gaps)
	}
	gap := entry.Gaps[0]
	if gap.ToLine != gap.FromLine+6 {
		t.Fatalf("the profile hides seven lines: %+v", gap)
	}
}

// TestTieredSummaryRenderGlobalCoreBudgetHidesAnIndex pins the global scope's
// budget: its core sections share the global core budget and are cut fairly,
// and its index budget is zero, so an index section is hidden whole and
// recorded as one gap.
func TestTieredSummaryRenderGlobalCoreBudgetHidesAnIndex(t *testing.T) {
	roots, _ := newInstructionRoots(t)
	root := roots.Scope(GlobalScope())
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	lines = append(lines, "v1 summary")
	lines = append(lines, "## User Profile", "- tone: concise")
	coreStart := map[string][2]int{}
	for _, section := range []struct{ heading, prefix string }{
		{"## User preferences", "- pref"},
		{"## General Tips", "- tip"},
	} {
		coreStart[section.heading] = [2]int{len(lines) + 1, 0}
		lines = append(lines, section.heading)
		for i := 0; i < 20; i++ {
			lines = append(lines, summaryFixtureLine(section.prefix, i, 100))
		}
		coreStart[section.heading] = [2]int{coreStart[section.heading][0], len(lines)}
	}
	indexStart := len(lines) + 1
	lines = append(lines, "## What's in Memory")
	for i := 0; i < 20; i++ {
		lines = append(lines, summaryFixtureLine("- topic", i, 100))
	}
	if err := os.WriteFile(SummaryPath(root), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	content, entry, err := readSummaryWithManifest(root, ScopeGlobal, globalSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil {
		t.Fatal("a global summary must produce a manifest entry")
	}
	visible := map[string]ManifestSection{}
	for _, section := range entry.Sections {
		visible[section.Name] = section
	}
	if _, ok := visible["What's in Memory"]; ok {
		t.Fatalf("a zero index budget must hide the index section: %+v", entry.Sections)
	}
	if strings.Contains(content, "## What's in Memory") {
		t.Fatalf("the hidden index must not render:\n%s", content)
	}
	for heading, span := range coreStart {
		name := strings.TrimPrefix(heading, "## ")
		account, ok := visible[name]
		if !ok {
			t.Fatalf("%s must keep visible lines: %+v", name, entry.Sections)
		}
		full := span[1] - span[0] + 1
		if account.Lines <= 0 || account.Lines >= full {
			t.Fatalf("%s visible lines = %d, want a partial cut of %d", name, account.Lines, full)
		}
	}
	if len(entry.Gaps) != 3 {
		t.Fatalf("gaps = %d, want the two core cuts and the whole index: %+v", len(entry.Gaps), entry.Gaps)
	}
	indexGap := entry.Gaps[len(entry.Gaps)-1]
	if indexGap.FromLine != indexStart || indexGap.ToLine != len(lines) {
		t.Fatalf("index gap = %+v, want %d..%d", indexGap, indexStart, len(lines))
	}
}

// TestTieredSummaryRenderFallsBackForAHeadinglessSummary pins the fallback: a
// summary with no `## ` heading at all has nothing to attribute tokens to, so
// it renders exactly as the whole-file middle cut always did, under the
// scope's ReadPath*TokenBudget.
func TestTieredSummaryRenderFallsBackForAHeadinglessSummary(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	var lines []string
	for i := 1; i <= 150; i++ {
		lines = append(lines, fmt.Sprintf("%03d %s", i, strings.Repeat("x", 100)))
	}
	writeSummary(t, root, strings.Join(lines, "\n"))

	content, entry, err := readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil {
		t.Fatal("a headingless summary must produce a manifest entry")
	}
	parsed, lineOffset := numberedLines(strings.Join(lines, "\n"))
	headCount, tailStart, marker := middleLines(parsed, ReadPathProjectTokenBudget)
	wantContent, wantSnapshot := renderInjectedLines(parsed, lineOffset, headCount, tailStart, marker)
	want := summaryManifestEntry(ScopeProject, "memory_summary.md", parsed, lineOffset, headCount, tailStart, wantSnapshot)
	if content != wantContent {
		t.Fatalf("fallback rendering changed:\ngot:\n%s\nwant:\n%s", content, wantContent)
	}
	if entry.Tokens != want.Tokens {
		t.Fatalf("fallback tokens = %d, want %d", entry.Tokens, want.Tokens)
	}
	if len(entry.Gaps) != len(want.Gaps) {
		t.Fatalf("fallback gaps = %+v, want %+v", entry.Gaps, want.Gaps)
	}
	for i, gap := range entry.Gaps {
		if gap != want.Gaps[i] {
			t.Fatalf("fallback gap %d = %+v, want %+v", i, gap, want.Gaps[i])
		}
	}
	if entry.Snapshot == nil || want.Snapshot == nil || len(entry.Snapshot.Lines) != len(want.Snapshot.Lines) {
		t.Fatalf("fallback snapshot = %+v, want %+v", entry.Snapshot, want.Snapshot)
	}
	for i, line := range entry.Snapshot.Lines {
		if line != want.Snapshot.Lines[i] {
			t.Fatalf("fallback snapshot line %d = %+v, want %+v", i, line, want.Snapshot.Lines[i])
		}
	}
	if len(entry.Sections) != 1 || entry.Sections[0].Name != "preamble" {
		t.Fatalf("fallback sections = %+v, want the single preamble", entry.Sections)
	}
}

// TestFilledStoreWithSectionsRendersEveryTierWithinBudgets is plan 584/590's
// filled-store fixture with plan 601's sectioned summary on both scopes: every
// tier renders, the core sections and the index are not starved, and the whole
// stays inside the sum of the section budgets plus a line of slack.
func TestFilledStoreWithSectionsRendersEveryTierWithinBudgets(t *testing.T) {
	roots, projectKey := newInstructionRoots(t)
	projectRoot := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	globalRoot := roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	buildSummary := func(prefix string, headings []string) string {
		var lines []string
		lines = append(lines, "v1 summary", "")
		for _, heading := range headings {
			lines = append(lines, heading)
			for i := 0; i < 30; i++ {
				lines = append(lines, summaryFixtureLine(prefix, i, 110))
			}
		}
		return strings.Join(lines, "\n")
	}
	writeSummary(t, projectRoot, buildSummary("- project", []string{
		"## User Profile", "## User preferences", "## General Tips", "## What's in Memory",
	}))
	if err := os.WriteFile(SummaryPath(globalRoot), []byte(buildSummary("- global", []string{
		"## User Profile", "## User preferences", "## General Tips",
	})), 0o600); err != nil {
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
		"## User Profile",
		"## User preferences",
		"## General Tips",
		"## What's in Memory",
		"### Project memory",
		"### Global preferences (apply across every project)",
		"Capturing memory",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("filled instruction missing %q:\n%s", want, instruction)
		}
	}
	if !strings.Contains(instruction, tokenMarkerContents()) {
		t.Fatalf("a filled store should hit the budget cut:\n%s", instruction)
	}

	// A core section's middle cut may cross its allowance by the one line that
	// does not fit, so the sum of the section budgets carries that slack.
	const lineOvershoot = 64
	summaryBudgets := map[string]int{
		string(ScopeProject): SummaryProfileTokenBudget + SummaryCoreTokenBudget + SummaryIndexTokenBudget,
		string(ScopeGlobal):  SummaryProfileTokenBudget + SummaryGlobalCoreTokenBudget,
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
}

// TestManifestSectionsFieldStaysOutOfTheAPI pins the boundary: section
// accounting rides on the manifest entry only. The collector maps a manifest
// entry onto RecalledEntry field by field, so a manifest carrying sections
// still yields a MemoryRecall whose JSON has no "sections" key anywhere.
func TestManifestSectionsFieldStaysOutOfTheAPI(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope:  string(ScopeProject),
		Path:   "memory_summary.md",
		Kind:   RecallKindSummary,
		Source: RecallSourceInjected,
		Tokens: 9,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{
			{Number: 1, Text: "## User Profile"},
			{Number: 2, Text: "- tone: concise"},
		}},
		Sections: []ManifestSection{{Name: "User Profile", Tokens: 9, Lines: 2}},
	}}}
	freezeManifest(t, collector.store, "s-main", "rct0|"+projectKey, "instruction bytes", manifest)

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one summary entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	encoded, err := json.Marshal(recall)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "sections") {
		t.Fatalf("manifest section accounting leaked into the API: %s", encoded)
	}
}

// middleLinesOutcome calls middleLines and reports a panic as a test failure
// instead of letting it abort the binary: the defect these tests pin is a
// panic, so every case gets to report itself rather than the first one killing
// the run.
func middleLinesOutcome(t *testing.T, name string, lines []string, budget int) (headCount, tailStart int, marker string, ok bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: middleLines(%d lines, budget %d) panicked: %v", name, len(lines), budget, r)
		}
	}()
	headCount, tailStart, marker = middleLines(lines, budget)
	return headCount, tailStart, marker, true
}

// TestMiddleLinesNeverCutsOutsideItsLines pins middleLines' boundary: whatever
// the input — no lines, every line fitting, exactly at the budget, and above
// all a single line that alone exceeds the budget — the returned head and tail
// index into the slice it was given. A line too long to cut leaves nothing
// hidden between the two runs, so the whole file stays visible with no marker,
// the same answer an overlapping cut already gets.
func TestMiddleLinesNeverCutsOutsideItsLines(t *testing.T) {
	long := strings.Repeat("x", 400)
	many := make([]string, 200)
	for i := range many {
		many[i] = strings.Repeat("q", 40)
	}
	cases := []struct {
		name       string
		lines      []string
		budget     int
		wantHead   int
		wantTail   int
		wantMarker bool
	}{
		{"single line over budget", []string{long}, 5, 1, 1, false},
		{"last line over budget", []string{"a", long}, 5, 2, 2, false},
		{"first line over budget with a tail", []string{long, "tail"}, 5, 2, 2, false},
		{"wide line over budget", []string{"第一行", "second\r", strings.Repeat("宽", 100)}, 5, 3, 3, false},
		{"over budget then blank lines", []string{strings.Repeat("z", 100), "", ""}, 5, 3, 3, false},
		{"no lines", nil, 5, 0, 0, false},
		{"empty lines", []string{"", ""}, 5, 2, 2, false},
		{"fits", []string{"one", "two"}, 5, 2, 2, false},
		{"exactly at the budget", []string{strings.Repeat("y", 40)}, 10, 1, 1, false},
		{"zero budget", []string{"a", "b"}, 0, 0, 2, true},
		{"long file still cut", many, 20, 1, 199, true},
	}
	for _, tc := range cases {
		headCount, tailStart, marker, ok := middleLinesOutcome(t, tc.name, tc.lines, tc.budget)
		if !ok {
			continue
		}
		if headCount < 0 || tailStart < 0 || headCount > len(tc.lines) || tailStart > len(tc.lines) {
			t.Errorf("%s: headCount=%d tailStart=%d, want both inside [0,%d]", tc.name, headCount, tailStart, len(tc.lines))
			continue
		}
		if headCount != tc.wantHead || tailStart != tc.wantTail || (marker != "") != tc.wantMarker {
			t.Errorf("%s: middleLines = head=%d tail=%d marker=%q, want head=%d tail=%d marker=%v",
				tc.name, headCount, tailStart, marker, tc.wantHead, tc.wantTail, tc.wantMarker)
		}
	}
}

// TestSummaryRenderSurvivesALineOverBudget pins the same boundary where the
// turn's prompt actually reaches it: a headingless summary falls back to the
// whole-file middle cut, and a core section is cut with the allowance the
// section budget hands it. A single line longer than either budget used to
// panic while the memory instruction was being assembled, aborting the turn
// instead of rendering the line.
func TestSummaryRenderSurvivesALineOverBudget(t *testing.T) {
	readSummary := func(name string, root Root) (string, *ManifestEntry, bool) {
		t.Helper()
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: reading the summary panicked: %v", name, r)
			}
		}()
		content, entry, err := readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())
		if err != nil {
			t.Errorf("%s: readSummaryWithManifest: %v", name, err)
			return "", nil, false
		}
		return content, entry, true
	}
	long := strings.Repeat("x", ReadPathProjectTokenBudget*approxBytesPerToken+1000)
	roots, projectKey := newInstructionRoots(t)
	root := roots.Scope(Scope{Kind: ScopeProject, Key: projectKey})
	writeSummary(t, root, long)
	content, entry, ok := readSummary("headingless single line", root)
	if ok {
		if entry == nil {
			t.Errorf("headingless single line: no manifest entry, want one for the line that was shown")
		}
		numbers, texts, markers := injectedSummaryLines(t, content)
		if len(numbers) != 1 || numbers[0] != 1 || texts[0] != long {
			t.Errorf("headingless single line: rendered lines = %v, want the whole line under number 1", numbers)
		}
		if markers != 0 {
			t.Errorf("headingless single line: %d cut markers, want none over a file with nothing to hide: %s", markers, content)
		}
	}

	sectionRoots, sectionKey := newInstructionRoots(t)
	sectionRoot := sectionRoots.Scope(Scope{Kind: ScopeProject, Key: sectionKey})
	lines := []string{"v1 summary", "", "## User Profile", "- profile line", "", "## General Tips", strings.Repeat("g", 20000)}
	writeSummary(t, sectionRoot, strings.Join(lines, "\n"))
	content, entry, ok = readSummary("section with one long line", sectionRoot)
	if ok {
		if entry == nil {
			t.Errorf("section with one long line: no manifest entry")
		}
		numbers, texts, _ := injectedSummaryLines(t, content)
		found := false
		for i, number := range numbers {
			if number == 7 && texts[i] == lines[6] {
				found = true
			}
		}
		if !found {
			t.Errorf("section with one long line: line 7 was not rendered whole, rendered lines = %v", numbers)
		}
	}
}

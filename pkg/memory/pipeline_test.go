package memory

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

type structuredTestLLM struct {
	result   *llm.Result
	spec     llm.StructuredOutputSpec
	messages []llm.Message
}

func (s *structuredTestLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return nil, nil
}

func (s *structuredTestLLM) ExecuteStructured(_ context.Context, messages []llm.Message, spec llm.StructuredOutputSpec) (*llm.Result, error) {
	s.messages = messages
	s.spec = spec
	return s.result, nil
}

type unstructuredTestLLM struct{}

func (unstructuredTestLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return nil, nil
}

// staticTranscriptSource serves a fixed transcript, honouring the row cursor an
// extraction resumes from: message i carries row id i+1, so a test can tell an
// incremental read (only the rows after the cursor) from a full one (all of
// them) by what the model was handed.
type staticTranscriptSource struct{ messages []llm.Message }

func (s staticTranscriptSource) ListMemoryTranscriptMessagesAfter(_ context.Context, _ string, afterRowID int64) ([]llm.Message, int64, error) {
	lastRowID := int64(len(s.messages))
	if afterRowID >= lastRowID {
		return nil, afterRowID, nil
	}
	out := make([]llm.Message, 0, lastRowID-afterRowID)
	for index, message := range s.messages {
		if int64(index+1) <= afterRowID {
			continue
		}
		out = append(out, message)
	}
	return out, lastRowID, nil
}

// testRoots resolves a fresh agent Roots for a pipeline test, so runStage1's
// per-thread scope resolution (memories.ProjectKey of claim.Thread.Cwd) always
// has somewhere real, under t.TempDir(), to write.
func testRoots(t *testing.T) Roots {
	t.Helper()
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return roots
}

// The reasoning a stored answer carries back to its model — encrypted items
// included — is not part of the conversation the memory agent reads.
func TestSerializeTranscriptForMemoriesLeavesOutReasoningCarry(t *testing.T) {
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("the answer")})
	answer.Name = llm.Prefix + "private chain of thought"
	answer.ReasoningModel = "glm-5.3-flash"
	out, err := serializeTranscriptForMemories([]llm.Message{llm.UserMessage(llm.Text("question")), answer})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "private chain of thought") || strings.Contains(out, llm.Prefix) || strings.Contains(out, "glm-5.3-flash") {
		t.Fatalf("reasoning carry reached the memory transcript: %s", out)
	}
	if !strings.Contains(out, "the answer") {
		t.Fatalf("the answer itself is missing: %s", out)
	}
}

// The meta message a compaction appends to keep activated skill instructions
// is not something the user said, and its body is not conversation: the memory
// extraction must not read it as either.
func TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills(t *testing.T) {
	block := "<skill>\n<name>review</name>\n<path>/s/review/SKILL.md</path>\nReview carefully.\n</skill>"
	preserved := llm.UserMessage(llm.Text(llm.PreservedSkillLead + "\n" + block))
	preserved.IsMeta = true
	out, err := serializeTranscriptForMemories([]llm.Message{preserved, llm.UserMessage(llm.Text("remember this"))})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Review carefully.") || strings.Contains(out, llm.PreservedSkillLead) {
		t.Fatalf("preserved skill instructions reached the memory transcript: %q", out)
	}
	if !strings.Contains(out, "remember this") {
		t.Fatalf("the real user turn was lost: %q", out)
	}
}

// A skill a steer carries is the runner's own meta message for a skill the
// person selected by name — persisted, unlike the one a turn opens with, so
// the memory extraction does read its row. Its instructions are not something
// the person said either: the transcript leaves the message out by the lead
// the runner builds it from, as it does the compactor's preserved message.
func TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation(t *testing.T) {
	block := "<skill>\n<name>review</name>\n<path>/s/review/SKILL.md</path>\nReview carefully.\n</skill>"
	activation := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request. Its full instructions are included below; follow them for this turn.\n\n" + block))
	activation.IsMeta = true
	out, err := serializeTranscriptForMemories([]llm.Message{activation, llm.UserMessage(llm.Text("remember this"))})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Review carefully.") || strings.Contains(out, "The user selected the") {
		t.Fatalf("a steer's skill activation reached the memory transcript as something the user said: %q", out)
	}
	if !strings.Contains(out, "remember this") {
		t.Fatalf("the real user turn was lost: %q", out)
	}
}

func TestParseStage1IsStrict(t *testing.T) {
	valid := `{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":null}`
	if _, err := parseStage1(valid); err != nil {
		t.Fatalf("valid output rejected: %v", err)
	}
	for _, input := range []string{
		"```json\n" + valid + "\n```",
		"result: " + valid,
		valid + " trailing",
		`{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":null,"extra":true}`,
		`{"raw_memory":"raw","rollout_summary":"summary"}`,
	} {
		if _, err := parseStage1(input); err == nil {
			t.Fatalf("invalid output accepted: %q", input)
		}
	}
}

func TestRunStage1RequiresStructuredOutput(t *testing.T) {
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	outcome, token, err := store.TryClaimStage1Job(context.Background(), "thread", now-100, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	pipeline := &Pipeline{Store: store, Roots: testRoots(t), Transcripts: staticTranscriptSource{messages: []llm.Message{llm.UserMessage(llm.Text("remember"))}}, ExtractLLM: unstructuredTestLLM{}}
	err = pipeline.runStage1(context.Background(), Stage1JobClaim{Thread: SessionCandidate{ThreadID: "thread", ProjectKey: testProjectKey, UpdatedAt: now - 100, Cwd: testCwd}, OwnershipToken: token})
	if err == nil {
		t.Fatal("unstructured provider accepted")
	}
}

func TestRunStage1FiltersTranscriptAndPersistsStructuredOutput(t *testing.T) {
	now := time.Now().Unix()
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text(`{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":"work"}`)})
	model := &structuredTestLLM{result: &llm.Result{Message: &message}}
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	outcome, token, err := store.TryClaimStage1Job(context.Background(), "thread", now-100, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	roots := testRoots(t)
	pipeline := &Pipeline{
		Store: store,
		Roots: roots,
		Transcripts: staticTranscriptSource{messages: []llm.Message{
			llm.SystemMessage("system secret"),
			{Role: llm.RoleDeveloper, Parts: []llm.ContentPart{llm.Text("developer secret")}},
			{Role: llm.RoleUser, IsMeta: true, Parts: []llm.ContentPart{llm.Text("<forebrain_environment_context>\nproject=/work\n</forebrain_environment_context>")}},
			{Role: llm.RoleUser, IsMeta: true, Parts: []llm.ContentPart{llm.Text("<system-reminder>\ninternal instruction\n</system-reminder>")}},
			llm.UserMessage(llm.Text("remember this sk-12345678901234567890")),
		}},
		ExtractLLM: model,
	}
	claim := Stage1JobClaim{Thread: SessionCandidate{ThreadID: "thread", ProjectKey: testProjectKey, UpdatedAt: now - 100, Cwd: testCwd}, OwnershipToken: token}
	if err := pipeline.runStage1(context.Background(), claim); err != nil {
		t.Fatal(err)
	}
	if !model.spec.Strict || model.spec.Schema["additionalProperties"] != false {
		t.Fatalf("schema = %#v", model.spec)
	}
	requestText := model.messages[1].TextContent()
	if strings.Contains(requestText, "developer secret") || strings.Contains(requestText, "sk-test-") {
		t.Fatalf("unfiltered transcript = %q", requestText)
	}
	if !strings.Contains(requestText, "system secret") || !strings.Contains(requestText, "project=/work") || !strings.Contains(requestText, "internal instruction") {
		t.Fatalf("required transcript context missing: %q", requestText)
	}
	rows, err := store.SelectStage1ForPhase2(context.Background(), testProjectKey, 10, 30)
	if err != nil || len(rows) != 1 || rows[0].RawMemory != "raw" || rows[0].RolloutSlug.String != "work" {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
	root := roots.Scope(Scope{Kind: ScopeProject, Key: testProjectKey})
	evidencePath := root.rolloutEvidencePath("thread", now-100)
	evidence, err := os.ReadFile(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(evidence), `"type":"session_meta"`) ||
		!strings.Contains(string(evidence), `"type":"message"`) ||
		!strings.Contains(string(evidence), "developer secret") {
		t.Fatalf("evidence = %q", evidence)
	}
	info, err := os.Stat(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	// Windows does not enforce the unix permission bits (the file arrives as
	// 0666 whatever the write asked for).
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("evidence mode=%v", info.Mode().Perm())
	}
}

func TestRunStage1StaleOwnershipCannotChangeEvidenceOrOutput(t *testing.T) {
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	outcome, _, err := store.TryClaimStage1Job(context.Background(), "thread", now-100, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	root := testRoots(t).Scope(Scope{Kind: ScopeProject, Key: testProjectKey})
	canonical := root.rolloutEvidencePath("thread", now-100)
	older := root.rolloutEvidencePath("older", now-200)
	for path, body := range map[string]string{canonical: "accepted evidence\n", older: "older evidence\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpsertStage1Output(context.Background(), Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: "accepted", RolloutSummary: "accepted summary"}); err != nil {
		t.Fatal(err)
	}
	staged, stagedCanonical, err := stageRolloutEvidence(root, SessionCandidate{ThreadID: "thread", UpdatedAt: now - 100}, "stale-token", []llm.Message{llm.UserMessage(llm.Text("stale"))})
	if err != nil {
		t.Fatal(err)
	}
	owned, err := store.CompleteStage1WithEvidence(context.Background(), "thread", testProjectKey, "stale-token", now-100, "stale", "stale summary", nil, 0, staged, stagedCanonical)
	if err != nil || owned {
		t.Fatalf("stale completion owned=%v err=%v", owned, err)
	}
	for path, want := range map[string]string{canonical: "accepted evidence\n", older: "older evidence\n"} {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != want {
			t.Fatalf("evidence %s body=%q err=%v", path, body, err)
		}
	}
	if _, err := os.Lstat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged evidence was not removed: %v", err)
	}
	rows, err := store.SelectStage1ForPhase2(context.Background(), testProjectKey, 10, 30)
	if err != nil || len(rows) != 1 || rows[0].RawMemory != "accepted" || rows[0].RolloutSummary != "accepted summary" {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
}

func TestRunStage1EmptyFieldMeansNoOutput(t *testing.T) {
	now := time.Now().Unix()
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text(`{"raw_memory":"","rollout_summary":"summary","rollout_slug":null}`)})
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(context.Background(), Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 200, RawMemory: "old"}); err != nil {
		t.Fatal(err)
	}
	outcome, token, err := store.TryClaimStage1Job(context.Background(), "thread", now-100, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	pipeline := &Pipeline{Store: store, Roots: testRoots(t), Transcripts: staticTranscriptSource{}, ExtractLLM: &structuredTestLLM{result: &llm.Result{Message: &message}}}
	if err := pipeline.runStage1(context.Background(), Stage1JobClaim{Thread: SessionCandidate{ThreadID: "thread", ProjectKey: testProjectKey, UpdatedAt: now - 100, Cwd: testCwd}, OwnershipToken: token}); err != nil {
		t.Fatal(err)
	}
	status, err := store.Status(context.Background())
	if err != nil || status.Stage1Count != 0 {
		t.Fatalf("status=%#v err=%v", status, err)
	}
}

// gateLLM records the order stage-1 extractions start and finish, and can
// hold the first call until the test releases it.
type gateLLM struct {
	threads []string
	mu      sync.Mutex
	events  []string
	hold    chan struct{}
}

func (g *gateLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return nil, nil
}

func (g *gateLLM) ExecuteStructured(_ context.Context, messages []llm.Message, _ llm.StructuredOutputSpec) (*llm.Result, error) {
	var text strings.Builder
	for _, m := range messages {
		text.WriteString(m.TextContent())
		text.WriteString("\n")
	}
	thread := "unknown"
	for _, candidate := range g.threads {
		if strings.Contains(text.String(), candidate) {
			thread = candidate
			break
		}
	}
	g.mu.Lock()
	g.events = append(g.events, "start "+thread)
	g.mu.Unlock()
	if g.hold != nil {
		<-g.hold
	}
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text(`{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":null}`)})
	result := &llm.Result{Message: &message}
	g.mu.Lock()
	g.events = append(g.events, "finish "+thread)
	g.mu.Unlock()
	return result, nil
}

func (g *gateLLM) snapshot() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.events...)
}

func after(events []string, a, b string) bool {
	posA, posB := -1, -1
	for i, e := range events {
		if e == a {
			posA = i
		}
		if e == b {
			posB = i
		}
	}
	return posA >= 0 && posB >= 0 && posA < posB
}

// identifyingTranscriptSource returns one message naming the thread it was
// asked for, so a recording LLM can tell concurrent extractions apart.
type identifyingTranscriptSource struct{}

func (identifyingTranscriptSource) ListMemoryTranscriptMessagesAfter(_ context.Context, threadID string, afterRowID int64) ([]llm.Message, int64, error) {
	if afterRowID > 0 {
		return nil, afterRowID, nil
	}
	return []llm.Message{llm.UserMessage(llm.Text("transcript of " + threadID))}, 1, nil
}

// The first stage-1 claim must run to completion before any other claim
// starts: its request is what warms the shared extraction system prefix in
// the provider's cache, and launching the fan-out concurrently would have
// every worker pay its own cold miss on those same bytes. The remaining
// claims still run concurrently.
func TestRunStage1JobsWarmsPrefixBeforeFanOut(t *testing.T) {
	now := time.Now().Unix()
	store := newTestStore(t)
	model := &gateLLM{threads: []string{"thread-alpha", "thread-beta", "thread-gamma"}, hold: make(chan struct{})}
	threads := []string{"thread-alpha", "thread-beta", "thread-gamma"}
	var claims []Stage1JobClaim
	for _, id := range threads {
		insertMemoryThread(t, store, id, ThreadMemoryEnabled, SessionSourceTUI, now-100)
		outcome, token, err := store.TryClaimStage1Job(context.Background(), id, now-100, 3600, 8)
		if err != nil || outcome != Stage1Claimed {
			t.Fatalf("claim %s: %q err=%v", id, outcome, err)
		}
		claims = append(claims, Stage1JobClaim{Thread: SessionCandidate{ThreadID: id, ProjectKey: testProjectKey, UpdatedAt: now - 100, Cwd: testCwd}, OwnershipToken: token})
	}

	pipeline := &Pipeline{
		Store:       store,
		Roots:       testRoots(t),
		Transcripts: identifyingTranscriptSource{},
		ExtractLLM:  model,
	}

	done := make(chan struct{})
	go func() {
		pipeline.runStage1Jobs(context.Background(), claims)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for len(model.snapshot()) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	events := model.snapshot()
	if len(events) != 1 || !strings.HasPrefix(events[0], "start ") {
		t.Fatalf("first claim did not start alone: %v", events)
	}
	// Give a wrongly-concurrent pipeline every chance to betray itself before
	// releasing the gate.
	time.Sleep(100 * time.Millisecond)
	if got := model.snapshot(); len(got) != 1 {
		t.Fatalf("fan-out started before the warm-up claim finished: %v", got)
	}

	close(model.hold)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runStage1Jobs did not finish")
	}
	final := model.snapshot()
	if len(final) != 2*len(threads) {
		t.Fatalf("expected %d events, got %v", 2*len(threads), final)
	}
	for _, other := range threads[1:] {
		if !after(final, "finish "+threads[0], "start "+other) {
			t.Fatalf("%s started before the warm-up claim finished: %v", other, final)
		}
	}
}

// A phase-2 pass is a fresh conversation every time, so the only prefix it can
// be served from cache is one an earlier pass — in any project — already wrote
// there. That works exactly while the instruction is byte-identical, which it
// stops being the moment a project path or an extensions block is rendered into
// it: the first divergence lands a few hundred bytes in and costs the entire
// ~55 KB prompt, on every pass of every project.
func TestConsolidationInstructionIsIdenticalAcrossProjects(t *testing.T) {
	projectA := t.TempDir()
	projectB := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectB, extensionsDir), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, scope := range []Scope{{Kind: ScopeProject, Key: "a"}, {Kind: ScopeGlobal}} {
		first := buildConsolidationPrompt(projectA, scope, nil)
		second := buildConsolidationPrompt(projectB, scope, nil)
		if first.Instruction != second.Instruction {
			t.Fatalf("scope %s: instruction differs between projects", scope.Kind)
		}
		if strings.Contains(first.Instruction, projectA) || strings.Contains(second.Instruction, projectB) {
			t.Fatalf("scope %s: a project path was rendered into the instruction", scope.Kind)
		}
		if !strings.Contains(first.Context, projectA) {
			t.Fatalf("scope %s: the memory root never reached the run context: %q", scope.Kind, first.Context)
		}
		if !strings.Contains(second.Context, filepath.Join(projectB, extensionsDir)) {
			t.Fatalf("scope %s: memory extensions never reached the run context: %q", scope.Kind, second.Context)
		}
	}
}

// ---- migrated from pipeline_workspace_test.go (tests for this file's production code) ----

// pipeline_workspace_test.go pins what ConsolidateWorkspace is: the
// workspace-consolidation entry a migration injects. It prepares the scopes
// and honors the rate-limit guard, consolidates the workspace's own input,
// and neither prunes stage-1 outputs nor claims native rollouts for
// extraction — those are the background pipeline's data, not the
// migration's.

type recordingConsolidator struct {
	mu    sync.Mutex
	roots []Root
	// probe is a memory-root-relative path read out of every workspace the
	// pass is handed, so a test can see which scope's memory it actually read.
	probe string
	seen  []string
}

func (r *recordingConsolidator) RunMemoryConsolidation(_ context.Context, root Root, _ ConsolidationPrompt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roots = append(r.roots, root)
	if r.probe != "" {
		body, _ := os.ReadFile(filepath.Join(root.MemoryRoot, r.probe))
		r.seen = append(r.seen, string(body))
	}
	return nil
}

func (r *recordingConsolidator) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.roots)
}

// TestConsolidateWorkspaceIntegratesOnlyTheWorkspace runs the workspace pass
// over a store that holds everything the full pipeline would touch: a
// claimable native rollout and a stale stage-1 output. The pass consolidates
// the ad-hoc note the migration just wrote (the recording consolidator sees
// the global scope) and leaves both stage-1 concerns untouched.
func TestConsolidateWorkspaceIntegratesOnlyTheWorkspace(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()

	// A native rollout the full Run would claim for stage-1 extraction:
	// memory enabled, TUI-sourced, idle long enough. The extraction LLM is
	// wired and working, so a pass that claimed it would leave a stage-1
	// output row behind.
	insertMemoryThread(t, store, "thread-claimable", ThreadMemoryEnabled, SessionSourceTUI, now-72*3600)
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text(`{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":"work"}`)})
	extract := &structuredTestLLM{result: &llm.Result{Message: &message}}

	// A stage-1 output old and unused enough that the full Run's prune would
	// delete it (last touched months past the 30-day window).
	insertMemoryThread(t, store, "thread-stale", ThreadMemoryEnabled, SessionSourceTUI, now-400*24*3600)
	if err := store.UpsertStage1Output(ctx, Stage1Output{
		ThreadID: "thread-stale", ProjectKey: testProjectKey,
		SourceUpdatedAt: now - 400*24*3600, RawMemory: "stale", RolloutSummary: "stale",
		GeneratedAt: now - 400*24*3600,
	}); err != nil {
		t.Fatal(err)
	}

	roots := testRoots(t)
	consolidator := &recordingConsolidator{probe: filepath.Join("extensions", "ad_hoc", "notes", "2026-09-01T00-00-00-migrated.md")}
	pipeline := &Pipeline{
		Store: store, Roots: roots, ExtractLLM: extract, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: "",
	}

	// The migration's own write: an ad-hoc note in the global workspace.
	globalRoot := roots.Scope(GlobalScope())
	notesDir := filepath.Join(globalRoot.MemoryRoot, "extensions", "ad_hoc", "notes")
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "2026-09-01T00-00-00-migrated.md"), []byte("a note the migration wrote\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := pipeline.ConsolidateWorkspace(ctx); err != nil {
		t.Fatal(err)
	}
	if consolidator.calls() != 1 {
		t.Fatalf("consolidator calls = %d, want exactly the global scope's pass", consolidator.calls())
	}
	if consolidator.roots[0].MemoryRoot == globalRoot.MemoryRoot {
		t.Fatalf("the pass consolidated the live global root %q in place, want an isolated workspace", consolidator.roots[0].MemoryRoot)
	}
	if len(consolidator.seen) != 1 || !strings.Contains(consolidator.seen[0], "a note the migration wrote") {
		t.Fatalf("the consolidated workspace held %q, want the global scope's migrated note", consolidator.seen)
	}

	// The claimable rollout was never extracted.
	var claimableRows int
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread-claimable'`).Scan(&claimableRows); err != nil {
		t.Fatal(err)
	}
	if claimableRows != 0 {
		t.Fatalf("workspace pass claimed a native rollout: %d stage-1 rows", claimableRows)
	}
	// The stale output was not pruned.
	var staleRows int
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread-stale'`).Scan(&staleRows); err != nil {
		t.Fatal(err)
	}
	if staleRows != 1 {
		t.Fatalf("workspace pass pruned stage-1 outputs: %d rows", staleRows)
	}
	// Scope preparation ran even for a pass that skips claims.
	if info, err := os.Stat(filepath.Join(globalRoot.MemoryRoot, "extensions", "ad_hoc", "instructions.md")); err != nil || info.IsDir() {
		t.Fatalf("global scope was not prepared: %v", err)
	}
}

// recordingTranscriptSource serves a transcript that grows between passes, with
// message i carrying row id i+1, and records the cursor each read started from.
type recordingTranscriptSource struct {
	messages []llm.Message
	cursors  []int64
}

func (r *recordingTranscriptSource) ListMemoryTranscriptMessagesAfter(_ context.Context, _ string, afterRowID int64) ([]llm.Message, int64, error) {
	r.cursors = append(r.cursors, afterRowID)
	return staticTranscriptSource{messages: r.messages}.ListMemoryTranscriptMessagesAfter(context.Background(), "", afterRowID)
}

// countingStructuredLLM answers with one fixed result and counts its calls.
type countingStructuredLLM struct {
	message llm.Message
	calls   int
	inputs  []string
}

func (c *countingStructuredLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return nil, nil
}

func (c *countingStructuredLLM) ExecuteStructured(_ context.Context, messages []llm.Message, _ llm.StructuredOutputSpec) (*llm.Result, error) {
	c.calls++
	if len(messages) > 1 {
		c.inputs = append(c.inputs, messages[1].TextContent())
	}
	result := &llm.Result{Message: &c.message}
	return result, nil
}

// stage1IncrementalSetup holds what the incremental tests share: a store with
// one claimable thread, the growing transcript, the counting model and the
// pipeline wired to both.
type stage1IncrementalSetup struct {
	store     *Store
	thread    *recordingTranscriptSource
	model     *countingStructuredLLM
	pipeline  *Pipeline
	claimedAt int64
	token     string
}

func newStage1IncrementalSetup(t *testing.T, reply string, initial ...llm.Message) *stage1IncrementalSetup {
	t.Helper()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-200)
	thread := &recordingTranscriptSource{messages: initial}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(reply)})}
	setup := &stage1IncrementalSetup{
		store:     store,
		thread:    thread,
		model:     model,
		pipeline:  &Pipeline{Store: store, Roots: testRoots(t), Transcripts: thread, ExtractLLM: model},
		claimedAt: now - 200,
	}
	setup.claim(t)
	return setup
}

// claim takes the thread's next stage-1 claim at its next updated_at, which is
// how a later pass over the same thread starts.
func (s *stage1IncrementalSetup) claim(t *testing.T) {
	t.Helper()
	outcome, token, err := s.store.TryClaimStage1Job(context.Background(), "thread", s.claimedAt, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	s.token = token
}

// run executes the claimed stage-1 pass and then moves the thread's updated_at
// forward, which is what lets the next pass claim it again.
func (s *stage1IncrementalSetup) run(t *testing.T) {
	t.Helper()
	if err := s.pipeline.runStage1(context.Background(), Stage1JobClaim{
		Thread:         SessionCandidate{ThreadID: "thread", ProjectKey: testProjectKey, UpdatedAt: s.claimedAt, Cwd: testCwd},
		OwnershipToken: s.token,
	}); err != nil {
		t.Fatal(err)
	}
}

func (s *stage1IncrementalSetup) stage1Row(t *testing.T) Stage1Output {
	t.Helper()
	row, found, err := s.store.Stage1OutputForThread(context.Background(), "thread")
	if err != nil || !found {
		t.Fatalf("stage-one row found=%v err=%v", found, err)
	}
	return row
}

// TestRunStage1ContinuedExtractionReadsOnlyNewMessages is the core of plan 205
// §3.4: after a full extraction, a later pass over the same thread asks the
// model for the new turns only, hands it the previous result to merge into, and
// stores the merged result in place with the advanced cursor.
func TestRunStage1ContinuedExtractionReadsOnlyNewMessages(t *testing.T) {
	setup := newStage1IncrementalSetup(t, `{"raw_memory":"merged raw","rollout_summary":"merged summary","rollout_slug":"work"}`,
		llm.UserMessage(llm.Text("the first instruction")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("the first answer")}),
	)
	setup.run(t)
	first := setup.stage1Row(t)
	if !first.LastMessageRowID.Valid || first.LastMessageRowID.Int64 != 2 {
		t.Fatalf("cursor after the full extraction = %#v, want 2", first.LastMessageRowID)
	}

	setup.thread.messages = append(setup.thread.messages,
		llm.UserMessage(llm.Text("the second instruction")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("the second answer")}),
		llm.UserMessage(llm.Text("the third instruction")),
	)
	setup.claimedAt++
	setup.claim(t)
	setup.run(t)

	if setup.model.calls != 2 {
		t.Fatalf("model calls = %d, want the full extraction and the continued one", setup.model.calls)
	}
	if got := setup.thread.cursors; len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("read cursors = %v, want a full read then a read after row 2", got)
	}
	second := setup.model.inputs[1]
	for _, old := range []string{"the first instruction", "the first answer"} {
		if strings.Contains(second, old) {
			t.Fatalf("the continued request re-read %q:\n%s", old, second)
		}
	}
	for _, fresh := range []string{"the second instruction", "the second answer", "the third instruction"} {
		if !strings.Contains(second, fresh) {
			t.Fatalf("the continued request is missing %q:\n%s", fresh, second)
		}
	}
	if !strings.Contains(second, "merged raw") || !strings.Contains(second, "merged summary") {
		t.Fatalf("the continued request did not carry the previous result's content:\n%s", second)
	}
	if !strings.Contains(second, "previous extraction") {
		t.Fatalf("the continued request has no previous-extraction block:\n%s", second)
	}

	row := setup.stage1Row(t)
	if row.RawMemory != "merged raw" || row.RolloutSummary != "merged summary" {
		t.Fatalf("row after the continued extraction = %#v, want the merged result in the original row", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 5 {
		t.Fatalf("cursor after the continued extraction = %#v, want 5", row.LastMessageRowID)
	}
}

// TestRunStage1RowWithoutCursorReadsEverything pins the transition: a row
// written before the cursor existed costs one more full read and then becomes
// incremental, instead of being skipped as up to date.
func TestRunStage1RowWithoutCursorReadsEverything(t *testing.T) {
	setup := newStage1IncrementalSetup(t, `{"raw_memory":"fresh raw","rollout_summary":"fresh summary","rollout_slug":null}`,
		llm.UserMessage(llm.Text("an early instruction")),
		llm.UserMessage(llm.Text("a later instruction")),
	)
	if err := setup.store.UpsertStage1Output(context.Background(), Stage1Output{
		ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: setup.claimedAt - 100,
		RawMemory: "legacy raw", RolloutSummary: "legacy summary",
	}); err != nil {
		t.Fatal(err)
	}
	setup.run(t)
	if got := setup.thread.cursors; len(got) != 1 || got[0] != 0 {
		t.Fatalf("read cursors = %v, want one full read", got)
	}
	if len(setup.model.inputs) != 1 || strings.Contains(setup.model.inputs[0], "previous extraction") {
		t.Fatalf("a row without a cursor took the continued path:\n%v", setup.model.inputs)
	}
	if !strings.Contains(setup.model.inputs[0], "an early instruction") {
		t.Fatalf("the full read dropped the early messages:\n%s", setup.model.inputs[0])
	}
	row := setup.stage1Row(t)
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("cursor after the full read = %#v, want 2", row.LastMessageRowID)
	}
}

// TestRunStage1WithNoNewMessagesSkipsTheModel pins the boundary: a re-claimed
// thread that gained nothing costs no model call, and the pass still moves its
// timestamp and cursor forward so the same idle thread is not claimed again.
func TestRunStage1WithNoNewMessagesSkipsTheModel(t *testing.T) {
	setup := newStage1IncrementalSetup(t, `{"raw_memory":"raw","rollout_summary":"summary","rollout_slug":null}`,
		llm.UserMessage(llm.Text("only instruction")),
	)
	setup.run(t)
	before := setup.stage1Row(t)

	setup.claimedAt++
	setup.claim(t)
	setup.run(t)

	if setup.model.calls != 1 {
		t.Fatalf("model calls = %d, want the first pass only", setup.model.calls)
	}
	after := setup.stage1Row(t)
	if after.RawMemory != before.RawMemory || after.RolloutSummary != before.RolloutSummary {
		t.Fatalf("the skipped pass rewrote the result: %#v -> %#v", before, after)
	}
	if after.SourceUpdatedAt != setup.claimedAt {
		t.Fatalf("source_updated_at = %d, want the claim's %d", after.SourceUpdatedAt, setup.claimedAt)
	}
	if !after.LastMessageRowID.Valid || after.LastMessageRowID.Int64 != 1 {
		t.Fatalf("cursor after the skipped pass = %#v, want 1", after.LastMessageRowID)
	}
	outcome, _, err := setup.store.TryClaimStage1Job(context.Background(), "thread", setup.claimedAt, 3600, 2)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != Stage1UpToDate {
		t.Fatalf("claim after the skipped pass = %q, want up to date", outcome)
	}
}

// TestStageOneIncrementalInputCarriesAnEmptyPreviousResult pins the last
// boundary of §3.4: when the thread has no earlier result to merge — the no-op
// pass deleted it — the continued request still carries an empty
// previous-extraction block rather than omitting the section.
func TestStageOneIncrementalInputCarriesAnEmptyPreviousResult(t *testing.T) {
	input := renderStageOneIncrementalInput(SessionCandidate{Cwd: testCwd}, "/evidence/rollout.jsonl",
		renderStageOnePreviousExtraction(Stage1Output{}), "the new messages")
	if !strings.Contains(input, "previous extraction") {
		t.Fatalf("the request has no previous-extraction section:\n%s", input)
	}
	if !strings.Contains(input, `{"raw_memory":"","rollout_summary":"","rollout_slug":null}`) {
		t.Fatalf("the previous-extraction block is not the empty result:\n%s", input)
	}
	if !strings.Contains(input, "the new messages") || !strings.Contains(input, testCwd) || !strings.Contains(input, "/evidence/rollout.jsonl") {
		t.Fatalf("the request lost part of its context:\n%s", input)
	}
}

// TestRunStage1EmptyMergeKeepsTheAccumulatedResult pins what an empty answer
// means on a continued extraction: the model is saying the NEW turns carry
// nothing, not that the earlier extraction never happened. The row keeps its
// content and only its cursors move; deleting it would forget the conversation
// over a quiet stretch.
func TestRunStage1EmptyMergeKeepsTheAccumulatedResult(t *testing.T) {
	setup := newStage1IncrementalSetup(t, `{"raw_memory":"","rollout_summary":"","rollout_slug":null}`,
		llm.UserMessage(llm.Text("the first instruction")),
	)
	if err := setup.store.UpsertStage1Output(context.Background(), Stage1Output{
		ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: setup.claimedAt - 100,
		RawMemory: "kept raw", RolloutSummary: "kept summary", LastMessageRowID: sql.NullInt64{Int64: 1, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	setup.thread.messages = append(setup.thread.messages, llm.UserMessage(llm.Text("a later remark")))
	setup.run(t)

	row := setup.stage1Row(t)
	if row.RawMemory != "kept raw" || row.RolloutSummary != "kept summary" {
		t.Fatalf("an empty merge result replaced the accumulated row: %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("cursor after the empty merge = %#v, want 2", row.LastMessageRowID)
	}
}

// markerConsolidator writes a scope's consolidated artifacts the way a real
// pass does: MEMORY.md carries the body of whatever generated input the pass
// was handed (raw_memories.md for a project scope, promotion_candidates.md for
// the global one), so any pass over stale input leaves that input's marker
// text in the scope's stored memory.
type markerConsolidator struct {
	mu    sync.Mutex
	calls int
	roots []Root
}

func (c *markerConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	c.calls++
	c.roots = append(c.roots, root)
	c.mu.Unlock()
	body := "# Memory\n\n"
	for _, name := range []string{"raw_memories.md", promotionCandidatesFileName} {
		data, err := os.ReadFile(filepath.Join(root.MemoryRoot, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		body += string(data)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte(body), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User Profile\n\n- consolidated\n"), 0o644)
}

func (c *markerConsolidator) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// lastRoot reports the memory root the last pass was handed.
func (c *markerConsolidator) lastRoot() Root {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.roots) == 0 {
		return Root{}
	}
	return c.roots[len(c.roots)-1]
}

// ageGlobalConsolidationJob moves the global consolidation job's finish into
// the past, beyond the cooldown a claim enforces, so the next pass is genuinely
// claimable: what has to hold a reset's old candidates back is the reset's
// baseline, not the cooldown.
func ageGlobalConsolidationJob(t *testing.T, store *Store) {
	t.Helper()
	agentID := store.AgentID()
	if _, err := store.DB.ExecContext(context.Background(),
		`UPDATE fb_memory_jobs SET finished_at=? WHERE kind=? AND job_key=? AND agent_id=?`,
		time.Now().Unix()-phase2CooldownSeconds-60, JobKindConsolidate, consolidateJobKey(agentID, GlobalScope()), agentID); err != nil {
		t.Fatal(err)
	}
}

// TestProjectResetDoesNotResurrectExtractedMemory is the F11 regression: a
// project reset must forget the project's memory for good. The conversations
// it had already extracted are not handed back to the next startup as fresh
// candidates whose whole history is read again — which wrote the deleted
// memory straight back through the same run's consolidation pass.
func TestProjectResetDoesNotResurrectExtractedMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: this user always wants tabs OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user always wants tabs OLD-PREFERENCE-MARKER","rollout_summary":"summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)
	memoryPath := filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("setup: the first pass did not store the extracted memory: %v %q", err, data)
	}
	if model.calls != 1 || consolidator.callCount() != 1 {
		t.Fatalf("setup: extraction calls=%d consolidation calls=%d, want one of each", model.calls, consolidator.callCount())
	}

	// The reset pair every surface runs: the store rows first, then the
	// scope's memory folder.
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the reset left the memory file behind: %v", err)
	}

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the reset project's memory file was written again after the next startup:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset project's conversation was claimed for extraction again: model calls = %d, want the first pass only", model.calls)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the reset project was consolidated again: consolidator calls = %d, want the first pass only", consolidator.callCount())
	}
	row, found, err := store.Stage1OutputForThread(ctx, "old-thread")
	if err != nil || !found {
		t.Fatalf("stage-one row found=%v err=%v", found, err)
	}
	if row.RawMemory != "" || row.RolloutSummary != "" {
		t.Fatalf("the reset kept extracted payload: %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("the reset lost the transcript cursor: %#v", row.LastMessageRowID)
	}
}

// TestResetProjectExtractsOnlyMessagesAddedAfterTheReset pins the positive
// half of the same boundary: the reset forgets what was said before it, not
// the conversation itself. A message added after the reset is extracted from
// the cursor the reset kept, so the request carries nothing from the dropped
// history.
func TestResetProjectExtractsOnlyMessagesAddedAfterTheReset(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"OLD-PREFERENCE-MARKER","rollout_summary":"old summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	// The user says something new in the reset conversation, seven hours ago:
	// newer than the cursor the reset kept, and idle long enough to be claimed
	// again.
	source.messages = append(source.messages, llm.UserMessage(llm.Text("actually I now prefer NEW-PREFERENCE-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user now prefers NEW-PREFERENCE-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the first pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset re-read the forgotten history:\n%s", second)
	}
	if !strings.Contains(second, "NEW-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 2 {
		t.Fatalf("read cursors = %v, want a full first read then one after row 2", got)
	}
	row, found, err := store.Stage1OutputForThread(ctx, "old-thread")
	if err != nil || !found {
		t.Fatalf("stage-one row found=%v err=%v", found, err)
	}
	if !strings.Contains(row.RawMemory, "NEW-PREFERENCE-MARKER") || strings.Contains(row.RawMemory, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("stage-one row after the reset's next pass = %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 3 {
		t.Fatalf("cursor after the reset's next pass = %#v, want 3", row.LastMessageRowID)
	}
	memory, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md"))
	if err != nil {
		t.Fatalf("the new memory was not consolidated: %v", err)
	}
	if !strings.Contains(string(memory), "NEW-PREFERENCE-MARKER") || strings.Contains(string(memory), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("consolidated memory after the reset =\n%s", memory)
	}
}

// TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange pins the
// global reset boundary: the candidates the surviving projects still assert
// were on disk when the reset landed and must not rebuild the global memory
// that was just cleared. Only a candidate written after the reset is new input
// for the next global pass.
func TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	if err := os.MkdirAll(alpha.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	candidatesPath := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- always run tests before saying you are done OLD-CANDIDATE-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(candidatesPath, old, old); err != nil {
		t.Fatal(err)
	}
	consolidator := &markerConsolidator{}
	// SessionProjectKey is empty: this pipeline consolidates the agent's global
	// scope only.
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalScope := GlobalScope()
	globalRoot := roots.Scope(globalScope)
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	// Before any reset the candidate is real input: the global pass folds it
	// into the scope's artifacts.
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("setup: global consolidator calls = %d, want the pass over the project's candidate", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-CANDIDATE-MARKER") {
		t.Fatalf("setup: the global pass did not store the candidate: %v %q", err, data)
	}

	// The global reset pair: the store rows first, then the global memory
	// folder.
	if err := store.ResetScope(ctx, globalScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the global reset left the memory file behind: %v", err)
	}
	ageGlobalConsolidationJob(t, store)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the global reset's memory came back from the surviving candidates:\n%s", data)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the surviving candidates were consolidated again: calls = %d, want the pass before the reset only", consolidator.callCount())
	}
	// The epoch gate is what keeps this pass away from the sync entirely.
	// syncGlobalPhase2InputsSince writes promotion_candidates.md (an explicit
	// "No project currently asserts a cross-project candidate." body) whether
	// or not it found anything, so a pass that gate had let through would leave
	// the file behind even with nothing new to promote.
	if _, err := os.Stat(filepath.Join(globalRoot.MemoryRoot, promotionCandidatesFileName)); !os.IsNotExist(err) {
		t.Fatalf("a global pass with no new candidate still wrote %s: stat err=%v", promotionCandidatesFileName, err)
	}

	// A project consolidating after the reset writes its candidates again:
	// that is new input, and the next global pass folds it in.
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- answer in Chinese NEW-CANDIDATE-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := time.Now().Add(time.Minute)
	if err := os.Chtimes(candidatesPath, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("a candidate written after the global reset did not trigger consolidation: calls = %d, want 2", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "NEW-CANDIDATE-MARKER") {
		t.Fatalf("the new candidate did not reach the global memory: %v %q", err, data)
	}
}

// TestAllScopesResetDoesNotResurrectProjectMemory runs the same reset across
// every scope the way the "all" entry points do: the agent's store rows, then
// every scope's memory folder. No conversation is extracted again and no
// scope's memory is rewritten from what the reset dropped.
func TestAllScopesResetDoesNotResurrectProjectMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user always wants tabs OLD-PREFERENCE-MARKER","rollout_summary":"summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	memoryPath := filepath.Join(roots.Scope(Scope{Kind: ScopeProject, Key: testProjectKey}).MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("setup: the first pass did not store the extracted memory: %v %q", err, data)
	}

	if err := store.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Clear(roots.Scope(GlobalScope())); err != nil {
		t.Fatal(err)
	}
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range scopes {
		if err := Clear(roots.Scope(scope)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the all-scope reset left the memory file behind: %v", err)
	}

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the all-scope reset's forgotten memory came back after the next startup:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the all-scope reset's conversation was claimed for extraction again: model calls = %d, want the first pass only", model.calls)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the all-scope reset was consolidated again: consolidator calls = %d, want the first pass only", consolidator.callCount())
	}
}

// TestAllScopesResetKeepsNoOutputConversationUpToDate pins the other half of
// the consumed watermark (F11): a conversation whose extraction produced no
// stage-1 row at all is held only by its stage-1 job's watermark. The
// all-scope reset must keep that row — deleting it handed the conversation
// back to the next startup, which read its whole history again and produced
// the memory the reset had just cleared.
func TestAllScopesResetKeepsNoOutputConversationUpToDate(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("setup: extraction calls = %d, want the pass that produced no output", model.calls)
	}
	if _, found, err := store.Stage1OutputForThread(ctx, "quiet-thread"); err != nil || found {
		t.Fatalf("setup: a no-output pass left a stage-one row: found=%v err=%v", found, err)
	}

	if err := store.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Clear(roots.Scope(GlobalScope())); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	// A re-claim would now produce a memory, which is what makes the claim
	// visible in the project's files.
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"QUIET-REVIVED-MARKER","rollout_summary":"revived summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
}

// appendStoredTurn writes one transcript row for a thread the pipeline reads, so
// the reset's cursor query sees the ids a real conversation has: the test's
// transcript source serves the messages, the state database holds their rows.
func appendStoredTurn(t *testing.T, store *Store, threadID, role, text string) {
	t.Helper()
	if _, err := store.DB.ExecContext(context.Background(),
		`INSERT INTO fb_messages(session_id,role,content,created_at) VALUES(?,?,?,?)`,
		threadID, role, text, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
}

// TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot pins the edge of the
// kept cursor: a message that arrived after the extraction last read the
// transcript but before the reset is part of the history the reset forgets, so
// the row the reset keeps must move its cursor past it. A cursor left where the
// last extraction stopped hands that message to the next pass, which writes it
// back into the memory the reset just cleared.
func TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "old-thread", "user", "remember: OLD-PREFERENCE-MARKER")
	appendStoredTurn(t, store, "old-thread", "assistant", "noted")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"OLD-PREFERENCE-MARKER","rollout_summary":"old summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if row, found, err := store.Stage1OutputForThread(ctx, "old-thread"); err != nil || !found || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("setup: stage-one row found=%v cursor=%#v err=%v, want a read up to row 2", found, row.LastMessageRowID, err)
	}

	// A turn the extraction had not read yet, and then the reset.
	appendStoredTurn(t, store, "old-thread", "user", "UNREAD-BEFORE-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("UNREAD-BEFORE-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-8*3600); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	appendStoredTurn(t, store, "old-thread", "user", "AFTER-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("AFTER-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user now prefers AFTER-RESET-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the first pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "UNREAD-BEFORE-RESET-MARKER") || strings.Contains(second, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset re-read history from before the reset:\n%s", second)
	}
	if !strings.Contains(second, "AFTER-RESET-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 3 {
		t.Fatalf("read cursors = %v, want a full first read then one after the reset cursor of row 3", got)
	}
}

// TestResetKeepsNoOutputConversationIncremental pins the conversation whose
// extraction produced nothing at all: MarkStage1SucceededNoOutput deletes its
// stage-1 row and leaves the job row as its only watermark. The reset must give
// it the same cursor row it keeps for the others — without one the next claim
// sees no cursor and reads the whole forgotten history.
func TestResetKeepsNoOutputConversationIncremental(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "quiet-thread", "user", "a one-off question about OLD-TRANSCRIPT-MARKER")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Stage1OutputForThread(ctx, "quiet-thread"); err != nil || found {
		t.Fatalf("setup: a no-output pass left a stage-one row: found=%v err=%v", found, err)
	}

	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	// One message after the reset: the pass it triggers must read that message
	// and nothing from the history the reset forgot.
	appendStoredTurn(t, store, "quiet-thread", "user", "and now this: NEW-QUIET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("and now this: NEW-QUIET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='quiet-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user said NEW-QUIET-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the no-output pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "OLD-TRANSCRIPT-MARKER") {
		t.Fatalf("the pass after the reset re-read the forgotten history:\n%s", second)
	}
	if !strings.Contains(second, "NEW-QUIET-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 1 {
		t.Fatalf("read cursors = %v, want a full first read then one after the reset cursor of row 1", got)
	}
}

// TestResetStampsANoOutputJobWatermarkAtTheSession pins the other half of that
// conversation's watermark: what a reset raises is the session's current
// updated_at, not the watermark the pass was claimed at. A turn that arrived
// after the claim would otherwise read as unread work and the conversation
// would be extracted again — whole — right after the reset.
func TestResetStampsANoOutputJobWatermarkAtTheSession(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "quiet-thread", "user", "a one-off question about OLD-TRANSCRIPT-MARKER")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("setup: extraction calls = %d, want the pass that produced no output", model.calls)
	}

	// A turn arrived after that pass, before the reset: the conversation's
	// updated_at is now ahead of every watermark the pass left behind.
	appendStoredTurn(t, store, "quiet-thread", "user", "ANOTHER-BEFORE-THE-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("ANOTHER-BEFORE-THE-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='quiet-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	// A re-claim would now produce a memory, which is what makes the claim
	// visible in the project's files.
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"QUIET-REVIVED-MARKER","rollout_summary":"revived summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
}

// TestGlobalResetDropsCandidatesNotRewrittenAfterIt pins the same boundary
// across two projects: the pass a reset epoch lets through must still not pull
// in a project that has not asserted its candidates since the reset. That
// project's candidate was part of what the reset consumed, and folding it back
// in would rebuild the global memory the reset cleared.
func TestGlobalResetDropsCandidatesNotRewrittenAfterIt(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	beta := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-beta"})
	for _, root := range []Root{alpha, beta} {
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeCandidates := func(path, marker string, mod time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte("v1\n\n## Candidates\n\n- "+marker+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	alphaCandidates := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	betaCandidates := filepath.Join(beta.MemoryRoot, globalCandidatesFileName)
	written := time.Now().Add(-2 * time.Hour)
	writeCandidates(alphaCandidates, "always prefer tabs ALPHA-OLD-CAND-MARKER", written)
	writeCandidates(betaCandidates, "always run tests BETA-OLD-CAND-MARKER", written)

	consolidator := &markerConsolidator{}
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalRoot := roots.Scope(GlobalScope())
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil ||
		!strings.Contains(string(data), "ALPHA-OLD-CAND-MARKER") || !strings.Contains(string(data), "BETA-OLD-CAND-MARKER") {
		t.Fatalf("setup: the first global pass did not promote both projects' candidates: %v %q", err, data)
	}

	if err := store.ResetScope(ctx, GlobalScope()); err != nil {
		t.Fatal(err)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}
	// Only beta asserts a candidate again after the reset. Alpha's file is
	// still on disk, untouched, and was already part of what the reset
	// consumed.
	writeCandidates(betaCandidates, "always run tests BETA-NEW-CAND-MARKER", time.Now().Add(time.Minute))
	ageGlobalConsolidationJob(t, store)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("global consolidator calls = %d, want the pass over the candidates rewritten after the reset", consolidator.callCount())
	}
	promoted, err := os.ReadFile(filepath.Join(globalRoot.MemoryRoot, promotionCandidatesFileName))
	if err != nil {
		t.Fatalf("the global pass did not gather its input: %v", err)
	}
	if !strings.Contains(string(promoted), "BETA-NEW-CAND-MARKER") {
		t.Fatalf("the candidates rewritten after the reset are missing:\n%s", promoted)
	}
	if strings.Contains(string(promoted), "ALPHA-OLD-CAND-MARKER") {
		t.Fatalf("a candidate alpha never rewrote after the reset was gathered again:\n%s", promoted)
	}
	data, err := os.ReadFile(memoryPath)
	if err != nil {
		t.Fatalf("the global memory was not rewritten: %v", err)
	}
	if !strings.Contains(string(data), "BETA-NEW-CAND-MARKER") {
		t.Fatalf("the candidates rewritten after the reset did not reach the global memory:\n%s", data)
	}
	if strings.Contains(string(data), "ALPHA-OLD-CAND-MARKER") {
		t.Fatalf("the candidate alpha never rewrote came back into the global memory:\n%s", data)
	}
}

// TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution pins the
// resolution of the reset's epoch: a candidate file written in the same second
// as the reset but before it is still part of what the reset consumed. An epoch
// stored in whole seconds cannot tell the two apart — every candidate of that
// second looks newer — and the reset's cleared memory is rebuilt from them.
func TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	if err := os.MkdirAll(alpha.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	candidatesPath := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- always prefer tabs SAME-SECOND-CAND-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(candidatesPath, old, old); err != nil {
		t.Fatal(err)
	}
	consolidator := &markerConsolidator{}
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalRoot := roots.Scope(GlobalScope())
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("setup: global consolidator calls = %d, want the pass over the project's candidate", consolidator.callCount())
	}

	// The reset instant is what the global job records. A reset landing exactly
	// on a second boundary cannot tell a second from a nanosecond apart, so
	// take the next instant that carries a fraction.
	var epoch int64
	for attempt := 0; attempt < 8; attempt++ {
		if err := store.ResetScope(ctx, GlobalScope()); err != nil {
			t.Fatal(err)
		}
		if err := store.DB.QueryRowContext(ctx,
			`SELECT COALESCE(input_watermark,0) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, consolidateJobKey(store.AgentID(), GlobalScope()), store.AgentID()).Scan(&epoch); err != nil {
			t.Fatalf("the reset dropped the global job's row: %v", err)
		}
		if epoch%int64(time.Second) != 0 {
			break
		}
	}
	nowNanos := time.Now().UnixNano()
	if epoch < nowNanos-int64(time.Minute) || epoch > nowNanos {
		t.Fatalf("the reset recorded input_watermark=%d, want the instant it happened at in nanoseconds (%d)", epoch, nowNanos)
	}
	if epoch%int64(time.Second) == 0 {
		t.Fatalf("the reset instant landed on a second boundary, so the two resolutions cannot be told apart: epoch=%d", epoch)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}

	// One nanosecond before the reset: consumed, so the pass must not run.
	stale := time.Unix(0, epoch-1)
	if err := os.Chtimes(candidatesPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("a candidate written one nanosecond before the reset was treated as new input: calls = %d, want the pass before the reset only", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the global memory was rebuilt from a candidate written before the reset:\n%s", data)
	}

	// One nanosecond after it: new input.
	fresh := time.Unix(0, epoch+1)
	if err := os.Chtimes(candidatesPath, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("a candidate written one nanosecond after the reset was not new input: calls = %d, want 2", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "SAME-SECOND-CAND-MARKER") {
		t.Fatalf("the candidate written after the reset did not reach the global memory: %v %q", err, data)
	}
}

// gatedConsolidator holds a consolidation pass inside the consolidator until
// the test releases it, and then writes the artifacts a real pass writes into
// the root it was handed — still writing after the pass's context was
// cancelled, the way a model that does not notice a cancelled context finishes
// its turn. It records the root it was handed and whether the live root
// already held the artifacts while it ran, which is how a test tells an
// isolated workspace from the live root.
type gatedConsolidator struct {
	liveRoot string
	entered  chan struct{}
	resume   chan struct{}
	mu       sync.Mutex
	root     Root
	handed   int
	liveSaw  bool
}

func newGatedConsolidator(liveRoot string) *gatedConsolidator {
	return &gatedConsolidator{liveRoot: liveRoot, entered: make(chan struct{}), resume: make(chan struct{})}
}

func (c *gatedConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	first := c.handed == 0
	c.root = root
	c.handed++
	c.mu.Unlock()
	if first {
		close(c.entered)
	}
	<-c.resume
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\n- the user prefers tabs LATE-WRITEBACK-MARKER\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User Profile\n\n- the user prefers tabs LATE-WRITEBACK-MARKER\n"), 0o644); err != nil {
		return err
	}
	_, statErr := os.Stat(filepath.Join(c.liveRoot, "MEMORY.md"))
	c.mu.Lock()
	if statErr == nil {
		c.liveSaw = true
	}
	c.mu.Unlock()
	return nil
}

// handedRoot reports the memory root the consolidator was handed and how many
// times it was called.
func (c *gatedConsolidator) handedRoot() (Root, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.root, c.handed
}

// sawLiveRootArtifacts reports whether the live root already held the pass's
// artifacts while the pass was still inside the consolidator.
func (c *gatedConsolidator) sawLiveRootArtifacts() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liveSaw
}

// brokenConsolidator writes the artifacts a pass writes and then fails, or
// writes artifacts that do not validate, so a test can tell a pass that did
// not succeed from one that did: neither may publish anything into the live
// root.
type brokenConsolidator struct {
	summary  string
	agentErr error
	mu       sync.Mutex
	roots    []Root
}

func (c *brokenConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	c.roots = append(c.roots, root)
	c.mu.Unlock()
	if c.summary != "" {
		if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\n- the user prefers tabs FAILED-PASS-MARKER\n"), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte(c.summary), 0o644); err != nil {
			return err
		}
	}
	return c.agentErr
}

// lastRoot reports the memory root the pass was handed.
func (c *brokenConsolidator) lastRoot() Root {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.roots) == 0 {
		return Root{}
	}
	return c.roots[len(c.roots)-1]
}

// phase2JobState reads the scope's consolidation job row: its status, and the
// reason it last failed with when it has one.
func phase2JobState(t *testing.T, store *Store, scope Scope) (string, sql.NullString) {
	t.Helper()
	var status string
	var lastError sql.NullString
	if err := store.DB.QueryRowContext(context.Background(),
		`SELECT status,last_error FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(store.AgentID(), scope), store.AgentID()).Scan(&status, &lastError); err != nil {
		t.Fatalf("read consolidation job: %v", err)
	}
	return status, lastError
}

// stage2Fixture is one project scope with a single stage-1 output to
// consolidate: the live root a pass must leave alone for as long as it runs,
// and a pipeline wired to a store that already holds that input.
type stage2Fixture struct {
	store  *Store
	scope  Scope
	roots  Roots
	live   Root
	marker string
}

func newStage2Fixture(t *testing.T, marker string) *stage2Fixture {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(ctx, Stage1Output{
		ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100,
		RawMemory: "the user prefers tabs " + marker, RolloutSummary: "summary",
	}); err != nil {
		t.Fatal(err)
	}
	roots := testRoots(t)
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	return &stage2Fixture{store: store, scope: scope, roots: roots, live: roots.Scope(scope), marker: marker}
}

func (f *stage2Fixture) pipeline(consolidator ConsolidationRunner) *Pipeline {
	return &Pipeline{Store: f.store, Roots: f.roots, SessionProjectKey: testProjectKey, Consolidator: consolidator}
}

func (f *stage2Fixture) settings() appcfg.MemoriesConfig {
	return appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
}

// assertLiveRootEmpty checks that a pass which published nothing left no
// artifact of its own in the live root.
func (f *stage2Fixture) assertLiveRootEmpty(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if data, err := os.ReadFile(filepath.Join(f.live.MemoryRoot, name)); err == nil {
			t.Fatalf("the live memory root was written by a pass that published nothing: %s =\n%s", name, data)
		}
	}
}

// TestResetDuringConsolidationLeavesTheClearedRootEmpty is the F12 regression:
// a memory reset that lands while a consolidation pass is in flight must leave
// the scope empty. The pass works in an isolated copy of the memory root and
// publishes it only while it still owns the scope's consolidation job; a reset
// removes that ownership, so a pass that ignores the cancellation and reports
// success afterwards has nothing left to write back into the root the reset
// just cleared — and it leaves no copy behind either.
func TestResetDuringConsolidationLeavesTheClearedRootEmpty(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "LATE-WRITEBACK-MARKER")
	consolidator := newGatedConsolidator(fixture.live.MemoryRoot)
	pipeline := fixture.pipeline(consolidator)
	done := make(chan error, 1)
	go func() {
		done <- pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	}()
	select {
	case <-consolidator.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass never reached the consolidator")
	}

	// The reset pair every surface runs, while the pass is inside the model.
	if err := fixture.store.ResetScope(ctx, fixture.scope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(fixture.live); err != nil {
		t.Fatal(err)
	}
	close(consolidator.resume)
	var passErr error
	select {
	case passErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass did not finish after the reset")
	}
	if passErr == nil || !strings.Contains(passErr.Error(), "ownership") {
		t.Fatalf("the pass the reset interrupted returned %v, want a lost-ownership error", passErr)
	}

	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	workspace, calls := consolidator.handedRoot()
	if calls != 1 {
		t.Fatalf("consolidator calls = %d, want the one pass the reset interrupted", calls)
	}
	if workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the pass consolidated the live memory root %q instead of an isolated workspace", workspace.MemoryRoot)
	}
	if _, err := os.Stat(workspace.MemoryRoot); !os.IsNotExist(err) {
		t.Fatalf("the pass left its workspace behind at %q: %v", workspace.MemoryRoot, err)
	}
	if consolidator.sawLiveRootArtifacts() {
		t.Fatal("the live root already held the pass's artifacts while the pass was still running")
	}
	var jobs int
	if err := fixture.store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(fixture.store.AgentID(), fixture.scope), fixture.store.AgentID()).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("the reset's consolidation job row came back: %d rows", jobs)
	}
}

// TestConsolidationRunsInACopyAndPublishesAfterwards pins the other half of
// the contract: the pass reads and writes a copy of the scope's memory root,
// and what that copy changed — the rewitten artifacts and the generated inputs
// alike — reaches the live root once the pass still owns its job and its
// artifacts validate, leaving the baseline the next pass diffs against clean.
func TestConsolidationRunsInACopyAndPublishesAfterwards(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "PUBLISHED-MARKER")
	consolidator := &markerConsolidator{}
	pipeline := fixture.pipeline(consolidator)
	if err := pipeline.runStage2(ctx, fixture.scope, fixture.settings()); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("consolidator calls = %d, want the one pass", consolidator.callCount())
	}
	workspace := consolidator.lastRoot()
	if workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the pass consolidated the live memory root %q instead of an isolated workspace", workspace.MemoryRoot)
	}
	if _, err := os.Stat(workspace.MemoryRoot); !os.IsNotExist(err) {
		t.Fatalf("the pass left its workspace behind at %q: %v", workspace.MemoryRoot, err)
	}
	memory, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "MEMORY.md"))
	if err != nil {
		t.Fatalf("the pass's result was not published: %v", err)
	}
	if !strings.Contains(string(memory), fixture.marker) {
		t.Fatalf("published MEMORY.md =\n%s", memory)
	}
	summary, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "memory_summary.md"))
	if err != nil || !strings.HasPrefix(string(summary), "v1\n") {
		t.Fatalf("published memory_summary.md = %q err=%v", summary, err)
	}
	raw, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "raw_memories.md"))
	if err != nil || !strings.Contains(string(raw), fixture.marker) {
		t.Fatalf("published raw_memories.md = %q err=%v", raw, err)
	}
	if _, changed, err := memoryWorkspaceDiff(ctx, fixture.live.MemoryRoot); err != nil || changed {
		t.Fatalf("the published pass left uncommitted changes behind: changed=%v err=%v", changed, err)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status != jobStatusDone {
		t.Fatalf("consolidation job status = %q, want %q", status, jobStatusDone)
	}

	// A second pass over the published root has nothing to do: the copy it
	// works on inherits the baseline the first pass committed, so the same
	// input is not folded in twice and no model call is spent.
	if _, err := fixture.store.DB.ExecContext(ctx,
		`UPDATE fb_memory_jobs SET finished_at=? WHERE kind=? AND job_key=? AND agent_id=?`,
		time.Now().Unix()-phase2CooldownSeconds-60, JobKindConsolidate,
		consolidateJobKey(fixture.store.AgentID(), fixture.scope), fixture.store.AgentID()); err != nil {
		t.Fatal(err)
	}
	second := &markerConsolidator{}
	if err := fixture.pipeline(second).runStage2(ctx, fixture.scope, fixture.settings()); err != nil {
		t.Fatal(err)
	}
	if second.callCount() != 0 {
		t.Fatalf("a second pass over the unchanged workspace ran the model: calls = %d", second.callCount())
	}
}

// TestConsolidationFailurePublishesNothingIntoTheLiveRoot pins the failure
// path: a consolidator that writes its artifacts and then fails publishes
// nothing, so a failed pass cannot leave a half-consolidated memory behind —
// and its workspace is removed.
func TestConsolidationFailurePublishesNothingIntoTheLiveRoot(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "FAILED-PASS-MARKER")
	consolidator := &brokenConsolidator{
		summary:  "v1\n\n## User Profile\n\n- the user prefers tabs FAILED-PASS-MARKER\n",
		agentErr: errors.New("consolidation model exploded"),
	}
	pipeline := fixture.pipeline(consolidator)
	err := pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	if err == nil || !strings.Contains(err.Error(), "consolidation model exploded") {
		t.Fatalf("failed pass returned %v, want the consolidator's error", err)
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md", "raw_memories.md")
	if workspace := consolidator.lastRoot(); workspace.MemoryRoot == "" || workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the failed pass handed the consolidator %q, want an isolated workspace", workspace.MemoryRoot)
	}
	if _, statErr := os.Stat(consolidator.lastRoot().MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the failed pass left its workspace behind: %v", statErr)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status == jobStatusDone {
		t.Fatalf("a pass that published nothing recorded its job as %q", status)
	}
}

// TestConsolidationInvalidArtifactsPublishNothing pins the validation failure:
// a pass whose artifacts do not validate is a failed pass, so nothing it wrote
// reaches the live root and its workspace is removed.
func TestConsolidationInvalidArtifactsPublishNothing(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "FAILED-PASS-MARKER")
	consolidator := &brokenConsolidator{summary: "no version header\n"}
	pipeline := fixture.pipeline(consolidator)
	if err := pipeline.runStage2(ctx, fixture.scope, fixture.settings()); err == nil {
		t.Fatal("a pass with an invalid summary succeeded")
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	if _, statErr := os.Stat(consolidator.lastRoot().MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the failed pass left its workspace behind: %v", statErr)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status == jobStatusDone {
		t.Fatalf("a pass with invalid artifacts recorded its job as %q", status)
	}
}

// TestCancelledConsolidationPublishesNothing pins cancellation: a pass whose
// context was cancelled keeps its result out of the live root, and still
// removes its workspace. The consolidator here finishes writing after the
// cancellation, which is the case a reset cannot rely on the model to handle.
func TestCancelledConsolidationPublishesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture := newStage2Fixture(t, "LATE-WRITEBACK-MARKER")
	consolidator := newGatedConsolidator(fixture.live.MemoryRoot)
	pipeline := fixture.pipeline(consolidator)
	done := make(chan error, 1)
	go func() {
		done <- pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	}()
	select {
	case <-consolidator.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass never reached the consolidator")
	}
	cancel()
	close(consolidator.resume)
	var passErr error
	select {
	case passErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the cancelled consolidation pass did not finish")
	}
	if passErr == nil {
		t.Fatal("a cancelled consolidation pass reported success")
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	workspace, _ := consolidator.handedRoot()
	if _, statErr := os.Stat(workspace.MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the cancelled pass left its workspace behind at %q: %v", workspace.MemoryRoot, statErr)
	}
}

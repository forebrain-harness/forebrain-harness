package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// TranscriptSource is the append-only transcript a thread's extraction reads.
// afterRowID limits the read to what was stored after that row (0 = the whole
// transcript), and the returned row id is the cursor the extraction stores so
// the next pass over the same thread reads only its new turns.
type TranscriptSource interface {
	ListMemoryTranscriptMessagesAfter(ctx context.Context, threadID string, afterRowID int64) ([]llm.Message, int64, error)
}

type ConsolidationRunner interface {
	RunMemoryConsolidation(ctx context.Context, root Root, prompt ConsolidationPrompt) error
}

type Pipeline struct {
	Store *Store
	Roots Roots
	// SessionProjectKey is the current session's project scope
	// (ProjectKey of its launch cwd), empty when the session has no
	// project identity. It selects which project's phase-2 pass this run
	// consolidates, alongside the agent's single global scope — never every
	// project the agent has ever seen, which is what keeps one startup's cost
	// independent of how many projects this agent has touched.
	SessionProjectKey       string
	Cfg                     *appcfg.Root
	Transcripts             TranscriptSource
	ExtractLLM              llm.LLM
	Consolidator            ConsolidationRunner
	Stage1RolloutTokenLimit int
}

// phase2Scopes lists the scopes this run's phase-2 step consolidates: the
// session's own project (when it has one) and the agent's global scope.
func (p *Pipeline) phase2Scopes() []Scope {
	scopes := make([]Scope, 0, 2)
	if scope, ok := ProjectScope(p.SessionProjectKey); ok {
		scopes = append(scopes, scope)
	}
	scopes = append(scopes, GlobalScope())
	return scopes
}

func (p *Pipeline) LaunchAsync(currentThreadID string) {
	if p == nil || p.Store == nil || p.Transcripts == nil || !Enabled(p.Cfg) {
		return
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("memory pipeline panic", "error", recovered)
			}
		}()
		if err := p.Run(context.Background(), strings.TrimSpace(currentThreadID)); err != nil {
			slog.Debug("memory startup ended", "error", err)
		}
	}()
}

func (p *Pipeline) Run(ctx context.Context, currentThreadID string) error {
	if p == nil || p.Store == nil || !Enabled(p.Cfg) {
		return nil
	}
	scopes, err := p.prepareScopes(ctx)
	if err != nil {
		return err
	}
	settings := p.Cfg.EffectiveMemories()
	if _, err := p.Store.PruneStage1Outputs(ctx, settings.MaxUnusedDays, stage1PruneBatchSize); err != nil {
		slog.Warn("prune unused raw memories", "error", err)
	}
	if versions, err := p.Store.ListStage1Versions(ctx); err == nil {
		pruneRolloutEvidence(p.Roots, versions)
	} else {
		slog.Warn("prune rollout evidence", "error", err)
	}
	claims, err := p.Store.ClaimStage1JobsForStartup(ctx, currentThreadID,
		settings.MaxRolloutAgeDays, settings.MinRolloutIdleHours, settings.MaxRolloutsPerStartup)
	if err != nil {
		return fmt.Errorf("claim stage-one jobs: %w", err)
	}
	p.runStage1Jobs(ctx, claims)
	p.runPhase2Scopes(ctx, scopes, settings)
	return nil
}

// ConsolidateWorkspace runs only the workspace consolidation pass (stage 2)
// over this pipeline's scopes. It is the entry a migration injects: the
// migration has just written notes into the memory workspace, and what it
// owes is the integration of exactly those files — the git-diff mechanism of
// stage 2 makes the pass incremental over whatever changed since the last
// baseline. It deliberately skips the prune and the stage-1 claims of Run:
// neither is the migration's data, and running them would charge this import
// for native rollouts it never touched. Scope preparation stays: the workspace
// must exist before it can be consolidated.
func (p *Pipeline) ConsolidateWorkspace(ctx context.Context) error {
	if p == nil || p.Store == nil || !Enabled(p.Cfg) {
		return nil
	}
	scopes, err := p.prepareScopes(ctx)
	if err != nil {
		return err
	}
	settings := p.Cfg.EffectiveMemories()
	p.runPhase2Scopes(ctx, scopes, settings)
	return nil
}

// prepareScopes makes sure every phase-2 scope's memory root exists and
// carries the extension instructions a fresh workspace seeds.
func (p *Pipeline) prepareScopes(ctx context.Context) ([]Scope, error) {
	scopes := p.phase2Scopes()
	for _, scope := range scopes {
		root := p.Roots.Scope(scope)
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			return scopes, fmt.Errorf("create memories root: %w", err)
		}
		if err := seedAdHocInstructions(root.MemoryRoot); err != nil {
			slog.Warn("seed memory extension instructions", "scope", scope.ID(), "error", err)
		}
	}
	return scopes, nil
}

// runPhase2Scopes consolidates each scope's workspace. Its inputs are the
// store and the workspace files, never this pass's in-memory state, so any
// caller that runs after the notes are on disk consolidates exactly what
// landed there.
func (p *Pipeline) runPhase2Scopes(ctx context.Context, scopes []Scope, settings appcfg.MemoriesConfig) {
	for _, scope := range scopes {
		if err := p.runStage2(ctx, scope, settings); err != nil {
			slog.Debug("memory consolidation ended", "scope", scope.ID(), "error", err)
		}
	}
}

func (p *Pipeline) runStage1Jobs(ctx context.Context, claims []Stage1JobClaim) {
	if len(claims) == 0 {
		return
	}
	// Run the first claim alone before fanning out. Every stage-1 request
	// shares one byte-identical system prefix and differs only in its
	// transcript tail, so the first completed call writes that shared prefix
	// into the provider's cache; the concurrent workers that follow start
	// warm instead of each paying their own cold miss on the same bytes.
	if err := p.runStage1(ctx, claims[0]); err != nil {
		slog.Debug("memory extraction failed", "thread", claims[0].Thread.ThreadID, "error", err)
	}
	claims = claims[1:]
	if len(claims) == 0 {
		return
	}
	jobs := make(chan Stage1JobClaim)
	var workers sync.WaitGroup
	workerCount := len(claims)
	if workerCount > stage1ConcurrencyLimit {
		workerCount = stage1ConcurrencyLimit
	}
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for claim := range jobs {
				if err := p.runStage1(ctx, claim); err != nil {
					slog.Debug("memory extraction failed", "thread", claim.Thread.ThreadID, "error", err)
				}
			}
		}()
	}
	for _, claim := range claims {
		select {
		case jobs <- claim:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
}

type stage1Result struct {
	RawMemory      string  `json:"raw_memory"`
	RolloutSummary string  `json:"rollout_summary"`
	RolloutSlug    *string `json:"rollout_slug"`
}

func stage1OutputSpec() llm.StructuredOutputSpec {
	return llm.StructuredOutputSpec{
		Name: "memory_stage1_output", Strict: true,
		Description: "Raw memory and rollout summary extracted from one thread.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"rollout_summary": map[string]any{"type": "string"},
				"rollout_slug":    map[string]any{"type": []any{"string", "null"}},
				"raw_memory":      map[string]any{"type": "string"},
			},
			"required": []any{"rollout_summary", "rollout_slug", "raw_memory"}, "additionalProperties": false,
		},
	}
}

// runStage1 extracts one thread's raw memory. Threads claimed in the same
// batch can belong to different projects — ClaimStage1JobsForStartup scans
// this agent's idle conversations regardless of which project they were
// checked out in — so the thread's own project scope (decided when it was
// claimed, not the current session's) is what everything here, including where
// its rollout evidence lives, resolves against.
func (p *Pipeline) runStage1(ctx context.Context, claim Stage1JobClaim) error {
	scope, ok := ProjectScope(claim.Thread.ProjectKey)
	if !ok {
		return fmt.Errorf("stage-one claim for thread %s carries no project scope", claim.Thread.ThreadID)
	}
	projectKey := scope.Key
	root := p.Roots.Scope(scope)
	if p.ExtractLLM == nil {
		err := fmt.Errorf("extraction model unavailable")
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	// What the last pass over this thread left behind decides the shape of this
	// one: with a cursor it is a continued extraction that reads only the new
	// turns and merges them into the previous result, without one it is a full
	// extraction that re-reads everything (plan 205 §3.4).
	previous, hasPrevious, err := p.Store.Stage1OutputForThread(ctx, claim.Thread.ThreadID)
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	incremental := hasPrevious && previous.LastMessageRowID.Valid
	messages, lastRowID, err := p.Transcripts.ListMemoryTranscriptMessagesAfter(ctx, claim.Thread.ThreadID, previous.LastMessageRowID.Int64)
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	if incremental && len(messages) == 0 {
		// The thread said nothing since the last extraction. There is no input
		// to hand a model and nothing to replace, so the pass only records that
		// the thread is current: the job closes and the cursor and timestamp
		// move forward, which is what keeps the same idle thread from being
		// claimed again for a pass that would read no messages.
		_, err = p.Store.AdvanceStage1Watermark(ctx, claim.Thread.ThreadID, claim.OwnershipToken, claim.Thread.UpdatedAt, lastRowID)
		return err
	}
	serialized, err := serializeTranscriptForMemories(messages)
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	rolloutLimit := p.Stage1RolloutTokenLimit
	if rolloutLimit < 1 {
		rolloutLimit = Stage1RolloutAbsoluteCap
	}
	rolloutPath := root.rolloutEvidencePath(claim.Thread.ThreadID, claim.Thread.UpdatedAt)
	systemPrompt := stageOneSystem
	input := renderStageOneInput(claim.Thread, rolloutPath, truncateTokens(serialized, rolloutLimit))
	if incremental {
		// The previous result is the input's first block and is never
		// truncated: it is what the new turns are merged into, and a shortened
		// one would silently drop memories the merge is supposed to carry.
		systemPrompt = stageOneSystemIncremental
		input = renderStageOneIncrementalInput(claim.Thread, rolloutPath, renderStageOnePreviousExtraction(previous), truncateTokens(serialized, rolloutLimit))
	}
	structured, ok := p.ExtractLLM.(llm.StructuredOutputLLM)
	if !ok {
		err = fmt.Errorf("extraction model does not support strict structured output")
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	result, err := structured.ExecuteStructured(ctx, []llm.Message{
		llm.SystemMessage(systemPrompt),
		{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text(input)}},
	}, stage1OutputSpec())
	if err != nil || result == nil || result.Message == nil {
		if err == nil {
			err = fmt.Errorf("empty extraction result")
		}
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	parsed, err := parseStage1(result.Message.TextContent())
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	parsed.RawMemory = redactSecrets(parsed.RawMemory)
	parsed.RolloutSummary = redactSecrets(parsed.RolloutSummary)
	if parsed.RolloutSlug != nil {
		redacted := redactSecrets(*parsed.RolloutSlug)
		parsed.RolloutSlug = &redacted
	}
	if parsed.RawMemory == "" || parsed.RolloutSummary == "" {
		// An empty answer means "what this pass read is not worth remembering".
		// On a continued extraction that is a statement about the new turns
		// only, so the accumulated row stays and only its cursors move: deleting
		// it would throw away the earlier extraction over a quiet stretch of the
		// same conversation. A first extraction has nothing to keep, so the row
		// (which may be the one a wanted forget emptied) goes.
		if incremental {
			_, err = p.Store.AdvanceStage1Watermark(ctx, claim.Thread.ThreadID, claim.OwnershipToken, claim.Thread.UpdatedAt, lastRowID)
			return err
		}
		var updated bool
		updated, err = p.Store.MarkStage1SucceededNoOutput(ctx, claim.Thread.ThreadID, claim.OwnershipToken)
		if err == nil && updated {
			removeThreadEvidence(root, claim.Thread.ThreadID, "")
		}
		return err
	}
	stagedPath, canonicalPath, err := stageRolloutEvidence(root, claim.Thread, claim.OwnershipToken, messages)
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	owned, err := p.Store.CompleteStage1WithEvidence(ctx, claim.Thread.ThreadID, projectKey, claim.OwnershipToken,
		claim.Thread.UpdatedAt, parsed.RawMemory, parsed.RolloutSummary, parsed.RolloutSlug, lastRowID, stagedPath, canonicalPath)
	if err != nil {
		return err
	}
	if !owned {
		return nil
	}
	removeThreadEvidence(root, claim.Thread.ThreadID, canonicalPath)
	return nil
}

func serializeTranscriptForMemories(messages []llm.Message) (string, error) {
	filtered := make([]llm.Message, 0, len(messages))
	for _, message := range messages {
		if message.Role == llm.RoleDeveloper || message.Compaction != nil {
			continue
		}
		if message.Role == llm.RoleUser {
			parts := message.Parts[:0:0]
			for _, part := range message.Parts {
				text := strings.TrimSpace(part.Text)
				lower := strings.ToLower(text)
				if (strings.HasPrefix(lower, "# agents.md instructions") && strings.HasSuffix(lower, "</instructions>")) ||
					(strings.HasPrefix(lower, "<skill>") && strings.HasSuffix(lower, "</skill>")) ||
					strings.HasPrefix(text, llm.PreservedSkillLead) ||
					strings.HasPrefix(text, llm.ExplicitSkillActivationLead) {
					continue
				}
				parts = append(parts, part)
			}
			message.Parts = parts
			if len(parts) == 0 && strings.TrimSpace(message.TextContent()) == "" {
				continue
			}
		}
		// The reasoning a message carries back to its model (encrypted items
		// included) is not part of the conversation the memory agent reads.
		if strings.HasPrefix(message.Name, llm.Prefix) {
			message.Name = ""
		}
		message.ReasoningModel = ""
		message.IsMeta = false
		message.Ephemeral = false
		message.ToolExecutionTiming = nil
		message.ToolDisplay = nil
		message.MemoryCitation = nil
		filtered = append(filtered, message)
	}
	data, err := json.Marshal(filtered)
	if err != nil {
		return "", fmt.Errorf("serialize thread memory: %w", err)
	}
	return redactSecrets(string(data)), nil
}

func renderStageOneInput(thread SessionCandidate, rolloutPath, transcript string) string {
	return renderTemplate(stageOneInput, map[string]string{
		"rollout_path":     rolloutPath,
		"rollout_cwd":      thread.Cwd,
		"rollout_contents": transcript,
	})
}

func renderStageOneIncrementalInput(thread SessionCandidate, rolloutPath, previousExtraction, transcript string) string {
	return renderTemplate(stageOneInputIncremental, map[string]string{
		"rollout_path":        rolloutPath,
		"rollout_cwd":         thread.Cwd,
		"previous_extraction": previousExtraction,
		"rollout_contents":    transcript,
	})
}

// stage1PreviousExtraction is the block a continued extraction is handed: what
// the last pass concluded, in the same JSON shape the model returns, so merging
// is a matter of extending fields it already knows instead of reconciling two
// prose formats.
type stage1PreviousExtraction struct {
	RawMemory      string  `json:"raw_memory"`
	RolloutSummary string  `json:"rollout_summary"`
	RolloutSlug    *string `json:"rollout_slug"`
}

func renderStageOnePreviousExtraction(previous Stage1Output) string {
	carry := stage1PreviousExtraction{RawMemory: previous.RawMemory, RolloutSummary: previous.RolloutSummary}
	if previous.RolloutSlug.Valid {
		slug := previous.RolloutSlug.String
		carry.RolloutSlug = &slug
	}
	// Three strings, one behind a pointer: encoding cannot fail.
	encoded, _ := json.Marshal(carry)
	return string(encoded)
}
func truncateTokens(value string, limit int) string {
	return MiddleTokens(value, limit)
}

func parseStage1(text string) (stage1Result, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return stage1Result{}, fmt.Errorf("parse stage-one output: empty result")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &keys); err != nil {
		return stage1Result{}, fmt.Errorf("parse stage-one output: %w", err)
	}
	for _, key := range []string{"raw_memory", "rollout_summary", "rollout_slug"} {
		if _, ok := keys[key]; !ok {
			return stage1Result{}, fmt.Errorf("parse stage-one output: missing %s", key)
		}
	}
	var output stage1Result
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return stage1Result{}, fmt.Errorf("parse stage-one output: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return stage1Result{}, fmt.Errorf("parse stage-one output: trailing content")
	}
	return output, nil
}

// runStage2 runs one scope's consolidation pass. For a project scope the
// input is that project's selected stage-1 outputs; the global scope has no
// stage-1 outputs of its own (its input is every project's promoted
// candidates — see the global-candidates sync, phase P5), so rows stays empty
// and the pass only picks up whatever ad-hoc global notes or promoted
// candidate files already sit in the global workspace.
func (p *Pipeline) runStage2(ctx context.Context, scope Scope, settings appcfg.MemoriesConfig) error {
	claim, err := p.Store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		return err
	}
	root := p.Roots.Scope(scope)
	fail := func(reason string, cause error) error {
		updated, _ := p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, false)
		if !updated {
			_, _ = p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, true)
		}
		return cause
	}
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	var rows []Stage1Output
	watermark := claim.InputWatermark
	hasInput := false
	if scope.Kind == ScopeProject {
		rows, err = p.Store.SelectStage1ForPhase2(ctx, scope.Key, settings.MaxRawMemoriesForConsolidation, settings.MaxUnusedDays)
		if err != nil {
			return fail("failed_load_stage1_outputs", err)
		}
		for index := range rows {
			rows[index].RolloutPath = root.rolloutEvidencePath(rows[index].ThreadID, rows[index].SourceUpdatedAt)
		}
		for _, row := range rows {
			if row.SourceUpdatedAt > watermark {
				watermark = row.SourceUpdatedAt
			}
		}
	}
	// The whole pass runs in an isolated copy of the scope's memory root: the
	// workspace it prepares, the inputs it syncs, the diff it hands the model
	// and every file the model writes stay inside that copy. The live root is
	// written only by publish, which happens once the pass re-confirmed that
	// it still owns this scope's consolidation job — a memory reset removes
	// that ownership, so a pass that outlives a reset has nothing left to
	// write back into the root the reset just cleared.
	workspace, err := newIsolatedMemoryWorkspace(root.MemoryRoot)
	if err != nil {
		return fail("failed_prepare_workspace", err)
	}
	defer workspace.discard()
	if err := prepareMemoryWorkspace(ctx, workspace.dir); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	// isolated is the root the model addresses: the same scope and state
	// roots, with the memory root pointing at the pass's own copy.
	isolated := root
	isolated.MemoryRoot = workspace.dir
	if scope.Kind == ScopeProject {
		if err := syncPhase2WorkspaceInputs(workspace.dir, rows); err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
		hasInput = len(rows) > 0
	} else if globalCandidatesChangedSince(p.Roots, claim.InputWatermark) {
		hasInput, err = syncGlobalPhase2InputsSince(p.Roots, workspace.dir, claim.InputWatermark)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
	// A scope with no input and nothing already stored has nothing for the
	// agent to do, and the generated input files alone ("No raw memories yet.")
	// are enough of a diff to look like it does. Spending a consolidation call
	// on that would also leave behind a summary of nothing — which is then
	// injected into every turn of that project forever, and would make a brand
	// new project's first session look like it had recalled memory. A scope
	// that already holds artifacts is not skipped even with no input: the pass
	// is how stored memory gets pruned once its evidence goes away.
	//
	// The consolidation watermark is deliberately not advanced here. It records
	// which notes a pass folded in, and this pass folded in nothing; moving it
	// would mark a note written in the same instant as already consolidated.
	if !hasInput && !hasExtensionInput(workspace.dir) && !consolidationArtifactsExist(workspace.dir) {
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	// Everything the pass consolidates is decided here, by this diff. Notes
	// written from a turn after this instant are not in it, so this — not the
	// finish time — is what tells a later turn which notes are still pending.
	//
	// The second of slack absorbs filesystem mtime granularity: comparing a
	// note's mtime against a same-second snapshot can only err in one direction,
	// and re-consolidating a note is harmless where losing one is not.
	snapshot := time.Now().Add(-time.Second)
	diff, changed, err := memoryWorkspaceDiff(ctx, workspace.dir)
	if err != nil {
		return fail("failed_workspace_status", err)
	}
	if !changed && validateConsolidationArtifacts(workspace.dir) == nil {
		if err := markConsolidationStart(root, snapshot); err != nil {
			slog.Warn("record memory consolidation marker", "error", err)
		}
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	if err := writeMemoryWorkspaceDiff(workspace.dir, diff); err != nil {
		return fail("failed_workspace_diff_file", err)
	}
	if p.Consolidator == nil {
		return fail("failed_spawn_agent", fmt.Errorf("consolidation model unavailable"))
	}
	// The consolidator can only read, write and edit files in the workspace; it
	// cannot measure the summary it is asked to rewrite. Measure the existing
	// summary here — numbers only — and hand the overruns to the pass in its
	// run context.
	//
	// A scope with nothing but a stale, over-budget summary reaches this point
	// only when the workspace diff is non-empty (the `!changed` shortcut above
	// skips an unchanged scope outright), so this measure costs nothing on the
	// passes that never run a model.
	measure := func() ([]SummaryViolation, error) {
		raw, err := os.ReadFile(SummaryPath(isolated))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, err
		}
		return summaryBudgetViolations(string(raw), scope.Kind), nil
	}
	before, err := measure()
	if err != nil {
		return fail("failed_read_summary", err)
	}
	prompt := buildConsolidationPrompt(workspace.dir, scope, before)
	agentCtx, cancel := context.WithCancel(ctx)
	heartbeatDone := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(phase2HeartbeatSeconds * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-agentCtx.Done():
				heartbeatDone <- nil
				return
			case <-ticker.C:
				owned, heartbeatErr := p.Store.HeartbeatGlobalPhase2(agentCtx, scope, claim.OwnershipToken)
				if heartbeatErr != nil || !owned {
					if heartbeatErr == nil {
						heartbeatErr = fmt.Errorf("lost consolidation ownership")
					}
					heartbeatDone <- heartbeatErr
					cancel()
					return
				}
			}
		}
	}()
	// Every exit below — the failure paths included — goes through this, so the
	// heartbeat goroutine is always cancelled and drained before returning.
	stopHeartbeat := func() error {
		cancel()
		return <-heartbeatDone
	}
	if agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, isolated, prompt); agentErr != nil {
		stopHeartbeat()
		return fail("failed_agent", agentErr)
	}
	if err := validateConsolidationArtifacts(workspace.dir); err != nil {
		stopHeartbeat()
		return fail("failed_invalid_artifacts", err)
	}
	final, err := measure()
	if err != nil {
		stopHeartbeat()
		return fail("failed_read_summary", err)
	}
	// Still over budget is a quality failure, not a structural one: the pass is
	// asked to fix it once more, in place, and what remains after that is
	// logged and carried into the next pass's list.
	if len(final) > 0 {
		repair := buildConsolidationPrompt(workspace.dir, scope, nil)
		repair.Context += "\nThe memory_summary.md written in the previous consolidation pass still violates its budgets (measured just now). Fix exactly these in this pass; keep everything else:\n" + formatSummaryViolations(final)
		if err := p.Consolidator.RunMemoryConsolidation(agentCtx, isolated, repair); err != nil {
			stopHeartbeat()
			return fail("failed_agent_repair", err)
		}
		if err := validateConsolidationArtifacts(workspace.dir); err != nil {
			stopHeartbeat()
			return fail("failed_invalid_artifacts", err)
		}
		final, err = measure()
		if err != nil {
			stopHeartbeat()
			return fail("failed_read_summary", err)
		}
	}
	heartbeatErr := stopHeartbeat()
	if heartbeatErr != nil {
		return fail("failed_confirm_ownership", heartbeatErr)
	}
	owned, err := p.Store.HeartbeatGlobalPhase2(ctx, scope, claim.OwnershipToken)
	if err != nil || !owned {
		if err == nil {
			err = fmt.Errorf("lost consolidation ownership")
		}
		return fail("failed_confirm_ownership", err)
	}
	logSummaryBudget(scope, before, final)
	// The pass still owns this scope's consolidation job, so its result may
	// land. A reset that got in between the ownership check above and this
	// publish is the one window left: it is as short as the copy of the
	// changed files, never the minutes the model ran.
	if err := workspace.publish(ctx); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := resetMemoryWorkspaceBaseline(ctx, root.MemoryRoot, snapshot); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := markConsolidationStart(root, snapshot); err != nil {
		slog.Warn("record memory consolidation marker", "error", err)
	}
	succeeded, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	if err != nil {
		return err
	}
	if !succeeded {
		slog.Warn("memory consolidation published after its scope was reset", "scope", scope.ID())
	}
	return nil
}

// globalCandidatesChangedSince reports whether any project scope asserts a
// promotion candidate (global_candidates.md) written after the instant a global
// reset recorded in its job's input watermark. A zero epoch is "no reset
// recorded" — the first global pass — and every candidate counts.
//
// A global reset cannot remove the projects' own candidate files, so what was
// on disk when the reset landed must not re-enter global memory on its own:
// the reset cleared what those candidates had been promoted into, and
// rebuilding it from the same input would undo the reset. Only a candidate
// written after the reset — a project that consolidated again — is new input.
// The comparison is nanosecond against nanosecond, the resolution the reset
// records: a candidate written earlier in the same second is still part of
// what the reset consumed. A scope listing or stat failure counts as changed:
// consolidating a stale candidate is recoverable, silently dropping a new one
// is not.
func globalCandidatesChangedSince(roots Roots, epoch int64) bool {
	if epoch <= 0 {
		return true
	}
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		return true
	}
	for _, scope := range scopes {
		info, err := os.Stat(filepath.Join(roots.Scope(scope).MemoryRoot, globalCandidatesFileName))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return true
		}
		if info.ModTime().UnixNano() > epoch {
			return true
		}
	}
	return false
}

func seedAdHocInstructions(root string) error {
	dir := filepath.Join(root, extensionsDir, "ad_hoc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, "instructions.md"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	defer file.Close()
	_, err = file.WriteString(adHocInstructions)
	return err
}

func renderTemplate(source string, values map[string]string) string {
	for key, value := range values {
		source = strings.ReplaceAll(source, "{{ "+key+" }}", value)
		source = strings.ReplaceAll(source, "{{"+key+"}}", value)
	}
	return source
}

// ConsolidationPrompt is a phase-2 pass split along the line a prefix-caching
// provider bills on.
//
// Instruction is the same bytes for every pass of a scope kind, whichever
// project and whichever machine: it is the system prompt, it is ~55 KB, and
// holding it constant is what lets the second pass — and every pass after it,
// in any project — start against a cached prefix instead of paying that whole
// prompt again. Context carries everything that actually varies (the memory
// folder's absolute path, the extensions this pass has) and is delivered in the
// opening user message, after the instruction, where new bytes cost themselves
// once and invalidate nothing ahead of them.
type ConsolidationPrompt struct {
	Instruction string
	Context     string
}

// buildConsolidationPrompt assembles one pass's prompt. violations is what the
// existing summary measured over budget, and it goes into Context only: the
// list changes from pass to pass and per project, so putting it in Instruction
// would cost the cached prefix every time.
func buildConsolidationPrompt(root string, scope Scope, violations []SummaryViolation) ConsolidationPrompt {
	template := consolidationProjectInstruction
	if scope.Kind == ScopeGlobal {
		template = consolidationGlobalInstruction
	}
	instruction := renderTemplate(template, map[string]string{
		"phase2_workspace_diff_file": phase2WorkspaceDiffFile,
	})

	context := "Run context:\n\n- $MEMORY_ROOT = " + root + "\n"
	extensionsRoot := filepath.Join(root, extensionsDir)
	if info, err := os.Stat(extensionsRoot); err == nil && info.IsDir() {
		values := map[string]string{"memory_extensions_root": extensionsRoot}
		context += renderTemplate(memoryExtensionsFolderStructure, values)
		if scope.Kind != ScopeGlobal {
			context += renderTemplate(memoryExtensionsPrimaryInputs, values)
		}
	}
	if len(violations) > 0 {
		context += "Existing memory_summary.md budget violations (measured before this pass; fixing every one of them is part of this pass):\n" +
			formatSummaryViolations(violations)
	}
	return ConsolidationPrompt{Instruction: instruction, Context: context}
}

// logSummaryBudget records how a pass left the summary's budget violations:
// warnings while any remain, a debug line once the summary measures clean.
// The pass still succeeds either way — structure was validated — and what is
// left over is handed to the next pass.
func logSummaryBudget(scope Scope, before, after []SummaryViolation) {
	details := make([]string, 0, len(after))
	for _, violation := range after {
		details = append(details, violation.Detail)
	}
	if len(after) > 0 {
		slog.Warn("memory summary over budget", "scope", scope.ID(), "before", len(before), "after", len(after), "violations", details)
		return
	}
	slog.Debug("memory summary within budget", "scope", scope.ID(), "before", len(before), "after", 0, "violations", details)
}

// PipelineDeps is what a caller must supply to build a Pipeline. Everything
// here is either owned by this package already or is a port the caller
// implements, so building a pipeline needs no knowledge of how LLM clients are
// constructed.
//
// The LLM fields are functions rather than values because constructing a client
// is the agent runtime's business (provider resolution, auth, per-model
// parameters) and lives above this package. Passing them in is what lets the
// pipeline's assembly live here without pkg/memory importing pkg/run, which
// would be an import cycle: run already imports memory.
type PipelineDeps struct {
	Store         *Store
	Transcripts   TranscriptSource
	Cfg           *appcfg.Root
	WorkspaceRoot string
	ProjectKey    string
	// ExtractLLM builds the client for the per-session extraction stage,
	// ConsolidateRunner the one that rewrites a scope's memory file.
	ExtractLLM        func(settings appcfg.MemoriesConfig) llm.LLM
	ConsolidateRunner func(settings appcfg.MemoriesConfig) ConsolidationRunner
	// Stage1RolloutTokenLimit depends on which provider the extract model
	// resolves to, which again only the runtime knows.
	Stage1RolloutTokenLimit func(settings appcfg.MemoriesConfig) int
}

// NewPipeline assembles the background memory pipeline, or returns nil when
// memory is disabled, its stores are missing, or the agent's memory roots
// cannot be resolved. A nil Pipeline is safe to launch; it does nothing.
func NewPipeline(deps PipelineDeps) *Pipeline {
	if !Enabled(deps.Cfg) {
		return nil
	}
	if deps.Store == nil || deps.Transcripts == nil {
		return nil
	}
	roots, err := ResolveRootsForAgent(deps.WorkspaceRoot)
	if err != nil {
		slog.Debug("memory startup: resolve root failed", "err", err)
		return nil
	}
	settings := deps.Cfg.EffectiveMemories()
	p := &Pipeline{
		Store:             deps.Store,
		Roots:             roots,
		SessionProjectKey: strings.TrimSpace(deps.ProjectKey),
		Cfg:               deps.Cfg,
		Transcripts:       deps.Transcripts,
	}
	if deps.ExtractLLM != nil {
		p.ExtractLLM = deps.ExtractLLM(settings)
	}
	if deps.ConsolidateRunner != nil {
		p.Consolidator = deps.ConsolidateRunner(settings)
	}
	if deps.Stage1RolloutTokenLimit != nil {
		p.Stage1RolloutTokenLimit = deps.Stage1RolloutTokenLimit(settings)
	}
	return p
}

// PipelineHolder lazily builds a Pipeline once and caches it, so a session's
// repeated launches share one. Reset drops the cache, which the agent runtime
// does on every config reload since that can change whether memory is enabled
// at all.
//
// Zero value is ready to use.
type PipelineHolder struct {
	mu       sync.Mutex
	pipeline *Pipeline
	built    bool
}

// Get returns the cached pipeline, building it from build() on first use.
// A nil holder returns nil, and a build that yields nil is cached as nil so a
// disabled configuration is not re-examined on every launch.
func (h *PipelineHolder) Get(build func() *Pipeline) *Pipeline {
	if h == nil || build == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.built {
		return h.pipeline
	}
	h.pipeline = build()
	h.built = true
	return h.pipeline
}

// Reset drops the cached pipeline so the next Get rebuilds it.
func (h *PipelineHolder) Reset() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.pipeline = nil
	h.built = false
	h.mu.Unlock()
}

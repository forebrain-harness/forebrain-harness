package run

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// citationTestRolloutID is the canonical UUID the accounting test seeds a
// stage1 row for.
const citationTestRolloutID = "550e8400-e29b-41d4-a716-446655440000"

// TestCitationToolResultsMergeOntoAssistantMessage pins the merge: the shared
// validator's valid entries land on the message in order, identical
// path+range+note entries collapse across calls, dropped entries never appear,
// and the rollout ids come out canonical.
func TestCitationToolResultsMergeOntoAssistantMessage(t *testing.T) {
	msg := &llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text("done")}}
	calls := []llm.ToolCall{
		{ID: "call-1", Function: llm.FunctionCall{Name: memory.MemoryCitationToolName, Arguments: `{"entries":[
			{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"kept"},
			{"path":"","line_start":1,"line_end":1,"note":"refused"}
		],"rollout_ids":["550E8400-E29B-41D4-A716-446655440000","not-a-uuid"]}`}},
		{ID: "call-2", Function: llm.FunctionCall{Name: memory.MemoryCitationToolName, Arguments: `{"entries":[
			{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"kept"},
			{"path":"memory_summary.md","line_start":14,"line_end":14,"note":"summary rule"}
		]}`}},
		{ID: "call-3", Function: llm.FunctionCall{Name: "shell", Arguments: `{}`}},
	}
	mergeCitationToolCalls(context.Background(), msg, calls, nil)
	citation := msg.MemoryCitation
	if citation == nil {
		t.Fatal("no citation merged")
	}
	if len(citation.Entries) != 2 {
		t.Fatalf("entries = %#v, want the two unique valid ones", citation.Entries)
	}
	if citation.Entries[0].Path != "MEMORY.md" || citation.Entries[0].Note != "kept" {
		t.Fatalf("entry 0 = %#v, want the kept MEMORY.md entry", citation.Entries[0])
	}
	if citation.Entries[1].Path != "memory_summary.md" || citation.Entries[1].LineStart != 14 {
		t.Fatalf("entry 1 = %#v, want the summary entry", citation.Entries[1])
	}
	if len(citation.RolloutIDs) != 1 || citation.RolloutIDs[0] != citationTestRolloutID {
		t.Fatalf("rollout ids = %#v, want the canonical id only", citation.RolloutIDs)
	}
}

// TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds pins the accounting
// the removed tag-era wrapper used to do: one usage tick per response for the
// canonical ids only. A replayed batch never reaches this merge — the resume
// paths re-execute persisted calls without it — so the tick is the live
// response's alone.
func TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds(t *testing.T) {
	ms := newCitationTestStore(t)
	ctx := context.Background()
	if _, err := ms.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(ms.DB),
		`INSERT INTO fb_sessions(id,agent_id,title,updated_at,created_at,memory_mode) VALUES(?,?,?,?,?,?)`),
		citationTestRolloutID, "main", citationTestRolloutID, 1, 1, memory.ThreadMemoryEnabled); err != nil {
		t.Fatal(err)
	}
	if err := ms.UpsertStage1Output(ctx, memory.Stage1Output{ThreadID: citationTestRolloutID, ProjectKey: "-Test-project", SourceUpdatedAt: 1, RawMemory: "m"}); err != nil {
		t.Fatal(err)
	}
	msg := &llm.Message{Role: llm.RoleAssistant}
	calls := []llm.ToolCall{
		{ID: "call-1", Function: llm.FunctionCall{Name: memory.MemoryCitationToolName, Arguments: `{"entries":[{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"x"}],"rollout_ids":["` + citationTestRolloutID + `","not-a-uuid"]}`}},
		{ID: "call-2", Function: llm.FunctionCall{Name: memory.MemoryCitationToolName, Arguments: `{"entries":[{"path":"MEMORY.md","line_start":3,"line_end":4,"note":"y"}],"rollout_ids":["` + citationTestRolloutID + `"]}`}},
	}
	mergeCitationToolCalls(ctx, msg, calls, ms)
	usage := func() int {
		t.Helper()
		var n int
		if err := ms.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(ms.DB),
			`SELECT COALESCE(usage_count,0) FROM fb_memory_stage1_outputs WHERE thread_id=?`), citationTestRolloutID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := usage(); n != 1 {
		t.Fatalf("usage = %d, want one tick for the whole response", n)
	}
}

// instructionCaptureLLM records the messages a wrapper hands down.
type instructionCaptureLLM struct{ messages []llm.Message }

func (c *instructionCaptureLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	c.messages = messages
	return &llm.Result{}, nil
}

func (c *instructionCaptureLLM) developerText() string {
	var b strings.Builder
	for _, message := range c.messages {
		if message.Role == llm.RoleDeveloper {
			b.WriteString(message.TextContent())
		}
	}
	return b.String()
}

const memoryTestProjectKey = "-Test-project"

func memoryTestConfig() *appcfg.Root {
	cfg := &appcfg.Root{}
	cfg.Features.Memories = boolPtr(true)
	return cfg
}

// A workspace whose memory store is still empty is exactly where the capture
// rules matter: with no summary to inject, an instruction gated on stored
// memory would never reach the model, and the store would stay empty forever.
func TestMemoryInstructionInjectsCaptureRulesWithoutStoredMemory(t *testing.T) {
	inner := &instructionCaptureLLM{}
	wrapped := wrapMemoryInstructionLLM(inner, t.TempDir(), memoryTestProjectKey, memoryTestConfig(), nil, false)
	if _, err := wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inner.developerText(), "Capturing memory") {
		t.Fatalf("capture rules not injected:\n%s", inner.developerText())
	}
}

// The instruction is injected ahead of the entire conversation, so a single
// changed byte invalidates the cached system prompt, tool definitions, and
// every prior turn. Capturing a note mid-session — or a consolidation pass
// landing — must therefore not change what this turn injects: the session can
// already see the note in its own transcript, and the next session picks it up
// from a freshly rendered instruction.
func TestMemoryInstructionStaysByteStableWithinASession(t *testing.T) {
	workspace := t.TempDir()
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	root := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: memoryTestProjectKey})
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n- prefers concise updates"), 0o600); err != nil {
		t.Fatal(err)
	}

	inner := &instructionCaptureLLM{}
	sessions := newPromptStateStore(t)
	for _, id := range []string{"session-1", "session-2"} {
		if err := sessions.Ensure(context.Background(), id, id); err != nil {
			t.Fatal(err)
		}
	}
	wrapped := wrapMemoryInstructionLLM(inner, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	ctx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "session-1")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	first := inner.developerText()
	if !strings.Contains(first, "prefers concise updates") {
		t.Fatalf("summary missing:\n%s", first)
	}

	// The store changes underneath the session: a note is captured and a
	// consolidation pass rewrites the summary.
	notes := filepath.Join(root.MemoryRoot, "extensions", "ad_hoc", "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "2026-08-20T09-00-00-root-cause.md"), []byte("# Root cause only\n\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n- rewritten by consolidation"), 0o600); err != nil {
		t.Fatal(err)
	}

	inner.messages = nil
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi again"))}, nil); err != nil {
		t.Fatal(err)
	}
	if second := inner.developerText(); second != first {
		t.Fatalf("injected prefix changed mid-session, invalidating the prompt cache:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}

	// A different session renders fresh, so nothing captured is stranded.
	next := &instructionCaptureLLM{}
	fresh := wrapMemoryInstructionLLM(next, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	nextCtx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "session-2")
	if _, err := fresh.Execute(nextCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next.developerText(), "Root cause only") {
		t.Fatalf("note captured earlier never reached the next session:\n%s", next.developerText())
	}
}

// The session store can refuse the freeze — there is no session row yet, or the
// run belongs to another agent. The value still has to stop changing: this
// message is injected ahead of the whole conversation, so a fresh render per
// request re-bills the tool definitions, the system prompt and every prior turn
// each time a note is captured.
func TestMemoryInstructionStaysByteStableWhenTheFreezeIsRefused(t *testing.T) {
	workspace := t.TempDir()
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	root := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: memoryTestProjectKey})
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n- prefers concise updates"), 0o600); err != nil {
		t.Fatal(err)
	}

	inner := &instructionCaptureLLM{}
	// A store with no row for this session: FreezeSessionPromptState stores
	// nothing and reports that nothing was frozen.
	sessions := newPromptStateStore(t)
	wrapped := wrapMemoryInstructionLLM(inner, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	ctx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "ghost-session")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	first := inner.developerText()
	if !strings.Contains(first, "prefers concise updates") {
		t.Fatalf("summary missing:\n%s", first)
	}

	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n- rewritten by consolidation"), 0o600); err != nil {
		t.Fatal(err)
	}
	inner.messages = nil
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi again"))}, nil); err != nil {
		t.Fatal(err)
	}
	if second := inner.developerText(); second != first {
		t.Fatalf("injected prefix changed between requests, invalidating the prompt cache:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

// A subagent's user messages are prompts written by its parent, and compaction
// and hook runs have no user turn at all. Capture rules there can only produce
// notes about task text, which the store cannot tell apart from a real user
// rule.
func TestMemoryInstructionSkipsCaptureOffTheMainThread(t *testing.T) {
	for _, source := range []string{"agent:builtin:explore", "agent:custom", "agent:default", "compact", "hook_agent"} {
		inner := &instructionCaptureLLM{}
		wrapped := wrapMemoryInstructionLLM(inner, t.TempDir(), memoryTestProjectKey, memoryTestConfig(), nil, false)
		ctx := WithQuerySource(context.Background(), source)
		if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(inner.developerText(), "Capturing memory") {
			t.Fatalf("capture rules injected for %q:\n%s", source, inner.developerText())
		}
	}
	// An unknown source must keep capturing: a surface this list does not name
	// is still likely to be carrying the user's own words.
	for _, source := range []string{"repl_main_thread", "sdk", "side_question", ""} {
		inner := &instructionCaptureLLM{}
		wrapped := wrapMemoryInstructionLLM(inner, t.TempDir(), memoryTestProjectKey, memoryTestConfig(), nil, false)
		ctx := WithQuerySource(context.Background(), source)
		if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(inner.developerText(), "Capturing memory") {
			t.Fatalf("capture rules missing for %q:\n%s", source, inner.developerText())
		}
	}
}

// Memory off entirely means no wrapper at all: with one switch there is no
// half-on configuration left to keep the capture rules out of.
func TestMemoryInstructionFollowsSettings(t *testing.T) {
	inner := &instructionCaptureLLM{}
	wrapped := wrapMemoryInstructionLLM(inner, t.TempDir(), memoryTestProjectKey, memoryTestConfig(), nil, false)
	if _, err := wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inner.developerText(), "Capturing memory") {
		t.Fatalf("capture rules missing with the memory switch on:\n%s", inner.developerText())
	}

	off := &appcfg.Root{}
	off.Features.Memories = boolPtr(false)
	plain := &instructionCaptureLLM{}
	if wrapMemoryInstructionLLM(plain, t.TempDir(), memoryTestProjectKey, off, nil, false) != llm.LLM(plain) {
		t.Fatal("wrapper applied with memories disabled")
	}
}

func newCitationTestStore(t *testing.T) *memory.Store {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return memory.NewStore(db, "main")
}

func TestIsRootInteractiveSource(t *testing.T) {
	cases := map[string]bool{
		"repl_main_thread":   true,
		"sdk":                true,
		"agent:default":      false,
		"agent:builtin:fork": false,
		"agent:custom":       false,
		"compact":            false,
		"hook_agent":         false,
		"side_question":      false,
	}
	for src, want := range cases {
		if got := isRootInteractiveSource(src); got != want {
			t.Fatalf("isRootInteractiveSource(%q)=%v want %v", src, got, want)
		}
	}
}

func TestMaybeLaunchMemoryStartupGating(t *testing.T) {
	// Subagent runs (ParentRunID set) must never trigger startup, and a nil
	// runner must be a safe no-op. These assert the gating helpers do not
	// panic and short-circuit before touching the runner.
	maybeLaunchMemoryStartup(Options{}, "sess") // nil runner -> no-op

	// A child run source is not root-interactive.
	childSource := querySourceForRun(Options{
		ParentRunID: "run-parent",
		HC:          hook.HookContext{Trigger: "user"},
	})
	if isRootInteractiveSource(childSource) {
		t.Fatalf("child run source %q should not be root-interactive", childSource)
	}

	// A default TUI turn resolves to a root-interactive source.
	rootSource := querySourceForRun(Options{HC: hook.HookContext{Trigger: "user", Channel: "tui"}})
	if !isRootInteractiveSource(rootSource) {
		t.Fatalf("tui turn source %q should be root-interactive", rootSource)
	}
}

// A reload must drop the cached memory pipeline. The pipeline is built from
// the config in force when it was first launched, so keeping it across a Load
// would leave a session running against configuration the user has already
// replaced — including the case where memories were switched off entirely.
//
// The holder now lives in pkg/memory (the assembly moved there so that package
// owns building its own pipeline); this asserts the caching contract the Runner
// depends on.
func TestMemPipelineHolderResetDropsTheCachedPipeline(t *testing.T) {
	var h memory.PipelineHolder
	built := 0
	build := func() *memory.Pipeline { built++; return &memory.Pipeline{} }

	if h.Get(build) == nil || built != 1 {
		t.Fatalf("first Get must build once, built=%d", built)
	}
	if h.Get(build) == nil || built != 1 {
		t.Fatalf("second Get must reuse the cache, built=%d", built)
	}
	h.Reset()
	if h.Get(build) == nil || built != 2 {
		t.Fatalf("Get after Reset must rebuild, built=%d", built)
	}

	// A build that yields nil is cached as nil, so a disabled configuration is
	// not re-examined on every launch.
	var disabled memory.PipelineHolder
	nilBuilds := 0
	nilBuild := func() *memory.Pipeline { nilBuilds++; return nil }
	if got := disabled.Get(nilBuild); got != nil || nilBuilds != 1 {
		t.Fatalf("nil build = %v builds=%d", got, nilBuilds)
	}
	if got := disabled.Get(nilBuild); got != nil || nilBuilds != 1 {
		t.Fatalf("nil result must be cached, builds=%d", nilBuilds)
	}

	// Idempotent, and nil-safe: Load calls Reset unconditionally.
	h.Reset()
	(*memory.PipelineHolder)(nil).Reset()
	if got := (*memory.PipelineHolder)(nil).Get(build); got != nil {
		t.Fatalf("Get on a nil holder = %v, want nil", got)
	}
}

// The prompt prefix this project serves to providers is
//
//	tools → system(agent prompt) → developer(skills catalog) → developer(memory instruction) → conversation
//
// in that stability order: the most volatile block (the memory instruction,
// whose bytes depend on the store's contents) must sit as late as possible so
// a change to it cannot invalidate blocks ahead of it. This golden pins the
// wrapper-chain order runner.Load composes (memory instruction outermost,
// skills catalog inside it, both injecting behind the system message) and the
// per-session byte stability every request of one session depends on.
func TestPromptPrefixBlockOrderStable(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()

	skillDir := filepath.Join(workspace, "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: demo\ndescription: A demo skill for ordering tests.\n---\n\nDemo body.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	inner := &instructionCaptureLLM{}
	sessions := newPromptStateStore(t)
	if err := sessions.Ensure(context.Background(), "prefix-order", "prefix-order"); err != nil {
		t.Fatal(err)
	}
	// Same composition order as runner.Load: skills catalog inside, memory
	// instruction outside it.
	wrapped := wrapMemoryInstructionLLM(
		wrapSkillCatalogLLM(inner, skill.AgentSkillRoots(home, workspace, safety.ProjectContext{}), workspace, sessions),
		workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)

	ctx := llm.WithAgentSessionID(context.Background(), "prefix-order")
	base := []llm.Message{
		llm.SystemMessage("fixed agent prompt"),
		llm.UserMessage(llm.Text("first turn")),
	}
	if _, err := wrapped.Execute(ctx, base, nil); err != nil {
		t.Fatal(err)
	}
	msgs := inner.messages
	if len(msgs) < 4 {
		t.Fatalf("expected system + skills + memory + conversation, got %d messages", len(msgs))
	}
	if msgs[0].Role != llm.RoleSystem {
		t.Fatalf("messages[0].Role=%s, want system", msgs[0].Role)
	}
	if msgs[1].Role != llm.RoleDeveloper || !strings.Contains(msgs[1].TextContent(), "demo") {
		t.Fatalf("messages[1] is not the skills catalog: role=%s text=%.80s", msgs[1].Role, msgs[1].TextContent())
	}
	if msgs[2].Role != llm.RoleDeveloper {
		t.Fatalf("messages[2].Role=%s, want developer (memory instruction)", msgs[2].Role)
	}
	if msgs[1].TextContent() == msgs[2].TextContent() {
		t.Fatal("skills catalog and memory instruction collapsed into one block")
	}
	if msgs[3].TextContent() != "first turn" {
		t.Fatalf("conversation displaced: messages[3]=%.80s", msgs[3].TextContent())
	}

	// The same session must render byte-identical prefix blocks on every
	// request: one changed byte invalidates tools, system, and every prior
	// turn on a prefix-caching provider.
	inner.messages = nil
	second := []llm.Message{
		llm.SystemMessage("fixed agent prompt"),
		llm.UserMessage(llm.Text("first turn")),
		llm.UserMessage(llm.Text("second turn")),
	}
	if _, err := wrapped.Execute(ctx, second, nil); err != nil {
		t.Fatal(err)
	}
	if len(inner.messages) < len(second)+2 {
		t.Fatalf("second render lost blocks: %d", len(inner.messages))
	}
	for i := 0; i < 3; i++ {
		a, _ := json.Marshal(msgs[i])
		b, _ := json.Marshal(inner.messages[i])
		if string(a) != string(b) {
			t.Fatalf("prefix block %d changed mid-session:\n%.200s\n%.200s", i, a, b)
		}
	}
}

// One-shot extraction calls are structurally 100% cache misses, so the amount
// of transcript a single stage-1 call may carry is bounded by an absolute
// budget rather than by the extraction model's context window: sizing it as a
// fraction of the window let a large-window model (GLM-5.3's 1,000,000) send a
// single 665,000-token, entirely uncacheable request.
func TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap(t *testing.T) {
	cfgFor := func(provider, model string) *appcfg.Root {
		return &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: provider, Model: model}),
			Agents: appcfg.AgentsSection{
				Definitions: map[string]appcfg.AgentDefinition{
					"main": {DefaultModel: "llm-1"},
				},
			},
		}
	}
	for _, tc := range []struct {
		name     string
		provider string
		model    string
	}{
		{"glm-5.3 (1M window)", "zhipuai", "glm-5.3"},
		{"glm-5.3-flash (1M window)", "zhipuai", "glm-5.3-flash"},
		{"unknown provider falls back to the cap", "not-a-provider", "not-a-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := memoryStage1RolloutTokenLimit(cfgFor(tc.provider, tc.model), "main", tc.model)
			if got > memory.Stage1RolloutAbsoluteCap {
				t.Fatalf("stage-1 rollout limit = %d, want <= %d", got, memory.Stage1RolloutAbsoluteCap)
			}
			if got < 1 {
				t.Fatalf("stage-1 rollout limit = %d, want a positive budget", got)
			}
		})
	}
	if memory.Stage1RolloutAbsoluteCap != 32_000 {
		t.Fatalf("Stage1RolloutAbsoluteCap = %d, want the 32k budget the plan specifies", memory.Stage1RolloutAbsoluteCap)
	}
}

// Background memory requests carry prompt prefixes that have nothing to do with
// the user's conversation. The provider's implicit cache is one shared resource
// per account, so firing them next to an in-flight turn is what puts two
// unrelated large prefixes in it at once — and the requests that came back with
// the session's prefix gone were the ones issued next to that traffic.
func TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet(t *testing.T) {
	var flight foregroundFlight
	inner := &instructionCaptureLLM{}
	gated := &backgroundMemoryLLM{inner: inner, idle: func() bool { return flight.idleFor(20 * time.Millisecond) }}

	flight.enter()
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(started)
		if _, err := gated.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("extract"))}, nil); err != nil {
			t.Error(err)
		}
		close(done)
	}()

	<-started
	select {
	case <-done:
		t.Fatal("a background memory request went out while a turn was in flight")
	case <-time.After(50 * time.Millisecond):
	}

	flight.leave()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a background memory request never went out after the turn finished")
	}
}

// A session that never goes quiet must not stop memory from ever being written.
func TestBackgroundMemoryRequestGivesUpWaitingEventually(t *testing.T) {
	inner := &instructionCaptureLLM{}
	gated := &backgroundMemoryLLM{inner: inner, idle: func() bool { return false }}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gated.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("extract"))}, nil); err != nil {
		t.Fatal(err)
	}
	if len(inner.messages) == 0 {
		t.Fatal("the request never went out")
	}
}

// ---- migrated from memory_workspace_test.go (tests for this file's production code) ----

// memory_workspace_test.go pins the runner mirror of the workspace-only
// consolidation entry: the same nil / disabled / pipeline-unavailable
// contract as ConsolidateMemoriesNow, and — when a pipeline can be built —
// the workspace pass runs instead of the full pipeline.

func TestConsolidateMemoryWorkspaceMirrorsTheNowContract(t *testing.T) {
	ctx := context.Background()

	// A nil runner is an error, never a silent success.
	var nilRunner *Runner
	if err := nilRunner.ConsolidateMemoryWorkspace(ctx); err == nil {
		t.Fatal("nil runner consolidated")
	}

	// Memories switched off is the feature's answer, verbatim.
	disabled := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{Features: appcfg.FeaturesSection{Memories: boolPtr(false)}})}
	if err := disabled.ConsolidateMemoryWorkspace(ctx); err != ErrMemoriesDisabled {
		t.Fatalf("disabled error = %v", err)
	}

	// A pipeline that cannot be built is an error the caller can report.
	unbuilt := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{})}
	if err := unbuilt.ConsolidateMemoryWorkspace(ctx); err == nil {
		t.Fatal("unbuildable pipeline reported success")
	}

	// With a real store and roots the workspace pass completes: an empty
	// workspace has nothing to consolidate, so the pass succeeds without a
	// consolidator — the wiring, not the LLM, is what this asserts.
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := filepath.Join(t.TempDir(), "workspace")
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	runner := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{})}
	runner.memPipeline.Get(func() *memory.Pipeline {
		return &memory.Pipeline{Store: memory.NewStore(db, "main"), Roots: roots, Cfg: &appcfg.Root{}}
	})
	if err := runner.ConsolidateMemoryWorkspace(ctx); err != nil {
		t.Fatalf("workspace consolidation failed: %v", err)
	}
}

// TestInstructionManifestFreezesWithTheInstruction pins the pair freeze: the
// manifest row lands in the same transaction as the instruction row, carries
// one entry per injected summary with the visible lines, and a second request
// of the same session re-reads the frozen pair instead of rewriting either.
func TestInstructionManifestFreezesWithTheInstruction(t *testing.T) {
	workspace := t.TempDir()
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	root := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: memoryTestProjectKey})
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("line one\nline two"), 0o600); err != nil {
		t.Fatal(err)
	}

	inner := &instructionCaptureLLM{}
	sessions := newPromptStateStore(t)
	if err := sessions.Ensure(context.Background(), "session-m", "session-m"); err != nil {
		t.Fatal(err)
	}
	wrapped := wrapMemoryInstructionLLM(inner, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	ctx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "session-m")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}

	variant := memoryInstructionVariantKey(memoryTestProjectKey, memory.InstructionOptionsFromConfig(memoryTestConfig()))
	key := sessionPromptStateMemoryInstruction + "|" + variant
	manifestKey := key + memory.MemoryInstructionManifestSuffix
	instruction, ok, err := sessions.SessionPromptState(ctx, "session-m", key)
	if err != nil || !ok {
		t.Fatalf("instruction not frozen: ok=%v err=%v", ok, err)
	}
	rows, err := sessions.ListSessionPromptStateByPrefix(ctx, "session-m", sessionPromptStateMemoryInstruction+"|")
	if err != nil {
		t.Fatal(err)
	}
	var manifestRow *state.SessionPromptStateRow
	for i := range rows {
		if rows[i].Key == manifestKey {
			manifestRow = &rows[i]
		}
	}
	if manifestRow == nil {
		t.Fatalf("no manifest row under %s: %+v", manifestKey, rows)
	}
	var manifest memory.InstructionManifest
	if err := json.Unmarshal([]byte(manifestRow.Value), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Entries) != 1 || manifest.Entries[0].Path != "memory_summary.md" || manifest.Entries[0].Kind != memory.RecallKindSummary {
		t.Fatalf("manifest entries wrong: %+v", manifest.Entries)
	}
	if manifest.Entries[0].Snapshot == nil || len(manifest.Entries[0].Snapshot.Lines) != 2 ||
		manifest.Entries[0].Snapshot.Lines[1].Number != 2 || manifest.Entries[0].Snapshot.Lines[1].Text != "line two" {
		t.Fatalf("manifest snapshot must hold the file's numbered lines: %+v", manifest.Entries[0].Snapshot)
	}
	if !strings.Contains(instruction, "1| line one") || !strings.Contains(instruction, "2| line two") {
		t.Fatalf("frozen instruction must carry the numbered lines:\n%s", instruction)
	}

	// The store changes underneath: the frozen pair must stay frozen.
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("rewritten"), 0o600); err != nil {
		t.Fatal(err)
	}
	inner.messages = nil
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi again"))}, nil); err != nil {
		t.Fatal(err)
	}
	again, ok, err := sessions.SessionPromptState(ctx, "session-m", key)
	if err != nil || !ok || again != instruction {
		t.Fatalf("frozen instruction changed: ok=%v err=%v", ok, err)
	}
	rows, err = sessions.ListSessionPromptStateByPrefix(ctx, "session-m", sessionPromptStateMemoryInstruction+"|")
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Key == manifestKey && rows[i].Value != manifestRow.Value {
			t.Fatalf("frozen manifest changed mid-session")
		}
	}
}

// TestInstructionManifestRefusedFreezeWritesNothing pins the transactional
// boundary: a session the store refuses to freeze for leaves neither row
// behind, so the next request re-renders both together.
func TestInstructionManifestRefusedFreezeWritesNothing(t *testing.T) {
	workspace := t.TempDir()
	inner := &instructionCaptureLLM{}
	sessions := newPromptStateStore(t)
	wrapped := wrapMemoryInstructionLLM(inner, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	ctx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "ghost-session")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := sessions.ListSessionPromptStateByPrefix(ctx, "ghost-session", sessionPromptStateMemoryInstruction+"|")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("a refused freeze must write neither row: %+v", rows)
	}
}

// TestInstructionManifestFreezesDedupedPendingBlock pins plan 591's render
// boundary on the real freeze path: the pending notes frozen with the
// instruction carry a duplicate rule once (the newest copy), the frozen
// manifest records exactly that note, and a later request on the same session
// re-reads the frozen instruction byte for byte.
func TestInstructionManifestFreezesDedupedPendingBlock(t *testing.T) {
	workspace := t.TempDir()
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	root := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: memoryTestProjectKey})
	notes := filepath.Join(root.MemoryRoot, "extensions", "ad_hoc", "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n- prefers concise updates"), 0o600); err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(notes, "2026-08-20T09-00-00-root-cause.md")
	newest := filepath.Join(notes, "2026-08-20T09-00-01-root-cause-again.md")
	// Same rule written twice: the second write differs only in CRLF and a
	// trailing newline, so it is the same canonical pending note.
	if err := os.WriteFile(older, []byte("# Root cause only\n\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newest, []byte("# Root cause only\r\n\r\nbody\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, base, base); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newest, base.Add(time.Minute), base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	inner := &instructionCaptureLLM{}
	sessions := newPromptStateStore(t)
	if err := sessions.Ensure(context.Background(), "session-dedupe", "session-dedupe"); err != nil {
		t.Fatal(err)
	}
	wrapped := wrapMemoryInstructionLLM(inner, workspace, memoryTestProjectKey, memoryTestConfig(), sessions, false)
	ctx := llm.WithAgentSessionID(WithQuerySource(context.Background(), "repl_main_thread"), "session-dedupe")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	first := inner.developerText()
	if !strings.Contains(first, "### extensions/ad_hoc/notes/2026-08-20T09-00-01-root-cause-again.md") {
		t.Fatalf("the newest pending note missing:\n%s", first)
	}
	if strings.Contains(first, "2026-08-20T09-00-00-root-cause.md") {
		t.Fatalf("the duplicate pending note reached the instruction:\n%s", first)
	}
	if count := strings.Count(first, "# Root cause only"); count != 1 {
		t.Fatalf("pending note body injected %d times, want once:\n%s", count, first)
	}

	variant := memoryInstructionVariantKey(memoryTestProjectKey, memory.InstructionOptionsFromConfig(memoryTestConfig()))
	key := sessionPromptStateMemoryInstruction + "|" + variant
	raw, ok, err := sessions.SessionPromptState(ctx, "session-dedupe", key+memory.MemoryInstructionManifestSuffix)
	if err != nil || !ok {
		t.Fatalf("manifest not frozen: ok=%v err=%v", ok, err)
	}
	var manifest memory.InstructionManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		t.Fatal(err)
	}
	noteEntries := 0
	for _, entry := range manifest.Entries {
		if entry.Kind != memory.RecallKindNote {
			continue
		}
		noteEntries++
		if entry.Path != "extensions/ad_hoc/notes/2026-08-20T09-00-01-root-cause-again.md" {
			t.Fatalf("manifest note entry = %q, want the newest copy", entry.Path)
		}
	}
	if noteEntries != 1 {
		t.Fatalf("manifest note entries = %d, want 1: %+v", noteEntries, manifest.Entries)
	}
	if strings.Contains(raw, "2026-08-20T09-00-00-root-cause.md") {
		t.Fatalf("the dropped duplicate reached the manifest: %s", raw)
	}

	inner.messages = nil
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi again"))}, nil); err != nil {
		t.Fatal(err)
	}
	if second := inner.developerText(); second != first {
		t.Fatalf("frozen instruction changed mid-session:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

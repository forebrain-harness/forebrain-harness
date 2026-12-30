package run

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func TestCodegraphPromptLLMInjectsInstructionWhenToolAvailable(t *testing.T) {
	inner := &captureLLM{}
	wrapped := wrapCodegraphPromptLLM(inner)

	_, err := wrapped.Execute(context.Background(), []llm.Message{
		llm.SystemMessage("base system"),
		llm.UserMessage(llm.Text("inspect the repo")),
	}, []*llm.Tool{
		testTool(t, codegraphExploreToolName),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := inner.messages[0].TextContent()
	if !strings.Contains(got, "base system") || !strings.Contains(got, codegraphExploreToolName) {
		t.Fatalf("system prompt missing codegraph instruction: %q", got)
	}
}

func TestCodegraphPromptLLMLeavesMessagesUntouchedWhenToolMissing(t *testing.T) {
	inner := &captureLLM{}
	wrapped := wrapCodegraphPromptLLM(inner)

	_, err := wrapped.Execute(context.Background(), []llm.Message{
		llm.SystemMessage("base system"),
		llm.UserMessage(llm.Text("inspect the repo")),
	}, []*llm.Tool{
		testTool(t, "web_search"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := inner.messages[0].TextContent(); got != "base system" {
		t.Fatalf("system prompt mutated unexpectedly: %q", got)
	}
}

// testTool builds a trivial tool for tests that only care about a tool's name.
func testTool(t *testing.T, name string) *llm.Tool {
	t.Helper()
	tool, err := llm.NewTool(name, "test tool", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool(%q): %v", name, err)
	}
	return tool
}

// streamOverflowLLM reproduces the provider behaviour from the reported bug: the
// openai-go SSE layer surfaces an overflow as a plain fmt.Errorf carrying the
// raw error frame, with no typed API error and no limit number anywhere in it.
type streamOverflowLLM struct {
	limit    int
	calls    int
	accepted []int
}

func (m *streamOverflowLLM) Execute(_ context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.calls++
	size := llm.EstimateRequestTokens(llm.DefaultEstimator(), messages, tools)
	if size > m.limit {
		return nil, fmt.Errorf(
			`received error while streaming: {"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model. Please adjust your input and try again.","param":"input"}`,
		)
	}
	m.accepted = append(m.accepted, size)
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answered")})
	// Report a prompt size well above the local estimate, as a real tokenizer
	// does for CJK text and dense tool output.
	return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: size * 2, OutputTokens: 12}}, nil
}

func overflowTestHistory(pairs int) []llm.Message {
	msgs := []llm.Message{llm.SystemMessage("system prompt"), llm.UserMessage(llm.Text("find the root cause"))}
	for i := range pairs {
		id := fmt.Sprintf("call_%d", i)
		msgs = append(msgs, llm.AssistantMessage(nil, llm.ToolCall{
			ID: id, Type: "function",
			Function: llm.FunctionCall{Name: "Bash", Arguments: `{"command":"grep -R pattern ."}`},
		}))
		msgs = append(msgs, llm.ToolResultMessage(id, llm.Text(strings.Repeat("match line\n", 60))))
	}
	return msgs
}

// A typed stream error event carrying context_length_exceeded must go straight
// to compaction even when network_retry_max > 0 — never burn a silent
// non-streaming fallback or network retry on it.
func TestTypedStreamOverflowPassesToCompactionWithoutNetworkBudget(t *testing.T) {
	llm.ResetObservedForTest()
	history := overflowTestHistory(40)
	limit := llm.EstimateMessages(history) / 3
	var calls int
	var nonStreaming int
	inner := llmExecFunc(func(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
		calls++
		if llm.NonStreamingRequestFrom(ctx) {
			nonStreaming++
		}
		if llm.EstimateRequestTokens(llm.DefaultEstimator(), msgs, tools) > limit {
			return nil, &llm.APIError{
				StatusCode: 0,
				Type:       "invalid_request_error",
				Code:       "context_length_exceeded",
				Message:    "Your input exceeds the context window of this model.",
			}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answered")})
		return &llm.Result{Message: &msg}, nil
	})
	compacted := 0
	deps := &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return "openai", "gpt-5.1-codex" },
		TryCompact: func(_ context.Context, msgs []llm.Message, _ []*llm.Tool, _ bool, _ int) ([]llm.Message, bool, error) {
			compacted++
			return []llm.Message{
				llm.SystemMessage("system prompt"),
				msgs[len(msgs)-1],
			}, true, nil
		},
	}
	wrapped := WrapRecoverableLLM(inner, nil, deps, 3, 0)
	ctx := toolpkg.WithRunID(context.Background(), "run-typed-overflow")
	ctx = withCompactionAdoptionSink(ctx, &compactionAdoptionSink{})
	res, err := wrapped.Execute(ctx, history, nil)
	if err != nil || res == nil || res.Message.TextContent() != "answered" {
		t.Fatalf("Execute = (%+v, %v), want recovered answer", res, err)
	}
	if compacted != 1 || calls != 2 || nonStreaming != 0 {
		t.Fatalf("compacted=%d calls=%d nonStreaming=%d, want 1 compaction, 2 streaming calls, 0 silent non-streaming fallbacks", compacted, calls, nonStreaming)
	}
}

type llmExecFunc func(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error)

func (f llmExecFunc) Execute(ctx context.Context, m []llm.Message, t []*llm.Tool) (*llm.Result, error) {
	return f(ctx, m, t)
}

// TestStreamingOverflowRecoversAndContinues is the regression test for the
// reported bug: a context_length_exceeded arriving mid-run must compact and let
// the turn continue, not surface the provider error and end the turn.
func TestStreamingOverflowRecoversAndContinues(t *testing.T) {
	llm.ResetObservedForTest()
	history := overflowTestHistory(40)
	inner := &streamOverflowLLM{limit: llm.EstimateMessages(history) / 3}

	compacted := 0
	var reactive []bool
	deps := &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return "openai", "gpt-5.1-codex" },
		TryCompact: func(_ context.Context, msgs []llm.Message, _ []*llm.Tool, isReactive bool, occupancy int) ([]llm.Message, bool, error) {
			compacted++
			reactive = append(reactive, isReactive)
			// Stand in for the real replacement checkpoint: system prefix, the
			// user's request, and one summary turn.
			return []llm.Message{
				llm.SystemMessage("system prompt"),
				llm.UserMessage(llm.Text("find the root cause")),
				llm.UserMessage(llm.Text("summary of prior work")),
			}, true, nil
		},
	}
	wrapped := WrapRecoverableLLM(inner, nil, deps, 0, 0)

	ctx := toolpkg.WithRunID(context.Background(), "run-overflow")
	// A run-scoped call compacts only when something will adopt the
	// replacement, so this one carries an adoption sink the way the
	// orchestration loop installs one.
	ctx = withCompactionAdoptionSink(ctx, &compactionAdoptionSink{})
	res, err := wrapped.Execute(ctx, history, nil)
	if err != nil {
		t.Fatalf("overflow was not recovered: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answered" {
		t.Fatalf("result=%+v", res)
	}
	if compacted != 1 {
		t.Fatalf("compactions=%d want 1", compacted)
	}
	if len(reactive) != 1 || !reactive[0] {
		t.Fatalf("the overflow compaction must be requested as reactive, got %v", reactive)
	}
}

// The reactive compaction a provider overflow forces must keep the steers
// riding on the call out of its checkpoint, exactly like the proactive one.
func TestOverflowCompactionKeepsProvisionalSteersOutOfTheCheckpoint(t *testing.T) {
	llm.ResetObservedForTest()
	history := append(overflowTestHistory(40), llm.UserMessage(llm.Text("steer riding on the call")))
	inner := &streamOverflowLLM{limit: llm.EstimateMessages(history) / 3}
	var compactedInput []llm.Message
	deps := &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return "openai", "gpt-5.1-codex" },
		TryCompact: func(_ context.Context, msgs []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compactedInput = append([]llm.Message(nil), msgs...)
			return []llm.Message{
				llm.SystemMessage("system prompt"),
				llm.UserMessage(llm.Text("summary of prior work")),
			}, true, nil
		},
	}
	adoption := &compactionAdoptionSink{}
	ctx := withCompactionAdoptionSink(toolpkg.WithRunID(context.Background(), "run-overflow-steer"), adoption)
	ctx = withProvisionalTail(ctx, ctx, len(history), 1)
	if _, err := WrapRecoverableLLM(inner, nil, deps, 0, 0).Execute(ctx, history, nil); err != nil {
		t.Fatalf("overflow was not recovered: %v", err)
	}
	if len(compactedInput) != len(history)-1 {
		t.Fatalf("compaction saw %d messages, want the %d before the steer", len(compactedInput), len(history)-1)
	}
	replaced, ok := adoption.take()
	if !ok || replaced[len(replaced)-1].TextContent() != "steer riding on the call" {
		t.Fatalf("the request after the checkpoint must still end with the steer, got %v", roles(replaced))
	}
}

// TestOverflowTeachesWindowSoNextRunCompactsProactively asserts the learning
// loop: after one rejection, the same history must be compacted *before* being
// sent rather than rejected again.
func TestOverflowTeachesWindowSoNextRunCompactsProactively(t *testing.T) {
	llm.ResetObservedForTest()
	history := overflowTestHistory(40)
	realLimit := llm.EstimateMessages(history) / 3
	inner := &streamOverflowLLM{limit: realLimit}

	// The catalog claims a window far larger than the truth, so the proactive
	// threshold cannot fire on the catalog value alone.
	snapshot := json.RawMessage(`{"effective_input_tokens":1000000}`)
	compactCalls := 0
	deps := &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return "openai", "wrong-catalog-model" },
		TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
			compactCalls++
			return []llm.Message{
				llm.SystemMessage("system prompt"),
				llm.UserMessage(llm.Text("find the root cause")),
				llm.UserMessage(llm.Text("summary of prior work")),
			}, true, nil
		},
	}
	wrapped := WrapRecoverableLLM(
		inner,
		func(context.Context) (json.RawMessage, bool) { return snapshot, true },
		deps, 0, 0,
	)

	// A run-scoped call compacts only when something will adopt the
	// replacement, so each run here carries an adoption sink the way the
	// orchestration loop installs one.
	// First run: rejected once, recovered reactively.
	if _, err := wrapped.Execute(withCompactionAdoptionSink(toolpkg.WithRunID(context.Background(), "run-1"), &compactionAdoptionSink{}), history, nil); err != nil {
		t.Fatalf("first run: %v", err)
	}
	firstRunCalls := inner.calls
	if firstRunCalls != 2 {
		t.Fatalf("first run provider calls=%d want 2 (reject + retry)", firstRunCalls)
	}

	// Second run with the same oversized history: the learned ceiling must make
	// the threshold fire before the call, so the provider is never rejected again.
	if _, err := wrapped.Execute(withCompactionAdoptionSink(toolpkg.WithRunID(context.Background(), "run-2"), &compactionAdoptionSink{}), history, nil); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := inner.calls - firstRunCalls; got != 1 {
		t.Fatalf("second run provider calls=%d want 1 (no rejection); the window was not learned", got)
	}
	if compactCalls != 2 {
		t.Fatalf("compactCalls=%d want 2 (one reactive, one proactive)", compactCalls)
	}
}

// TestOverflowWithoutRecoveryStillReportsProviderError guards against masking a
// genuine failure: if compaction cannot produce a checkpoint, the caller must
// still see the provider error.
func TestOverflowWithoutRecoveryStillReportsProviderError(t *testing.T) {
	llm.ResetObservedForTest()
	history := overflowTestHistory(10)
	inner := &streamOverflowLLM{limit: 1}
	attempted := 0
	wrapped := WrapRecoverableLLM(
		inner,
		nil,
		&CompactChainDeps{
			ActiveModel: func(context.Context) (string, string) { return "openai", "m" },
			TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
				attempted++
				return nil, false, errors.New("compact backend down")
			},
		}, 0, 0,
	)
	// A run-scoped call compacts only when something will adopt the
	// replacement, so this one carries an adoption sink the way the
	// orchestration loop installs one.
	_, err := wrapped.Execute(withCompactionAdoptionSink(toolpkg.WithRunID(context.Background(), "run-fail"), &compactionAdoptionSink{}), history, nil)
	if err == nil || !strings.Contains(err.Error(), "context_length_exceeded") {
		t.Fatalf("err=%v want the provider overflow error", err)
	}
	if attempted != 1 {
		t.Fatalf("compaction attempts=%d want 1", attempted)
	}
}

func TestToolSchemasCountTowardOccupancy(t *testing.T) {
	type bigToolInput struct {
		// Description repeated to inflate the schema token count.
		Command string `json:"command" jsonschema_description:"the shell command to execute. this description is intentionally long to push the schema token estimate above the compaction threshold for the test"`
	}
	tool, err := llm.NewTool("Bash", strings.Repeat("run a shell command. ", 60), func(_ context.Context, _ *bigToolInput) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := llm.EstimateToolsWith(llm.DefaultEstimator(), []*llm.Tool{tool}); got < 300 {
		t.Fatalf("tool schema tokens=%d; schemas must count toward occupancy", got)
	}
	schemaTokens := llm.EstimateToolsWith(llm.DefaultEstimator(), []*llm.Tool{tool})
	// modelLimit is chosen so the schema alone exceeds 90% of the window,
	// but the tiny message alone does not.
	modelLimit := int(float64(schemaTokens) * 1.05)
	msgs := []llm.Message{llm.UserMessage(llm.Text("hi"))}
	if shouldCompactMessages(context.Background(), msgs, modelLimit, nil, nil, "", "") {
		t.Fatal("tiny history without tools must not trigger compaction")
	}
	if !shouldCompactMessages(context.Background(), msgs, modelLimit, nil, []*llm.Tool{tool}, "", "") {
		t.Fatalf("tool schema (%d tokens) must push occupancy over the threshold (limit=%d)", schemaTokens, modelLimit)
	}
}

func TestMergeAgentResultsCombinesTextAndUsage(t *testing.T) {
	a := &agent.Result{
		Parts:   []llm.ContentPart{llm.Text("a")},
		Summary: &agent.RunSummary{},
	}
	a.Summary.Usage.InputTokens = 1
	b := &agent.Result{
		Parts:   []llm.ContentPart{llm.Text("b")},
		Summary: &agent.RunSummary{},
	}
	b.Summary.Usage.OutputTokens = 2
	got := mergeAgentResults(a, b)
	if got.TextContent() != "a\nb" {
		t.Fatalf("text=%q", got.TextContent())
	}
	if got.Summary.Usage.InputTokens != 1 || got.Summary.Usage.OutputTokens != 2 {
		t.Fatalf("usage=%+v", got.Summary.Usage)
	}
}

func TestQuerySourceForRun(t *testing.T) {
	tests := []struct {
		name string
		in   Options
		want string
	}{
		{
			name: "default interactive",
			in:   Options{HC: hook.HookContext{Trigger: "user", Channel: "tui"}},
			want: "repl_main_thread",
		},
		{
			name: "sdk channel",
			in:   Options{HC: hook.HookContext{Trigger: "user", Channel: "sdk"}},
			want: "sdk",
		},
		{
			name: "child run",
			in:   Options{ParentRunID: "run-parent", HC: hook.HookContext{Trigger: "user"}},
			want: "agent:default",
		},
		{
			name: "fork subagent channel",
			in: Options{
				AgBase: toolpkg.WithForkChild(context.Background(), true),
				HC:     hook.HookContext{Trigger: "subagent_run", Channel: "subagent_fork"},
			},
			want: "agent:builtin:fork",
		},
		{
			name: "typed subagent channel",
			in: Options{
				AgBase: toolpkg.WithSubagentDefinitionSource(toolpkg.WithSubagentType(context.Background(), "verification"), "built-in"),
				HC:     hook.HookContext{Trigger: "subagent_run", Channel: "subagent_typed"},
			},
			want: "agent:builtin:verification",
		},
		{
			name: "custom typed subagent channel",
			in: Options{
				AgBase: toolpkg.WithSubagentDefinitionSource(toolpkg.WithSubagentType(context.Background(), "test-runner"), "user"),
				HC:     hook.HookContext{Trigger: "subagent_run", Channel: "subagent_typed"},
			},
			want: "agent:custom",
		},
		{
			name: "compact trigger",
			in:   Options{HC: hook.HookContext{Trigger: "compact"}},
			want: "compact",
		},
		{
			name: "hook trigger",
			in:   Options{HC: hook.HookContext{Trigger: "post_hook"}},
			want: "hook_agent",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := querySourceForRun(tt.in); got != tt.want {
				t.Fatalf("querySourceForRun()=%q want %q", got, tt.want)
			}
		})
	}
}

func TestPersistRunUsageFromErrorStoresWrappedUsage(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, t.TempDir()+"/state.db")
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	rt := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "sid")
	rr, err := rt.CreateRun(ctx, "sid", "review")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	PersistRunUsageFromError(rt, rr.ID, llm.WrapErrorWithUsageForTest(errors.New("blank"), &llm.Usage{
		InputTokens:  123,
		OutputTokens: 45,
	}))

	rn, err := rt.GetRun(ctx, rr.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.UsagePromptTokens != 123 || rn.UsageCompletionTokens != 45 {
		t.Fatalf("unexpected usage persisted: %+v", rn)
	}
}

func TestRunPassesCurrentRunIDToPreHooks(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, t.TempDir()+"/state.db")
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	rt := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "s1")
	runner := newLoadedRunnerForSupervisorTest(t, &supervisorScriptLLM{reply: "done"})
	pipe := hook.NewAgentPipeline()
	var hookRunID string
	pipe.Add("context", func(_ context.Context, phase string, hc hook.HookContext, text string) (hook.PreHookResult, error) {
		if phase != "pre" {
			t.Fatalf("phase=%q want pre", phase)
		}
		hookRunID = strings.TrimSpace(hc.RunID)
		return hook.PreHookResult{Text: text}, nil
	})

	var runID string
	res, _, err := Run(Options{
		RunRT:    rt,
		Runner:   runner,
		Hooks:    pipe,
		AgBase:   context.Background(),
		HC:       hook.HookContext{SessionID: "s1", Trigger: "user"},
		Input:    "remember context",
		RunIDOut: &runID,
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if res == nil || res.TextContent() != "done" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if runID == "" {
		t.Fatalf("expected run id")
	}
	if hookRunID != runID {
		t.Fatalf("hook run id=%q want %q", hookRunID, runID)
	}
}

type supervisorScriptLLM struct {
	reply string
}

func (s *supervisorScriptLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	reply := strings.TrimSpace(s.reply)
	if reply == "" {
		reply = "ok"
	}
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text(reply)}}}, nil
}

type supervisorScriptedLLM struct {
	results []*llm.Result
	errs    []error
	callIdx int
}

func (s *supervisorScriptedLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	idx := s.callIdx
	s.callIdx++
	if idx >= len(s.results) {
		idx = len(s.results) - 1
	}
	return s.results[idx], s.errs[idx]
}

func supervisorToolCallResult(toolName, callID string, usage *llm.Usage) *llm.Result {
	msg := llm.AssistantMessage(nil, llm.ToolCall{
		ID:   callID,
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      toolName,
			Arguments: `{}`,
		},
	})
	return &llm.Result{Message: &msg, Usage: usage}
}

func supervisorTextResult(text string, usage *llm.Usage) *llm.Result {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	return &llm.Result{Message: &msg, Usage: usage}
}

func newLoadedRunnerForSupervisorTest(t *testing.T, script llm.LLM) *Runner {
	t.Helper()
	a, err := agent.New(script, "main", "desc")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	r := &Runner{Deps: (&Deps{Home: t.TempDir(), AgentName: "main"}).WithConfig(&appcfg.Root{Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {},
	}}})}
	setUnexportedRunnerFieldForSupervisorTest(t, r, "main", a)
	setUnexportedRunnerFieldForSupervisorTest(t, r, "mainCfg", AgentConfigYAML{Description: "desc"})
	return r
}

func newLoadedRunnerWithAgentForSupervisorTest(t *testing.T, a *agent.Agent) *Runner {
	t.Helper()
	r := &Runner{Deps: (&Deps{Home: t.TempDir(), AgentName: "main"}).WithConfig(&appcfg.Root{Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {},
	}}})}
	setUnexportedRunnerFieldForSupervisorTest(t, r, "main", a)
	setUnexportedRunnerFieldForSupervisorTest(t, r, "mainCfg", AgentConfigYAML{Description: "desc"})
	return r
}

func setUnexportedRunnerFieldForSupervisorTest(t *testing.T, r *Runner, name string, value any) {
	t.Helper()
	field := reflect.ValueOf(r).Elem().FieldByName(name)
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

func TestRunPersistsWholeLoopUsageOnSuccess(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, t.TempDir()+"/state.db")
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	rt := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "sid")
	script := &supervisorScriptedLLM{
		results: []*llm.Result{
			supervisorToolCallResult("echo_tool", "call-1", &llm.Usage{InputTokens: 10, OutputTokens: 3}),
			supervisorTextResult("done", &llm.Usage{InputTokens: 7, OutputTokens: 4}),
		},
		errs: []error{nil, nil},
	}
	main, err := agent.New(WrapUsageAccountingLLMForTest(script), "main", "desc")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	tool, err := llm.NewTool("echo_tool", "echo", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	if err := main.AddTool(tool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}
	runner := newLoadedRunnerWithAgentForSupervisorTest(t, main)
	pipe := hook.NewAgentPipeline()

	var runID string
	res, _, err := Run(Options{
		RunRT:    rt,
		Runner:   runner,
		Hooks:    pipe,
		AgBase:   context.Background(),
		HC:       hook.HookContext{SessionID: "sid", Trigger: "user"},
		Input:    "review",
		RunIDOut: &runID,
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if res == nil || res.Summary == nil {
		t.Fatalf("expected summary, got %+v", res)
	}
	if res.Summary.Usage.InputTokens != 17 || res.Summary.Usage.OutputTokens != 7 {
		t.Fatalf("summary usage = %+v, want input=17 output=7", res.Summary.Usage)
	}

	rn, err := rt.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.UsagePromptTokens != 17 || rn.UsageCompletionTokens != 7 {
		t.Fatalf("persisted usage = %d/%d, want 17/7", rn.UsagePromptTokens, rn.UsageCompletionTokens)
	}
	if rn.Status != state.RunStatusDone {
		t.Fatalf("status = %s, want %s", rn.Status, state.RunStatusDone)
	}
}

func TestRunPersistsWholeLoopUsageOnFailure(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, t.TempDir()+"/state.db")
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	rt := &state.RunStore{DB: db}
	ensureRunSessions(t, db, "sid")
	script := &supervisorScriptedLLM{
		results: []*llm.Result{
			supervisorToolCallResult("echo_tool", "call-1", &llm.Usage{InputTokens: 10, OutputTokens: 3}),
			nil,
		},
		errs: []error{
			nil,
			llm.WrapErrorWithUsageForTest(errors.New("boom"), &llm.Usage{InputTokens: 7, OutputTokens: 4}),
		},
	}
	main, err := agent.New(WrapUsageAccountingLLMForTest(script), "main", "desc")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	tool, err := llm.NewTool("echo_tool", "echo", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	if err := main.AddTool(tool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}
	runner := newLoadedRunnerWithAgentForSupervisorTest(t, main)
	pipe := hook.NewAgentPipeline()

	var runID string
	_, _, err = Run(Options{
		RunRT:    rt,
		Runner:   runner,
		Hooks:    pipe,
		AgBase:   context.Background(),
		HC:       hook.HookContext{SessionID: "sid", Trigger: "user"},
		Input:    "review",
		RunIDOut: &runID,
	})
	if err == nil {
		t.Fatal("expected run error")
	}

	rn, err := rt.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.UsagePromptTokens != 17 || rn.UsageCompletionTokens != 7 {
		t.Fatalf("persisted usage = %d/%d, want 17/7", rn.UsagePromptTokens, rn.UsageCompletionTokens)
	}
	if rn.Status != state.RunStatusFailed {
		t.Fatalf("status = %s, want %s", rn.Status, state.RunStatusFailed)
	}
}

type coordinatedExecutionProductPathLLM struct {
	mu          sync.Mutex
	calls       int
	toolsByCall [][]string
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (m *coordinatedExecutionProductPathLLM) Execute(_ context.Context, _ []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool != nil {
			names = append(names, tool.Name())
		}
	}
	m.toolsByCall = append(m.toolsByCall, names)
	m.calls++
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{
				ID:   "call-todo",
				Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{
					Name:      "session_todo",
					Arguments: `{"action":"set","items":[{"id":"1","content":"Inspect code","status":"in_progress"}]}`,
				},
			},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

func TestCoordinatedExecutionProductPathPreservesToolOrchestration(t *testing.T) {
	home := t.TempDir()
	st := toolpkg.NewState(home)
	var planEvents int
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventPlanUpdated && evt.PlanUpdate != nil {
			planEvents++
		}
	})

	mainAgent, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := toolpkg.RegisterDefaultTools(mainAgent, st, &toolpkg.AgentToolRuntime{
		Home: home,
		Cfg:  &appcfg.Root{},
	}); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}
	tools := debuglogToolsView(mainAgent)
	if len(tools) == 0 {
		t.Fatal("expected registered tools")
	}

	inner := &coordinatedExecutionProductPathLLM{}
	runner := &Runner{Deps: (&Deps{Home: home}).WithConfig(&appcfg.Root{}), tools: st}
	wrapped := runner.wrapExecutionLLM(inner, true)
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	ctx = toolpkg.WithMode(ctx, "agent")
	ctx = WithQuerySource(ctx, "repl_main_thread")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("inspect and update code"))}, tools)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if planEvents == 0 {
		t.Fatal("expected plan_updated event from session_todo in product wrapper chain")
	}
	if len(inner.toolsByCall) == 0 || !containsString(inner.toolsByCall[0], "session_todo") {
		t.Fatalf("expected session_todo always visible in agent mode, got %#v", inner.toolsByCall)
	}
	if got := strings.Join(inner.toolsByCall[0], ","); strings.Contains(got, "mcp__") {
		t.Fatalf("agent mode should not expose unrelated MCP tools, got %q", got)
	}
}

// rosterToolsRecordingLLM records the tool names one request carried and
// answers with plain text, so the tool loop ends after a single call.
type rosterToolsRecordingLLM struct {
	names []string
}

func (m *rosterToolsRecordingLLM) Execute(_ context.Context, _ []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool != nil {
			names = append(names, tool.Name())
		}
	}
	m.names = names
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// rosterFixture assembles the product wiring this file's roster-visibility
// tests need: a state store with a model table, one session, and a runner
// whose wrapExecutionLLM is the real one (no hand-set predicates).
func rosterFixture(t *testing.T) (*Runner, *state.LLMModelStore, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	home := t.TempDir()
	runner := &Runner{Deps: (&Deps{Home: home, SessionStore: store}).WithConfig(subagentsEnabledConfig()), tools: toolpkg.NewState(home)}
	return runner, &state.LLMModelStore{DB: db}, db
}

// rosterRequestTools registers the subagent family on a fresh agent, wraps the
// recording LLM through the runner's real wrapExecutionLLM, and answers with
// the tool names the single request carried.
func rosterRequestTools(t *testing.T, runner *Runner, ctx context.Context) []string {
	t.Helper()
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := RegisterSubagentTool(a, runner.subagentFactory()); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	tools := debuglogToolsView(a)
	for _, tool := range tools {
		if tool.Name() == "list_usable_models" {
			goto registered
		}
	}
	t.Fatal("the subagent family must register list_usable_models for this test to mean anything")
registered:
	inner := &rosterToolsRecordingLLM{}
	wrapped := runner.wrapExecutionLLM(inner, true)
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return inner.names
}

// TestToolOrchestrationOmitsListUsableModelsWhenTheRosterIsEmpty pins the tool
// table the request actually carries (plans/309): list_usable_models is
// registered with the dispatch family, but it rides a request only while the
// roster it would list is non-empty — the model is never offered a tool whose
// only outcome would be an empty-roster refusal.
func TestToolOrchestrationOmitsListUsableModelsWhenTheRosterIsEmpty(t *testing.T) {
	runner, models, _ := rosterFixture(t)
	ctx0 := context.Background()
	if _, err := models.Create(ctx0, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://roster.test/v1", APIPath: "/chat/completions",
		APIKey: "k", SubagentAllowed: false,
	}); err != nil {
		t.Fatalf("create model row: %v", err)
	}
	names := rosterRequestTools(t, runner, llm.WithAgentSessionID(ctx0, "session-1"))
	if containsString(names, "list_usable_models") {
		t.Fatalf("list_usable_models rode the request with an empty roster: %v", names)
	}
	if !containsString(names, "subagent_run") {
		t.Fatalf("the dispatch tools must stay offered; got %v", names)
	}
}

// A pickable row (switch on, credentialed) keeps the tool offered — the
// tightening must never swallow the tool's legitimate case.
func TestToolOrchestrationKeepsListUsableModelsWhenARowIsPickable(t *testing.T) {
	runner, models, _ := rosterFixture(t)
	ctx0 := context.Background()
	if _, err := models.Create(ctx0, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://roster.test/v1", APIPath: "/chat/completions",
		APIKey: "k", SubagentAllowed: true,
	}); err != nil {
		t.Fatalf("create model row: %v", err)
	}
	names := rosterRequestTools(t, runner, llm.WithAgentSessionID(ctx0, "session-1"))
	if !containsString(names, "list_usable_models") {
		t.Fatalf("list_usable_models must ride the request while a row is pickable; got %v", names)
	}
}

// A handed-off row is part of usableModels' answer (the plan approval took the
// model over), so the tool stays offered even though the row's switch is off.
func TestToolOrchestrationKeepsListUsableModelsForAHandedOffRow(t *testing.T) {
	runner, models, _ := rosterFixture(t)
	ctx0 := context.Background()
	row, err := models.Create(ctx0, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://roster.test/v1", APIPath: "/chat/completions",
		APIKey: "k", SubagentAllowed: false,
	})
	if err != nil {
		t.Fatalf("create model row: %v", err)
	}
	if _, err := state.HandOffPlan(runner.StateRoot(), "session-1", state.ModeAgent, state.PlanHandOff{
		ModelID: row.ID, Provider: "zhipuai", Model: "glm-5.3",
	}); err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	names := rosterRequestTools(t, runner, llm.WithAgentSessionID(ctx0, "session-1"))
	if !containsString(names, "list_usable_models") {
		t.Fatalf("a handed-off row keeps list_usable_models offered; got %v", names)
	}
}

// The conversation's current row is part of usableModels' answer (the user
// picked it for this conversation themselves), so the tool stays offered even
// though the row's switch is off.
func TestToolOrchestrationKeepsListUsableModelsForTheCurrentRow(t *testing.T) {
	runner, models, _ := rosterFixture(t)
	ctx0 := context.Background()
	row, err := models.Create(ctx0, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://roster.test/v1", APIPath: "/chat/completions",
		APIKey: "k", SubagentAllowed: false,
	})
	if err != nil {
		t.Fatalf("create model row: %v", err)
	}
	ctx0 = WithSessionModelSelection(ctx0, PrimaryModelState{ModelID: row.ID, Provider: "zhipuai", Model: "glm-5.3"})
	names := rosterRequestTools(t, runner, llm.WithAgentSessionID(ctx0, "session-1"))
	if !containsString(names, "list_usable_models") {
		t.Fatalf("the conversation's current row keeps list_usable_models offered; got %v", names)
	}
}

// A failed model-table query keeps the tool offered: a broken store must not
// silently rewrite the tool table (fail-open, the old behavior).
func TestToolOrchestrationKeepsListUsableModelsWhenTheModelStoreFails(t *testing.T) {
	runner, _, db := rosterFixture(t)
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	names := rosterRequestTools(t, runner, llm.WithAgentSessionID(context.Background(), "session-1"))
	if !containsString(names, "list_usable_models") {
		t.Fatalf("a failed model-table query must keep list_usable_models offered; got %v", names)
	}
}

// Inside a subagent run with an empty roster the tool is not offered either —
// the same tightening the primary context gets (before, it was visible there
// and its call was only ever refused by the guard).
func TestToolOrchestrationOmitsListUsableModelsInsideASubagentRunWithEmptyRoster(t *testing.T) {
	runner, models, _ := rosterFixture(t)
	ctx0 := context.Background()
	if _, err := models.Create(ctx0, state.LLMModel{
		Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://roster.test/v1", APIPath: "/chat/completions",
		APIKey: "k", SubagentAllowed: false,
	}); err != nil {
		t.Fatalf("create model row: %v", err)
	}
	ctx := toolpkg.WithSubagentRun(llm.WithAgentSessionID(ctx0, "session-1"), true)
	names := rosterRequestTools(t, runner, ctx)
	if containsString(names, "list_usable_models") {
		t.Fatalf("list_usable_models must not ride a subagent's request with an empty roster: %v", names)
	}
}

// The product wiring must install the predicate: a missing installation would
// silently degrade to the tool being offered unconditionally again.
func TestWrapExecutionLLMWiresTheRosterPredicate(t *testing.T) {
	runner, _, _ := rosterFixture(t)
	wrapped := runner.wrapExecutionLLM(&rosterToolsRecordingLLM{}, true)
	o, ok := wrapped.(*toolOrchestrationLLM)
	if !ok {
		t.Fatalf("wrapExecutionLLM returned %T, want *toolOrchestrationLLM", wrapped)
	}
	if o.listUsableModelsOffered == nil {
		t.Fatal("wrapExecutionLLM must wire listUsableModelsOffered")
	}
}

func TestExitPlanModeActionHookAlwaysRequiresApprovalDespiteAllowRule(t *testing.T) {
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")

	payload := map[string]any{"session_id": "session-1", "force_tool_approval": true}
	permissionsStore := safety.NewStore()
	permissionsStore.AddRule(safety.SourceSession, safety.BehaviorAllow, safety.PermissionRuleValue{ToolName: "exit_plan_mode", SessionID: "session-1"})
	r := &Runner{Deps: &Deps{Actions: &state.ActionService{DB: db}}, permRuntime: safety.NewRuntimeWithStore(permissionsStore)}
	id, pending, err := r.actionHook(ctx, "exit_plan_mode", payload)
	if err != nil {
		t.Fatalf("actionHook: %v", err)
	}
	if !pending || id == "" {
		t.Fatalf("exit must create a pending action: id=%q pending=%v", id, pending)
	}
	action, err := r.Actions.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get pending action: %v", err)
	}
	if action.Kind != "exit_plan_mode" || action.Status != state.ActionPending {
		t.Fatalf("created action=%+v", action)
	}
}

func TestExitPlanModeActionHookAlwaysRequiresApprovalUnderYOLO(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")

	r := &Runner{Deps: &Deps{Actions: &state.ActionService{DB: db}}, permRuntime: safety.NewRuntimeWithStore(safety.NewStore())}
	id, pending, err := r.actionHook(ctx, "exit_plan_mode", map[string]any{"session_id": "session-1", "force_tool_approval": true})
	if err != nil {
		t.Fatalf("actionHook: %v", err)
	}
	if !pending || id == "" {
		t.Fatalf("YOLO must not answer for exit_plan_mode: id=%q pending=%v", id, pending)
	}
	action, err := r.Actions.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get pending action: %v", err)
	}
	if action.Kind != "exit_plan_mode" || action.Status != state.ActionPending {
		t.Fatalf("created action=%+v", action)
	}
}

// A machine without a sandbox runs every conversation in full access, and that
// is still not a licence to skip what a person decides: leaving plan mode stays
// a question (owner 2026-10-31, plan 215 §3.3). The YOLO twin above is the same
// rule from the other direction.
func TestExitPlanModeActionHookAlwaysRequiresApprovalWithoutASandbox(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")

	r := &Runner{Deps: &Deps{Actions: &state.ActionService{DB: db}}, permRuntime: safety.NewRuntimeWithStore(safety.NewStore())}
	id, pending, err := r.actionHook(ctx, "exit_plan_mode", map[string]any{"session_id": "session-1", "force_tool_approval": true})
	if err != nil {
		t.Fatalf("actionHook: %v", err)
	}
	if !pending || id == "" {
		t.Fatalf("no sandbox must not answer for exit_plan_mode: id=%q pending=%v", id, pending)
	}
}

func TestForcedSandboxEscalationCannotOverrideDenyRule(t *testing.T) {
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")
	permissionStore := safety.NewStore()
	permissionStore.AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
		ToolName: "Bash", RuleContent: "rm -rf:*", SessionID: "session-1",
	})
	runner := &Runner{Deps: &Deps{Actions: &state.ActionService{DB: db}}, permRuntime: safety.NewRuntimeWithStore(permissionStore)}
	_, pending, err := runner.actionHook(ctx, "shell", map[string]any{
		"command": "rm -rf tmp", "force_tool_approval": true, "sandbox_permissions": "require_escalated",
	})
	if err == nil || pending {
		t.Fatalf("hard deny must win over forced sandbox escalation: pending=%v err=%v", pending, err)
	}
}

func TestForcedSandboxEscalationAllowsPersistedPrefixRule(t *testing.T) {
	permissionStore := safety.NewStore()
	permissionStore.AddRule(safety.SourceSession, safety.BehaviorAllow, safety.PermissionRuleValue{
		ToolName: "Bash", RuleContent: "go test:*", SessionID: "session-1",
	})
	runner := &Runner{Deps: &Deps{},
		permRuntime: safety.NewRuntimeWithStore(permissionStore),
	}
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	_, pending, err := runner.actionHook(ctx, "shell", map[string]any{
		"command": "go test ./...", "force_tool_approval": true, "sandbox_permissions": "require_escalated",
	})
	if err != nil || pending {
		t.Fatalf("persisted prefix allow must suppress forced sandbox re-approval: pending=%v err=%v", pending, err)
	}
}

func TestUnlessTrustedDoesNotUseWorkspaceTrustToSkipPrompt(t *testing.T) {
	permissionStore := safety.NewStore()
	permissionStore.SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalUnlessTrusted})
	runner := &Runner{Deps: &Deps{}, permRuntime: safety.NewRuntimeWithStore(permissionStore)}
	if _, _, err := runner.actionHook(context.Background(), "write_file", map[string]any{"file_path": "/workspace/a.go"}); err == nil {
		t.Fatal("workspace write must still require approval")
	}
	if _, _, err := runner.actionHook(context.Background(), "write_file", map[string]any{"file_path": "/outside/a.go"}); err == nil {
		t.Fatal("untrusted workspace must require approval")
	}
}

func TestApprovedSandboxEscalationIsScopedToItsAction(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actions := &state.ActionService{DB: db}
	runner := &Runner{Deps: &Deps{Actions: actions}}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "conv", "conv"); err != nil {
		t.Fatal(err)
	}
	action, err := actions.CreatePending(ctx, "conv", "shell", map[string]any{
		"command": "git commit", "sandbox_permissions": "require_escalated",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.Approve(ctx, action.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if !runner.approvedActionBypassesSandbox(toolpkg.WithApprovedActionID(ctx, action.ID)) {
		t.Fatal("approved sandbox escalation was not recognized")
	}
	ordinary, err := actions.CreatePending(ctx, "conv", "shell", map[string]any{
		"command": "git status", "sandbox_permissions": "use_default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.Approve(ctx, ordinary.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if runner.approvedActionBypassesSandbox(toolpkg.WithApprovedActionID(ctx, ordinary.ID)) {
		t.Fatal("ordinary approval leaked sandbox bypass")
	}
}

func TestExitPlanModeActionHookScopesApprovedActionToExitAndSession(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")

	actions := &state.ActionService{DB: db}
	sessions := state.NewSessionStore(db, "main")
	for _, sid := range []string{"session-1", "session-2"} {
		if err := sessions.Ensure(ctx, sid, sid); err != nil {
			t.Fatal(err)
		}
	}
	r := &Runner{Deps: &Deps{Actions: actions}}
	payload := map[string]any{"session_id": "session-1", "force_tool_approval": true}

	cases := []struct {
		name       string
		kind       string
		sessionID  string
		status     state.ActionStatus
		wantReplay bool
	}{
		{name: "wrong kind", kind: "enter_plan_mode", sessionID: "session-1", status: state.ActionApproved},
		{name: "not approved", kind: "exit_plan_mode", sessionID: "session-1", status: state.ActionPending},
		{name: "denied", kind: "exit_plan_mode", sessionID: "session-1", status: state.ActionDenied},
		{name: "different session", kind: "exit_plan_mode", sessionID: "session-2", status: state.ActionApproved},
		{name: "matching approved action", kind: "EXIT_PLAN_MODE", sessionID: "session-1", status: state.ActionApproved, wantReplay: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action, err := actions.CreatePending(ctx, tc.sessionID, tc.kind, map[string]any{"session_id": tc.sessionID, "force_tool_approval": true})
			if err != nil {
				t.Fatalf("CreatePending: %v", err)
			}
			switch tc.status {
			case state.ActionApproved:
				if _, err := actions.Approve(ctx, action.ID, "approved"); err != nil {
					t.Fatalf("Approve: %v", err)
				}
			case state.ActionDenied:
				if _, err := actions.Deny(ctx, action.ID, "denied"); err != nil {
					t.Fatalf("Deny: %v", err)
				}
			}
			callCtx := toolpkg.WithApprovedActionID(llm.WithAgentSessionID(ctx, tc.sessionID), action.ID)
			id, pending, err := r.actionHook(callCtx, "exit_plan_mode", payload)
			if err != nil {
				t.Fatalf("actionHook: %v", err)
			}
			if tc.wantReplay {
				if pending || id != action.ID {
					t.Fatalf("matching action must replay: id=%q pending=%v", id, pending)
				}
				return
			}
			if !pending || id == "" || id == action.ID {
				t.Fatalf("invalid action must create a fresh pending exit action: id=%q pending=%v", id, pending)
			}
			fresh, err := actions.Get(ctx, id)
			if err != nil {
				t.Fatalf("Get fresh action: %v", err)
			}
			if fresh.Kind != "exit_plan_mode" || fresh.Status != state.ActionPending {
				t.Fatalf("fresh action=%+v", fresh)
			}
		})
	}

	missingCtx := toolpkg.WithApprovedActionID(llm.WithAgentSessionID(ctx, "session-1"), "missing-action")
	id, pending, err := r.actionHook(missingCtx, "exit_plan_mode", payload)
	if err != nil {
		t.Fatalf("missing action: %v", err)
	}
	if !pending || id == "" || id == "missing-action" {
		t.Fatalf("missing action must create a fresh pending exit action: id=%q pending=%v", id, pending)
	}
}

func TestExitPlanModeToolRejectsInvalidApprovalAndReplaysMatchingApproval(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")

	actions := &state.ActionService{DB: db}
	r := &Runner{Deps: &Deps{Actions: actions}}
	st := toolpkg.NewState()
	st.SetActionHook(r.actionHook)
	_, exitTool, err := toolpkg.NewPlanModeTools(st, home)
	if err != nil {
		t.Fatalf("NewPlanModeTools: %v", err)
	}

	const sid = "session-1"
	if err := state.NewSessionStore(db, "main").Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	if err := state.Set(home, sid, state.State{Mode: state.ModePlan, PrePlanMode: state.ModeAgent}); err != nil {
		t.Fatalf("seed plan mode: %v", err)
	}
	wrong, err := actions.CreatePending(ctx, sid, "enter_plan_mode", map[string]any{"session_id": sid})
	if err != nil {
		t.Fatalf("CreatePending wrong action: %v", err)
	}
	if _, err := actions.Approve(ctx, wrong.ID, "approved"); err != nil {
		t.Fatalf("Approve wrong action: %v", err)
	}
	wrongCtx := toolpkg.WithApprovedActionID(llm.WithAgentSessionID(ctx, sid), wrong.ID)
	_, err = exitTool.Handle(wrongCtx, `{}`)
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) || req == nil || req.ActionID == wrong.ID {
		t.Fatalf("invalid approval must produce a fresh RequiresActionError, got %T %#v", err, req)
	}
	current, _ := state.Get(home, sid)
	if current.Mode != state.ModePlan {
		t.Fatalf("invalid approval changed mode to %v", current.Mode)
	}

	valid, err := actions.CreatePending(ctx, sid, "exit_plan_mode", map[string]any{"session_id": sid})
	if err != nil {
		t.Fatalf("CreatePending valid action: %v", err)
	}
	if _, err := actions.Approve(ctx, valid.ID, "approved"); err != nil {
		t.Fatalf("Approve valid action: %v", err)
	}
	validCtx := toolpkg.WithApprovedActionID(llm.WithAgentSessionID(ctx, sid), valid.ID)
	if _, err := exitTool.Handle(validCtx, `{}`); err != nil {
		t.Fatalf("matching approved action did not replay: %v", err)
	}
	current, _ = state.Get(home, sid)
	if current.Mode != state.ModeAgent {
		t.Fatalf("matching approval did not exit plan mode: %v", current.Mode)
	}
}

func TestPreloadExplicitSkillEmitsRealLifecycleAndSeedsContent(t *testing.T) {
	dir := t.TempDir()
	skillPath := filepath.Join(dir, "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview carefully."), 0o644); err != nil {
		t.Fatal(err)
	}
	state := toolpkg.NewState(t.TempDir())
	var got []toolpkg.StepEvent
	state.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		got = append(got, evt)
	})
	runner := &Runner{Deps: &Deps{}, tools: state}
	ctx := WithExplicitSkillSelection(context.Background(), "review", skillPath)

	seeded, err := runner.preloadExplicitSkills(ctx)
	if err != nil {
		t.Fatalf("preload failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("steps=%+v", got)
	}
	started, completed := got[0], got[1]
	if started.Kind != toolpkg.StepKindToolStarted || completed.Kind != toolpkg.StepKindToolCompleted {
		t.Fatalf("kinds=%+v", got)
	}
	if started.StepID == "" || started.StepID != completed.StepID {
		t.Fatalf("step ids=%q/%q, want one stable identity", started.StepID, completed.StepID)
	}
	for _, evt := range got {
		if evt.ToolName != "skill" || evt.Category != "skill" || evt.SkillName != "review" ||
			evt.SkillPath != skillPath || evt.Origin != "explicit" {
			t.Fatalf("identity=%+v", evt)
		}
		if evt.Input != nil || evt.Output != nil {
			t.Fatalf("step must not carry an activation payload: %+v", evt)
		}
	}
	if completed.Duration < 0 {
		t.Fatalf("duration=%v", completed.Duration)
	}
	activation, ok := explicitSkillActivationFromContext(seeded)
	if !ok || !strings.Contains(activation.Content, "Review carefully.") {
		t.Fatalf("activation not seeded: %+v ok=%v", activation, ok)
	}
}

func TestPreloadExplicitSkillFailsBeforeLLMWithTypedError(t *testing.T) {
	state := toolpkg.NewState(t.TempDir())
	var got []toolpkg.StepEvent
	state.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		got = append(got, evt)
	})
	runner := &Runner{Deps: &Deps{}, tools: state}
	missing := filepath.Join(t.TempDir(), "skills", "gone", "SKILL.md")
	ctx := WithExplicitSkillSelection(context.Background(), "gone", missing)

	_, err := runner.preloadExplicitSkills(ctx)
	var loadErr *ExplicitSkillLoadError
	if !errors.As(err, &loadErr) {
		t.Fatalf("err=%v, want *ExplicitSkillLoadError", err)
	}
	if loadErr.SkillName != "gone" || loadErr.SkillPath != missing {
		t.Fatalf("load error=%+v", loadErr)
	}
	if len(got) != 2 {
		t.Fatalf("steps=%+v", got)
	}
	failed := got[1]
	if failed.Kind != toolpkg.StepKindToolCompleted || failed.Error == "" {
		t.Fatalf("failure step=%+v", failed)
	}
	if failed.SkillName != "gone" || failed.Category != "skill" || failed.Origin != "explicit" {
		t.Fatalf("failure identity=%+v", failed)
	}
}

func TestPreloadExplicitSkillRejectsRenamedSkillFile(t *testing.T) {
	dir := t.TempDir()
	skillPath := filepath.Join(dir, "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: something-else\ndescription: moved\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := toolpkg.NewState(t.TempDir())
	var got []toolpkg.StepEvent
	state.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		got = append(got, evt)
	})
	runner := &Runner{Deps: &Deps{}, tools: state}

	_, err := runner.preloadExplicitSkills(WithExplicitSkillSelection(context.Background(), "review", skillPath))
	if err == nil {
		t.Fatal("expected the renamed skill file to fail the preload")
	}
	var loadErr *ExplicitSkillLoadError
	if !errors.As(err, &loadErr) {
		t.Fatalf("err=%v, want *ExplicitSkillLoadError", err)
	}
	if len(got) != 2 || got[1].Error == "" {
		t.Fatalf("steps=%+v", got)
	}
}

// One turn may activate several skills by name; each draws its own Skill card
// and its own activation, in the order they were named.
func TestPreloadExplicitSkillsDrawsOneCardPerSkill(t *testing.T) {
	dir := t.TempDir()
	writeSkill := func(name, body string) string {
		path := filepath.Join(dir, "skills", name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + name + "\n---\n" + body
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	alphaPath := writeSkill("alpha", "Alpha body.")
	betaPath := writeSkill("beta", "Beta body.")
	stepState := toolpkg.NewState(t.TempDir())
	var got []toolpkg.StepEvent
	stepState.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		got = append(got, evt)
	})
	runner := &Runner{Deps: &Deps{}, tools: stepState}
	ctx := WithExplicitSkillSelections(context.Background(), []SkillSelection{
		{Name: "alpha", Path: alphaPath},
		{Name: "beta", Path: betaPath},
	})

	seeded, err := runner.preloadExplicitSkills(ctx)
	if err != nil {
		t.Fatalf("preload failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("steps=%d, want 4 (a card each): %+v", len(got), got)
	}
	for i := 0; i+1 < len(got); i += 2 {
		if got[i].Kind != toolpkg.StepKindToolStarted || got[i+1].Kind != toolpkg.StepKindToolCompleted {
			t.Fatalf("pair %d not a started/completed card: %+v", i, got[i:i+2])
		}
		if got[i].StepID != got[i+1].StepID {
			t.Fatalf("pair %d mismatched ids %q/%q", i, got[i].StepID, got[i+1].StepID)
		}
	}
	if got[0].SkillName != "alpha" || got[2].SkillName != "beta" {
		t.Fatalf("cards not in load order: %q then %q", got[0].SkillName, got[2].SkillName)
	}
	activations, ok := explicitSkillActivationsFromContext(seeded)
	if !ok || len(activations) != 2 {
		t.Fatalf("activations=%+v ok=%v", activations, ok)
	}
	if !strings.Contains(activations[0].Content, "Alpha body.") || !strings.Contains(activations[1].Content, "Beta body.") {
		t.Fatalf("activation contents=%+v", activations)
	}
}

func TestExplicitSkillActivationMessageIsEphemeral(t *testing.T) {
	activation, ok := explicitSkillActivationFromContext(
		WithExplicitSkillActivation(context.Background(), "context-restore", "<skill_instructions>restore</skill_instructions>"),
	)
	if !ok {
		t.Fatal("expected activation in context")
	}
	msg := explicitSkillActivationMessage(activation)
	if !msg.Ephemeral {
		t.Fatal("explicit skill activation message must be Ephemeral so it is never persisted to the transcript")
	}
	if !msg.IsMeta {
		t.Fatal("explicit skill activation message must remain IsMeta so it is excluded from real user-turn detection")
	}
}

// outsideWorkspaceRunner wires a runner the way the live pipeline does: a
// workspace-write sandbox whose writable roots are pushed into the file tools,
// approvals decided by the shared tool permission middleware.

// ensureRunSessions creates the session rows a test's runs and approvals
// reference; the foreign keys enforce that both belong to a conversation.
func ensureRunSessions(t *testing.T, db *sql.DB, sids ...string) {
	t.Helper()
	store := state.NewSessionStore(db, "main")
	for _, sid := range sids {
		if err := store.Ensure(context.Background(), sid, sid); err != nil {
			t.Fatal(err)
		}
	}
}

func outsideWorkspaceRunner(t *testing.T, projectRoot string, mode safety.AskForApproval) (*Runner, *toolpkg.State) {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ensureRunSessions(t, db, "session-1")
	permissionStore := safety.NewStore()
	permissionStore.SetApprovalPolicy(safety.ApprovalPolicy{Mode: mode})
	cfg := &appcfg.Root{
		SandboxMode: appcfg.SandboxModeWorkspaceWrite,
	}
	st := toolpkg.NewState(projectRoot)
	r := &Runner{Deps: (&Deps{Actions: &state.ActionService{DB: db}, ProjectRoot: projectRoot}).WithConfig(cfg), permRuntime: safety.NewRuntimeWithStore(permissionStore), tools: st}
	toolpkg.ApplyFilesystemPolicy(st, t.TempDir(), projectRoot, cfg, safety.Snapshot{})
	st.SetActionHook(r.actionHook)
	return r, st
}

// outsideScratchDir returns a fresh per-test directory outside both the
// process temp root and the sandbox's always-writable scratch roots
// (safety.ShellScratchRoots: $TMPDIR and /tmp on Unix). Moving TMPDIR alone
// cannot take a t.TempDir() target out of the writable set whenever the test
// process's own TMPDIR (for example GOTMPDIR under /private/tmp) already sits
// inside /tmp — /tmp is a writable root by definition (plan 206).
func outsideScratchDir(t *testing.T) string {
	t.Helper()
	cleanRoot := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return filepath.Clean(p)
	}
	scratch := []string{cleanRoot(os.TempDir())}
	for _, root := range safety.ShellScratchRoots() {
		scratch = append(scratch, cleanRoot(root))
	}
	outsideAll := func(path string) bool {
		path = cleanRoot(path)
		for _, root := range scratch {
			if rel, err := filepath.Rel(root, path); err == nil &&
				(rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				return false
			}
		}
		return true
	}
	var parents []string
	if dir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(dir) != "" {
		parents = append(parents, dir)
	}
	if dir, err := os.UserHomeDir(); err == nil && strings.TrimSpace(dir) != "" {
		parents = append(parents, dir)
	}
	if filepath.Separator == '/' {
		parents = append(parents, filepath.Join(string(filepath.Separator), "var", "tmp"))
	}
	for _, parent := range parents {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			continue
		}
		dir, err := os.MkdirTemp(parent, ".fb-outside-scratch-")
		if err != nil {
			continue
		}
		if !outsideAll(dir) {
			_ = os.RemoveAll(dir)
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	t.Fatal("no writable test directory outside OS temp scratch roots")
	return ""
}

func outsideWorkspaceFile(t *testing.T) (projectRoot, target string) {
	t.Helper()
	base := outsideScratchDir(t)
	projectRoot = filepath.Join(base, "project")
	outside := filepath.Join(base, "other-project")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(outside, "Service.java")
	if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	moveSandboxTempRootOff(t)
	return projectRoot, target
}

// moveSandboxTempRootOff gives the sandbox a temp root that does not contain
// the directories a test has already created. The sandbox's temp space is
// writable by definition now (plan 206) and every test directory lives under
// the process temp directory, so this is what leaves a target outside the
// writable boundary — the shape the "outside the workspace" tests are about.
func moveSandboxTempRootOff(t *testing.T) {
	t.Helper()
	setProcessTempDir(t, t.TempDir())
}

// setProcessTempDir points every temp-directory environment variable at dir.
// os.TempDir reads TMPDIR on Unix but TMP (then TEMP) on Windows, so setting
// only TMPDIR would leave the process temp root where it was on Windows.
func setProcessTempDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

func editOutsideWorkspace(t *testing.T, r *Runner, st *toolpkg.State, ctx context.Context, target string) (any, error) {
	t.Helper()
	editTool, err := toolpkg.NewFileEditTool(st)
	if err != nil {
		t.Fatal(err)
	}
	readTool, err := toolpkg.NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	// Read first so the edit compares against a baseline this process took;
	// read-on-edit would take one itself otherwise.
	if _, err := readTool.Handle(toolpkg.WithPolicyApproved(ctx, true), `{"file_path":`+quoteJSON(target)+`}`); err != nil {
		t.Fatalf("read before edit: %v", err)
	}
	wrapped := r.newToolPermissionMiddleware()(editTool, func(ctx context.Context, arguments string) (any, error) {
		return editTool.Handle(ctx, arguments)
	})
	return wrapped(ctx, `{"file_path":`+quoteJSON(target)+`,"old_string":"hello","new_string":"bye"}`)
}

// A file outside the workspace roots is asked about once and then written.
// Refusing it after the operator approved would strand the approval: the roots
// the file tools resolve against are never widened by an approval, and the
// model reaches the same file through apply_patch anyway.
func TestEditOutsideWorkspaceAppliesAfterApproval(t *testing.T) {
	project, target := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")

	_, err := editOutsideWorkspace(t, r, st, ctx, target)
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) {
		t.Fatalf("an edit outside the workspace must ask first, got %v", err)
	}
	if req.ActionKind != "edit_file" {
		t.Fatalf("unexpected approval kind %q", req.ActionKind)
	}
	if _, err := r.Actions.Approve(context.Background(), req.ActionID, "approved"); err != nil {
		t.Fatal(err)
	}

	if _, err := editOutsideWorkspace(t, r, st, toolpkg.WithApprovedActionID(ctx, req.ActionID), target); err != nil {
		t.Fatalf("approved edit must apply: %v", err)
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "bye\n" {
		t.Fatalf("file content = %q, want %q", string(raw), "bye\n")
	}
}

// With approvals turned off there is no prompt to answer, so the write is
// refused rather than performed unattended.
func TestEditOutsideWorkspaceDeniedWhenApprovalsAreOff(t *testing.T) {
	project, target := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalNever)
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")

	_, err := editOutsideWorkspace(t, r, st, ctx, target)
	if err == nil {
		t.Fatal("approvals=never must not write outside the workspace")
	}
	var req *toolpkg.RequiresActionError
	if errors.As(err, &req) {
		t.Fatalf("approvals=never must not create a pending action: %+v", req)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "hello\n" {
		t.Fatalf("file was modified: %q", string(raw))
	}
}

// A write the sandbox already covers still runs unattended.
func TestEditInsideWorkspaceNeedsNoApproval(t *testing.T) {
	project := t.TempDir()
	target := filepath.Join(project, "main.go")
	if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")

	if _, err := editOutsideWorkspace(t, r, st, ctx, target); err != nil {
		t.Fatalf("in-workspace edit must not require approval: %v", err)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "bye\n" {
		t.Fatalf("file content = %q, want %q", string(raw), "bye\n")
	}
}

// The isolation boundaries are not approvable. The middleware knows nothing
// about them and still raises its prompt, so the property that matters is the
// one asserted here: approving it changes nothing, the write stays refused.
func TestEditInsideAnotherPrimaryWorkspaceStaysRefused(t *testing.T) {
	home := outsideScratchDir(t)
	activeWS := filepath.Join(home, "workspaces", "review")
	siblingWS := filepath.Join(home, "workspace")
	target := filepath.Join(siblingWS, "notes.md")
	if err := os.MkdirAll(siblingWS, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	moveSandboxTempRootOff(t)
	r, st := outsideWorkspaceRunner(t, activeWS, safety.ApprovalOnRequest)
	st.SetPrimaryWorkspaceBoundary(home, activeWS, []string{siblingWS})
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")

	editTool, err := toolpkg.NewFileEditTool(st)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := r.newToolPermissionMiddleware()(editTool, func(ctx context.Context, arguments string) (any, error) {
		return editTool.Handle(ctx, arguments)
	})
	arguments := `{"file_path":` + quoteJSON(target) + `,"old_string":"hello","new_string":"bye"}`
	_, err = wrapped(ctx, arguments)
	var req *toolpkg.RequiresActionError
	if errors.As(err, &req) {
		if _, aerr := r.Actions.Approve(context.Background(), req.ActionID, "approved"); aerr != nil {
			t.Fatal(aerr)
		}
		_, err = wrapped(toolpkg.WithApprovedActionID(ctx, req.ActionID), arguments)
	}
	if err == nil || !strings.Contains(err.Error(), "primary agent workspace isolation") {
		t.Fatalf("sibling workspace must stay refused, got %v", err)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "hello\n" {
		t.Fatalf("file was modified: %q", string(raw))
	}
}

// The same holds for the rest of FOREBRAIN_HOME outside the active workspace.
// A protected edit asks once, and the approved replay lands in that one answer:
// the read the edit needs it now takes itself (read-on-edit) inside the same
// approved call, so nothing raises a second prompt about a change the user
// already approved.
func TestEditInsideForebrainHomeAsksOnceAndLetsItsReadThrough(t *testing.T) {
	home := t.TempDir()
	activeWS := filepath.Join(home, "workspace")
	target := filepath.Join(home, "forebrain.yaml")
	if err := os.MkdirAll(activeWS, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, st := outsideWorkspaceRunner(t, activeWS, safety.ApprovalOnRequest)
	st.SetPrimaryWorkspaceBoundary(home, activeWS, nil)
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")

	editTool, err := toolpkg.NewFileEditTool(st)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := r.newToolPermissionMiddleware()(editTool, func(ctx context.Context, arguments string) (any, error) {
		return editTool.Handle(ctx, arguments)
	})
	arguments := `{"file_path":` + quoteJSON(target) + `,"old_string":"hello","new_string":"bye"}`
	_, err = wrapped(ctx, arguments)
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) {
		t.Fatalf("FOREBRAIN_HOME edit must ask before it is allowed, got %v", err)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "hello\n" {
		t.Fatalf("file was modified before the approval was answered: %q", string(raw))
	}
	if _, aerr := r.Actions.Approve(context.Background(), req.ActionID, "approved"); aerr != nil {
		t.Fatal(aerr)
	}

	// The approved replay succeeds in one call: the read it needs is the edit's
	// own auto-read, taken under the approval the operator already gave.
	if _, err = wrapped(toolpkg.WithApprovedActionID(ctx, req.ActionID), arguments); err != nil {
		t.Fatalf("approved FOREBRAIN_HOME edit failed: %v", err)
	}
	raw, _ = os.ReadFile(target)
	if string(raw) != "bye\n" {
		t.Fatalf("approved edit did not land: %q", string(raw))
	}

	// Reading an already-approved write target is still not a second question:
	// the user already agreed to have this file changed, so it runs unasked.
	readTool, err := toolpkg.NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, readErr := readTool.Handle(ctx, `{"file_path":`+quoteJSON(target)+`}`); readErr != nil {
		t.Fatalf("read of an already-approved write target asked again or failed: %v", readErr)
	}
}

// A subagent that needs approval raises the same prompt the primary agent
// does: its run suspends on the shared action queue and the operator answers
// in the approval overlay, which labels the requesting subagent.
func TestEditOutsideWorkspaceFromSubagentAsksForApproval(t *testing.T) {
	project, target := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	for name, base := range map[string]context.Context{
		"typed subagent": toolpkg.WithSubagentType(context.Background(), "general-purpose"),
		"fork child":     toolpkg.WithForkChild(context.Background(), true),
	} {
		if err := os.WriteFile(target, []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ctx := llm.WithAgentSessionID(base, "session-1")

		_, err := editOutsideWorkspace(t, r, st, ctx, target)
		var req *toolpkg.RequiresActionError
		if !errors.As(err, &req) {
			t.Fatalf("%s: an edit outside the workspace must ask, got %v", name, err)
		}
		action, err := r.Actions.Get(context.Background(), req.ActionID)
		if err != nil || action == nil {
			t.Fatalf("%s: pending action: %v", name, err)
		}
		if _, err := r.Actions.Approve(context.Background(), req.ActionID, "approved"); err != nil {
			t.Fatal(err)
		}
		if _, err := editOutsideWorkspace(t, r, st, toolpkg.WithApprovedActionID(ctx, req.ActionID), target); err != nil {
			t.Fatalf("%s: approved edit must apply: %v", name, err)
		}
		raw, _ := os.ReadFile(target)
		if string(raw) != "bye\n" {
			t.Fatalf("%s: file content = %q, want %q", name, string(raw), "bye\n")
		}
	}
}

// request_permissions used to be refused outright for any child run, so a
// subagent that needed access it did not have was told the question could not
// be asked. It now suspends on the shared action queue like any other gate, and
// the action names the worker so the operator knows who is waiting. A read is
// not the request to show it with: the file tools already read outside the
// workspace without an approval (owner 2026-12-05), so that request is answered
// where it stands. The network is a real request.
func TestRequestPermissionsFromSubagentAsksForApproval(t *testing.T) {
	project, _ := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	permTool, err := toolpkg.NewRequestPermissionsTool(st, &toolpkg.AgentToolRuntime{Actions: r.Actions})
	if err != nil {
		t.Fatal(err)
	}
	args := `{"reason":"reach the registry the task named","permissions":{"network":{"enabled":true}}}`

	for name, base := range map[string]context.Context{
		"typed subagent": toolpkg.WithSubagentType(context.Background(), "explore"),
		"fork child":     toolpkg.WithForkChild(context.Background(), true),
	} {
		ctx := toolpkg.WithProjectRoot(llm.WithAgentSessionID(base, "session-1"), project)
		_, err := permTool.Handle(ctx, args)
		var req *toolpkg.RequiresActionError
		if !errors.As(err, &req) {
			t.Fatalf("%s: request_permissions must ask, got %v", name, err)
		}
		action, err := r.Actions.Get(context.Background(), req.ActionID)
		if err != nil || action == nil {
			t.Fatalf("%s: pending action: %v", name, err)
		}
		if action.Kind != "request_permissions" {
			t.Fatalf("%s: action kind = %q", name, action.Kind)
		}
	}
}

// A read-only subagent type is blocked from editing at all, by tool policy
// rather than by a path boundary — that refusal is not an approval question.
func TestEditFromReadOnlySubagentStaysBlocked(t *testing.T) {
	project, target := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	ctx := llm.WithAgentSessionID(toolpkg.WithSubagentType(context.Background(), "explore"), "session-1")

	_, err := editOutsideWorkspace(t, r, st, ctx, target)
	if err == nil || !strings.Contains(err.Error(), "blocked by policy") {
		t.Fatalf("read-only subagent must stay blocked, got %v", err)
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "hello\n" {
		t.Fatalf("file was modified: %q", string(raw))
	}
}

func TestSanitizePathSegment(t *testing.T) {
	if sanitizePathSegment("ab/cd") != "ab_cd" {
		t.Fatalf("got %q", sanitizePathSegment("ab/cd"))
	}
}

// A subagent's sidechain log is written under the factory's workspace root, and
// the SubagentStop hook is later handed a path rebuilt from the hook runtime's
// root. Both are seeded from Runner.workspaceRoot, and Factory has its own
// fallback chain — if the two ever drift apart the hook is handed a path to a
// file that does not exist, silently and without an error anywhere.
func TestSubagentSidechainWriterAndHookReaderAgree(t *testing.T) {
	home := t.TempDir()
	r := &Runner{Deps: &Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspaces", "acme")}}

	// Writer: Run(RunParams{WorkspaceRoot: fac.workspaceRoot()}).
	writer := SidechainFilePath(r.subagentFactory().workspaceRoot(), "s1", "subagent", "agent-7")
	// Reader: hook.SidechainTranscriptPath(rt.StateRoot(), ...), where the
	// runtime is built with WorkspaceRoot: r.workspaceRoot().
	rt := &hook.Runtime{Home: r.Home, WorkspaceRoot: r.workspaceRoot()}
	reader := hook.SidechainTranscriptPath(rt.StateRoot(), "s1", "agent-7")

	if writer != reader {
		t.Fatalf("sidechain writer wrote %s but the hook is told %s", writer, reader)
	}
	if strings.HasPrefix(filepath.Clean(writer), filepath.Join(home, "state")) {
		t.Fatalf("sidechain %s leaks into the shared home state tree", writer)
	}
	if !strings.HasPrefix(filepath.Clean(writer), filepath.Clean(r.WorkspaceRoot)) {
		t.Fatalf("sidechain %s is outside the agent workspace %s", writer, r.WorkspaceRoot)
	}
}

func TestRehydrateImageReferences_NoResolver(t *testing.T) {
	entries := []state.TranscriptEntry{{
		Message:  llm.UserMessage(llm.Text("[attachment] a.png (image/png)")),
		FileRefs: []state.FileRefInfo{{FileID: "/tmp/a.png", Label: "a.png", MIMEType: "image/png"}},
	}}
	msgs := rehydrateImageReferences(context.Background(), nil, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	// nil resolver: keep text placeholder
	if msgs[0].TextContent() != "[attachment] a.png (image/png)" {
		t.Fatalf("expected text placeholder, got %q", msgs[0].TextContent())
	}
}

func TestRehydrateImageReferences_ImageReplaced(t *testing.T) {
	// Create a tiny valid PNG: 1x1 pixel
	imgPath := filepath.Join(t.TempDir(), "test.png")
	// Minimal PNG: 1x1 red pixel
	png := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, // signature
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52, // IHDR chunk
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xDE, 0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41, // IDAT chunk
		0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
		0x00, 0x00, 0x03, 0x00, 0x01, 0x47, 0x6D, 0x54,
		0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, // IEND chunk
		0xAE, 0x42, 0x60, 0x82,
	}
	if err := os.WriteFile(imgPath, png, 0o644); err != nil {
		t.Fatal(err)
	}

	entries := []state.TranscriptEntry{{
		Message:  llm.UserMessage(llm.Text("[attachment] test.png (image/png)")),
		FileRefs: []state.FileRefInfo{{FileID: imgPath, Label: "test.png", MIMEType: "image/png"}},
	}}
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	// The text placeholder should be replaced by an ImageBase64 part, followed
	// by the line naming its file.
	parts := msgs[0].Parts
	if len(parts) != 2 {
		t.Fatalf("expected the image and its source line, got %d: %v", len(parts), parts)
	}
	if parts[1].Text != llm.ImageSourceNote(imgPath) {
		t.Fatalf("source line = %q", parts[1].Text)
	}
	if parts[0].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("expected ImageBase64 part, got type=%s", parts[0].Type)
	}
	if parts[0].MIMEType != "image/png" {
		t.Fatalf("expected image/png, got %s", parts[0].MIMEType)
	}
	if parts[0].ImageBase64 == "" {
		t.Fatal("expected non-empty base64 data")
	}
}

func TestRehydrateImageReferences_NonImageMIME(t *testing.T) {
	entries := []state.TranscriptEntry{{
		Message:  llm.UserMessage(llm.Text("[attachment] doc.pdf (application/pdf)")),
		FileRefs: []state.FileRefInfo{{FileID: "/tmp/doc.pdf", Label: "doc.pdf", MIMEType: "application/pdf"}},
	}}
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	// Non-image: placeholder preserved
	if msgs[0].TextContent() != "[attachment] doc.pdf (application/pdf)" {
		t.Fatalf("expected text placeholder, got %q", msgs[0].TextContent())
	}
}

func TestRehydrateImageReferences_MissingFile(t *testing.T) {
	imgPath := filepath.Join(t.TempDir(), "nonexistent.png")
	entries := []state.TranscriptEntry{{
		Message:  llm.UserMessage(llm.Text("[attachment] nonexistent.png (image/png)")),
		FileRefs: []state.FileRefInfo{{FileID: imgPath, Label: "nonexistent.png", MIMEType: "image/png"}},
	}}
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	// Missing file: placeholder preserved
	if !strings.Contains(msgs[0].TextContent(), "[attachment]") {
		t.Fatalf("expected placeholder preserved, got %q", msgs[0].TextContent())
	}
}

func TestRehydrateImageReferences_MultipleImages(t *testing.T) {
	dir := t.TempDir()
	// Create two tiny PNG files
	png := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xDE, 0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41, 0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
		0x00, 0x00, 0x03, 0x00, 0x01, 0x47, 0x6D, 0x54, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44,
		0xAE, 0x42, 0x60, 0x82,
	}
	img1 := filepath.Join(dir, "a.png")
	img2 := filepath.Join(dir, "b.png")
	os.WriteFile(img1, png, 0o644)
	os.WriteFile(img2, png, 0o644)

	entries := []state.TranscriptEntry{{
		Message: llm.UserMessage(
			llm.Text("[attachment] a.png (image/png)"),
			llm.Text("[attachment] b.png (image/png)"),
		),
		FileRefs: []state.FileRefInfo{
			{FileID: img1, Label: "a.png", MIMEType: "image/png"},
			{FileID: img2, Label: "b.png", MIMEType: "image/png"},
		},
	}}
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	parts := msgs[0].Parts
	if len(parts) != 4 {
		t.Fatalf("expected each image followed by its source line, got %d: %v", len(parts), parts)
	}
	if parts[0].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("part 0: expected ImageBase64, got %s", parts[0].Type)
	}
	if parts[2].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("part 2: expected ImageBase64, got %s", parts[2].Type)
	}
	if !strings.HasPrefix(parts[1].Text, "[Image: source: ") || !strings.HasPrefix(parts[3].Text, "[Image: source: ") {
		t.Fatalf("source lines = %q, %q", parts[1].Text, parts[3].Text)
	}
}

func TestRehydrateImageReferences_RelativePath(t *testing.T) {
	entries := []state.TranscriptEntry{{
		Message:  llm.UserMessage(llm.Text("[attachment] img.png (image/png)")),
		FileRefs: []state.FileRefInfo{{FileID: "img.png", Label: "img.png", MIMEType: "image/png"}},
	}}
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	// Relative path: PathResolver rejects (not absolute), placeholder preserved
	if !strings.Contains(msgs[0].TextContent(), "[attachment]") {
		t.Fatalf("expected placeholder preserved for relative path, got %q", msgs[0].TextContent())
	}
}

func TestFileReferencePlaceholder(t *testing.T) {
	ref := state.FileRefInfo{FileID: "/tmp/a.png", Label: "a.png", MIMEType: "image/png"}
	got := fileReferencePlaceholder(ref)
	want := "[attachment] a.png (image/png)"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	ref2 := state.FileRefInfo{FileID: "/tmp/nolabel", Label: "", MIMEType: "image/png"}
	got2 := fileReferencePlaceholder(ref2)
	want2 := "[attachment] /tmp/nolabel (image/png)"
	if got2 != want2 {
		t.Fatalf("expected %q, got %q", want2, got2)
	}
}

func TestInputQueuePreservesQueueOrder(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	if !q.Steer(Input{Text: "first"}) || !q.FollowUp(Input{Text: "next"}) {
		t.Fatal("queue input")
	}
	if got := q.Preview(); len(got.Steers) != 1 || len(got.FollowUp) != 1 {
		t.Fatalf("preview = %#v", got)
	}
	q.Detach()
	send, _ := q.Next(BoundaryCompleted)
	if len(send) != 1 || send[0].Text != "first" || send[0].Rejected {
		t.Fatalf("steer sent after its turn = %#v", send)
	}
	send, _ = q.Next(BoundaryCompleted)
	if len(send) != 1 || send[0].Text != "next" || send[0].Rejected {
		t.Fatalf("follow-up = %#v", send)
	}
}

func TestInputQueueRecallPicksNewestByEnqueueClock(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	if !q.Steer(Input{Parts: []llm.ContentPart{llm.Text("steer")}}) {
		t.Fatal("steer")
	}
	if !q.FollowUp(Input{Attachments: []string{" /tmp/shot.png "}}) {
		t.Fatal("follow-up")
	}
	// The follow-up was queued after the steer, so it is the newest — recall
	// picks it even though a steer is also waiting.
	in, ok := q.Recall()
	if !ok || len(in.Attachments) != 1 || in.Attachments[0] != "/tmp/shot.png" {
		t.Fatalf("attachment = %#v, %v", in, ok)
	}
	in, ok = q.Recall()
	if !ok || in.Text != "steer" {
		t.Fatalf("steer = %#v, %v", in, ok)
	}
}

func TestInputQueueIgnoresEmptyAttachments(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	if !q.Steer(Input{Text: "steer", Attachments: []string{" "}}) {
		t.Fatal("empty attachment must not reject steer")
	}
	if q.FollowUp(Input{Attachments: []string{" "}}) {
		t.Fatal("empty attachment must not create follow-up")
	}
}

func TestInputQueueSteerKeepsRichParts(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	if !q.Steer(Input{Parts: []llm.ContentPart{llm.ImageURL("https://example.com/image.png")}}) {
		t.Fatal("rich steer")
	}
	got := q.Runtime().Snapshot()
	if len(got) != 1 || len(got[0].Parts) != 2 || got[0].Parts[1].ImageURL == "" {
		t.Fatalf("runtime = %#v", got)
	}
	if got[0].Parts[0].Text != llm.ImageOnlyUserText {
		t.Fatalf("steer text part = %q, want %q", got[0].Parts[0].Text, llm.ImageOnlyUserText)
	}
}

type scriptedUsageLLM struct {
	result *llm.Result
	err    error
}

func (m scriptedUsageLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return m.result, m.err
}

func TestUsageAccountingLLMReportsUnaryUsageThroughSinkAndAccumulator(t *testing.T) {
	acc := &internalLLMUsageAccumulator{}
	ctx := WithInternalLLMUsageAccumulator(context.Background(), acc)
	var gotIn, gotOut int
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnUsage: func(in, out int) {
			gotIn += in
			gotOut += out
		},
	})
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	inner := wrapUsageAccountingLLM(scriptedUsageLLM{
		result: &llm.Result{
			Message: &msg,
			Usage:   &llm.Usage{InputTokens: 11, OutputTokens: 7},
		},
	})
	res, err := inner.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatal("expected usage on result")
	}
	if gotIn != 11 || gotOut != 7 {
		t.Fatalf("sink usage = %d/%d, want 11/7", gotIn, gotOut)
	}
	if snap := acc.Snapshot(); snap.InputTokens != 11 || snap.OutputTokens != 7 {
		t.Fatalf("accumulator = %+v, want input=11 output=7", snap)
	}
}

func TestUsageAccountingLLMIncludesCacheTokensInSinkContextUsage(t *testing.T) {
	acc := &internalLLMUsageAccumulator{}
	ctx := WithInternalLLMUsageAccumulator(context.Background(), acc)
	var gotIn, gotOut int
	var snapshotIn, snapshotOut int
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnUsage: func(in, out int) {
			gotIn += in
			gotOut += out
		},
		OnUsageSnapshot: func(in, out int) {
			snapshotIn = in
			snapshotOut = out
		},
	})
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	inner := wrapUsageAccountingLLM(scriptedUsageLLM{
		result: &llm.Result{
			Message: &msg,
			Usage: &llm.Usage{
				InputTokens:              46,
				CacheCreationInputTokens: 5517,
				CacheReadInputTokens:     30849,
				OutputTokens:             222,
			},
		},
	})
	if _, err := inner.Execute(ctx, nil, nil); err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if gotIn != 36412 || gotOut != 222 {
		t.Fatalf("sink usage = %d/%d, want 36412/222", gotIn, gotOut)
	}
	if snapshotIn != 36412 || snapshotOut != 222 {
		t.Fatalf("sink snapshot = %d/%d, want 36412/222", snapshotIn, snapshotOut)
	}
	if snap := acc.Snapshot(); snap.InputTokens != 46 || snap.CacheCreationInputTokens != 5517 ||
		snap.CacheReadInputTokens != 30849 || snap.OutputTokens != 222 {
		t.Fatalf("accumulator = %+v", snap)
	}
}

func TestUsageAccountingLLMAttachesErrorUsageToAccumulator(t *testing.T) {
	acc := &internalLLMUsageAccumulator{}
	ctx := WithInternalLLMUsageAccumulator(context.Background(), acc)
	var gotIn, gotOut int
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnUsage: func(in, out int) {
			gotIn += in
			gotOut += out
		},
	})
	wantErr := llm.WrapErrorWithUsageForTest(errors.New("boom"), &llm.Usage{InputTokens: 5, OutputTokens: 3})
	inner := wrapUsageAccountingLLM(scriptedUsageLLM{err: wantErr})
	_, err := inner.Execute(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if gotIn != 5 || gotOut != 3 {
		t.Fatalf("sink usage = %d/%d, want 5/3", gotIn, gotOut)
	}
	if snap := acc.Snapshot(); snap.InputTokens != 5 || snap.OutputTokens != 3 {
		t.Fatalf("accumulator = %+v, want input=5 output=3", snap)
	}
}

// scriptedRoundLLM answers a scripted sequence of results, one per model call.
type scriptedRoundLLM struct {
	mu      sync.Mutex
	results []*llm.Result
}

func (m *scriptedRoundLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.results) == 0 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg}, nil
	}
	res := m.results[0]
	m.results = m.results[1:]
	return res, nil
}

// One tool loop makes one model call per batch, and a call can itself take
// several physical requests. Result.Usage must still state one request — the
// one the conversation is now standing at — because that is the only figure a
// window reader may measure; the run's billing is the sum, and it belongs on
// Billed().
//
// Writing the running total onto Usage (which this loop did) put a 2x/3x
// prompt in front of the compaction threshold and the gauge, exactly the way a
// length-continue round sum did one layer down.
func TestOrchestrationReportsTheSettledRequestAndBillsEveryCall(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	// Call 1: a tool batch, one request (40k prompt).
	batch := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	// Call 2: the answer, and a length-continue: two rounds of 50k, billed 60k.
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	inner := &scriptedRoundLLM{results: []*llm.Result{
		{Message: &batch, Usage: &llm.Usage{InputTokens: 40000, OutputTokens: 100}},
		{
			Message:     &answer,
			Usage:       &llm.Usage{InputTokens: 50000, OutputTokens: 200},
			BilledUsage: &llm.Usage{InputTokens: 60000, OutputTokens: 200},
		},
	}}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatal("expected usage on the orchestrated result")
	}
	if got := res.Usage.InputTokens; got != 50000 {
		t.Fatalf("result usage = %d, want the settled request of the last call (50000), not the loop's total", got)
	}
	if got := res.Usage.OutputTokens; got != 200 {
		t.Fatalf("result output = %d, want the last call's own output (200)", got)
	}
	if got := res.Billed(); got == nil || got.InputTokens != 100000 || got.OutputTokens != 300 {
		t.Fatalf("billed = %+v, want every request of the loop: 40000+60000 prompt, 100+200 output", got)
	}

	// A single-call loop reports one request, so the billing view stays nil:
	// that path must not start carrying a duplicate of Usage.
	res, err = wrapToolOrchestrationLLM(&scriptedRoundLLM{results: []*llm.Result{
		{Message: &answer, Usage: &llm.Usage{InputTokens: 7000, OutputTokens: 80}},
	}}, st).Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.BilledUsage != nil {
		t.Fatalf("billed usage = %+v, want nil for a single request", res.BilledUsage)
	}
	if res.Usage == nil || res.Usage.InputTokens != 7000 {
		t.Fatalf("result usage = %+v, want the one request", res.Usage)
	}
}

// runawayToolLLM embeds noopLLM for llm.LLM satisfaction and overrides Execute.
// It asks for the tool on its first toolCalls calls and then returns a plain-text
// final answer, so an unbounded loop finishes on its own instead of hanging.
type runawayToolLLM struct {
	noopLLM
	mu        sync.Mutex
	calls     int
	toolCalls int
}

func (m *runawayToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.calls > m.toolCalls {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("final answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: fmt.Sprintf("call-%d", m.calls), Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func (m *runawayToolLLM) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func TestExecuteStopsATurnThatKeepsAskingTheModel(t *testing.T) {
	const limit = 3
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	inner := &runawayToolLLM{toolCalls: limit + 20}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	const wantMsg = "the turn stopped asking the model: it hit the per-turn model call limit"
	if err == nil || !strings.Contains(err.Error(), wantMsg) {
		t.Fatalf("execute err = %v (model calls = %d), want error containing %q", err, inner.count(), wantMsg)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want exactly %d (never above limit)", got, limit)
	}
}

func TestExecuteLeavesABoundedTurnAlone(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	batch := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	inner := &scriptedRoundLLM{results: []*llm.Result{{Message: &batch}, {Message: &answer}}}

	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer" {
		t.Fatalf("result = %+v, want the answer the model gave on the second call", res)
	}
}

func TestExecuteModelCallLimitIsSentinel(t *testing.T) {
	const limit = 3
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	inner := &runawayToolLLM{toolCalls: limit + 20}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if !errors.Is(err, ErrModelCallLimit) {
		t.Fatalf("execute err = %v, want errors.Is ErrModelCallLimit", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want %d", got, limit)
	}
}

func TestExecuteModelCallLimitReturnsUncommittedSteerToQueue(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "1")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	rt := NewTurnInputRuntime()
	calls := 0
	inner := llmExecFunc(func(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
		calls++
		if calls == 1 {
			rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("queued mid-turn")})
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-1", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
			})
			return &llm.Result{Message: &msg}, nil
		}
		return nil, errors.New("model called again after hitting the limit")
	})

	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if !errors.Is(err, ErrModelCallLimit) {
		t.Fatalf("execute err = %v, want ErrModelCallLimit", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if calls != 1 {
		t.Fatalf("model calls = %d, want 1", calls)
	}
	snap := rt.Snapshot()
	if len(snap) != 1 || llm.TextContent(snap[0].Parts...) != "queued mid-turn" {
		t.Fatalf("queue snapshot = %+v, want the uncommitted steer back in pending", snap)
	}
}

func TestNestedUsageAccumulatorPropagatesToOuterAccumulator(t *testing.T) {
	outer := llm.NewUsageAccumulator()
	ctx := llm.WithUsageAccumulator(context.Background(), outer)
	inner := llm.NewUsageAccumulator()
	ctx = llm.WithUsageAccumulator(ctx, inner)

	inner.Observe(8, 6)

	if snap := inner.Snapshot(); snap.InputTokens != 8 || snap.OutputTokens != 6 {
		t.Fatalf("inner accumulator = %+v, want input=8 output=6", snap)
	}
	if snap := outer.Snapshot(); snap.InputTokens != 8 || snap.OutputTokens != 6 {
		t.Fatalf("outer accumulator = %+v, want input=8 output=6", snap)
	}
}

// TestUsageAccountingLLMSkipsSinkWhenNoAccumulator verifies that an LLM call
// running with a TUI sink but no run accumulator (e.g. the goal-continuation
// evaluator in the supervisor runCtx) does NOT forward usage to the sink. Such
// calls have no accumulator to reach res.Summary.Usage, so forwarding to the
// sink would leak into the live token stream (Working line / footer) without
// reaching the authoritative final, making Working overshoot Worked-for and -
// after end-of-run reconciliation - collapsing the cumulative footer onto the
// single-run final.
func TestUsageAccountingLLMSkipsSinkWhenNoAccumulator(t *testing.T) {
	var gotIn, gotOut int
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnUsage: func(in, out int) {
			gotIn += in
			gotOut += out
		},
	})
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	inner := wrapUsageAccountingLLM(scriptedUsageLLM{
		result: &llm.Result{
			Message: &msg,
			Usage:   &llm.Usage{InputTokens: 11, OutputTokens: 7},
		},
	})
	res, err := inner.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatal("expected usage on result")
	}
	if gotIn != 0 || gotOut != 0 {
		t.Fatalf("sink usage = %d/%d, want 0/0 (no accumulator => no sink report)", gotIn, gotOut)
	}
}

func TestUsageAccountingWrapperDoesNotAdvertiseCompactionForLocalClient(t *testing.T) {
	wrapped := wrapUsageAccountingLLM(scriptedUsageLLM{})
	if _, ok := wrapped.(llm.ContextCompactor); ok {
		t.Fatalf("local client wrapper %T incorrectly advertises remote compaction", wrapped)
	}
}

// TestConcurrentLoadAndPermissionEvaluationDoNotRace pins a property the R2
// and R3 lock splits both had to preserve: Load's reassignment of the
// permission runtime must stay mutually exclusive with a concurrent
// permission evaluation reading it. Before R2 a single r.mu covered both for
// free; R2 (briefly) restored that by nesting a perm sub-lock inside
// loadLocked; R3 moved permissionStore/permissionEngine into safety.Runtime,
// which now guards them with its own internal lock instead, so Runner no
// longer needs to borrow any lock of its own for this. This test's job is to
// run Load and permission evaluation concurrently under -race so a future
// regression in whichever mechanism is current fails loudly instead of
// merely by inspection.
func TestConcurrentLoadAndPermissionEvaluationDoNotRace(t *testing.T) {
	home := t.TempDir()
	r := &Runner{Deps: (&Deps{Home: home}).WithConfig(&appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "qwen-test",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	})}
	// Deliberately do not pre-Load: the permission runtime's store/engine
	// start nil, so the first concurrent Load and the first concurrent
	// permission evaluation race to initialize them via safety.Runtime's
	// check-then-create. A pre-populated store would make every later Load a
	// no-op reassignment and hide exactly the race this test exists to catch.
	const iterations = 50
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_ = r.Load()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_ = r.EvaluatePermissionForSession("session-a", "shell", "go test ./...")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_ = r.ExplainPermissionForSession("session-b", "edit_file", "/repo/main.go")
			_ = r.PermissionSnapshot()
		}
	}()
	wg.Wait()
}

func TestMain(m *testing.M) {
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if cat, err := llm.Parse(data); err == nil {
			llm.SetGlobalCatalogForTest(cat)
		}
	}
	os.Exit(m.Run())
}

func TestMCPAnnotationsDefaultConservatively(t *testing.T) {
	missing := inferMCPToolMeta("server", "tool", map[string]any{})
	if !missing.Destructive || missing.ReadOnly || missing.DestructiveHint != nil {
		t.Fatalf("missing annotations must default destructive: %+v", missing)
	}

	readOnly := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
	})
	if readOnly.Destructive || !readOnly.ReadOnly || readOnly.ReadOnlyHint == nil || !*readOnly.ReadOnlyHint {
		t.Fatalf("read-only annotation not honored: %+v", readOnly)
	}
	if readOnly.OpenWorldHint == nil || *readOnly.OpenWorldHint {
		t.Fatalf("open-world hint was not preserved: %+v", readOnly)
	}

	destructiveWins := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"readOnlyHint": true, "destructiveHint": true},
	})
	if !destructiveWins.Destructive || destructiveWins.ReadOnly {
		t.Fatalf("destructive=true must win: %+v", destructiveWins)
	}

	explicitNonDestructive := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"destructiveHint": false, "idempotentHint": true},
	})
	if !explicitNonDestructive.Destructive || explicitNonDestructive.ReadOnly || explicitNonDestructive.IdempotentHint == nil || !*explicitNonDestructive.IdempotentHint {
		t.Fatalf("missing open-world annotation must remain approval-gated: %+v", explicitNonDestructive)
	}

	explicitClosedWorld := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"destructiveHint": false, "openWorldHint": false, "idempotentHint": true},
	})
	if explicitClosedWorld.Destructive || !explicitClosedWorld.ReadOnly || !explicitClosedWorld.ConcurrencySafe {
		t.Fatalf("closed-world non-destructive annotations not honored: %+v", explicitClosedWorld)
	}
}

func TestMCPAnnotations_ConcurrencySafeOnlyWhenIdempotentAndReadOnly(t *testing.T) {
	// readOnlyHint=true but no idempotentHint → not concurrency-safe
	readOnlyOnly := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"readOnlyHint": true},
	})
	if readOnlyOnly.ConcurrencySafe {
		t.Fatal("read-only without idempotent should not be concurrency-safe")
	}

	// idempotentHint=true but not readOnly → not concurrency-safe
	idempotentOnly := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"idempotentHint": true},
	})
	if idempotentOnly.ConcurrencySafe {
		t.Fatal("idempotent without read-only should not be concurrency-safe")
	}

	// both readOnlyHint=true and idempotentHint=true → concurrency-safe
	readOnlyAndIdempotent := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"readOnlyHint": true, "idempotentHint": true},
	})
	if !readOnlyAndIdempotent.ConcurrencySafe {
		t.Fatal("read-only + idempotent should be concurrency-safe")
	}

	// A non-destructive hint still needs an explicit closed-world hint.
	nonDestructiveAndIdempotent := inferMCPToolMeta("server", "tool", map[string]any{
		"annotations": map[string]any{"destructiveHint": false, "idempotentHint": true},
	})
	if nonDestructiveAndIdempotent.ConcurrencySafe {
		t.Fatal("missing open-world hint must not be concurrency-safe")
	}
}

type noopLLM struct{}

func (noopLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestPipelineParts(t *testing.T) {
	orig := []llm.ContentPart{llm.ImageURL("https://example.test/a.png"), llm.Text("old")}
	got := pipelineParts("new", orig)
	if got[1].Text != "new" || orig[1].Text != "old" {
		t.Fatalf("parts=%#v original=%#v", got, orig)
	}
	got = pipelineParts("first", []llm.ContentPart{llm.ImageBase64("image/png", "AAAA")})
	if len(got) != 2 || got[0].Type != llm.ContentTypeText || got[0].Text != "first" {
		t.Fatalf("parts=%#v", got)
	}
}

type pipelineLLM struct {
	replies []string
	seen    [][]llm.ContentPart
}

func (s *pipelineLLM) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if len(msgs) > 0 {
		s.seen = append(s.seen, append([]llm.ContentPart(nil), msgs[len(msgs)-1].Parts...))
	}
	reply := "ok"
	if len(s.replies) > 0 {
		reply, s.replies = s.replies[0], s.replies[1:]
	}
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text(reply)}}}, nil
}

func pipelineRunner(t *testing.T, l *pipelineLLM) *Runner {
	t.Helper()
	a, err := agent.New(l, "main", "desc")
	if err != nil {
		t.Fatal(err)
	}
	return &Runner{Deps: (&Deps{Home: t.TempDir(), AgentName: "main"}).WithConfig(&appcfg.Root{Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{"main": {}}}}), main: a, mainCfg: AgentConfigYAML{Description: "desc"}}
}

func TestRunPipeline(t *testing.T) {
	if _, _, err := RunPipeline(context.Background(), nil, nil, hook.HookContext{}, "x", nil); err == nil || !strings.Contains(err.Error(), "nil runner") {
		t.Fatalf("err=%v", err)
	}
	l := &pipelineLLM{replies: []string{"plain"}}
	p := hook.NewAgentPipeline()
	p.Add("pre", func(_ context.Context, phase string, hc hook.HookContext, text string) (hook.PreHookResult, error) {
		if phase != "pre" || hc.SessionID != "s1" {
			t.Fatalf("phase=%q context=%+v", phase, hc)
		}
		return hook.PreHookResult{Text: text + " hooked"}, nil
	})
	res, pre, err := RunPipeline(context.Background(), pipelineRunner(t, l), p, hook.HookContext{SessionID: "s1"}, "input", nil)
	if err != nil || res.TextContent() != "plain" || pre.Text != "input hooked" || len(l.seen) == 0 || llm.TextContent(l.seen[0]...) != "input hooked" {
		t.Fatalf("res=%v pre=%+v seen=%#v err=%v", res, pre, l.seen, err)
	}

	l = &pipelineLLM{replies: []string{"content"}}
	res, pre, err = RunPipeline(context.Background(), pipelineRunner(t, l), nil, hook.HookContext{}, "content text", []llm.ContentPart{llm.ImageURL("https://example.test/i.png")})
	if err != nil || res.TextContent() != "content" || pre.Text != "content text" || len(l.seen) == 0 || len(l.seen[0]) != 2 || l.seen[0][0].Text != "content text" {
		t.Fatalf("res=%v pre=%+v seen=%#v err=%v", res, pre, l.seen, err)
	}
}

func TestRunPipelinePreHookError(t *testing.T) {
	want := errors.New("pre failed")
	p := hook.NewAgentPipeline()
	p.Add("pre", func(context.Context, string, hook.HookContext, string) (hook.PreHookResult, error) {
		return hook.PreHookResult{}, want
	})
	if _, _, err := RunPipeline(context.Background(), pipelineRunner(t, &pipelineLLM{}), p, hook.HookContext{}, "x", nil); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

// TestPlanModeE2EFullCycle exercises the cross-package plan-mode lifecycle:
// enter_plan_mode tool → ActionHook approval → modestore stash →
// planModeLLM injects per-turn reminder + AllowedPlanPath ctx →
// GuardWrite blocks non-plan paths but allows the plan file →
// exit_plan_mode tool → ActionHook approval → restored mode + prompt-rules persisted.
func TestPlanModeE2EFullCycle(t *testing.T) {
	home := t.TempDir()
	sid := "e2e-plan-cycle"
	baseCtx := llm.WithAgentSessionID(context.Background(), sid)

	st := toolpkg.NewState()
	hookCalls := map[string]int{}
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		hookCalls[kind]++
		if kind == "exit_plan_mode" && toolpkg.ApprovedActionIDFromContext(ctx) != "" {
			return toolpkg.ApprovedActionIDFromContext(ctx), false, nil
		}
		return "act-" + kind, true, nil
	})

	enterTool, exitTool, err := toolpkg.NewPlanModeTools(st, home)
	if err != nil {
		t.Fatalf("ctor: %v", err)
	}

	// --- Step 1: enter_plan_mode without prior approval → RequiresActionError ---
	if _, err := enterTool.Handle(baseCtx, `{}`); err == nil {
		t.Fatal("expected RequiresActionError for enter_plan_mode")
	} else {
		var rae *toolpkg.RequiresActionError
		if !errors.As(err, &rae) || rae.ActionKind != "enter_plan_mode" {
			t.Fatalf("expected RequiresActionError, got %T %v", err, err)
		}
	}
	if hookCalls["enter_plan_mode"] != 1 {
		t.Fatalf("enter hook calls=%d want 1", hookCalls["enter_plan_mode"])
	}

	// --- Step 2: approved enter_plan_mode mutates modestore and returns plan_file ---
	enterApproved := toolpkg.WithApprovedActionID(baseCtx, "act-enter_plan_mode")
	rawEnter, err := enterTool.Handle(enterApproved, `{}`)
	if err != nil {
		t.Fatalf("approved enter handle: %v", err)
	}
	var enterResp map[string]any
	if err := json.Unmarshal([]byte(rawEnter.(string)), &enterResp); err != nil {
		t.Fatalf("decode enter response: %v", err)
	}
	// When no plan exists yet, plan_file should be empty so the LLM must
	// choose a descriptive name instead of overwriting plan.md.
	planFile, _ := enterResp["plan_file"].(string)
	if planFile != "" {
		t.Fatalf("plan_file should be empty when no plan exists, got %q", planFile)
	}
	stPost, _ := state.Get(home, sid)
	if stPost.Mode != state.ModePlan {
		t.Fatalf("Mode=%v want plan", stPost.Mode)
	}
	if stPost.PrePlanMode != state.ModeAgent {
		t.Fatalf("PrePlanMode=%v want agent", stPost.PrePlanMode)
	}
	if stPost.PlanTurnCount != 0 {
		t.Fatalf("PlanTurnCount=%d want 0", stPost.PlanTurnCount)
	}

	// --- Step 3: planModeLLM injects full reminder + AllowedPlanPath on turn 0 ---
	innerLLM := &capturingLLM{}
	wrapped := wrapPlanModeLLM(innerLLM, home)
	if _, err := wrapped.Execute(baseCtx, []llm.Message{llm.UserMessage(llm.Text("design"))}, nil); err != nil {
		t.Fatalf("planModeLLM execute: %v", err)
	}
	if innerLLM.calls != 1 {
		t.Fatalf("inner not called: %d", innerLLM.calls)
	}
	body := innerLLM.gotMsgs[len(innerLLM.gotMsgs)-1].Parts[0].Text
	if !strings.Contains(body, "<system-reminder>") {
		t.Fatalf("missing reminder envelope: %q", body)
	}
	if !strings.Contains(body, "PLAN MODE ACTIVE") {
		t.Fatalf("turn-0 should get full reminder: %q", body)
	}
	allowed := toolpkg.AllowedPlanPathFromContext(innerLLM.gotCtx)
	wantDir := state.PlanDir("", home)
	if allowed == "" || allowed != wantDir {
		t.Fatalf("AllowedPlanPath not wired: got %q want %q", allowed, wantDir)
	}
	// PlanTurnCount is no longer incremented by planModeLLM (deprecated in
	// favor of stateless transcript-derived counting). It stays at 0.
	stAfterTurn, _ := state.Get(home, sid)
	if stAfterTurn.PlanTurnCount != 0 {
		t.Fatalf("PlanTurnCount=%d want 0 (deprecated, not incremented)", stAfterTurn.PlanTurnCount)
	}

	// --- Step 4: write a descriptive-named plan file (as the LLM should) ---
	planDir := state.PlanDir("", home)
	planFile = filepath.Join(planDir, "001-fix-cache-hit-rate.md")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	if err := os.WriteFile(planFile, []byte("# Plan\n- step 1\n"), 0o600); err != nil {
		t.Fatalf("write plan file: %v", err)
	}
	// The conversation owns the file it just wrote, so its plan set resolves
	// to it — not to some other file in the shared directory.
	if err := state.RecordPlanOwnership(home, sid, planFile); err != nil {
		t.Fatalf("RecordPlanOwnership: %v", err)
	}
	if got := state.PlanSetForSession("", home, sid).EntryPath(); got != planFile {
		t.Fatalf("plan set entry=%q want %q after writing the plan", got, planFile)
	}

	// --- Step 5: plan mode has no write wall; the plan file is recorded ---
	planCtx := toolpkg.WithMode(toolpkg.WithAllowedPlanPath(baseCtx, planDir), "plan")
	// Plan mode does not refuse a path outside the plan directory: restraint is
	// the reminder's job, not a gate's (owner ruling 2026-11-30).
	nonPlan := filepath.Join(string(filepath.Separator), "e2e-project", "evil.txt")
	if err := st.GuardWrite(planCtx, nonPlan); err != nil {
		t.Fatalf("plan mode refused a non-plan path: %v", err)
	}
	if err := st.GuardWrite(planCtx, planFile); err != nil {
		t.Fatalf("GuardWrite blocked plan file: %v", err)
	}
	// A second, semantically-named plan file inside the dir is also writable.
	altPlan := filepath.Join(planDir, "revised-approach.md")
	if err := st.GuardWrite(planCtx, altPlan); err != nil {
		t.Fatalf("GuardWrite blocked new plan file in dir: %v", err)
	}
	// The generic plan.md name must also be blocked to prevent overwrites.
	genericPlan := filepath.Join(planDir, "plan.md")
	if err := st.GuardWrite(planCtx, genericPlan); err != nil {
		t.Fatalf("GuardWrite blocked generic plan.md (it should be allowed in plan dir): %v", err)
	}

	// --- Step 6: exit_plan_mode without approval → RequiresActionError ---
	if _, err := exitTool.Handle(baseCtx, `{}`); err == nil {
		t.Fatal("expected RequiresActionError for exit_plan_mode")
	} else {
		var rae2 *toolpkg.RequiresActionError
		if !errors.As(err, &rae2) || rae2.ActionKind != "exit_plan_mode" {
			t.Fatalf("expected RequiresActionError, got %T %v", err, err)
		}
	}
	if hookCalls["exit_plan_mode"] != 1 {
		t.Fatalf("exit hook calls=%d want 1", hookCalls["exit_plan_mode"])
	}

	// --- Step 7: approved exit_plan_mode restores PrePlanMode ---
	exitApproved := toolpkg.WithApprovedActionID(baseCtx, "act-exit_plan_mode")
	rawExit, err := exitTool.Handle(exitApproved, `{}`)
	if err != nil {
		t.Fatalf("approved exit handle: %v", err)
	}
	var exitResp map[string]any
	if err := json.Unmarshal([]byte(rawExit.(string)), &exitResp); err != nil {
		t.Fatalf("decode exit response: %v", err)
	}
	if exitResp["mode"] != "agent" {
		t.Fatalf("exit mode=%v want agent", exitResp["mode"])
	}
	stFinal, _ := state.Get(home, sid)
	if stFinal.Mode != state.ModeAgent {
		t.Fatalf("final Mode=%v want agent", stFinal.Mode)
	}
	if string(stFinal.PrePlanMode) != "" {
		t.Fatalf("PrePlanMode not cleared: %v", stFinal.PrePlanMode)
	}
	if stFinal.PlanTurnCount != 0 {
		t.Fatalf("PlanTurnCount not cleared: %d", stFinal.PlanTurnCount)
	}

	// --- Step 8: after exit the loop moves to its implementation half ---
	// Plan mode itself is over (no PLAN MODE reminder, writes are unrestricted
	// again), but the agent is now told to record the implementation status
	// back into the plan file, and the plan file stays writable so it can.
	innerLLM2 := &capturingLLM{}
	wrapped2 := wrapPlanModeLLM(innerLLM2, home)
	if _, err := wrapped2.Execute(baseCtx, []llm.Message{llm.UserMessage(llm.Text("plain"))}, nil); err != nil {
		t.Fatalf("post-exit execute: %v", err)
	}
	body2 := innerLLM2.gotMsgs[len(innerLLM2.gotMsgs)-1].Parts[0].Text
	if strings.Contains(body2, "PLAN MODE ACTIVE") {
		t.Fatalf("plan-mode reminder leaked after exit: %q", body2)
	}
	if !strings.Contains(body2, planImplementationReminderMarker) {
		t.Fatalf("implementation reminder missing after exit: %q", body2)
	}
	if err := st.GuardWrite(toolpkg.WithAllowedPlanPath(baseCtx, planDir), planFile); err != nil {
		t.Fatalf("plan file must stay writable after exit: %v", err)
	}

	// --- Step 9: recording the implementation closes the loop ---
	content, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatalf("read plan: %v", err)
	}
	record := string(content) + "\n\n" + state.ImplementationHeading + "\n\nLanded in foo.go; go test ./... passes.\n"
	if err := os.WriteFile(planFile, []byte(record), 0o600); err != nil {
		t.Fatalf("record implementation: %v", err)
	}
	innerLLM3 := &capturingLLM{}
	wrapped3 := wrapPlanModeLLM(innerLLM3, home)
	if _, err := wrapped3.Execute(baseCtx, []llm.Message{llm.UserMessage(llm.Text("plain"))}, nil); err != nil {
		t.Fatalf("post-record execute: %v", err)
	}
	body3 := innerLLM3.gotMsgs[len(innerLLM3.gotMsgs)-1].Parts[0].Text
	if strings.Contains(body3, "system-reminder") {
		t.Fatalf("reminder should stop once the plan records its implementation: %q", body3)
	}
}

func exitedPlanState(t *testing.T, home, sid string) {
	t.Helper()
	if err := state.Set(home, sid, state.State{
		Mode:          state.ModeAgent,
		HasExitedPlan: true,
	}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
}

// writeOwnedPlanFile writes one plan file into the conversation's plans/
// directory and records it as its own: what write_file does in production
// through RecordPlanWrite, and what makes the file resolvable as a plan.
func writeOwnedPlanFile(home, sid, name, content string) error {
	path := filepath.Join(state.PlanDir("", home), name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	return state.RecordPlanOwnership(home, sid, path)
}

func writePlan(t *testing.T, home, sid, content string) {
	t.Helper()
	if err := writeOwnedPlanFile(home, sid, "001-plan.md", content); err != nil {
		t.Fatalf("writePlan: %v", err)
	}
}

func lastReminderBody(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].IsMeta {
			return llm.TextContent(msgs[i].Parts...)
		}
	}
	return ""
}

func TestImplementationReminderInjectedAfterExitingPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "impl-1"
	exitedPlanState(t, home, sid)
	writePlan(t, home, sid, "# Plan\n\n- [ ] do the thing\n")

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go implement it"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	body := lastReminderBody(inner.gotMsgs)
	if !strings.Contains(body, planImplementationReminderMarker) {
		t.Fatalf("implementation reminder missing: %q", body)
	}
	if !strings.Contains(body, state.ImplementationHeading) {
		t.Fatalf("reminder must name the canonical heading: %q", body)
	}
	if toolpkg.AllowedPlanPathFromContext(inner.gotCtx) == "" {
		t.Fatalf("plan directory must stay writable while implementing")
	}
}

func TestImplementationReminderStopsOnceRecorded(t *testing.T) {
	home := t.TempDir()
	sid := "impl-2"
	exitedPlanState(t, home, sid)
	writePlan(t, home, sid, "# Plan\n\n- [x] do the thing\n\n"+state.ImplementationHeading+"\n\nDone in foo.go.\n")

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("anything else?"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body := lastReminderBody(inner.gotMsgs); body != "" {
		t.Fatalf("loop already closed, reminder should not appear: %q", body)
	}
}

func TestImplementationReminderSkippedWithoutPlanOrExit(t *testing.T) {
	home := t.TempDir()
	sid := "impl-3"
	exitedPlanState(t, home, sid)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body := lastReminderBody(inner.gotMsgs); body != "" {
		t.Fatalf("no plan file: reminder should not appear: %q", body)
	}

	sid2 := "impl-4"
	setMode(t, home, sid2, state.ModeAgent, 0)
	writePlan(t, home, sid, "# Plan\n")
	inner2 := &capturingLLM{}
	w2 := wrapPlanModeLLM(inner2, home)
	ctx2 := llm.WithAgentSessionID(context.Background(), sid2)
	if _, err := w2.Execute(ctx2, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body := lastReminderBody(inner2.gotMsgs); body != "" {
		t.Fatalf("never planned: reminder should not appear: %q", body)
	}
}

func TestImplementationReminderThrottledBetweenTurns(t *testing.T) {
	home := t.TempDir()
	sid := "impl-5"
	exitedPlanState(t, home, sid)
	writePlan(t, home, sid, "# Plan\n")

	prior := llm.Message{
		Role:   llm.RoleUser,
		Parts:  []llm.ContentPart{llm.Text("<system-reminder>\n" + planImplementationReminderMarker + ": update the plan file.\n</system-reminder>")},
		IsMeta: true,
	}
	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	msgs := []llm.Message{prior, llm.UserMessage(llm.Text("next"))}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("recent reminder should throttle the next injection: %+v", inner.gotMsgs)
	}
}

func TestImplementationReminderSkippedForSubagents(t *testing.T) {
	home := t.TempDir()
	sid := "impl-6"
	exitedPlanState(t, home, sid)
	writePlan(t, home, sid, "# Plan\n")

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := toolpkg.WithSubagentType(llm.WithAgentSessionID(context.Background(), sid), "general-purpose")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("research"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body := lastReminderBody(inner.gotMsgs); body != "" {
		t.Fatalf("subagent must not own the parent's plan loop: %q", body)
	}
}

func TestHasImplementationRecord(t *testing.T) {
	if state.HasImplementationRecord("# Plan\n\nmentions " + state.ImplementationHeading + " inline\n") {
		t.Fatalf("prose mention must not count as a record")
	}
	if !state.HasImplementationRecord("# Plan\n\n" + state.ImplementationHeading + "\n\nlanded\n") {
		t.Fatalf("heading line must count as a record")
	}
}

type capturingLLM struct {
	gotMsgs  []llm.Message
	gotCtx   context.Context
	gotTools []*llm.Tool
	calls    int
}

type planWriteThenDoneLLM struct {
	captured [][]llm.Message
}

func (m *planWriteThenDoneLLM) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.captured = append(m.captured, append([]llm.Message(nil), msgs...))
	if len(m.captured) == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-write",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "write_file", Arguments: `{}`},
		})
		return &llm.Result{Message: &msg}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plan complete")})
	return &llm.Result{Message: &msg}, nil
}

func (c *capturingLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	c.calls++
	c.gotCtx = ctx
	c.gotMsgs = append([]llm.Message(nil), msgs...)
	c.gotTools = tools
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant}}, nil
}

func setMode(t *testing.T, home, sid string, mode state.Mode, turn int) {
	t.Helper()
	if err := state.Set(home, sid, state.State{
		Mode:          mode,
		Phase:         "plan",
		PrePlanMode:   state.ModeAgent,
		PlanTurnCount: turn,
	}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
}

// planReminderMetaMsg builds a minimal IsMeta user message that resembles a
// persisted plan-mode reminder, for use in transcript-derived test fixtures.
func planReminderMetaMsg(kind string) llm.Message {
	text := "Plan mode active. sparse reminder."
	if kind == "full" {
		text = "PLAN MODE ACTIVE - read carefully."
	}
	return llm.Message{
		Role:   llm.RoleUser,
		Parts:  []llm.ContentPart{llm.Text("<system-reminder>\n" + text + "\n</system-reminder>")},
		IsMeta: true,
	}
}

func TestPlanModeLLMPassThroughWhenNotPlan(t *testing.T) {
	home := t.TempDir()
	sid := "s1"
	setMode(t, home, sid, state.ModeAgent, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	msgs := []llm.Message{llm.UserMessage(llm.Text("hello"))}

	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != 1 || !strings.Contains(inner.gotMsgs[0].Parts[0].Text, "hello") {
		t.Fatalf("msgs mutated when not plan mode: %+v", inner.gotMsgs)
	}
	if strings.Contains(inner.gotMsgs[0].Parts[0].Text, "system-reminder") {
		t.Fatalf("reminder injected in agent mode")
	}
}

func TestPlanModeLLMInjectsReminderInPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "s2"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	msgs := []llm.Message{llm.UserMessage(llm.Text("draft a plan"))}

	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Reminder is now an independent IsMeta message at the end.
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	body := last.Parts[0].Text
	if !strings.Contains(body, "<system-reminder>") {
		t.Fatalf("missing reminder envelope: %q", body)
	}
	if !strings.Contains(body, "PLAN MODE ACTIVE") {
		t.Fatalf("full reminder expected on turn 0: %q", body)
	}
	if !last.IsMeta {
		t.Fatalf("reminder message should have IsMeta=true")
	}
}

func TestPlanModeLLMReminderKeepsStablePrefixAcrossToolIterations(t *testing.T) {
	home := t.TempDir()
	sid := "stable-tool-prefix"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &multiCaptureLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-stable-tools")

	enterCall := llm.AssistantMessage(nil, llm.ToolCall{
		ID:       "call-enter",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "enter_plan_mode", Arguments: `{}`},
	})
	firstSession := []llm.Message{
		llm.UserMessage(llm.Text("repair the plan")),
		enterCall,
		llm.ToolResultMessage("call-enter", llm.Text(`{"mode":"plan"}`)),
	}
	if _, err := w.Execute(ctx, firstSession, nil); err != nil {
		t.Fatalf("first execute: %v", err)
	}
	firstRequest := inner.captured[0]
	if got := firstRequest[len(firstRequest)-1]; !isPlanReminderMessage(got) {
		t.Fatalf("first request must end with the newly active reminder, got: %+v", got)
	}
	// Reproduces write_file creating the plan between requests. The reminder
	// must not be rebuilt with a different "plan exists" variant afterward.
	if err := writeOwnedPlanFile(home, sid, "001-new.md", "# Newly written plan"); err != nil {
		t.Fatalf("write plan: %v", err)
	}

	editCall := llm.AssistantMessage(nil, llm.ToolCall{
		ID:       "call-edit",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "edit_file", Arguments: `{"file_path":"plan.md"}`},
	})
	secondSession := append(append([]llm.Message(nil), firstSession...),
		editCall,
		llm.ToolResultMessage("call-edit", llm.Text("ok")),
	)
	if _, err := w.Execute(ctx, secondSession, nil); err != nil {
		t.Fatalf("second execute: %v", err)
	}
	secondRequest := inner.captured[1]

	// Everything sent in request 1 must remain byte-for-byte/order stable at
	// the front of request 2. This is both the Responses tool-history contract
	// and the condition needed for the provider's prompt cache to keep hitting.
	if len(secondRequest) != len(firstRequest)+2 {
		t.Fatalf("second request has %d messages, want %d", len(secondRequest), len(firstRequest)+2)
	}
	if !reflect.DeepEqual(secondRequest[:len(firstRequest)], firstRequest) {
		t.Fatalf("plan reminder moved across tool iterations:\nfirst:  %+v\nsecond: %+v", firstRequest, secondRequest)
	}
	if got := secondRequest[len(secondRequest)-1]; got.Role != llm.RoleTool || got.ToolCallID != "call-edit" {
		t.Fatalf("tool result must remain the final input item, got: %+v", got)
	}

	// A steer is another suffix item; it must not move the already-visible
	// reminder or invalidate the cached prefix either.
	thirdSession := append(append([]llm.Message(nil), secondSession...), llm.UserMessage(llm.Text("also cover stale plans")))
	if _, err := w.Execute(ctx, thirdSession, nil); err != nil {
		t.Fatalf("third execute: %v", err)
	}
	thirdRequest := inner.captured[2]
	if len(thirdRequest) != len(secondRequest)+1 {
		t.Fatalf("third request has %d messages, want %d", len(thirdRequest), len(secondRequest)+1)
	}
	if !reflect.DeepEqual(thirdRequest[:len(secondRequest)], secondRequest) {
		t.Fatalf("prior request is not an exact prefix after steer:\nsecond: %+v\nthird:  %+v", secondRequest, thirdRequest)
	}
}

func TestPlanModeToolOrchestrationKeepsWriteFileHistoryAsExactPrefix(t *testing.T) {
	home := t.TempDir()
	sid := "active-tool-prefix"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &planWriteThenDoneLLM{}
	tools := toolpkg.NewState(home)
	writeTool, err := llm.NewTool("write_file", "write the plan", func(context.Context, *struct{}) (string, error) {
		if err := writeOwnedPlanFile(home, sid, "001-tool.md", "# Written by tool orchestration"); err != nil {
			return "", err
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("new write_file tool: %v", err)
	}
	w := wrapToolOrchestrationLLM(wrapPlanModeLLM(inner, home), tools)
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-write-prefix")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("write the plan"))}, []*llm.Tool{writeTool}); err != nil {
		t.Fatalf("orchestrated execute: %v", err)
	}
	if len(inner.captured) != 2 {
		t.Fatalf("captured %d LLM requests, want 2", len(inner.captured))
	}
	firstRequest, secondRequest := inner.captured[0], inner.captured[1]
	if len(secondRequest) != len(firstRequest)+2 {
		t.Fatalf("second request has %d messages, want %d", len(secondRequest), len(firstRequest)+2)
	}
	if !reflect.DeepEqual(secondRequest[:len(firstRequest)], firstRequest) {
		t.Fatalf("write_file continuation changed request prefix:\nfirst:  %+v\nsecond: %+v", firstRequest, secondRequest)
	}
	if got := secondRequest[len(secondRequest)-1]; got.Role != llm.RoleTool || got.ToolCallID != "call-write" {
		t.Fatalf("tool result must remain final, got: %+v", got)
	}
}

func TestPlanModeLLMWiresAllowedPlanPathCtx(t *testing.T) {
	home := t.TempDir()
	sid := "s3"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("x"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	allowed := toolpkg.AllowedPlanPathFromContext(inner.gotCtx)
	if allowed == "" {
		t.Fatalf("AllowedPlanPath not wired into downstream ctx")
	}
	if got, want := allowed, state.PlanDir("", home); got != want {
		t.Fatalf("allowed path %q want %q", got, want)
	}
}

// TestPlanModeReminderNamesOnlyTheConversationsPlan pins the reminder side of the
// cross-conversation leak: the plan directory is shared, so the reminder must
// name the plan file THIS conversation wrote — never a newer file another
// conversation dropped into the same directory.
func TestPlanModeReminderNamesOnlyTheConversationsPlan(t *testing.T) {
	home := t.TempDir()
	setMode(t, home, "sid-a", state.ModePlan, 0)
	seedPlanFile(t, home, "sid-a", "001-mine.md", "# Mine\n")
	// Another conversation's plan, in the same directory and written later.
	theirs := seedPlanFile(t, home, "sid-b", "999-theirs.md", "# Theirs\n")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(theirs, future, future); err != nil {
		t.Fatalf("chtimes theirs: %v", err)
	}

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), "sid-a")

	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("design"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	body := lastReminderBody(inner.gotMsgs)
	planDir := state.PlanDir("", home)
	if !strings.Contains(body, planDir) {
		t.Fatalf("reminder must name the plans directory %q: %q", planDir, body)
	}
	if !strings.Contains(body, "001-mine.md") {
		t.Fatalf("reminder must name the conversation's own plan: %q", body)
	}
	if strings.Contains(body, "999-theirs.md") {
		t.Fatalf("reminder must not name another conversation's plan: %q", body)
	}
	if got, want := toolpkg.AllowedPlanPathFromContext(inner.gotCtx), planDir; got != want {
		t.Fatalf("AllowedPlanPath=%q want %q", got, want)
	}
}

func TestPlanModeLLMThrottlesWithinWindow(t *testing.T) {
	home := t.TempDir()
	sid := "s4"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	// A persisted plan-reminder from a previous turn is present in the
	// transcript-derived msgs, followed by a single human turn (< 5). The
	// throttle must skip re-injection and pass the msgs through unchanged.
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("first turn")),
		planReminderMetaMsg("full"),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")}),
		llm.UserMessage(llm.Text("second turn")), // 1 human turn since reminder
	}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("throttle should pass msgs through unchanged: got %d msgs want %d", len(inner.gotMsgs), len(msgs))
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	if last.IsMeta {
		t.Fatalf("throttle should NOT inject a new reminder, but last msg is IsMeta")
	}
}

func TestPlanModeLLMInjectsAfterThrottleWindow(t *testing.T) {
	home := t.TempDir()
	sid := "s4b"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	// 5 human turns since the last reminder -> throttle window expired, inject.
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("t0")),
		planReminderMetaMsg("full"),
	}
	for i := 1; i <= planModeTurnsBetweenReminders; i++ {
		msgs = append(msgs,
			llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
			llm.UserMessage(llm.Text("u")),
		)
	}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	if !last.IsMeta || !strings.Contains(last.Parts[0].Text, "system-reminder") {
		t.Fatalf("expected injected reminder after throttle window, got: %+v", last)
	}
}

func TestPlanModeLLMStatelessKind(t *testing.T) {
	home := t.TempDir()
	sid := "s5"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	// reminderCount (prior reminders in session) -> expected kind.
	// full when count%5==0 (1st, 6th, 11th reminder), sparse otherwise.
	cases := []struct{ count, wantFull int }{
		{0, 1},  // 1st reminder -> full
		{1, 0},  // 2nd -> sparse
		{4, 0},  // 5th -> sparse
		{5, 1},  // 6th -> full
		{10, 1}, // 11th -> full
	}
	for _, c := range cases {
		inner.gotMsgs = nil
		// Place c.count prior reminders, then enough human turns (>= 5) after
		// the last one so the throttle window has expired and injection is
		// allowed. The kind is derived from reminderCount alone.
		msgs := []llm.Message{llm.UserMessage(llm.Text("seed"))}
		for i := 0; i < c.count; i++ {
			msgs = append(msgs, planReminderMetaMsg("sparse"))
		}
		for i := 0; i < planModeTurnsBetweenReminders; i++ {
			msgs = append(msgs,
				llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
				llm.UserMessage(llm.Text("u")),
			)
		}
		if _, err := w.Execute(ctx, msgs, nil); err != nil {
			t.Fatalf("execute count=%d: %v", c.count, err)
		}
		last := inner.gotMsgs[len(inner.gotMsgs)-1]
		body := last.Parts[0].Text
		isFull := strings.Contains(body, "PLAN MODE ACTIVE")
		if c.wantFull == 1 && !isFull {
			t.Fatalf("count=%d: expected full reminder, got sparse: %q", c.count, body)
		}
		if c.wantFull == 0 && isFull {
			t.Fatalf("count=%d: expected sparse reminder, got full", c.count)
		}
	}
}

func TestPlanModeLLMReentryRestartsCount(t *testing.T) {
	home := t.TempDir()
	sid := "s6"
	setMode(t, home, sid, state.ModePlan, 0)
	// The previous episode's plan stays on disk but is no longer owned: entering
	// plan mode again starts a fresh episode (Switch clears the ownership), so
	// the reminder is FULL because counting restarted, while the re-entry section
	// — gated on the conversation already owning a plan this episode — does not
	// render.
	leftover := filepath.Join(state.PlanDir("", home), "001-previous.md")
	if err := os.MkdirAll(filepath.Dir(leftover), 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	if err := os.WriteFile(leftover, []byte("# Previous Plan\nold content"), 0o600); err != nil {
		t.Fatalf("write leftover plan: %v", err)
	}

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	// Prior plan session had several reminders, then exit_plan_mode happened.
	// On re-entry (no reminders in the new session), counting restarts and the
	// first injected reminder is FULL and carries the re-entry section.
	exitCall := llm.AssistantMessage(nil, llm.ToolCall{
		ID:       "call-exit",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: "{}"},
	})
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("old plan turn")),
		planReminderMetaMsg("sparse"),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("done")}),
		exitCall, // boundary: counting restarts after this
		llm.ToolResultMessage("call-exit", llm.Text("Exited plan mode.")),
		llm.UserMessage(llm.Text("re-enter: let's plan again")),
	}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	body := last.Parts[0].Text
	if !strings.Contains(body, "PLAN MODE ACTIVE") {
		t.Fatalf("re-entry first reminder should be FULL, got: %q", body)
	}
	if strings.Contains(body, "Re-entering Plan Mode") {
		t.Fatalf("a fresh episode owns no plan, so the re-entry section must not render: %q", body)
	}
}

func TestPlanModeLLMHandlesEmptyMessages(t *testing.T) {
	home := t.TempDir()
	sid := "s7"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)

	if _, err := w.Execute(ctx, nil, nil); err != nil {
		t.Fatalf("execute empty: %v", err)
	}
	if len(inner.gotMsgs) != 1 {
		t.Fatalf("expected synthetic reminder msg, got %d", len(inner.gotMsgs))
	}
	// The reminder is an independent IsMeta
	// user message (not a system message).
	if inner.gotMsgs[0].Role != llm.RoleUser {
		t.Fatalf("expected meta user msg, got role=%s", inner.gotMsgs[0].Role)
	}
	if !inner.gotMsgs[0].IsMeta {
		t.Fatalf("expected IsMeta=true on reminder msg")
	}
}

func TestPlanModeLLMNoHomeBypasses(t *testing.T) {
	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, "")
	ctx := llm.WithAgentSessionID(context.Background(), "s")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("x"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner not called: %d", inner.calls)
	}
}

func TestPlanModeLLMNoSessionBypasses(t *testing.T) {
	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, t.TempDir())
	if _, err := w.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("x"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner not called: %d", inner.calls)
	}
}

// multiCaptureLLM records the messages from every Execute call so tests can
// compare reminder content across iterations within a single run.
type multiCaptureLLM struct {
	captured [][]llm.Message
}

func (m *multiCaptureLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.captured = append(m.captured, append([]llm.Message(nil), msgs...))
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant}}, nil
}

// TestPlanModeLLMStableKindWithinRun verifies that all iterations within a
// single run (same runID) receive the SAME plan-mode reminder. The kind is
// derived statelessly from the transcript-visible msgs, which do not change
// across iterations within a run, so the reminder is naturally stable and the
// KV-cache prefix is preserved.
func TestPlanModeLLMStableKindWithinRun(t *testing.T) {
	home := t.TempDir()
	sid := "stable-run"
	// No prior reminders -> first (and every) iteration derives kind="full".
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &multiCaptureLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-stable")

	for i := 0; i < 3; i++ {
		if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("x"))}, nil); err != nil {
			t.Fatalf("execute %d: %v", i, err)
		}
	}

	if len(inner.captured) != 3 {
		t.Fatalf("expected 3 captured calls, got %d", len(inner.captured))
	}
	// All 3 iterations must have the identical reminder content.
	// Reminder is the last message (independent IsMeta message).
	b0 := inner.captured[0][len(inner.captured[0])-1].Parts[0].Text
	b1 := inner.captured[1][len(inner.captured[1])-1].Parts[0].Text
	b2 := inner.captured[2][len(inner.captured[2])-1].Parts[0].Text
	if b0 != b1 || b0 != b2 {
		t.Fatalf("reminder changed across iterations:\n  iter0: %q\n  iter1: %q\n  iter2: %q", b0, b1, b2)
	}
	// No prior reminders -> all iterations are full.
	if !strings.Contains(b0, "PLAN MODE ACTIVE") {
		t.Fatalf("expected full reminder, got: %q", b0)
	}
}

// TestPlanModeLLMRecordsReminderForAdoption verifies that the injected reminder
// is published to the enclosing orchestration loop instead of being written to
// the transcript from inside the call: the sink receives the exact message the
// model was sent, at the index it was sent at.
func TestPlanModeLLMRecordsReminderForAdoption(t *testing.T) {
	home := t.TempDir()
	sid := "adopt-once"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	sink := &reminderAdoptionSink{}
	ctx := withReminderAdoptionSink(
		toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-adopt"),
		sink,
	)

	msgs := []llm.Message{llm.UserMessage(llm.Text("x"))}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	adopted := sink.take()
	if len(adopted) != 1 {
		t.Fatalf("expected exactly one published reminder, got %d", len(adopted))
	}
	recorded, insertAt := adopted[0].message, adopted[0].insertAt
	if insertAt != len(msgs) {
		t.Fatalf("insertAt=%d want %d (reminder is appended at the tail)", insertAt, len(msgs))
	}
	if !recorded.IsMeta || recorded.Role != llm.RoleUser {
		t.Fatalf("recorded reminder must be an IsMeta user message: %#v", recorded)
	}
	sent := inner.gotMsgs[len(inner.gotMsgs)-1]
	if sent.Parts[0].Text != recorded.Parts[0].Text {
		t.Fatalf("recorded reminder differs from the one sent:\n  sent: %q\n  recorded: %q",
			sent.Parts[0].Text, recorded.Parts[0].Text)
	}
	// PlanTurnCount is no longer incremented by planModeLLM.
	st, _ := state.Get(home, sid)
	if st.PlanTurnCount != 0 {
		t.Fatalf("PlanTurnCount should stay 0 (deprecated), got %d", st.PlanTurnCount)
	}
}

// TestPlanModeLLMSkipsReminderOnceAdopted verifies that once the orchestration
// has adopted the reminder into the live session, later iterations of the same
// run neither re-inject nor re-publish it: the throttle reads it back out of the
// session it now belongs to.
func TestPlanModeLLMSkipsReminderOnceAdopted(t *testing.T) {
	home := t.TempDir()
	sid := "adopt-idempotent"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	sink := &reminderAdoptionSink{}
	ctx := withReminderAdoptionSink(
		toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-adopt-2"),
		sink,
	)

	// Iteration 1: the wrapper injects and publishes; the loop adopts.
	session := []llm.Message{llm.UserMessage(llm.Text("x"))}
	if _, err := w.Execute(ctx, session, nil); err != nil {
		t.Fatalf("execute 1: %v", err)
	}
	adopted := sink.take()
	if len(adopted) != 1 {
		t.Fatal("iteration 1 published no reminder")
	}
	session = insertPlanReminderMessage(session, adopted[0].message, adopted[0].insertAt)
	session = append(session, llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")}))

	// Iteration 2: the session already carries it.
	if _, err := w.Execute(ctx, session, nil); err != nil {
		t.Fatalf("execute 2: %v", err)
	}
	if remaining := sink.take(); len(remaining) != 0 {
		t.Fatal("reminder was published twice for the same run")
	}
	if got := len(inner.gotMsgs); got != len(session) {
		t.Fatalf("iteration 2 sent %d messages, want %d (no second reminder)", got, len(session))
	}
}

// TestPlanModeLLMPublishesPerRunAcrossRuns verifies that different runs
// (different runIDs) each publish their own reminder, so the cadence tracks
// turns across runs.
func TestPlanModeLLMPublishesPerRunAcrossRuns(t *testing.T) {
	home := t.TempDir()
	sid := "multi-run"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	sink := &reminderAdoptionSink{}
	baseCtx := withReminderAdoptionSink(llm.WithAgentSessionID(context.Background(), sid), sink)

	ctx1 := toolpkg.WithRunID(baseCtx, "run-A")
	if _, err := w.Execute(ctx1, []llm.Message{llm.UserMessage(llm.Text("x"))}, nil); err != nil {
		t.Fatalf("execute run1: %v", err)
	}
	if len(sink.take()) == 0 {
		t.Fatal("run1 published no reminder")
	}

	ctx2 := toolpkg.WithRunID(baseCtx, "run-B")
	if _, err := w.Execute(ctx2, []llm.Message{llm.UserMessage(llm.Text("y"))}, nil); err != nil {
		t.Fatalf("execute run2: %v", err)
	}
	if len(sink.take()) == 0 {
		t.Fatal("run2 published no reminder")
	}
}

// TestReminderSinkAdoptsTwoRecordedRemindersInRecordOrder covers the generalized
// adoption sink: two wrappers can record one reminder each during a single
// inner call, and the loop drains both, in record order, so each insertion is
// replayed in the coordinate space its recorded index was computed against.
func TestReminderSinkAdoptsTwoRecordedRemindersInRecordOrder(t *testing.T) {
	sink := &reminderAdoptionSink{}
	ctx := withReminderAdoptionSink(context.Background(), sink)

	first := planReminderMessage("first reminder")
	second := planReminderMessage("second reminder")
	recordReminderAdoption(ctx, first, 3)
	recordReminderAdoption(ctx, second, 4)

	// Replay what the orchestration loop does: adopt in record order, each
	// insertion into the session the previous one just amended.
	session := []llm.Message{
		llm.UserMessage(llm.Text("h1")),
		llm.UserMessage(llm.Text("h2")),
		llm.UserMessage(llm.Text("h3")),
	}
	adopted := sink.take()
	if len(adopted) != 2 {
		t.Fatalf("expected two recorded reminders, got %d", len(adopted))
	}
	if llm.TextContent(adopted[0].message.Parts...) != llm.TextContent(first.Parts...) ||
		llm.TextContent(adopted[1].message.Parts...) != llm.TextContent(second.Parts...) {
		t.Fatalf("adopted reminders out of record order: %q then %q",
			llm.TextContent(adopted[0].message.Parts...), llm.TextContent(adopted[1].message.Parts...))
	}
	for _, rec := range adopted {
		session = insertPlanReminderMessage(session, rec.message, rec.insertAt)
	}
	// 3 history + 2 reminders; first reminder at index 3, second at 4.
	if got := llm.TextContent(session[3].Parts...); got != llm.TextContent(first.Parts...) {
		t.Fatalf("session[3] = %q, want the first reminder", got)
	}
	if got := llm.TextContent(session[4].Parts...); got != llm.TextContent(second.Parts...) {
		t.Fatalf("session[4] = %q, want the second reminder", got)
	}
	if again := sink.take(); len(again) != 0 {
		t.Fatalf("take must drain the sink, got %d more", len(again))
	}

	// A peek hands back what is pending without draining it, and a second
	// record of the same text folds into the one already pending — the shape
	// a re-sent request produces inside a single call.
	recordReminderAdoption(ctx, first, 0)
	recordReminderAdoption(ctx, first, 0)
	peeked := reminderSinkFromContextForTest(ctx).peek()
	if len(peeked) != 1 {
		t.Fatalf("peek returned %d reminders, want the one recorded (a re-send folds)", len(peeked))
	}
	if got := sink.take(); len(got) != 1 {
		t.Fatalf("peek must not drain the sink, took %d", len(got))
	}
}

func reminderSinkFromContextForTest(ctx context.Context) *reminderAdoptionSink {
	return reminderAdoptionSinkFromContext(ctx)
}

func TestPlanModeLLMSubagentVariant(t *testing.T) {
	home := t.TempDir()
	sid := "subagent-plan"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := toolpkg.WithForkChild(llm.WithAgentSessionID(context.Background(), sid), true)

	msgs := []llm.Message{llm.UserMessage(llm.Text("research this"))}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	body := last.Parts[0].Text
	if !last.IsMeta {
		t.Fatalf("expected IsMeta=true on subagent reminder")
	}
	if !strings.Contains(body, "subagent") {
		t.Fatalf("subagent reminder should contain 'subagent', got: %q", body)
	}
	if !strings.Contains(body, "PLAN MODE ACTIVE") {
		t.Fatalf("subagent reminder should contain 'PLAN MODE ACTIVE', got: %q", body)
	}
	if strings.Contains(body, "Phase 5") {
		t.Fatalf("subagent reminder should not reference Phase 5 workflow: %q", body)
	}
}

func TestPlanModeLLMSubagentVariantSparse(t *testing.T) {
	home := t.TempDir()
	sid := "subagent-sparse"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := toolpkg.WithForkChild(llm.WithAgentSessionID(context.Background(), sid), true)

	// With a prior reminder present, the throttle blocks injection and the
	// subagent never exercises the sparse path. Force sparse by providing
	// enough prior reminders that kind is "sparse" (count%5 != 0).
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("seed")),
		planReminderMetaMsg("sparse"),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
		llm.UserMessage(llm.Text("u1")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
		llm.UserMessage(llm.Text("u2")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
		llm.UserMessage(llm.Text("u3")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
		llm.UserMessage(llm.Text("u4")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("a")}),
		llm.UserMessage(llm.Text("u5")),
	}
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	body := last.Parts[0].Text
	if !last.IsMeta {
		t.Fatalf("expected IsMeta=true on injected sparse reminder")
	}
	if !strings.Contains(body, "subagent") {
		t.Fatalf("sparse subagent reminder should contain 'subagent', got: %q", body)
	}
	if strings.Contains(body, "PLAN MODE ACTIVE") {
		t.Fatalf("sparse subagent reminder should NOT be full, got: %q", body)
	}
}

func planModeSubagentFactory(t *testing.T) (Factory, string) {
	t.Helper()
	home := t.TempDir()
	return Factory{
		Home:          home,
		WorkspaceRoot: filepath.Join(home, "workspace"),
		Owner:         &Runner{Deps: &Deps{}, SubagentExecutor: &fixedSubagentExecutor{output: "unused"}},
	}, home
}

func planModeParentCtx() context.Context {
	ctx := llm.WithAgentSessionID(context.Background(), "sid-plan-parent")
	return toolpkg.WithMode(ctx, string(state.ModePlan))
}

// The worker mode entry must land in the workspace root, the state root every
// reader resolves (Runner.StateRoot / primaryagent.ActiveStateRoot). Writing it
// under Home instead leaves the child in agent mode, free to edit the codebase
// while the parent is still planning.
func TestPlanModeForkChildInheritsPlanModeAtWorkspaceRoot(t *testing.T) {
	fac, home := planModeSubagentFactory(t)
	prep, err := prepareSubagentExecution(planModeParentCtx(), fac, "task-fork", "investigate", "")
	if err != nil {
		t.Fatalf("prepareSubagentExecution: %v", err)
	}
	got, err := state.Get(fac.workspaceRoot(), prep.workerSessionID)
	if err != nil {
		t.Fatalf("state.Get: %v", err)
	}
	if got.Mode != state.ModePlan {
		t.Fatalf("fork child mode=%q want plan (entry not readable at the workspace state root)", got.Mode)
	}
	if _, err := os.Stat(filepath.Join(home, "state", "modes")); err == nil {
		t.Fatal("mode entry written under Home; no reader resolves that root")
	}
}

// A typed worker that can write files is a plan-mode escape unless it inherits
// the restriction; one that cannot write files keeps its own stricter policy.
func TestPlanModeInheritanceCoversWriteCapableTypedSubagents(t *testing.T) {
	for _, tc := range []struct {
		subtype string
		want    state.Mode
	}{
		{subtype: "general-purpose", want: state.ModePlan},
		{subtype: "explore", want: state.ModeAgent},
	} {
		t.Run(tc.subtype, func(t *testing.T) {
			fac, _ := planModeSubagentFactory(t)
			prep, err := prepareSubagentExecution(planModeParentCtx(), fac, "task-"+tc.subtype, "investigate", tc.subtype)
			if err != nil {
				t.Fatalf("prepareSubagentExecution: %v", err)
			}
			got, err := state.Get(fac.workspaceRoot(), prep.workerSessionID)
			if err != nil {
				t.Fatalf("state.Get: %v", err)
			}
			if got.Mode != tc.want {
				t.Fatalf("%s child mode=%q want %q", tc.subtype, got.Mode, tc.want)
			}
		})
	}
}

func TestInputPreview(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		max     int
		want    string
		wantErr bool
	}{
		{
			name:  "empty string",
			input: "",
			max:   100,
			want:  "",
		},
		{
			name:  "zero max returns empty",
			input: "hello world",
			max:   0,
			want:  "",
		},
		{
			name:  "negative max returns empty",
			input: "hello world",
			max:   -1,
			want:  "",
		},
		{
			name:  "input shorter than max returns full input",
			input: "hi",
			max:   100,
			want:  "hi",
		},
		{
			name:  "input exactly at max returns full input",
			input: "hello",
			max:   5,
			want:  "hello",
		},
		{
			name:  "input longer than max truncates",
			input: "hello world this is a long string",
			max:   5,
			want:  "hello",
		},
		{
			name:  "whitespace trimming leading and trailing",
			input: "  hello world  ",
			max:   100,
			want:  "hello world",
		},
		{
			name:  "only whitespace becomes empty after trim",
			input: "   \t\n  ",
			max:   100,
			want:  "",
		},
		{
			name:  "unicode characters preserved when within max",
			input: "ＡＢＣＤ",
			max:   100,
			want:  "ＡＢＣＤ",
		},
		{
			name:  "unicode characters truncated by bytes when exceeding max",
			input: "ＡＢＣＤ",
			max:   6,
			want:  "ＡＢ",
		},
		{
			name:  "single char input",
			input: "a",
			max:   1,
			want:  "a",
		},
		{
			name:  "single char input with larger max",
			input: "x",
			max:   100,
			want:  "x",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := InputPreview(tt.input, tt.max)
			if got != tt.want {
				t.Errorf("InputPreview(%q, %d) = %q, want %q", tt.input, tt.max, got, tt.want)
			}
		})
	}
}

// The mid-turn checkpoint fires at the configured share of the window, and a
// share outside the range the setting accepts is clamped rather than obeyed.
func TestAutoCompactPercentSetsTheMidTurnThreshold(t *testing.T) {
	// ~600 tokens: past half of a 1000-token window, well under 90% of it.
	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 2400)))}
	if !shouldCompactMessages(context.Background(), msgs, 1000, &CompactChainDeps{AutoCompactPercent: 50}, nil, "", "") {
		t.Fatal("a 50% threshold must fire at 60% occupancy")
	}
	if shouldCompactMessages(context.Background(), msgs, 1000, &CompactChainDeps{AutoCompactPercent: 90}, nil, "", "") {
		t.Fatal("a 90% threshold must not fire at 60% occupancy")
	}
	if shouldCompactMessages(context.Background(), msgs, 1000, nil, nil, "", "") {
		t.Fatal("an unset percent must keep the default threshold")
	}
	for _, tc := range []struct{ in, want int }{
		{0, appcfg.DefaultAutoCompactPercent},
		{50, 50},
		{70, 70},
		{90, 90},
		{95, 90},
		{30, 50},
	} {
		if got := autoCompactPercent(&CompactChainDeps{AutoCompactPercent: tc.in}); got != tc.want {
			t.Fatalf("percent %d = %d, want %d", tc.in, got, tc.want)
		}
	}
	if got := autoCompactPercent(nil); got != appcfg.DefaultAutoCompactPercent {
		t.Fatalf("percent without deps = %d, want the default", got)
	}
}

func TestModelContextLimitPrefersEffectiveInputFromSnapshot(t *testing.T) {
	if got := modelContextLimitFromSnapshot(json.RawMessage(`{"model_context_tokens":1050000,"effective_input_tokens":922000}`)); got != 922000 {
		t.Fatalf("limit=%d want 922000", got)
	}
	if got := modelContextLimitFromSnapshot(json.RawMessage(`{"model_context_tokens":1050000}`)); got != 1050000 {
		t.Fatalf("fallback limit=%d want 1050000", got)
	}
}

func TestCompactIfNeededUsesSingleCheckpointPath(t *testing.T) {
	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 4000)))}
	called := 0
	ctx, sinkState := newCompactionStreamTestContext()
	readFile, err := llm.NewRawTool("read_file", "read", nil, func(context.Context, string) (any, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	callTools := []*llm.Tool{readFile}
	deps := &CompactChainDeps{TryCompact: func(ctx context.Context, _ []llm.Message, tools []*llm.Tool, reactive bool, occupancy int) ([]llm.Message, bool, error) {
		called++
		if reactive {
			t.Fatal("a threshold compaction is not reactive")
		}
		// The summary request is the call the agent was about to make, so it
		// needs that call's tools.
		if len(tools) != 1 || tools[0] != callTools[0] {
			t.Fatalf("compaction got tools %v, want the call's own", toolNames(tools))
		}
		assertAndExerciseMutedCompactionSink(t, ctx)
		return []llm.Message{llm.UserMessage(llm.Text("replacement"))}, true, nil
	}}
	out, did := compactIfNeeded(ctx, msgs, msgs, json.RawMessage(`{"model_context_tokens":100}`), deps, callTools)
	if !did || called != 1 || len(out) != 1 || out[0].TextContent() != "replacement" {
		t.Fatalf("did=%v called=%d out=%+v", did, called, out)
	}
	sinkState.assertPreservedLifecycleOnly(t)
}

// TestCompactIfNeededKeepsTheHistoryWhenCompactionFails pins that the call a
// compaction was made for goes ahead with the history unchanged; how the
// compaction ended is reported by its own lifecycle, not here.
func TestCompactIfNeededKeepsTheHistoryWhenCompactionFails(t *testing.T) {
	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 4000)))}
	deps := &CompactChainDeps{TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
		return nil, false, errors.New("provider compact failed")
	}}
	out, did := compactIfNeeded(context.Background(), msgs, msgs, json.RawMessage(`{"model_context_tokens":100}`), deps, nil)
	if did || len(out) != len(msgs) || out[0].TextContent() != msgs[0].TextContent() {
		t.Fatalf("did=%v out=%+v", did, out)
	}
}

type compactionStreamTestState struct {
	visualCallbacks int
	responseStarts  int
	usageInput      int
	usageOutput     int
	snapshotInput   int
	snapshotOutput  int
	endCallbacks    int
	streamed        bool
}

func newCompactionStreamTestContext() (context.Context, *compactionStreamTestState) {
	state := &compactionStreamTestState{}
	sink := &llm.StreamSink{
		OnDelta:          func(string) { state.visualCallbacks++ },
		OnReasoningDelta: func(string) { state.visualCallbacks++ },
		OnReasoningDone:  func() { state.visualCallbacks++ },
		OnWebSearch:      func(string, string, bool) { state.visualCallbacks++ },
		OnResponseStarted: func() {
			state.responseStarts++
		},
		OnUsage: func(inputTokens, outputTokens int) {
			state.usageInput += inputTokens
			state.usageOutput += outputTokens
		},
		OnUsageSnapshot: func(inputTokens, outputTokens int) {
			state.snapshotInput = inputTokens
			state.snapshotOutput = outputTokens
		},
		OnEnd:    func() { state.endCallbacks++ },
		Streamed: &state.streamed,
	}
	return llm.WithStreamSink(context.Background(), sink), state
}

func assertAndExerciseMutedCompactionSink(t *testing.T, ctx context.Context) {
	t.Helper()
	sink := llm.StreamSinkFrom(ctx)
	if sink == nil {
		t.Fatal("compaction context has no LLM stream sink")
	}
	if sink.OnDelta != nil || sink.OnReasoningDelta != nil || sink.OnReasoningDone != nil || sink.OnWebSearch != nil || sink.OnResponseStarted != nil || sink.Streamed != nil {
		t.Fatalf("foreground callbacks were not muted: %+v", sink)
	}
	if sink.OnUsage == nil || sink.OnUsageSnapshot == nil || sink.OnEnd == nil {
		t.Fatalf("non-visual callbacks were not preserved: %+v", sink)
	}
	sink.OnUsage(3, 5)
	sink.OnUsageSnapshot(7, 11)
	sink.OnEnd()
}

func (s *compactionStreamTestState) assertPreservedLifecycleOnly(t *testing.T) {
	t.Helper()
	if s.visualCallbacks != 0 || s.responseStarts != 0 || s.streamed {
		t.Fatalf("foreground stream was touched: visual_callbacks=%d response_starts=%d streamed=%v", s.visualCallbacks, s.responseStarts, s.streamed)
	}
	if s.usageInput != 3 || s.usageOutput != 5 || s.snapshotInput != 7 || s.snapshotOutput != 11 || s.endCallbacks != 1 {
		t.Fatalf("non-visual callbacks were not preserved: %+v", s)
	}
}

type recoverableScriptLLM struct {
	calls int
	seen  [][]llm.Message
}

func (m *recoverableScriptLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.seen = append(m.seen, cloneRecoverableTestMessages(messages))
	if m.calls == 1 {
		return nil, errors.New("context_length_exceeded: input exceeds context window")
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("retried successfully")})
	return &llm.Result{Message: &msg}, nil
}

func TestRecoverableLLMCompactsAndRetriesAfterContextOverflow(t *testing.T) {
	inner := &recoverableScriptLLM{}
	var reactive []bool
	replacement := []llm.Message{{Compaction: &llm.CompactionState{Type: "compaction_summary", ID: "cmp_1", EncryptedContent: "opaque"}}}
	wrapped := WrapRecoverableLLM(
		inner,
		nil,
		&CompactChainDeps{TryCompact: func(ctx context.Context, messages []llm.Message, _ []*llm.Tool, isReactive bool, occupancy int) ([]llm.Message, bool, error) {
			assertAndExerciseMutedCompactionSink(t, ctx)
			if len(messages) != 1 || messages[0].TextContent() != "oversized history" {
				t.Fatalf("unexpected compact input=%+v", messages)
			}
			reactive = append(reactive, isReactive)
			return replacement, true, nil
		}}, 0, 0,
	)
	ctx, sinkState := newCompactionStreamTestContext()
	ctx = toolpkg.WithRunID(ctx, "run-reactive")
	// A run-scoped call compacts only when something will adopt the
	// replacement, so this one carries an adoption sink the way the
	// orchestration loop installs one.
	ctx = withCompactionAdoptionSink(ctx, &compactionAdoptionSink{})
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("oversized history"))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "retried successfully" {
		t.Fatalf("result=%+v", res)
	}
	if len(reactive) != 1 || !reactive[0] {
		t.Fatalf("compactions=%v, want one reactive", reactive)
	}
	if inner.calls != 2 || len(inner.seen) != 2 {
		t.Fatalf("calls=%d seen=%+v", inner.calls, inner.seen)
	}
	if inner.seen[0][0].Compaction != nil || inner.seen[0][0].TextContent() != "oversized history" {
		t.Fatalf("first call input=%+v", inner.seen[0])
	}
	if len(inner.seen[1]) != 1 || inner.seen[1][0].Compaction == nil || inner.seen[1][0].Compaction.Type != "compaction_summary" {
		t.Fatalf("retry input=%+v", inner.seen[1])
	}
	sinkState.assertPreservedLifecycleOnly(t)
}

func cloneRecoverableTestMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	for i := range messages {
		out[i] = messages[i]
		out[i].Parts = append([]llm.ContentPart(nil), messages[i].Parts...)
		if messages[i].Compaction != nil {
			state := *messages[i].Compaction
			out[i].Compaction = &state
		}
	}
	return out
}

// runnerWithLocalSettings builds a runner whose local settings hold rules, the
// way one lands there after "don't ask again for commands that start with ...".
func runnerWithLocalSettings(t *testing.T, body string) (*Runner, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Deps: &Deps{Home: home}}
	r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())
	return r, path
}

const goTestPrefixSettings = `{"rules":{"allow":[
  {"tool_name":"Bash","command_prefix":["go","test"],"bypass_sandbox":true}
],"ask":[],"deny":[]}}`

// A command remembered through DestinationOperatorRules must survive a full
// Runner restart: a brand-new Runner loading from the same FOREBRAIN_HOME must
// answer actionHook with no pending prompt for require_escalated, in both the
// original conversation and another conversation of the same agent.
func TestRememberedCommandSurvivesRunnerRestartWithoutReprompting(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	project := t.TempDir()
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}

	newLoadedRunner := func(ws string) *Runner {
		r := &Runner{Deps: (&Deps{Home: home, WorkspaceRoot: ws, ProjectRoot: project}).WithConfig(cfg)}
		r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())
		return r
	}
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1", "session-2")
	actions := &state.ActionService{DB: db}

	r1 := newLoadedRunner(workspace)
	r1.Deps.Actions = actions
	r1.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationOperatorRules, Behavior: safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName: "Bash", CommandPrefix: []string{"npm", "--prefix", "editors/vscode"}, BypassSandbox: true,
		}},
	})

	payload := map[string]any{
		"command":             "npm --prefix editors/vscode run test:integration",
		"sandbox_permissions": "require_escalated",
		"justification":       "run outside sandbox",
		"force_tool_approval": true,
		"approval_reason":     "require_escalated",
	}
	if id, pending, err := r1.actionHook(ctx, "shell", payload); err != nil || pending {
		t.Fatalf("same runner still prompted after remember: id=%q pending=%v err=%v", id, pending, err)
	}

	// Simulated VS Code / app-server restart: fresh in-memory permission runtime.
	r2 := newLoadedRunner(workspace)
	r2.Deps.Actions = actions
	for _, sessionCtx := range []context.Context{ctx, llm.WithAgentSessionID(context.Background(), "session-2")} {
		id, pending, err := r2.actionHook(sessionCtx, "shell", payload)
		if err != nil || pending || id != "" {
			t.Fatalf("after restart remembered command still prompted: id=%q pending=%v err=%v", id, pending, err)
		}
	}

	// Another primary agent (different WorkspaceRoot) must still be asked.
	rOther := newLoadedRunner(filepath.Join(home, "workspaces", "other"))
	rOther.Deps.Actions = actions
	if _, pending, err := rOther.actionHook(ctx, "shell", payload); err != nil || !pending {
		t.Fatalf("another agent must not inherit this agent's remembered escalation: pending=%v err=%v", pending, err)
	}
}

// The sandbox-denied escalation prompt is forced (force_tool_approval), so the
// only thing that can stop it repeating is a rule from a source allowed to
// widen the sandbox. The local settings file sits in the agent's own
// workspace, so its rules — prefix or exact — may not answer a forced
// sandbox widening: every cell has to reach a pending approval.
func TestLocalSettingsCannotAnswerForcedSandboxWidening(t *testing.T) {
	const prefixCommand = "go test ./internal/agentrun ./internal/tui ./internal/clifacade"
	const exactCommand = "gofmt -w internal/a.go && go mod tidy"
	const exactCommandSettings = `{"rules":{"allow":[
      {"tool_name":"Bash","rule_content":"gofmt -w internal/a.go && go mod tidy","bypass_sandbox":true}
    ],"ask":[],"deny":[]}}`
	for _, tc := range []struct {
		name               string
		command            string
		otherCommand       string
		settings           string
		sandboxPermissions safety.SandboxPermissions
	}{
		{"prefix/require_escalated", prefixCommand, "", goTestPrefixSettings, safety.SandboxPermissionsRequireEscalated},
		{"prefix/with_additional_permissions", prefixCommand, "", goTestPrefixSettings, safety.SandboxPermissionsWithAdditionalPermissions},
		{"exact/require_escalated", exactCommand, "gofmt -w internal/b.go", exactCommandSettings, safety.SandboxPermissionsRequireEscalated},
		{"exact/with_additional_permissions", exactCommand, "gofmt -w internal/b.go", exactCommandSettings, safety.SandboxPermissionsWithAdditionalPermissions},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := runnerWithLocalSettings(t, tc.settings)
			ctx := llm.WithAgentSessionID(context.Background(), "session-1")
			db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			ensureRunSessions(t, db, "session-1")
			r.Deps.Actions = &state.ActionService{DB: db}
			payload := map[string]any{
				"command":               tc.command,
				"sandbox_permissions":   string(tc.sandboxPermissions),
				"justification":         "command failed; retry without sandbox?",
				"force_tool_approval":   true,
				"approval_reason":       "sandbox_denied",
				"sandbox_denial_reason": "command failed; retry without sandbox?",
			}
			if tc.sandboxPermissions == safety.SandboxPermissionsWithAdditionalPermissions {
				// The shape the shell tool's network-scoped retry uses.
				payload["additional_permissions"] = &safety.RequestPermissionProfile{
					Network: safety.NewNetworkPermissionProfile(true),
				}
				payload["scoped_sandbox_retry"] = true
			}
			id, pending, err := r.actionHook(ctx, "shell", payload)
			if err != nil || !pending || id == "" {
				t.Fatalf("local settings answered a forced sandbox widening: id=%q pending=%v err=%v", id, pending, err)
			}
			if _, err := r.Actions.Get(ctx, id); err != nil {
				t.Fatalf("pending action was not created: %v", err)
			}
			// An exact rule still names one command; anything else is a fresh decision.
			if tc.otherCommand != "" {
				if d := r.evaluateToolPermission("", "shell", map[string]any{"command": tc.otherCommand}); d.Matched != nil {
					t.Fatalf("exact rule leaked to another command: %+v", d)
				}
			}
		})
	}
}

// A forced approval that is not asking to widen the sandbox — a dangerous
// shell, say — is still answered by a matched local settings rule: the rule
// permits the command, and only its widening bit is inert.
func TestLocalSettingsAllowStillAnswersNonSandboxForcedApproval(t *testing.T) {
	for _, tc := range []struct {
		name               string
		sandboxPermissions string
	}{
		{"omitted", ""},
		{"use_default", string(safety.SandboxPermissionsUseDefault)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := runnerWithLocalSettings(t, goTestPrefixSettings)
			payload := map[string]any{
				"command":             "go test ./...",
				"force_tool_approval": true,
				"approval_reason":     "dangerous_shell_syntax",
			}
			if tc.sandboxPermissions != "" {
				payload["sandbox_permissions"] = tc.sandboxPermissions
			}
			id, pending, err := r.actionHook(context.Background(), "shell", payload)
			if err != nil || pending || id != "" {
				t.Fatalf("local matched allow must still answer a non-widening forced approval: id=%q pending=%v err=%v", id, pending, err)
			}
		})
	}
}

// The rule a "don't ask again" approval persists is derived from the command
// the shell tool actually runs, which for git is the rewritten form. Evaluating
// only what the model typed can never match it. The rule lands in local
// settings, so it allows the command without widening the sandbox.
func TestRewrittenShellCommandMatchesTheRememberedRule(t *testing.T) {
	r, _ := runnerWithLocalSettings(t, `{"rules":{"allow":[
      {"tool_name":"Bash","command_prefix":["git","--no-pager","add"],"bypass_sandbox":true}
    ],"ask":[],"deny":[]}}`)
	decision := r.evaluateToolPermission("", "shell", map[string]any{"command": "git add -A"})
	if decision.Behavior != safety.BehaviorAllow || decision.Matched == nil {
		t.Fatalf("`git add -A` did not match the remembered `git --no-pager add` rule: %+v", decision)
	}
	if decision.BypassSandbox {
		t.Fatal("an agent-writable local rule widened the sandbox")
	}
}

// A restriction written against the command as typed must not be sidesteppable
// by the rewrite.
func TestRewriteFallbackNeverOverridesAMatchedRestriction(t *testing.T) {
	r, _ := runnerWithLocalSettings(t, `{"rules":{"allow":[
      {"tool_name":"Bash","command_prefix":["git","--no-pager","add"],"bypass_sandbox":true}
    ],"ask":[],"deny":[{"tool_name":"Bash","rule_content":"git add:*"}]}}`)
	decision := r.evaluateToolPermission("", "shell", map[string]any{"command": "git add -A"})
	if decision.Behavior != safety.BehaviorDeny {
		t.Fatalf("deny rule for `git add` was bypassed by the rewrite: %+v", decision)
	}
}

// Replacing loaded rules from a file that could not be read discards approvals
// the user granted moments earlier, and they are asked for them again for the
// rest of the session.
func TestUnreadableSettingsFileKeepsLoadedRules(t *testing.T) {
	r, path := runnerWithLocalSettings(t, goTestPrefixSettings)
	if d := r.EvaluatePermissionForSession("", "Bash", "go test ./..."); d.Matched == nil {
		t.Fatal("rule was not loaded to begin with")
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())
	if d := r.EvaluatePermissionForSession("", "Bash", "go test ./..."); d.Matched == nil {
		t.Fatalf("an unreadable settings file dropped the loaded rules: %+v", d)
	}
}

// An absent file still means "this agent has no rules for that scope", which is
// what keeps one agent's approvals out of another's store.
func TestAbsentSettingsFileClearsRules(t *testing.T) {
	r, path := runnerWithLocalSettings(t, goTestPrefixSettings)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())
	if d := r.EvaluatePermissionForSession("", "Bash", "go test ./..."); d.Matched != nil {
		t.Fatalf("rules survived a scope with no settings file: %+v", d)
	}
}

// The grant a "don't ask again" approval persists has to apply on the first
// attempt, the way it does upstream, not only after the sandbox has already
// refused the command. With a sandbox backing shell commands, an unmatched
// command reaches the "run it, the sandbox contains it" default, which is an
// allow decision carrying no rule and no bypass. Stopping the evaluation there
// hid the remembered rule: the command was sandboxed, denied, and the model
// answered the denial by asking for escalated permissions itself.
func TestRememberedRuleAppliesOnTheFirstAttemptWithASandbox(t *testing.T) {
	r, _ := runnerWithLocalSettings(t, `{"rules":{"allow":[
      {"tool_name":"Bash","command_prefix":["git","--no-pager","add"],"bypass_sandbox":true}
    ],"ask":[],"deny":[]}}`)
	r.permRuntimeGet().Store(r.Config()).SetSandboxAvailable(true)

	for _, command := range []string{
		"git add -A",
		"git add -A && git status --short",
	} {
		decision := r.evaluateToolPermission("", "shell", map[string]any{"command": command})
		if decision.Behavior != safety.BehaviorAllow || decision.Matched == nil {
			t.Fatalf("%q did not match the remembered rule: %+v", command, decision)
		}
		if decision.BypassSandbox {
			t.Fatalf("%q was allowed with a sandbox bypass a local rule cannot grant: %+v", command, decision)
		}
	}
}

// The rewritten form is the command that actually runs, so a restriction naming
// it applies too — the fallback may not be an allow-only lookup that lets a
// denied command through on the default.
func TestRewriteFallbackAppliesARestrictionOnTheRewrittenCommand(t *testing.T) {
	r, _ := runnerWithLocalSettings(t, `{"rules":{"allow":[],"ask":[],"deny":[
      {"tool_name":"Bash","rule_content":"git --no-pager push:*"}
    ]}}`)
	r.permRuntimeGet().Store(r.Config()).SetSandboxAvailable(true)
	decision := r.evaluateToolPermission("", "shell", map[string]any{"command": "git push origin main"})
	if decision.Behavior != safety.BehaviorDeny {
		t.Fatalf("deny rule written against the rewritten command did not apply: %+v", decision)
	}
}

func TestShouldRetryStatus529MatchesForegroundSources(t *testing.T) {
	for _, source := range []string{
		"repl_main_thread",
		"sdk",
		"agent:custom",
		"agent:default",
		"agent:builtin",
		"agent:builtin:fork",
		"agent:builtin:verification",
		"hook_agent",
		"hook_prompt",
		"verification_agent",
		"side_question",
		"auto_mode",
	} {
		if !ShouldRetryStatus529(source) {
			t.Fatalf("source %q must retry", source)
		}
	}
	if ShouldRetryStatus529("summary") {
		t.Fatalf("background source must not retry")
	}
	if !ShouldRetryStatus529("") {
		t.Fatalf("empty source must retry conservatively")
	}
}

func TestRetryDelayBaseAndCap(t *testing.T) {
	if got := RetryDelay(1); got != 500*time.Millisecond {
		t.Fatalf("attempt 1 delay=%s", got)
	}
	if got := RetryDelay(20); got > 5*time.Minute {
		t.Fatalf("retry delay exceeded cap: %s", got)
	}
	if got := Foreground529RetryCap(); got != 2 {
		t.Fatalf("foreground 529 retry cap=%d", got)
	}
}

func TestStatus529Detection(t *testing.T) {
	if !isStatus529(errors.New("HTTP 529 overloaded")) {
		t.Fatalf("expected 529 detection")
	}
	if isStatus529(errors.New("HTTP 500")) {
		t.Fatalf("unexpected 529 detection")
	}
}

// cancelDuringToolLLM reproduces the model side of an esc interrupt: the first
// sampling asks for a tool call, and any later sampling observes the cancelled
// run context and fails, exactly as a provider call does once the run is
// cancelled.
type cancelDuringToolLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *cancelDuringToolLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-read",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("unreachable after cancel")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func (m *cancelDuringToolLLM) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// twoToolTurnsLLM calls one named tool per model turn, in order, then answers.
type twoToolTurnsLLM struct {
	mu    sync.Mutex
	calls int
	tools []llm.ToolCall
}

func (m *twoToolTurnsLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	n := m.calls
	m.calls++
	m.mu.Unlock()
	if n < len(m.tools) {
		msg := llm.AssistantMessage(nil, m.tools[n])
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// A tool reports its result through the capture slot its own call opened. A
// subagent's whole run executes inside the parent's subagent_run call, so its
// tools run in a context that already carries a slot; when that slot was
// reused instead of replaced, whatever the child ran last and captured stayed
// in it, and the next child tool that captures nothing of its own adopted that
// result. Reading back saved notes returned a shell's exit_code/stdout map
// with no notes in it, and the card reported there were none.
func TestToolResultsAreNotAdoptedFromAnEarlierCallsCapture(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "capturing"})
	st.RegisterToolMeta(event.ToolMeta{Name: "reporting"})

	type emptyInput struct{}
	capturing, err := llm.NewTool("capturing", "captures its own output", func(ctx context.Context, _ *emptyInput) (string, error) {
		toolpkg.CaptureToolOutput(ctx, map[string]any{"exit_code": 0, "stdout": "ran a command"})
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("capturing tool: %v", err)
	}
	reporting, err := llm.NewRawTool("reporting", "returns its result directly", map[string]any{"type": "object"},
		func(context.Context, string) (any, error) {
			return map[string]any{"action": "read", "content": "the saved notes"}, nil
		})
	if err != nil {
		t.Fatalf("reporting tool: %v", err)
	}

	completed := map[string]map[string]any{}
	var mu sync.Mutex
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind != event.RunEventToolCompleted {
			return
		}
		mu.Lock()
		completed[evt.ToolName] = evt.Output
		mu.Unlock()
	})

	inner := &twoToolTurnsLLM{tools: []llm.ToolCall{
		{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "capturing", Arguments: `{}`}},
		{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "reporting", Arguments: `{}`}},
	}}
	// The context a subagent's tools run in: the parent's subagent_run call has
	// already opened a capture slot here.
	ctx := toolpkg.WithToolCompletionCapture(context.Background())
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx, []llm.Message{llm.UserMessage(llm.Text("investigate"))}, []*llm.Tool{capturing, reporting},
	); err != nil {
		t.Fatalf("execute: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	out := completed["reporting"]
	if got, _ := out["content"].(string); got != "the saved notes" {
		t.Fatalf("reporting tool lost its own result: %#v", out)
	}
	if _, leaked := out["exit_code"]; leaked {
		t.Fatalf("reporting tool adopted the earlier call's captured output: %#v", out)
	}
	if _, ok := completed["capturing"]["stdout"]; !ok {
		t.Fatalf("capturing tool lost its captured output: %#v", completed["capturing"])
	}
}

// Esc cancels the run while its tools are still executing. The tools return
// their context errors and the loop reaches the tool-boundary drain before the
// next sampling observes the cancellation. Draining there would report the
// queued message as delivered - the surface moves it out of the queue and into
// the transcript as a sent user message - while the model call that was to
// carry it is abandoned. The message must stay queued so the interrupted
// boundary can resubmit it.
func TestCancelledRunKeepsQueuedSteerInsteadOfDrainingAtToolBoundary(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	// The user presses esc while this tool runs, so it returns the run's
	// context error just like a cancelled shell command does.
	rt := NewTurnInputRuntime()
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, _ *readInput) (string, error) {
		// The user queues a message and presses esc while this tool runs, so
		// it returns the run's context error just like a cancelled shell
		// command does.
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("不需要重新构建dist，我手动构建")})
		cancel()
		return "", context.Canceled
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	delivered := 0
	rt.SetChangeHook(func(entries []TurnInputEntry) { delivered += len(entries) })

	inner := &cancelDuringToolLLM{}
	_, execErr := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(ctx, rt),
		[]llm.Message{llm.UserMessage(llm.Text("run the build"))},
		[]*llm.Tool{readTool},
	)

	if !errors.Is(execErr, context.Canceled) {
		t.Fatalf("expected the cancelled run to fail with context.Canceled, got %v", execErr)
	}
	if !rt.HasSteers() {
		t.Fatal("queued steer was drained into a cancelled turn: it can never reach the model, and the surface has already dropped it from the queue")
	}
	if delivered != 0 {
		t.Fatalf("change hook reported %d delivered steers on a cancelled turn; the surface renders those into the transcript as sent messages", delivered)
	}
	if got := inner.callCount(); got != 1 {
		t.Fatalf("model sampling calls=%d want 1 (the post-cancel sampling must not carry the steer)", got)
	}
}

// shellCallLLM asks for one shell call on its first sampling and answers
// plainly after it, so a test can drive the real executor through a stop or a
// timeout and read the step events it produced.
type shellCallLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *shellCallLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-shell",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"sleep 30"}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("after")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// A call the user stopped ended early; it did not fail. The completion event
// says so (StepEvent.Canceled) so every surface can word it as the stop it was,
// while the executor's own error text stays on the event for the audit and the
// model.
func TestCancelledToolCallReportsTheStopNotAFailure(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, evt)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Esc lands while the command runs: the tool returns the run's context
	// error, which executeToolHandler returns as it is.
	shellTool, err := llm.NewTool("shell", "run", func(ctx context.Context, _ *struct{}) (string, error) {
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	_, _ = wrapToolOrchestrationLLM(&shellCallLLM{}, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run it"))},
		[]*llm.Tool{shellTool},
	)

	mu.Lock()
	defer mu.Unlock()
	var completed *toolpkg.StepEvent
	for i := range steps {
		if steps[i].Kind == toolpkg.StepKindToolCompleted && steps[i].ToolName == "shell" {
			completed = &steps[i]
		}
	}
	if completed == nil {
		t.Fatalf("no completed step for the cancelled call: %#v", steps)
	}
	if !completed.Canceled {
		t.Fatalf("a cancelled call must report the stop: %#v", *completed)
	}
	if !strings.Contains(completed.Error, "context canceled") {
		t.Fatalf("the executor's own error stays on the event for the audit, got %q", completed.Error)
	}
}

// A timeout is not a stop: nothing the user did ended it, the call failed, and
// it keeps the failure's own words.
func TestTimedOutToolCallStillReportsAFailure(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, evt)
	})

	shellTool, err := llm.NewTool("shell", "run", func(context.Context, *struct{}) (string, error) {
		return "", context.DeadlineExceeded
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	_, _ = wrapToolOrchestrationLLM(&shellCallLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("run it"))},
		[]*llm.Tool{shellTool},
	)

	mu.Lock()
	defer mu.Unlock()
	var completed *toolpkg.StepEvent
	for i := range steps {
		if steps[i].Kind == toolpkg.StepKindToolCompleted && steps[i].ToolName == "shell" {
			completed = &steps[i]
		}
	}
	if completed == nil {
		t.Fatalf("no completed step: %#v", steps)
	}
	if completed.Canceled {
		t.Fatalf("a timeout must not be called a stop: %#v", *completed)
	}
}

// cancelAtFinalAnswerLLM cancels the run as it returns a tool-call-free answer,
// reproducing an esc that lands just as the turn was about to end.
type cancelAtFinalAnswerLLM struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	calls  int
}

func (m *cancelAtFinalAnswerLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	m.cancel()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func (m *cancelAtFinalAnswerLLM) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// The same guarantee on the tool-call-free path, where the drain exists to keep
// the turn going for one more sampling. A cancelled run never makes that
// sampling, so the steer must remain queued rather than be reported delivered.
func TestCancelledRunKeepsQueuedSteerInsteadOfDrainingAtFinalAnswer(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("actually, also do X")})
	delivered := 0
	rt.SetChangeHook(func(entries []TurnInputEntry) { delivered += len(entries) })

	inner := &cancelAtFinalAnswerLLM{cancel: cancel}
	_, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(ctx, rt),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		nil,
	)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rt.HasSteers() {
		t.Fatal("queued steer was drained into a cancelled turn and can no longer be resubmitted")
	}
	if delivered != 0 {
		t.Fatalf("change hook reported %d delivered steers on a cancelled turn", delivered)
	}
	if got := inner.callCount(); got != 1 {
		t.Fatalf("model sampling calls=%d want 1", got)
	}
}

var errProviderFailed = errors.New("upstream provider error: 429 rate limited")

// failAfterToolCallLLM reproduces a provider failure on the sampling that was
// meant to carry a steer drained at the preceding tool boundary: the first call
// asks for a tool, the second (post-drain) call fails.
type failAfterToolCallLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *failAfterToolCallLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-read",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, errProviderFailed
}

func (m *failAfterToolCallLLM) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// The queue's delivery is only real once the model call carrying it returns.
// Draining at the tool boundary reports delivery immediately, so a provider
// error on the very next sampling strands the message: the surface has already
// moved it out of the queue preview and into the transcript as a sent user
// message, the failed turn is never answered, and no boundary resubmits it.
// The steer must come back to the queue so the turn boundary can resend it.
func TestFailedSamplingReturnsDrainedSteerToQueue(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, _ *readInput) (string, error) {
		return "package main", nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("also update the changelog")})
	delivered := 0
	rt.SetChangeHook(func(entries []TurnInputEntry) { delivered += len(entries) })

	capture := NewPartialSessionCapture()
	inner := &failAfterToolCallLLM{}
	ctx := WithPartialSessionCapture(WithTurnInputRuntime(context.Background(), rt), capture)
	_, execErr := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the build"))},
		[]*llm.Tool{readTool},
	)

	if !errors.Is(execErr, errProviderFailed) {
		t.Fatalf("expected the provider error to propagate, got %v", execErr)
	}
	if got := inner.callCount(); got != 2 {
		t.Fatalf("model sampling calls=%d want 2 (drain happens at the tool boundary before the failing call)", got)
	}
	if !rt.HasSteers() {
		t.Fatal("queued steer was consumed by a sampling that failed: the model never saw it and the surface has already dropped it from the queue, so nothing resubmits it")
	}
	if delivered != 0 {
		t.Fatalf("change hook reported %d delivered steers for a failed sampling; the surface renders those into the transcript as sent messages", delivered)
	}
	for _, msg := range capture.Snapshot() {
		if msg.Role == llm.RoleUser && llm.TextContent(msg.Parts...) == "also update the changelog" {
			t.Fatal("the failed turn persisted the steer as a sent user message; it is going back to the queue, so persisting it here duplicates it on the retry")
		}
	}
}

// failAtFinalAnswerLLM answers without tool calls, which is the branch that
// injects a queued steer as user input to keep the turn going. The sampling
// that would answer the injected steer then fails.
type failAtFinalAnswerLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *failAtFinalAnswerLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, errProviderFailed
}

func (m *failAtFinalAnswerLLM) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// The same guarantee on the tool-call-free path: the injected steer only counts
// as delivered once the extra sampling it triggers actually returns.
func TestFailedSamplingReturnsInjectedSteerToQueue(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("actually, also do X")})
	delivered := 0
	rt.SetChangeHook(func(entries []TurnInputEntry) { delivered += len(entries) })

	inner := &failAtFinalAnswerLLM{}
	_, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		nil,
	)
	if !errors.Is(err, errProviderFailed) {
		t.Fatalf("expected the provider error to propagate, got %v", err)
	}
	if got := inner.callCount(); got != 2 {
		t.Fatalf("model sampling calls=%d want 2", got)
	}
	if !rt.HasSteers() {
		t.Fatal("injected steer was lost to a failed sampling and can no longer be resubmitted")
	}
	if delivered != 0 {
		t.Fatalf("change hook reported %d delivered steers for a failed sampling", delivered)
	}
}

// A committed delivery must stay committed: once the sampling that carried the
// steer returns, the model has answered it and a later failure in the same turn
// must not push it back into the queue, where the surface would resend it.
func TestCommittedSteerIsNotReturnedByALaterFailure(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, _ *readInput) (string, error) {
		return "package main", nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("also update the changelog")})
	delivered := 0
	rt.SetChangeHook(func(entries []TurnInputEntry) { delivered += len(entries) })

	inner := &failOnThirdSamplingLLM{}
	_, execErr := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt),
		[]llm.Message{llm.UserMessage(llm.Text("run the build"))},
		[]*llm.Tool{readTool},
	)
	if !errors.Is(execErr, errProviderFailed) {
		t.Fatalf("expected the provider error to propagate, got %v", execErr)
	}
	if rt.HasSteers() {
		t.Fatal("a steer the model already answered was pushed back into the queue; the surface would send it a second time")
	}
	if delivered != 1 {
		t.Fatalf("change hook reported %d delivered steers, want 1 (the answered steer belongs in the transcript)", delivered)
	}
}

// failOnThirdSamplingLLM answers the drained steer on the second sampling (a
// further tool call) and only fails on the third.
type failOnThirdSamplingLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *failOnThirdSamplingLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n <= 2 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-read",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, errProviderFailed
}

func boolPtr(value bool) *bool { return &value }

type captureLLM struct {
	messages []llm.Message
	tools    []*llm.Tool
}

func (c *captureLLM) Execute(_ context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	c.messages = append([]llm.Message(nil), messages...)
	c.tools = append([]*llm.Tool(nil), tools...)
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &message}, nil
}

// rejectionTextFor keeps an exit_plan_mode refusal's composed guidance
// verbatim — it is the plan direction the resume composed, not a canned
// sentence — while every other refusal reads the standard sentence for
// the run it belongs to (plan 129).
func TestRejectionTextForKeepsComposedPlanGuidance(t *testing.T) {
	composed := turn.ComposeDenyFeedback(nil, "改成先写测试")
	if got := rejectionTextFor(context.Background(), llm.ToolCall{Function: llm.FunctionCall{Name: "exit_plan_mode"}}, composed); got != composed {
		t.Fatalf("exit_plan_mode + words = %q, want the composed guidance verbatim", got)
	}
	if got := rejectionTextFor(context.Background(), llm.ToolCall{Function: llm.FunctionCall{Name: "exit_plan_mode"}}, "  "); got != toolpkg.RejectionText(false, "") {
		t.Fatalf("exit_plan_mode without words = %q, want the fallback sentence", got)
	}
	if got := rejectionTextFor(context.Background(), llm.ToolCall{Function: llm.FunctionCall{Name: "shell"}}, "use npm"); got != toolpkg.RejectionText(false, "use npm") {
		t.Fatalf("primary + words = %q, want the primary sentence with the user's words", got)
	}
	subCtx := toolpkg.WithHookAgentID(context.Background(), "agent-7")
	if got := rejectionTextFor(subCtx, llm.ToolCall{Function: llm.FunctionCall{Name: "shell"}}, "use npm"); got != toolpkg.RejectionText(true, "use npm") {
		t.Fatalf("subagent + words = %q, want the subagent sentence with the user's words", got)
	}
}

// TestToolOrchestrationResumeDeniedIncludesFeedback verifies that when a tool
// call is denied with a DenyReason, the denial tool result message sent to the
// LLM includes the user's feedback text.
func TestToolOrchestrationResumeDeniedIncludesFeedback(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First call: RAE fires.
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	// Resume with Denied=true and a DenyReason (user feedback).
	feedback := "The plan needs more detail on error handling"
	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:    rae.SessionSnapshot,
		Denied:     true,
		DenyReason: feedback,
	})

	_, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	// The second LLM call should have received the refusal sentence with the
	// user's words appended (plan 129: the primary agent's with-words shape).
	if inner.calls < 2 {
		t.Fatalf("expected at least 2 LLM calls, got %d", inner.calls)
	}
	resumeSession := inner.sessions[1]
	want := toolpkg.RejectionText(false, feedback)
	var foundDenial bool
	for _, msg := range resumeSession {
		if msg.Role == llm.RoleTool {
			for _, part := range msg.Parts {
				if part.Type == llm.ContentTypeText && part.Text == want {
					foundDenial = true
				}
			}
		}
	}
	if !foundDenial {
		t.Fatalf("refusal sentence %q not found in resume session messages", want)
	}
}

// exitPlanCallLLM emits one exit_plan_mode tool call, then a plain answer —
// the shape of a model that asks to leave plan mode and is told no.
type exitPlanCallLLM struct {
	calls    int
	sessions [][]llm.Message
}

func (m *exitPlanCallLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.sessions = append(m.sessions, append([]llm.Message(nil), messages...))
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after the refusal")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// An old_string mismatch is the model's transcription problem, not evidence of
// a concurrent edit: edit_file has already checked the read baseline and the
// content hash before it reports no match, so nothing may tell the model the
// file changed under it. That sentence sent a model here chasing a modification
// that never happened.
func TestToolResultOldStringMismatchDoesNotClaimExternalModification(t *testing.T) {
	result := orchestratedToolResult{
		call: llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "edit_file"}},
		err:  fmt.Errorf("%w: no match", toolpkg.ErrOldStringNotFound),
	}
	text := toolResultMessage(result).TextContent()
	for _, want := range []string{"old_string not found", "no match"} {
		if !strings.Contains(text, want) {
			t.Fatalf("tool result %q must keep %q", text, want)
		}
	}
	if strings.Contains(text, "file was modified since you last read it") {
		t.Fatalf("tool result %q must not claim the file was modified", text)
	}
}

// The denial tool result carries its display half: the model still receives
// the refusal's instruction text, while the card a replay draws from the
// persisted row shows the one sentence the live card showed — the user's own
// words — not the text written for the model.
func TestDeniedToolResultCarriesItsDisplay(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "exit_plan_mode", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("exit_plan_mode", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "exit_plan_mode",
				ToolName:   "exit_plan_mode",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &exitPlanCallLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	composed := turn.ComposeDenyFeedback(nil, "改成先写测试")
	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:      rae.SessionSnapshot,
		Denied:       true,
		DenyReason:   composed,
		DenyFeedback: "改成先写测试",
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	var denial *llm.Message
	for i := range inner.sessions[1] {
		msg := inner.sessions[1][i]
		if msg.Role != llm.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeText && part.Text == composed {
				denial = &msg
			}
		}
	}
	if denial == nil {
		t.Fatal("the denial tool result is missing from the resumed session")
	}
	if denial.ToolDisplay == nil {
		t.Fatal("the denial tool result must carry the display the replay draws from")
	}
	if facts := displayFactsOf(denial.ToolDisplay); facts.Status != "denied" || facts.Tool != "exit_plan_mode" || facts.DenyFeedback != "改成先写测试" {
		t.Fatalf("denial display facts = %+v, want a denied exit_plan_mode carrying the user's words", facts)
	}
	var meta struct {
		ToolName string `json:"tool_name"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal([]byte(denial.ToolDisplay.ToolMetaJSON), &meta); err != nil {
		t.Fatalf("denial display meta = %q: %v", denial.ToolDisplay.ToolMetaJSON, err)
	}
	if meta.ToolName != "exit_plan_mode" || meta.Status != "denied" {
		t.Fatalf("denial display meta = %#v, want the refused call named as denied", meta)
	}
}

// A delivered review closed the gate, not the user: the denial result's
// display half is the handoff line — the same sentence every other display of
// the delivery says — never the model-facing guidance and never "(no output)".
func TestDeliveredReviewDenialCarriesTheHandoffLine(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "exit_plan_mode", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("exit_plan_mode", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "exit_plan_mode",
				ToolName:   "exit_plan_mode",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &exitPlanCallLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session: rae.SessionSnapshot,
		Denied:  true,
		// The resume a delivered review produces: the delivery guidance for
		// the model, no user words, the delivery flag for the display.
		DenyReason:      turn.ComposeReviewDeliveryGuidance(nil),
		DeliveredReview: true,
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	var denial *llm.Message
	for i := range inner.sessions[1] {
		msg := inner.sessions[1][i]
		if msg.Role != llm.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeText && part.Text == turn.ComposeReviewDeliveryGuidance(nil) {
				denial = &msg
			}
		}
	}
	if denial == nil {
		t.Fatal("the denial tool result is missing from the resumed session")
	}
	if denial.ToolDisplay == nil {
		t.Fatal("the denial tool result must carry the display the replay draws from")
	}
	if facts := displayFactsOf(denial.ToolDisplay); facts.Status != "denied" || facts.Reason != toolpkg.CardReasonPlanReviewDelivered {
		t.Fatalf("denial display facts = %+v, want the plan-review-delivered reason", facts)
	}
}

// A refused call announces its own settled step where the runtime injects
// the denial result — exactly once, carrying the user's feedback — and the
// denial result's persisted display is derived from that same step, so a
// live surface and every replay of the row draw one card.
func TestDeniedToolCallAnnouncesItsSettledStep(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "exit_plan_mode", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		steps = append(steps, evt)
		mu.Unlock()
	})

	gated, err := llm.NewTool("exit_plan_mode", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "exit_plan_mode",
				ToolName:   "exit_plan_mode",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &exitPlanCallLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	composed := turn.ComposeDenyFeedback(nil, "改成先写测试")
	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:      rae.SessionSnapshot,
		Denied:       true,
		DenyReason:   composed,
		DenyFeedback: "改成先写测试",
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	mu.Lock()
	var deniedSteps []toolpkg.StepEvent
	for _, evt := range steps {
		if evt.Denied {
			deniedSteps = append(deniedSteps, evt)
		}
	}
	mu.Unlock()
	if len(deniedSteps) != 1 {
		t.Fatalf("expected exactly 1 denied step, got %d: %#v", len(deniedSteps), deniedSteps)
	}
	deniedStep := deniedSteps[0]
	if deniedStep.StepID != "call-1" {
		t.Fatalf("denied step StepID = %q, want %q", deniedStep.StepID, "call-1")
	}
	if deniedStep.ToolName != "exit_plan_mode" {
		t.Fatalf("denied step ToolName = %q, want %q", deniedStep.ToolName, "exit_plan_mode")
	}
	if deniedStep.Kind != toolpkg.StepKindToolCompleted {
		t.Fatalf("denied step Kind = %q, want %q", deniedStep.Kind, toolpkg.StepKindToolCompleted)
	}
	if deniedStep.DenyFeedback != "改成先写测试" {
		t.Fatalf("denied step DenyFeedback = %q, want %q", deniedStep.DenyFeedback, "改成先写测试")
	}

	var denial *llm.Message
	for i := range inner.sessions[1] {
		msg := inner.sessions[1][i]
		if msg.Role != llm.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeText && part.Text == composed {
				denial = &msg
			}
		}
	}
	if denial == nil {
		t.Fatal("the denial tool result is missing from the resumed session")
	}
	if denial.ToolDisplay == nil {
		t.Fatal("the denial tool result must carry the display derived from the denied step")
	}
	wantDisplay := toolDisplayState(deniedStep)
	if denial.ToolDisplay.FactsJSON != wantDisplay.FactsJSON {
		t.Fatalf("denial display facts = %q, want %q (derived from the denied step)", denial.ToolDisplay.FactsJSON, wantDisplay.FactsJSON)
	}
	if denial.ToolDisplay.ToolMetaJSON != wantDisplay.ToolMetaJSON {
		t.Fatalf("denial display meta = %q, want %q (derived from the denied step)", denial.ToolDisplay.ToolMetaJSON, wantDisplay.ToolMetaJSON)
	}
	if facts := displayFactsOf(denial.ToolDisplay); facts.Status != "denied" || facts.Tool != "exit_plan_mode" || facts.DenyFeedback != "改成先写测试" {
		t.Fatalf("denial display facts = %+v, want a denied exit_plan_mode carrying the user's words", facts)
	}
}

// A delivered review closes the gate without the user ever being asked, so
// no step announces it: the card nothing draws needs no event, and the
// denial result's persisted display stays the delivery drop key.
func TestDeliveredReviewDenialAnnouncesNoStep(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "exit_plan_mode", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		steps = append(steps, evt)
		mu.Unlock()
	})

	gated, err := llm.NewTool("exit_plan_mode", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "exit_plan_mode",
				ToolName:   "exit_plan_mode",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &exitPlanCallLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:         rae.SessionSnapshot,
		Denied:          true,
		DenyReason:      turn.ComposeReviewDeliveryGuidance(nil),
		DeliveredReview: true,
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	mu.Lock()
	var deniedSteps []toolpkg.StepEvent
	for _, evt := range steps {
		if evt.Denied {
			deniedSteps = append(deniedSteps, evt)
		}
	}
	mu.Unlock()
	if len(deniedSteps) != 0 {
		t.Fatalf("expected 0 denied steps for a delivered review, got %d: %#v", len(deniedSteps), deniedSteps)
	}

	var denial *llm.Message
	for i := range inner.sessions[1] {
		msg := inner.sessions[1][i]
		if msg.Role != llm.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeText && part.Text == turn.ComposeReviewDeliveryGuidance(nil) {
				denial = &msg
			}
		}
	}
	if denial == nil {
		t.Fatal("the denial tool result is missing from the resumed session")
	}
	if denial.ToolDisplay == nil {
		t.Fatal("the denial tool result must carry the display the replay draws from")
	}
	if facts := displayFactsOf(denial.ToolDisplay); facts.Status != "denied" || facts.Reason != toolpkg.CardReasonPlanReviewDelivered {
		t.Fatalf("denial display facts = %+v, want the plan-review-delivered reason", facts)
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(denial.ToolDisplay.ToolMetaJSON), &meta); err != nil {
		t.Fatalf("denial display meta = %q: %v", denial.ToolDisplay.ToolMetaJSON, err)
	}
	if len(meta) != 2 || meta["tool_name"] != "exit_plan_mode" || meta["status"] != "denied" {
		t.Fatalf("denial display meta = %#v, want exactly tool_name and status", meta)
	}
}

// TestToolOrchestrationResumeDeniedWithoutFeedback verifies that denying
// without a DenyReason still produces a valid denial message (backward compat).
func TestToolOrchestrationResumeDeniedWithoutFeedback(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First call: RAE fires.
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	// Resume with Denied=true and NO DenyReason.
	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session: rae.SessionSnapshot,
		Denied:  true,
	})

	_, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	// Verify the refusal sentence a primary agent without words receives —
	// the decline-only shape — and that it carries no user-words slot.
	if inner.calls < 2 {
		t.Fatalf("expected at least 2 LLM calls, got %d", inner.calls)
	}
	resumeSession := inner.sessions[1]
	want := toolpkg.RejectionText(false, "")
	var foundDenial bool
	for _, msg := range resumeSession {
		if msg.Role == llm.RoleTool {
			for _, part := range msg.Parts {
				if part.Type == llm.ContentTypeText && part.Text == want {
					foundDenial = true
				}
			}
		}
	}
	if !foundDenial {
		t.Fatalf("refusal sentence %q not found in resume session messages", want)
	}
}

type orchestrationScriptLLM struct {
	mu       sync.Mutex
	messages [][]llm.Message
}

// addresslessWaitLLM scripts one addressless subagent_wait call, then a final
// answer.
type addresslessWaitLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *addresslessWaitLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-wait-addressless",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "subagent_wait", Arguments: `{"timeout_ms":1000}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("after")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// An addressless subagent_wait card has to name the task it waits on from its
// first frame, yet that task is resolved only inside the tool — after the
// started frame is published. The executor stamps the address on the call's
// display input, so the started card's facts carry it, while the arguments the
// model sent stay exactly as it wrote them (owner 2026-12-25).
func TestAddresslessSubagentWaitCardNamesItsTargetFromTheFirstFrame(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, evt)
	})
	seenTaskID := ""
	waitTool, err := llm.NewTool("subagent_wait", "wait on a subagent", func(_ context.Context, in *struct {
		TaskID    string `json:"task_id,omitempty"`
		TimeoutMS int    `json:"timeout_ms,omitempty"`
	}) (string, error) {
		seenTaskID = strings.TrimSpace(in.TaskID)
		return `{"record":{"task_id":"subagent-live"}}`, nil
	})
	if err != nil {
		t.Fatalf("subagent_wait tool: %v", err)
	}
	wrapped := wrapToolOrchestrationLLM(&addresslessWaitLLM{}, st)
	o, ok := wrapped.(*toolOrchestrationLLM)
	if !ok {
		t.Fatalf("wrapper = %T", wrapped)
	}
	o.subagentQueryTarget = func(context.Context, string, map[string]any) (string, string) {
		return "subagent-live", "run-live"
	}
	ctx := llm.WithAgentSessionID(context.Background(), "sid-wait-card")
	if _, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("wait for it"))}, []*llm.Tool{waitTool}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	var started toolpkg.StepEvent
	found := false
	for _, evt := range steps {
		if evt.Kind == toolpkg.StepKindToolStarted && evt.ToolName == "subagent_wait" {
			started, found = evt, true
			break
		}
	}
	if !found {
		t.Fatalf("no started step in %+v", steps)
	}
	meta := toolpkg.BuildToolMeta(started)
	if meta.SubagentCall == nil || meta.SubagentCall.Verb != "wait" || len(meta.SubagentCall.Tasks) != 1 {
		t.Fatalf("started card facts = %+v", meta.SubagentCall)
	}
	if got := meta.SubagentCall.Tasks[0].Key; got != "subagent-live" {
		t.Fatalf("started card names task %q, want subagent-live", got)
	}
	if seenTaskID != "" {
		t.Fatalf("the model's own arguments were rewritten: task_id=%q", seenTaskID)
	}
}

type singleSubagentFanoutLLM struct {
	calls int
}

func (m *singleSubagentFanoutLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "call-subagent-fanout",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "subagent_fanout", Arguments: `{}`},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationDoesNotPromoteCoordinatorModeAfterFanoutOnly(t *testing.T) {
	home := t.TempDir()
	st := toolpkg.NewState(home)
	st.RegisterToolMeta(event.ToolMeta{Name: "subagent_fanout", ReadOnly: true})
	tool, err := llm.NewTool("subagent_fanout", "fanout", func(context.Context, *struct{}) (string, error) {
		return `{"ok":true}`, nil
	})
	if err != nil {
		t.Fatalf("subagent_fanout tool: %v", err)
	}
	ctx := llm.WithAgentSessionID(context.Background(), "sid-no-promote")
	ctx = WithQuerySource(ctx, "repl_main_thread")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())
	if _, err := wrapToolOrchestrationLLMWithHome(&singleSubagentFanoutLLM{}, st, home).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("research in parallel"))},
		[]*llm.Tool{tool},
	); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := toolpkg.ModeFromContext(st.ContextWithRuntimeSessionMode(llm.WithAgentSessionID(context.Background(), "sid-no-promote"))); got != "" {
		t.Fatalf("runtime session mode=%q want empty", got)
	}
	modeState, err := state.Get(home, "sid-no-promote")
	if err != nil {
		t.Fatalf("state.Get: %v", err)
	}
	if modeState.Mode != state.ModeAgent {
		t.Fatalf("persisted mode=%q want agent", modeState.Mode)
	}
}

func (s *orchestrationScriptLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]llm.Message(nil), messages...)
	s.messages = append(s.messages, cp)
	switch len(s.messages) {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-read-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_one", Arguments: `{}`}},
			llm.ToolCall{ID: "call-read-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_two", Arguments: `{}`}},
			llm.ToolCall{ID: "call-write", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "write_one", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

type usageAccumulatingLLM struct {
	calls int
}

func (m *usageAccumulatingLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"a.go"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 100, OutputTokens: 20}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 200, OutputTokens: 30}}, nil
	}
}

type orchestrationTraceRecorder struct {
	mu     sync.Mutex
	events []agent.Event
}

func (r *orchestrationTraceRecorder) Trace(event agent.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func TestToolOrchestrationRunsSafeBatchBeforeSerialWriteAndReplaysOrder(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_one", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "read_two", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "write_one", Destructive: true})

	readStarted := make(chan string, 2)
	releaseReads := make(chan struct{})
	var writeStartedAt time.Time
	var readDoneAt time.Time
	var mu sync.Mutex

	readTool := func(name string) *llm.Tool {
		t.Helper()
		tool, err := llm.NewTool(name, "read", func(context.Context, *struct{}) (string, error) {
			readStarted <- name
			<-releaseReads
			mu.Lock()
			readDoneAt = time.Now()
			mu.Unlock()
			return name + "-out", nil
		})
		if err != nil {
			t.Fatalf("tool %s: %v", name, err)
		}
		return tool
	}
	writeTool, err := llm.NewTool("write_one", "write", func(context.Context, *struct{}) (string, error) {
		mu.Lock()
		writeStartedAt = time.Now()
		mu.Unlock()
		return "write-out", nil
	})
	if err != nil {
		t.Fatalf("write tool: %v", err)
	}

	inner := &orchestrationScriptLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	rec := &orchestrationTraceRecorder{}
	ctx := agent.WithTracer(context.Background(), rec)

	done := make(chan error, 1)
	go func() {
		_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{
			readTool("read_one"),
			readTool("read_two"),
			writeTool,
		})
		done <- err
	}()

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case name := <-readStarted:
			seen[name] = true
		case <-time.After(time.Second):
			t.Fatalf("safe read batch did not start concurrently; seen=%v", seen)
		}
	}
	inProgress := st.InProgressToolIDs()
	if strings.Join(inProgress, ",") != "call-read-1,call-read-2" {
		t.Fatalf("in-progress ids while read batch running=%v", inProgress)
	}
	close(releaseReads)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("orchestrated execution did not finish")
	}

	mu.Lock()
	if writeStartedAt.IsZero() || readDoneAt.IsZero() || writeStartedAt.Before(readDoneAt) {
		t.Fatalf("write started before read batch finished: write=%s readDone=%s", writeStartedAt, readDoneAt)
	}
	mu.Unlock()

	if len(inner.messages) != 2 {
		t.Fatalf("model calls=%d want 2", len(inner.messages))
	}
	replay := inner.messages[1]
	if len(replay) < 4 {
		t.Fatalf("expected assistant tool call plus three tool results, got %d messages", len(replay))
	}
	var ids []string
	for _, msg := range replay {
		if msg.Role == llm.RoleTool {
			ids = append(ids, msg.ToolCallID)
		}
	}
	if strings.Join(ids, ",") != "call-read-1,call-read-2,call-write" {
		t.Fatalf("tool result replay order=%v", ids)
	}
	if got := st.InProgressToolIDs(); len(got) != 0 {
		t.Fatalf("in-progress ids leaked after completion=%v", got)
	}
}

func TestToolOrchestrationAggregatesUsageAcrossInternalLLMCalls(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *readInput) (string, error) {
		return in.FilePath, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	res, err := wrapToolOrchestrationLLM(&usageAccumulatingLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readTool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatalf("expected non-nil usage")
	}
	// Two calls of the tool loop: 100/20 then 200/30.
	//
	// Usage states the request the conversation is standing at — the last
	// call's own — because that is the only figure a window reader may
	// measure. The loop's total is what the run was billed for, so it lives
	// on Billed(); a reader that wants the cost asks for it.
	if res.Usage.InputTokens != 200 || res.Usage.OutputTokens != 30 {
		t.Fatalf("usage=%+v want the settled request input=200 output=30", *res.Usage)
	}
	if billed := res.Billed(); billed == nil || billed.InputTokens != 300 || billed.OutputTokens != 50 {
		t.Fatalf("billed=%+v want input=300 output=50 across both internal calls", billed)
	}
}

type steeringScriptLLM struct {
	mu       sync.Mutex
	messages [][]llm.Message
}

func (s *steeringScriptLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]llm.Message(nil), messages...)
	s.messages = append(s.messages, cp)
	switch len(s.messages) {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 10, OutputTokens: 2}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done after steer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 20, OutputTokens: 4}}, nil
	}
}

func TestToolOrchestrationConsumesPendingSteerBeforeNextSampling(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *readInput) (string, error) {
		return in.FilePath, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	inner := &steeringScriptLLM{}
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("please adjust approach")})
	ctx := WithTurnInputRuntime(context.Background(), rt)
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readTool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done after steer" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if len(inner.messages) != 2 {
		t.Fatalf("model calls=%d want 2", len(inner.messages))
	}
	second := inner.messages[1]
	if len(second) < 4 {
		t.Fatalf("expected assistant tool call, tool result, and steered user message before second sample; got %d messages", len(second))
	}
	last := second[len(second)-1]
	if last.Role != llm.RoleUser {
		t.Fatalf("expected steered user message before second sample, got role=%q", last.Role)
	}
	if got := last.TextContent(); got != "please adjust approach" {
		t.Fatalf("steered user content=%q want %q", got, "please adjust approach")
	}
	if rt.HasSteers() {
		t.Fatalf("expected steer runtime queue drained after sampling")
	}
}

type responseBoundarySteeringLLM struct {
	calls          int
	failAfterStart bool
}

func (m *responseBoundarySteeringLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	sink := llm.StreamSinkFrom(ctx)
	if sink != nil && sink.OnResponseStarted != nil {
		sink.OnResponseStarted()
	}
	if sink != nil && sink.OnReasoningDelta != nil {
		sink.OnReasoningDelta("reasoning after steer")
	}
	if m.failAfterStart {
		return nil, errors.New("stream failed after response start")
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func responseBoundarySteerFixture(t *testing.T, failAfterStart bool) (*toolpkg.State, *TurnInputRuntime, *llm.Tool, *responseBoundarySteeringLLM) {
	t.Helper()
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	tool, err := llm.NewTool("read_file", "read", func(context.Context, *struct {
		FilePath string `json:"file_path"`
	}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("steer before reasoning")})
	return st, rt, tool, &responseBoundarySteeringLLM{failAfterStart: failAfterStart}
}

// A streamed model response is emitted while Execute is still running. The
// delivery acknowledgement must therefore happen at the first output event,
// not after Execute returns, or the transcript shows the resulting reasoning
// before the user steer that caused it.
func TestSteerDeliveryCommitsBeforeFirstStreamEvent(t *testing.T) {
	st, rt, tool, inner := responseBoundarySteerFixture(t, false)
	var events []string
	rt.SetChangeHook(func([]TurnInputEntry) { events = append(events, "steer delivered") })
	ctx := WithTurnInputRuntime(context.Background(), rt)
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnReasoningDelta: func(string) { events = append(events, "reasoning") },
	})

	_, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got, want := strings.Join(events, ","), "steer delivered,reasoning"; got != want {
		t.Fatalf("event order = %q, want %q", got, want)
	}
	if rt.HasSteers() {
		t.Fatal("steer remained queued after the provider began responding")
	}
}

// Once any output event has arrived, the model demonstrably received the
// steer. A later stream error must keep it committed; rolling it back would both
// duplicate it on retry and move the user row behind already-rendered output.
func TestSteerDeliveryStaysCommittedWhenStreamFailsAfterResponseStart(t *testing.T) {
	st, rt, tool, inner := responseBoundarySteerFixture(t, true)
	var events []string
	rt.SetChangeHook(func([]TurnInputEntry) { events = append(events, "steer delivered") })
	capture := NewPartialSessionCapture()
	ctx := WithTurnInputRuntime(context.Background(), rt)
	ctx = WithPartialSessionCapture(ctx, capture)
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnReasoningDelta: func(string) { events = append(events, "reasoning") },
	})

	_, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if err == nil || !strings.Contains(err.Error(), "stream failed after response start") {
		t.Fatalf("Execute error = %v", err)
	}
	if got, want := strings.Join(events, ","), "steer delivered,reasoning"; got != want {
		t.Fatalf("event order = %q, want %q", got, want)
	}
	if rt.HasSteers() {
		t.Fatal("already-delivered steer was incorrectly rolled back after a partial response")
	}
	snapshot := capture.Snapshot()
	if len(snapshot) == 0 || snapshot[len(snapshot)-1].Role != llm.RoleUser || snapshot[len(snapshot)-1].TextContent() != "steer before reasoning" {
		t.Fatalf("partial session lost committed steer: %#v", snapshot)
	}
}

type steerWithoutToolCallLLM struct {
	mu       sync.Mutex
	messages [][]llm.Message
}

func (s *steerWithoutToolCallLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]llm.Message(nil), messages...)
	s.messages = append(s.messages, cp)
	switch len(s.messages) {
	case 1:
		// Final response with no tool calls — the turn would normally end here.
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 10, OutputTokens: 2}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("addressed steer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 20, OutputTokens: 4}}, nil
	}
}

// A steer enqueued during a tool-call-free response must still be delivered even
// though the turn was about to complete — regression for queued messages that
// were silently dropped when no further tool call followed.
func TestToolOrchestrationConsumesPendingSteerWhenTurnHasNoToolCall(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())

	inner := &steerWithoutToolCallLLM{}
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("actually, also do X")})
	ctx := WithTurnInputRuntime(context.Background(), rt)
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		nil,
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "addressed steer" {
		t.Fatalf("expected the model to respond to the steer, got %#v", res)
	}
	if len(inner.messages) != 2 {
		t.Fatalf("model calls=%d want 2 (steer should re-sample)", len(inner.messages))
	}
	second := inner.messages[1]
	last := second[len(second)-1]
	if last.Role != llm.RoleUser {
		t.Fatalf("expected steered user message before second sample, got role=%q", last.Role)
	}
	if got := last.TextContent(); got != "actually, also do X" {
		t.Fatalf("steered user content=%q want %q", got, "actually, also do X")
	}
	prev := second[len(second)-2]
	if prev.Role != llm.RoleAssistant || prev.TextContent() != "first answer" {
		t.Fatalf("expected prior assistant answer retained before steer, got role=%q text=%q", prev.Role, prev.TextContent())
	}
	if rt.HasSteers() {
		t.Fatalf("expected steer runtime queue drained")
	}
}

// retractDuringCallLLM answers the first sampling with a tool call. On the
// second — the one carrying the queued steers — it stands in for the user
// pressing the recall key while the request waits on the provider: it recalls
// from the conversation queue, then waits for the abort that recall triggers.
// Every later sampling finishes the turn.
type retractDuringCallLLM struct {
	queue    *InputQueue
	recalled []Input
	calls    [][]llm.Message
}

func (m *retractDuringCallLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	switch len(m.calls) {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		in, ok := m.queue.Recall()
		if !ok {
			return nil, errors.New("recall refused a steer that is still in the queue")
		}
		m.recalled = append(m.recalled, in)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, errors.New("recalling an in-flight steer did not abort the call carrying it")
		}
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

func readFileTestTool(t *testing.T) *llm.Tool {
	t.Helper()
	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, _ *readInput) (string, error) {
		return "package main", nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}
	return readTool
}

// A steer taken for a model call that has not begun answering still shows in
// the queue, so recall must hand it back — and the model must never see it:
// the call carrying it is abandoned and re-sent with only the steers left.
func TestRetractedInFlightSteerIsResentWithoutIt(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "keep the old API", Parts: []llm.ContentPart{llm.Text("keep the old API")}})
	q.Steer(Input{Text: "never mind", Parts: []llm.ContentPart{llm.Text("never mind")}})

	inner := &retractDuringCallLLM{queue: q}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readFileTestTool(t)},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if len(inner.recalled) != 1 || inner.recalled[0].Text != "never mind" {
		t.Fatalf("recalled %#v, want the newest steer", inner.recalled)
	}
	if len(inner.calls) != 3 {
		t.Fatalf("model calls=%d want 3 (tool call, abandoned call, re-sent call)", len(inner.calls))
	}
	third := inner.calls[2]
	if last := third[len(third)-1]; last.Role != llm.RoleUser || last.TextContent() != "keep the old API" {
		t.Fatalf("re-sent call must end with the steer left, got %v", roles(third))
	}
	for _, msg := range append(append([]llm.Message(nil), third...), res.Session...) {
		if msg.TextContent() == "never mind" {
			t.Fatal("the retracted steer reached the model or the persisted session")
		}
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "keep the old API" {
		t.Fatalf("delivered = %#v, want only the steer the model answered", delivered)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("queue not empty: %#v", preview)
	}
}

// interruptDuringCallLLM streams a partial answer and then blocks, so the test
// can press Esc mid-call the way a user does: the steer is queued while the
// call is running, the call is abandoned, and the same turn asks again.
type interruptDuringCallLLM struct {
	rt    *TurnInputRuntime
	q     *InputQueue
	calls [][]llm.Message
	// interrupted records that the second call observed its own cancellation.
	interrupted bool
}

func (m *interruptDuringCallLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	switch len(m.calls) {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnDelta != nil {
			sink.OnDelta("half an answer")
		}
		// The real path: the queue stamps the entry's seq and hands it to the
		// attached runtime, which is what the surface's composer does.
		if !m.q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
			return nil, errors.New("steer refused while the turn was running")
		}
		if !m.rt.InterruptToSend() {
			return nil, errors.New("InterruptToSend refused a queued steer")
		}
		<-ctx.Done()
		m.interrupted = true
		return nil, ctx.Err()
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// TestInterruptToSendStopsTheCallAndContinuesTheTurn is the engine contract
// Esc's "interrupt and send immediately" rests on: the call in flight is
// abandoned where it is, what it had already said stays in the turn, and the
// same turn asks again carrying the steer — one run, no turn boundary.
func TestInterruptToSendStopsTheCallAndContinuesTheTurn(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	inner := &interruptDuringCallLLM{q: q, rt: rt}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		llm.WithStreamSink(WithTurnInputRuntime(context.Background(), rt), streamTestSink()),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readFileTestTool(t)},
	)
	if err != nil {
		t.Fatalf("an interrupted call ended the turn: %v", err)
	}
	if !inner.interrupted {
		t.Fatal("the abandoned call never observed its own cancellation")
	}
	if len(inner.calls) != 3 {
		t.Fatalf("model calls=%d want 3 (tool call, abandoned call, call carrying the steer)", len(inner.calls))
	}
	third := inner.calls[2]
	if last := third[len(third)-1]; last.Role != llm.RoleUser || last.TextContent() != "keep going" {
		t.Fatalf("the call after the interrupt must end with the steer, got %v", roles(third))
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	// The half answer is kept, not discarded the way a retraction discards it:
	// the user already read it, and the next request has to carry it.
	half, steer := -1, -1
	for i, msg := range res.Session {
		switch msg.TextContent() {
		case "half an answer":
			half = i
		case "keep going":
			steer = i
		}
	}
	if half < 0 || steer < 0 {
		t.Fatalf("persisted session lost the half answer or the steer: %v", roles(res.Session))
	}
	if half > steer {
		t.Fatalf("the steer must follow the answer it interrupted, session=%v", roles(res.Session))
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "keep going" {
		t.Fatalf("delivered = %#v, want only the steer the model answered", delivered)
	}
}

// A retry back-off wait is not work: a message typed while the model call in
// flight sleeps between attempts ends that wait at once and the next request
// carries it, instead of the message waiting out a wait (the default budget's
// 100 retries sum to about two days). The wait here is an hour long; the
// steer must reach the next request well before it.
func TestASteerEndsARetryWaitAndReachesTheNextRequest(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	waitBegun := make(chan struct{})
	var once sync.Once
	inner := &serverErrorThenAnswerLLM{}
	networkRetry := llm.NewStreamRetry(
		100,
		llm.WithUpwardJitter(),
		llm.WithRetryAfter(func(error) time.Duration { return time.Hour }, 0),
		llm.WithRetryNotify(func(_ context.Context, tr llm.TransportRetry) {
			if tr.Wait > 0 && !tr.Cleared {
				once.Do(func() { close(waitBegun) })
			}
		}),
	)
	go func() {
		<-waitBegun
		q.Steer(Input{Text: "continue", Parts: []llm.ContentPart{llm.Text("continue")}})
	}()

	ctx, cancel := context.WithTimeout(WithTurnInputRuntime(context.Background(), rt), 20*time.Second)
	defer cancel()
	started := time.Now()
	res, err := wrapToolOrchestrationLLM(networkRetry(inner), st).Execute(
		llm.WithStreamSink(ctx, streamTestSink()),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readFileTestTool(t)},
	)
	if err != nil {
		t.Fatalf("the retry wait never ended for the steer: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the steer waited %s: the retry wait was not ended by it", elapsed)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	calls := inner.recordedCalls()
	if len(calls) < 2 {
		t.Fatalf("model calls = %d, want the failed attempt and the call carrying the steer", len(calls))
	}
	next := calls[1]
	if last := next[len(next)-1]; last.Role != llm.RoleUser || last.TextContent() != "continue" {
		t.Fatalf("the request after the wait must end with the steer, got %v", roles(next))
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "continue" {
		t.Fatalf("delivered = %#v, want the steer the next request carried", delivered)
	}
}

// serverErrorThenAnswerLLM fails its first call with a server error the
// network retry classifies as retryable, and answers every later call "done".
type serverErrorThenAnswerLLM struct {
	mu    sync.Mutex
	calls [][]llm.Message
}

func (m *serverErrorThenAnswerLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	n := len(m.calls)
	m.mu.Unlock()
	if n == 1 {
		return nil, &llm.APIError{StatusCode: 500, Message: "upstream"}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func (m *serverErrorThenAnswerLLM) recordedCalls() [][]llm.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]llm.Message(nil), m.calls...)
}

// steerAtInterruptParkedLLM presses Esc in the middle of a streaming call and
// then parks the call that carries the steer before it writes a byte: the test
// can then ask what the surface was told while the model was still silent.
type steerAtInterruptParkedLLM struct {
	rt      *TurnInputRuntime
	q       *InputQueue
	calls   [][]llm.Message
	entered chan struct{}
	release chan struct{}
}

func (m *steerAtInterruptParkedLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	if len(m.calls) > 1 {
		// The call that carries the steer: nothing to say yet, and the turn
		// waits here until the test has looked at the queue.
		if len(m.calls) == 2 {
			close(m.entered)
		}
		<-m.release
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnDelta != nil {
		sink.OnDelta("half an answer")
	}
	// The real path: the queue stamps the entry's seq and hands it to the
	// attached runtime, which is what the surface's composer does.
	if !m.q.Steer(Input{Text: "send it now", Parts: []llm.ContentPart{llm.Text("send it now")}}) {
		return nil, errors.New("steer refused while the turn was running")
	}
	if !m.rt.InterruptToSend() {
		return nil, errors.New("InterruptToSend refused a queued steer")
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestInterruptToSendHandsTheSteerOverBeforeTheModelAnswers is the timing Esc
// promises: the surface shows the message it just sent while the next call is
// still silent. Waiting for that call's first output made the delay equal the
// provider's time to first token, which is the seconds-long lag users see.
func TestInterruptToSendHandsTheSteerOverBeforeTheModelAnswers(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	inner := &steerAtInterruptParkedLLM{rt: rt, q: q, entered: make(chan struct{}), release: make(chan struct{})}
	type outcome struct {
		res *llm.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := wrapToolOrchestrationLLM(inner, st).Execute(
			llm.WithStreamSink(WithTurnInputRuntime(context.Background(), rt), streamTestSink()),
			[]llm.Message{llm.UserMessage(llm.Text("go"))},
			nil,
		)
		done <- outcome{res: res, err: err}
	}()
	<-inner.entered

	// The call is parked before its first token: whatever the queue says now is
	// what the surface showed in this window.
	var delivered []Input
	for deadline := time.Now().Add(2 * time.Second); len(delivered) == 0 && time.Now().Before(deadline); {
		delivered = q.TakeDelivered()
		if len(delivered) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	close(inner.release)
	if len(delivered) != 1 || delivered[0].Text != "send it now" {
		t.Fatalf("the steer was not reported as sent while the call was silent: delivered=%#v", delivered)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("queue still shows the steer Esc sent: %#v", preview)
	}

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("the turn ended after the handoff: %v", out.err)
		}
		if out.res == nil || out.res.Message == nil || out.res.Message.TextContent() != "done" {
			t.Fatalf("unexpected result: %#v", out.res)
		}
		found := false
		for _, msg := range out.res.Session {
			if msg.TextContent() == "send it now" {
				found = true
			}
		}
		if !found {
			t.Fatalf("the persisted session lost the steer: %v", roles(out.res.Session))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not finish after the parked call was released")
	}
}

// writeProbeSkill writes a real SKILL.md whose body a test can look for in the
// request the model receives.
func writeProbeSkill(t *testing.T) string {
	return writeNamedProbeSkill(t, "probe-skill", probeSkillBody)
}

func writeNamedProbeSkill(t *testing.T, name, skillBody string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	body := "---\nname: " + name + "\ndescription: probe\n---\n" + skillBody + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	return path
}

const probeSkillBody = "PROBE-SKILL-BODY-7f3a"

// toolThenAnswerLLM calls one tool on its first sampling — which is where a
// queued steer is delivered — and answers on every sampling after it. It keeps
// what each request carried, which is the only place a skill activation shows.
type toolThenAnswerLLM struct {
	calls [][]llm.Message
}

func (m *toolThenAnswerLLM) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), msgs...))
	if len(m.calls) == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// A steer typed as a skill command in a subagent's view activates that skill:
// the request carrying the steer also carries the skill's instructions, with a
// Skill card to show the load happened.
func TestSteerTypedAsASkillCommandActivatesTheSkill(t *testing.T) {
	skillPath := writeProbeSkill(t)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "tighten it", Parts: []llm.ContentPart{llm.Text("tighten it")},
		SkillName: "probe-skill", SkillPath: skillPath})

	var steps []toolpkg.StepEvent
	ctx := toolpkg.WithStepHook(WithTurnInputRuntime(context.Background(), rt),
		func(_ context.Context, evt toolpkg.StepEvent) { steps = append(steps, evt) })

	inner := &toolThenAnswerLLM{}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if len(inner.calls) != 2 {
		t.Fatalf("model calls=%d want 2 (tool call, then the answer with the steer)", len(inner.calls))
	}
	second := inner.calls[1]
	if len(second) < 2 {
		t.Fatalf("second request = %v, want the activation and the steer", roles(second))
	}
	activation, steer := second[len(second)-2], second[len(second)-1]
	if activation.Role != llm.RoleUser || !activation.IsMeta {
		t.Fatalf("message before the steer = %v, want the skill activation as a meta message", roles(second))
	}
	if !strings.Contains(activation.TextContent(), "The user selected the `probe-skill` skill") ||
		!strings.Contains(activation.TextContent(), probeSkillBody) {
		t.Fatalf("activation does not carry the skill: %q", activation.TextContent())
	}
	if steer.Role != llm.RoleUser || steer.IsMeta || steer.TextContent() != "tighten it" {
		t.Fatalf("last message = %v, want the steer's own words", roles(second))
	}
	var started, completed []toolpkg.StepEvent
	for _, evt := range steps {
		if evt.ToolName != "skill" || evt.SkillName != "probe-skill" {
			continue
		}
		switch evt.Kind {
		case event.RunEventToolStarted:
			started = append(started, evt)
		case event.RunEventToolCompleted:
			completed = append(completed, evt)
		}
	}
	if len(started) != 1 || len(completed) != 1 {
		t.Fatalf("skill cards = %d started / %d completed, want one of each", len(started), len(completed))
	}
	if completed[0].Error != "" {
		t.Fatalf("skill card completed with error %q", completed[0].Error)
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "tighten it" {
		t.Fatalf("delivered = %#v, want the steer that was answered", delivered)
	}
}

func TestMultiSkillSteerActivatesEverySelectedSkill(t *testing.T) {
	const bodyOne = "PROBE-ONE-BODY-9b1c"
	const bodyTwo = "PROBE-TWO-BODY-4d8e"
	p1 := writeNamedProbeSkill(t, "probe-skill", bodyOne)
	p2 := writeNamedProbeSkill(t, "probe-two", bodyTwo)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: " tighten ", Parts: []llm.ContentPart{llm.Text("tighten it")},
		Skills: []SkillSelection{{Name: "probe-skill", Path: p1}, {Name: "probe-two", Path: p2}}})

	var steps []toolpkg.StepEvent
	ctx := toolpkg.WithStepHook(WithTurnInputRuntime(context.Background(), rt),
		func(_ context.Context, evt toolpkg.StepEvent) { steps = append(steps, evt) })

	inner := &toolThenAnswerLLM{}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if len(inner.calls) != 2 {
		t.Fatalf("model calls=%d want 2 (tool call, then the answer with the steer)", len(inner.calls))
	}
	second := inner.calls[1]
	if len(second) < 3 {
		t.Fatalf("second request = %v, want two activations and the steer", roles(second))
	}
	firstAct := second[len(second)-3]
	secondAct := second[len(second)-2]
	steer := second[len(second)-1]
	if firstAct.Role != llm.RoleUser || !firstAct.IsMeta ||
		!strings.Contains(firstAct.TextContent(), "probe-skill") || !strings.Contains(firstAct.TextContent(), bodyOne) {
		t.Fatalf("first activation = %q, want probe-skill body", firstAct.TextContent())
	}
	if secondAct.Role != llm.RoleUser || !secondAct.IsMeta ||
		!strings.Contains(secondAct.TextContent(), "probe-two") || !strings.Contains(secondAct.TextContent(), bodyTwo) {
		t.Fatalf("second activation = %q, want probe-two body", secondAct.TextContent())
	}
	if steer.Role != llm.RoleUser || steer.IsMeta || steer.TextContent() != "tighten it" {
		t.Fatalf("last message = %q (meta=%v), want the steer's own words last", steer.TextContent(), steer.IsMeta)
	}
	var completed []toolpkg.StepEvent
	for _, evt := range steps {
		if evt.ToolName == "skill" && evt.Kind == event.RunEventToolCompleted {
			completed = append(completed, evt)
		}
	}
	if len(completed) != 2 {
		t.Fatalf("completed skill cards = %d, want 2 (%#v)", len(completed), completed)
	}
	if completed[0].SkillName != "probe-skill" || completed[1].SkillName != "probe-two" {
		t.Fatalf("skill card order = %q, %q, want probe-skill then probe-two", completed[0].SkillName, completed[1].SkillName)
	}
	if completed[0].StepID == "" || completed[1].StepID == "" || completed[0].StepID == completed[1].StepID {
		t.Fatalf("skill card step IDs must be distinct and non-empty: %q vs %q", completed[0].StepID, completed[1].StepID)
	}
	if completed[0].Error != "" || completed[1].Error != "" {
		t.Fatalf("skill card errors = %q, %q, want none", completed[0].Error, completed[1].Error)
	}
}

// A skill-carrying steer is reported delivered before its Skill card: the
// person's message is drawn first and the activation it caused after it — the
// order a turn that starts with the command draws (the user card at
// submission, the Skill card in preload).
func TestSkillSteerIsDeliveredBeforeItsSkillCard(t *testing.T) {
	skillPath := writeProbeSkill(t)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "/probe-skill tighten it", Display: "/probe-skill tighten it",
		Parts: []llm.ContentPart{llm.Text("tighten it")}, SkillName: "probe-skill", SkillPath: skillPath})

	var mu sync.Mutex
	var order []string
	rt.AddChangeHook(func([]TurnInputEntry) {
		mu.Lock()
		order = append(order, "delivered")
		mu.Unlock()
	})
	ctx := toolpkg.WithStepHook(WithTurnInputRuntime(context.Background(), rt),
		func(_ context.Context, evt toolpkg.StepEvent) {
			mu.Lock()
			order = append(order, "step:"+evt.ToolName+":"+string(evt.Kind))
			mu.Unlock()
		})

	inner := &toolThenAnswerLLM{}
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	mu.Lock()
	got := append([]string(nil), order...)
	mu.Unlock()
	deliveredAt, startedAt, completed := -1, -1, 0
	for i, entry := range got {
		switch entry {
		case "delivered":
			if deliveredAt < 0 {
				deliveredAt = i
			}
		case "step:skill:" + event.RunEventToolStarted:
			if startedAt < 0 {
				startedAt = i
			}
		case "step:skill:" + event.RunEventToolCompleted:
			completed++
		}
	}
	if deliveredAt < 0 || startedAt < 0 {
		t.Fatalf("order = %v, want both the delivery and the skill card", got)
	}
	if deliveredAt > startedAt {
		t.Fatalf("order = %v, want the delivery reported before the Skill card", got)
	}
	if completed != 1 {
		t.Fatalf("order = %v, want exactly one skill card completion", got)
	}

	// The model reads the request the command expanded into, and the row a
	// replay draws keeps the line as typed.
	second := inner.calls[1]
	last := second[len(second)-1]
	if last.TextContent() != "tighten it" {
		t.Fatalf("last message = %q, want the request the command expanded into", last.TextContent())
	}
	if last.DisplayText != "/probe-skill tighten it" {
		t.Fatalf("last message display = %q, want the line as typed", last.DisplayText)
	}
}

// A steer whose skill fails to load still reaches the model: the failure shows
// as the skill's own failed card, not as a lost message.
func TestSteerWhoseSkillFailsToLoadIsStillDelivered(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "tighten it", Parts: []llm.ContentPart{llm.Text("tighten it")},
		SkillName: "probe-skill", SkillPath: filepath.Join(t.TempDir(), "gone", "SKILL.md")})

	var steps []toolpkg.StepEvent
	ctx := toolpkg.WithStepHook(WithTurnInputRuntime(context.Background(), rt),
		func(_ context.Context, evt toolpkg.StepEvent) { steps = append(steps, evt) })

	inner := &toolThenAnswerLLM{}
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(inner.calls) != 2 {
		t.Fatalf("model calls=%d want 2 (tool call, then the answer with the steer)", len(inner.calls))
	}
	second := inner.calls[1]
	if last := second[len(second)-1]; last.Role != llm.RoleUser || last.TextContent() != "tighten it" {
		t.Fatalf("second request must end with the steer, got %v", roles(second))
	}
	for _, msg := range second {
		if msg.IsMeta || strings.Contains(msg.TextContent(), probeSkillBody) {
			t.Fatalf("a skill that failed to load was still activated: %q", msg.TextContent())
		}
	}
	var failed *toolpkg.StepEvent
	for i, evt := range steps {
		if evt.ToolName == "skill" && evt.Kind == event.RunEventToolCompleted {
			failed = &steps[i]
		}
	}
	if failed == nil || failed.Error == "" {
		t.Fatalf("the failed load drew no failed skill card: %#v", steps)
	}
}

// recordingProgressStore logs each block-end write into the shared order log
// before handing it to the real store, so a test can place a transcript write
// against the events around it.
type recordingProgressStore struct {
	*state.SessionStore
	log *orderedStepLog
}

func (r *recordingProgressStore) AppendMessageSequenceForRun(ctx context.Context, sessionID, runID string, messages []llm.Message, model, usageJSON string) error {
	roles := make([]string, 0, len(messages))
	for _, msg := range messages {
		roles = append(roles, msg.Role)
	}
	r.log.add("flush:" + strings.Join(roles, ","))
	return r.SessionStore.AppendMessageSequenceForRun(ctx, sessionID, runID, messages, model, usageJSON)
}

// A skill-carrying steer is on disk before its Skill card is published: a
// replay anchors the card after the latest user row no later than the event,
// which is the steer's own row only if that row landed first.
func TestSkillSteerRowIsWrittenBeforeItsSkillCard(t *testing.T) {
	ctx := context.Background()
	const sid = "skill-steer-flush"
	store, runID := newProgressStore(t, sid)
	skillPath := writeProbeSkill(t)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{
		Text: "/probe-skill tighten it", Display: "/probe-skill tighten it",
		Parts:     []llm.ContentPart{llm.Text("tighten it")},
		SkillName: "probe-skill", SkillPath: skillPath,
	})

	log := &orderedStepLog{}
	rt.AddChangeHook(func([]TurnInputEntry) { log.add("delivered") })
	execCtx := WithTurnInputRuntime(
		toolpkg.WithStepHook(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
			func(_ context.Context, evt toolpkg.StepEvent) {
				log.add("step:" + evt.ToolName + ":" + string(evt.Kind))
			}), rt)
	rec := &recordingProgressStore{SessionStore: store, log: log}
	w := wrapToolOrchestrationLLMWithProgress(&toolThenAnswerLLM{}, st, "", rec,
		func(context.Context) string { return "gpt-main" })
	if _, err := w.Execute(execCtx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	deliveredAt, flushAt, cardAt := -1, -1, -1
	for i, entry := range log.snapshot() {
		switch {
		case entry == "delivered":
			if deliveredAt < 0 {
				deliveredAt = i
			}
		case cardAt < 0 && entry == "step:skill:"+event.RunEventToolStarted:
			cardAt = i
		}
	}
	if deliveredAt < 0 || cardAt < 0 {
		t.Fatalf("order = %v, want the delivery and the Skill card", log.snapshot())
	}
	// The write that puts the steer's own row on disk is the one right before
	// the card; an earlier block-end write carrying the turn's first user row
	// is not it.
	for i, entry := range log.snapshot()[:cardAt] {
		if strings.HasPrefix(entry, "flush:") && strings.Contains(entry, llm.RoleUser) {
			flushAt = i
		}
	}
	if flushAt < 0 {
		t.Fatalf("order = %v, want a user row written before the Skill card", log.snapshot())
	}
	if !(deliveredAt < flushAt && flushAt < cardAt) {
		t.Fatalf("order = %v, want delivered < flush(user) < step:skill:tool_call_started", log.snapshot())
	}

	// Two rows are the person's own — the turn's opener and the steer. The skill
	// activation rides as a meta user row, which a replay does not draw as one.
	rows, err := store.ListAllMessages(ctx, sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	person := 0
	typed := ""
	for _, row := range rows {
		if row.Role == llm.RoleUser && !strings.Contains(row.PartsJSON, `"type":"is_meta"`) {
			person++
			typed = row.Content
		}
	}
	if person != 2 {
		t.Fatalf("user rows = %d, want the opener and the steer (rows: %v)", person, transcriptRoles(t, store, sid))
	}
	if typed != "/probe-skill tighten it" {
		t.Fatalf("steer row content = %q, want the line as typed", typed)
	}
}

// A skill-carrying steer whose call rolls back shows no card: the load the
// abandoned call made is not written, and the attempt that finally carries the
// steer shows its card once, after the message.
func TestSkillSteerCardIsShownOnceAfterARolledBackCall(t *testing.T) {
	const sid = "skill-steer-rollback"
	store, runID := newProgressStore(t, sid)
	skillPath := writeProbeSkill(t)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{
		Text: "/probe-skill tighten it", Display: "/probe-skill tighten it",
		Parts:     []llm.ContentPart{llm.Text("tighten it")},
		SkillName: "probe-skill", SkillPath: skillPath,
	})

	log := &orderedStepLog{}
	rt.AddChangeHook(func([]TurnInputEntry) { log.add("delivered") })
	execCtx := WithTurnInputRuntime(
		toolpkg.WithStepHook(llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
			func(_ context.Context, evt toolpkg.StepEvent) {
				log.add("step:" + evt.ToolName + ":" + string(evt.Kind))
			}), rt)
	rec := &recordingProgressStore{SessionStore: store, log: log}
	w := wrapToolOrchestrationLLMWithProgress(&failAfterToolCallLLM{}, st, "", rec,
		func(context.Context) string { return "gpt-main" })
	msgs := []llm.Message{llm.UserMessage(llm.Text("go"))}

	// The failing call never established delivery: no card, and the steer is
	// back in the queue for whoever carries it next.
	if _, err := w.Execute(execCtx, msgs, []*llm.Tool{readFileTestTool(t)}); err == nil {
		t.Fatal("Execute: want the failing call's error")
	}
	countSkillSteps := func(kind string) int {
		n := 0
		for _, entry := range log.snapshot() {
			if entry == "step:skill:"+kind {
				n++
			}
		}
		return n
	}
	if started := countSkillSteps(event.RunEventToolStarted); started != 0 {
		t.Fatalf("a rolled-back call drew %d Skill cards, want none: %v", started, log.snapshot())
	}
	if len(q.Preview().Steers) != 1 {
		t.Fatalf("queue steers = %v, want the rolled-back steer back in the queue", q.Preview().Steers)
	}
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	for _, row := range rows {
		if strings.Contains(row.PartsJSON, "tighten it") {
			t.Fatalf("a rolled-back steer reached the transcript: %+v", row)
		}
	}

	// The next attempt carries it: one card, drawn after the person's message.
	second := &toolThenAnswerLLM{}
	w2 := wrapToolOrchestrationLLMWithProgress(second, st, "", rec,
		func(context.Context) string { return "gpt-main" })
	if _, err := w2.Execute(execCtx, msgs, []*llm.Tool{readFileTestTool(t)}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if started := countSkillSteps(event.RunEventToolStarted); started != 1 {
		t.Fatalf("Skill cards = %d, want exactly one: %v", started, log.snapshot())
	}
	if completed := countSkillSteps(event.RunEventToolCompleted); completed != 1 {
		t.Fatalf("completed Skill cards = %d, want exactly one: %v", completed, log.snapshot())
	}
	deliveredAt, cardAt := -1, -1
	for i, entry := range log.snapshot() {
		switch {
		case entry == "delivered":
			deliveredAt = i
		case cardAt < 0 && entry == "step:skill:"+event.RunEventToolStarted:
			cardAt = i
		}
	}
	if deliveredAt < 0 || cardAt < 0 || deliveredAt > cardAt {
		t.Fatalf("order = %v, want the message before the card", log.snapshot())
	}
}

// retractAtAnswerLLM ends the turn without a tool call — the branch that
// reopens it for a queued steer — and then, on the sampling that carries the
// steer, recalls it the way the user's recall key would.
type retractAtAnswerLLM struct {
	queue *InputQueue
	calls int
}

func (m *retractAtAnswerLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 10, OutputTokens: 2}}, nil
	}
	if _, ok := m.queue.Recall(); !ok {
		return nil, errors.New("recall refused a steer that is still in the queue")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, errors.New("recalling an in-flight steer did not abort the call carrying it")
	}
}

// When every steer that reopened a finished turn is retracted, the turn ends
// on the answer it had already reached — once, and counted once.
func TestRetractingEveryReopeningSteerEndsTurnOnTheAnswer(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "actually, also do X", Parts: []llm.ContentPart{llm.Text("actually, also do X")}})

	inner := &retractAtAnswerLLM{queue: q}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		nil,
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if inner.calls != 2 {
		t.Fatalf("model calls=%d want 2 (the answer, then the abandoned call)", inner.calls)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "first answer" {
		t.Fatalf("the turn must end on the answer it had reached, got %#v", res)
	}
	if len(res.Session) != 2 || res.Session[1].TextContent() != "first answer" {
		t.Fatalf("session = %v, want the request and the answer once", roles(res.Session))
	}
	if res.Usage == nil || res.Usage.InputTokens != 10 {
		t.Fatalf("usage = %#v, want the answer counted once", res.Usage)
	}
	if delivered := q.TakeDelivered(); len(delivered) != 0 {
		t.Fatalf("a retracted steer was rendered as sent: %#v", delivered)
	}
	if rt.HasSteers() || q.Preview().Visible() {
		t.Fatal("the retracted steer is still queued")
	}
}

// answerThenRecallLLM begins answering the call that carries the steer — the
// response-start boundary — and only then tries to recall it.
type answerThenRecallLLM struct {
	queue      *InputQueue
	calls      int
	recalledOK bool
}

func (m *answerThenRecallLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnResponseStarted != nil {
		sink.OnResponseStarted()
	}
	_, m.recalledOK = m.queue.Recall()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// Once the model has begun answering a steer it has left the queue and can no
// longer be recalled: the user sees it as a sent message instead.
func TestSteerCannotBeRecalledOnceTheModelAnswersIt(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "too late", Parts: []llm.ContentPart{llm.Text("too late")}})
	inner := &answerThenRecallLLM{queue: q}
	ctx := llm.WithStreamSink(WithTurnInputRuntime(context.Background(), rt), &llm.StreamSink{})
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if inner.recalledOK {
		t.Fatal("a steer the model is answering was handed back for editing")
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "too late" {
		t.Fatalf("delivered = %#v, want the answered steer", delivered)
	}
}

// recallThenLeakLLM recalls the in-flight steer, then behaves like a provider
// whose first output event raced the abort: it fires the response-start
// boundary and a delta, and even returns a complete answer. None of that may
// reach the surface or the session.
type recallThenLeakLLM struct {
	queue *InputQueue
	calls int
}

func (m *recallThenLeakLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		if _, ok := m.queue.Recall(); !ok {
			return nil, errors.New("recall refused a steer that is still in the queue")
		}
		sink.OnResponseStarted()
		sink.OnDelta("answer to the retracted steer")
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer to the retracted steer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		sink.OnResponseStarted()
		sink.OnDelta("done")
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

func TestAbandonedCallOutputNeverReachesTheSurface(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "retract me", Parts: []llm.ContentPart{llm.Text("retract me")}})
	var events []string
	ctx := llm.WithStreamSink(WithTurnInputRuntime(context.Background(), rt), &llm.StreamSink{
		OnResponseStarted: func() { events = append(events, "started") },
		OnDelta:           func(text string) { events = append(events, text) },
	})
	inner := &recallThenLeakLLM{queue: q}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got, want := strings.Join(events, ","), "started,done"; got != want {
		t.Fatalf("surface saw %q, want %q: the abandoned call's output leaked", got, want)
	}
	if inner.calls != 3 || res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("calls=%d result=%#v, want the turn finished by a fresh call", inner.calls, res)
	}
	for _, msg := range res.Session {
		if strings.Contains(msg.TextContent(), "retract") {
			t.Fatalf("the abandoned exchange reached the session: %v", roles(res.Session))
		}
	}
}

// discardDuringCallLLM answers the first sampling with a tool call. On the
// second — the one carrying the queued steer — the user leaves the
// conversation, which discards its queue, and the call waits for the abort
// that triggers. Every later sampling finishes the turn.
type discardDuringCallLLM struct {
	queue   *InputQueue
	dropped int
	calls   [][]llm.Message
}

func (m *discardDuringCallLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	switch len(m.calls) {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		m.dropped = m.queue.Discard()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, errors.New("discarding an in-flight steer did not abort the call carrying it")
		}
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// Leaving a conversation discards its queue. A steer already taken for a model
// call that has not begun answering must go with it — otherwise the outgoing
// run hands it to the model with nothing left to render it into the transcript.
func TestDiscardRetractsTheInFlightSteer(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "left behind", Parts: []llm.ContentPart{llm.Text("left behind")}})

	inner := &discardDuringCallLLM{queue: q}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readFileTestTool(t)},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if inner.dropped != 1 {
		t.Fatalf("dropped = %d, want 1: the in-flight steer was never answered", inner.dropped)
	}
	if len(inner.calls) != 3 {
		t.Fatalf("model calls=%d want 3 (tool call, abandoned call, re-sent call)", len(inner.calls))
	}
	if third := inner.calls[2]; third[len(third)-1].Role != llm.RoleTool {
		t.Fatalf("re-sent call must end at the tool result, got %v", roles(third))
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	for _, msg := range res.Session {
		if msg.TextContent() == "left behind" {
			t.Fatal("the discarded steer reached the persisted session")
		}
	}
	if delivered := q.TakeDelivered(); len(delivered) != 0 {
		t.Fatalf("a discarded steer was rendered as sent: %#v", delivered)
	}
}

type parallelReadFileBatchLLM struct {
	calls int
}

type requestPermissionsThenDoneLLM struct {
	calls int
}

func (m *requestPermissionsThenDoneLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:   "call-permissions",
			Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{
				Name:      "request_permissions",
				Arguments: `{}`,
			},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationSurfacesRequestPermissionsLifecycle(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "request_permissions", ReadOnly: true})
	tool, err := llm.NewTool("request_permissions", "request", func(ctx context.Context, _ *struct{}) (string, error) {
		toolpkg.CaptureToolOutput(ctx, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
		return `{"permissions":{},"scope":"turn"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.ToolName == "request_permissions" {
			events = append(events, evt)
		}
	})
	res, err := wrapToolOrchestrationLLM(&requestPermissionsThenDoneLLM{}, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{tool},
	)
	if err != nil || res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("tool result did not continue to model: res=%#v err=%v", res, err)
	}
	if len(events) != 2 {
		t.Fatalf("lifecycle events=%d want 2", len(events))
	}
	for _, evt := range events {
		if evt.SuppressUI {
			t.Fatalf("request_permissions lifecycle must stay user-visible: %+v", evt)
		}
	}
}

func (m *parallelReadFileBatchLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}},
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"load.go"}`}},
			llm.ToolCall{ID: "call-3", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"status.go"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationEmitsGroupedLifecycleForSameParallelTool(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	var events []toolpkg.StepEvent
	var mu sync.Mutex
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, evt)
	})

	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, in *readInput) (string, error) {
		return in.FilePath, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	_, err = wrapToolOrchestrationLLM(&parallelReadFileBatchLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readTool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	var startedSummaries []toolpkg.StepEvent
	var completedSummaries []toolpkg.StepEvent
	var readCompleted []toolpkg.StepEvent
	started := 0
	for _, evt := range events {
		switch {
		case evt.Kind == toolpkg.StepKindToolStarted && evt.ToolName == "read_file":
			started++
		case evt.Kind == toolpkg.StepKindToolCompleted && evt.ToolName == "read_file":
			readCompleted = append(readCompleted, evt)
		case evt.Kind == toolpkg.StepKindToolParallelStarted:
			startedSummaries = append(startedSummaries, evt)
		case evt.Kind == toolpkg.StepKindToolParallelCompleted:
			completedSummaries = append(completedSummaries, evt)
		}
	}
	if len(startedSummaries) != 1 || len(completedSummaries) != 1 {
		t.Fatalf("batch lifecycle started=%d completed=%d want 1 each; events=%+v", len(startedSummaries), len(completedSummaries), events)
	}
	if strings.TrimSpace(startedSummaries[0].StepID) == "" || completedSummaries[0].StepID != startedSummaries[0].StepID {
		t.Fatalf("batch StepID mismatch started=%q completed=%q", startedSummaries[0].StepID, completedSummaries[0].StepID)
	}
	if got := startedSummaries[0].ToolName; got != "read_file" {
		t.Fatalf("batch summary tool=%q want read_file", got)
	}
	if got := startedSummaries[0].Output["summary"]; got != "running read server.go, load.go, status.go" {
		t.Fatalf("batch summary=%v", got)
	}
	// A tool that answered within the platform clock's resolution executes in
	// a measured zero: Windows can return the same instant from both ends of a
	// local read. The contract this pins is that the batch carries the
	// aggregate at all, not that the aggregate is positive.
	if completedSummaries[0].Duration < 0 {
		t.Fatalf("completed batch missing aggregated executor duration: %+v", completedSummaries[0])
	}
	if started != 3 || len(readCompleted) != 3 {
		t.Fatalf("per-tool events should still be emitted for audit; started=%d completed=%d", started, len(readCompleted))
	}
	for _, evt := range readCompleted {
		if evt.SuppressUI {
			t.Fatalf("read_file completed events must be visible; got %+v", evt)
		}
	}
}

type singleWriteToolLLM struct{}

func (singleWriteToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-write", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "write_one", Arguments: `{}`}},
	)
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationPropagatesRequiresActionError(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_one", Destructive: true})
	tool, err := llm.NewTool("write_one", "write", func(context.Context, *struct{}) (string, error) {
		return "", &toolpkg.RequiresActionError{
			ActionID:   "act-1",
			ActionKind: "write_one",
			ToolName:   "write_one",
			ToolInput:  map[string]any{"file_path": "a.txt"},
		}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	res, err := wrapToolOrchestrationLLM(singleWriteToolLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if res != nil {
		t.Fatalf("expected nil result, got %#v", res)
	}
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if req.ActionID != "act-1" || req.ToolName != "write_one" {
		t.Fatalf("unexpected requires action payload: %+v", req)
	}
}

type emptyFinalAfterToolLLM struct {
	calls int
}

func (m *emptyFinalAfterToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-probe", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage(nil)
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationRejectsEmptyFinalAssistantAfterToolUse(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe", ReadOnly: true, ConcurrencySafe: true})
	// Any registered tool works here; the assertion is about the orchestrator
	// rejecting an empty final assistant message after a tool call.
	tool, err := llm.NewTool("probe", "probe", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &emptyFinalAfterToolLLM{}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("find skill"))},
		[]*llm.Tool{tool},
	)
	if err == nil {
		t.Fatalf("expected empty-final-response error, got nil result=%#v", res)
	}
	// The fake LLM settles with Usage{} — nothing billed — so plans/273's
	// blank-output resend does not take it: it reaches the engine's own
	// empty-answer check and ends the turn with the shared sentence.
	if err.Error() != blankOutputMessage {
		t.Fatalf("unexpected error: %v", err)
	}
}

type finalAfterReadFileToolLLM struct {
	calls int
	path  string
}

func (m *finalAfterReadFileToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{
				ID:   "call-read-file",
				Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{
					Name:      "read_file",
					Arguments: `{"file_path":` + quoteJSON(m.path) + `}`,
				},
			},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationEmitsSingleToolStepPairForSelfReportingTool(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "hello.go")
	if err := os.WriteFile(filePath, []byte("package hello\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	st := toolpkg.NewState(root)
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	readTool, err := toolpkg.NewFileReadTool(st)
	if err != nil {
		t.Fatalf("read tool: %v", err)
	}
	var (
		mu        sync.Mutex
		started   []toolpkg.StepEvent
		completed []toolpkg.StepEvent
	)
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch evt.Kind {
		case event.RunEventToolStarted:
			if evt.ToolName == "read_file" {
				started = append(started, evt)
			}
		case event.RunEventToolCompleted:
			if evt.ToolName == "read_file" {
				completed = append(completed, evt)
			}
		}
	})
	inner := &finalAfterReadFileToolLLM{path: filePath}
	_, err = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readTool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(started) != 1 {
		t.Fatalf("tool started events=%d want 1 (%+v)", len(started), started)
	}
	if len(completed) != 1 {
		t.Fatalf("tool completed events=%d want 1 (%+v)", len(completed), completed)
	}
	if completed[0].Output == nil || completed[0].Output["preview_text"] == nil {
		t.Fatalf("expected rich tool output, got %+v", completed[0])
	}
	if completed[0].Output["result_lines"] != 1 {
		t.Fatalf("expected result_lines=1, got %+v", completed[0].Output)
	}
}

func TestToolOrchestrationUsesCapturedToolCompletionPayload(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "capture_one", ReadOnly: true, ConcurrencySafe: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "capture_one" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("capture_one", "capture", func(ctx context.Context, _ *struct{}) (string, error) {
		toolpkg.CaptureToolOutput(ctx, map[string]any{
			"summary": "captured",
			"count":   2,
		})
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &finalAfterSingleToolLLM{name: "capture_one"}
	_, _ = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if len(completed) != 1 {
		t.Fatalf("completed events=%d want 1", len(completed))
	}
	if got := completed[0].Output["summary"]; got != "captured" {
		t.Fatalf("unexpected captured output: %+v", completed[0].Output)
	}
	if got := completed[0].Output["count"]; got != 2 {
		t.Fatalf("unexpected captured output: %+v", completed[0].Output)
	}
}

func TestToolOrchestrationCarriesLiveDiffDisplayIntoToolResult(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "edit_file", ReadOnly: false})
	tool, err := llm.NewTool("edit_file", "edit", func(ctx context.Context, _ *struct{}) (string, error) {
		toolpkg.CaptureToolOutput(ctx, map[string]any{
			"status": "ok",
			"turn_diff": map[string]any{
				"path":         "internal/demo.go",
				"added":        1,
				"deleted":      1,
				"unified_diff": "-old\n+new\n",
			},
		})
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &finalAfterSingleToolLLM{name: "edit_file"}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("edit"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var display *llm.ToolDisplayState
	for i := range res.Session {
		if res.Session[i].Role == llm.RoleTool {
			display = res.Session[i].ToolDisplay
			break
		}
	}
	if display == nil {
		t.Fatal("tool result missing persisted live display")
	}
	facts := displayFactsOf(display)
	if facts.Result == nil || facts.Result.File == nil || facts.Result.File.Diff == nil {
		t.Fatalf("display facts lost the turn diff: %s", display.FactsJSON)
	}
	diff := facts.Result.File.Diff
	if !strings.Contains(diff.Path, "internal/demo.go") || !strings.Contains(diff.UnifiedDiff, "-old") || !strings.Contains(diff.UnifiedDiff, "+new") {
		t.Fatalf("display facts diff = %+v", diff)
	}
	if strings.TrimSpace(display.ToolMetaJSON) == "" || strings.TrimSpace(display.FactsJSON) == "" {
		t.Fatalf("incomplete display metadata: %+v", display)
	}
}

func TestToolOrchestrationPreservesStructuredMapResultWithoutExplicitCapture(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "structured_one", ReadOnly: true, ConcurrencySafe: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "structured_one" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("structured_one", "structured", func(context.Context, *struct{}) (map[string]any, error) {
		return map[string]any{
			"action":  "read",
			"content": "note one\nnote two",
		}, nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &finalAfterSingleToolLLM{name: "structured_one"}
	_, _ = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if len(completed) != 1 {
		t.Fatalf("completed events=%d want 1", len(completed))
	}
	if got := completed[0].Output["action"]; got != "read" {
		t.Fatalf("unexpected structured output: %+v", completed[0].Output)
	}
	if got := completed[0].Output["content"]; got != "note one\nnote two" {
		t.Fatalf("unexpected structured output: %+v", completed[0].Output)
	}
}

func TestToolOrchestrationMergesGovernedFullPathIntoCapturedToolCompletionPayload(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "capture_large", ReadOnly: true, ConcurrencySafe: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "capture_large" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("capture_large", "capture", func(ctx context.Context, _ *struct{}) (string, error) {
		toolpkg.CaptureToolOutput(ctx, map[string]any{
			"summary": "captured",
		})
		return strings.Repeat("x\n", toolpkg.SpillThresholdBytes), nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &finalAfterSingleToolLLM{name: "capture_large"}
	_, _ = wrapToolOrchestrationLLM(inner, st).Execute(
		toolpkg.WithRunID(context.Background(), "run-1"),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if len(completed) != 1 {
		t.Fatalf("completed events=%d want 1", len(completed))
	}
	if got := completed[0].Output["summary"]; got != "captured" {
		t.Fatalf("unexpected captured output: %+v", completed[0].Output)
	}
	fullPath, _ := completed[0].Output["full_path"].(string)
	if strings.TrimSpace(fullPath) == "" {
		t.Fatalf("expected governed full_path, got %+v", completed[0].Output)
	}
	if omitted, ok := completed[0].Output["omitted_bytes"].(int); !ok || omitted <= 0 {
		t.Fatalf("expected omitted_bytes metadata, got %+v", completed[0].Output)
	}
	spills := st.ToolResultSpills("", "run-1")
	if len(spills) != 1 {
		t.Fatalf("tool result spills=%d want 1: %+v", len(spills), spills)
	}
	if spills[0].ToolName != "capture_large" || spills[0].CallID != "call-single" || spills[0].Path != fullPath {
		t.Fatalf("unexpected spill metadata: %+v fullPath=%q", spills[0], fullPath)
	}
	if spills[0].OriginalBytes <= 0 || spills[0].OmittedBytes <= 0 || spills[0].TotalLines <= 0 {
		t.Fatalf("expected spill size metadata: %+v", spills[0])
	}
}

type finalAfterSingleToolLLM struct {
	name  string
	calls int
}

func (m *finalAfterSingleToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-single", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: m.name, Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationEmitsStartedBeforeToolExecution(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_one", ReadOnly: true, ConcurrencySafe: true})
	startedSeen := make(chan struct{}, 1)
	enteredHandler := make(chan bool, 1)
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolStarted && evt.ToolName == "read_one" {
			select {
			case startedSeen <- struct{}{}:
			default:
			}
		}
	})
	tool, err := llm.NewTool("read_one", "read", func(context.Context, *struct{}) (string, error) {
		select {
		case <-startedSeen:
			enteredHandler <- true
		default:
			enteredHandler <- false
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &finalAfterSingleToolLLM{name: "read_one"}
	_, _ = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	select {
	case ok := <-enteredHandler:
		if !ok {
			t.Fatal("tool handler entered before StepStarted was emitted")
		}
	case <-time.After(time.Second):
		t.Fatal("tool handler did not run")
	}
}

func TestToolOrchestrationPropagatesRequiresActionIntoCompletedStep(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_one", Destructive: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "write_one" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("write_one", "write", func(context.Context, *struct{}) (string, error) {
		return "", &toolpkg.RequiresActionError{
			ActionID:   "act-1",
			ActionKind: "write_one",
			ToolName:   "write_one",
			ToolInput:  map[string]any{"file_path": "a.txt"},
		}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	_, _ = wrapToolOrchestrationLLM(singleWriteToolLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if len(completed) != 1 {
		t.Fatalf("completed events=%d want 1", len(completed))
	}
	if completed[0].ActionID != "act-1" || completed[0].ActionKind != "write_one" {
		t.Fatalf("unexpected action metadata: %+v", completed[0])
	}
	if completed[0].Output == nil || completed[0].Output["requires_action"] != true {
		t.Fatalf("expected requires_action output, got %+v", completed[0].Output)
	}
}

func TestToolOrchestrationEmitsCompletedAttemptBeforeApprovalWait(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_one", Destructive: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "write_one" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("write_one", "write", func(ctx context.Context, _ *struct{}) (string, error) {
		toolpkg.CaptureToolAttempt(ctx, toolpkg.ToolCompletionPayload{
			Output: map[string]any{
				"stderr":    "listen tcp 127.0.0.1:0: bind: operation not permitted",
				"exit_code": 1,
			},
		})
		toolpkg.CaptureToolRequiresAction(ctx, "act-1", "write_one", map[string]any{"requires_action": true})
		return "", &toolpkg.RequiresActionError{
			ActionID: "act-1", ActionKind: "write_one", ToolName: "write_one",
			ToolInput: map[string]any{"file_path": "a.txt"},
		}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	_, _ = wrapToolOrchestrationLLM(singleWriteToolLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if len(completed) != 2 {
		t.Fatalf("completed events=%d want attempt + approval wait: %+v", len(completed), completed)
	}
	if !completed[0].RetainAsHistory || completed[0].Output["exit_code"] != 1 || completed[0].ActionID != "" {
		t.Fatalf("unexpected retained attempt: %+v", completed[0])
	}
	if completed[1].RetainAsHistory || completed[1].ActionID != "act-1" || completed[1].Output["requires_action"] != true {
		t.Fatalf("unexpected approval-wait completion: %+v", completed[1])
	}
	if completed[0].StepID == "" || completed[0].StepID != completed[1].StepID {
		t.Fatalf("attempt and retry must share the logical StepID: %+v", completed)
	}
}

func TestCoordinatedExecutionPreservesApprovalGate(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell", Destructive: true})
	var completed []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.Kind == event.RunEventToolCompleted && evt.ToolName == "shell" {
			completed = append(completed, evt)
		}
	})
	tool, err := llm.NewTool("shell", "approval gated shell", func(context.Context, *struct{}) (string, error) {
		return "", &toolpkg.RequiresActionError{
			ActionID:   "act-shell",
			ActionKind: "shell",
			ToolName:   "shell",
			ToolInput:  map[string]any{},
		}
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}
	ctx := context.Background()
	_, err = wrapToolOrchestrationLLM(&recordingFinalAfterSingleToolLLM{name: "shell"}, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run a command"))},
		[]*llm.Tool{tool},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("shell should still require action, got %T %v", err, err)
	}
	if rae.ActionID != "act-shell" || rae.ToolName != "shell" {
		t.Fatalf("unexpected requires-action payload: %+v", rae)
	}
	if len(completed) != 1 {
		t.Fatalf("completed events=%d want 1", len(completed))
	}
	if completed[0].ActionID != "act-shell" || completed[0].ActionKind != "shell" {
		t.Fatalf("unexpected requires-action step event: %+v", completed[0])
	}
	if completed[0].Output == nil || completed[0].Output["requires_action"] != true {
		t.Fatalf("expected requires_action output, got %+v", completed[0].Output)
	}
}

type filePathRetryLLM struct {
	calls []llm.ToolCall
	seen  [][]llm.Message
}

func (m *filePathRetryLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	index := len(m.seen)
	m.seen = append(m.seen, append([]llm.Message(nil), messages...))
	message := llm.AssistantMessage([]llm.ContentPart{llm.Text("File updated successfully.")})
	if index < len(m.calls) {
		message = llm.AssistantMessage(nil, m.calls[index])
	}
	return &llm.Result{Message: &message}, nil
}

func TestToolOrchestrationRetriesFileMutationAfterMissingPath(t *testing.T) {
	for _, name := range []string{"edit_file", "write_file"} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			target := filepath.Join(project, "file.txt")
			if err := os.WriteFile(target, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			runner, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
			readTool, err := toolpkg.NewFileReadTool(st)
			if err != nil {
				t.Fatal(err)
			}
			var mutationTool *llm.Tool
			input := map[string]any{"content": "after"}
			if name == "edit_file" {
				mutationTool, err = toolpkg.NewFileEditTool(st)
				input = map[string]any{"old_string": "before", "new_string": "after"}
			} else {
				mutationTool, err = toolpkg.NewFileWriteTool(st, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, fileTool := range []*llm.Tool{readTool, mutationTool} {
				fileTool.Use(runner.newToolPermissionMiddleware())
			}
			readInput, _ := json.Marshal(map[string]any{"file_path": target})
			invalidInput, _ := json.Marshal(input)
			input["file_path"] = target
			correctedInput, _ := json.Marshal(input)
			inner := &filePathRetryLLM{calls: []llm.ToolCall{
				{ID: "read", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: string(readInput)}},
				{ID: "missing-path", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: string(invalidInput)}},
				{ID: "corrected-path", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: string(correctedInput)}},
			}}
			ctx := llm.WithAgentSessionID(context.Background(), "file-path-retry")
			result, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
				[]llm.Message{llm.UserMessage(llm.Text("Change before to after in " + target))},
				[]*llm.Tool{readTool, mutationTool})
			if err != nil {
				t.Fatalf("recoverable input error interrupted the conversation: %v", err)
			}
			if len(inner.seen) != 4 {
				t.Fatalf("model calls=%d, want read, invalid mutation, retry, final reply", len(inner.seen))
			}
			feedback := inner.seen[2][len(inner.seen[2])-1]
			if feedback.Role != llm.RoleTool || feedback.ToolCallID != "missing-path" {
				t.Fatalf("error must reach the model as the failed call's tool result: %+v", feedback)
			}
			for _, text := range []string{name, "file_path is required", "Retry this tool call", "absolute or workspace-relative path", "keeping the other arguments unchanged"} {
				if !strings.Contains(feedback.TextContent(), text) {
					t.Fatalf("model feedback lacks %q: %s", text, feedback.TextContent())
				}
			}
			retried := inner.seen[3][len(inner.seen[3])-1]
			if retried.ToolCallID != "corrected-path" || retried.TextContent() != "ok" {
				t.Fatalf("corrected call did not succeed: %+v", retried)
			}
			if result.Message == nil || result.Message.TextContent() != "File updated successfully." {
				t.Fatalf("conversation did not reach the final reply: %+v", result)
			}
			content, err := os.ReadFile(target)
			if err != nil || string(content) != "after" {
				t.Fatalf("corrected call did not update the file: content=%q err=%v", content, err)
			}
			pending, err := runner.Actions.List(ctx, "main", state.ActionFilter{Status: string(state.ActionPending)}, 10)
			if err != nil || len(pending) != 0 {
				t.Fatalf("input correction must not require user approval: pending=%+v err=%v", pending, err)
			}
		})
	}
}

type singleHallucinatedSkillLLM struct {
	calls int
}

func (m *singleHallucinatedSkillLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-skill-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "caveman-commit", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationKeepsRealToolRoutingWhenConcreteSkillToolsExist(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "caveman-commit", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "shell", ReadOnly: false})

	skillTool, err := llm.NewTool("caveman-commit", "commit skill", func(context.Context, *struct{}) (string, error) {
		return "skill-dispatched", nil
	})
	if err != nil {
		t.Fatalf("concrete skill: %v", err)
	}
	shellTool, err := llm.NewTool("shell", "shell", func(context.Context, *struct{}) (string, error) {
		return "diff", nil
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	inner := &finalAfterSingleToolLLM{name: "shell"}
	_, err = wrapToolOrchestrationLLM(inner, st).Execute(
		toolpkg.WithRunID(context.Background(), "run-real-tool"),
		[]llm.Message{llm.UserMessage(llm.Text("diff"))},
		[]*llm.Tool{skillTool, shellTool},
	)
	if err != nil {
		t.Fatalf("Execute err=%v", err)
	}
}

func TestToolOrchestrationUnknownToolWithoutSkillStillErrors(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "real_tool", ReadOnly: true, ConcurrencySafe: true})

	realTool, err := llm.NewTool("real_tool", "real", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &singleHallucinatedSkillLLM{}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("commit"))},
		[]*llm.Tool{realTool},
	)
	if err != nil {
		t.Fatalf("Execute err=%v", err)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected final assistant message, got %#v", res)
	}
	if inner.calls < 2 {
		t.Fatalf("expected orchestration to continue past unknown-tool error, got calls=%d", inner.calls)
	}
}

type approvalGatedSingleToolLLM struct {
	mu       sync.Mutex
	calls    int
	sessions [][]llm.Message
}

func (m *approvalGatedSingleToolLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.sessions = append(m.sessions, append([]llm.Message(nil), messages...))
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after approval")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

type recordingFinalAfterSingleToolLLM struct {
	name     string
	calls    int
	sessions [][]llm.Message
}

func (m *recordingFinalAfterSingleToolLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	cp := make([]llm.Message, len(messages))
	copy(cp, messages)
	m.sessions = append(m.sessions, cp)
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: m.name, Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestToolOrchestrationSnapshotsSessionOnRequiresAction(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})

	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First call: RAE fires and session snapshot must be attached.
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if len(rae.SessionSnapshot) == 0 {
		t.Fatalf("expected SessionSnapshot to be populated on RAE")
	}
	foundAssistant := false
	for _, msg := range rae.SessionSnapshot {
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) > 0 {
			foundAssistant = true
			break
		}
	}
	if !foundAssistant {
		t.Fatalf("snapshot must include assistant tool_use, got %#v", rae.SessionSnapshot)
	}

	// Resume: inject approved action + resume state. Tool now runs for real,
	// loop continues, LLM emits final assistant text.
	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})

	res, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected non-nil result on resume")
	}
	if text := res.Message.TextContent(); text != "answer after approval" {
		t.Fatalf("unexpected final text: %q", text)
	}
	if inner.calls != 2 {
		t.Fatalf("expected exactly 1 LLM call after resume (skipping first one), total=%d", inner.calls)
	}
	resumedSession := inner.sessions[1]
	if len(resumedSession) == 0 {
		t.Fatalf("resumed LLM call session was empty")
	}
	tail := resumedSession[len(resumedSession)-1]
	if tail.Role != llm.RoleTool {
		t.Fatalf("resumed session tail must be tool result, got role=%s", tail.Role)
	}
}

func TestToolOrchestrationClearContextResumeUsesCurrentEnvironment(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})

	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	oldEnvironment := promptCacheEnvironmentMessage("<project_root>/old/project</project_root>", false)
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{
			llm.SystemMessage("system"),
			llm.UserMessage(llm.Text("implement the plan")),
			oldEnvironment,
		},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	resumeState := &toolpkg.ToolApprovalResumeState{
		Session: turn.MinimalClearedResumeSnapshot(rae.SessionSnapshot, "gated"),
	}
	currentEnvironment := promptCacheEnvironmentMessage("<project_root>/current/project</project_root>\n<current_working_directory>/current/project</current_working_directory>", false)
	currentSession := []llm.Message{
		llm.SystemMessage("system"),
		oldEnvironment,
		currentEnvironment,
	}
	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, resumeState)
	if _, err := wrapped.Execute(ctx, currentSession, []*llm.Tool{gated}); err != nil {
		t.Fatalf("resume Execute: %v", err)
	}

	if len(inner.sessions) != 2 {
		t.Fatalf("LLM calls=%d want 2", len(inner.sessions))
	}
	resumed := inner.sessions[1]
	environmentCount := 0
	environmentIdx := -1
	pendingIdx := -1
	resultIdx := -1
	for i, message := range resumed {
		text := message.TextContent()
		if strings.Contains(text, "/old/project") {
			t.Fatalf("resumed session retained stale environment: %#v", resumed)
		}
		if isPromptCacheEnvironmentMessage(message) {
			environmentCount++
			environmentIdx = i
			if text != currentEnvironment.TextContent() {
				t.Fatalf("environment=%q want %q", text, currentEnvironment.TextContent())
			}
		}
		if message.Role == llm.RoleAssistant && len(message.ToolCalls) > 0 {
			pendingIdx = i
		}
		if message.Role == llm.RoleTool && message.ToolCallID == "call-1" {
			resultIdx = i
		}
	}
	if environmentCount != 1 {
		t.Fatalf("environment message count=%d want 1: %#v", environmentCount, resumed)
	}
	if environmentIdx < 0 || pendingIdx < 0 || resultIdx < 0 || !(environmentIdx < pendingIdx && pendingIdx < resultIdx) {
		t.Fatalf("unexpected resume ordering: environment=%d pending=%d result=%d", environmentIdx, pendingIdx, resultIdx)
	}
}

// An ordinary approval resume replays the conversation it interrupted. Every
// message in that snapshot has already been sent at its exact index, and a
// provider serving an implicit prefix cache keeps serving only while those
// indexes hold — so the resume must not lift the environment message out of
// history and re-append it at the tail. Doing that forks the prefix at the
// index the message used to occupy, re-bills the whole conversation after it,
// and forks it straight back on the next ordinary turn, which rebuilds from
// the stored transcript where the message still sits at its original place.
func TestToolOrchestrationResumeReplaysHistoryVerbatim(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})

	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	environment := promptCacheEnvironmentMessage("<project_root>/project</project_root>", false)
	session := []llm.Message{
		llm.SystemMessage("system"),
		llm.UserMessage(llm.Text("implement the plan")),
		environment,
		llm.AssistantMessage([]llm.ContentPart{llm.Text("working on it")}),
	}
	_, err = wrapped.Execute(context.Background(), session, []*llm.Tool{gated})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	resumeState := &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot}
	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, resumeState)
	// The environment has not changed, so the rebuilt current session carries
	// the same message at the same place the snapshot has it.
	if _, err := wrapped.Execute(ctx, session, []*llm.Tool{gated}); err != nil {
		t.Fatalf("resume Execute: %v", err)
	}

	if len(inner.sessions) != 2 {
		t.Fatalf("LLM calls=%d want 2", len(inner.sessions))
	}
	resumed := inner.sessions[1]
	for i := range session {
		if i >= len(resumed) {
			t.Fatalf("resumed session truncated at %d: %#v", i, resumed)
		}
		if resumed[i].Role != session[i].Role || resumed[i].TextContent() != session[i].TextContent() {
			t.Fatalf("message %d changed on resume: %#v want %#v", i, resumed[i], session[i])
		}
	}
	environmentCount := 0
	for _, message := range resumed {
		if isPromptCacheEnvironmentMessage(message) {
			environmentCount++
		}
	}
	if environmentCount != 1 {
		t.Fatalf("environment message count=%d want 1: %#v", environmentCount, resumed)
	}
}

// TestToolOrchestrationResumeCapturesReplayResult verifies that when a resume
// replay executes an approved tool, the result is captured in the
// ReplayResultCapture so the caller can persist it to the session state.
// Without this, the replayed tool result lives only in the orchestration LLM's
// internal session and is discarded — leaving a dangling tool_calls row that
// RepairDanglingToolResults strips, causing the LLM to lose knowledge that the
// tool was called and approved (e.g. exit_plan_mode).
func TestToolOrchestrationResumeCapturesReplayResult(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First call: RAE fires.
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	// Resume with approved action + resume state + replay capture.
	capture := toolpkg.NewReplayResultCapture()
	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	ctx = toolpkg.WithReplayResultCapture(ctx, capture)

	_, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	entries := capture.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 captured replay result, got %d", len(entries))
	}
	if entries[0].ToolName != "gated" {
		t.Fatalf("expected tool name 'gated', got %q", entries[0].ToolName)
	}
	if entries[0].Content != "tool-output" {
		t.Fatalf("expected content 'tool-output', got %q", entries[0].Content)
	}
	if entries[0].ToolCallID == "" {
		t.Fatalf("expected non-empty ToolCallID")
	}
	// Valid() is the contract: both ends recorded and the interval is not
	// negative. A duration of zero is a real measurement on a clock whose
	// resolution is coarser than the tool, which Windows permits.
	if !entries[0].Timing.Valid() {
		t.Fatalf("captured replay result missing executor timing: %#v", entries[0].Timing)
	}
	if entries[0].ToolDisplay == nil {
		t.Fatal("captured replay result missing live tool display metadata")
	}
}

// approvalGatedThenCancelLLM emits a single approval-gated tool call on its
// first invocation, then returns context.Canceled on the resume invocation
// (simulating the user pressing Esc immediately after the approved tool
// replays).
type approvalGatedThenCancelLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *approvalGatedThenCancelLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, context.Canceled
}

// TestToolOrchestrationResumeCapturesReplayResultEvenWhenCancelled verifies
// that a replayed (approved) tool result is captured even when the resume run
// is cancelled (the inner LLM returns context.Canceled, simulating the user
// pressing Esc). replayPendingToolCalls runs before the first LLM iteration,
// so the capture is populated before the cancel surfaces. This is the
// precondition for runResumeApprovedTurn's cancel branch to persist the
// result; without it the LLM loses knowledge that the tool was called/approved
// (e.g. exit_plan_mode) and re-invokes it on the next turn.
func TestToolOrchestrationResumeCapturesReplayResultEvenWhenCancelled(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedThenCancelLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First call: RAE fires and the session snapshot is captured.
	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	// Resume: approved action + resume state + replay capture. The inner LLM
	// returns context.Canceled on its first resume iteration, but only after
	// replayPendingToolCalls replayed the approved tool and captured its result.
	capture := toolpkg.NewReplayResultCapture()
	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	ctx = toolpkg.WithReplayResultCapture(ctx, capture)

	_, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if !errors.Is(rerr, context.Canceled) {
		t.Fatalf("expected context.Canceled from cancelled resume, got %v", rerr)
	}

	entries := capture.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 captured replay result even after cancel, got %d", len(entries))
	}
	if entries[0].ToolName != "gated" {
		t.Fatalf("expected tool name 'gated', got %q", entries[0].ToolName)
	}
	if entries[0].Content != "tool-output" {
		t.Fatalf("expected content 'tool-output', got %q", entries[0].Content)
	}
}

type skillThenGatedApprovalLLM struct {
	mu       sync.Mutex
	calls    int
	sessions [][]llm.Message
}

func (m *skillThenGatedApprovalLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.sessions = append(m.sessions, append([]llm.Message(nil), messages...))
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-review", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "review", Arguments: `{}`}},
			llm.ToolCall{ID: "call-gated", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after approval")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

func TestToolOrchestrationResumeDoesNotReplayCompletedSkillBeforeApproval(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "review", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})

	var skillRuns int
	skillTool, err := llm.NewTool("review", "review skill", func(context.Context, *struct{}) (string, error) {
		skillRuns++
		return "review skill instructions", nil
	})
	if err != nil {
		t.Fatalf("review skill: %v", err)
	}
	var gatedRuns int
	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		gatedRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "gated-output", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}

	inner := &skillThenGatedApprovalLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("review"))},
		[]*llm.Tool{skillTool, gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if skillRuns != 1 || gatedRuns != 1 {
		t.Fatalf("first run counts skill=%d gated=%d, want 1/1", skillRuns, gatedRuns)
	}

	ctx := toolpkg.WithApprovedActionID(context.Background(), rae.ActionID)
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	res, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{skillTool, gated})
	if rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer after approval" {
		t.Fatalf("unexpected resume result: %#v", res)
	}
	if skillRuns != 1 {
		t.Fatalf("completed skill was replayed on approval resume; runs=%d want 1", skillRuns)
	}
	if gatedRuns != 2 {
		t.Fatalf("gated tool runs=%d want 2", gatedRuns)
	}
	if len(inner.sessions) < 2 {
		t.Fatalf("expected resumed LLM session to be captured")
	}
	var resultIDs []string
	for _, msg := range inner.sessions[1] {
		if msg.Role == llm.RoleTool {
			resultIDs = append(resultIDs, msg.ToolCallID)
		}
	}
	if strings.Join(resultIDs, ",") != "call-review,call-gated" {
		t.Fatalf("resume context tool results=%v want call-review,call-gated", resultIDs)
	}
}

type skillThenThreeApprovalToolsLLM struct {
	stage    int
	sessions [][]llm.Message
}

func (m *skillThenThreeApprovalToolsLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	cp := make([]llm.Message, len(messages))
	copy(cp, messages)
	m.sessions = append(m.sessions, cp)
	switch m.stage {
	case 0:
		m.stage++
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("run review helpers")})
		msg.ToolCalls = []llm.ToolCall{
			{ID: "call-review", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "review", Arguments: `{}`}},
			{ID: "call-status", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_status", Arguments: `{}`}},
			{ID: "call-diff", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_diff", Arguments: `{}`}},
			{ID: "call-branch", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_branch", Arguments: `{}`}},
		}
		return &llm.Result{Message: &msg}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after approval")})
		return &llm.Result{Message: &msg}, nil
	}
}

func TestToolOrchestrationApprovalBatchStopsAtFirstRequiresAction(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "review", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_status", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_diff", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_branch", ReadOnly: true, ConcurrencySafe: true})

	nextID := 0
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		nextID++
		return fmt.Sprintf("act-%d", nextID), true, nil
	})

	var skillRuns, statusRuns, diffRuns, branchRuns int
	skillTool, _ := llm.NewTool("review", "review skill", func(context.Context, *struct{}) (string, error) {
		skillRuns++
		return "review skill instructions", nil
	})
	statusTool, _ := llm.NewTool("approval_status", "approval status", func(ctx context.Context, _ *struct{}) (string, error) {
		statusRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "approval_status", ToolName: "approval_status", ToolInput: map[string]any{}}
		}
		return "status-output", nil
	})
	diffTool, _ := llm.NewTool("approval_diff", "approval diff", func(ctx context.Context, _ *struct{}) (string, error) {
		diffRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-2", ActionKind: "approval_diff", ToolName: "approval_diff", ToolInput: map[string]any{}}
		}
		return "diff-output", nil
	})
	branchTool, _ := llm.NewTool("approval_branch", "approval branch", func(ctx context.Context, _ *struct{}) (string, error) {
		branchRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-3", ActionKind: "approval_branch", ToolName: "approval_branch", ToolInput: map[string]any{}}
		}
		return "branch-output", nil
	})

	inner := &skillThenThreeApprovalToolsLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err := wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("review"))}, []*llm.Tool{skillTool, statusTool, diffTool, branchTool})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if rae.ActionID != "act-1" || rae.ActionKind != "approval_status" {
		t.Fatalf("unexpected first approval gate: %+v", rae)
	}
	if skillRuns != 1 || statusRuns != 1 || diffRuns != 0 || branchRuns != 0 {
		t.Fatalf("unexpected pre-approval runs skill=%d status=%d diff=%d branch=%d", skillRuns, statusRuns, diffRuns, branchRuns)
	}
}

func TestToolOrchestrationResumeRequiresFreshApprovalForLaterPendingToolCalls(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "review", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_status", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_diff", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_branch", ReadOnly: true, ConcurrencySafe: true})

	nextID := 0
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		nextID++
		return fmt.Sprintf("act-%d", nextID), true, nil
	})

	var skillRuns, statusRuns, diffRuns, branchRuns int
	skillTool, _ := llm.NewTool("review", "review skill", func(context.Context, *struct{}) (string, error) {
		skillRuns++
		return "review skill instructions", nil
	})
	statusTool, _ := llm.NewTool("approval_status", "approval status", func(ctx context.Context, _ *struct{}) (string, error) {
		statusRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "act-1" {
			return "status-output", nil
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "approval_status", ToolName: "approval_status", ToolInput: map[string]any{}}
	})
	diffTool, _ := llm.NewTool("approval_diff", "approval diff", func(ctx context.Context, _ *struct{}) (string, error) {
		diffRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "act-2" {
			return "diff-output", nil
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-2", ActionKind: "approval_diff", ToolName: "approval_diff", ToolInput: map[string]any{}}
	})
	branchTool, _ := llm.NewTool("approval_branch", "approval branch", func(ctx context.Context, _ *struct{}) (string, error) {
		branchRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "act-3" {
			return "branch-output", nil
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-3", ActionKind: "approval_branch", ToolName: "approval_branch", ToolInput: map[string]any{}}
	})

	inner := &skillThenThreeApprovalToolsLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err := wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("review"))}, []*llm.Tool{skillTool, statusTool, diffTool, branchTool})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected first RequiresActionError, got %T %v", err, err)
	}
	if rae.ActionID != "act-1" {
		t.Fatalf("first approval action_id=%q want act-1", rae.ActionID)
	}
	if skillRuns != 1 || statusRuns != 1 || diffRuns != 0 || branchRuns != 0 {
		t.Fatalf("unexpected first-run counts skill=%d status=%d diff=%d branch=%d", skillRuns, statusRuns, diffRuns, branchRuns)
	}

	resumeCtx := toolpkg.WithApprovedActionID(context.Background(), "act-1")
	resumeCtx = toolpkg.WithToolApprovalResume(resumeCtx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	_, err = wrapped.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{skillTool, statusTool, diffTool, branchTool})
	var rae2 *toolpkg.RequiresActionError
	if !errors.As(err, &rae2) || rae2 == nil {
		t.Fatalf("expected second RequiresActionError on resume, got %T %v", err, err)
	}
	if rae2.ActionID != "act-2" || rae2.ActionKind != "approval_diff" {
		t.Fatalf("unexpected second approval gate: %+v", rae2)
	}
	if skillRuns != 1 {
		t.Fatalf("review skill replayed on resume; skillRuns=%d want 1", skillRuns)
	}
	if statusRuns != 2 || diffRuns != 1 || branchRuns != 0 {
		t.Fatalf("unexpected resume counts skill=%d status=%d diff=%d branch=%d", skillRuns, statusRuns, diffRuns, branchRuns)
	}
}

type twoSerialApprovalToolsLLM struct {
	calls int
}

func (m *twoSerialApprovalToolsLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-shell", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_shell", Arguments: `{}`}},
			llm.ToolCall{ID: "call-root", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_root", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg}, nil
}

func TestToolOrchestrationStopsBatchAfterFirstRequiresAction(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_shell", Destructive: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_root", Destructive: true})

	var shellRuns, rootRuns int
	shellTool, _ := llm.NewTool("approval_shell", "approval shell", func(_ context.Context, _ *struct{}) (string, error) {
		shellRuns++
		return "", &toolpkg.RequiresActionError{ActionID: "act-shell", ActionKind: "approval_shell", ToolName: "approval_shell", ToolInput: map[string]any{}}
	})
	rootTool, _ := llm.NewTool("approval_root", "approval root", func(_ context.Context, _ *struct{}) (string, error) {
		rootRuns++
		return "", &toolpkg.RequiresActionError{ActionID: "act-root", ActionKind: "approval_root", ToolName: "approval_root", ToolInput: map[string]any{}}
	})

	_, err := wrapToolOrchestrationLLM(&twoSerialApprovalToolsLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("run both"))},
		[]*llm.Tool{shellTool, rootTool},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected first RequiresActionError, got %T %v", err, err)
	}
	if rae.ActionID != "act-shell" {
		t.Fatalf("action_id=%q want act-shell", rae.ActionID)
	}
	if shellRuns != 1 || rootRuns != 0 {
		t.Fatalf("unexpected runs shell=%d root=%d; second approval tool must not run before first action resolves", shellRuns, rootRuns)
	}
}

func TestToolOrchestrationResumeApprovalDoesNotAuthorizeSecondMissingToolCall(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_shell", Destructive: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_root", Destructive: true})

	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("run both")),
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-shell", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_shell", Arguments: `{}`}},
			llm.ToolCall{ID: "call-root", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_root", Arguments: `{}`}},
		),
	}
	var shellRuns, rootRuns int
	shellTool, _ := llm.NewTool("approval_shell", "approval shell", func(ctx context.Context, _ *struct{}) (string, error) {
		shellRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "act-shell" {
			return "shell-output", nil
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-shell", ActionKind: "approval_shell", ToolName: "approval_shell", ToolInput: map[string]any{}}
	})
	rootTool, _ := llm.NewTool("approval_root", "approval root", func(ctx context.Context, _ *struct{}) (string, error) {
		rootRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) != "" {
			t.Fatalf("second missing tool call inherited approved action id %q", toolpkg.ApprovedActionIDFromContext(ctx))
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-root", ActionKind: "approval_root", ToolName: "approval_root", ToolInput: map[string]any{}}
	})

	ctx := toolpkg.WithApprovedActionID(context.Background(), "act-shell")
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot})
	_, err := wrapToolOrchestrationLLM(&twoSerialApprovalToolsLLM{}, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("ignored"))},
		[]*llm.Tool{shellTool, rootTool},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected second RequiresActionError, got %T %v", err, err)
	}
	if rae.ActionID != "act-root" {
		t.Fatalf("action_id=%q want act-root", rae.ActionID)
	}
	if shellRuns != 1 || rootRuns != 1 {
		t.Fatalf("unexpected resume runs shell=%d root=%d", shellRuns, rootRuns)
	}
}

// enterThenExitPlanLLM models the plan-mode lifecycle across iterations: it emits
// an approval-gated tool A (enter_plan), and once that is approved and the turn
// resumes, emits a different approval-gated tool B (exit_plan) in a *later* loop
// iteration, then finishes with text.
type enterThenExitPlanLLM struct {
	stage int
}

func (m *enterThenExitPlanLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	switch m.stage {
	case 0:
		m.stage++
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("entering plan mode")})
		msg.ToolCalls = []llm.ToolCall{
			{ID: "call-enter", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "enter_plan", Arguments: `{}`}},
		}
		return &llm.Result{Message: &msg}, nil
	case 1:
		m.stage++
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("submitting plan for approval")})
		msg.ToolCalls = []llm.ToolCall{
			{ID: "call-exit", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan", Arguments: `{}`}},
		}
		return &llm.Result{Message: &msg}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg}, nil
	}
}

// TestToolOrchestrationResumeDoesNotLeakApprovalToLaterTurnToolCalls guards the
// fix for an approval-bypass bug: when a turn resumes after an approved tool
// call, the approved action ID must authorize *only* the replayed call. A
// distinct approval-gated tool the model emits in a subsequent loop iteration
// (the exit_plan_mode-after-enter_plan_mode case reported in the TUI) must
// trigger its own approval instead of silently inheriting the prior approval.
func TestToolOrchestrationResumeDoesNotLeakApprovalToLaterTurnToolCalls(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "enter_plan"})
	st.RegisterToolMeta(event.ToolMeta{Name: "exit_plan"})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act", true, nil
	})

	var enterRuns, exitRuns int
	enterTool, _ := llm.NewTool("enter_plan", "enter plan mode", func(ctx context.Context, _ *struct{}) (string, error) {
		enterRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-enter", ActionKind: "enter_plan", ToolName: "enter_plan", ToolInput: map[string]any{}}
		}
		return "entered plan mode", nil
	})
	exitTool, _ := llm.NewTool("exit_plan", "exit plan mode", func(ctx context.Context, _ *struct{}) (string, error) {
		exitRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-exit", ActionKind: "exit_plan", ToolName: "exit_plan", ToolInput: map[string]any{}}
		}
		return "exited plan mode", nil
	})

	inner := &enterThenExitPlanLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// First turn: enter_plan gates for approval.
	_, err := wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("plan this"))}, []*llm.Tool{enterTool, exitTool})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil || rae.ActionKind != "enter_plan" {
		t.Fatalf("expected enter_plan RequiresActionError, got %T %v", err, err)
	}
	if enterRuns != 1 || exitRuns != 0 {
		t.Fatalf("unexpected first-turn runs enter=%d exit=%d", enterRuns, exitRuns)
	}

	// Resume with enter_plan approved. The model then emits exit_plan in a later
	// iteration; it must gate for its own approval rather than inherit act-enter.
	resumeCtx := toolpkg.WithApprovedActionID(context.Background(), "act-enter")
	resumeCtx = toolpkg.WithToolApprovalResume(resumeCtx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	_, err = wrapped.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{enterTool, exitTool})
	var rae2 *toolpkg.RequiresActionError
	if !errors.As(err, &rae2) || rae2 == nil {
		t.Fatalf("expected exit_plan to require fresh approval on resume, got %T %v", err, err)
	}
	if rae2.ActionKind != "exit_plan" {
		t.Fatalf("resume approval gate kind=%q want exit_plan", rae2.ActionKind)
	}
	if enterRuns != 2 {
		t.Fatalf("enter_plan should replay once on resume; enterRuns=%d want 2", enterRuns)
	}
	if exitRuns != 1 {
		t.Fatalf("exit_plan should run once and gate; exitRuns=%d want 1", exitRuns)
	}
}

func TestToolOrchestrationTruncatesLargeToolResultBeforeContextReplay(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell"})

	const large = 164800
	largeDiff := "diff --git a/a.go b/a.go\n" + strings.Repeat("+x\n", large/2)

	shellTool, err := llm.NewTool("shell", "shell", func(context.Context, *struct{}) (string, error) {
		return largeDiff, nil
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	inner := &recordingFinalAfterSingleToolLLM{name: "shell"}
	_, err = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("diff"))},
		[]*llm.Tool{shellTool},
	)
	if err != nil {
		t.Fatalf("Execute err=%v", err)
	}
	if len(inner.sessions) < 2 {
		t.Fatalf("expected replay session, got %d", len(inner.sessions))
	}
	var toolText string
	for _, msg := range inner.sessions[1] {
		if msg.Role == llm.RoleTool && msg.ToolCallID == "call-1" {
			toolText = msg.TextContent()
			break
		}
	}
	if toolText == "" {
		t.Fatal("expected tool result message in replay session")
	}
	if len(toolText) > toolpkg.SpillThresholdBytes+512 {
		t.Fatalf("tool result still too large for context: %d bytes", len(toolText))
	}
	if !strings.Contains(toolText, "[tool output truncated for context:") {
		t.Fatalf("expected truncation marker, got %q", toolText)
	}
	if !strings.Contains(toolText, "full output available via read_file:") {
		t.Fatalf("expected persisted output path hint, got %q", toolText)
	}
	if !strings.Contains(toolText, "diff --git a/a.go b/a.go") {
		t.Fatalf("expected diff header preserved, got %q", toolText)
	}
}

func TestToolOrchestrationLeavesReadFileResultAlone(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})

	// ~80.4 KB, all ASCII: ~20.1k tokens by the rune/4 heuristic, inside the
	// 25k read_file budget, so the result must pass through whole — the tool
	// here hands the text back directly, bypassing the real read_file's own
	// budget error.
	largeFile := "1|package main\n" + strings.Repeat("2|xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", 1200)
	readTool, err := llm.NewTool("read_file", "read file", func(context.Context, *struct{}) (string, error) {
		return largeFile, nil
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}

	inner := &recordingFinalAfterSingleToolLLM{name: "read_file"}
	_, err = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("read the file"))},
		[]*llm.Tool{readTool},
	)
	if err != nil {
		t.Fatalf("Execute err=%v", err)
	}
	if len(inner.sessions) < 2 {
		t.Fatalf("expected replay session, got %d", len(inner.sessions))
	}
	var toolText string
	for _, msg := range inner.sessions[1] {
		if msg.Role == llm.RoleTool && msg.ToolCallID == "call-1" {
			toolText = msg.TextContent()
			break
		}
	}
	if toolText == "" {
		t.Fatal("expected tool result message in replay session")
	}
	if toolText != largeFile {
		t.Fatalf("read_file result must reach the replay session verbatim: got %d bytes, want %d bytes", len(toolText), len(largeFile))
	}
	if strings.Contains(toolText, "[tool output truncated for context:") {
		t.Fatalf("read_file result must not be truncated for context: %q", toolText)
	}
	if strings.Contains(toolText, "full output available via read_file:") {
		t.Fatalf("read_file result must not be re-spilled: %q", toolText)
	}
}

func TestForkExecutionChainAlsoTruncatesLargeToolResultBeforeContextReplay(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell"})

	const large = 164800
	largeDiff := "diff --git a/a.go b/a.go\n" + strings.Repeat("+x\n", large/2)

	shellTool, err := llm.NewTool("shell", "shell", func(context.Context, *struct{}) (string, error) {
		return largeDiff, nil
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	inner := &recordingFinalAfterSingleToolLLM{name: "shell"}
	runner := &Runner{Deps: &Deps{}, tools: st}
	_, err = runner.wrapExecutionLLM(inner, false).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("diff"))},
		[]*llm.Tool{shellTool},
	)
	if err != nil {
		t.Fatalf("Execute err=%v", err)
	}
	if len(inner.sessions) < 2 {
		t.Fatalf("expected replay session, got %d", len(inner.sessions))
	}
	var toolText string
	for _, msg := range inner.sessions[1] {
		if msg.Role == llm.RoleTool && msg.ToolCallID == "call-1" {
			toolText = msg.TextContent()
			break
		}
	}
	if toolText == "" {
		t.Fatal("expected tool result message in replay session")
	}
	if len(toolText) > toolpkg.SpillThresholdBytes+512 {
		t.Fatalf("tool result still too large for context: %d bytes", len(toolText))
	}
	if !strings.Contains(toolText, "[tool output truncated for context:") {
		t.Fatalf("expected truncation marker, got %q", toolText)
	}
	if !strings.Contains(toolText, "full output available via read_file:") {
		t.Fatalf("expected persisted output path hint, got %q", toolText)
	}
}

// finalAssistantOnlyLLM returns a single no-tool-call assistant response.
type finalAssistantOnlyLLM struct{}

func (m *finalAssistantOnlyLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("the answer is 42")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// TestExecuteFinalAssistantIncludedInSession verifies Fix A: when the inner
// LLM returns a final (no-tool-call) assistant message, Result.Session must
// end with that message so appendAssistantOutcome persists it. Without the
// fix, the final assistant answer is streamed to the UI but never written to
// the transcript DB - the next round and /resume replay lose it.
func TestExecuteFinalAssistantIncludedInSession(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	ctx := llm.WithAgentSessionID(context.Background(), "sid-fixa")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())

	wrapped := wrapToolOrchestrationLLM(&finalAssistantOnlyLLM{}, st)
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("what is the answer"))}, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || len(res.Session) == 0 {
		t.Fatal("expected non-empty Result.Session")
	}
	last := res.Session[len(res.Session)-1]
	if last.Role != llm.RoleAssistant {
		t.Fatalf("last session message role=%q want assistant", last.Role)
	}
	if got := strings.TrimSpace(last.TextContent()); got != "the answer is 42" {
		t.Fatalf("last session message text=%q want %q", got, "the answer is 42")
	}
}

// toolCallThenFinalLLM issues one tool call, then a final text answer.
type toolCallThenFinalLLM struct {
	calls int
}

func (m *toolCallThenFinalLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"a.txt"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("file contents are: hello")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// TestExecuteToolCallThenFinalAssistantSessionComplete verifies Fix A: after a
// tool call round + final answer, Result.Session must be
// [assistant(tool_calls), tool_result, final-assistant]. Without the fix the
// final assistant is missing.
func TestExecuteToolCallThenFinalAssistantSessionComplete(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true})
	tool, err := llm.NewTool("read_file", "read", func(context.Context, *struct{}) (string, error) {
		return "hello", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	ctx := llm.WithAgentSessionID(context.Background(), "sid-fixa-tool")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())

	wrapped := wrapToolOrchestrationLLM(&toolCallThenFinalLLM{}, st)
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("read a.txt"))}, []*llm.Tool{tool})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || len(res.Session) < 4 {
		t.Fatalf("expected at least 4 session messages (user,asst,tool,asst), got %d", len(res.Session))
	}
	// Strip system messages for role check.
	var roles []string
	for _, m := range res.Session {
		if m.Role == llm.RoleSystem {
			continue
		}
		roles = append(roles, m.Role)
	}
	// Expected: user, assistant, tool, assistant
	wantRoles := []string{llm.RoleUser, llm.RoleAssistant, llm.RoleTool, llm.RoleAssistant}
	if len(roles) != len(wantRoles) {
		t.Fatalf("session roles=%v want %v", roles, wantRoles)
	}
	for i, r := range roles {
		if r != wantRoles[i] {
			t.Fatalf("session role[%d]=%q want %q (full=%v)", i, r, wantRoles[i], roles)
		}
	}
	last := res.Session[len(res.Session)-1]
	if got := strings.TrimSpace(last.TextContent()); got != "file contents are: hello" {
		t.Fatalf("final session message text=%q want %q", got, "file contents are: hello")
	}
}

// cancelAfterToolLLM does one tool call, then returns context.Canceled on the
// second LLM call (simulating Esc during the model's follow-up response).
type cancelAfterToolLLM struct {
	calls int
}

func (m *cancelAfterToolLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"a.txt"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, context.Canceled
}

// TestPartialSessionCaptureOnCancel verifies Fix B1: when the inner LLM is
// cancelled after a completed tool call round, the PartialSessionCapture must
// contain the completed assistant tool_calls + tool result so the dispatcher
// can persist them.
func TestPartialSessionCaptureOnCancel(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true})
	tool, err := llm.NewTool("read_file", "read", func(context.Context, *struct{}) (string, error) {
		return "hello", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	capture := NewPartialSessionCapture()
	ctx := llm.WithAgentSessionID(context.Background(), "sid-fixb")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())
	ctx = WithPartialSessionCapture(ctx, capture)

	wrapped := wrapToolOrchestrationLLM(&cancelAfterToolLLM{}, st)
	_, err = wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("read a.txt"))}, []*llm.Tool{tool})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	snap := capture.Snapshot()
	if len(snap) == 0 {
		t.Fatal("expected non-empty partial session capture after cancel")
	}
	// Snapshot should contain the user message, the assistant tool_calls, and
	// the tool result (completed before cancellation).
	var hasAssistantToolCalls, hasToolResult bool
	for _, m := range snap {
		if m.Role == llm.RoleAssistant && len(m.ToolCalls) > 0 {
			hasAssistantToolCalls = true
		}
		if m.Role == llm.RoleTool {
			hasToolResult = true
		}
	}
	if !hasAssistantToolCalls {
		t.Fatal("partial capture missing assistant tool_calls message")
	}
	if !hasToolResult {
		t.Fatal("partial capture missing tool result message")
	}
}

// TestPartialSessionCaptureNilSafe verifies the capture is a no-op when nil
// (subagent/gateway paths do not inject one).
func TestPartialSessionCaptureNilSafe(t *testing.T) {
	var c *PartialSessionCapture
	c.Set(nil)   // must not panic
	c.Snapshot() // must not panic
	if got := c.Snapshot(); got != nil {
		t.Fatalf("nil capture Snapshot=%v want nil", got)
	}
}

// streamingCancelLLM streams assistant text on the first call (alongside a tool
// call) and then cancels mid-stream on the second, mimicking Esc pressed while
// the model is composing its follow-up.
type streamingCancelLLM struct {
	calls int
}

func (m *streamingCancelLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	if m.calls == 1 {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta("first response\n\n")
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first response\n\n")},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"a.txt"}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	if sink != nil && sink.OnDelta != nil {
		sink.OnDelta("interrupted tail")
	}
	return nil, context.Canceled
}

// TestResponseCompletedBoundaryClearsStreamedText is the regression guard for
// duplicated messages on resume replay. The surface buffers streamed assistant
// deltas for the whole turn; once a finished response is appended to the
// session the capture owns that text, so the orchestration loop must signal the
// boundary and let the surface drop what it buffered. Without the signal the
// buffer still holds "first response" at cancel time and the cancel path writes
// it a second time, next to the captured assistant message.
func TestResponseCompletedBoundaryClearsStreamedText(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true})
	tool, err := llm.NewTool("read_file", "read", func(context.Context, *struct{}) (string, error) {
		return "hello", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	var buf strings.Builder
	capture := NewPartialSessionCapture()
	ctx := llm.WithAgentSessionID(context.Background(), "sid-boundary")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())
	ctx = WithPartialSessionCapture(ctx, capture)
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnDelta:             func(s string) { buf.WriteString(s) },
		OnResponseCompleted: func() { buf.Reset() },
	})

	wrapped := wrapToolOrchestrationLLM(&streamingCancelLLM{}, st)
	_, err = wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("read a.txt"))}, []*llm.Tool{tool})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if got := buf.String(); got != "interrupted tail" {
		t.Fatalf("streamed buffer = %q, want only the interrupted call's text %q", got, "interrupted tail")
	}
	// The completed response's text is not lost: it lives in the capture.
	var capturedText string
	for _, m := range capture.Snapshot() {
		if m.Role == llm.RoleAssistant {
			capturedText += llm.TextContent(m.Parts...)
		}
	}
	if !strings.Contains(capturedText, "first response") {
		t.Fatalf("capture missing the completed response text, got %q", capturedText)
	}
}

// TestMutedStreamDropsResponseCompleted keeps a nested/internal LLM call from
// clearing the foreground turn's buffered text: it contributes no deltas, so
// signalling a boundary could only discard text the parent still needs.
func TestMutedStreamDropsResponseCompleted(t *testing.T) {
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseStarted:   func() {},
		OnDelta:             func(string) {},
		OnResponseCompleted: func() {},
	})
	muted := llm.StreamSinkFrom(llm.WithMutedForegroundStream(ctx))
	if muted == nil {
		t.Fatal("expected a muted sink")
	}
	if muted.OnResponseCompleted != nil {
		t.Fatal("muted sink must not signal response boundaries")
	}
	if muted.OnResponseStarted != nil {
		t.Fatal("muted nested calls must not acknowledge foreground input")
	}
}

func TestToolOwnsApprovalProtocol(t *testing.T) {
	for _, name := range []string{"request_permissions", "user_interaction", "enter_plan_mode", "exit_plan_mode"} {
		want := name != "request_permissions"
		if got := toolOwnsApprovalProtocol(name); got != want {
			t.Fatalf("toolOwnsApprovalProtocol(%q)=%t want %t", name, got, want)
		}
	}
	if toolOwnsApprovalProtocol("custom_read_only_tool") {
		t.Fatal("metadata-only custom tools must not own an approval protocol")
	}
}

func TestToolPermissionMiddlewareUsesMCPApprovalAnnotations(t *testing.T) {
	t.Run("read only", func(t *testing.T) {
		r := &Runner{Deps: &Deps{}}
		r.tools = toolpkg.NewState(t.TempDir())
		readOnly := true
		r.tools.RegisterToolMeta(event.ToolMeta{
			Name: "custom_reader", Category: "mcp", ReadOnly: true,
			ReadOnlyHint: &readOnly, MCPApprovalMode: string(appcfg.MCPToolApprovalAuto),
		})

		tool, err := llm.NewRawTool("custom_reader", "custom reader", map[string]any{"type": "object"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		called := false
		wrapped := r.newToolPermissionMiddleware()(tool, func(context.Context, string) (any, error) {
			called = true
			return "ok", nil
		})
		if _, err := wrapped(context.Background(), `{}`); err != nil || !called {
			t.Fatalf("read-only MCP tool should execute: called=%t err=%v", called, err)
		}
	})

	t.Run("missing annotations", func(t *testing.T) {
		r := &Runner{Deps: &Deps{}}
		r.tools = toolpkg.NewState(t.TempDir())
		r.tools.RegisterToolMeta(event.ToolMeta{Name: "custom_reader", Category: "mcp", MCPApprovalMode: string(appcfg.MCPToolApprovalAuto)})

		tool, err := llm.NewRawTool("custom_reader", "custom reader", map[string]any{"type": "object"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		called := false
		wrapped := r.newToolPermissionMiddleware()(tool, func(context.Context, string) (any, error) {
			called = true
			return "unexpected", nil
		})
		_, err = wrapped(context.Background(), `{}`)
		if err == nil || called {
			t.Fatalf("missing annotations authorized custom tool: called=%t err=%v", called, err)
		}
	})
}

func TestMCPToolApprovalModes(t *testing.T) {
	readOnly := true
	destructive := true
	for _, tt := range []struct {
		name     string
		mode     appcfg.MCPToolApprovalMode
		readOnly *bool
		destroy  *bool
		wantAsk  bool
	}{
		{name: "auto read", mode: appcfg.MCPToolApprovalAuto, readOnly: &readOnly},
		{name: "auto write", mode: appcfg.MCPToolApprovalAuto, destroy: &destructive, wantAsk: true},
		{name: "prompt read", mode: appcfg.MCPToolApprovalPrompt, readOnly: &readOnly, wantAsk: true},
		{name: "writes read", mode: appcfg.MCPToolApprovalWrites, readOnly: &readOnly},
		{name: "writes unknown", mode: appcfg.MCPToolApprovalWrites, wantAsk: true},
		{name: "approve unknown", mode: appcfg.MCPToolApprovalApprove},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &Runner{Deps: &Deps{}}
			r.tools = toolpkg.NewState(t.TempDir())
			r.tools.RegisterToolMeta(event.ToolMeta{
				Name: "mcp__server__tool", Category: "mcp", ReadOnlyHint: tt.readOnly,
				DestructiveHint: tt.destroy, MCPApprovalMode: string(tt.mode),
			})
			decision := r.applyMCPToolApprovalPolicy(context.Background(), "mcp__server__tool", safety.Decision{
				Behavior: safety.BehaviorAsk, Mode: safety.ModeOnRequest, Reason: "default_ask",
			})
			if gotAsk := decision.Behavior == safety.BehaviorAsk; gotAsk != tt.wantAsk {
				t.Fatalf("behavior=%s reason=%s wantAsk=%t", decision.Behavior, decision.Reason, tt.wantAsk)
			}
		})
	}
}

// The MCP hints add an approval requirement. Once an operator escape has
// settled the call there is no approval left to require, and under the session
// mode Full Access sets there is no prompt to answer either — so re-asking is a
// refusal in the one mode whose point is not to ask.
func TestMCPToolApprovalHonorsOperatorOverrides(t *testing.T) {
	const sessionID = "session-full-access-mcp"
	destructive := true
	for _, tt := range []struct {
		name   string
		reason string
	}{
		{name: "yolo", reason: safety.ReasonYOLO},
		{name: "full access preset", reason: safety.ReasonDangerFullAccess},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Full Access picked in the session: the mode is session-scoped, so
			// the configured approval policy is still on-request.
			r := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess})}
			r.permRuntimeGet().Store(r.Config()).SetSessionRuntimeMode(sessionID, safety.ModeNever)
			r.tools = toolpkg.NewState(t.TempDir())
			r.tools.RegisterToolMeta(event.ToolMeta{
				Name: "mcp__server__tool", Category: "mcp", DestructiveHint: &destructive,
				MCPApprovalMode: string(appcfg.MCPToolApprovalAuto),
			})

			ctx := llm.WithAgentSessionID(context.Background(), sessionID)
			decision := r.applyMCPToolApprovalPolicy(ctx, "mcp__server__tool", safety.Decision{
				Behavior: safety.BehaviorAllow, Mode: safety.ModeNever,
				Reason: tt.reason, BypassSandbox: true,
			})
			if decision.Behavior != safety.BehaviorAllow || decision.Reason != tt.reason {
				t.Fatalf("override was re-gated by the MCP policy: %+v", decision)
			}
			if !decision.BypassSandbox {
				t.Fatalf("override lost its sandbox bypass: %+v", decision)
			}
		})
	}

	// A deny rule still wins: an override may skip approvals, never a rule that
	// forbids the call.
	r := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess})}
	r.tools = toolpkg.NewState(t.TempDir())
	r.tools.RegisterToolMeta(event.ToolMeta{
		Name: "mcp__server__tool", Category: "mcp", DestructiveHint: &destructive,
		MCPApprovalMode: string(appcfg.MCPToolApprovalAuto),
	})
	denied := r.applyMCPToolApprovalPolicy(context.Background(), "mcp__server__tool", safety.Decision{
		Behavior: safety.BehaviorDeny, Reason: "matched_deny_rule",
	})
	if denied.Behavior != safety.BehaviorDeny {
		t.Fatalf("deny rule was bypassed: %+v", denied)
	}
}

func TestMCPToolApprovalCanPromptUnderNeverWithRestrictedFilesystem(t *testing.T) {
	r := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly})}
	r.permRuntimeGet().Store(r.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalNever})
	r.tools = toolpkg.NewState(t.TempDir())
	r.tools.RegisterToolMeta(event.ToolMeta{
		Name: "mcp__server__write", Category: "mcp",
		MCPApprovalMode: string(appcfg.MCPToolApprovalPrompt),
	})
	_, pending, err := r.actionHook(context.Background(), "mcp__server__write", map[string]any{
		"category":          "mcp",
		"mcp_approval_mode": "prompt",
	})
	if pending || err == nil || !strings.Contains(err.Error(), "actions service is unavailable") {
		t.Fatalf("pending=%t err=%v", pending, err)
	}
}

func TestMCPPromptAutoApprovedForRestrictedRootWrite(t *testing.T) {
	const sessionID = "session-root-write"
	r := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly})}
	r.permRuntimeGet().Store(r.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalNever})
	rootWrite := safety.FileSystemPermissionEntry{
		Path: safety.FileSystemPermissionPath{
			Type:  safety.FileSystemPermissionPathTypeSpecial,
			Value: &safety.FileSystemSpecialPath{Kind: safety.FileSystemSpecialPathRoot},
		},
		Access: safety.FileSystemAccessWrite,
	}
	safety.ApplyUpdate(r.permRuntimeGet().Store(r.Config()), safety.PermissionUpdate{
		Type: safety.UpdateAddPermissionGrants, Destination: safety.DestinationSession, SessionID: sessionID,
		FileSystemGrants: []safety.FileSystemPermissionGrant{{
			Entry: rootWrite, Scope: safety.GrantScopeSession,
		}},
	})
	ctx := llm.WithAgentSessionID(context.Background(), sessionID)
	if !r.mcpPermissionPromptAutoApproved(ctx) {
		t.Fatal("root-write profile must auto-approve MCP permission prompts under never")
	}
	safety.ApplyUpdate(r.permRuntimeGet().Store(r.Config()), safety.PermissionUpdate{
		Type: safety.UpdateAddPermissionGrants, Destination: safety.DestinationSession, SessionID: sessionID,
		FileSystemGrants: []safety.FileSystemPermissionGrant{{
			Entry: safety.FileSystemPermissionEntry{
				Path:   safety.NewFileSystemPermissionPath(filepath.Join(t.TempDir(), "private")),
				Access: safety.FileSystemAccessDeny,
			},
			Scope: safety.GrantScopeSession,
		}},
	})
	if r.mcpPermissionPromptAutoApproved(ctx) {
		t.Fatal("a narrower deny must prevent full-disk-write classification")
	}
}

func TestToolPermissionMiddlewareRequestPermissionsCreatesDedicatedAction(t *testing.T) {
	root := t.TempDir()
	r := &Runner{Deps: &Deps{}}
	r.tools = toolpkg.NewState(root)
	r.tools.RegisterToolMeta(event.ToolMeta{Name: "request_permissions", Category: "permissions", ReadOnly: true})
	r.tools.SetActionHook(func(_ context.Context, kind string, payload any) (string, bool, error) {
		if kind != "request_permissions" {
			t.Fatalf("kind=%q", kind)
		}
		return "act-permissions", true, nil
	})
	permissionTool, err := toolpkg.NewRequestPermissionsTool(r.tools, &toolpkg.AgentToolRuntime{})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := r.newToolPermissionMiddleware()(permissionTool, permissionTool.Handle)
	// A read would add nothing — the file tools read outside the workspace
	// without an approval (owner 2026-12-05) — so the request that must create
	// the dedicated action is for the network.
	_, err = wrapped(context.Background(), `{"reason":"inspect","permissions":{"network":{"enabled":true}}}`)
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) || req.ActionID != "act-permissions" || req.ActionKind != "request_permissions" {
		t.Fatalf("expected dedicated request_permissions action, got %T %v", err, err)
	}
}

func TestToolPermissionMiddleware_YOLOModeAutoAllows(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	// Set up a minimal runner with YOLO enabled
	r := &Runner{Deps: &Deps{}}

	// Create a tool that would normally require approval
	tool, err := llm.NewRawTool("shell", "Execute shell command", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("failed to create tool: %v", err)
	}

	arguments := `{"command": "rm -rf /tmp/test"}`

	called := false
	handler := func(ctx context.Context, args string) (any, error) {
		called = true
		return "executed", nil
	}

	// Apply middleware
	middleware := r.newToolPermissionMiddleware()
	wrappedHandler := middleware(tool, handler)

	// Execute - should auto-allow without approval
	result, err := wrappedHandler(context.Background(), arguments)
	if err != nil {
		t.Fatalf("YOLO mode should auto-allow tool: %v", err)
	}
	if !called {
		t.Fatal("handler should have been called in YOLO mode")
	}
	if result != "executed" {
		t.Fatalf("expected result 'executed', got %v", result)
	}
}

func TestToolPermissionMiddleware_YOLOModeRespectsHardDeny(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	// Set up runner with YOLO enabled and a hard deny rule
	r := &Runner{Deps: &Deps{}}

	// Add a hard deny rule for shell tools
	r.permRuntimeGet().Store(r.Config()).AddRule(
		safety.SourceLocalSettings,
		safety.BehaviorDeny,
		safety.PermissionRuleValue{ToolName: "shell"},
	)

	// Create a denied tool
	tool, err := llm.NewRawTool("shell", "Execute shell command", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("failed to create tool: %v", err)
	}

	arguments := `{"command": "rm -rf /"}`

	called := false
	handler := func(ctx context.Context, args string) (any, error) {
		called = true
		return "executed", nil
	}

	// Apply middleware
	middleware := r.newToolPermissionMiddleware()
	wrappedHandler := middleware(tool, handler)

	// Execute - should deny even in YOLO mode
	_, err = wrappedHandler(context.Background(), arguments)
	if err == nil {
		t.Fatal("YOLO mode should still respect hard deny rules")
	}
	if called {
		t.Fatal("handler should not be called when denied")
	}
}

func TestActionHookYOLOAllowsForceToolApproval(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	r := &Runner{Deps: &Deps{}}
	r.permRuntimeGet().Store(r.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalNever})

	payload := map[string]any{
		"command":             "cd /some/path && for f in $(find . -name '*.java'); do cat \"$f\"; done",
		"sandbox_permissions": "require_escalated",
		"force_tool_approval": true,
		"approval_reason":     "dangerous_shell_syntax",
	}
	id, pending, err := r.actionHook(context.Background(), "shell", payload)
	if err != nil {
		t.Fatalf("YOLO mode should allow force_tool_approval commands: %v", err)
	}
	if pending || id != "" {
		t.Fatalf("expected immediate allow, got id=%q pending=%v", id, pending)
	}
}

func TestToolPermissionMiddlewareRequestPermissionsCapturesExemptionReason(t *testing.T) {
	requestPermissionsTool := func(t *testing.T) *llm.Tool {
		t.Helper()
		tool, err := llm.NewRawTool("request_permissions", "request permissions", map[string]any{
			"type":       "object",
			"properties": map[string]any{"reason": map[string]any{"type": "string"}},
		}, nil)
		if err != nil {
			t.Fatalf("failed to create tool: %v", err)
		}
		return tool
	}

	t.Run("matched allow rule", func(t *testing.T) {
		r := &Runner{Deps: &Deps{}}
		r.permRuntimeGet().Store(r.Config()).AddRule(
			safety.SourceLocalSettings,
			safety.BehaviorAllow,
			safety.PermissionRuleValue{ToolName: "request_permissions"},
		)

		var gotReason string
		handler := func(ctx context.Context, args string) (any, error) {
			gotReason = toolpkg.PolicyApprovalReasonFromContext(ctx)
			return "ok", nil
		}
		ctx := toolpkg.WithPolicyApprovalReasonCapture(context.Background())
		if _, err := r.newToolPermissionMiddleware()(requestPermissionsTool(t), handler)(ctx, `{}`); err != nil {
			t.Fatalf("allow rule should allow request_permissions: %v", err)
		}
		if gotReason == "" || !strings.Contains(gotReason, "allow rule") {
			t.Fatalf("captured reason=%q want allow-rule explanation", gotReason)
		}
	})
}

func TestToolPermissionMiddlewareDefaultShellMarksPolicyApproved(t *testing.T) {
	r := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{})}
	r.Config().SandboxMode = appcfg.SandboxModeWorkspaceWrite
	// The unattended shell default exists because a sandbox contains the
	// command; this store is built directly, so it has to be told.
	r.permRuntimeGet().Store(r.Config()).SetSandboxAvailable(true)

	tool, err := llm.NewRawTool("shell", "Execute shell command", map[string]any{
		"type":       "object",
		"properties": map[string]any{"command": map[string]any{"type": "string"}},
	}, nil)
	if err != nil {
		t.Fatalf("failed to create tool: %v", err)
	}

	called := false
	handler := func(ctx context.Context, args string) (any, error) {
		called = true
		if !toolpkg.PolicyApprovedFromContext(ctx) {
			t.Fatal("default shell allow must mark policy approved")
		}
		return "executed", nil
	}

	wrappedHandler := r.newToolPermissionMiddleware()(tool, handler)
	result, err := wrappedHandler(context.Background(), `{"command": "go test ./..."}`)
	if err != nil {
		t.Fatalf("sandboxed shell should auto-allow: %v", err)
	}
	if !called || result != "executed" {
		t.Fatalf("handler result=%v called=%t", result, called)
	}
}

func TestToolPermissionMiddlewareAllowRuleCanApproveSandboxBypass(t *testing.T) {
	const sessionID = "session-1"
	r := &Runner{Deps: &Deps{}}
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   sessionID,
		Behavior:    safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName:      "Bash",
			RuleContent:   "go test:*",
			BypassSandbox: true,
		}},
	})

	tool, err := llm.NewRawTool("shell", "Execute shell command", map[string]any{
		"type":       "object",
		"properties": map[string]any{"command": map[string]any{"type": "string"}},
	}, nil)
	if err != nil {
		t.Fatalf("failed to create tool: %v", err)
	}

	handler := func(ctx context.Context, args string) (any, error) {
		if !toolpkg.PolicyApprovedFromContext(ctx) {
			t.Fatal("allow rule must mark policy approved")
		}
		if !toolpkg.SandboxBypassApprovedFromContext(ctx) {
			t.Fatal("bypass_sandbox allow rule must mark sandbox bypass approved")
		}
		return "executed", nil
	}

	wrappedHandler := r.newToolPermissionMiddleware()(tool, handler)
	ctx := llm.WithAgentSessionID(context.Background(), sessionID)
	if _, err := wrappedHandler(ctx, `{"command": "go test ./..."}`); err != nil {
		t.Fatalf("allow rule should run without further approval: %v", err)
	}
}

// Under unless-trusted a known-safe command skips the prompt, and it must do so
// for every default reason — not only the one the middleware used to match by
// name. A no-sandbox environment reaches a different default reason, which
// silently disabled this path once.
func TestUnlessTrustedKnownSafeSkipsPromptRegardlessOfDefaultReason(t *testing.T) {
	for _, sandbox := range []bool{true, false} {
		name := "sandbox"
		if !sandbox {
			name = "no-sandbox"
		}
		t.Run(name, func(t *testing.T) {
			r := &Runner{Deps: &Deps{}}
			r.permRuntimeGet().Store(r.Config()).SetApprovalPolicy(safety.ApprovalPolicy{
				Mode: safety.ApprovalUnlessTrusted,
			})
			r.permRuntimeGet().Store(r.Config()).SetSandboxAvailable(sandbox)

			tool, err := llm.NewRawTool("shell", "Execute shell command", map[string]any{
				"type":       "object",
				"properties": map[string]any{"command": map[string]any{"type": "string"}},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			handler := func(ctx context.Context, args string) (any, error) {
				called = true
				return "ok", nil
			}
			if _, err := r.newToolPermissionMiddleware()(tool, handler)(
				context.Background(), `{"command":"git status"}`,
			); err != nil {
				t.Fatalf("known-safe command should not require approval: %v", err)
			}
			if !called {
				t.Fatal("handler was not reached")
			}
		})
	}
}

// A replay that hits a second gate must suspend again, for a child as much as
// for the primary agent. The child's gate used to be rewritten into
// "operation requires approval which is not available in subagent context" —
// a refusal that stopped being true once children began suspending on the same
// action queue, and that fired on the replay a granted approval had just
// started, so a worker was told its request was impossible immediately after
// the user had answered one.
func TestSubagentReplaySecondGateSuspendsInsteadOfRefusing(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act", true, nil
	})
	type gatedInput struct {
		N int `json:"n"`
	}
	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, in *gatedInput) (string, error) {
		actionID := fmt.Sprintf("act-%d", in.N)
		if toolpkg.ApprovedActionIDFromContext(ctx) == actionID {
			return "ok", nil
		}
		return "", &toolpkg.RequiresActionError{
			ActionID: actionID, ActionKind: "gated", ToolName: "gated", ToolInput: in,
		}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	assistant := llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
		{ID: "call-1", Function: llm.FunctionCall{Name: "gated", Arguments: `{"n":1}`}},
		{ID: "call-2", Function: llm.FunctionCall{Name: "gated", Arguments: `{"n":2}`}},
	}}
	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("investigate")),
		assistant,
		llm.ToolResultMessage("call-1", llm.Text("ok")),
	}

	for name, base := range map[string]context.Context{
		"typed subagent": toolpkg.WithSubagentType(context.Background(), "plan"),
		"fork child":     toolpkg.WithForkChild(context.Background(), true),
	} {
		ctx := toolpkg.WithApprovedActionID(base, "act-1")
		ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot})

		wrapped := wrapToolOrchestrationLLM(noopLLM{}, st)
		_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
		var rae *toolpkg.RequiresActionError
		if !errors.As(err, &rae) || rae == nil {
			t.Fatalf("%s: the second gate must suspend the run, got %v", name, err)
		}
		if rae.ActionID != "act-2" {
			t.Fatalf("%s: action id = %q, want the second call's", name, rae.ActionID)
		}
		if len(rae.SessionSnapshot) == 0 {
			t.Fatalf("%s: the resume needs the child's session snapshot", name)
		}
	}
}

// The action row is the only thing a web user answering an approval sees, and
// three fanout children can be waiting on them at once. The identity of the
// worker asking therefore travels on the action itself, not only on the wait
// row — which a surface answering the gate in place releases before asking.
func TestActionHookRecordsTheRequestingSubagentOnTheAction(t *testing.T) {
	project, target := outsideWorkspaceFile(t)
	r, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
	ctx := llm.WithAgentSessionID(
		toolpkg.WithHookAgentID(toolpkg.WithSubagentType(context.Background(), "general-purpose"), "task-1"),
		"session-1",
	)

	_, err := editOutsideWorkspace(t, r, st, ctx, target)
	var req *toolpkg.RequiresActionError
	if !errors.As(err, &req) {
		t.Fatalf("an edit outside the workspace must ask, got %v", err)
	}
	action, err := r.Actions.Get(context.Background(), req.ActionID)
	if err != nil || action == nil {
		t.Fatalf("pending action: %v", err)
	}
	agentID, subagentType := turn.ActionSubagent(action)
	if agentID != "task-1" || subagentType != "general-purpose" {
		t.Fatalf("action must name the worker asking, got agent=%q type=%q", agentID, subagentType)
	}
	if sid := action.SessionID; sid != "session-1" {
		t.Fatalf("action session = %q, want the dispatching conversation", sid)
	}
}

// gatedThenPlainToolLLM asks for the gated tool, and once the resume has
// replayed it, asks for one ordinary tool before answering. The second tool is
// what makes the fence's closing point observable: it is work the turn does
// after the continuation is over.
type gatedThenPlainToolLLM struct {
	calls int
}

func (m *gatedThenPlainToolLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "later", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after approval")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// The durable fence answers exactly one question — "is the approved tool call
// running right now?" — so it must open immediately before the replay and close
// immediately after it. Held open across the rest of the turn, every later exit
// looked like a tool whose outcome nobody could know, and the next session was
// greeted with an interrupted approval that had in fact completed.
func TestApprovalContinuationFenceBracketsOnlyTheReplay(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) { return "act-1", true, nil })

	var events []string
	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "gated", ToolName: "gated", ToolInput: map[string]any{}}
		}
		events = append(events, "gated")
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}
	later, err := llm.NewTool("later", "ordinary tool", func(context.Context, *struct{}) (string, error) {
		events = append(events, "later")
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("later tool: %v", err)
	}

	inner := &gatedThenPlainToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	_, err = wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, []*llm.Tool{gated, later})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected the gate to fire, got %T %v", err, err)
	}

	ctx := toolpkg.WithApprovedActionID(context.Background(), "act-1")
	ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{
		Session:           rae.SessionSnapshot,
		BeginContinuation: func(context.Context) error { events = append(events, "begin"); return nil },
		EndContinuation:   func(context.Context) { events = append(events, "end") },
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated, later}); rerr != nil {
		t.Fatalf("resume Execute: %v", rerr)
	}

	want := []string{"begin", "gated", "end", "later"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("fence window = %v, want %v", events, want)
	}
}

// A denial replays nothing, so the fence is never crossed — but the
// continuation is just as over, and the wait row it stands for must go.
func TestDeniedApprovalClosesTheContinuationWithoutCrossingTheFence(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) { return "act-1", true, nil })

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "gated", ToolName: "gated", ToolInput: map[string]any{}}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}
	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	_, err = wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, []*llm.Tool{gated})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected the gate to fire, got %T %v", err, err)
	}

	began, ended := false, false
	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:           rae.SessionSnapshot,
		Denied:            true,
		BeginContinuation: func(context.Context) error { began = true; return nil },
		EndContinuation:   func(context.Context) { ended = true },
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute: %v", rerr)
	}
	if began {
		t.Fatal("a denial executes nothing, so it must not cross the execution fence")
	}
	if !ended {
		t.Fatal("a denial ends the continuation and must release its wait")
	}
}

// planModeCancelledDenialLLM answers the gate-raising call, then cancels the
// resume call the way pressing esc does while the model is still thinking.
type planModeCancelledDenialLLM struct {
	mu       sync.Mutex
	calls    int
	sessions [][]llm.Message
}

func (m *planModeCancelledDenialLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.sessions = append(m.sessions, append([]llm.Message(nil), messages...))
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	return nil, context.Canceled
}

// TestCancelledDeniedResumeKeepsFeedbackNextToItsCall is the regression for a
// denied exit_plan_mode whose resume the user cancels immediately: the feedback
// they typed into the denial must reach the transcript directly behind the
// assistant tool_calls row it answers.
//
// A plan-mode reminder is injected into that resume call. It used to be written
// to the transcript from inside the call, landing between the gate's stored
// assistant tool_calls row and the denial result the cancel path stores
// afterwards; RepairDanglingToolResults then read it as the end of an
// unanswered batch and excluded both rows, so the next turn's context lost the
// user's feedback entirely. The reminder now travels in the session instead,
// and a cancelled call contributes none of it.
func TestCancelledDeniedResumeKeepsFeedbackNextToItsCall(t *testing.T) {
	stateRoot := t.TempDir()
	sid := "denied-cancel"
	setMode(t, stateRoot, sid, state.ModePlan, 0)

	st := toolpkg.NewState(t.TempDir())
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	gated, err := llm.NewTool("exit_plan_mode", "exit plan mode", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "exit_plan_mode",
				ToolName:   "exit_plan_mode",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &planModeCancelledDenialLLM{}
	wrapped := wrapToolOrchestrationLLM(wrapPlanModeLLM(inner, stateRoot), st)
	baseCtx := toolpkg.WithRunID(llm.WithAgentSessionID(context.Background(), sid), "run-denied")

	_, err = wrapped.Execute(baseCtx, []llm.Message{llm.UserMessage(llm.Text("plan it"))}, []*llm.Tool{gated})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	feedback := "不需要另外部署 redis 和 postgres 组件"
	capture := NewPartialSessionCapture()
	resumeCtx := WithPartialSessionCapture(
		toolpkg.WithToolApprovalResume(baseCtx, &toolpkg.ToolApprovalResumeState{
			Session:    rae.SessionSnapshot,
			Denied:     true,
			DenyReason: feedback,
		}),
		capture,
	)
	if _, rerr := wrapped.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("plan it"))}, []*llm.Tool{gated}); !errors.Is(rerr, context.Canceled) {
		t.Fatalf("resume Execute err=%v want context.Canceled", rerr)
	}

	// The model did see the reminder, after the denial result.
	if inner.calls != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", inner.calls)
	}
	reminders := 0
	for _, msg := range inner.sessions[1] {
		if msg.IsMeta && strings.Contains(llm.TextContent(msg.Parts...), "PLAN MODE ACTIVE") {
			reminders++
		}
	}
	if reminders != 1 {
		t.Fatalf("resume request carried %d plan reminders, want exactly 1", reminders)
	}

	// What a cancel persists must pair the call with its answer, with nothing
	// in between and no reminder trailing it.
	snapshot := capture.Snapshot()
	if len(snapshot) < 2 {
		t.Fatalf("partial capture too short: %#v", snapshot)
	}
	answer := snapshot[len(snapshot)-1]
	call := snapshot[len(snapshot)-2]
	if answer.Role != llm.RoleTool || answer.ToolCallID != "call-1" {
		t.Fatalf("last captured message must be the denial result, got %#v", answer)
	}
	if text := llm.TextContent(answer.Parts...); !strings.Contains(text, feedback) {
		t.Fatalf("denial result lost the user's feedback: %q", text)
	}
	if call.Role != llm.RoleAssistant || len(call.ToolCalls) == 0 || call.ToolCalls[0].ID != "call-1" {
		t.Fatalf("denial result must sit directly behind its assistant tool_calls row, got %#v", call)
	}
	// The reminder the first (completed) call injected is persisted where the
	// model saw it - ahead of the assistant row - and the cancelled call
	// contributed no second copy behind it.
	captured := 0
	for i, msg := range snapshot {
		if !msg.IsMeta || !strings.Contains(llm.TextContent(msg.Parts...), "PLAN MODE ACTIVE") {
			continue
		}
		captured++
		if i >= len(snapshot)-2 {
			t.Fatalf("a reminder must never sit between a tool call and its result: index %d of %d", i, len(snapshot))
		}
	}
	if captured != 1 {
		t.Fatalf("captured %d plan reminders, want exactly 1", captured)
	}
}

// skillLoadingLLM asks for one skill by name, then finishes.
type skillLoadingLLM struct {
	mu        sync.Mutex
	calls     int
	skillName string
	results   []string
}

func (m *skillLoadingLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, msg := range messages {
		if msg.Role == llm.RoleTool {
			m.results = append(m.results, msg.TextContent())
		}
	}
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:   "call-skill",
			Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{
				Name:      "skill",
				Arguments: `{"name":"` + m.skillName + `"}`,
			},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// TestSkillToolLoadIsAnUnpromptedSkillStepEndToEnd walks the whole path the
// catalog now promises: the model names a skill, the load runs without an
// approval gate, the instructions come back in the tool result, and the step
// reports the same skill identity an explicit invocation does — differing only
// in the origin the ledger records.
func TestSkillToolLoadIsAnUnpromptedSkillStepEndToEnd(t *testing.T) {
	home := t.TempDir()
	skillRoot := filepath.Join(home, "skills", "golang-testing")
	if err := os.MkdirAll(skillRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillRoot, "SKILL.md"), []byte("---\nname: golang-testing\ndescription: Write Go tests\n---\nUse table-driven tests."), 0o644); err != nil {
		t.Fatal(err)
	}
	// Skill paths are canonical everywhere they are compared — a skill reached
	// by two spellings is still one skill — so the expectation resolves too.
	if resolved, err := filepath.EvalSymlinks(skillRoot); err == nil {
		skillRoot = resolved
	}
	skillFile := filepath.Join(skillRoot, "SKILL.md")
	st := toolpkg.NewState(home)
	st.ReplaceLoadedSkillCatalog([]toolpkg.LoadedSkill{{Name: "golang-testing", RootDir: skillRoot}})
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		if evt.ToolName == "skill" {
			steps = append(steps, evt)
		}
	})

	mainAgent, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterSkillTool(mainAgent, st); err != nil {
		t.Fatal(err)
	}
	tools := debuglogToolsView(mainAgent)

	inner := &skillLoadingLLM{skillName: "golang-testing"}
	runner := &Runner{Deps: (&Deps{Home: home}).WithConfig(&appcfg.Root{}), tools: st}
	wrapped := runner.wrapExecutionLLM(inner, false)
	ctx := llm.WithAgentSessionID(context.Background(), "s-skill")
	ctx = toolpkg.WithMode(ctx, "agent")
	ctx = WithTurnInputRuntime(ctx, NewTurnInputRuntime())
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("write a test"))}, tools)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
	// The instructions themselves reach the model, not a description of them.
	if len(inner.results) == 0 {
		t.Fatal("the skill load produced no tool result")
	}
	loaded := strings.Join(inner.results, "\n")
	for _, want := range []string{"<name>golang-testing</name>", skillFile, "Use table-driven tests."} {
		if !strings.Contains(loaded, want) {
			t.Fatalf("tool result is missing %q:\n%s", want, loaded)
		}
	}
	if len(steps) != 2 {
		t.Fatalf("steps=%+v, want a started and a completed", steps)
	}
	for _, evt := range steps {
		if evt.Category != "skill" || evt.SkillName != "golang-testing" || evt.SkillPath != skillFile {
			t.Fatalf("step is not a skill step: %+v", evt)
		}
		if evt.Origin != "llm-load" {
			t.Fatalf("origin=%q, want the model's own load", evt.Origin)
		}
		if strings.TrimSpace(evt.ActionID) != "" {
			t.Fatalf("loading a listed skill must not raise an approval gate: %+v", evt)
		}
	}
	if strings.TrimSpace(steps[1].Error) != "" {
		t.Fatalf("load failed: %s", steps[1].Error)
	}
}

// progressTurnLLM emits one probe tool call, then a plain answer: the shape of a
// turn that ends a text block by turning to a tool and then ends on its answer.
type progressTurnLLM struct {
	calls int
}

func (m *progressTurnLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("let me look")},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe_transcript", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 3, OutputTokens: 2}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("all done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 4, OutputTokens: 1}}, nil
}

// reasoningBlocksLLM streams one reasoning block per response (through the
// context's sink, exactly as a provider does) and then answers, keeping the
// turn alive across two responses with a probe call.
type reasoningBlocksLLM struct {
	calls int
}

func (m *reasoningBlocksLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	n := fmt.Sprintf("%d", m.calls)
	if sink := llm.StreamSinkFrom(ctx); sink != nil {
		if sink.OnReasoningDelta != nil {
			sink.OnReasoningDelta("thinking ")
			sink.OnReasoningDelta("block " + n)
		}
		if sink.OnReasoningDone != nil {
			sink.OnReasoningDone()
		}
	}
	if m.calls == 1 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("preamble " + n)},
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe_transcript", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 3, OutputTokens: 2}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer " + n)})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 4, OutputTokens: 1}}, nil
}

func newProgressStore(t *testing.T, sid string) (*state.SessionStore, string) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	// A transcript row that names a run must have that run to point at.
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "input")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return store, run.ID
}

func transcriptRowCount(t *testing.T, store *state.SessionStore, sid string) int {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	return len(rows)
}

func transcriptRoles(t *testing.T, store *state.SessionStore, sid string) []string {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Role)
	}
	return out
}

func reasoningRowParts(t *testing.T, store *state.SessionStore, sid string) []string {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	var out []string
	for _, row := range rows {
		if row.Role == "reasoning" {
			out = append(out, row.PartsJSON)
		}
	}
	return out
}

// TestTranscriptIsWrittenAsEachBlockEnds is plan 016's core: a turn's blocks
// reach the transcript as each block ends, not only when the turn does, and the
// surface's own write at the turn's end is idempotent with them.
func TestTranscriptIsWrittenAsEachBlockEnds(t *testing.T) {
	ctx := context.Background()
	const sid = "progress-idempotent"
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(ctx, sid, "user", "do the thing"); err != nil {
		t.Fatal(err)
	}

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_transcript"})
	var midTurn []llm.Message
	var midTurnErr error
	probe, err := llm.NewTool("probe_transcript", "reads this run's transcript", func(hctx context.Context, _ *struct{}) (string, error) {
		msgs, err := store.ListTranscriptMessages(hctx, llm.AgentSessionIDFromContext(hctx), 0)
		if err != nil {
			midTurnErr = err
			return "", err
		}
		midTurn = msgs
		return "probe ok", nil
	})
	if err != nil {
		t.Fatalf("probe tool: %v", err)
	}

	w := wrapToolOrchestrationLLMWithProgress(&progressTurnLLM{}, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("do the thing"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if midTurnErr != nil {
		t.Fatalf("mid-turn transcript read: %v", midTurnErr)
	}

	// Mount point A wrote the assistant row that issued the call before the tool
	// ran, so the words the block said are on disk mid-turn.
	sawAssistant := false
	for _, m := range midTurn {
		if m.Role == llm.RoleAssistant && len(m.ToolCalls) > 0 {
			sawAssistant = true
		}
	}
	if !sawAssistant {
		t.Fatalf("the turn's assistant row was not in the transcript while its tool ran: %+v", midTurn)
	}

	before := transcriptRowCount(t, store, sid)
	if before < 4 {
		t.Fatalf("transcript rows after the turn = %d, want the whole exchange (user, call, result, answer)", before)
	}

	// The surface's own write at the turn's end reconciles against what the
	// block-end writes already stored: the same block written twice adds a row
	// only if the write point is wrong.
	turn.PersistAssistantTurn(ctx, store, turn.AssistantTurn{
		SessionID: sid,
		RunID:     runID,
		Result:    &agent.Result{Session: res.Session, LastResponseUsage: res.Usage},
		Model:     "gpt-main",
	})
	if after := transcriptRowCount(t, store, sid); after != before {
		t.Fatalf("re-persisting the turn changed the row count from %d to %d: the block-end writes are not idempotent", before, after)
	}
}

// TestEachReasoningBlockIsItsOwnRow is plan 016's other half: every thinking
// block becomes its own row, in order, before the answer it preceded, carrying
// its own duration — and the turn's end does not add a duplicate of the last
// block.
func TestEachReasoningBlockIsItsOwnRow(t *testing.T) {
	ctx := context.Background()
	const sid = "reasoning-rows"
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(ctx, sid, "user", "think then answer"); err != nil {
		t.Fatal(err)
	}

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_transcript"})
	probe, err := llm.NewTool("probe_transcript", "no-op probe", func(_ context.Context, _ *struct{}) (string, error) {
		return "probe ok", nil
	})
	if err != nil {
		t.Fatalf("probe tool: %v", err)
	}

	w := wrapToolOrchestrationLLMWithProgress(&reasoningBlocksLLM{}, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		&llm.StreamSink{OnReasoningDelta: func(string) {}, OnReasoningDone: func() {}, OnDelta: func(string) {}},
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("think then answer"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	roles := transcriptRoles(t, store, sid)
	want := []string{"user", "reasoning", "assistant", "tool", "reasoning", "assistant"}
	if len(roles) != len(want) {
		t.Fatalf("transcript roles = %v, want %v", roles, want)
	}
	for i := range want {
		if roles[i] != want[i] {
			t.Fatalf("transcript roles = %v, want %v", roles, want)
		}
	}

	parts := reasoningRowParts(t, store, sid)
	if len(parts) != 2 {
		t.Fatalf("reasoning rows = %d, want one per thinking block (2)", len(parts))
	}
	for i, p := range parts {
		if _, ok := state.ParseReasoningTiming(p); !ok {
			t.Fatalf("reasoning row %d has no timing part: %q", i, p)
		}
	}

	// The turn's end must not write a third reasoning row for the last block.
	turn.PersistAssistantTurn(ctx, store, turn.AssistantTurn{
		SessionID: sid,
		RunID:     runID,
		Result:    &agent.Result{Session: res.Session, LastResponseUsage: res.Usage},
		Model:     "gpt-main",
	})
	if got := len(reasoningRowParts(t, store, sid)); got != 2 {
		t.Fatalf("reasoning rows after the turn's own persist = %d, want still 2", got)
	}
}

// batchScriptLLM answers its first call with one assistant message carrying
// the given tool calls, and every later call with plain text.
type batchScriptLLM struct {
	mu    sync.Mutex
	calls []llm.ToolCall
	n     int
}

func (m *batchScriptLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n++
	if m.n == 1 {
		msg := llm.AssistantMessage(nil, m.calls...)
		return &llm.Result{Message: &msg}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg}, nil
}

// The tool context a handler actually receives must carry the turn's steer
// port: without executeOneToolCall's WithProcessSteerWaiter wiring a process
// wait falls back to sleeping through peer messages to its timeout.
func TestToolOrchestrationInjectsProcessSteerWaiterIntoToolContext(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	rt := NewTurnInputRuntime()
	ctx := WithTurnInputRuntime(context.Background(), rt)
	probeResult := ""
	probe, err := llm.NewTool("probe_process_steer", "probe", func(ctx context.Context, _ *struct{}) (string, error) {
		w := toolpkg.ProcessSteerWaiterFromContext(ctx)
		if w == nil {
			probeResult = "missing"
			return "missing", nil
		}
		select {
		case <-w.SteerArrived():
			probeResult = "arrived"
			return "arrived", nil
		case <-time.After(2 * time.Second):
			probeResult = "timeout"
			return "timeout", nil
		}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &batchScriptLLM{calls: []llm.ToolCall{{
		ID: "call-probe", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "probe_process_steer", Arguments: `{}`},
	}}}
	go func() {
		time.Sleep(50 * time.Millisecond)
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("peer message")})
	}()
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil {
		t.Fatal("Execute returned nil result")
	}
	if probeResult != "arrived" {
		t.Fatalf("probe handler saw ProcessSteerWaiter result %q, want arrived", probeResult)
	}
	// Right after the tool returned, the loop's next boundary took the steer
	// into its model request — it is no longer sitting unread in pending.
	if rt.HasSteers() {
		t.Fatal("after the steered wait ended, the loop did not deliver the queued steer at its boundary")
	}
}

func dispatchCall(id, task string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
		Name: "subagent_run", Arguments: fmt.Sprintf(`{"task":%q}`, task),
	}}
}

type dispatchInput struct {
	Task string `json:"task"`
}

// newApprovalState is a tool state with an approval path, the way every
// product surface runs one; inPlace adds the hook through which the surface
// answers a subagent's approvals without stopping the turn.
func newApprovalState(t *testing.T, inPlace bool) *toolpkg.State {
	t.Helper()
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "subagent_run", ReadOnly: true, ConcurrencySafe: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) { return "", false, nil })
	if inPlace {
		st.SetSubagentApprovalHook(func(ctx context.Context, _ *toolpkg.RequiresActionError) (context.Context, error) {
			return ctx, nil
		})
	}
	return st
}

func awaitStarted(t *testing.T, started <-chan string, want int, why string) {
	t.Helper()
	seen := map[string]bool{}
	for len(seen) < want {
		select {
		case task := <-started:
			seen[task] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("%s; started=%v", why, seen)
		}
	}
}

// The dispatches the model emits in one answer have to land in one
// concurrency-safe plan, or each runs alone whatever the executor allows.
func TestSubagentDispatchToolsShareOneConcurrentPlan(t *testing.T) {
	a, err := agent.New(noopLLM{}, "main", "main")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	if err := RegisterSubagentTool(a, Factory{
		Home:  t.TempDir(),
		Tools: st,
		Owner: &Runner{Deps: (&Deps{}).WithConfig(subagentsEnabledConfig()), SubagentExecutor: &fixedSubagentExecutor{output: "ok"}},
	}); err != nil {
		t.Fatalf("RegisterSubagentTool: %v", err)
	}
	plans := st.PartitionToolCalls([]string{"subagent_run", "subagent_run", "subagent_fanout"})
	if len(plans) != 1 || !plans[0].ConcurrencySafe {
		t.Fatalf("plans=%+v want one concurrency-safe plan", plans)
	}
}

func TestToolOrchestrationStartsSubagentDispatchesOfOneAnswerTogether(t *testing.T) {
	st := newApprovalState(t, true)
	var mu sync.Mutex
	var events []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, evt)
	})
	started := make(chan string, 2)
	release := make(chan struct{})
	dispatch, err := llm.NewTool("subagent_run", "dispatch", func(ctx context.Context, in *dispatchInput) (string, error) {
		started <- in.Task
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return in.Task + "-out", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &batchScriptLLM{calls: []llm.ToolCall{dispatchCall("call-a", "a"), dispatchCall("call-b", "b")}}
	done := make(chan error, 1)
	go func() {
		_, err := wrapToolOrchestrationLLM(inner, st).Execute(context.Background(),
			[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{dispatch})
		done <- err
	}()
	awaitStarted(t, started, 2, "the second dispatch waited for the first to finish")
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("orchestrated execution did not finish")
	}

	mu.Lock()
	defer mu.Unlock()
	var lifecycle int
	for _, evt := range events {
		switch evt.Kind {
		case toolpkg.StepKindToolParallelStarted, toolpkg.StepKindToolParallelCompleted:
			// Each dispatch draws its own card from its own events; a
			// summary row would suppress them.
			t.Fatalf("subagent dispatches were folded into a batch summary: %+v", evt)
		case toolpkg.StepKindToolStarted, toolpkg.StepKindToolCompleted:
			if evt.ToolName != "subagent_run" {
				continue
			}
			lifecycle++
			if evt.SuppressUI {
				t.Fatalf("dispatch lifecycle event hidden from the surface: %+v", evt)
			}
		}
	}
	if lifecycle != 4 {
		t.Fatalf("dispatch lifecycle events=%d want 4 (start and completion of each)", lifecycle)
	}
}

// Without the in-place hook a subagent's approval stops the turn, and two
// such gates must not be raised side by side.
func TestToolOrchestrationKeepsDispatchesSerialWhenTheirApprovalsStopTheTurn(t *testing.T) {
	st := newApprovalState(t, false)
	var inFlight, peak atomic.Int32
	dispatch, err := llm.NewTool("subagent_run", "dispatch", func(_ context.Context, in *dispatchInput) (string, error) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		inFlight.Add(-1)
		return in.Task + "-out", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &batchScriptLLM{calls: []llm.ToolCall{dispatchCall("call-a", "a"), dispatchCall("call-b", "b")}}
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{dispatch}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := peak.Load(); got != 1 {
		t.Fatalf("dispatches in flight at once=%d want 1", got)
	}
}

// The approval a resume carries reaches the gated call alone; the dispatches
// queued behind it start together, as the model's own batch would have.
func TestToolOrchestrationResumeStartsQueuedDispatchesTogether(t *testing.T) {
	st := newApprovalState(t, true)
	st.RegisterToolMeta(event.ToolMeta{Name: "approval_shell", Destructive: true})
	shellRuns := 0
	shell, err := llm.NewTool("approval_shell", "shell", func(ctx context.Context, _ *struct{}) (string, error) {
		shellRuns++
		if toolpkg.ApprovedActionIDFromContext(ctx) == "act-1" {
			return "shell-out", nil
		}
		return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "shell", ToolName: "approval_shell", ToolInput: map[string]any{}}
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}
	started := make(chan string, 2)
	release := make(chan struct{})
	var leaked atomic.Bool
	dispatch, err := llm.NewTool("subagent_run", "dispatch", func(ctx context.Context, in *dispatchInput) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) != "" {
			leaked.Store(true)
		}
		started <- in.Task
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return in.Task + "-out", nil
	})
	if err != nil {
		t.Fatalf("dispatch tool: %v", err)
	}
	tools := []*llm.Tool{shell, dispatch}
	inner := &batchScriptLLM{calls: []llm.ToolCall{
		{ID: "call-shell", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "approval_shell", Arguments: `{}`}},
		dispatchCall("call-a", "a"),
		dispatchCall("call-b", "b"),
	}}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, tools)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae.ActionID != "act-1" {
		t.Fatalf("expected the shell gate, got %T %v", err, err)
	}
	if len(started) != 0 {
		t.Fatalf("a dispatch started before the gate ahead of it was answered")
	}

	resumeCtx := toolpkg.WithApprovedActionID(context.Background(), "act-1")
	resumeCtx = toolpkg.WithToolApprovalResume(resumeCtx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	done := make(chan error, 1)
	go func() {
		_, err := wrapped.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, tools)
		done <- err
	}()
	awaitStarted(t, started, 2, "the dispatches behind the approved call ran one after another")
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume did not finish")
	}
	if shellRuns != 2 {
		t.Fatalf("shell runs=%d want 2 (gated, then approved)", shellRuns)
	}
	if leaked.Load() {
		t.Fatal("the approval granted to the shell call reached a dispatch")
	}
}

// Two gates raised in one concurrent segment: the turn stops on the first in
// call order — the call a resume replays first — whichever finished first,
// and the other is withdrawn and asked again on the replay.
func TestToolOrchestrationConcurrentGatesStopOnTheFirstAndWithdrawTheRest(t *testing.T) {
	st := newApprovalState(t, true)
	dispatch, err := llm.NewTool("subagent_run", "dispatch", func(ctx context.Context, in *dispatchInput) (string, error) {
		id := "act-" + in.Task
		if toolpkg.ApprovedActionIDFromContext(ctx) == id {
			return in.Task + "-out", nil
		}
		if in.Task == "a" {
			time.Sleep(30 * time.Millisecond)
		}
		return "", &toolpkg.RequiresActionError{ActionID: id, ActionKind: "shell", ToolName: "shell", ToolInput: map[string]any{}}
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	inner := &batchScriptLLM{calls: []llm.ToolCall{dispatchCall("call-a", "a"), dispatchCall("call-b", "b")}}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	var withdrawn []string
	wrapped.(*toolOrchestrationLLM).withdrawGate = func(err error) {
		var rae *toolpkg.RequiresActionError
		if errors.As(err, &rae) {
			withdrawn = append(withdrawn, rae.ActionID)
		}
	}
	tools := []*llm.Tool{dispatch}

	_, err = wrapped.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, tools)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae.ActionID != "act-a" {
		t.Fatalf("expected the first gate in call order, got %T %v", err, err)
	}
	if len(withdrawn) != 1 || withdrawn[0] != "act-b" {
		t.Fatalf("withdrawn=%v want [act-b]", withdrawn)
	}

	resumeCtx := toolpkg.WithApprovedActionID(context.Background(), "act-a")
	resumeCtx = toolpkg.WithToolApprovalResume(resumeCtx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	_, err = wrapped.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, tools)
	var again *toolpkg.RequiresActionError
	if !errors.As(err, &again) || again.ActionID != "act-b" {
		t.Fatalf("expected the withdrawn gate to be asked again, got %T %v", err, err)
	}
}

// netDropReasoningLLM streams a reasoning block, then dies on a transport
// error on the first attempt; the retry streams its own reasoning and answers.
type netDropReasoningLLM struct{ calls int }

func (m *netDropReasoningLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	if m.calls == 1 {
		if sink != nil && sink.OnReasoningDelta != nil {
			sink.OnReasoningDelta("dead attempt thought")
		}
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
	}
	if sink != nil && sink.OnReasoningDelta != nil {
		sink.OnReasoningDelta("live attempt thought")
		sink.OnReasoningDone()
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	return &llm.Result{Message: &msg}, nil
}

// TestTransportRetryDropsBufferedReasoningFromTheTranscript pins the discard
// half of the network retry: the dead attempt's buffered reasoning never lands
// in the transcript, and the retried attempt's block lands on its own row,
// not glued onto the dead one's half-thought.
func TestTransportRetryDropsBufferedReasoningFromTheTranscript(t *testing.T) {
	ctx := context.Background()
	const sid = "netdrop-reasoning"
	store, runID := newProgressStore(t, sid)

	st := toolpkg.NewState(t.TempDir())
	var surfaceNotes []llm.TransportRetry
	base := &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { surfaceNotes = append(surfaceNotes, tr) },
	}

	// The mounted order: orchestration outside, network retry inside, exactly
	// as Runner.Load builds the product chain.
	inner := wrapNetworkRetryLLM(&netDropReasoningLLM{}, 3, 0)
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		base,
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer" {
		t.Fatalf("result = %+v, want the retried attempt's answer", res)
	}

	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	var reasoningRows []string
	for _, row := range rows {
		if row.Role == "reasoning" {
			reasoningRows = append(reasoningRows, row.Content)
		}
	}
	// The persistence contract: the dead attempt's in-flight reasoning was
	// dropped, never written, and the retried attempt's block lands as its
	// own row — the screen, the transcript and the record all say the same
	// thing.
	if len(reasoningRows) != 1 || !strings.Contains(reasoningRows[0], "live attempt") {
		t.Fatalf("reasoning rows = %v, want only the live attempt's", reasoningRows)
	}
	if len(surfaceNotes) != 2 || surfaceNotes[0].Retry != 1 || surfaceNotes[0].Total != 3 || surfaceNotes[0].Cleared {
		t.Fatalf("surface notifications = %+v, want the chained retry 1/3 then its cleared notice", surfaceNotes)
	}
	if !surfaceNotes[1].Cleared {
		t.Fatalf("surface notifications = %+v, want the cleared notice", surfaceNotes)
	}
}

// netDropEveryReasoningLLM streams a reasoning block and then dies on a
// transport error on every attempt: the retry loop runs to exhaustion, and
// the final dead attempt only ever gets the deferred Cleared notice.
type netDropEveryReasoningLLM struct{ calls int }

func (m *netDropEveryReasoningLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	if sink != nil && sink.OnReasoningDelta != nil {
		sink.OnReasoningDelta(fmt.Sprintf("attempt %d thought", m.calls))
	}
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
}

// TestExhaustedRetriesDropTheFinalAttemptsReasoning pins the Cleared half of
// the discard: after the last announcement the final attempt streams and dies
// with no further non-Cleared notice — only the deferred Cleared follows — so
// that notice must drop the in-flight reasoning too, or exhaustion would
// persist the dead attempt's half-thought.
func TestExhaustedRetriesDropTheFinalAttemptsReasoning(t *testing.T) {
	ctx := context.Background()
	const sid = "netdrop-exhausted"
	store, runID := newProgressStore(t, sid)

	st := toolpkg.NewState(t.TempDir())
	var surfaceNotes []llm.TransportRetry
	base := &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { surfaceNotes = append(surfaceNotes, tr) },
	}

	// The mounted order: orchestration outside, network retry inside, exactly
	// as Runner.Load builds the product chain. Two retries, three attempts.
	inner := wrapNetworkRetryLLM(&netDropEveryReasoningLLM{}, 2, 0)
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		base,
	)
	_, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("execute must fail once the retries are exhausted")
	}
	if got, want := err.Error(), "network error, gave up after 2 retries:"; !strings.HasPrefix(got, want) {
		t.Fatalf("execute error = %q, want the exhaustion sentence", got)
	}

	// The streaming exhaustion sequence (plan 123's decision table): every
	// retry's Cleared fires at the retried attempt's first token
	// (stream_retry.go's sink wrapper), the final streaming attempt dies
	// unannounced — then the withdraw notification that precedes the
	// non-streaming fallback attempt is what lets the wrapped sink drop the
	// final attempt's in-flight reasoning.
	if len(surfaceNotes) != 5 || surfaceNotes[0].Retry != 1 || surfaceNotes[0].Cleared ||
		!surfaceNotes[1].Cleared || surfaceNotes[1].Retry != 1 ||
		surfaceNotes[2].Retry != 2 || surfaceNotes[2].Cleared ||
		!surfaceNotes[3].Cleared || surfaceNotes[3].Retry != 2 ||
		!surfaceNotes[4].Cleared || surfaceNotes[4].Total != 2 {
		t.Fatalf("surface notifications = %+v, want retry, cleared, retry, cleared, withdraw cleared", surfaceNotes)
	}

	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	for _, row := range rows {
		if row.Role == "reasoning" {
			t.Fatalf("a dead attempt's in-flight reasoning persisted: %+v", row)
		}
	}
}

// netDropSilentLLM dies on a transport error before producing a single byte
// on every attempt: no token ever fires a retry's Cleared early, so the
// deferred clearPending at the loop's return is the ONLY Cleared — and the
// only notice of any kind after the final death.
type netDropSilentLLM struct{}

func (m *netDropSilentLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
}

// TestExhaustedSilentRetriesAnnounceTheDeathWithCleared pins the zero-output
// exhaustion shape the wrapped sink must survive: notify, notify, then one
// deferred Cleared, and never a non-Cleared notice for the final attempt.
func TestExhaustedSilentRetriesAnnounceTheDeathWithCleared(t *testing.T) {
	ctx := context.Background()
	const sid = "netdrop-exhausted-silent"
	store, runID := newProgressStore(t, sid)

	st := toolpkg.NewState(t.TempDir())
	var surfaceNotes []llm.TransportRetry
	base := &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { surfaceNotes = append(surfaceNotes, tr) },
	}

	inner := wrapNetworkRetryLLM(&netDropSilentLLM{}, 2, 0)
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		base,
	)
	_, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("execute must fail once the retries are exhausted")
	}

	// The zero-output exhaustion shape under plan 123's decision table: two
	// live retry notices, the pending retry's Cleared, then the withdraw
	// notification before the non-streaming fallback attempt — and never a
	// non-Cleared notice for the final attempt.
	if len(surfaceNotes) != 4 || surfaceNotes[0].Retry != 1 || surfaceNotes[0].Cleared ||
		surfaceNotes[1].Retry != 2 || surfaceNotes[1].Cleared ||
		!surfaceNotes[2].Cleared || surfaceNotes[2].Retry != 2 ||
		!surfaceNotes[3].Cleared {
		t.Fatalf("surface notifications = %+v, want retry, retry, cleared, withdraw cleared", surfaceNotes)
	}

	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %+v, want none — a zero-output death persists nothing", rows)
	}
}

// netDropAnswerLLM streams answer text, then dies on a transport error on the
// first attempt; the retry streams its own answer and returns it.
type netDropAnswerLLM struct{ calls int }

func (m *netDropAnswerLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	if m.calls == 1 {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta("dead words")
		}
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
	}
	if sink != nil && sink.OnDelta != nil {
		sink.OnDelta("answer")
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	return &llm.Result{Message: &msg}, nil
}

// TestTransportRetryPersistsNoInterruptedAnswer pins the discard half of the
// network retry for answer text: the dead attempt's half-streamed words never
// land in the transcript — only the retried attempt's whole answer does.
func TestTransportRetryPersistsNoInterruptedAnswer(t *testing.T) {
	ctx := context.Background()
	const sid = "netdrop-answer"
	store, runID := newProgressStore(t, sid)

	st := toolpkg.NewState(t.TempDir())
	var deltas []string
	base := &llm.StreamSink{
		OnDelta:          func(text string) { deltas = append(deltas, text) },
		OnTransportRetry: func(tr llm.TransportRetry) {},
	}

	// The mounted order: orchestration outside, network retry inside, exactly
	// as Runner.Load builds the product chain.
	inner := wrapNetworkRetryLLM(&netDropAnswerLLM{}, 3, 0)
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		base,
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer" {
		t.Fatalf("result = %+v, want the retried attempt's answer", res)
	}
	if strings.Join(deltas, "") != "dead wordsanswer" {
		t.Fatalf("streamed deltas = %q, want both attempts' words on the wire", strings.Join(deltas, ""))
	}

	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	for _, row := range rows {
		if row.Role == "assistant" && strings.Contains(row.Content, "dead words") {
			t.Fatalf("the interrupted half answer persisted: %+v", row)
		}
	}
	sawAnswer := false
	for _, row := range rows {
		if row.Role == "assistant" && strings.Contains(row.Content, "answer") {
			sawAnswer = true
		}
	}
	if !sawAnswer {
		t.Fatalf("rows = %v, want the retried attempt's answer persisted", rows)
	}
}

// ---- plan 121: a queued steer preempts the tool calls a turn has not started ----

// preemptToolCall is one scripted tool call of the preempt fixture.
func preemptToolCall(id, name string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: `{}`}}
}

// preemptScriptedLLM answers its first request with the given tool calls and
// records every request it receives.
type preemptScriptedLLM struct {
	mu       sync.Mutex
	requests [][]llm.Message
	calls    []llm.ToolCall
	answer   string
}

func (m *preemptScriptedLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.requests = append(m.requests, append([]llm.Message(nil), messages...))
	n := len(m.requests)
	m.mu.Unlock()
	if n == 1 {
		msg := llm.AssistantMessage(nil, m.calls...)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.answer)})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// request returns the nth request the model received.
func (m *preemptScriptedLLM) request(t *testing.T, n int) []llm.Message {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requests) < n {
		t.Fatalf("model requests = %d, want at least %d", len(m.requests), n)
	}
	return m.requests[n-1]
}

// preemptSerialTool builds a tool the orchestration runs one call at a time
// (it is not concurrency-safe), together with the counter of its executions.
func preemptSerialTool(t *testing.T, name string, fn func(ctx context.Context, call int) (string, error)) (*llm.Tool, *int32) {
	t.Helper()
	var calls int32
	tool, err := llm.NewTool(name, "test tool", func(ctx context.Context, _ *struct{}) (string, error) {
		n := int(atomic.AddInt32(&calls, 1))
		return fn(ctx, n)
	})
	if err != nil {
		t.Fatalf("new tool %s: %v", name, err)
	}
	return tool, &calls
}

// toolResultMessages picks the tool results out of one model request.
func toolResultMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == llm.RoleTool {
			out = append(out, msg)
		}
	}
	return out
}

// A steer queued while the first of three serial calls runs takes the turn at
// the next call boundary: the two calls that have not started are answered
// "not run" for the model, and the steer rides on the next request.
func TestQueuedSteerPreemptsUnstartedSerialCalls(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_note"})

	rt := NewTurnInputRuntime()
	tool, calls := preemptSerialTool(t, "write_note", func(context.Context, int) (string, error) {
		// The user queues a message while this call is running.
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
		return "wrote", nil
	})
	inner := &preemptScriptedLLM{
		calls: []llm.ToolCall{
			preemptToolCall("call-1", "write_note"),
			preemptToolCall("call-2", "write_note"),
			preemptToolCall("call-3", "write_note"),
		},
		answer: "steer received",
	}
	ctx := WithTurnInputRuntime(context.Background(), rt)
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "steer received" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("tool executions = %d, want 1 (the steer takes the turn at the next call boundary)", got)
	}
	second := inner.request(t, 2)
	results := toolResultMessages(second)
	if len(results) != 3 {
		t.Fatalf("tool results = %d, want 3: %#v", len(results), second)
	}
	if got := results[0].TextContent(); got != "wrote" {
		t.Fatalf("first tool result = %q, want the call that ran", got)
	}
	for i, result := range results[1:] {
		if got := result.TextContent(); got != steerPreemptedResultText {
			t.Fatalf("tool result %d = %q, want the not-run answer", i+2, got)
		}
	}
	last := second[len(second)-1]
	if last.Role != llm.RoleUser || last.TextContent() != "stop and say hi" {
		t.Fatalf("last message = role %q content %q, want the steered user message", last.Role, last.TextContent())
	}
}

// A steer already queued when the batch starts stops every call of it: not one
// tool runs, and all of them are answered "not run".
func TestSteerQueuedBeforeTheBatchSkipsEveryCall(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_note"})

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
	tool, calls := preemptSerialTool(t, "write_note", func(context.Context, int) (string, error) {
		return "wrote", nil
	})
	inner := &preemptScriptedLLM{
		calls: []llm.ToolCall{
			preemptToolCall("call-1", "write_note"),
			preemptToolCall("call-2", "write_note"),
			preemptToolCall("call-3", "write_note"),
		},
		answer: "steer received",
	}
	ctx := WithTurnInputRuntime(context.Background(), rt)
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "steer received" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("tool executions = %d, want 0 (a queued steer stops the batch before it starts)", got)
	}
	second := inner.request(t, 2)
	results := toolResultMessages(second)
	if len(results) != 3 {
		t.Fatalf("tool results = %d, want 3: %#v", len(results), second)
	}
	for i, result := range results {
		if got := result.TextContent(); got != steerPreemptedResultText {
			t.Fatalf("tool result %d = %q, want the not-run answer", i+1, got)
		}
	}
	last := second[len(second)-1]
	if last.Role != llm.RoleUser || last.TextContent() != "stop and say hi" {
		t.Fatalf("last message = role %q content %q, want the steered user message", last.Role, last.TextContent())
	}
}

// The group that is already running is not interrupted: both of its calls
// finish, and only the call behind it is skipped.
func TestQueuedSteerLetsTheRunningParallelGroupFinish(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_a", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "read_b", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "write_note"})

	rt := NewTurnInputRuntime()
	bothRunning := make(chan struct{})
	release := make(chan struct{})
	var running int32
	var once sync.Once
	readTool := func(name string) *llm.Tool {
		tool, err := llm.NewTool(name, "read", func(ctx context.Context, _ *struct{}) (string, error) {
			if atomic.AddInt32(&running, 1) == 2 {
				once.Do(func() { close(bothRunning) })
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return name + " done", nil
		})
		if err != nil {
			t.Fatalf("new tool %s: %v", name, err)
		}
		return tool
	}
	// The steer is queued while the parallel group is still running, so the
	// group finishes and only the call behind it is skipped.
	go func() {
		<-bothRunning
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
		close(release)
	}()

	noteTool, calls := preemptSerialTool(t, "write_note", func(context.Context, int) (string, error) {
		return "wrote", nil
	})
	inner := &preemptScriptedLLM{
		calls: []llm.ToolCall{
			preemptToolCall("call-a", "read_a"),
			preemptToolCall("call-b", "read_b"),
			preemptToolCall("call-note", "write_note"),
		},
		answer: "steer received",
	}
	ctx := WithTurnInputRuntime(context.Background(), rt)
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{readTool("read_a"), readTool("read_b"), noteTool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "steer received" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if got := atomic.LoadInt32(&running); got != 2 {
		t.Fatalf("parallel group executions = %d, want 2 (a running group is not interrupted)", got)
	}
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("tool executions = %d, want 0 (the call behind the running group is skipped)", got)
	}
	second := inner.request(t, 2)
	results := toolResultMessages(second)
	if len(results) != 3 {
		t.Fatalf("tool results = %d, want 3: %#v", len(results), second)
	}
	if got := results[0].TextContent(); got != "read_a done" {
		t.Fatalf("first tool result = %q, want the call that ran", got)
	}
	if got := results[1].TextContent(); got != "read_b done" {
		t.Fatalf("second tool result = %q, want the call that ran", got)
	}
	if got := results[2].TextContent(); got != steerPreemptedResultText {
		t.Fatalf("third tool result = %q, want the not-run answer", got)
	}
}

// A cancelled run keeps its own behaviour: the call it started settles as it
// was, no call is answered "not run" — the steer queued meanwhile did not take
// the turn, the cancellation ended it — and nothing behind that call starts on
// the dead turn. A tool that never reads its context, like this one, would
// otherwise still act after the user pressed Esc.
func TestCancelledRunDoesNotPreempt(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_note"})

	rt := NewTurnInputRuntime()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tool, calls := preemptSerialTool(t, "write_note", func(context.Context, int) (string, error) {
		// The user queues a message and the run is cancelled while this call
		// runs: a cancelled turn settles its own calls, it does not preempt.
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
		cancel()
		return "wrote", nil
	})
	inner := &preemptScriptedLLM{
		calls: []llm.ToolCall{
			preemptToolCall("call-1", "write_note"),
			preemptToolCall("call-2", "write_note"),
			preemptToolCall("call-3", "write_note"),
		},
		answer: "steer received",
	}
	runCtx := WithTurnInputRuntime(ctx, rt)
	if _, err := wrapToolOrchestrationLLM(inner, st).Execute(
		runCtx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{tool},
	); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("tool executions = %d, want 1 (a cancelled run starts nothing more)", got)
	}
	for i, request := range inner.requests {
		for _, msg := range request {
			if msg.Role == llm.RoleTool && msg.TextContent() == steerPreemptedResultText {
				t.Fatalf("request %d carries a not-run result: %#v", i+1, request)
			}
		}
	}
	results := toolResultMessages(inner.request(t, 2))
	if len(results) != 3 {
		t.Fatalf("tool results = %d, want 3: %#v", len(results), results)
	}
	if got := results[0].TextContent(); got != "wrote" {
		t.Fatalf("first tool result = %q, want the call that ran", got)
	}
	for i, result := range results[1:] {
		if got := result.TextContent(); got != cancelledBeforeStartResultText {
			t.Fatalf("tool result %d = %q, want the not-started answer", i+2, got)
		}
		if facts := displayFactsOf(result.ToolDisplay); result.ToolDisplay == nil || facts.Status != "not_run" || facts.Reason != toolpkg.CardReasonCancelledBeforeStart {
			t.Fatalf("tool result %d display = %#v, want the cancelled-before-start not-run facts no surface draws", i+2, result.ToolDisplay)
		}
	}
}

// A call that was skipped never ran, so it cannot stop the turn: the stop tool
// is answered "not run" and the model is asked again.
func TestNotRunResultNeverStopsTheTurn(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "stop_tool"})

	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
	tool, calls := preemptSerialTool(t, "stop_tool", func(context.Context, int) (string, error) {
		return "stopped", nil
	})
	inner := &preemptScriptedLLM{
		calls:  []llm.ToolCall{preemptToolCall("call-stop", "stop_tool")},
		answer: "steer received",
	}
	ctx := WithTurnInputRuntime(context.Background(), rt)
	ctx = context.WithValue(ctx, stopAfterToolResultKey{}, "stop_tool")
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "steer received" {
		t.Fatalf("unexpected result: %#v", res)
	}
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("tool executions = %d, want 0 (the steer took the turn first)", got)
	}
	inner.mu.Lock()
	requests := len(inner.requests)
	inner.mu.Unlock()
	if requests != 2 {
		t.Fatalf("model requests = %d, want 2 (a skipped call does not stop the turn)", requests)
	}
}

// The skipped call's row carries the drop key, so every surface's replay
// projection drops the row whole.
func TestNotRunResultPersistsTheDropKey(t *testing.T) {
	const sid = "steer-preempted"
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "write_note"})

	rt := NewTurnInputRuntime()
	tool, _ := preemptSerialTool(t, "write_note", func(context.Context, int) (string, error) {
		rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop and say hi")})
		return "wrote", nil
	})
	inner := &preemptScriptedLLM{
		calls: []llm.ToolCall{
			preemptToolCall("call-1", "write_note"),
			preemptToolCall("call-2", "write_note"),
			preemptToolCall("call-3", "write_note"),
		},
		answer: "steer received",
	}
	base := context.Background()
	ctx := llm.WithAgentSessionID(toolpkg.WithRunID(base, runID), sid)
	ctx = WithTurnInputRuntime(ctx, rt)
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	if _, err := w.Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("run the notes"))},
		[]*llm.Tool{tool},
	); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	dropped := 0
	for _, row := range rows {
		if row.Role != "tool" || row.Content != steerPreemptedResultText {
			continue
		}
		dropped++
		display, ok := state.ParseToolDisplayPart(row.PartsJSON)
		if !ok {
			t.Fatalf("the skipped call's row carries no display: %q", row.PartsJSON)
		}
		if facts, ok := toolpkg.ParseCardFacts([]byte(display.FactsJSON)); !ok || facts.Status != "not_run" || facts.Reason != toolpkg.CardReasonSteerPreempted {
			t.Fatalf("display facts = %q, want the steer-preempted not-run facts", display.FactsJSON)
		}
	}
	if dropped != 2 {
		t.Fatalf("dropped tool rows = %d, want 2", dropped)
	}
}

// streamFailLLM scripts one attempt per Execute call against the sink the
// mounted chain hands it, recording what each attempt's context carried.
type streamFailLLM struct {
	attempts []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error)
	calls    int
	// per call: the messages the model was handed, and whether the request
	// was switched to non-streaming.
	received      [][]llm.Message
	nonStreaming  []bool
	nonStreamingC int
}

func (m *streamFailLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	call := m.calls
	m.calls++
	m.received = append(m.received, append([]llm.Message(nil), messages...))
	if llm.NonStreamingRequestFrom(ctx) {
		m.nonStreaming = append(m.nonStreaming, true)
		m.nonStreamingC++
	} else {
		m.nonStreaming = append(m.nonStreaming, false)
	}
	if call >= len(m.attempts) {
		return nil, fmt.Errorf("script exhausted at call %d", call+1)
	}
	return m.attempts[call](ctx, llm.StreamSinkFrom(ctx))
}

// runStreamFailure mounts the product chain around a scripted model —
// orchestration outside, the stream-failure retry inside — over a recording
// foreground sink, and runs one turn.
func runStreamFailure(t *testing.T, sid string, attempts ...func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error)) (*llm.Result, error, *streamFailLLM, []llm.ResponseNotice, *state.SessionStore) {
	t.Helper()
	return runStreamFailureWithMax(t, sid, 3, attempts...)
}

func runStreamFailureWithMax(t *testing.T, sid string, maxRetries int, attempts ...func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error)) (*llm.Result, error, *streamFailLLM, []llm.ResponseNotice, *state.SessionStore) {
	t.Helper()
	ctx := context.Background()
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	var notices []llm.ResponseNotice
	var retryNotes []llm.TransportRetry
	var streamedText []string
	base := &llm.StreamSink{
		OnDelta:          func(s string) { streamedText = append(streamedText, s) },
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(llm.ToolCall) {},
		OnMessageStop:    func() {},
		OnTransportRetry: func(tr llm.TransportRetry) { retryNotes = append(retryNotes, tr) },
		OnResponseNotice: func(n llm.ResponseNotice) { notices = append(notices, n) },
	}
	inner := &streamFailLLM{attempts: attempts}
	w := wrapToolOrchestrationLLMWithProgress(wrapNetworkRetryLLM(inner, maxRetries, 0), st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid),
		base,
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	return res, err, inner, notices, store
}

func connDropErr() error {
	return &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
}

// Thinking turned into answer text, then the connection dropped: the answer
// that happened ends the turn — no resend, and the unfinished words never
// reach the transcript.
func TestStreamFailureAfterThinkingAndTextEndsTurnWithoutResend(t *testing.T) {
	res, err, inner, _, store := runStreamFailure(t, "streamfail-thinking-text", func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		sink.OnReasoningDelta("thinking about it")
		sink.OnDelta("partial answer that never")
		return nil, connDropErr()
	})
	if err == nil || err.Error() != "Connection lost mid-response. The response above may be incomplete." {
		t.Fatalf("turn error = %v, want the mid-response sentence", err)
	}
	if inner.calls != 1 {
		t.Fatalf("model calls = %d, want 1 (no resend after output)", inner.calls)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-thinking-text", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	for _, row := range rows {
		if strings.Contains(row.Content, "partial answer that never") {
			t.Fatalf("the unfinished answer reached the transcript: %+v", row)
		}
	}
}

// Only answer text was streaming when the connection dropped: the request is
// re-sent whole, and the second attempt's answer is the turn's.
func TestStreamFailureWithOnlyTextIsResent(t *testing.T) {
	res, err, inner, _, _ := runStreamFailure(t, "streamfail-text-only",
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("partial an")
			return nil, connDropErr()
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Worked for the resend")})
			return &llm.Result{Message: &msg}, nil
		},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "Worked for the resend" {
		t.Fatalf("result = %+v, want the resent attempt's answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want 2 (dropped + re-sent)", inner.calls)
	}
}

// A tool call whose arguments completed before the drop runs as usual and the
// loop asks the model again — with the completed exchange in the session and
// one incomplete notice in the conversation.
func TestStreamFailureAfterCompletedToolCallRunsItAndContinues(t *testing.T) {
	ctx := context.Background()
	const sid = "streamfail-tool-call"
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_stream_fail"})
	toolRuns := 0
	probe, err := llm.NewTool("probe_stream_fail", "records its run", func(context.Context, *struct{}) (string, error) {
		toolRuns++
		return "probe ok", nil
	})
	if err != nil {
		t.Fatalf("probe tool: %v", err)
	}
	var notices []llm.ResponseNotice
	base := &llm.StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(llm.ToolCall) {},
		OnMessageStop:    func() {},
		OnResponseNotice: func(n llm.ResponseNotice) { notices = append(notices, n) },
	}
	call := llm.ToolCall{ID: "call_fail_1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe_stream_fail", Arguments: "{}"}}
	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("running the probe")
			sink.OnTextBlockDone()
			sink.OnToolCallReady(call)
			return nil, connDropErr()
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("after the tool")})
			return &llm.Result{Message: &msg}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(wrapNetworkRetryLLM(inner, 3, 0), st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid), base)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "after the tool" {
		t.Fatalf("result = %+v, want the follow-up answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want 2 (finished call + follow-up)", inner.calls)
	}
	if toolRuns != 1 {
		t.Fatalf("tool runs = %d, want exactly 1", toolRuns)
	}
	second := inner.received[1]
	var sawAssistantCall, sawToolResult bool
	for _, msg := range second {
		if msg.Role == llm.RoleAssistant && strings.Contains(msg.TextContent(), "running the probe") && len(msg.ToolCalls) == 1 && msg.ToolCalls[0].ID == call.ID {
			sawAssistantCall = true
		}
		if msg.Role == llm.RoleTool {
			sawToolResult = true
		}
	}
	if !sawAssistantCall || !sawToolResult {
		t.Fatalf("second model call = %+v, want the completed exchange (assistant text+call, tool result)", second)
	}
	if len(notices) != 1 || notices[0].Kind != llm.ResponseNoticeIncomplete ||
		notices[0].Text != "Connection lost mid-response. The response above may be incomplete." {
		t.Fatalf("notices = %+v, want one incomplete notice", notices)
	}
}

// Only thinking finished, three times in a row: the first two resends
// withdraw their finished thinking rows, the third finishes the turn with the
// no-response sentence — and only the last attempt's block is left on disk.
// Only thinking finished, every time: two silent resends, then the budget's
// three announced retries, each withdrawing the dead attempt's thinking rows;
// only after 3/3 does the turn end with the no-response sentence, keeping the
// final attempt's thinking alone.
func TestThinkingOnlyFailureRetriesUntilTheCapWithdrawingThinkingThenEnds(t *testing.T) {
	attempt := func(n int) func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		return func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnReasoningDelta(fmt.Sprintf("thinking #%d", n))
			sink.OnReasoningDone()
			return nil, connDropErr()
		}
	}
	res, err, inner, _, store := runStreamFailure(t, "streamfail-thinking-only",
		attempt(1), attempt(2), attempt(3), attempt(4), attempt(5), attempt(6))
	if err == nil || err.Error() != "Connection lost before a response was produced. Try again." {
		t.Fatalf("turn error = %v, want the no-response sentence", err)
	}
	if inner.calls != 6 {
		t.Fatalf("model calls = %d, want 1 + 2 silent resends + 3 announced retries", inner.calls)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-thinking-only", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	var reasoning []string
	for _, row := range rows {
		if row.Role == "reasoning" {
			reasoning = append(reasoning, row.Content)
		}
	}
	if len(reasoning) != 1 || !strings.Contains(reasoning[0], "thinking #6") {
		t.Fatalf("reasoning rows = %v, want only the final attempt's", reasoning)
	}
}

// A stalled stream that had already finished a block finishes from it, with
// the stall sentence.
func TestStalledStreamUsesTheStallSentence(t *testing.T) {
	_, err, inner, _, _ := runStreamFailure(t, "streamfail-stalled", func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		sink.OnDelta("the answer that had finished")
		sink.OnTextBlockDone()
		return nil, &llm.StreamStallError{After: time.Second}
	})
	if err == nil || err.Error() != "The response stopped arriving. The response above may be incomplete." {
		t.Fatalf("turn error = %v, want the stall sentence", err)
	}
	if inner.calls != 1 {
		t.Fatalf("model calls = %d, want 1 (no resend after output)", inner.calls)
	}
}

// A server error after a finished text block but before any tool call is ready
// also spends the network retry budget rather than keeping the fragment.
func TestServerErrorAfterSealedTextRetriesOnNetworkBudget(t *testing.T) {
	res, err, inner, _, store := runStreamFailure(t, "streamfail-server-error",
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("the partial answer")
			sink.OnTextBlockDone()
			return nil, &llm.APIError{StatusCode: 0, Type: "api_error", Message: "provider exploded"}
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("the whole answer")})
			return &llm.Result{Message: &msg}, nil
		},
	)
	if err != nil {
		t.Fatalf("execute: %v, want retry recovery", err)
	}
	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want 2", inner.calls)
	}
	if res == nil || res.Message.TextContent() != "the whole answer" {
		t.Fatalf("result = %+v, want the retried answer", res)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-server-error", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	for _, row := range rows {
		if row.Role == llm.RoleAssistant && strings.Contains(row.Content, "the partial answer") {
			t.Fatalf("the withdrawn fragment reached the transcript: %+v", row)
		}
	}
}

// A mid-response server error (the one that used to end the turn with
// "Server error mid-response. The response above may be incomplete.") retries
// on the network budget: the dead attempt's partial text and finished reasoning
// rows leave the transcript, and only the recovered answer is persisted.
func TestServerMidResponseRetriesOnNetworkBudgetInTurn(t *testing.T) {
	res, err, inner, notices, store := runStreamFailure(t, "streamfail-server-budget-retry",
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnReasoningDelta("dead thought")
			sink.OnReasoningDone()
			sink.OnDelta("dead partial answer")
			return nil, &llm.APIError{StatusCode: 0, Type: "api_error", Message: "provider exploded"}
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnReasoningDelta("live thought")
			sink.OnReasoningDone()
			sink.OnDelta("full answer")
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("full answer")})
			return &llm.Result{Message: &msg}, nil
		},
	)
	if err != nil {
		t.Fatalf("execute: %v, want network budget recovery", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the recovered answer", res)
	}
	if inner.calls != 2 || inner.nonStreamingC != 0 {
		t.Fatalf("calls = %d nonStreaming = %d, want 2 streaming calls", inner.calls, inner.nonStreamingC)
	}
	if len(notices) != 0 {
		t.Fatalf("notices = %+v, want no incomplete notice for a recovered response", notices)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-server-budget-retry", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	var reasoning []string
	for _, row := range rows {
		if strings.Contains(row.Content, "dead partial answer") {
			t.Fatalf("dead attempt's partial answer reached transcript: %+v", row)
		}
		if row.Role == "reasoning" {
			reasoning = append(reasoning, row.Content)
		}
	}
	if len(reasoning) != 1 || !strings.Contains(reasoning[0], "live thought") {
		t.Fatalf("reasoning rows = %v, want only the recovered attempt's thought", reasoning)
	}
}

// When the provider keeps failing mid-response, the turn spends exactly
// network_retry_max announced retries and ends on the standard network give-up
// error — never on "Server error mid-response" — leaving no dead partial rows.
func TestServerMidResponseBudgetExhaustionEndsAsNetworkGiveUp(t *testing.T) {
	fail := func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		sink.OnReasoningDelta("dead thought")
		sink.OnReasoningDone()
		sink.OnDelta("dead partial")
		sink.OnTextBlockDone()
		return nil, &llm.APIError{StatusCode: 502, Message: "bad gateway"}
	}
	res, err, inner, notices, store := runStreamFailureWithMax(t, "streamfail-server-budget-cap", 2, fail, fail, fail)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("turn error = %v, want network error gave up after 2 retries", err)
	}
	if strings.Contains(err.Error(), "Server error mid-response") {
		t.Fatalf("turn error still surfaced the mid-response sentence: %v", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil on budget exhaustion", res)
	}
	if inner.calls != 3 || inner.nonStreamingC != 0 {
		t.Fatalf("calls = %d nonStreaming = %d, want 1 + 2 retries and no silent fallback", inner.calls, inner.nonStreamingC)
	}
	if len(notices) != 0 {
		t.Fatalf("notices = %+v, want no incomplete notice on budget exhaustion", notices)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-server-budget-cap", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	for _, row := range rows {
		if row.Role == "reasoning" || strings.Contains(row.Content, "dead partial") || strings.Contains(row.Content, "dead thought") {
			t.Fatalf("dead attempt's output reached transcript after give-up: %+v", row)
		}
	}
}

// A request-level rejection after output fails the turn with the provider's
// own error, but the completed text stays in the conversation.
func TestBadRequestAfterOutputFailsButKeepsTheText(t *testing.T) {
	bad := &llm.APIError{StatusCode: 400, Message: "unexpected role"}
	_, err, inner, _, store := runStreamFailure(t, "streamfail-bad-request", func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		sink.OnDelta("the answer that arrived")
		sink.OnTextBlockDone()
		return nil, bad
	})
	if !errors.Is(err, bad) {
		t.Fatalf("turn error = %v, want the original 400", err)
	}
	if inner.calls != 1 {
		t.Fatalf("model calls = %d, want 1", inner.calls)
	}
	rows, listErr := store.ListAllMessages(context.Background(), "streamfail-bad-request", 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	kept := false
	for _, row := range rows {
		if row.Role == llm.RoleAssistant && strings.Contains(row.Content, "the answer that arrived") {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("the completed text did not reach the transcript: %+v", rows)
	}
}

// Two truncations in a row hand the request to the non-streaming path, whose
// replayed answer completes the turn — with one streaming-fallback warning in
// the conversation.
func TestTruncatedTwiceFallsBackToNonStreaming(t *testing.T) {
	truncated := func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		sink.OnDelta("partial an")
		return nil, llm.ErrStreamTruncated
	}
	res, err, inner, notices, _ := runStreamFailure(t, "streamfail-truncated-twice",
		truncated, truncated,
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			if !llm.NonStreamingRequestFrom(ctx) {
				return nil, errors.New("the third attempt was not switched to non-streaming")
			}
			llm.ReplayToSink(sink, llm.ReplayedResponse{Text: []string{"after fallback"}, StopReason: "stop"})
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("after fallback")})
			return &llm.Result{Message: &msg}, nil
		},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "after fallback" {
		t.Fatalf("result = %+v, want the non-streaming attempt's answer", res)
	}
	if inner.calls != 3 || inner.nonStreamingC != 1 {
		t.Fatalf("model calls = %d non-streaming = %d, want 3 with the third non-streaming", inner.calls, inner.nonStreamingC)
	}
	fallbacks := 0
	for _, n := range notices {
		if n.Kind == llm.ResponseNoticeStreamingFallback {
			fallbacks++
		}
	}
	if fallbacks != 1 {
		t.Fatalf("streaming_fallback notices = %d, want exactly 1 (of %d notices)", fallbacks, len(notices))
	}
}

// gatedThenPlainLLM asks for a gated call and a plain call in one answer, the
// shape a refusal lands on: the gate parks the run before either call has a
// result, so a resume decides the first and owes the second an execution.
type gatedThenPlainLLM struct {
	mu       sync.Mutex
	calls    int
	sessions [][]llm.Message
}

func (m *gatedThenPlainLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.sessions = append(m.sessions, append([]llm.Message(nil), messages...))
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "plain", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer after the refusal")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func gatedThenPlainTools(t *testing.T) (*llm.Tool, *llm.Tool) {
	t.Helper()
	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "gated ok", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}
	plain, err := llm.NewTool("plain", "plain tool", func(context.Context, *struct{}) (string, error) {
		return "plain ran", nil
	})
	if err != nil {
		t.Fatalf("plain tool: %v", err)
	}
	return gated, plain
}

func gatedThenPlainState(t *testing.T) *toolpkg.State {
	t.Helper()
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "plain", ReadOnly: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	return st
}

func gatedThenPlainGate(t *testing.T, wrapped llm.LLM, gated, plain *llm.Tool) *toolpkg.RequiresActionError {
	t.Helper()
	_, err := wrapped.Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("run them"))},
		[]*llm.Tool{gated, plain},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	return rae
}

// A refusal with words refuses the asked-about call alone: the model reads
// the with-words sentence on that call, the call behind the gate still runs,
// and the turn continues to the model (plan 129).
func TestResumeDeniedWithWordsRunsTheOtherCalls(t *testing.T) {
	st := gatedThenPlainState(t)
	gated, plain := gatedThenPlainTools(t)
	inner := &gatedThenPlainLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	rae := gatedThenPlainGate(t, wrapped, gated, plain)

	ctx := toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session:      rae.SessionSnapshot,
		Denied:       true,
		DenyReason:   "use echo instead",
		DenyFeedback: "use echo instead",
	})
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated, plain}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want 2: the refusal continues the turn", inner.calls)
	}
	second := inner.sessions[1]
	results := toolResultMessages(second)
	if len(results) != 2 {
		t.Fatalf("tool results = %d, want 2: %#v", len(results), second)
	}
	if got := results[0].ToolCallID; got != "call-1" {
		t.Fatalf("first tool result id = %q, want the refused call-1", got)
	}
	if want := toolpkg.RejectionText(false, "use echo instead"); results[0].TextContent() != want {
		t.Fatalf("refused call-1 text = %q, want %q", results[0].TextContent(), want)
	}
	if got := results[1].ToolCallID; got != "call-2" {
		t.Fatalf("second tool result id = %q, want the replayed call-2", got)
	}
	if got := results[1].TextContent(); got != "plain ran" {
		t.Fatalf("replayed call-2 text = %q, want the executed result %q", got, "plain ran")
	}
}

// A refusal without words records the refusal and ends the turn: every still
// missing call is answered with the stop sentence, the calls behind the gate
// carry the hidden display and announce no step, and no model request is
// made — the resume returns ErrTurnStoppedByRejection instead (plan 129).
func TestResumeStoppedAnswersEveryCallAndEndsTheTurn(t *testing.T) {
	st := gatedThenPlainState(t)
	var mu sync.Mutex
	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		mu.Lock()
		steps = append(steps, evt)
		mu.Unlock()
	})
	gated, plain := gatedThenPlainTools(t)
	inner := &gatedThenPlainLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)
	rae := gatedThenPlainGate(t, wrapped, gated, plain)

	capture := NewPartialSessionCapture()
	res, rerr := wrapped.Execute(
		WithPartialSessionCapture(toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
			Session: rae.SessionSnapshot,
			Stopped: true,
		}), capture),
		[]llm.Message{llm.UserMessage(llm.Text("ignored"))},
		[]*llm.Tool{gated, plain},
	)
	if res != nil {
		t.Fatalf("resume result = %#v, want none: the turn ends without a model request", res)
	}
	if !errors.Is(rerr, ErrTurnStoppedByRejection) {
		t.Fatalf("resume err = %v, want ErrTurnStoppedByRejection", rerr)
	}
	if inner.calls != 1 {
		t.Fatalf("model calls = %d, want 1: the stopped resume asks the model nothing", inner.calls)
	}

	// The refusal's own record reached the step queue: one refused card for
	// the asked-about call, nothing for the rest.
	mu.Lock()
	deniedSteps := 0
	for _, evt := range steps {
		if evt.Denied {
			deniedSteps++
		}
	}
	mu.Unlock()
	if deniedSteps != 1 {
		t.Fatalf("denied steps = %d, want exactly the asked-about call's card", deniedSteps)
	}

	// The session the capture holds: the parked assistant row plus a result
	// for each of its calls — the first the stop sentence with the refused
	// call's own card, the second the same sentence under the hidden key, so
	// the assistant row is never left dangling.
	snap := capture.Snapshot()
	if len(snap) == 0 {
		t.Fatal("the stopped resume captured no session")
	}
	parked := -1
	for i := len(snap) - 1; i >= 0; i-- {
		if snap[i].Role == llm.RoleAssistant && len(snap[i].ToolCalls) > 0 {
			parked = i
			break
		}
	}
	if parked < 0 {
		t.Fatal("the parked assistant row is missing from the captured session")
	}
	stopped := snap[parked+1:]
	if len(stopped) != 2 {
		t.Fatalf("results behind the parked assistant = %d, want 2", len(stopped))
	}
	if stopped[0].ToolCallID != "call-1" || stopped[0].TextContent() != toolpkg.RejectedStopText {
		t.Fatalf("first stopped result = id %q text %q, want call-1 with the stop sentence", stopped[0].ToolCallID, stopped[0].TextContent())
	}
	if facts := displayFactsOf(stopped[0].ToolDisplay); stopped[0].ToolDisplay == nil || facts.Reason == toolpkg.CardReasonRejectionStopped {
		t.Fatalf("first stopped result display = %#v, want the refused call's own card", stopped[0].ToolDisplay)
	}
	if stopped[1].ToolCallID != "call-2" || stopped[1].TextContent() != toolpkg.RejectedStopText {
		t.Fatalf("second stopped result = id %q text %q, want call-2 with the stop sentence", stopped[1].ToolCallID, stopped[1].TextContent())
	}
	if facts := displayFactsOf(stopped[1].ToolDisplay); stopped[1].ToolDisplay == nil || facts.Status != "not_run" || facts.Reason != toolpkg.CardReasonRejectionStopped {
		t.Fatalf("second stopped result display = %#v, want the rejection-stopped not-run facts", stopped[1].ToolDisplay)
	}
}

// A subagent's own refusal without words keeps the subagent alive: the model
// reads the try-another-approach sentence, not the primary agent's stop
// sentence (plan 129).
func TestResumeDeniedSubagentWithoutWordsGetsDeniedText(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})

	gated, err := llm.NewTool("gated", "gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-1",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}

	inner := &approvalGatedSingleToolLLM{}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	_, err = wrapped.Execute(
		toolpkg.WithHookAgentID(context.Background(), "agent-7"),
		[]llm.Message{llm.UserMessage(llm.Text("hi"))},
		[]*llm.Tool{gated},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}

	ctx := toolpkg.WithHookAgentID(toolpkg.WithToolApprovalResume(context.Background(), &toolpkg.ToolApprovalResumeState{
		Session: rae.SessionSnapshot,
		Denied:  true,
	}), "agent-7")
	if _, rerr := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated}); rerr != nil {
		t.Fatalf("resume Execute err=%v", rerr)
	}

	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want 2: a subagent's refusal continues its run", inner.calls)
	}
	results := toolResultMessages(inner.sessions[1])
	if len(results) != 1 {
		t.Fatalf("tool results = %d, want 1", len(results))
	}
	if want := toolpkg.RejectionText(true, ""); results[0].TextContent() != want {
		t.Fatalf("subagent refusal text = %q, want %q", results[0].TextContent(), want)
	}
}

// ---- plan 127: the primary agent's approvals answered where the call is ----

// inlineHookLLM is a non-streaming scripted model for the in-place approval
// orchestration tests. Its counters are race-detector-clean because some of
// these tests poll the call count from the test goroutine while the model
// runs on another.
type inlineHookLLM struct {
	attempts []func(ctx context.Context) (*llm.Result, error)
	calls    atomic.Int32
	mu       sync.Mutex
	received [][]llm.Message
}

func (m *inlineHookLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	call := int(m.calls.Add(1)) - 1
	m.mu.Lock()
	m.received = append(m.received, append([]llm.Message(nil), messages...))
	m.mu.Unlock()
	if call >= len(m.attempts) {
		return nil, fmt.Errorf("script exhausted at call %d", call+1)
	}
	return m.attempts[call](ctx)
}

func (m *inlineHookLLM) callCount() int { return int(m.calls.Load()) }

func (m *inlineHookLLM) receivedMessages() [][]llm.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]llm.Message(nil), m.received...)
}

// inlineApprovalCtx builds the execution context the in-place tests run on:
// one run, one conversation, and the surface's inline approval hook.
func inlineApprovalCtx(sid, runID string, hook toolpkg.InlineApprovalHook) context.Context {
	base := llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid)
	if hook == nil {
		return base
	}
	return toolpkg.WithInlineApprovalHook(base, hook)
}

// approveHook answers every gate with the approved action id.
func approveHook() (toolpkg.InlineApprovalHook, *[]string) {
	var seen []string
	return func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		seen = append(seen, rae.ActionID)
		return toolpkg.WithApprovedActionID(ctx, rae.ActionID), nil
	}, &seen
}

// denyWithWordsHook answers every gate with a denial carrying the user's
// words, the shape turn.SubagentApprovalResumeContext builds.
func denyWithWordsHook(feedback string) toolpkg.InlineApprovalHook {
	return func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		return toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{
			Denied: true, DenyReason: feedback, DenyFeedback: feedback,
		}), nil
	}
}

// An approved in-place gate runs its call once, in place, and the turn keeps
// going: no RequiresActionError, a second model request happens.
func TestInPlaceApprovalRunsTheCallWithoutEndingTheTurn(t *testing.T) {
	const sid = "inline-approve"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st)
	hook, seen := approveHook()
	gated, runs := streamHookTool(t, st, "gated_a", func(context.Context) (string, error) { return "a ok", nil })
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "gated_a"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	res, err := w.Execute(inlineApprovalCtx(sid, "run-inline-approve", hook),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("result = %+v, want the follow-up answer", res)
	}
	if *runs != 1 {
		t.Fatalf("gated tool runs = %d, want exactly 1 (approved in place)", *runs)
	}
	if inner.callCount() != 2 {
		t.Fatalf("model calls = %d, want 2", inner.callCount())
	}
	if len(*seen) != 1 {
		t.Fatalf("hook saw %d gates, want 1", len(*seen))
	}
	results := toolResultMessages(inner.receivedMessages()[1])
	if len(results) != 1 || results[0].TextContent() != "a ok" {
		t.Fatalf("second request tool results = %+v, want the approved call's real result", results)
	}
}

// A refusal with words refuses that one call — its result reads the user's
// words — and every other call of the answer still runs.
func TestInPlaceRejectionWithWordsRefusesOnlyThatCall(t *testing.T) {
	const sid = "inline-deny-words"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st, "plain_b")
	gated, _ := streamHookTool(t, st, "gated_a", func(context.Context) (string, error) { return "a ok", nil })
	plainRuns := int32(0)
	plain, err := llm.NewTool("plain_b", "runs ungated", func(context.Context, *struct{}) (string, error) {
		atomic.AddInt32(&plainRuns, 1)
		return "b ok", nil
	})
	if err != nil {
		t.Fatalf("plain tool: %v", err)
	}
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "gated_a"), streamCall("call-b", "plain_b"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("after refusal")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	res, err := w.Execute(inlineApprovalCtx(sid, "run-inline-deny-words", denyWithWordsHook("use read-only")),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated, plain})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "after refusal" {
		t.Fatalf("result = %+v, want the turn to continue", res)
	}
	if atomic.LoadInt32(&plainRuns) != 1 {
		t.Fatalf("plain tool runs = %d, want 1", plainRuns)
	}
	results := toolResultMessages(inner.receivedMessages()[1])
	if len(results) != 2 {
		t.Fatalf("second request tool results = %d, want 2", len(results))
	}
	want := "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). To tell you how to proceed, the user said:\nuse read-only"
	if results[0].TextContent() != want {
		t.Fatalf("refused call result = %q, want the user's words", results[0].TextContent())
	}
	if results[1].TextContent() != "b ok" {
		t.Fatalf("sibling result = %q, want its real result", results[1].TextContent())
	}
}

// A refusal without words stops the turn: the refused call reads the stop
// sentence, the calls behind it read the same sentence under a hidden row, no
// second model request happens, and Execute ends with
// ErrTurnStoppedByRejection.
func TestInPlaceRejectionWithoutWordsStopsTheTurn(t *testing.T) {
	const sid = "inline-deny-stop"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st, "plain_b")
	gated, gatedRuns := streamHookTool(t, st, "gated_a", func(context.Context) (string, error) { return "a ok", nil })
	var plainRuns int32
	plain, err := llm.NewTool("plain_b", "runs ungated", func(context.Context, *struct{}) (string, error) {
		atomic.AddInt32(&plainRuns, 1)
		return "b ok", nil
	})
	if err != nil {
		t.Fatalf("plain tool: %v", err)
	}
	refuse := func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		return nil, toolpkg.ErrApprovalRejectedStop
	}
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "gated_a"), streamCall("call-b", "plain_b"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	capture := NewPartialSessionCapture()
	_, err = w.Execute(WithPartialSessionCapture(inlineApprovalCtx(sid, "run-inline-deny-stop", refuse), capture),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated, plain})
	if !errors.Is(err, ErrTurnStoppedByRejection) {
		t.Fatalf("execute err = %v, want ErrTurnStoppedByRejection", err)
	}
	if inner.callCount() != 1 {
		t.Fatalf("model calls = %d, want 1 (the turn stops)", inner.callCount())
	}
	if *gatedRuns != 0 {
		t.Fatalf("refused tool runs = %d, want 0", *gatedRuns)
	}
	if atomic.LoadInt32(&plainRuns) != 0 {
		t.Fatalf("the call behind the refusal ran %d times, want 0", plainRuns)
	}
	snap := capture.Snapshot()
	parked := -1
	for i := len(snap) - 1; i >= 0; i-- {
		if snap[i].Role == llm.RoleAssistant && len(snap[i].ToolCalls) > 0 {
			parked = i
			break
		}
	}
	if parked < 0 {
		t.Fatal("the parked assistant row is missing from the captured session")
	}
	stopped := snap[parked+1:]
	if len(stopped) != 2 {
		t.Fatalf("results behind the parked assistant = %d, want 2", len(stopped))
	}
	if stopped[0].ToolCallID != "call-a" || stopped[0].TextContent() != toolpkg.RejectedStopText {
		t.Fatalf("refused call result = id %q text %q, want call-a with the stop sentence", stopped[0].ToolCallID, stopped[0].TextContent())
	}
	if stopped[1].ToolCallID != "call-b" || stopped[1].TextContent() != toolpkg.RejectedStopText {
		t.Fatalf("not-run call result = id %q text %q, want call-b with the same stop sentence", stopped[1].ToolCallID, stopped[1].TextContent())
	}
	if facts := displayFactsOf(stopped[1].ToolDisplay); stopped[1].ToolDisplay == nil || facts.Status != "not_run" || facts.Reason != toolpkg.CardReasonRejectionStopped {
		t.Fatalf("second stopped result display = %#v, want the rejection-stopped not-run facts", stopped[1].ToolDisplay)
	}
}

// Without the hook nothing changes: the gate unwinds the turn exactly as it
// does today.
func TestNoHookFallsBackToTheUnwindPath(t *testing.T) {
	const sid = "inline-no-hook"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st)
	gated, _ := streamHookTool(t, st, "gated_a", func(context.Context) (string, error) { return "a ok", nil })
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "gated_a"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	_, err := w.Execute(inlineApprovalCtx(sid, "run-inline-no-hook", nil),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("execute err = %v, want RequiresActionError", err)
	}
}

// exit_plan_mode still unwinds even with the hook installed: its approval
// carries options only the stop-turn path can honor.
func TestExitPlanModeStillUnwinds(t *testing.T) {
	const sid = "inline-epm"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st)
	var hookCalls int32
	hook := func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		atomic.AddInt32(&hookCalls, 1)
		return toolpkg.WithApprovedActionID(ctx, rae.ActionID), nil
	}
	// The gate's action is a plain tool approval; only the RAE claims
	// exit_plan_mode, which is the fact runCallInPlace decides on.
	epm, err := llm.NewTool("epm_probe", "raises an exit_plan_mode gate", func(ctx context.Context, _ *struct{}) (string, error) {
		if hookFn := st.ActionHook(); hookFn != nil {
			id, pending, hookErr := hookFn(ctx, "epm_probe", map[string]any{})
			if hookErr != nil {
				return "", hookErr
			}
			if pending && id != "" {
				return "", &toolpkg.RequiresActionError{ActionID: id, ActionKind: "exit_plan_mode", ToolName: "exit_plan_mode"}
			}
		}
		return "epm ok", nil
	})
	if err != nil {
		t.Fatalf("epm tool: %v", err)
	}
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "epm_probe"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	_, err = w.Execute(inlineApprovalCtx(sid, "run-inline-epm", hook),
		[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{epm})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("execute err = %v, want the exit_plan_mode gate to unwind", err)
	}
	if atomic.LoadInt32(&hookCalls) != 0 {
		t.Fatalf("inline hook calls = %d, want 0", hookCalls)
	}
}

// A gate whose answer never comes ends as a cancellation when the run is
// cancelled, and the waiting call reads the interruption.
func TestCancelWhileAnsweringInPlace(t *testing.T) {
	const sid = "inline-cancel"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st)
	gated, _ := streamHookTool(t, st, "gated_a", func(context.Context) (string, error) { return "a ok", nil })
	blockHook := func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "gated_a"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	runCtx, cancel := context.WithCancel(inlineApprovalCtx(sid, "run-inline-cancel", blockHook))
	done := make(chan error, 1)
	go func() {
		_, err := w.Execute(runCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated})
		done <- err
	}()
	// Wait until the model's first call happened, then cancel the run while
	// the gate is being answered.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if inner.callCount() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("execute err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("execute never returned after the cancellation")
	}
}

// The gate a call raises in place carries the crash-recovery snapshot: the
// session with this response's assistant message, and every result the
// response has already produced.
func TestInPlaceSnapshotCarriesCompletedResults(t *testing.T) {
	const sid = "inline-snapshot"
	st := toolpkg.NewState(t.TempDir())
	streamHookRunner(t, sid, st, "plain_a")
	plain, err := llm.NewTool("plain_a", "runs ungated", func(context.Context, *struct{}) (string, error) {
		return "a done", nil
	})
	if err != nil {
		t.Fatalf("plain tool: %v", err)
	}
	gated, _ := streamHookTool(t, st, "gated_b", func(context.Context) (string, error) { return "b ok", nil })
	snapshotReady := make(chan *toolpkg.RequiresActionError, 1)
	answer := make(chan struct{})
	hook := func(ctx context.Context, rae *toolpkg.RequiresActionError) (context.Context, error) {
		select {
		case snapshotReady <- rae:
		default:
		}
		<-answer
		return toolpkg.WithApprovedActionID(ctx, rae.ActionID), nil
	}
	inner := &inlineHookLLM{attempts: []func(ctx context.Context) (*llm.Result, error){
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, streamCall("call-a", "plain_a"), streamCall("call-b", "gated_b"))
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(ctx context.Context) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLM(inner, st)
	execDone := make(chan struct{})
	go func() {
		_, err := w.Execute(inlineApprovalCtx(sid, "run-inline-snapshot", hook),
			[]llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{plain, gated})
		if err != nil {
			t.Errorf("execute: %v", err)
		}
		close(execDone)
	}()
	var rae *toolpkg.RequiresActionError
	select {
	case rae = <-snapshotReady:
	case <-time.After(5 * time.Second):
		t.Fatal("the gate never reached the hook")
	}
	if rae == nil || len(rae.SessionSnapshot) == 0 {
		close(answer)
		<-execDone
		t.Fatal("the gate carries no session snapshot")
	}
	sawAssistant, sawResult := false, false
	for _, msg := range rae.SessionSnapshot {
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) == 2 &&
			msg.ToolCalls[0].ID == "call-a" && msg.ToolCalls[1].ID == "call-b" {
			sawAssistant = true
		}
		if msg.Role == llm.RoleTool && msg.ToolCallID == "call-a" && msg.TextContent() == "a done" {
			sawResult = true
		}
	}
	if !sawAssistant || !sawResult {
		close(answer)
		<-execDone
		t.Fatalf("snapshot assistant=%v result=%v, want both calls' assistant message and the completed call's result", sawAssistant, sawResult)
	}
	close(answer)
	<-execDone
}

// A call the run's cancellation stopped mid-flight still completes, and the
// step hook sees that completion on a context the cancellation does not reach:
// a hook that records the step before it draws it — a subagent's — dropped it
// on the canceled one, and the stopped call's card ran on for good.
func TestStoppedToolCallCompletesOnAnUncancelledContext(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type readInput struct {
		FilePath string `json:"file_path"`
	}
	readTool, err := llm.NewTool("read_file", "read", func(_ context.Context, _ *readInput) (string, error) {
		cancel()
		return "", context.Canceled
	})
	if err != nil {
		t.Fatalf("read_file tool: %v", err)
	}
	var (
		mu        sync.Mutex
		completed []error
	)
	hook := func(stepCtx context.Context, evt toolpkg.StepEvent) {
		if evt.Kind != toolpkg.StepKindToolCompleted {
			return
		}
		mu.Lock()
		completed = append(completed, stepCtx.Err())
		mu.Unlock()
	}
	_, _ = wrapToolOrchestrationLLM(&cancelDuringToolLLM{}, st).Execute(
		toolpkg.WithStepHook(ctx, hook),
		[]llm.Message{llm.UserMessage(llm.Text("read it"))},
		[]*llm.Tool{readTool},
	)
	mu.Lock()
	defer mu.Unlock()
	if len(completed) != 1 {
		t.Fatalf("completed steps = %d, want the stopped call's one", len(completed))
	}
	if completed[0] != nil {
		t.Fatalf("the stopped call completed on a canceled context (%v): a recording hook drops it", completed[0])
	}
}

type outputLimitEmptyAfterToolLLM struct{ calls int }

func (m *outputLimitEmptyAfterToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-probe", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage(nil)
	return &llm.Result{Message: &msg, StopReason: llm.StopReasonOutputLimit, Usage: &llm.Usage{}}, nil
}

// An empty final answer whose stop reason says the output budget ran out names
// that cause, not the symptom "empty assistant response after tool
// execution" that used to throw a whole turn away.
func TestEmptyAssistantAfterOutputLimitNamesTheCause(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe", ReadOnly: true, ConcurrencySafe: true})
	tool, err := llm.NewTool("probe", "probe", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	res, err := wrapToolOrchestrationLLM(&outputLimitEmptyAfterToolLLM{}, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if err == nil {
		t.Fatalf("expected the output-limit error, got nil result=%#v", res)
	}
	if err.Error() != llm.OutputLimitEmptyAnswerError {
		t.Fatalf("error = %q, want %q", err.Error(), llm.OutputLimitEmptyAnswerError)
	}
	if strings.Contains(err.Error(), "empty assistant response") {
		t.Fatalf("error = %q; the old symptom wording must not be used here", err.Error())
	}
}

type outputLimitFragmentAfterToolLLM struct{ calls int }

func (m *outputLimitFragmentAfterToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-probe", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("Half an answer.")})
	return &llm.Result{Message: &msg, StopReason: llm.StopReasonOutputLimit, Usage: &llm.Usage{}}, nil
}

// A cut-off answer with real text ends the turn as that fragment, with a
// notice saying it is a prefix — not as an error.
func TestFragmentAfterOutputLimitEndsTurnWithNotice(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe", ReadOnly: true, ConcurrencySafe: true})
	tool, err := llm.NewTool("probe", "probe", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	var notices []llm.ResponseNotice
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseNotice: func(n llm.ResponseNotice) { notices = append(notices, n) },
	})
	res, err := wrapToolOrchestrationLLM(&outputLimitFragmentAfterToolLLM{}, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{tool},
	)
	if err != nil {
		t.Fatalf("a fragment after the output limit must end the turn, got error: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "Half an answer." {
		t.Fatalf("result = %#v, want the fragment as the turn's answer", res)
	}
	found := false
	for _, n := range notices {
		if n.Kind == llm.ResponseNoticeIncomplete && n.Text == llm.OutputLimitExhaustedNotice {
			found = true
		}
	}
	if !found {
		t.Fatalf("notices = %#v, want the output-limit exhausted notice", notices)
	}
}

// outputLimitFragmentAfterStopLLM is what an adapter hands back when the
// upstream kept calling a cut stream complete: the half answer, under the
// provider's own stop reason, with the continuation budget already spent.
type outputLimitFragmentAfterStopLLM struct{ calls int }

func (m *outputLimitFragmentAfterStopLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("未评审范围：`sql/x.sql` 的 SQL 语义（那属于执")})
	return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{}}, nil
}

// A half answer the provider called complete ends the turn with the same notice
// an honest length cut gets: the text is kept, and the user is told it is a
// prefix instead of reading half a sentence as the whole answer. The wording
// names no cause, because this response never named one.
func TestFragmentClaimedCompleteEndsTurnWithIncompleteNotice(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	var notices []llm.ResponseNotice
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseNotice: func(n llm.ResponseNotice) { notices = append(notices, n) },
	})
	res, err := wrapToolOrchestrationLLM(&outputLimitFragmentAfterStopLLM{}, st).Execute(
		ctx,
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		nil,
	)
	if err != nil {
		t.Fatalf("a fragment the provider called complete must end the turn, got error: %v", err)
	}
	if want := "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"; res == nil || res.Message == nil || res.Message.TextContent() != want {
		t.Fatalf("result = %#v, want the fragment as the turn's answer", res)
	}
	incomplete := 0
	for _, n := range notices {
		if n.Kind != llm.ResponseNoticeIncomplete {
			continue
		}
		incomplete++
		if n.Text != llm.OutputLimitExhaustedNotice {
			t.Fatalf("notice text = %q, want the exhausted notice", n.Text)
		}
	}
	if incomplete != 1 {
		t.Fatalf("notices = %#v, want exactly one incomplete notice", notices)
	}
}

// interruptWithCarryLLM is interruptDuringCallLLM with reasoning: the call Esc
// abandons publishes the thinking it had completed before the interrupt.
type interruptWithCarryLLM struct {
	rt    *TurnInputRuntime
	q     *InputQueue
	carry string
	calls [][]llm.Message
	// interrupted records that the second call observed its own cancellation.
	interrupted bool
}

func (m *interruptWithCarryLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	switch len(m.calls) {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		if sink := llm.StreamSinkFrom(ctx); sink != nil {
			sink.OnDelta("half an answer")
			// The thinking was complete when the model started answering: the
			// adapter publishes it, and the interrupt below cuts the call here.
			sink.OnReasoningCarry(m.carry, "claude-opus-4-6")
		}
		if !m.q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
			return nil, errors.New("steer refused while the turn was running")
		}
		if !m.rt.InterruptToSend() {
			return nil, errors.New("InterruptToSend refused a queued steer")
		}
		<-ctx.Done()
		m.interrupted = true
		return nil, ctx.Err()
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// The reply Esc abandons stays in the turn, so it also stays in the request the
// same turn makes next: the model has to see its own thinking behind the half
// answer and the steer, or it reads a reply it never reasoned through.
func TestInterruptToSendKeepsTheAbandonedReplysReasoning(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	carry := llm.EncodeThinking([]llm.ThinkingBlock{{Thinking: "read the file first", Signature: "sig-2"}})
	inner := &interruptWithCarryLLM{q: q, rt: rt, carry: carry}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		llm.WithStreamSink(WithTurnInputRuntime(context.Background(), rt), streamTestSink()),
		[]llm.Message{llm.UserMessage(llm.Text("go"))},
		[]*llm.Tool{readFileTestTool(t)},
	)
	if err != nil {
		t.Fatalf("an interrupted call ended the turn: %v", err)
	}
	if !inner.interrupted {
		t.Fatal("the abandoned call never observed its own cancellation")
	}
	if len(inner.calls) != 3 {
		t.Fatalf("model calls=%d want 3 (tool call, abandoned call, call carrying the steer)", len(inner.calls))
	}
	third := inner.calls[2]
	abandoned := -1
	for i, msg := range third {
		if msg.Role == llm.RoleAssistant && msg.TextContent() == "half an answer" {
			abandoned = i
		}
	}
	if abandoned < 0 {
		t.Fatalf("the next request lost the abandoned reply, got %v", roles(third))
	}
	if got := third[abandoned].Name; got != carry {
		t.Fatalf("abandoned reply carry = %q, want %q", got, carry)
	}
	if got := third[abandoned].ReasoningModel; got != "claude-opus-4-6" {
		t.Fatalf("abandoned reply ReasoningModel = %q, want the model that produced it", got)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("unexpected result: %#v", res)
	}
}

// captureRunLogs sends every slog record the test writes to a buffer and puts
// the default logger back afterwards.
func captureRunLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

// A response that reports every call its stream already ran is the ordinary
// case, not a fault: the warning this test forbids used to fire whenever a
// tool had been dispatched, saying the response reported nothing, which was as
// often false as true — 44,380 warnings in one home's error.log (plan 285).
func TestStreamedToolsReportedByTheResponseAreNotWarned(t *testing.T) {
	ctx := context.Background()
	const sid = "streamtools-reported"
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_a", ReadOnly: true, ConcurrencySafe: true})

	var runs int32
	probe, err := llm.NewTool("probe_a", "only", func(context.Context, *struct{}) (string, error) {
		atomic.AddInt32(&runs, 1)
		return "a ok", nil
	})
	if err != nil {
		t.Fatalf("probe_a: %v", err)
	}
	call := streamCall("call-a", "probe_a")

	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(_ context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("working")
			sink.OnTextBlockDone()
			sink.OnToolCallReady(call)
			// The response reports the very call the stream already ran.
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid), streamTestSink())

	logs := captureRunLogs(t)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "done" {
		t.Fatalf("result = %+v", res)
	}
	if runs != 1 {
		t.Fatalf("tool runs = %d, want 1", runs)
	}
	joined := logs.String()
	if strings.Contains(joined, "reports no tool calls") {
		t.Fatalf("a response that reported its call must not be warned about: %s", joined)
	}
	if strings.Contains(joined, "outran the response") {
		t.Fatalf("nothing outran the response, so nothing may say it did: %s", joined)
	}
}

// The one case worth a warning is a call that really is missing from the
// response: it is named once, with the call id an operator can grep for.
func TestStreamedToolMissingFromTheResponseIsWarnedOnce(t *testing.T) {
	ctx := context.Background()
	const sid = "streamtools-missing"
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_a", ReadOnly: true, ConcurrencySafe: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_b", ReadOnly: true, ConcurrencySafe: true})

	probeA, err := llm.NewTool("probe_a", "first", func(context.Context, *struct{}) (string, error) { return "a ok", nil })
	if err != nil {
		t.Fatalf("probe_a: %v", err)
	}
	probeB, err := llm.NewTool("probe_b", "second", func(context.Context, *struct{}) (string, error) { return "b ok", nil })
	if err != nil {
		t.Fatalf("probe_b: %v", err)
	}
	callA := streamCall("call-a", "probe_a")
	callB := streamCall("call-b", "probe_b")

	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(_ context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("working")
			sink.OnTextBlockDone()
			sink.OnToolCallReady(callA)
			sink.OnToolCallReady(callB)
			// The response leaves B out although the stream ran it.
			msg := llm.AssistantMessage(nil, callA)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid), streamTestSink())

	logs := captureRunLogs(t)
	if _, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{probeA, probeB}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	joined := logs.String()
	if got := strings.Count(joined, "outran the response's tool calls"); got != 1 {
		t.Fatalf("warnings = %d, want exactly one: %s", got, joined)
	}
	if !strings.Contains(joined, "call_id=call-b") {
		t.Fatalf("the warning must name the call it appended: %s", joined)
	}
	if strings.Contains(joined, "reports no tool calls") {
		t.Fatalf("the always-false warning must be gone: %s", joined)
	}
}

// ---- plan 402: an adopted reminder must reach the transcript ----
//
// The engine injects reminders (plan mode, LSP, peer, the checklist) into a
// request and the orchestration loop adopts them into its live session. That
// adoption is the only way they persist: the transcript is written by the
// run's own suffix-only reconciliation, which appends what the stored tail
// does not have. A streaming multi-tool turn writes a provisional assistant
// row WHILE the call is still running, so the boundary that reconciliation
// finds sits after the reminder's position and the reminder is dropped — the
// next request injects it again and the reminder's throttle never sees it.

// reminderFlushStack mounts the product chain around a scripted model — the
// orchestration loop outside, a plan-mode reminder wrapper inside — over a real
// session store, so every block-end write reaches the transcript it reconciles
// against. The turn's own opener row is stored first, the way PersistUserTurn
// stores it before the run starts.
type reminderFlushStack struct {
	sid   string
	store *state.SessionStore
	runID string
	log   *orderedStepLog
	inner *streamFailLLM
	w     llm.LLM
	ctx   context.Context
}

func newReminderFlushStack(t *testing.T, sid string, attempts []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error)) *reminderFlushStack {
	t.Helper()
	home := t.TempDir()
	setMode(t, home, sid, state.ModePlan, 0)
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	log := &orderedStepLog{}
	inner := &streamFailLLM{attempts: attempts}
	rec := &recordingProgressStore{SessionStore: store, log: log}
	w := wrapToolOrchestrationLLMWithProgress(wrapPlanModeLLM(inner, home), st, "", rec,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())
	return &reminderFlushStack{sid: sid, store: store, runID: runID, log: log, inner: inner, w: w, ctx: execCtx}
}

// probe registers a read-only tool that records its own execution in the shared
// order log, so a test can place it against the block-end writes.
func (s *reminderFlushStack) probe(t *testing.T, name string) (*llm.Tool, *int32) {
	t.Helper()
	var runs int32
	toolObj, err := llm.NewTool(name, "test probe", func(context.Context, *struct{}) (string, error) {
		atomic.AddInt32(&runs, 1)
		s.log.add("tool:" + name)
		return name + " ok", nil
	})
	if err != nil {
		t.Fatalf("new tool %s: %v", name, err)
	}
	return toolObj, &runs
}

func (s *reminderFlushStack) run(t *testing.T, tools []*llm.Tool) *llm.Result {
	t.Helper()
	res, err := s.w.Execute(s.ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, tools)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return res
}

// persistTurn is the surface's own write at the turn's end: the same
// suffix-only reconciliation the block-end writes use.
func (s *reminderFlushStack) persistTurn(t *testing.T, res *llm.Result) {
	t.Helper()
	if res == nil || len(res.Session) == 0 {
		return
	}
	if err := s.store.AppendMessageSequenceForRun(context.Background(), s.sid, s.runID, res.Session, "gpt-main", ""); err != nil {
		t.Fatalf("persist turn: %v", err)
	}
}

// storedReminderRows lists the stored reminder rows: the meta user rows the
// reminder wrappers inject, in transcript order.
func storedReminderRows(t *testing.T, store *state.SessionStore, sid string) []state.Message {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	out := make([]state.Message, 0, len(rows))
	for _, row := range rows {
		if row.Role != llm.RoleUser {
			continue
		}
		if !strings.Contains(row.PartsJSON, `"type":"is_meta"`) {
			continue
		}
		if !strings.Contains(row.Content, "<system-reminder>") {
			continue
		}
		out = append(out, row)
	}
	return out
}

// storedCallRowIDs maps each tool call id to the stored assistant rows that
// name it, so a test can assert one row per call id.
func storedCallRowIDs(t *testing.T, store *state.SessionStore, sid string) map[string][]int64 {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	out := make(map[string][]int64)
	for _, row := range rows {
		if row.Role != llm.RoleAssistant {
			continue
		}
		msg, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			continue
		}
		for _, call := range msg.ToolCalls {
			id := strings.TrimSpace(call.ID)
			if id == "" {
				continue
			}
			out[id] = append(out[id], row.RowID)
		}
	}
	return out
}

// rowIDsOf lists a session's stored row ids in transcript order, so a test can
// place one row's position against another's.
func storedRowIDAt(t *testing.T, store *state.SessionStore, sid string, match func(state.Message) bool) int64 {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	for _, row := range rows {
		if match(row) {
			return row.RowID
		}
	}
	return -1
}

// A streaming multi-tool turn persists the reminder it adopted, ahead of the
// assistant row carrying the call: the provisional flush the tool start writes
// must carry it too, or the suffix reconciliation anchors after it and drops
// it.
func TestAdoptedReminderRidesProvisionalFlush(t *testing.T) {
	const sid = "adopted-reminder-provisional"
	call := streamCall("call-a", "probe_a")
	stack := newReminderFlushStack(t, sid, []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(_ context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("working")
			sink.OnTextBlockDone()
			sink.OnToolCallReady(call)
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("working")}, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(_ context.Context, _ *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	})
	probe, runs := stack.probe(t, "probe_a")
	res := stack.run(t, []*llm.Tool{probe})
	if *runs != 1 {
		t.Fatalf("probe runs = %d, want 1", *runs)
	}
	stack.persistTurn(t, res)

	// The provisional assistant row is written while the call is still
	// running: the flush that carries it lands before the tool the model had
	// just named ever executes. That write is what sets the stored tail the
	// turn's own reconciliation starts from.
	provisionalFirst := false
	for _, entry := range stack.log.snapshot() {
		if entry == "tool:probe_a" {
			break
		}
		if strings.HasPrefix(entry, "flush:") && strings.Contains(entry, llm.RoleAssistant) {
			provisionalFirst = true
		}
	}
	if !provisionalFirst {
		t.Fatalf("order = %v, want a provisional assistant flush before the tool ran", stack.log.snapshot())
	}

	// The request carried the reminder: what the model answered is measured
	// against a context that had it.
	first := stack.inner.received[0]
	if !carriesReminder(first) {
		t.Fatalf("the first request carried no reminder: %v", transcriptMessageRoles(first))
	}
	reminders := storedReminderRows(t, stack.store, sid)
	if len(reminders) != 1 {
		t.Fatalf("stored reminders = %d, want the one the model was sent (rows: %v)",
			len(reminders), transcriptRoles(t, stack.store, sid))
	}
	// One assistant row per call id.
	if got := storedCallRowIDs(t, stack.store, sid); len(got["call-a"]) != 1 {
		t.Fatalf("assistant rows naming call-a = %d, want exactly 1 (rows: %v)",
			len(got["call-a"]), transcriptRoles(t, stack.store, sid))
	}
	// The reminder sits ahead of the response that answered it.
	callRow := storedRowIDAt(t, stack.store, sid, func(row state.Message) bool {
		return row.Role == llm.RoleAssistant && strings.Contains(row.PartsJSON, "call-a")
	})
	if callRow < 0 {
		t.Fatalf("no stored row names call-a (rows: %v)", transcriptRoles(t, stack.store, sid))
	}
	if reminders[0].RowID > callRow {
		t.Fatalf("reminder row %d sits after the assistant row %d it preceded",
			reminders[0].RowID, callRow)
	}
	// Nothing stored the same reminder text twice in this one episode.
	texts := make(map[string]int, len(reminders))
	for _, row := range reminders {
		texts[row.Content]++
	}
	for text, n := range texts {
		if n != 1 {
			t.Fatalf("reminder text stored %d times, want once: %q", n, text)
		}
	}
}

func carriesReminder(msgs []llm.Message) bool {
	for _, msg := range msgs {
		if msg.Role == llm.RoleUser && strings.Contains(llm.TextContent(msg.Parts...), "<system-reminder>") {
			return true
		}
	}
	return false
}

func transcriptMessageRoles(msgs []llm.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		out = append(out, msg.Role)
	}
	return out
}

// reminderAnswerLLM answers with one text every call, recording what each
// request carried. No stream sink is involved, so no provisional row is ever
// written: this is the unary path a turn ends on.
type reminderAnswerLLM struct {
	answer   string
	received [][]llm.Message
}

func (m *reminderAnswerLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.received = append(m.received, append([]llm.Message(nil), messages...))
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.answer)})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 3, OutputTokens: 2}}, nil
}

// A turn that ends on a tool-free answer persists its reminder too: there is no
// provisional row to ride, and the reminder is adopted before the answer's own
// block-end write. This is the shape that always worked, kept as the pin that
// the streaming fix did not disturb it.
func TestAdoptedReminderUnaryFinalAnswerPersisted(t *testing.T) {
	const sid = "adopted-reminder-unary"
	home := t.TempDir()
	setMode(t, home, sid, state.ModePlan, 0)
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	inner := &reminderAnswerLLM{answer: "all done"}
	w := wrapToolOrchestrationLLMWithProgress(wrapPlanModeLLM(inner, home), toolpkg.NewState(t.TempDir()), "", store,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid)

	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !carriesReminder(inner.received[0]) {
		t.Fatalf("the request carried no reminder: %v", transcriptMessageRoles(inner.received[0]))
	}
	if len(res.Session) > 0 {
		if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
			t.Fatalf("persist turn: %v", err)
		}
	}

	reminders := storedReminderRows(t, store, sid)
	if len(reminders) != 1 {
		t.Fatalf("stored reminders = %d, want the one the model was sent (rows: %v)",
			len(reminders), transcriptRoles(t, store, sid))
	}
	answer := storedRowIDAt(t, store, sid, func(row state.Message) bool {
		return row.Role == llm.RoleAssistant && strings.Contains(row.Content, "all done")
	})
	if answer < 0 {
		t.Fatalf("the answer was not stored (rows: %v)", transcriptRoles(t, store, sid))
	}
	if reminders[0].RowID > answer {
		t.Fatalf("reminder row %d sits after the answer %d it preceded", reminders[0].RowID, answer)
	}
}

// A nil progress writer and an unwired sink are ordinary on the subagent and
// gateway paths: every method must be a no-op rather than a panic, and a
// writer with no store or no session is not built at all.
func TestTranscriptProgressReminderNilSafe(t *testing.T) {
	var nilStore transcriptProgressStore
	if w := newTranscriptProgress(nilStore, "session", "run"); w != nil {
		t.Fatalf("no store must yield no writer, got %#v", w)
	}
	if w := newTranscriptProgress(nilStore, "", "run"); w != nil {
		t.Fatalf("no session must yield no writer, got %#v", w)
	}
	var w *transcriptProgress
	w.beginAttempt()
	w.flush(context.Background(), []llm.Message{llm.UserMessage(llm.Text("x"))}, "", nil)
	w.dropFinishedReasoning(context.Background())
	w.dropInFlightReasoning()
	w.appendReasoning("nothing")
	if _, _, ok := w.takeReasoning(); ok {
		t.Fatal("a nil writer accumulated a reasoning block")
	}

	var sink *reminderAdoptionSink
	if got := sink.peek(); len(got) != 0 {
		t.Fatalf("a nil sink peeked %d reminders", len(got))
	}
	sink.record(planReminderMessage("x"), 0)
	if got := sink.take(); len(got) != 0 {
		t.Fatalf("a nil sink took %d reminders", len(got))
	}
	// An unwired context records nothing and empty writes write nothing.
	recordReminderAdoption(context.Background(), planReminderMessage("y"), 0)
	if got := reminderAdoptionSinkFromContext(context.Background()); got != nil {
		t.Fatalf("an unwired context yielded a sink: %#v", got)
	}
}

// The sink is read from a tool's own goroutine while the loop adopts: peek
// never drains, both orders come back in record order, and neither races.
func TestAdoptedReminderSinkPeekConcurrent(t *testing.T) {
	sink := &reminderAdoptionSink{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				sink.record(planReminderMessage(fmt.Sprintf("peek-%d-%d", i, j)), 0)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				for _, rec := range sink.peek() {
					if strings.TrimSpace(llm.TextContent(rec.message.Parts...)) == "" {
						t.Error("peek returned an empty reminder")
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	sink.take() // the concurrent records above are the race's, not the order probe's

	// peek leaves what it saw pending, in record order.
	sink.record(planReminderMessage("first"), 0)
	sink.record(planReminderMessage("second"), 0)
	peeked := sink.peek()
	if len(peeked) != 2 {
		t.Fatalf("peek = %d reminders, want 2", len(peeked))
	}
	if !strings.Contains(llm.TextContent(peeked[0].message.Parts...), "first") ||
		!strings.Contains(llm.TextContent(peeked[1].message.Parts...), "second") {
		t.Fatalf("peek order = %q then %q, want record order",
			llm.TextContent(peeked[0].message.Parts...), llm.TextContent(peeked[1].message.Parts...))
	}
	if again := sink.peek(); len(again) != 2 {
		t.Fatalf("peek drained the sink: %d left", len(again))
	}
	if taken := sink.take(); len(taken) != 2 {
		t.Fatalf("take = %d reminders, want the two peek left", len(taken))
	}
	if left := sink.take(); len(left) != 0 {
		t.Fatalf("take left %d reminders behind", len(left))
	}
}

// trailingReminderLLM appends one reminder at the end of every request it is
// given and publishes it for adoption — the shape the late-diagnostics and
// peer-aware reminders have: the text goes after the history so the cached
// prefix is untouched. Each call offers a different text, the way diagnostics
// that arrived after an edit do.
type trailingReminderLLM struct {
	inner llm.LLM
	// text, when set, renders the reminder from the request itself — what a
	// wrapper whose text is the same on every call, so a re-sent request is
	// offered the same paragraph, does. Otherwise each call offers its own.
	text func(msgs []llm.Message) string
	// received is every request this wrapper was handed; published is the body
	// of each reminder it offered, in call order, so a test can assert that
	// what the model was sent is what the transcript holds.
	received  [][]llm.Message
	published []string
}

func (w *trailingReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	w.received = append(w.received, append([]llm.Message(nil), msgs...))
	text := fmt.Sprintf("late diagnostics %d", len(w.received))
	if w.text != nil {
		text = w.text(msgs)
	}
	w.published = append(w.published, text)
	message := planReminderMessage(text)
	recordReminderAdoption(ctx, message, len(msgs))
	out := append(append([]llm.Message(nil), msgs...), message)
	return w.inner.Execute(ctx, out, tools)
}

// heldAnswerRetractLLM answers the first call, then — on the sampling that
// carries a steer that reopened the finished turn — publishes its replacement
// context when asked to, and recalls the steer the way the user's recall key
// does.
type heldAnswerRetractLLM struct {
	queue      *InputQueue
	compaction []llm.Message
	calls      int
}

func (m *heldAnswerRetractLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("first answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: 10, OutputTokens: 2}}, nil
	}
	if len(m.compaction) > 0 {
		recordCompactionAdoption(ctx, m.compaction)
	}
	if _, ok := m.queue.Recall(); !ok {
		return nil, errors.New("recall refused a steer that is still in the queue")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, errors.New("recalling an in-flight steer did not abort the call carrying it")
	}
}

// storedFinalAnswerRows lists the stored assistant rows that answer the turn:
// the ones that made no tool call.
func storedFinalAnswerRows(t *testing.T, store *state.SessionStore, sid string) []state.Message {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	out := make([]state.Message, 0, len(rows))
	for _, row := range rows {
		if row.Role != llm.RoleAssistant {
			continue
		}
		msg, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok || len(msg.ToolCalls) > 0 {
			continue
		}
		out = append(out, row)
	}
	return out
}

// When a steer that reopened a finished turn is retracted, the turn ends on the
// answer it had already reached — once — and the reminder the abandoned call
// was sent with still lands, ahead of that answer. Dropping the session's tail
// would take the reminder instead of the answer, and endTurn would then append
// the answer a second time.
func TestAdoptedReminderRetractedHeldAnswerSingle(t *testing.T) {
	for _, tc := range []struct {
		name       string
		compaction []llm.Message
		// reminders is how many reminder rows the rebuilt context holds: a
		// compaction may fold the first one into its summary.
		reminders int
	}{
		{name: "plain", reminders: 2},
		{
			name: "compaction",
			// The replacement stops before the steers and no longer carries the
			// first answer or its reminder: both were folded into the summary.
			compaction: []llm.Message{
				llm.SystemMessage("system prompt"),
				llm.UserMessage(llm.Text("summary of prior work")),
				llm.UserMessage(llm.Text("actually, also do X")),
			},
			reminders: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sid = "adopted-reminder-held-answer"
			home := t.TempDir()
			setMode(t, home, sid, state.ModePlan, 0)
			store, runID := newProgressStore(t, sid)
			if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
				t.Fatalf("store opener: %v", err)
			}
			q := NewInputQueue()
			rt := NewTurnInputRuntime()
			q.Attach(rt)
			q.Steer(Input{Text: "actually, also do X", Parts: []llm.ContentPart{llm.Text("actually, also do X")}})

			reminders := &trailingReminderLLM{inner: &heldAnswerRetractLLM{queue: q, compaction: tc.compaction}}
			w := wrapToolOrchestrationLLMWithProgress(reminders, toolpkg.NewState(t.TempDir()), "", store,
				func(context.Context) string { return "gpt-main" })
			res, err := w.Execute(
				WithTurnInputRuntime(llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), rt),
				[]llm.Message{llm.UserMessage(llm.Text("go"))}, nil)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if len(res.Session) > 0 {
				if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
					t.Fatalf("persist turn: %v", err)
				}
			}

			answers := storedFinalAnswerRows(t, store, sid)
			if len(answers) != 1 {
				t.Fatalf("final answer rows = %d, want exactly 1 (rows: %v)",
					len(answers), transcriptRoles(t, store, sid))
			}
			if !strings.Contains(answers[0].Content, "first answer") {
				t.Fatalf("the stored answer is %q, want the one the turn reached", answers[0].Content)
			}
			rows := storedReminderRows(t, store, sid)
			if len(rows) != tc.reminders {
				t.Fatalf("stored reminders = %d, want %d (rows: %v)",
					len(rows), tc.reminders, transcriptRoles(t, store, sid))
			}
			texts := make(map[string]int, len(rows))
			for _, row := range rows {
				if row.RowID > answers[0].RowID {
					t.Fatalf("reminder row %d sits after the answer row %d it preceded", row.RowID, answers[0].RowID)
				}
				texts[row.Content]++
			}
			for text, n := range texts {
				if n != 1 {
					t.Fatalf("reminder text stored %d times, want once: %q", n, text)
				}
			}
		})
	}
}

// assertEveryPublishedReminderStoredOnce fails unless each reminder the wrapper
// offered the model is in the transcript exactly once. A turn that abandoned a
// call must still keep what it showed the model.
func assertEveryPublishedReminderStoredOnce(t *testing.T, store *state.SessionStore, sid string, published []string) {
	t.Helper()
	if len(published) == 0 {
		t.Fatal("the wrapper offered no reminder at all")
	}
	rows := storedReminderRows(t, store, sid)
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.Content]++
	}
	for _, text := range published {
		stored := counts[fmt.Sprintf("<system-reminder>\n%s\n</system-reminder>", text)]
		if stored != 1 {
			t.Fatalf("reminder %q stored %d times, want exactly 1 (rows: %v)",
				text, stored, transcriptRoles(t, store, sid))
		}
	}
}

// interruptWithTrailingLLM is the Esc-to-send shape: the first call makes a
// tool call, the second one queues a steer and interrupts itself, and the third
// answers the steer.
type interruptWithTrailingLLM struct {
	rt          *TurnInputRuntime
	q           *InputQueue
	calls       int
	interrupted bool
}

func (m *interruptWithTrailingLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnDelta != nil {
			sink.OnDelta("half an answer")
		}
		if !m.q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
			return nil, errors.New("steer refused while the turn was running")
		}
		if !m.rt.InterruptToSend() {
			return nil, errors.New("InterruptToSend refused a queued steer")
		}
		<-ctx.Done()
		m.interrupted = true
		return nil, ctx.Err()
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// A call Esc abandoned keeps the reminder it was sent with: the turn goes on,
// and the transcript must not lose the paragraph the model answered.
func TestAdoptedReminderSteerPreemptNoDuplicate(t *testing.T) {
	const sid = "adopted-reminder-preempt"
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	inner := &interruptWithTrailingLLM{q: q, rt: rt}
	reminders := &trailingReminderLLM{inner: inner}
	w := wrapToolOrchestrationLLMWithProgress(reminders, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		WithTurnInputRuntime(llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), rt),
		streamTestSink())
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)})
	if err != nil {
		t.Fatalf("an interrupted call ended the turn: %v", err)
	}
	if !inner.interrupted {
		t.Fatal("the abandoned call never observed its own cancellation")
	}
	if len(res.Session) > 0 {
		if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
			t.Fatalf("persist turn: %v", err)
		}
	}
	assertEveryPublishedReminderStoredOnce(t, store, sid, reminders.published)
	if got := storedCallRowIDs(t, store, sid)["call-read"]; len(got) != 1 {
		t.Fatalf("assistant rows naming call-read = %d, want exactly 1 (rows: %v)",
			len(got), transcriptRoles(t, store, sid))
	}
}

// retractAfterToolCallLLM makes a tool call, queues a steer during it, then
// recalls that steer on the sampling carrying it — a retraction with no held
// answer to end the turn on.
type retractAfterToolCallLLM struct {
	queue *InputQueue
	calls int
	// recalled records that the retraction was accepted.
	recalled bool
}

func (m *retractAfterToolCallLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	switch m.calls {
	case 1:
		if !m.queue.Steer(Input{Text: "hold on", Parts: []llm.ContentPart{llm.Text("hold on")}}) {
			return nil, errors.New("steer refused while the turn was running")
		}
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-read", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	case 2:
		_, m.recalled = m.queue.Recall()
		if !m.recalled {
			return nil, errors.New("recall refused a steer that is still in the queue")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

// A retracted steer abandons the call carrying it; the reminder that call was
// sent with still belongs to the turn and lands once.
func TestAdoptedReminderRetractedNoDuplicate(t *testing.T) {
	const sid = "adopted-reminder-retracted"
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_file", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)

	inner := &retractAfterToolCallLLM{queue: q}
	reminders := &trailingReminderLLM{inner: inner}
	w := wrapToolOrchestrationLLMWithProgress(reminders, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		WithTurnInputRuntime(llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), rt),
		streamTestSink())
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{readFileTestTool(t)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !inner.recalled {
		t.Fatal("the steer was never retracted")
	}
	if len(res.Session) > 0 {
		if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
			t.Fatalf("persist turn: %v", err)
		}
	}
	assertEveryPublishedReminderStoredOnce(t, store, sid, reminders.published)
	if got := storedCallRowIDs(t, store, sid)["call-read"]; len(got) != 1 {
		t.Fatalf("assistant rows naming call-read = %d, want exactly 1 (rows: %v)",
			len(got), transcriptRoles(t, store, sid))
	}
}

// compactAfterInjectLLM answers with a tool call and, on the calls it is told
// to, publishes the compacted replacement history the recoverable layer would
// have recorded — the request as it stood before this call's reminders were
// injected.
type compactAfterInjectLLM struct {
	replacement []llm.Message
	calls       int
	callsAtEnd  int
	received    [][]llm.Message
}

func (m *compactAfterInjectLLM) Execute(ctx context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.received = append(m.received, append([]llm.Message(nil), msgs...))
	if len(m.replacement) > 0 && m.calls == 1 {
		recordCompactionAdoption(ctx, m.replacement)
	}
	if m.calls <= m.callsAtEnd {
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: fmt.Sprintf("call-%d", m.calls), Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "probe_a", Arguments: `{}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// A mid-turn compaction replaces the live history with the messages the inner
// call recorded before this call's reminder was injected, so that replacement
// does not carry it. The turn adopts the reminder once into the rebuilt
// context: dropping it loses the paragraph the model answered, and adopting it
// twice writes the same paragraph twice.
func TestAdoptedReminderCompactionUnique(t *testing.T) {
	const sid = "adopted-reminder-compaction"
	home := t.TempDir()
	setMode(t, home, sid, state.ModePlan, 0)
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_a", ReadOnly: true, ConcurrencySafe: true})
	probe, err := llm.NewTool("probe_a", "test probe", func(context.Context, *struct{}) (string, error) {
		return "a ok", nil
	})
	if err != nil {
		t.Fatalf("probe_a: %v", err)
	}
	// The replacement is the history as it stood before this call's reminder
	// was injected: a compaction checkpoint recorded at injection time. It
	// happens on the turn's only call — there is no later request that would
	// re-inject the reminder, so dropping it loses it for good.
	inner := &compactAfterInjectLLM{
		replacement: []llm.Message{
			llm.SystemMessage("system prompt"),
			llm.UserMessage(llm.Text("summary of prior work")),
		},
		callsAtEnd: 0,
	}
	w := wrapToolOrchestrationLLMWithProgress(wrapPlanModeLLM(inner, home), st, "", store,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{probe})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !carriesReminder(inner.received[0]) {
		t.Fatalf("the request carried no reminder: %v", transcriptMessageRoles(inner.received[0]))
	}
	if len(res.Session) == 0 {
		t.Fatal("the turn produced no session")
	}
	if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
		t.Fatalf("persist turn: %v", err)
	}
	rows := storedReminderRows(t, store, sid)
	if len(rows) != 1 {
		t.Fatalf("stored reminders = %d, want the one the compacted turn was sent (rows: %v)",
			len(rows), transcriptRoles(t, store, sid))
	}
	if got := reminderOccurrences(res.Session, rows[0].Content); got != 1 {
		t.Fatalf("the rebuilt context carries the reminder %d times, want once", got)
	}
	// The rebuilt context is what replaced the history, so the reminder sits in
	// it — not only in the row the flush wrote.
	answer := storedRowIDAt(t, store, sid, func(row state.Message) bool {
		return row.Role == llm.RoleAssistant && strings.Contains(row.Content, "done")
	})
	if answer < 0 {
		t.Fatalf("the answer was not stored (rows: %v)", transcriptRoles(t, store, sid))
	}
	if rows[0].RowID > answer {
		t.Fatalf("reminder row %d sits after the answer %d it preceded", rows[0].RowID, answer)
	}
}

// reminderOccurrences counts how many messages in a session carry text.
func reminderOccurrences(session []llm.Message, text string) int {
	n := 0
	for _, msg := range session {
		if strings.Contains(llm.TextContent(msg.Parts...), text) {
			n++
		}
	}
	return n
}

// netDropFirstAttemptLLM streams a tool call and then dies on a transport error
// on its first attempt; the retry answers.
type netDropFirstAttemptLLM struct {
	calls int
}

func (m *netDropFirstAttemptLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// A re-sent request re-runs the reminder wrapper from the messages it injected
// into, so the same reminder is published twice inside one call. It is still
// one row: the sink folds the second record.
func TestAdoptedReminderRetrySingleRow(t *testing.T) {
	const sid = "adopted-reminder-retry"
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	// The mounted order: orchestration outside, then the retry, then the
	// reminder wrapper — exactly as Runner.Load builds the product chain, which
	// is what makes a retry re-inject the reminder.
	reminders := &trailingReminderLLM{
		inner: &netDropFirstAttemptLLM{},
		text:  func([]llm.Message) string { return "late diagnostics after the last edit" },
	}
	w := wrapToolOrchestrationLLMWithProgress(wrapNetworkRetryLLM(reminders, 3, 0), st, "", store,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil)
	if err != nil {
		t.Fatalf("the retried call failed: %v", err)
	}
	if len(reminders.published) != 2 {
		t.Fatalf("the wrapper published %d reminders, want 2 (the dead attempt and the retry): %v",
			len(reminders.published), reminders.published)
	}
	if reminders.published[0] != reminders.published[1] {
		t.Fatalf("the retry published a different reminder: %v", reminders.published)
	}
	if len(res.Session) > 0 {
		if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
			t.Fatalf("persist turn: %v", err)
		}
	}
	rows := storedReminderRows(t, store, sid)
	if len(rows) != 1 {
		t.Fatalf("stored reminders = %d, want the retried reminder once (rows: %v)",
			len(rows), transcriptRoles(t, store, sid))
	}
	if !strings.Contains(rows[0].Content, reminders.published[0]) {
		t.Fatalf("the stored reminder is %q, want %q", rows[0].Content, reminders.published[0])
	}
}

// A call that dies after its tool already started keeps the reminder the
// provisional flush wrote: the model saw it, so the next turn's history must
// carry it.
func TestAdoptedReminderFailedCallKeepsReminder(t *testing.T) {
	const sid = "adopted-reminder-failed"
	home := t.TempDir()
	setMode(t, home, sid, state.ModePlan, 0)
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "probe_a", ReadOnly: true, ConcurrencySafe: true})
	probe, err := llm.NewTool("probe_a", "test probe", func(context.Context, *struct{}) (string, error) {
		return "a ok", nil
	})
	if err != nil {
		t.Fatalf("probe_a: %v", err)
	}
	call := streamCall("call-a", "probe_a")
	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(_ context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnToolCallReady(call)
			return nil, errors.New("provider exploded mid-stream")
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(wrapPlanModeLLM(inner, home), st, "", store,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())

	if _, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{probe}); err == nil {
		t.Fatal("a request that died mid-stream ended the turn successfully")
	}
	rows := storedReminderRows(t, store, sid)
	if len(rows) != 1 {
		t.Fatalf("stored reminders = %d, want the one the flush wrote (rows: %v)",
			len(rows), transcriptRoles(t, store, sid))
	}
	if got := storedCallRowIDs(t, store, sid)["call-a"]; len(got) != 1 {
		t.Fatalf("assistant rows naming call-a = %d, want exactly 1 (rows: %v)",
			len(got), transcriptRoles(t, store, sid))
	}
	// The next turn's history is built from the transcript, so the reminder is
	// visible to it.
	history, err := store.ListTranscriptMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list transcript: %v", err)
	}
	if !carriesReminder(history) {
		t.Fatalf("the next turn's history carries no reminder: %v", transcriptMessageRoles(history))
	}
}

// gateSnapshotLLM asks for one gated call and then answers, keeping every
// request it was handed.
type gateSnapshotLLM struct {
	received [][]llm.Message
	calls    int
}

func (m *gateSnapshotLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.received = append(m.received, append([]llm.Message(nil), messages...))
	m.calls++
	if m.calls == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-gated", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

// The snapshot an approval gate stores carries the reminder the request was
// sent with, ahead of the assistant row it parks: the surface writes that
// snapshot, and a reminder missing from it was never persisted at all. The
// approval continuation then lands one assistant row per call id, with no
// orphan and the reminder in its one place.
func TestAdoptedReminderGateSnapshotCarriesReminder(t *testing.T) {
	const sid = "adopted-reminder-gate"
	home := t.TempDir()
	setMode(t, home, sid, state.ModePlan, 0)
	store, runID := newProgressStore(t, sid)
	if _, err := store.Append(context.Background(), sid, llm.RoleUser, "go"); err != nil {
		t.Fatalf("store opener: %v", err)
	}
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID:   "act-gate",
				ActionKind: "gated",
				ToolName:   "gated",
				ToolInput:  map[string]any{},
			}
		}
		return "tool-output", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}

	inner := &gateSnapshotLLM{}
	w := wrapToolOrchestrationLLMWithProgress(wrapPlanModeLLM(inner, home), st, "", store,
		func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())

	_, err = w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{gated})
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if len(rae.SessionSnapshot) == 0 {
		t.Fatal("the gate stored no snapshot")
	}
	if !carriesReminder(rae.SessionSnapshot) {
		t.Fatalf("the gate's snapshot carries no reminder: %v", transcriptMessageRoles(rae.SessionSnapshot))
	}
	// The surface's own write of that snapshot.
	if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, rae.SessionSnapshot, "gpt-main", ""); err != nil {
		t.Fatalf("persist snapshot: %v", err)
	}
	rows := storedReminderRows(t, store, sid)
	if len(rows) != 1 {
		t.Fatalf("stored reminders after the gate = %d, want 1 (rows: %v)",
			len(rows), transcriptRoles(t, store, sid))
	}

	// Approval continuation: the same conversation resumes on that snapshot.
	resumeCtx := toolpkg.WithApprovedActionID(execCtx, rae.ActionID)
	resumeCtx = toolpkg.WithToolApprovalResume(resumeCtx, &toolpkg.ToolApprovalResumeState{Session: rae.SessionSnapshot})
	res, rerr := w.Execute(resumeCtx, []llm.Message{llm.UserMessage(llm.Text("ignored"))}, []*llm.Tool{gated})
	if rerr != nil {
		t.Fatalf("resume execute: %v", rerr)
	}
	if len(res.Session) > 0 {
		if err := store.AppendMessageSequenceForRun(context.Background(), sid, runID, res.Session, "gpt-main", ""); err != nil {
			t.Fatalf("persist resumed turn: %v", err)
		}
	}
	calls := storedCallRowIDs(t, store, sid)
	if got := calls["call-gated"]; len(got) != 1 {
		t.Fatalf("assistant rows naming call-gated = %d, want exactly 1 (rows: %v)",
			len(got), transcriptRoles(t, store, sid))
	}
	rows = storedReminderRows(t, store, sid)
	if len(rows) != 1 {
		t.Fatalf("stored reminders after the continuation = %d, want 1 (rows: %v)",
			len(rows), transcriptRoles(t, store, sid))
	}
	if rows[0].RowID > calls["call-gated"][0] {
		t.Fatalf("reminder row %d sits after the assistant row %d it preceded", rows[0].RowID, calls["call-gated"][0])
	}
	// Exactly one tool row answers that call — no orphan, no duplicate.
	all, lerr := store.ListAllMessages(context.Background(), sid, 0)
	if lerr != nil {
		t.Fatalf("list rows: %v", lerr)
	}
	toolRows := 0
	for _, row := range all {
		if row.Role == llm.RoleTool {
			toolRows++
		}
	}
	if toolRows != 1 {
		t.Fatalf("tool rows = %d, want exactly the one answering call-gated (rows: %v)",
			toolRows, transcriptRoles(t, store, sid))
	}
}

// TestFailedCallNamesTheToolOnceForTheModelAndBaresTheCardReason pins D3's
// wording: the handler's error is the reason alone, the model reads the tool's
// name once (from the wrapper), the card reader gets the same bare reason, and
// the stop and the gate are still found by type.
func TestFailedCallNamesTheToolOnceForTheModelAndBaresTheCardReason(t *testing.T) {
	newToolMap := func(t *testing.T, name string, handler func(context.Context) (string, error)) map[string]*llm.Tool {
		t.Helper()
		entry, err := llm.NewTool(name, "test tool", func(ctx context.Context, _ *struct{}) (string, error) {
			return handler(ctx)
		})
		if err != nil {
			t.Fatalf("NewTool(%s): %v", name, err)
		}
		return map[string]*llm.Tool{name: entry}
	}
	call := func(name string) llm.ToolCall {
		return llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: "{}"}}
	}

	// An ordinary handler failure: the error is the bare reason, the model's
	// sentence names the tool once, and the card's reason is the same text.
	failed := newToolMap(t, "explode", func(context.Context) (string, error) {
		return "", errors.New("boom")
	})
	_, _, _, handlerErr := executeToolHandler(context.Background(), failed, call("explode"))
	if handlerErr == nil {
		t.Fatal("a failing handler must report an error")
	}
	if got, want := handlerErr.Error(), "boom"; got != want {
		t.Fatalf("handler error = %q, want %q", got, want)
	}
	modelText := llm.TextContent(toolResultMessage(orchestratedToolResult{index: 0, call: call("explode"), err: handlerErr}).Parts...)
	if got, want := modelText, "Error executing tool 'explode': boom"; got != want {
		t.Fatalf("model-facing text = %q, want %q", got, want)
	}
	if _, errText, _, _ := toolCompletedPayload(context.Background(), nil, nil, handlerErr, nil); errText != "boom" {
		t.Fatalf("card reason = %q, want the bare reason", errText)
	}

	// A stop keeps its identity through the executor: it is what tells a
	// surface the call ended early rather than failed.
	stopped := newToolMap(t, "stopper", func(context.Context) (string, error) {
		return "", context.Canceled
	})
	_, _, _, stopErr := executeToolHandler(context.Background(), stopped, call("stopper"))
	if !errors.Is(stopErr, context.Canceled) {
		t.Fatalf("the executor lost the stop: %v", stopErr)
	}
	if _, errText, _, _ := toolCompletedPayload(context.Background(), nil, nil, stopErr, nil); errText != "context canceled" {
		t.Fatalf("stopped call reason = %q, want the stop's own words", errText)
	}

	// An approval gate still blanks the reason: its own card carries the
	// question, so an error line beside it would say nothing.
	gated := newToolMap(t, "gate", func(context.Context) (string, error) {
		return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "gate", ToolName: "gate"}
	})
	_, _, _, gateErr := executeToolHandler(context.Background(), gated, call("gate"))
	_, errText, actionID, actionKind := toolCompletedPayload(context.Background(), nil, nil, gateErr, nil)
	if errText != "" {
		t.Fatalf("gate reason = %q, want it blanked", errText)
	}
	if actionID != "act-1" || actionKind != "gate" {
		t.Fatalf("gate identity = (%q, %q), want act-1/gate", actionID, actionKind)
	}
}

// ---------------------------------------------------------------------------
// Plan 450: a writer that runs before the loop adopts a mid-turn compaction
// must build its rows on the checkpoint, never on the pre-compaction history.
// ---------------------------------------------------------------------------

// checkpointLeakFixture is the shape the incident had: a stored pre-compaction
// history whose first user message the checkpoint keeps, and the replacement the
// inner wrapper hands the loop to adopt.
type checkpointLeakFixture struct {
	t           *testing.T
	sid         string
	store       *state.SessionStore
	runID       string
	pre         []llm.Message
	replacement []llm.Message
}

func newCheckpointLeakFixture(t *testing.T, sid string) checkpointLeakFixture {
	t.Helper()
	store, runID := newProgressStore(t, sid)
	pre := []llm.Message{
		llm.UserMessage(llm.Text("task")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("old work")},
			llm.ToolCall{ID: "call-old", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "note", Arguments: "{}"}}),
		llm.ToolResultMessage("call-old", llm.Text("old result")),
		llm.UserMessage(llm.Text("old follow-up")),
	}
	if err := store.AppendMessageSequence(context.Background(), sid, pre, "gpt-main", ""); err != nil {
		t.Fatalf("seed the pre-compaction history: %v", err)
	}
	replacement := []llm.Message{
		llm.UserMessage(llm.Text("summary of the earlier turns")),
		llm.UserMessage(llm.Text("task")),
		{Compaction: &llm.CompactionState{Type: "compaction", ID: "cmp_1", EncryptedContent: "opaque"}},
	}
	return checkpointLeakFixture{t: t, sid: sid, store: store, runID: runID, pre: pre, replacement: replacement}
}

// compact does what recoverableLLM's compaction does, in its order: the
// checkpoint boundary is committed to the transcript first, then the
// replacement is handed to the loop through the adoption sink.
func (fx checkpointLeakFixture) compact(ctx context.Context) {
	fx.t.Helper()
	if err := fx.store.AppendCompactCheckpoint(context.WithoutCancel(ctx), fx.sid, "Session compacted", state.CompactBoundaryPart{
		Trigger: "auto", Strategy: "remote_v2", ReplacementHistory: fx.replacement,
		WindowNumber: 1, FirstWindowID: "w1", PreviousWindowID: "w1", WindowID: "w2",
	}, 0, 0); err != nil {
		fx.t.Fatalf("commit the compaction checkpoint: %v", err)
	}
	recordCompactionAdoption(ctx, fx.replacement)
}

func isPreCompactionText(text string) bool {
	switch strings.TrimSpace(text) {
	case "old work", "old result", "old follow-up":
		return true
	}
	return false
}

// storedCallIDCounts counts each tool call id per row kind — an assistant row
// that made the call, and a tool row that answers it. A pre-compaction id
// appearing more than once per kind is the leak: the tail was written again
// after the checkpoint boundary.
func storedCallIDCounts(t *testing.T, store *state.SessionStore, sid string) map[string]int {
	t.Helper()
	rows, err := store.ListAllMessages(context.Background(), sid, 0)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	counts := map[string]int{}
	for _, row := range rows {
		msg, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			continue
		}
		switch strings.TrimSpace(msg.Role) {
		case llm.RoleTool:
			if id := strings.TrimSpace(msg.ToolCallID); id != "" {
				counts["tool:"+id]++
			}
		case llm.RoleAssistant:
			for _, tc := range msg.ToolCalls {
				if id := strings.TrimSpace(tc.ID); id != "" {
					counts["assistant:"+id]++
				}
			}
		}
	}
	return counts
}

// assertNoPreCompactionLeak is the incident's shape: the pre-compaction tail
// appears exactly once, and the projected context the next request is built
// from carries none of it.
func assertNoPreCompactionLeak(t *testing.T, fx checkpointLeakFixture) {
	t.Helper()
	counts := storedCallIDCounts(t, fx.store, fx.sid)
	for _, key := range []string{"assistant:call-old", "tool:call-old"} {
		if counts[key] != 1 {
			t.Fatalf("the pre-compaction %s row appears %d times, want only the seeded row: %v", key, counts[key], counts)
		}
	}
	rows, err := fx.store.ListRecentMessages(context.Background(), fx.sid, 200)
	if err != nil {
		t.Fatalf("list the projected context: %v", err)
	}
	for _, row := range rows {
		if isPreCompactionText(row.Content) {
			t.Fatalf("the projected context carries the pre-compaction row %q after the checkpoint: %+v", row.Content, rows)
		}
	}
}

// checkpointScriptLLM plays the inner model of the incident from a script.
type checkpointScriptLLM struct {
	calls  int
	script []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error)
}

func (m *checkpointScriptLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	i := m.calls
	m.calls++
	if i >= len(m.script) {
		return nil, fmt.Errorf("script exhausted at call %d", i+1)
	}
	return m.script[i](ctx, llm.StreamSinkFrom(ctx))
}

func answerText(text string) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func TestBeforeStartWritesTheCheckpointNotThePreCompactionSession(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-beforestart")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})
	note, err := llm.NewTool("note", "note", func(context.Context, *struct{}) (string, error) { return "noted", nil })
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}
	call := streamCall("call-new", "note")

	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			sink.OnToolCallReady(call)
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) { return answerText("done") },
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink())

	if _, err := w.Execute(execCtx, fx.pre, []*llm.Tool{note}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	assertNoPreCompactionLeak(t, fx)
}

// The flush beforeStart runs must add exactly one row — the provisional
// assistant message. Anything else means the reconciler found no anchor in the
// checkpoint and re-appended a tail after the new boundary.
func TestBeforeStartWritesExactlyOneRow(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-onerow")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})
	note, err := llm.NewTool("note", "note", func(context.Context, *struct{}) (string, error) { return "noted", nil })
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}
	call := streamCall("call-new", "note")

	rowsBeforeFlush, rowsAfterFlush := -1, -1
	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			rowsBeforeFlush = transcriptRowCount(t, fx.store, fx.sid)
			sink.OnToolCallReady(call)
			rowsAfterFlush = transcriptRowCount(t, fx.store, fx.sid)
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) { return answerText("done") },
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink())

	if _, err := w.Execute(execCtx, fx.pre, []*llm.Tool{note}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if rowsBeforeFlush < 0 || rowsAfterFlush < 0 {
		t.Fatal("the streamed call never reached beforeStart")
	}
	if got := rowsAfterFlush - rowsBeforeFlush; got != 1 {
		t.Fatalf("the provisional flush added %d rows, want exactly the 1 provisional assistant row", got)
	}
	// The pre-compaction rows are still there, once each: a smaller flush must
	// not have been bought by writing something else instead.
	if total, seeded := transcriptRowCount(t, fx.store, fx.sid), len(fx.pre)+1; total < seeded {
		t.Fatalf("the transcript holds %d rows, fewer than the %d seeded plus the boundary", total, seeded)
	}
	assertNoPreCompactionLeak(t, fx)
}

// A skill-carrying steer publishes its card on the goroutine that committed,
// while the loop is parked inside the model call: that flush must build on the
// checkpoint too.
func TestSteerCommitFlushWritesTheCheckpoint(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-steercommit")

	skillDir := t.TempDir()
	skillPath := filepath.Join(skillDir, "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview carefully."), 0o644); err != nil {
		t.Fatal(err)
	}

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})
	rt := NewTurnInputRuntime()
	q := NewInputQueue()
	q.Attach(rt)
	note, err := llm.NewTool("note", "note", func(context.Context, *struct{}) (string, error) {
		// The person steers while the tool runs, so the delivery is taken at
		// the boundary this batch ends on.
		if !q.Steer(Input{Text: "/review", Display: "/review", Parts: []llm.ContentPart{llm.Text("review it")}, SkillName: "review", SkillPath: skillPath}) {
			t.Fatal("the skill steer was refused")
		}
		return "noted", nil
	})
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}
	call := streamCall("call-new", "note")

	committed := false
	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			if sink.OnResponseStarted != nil {
				sink.OnResponseStarted()
			}
			committed = true
			return answerText("done")
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := WithTurnInputRuntime(
		llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink()),
		rt,
	)

	if _, err := w.Execute(execCtx, fx.pre, []*llm.Tool{note}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !committed {
		t.Fatal("the second call never reached its response boundary")
	}
	assertNoPreCompactionLeak(t, fx)
}

// A turn cancelled while its call is still streaming settles the tools it
// started and writes the exchange. That write must adopt the checkpoint the
// call published, or the cancellation persists the pre-compaction tail.
func TestCancelledCallAfterCompactionWritesTheCheckpoint(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx := newCheckpointLeakFixture(t, "checkpoint-cancelled")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})
	note, err := llm.NewTool("note", "note", func(ctx context.Context, _ *struct{}) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}
	call := streamCall("call-new", "note")

	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			sink.OnToolCallReady(call)
			cancel()
			return nil, context.Canceled
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink())

	if _, err := w.Execute(execCtx, fx.pre, []*llm.Tool{note}); err == nil {
		t.Fatal("a cancelled call must end the turn with an error")
	}
	assertNoPreCompactionLeak(t, fx)
}

// A call that fails without producing anything leaves the capture the
// cancelled-turn persisters write. That capture must be the checkpoint.
func TestFailedCallAfterCompactionCapturesTheCheckpoint(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-failed")

	st := toolpkg.NewState(t.TempDir())
	capture := NewPartialSessionCapture()
	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, _ *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			return nil, errors.New("provider said no")
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := WithPartialSessionCapture(
		llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink()),
		capture,
	)

	if _, err := w.Execute(execCtx, fx.pre, nil); err == nil {
		t.Fatal("a failed call must end the turn with an error")
	}
	captured := capture.Snapshot()
	if len(captured) != len(fx.replacement) {
		t.Fatalf("the capture holds %d messages, want the %d-row checkpoint: %v", len(captured), len(fx.replacement), roles(captured))
	}
	for _, msg := range captured {
		if isPreCompactionText(msg.TextContent()) {
			t.Fatalf("the capture still holds the pre-compaction row %q: %v", msg.TextContent(), roles(captured))
		}
	}
}

// hookTranscriptPathKey rebuilds tool's unexported context key for the hook
// transcript path. No production caller sets that value, so the stop-hook
// re-ask is reachable only from a test that constructs the key itself; the key
// type is read back off a value an exported setter stored.
func hookTranscriptPathKey(t *testing.T) any {
	t.Helper()
	field := reflect.ValueOf(toolpkg.WithHookAgentID(context.Background(), "probe")).Elem().FieldByName("key")
	if !field.IsValid() {
		t.Fatal("a context value carries no key field to read the key type from")
	}
	stored := reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Interface()
	keyType := reflect.TypeOf(stored)
	if keyType.Kind() != reflect.String {
		t.Fatalf("tool context key type = %v, want a string kind", keyType)
	}
	return reflect.ValueOf("forebrain_hook_transcript_path").Convert(keyType).Interface()
}

// The stop hook's re-ask goes through the whole chain, so it can compact. The
// answer the turn ends on must be assembled from the checkpoint that re-ask
// published, not from the history the loop still held.
func TestStopHookReaskAdoptsTheCheckpoint(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-stophook")

	st := toolpkg.NewState(t.TempDir())
	st.SetRuntimeValue("hooks_runtime", &hook.Runtime{
		Home: t.TempDir(),
		Cfg: &appcfg.Root{Hooks: appcfg.HooksSettings{
			hook.EventStop: {{Hooks: []appcfg.HookCommand{{
				Type:    appcfg.HookTypeCommand,
				Command: `echo '{"hookSpecificOutput":{"hookEventName":"Stop","additionalContext":"keep going"}}'`,
			}}}},
		}},
	})

	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(context.Context, *llm.StreamSink) (*llm.Result, error) { return answerText("first answer") },
		func(ctx context.Context, _ *llm.StreamSink) (*llm.Result, error) {
			fx.compact(ctx)
			return answerText("second answer")
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", fx.store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, fx.runID), fx.sid), streamTestSink())
	execCtx = context.WithValue(execCtx, hookTranscriptPathKey(t), filepath.Join(t.TempDir(), "transcript.jsonl"))

	res, err := w.Execute(execCtx, fx.pre, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want the stop hook's re-ask as the second call", inner.calls)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "second answer" {
		t.Fatalf("result = %+v, want the re-ask's answer", res)
	}
	for _, msg := range res.Session {
		if isPreCompactionText(msg.TextContent()) {
			t.Fatalf("Result.Session still carries the pre-compaction row %q: %v", msg.TextContent(), roles(res.Session))
		}
	}
	if len(res.Session) != len(fx.replacement)+1 {
		t.Fatalf("Result.Session = %v, want the checkpoint plus the answer", roles(res.Session))
	}
}

// An approval gate parks the run on a tool call and stores the session it was
// holding. When the run resumes, that snapshot is replayed verbatim so a
// provider's implicit prefix cache keeps serving — but only while it still
// describes the conversation the projection describes. A snapshot taken before
// a mid-turn compaction is older than the checkpoint the projection now starts
// from: replaying it puts the pre-compaction rows back after the boundary, and
// the request carries a history the transcript no longer has.
func TestResumeAfterACompactionRebuildsFromTheProjection(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-resume")
	if err := fx.store.AppendCompactCheckpoint(ctx, fx.sid, "Session compacted", state.CompactBoundaryPart{
		Trigger: "auto", Strategy: "remote_v2", ReplacementHistory: fx.replacement,
		WindowNumber: 1, FirstWindowID: "w1", PreviousWindowID: "w1", WindowID: "w2",
	}, 0, 0); err != nil {
		t.Fatalf("commit the compaction checkpoint: %v", err)
	}
	projection, err := fx.store.ListTranscriptMessages(ctx, fx.sid, 200)
	if err != nil {
		t.Fatalf("read the projection: %v", err)
	}

	pending := llm.AssistantMessage([]llm.ContentPart{llm.Text("about to ask")},
		llm.ToolCall{ID: "call-gate", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "note", Arguments: "{}"}})
	// The gate's snapshot: the pre-compaction history the loop was holding when
	// it parked, plus the row it parked on.
	snapshot := append(append([]llm.Message(nil), fx.pre...), pending)
	resumeCtx := toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot})

	var w toolOrchestrationLLM
	got, ok := w.consumeResumeSnapshot(resumeCtx, projection)
	if !ok {
		t.Fatal("the resume snapshot was not consumed")
	}
	for _, msg := range got.session {
		if isPreCompactionText(msg.TextContent()) {
			t.Fatalf("the resumed session replayed the pre-compaction row %q after the checkpoint: %v", msg.TextContent(), roles(got.session))
		}
	}
	if len(got.session) != len(projection)+1 {
		t.Fatalf("resumed session = %v, want the projection plus the parked row", roles(got.session))
	}
	if !sameHistoryMessage(got.session[len(got.session)-1], pending) {
		t.Fatalf("the resumed session does not end with the parked row: %v", roles(got.session))
	}
	if len(got.pendingMsg.ToolCalls) != 1 || got.pendingMsg.ToolCalls[0].ID != "call-gate" {
		t.Fatalf("pending row = %+v, want the call the gate parked on", got.pendingMsg)
	}
}

// A resume rebuilt from the projection meets the row the surface persisted for
// the gate already in it, and behind that row what the resume turn added: its
// own input — the gated run's input, sent again as every surface submits a
// resume — and the environment message. Appending the snapshot's copy of the
// parked row after those put a user message between a tool_use and the result
// that answers it. MiniMax's Messages endpoint refuses that shape outright
// (HTTP 400 "invalid params, tool call result does not follow tool call
// (2013)") and the official one refuses it as a tool_use without its
// tool_result, so the turn died at every approval gate of a compacted session.
// The base ends at the parked row — the replay appends the results right after
// it — and a changed environment is delivered ahead of the parked call, where
// the verbatim replay delivers it.
func TestResumeAfterACompactionEndsTheBaseAtTheParkedRow(t *testing.T) {
	ctx := context.Background()
	fx := newCheckpointLeakFixture(t, "checkpoint-resume-parked-row")
	if err := fx.store.AppendCompactCheckpoint(ctx, fx.sid, "Session compacted", state.CompactBoundaryPart{
		Trigger: "auto", Strategy: "remote_v2", ReplacementHistory: fx.replacement,
		WindowNumber: 1, FirstWindowID: "w1", PreviousWindowID: "w1", WindowID: "w2",
	}, 0, 0); err != nil {
		t.Fatalf("commit the compaction checkpoint: %v", err)
	}
	pending := llm.AssistantMessage([]llm.ContentPart{llm.Text("about to ask")},
		llm.ToolCall{ID: "call-gate", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "note", Arguments: "{}"}})
	// What the gate left in the store: the run's input, then the parked row.
	gateRows := []llm.Message{llm.UserMessage(llm.Text("continue the plan")), pending}
	if err := fx.store.AppendMessageSequence(ctx, fx.sid, gateRows, "gpt-main", ""); err != nil {
		t.Fatalf("persist the gate's rows: %v", err)
	}
	projection, err := fx.store.ListTranscriptMessages(ctx, fx.sid, 200)
	if err != nil {
		t.Fatalf("read the projection: %v", err)
	}
	// What the resume turn adds behind them.
	environment := promptCacheEnvironmentMessage("<project_root>/current/project</project_root>", false)
	projection = append(projection, llm.UserMessage(llm.Text("continue the plan")), environment)

	// The gate's snapshot predates the checkpoint: the projection is the base.
	snapshot := append(append([]llm.Message(nil), fx.pre...), pending)
	resumeCtx := toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot})

	var w toolOrchestrationLLM
	got, ok := w.consumeResumeSnapshot(resumeCtx, projection)
	if !ok {
		t.Fatal("the resume snapshot was not consumed")
	}
	session := got.session
	parked, copies := -1, 0
	inputs := 0
	environmentIdx := -1
	for i, msg := range session {
		if sameHistoryMessage(msg, pending) {
			parked, copies = i, copies+1
		}
		if strings.TrimSpace(msg.TextContent()) == "continue the plan" {
			inputs++
		}
		if isPromptCacheEnvironmentMessage(msg) {
			if environmentIdx >= 0 {
				t.Fatalf("the resumed session carries the environment twice: %v", roles(session))
			}
			environmentIdx = i
			if msg.TextContent() != environment.TextContent() {
				t.Fatalf("environment = %q, want the current one", msg.TextContent())
			}
		}
	}
	if copies != 1 || parked != len(session)-1 {
		t.Fatalf("the resumed session must end with exactly one copy of the parked row: copies=%d parked=%d len=%d: %v",
			copies, parked, len(session), roles(session))
	}
	if inputs != 1 {
		t.Fatalf("the gated run's input appears %d times, want the stored row alone: %v", inputs, roles(session))
	}
	if environmentIdx < 0 || environmentIdx > parked {
		t.Fatalf("environment=%d parked=%d, want the environment ahead of the parked call: %v", environmentIdx, parked, roles(session))
	}
}

// The same resume through the loop, approved and denied: the request the model
// gets after the replay carries the parked row once, its result right after
// it, and nothing between the two — the pairing every Messages endpoint
// checks.
func TestToolOrchestrationResumeAfterACompactionKeepsTheParkedRowNextToItsResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		denied bool
		want   string
	}{
		{name: "approved", want: "tool-output"},
		{name: "denied", denied: true, want: toolpkg.RejectionText(false, "not now")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := toolpkg.NewState(t.TempDir())
			st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
			gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
				if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
					return "", &toolpkg.RequiresActionError{ActionID: "act-1", ActionKind: "gated", ToolName: "gated", ToolInput: map[string]any{}}
				}
				return "tool-output", nil
			})
			if err != nil {
				t.Fatalf("tool: %v", err)
			}
			inner := &captureLLM{}
			wrapped := wrapToolOrchestrationLLM(inner, st)

			call := llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}}
			pending := llm.AssistantMessage(nil, call)
			input := llm.UserMessage(llm.Text("implement the plan"))
			// The gate's snapshot: the live session carried a reminder the store
			// never wrote, so it no longer describes the projection.
			snapshot := []llm.Message{llm.SystemMessage("system"), input, llm.UserMessage(llm.Text("PLAN MODE ACTIVE")), pending}
			// The projection the resume is handed: the checkpoint, the run's
			// input, the parked row the surface persisted for the gate, then what
			// the resume turn added behind it.
			projection := []llm.Message{
				llm.SystemMessage("system"),
				input,
				{Compaction: &llm.CompactionState{Type: "compaction", ID: "cmp_1", EncryptedContent: "opaque"}},
				pending,
				llm.UserMessage(llm.Text("implement the plan")),
				promptCacheEnvironmentMessage("<project_root>/current/project</project_root>", false),
			}

			ctx := context.Background()
			if tc.denied {
				ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot, Denied: true, DenyReason: "not now"})
			} else {
				ctx = toolpkg.WithApprovedActionID(ctx, "act-1")
				ctx = toolpkg.WithToolApprovalResume(ctx, &toolpkg.ToolApprovalResumeState{Session: snapshot})
			}
			if _, err := wrapped.Execute(ctx, projection, []*llm.Tool{gated}); err != nil {
				t.Fatalf("resume Execute: %v", err)
			}

			resumed := inner.messages
			parked, result, copies := -1, -1, 0
			for i, message := range resumed {
				if message.Role == llm.RoleAssistant && len(message.ToolCalls) > 0 && message.ToolCalls[0].ID == call.ID {
					parked, copies = i, copies+1
				}
				if message.Role == llm.RoleTool && message.ToolCallID == call.ID {
					result = i
				}
			}
			if copies != 1 || parked < 0 || result != parked+1 {
				t.Fatalf("the parked row must be followed at once by its result: copies=%d parked=%d result=%d: %v",
					copies, parked, result, roles(resumed))
			}
			if got := strings.TrimSpace(resumed[result].TextContent()); got != tc.want {
				t.Fatalf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

// The take guard used to clear the sink and then throw the replacement away
// when it was shorter than the steers the caller had just rolled back. The
// boundary is already committed, so a dropped replacement leaves the session
// describing a different conversation than every later projection. The
// replacement is adopted whatever its length.
func TestTakeGuardDoesNotDropTheReplacement(t *testing.T) {
	ctx := context.Background()
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})
	rt := NewTurnInputRuntime()
	q := NewInputQueue()
	q.Attach(rt)
	note, err := llm.NewTool("note", "note", func(context.Context, *struct{}) (string, error) {
		// Two steers are queued while the tool runs, so the delivery the next
		// call carries is longer than the replacement that call publishes.
		for _, text := range []string{"first steer", "second steer"} {
			if !q.Steer(Input{Text: text, Parts: []llm.ContentPart{llm.Text(text)}}) {
				t.Fatalf("steer %q was refused", text)
			}
		}
		return "noted", nil
	})
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}
	call := streamCall("call-new", "note")
	replacement := []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}

	inner := &checkpointScriptLLM{script: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(ctx context.Context, _ *llm.StreamSink) (*llm.Result, error) {
			recordCompactionAdoption(ctx, replacement)
			return nil, errors.New("provider said no")
		},
	}}
	capture := NewPartialSessionCapture()
	w := wrapToolOrchestrationLLM(inner, st)
	execCtx := WithPartialSessionCapture(WithTurnInputRuntime(ctx, rt), capture)
	pre := []llm.Message{
		llm.UserMessage(llm.Text("task")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("old work")}),
	}

	if _, err := w.Execute(execCtx, pre, []*llm.Tool{note}); err == nil {
		t.Fatal("a failed call must end the turn with an error")
	}
	captured := capture.Snapshot()
	if len(captured) != 1 || captured[0].TextContent() != "checkpoint" {
		t.Fatalf("the capture holds %v, want the replacement the failed call published", roles(captured))
	}
}

// TestToolDisplayStateCarriesFactsJSON pins the persisted display half of the
// double write: the same facts the canonical event carries are marshaled once
// more beside the legacy body, decodable, and about the same call — while the
// legacy fields keep their old shape exactly.
func TestToolDisplayStateCarriesFactsJSON(t *testing.T) {
	evt := toolpkg.StepEvent{
		Kind:     toolpkg.StepKindToolCompleted,
		StepID:   "step-1",
		ToolName: "shell",
		Input:    map[string]any{"command": "make"},
		Output:   map[string]any{"stdout": "hello\n", "exit_code": 0},
	}
	display := toolDisplayState(evt)
	if display.FactsJSON == "" || display.ToolMetaJSON == "" {
		t.Fatalf("display metadata = %+v, want facts and meta written", display)
	}
	facts, ok := toolpkg.ParseCardFacts([]byte(display.FactsJSON))
	if !ok {
		t.Fatalf("facts do not parse: %s", display.FactsJSON)
	}
	if facts.Tool != "shell" || facts.Status != "completed" {
		t.Fatalf("facts = %+v, want the completed shell call", facts)
	}
	if facts.Result == nil || facts.Result.Meta == nil {
		t.Fatalf("facts carry no meta: %+v", facts)
	}
}

// TestNotRunResultsCarryNotRunFacts pins the three never-ran writers: their
// facts say not_run and why, and carry no header facts — no surface draws
// these rows, so none may word them as a call that ran.
func TestNotRunResultsCarryNotRunFacts(t *testing.T) {
	call := llm.ToolCall{ID: "call-1", Function: llm.FunctionCall{Name: "shell", Arguments: `{}`}}
	for _, tc := range []struct {
		name   string
		reason string
		result orchestratedToolResult
	}{
		{"steer_preempted", toolpkg.CardReasonSteerPreempted, steerPreemptedResult(0, call)},
		{"cancelled_before_start", toolpkg.CardReasonCancelledBeforeStart, notStartedResult(0, call)},
		{"rejection_stopped", toolpkg.CardReasonRejectionStopped, rejectionStoppedResult(0, call)},
	} {
		display := tc.result.display
		if display == nil {
			t.Fatalf("%s: display = nil, want facts", tc.name)
		}
		facts, ok := toolpkg.ParseCardFacts([]byte(display.FactsJSON))
		if !ok {
			t.Fatalf("%s: facts do not parse: %s", tc.name, display.FactsJSON)
		}
		if facts.Status != "not_run" || facts.Reason != tc.reason {
			t.Fatalf("%s: facts = %+v, want not_run for %s", tc.name, facts, tc.reason)
		}
		if facts.Action != "" || facts.Result != nil {
			t.Fatalf("%s: a never-ran row carries no header or result facts: %+v", tc.name, facts)
		}
	}
}

// displayFactsOf parses the card facts a persisted display state carries, for
// assertions on facts-only rows.
func displayFactsOf(display *llm.ToolDisplayState) toolpkg.CardFacts {
	if display == nil {
		return toolpkg.CardFacts{}
	}
	facts, _ := toolpkg.ParseCardFacts([]byte(display.FactsJSON))
	return facts
}

// A turn's ToolApprovalResume marker drives only that resume's snapshot replay
// and continuation fence. Once replay runs — and for every tool the resumed
// loop executes afterwards — a tool's context must read as ordinary work, or
// nested runs mistake the parent turn's approval for their own resume and drop
// their own input (which transcriptSession.build suppresses on a resume).
func TestToolOrchestrationResumeDoesNotLeakResumeMarkerIntoTools(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "gated", Destructive: true})
	st.RegisterToolMeta(event.ToolMeta{Name: "probe", ReadOnly: true})

	gated, err := llm.NewTool("gated", "approval-gated tool", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{
				ActionID: "act-1", ActionKind: "gated", ToolName: "gated", ToolInput: map[string]any{},
			}
		}
		return "gated-ok", nil
	})
	if err != nil {
		t.Fatalf("gated tool: %v", err)
	}
	var mu sync.Mutex
	var probeResumeSeen []bool
	probe, err := llm.NewTool("probe", "records resume marker", func(ctx context.Context, _ *struct{}) (string, error) {
		mu.Lock()
		probeResumeSeen = append(probeResumeSeen, toolpkg.ToolApprovalResumeFromContext(ctx) != nil)
		mu.Unlock()
		return "probe-ok", nil
	})
	if err != nil {
		t.Fatalf("probe tool: %v", err)
	}

	// The gate parked a two-call batch with neither call answered, so resume
	// replays the approved call-1 and runs the never-started call-2 behind it.
	pending := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: `{}`}},
		llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`}},
	)
	afterReplay := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-3", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`},
	})
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("turn finished")})
	inner := &scriptedRoundLLM{results: []*llm.Result{{Message: &afterReplay}, {Message: &answer}}}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	begins, ends := 0, 0
	resumeState := &toolpkg.ToolApprovalResumeState{
		Session: []llm.Message{
			llm.UserMessage(llm.Text("original task")),
			pending,
		},
		BeginContinuation: func(context.Context) error { begins++; return nil },
		EndContinuation:   func(context.Context) { ends++ },
	}
	ctx := toolpkg.WithApprovedActionID(context.Background(), "act-1")
	ctx = toolpkg.WithToolApprovalResume(ctx, resumeState)
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("original task"))}, []*llm.Tool{gated, probe})
	if err != nil {
		t.Fatalf("resume Execute: %v", err)
	}
	if res == nil || res.Message == nil || llm.TextContent(res.Message.Parts...) != "turn finished" {
		t.Fatalf("result = %+v, want the scripted answer", res)
	}
	mu.Lock()
	seen := append([]bool(nil), probeResumeSeen...)
	mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("probe ran %d times on resume, want twice (once in replay, once in the loop)", len(seen))
	}
	for i, got := range seen {
		if got {
			t.Fatalf("tool call %d saw the turn's ToolApprovalResume marker; resume state leaked into tool execution", i)
		}
	}
	if begins != 1 || ends != 1 {
		t.Fatalf("continuation fence begin/end = %d/%d, want 1/1", begins, ends)
	}

	if got := toolpkg.ToolApprovalResumeFromContext(toolpkg.WithToolApprovalResume(ctx, nil)); got != nil {
		t.Fatalf("WithToolApprovalResume(ctx, nil) left marker %+v, want nil", got)
	}
}

// The citation tool's unit fixtures: a raw tool with the real name and the
// real validator's behavior, so the orchestration tests exercise the merge and
// the turn end on the same call shape production executes. The canonical UUID
// is citationTestRolloutID, declared beside the merge tests in
// memory_llm_test.go.

func newCitationTestTool(t *testing.T) *llm.Tool {
	t.Helper()
	st, err := llm.NewRawTool(memory.MemoryCitationToolName, "test citation tool", map[string]any{"type": "object"}, func(ctx context.Context, arguments string) (any, error) {
		valid, _, _ := memory.ValidateCitationToolArgs(json.RawMessage(arguments))
		return memory.MemoryCitationToolResultText(len(valid)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func citationAnswerAttempt(text string) func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
	return func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta(text)
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)}, llm.ToolCall{
			ID:   "call-cite",
			Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{
				Name: memory.MemoryCitationToolName,
				Arguments: `{"entries":[{"path":"MEMORY.md","line_start":10,"line_end":12,"note":"root cause"}],` +
					`"rollout_ids":["` + citationTestRolloutID + `"]}`,
			},
		})
		return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 12}}, nil
	}
}

// TestCitationToolResultEndsTurnCleanly walks the new citation channel's turn
// shape: the answer text and the citation call arrive together, the tool
// executes, and the turn ends on that answer — no second provider call, the
// returned copy without tool calls (so agent.go's lastMessage path reports the
// answer and its provenance), and the session/transcript holding the original
// message with its call exactly once, followed by the tool result.
func TestCitationToolResultEndsTurnCleanly(t *testing.T) {
	const sid = "citation-tool-ends-turn"
	store, runID := newProgressStore(t, sid)
	ms := newCitationTestStore(t)
	provider := &streamFailLLM{attempts: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		citationAnswerAttempt("修复完成。"),
	}}
	w := wrapToolOrchestrationLLMWithProgress(provider, toolpkg.NewState(t.TempDir()), "", store, func(context.Context) string { return "kmodel" })
	if o, ok := w.(*toolOrchestrationLLM); ok {
		o.memoryStore = ms
	} else {
		t.Fatalf("wrapToolOrchestrationLLMWithProgress returned %T", w)
	}

	citation := newCitationTestTool(t)
	toolpkg.NewState(t.TempDir()).RegisterToolMeta(event.ToolMeta{Name: memory.MemoryCitationToolName, ReadOnly: true})

	var base = &llm.StreamSink{
		OnDelta:         func(string) {},
		OnMessageStop:   func() {},
		OnToolCallReady: func(llm.ToolCall) {},
	}
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
		base,
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("修复 user_interaction"))}, []*llm.Tool{citation})
	if err != nil {
		t.Fatalf("Execute error = %v, want the citation turn to end normally", err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1 (the citation call ends the turn)", provider.calls)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("result missing: %+v", res)
	}
	if len(res.Message.ToolCalls) != 0 {
		t.Fatalf("returned message still carries %d tool calls; agent.go would re-execute them", len(res.Message.ToolCalls))
	}
	if got := res.Message.TextContent(); got != "修复完成。" {
		t.Fatalf("answer text = %q", got)
	}
	mergedCitation := res.Message.MemoryCitation
	if mergedCitation == nil || len(mergedCitation.Entries) != 1 || mergedCitation.Entries[0].Path != "MEMORY.md" ||
		mergedCitation.Entries[0].LineStart != 10 || mergedCitation.Entries[0].LineEnd != 12 {
		t.Fatalf("MemoryCitation = %#v, want the merged entry", mergedCitation)
	}
	if len(mergedCitation.RolloutIDs) != 1 || mergedCitation.RolloutIDs[0] != citationTestRolloutID {
		t.Fatalf("RolloutIDs = %#v, want the canonical id", mergedCitation.RolloutIDs)
	}

	// The session holds the original message with its tool call exactly once,
	// followed by the citation tool's result.
	assistantCalls := 0
	for i, msg := range res.Session {
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) == 1 {
			assistantCalls++
			if i+1 >= len(res.Session) || res.Session[i+1].Role != llm.RoleTool {
				t.Fatalf("the citation call's result is not the row behind it: session roles = %v", roles(res.Session))
			}
		}
	}
	if assistantCalls != 1 {
		t.Fatalf("session holds %d assistant messages with the citation call, want 1", assistantCalls)
	}

	rows, listErr := store.ListAllMessages(context.Background(), sid, 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	found := false
	for _, row := range rows {
		if row.Role == llm.RoleAssistant && strings.Contains(row.Content, "修复完成。") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the answer never reached the transcript: %d rows", len(rows))
	}
}

// TestCitationToolOnlyCallWithoutAnswerContinuesLoop reproduces a model that
// reports memory citations in its own tool-call message with NO answer text:
// ending the turn there would hand agent.go a call-free copy with zero text
// parts and end the conversation on the tool card alone. The loop must run on
// to ask the model for its answer, and deliver that text.
func TestCitationToolOnlyCallWithoutAnswerContinuesLoop(t *testing.T) {
	const sid = "citation-tool-no-answer-text"
	store, runID := newProgressStore(t, sid)
	ms := newCitationTestStore(t)
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("已提交到 dev：a7a84363")})
	provider := &streamFailLLM{attempts: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil,
				llm.ToolCall{ID: "call-cite", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
					Name: memory.MemoryCitationToolName,
					Arguments: `{"entries":[{"path":"MEMORY.md","line_start":10,"line_end":12,"note":"rule"}],` +
						`"rollout_ids":["` + citationTestRolloutID + `"]}`},
				},
			)
			return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 9}}, nil
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			if sink != nil && sink.OnDelta != nil {
				sink.OnDelta("已提交到 dev：a7a84363")
			}
			return &llm.Result{Message: &answer, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 6}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(provider, toolpkg.NewState(t.TempDir()), "", store, func(context.Context) string { return "kmodel" })
	if o, ok := w.(*toolOrchestrationLLM); ok {
		o.memoryStore = ms
	} else {
		t.Fatalf("wrapToolOrchestrationLLMWithProgress returned %T", w)
	}
	citation := newCitationTestTool(t)
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
		&llm.StreamSink{OnDelta: func(string) {}, OnMessageStop: func() {}},
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("提交"))}, []*llm.Tool{citation})
	if err != nil {
		t.Fatalf("Execute error = %v, want the turn to run on to its answer", err)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (a citation-only call with no answer text must not end the turn)", provider.calls)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "已提交到 dev：a7a84363" {
		t.Fatalf("final result = %+v, want the follow-up answer text", res)
	}
	rolesSeen := roles(res.Session)
	last := res.Session[len(res.Session)-1]
	if last.Role != llm.RoleAssistant || last.TextContent() != "已提交到 dev：a7a84363" {
		t.Fatalf("session does not end on the final answer: roles=%v last=%+v", rolesSeen, last)
	}

	rows, listErr := store.ListAllMessages(context.Background(), sid, 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	foundAnswer := false
	for _, row := range rows {
		if row.Role == llm.RoleAssistant && strings.Contains(row.Content, "已提交到 dev：a7a84363") {
			foundAnswer = true
		}
	}
	if !foundAnswer {
		t.Fatalf("the final answer never reached the transcript: %d rows", len(rows))
	}
}

// TestCitationToolMixedBatchContinuesTheLoop pins the mixed batch: a citation
// call beside another tool continues the loop normally, the model sees both
// results, and the citation entries are already merged on the message that
// carried the call.
func TestCitationToolMixedBatchContinuesTheLoop(t *testing.T) {
	const sid = "citation-tool-mixed-batch"
	store, runID := newProgressStore(t, sid)
	ms := newCitationTestStore(t)
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("both done")})
	provider := &streamFailLLM{attempts: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil,
				llm.ToolCall{ID: "call-cite", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
					Name: memory.MemoryCitationToolName,
					Arguments: `{"entries":[{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"x"}],` +
						`"rollout_ids":["` + citationTestRolloutID + `"]}`},
				},
				llm.ToolCall{ID: "call-probe", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "probe", Arguments: `{}`}},
			)
			return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 9}}, nil
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			return &llm.Result{Message: &answer, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 4}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(provider, toolpkg.NewState(t.TempDir()), "", store, func(context.Context) string { return "kmodel" })
	if o, ok := w.(*toolOrchestrationLLM); ok {
		o.memoryStore = ms
	}
	probe, err := llm.NewTool("probe", "probe tool", func(ctx context.Context, _ *struct{}) (string, error) {
		return "probe-ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	citation := newCitationTestTool(t)
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
		&llm.StreamSink{OnDelta: func(string) {}, OnMessageStop: func() {}},
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("task"))}, []*llm.Tool{citation, probe})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (a mixed batch continues the loop)", provider.calls)
	}
	if res.Message == nil || res.Message.TextContent() != "both done" {
		t.Fatalf("result = %+v, want the second response's answer", res.Message)
	}
	merged := false
	for _, msg := range res.Session {
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) == 2 && msg.MemoryCitation != nil && len(msg.MemoryCitation.Entries) == 1 {
			merged = true
		}
	}
	if !merged {
		t.Fatalf("the citation entries never merged onto the message that carried the call")
	}
}

// When a genuinely blank billed attempt is re-sent invisibly, its dead
// thinking blocks must not stay behind in the transcript or on surfaces — and
// the resend itself must still announce no visible retry line (plan 175).
func TestBlankOutputResendWithdrawsDeadAttemptThinking(t *testing.T) {
	const sid = "blank-retry-withdraws-thinking"
	store, runID := newProgressStore(t, sid)
	provider := &streamFailLLM{attempts: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnReasoningDelta("dead attempt thought")
			sink.OnReasoningDone()
			return blankBilledResult("stop"), nil
		},
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnReasoningDelta("accepted attempt thought")
			sink.OnReasoningDone()
			sink.OnDelta("the real answer")
			sink.OnTextBlockDone()
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("the real answer")})
			return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{OutputTokens: 12}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(
		wrapBlankOutputRetryLLM(provider, nil), toolpkg.NewState(t.TempDir()), "", store,
		func(context.Context) string { return "kmodel" },
	)

	var retryNotes []llm.TransportRetry
	base := &llm.StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(llm.ToolCall) {},
		OnMessageStop:    func() {},
		OnTransportRetry: func(tr llm.TransportRetry) { retryNotes = append(retryNotes, tr) },
	}
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
		base,
	)
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want retry recovery", err)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
	if res == nil || res.Message.TextContent() != "the real answer" {
		t.Fatalf("answer = %v, want the second attempt's text", res)
	}
	thoughts := reasoningRowContents(t, store, sid)
	if len(thoughts) != 1 || !strings.Contains(thoughts[0], "accepted attempt thought") {
		t.Fatalf("reasoning rows = %v, want only the accepted attempt's thought", thoughts)
	}
	for _, tr := range retryNotes {
		if !tr.Cleared || tr.Err != nil {
			t.Fatalf("blank-output resend leaked a visible retry notice: %+v", tr)
		}
	}
}

// Partial whitespace streamed without a finished block leaves stream progress
// at ProgressPartialOutput: resend-safe for the blank-output layer, and never
// an excuse for the outer network retry to re-run the blank-output loop again.
func TestBlankBilledPartialOutputIsNotResentByNetworkRetry(t *testing.T) {
	const sid = "blank-partial-no-network-resend"
	store, runID := newProgressStore(t, sid)
	inner := &repeatBlankLLM{}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
		return nil, false, nil
	}}, 3, 0)
	w := wrapToolOrchestrationLLMWithProgress(recoverable, toolpkg.NewState(t.TempDir()), "", store, func(context.Context) string { return "kmodel" })
	base := &llm.StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(llm.ToolCall) {},
		OnMessageStop:    func() {},
	}
	execCtx := llm.WithStreamSink(
		llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid),
		base,
	)
	_, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || err.Error() != blankOutputMessage {
		t.Fatalf("Execute error = %v, want %q", err, blankOutputMessage)
	}
	if inner.calls != blankOutputRetryAttempts {
		t.Fatalf("physical calls = %d, want exactly %d (network retry re-sent the blank chain)", inner.calls, blankOutputRetryAttempts)
	}
}

type repeatBlankLLM struct{ calls int }

func (r *repeatBlankLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	r.calls++
	if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnDelta != nil {
		sink.OnDelta(" ")
	}
	return blankBilledResult("stop"), nil
}

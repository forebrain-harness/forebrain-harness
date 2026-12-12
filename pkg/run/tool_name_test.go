package run

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// aliasShellInput is the argument shape a model that learned another harness
// sends: a command and a description.
type aliasShellInput struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// aliasShellTool builds a stand-in for the shell tool: same name, same
// argument names, and it counts its runs instead of running anything. onStart,
// when given, runs at the start of each run.
func aliasShellTool(t *testing.T, onStart ...func()) (*llm.Tool, *int32) {
	t.Helper()
	var runs int32
	shellTool, err := llm.NewTool("shell", "runs a command", func(_ context.Context, in *aliasShellInput) (string, error) {
		atomic.AddInt32(&runs, 1)
		for _, notify := range onStart {
			notify()
		}
		return "ran: " + in.Command, nil
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}
	return shellTool, &runs
}

func aliasBashCall(id string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
		Name:      "bash",
		Arguments: `{"command":"go test ./...","description":"run the tests"}`,
	}}
}

// assistantCallName is the name the assistant message of a request carries
// for the call with that id, and "" when the request holds no such call.
func assistantCallName(messages []llm.Message, id string) string {
	for _, msg := range messages {
		for _, call := range msg.ToolCalls {
			if call.ID == id {
				return call.Function.Name
			}
		}
	}
	return ""
}

// A model that learned another harness's names calls the shell "bash". The
// engine runs the shell tool for it: the call succeeds, its step carries no
// error (so no failed card), and the exchange the next request carries names
// the tool that actually ran.
func TestToolCallUnderAnotherNameRunsTheToolItDenotes(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell"})
	shellTool, runs := aliasShellTool(t)

	var steps []toolpkg.StepEvent
	st.SetStepHook(func(_ context.Context, evt toolpkg.StepEvent) {
		steps = append(steps, evt)
	})

	call := aliasBashCall("call-bash-1")
	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("tests pass")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("run the tests"))},
		[]*llm.Tool{shellTool},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "tests pass" {
		t.Fatalf("result = %+v, want the follow-up answer", res)
	}
	var completed *toolpkg.StepEvent
	for i := range steps {
		if steps[i].Kind == toolpkg.StepKindToolCompleted {
			completed = &steps[i]
		}
	}
	if completed == nil {
		t.Fatalf("no completion step among %+v", steps)
	}
	if completed.ToolName != "shell" || completed.Error != "" {
		t.Fatalf("completion step = name %q error %q, want shell with no error", completed.ToolName, completed.Error)
	}
	if *runs != 1 {
		t.Fatalf("shell runs = %d, want 1", *runs)
	}
	if inner.calls < 2 {
		t.Fatalf("model calls = %d, want the call after the tool result", inner.calls)
	}
	second := inner.received[1]
	if got := assistantCallName(second, "call-bash-1"); got != "shell" {
		t.Fatalf("second request names the call %q, want shell", got)
	}
	results := toolResultMessages(second)
	if len(results) != 1 || results[0].TextContent() != "ran: go test ./..." || results[0].ToolCallID != "call-bash-1" {
		t.Fatalf("second request tool results = %+v, want the shell result bound to the call", results)
	}
}

// The same call readied inside the stream runs once, before the response
// ends, and settles under the tool's own name like an unstreamed one.
func TestStreamedToolCallUnderAnotherNameRunsOnce(t *testing.T) {
	const sid = "toolcall-alias-streamed"
	store, runID := newProgressStore(t, sid)
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell"})
	started := make(chan struct{})
	var startedOnce sync.Once
	shellTool, runs := aliasShellTool(t, func() { startedOnce.Do(func() { close(started) }) })

	call := aliasBashCall("call-bash-2")
	releaseModel := make(chan struct{})
	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
			sink.OnDelta("running the tests")
			sink.OnTextBlockDone()
			sink.OnToolCallReady(call)
			select {
			case <-releaseModel:
			case <-ctx.Done():
			}
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("running the tests")}, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("tests pass")})
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	w := wrapToolOrchestrationLLMWithProgress(inner, st, "", store, func(context.Context) string { return "gpt-main" })
	execCtx := llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(context.Background(), runID), sid), streamTestSink())
	go func() {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Error("the shell call did not start before the response ended")
		}
		close(releaseModel)
	}()
	res, err := w.Execute(execCtx, []llm.Message{llm.UserMessage(llm.Text("run the tests"))}, []*llm.Tool{shellTool})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "tests pass" {
		t.Fatalf("result = %+v, want the follow-up answer", res)
	}
	if *runs != 1 {
		t.Fatalf("shell runs = %d, want exactly 1", *runs)
	}
	second := inner.received[1]
	if got := assistantCallName(second, "call-bash-2"); got != "shell" {
		t.Fatalf("second request names the call %q, want shell", got)
	}
	results := toolResultMessages(second)
	if len(results) != 1 || !strings.HasPrefix(results[0].TextContent(), "ran: ") {
		t.Fatalf("second request tool results = %+v, want the shell result", results)
	}
}

// namedTools builds a tool table holding a no-op tool under each name.
func namedTools(t *testing.T, names ...string) map[string]*llm.Tool {
	t.Helper()
	toolMap := make(map[string]*llm.Tool, len(names))
	for _, name := range names {
		named, err := llm.NewTool(name, "test tool", func(context.Context, *struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatalf("tool %s: %v", name, err)
		}
		toolMap[name] = named
	}
	return toolMap
}

// The name resolves through the equivalence the permission rules already
// use: another harness's spelling of a tool the agent has, and nothing else.
func TestCanonicalToolCallName(t *testing.T) {
	builtins := namedTools(t, "shell", "read_file", "write_file", "edit_file", "web_fetch", "web_search", "subagent_run", "lsp")
	cases := []struct{ in, want string }{
		{"shell", "shell"}, // the model's own name is used as it is
		{"bash", "shell"},
		{"Bash", "shell"},
		{" bash ", "shell"},
		{"Read", "read_file"},
		{"Write", "write_file"},
		{"Edit", "edit_file"},
		{"WebFetch", "web_fetch"},
		{"WebSearch", "web_search"},
		{"Agent", "subagent_run"},
		{"LSP", "lsp"},
		// No tool shares this name's canonical form: it stays itself.
		{"run_shell_command", "run_shell_command"},
		{"mcp__server__bash", "mcp__server__bash"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := canonicalToolCallName(builtins, tc.in); got != tc.want {
			t.Errorf("canonicalToolCallName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A tool the table holds under the model's own name is that tool: an alias
// never redirects a name that already names something.
func TestCanonicalToolCallNameKeepsARegisteredName(t *testing.T) {
	toolMap := namedTools(t, "shell", "bash")
	if got := canonicalToolCallName(toolMap, "bash"); got != "bash" {
		t.Fatalf("canonicalToolCallName(bash) = %q, want the registered bash tool", got)
	}
}

// An agent that was not given the shell does not gain it by another name.
func TestCanonicalToolCallNameDoesNotRaiseAnAbsentTool(t *testing.T) {
	toolMap := namedTools(t, "read_file")
	if got := canonicalToolCallName(toolMap, "bash"); got != "bash" {
		t.Fatalf("canonicalToolCallName(bash) = %q, want bash to stay itself", got)
	}
}

// Two tools under one canonical form name no single tool: the call stays
// what the model wrote and fails as itself rather than picking one.
func TestCanonicalToolCallNameRefusesAnAmbiguousName(t *testing.T) {
	toolMap := namedTools(t, "read_file", "read")
	if got := canonicalToolCallName(toolMap, "Read"); got != "Read" {
		t.Fatalf("canonicalToolCallName(Read) = %q, want Read to stay itself", got)
	}
}

// A call under another name meets the tool's own gate: the approval the
// shell raises is raised for it, and nothing runs before that approval.
func TestToolCallUnderAnotherNameMeetsTheToolsOwnGate(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "shell", Destructive: true})

	var runs int32
	shellTool, err := llm.NewTool("shell", "approval-gated shell", func(ctx context.Context, _ *struct{}) (string, error) {
		if toolpkg.ApprovedActionIDFromContext(ctx) == "" {
			return "", &toolpkg.RequiresActionError{ActionID: "act-shell", ActionKind: "shell", ToolName: "shell", ToolInput: map[string]any{}}
		}
		atomic.AddInt32(&runs, 1)
		return "ran", nil
	})
	if err != nil {
		t.Fatalf("shell tool: %v", err)
	}

	call := aliasBashCall("call-bash-gate")
	inner := &streamFailLLM{attempts: []func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error){
		func(context.Context, *llm.StreamSink) (*llm.Result, error) {
			msg := llm.AssistantMessage(nil, call)
			return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
		},
	}}
	_, err = wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(),
		[]llm.Message{llm.UserMessage(llm.Text("run the tests"))},
		[]*llm.Tool{shellTool},
	)
	var rae *toolpkg.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("execute err = %v, want the shell's approval", err)
	}
	if runs != 0 {
		t.Fatalf("shell runs = %d before any approval, want 0", runs)
	}
	if got := assistantCallName(rae.SessionSnapshot, "call-bash-gate"); got != "shell" {
		t.Fatalf("the approval's snapshot names the call %q, want shell", got)
	}
}

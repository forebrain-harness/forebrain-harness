package tool

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

type registryNoopLLM struct{}

func (registryNoopLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text("ok")}}}, nil
}

func TestRegisterRejectsNilInputs(t *testing.T) {
	if err := NewState(t.TempDir()).Register(nil, nil); err == nil || !strings.Contains(err.Error(), "nil agent") {
		t.Fatalf("Register(nil,nil) error = %v", err)
	}
	a, err := agent.New(registryNoopLLM{}, "main", "desc")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := NewState(t.TempDir()).Register(a, nil); err == nil || !strings.Contains(err.Error(), "nil tool") {
		t.Fatalf("Register(agent,nil) error = %v", err)
	}
}

// A tool name outside ^[a-zA-Z0-9_-]+$ makes the OpenAI Responses API reject
// the entire request with invalid_request_error, killing the turn rather than
// just that tool, so registration has to fail loudly instead.
func TestRegisterRejectsProviderInvalidNames(t *testing.T) {
	for _, name := range []string{"memories/list", "memories.list", "memories list"} {
		a, err := agent.New(registryNoopLLM{}, "main", "desc")
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		tool, err := llm.NewTool(name, "desc", func(context.Context, *struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatalf("NewTool(%q): %v", name, err)
		}
		err = NewState(t.TempDir()).Register(a, tool)
		if err == nil || !strings.Contains(err.Error(), "invalid tool name") {
			t.Fatalf("Register(%q) error = %v, want invalid tool name", name, err)
		}
	}
}

func TestRegisterAcceptsProviderValidNames(t *testing.T) {
	for _, name := range []string{"memories_list", "memories_add_ad_hoc_note", "mcp__codegraph__codegraph_explore", "read-file"} {
		a, err := agent.New(registryNoopLLM{}, "main", "desc")
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		tool, err := llm.NewTool(name, "desc", func(context.Context, *struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatalf("NewTool(%q): %v", name, err)
		}
		if err := NewState(t.TempDir()).Register(a, tool); err != nil {
			t.Fatalf("Register(%q) error = %v", name, err)
		}
	}
}

func TestRegisterRejectsDuplicateNames(t *testing.T) {
	a, err := agent.New(registryNoopLLM{}, "main", "desc")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	tool, err := llm.NewTool("dup_tool", "desc", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	if err := add(a, tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	tool2, err := llm.NewTool("dup_tool", "desc", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewTool2: %v", err)
	}
	if err := add(a, tool2); err == nil {
		t.Fatal("duplicate Register error = nil")
	}
}

// A state's chain is its own middlewares wrapped in the telemetry every tool
// call in the process is observed by. Nothing has to be reset between tests:
// the middlewares belong to the state, and each test builds its own.
func TestStateToolMiddlewaresApplyItsOwnMiddlewareAndTelemetry(t *testing.T) {
	t.Setenv("FOREBRAIN_LLM_HTTP_DEBUG", "0")
	st := NewState(t.TempDir())

	var extraCalled bool
	st.AddToolMiddleware(func(tool *llm.Tool, next llm.ToolHandler) llm.ToolHandler {
		return func(ctx context.Context, arguments string) (any, error) {
			extraCalled = true
			return next(ctx, arguments)
		}
	})

	tool, err := llm.NewTool("registered_tool", "desc", func(context.Context, *struct{}) (string, error) {
		return "registered", nil
	})
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	for _, mw := range st.ToolMiddlewares() {
		tool.Use(mw)
	}

	out, err := tool.Handle(context.Background(), `{}`)
	if err != nil || out != "registered" {
		t.Fatalf("tool.Handle = %#v err=%v", out, err)
	}
	if !extraCalled {
		t.Fatal("registered middleware was not called")
	}
}

func TestLSPToolRegisteredOnlyWhenFrozenOn(t *testing.T) {
	for _, tc := range []struct {
		name           string
		rt             *AgentToolRuntime
		wantRegistered bool
	}{
		{name: "no runtime code intel", rt: &AgentToolRuntime{}, wantRegistered: false},
		{name: "code intel but tool frozen off", rt: &AgentToolRuntime{CodeIntel: nopCodeIntel{}, CodeIntelTool: false}, wantRegistered: false},
		{name: "frozen decision on", rt: &AgentToolRuntime{CodeIntel: nopCodeIntel{}, CodeIntelTool: true}, wantRegistered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(t.TempDir())
			a, err := agent.New(registryNoopLLM{}, "main", "test")
			if err != nil {
				t.Fatalf("agent.New: %v", err)
			}
			if err := RegisterDefaultTools(a, st, tc.rt); err != nil {
				t.Fatalf("RegisterDefaultTools: %v", err)
			}
			registered := false
			for _, tool := range a.Tools() {
				if tool.Name() == "lsp" {
					registered = true
				}
			}
			if registered != tc.wantRegistered {
				t.Fatalf("lsp registered = %v, want %v", registered, tc.wantRegistered)
			}
			meta, ok := st.ToolMetaByName("lsp")
			if tc.wantRegistered {
				if !ok {
					t.Fatal("missing ToolMeta for lsp")
				}
				if !meta.ReadOnly || !meta.ConcurrencySafe {
					t.Fatalf("lsp meta flags = %+v, want ReadOnly and ConcurrencySafe", meta)
				}
				if meta.Category != "code" {
					t.Fatalf("lsp meta category = %q, want %q", meta.Category, "code")
				}
				if meta.Description != lspToolDescription {
					t.Fatalf("lsp meta description drifted from appendix B.1")
				}
				return
			}
			if ok {
				t.Fatalf("unexpected ToolMeta for unregistered lsp: %+v", meta)
			}
		})
	}
}

func TestLSPToolRegistrationOrder(t *testing.T) {
	toolNames := func(rt *AgentToolRuntime) []string {
		st := NewState(t.TempDir())
		a, err := agent.New(registryNoopLLM{}, "main", "test")
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		if err := RegisterDefaultTools(a, st, rt); err != nil {
			t.Fatalf("RegisterDefaultTools: %v", err)
		}
		names := make([]string, 0, len(a.Tools()))
		for _, tool := range a.Tools() {
			names = append(names, tool.Name())
		}
		return names
	}
	position := func(names []string, name string) int {
		for i, n := range names {
			if n == name {
				return i
			}
		}
		return -1
	}

	// request_permissions is always registered (plan 203), so lsp follows it.
	names := toolNames(&AgentToolRuntime{CodeIntel: nopCodeIntel{}, CodeIntelTool: true, Cfg: &appcfg.Root{}})
	if got := position(names, "lsp"); got != position(names, "request_permissions")+1 {
		t.Fatalf("lsp position = %d in %v, want directly after request_permissions", got, names)
	}
}

// boolRef is the *bool a config field needs.
func boolRef(v bool) *bool { return &v }

// memoryToolsConfig turns the memory features on, so a test can tell "the
// batch gate removed the tools" from "the features were off anyway".
func memoryToolsConfig(t *testing.T) *appcfg.Root {
	t.Helper()
	cfg := &appcfg.Root{}
	cfg.Features.Memories = boolRef(true)
	return cfg
}

// batchToolNames is the tool table one runtime registers, as a set.
func batchToolNames(t *testing.T, rt *AgentToolRuntime) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for _, name := range registeredToolNames(t, rt) {
		names[name] = true
	}
	return names
}

// TestBatchToolSetHasNoHumanInTheLoop pins what a batch execution's model can
// reach: it runs unattended for a business system, so nothing that waits for a
// person is offered — not the question tool, not the plan-mode gates, not a
// permission request, not memory — while the tools that do the work stay.
func TestBatchToolSetHasNoHumanInTheLoop(t *testing.T) {
	rt := &AgentToolRuntime{Cfg: memoryToolsConfig(t), WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeBatch}
	names := batchToolNames(t, rt)
	for _, forbidden := range []string{
		"user_interaction", "enter_plan_mode", "exit_plan_mode", "request_permissions",
		"memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note",
	} {
		if names[forbidden] {
			t.Fatalf("a batch conversation registered %s", forbidden)
		}
	}
	for _, required := range []string{"present_files", "session_todo", "intermediate_tool", "write_file", "shell"} {
		if !names[required] {
			t.Fatalf("a batch conversation is missing %s", required)
		}
	}

	// The control: the same runtime as a coding conversation keeps every one
	// of them, so the assertions above are about the batch gate and not about
	// a config that had the features off.
	coding := &AgentToolRuntime{Cfg: memoryToolsConfig(t), WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding}
	names = batchToolNames(t, coding)
	for _, required := range []string{
		"user_interaction", "enter_plan_mode", "exit_plan_mode",
		"memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note",
	} {
		if !names[required] {
			t.Fatalf("a coding conversation is missing %s, so the batch assertion proves nothing", required)
		}
	}
}

// refusingToolAdder 是一个 AddTool 永远失败的 ToolAdder。它存在的唯一理由是
// 让注册错误可注入：*agent.Agent 在 loadLocked 内部构造，测试无法替换。
type refusingToolAdder struct{ err error }

func (r refusingToolAdder) AddTool(*llm.Tool) error { return r.err }

// TestRegisterDefaultToolsReportsAnAgentThatRefusesATool 钉住的是：
// 一个工具挂不上去时，装配失败必须被报出来，而不是让调用方拿着残缺的
// 工具表继续上线。
func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool(t *testing.T) {
	st := NewState(t.TempDir())
	want := errors.New("agent refused the tool")
	err := RegisterDefaultTools(refusingToolAdder{err: want}, st, &AgentToolRuntime{Cfg: &appcfg.Root{}})
	if !errors.Is(err, want) {
		t.Fatalf("RegisterDefaultTools err = %v, want %v", err, want)
	}
}

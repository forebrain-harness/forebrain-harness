package run

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// loadRunnerForToolTable builds a loaded runner whose model calls land in the
// returned recorder, so the tools a request actually carries can be read back.
func loadRunnerForToolTable(t *testing.T, sid string) (*Runner, *recordingTextLLM) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	if _, err := sessions.Append(ctx, sid, "user", "hello"); err != nil {
		t.Fatal(err)
	}
	model := &recordingTextLLM{}
	restore := SetLLMOverrideForTest(model)
	t.Cleanup(restore)
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}},
	}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r, model
}

// requestToolNames reads back the tools one request carried on each of the two
// paths: the main agent and a subagent working for the same conversation.
func requestToolNames(t *testing.T, r *Runner, model *recordingTextLLM, sid string) (main, subagent []string) {
	t.Helper()
	tools := []*llm.Tool{
		mustNamedTool(t, "read_file"),
		mustNamedTool(t, "request_permissions"),
		mustNamedTool(t, "shell"),
	}
	msgs := []llm.Message{llm.UserMessage(llm.Text("outside the workspace"))}

	mainCtx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := r.forkLLM.Execute(mainCtx, msgs, tools); err != nil {
		t.Fatalf("main request: %v", err)
	}
	main = toolNamesOnly(model.tools[len(model.tools)-1])

	// A subagent runs on its own worker transcript session while its
	// permissions — and so its tool table — belong to the conversation.
	subCtx := tool.WithSubagentType(context.Background(), "general-purpose")
	subCtx = tool.WithConversationSessionID(subCtx, sid)
	subCtx = llm.WithAgentSessionID(subCtx, sid+"-worker")
	if _, err := r.forkLLM.Execute(subCtx, msgs, tools); err != nil {
		t.Fatalf("subagent request: %v", err)
	}
	subagent = toolNamesOnly(model.tools[len(model.tools)-1])
	return main, subagent
}

// The negative control: a conversation that asks before writing is offered the
// tool that raises the question, on both paths.
func TestRequestOffersRequestPermissionsOutsideFullAccess(t *testing.T) {
	const sid = "cli-offer-permissions"
	r, model := loadRunnerForToolTable(t, sid)

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if !containsName(seen, "request_permissions") {
			t.Fatalf("a conversation outside full access must keep request_permissions, got %v", seen)
		}
		if !containsName(seen, "read_file") || !containsName(seen, "shell") {
			t.Fatalf("unrelated tool dropped: %v", seen)
		}
	}
}

// Under YOLO nothing asks, so the tool that would ask is not in the request:
// the main agent and a subagent working for the conversation are offered the
// same table.
func TestYOLODropsRequestPermissionsForMainAndSubagent(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	const sid = "cli-yolo-permissions"
	r, model := loadRunnerForToolTable(t, sid)

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if containsName(seen, "request_permissions") {
			t.Fatalf("YOLO must not offer request_permissions, got %v", seen)
		}
		if !containsName(seen, "read_file") || !containsName(seen, "shell") {
			t.Fatalf("unrelated tool dropped: %v", seen)
		}
	}
	if strings.Join(main, ",") != strings.Join(subagent, ",") {
		t.Fatalf("main %v and subagent %v must be offered one table", main, subagent)
	}
}

// A compaction's summary request goes through the same chain as the turn's own// request, so it carries the same table: a YOLO conversation does not send the
// tool in its summary request either.
func TestYOLOSummaryRequestDropsRequestPermissions(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	const sid = "cli-yolo-summary"
	r, model := loadRunnerForToolTable(t, sid)
	if r.summaryLLM == nil {
		t.Fatal("a loaded runner has no summary chain")
	}

	tools := []*llm.Tool{mustNamedTool(t, "read_file"), mustNamedTool(t, "request_permissions")}
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := r.summaryLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("summarize"))}, tools); err != nil {
		t.Fatalf("summary request: %v", err)
	}
	seen := toolNamesOnly(model.tools[len(model.tools)-1])
	if containsName(seen, "request_permissions") || !containsName(seen, "read_file") {
		t.Fatalf("summary request carried %v, want the conversation's own table", seen)
	}
}

// Full access picked for a conversation is the same posture --yolo pins, so the
// tool that would ask is not offered there either — the picker and the flag
// answer one question.
func TestPickedFullAccessDropsRequestPermissions(t *testing.T) {
	const sid = "cli-picked-full-access"
	r, model := loadRunnerForToolTable(t, sid)
	fullAccess, ok := safety.ApprovalPresetByID(safety.PresetFullAccess)
	if !ok {
		t.Fatal("no full-access preset")
	}
	for _, update := range fullAccess.SessionUpdatesForLaunch(sid, r.Config(), r.LaunchProject) {
		r.ApplyPermissionUpdate(update)
	}

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if containsName(seen, "request_permissions") {
			t.Fatalf("full access must not offer request_permissions, got %v", seen)
		}
	}
}

func TestFullAccessToolFilterDropsOnlyTheRequestTool(t *testing.T) {
	tools := []*llm.Tool{mustNamedTool(t, "read_file"), mustNamedTool(t, "request_permissions"), mustNamedTool(t, "shell")}

	cases := []struct {
		name       string
		fullAccess func(context.Context) bool
		want       string
	}{
		{name: "full access", fullAccess: func(context.Context) bool { return true }, want: "read_file,shell"},
		{name: "asks first", fullAccess: func(context.Context) bool { return false }, want: "read_file,request_permissions,shell"},
		{name: "no predicate", fullAccess: nil, want: "read_file,request_permissions,shell"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := &captureToolsLLM{}
			w := wrapFullAccessToolFilterLLM(inner, tc.fullAccess)
			if _, err := w.Execute(context.Background(), nil, tools); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := strings.Join(toolNamesOnly(inner.tools), ","); got != tc.want {
				t.Fatalf("tools = %s, want %s", got, tc.want)
			}
		})
	}
}
